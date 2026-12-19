package cmd

import (
	"strings"
	"testing"

	"github.com/kairos-io/kairos/v4/sdk/state"
)

func TestUpgradeRefusal(t *testing.T) {
	for _, ok := range []state.Boot{state.Active, state.Passive, state.Recovery, state.AutoReset} {
		if err := upgradeRefusal(ok); err != nil {
			t.Errorf("upgradeRefusal(%q) = %v, want nil", ok, err)
		}
	}
	for _, bad := range []state.Boot{state.LiveCD, state.Unknown} {
		err := upgradeRefusal(bad)
		if err == nil || !strings.Contains(err.Error(), "live media/unknown boot state") {
			t.Errorf("upgradeRefusal(%q) = %v, want the live media refusal", bad, err)
		}
	}
	// A microvm guest has no installed system either, and says so in its own
	// words: "live media" would send the reader looking for an ISO.
	err := upgradeRefusal(state.MicroVM)
	if err == nil || !strings.Contains(err.Error(), "microvm guest") {
		t.Errorf("upgradeRefusal(%q) = %v, want the microvm refusal", state.MicroVM, err)
	}
}
