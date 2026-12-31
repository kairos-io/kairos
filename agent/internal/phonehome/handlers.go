package phonehome

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/distribution/reference"
	"github.com/kairos-io/kairos/v4/agent/pkg/action"
	"github.com/kairos-io/kairos/v4/agent/pkg/constants"
	kairoshttp "github.com/kairos-io/kairos/v4/agent/pkg/implementations/http"
	"github.com/kairos-io/kairos/v4/agent/pkg/implementations/spec"
	"github.com/kairos-io/kairos/v4/agent/pkg/utils/partitions"
	sdkConstants "github.com/kairos-io/kairos/v4/sdk/constants"
	"github.com/kairos-io/kairos/v4/sdk/machine"
	sdkConfig "github.com/kairos-io/kairos/v4/sdk/types/config"
	"github.com/kairos-io/kairos/v4/sdk/types/images"
)

// Command names the fleet server can send. This is the wire vocabulary of
// CommandData.Command and of Config.AllowedCommands, so it has to stay in step
// with the server and with AuroraBoot's command cards.
const (
	commandExec             = "exec"
	commandUpgrade          = "upgrade"
	commandUpgradeRecovery  = "upgrade-recovery"
	commandReset            = "reset"
	commandApplyCloudConfig = "apply-cloud-config"
	commandReboot           = "reboot"
	commandUnregister       = "unregister"
	commandExtension        = "extension"
)

// Keys of CommandData.Args, the other half of the same wire vocabulary.
const (
	argCommand    = "command"
	argSource     = "source"
	argRecovery   = "recovery"
	argExtensions = "extensions"
	argConfig     = "config"
	argResetOEM   = "reset-oem"

	// argTrue is how a true boolean reaches us: Args is a map[string]string,
	// so booleans travel as text.
	argTrue = "true"
)

var selectBootEntry = action.SelectBootEntry
var rebootScheduler = scheduleReboot

// createArtifactTempFile creates the file an artifact image is downloaded
// into. It lives on the persistent partition: /tmp is a tmpfs sized from RAM,
// and an image can be larger than it.
func createArtifactTempFile(config *sdkConfig.Config, artifactID string) (*os.File, error) {
	if config == nil {
		return nil, fmt.Errorf("cannot look up the persistent partition")
	}
	mountPoint, err := persistentMountPoint(config)
	if err != nil {
		return nil, err
	}

	tempDir := filepath.Join(mountPoint, "tmp")
	if err := os.MkdirAll(tempDir, 0750); err != nil {
		return nil, fmt.Errorf("creating persistent temporary directory: %w", err)
	}
	return os.CreateTemp(tempDir, fmt.Sprintf("phonehome-upgrade-%s-*.tar", artifactID))
}

// persistentMountPoint returns where COS_PERSISTENT is mounted on the running
// system: /usr/local, where immucore mounts it. constants.PersistentDir is
// only where the agent mounts the partition itself during install and upgrade
// hooks, and nothing is mounted there while the system runs. The lookup is
// the one NewUpgradeSpec makes: the plain partition first, then an unlocked
// encrypted one through device-mapper.
func persistentMountPoint(config *sdkConfig.Config) (string, error) {
	parts, err := partitions.GetAllPartitions(&config.Logger)
	if err != nil {
		return "", fmt.Errorf("listing partitions: %w", err)
	}
	part := spec.GetPartitionByNameOrLabel("", sdkConstants.PersistentLabel, parts)
	if part == nil && config.Fs != nil {
		part = partitions.GetPartitionViaDM(config.Fs, sdkConstants.PersistentLabel)
	}
	if part == nil {
		return "", fmt.Errorf("no persistent partition (%s) found", sdkConstants.PersistentLabel)
	}
	if part.MountPoint == "" {
		return "", fmt.Errorf("persistent partition %s is not mounted", sdkConstants.PersistentLabel)
	}
	return part.MountPoint, nil
}

// DefaultCommandHandler returns a CommandHandler that handles all phone-home commands.
// The serverURL and apiKey are needed to download artifact images for upgrades.
//
// isAllowed gates execution: a command is only dispatched if isAllowed(cmd.Command)
// returns true. This exists because a rogue/DNS-hijacked server could otherwise
// drive arbitrary `exec`, `reset`, or `apply-cloud-config` on the node. Destructive
// commands are opt-in per Config.AllowedCommands. If isAllowed is nil, every command
// is denied (safer default than allowing everything when the caller forgets to wire
// the policy through).
//
// stop is invoked after a successful `unregister` teardown so the long-lived
// phonehome Run loop stops reconnecting. It is nil-safe (nil => no self-exit,
// useful for tests and one-shot handler drivers); in production the Client
// passes its own Stop method in.
func DefaultCommandHandler(serverURL string, apiKey func() string, isAllowed func(string) bool, stop func(), systemConfig *sdkConfig.Config, phonehomeConfig ...*Config) CommandHandler {
	retries, retryInterval := artifactDownloadRetrySettings(nil)
	requireDigest := false
	if len(phonehomeConfig) > 0 {
		retries, retryInterval = artifactDownloadRetrySettings(phonehomeConfig[0])
		requireDigest = phonehomeConfig[0] != nil && phonehomeConfig[0].RequireDigest
	}

	return func(cmd CommandData) (string, error) {
		if isAllowed == nil || !isAllowed(cmd.Command) {
			return "", fmt.Errorf("command %q is not permitted by the phonehome policy; add it to phonehome.allowed_commands in cloud-config to opt in", cmd.Command)
		}

		ctx := context.Background()

		switch cmd.Command {
		case commandExec:
			cmdStr, ok := cmd.Args[argCommand]
			if !ok {
				return "", fmt.Errorf("exec command requires 'command' arg")
			}
			// Arbitrary shell is opt-in via phonehome.allowed_commands (see gate above).
			out, err := exec.CommandContext(ctx, "sh", "-c", cmdStr).CombinedOutput() //nosec G204 -- gated by Config.AllowedCommands policy
			return string(out), err

		case commandUpgrade, commandUpgradeRecovery:
			if requireDigest {
				if err := checkPinnedByDigest(cmd.Args[argSource]); err != nil {
					return "", err
				}
			}
			return handleUpgrade(ctx, cmd, serverURL, apiKey(), systemConfig, retries, retryInterval, isAllowed)

		case commandReset:
			return handleReset(cmd, systemConfig)

		case commandApplyCloudConfig:
			return handleApplyCloudConfig(cmd)

		case commandReboot:
			return handleReboot()

		case commandUnregister:
			return handleUnregister(stop)

		case commandExtension:
			return handleExtension(ctx, cmd)

		default:
			return "", fmt.Errorf("unknown command: %s", cmd.Command)
		}
	}
}

// checkPinnedByDigest accepts an upgrade source only when it is an OCI image
// named by digest, read the way kairos-agent upgrade will read it.
func checkPinnedByDigest(source string) error {
	refuse := fmt.Errorf("phonehome.require_digest is set, and the upgrade source %q is not an image named by digest (oci:<image>@sha256:<digest>)", source)
	if source == "" || strings.HasPrefix(source, "artifact:") {
		return refuse
	}
	src, err := images.NewSrcFromURI(source)
	if err != nil || !src.IsDocker() {
		return refuse
	}
	named, err := reference.ParseNormalizedNamed(src.Value())
	if err != nil {
		return refuse
	}
	if _, ok := named.(reference.Canonical); !ok {
		return refuse
	}
	return nil
}

func artifactDownloadRetrySettings(config *Config) (int, time.Duration) {
	if config == nil {
		return DefaultArtifactDownloadRetries, DefaultArtifactDownloadRetryInterval
	}
	retries := config.ArtifactDownloadRetries
	if retries <= 0 {
		retries = DefaultArtifactDownloadRetries
	}
	interval := config.ArtifactDownloadRetryInterval
	if interval <= 0 {
		interval = DefaultArtifactDownloadRetryInterval
	}
	if interval > MaxArtifactDownloadRetryInterval {
		interval = MaxArtifactDownloadRetryInterval
	}
	return retries, interval
}

// handleUnregister runs the on-host phone-home teardown from inside the
// running service and then schedules the Run loop to exit.
//
// Crucially, this passes stopService=false to Uninstall: the handler IS the
// service process, so `systemctl stop kairos-agent-phonehome` would SIGTERM
// it mid-call and the "Completed" WebSocket status would never be written.
// Instead we remove the unit file, daemon-reload, clean up the state on
// disk, and then after the summary is sent the client stops itself via
// Client.Stop(). The 500 ms delay gives the Completed write time to flush
// through the WS and the TCP buffers before we tear down the client.
func handleUnregister(stop func()) (string, error) {
	summary, err := Uninstall(false)
	if stop != nil {
		time.AfterFunc(500*time.Millisecond, stop)
	}
	if err != nil {
		return summary, err
	}
	return summary, nil
}

// handleUpgrade downloads the image (if artifact-based) and runs kairos-agent upgrade.
//
// isAllowed is the same policy predicate the dispatcher applied to cmd.Command.
// It is consulted a second time here because an upgrade carrying an
// `extensions` argument performs the work of the separately named `extension`
// command, which is not one of the safe defaults.
func handleUpgrade(ctx context.Context, cmd CommandData, serverURL string, apiKey string, systemConfig *sdkConfig.Config, retries int, retryInterval time.Duration, isAllowed func(string) bool) (string, error) {
	source := cmd.Args[argSource]
	if source == "" {
		return "", fmt.Errorf("upgrade requires 'source' arg")
	}

	// Read and vet the bundle before anything is downloaded, so a command that
	// is going to be refused costs the node no network and no disk.
	bundled, err := parseBundledExtensions(cmd.Args[argExtensions])
	if err != nil {
		return "", err
	}
	// Installing an extension ships code to the node, which is why `extension`
	// is opt-in rather than one of the safe defaults. Riding along with an
	// upgrade does not change what it does, so it needs the same grant.
	// Without this, the default policy, which permits `upgrade`, installs and
	// enables whatever extension the server names.
	if len(bundled) > 0 && (isAllowed == nil || !isAllowed(commandExtension)) {
		return "", fmt.Errorf("this %s carries bundled extensions, and command %q is not permitted by the phonehome policy; add it to phonehome.allowed_commands in cloud-config to opt in", cmd.Command, commandExtension)
	}

	// If source is "artifact:<id>", download the container image tar from the server.
	if strings.HasPrefix(source, "artifact:") {
		artifactID := strings.TrimPrefix(source, "artifact:")
		// Artifact IDs come from the management server — constrain to a safe
		// character set so they can't poison the temporary filename or URL path.
		if !isSafeArtifactID(artifactID) {
			return "", fmt.Errorf("invalid artifact id %q", artifactID)
		}

		tarPath, err := downloadArtifact(ctx, serverURL, apiKey, artifactID, systemConfig, retries, retryInterval)
		if err != nil {
			return "", err
		}
		defer func() { _ = os.Remove(tarPath) }()

		source = "ocifile:" + tarPath
	} else if !strings.Contains(source, ":") {
		source = "oci:" + source
	}

	recovery := isRecoveryUpgrade(cmd)

	args := []string{"upgrade", "--source", source}
	if recovery {
		args = append(args, "--recovery")
	}

	// Install bundled extensions before the OS upgrade. Each install overwrites
	// the .raw in place, so retrying the same compound command after a partial
	// failure is safe.
	scope := constants.BootActive
	if recovery {
		scope = constants.BootRecovery
	}
	for _, e := range bundled {
		if err := installBundledExtension(ctx, e, scope); err != nil {
			// Do not start the OS upgrade if any extension failed.
			return "", err
		}
	}

	// Use background context — upgrade must NOT be killed if WS disconnects
	Logger.Infof("running: kairos-agent %s", strings.Join(args, " "))
	out, err := execCommand("kairos-agent", args...).CombinedOutput() //nosec G204 -- args is a fixed set built from validated CommandData fields
	if err != nil {
		Logger.Errorf("kairos-agent upgrade exit: err=%v output=%s", err, string(out))
		return string(out), err
	}
	Logger.Infof("kairos-agent upgrade completed: %s", string(out))

	// Reboot after successful upgrade so the new image takes effect. A recovery
	// upgrade does not touch the running system, so it needs no reboot.
	if recovery {
		return string(out) + "\nRecovery image upgraded. No reboot needed.", nil
	}

	rebootScheduler()

	return string(out) + "\nUpgrade complete. Rebooting in 10s...", nil
}

// isRecoveryUpgrade reports whether an upgrade command targets the recovery
// image. Two encodings reach us: the dedicated `upgrade-recovery` command, and
// an `upgrade` carrying `recovery: "true"`. Every decision that follows from
// the answer has to read it from here, or the two encodings behave differently.
func isRecoveryUpgrade(cmd CommandData) bool {
	return cmd.Command == commandUpgradeRecovery || cmd.Args[argRecovery] == argTrue
}

func downloadArtifact(ctx context.Context, serverURL, apiKey, artifactID string, systemConfig *sdkConfig.Config, retries int, retryInterval time.Duration) (string, error) {
	// The node API key travels in the Authorization header, never in the query
	// string: the server accepts a node credential from the header only, since a
	// key in a URL leaks through access logs, proxies and Referer headers.
	imageURL := fmt.Sprintf("%s/api/v1/artifacts/%s/image",
		strings.TrimRight(serverURL, "/"), artifactID)
	attempts := retries + 1
	if attempts < 1 {
		attempts = 1
	}

	var finalErr error
	backoff := retryInterval
	for attempt := 1; attempt <= attempts; attempt++ {
		tarPath, transient, err := downloadArtifactAttempt(ctx, imageURL, apiKey, artifactID, systemConfig)
		if err == nil {
			return tarPath, nil
		}
		finalErr = err
		if !transient {
			return "", fmt.Errorf("downloading artifact image: %w", err)
		}
		if attempt == attempts {
			break
		}

		Logger.Warnf("artifact download attempt %d/%d failed: %v; retrying in %s", attempt, attempts, err, backoff)
		timer := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			if !timer.Stop() {
				<-timer.C
			}
			return "", fmt.Errorf("downloading artifact image: %w", ctx.Err())
		case <-timer.C:
		}
		if backoff >= MaxArtifactDownloadRetryInterval/2 {
			backoff = MaxArtifactDownloadRetryInterval
		} else {
			backoff *= 2
		}
	}

	return "", fmt.Errorf("downloading artifact image after %d attempts: %w", attempts, finalErr)
}

// artifactDownloadStallTimeout bounds every phase of an artifact download:
// connecting, the response headers, and each wait for more body bytes. A
// stalled server then fails the attempt, so the retries run and the command
// ends instead of staying Running. Specs shorten it.
var artifactDownloadStallTimeout = time.Second * constants.HTTPTimeout

func downloadArtifactAttempt(ctx context.Context, imageURL, apiKey, artifactID string, systemConfig *sdkConfig.Config) (string, bool, error) {
	// serverURL is operator-configured via cloud-config, not user input.
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, imageURL, nil) //nosec G107 -- URL derived from operator cloud-config
	if err != nil {
		return "", false, fmt.Errorf("building request: %w", err)
	}
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	client := kairoshttp.NewStallClient(artifactDownloadStallTimeout)
	defer client.CloseIdleConnections()
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return "", false, ctx.Err()
		}
		var networkErr *url.Error
		if errors.As(err, &networkErr) {
			err = networkErr.Err
		}
		return "", true, fmt.Errorf("request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return "", resp.StatusCode >= http.StatusInternalServerError, fmt.Errorf("HTTP %d", resp.StatusCode)
	}

	f, err := createArtifactTempFile(systemConfig, artifactID)
	if err != nil {
		return "", false, fmt.Errorf("creating tar file: %w", err)
	}
	tarPath := f.Name()
	if _, err = io.Copy(f, resp.Body); err != nil {
		_ = f.Close()
		_ = os.Remove(tarPath)
		return "", isTransientDownloadError(err), fmt.Errorf("writing tar file: %w", err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tarPath)
		return "", false, fmt.Errorf("closing tar file: %w", err)
	}
	return tarPath, false, nil
}

func isTransientDownloadError(err error) bool {
	if errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}
	var networkErr net.Error
	return errors.As(err, &networkErr)
}

// handleReset selects the automatic state-reset boot entry and reboots. Reset
// itself cannot run from the active system; the statereset entry performs it on
// the next boot and then returns the node to the active entry.
func handleReset(cmd CommandData, systemConfig *sdkConfig.Config) (string, error) {
	for _, argument := range []string{argResetOEM, argConfig} {
		if _, ok := cmd.Args[argument]; ok {
			return "", fmt.Errorf("reset argument %q is not supported by automatic state reset", argument)
		}
	}
	if systemConfig == nil {
		return "", fmt.Errorf("reset requires the scanned system configuration")
	}
	if err := selectBootEntry(systemConfig, constants.StateResetImgName); err != nil {
		return "", fmt.Errorf("selecting automatic state-reset boot entry: %w", err)
	}

	rebootScheduler()
	return "Automatic state reset selected. Rebooting in 10s...", nil
}

// handleApplyCloudConfig writes a cloud-config file to the OEM partition.
func handleApplyCloudConfig(cmd CommandData) (string, error) {
	cfg := cmd.Args[argConfig]
	if cfg == "" {
		return "", fmt.Errorf("apply-cloud-config requires 'config' arg")
	}

	if err := writeOEMCloudConfig(cfg); err != nil {
		return "", err
	}

	return "Cloud config written to /oem/99_phonehome_remote.yaml. Reboot to apply.", nil
}

// handleReboot schedules a system reboot.
func handleReboot() (string, error) {
	rebootScheduler()
	return "Rebooting in 10s...", nil
}

// writeOEMCloudConfig ensures OEM is mounted and writes a cloud-config file.
func writeOEMCloudConfig(content string) error {
	// Ensure #cloud-config header
	if !strings.HasPrefix(strings.TrimSpace(content), "#cloud-config") {
		content = "#cloud-config\n" + content
	}

	// Ensure /oem is mounted (it may have been unmounted during reset).
	// MkdirAll is best-effort: if /oem already exists we proceed; any other
	// failure will surface from the mount attempt or WriteFile below.
	if err := os.MkdirAll("/oem", 0750); err != nil {
		Logger.Warnf("mkdir /oem: %v", err)
	}
	// Best-effort mount. The error is expected and ignored when /oem is
	// already mounted.
	_ = machine.Mount(sdkConstants.OEMLabel, "/oem")

	return os.WriteFile("/oem/99_phonehome_remote.yaml", []byte(content), 0600)
}

// scheduleReboot syncs filesystems and reboots after a short delay.
func scheduleReboot() {
	go func() {
		// Best-effort flush then reboot — we're going down either way.
		_ = exec.Command("sync").Run() //nosec G204 -- fixed command
		time.Sleep(10 * time.Second)
		_ = exec.Command("reboot").Run() //nosec G204 -- fixed command
	}()
}

// isSafeArtifactID whitelists characters acceptable inside an artifact
// identifier: alphanumeric, dash, underscore, dot. This prevents the ID from
// containing path separators or shell metacharacters when it is interpolated
// into /tmp paths and request URLs.
func isSafeArtifactID(id string) bool {
	if id == "" {
		return false
	}
	for _, r := range id {
		switch {
		case r >= 'a' && r <= 'z':
		case r >= 'A' && r <= 'Z':
		case r >= '0' && r <= '9':
		case r == '-' || r == '_' || r == '.':
		default:
			return false
		}
	}
	return true
}
