package hook

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	qr "github.com/kairos-io/go-nodepair/qrcode"
	"github.com/kairos-io/kairos/v4/agent/internal/bus"
	sdk "github.com/kairos-io/kairos/v4/sdk/bus"
	sdkConstants "github.com/kairos-io/kairos/v4/sdk/constants"
	"github.com/kairos-io/kairos/v4/sdk/machine"
	sdkConfig "github.com/kairos-io/kairos/v4/sdk/types/config"
	sdkSpec "github.com/kairos-io/kairos/v4/sdk/types/spec"
	"github.com/mudler/go-pluggable"
	"github.com/pterm/pterm"
)

// ResetPair waits, after a reset has pruned the node, for a replacement
// cloud-config handed over by a provider that recognises a token seeded before
// the reset.
//
// It runs only when that token is present on the kernel command line, so a
// reset asked for in any other way behaves exactly as it did before. It sits
// between CopyLogs and Lifecycle in FinishReset: the logs are already safe, and
// Lifecycle still performs whatever reboot or poweroff the reset asked for once
// the configuration has been written.
//
// Two decisions are worth knowing before changing this:
//
//   - There is no timeout. A node that has pruned its configuration and then
//     given up waiting is the worst state to leave it in, so it keeps asking and
//     a shell is handed to a tty for as long as it waits. An operator can always
//     intervene; nothing silently proceeds without a configuration.
//   - The seeded token is what binds the replacement configuration to this
//     machine. After a prune the node has no identity left to offer, so without
//     the token any party that could reach it could claim it.
type ResetPair struct{}

const (
	// resetPairTokenKey is the kernel command-line key carrying the seeded
	// token. It rides the command line rather than the filesystem because the
	// reset has just pruned persistent and OEM state, so nothing written there
	// survives to be read here.
	resetPairTokenKey = "kairos.reset.pair_token"

	// resetPairConfigPath is where the replacement configuration lands. The
	// 99 prefix keeps it last, so it wins over anything restored alongside it.
	resetPairConfigPath = "/oem/99_reset_pair.yaml"

	// resetPairRetry is how long to wait before asking again. The provider may
	// not be up yet, and an operator may still be carrying the token across the
	// room.
	resetPairRetry = 10 * time.Second
)

// Overridable for tests. Package-level variables follow the existing idiom in
// this package and in reset.go, where recoveryPartition is a variable so a test
// can stand in for a machine.
var (
	// resetPairRequest asks the bus once for a configuration. It returns an
	// empty string when nobody answered, which is not an error: no provider may
	// be listening yet.
	resetPairRequest = busResetPairRequest

	// resetPairGetty hands a shell to a tty while the node waits.
	resetPairGetty = func() {
		if svc, err := machine.Getty(1); err == nil {
			_ = svc.Start()
		}
	}

	// resetPairWrite installs the configuration the provider returned.
	resetPairWrite = writeResetPairConfig

	// resetPairSleep is the pause between attempts.
	resetPairSleep = func(d time.Duration) { time.Sleep(d) }
)

func (r ResetPair) Run(c sdkConfig.Config, _ sdkSpec.Spec) error {
	token, err := resetPairToken(c)
	if err != nil {
		return err
	}
	if token == "" {
		return nil
	}

	c.Logger.Infof("Reset is waiting to be paired with a replacement configuration")
	pterm.Info.Println("This node has been reset and is waiting for its configuration.")
	pterm.Info.Println("Pair with it using the token below. It will keep waiting until you do.")
	qr.Print(token)

	// A shell on a tty, so a node that nobody pairs with is still reachable by
	// whoever walks up to it.
	resetPairGetty()

	for {
		config, err := resetPairRequest(token)
		if err != nil {
			// A provider that errors may be mid-start, so say so and keep
			// waiting rather than leaving the node unconfigured.
			c.Logger.Warnf("Pairing attempt failed, will retry: %v", err)
		} else if config != "" {
			if err := resetPairWrite(config); err != nil {
				return fmt.Errorf("writing the paired configuration: %w", err)
			}
			c.Logger.Infof("Paired configuration written to %s", resetPairConfigPath)
			pterm.Success.Printf("Configuration received and written to %s\n", resetPairConfigPath)
			return nil
		}
		resetPairSleep(resetPairRetry)
	}
}

// resetPairToken reads the seeded token from the kernel command line. A missing
// /proc/cmdline is not an error: it is normal off a booted system and in a
// test, and it simply means there is nothing to wait for.
func resetPairToken(c sdkConfig.Config) (string, error) {
	raw, err := c.Fs.ReadFile("/proc/cmdline")
	if err != nil {
		if os.IsNotExist(err) {
			return "", nil
		}
		return "", fmt.Errorf("reading the kernel command line: %w", err)
	}
	return resetPairTokenFrom(string(raw)), nil
}

// resetPairTokenFrom picks the token out of a command line. An empty or
// valueless key yields no token, so a stray bare key cannot start an endless
// wait.
//
// The token must not contain whitespace. The kernel command line is split on
// it, so only the part before the first space would arrive here, and the node
// would then wait holding a token nobody will present.
func resetPairTokenFrom(cmdline string) string {
	for _, field := range strings.Fields(cmdline) {
		name, value, found := strings.Cut(field, "=")
		if !found || name != resetPairTokenKey {
			continue
		}
		return strings.Trim(value, `"'`)
	}
	return ""
}

// resetPairAnswer collects what providers answer to EventResetPair. The bus
// runs each listener on its own goroutine, so it is guarded by a mutex.
var resetPairAnswer struct {
	sync.Mutex
	bus    *bus.Bus // the bus the listener is registered on
	config string
	err    string
}

// busResetPairRequest publishes EventResetPair with the seeded token and
// returns whatever configuration a provider answered with.
func busResetPairRequest(token string) (string, error) {
	payload, err := json.Marshal(sdk.ResetPairPayload{Token: token})
	if err != nil {
		return "", fmt.Errorf("encoding the pairing request: %w", err)
	}

	resetPairAnswer.Lock()
	// The bus never drops a listener, so one registered per attempt would pile
	// up for as long as the node waits, and print a warning at each attempt
	// after the tenth.
	if resetPairAnswer.bus != bus.Manager {
		bus.Manager.Response(sdk.EventResetPair, recordResetPairAnswer)
		resetPairAnswer.bus = bus.Manager
	}
	resetPairAnswer.config, resetPairAnswer.err = "", ""
	resetPairAnswer.Unlock()

	if _, err := bus.Manager.Publish(sdk.EventResetPair, string(payload)); err != nil {
		return "", fmt.Errorf("publishing the pairing request: %w", err)
	}

	resetPairAnswer.Lock()
	defer resetPairAnswer.Unlock()
	if resetPairAnswer.err != "" {
		return "", fmt.Errorf("%s", resetPairAnswer.err)
	}
	return resetPairAnswer.config, nil
}

// recordResetPairAnswer keeps a provider's answer. An empty answer is not kept,
// so a provider with nothing to say does not erase another's configuration.
func recordResetPairAnswer(_ *pluggable.Plugin, resp *pluggable.EventResponse) {
	resetPairAnswer.Lock()
	defer resetPairAnswer.Unlock()
	if resp.Error != "" {
		resetPairAnswer.err = resp.Error
		return
	}
	if resp.Data != "" {
		resetPairAnswer.config = resp.Data
	}
}

// writeResetPairConfig installs the configuration on the OEM partition.
//
// This mirrors writeOEMCloudConfig in the phonehome package, deliberately and
// including the mount: OEM may have been unmounted by the reset that just ran.
// It does not validate the contents, which matches that path. If a third caller
// appears, the three should share one helper.
func writeResetPairConfig(content string) error {
	content = withCloudConfigHeader(content)

	if err := os.MkdirAll("/oem", 0750); err != nil {
		// Best effort: if /oem is already there this is fine, and any real
		// problem surfaces from the mount or the write below.
		pterm.Warning.Printfln("mkdir /oem: %v", err)
	}
	// Expected to fail, and ignored, when /oem is already mounted.
	_ = machine.Mount(sdkConstants.OEMLabel, "/oem")

	return os.WriteFile(resetPairConfigPath, []byte(content), 0600)
}

// withCloudConfigHeader prefixes the cloud-config header when the provider did
// not send one, so a configuration that is otherwise valid is not ignored at
// boot for the sake of a missing first line.
func withCloudConfigHeader(content string) string {
	if strings.HasPrefix(strings.TrimSpace(content), "#cloud-config") {
		return content
	}
	return "#cloud-config\n" + content
}
