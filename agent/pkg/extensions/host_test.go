package extensions_test

import (
	"strings"
	"testing"

	installer "github.com/kairos-io/kairos/v4/agent/pkg/extensions"
	sdkextensions "github.com/kairos-io/kairos/v4/sdk/extensions"
	extensiontypes "github.com/kairos-io/kairos/v4/sdk/types/extensions"
)

func TestHostFromRelease(t *testing.T) {
	tests := []struct {
		name      string
		kernel    string
		osRelease string
		want      sdkextensions.Host
	}{
		{
			name:      "hadron",
			kernel:    "7.3.7-hadron\n",
			osRelease: "NAME=\"Hadron Linux\"\nID=hadron\nBUILD_ID=rolling\nVERSION_ID=\"v0.8.2\"\n",
			want:      sdkextensions.Host{Kernel: "7.3.7-hadron", Hadron: "v0.8.2"},
		},
		{
			name:      "derived from hadron",
			kernel:    "7.3.7",
			osRelease: "ID=custom\nID_LIKE=\"hadron\"\nVERSION_ID=0.8.2\n",
			want:      sdkextensions.Host{Kernel: "7.3.7", Hadron: "0.8.2"},
		},
		{
			name:      "id in capitals",
			kernel:    "7.3.7-hadron",
			osRelease: "ID=Hadron\nVERSION_ID=v0.8.2\n",
			want:      sdkextensions.Host{Kernel: "7.3.7-hadron", Hadron: "v0.8.2"},
		},
		{
			name:      "hadron without a version",
			kernel:    "7.3.7-hadron",
			osRelease: "ID=hadron\n",
			want:      sdkextensions.Host{Kernel: "7.3.7-hadron"},
		},
		{
			name:      "another distribution filters nothing",
			kernel:    "6.8.0-45-generic",
			osRelease: "ID=ubuntu\nVERSION_ID=\"24.04\"\n",
			want:      sdkextensions.Host{},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := installer.HostFromRelease(tt.kernel, strings.NewReader(tt.osRelease))
			if got != tt.want {
				t.Fatalf("HostFromRelease() = %#v, want %#v", got, tt.want)
			}
		})
	}
}

const kernelCatalog = `{
  "repo": "kairos-io/hadron-layers",
  "layers": [{"name": "drbd", "latest": "9.3.5", "tags": [
    {"tag": "9.3.5-k7.3.7", "kernel": "7.3.7", "kernel_compat": "7.3.7", "hadron_compat": "*",
     "sysext": {"amd64": {"oci": "ghcr.io/kairos-io/hadron-layers/sysext/drbd@sha256:` + gitDigest + `"}}},
    {"tag": "9.3.5", "kernel_compat": "7.3.8", "hadron_compat": "*",
     "sysext": {"amd64": {"oci": "ghcr.io/kairos-io/hadron-layers/sysext/drbd@sha256:` + inHouseDigest + `"}}},
    {"tag": "9.3.5-k7.3.8", "kernel": "7.3.8", "kernel_compat": "7.3.8", "hadron_compat": "*",
     "sysext": {"amd64": {"oci": "ghcr.io/kairos-io/hadron-layers/sysext/drbd@sha256:` + inHouseDigest + `"}}}
  ]}]
}`

func TestResolveURIPicksTheBuildForTheHost(t *testing.T) {
	cfg, _, _ := testConfig(t, map[string]string{"https://one.test/releases.json": kernelCatalog})
	catalogs, err := installer.FetchCatalogs(cfg, []string{"https://one.test/releases.json"})
	if err != nil {
		t.Fatal(err)
	}

	got, err := installer.ResolveURI(cfg, catalogs, extensiontypes.Extension{Name: "drbd"}, sdkextensions.Host{Kernel: "7.3.7-hadron"})
	if err != nil {
		t.Fatal(err)
	}
	if want := "oci:ghcr.io/kairos-io/hadron-layers/sysext/drbd@sha256:" + gitDigest; got != want {
		t.Fatalf("ResolveURI() = %q, want %q", got, want)
	}
}

func TestResolveURIRefusesAPinnedVersionForAnotherKernel(t *testing.T) {
	cfg, _, _ := testConfig(t, map[string]string{"https://one.test/releases.json": kernelCatalog})
	catalogs, err := installer.FetchCatalogs(cfg, []string{"https://one.test/releases.json"})
	if err != nil {
		t.Fatal(err)
	}

	_, err = installer.ResolveURI(cfg, catalogs, extensiontypes.Extension{Name: "drbd", Version: "9.3.5-k7.3.8"}, sdkextensions.Host{Kernel: "7.3.7-hadron"})
	if err == nil {
		t.Fatal("ResolveURI() succeeded, want an error: the tag is built for another kernel")
	}
	for _, fragment := range []string{`"drbd"`, "needs kernel 7.3.8", "runs 7.3.7", "7.3.7, 7.3.8"} {
		if !strings.Contains(err.Error(), fragment) {
			t.Errorf("error %q does not contain %q", err, fragment)
		}
	}
}

func TestResolveURIDoesNotMatchAReferenceAgainstTheHost(t *testing.T) {
	cfg, _, _ := testConfig(t, nil)
	got, err := installer.ResolveURI(cfg, nil, extensiontypes.Extension{Name: "oci://ghcr.io/example/drbd:9.3.5-k7.3.8"}, sdkextensions.Host{Kernel: "7.3.7"})
	if err != nil {
		t.Fatal(err)
	}
	if want := "oci://ghcr.io/example/drbd:9.3.5-k7.3.8"; got != want {
		t.Fatalf("ResolveURI() = %q, want %q", got, want)
	}
}

func TestInstallDeclaredForUsesTheGivenHost(t *testing.T) {
	cfg, _, extractor := testConfig(t, map[string]string{"https://one.test/releases.json": kernelCatalog})
	cfg.Extensions.Catalogs = []string{"https://one.test/releases.json"}

	_, err := installer.InstallDeclaredFor(cfg, extensiontypes.Extensions{{Name: "drbd"}}, "/target/extensions", sdkextensions.Host{Kernel: "7.3.7"})
	if err != nil {
		t.Fatal(err)
	}
	if len(extractor.ClientCalls) != 1 || !strings.HasSuffix(extractor.ClientCalls[0].ImageRef, "drbd@sha256:"+gitDigest) {
		t.Fatalf("extractor calls = %#v, want the build for kernel 7.3.7", extractor.ClientCalls)
	}

	_, err = installer.InstallDeclaredFor(cfg, extensiontypes.Extensions{{Name: "drbd"}}, "/target/other", sdkextensions.Host{Kernel: "6.1.0"})
	if err == nil || !strings.Contains(err.Error(), "kernel 6.1.0") {
		t.Fatalf("InstallDeclaredFor() error = %v, want it to name the host kernel", err)
	}
}
