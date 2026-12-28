// Package collector can be used to merge configuration from different
// sources into one YAML.
package collector

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode"

	"github.com/kairos-io/kairos/v4/sdk/machine"
	"github.com/kairos-io/kairos/v4/sdk/retry"

	"github.com/itchyny/gojq"
	"gopkg.in/yaml.v3"
)

const DefaultHeader = "#cloud-config"

// ErrCmdlineTokensSkipped is wrapped into the error ParseCmdLine returns when
// it skipped generic cmdline tokens that could not be turned into YAML. The
// Config returned with it holds every other token and is usable.
var ErrCmdlineTokensSkipped = errors.New("skipped cmdline tokens")

// configURLAttempts is how many times a config_url fetch is tried before the
// node gives up and boots without the remote config.
const configURLAttempts = 3

// maxConfigURLDepth is how many config_url hops one chain may fetch before
// the rest of the chain is skipped.
const maxConfigURLDepth = 10

// warnOut is where the collector writes its non-fatal warnings. It is stderr
// rather than stdout because the kcrypt discovery plugin speaks JSON over
// stdout, and it is a package var so tests can capture what was written.
var warnOut io.Writer = os.Stderr

func warnf(format string, args ...interface{}) {
	fmt.Fprintf(warnOut, format, args...)
}

// redactURL strips the query string from a URL and masks the userinfo
// password, so a config_url carrying a token, a machine identifier or basic
// auth credentials can be named in a warning without printing the secret to
// the console and the journal.
func redactURL(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return "<unparseable url>"
	}
	if u.RawQuery != "" {
		u.RawQuery = "<redacted>"
	}

	// Redacted rewrites a userinfo password to xxxxx; String prints it.
	return u.Redacted()
}

// redactErrURL removes rawURL's query string from an error message. http.Get
// wraps every transport failure in a *url.Error that stringifies the URL it
// was handed, so printing the error next to a redacted URL would reprint the
// token the redaction just removed.
func redactErrURL(err error, rawURL string) string {
	msg := err.Error()
	msg = strings.ReplaceAll(msg, rawURL, redactURL(rawURL))
	if u, perr := url.Parse(rawURL); perr == nil && u.RawQuery != "" {
		msg = strings.ReplaceAll(msg, u.RawQuery, "<redacted>")
	}

	return msg
}

var ValidFileHeaders = []string{
	"#cloud-config",
	"#kairos-config",
	"#node-config",
}

type Configs []*Config

type ConfigValues map[string]interface{}

// We don't allow yamls that are plain arrays because is has no use in Kairos
// and there is no way to merge an array yaml with a "map" yaml.
type Config struct {
	Sources []string
	Values  ConfigValues
	// UnmergedConfigURLs lists the config_url values whose remote config
	// could not be fetched, had no valid header or was past
	// maxConfigURLDepth, so Values lacks them.
	UnmergedConfigURLs []string
}

// MergeConfigURL looks for the "config_url" key and if it's found
// it downloads the remote config and merges it with the current one.
// If the remote config also has config_url defined, it is also fetched
// recursively until a remote config no longer defines a config_url.
// NOTE: The "config_url" value of the final result is the value of the last
// config file in the chain because we replace values when we merge.
// NOTE: a remote body without one of ValidFileHeaders, and a fetch that fails
// after its retries, are both silently dropped: fetchRemoteConfig returns an
// empty config and a nil error. Both are marked TODO there. Each dropped URL
// is recorded in UnmergedConfigURLs so a caller can tell the merge is
// incomplete.
// A chain that names a URL it already fetched, or that is longer than
// maxConfigURLDepth, is not followed further: a warning names the URL and
// the configs fetched so far are still merged. Only the too-long case records
// the URL in UnmergedConfigURLs, a repeated one is already part of the merge.
func (c *Config) MergeConfigURL() error {
	return c.mergeConfigURL(map[string]bool{})
}

func (c *Config) mergeConfigURL(seen map[string]bool) error {
	// If there is no config_url, just return (do nothing)
	configURL := c.ConfigURL()
	if configURL == "" {
		return nil
	}

	// Render {{ .Values.* }} template markers in the URL before the fetch so
	// a static config_url can carry per-machine identifiers. Recursion below
	// re-invokes MergeConfigURL on each downloaded hop, so a fetched config
	// that itself declares a templated config_url gets rendered next pass.
	rendered, err := RenderConfigURL(configURL)
	if err != nil {
		return fmt.Errorf("rendering config_url template: %w", err)
	}

	// A config that names its own URL, or two that name each other, would
	// otherwise be fetched forever while the fs stage blocks the boot.
	if seen[rendered] {
		warnf("config_url %s was already fetched in this chain, not following it again\n", redactURL(rendered))
		return nil
	}
	if len(seen) >= maxConfigURLDepth {
		warnf("config_url chain is longer than %d, not following %s\n", maxConfigURLDepth, redactURL(rendered))
		c.UnmergedConfigURLs = append(c.UnmergedConfigURLs, rendered)
		return nil
	}
	seen[rendered] = true

	// fetch the remote config
	remoteConfig, err := fetchRemoteConfig(rendered)
	if err != nil {
		return err
	}

	// recursively fetch remote configs
	if err := remoteConfig.mergeConfigURL(seen); err != nil {
		return err
	}

	// merge remoteConfig back to "c"
	return c.MergeConfig(remoteConfig)
}

func (c *Config) valuesCopy() (ConfigValues, error) {
	var result ConfigValues
	data, err := yaml.Marshal(c.Values)
	if err != nil {
		return result, err
	}

	err = yaml.Unmarshal(data, &result)

	return result, err
}

// MergeConfig merges the config passed as parameter back to the receiver Config.
func (c *Config) MergeConfig(newConfig *Config) error {
	var err error

	aMap, err := c.valuesCopy()
	if err != nil {
		return err
	}
	bMap, err := newConfig.valuesCopy()
	if err != nil {
		return err
	}

	// TODO: Consider removing the `name:` key because in the end we end up with the
	// value from the last config merged. Ideally we should display the name in the "sources"
	// comment next to the file but doing it here is not possible because the configs
	// passed, could already be results of various merged thus we don't know which of
	// the "sources" should take the "name" next to it.
	//
	// if _, exists := bMap.Values["name"]; exists {
	// 	delete(bMap.Values, "name")
	// }

	// deep merge the two maps
	mergedValues, err := DeepMerge(aMap, bMap)
	if err != nil {
		return err
	}
	finalConfig := Config{}
	finalConfig.Sources = append(c.Sources, newConfig.Sources...)
	finalConfig.Values = mergedValues.(ConfigValues)
	finalConfig.UnmergedConfigURLs = append(c.UnmergedConfigURLs, newConfig.UnmergedConfigURLs...)

	*c = finalConfig

	return nil
}

func mergeSlices(sliceA, sliceB []interface{}) ([]interface{}, error) {
	// return sliceB if sliceA is empty
	if len(sliceA) == 0 {
		return sliceB, nil
	}
	// We use the first item in the slice to determine if there are maps present.
	firstItem := sliceA[0]
	// If the first item is a map, we concatenate both slices
	if reflect.ValueOf(firstItem).Kind() == reflect.Map {
		union := append(sliceA, sliceB...)

		return union, nil
	}

	// For any other type, we check if the every item in sliceB is already present in sliceA and if not, we add it.
	// Implementation for 1.20:
	// for _, v := range sliceB {
	// 	i := slices.Index(sliceA, v)
	// 	if i < 0 {
	// 		sliceA = append(sliceA, v)
	// 	}
	// }
	// This implementation is needed because Go 1.19 does not implement compare for {}interface. Once
	// FIPS can be upgraded to 1.20, we should be able to use the code above instead.
	for _, vB := range sliceB {
		found := false
		for _, vA := range sliceA {
			// vA/vB can hold uncomparable dynamic types (e.g. []interface{}
			// decoded from a nested config value), and == panics at runtime
			// on those. reflect.DeepEqual gives the same answer == would for
			// every comparable type this handled before, without panicking.
			if reflect.DeepEqual(vA, vB) {
				found = true
			}
		}

		if !found {
			sliceA = append(sliceA, vB)
		}
	}

	return sliceA, nil
}

// asConfigValues normalizes a map value into ConfigValues. yaml.Unmarshal
// recreates our named ConfigValues type at every nesting level, but the
// json.Unmarshal fallback in parseReaders (and other readers below) only ever
// produces plain map[string]interface{}, which fails a direct type assertion
// to ConfigValues.
//
// Only string-keyed maps convert. A caller merging YAML that used a
// non-string key (e.g. `1: a`, which yaml.Unmarshal decodes into a
// map[interface{}]interface{}) gets an error instead of a silent key
// collision from stringifying two different keys to the same string.
func asConfigValues(v interface{}) (ConfigValues, error) {
	if cv, ok := v.(ConfigValues); ok {
		return cv, nil
	}
	rv := reflect.ValueOf(v)
	if rv.Type().Key().Kind() != reflect.String {
		return nil, fmt.Errorf("cannot merge %s: non-string map keys", rv.Type())
	}
	result := make(ConfigValues, rv.Len())
	for _, key := range rv.MapKeys() {
		result[key.String()] = rv.MapIndex(key).Interface()
	}
	return result, nil
}

func deepMergeMaps(a, b ConfigValues) (ConfigValues, error) {
	// a is nil when a source decoded to an empty document (e.g. an empty
	// config file); writing into a nil map panics, so allocate one.
	if a == nil {
		a = ConfigValues{}
	}
	// go through all items in b and merge them to a
	for k, v := range b {
		current, ok := a[k]
		if ok {
			// when the key is already set, we don't know what type it has, so we deep merge them in case they are maps
			// or slices
			res, err := DeepMerge(current, v)
			if err != nil {
				return a, err
			}
			a[k] = res
		} else {
			a[k] = v
		}
	}

	return a, nil
}

// DeepMerge takes two data structures and merges them together deeply. The results can vary depending on how the
// arguments are passed since structure B will always overwrite what's on A.
func DeepMerge(a, b interface{}) (interface{}, error) {
	if a == nil {
		return b, nil
	}

	typeA := reflect.TypeOf(a)
	typeB := reflect.TypeOf(b)

	// if b is null value, return null-value of whatever a currently is
	if b == nil {
		if typeA.Kind() == reflect.Slice {
			return reflect.MakeSlice(typeA, 0, 0).Interface(), nil
		} else if typeA.Kind() == reflect.Map {
			return reflect.MakeMap(typeA).Interface(), nil
		}
		return reflect.Zero(typeA).Interface(), nil
	}

	// We don't support merging different data structures
	if typeA.Kind() != typeB.Kind() {
		if isScalar(typeA.Kind()) && isScalar(typeB.Kind()) {
			return b, nil
		}
		return ConfigValues{}, fmt.Errorf("cannot merge %s with %s", typeA.String(), typeB.String())
	}

	if typeA.Kind() == reflect.Slice {
		return mergeSlices(a.([]interface{}), b.([]interface{}))
	}

	if typeA.Kind() == reflect.Map {
		cvA, err := asConfigValues(a)
		if err != nil {
			return ConfigValues{}, err
		}
		cvB, err := asConfigValues(b)
		if err != nil {
			return ConfigValues{}, err
		}
		return deepMergeMaps(cvA, cvB)
	}

	// for any other type, b should take precedence
	return b, nil
}

func isScalar(k reflect.Kind) bool {
	switch k {
	case reflect.Bool, reflect.String,
		reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64,
		reflect.Float32, reflect.Float64:
		return true
	}
	return false
}

// String returns a string which is a Yaml representation of the Config.
func (c *Config) String() (string, error) {
	sourcesComment := ""
	config := *c
	if len(config.Sources) > 0 {
		sourcesComment = "# Sources:\n"
		for _, s := range config.Sources {
			sourcesComment += fmt.Sprintf("# - %s\n", s)
		}
		sourcesComment += "\n"
	}

	data, err := yaml.Marshal(config.Values)
	if err != nil {
		return "", fmt.Errorf("marshalling the config to a string: %s", err)
	}

	return fmt.Sprintf("%s\n\n%s%s", DefaultHeader, sourcesComment, string(data)), nil
}

func (cs Configs) Merge() (*Config, error) {
	return cs.merge(true)
}

// merge merges cs in order. With fetch false, each config_url is listed in
// UnmergedConfigURLs instead of being fetched.
func (cs Configs) merge(fetch bool) (*Config, error) {
	result := &Config{}

	for _, c := range cs {
		if !fetch {
			if url := c.ConfigURL(); url != "" {
				result.UnmergedConfigURLs = append(result.UnmergedConfigURLs, url)
			}
		} else if err := c.MergeConfigURL(); err != nil {
			return result, err
		}

		if err := result.MergeConfig(c); err != nil {
			return result, err
		}
	}

	return result, nil
}

func Scan(o *Options, filter func(d []byte) ([]byte, error)) (*Config, error) {
	configs := Configs{}

	configs = append(configs, parseFiles(o.ScanDir, o.NoLogs)...)
	configs = append(configs, parseReaders(o.Readers, o.NoLogs)...)

	if o.MergeBootCMDLine {
		cConfig, err := ParseCmdLine(o.BootCMDLineFile, filter)
		o.SoftErr("parsing cmdline", err)
		if err == nil || errors.Is(err, ErrCmdlineTokensSkipped) { // best-effort
			configs = append(configs, cConfig)
		}
	}

	mergedConfig, err := configs.merge(!o.NoConfigURLFetch)
	if err != nil {
		return mergedConfig, err
	}

	if o.Overwrites != "" {
		if err := yaml.Unmarshal([]byte(o.Overwrites), &mergedConfig.Values); err != nil {
			return mergedConfig, fmt.Errorf("parsing overwrites: %w", err)
		}
	}

	return mergedConfig, nil
}

func allFiles(dir []string) []string {
	files := []string{}
	for _, d := range dir {
		if f, err := listFiles(d); err == nil {
			files = append(files, f...)
		}
	}
	return files
}

// maxConfigFileSize is the size at which a candidate config file is skipped
// rather than parsed. It is the threshold the collector has enforced since
// the check was written: the original code compared truncating integer
// megabytes against 1.0, so it skipped a file only from 2MiB up, despite
// saying "1MB". Stating it in bytes makes the number honest without changing
// which files load; moving the threshold itself is a separate decision.
const maxConfigFileSize = 2 * 1024 * 1024

// parseFiles returns a list of Configs parsed from files.
func parseFiles(dir []string, nologs bool) Configs {
	result := Configs{}
	files := allFiles(dir)
	for _, f := range files {
		// Check the extension before the size. A scanned directory holds far
		// more than configs (kairos-io/kairos#2064: EFI binaries, grub
		// modules, kernels), and reporting those as oversized configs buries
		// the one report that matters below.
		//
		// Skip them silently. A non-yaml file in a scanned directory is never
		// actionable for the user, so a warning per file is pure noise: an
		// upgrade on live media printed hundreds of them, one for every grub
		// module and EFI binary under /run/initramfs/live.
		if ext := filepath.Ext(f); ext != ".yml" && ext != ".yaml" {
			continue
		}

		// A file the user named like a config and put in a scanned directory,
		// dropped for its size, is silent data loss: the machine comes up with
		// none of those settings and nothing on the console says why. Report
		// it whatever nologs says (kairos-io/kairos#1275). It goes to stderr
		// so `kairos-agent config` and `config get` stay pipeable.
		if size, err := fileSize(f); err == nil && size >= maxConfigFileSize {
			fmt.Fprintf(os.Stderr,
				"warning: skipping %s: it is %d bytes and the limit for a single config file is %d bytes, so none of its settings were applied. Split it up, or serve it with config_url.\n",
				f, size, maxConfigFileSize)
			continue
		}

		b, err := readConfigFile(f)
		if err != nil {
			if !nologs {
				fmt.Printf("warning: skipping %s. %s\n", f, err.Error())
			}
			continue
		}

		if !HasValidHeader(string(b)) {
			if !nologs {
				fmt.Printf("warning: skipping %s because it has no valid header\n", f)
			}
			continue
		}

		var newConfig Config
		// Name the file for the same reason the oversize branch above does:
		// the parse error says "line 4", and a scanned directory holds more
		// than one config, so a line number on its own identifies nothing.
		//
		// What happens to the file depends on how much of it yaml decoded.
		// A syntax error leaves Values nil, so the file contributes nothing
		// and is skipped rather than appended: an appended config still
		// carries Sources, and that is what Config.String() prints under
		// "# Sources:". An operator reading `kairos-agent config` would see
		// the broken file listed there and take it for one that was applied.
		//
		// A *yaml.TypeError is different. yaml reports it and still fills
		// the map with everything it could decode, so a file with, say, a
		// duplicate key under `install:` keeps its `users:` block. Dropping
		// it would take the SSH keys off a node that boots today, so keep
		// what was decoded and say which file was only partly applied.
		if err = yaml.Unmarshal(b, &newConfig.Values); err != nil {
			var typeErr *yaml.TypeError
			if !errors.As(err, &typeErr) || newConfig.Values == nil {
				if !nologs {
					fmt.Printf("warning: skipping %s: it does not parse, so none of its settings were applied. %s\n", f, err.Error())
				}
				continue
			}
			if !nologs {
				fmt.Printf("warning: %s parsed with errors, so some of its settings were not applied. %s\n", f, err.Error())
			}
		}
		newConfig.Sources = []string{f}

		result = append(result, &newConfig)
	}

	return result
}

// parseReaders returns a list of Configs parsed from Reader interfaces
// We assume as this has been passed explicitly to the collector that the
// checks for it being a config is already done, so no header checks here.
func parseReaders(readers []io.Reader, nologs bool) Configs {
	result := Configs{}
	for _, R := range readers {
		var newConfig Config
		read, err := io.ReadAll(R)
		if err != nil {
			if !nologs {
				fmt.Printf("Error reading config: %s", err.Error())
			}
			continue
		}
		err = yaml.Unmarshal(read, &newConfig.Values)
		if err != nil {
			err = json.Unmarshal(read, &newConfig.Values)
			if err != nil {
				if !nologs {
					fmt.Printf("Error unmarshalling config: %s", err.Error())
				}
				continue
			}
		}
		newConfig.Sources = []string{"reader"}
		result = append(result, &newConfig)
	}

	return result
}

// readConfigFile reads a candidate config file and refuses anything that is
// not a regular file.
//
// os.ReadFile opens without O_NONBLOCK, and opening a FIFO for reading blocks
// in open(2) until a writer arrives. A FIFO named like a config in a scanned
// directory therefore parks the whole boot: the scan never returns, the stage
// runner keeps its shutdown inhibitor, and the node can be neither reached nor
// rebooted until someone deletes the file from recovery media
// (kairos-io/kairos#4865). A character device has the same shape of problem,
// and /dev/zero named like a config reads until memory runs out.
//
// O_NONBLOCK makes the open return immediately whatever the file turns out to
// be, so the fstat that follows can reject the types that are not configs. The
// flag does not change reads from a regular file, so the common path behaves
// as it did.
//
// O_NOFOLLOW is deliberately not set. A symlink pointing at a real config is a
// layout Kairos already supports, and following it lands on the regular file
// the fstat wants; a symlink pointing at a FIFO is caught by that same fstat.
// Planting the file needs root-equivalent write access to a scanned path, so
// this is a robustness guard rather than a privilege boundary.
func readConfigFile(f string) ([]byte, error) {
	file, err := os.OpenFile(f, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	stat, err := file.Stat()
	if err != nil {
		return nil, err
	}

	if !stat.Mode().IsRegular() {
		return nil, fmt.Errorf("it is %s, not a regular file", fileTypeName(stat.Mode()))
	}

	return io.ReadAll(file)
}

// fileTypeName names a file type the way an operator reading a boot console
// would, rather than as the mode bits ("p---------").
func fileTypeName(m os.FileMode) string {
	switch {
	case m&os.ModeNamedPipe != 0:
		return "a named pipe"
	case m&os.ModeSocket != 0:
		return "a socket"
	case m&os.ModeCharDevice != 0:
		return "a character device"
	case m&os.ModeDevice != 0:
		return "a block device"
	case m&os.ModeDir != 0:
		return "a directory"
	case m&os.ModeIrregular != 0:
		return "an irregular file"
	default:
		return "not a regular file"
	}
}

// fileSize returns the size of f in bytes. An error means the caller could not
// learn the size, which is not the same as the file being empty: it must fall
// through and let the read report the real problem, rather than treat an
// unreadable file as one that fits.
func fileSize(f string) (int64, error) {
	stat, err := os.Stat(f)
	if err != nil {
		return 0, err
	}

	return stat.Size(), nil
}

func listFiles(dir string) ([]string, error) {
	content := []string{}

	err := filepath.Walk(dir,
		func(path string, info os.FileInfo, err error) error {
			if err != nil {
				return nil
			}
			if !info.IsDir() {
				content = append(content, path)
			}

			return nil
		})

	return content, err
}

// ParseCmdLine reads the kernel cmdline (defaults to /proc/cmdline when
// file is empty) and returns a single Config that merges two token
// families in one pass:
//
//   - Kairos-owned prefixes (kairos.config=, kairos.config_url=,
//     cos.setup=) go through machine.KairosCmdlineYAMLFromString, which
//     supports dot notation with numeric segments for list indices, a
//     dedicated URL entrypoint (kairos.config_url=URL) and the legacy
//     cos.setup= alias. Values here bypass the caller-supplied filter
//     because they have dedicated semantics, not a schema-driven shape.
//   - Every other KEY=VALUE token is fed to machine.DotStringToYAML
//     (which skips the Kairos-owned prefixes) and then handed to the
//     caller-supplied filter so unrelated kernel args are dropped.
//
// Both partial YAMLs are unmarshalled and deep-merged; Kairos-owned
// values win on collision so a kairos.config= stanza cannot be shadowed
// by a stray generic token with the same key. Call MergeConfigURL on
// the result to recursively pull any remote config referenced through
// config_url.
//
// A generic token that cannot be turned into YAML (e.g. a key starting
// with a digit such as 8250.nr_uarts=0) is skipped: the rest of the
// cmdline is still parsed and returned together with an error wrapping
// ErrCmdlineTokensSkipped, so callers can report it without losing the
// usable values. Any other error means the Config is not usable.
func ParseCmdLine(file string, filter func(d []byte) ([]byte, error)) (*Config, error) {
	result := &Config{Sources: []string{"cmdline"}, Values: ConfigValues{}}

	if file == "" {
		file = "/proc/cmdline"
	}
	dat, err := os.ReadFile(file)
	if err != nil {
		return result, err
	}
	s := string(dat)

	genericYAML, genericErr := machine.DotStringToYAML(s)
	if genericErr != nil {
		genericErr = fmt.Errorf("%w: %w", ErrCmdlineTokensSkipped, genericErr)
	}
	if len(genericYAML) > 0 {
		filteredYAML, err := filter(genericYAML)
		if err != nil {
			return result, err
		}
		if err := yaml.Unmarshal(filteredYAML, &result.Values); err != nil {
			return result, err
		}
	}

	kairosYAML, err := machine.KairosCmdlineYAMLFromString(s)
	if err != nil {
		return result, err
	}
	if len(kairosYAML) > 0 {
		kairosVals := ConfigValues{}
		if err := yaml.Unmarshal(kairosYAML, &kairosVals); err != nil {
			return result, err
		}
		if err := result.MergeConfig(&Config{Values: kairosVals}); err != nil {
			return result, err
		}
	}

	return result, genericErr
}

// ConfigURL returns the value of config_url if set or empty string otherwise.
func (c Config) ConfigURL() string {
	if val, hasKey := c.Values["config_url"]; hasKey {
		if s, isString := val.(string); isString {
			return s
		}
	}

	return ""
}

func fetchRemoteConfig(url string) (*Config, error) {
	var body []byte
	result := &Config{}

	// Per-attempt HTTP timeout. http.DefaultClient's zero-value Timeout
	// means a stalled TCP connect (no route to the target during the fs
	// cloud-init stage, which runs before network-online.target) can
	// hang for the kernel's SYN-retry window -- ~2 minutes per attempt,
	// multiplied by the retry count below -- and drag cos-setup-fs.service
	// with it. cos-setup-fs is ordered Before=sysinit.target, so hanging
	// it blocks every later target including multi-user.target, and sshd
	// never comes up. A bounded per-request timeout keeps the whole
	// retry loop below a minute of wall-clock even in the worst case.
	client := &http.Client{Timeout: 15 * time.Second}
	err := retry.Do(
		func() error {
			resp, err := client.Get(url)
			if err != nil {
				return err
			}
			if resp.StatusCode != http.StatusOK {
				return fmt.Errorf("unexpected status: %d", resp.StatusCode)
			}
			defer resp.Body.Close()

			body, err = io.ReadAll(resp.Body)
			if err != nil {
				return err
			}

			return nil
		},
		retry.Config{Attempts: configURLAttempts, Delay: retry.Fixed(time.Second)},
	)

	if err != nil {
		// TODO: This keeps the old behaviour but IMHO we should return an error here
		warnf("warning: could not fetch config_url %s after %d attempts: %s. Booting without it\n",
			redactURL(url), configURLAttempts, redactErrURL(err, url))
		result.UnmergedConfigURLs = []string{url}
		return result, nil
	}

	if !HasValidHeader(string(body)) {
		// TODO: This keeps the old behaviour but IMHO we should return an error here
		warnf("warning: ignoring config_url %s because it has no valid header. Booting without it\n",
			redactURL(url))
		result.UnmergedConfigURLs = []string{url}
		return result, nil
	}

	if err := yaml.Unmarshal(body, &result.Values); err != nil {
		return result, fmt.Errorf("could not unmarshal remote config to an object: %w", err)
	}

	result.Sources = []string{url}

	return result, nil
}

func HasValidHeader(data string) bool {
	// Get the first 10 lines
	headers := strings.SplitN(data, "\n", 10)

	// iterate over them as there could be comments or the jinja template info:
	// https://cloudinit.readthedocs.io/en/latest/explanation/instancedata.html#example-cloud-config-with-instance-data

	for _, line := range headers {
		// Trim trailing whitespaces
		header := strings.TrimRightFunc(line, unicode.IsSpace)
		// If it starts with a hash check it, in case its a huge line, we dont want to waste time
		if strings.HasPrefix(header, "#") {
			// NOTE: we also allow "legacy" headers. Should only allow #cloud-config at
			// some point.
			if (header == DefaultHeader) || (header == "#kairos-config") || (header == "#node-config") {
				return true
			}
		}
	}

	return false
}

// quoteDashedKeys turns a dotted path such as k3s-agent.enabled into
// ."k3s-agent".enabled so gojq reads the dash as part of the key and not as
// subtraction. Only bare segments made of [A-Za-z0-9_-] are quoted; a query
// that holds any other jq syntax (pipes, parens, quotes, spaces, operators)
// is returned unchanged.
func quoteDashedKeys(s string) string {
	if !strings.Contains(s, "-") {
		return s
	}
	for _, r := range s {
		if !isPlainKeyRune(r) && r != '.' && r != '[' && r != ']' && r != ':' {
			return s
		}
	}

	segments := strings.Split(s, ".")
	for i, seg := range segments {
		name, rest := seg, ""
		if idx := strings.IndexByte(seg, '['); idx >= 0 {
			name, rest = seg[:idx], seg[idx:]
		}
		if name == "" || !strings.Contains(name, "-") || strings.ContainsAny(name, "[]:") {
			continue
		}
		segments[i] = strconv.Quote(name) + rest
	}

	return strings.Join(segments, ".")
}

func isPlainKeyRune(r rune) bool {
	return r == '_' || r == '-' ||
		(r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')
}

func (c Config) Query(s string) (res string, err error) {
	s = fmt.Sprintf(".%s", quoteDashedKeys(s))

	var dat map[string]interface{}
	var dat1 map[string]interface{}

	yamlStr, err := c.String()
	if err != nil {
		panic(err)
	}
	// Marshall it so it removes the first line which cannot be parsed
	err = yaml.Unmarshal([]byte(yamlStr), &dat1)
	if err != nil {
		panic(err)
	}
	// Transform it to json so its parsed correctly by gojq
	b, err := json.Marshal(dat1)
	if err != nil {
		panic(err)
	}
	if err := json.Unmarshal(b, &dat); err != nil {
		panic(err)
	}
	// Adding some jq options to the query so the output does not include "null" if the value is empty
	// This is not a json parse feature but a string one, so we should return normal values not json specific ones
	query, err := gojq.Parse(s + " | if ( . | type) == \"null\" then empty else . end")
	if err != nil {
		return res, err
	}
	iter := query.Run(dat) // or query.RunWithContext
	for {
		v, ok := iter.Next()
		if !ok {
			break
		}
		if err, ok := v.(error); ok {
			return res, fmt.Errorf("failed parsing, error: %w", err)
		}

		dat, err := yaml.Marshal(v)
		if err != nil {
			break
		}
		res += string(dat)
	}
	return
}
