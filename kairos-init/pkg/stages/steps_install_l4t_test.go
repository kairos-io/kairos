package stages

import (
	"strings"
	"testing"

	"github.com/kairos-io/kairos/v4/kairos-init/pkg/config"
	"github.com/kairos-io/kairos/v4/kairos-init/pkg/values"
	"github.com/kairos-io/kairos/v4/sdk/types/logger"
)

func TestL4TRepoDist(t *testing.T) {
	for in, want := range map[string]string{
		"39.2.1": "39.2",
		"39.2":   "39.2",
		"36.4.3": "36.4",
		"36.4":   "36.4",
		"36":     "36",
	} {
		if got := l4tRepoDist(in); got != want {
			t.Errorf("l4tRepoDist(%q) = %q, want %q", in, got, want)
		}
	}
}

// NVIDIA publishes the Thor apt dists as r39.2, not r39.2.1, so a release with
// a patch number must not end up in the sources.list lines.
func TestThorAptSourcesUseMajorMinorDist(t *testing.T) {
	old := config.DefaultConfig.Model
	config.DefaultConfig.Model = string(values.Thor)
	t.Cleanup(func() { config.DefaultConfig.Model = old })
	t.Setenv("L4T_VERSION", "39.2.1")

	st, err := GetInstallStage(
		values.System{Distro: values.Ubuntu, Family: values.DebianFamily, Arch: values.ArchARM64, Version: "24.04"},
		logger.NewKairosLogger("test", "fatal", true),
	)
	if err != nil {
		t.Fatalf("GetInstallStage: %v", err)
	}

	found := map[string]bool{}
	for _, stage := range st {
		for _, c := range stage.Commands {
			if !strings.Contains(c, "repo.download.nvidia.com/jetson/") {
				continue
			}
			if strings.Contains(c, "r39.2.1") {
				t.Errorf("sources line uses a dist NVIDIA does not publish: %s", c)
			}
			for _, repo := range []string{"common", "som"} {
				if strings.Contains(c, "jetson/"+repo+" r39.2 main") {
					found[repo] = true
				}
			}
		}
	}
	for _, repo := range []string{"common", "som"} {
		if !found[repo] {
			t.Errorf("no sources line for jetson/%s r39.2", repo)
		}
	}
}
