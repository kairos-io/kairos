package extensions

import (
	"strings"
	"testing"
)

const compatDigest = "4444444444444444444444444444444444444444444444444444444444444444"

func compatTag(version, kernel, kernelCompat, hadronCompat string) string {
	field := func(key, value string) string {
		if value == "" {
			return ""
		}
		return `"` + key + `": "` + value + `", `
	}
	return `{"tag": "` + version + `", ` + field("kernel", kernel) + field("kernel_compat", kernelCompat) +
		field("hadron_compat", hadronCompat) +
		`"sysext": {"amd64": {"oci": "ghcr.io/kairos-io/hadron-layers/sysext/x@sha256:` + compatDigest + `"}}}`
}

// compatCatalog follows the shape of the published index: a kernel module
// layer with one build per kernel, the plain tag as an alias of the newest
// build, and older tags that claim a whole series. Tags are not in version
// order, as in the real index.
var compatCatalog = `{
  "repo": "kairos-io/hadron-layers",
  "layers": [
    {"name": "drbd", "latest": "9.3.5", "tags": [
      ` + compatTag("9.3.5-k7.3.7", "7.3.7", "7.3.7", "*") + `,
      ` + compatTag("9.3.5", "", "7.3.8", "*") + `,
      ` + compatTag("9.3.5-k7.3.8", "7.3.8", "7.3.8", "*") + `,
      ` + compatTag("9.3.5-k7.3.5", "7.3.5", "7.3.5", "*") + `,
      ` + compatTag("9.3.4", "", "7.3.x", "*") + `,
      ` + compatTag("9.3.3", "", "7.1.x", "*") + `
    ]},
    {"name": "git", "latest": "2.56.1", "tags": [
      ` + compatTag("2.56.1", "", "*", "*") + `,
      ` + compatTag("2.56.0", "", "", "") + `
    ]},
    {"name": "ranged", "latest": "2.0.0", "tags": [
      ` + compatTag("2.0.0", "", "*", ">=0.6.0") + `,
      ` + compatTag("1.0.0", "", "*", ">=0.4.0, <0.6.0") + `
    ]}
  ]
}`

func TestResolveAgainstHost(t *testing.T) {
	catalog, err := Parse(strings.NewReader(compatCatalog))
	if err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name    string
		layer   string
		version string
		host    Host
		want    string
	}{
		{name: "exact kernel, newest tag that fits", layer: "drbd", host: Host{Kernel: "7.3.7"}, want: "9.3.5-k7.3.7"},
		{name: "kernel release with a suffix", layer: "drbd", host: Host{Kernel: "7.3.7-hadron"}, want: "9.3.5-k7.3.7"},
		{name: "plain tag is the alias of the newest kernel", layer: "drbd", host: Host{Kernel: "7.3.8-hadron"}, want: "9.3.5"},
		{name: "older kernel build", layer: "drbd", host: Host{Kernel: "7.3.5"}, want: "9.3.5-k7.3.5"},
		{name: "series match when no exact build exists", layer: "drbd", host: Host{Kernel: "7.3.9"}, want: "9.3.4"},
		{name: "series of an older kernel", layer: "drbd", host: Host{Kernel: "7.1.2"}, want: "9.3.3"},
		{name: "empty host takes the layer latest", layer: "drbd", host: Host{}, want: "9.3.5"},
		{name: "empty kernel with a Hadron version filters nothing", layer: "drbd", host: Host{Hadron: "0.5.0"}, want: "9.3.5"},
		{name: "layer without a kernel module", layer: "git", host: Host{Kernel: "7.3.7"}, want: "2.56.1"},
		{name: "missing fields mean any", layer: "git", version: "2.56.0", host: Host{Kernel: "6.1.0"}, want: "2.56.0"},
		{name: "pinned tag that fits", layer: "drbd", version: "9.3.5-k7.3.5", host: Host{Kernel: "7.3.5"}, want: "9.3.5-k7.3.5"},
		{name: "constraint picks the newest that fits", layer: "drbd", version: "9.3.x", host: Host{Kernel: "7.3.7"}, want: "9.3.5-k7.3.7"},
		{name: "constraint skips a newer tag for another kernel", layer: "drbd", version: "<9.3.5", host: Host{Kernel: "7.3.7"}, want: "9.3.4"},
		{name: "hadron range, newest release", layer: "ranged", host: Host{Hadron: "0.6.1"}, want: "2.0.0"},
		{name: "hadron range, older release", layer: "ranged", host: Host{Hadron: "0.5.0"}, want: "1.0.0"},
		{name: "hadron version with a v prefix", layer: "ranged", host: Host{Hadron: "v0.6.0"}, want: "2.0.0"},
		{name: "hadron release candidate fits a plain range", layer: "ranged", host: Host{Hadron: "v0.6.1-rc1"}, want: "2.0.0"},
		{name: "hadron build metadata is ignored", layer: "ranged", host: Host{Hadron: "0.5.0+build7"}, want: "1.0.0"},
		{name: "empty Hadron version ignores the range", layer: "ranged", host: Host{Kernel: "7.3.7"}, want: "2.0.0"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := catalog.Resolve(tt.layer, tt.version, "amd64", tt.host)
			if err != nil {
				t.Fatal(err)
			}
			if got.Version != tt.want {
				t.Fatalf("Resolve(%q, %q, %+v) = %q, want %q", tt.layer, tt.version, tt.host, got.Version, tt.want)
			}
		})
	}
}

func TestResolveRefusesWhatDoesNotFitTheHost(t *testing.T) {
	catalog, err := Parse(strings.NewReader(compatCatalog))
	if err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name    string
		layer   string
		version string
		host    Host
		want    []string
	}{
		{
			name: "no tag for the kernel", layer: "drbd", host: Host{Kernel: "6.12.1-hadron"},
			want: []string{`"drbd"`, "kernel 6.12.1", "7.3.5, 7.3.7, 7.3.8, 7.3.x"},
		},
		{
			name: "pinned tag built for another kernel", layer: "drbd", version: "9.3.5-k7.3.8", host: Host{Kernel: "7.3.7"},
			want: []string{`"9.3.5-k7.3.8"`, `"drbd"`, "needs kernel 7.3.8", "runs 7.3.7", "7.3.5, 7.3.7, 7.3.8, 7.3.x"},
		},
		{
			name: "pinned alias is not the build for this kernel", layer: "drbd", version: "9.3.5", host: Host{Kernel: "7.3.7"},
			want: []string{`"9.3.5"`, "needs kernel 7.3.8"},
		},
		{
			name: "constraint only matched by tags for another kernel", layer: "drbd", version: ">=9.3.5", host: Host{Kernel: "7.3.9"},
			want: []string{`"drbd"`, "needs kernel", "runs 7.3.9"},
		},
		{
			name: "hadron too old", layer: "ranged", version: "2.0.0", host: Host{Hadron: "0.5.0"},
			want: []string{`"2.0.0"`, "needs Hadron >=0.6.0", "runs 0.5.0"},
		},
		{
			name: "no hadron fits", layer: "ranged", host: Host{Hadron: "0.3.0"},
			want: []string{`"ranged"`, "Hadron 0.3.0", ">=0.4.0, <0.6.0"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := catalog.Resolve(tt.layer, tt.version, "amd64", tt.host)
			if err == nil {
				t.Fatalf("Resolve() = %#v, want an error", got)
			}
			for _, fragment := range tt.want {
				if !strings.Contains(err.Error(), fragment) {
					t.Errorf("error %q does not contain %q", err, fragment)
				}
			}
		})
	}
}

func TestResolveWithoutHostPicksLatestEvenForKernelLayers(t *testing.T) {
	catalog, err := Parse(strings.NewReader(compatCatalog))
	if err != nil {
		t.Fatal(err)
	}
	// A pinned tag for any kernel resolves when nothing is known about the host.
	got, err := catalog.Resolve("drbd", "9.3.5-k7.3.5", "amd64", Host{})
	if err != nil {
		t.Fatal(err)
	}
	if got.Version != "9.3.5-k7.3.5" {
		t.Fatalf("Version = %q", got.Version)
	}
}

func TestCatalogsResolveUsesTheHost(t *testing.T) {
	catalogs := parseCatalogs(t, compatCatalog)
	got, _, err := catalogs.Resolve("drbd", "", "amd64", Host{Kernel: "7.3.5"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Version != "9.3.5-k7.3.5" {
		t.Fatalf("Version = %q, want 9.3.5-k7.3.5", got.Version)
	}

	_, _, err = catalogs.Resolve("drbd", "", "amd64", Host{Kernel: "6.12.1"})
	if err == nil || !strings.Contains(err.Error(), "kernel 6.12.1") {
		t.Fatalf("error = %v, want it to name the host kernel", err)
	}
}

func TestHostKernelVersion(t *testing.T) {
	tests := map[string]string{
		"7.3.7-hadron":       "7.3.7",
		"7.3.7":              "7.3.7",
		"6.12.0-arch1-1":     "6.12.0",
		"7.3":                "7.3.0",
		"7.3-rc2":            "7.3.0",
		" 7.3.7-hadron\n":    "7.3.7",
		"":                   "",
		"not-a-kernel":       "not-a-kernel",
		"6.1.0-30-cloud-amd": "6.1.0",
	}
	for release, want := range tests {
		if got := (Host{Kernel: release}).KernelVersion(); got != want {
			t.Errorf("KernelVersion(%q) = %q, want %q", release, got, want)
		}
	}
}
