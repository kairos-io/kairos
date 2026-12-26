package hook

import (
	"bytes"
	"errors"
	"testing"
	"time"

	"github.com/kairos-io/kairos/v4/agent/internal/bus"
	sdk "github.com/kairos-io/kairos/v4/sdk/bus"
	sdkConfig "github.com/kairos-io/kairos/v4/sdk/types/config"
	sdkLogger "github.com/kairos-io/kairos/v4/sdk/types/logger"
	sdkSpec "github.com/kairos-io/kairos/v4/sdk/types/spec"
	"github.com/mudler/go-pluggable"
	"github.com/twpayne/go-vfs/v5/vfst"
)

// resetPairConfig builds a config whose filesystem carries the given
// /proc/cmdline. An empty cmdline means the file is absent, which is what a
// test and an unbooted system both look like.
func resetPairConfig(t *testing.T, cmdline string) sdkConfig.Config {
	t.Helper()
	files := map[string]interface{}{}
	if cmdline != "" {
		files["/proc/cmdline"] = cmdline
	}
	fs, cleanup, err := vfst.NewTestFS(files)
	if err != nil {
		t.Fatalf("building the test filesystem: %v", err)
	}
	t.Cleanup(cleanup)
	return sdkConfig.Config{
		Fs:     fs,
		Logger: sdkLogger.NewBufferLogger(&bytes.Buffer{}),
	}
}

// stubResetPair replaces every seam the hook reaches the outside world
// through, and restores them when the test ends.
func stubResetPair(t *testing.T, request func(string) (string, error)) *[]string {
	t.Helper()
	written := []string{}

	origRequest, origGetty, origWrite, origSleep := resetPairRequest, resetPairGetty, resetPairWrite, resetPairSleep
	t.Cleanup(func() {
		resetPairRequest, resetPairGetty, resetPairWrite, resetPairSleep = origRequest, origGetty, origWrite, origSleep
	})

	resetPairRequest = request
	resetPairGetty = func() {}
	resetPairWrite = func(content string) error {
		written = append(written, content)
		return nil
	}
	resetPairSleep = func(time.Duration) {}

	return &written
}

// A reset that was not asked to wait must behave exactly as it did before, so
// the hook has to be inert without a token and must not reach the bus at all.
func TestResetPairWithoutATokenIsInert(t *testing.T) {
	for _, tc := range []struct {
		name    string
		cmdline string
	}{
		{"no cmdline at all", ""},
		{"cmdline without the key", "root=LABEL=COS_STATE console=tty1"},
		{"the key present but valueless", "root=LABEL=COS_STATE kairos.reset.pair_token"},
		{"the key present but empty", "kairos.reset.pair_token="},
	} {
		t.Run(tc.name, func(t *testing.T) {
			asked := 0
			written := stubResetPair(t, func(string) (string, error) {
				asked++
				return "#cloud-config\n", nil
			})

			if err := (ResetPair{}).Run(resetPairConfig(t, tc.cmdline), sdkSpec.Spec(nil)); err != nil {
				t.Fatalf("Run: %v", err)
			}
			if asked != 0 {
				t.Errorf("asked the bus %d times, want 0: without a token nothing should be requested", asked)
			}
			if len(*written) != 0 {
				t.Errorf("wrote %d configurations, want 0", len(*written))
			}
		})
	}
}

// The ordinary path: a token was seeded, a provider answers, the configuration
// is installed and the hook returns so Lifecycle can reboot.
func TestResetPairWritesTheConfigurationItReceives(t *testing.T) {
	written := stubResetPair(t, func(token string) (string, error) {
		if token != "s3cret" {
			t.Errorf("provider was given token %q, want %q", token, "s3cret")
		}
		return "stages:\n  boot:\n    - name: test\n", nil
	})

	cfg := resetPairConfig(t, "root=LABEL=COS_STATE kairos.reset.pair_token=s3cret quiet")
	if err := (ResetPair{}).Run(cfg, sdkSpec.Spec(nil)); err != nil {
		t.Fatalf("Run: %v", err)
	}

	if len(*written) != 1 {
		t.Fatalf("wrote %d configurations, want 1", len(*written))
	}
	if got := (*written)[0]; got != "stages:\n  boot:\n    - name: test\n" {
		t.Errorf("wrote %q, want the provider's configuration verbatim", got)
	}
}

// The decision this pins: there is no timeout. A node that pruned its
// configuration keeps asking rather than carrying on without one, so an
// unanswered attempt must not end the wait or return.
func TestResetPairKeepsWaitingUntilAnswered(t *testing.T) {
	asked := 0
	written := stubResetPair(t, func(string) (string, error) {
		asked++
		if asked < 4 {
			return "", nil // nobody is listening yet
		}
		return "#cloud-config\n", nil
	})

	cfg := resetPairConfig(t, "kairos.reset.pair_token=wait-for-me")
	if err := (ResetPair{}).Run(cfg, sdkSpec.Spec(nil)); err != nil {
		t.Fatalf("Run: %v", err)
	}

	if asked != 4 {
		t.Errorf("asked %d times, want 4: an unanswered attempt must not end the wait", asked)
	}
	if len(*written) != 1 {
		t.Errorf("wrote %d configurations, want 1", len(*written))
	}
}

// A provider that is still starting up errors rather than answering. That must
// not strand the node either.
func TestResetPairRetriesAfterAProviderError(t *testing.T) {
	asked := 0
	written := stubResetPair(t, func(string) (string, error) {
		asked++
		if asked == 1 {
			return "", errors.New("provider not ready")
		}
		return "#cloud-config\n", nil
	})

	cfg := resetPairConfig(t, "kairos.reset.pair_token=retry-me")
	if err := (ResetPair{}).Run(cfg, sdkSpec.Spec(nil)); err != nil {
		t.Fatalf("Run: %v", err)
	}

	if asked != 2 {
		t.Errorf("asked %d times, want 2: an erroring provider must be retried", asked)
	}
	if len(*written) != 1 {
		t.Errorf("wrote %d configurations, want 1", len(*written))
	}
}

// A write that fails is the one case where the hook gives up, because the
// configuration cannot be installed and silently rebooting would lose it.
func TestResetPairFailsWhenTheWriteFails(t *testing.T) {
	stubResetPair(t, func(string) (string, error) { return "#cloud-config\n", nil })
	resetPairWrite = func(string) error { return errors.New("read-only filesystem") }

	cfg := resetPairConfig(t, "kairos.reset.pair_token=boom")
	err := (ResetPair{}).Run(cfg, sdkSpec.Spec(nil))
	if err == nil {
		t.Fatal("Run returned nil, want the write error to surface")
	}
	if !bytes.Contains([]byte(err.Error()), []byte("read-only filesystem")) {
		t.Errorf("error %q does not name the cause", err)
	}
}

// A shell has to be available while the node waits, which is the other half of
// the no-timeout decision: nobody should need to reboot a waiting node to get
// at it.
func TestResetPairHandsOutAShellBeforeWaiting(t *testing.T) {
	gettyBefore := false
	stubResetPair(t, func(string) (string, error) {
		return "#cloud-config\n", nil
	})
	resetPairGetty = func() { gettyBefore = true }

	cfg := resetPairConfig(t, "kairos.reset.pair_token=shell-me")
	if err := (ResetPair{}).Run(cfg, sdkSpec.Spec(nil)); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !gettyBefore {
		t.Error("no shell was handed to a tty while waiting")
	}
}

// The node asks every ten seconds for as long as it waits, and the bus keeps
// every listener it is given.
func TestResetPairRequestListensOnce(t *testing.T) {
	ev, err := pluggable.NewEvent(sdk.EventResetPair, nil)
	if err != nil {
		t.Fatalf("NewEvent: %v", err)
	}
	results := string(ev.ResponseEventName("results"))
	before := bus.Manager.Bus.GetListenerCount(results)

	for i := 0; i < 12; i++ {
		if _, err := busResetPairRequest("listen-once"); err != nil {
			t.Fatalf("attempt %d: %v", i+1, err)
		}
	}

	if got := bus.Manager.Bus.GetListenerCount(results); got > before+1 {
		t.Errorf("%d listeners after 12 attempts, want at most %d", got, before+1)
	}
}

func TestResetPairAnswerKeepsAConfigurationOverAnEmptyAnswer(t *testing.T) {
	resetPairAnswer.Lock()
	resetPairAnswer.config, resetPairAnswer.err = "", ""
	resetPairAnswer.Unlock()

	recordResetPairAnswer(nil, &pluggable.EventResponse{Data: "#cloud-config\n"})
	recordResetPairAnswer(nil, &pluggable.EventResponse{})

	resetPairAnswer.Lock()
	defer resetPairAnswer.Unlock()
	if resetPairAnswer.config != "#cloud-config\n" {
		t.Errorf("config is %q, want the first provider's configuration", resetPairAnswer.config)
	}
}

func TestResetPairTokenFrom(t *testing.T) {
	for _, tc := range []struct {
		name    string
		cmdline string
		want    string
	}{
		{"absent", "root=LABEL=COS_STATE quiet", ""},
		{"plain", "kairos.reset.pair_token=abc123", "abc123"},
		{"among others", "quiet kairos.reset.pair_token=abc123 console=tty1", "abc123"},
		{"double quoted", `kairos.reset.pair_token="abc123"`, "abc123"},
		{"single quoted", "kairos.reset.pair_token='abc123'", "abc123"},
		// A token cannot contain whitespace: the kernel command line is split on
		// it, so only the first part would ever arrive. Pinned so the truncation
		// is a known limitation rather than a surprise.
		{"whitespace truncates, by design", `kairos.reset.pair_token="abc 123"`, "abc"},
		{"valueless", "kairos.reset.pair_token", ""},
		{"a key that merely starts the same", "kairos.reset.pair_token_other=abc", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := resetPairTokenFrom(tc.cmdline); got != tc.want {
				t.Errorf("resetPairTokenFrom(%q) = %q, want %q", tc.cmdline, got, tc.want)
			}
		})
	}
}

func TestWithCloudConfigHeader(t *testing.T) {
	if got := withCloudConfigHeader("stages: {}\n"); got != "#cloud-config\nstages: {}\n" {
		t.Errorf("header not added: %q", got)
	}
	already := "#cloud-config\nstages: {}\n"
	if got := withCloudConfigHeader(already); got != already {
		t.Errorf("header added twice: %q", got)
	}
	if got := withCloudConfigHeader("\n  #cloud-config\nstages: {}\n"); got != "\n  #cloud-config\nstages: {}\n" {
		t.Errorf("leading whitespace should not hide an existing header: %q", got)
	}
}
