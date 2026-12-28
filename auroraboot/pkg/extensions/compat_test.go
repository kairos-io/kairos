package extensions

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"net/http/httptest"

	ggcrregistry "github.com/google/go-containerregistry/pkg/registry"
	sdkextensions "github.com/kairos-io/kairos/v4/sdk/extensions"
)

// kernelTag is one published tag of a kernel module layer, the shape
// hadron-layers publishes: the kernel it was built for in "kernel", and the
// kernels it loads on in "kernel_compat".
type kernelTag struct {
	tag    string
	kernel string
	oci    string
}

// writeKernelCatalog writes a catalog with one layer, drbd, that has a tag per
// kernel, and one layer, git, that makes no kernel claim.
func writeKernelCatalog(t *testing.T, latest string, drbd []kernelTag, gitOCI string) string {
	t.Helper()
	tags := make([]any, 0, len(drbd))
	for _, tag := range drbd {
		tags = append(tags, map[string]any{
			"tag":           tag.tag,
			"kernel":        tag.kernel,
			"kernel_compat": tag.kernel,
			"hadron_compat": "*",
			"sysext":        map[string]any{"amd64": map[string]string{"oci": tag.oci}},
		})
	}
	catalog := map[string]any{
		"repo": "test",
		"layers": []any{
			map[string]any{"name": "drbd", "latest": latest, "tags": tags},
			map[string]any{"name": "git", "latest": "2.55.0", "tags": []any{map[string]any{
				"tag": "2.55.0", "kernel_compat": "*", "hadron_compat": "*",
				"sysext": map[string]any{"amd64": map[string]string{"oci": gitOCI}},
			}}},
		},
	}
	data, err := json.Marshal(catalog)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "catalog.json")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// A bare name has to land on the tag built for the kernel of the base, not on
// the layer's latest, which is the whole point of passing the host.
func TestMaterializePicksTheTagThatFitsTheHost(t *testing.T) {
	registry := httptest.NewServer(ggcrregistry.New())
	t.Cleanup(registry.Close)
	base := strings.TrimPrefix(registry.URL, "http://") + "/extensions/"
	newer := pushImage(t, base+"drbd-new", []layerSpec{{data: "built for 7.3.7", mediaType: rawMediaType}})
	older := pushImage(t, base+"drbd-old", []layerSpec{{data: "built for 7.3.5", mediaType: rawMediaType}})
	git := pushImage(t, base+"git", []layerSpec{{data: "git", mediaType: rawMediaType}})
	catalog := writeKernelCatalog(t, "9.3.5-k7.3.7", []kernelTag{
		{tag: "9.3.5-k7.3.7", kernel: "7.3.7", oci: base + "drbd-new@" + newer},
		{tag: "9.3.5-k7.3.5", kernel: "7.3.5", oci: base + "drbd-old@" + older},
	}, base+"git@"+git)

	destination := t.TempDir()
	paths, err := Materialize(context.Background(), []string{catalog}, []Request{{Name: "drbd"}, {Name: "git"}}, "amd64",
		sdkextensions.Host{Kernel: "7.3.5-hadron", Hadron: "v0.7.0"}, destination, true)
	if err != nil {
		t.Fatalf("Materialize() error = %v", err)
	}
	data, err := os.ReadFile(paths[0])
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "built for 7.3.5" {
		t.Fatalf("drbd on a 7.3.5 host is %q, want the image built for 7.3.5", data)
	}
}

// An unknown host filters nothing, which is the behavior before the host was
// passed at all.
func TestMaterializeWithoutAHostTakesTheLatest(t *testing.T) {
	registry := httptest.NewServer(ggcrregistry.New())
	t.Cleanup(registry.Close)
	base := strings.TrimPrefix(registry.URL, "http://") + "/extensions/"
	newer := pushImage(t, base+"drbd-new", []layerSpec{{data: "built for 7.3.7", mediaType: rawMediaType}})
	older := pushImage(t, base+"drbd-old", []layerSpec{{data: "built for 7.3.5", mediaType: rawMediaType}})
	git := pushImage(t, base+"git", []layerSpec{{data: "git", mediaType: rawMediaType}})
	catalog := writeKernelCatalog(t, "9.3.5-k7.3.7", []kernelTag{
		{tag: "9.3.5-k7.3.7", kernel: "7.3.7", oci: base + "drbd-new@" + newer},
		{tag: "9.3.5-k7.3.5", kernel: "7.3.5", oci: base + "drbd-old@" + older},
	}, base+"git@"+git)

	paths, err := Materialize(context.Background(), []string{catalog}, []Request{{Name: "drbd"}}, "amd64", sdkextensions.Host{}, t.TempDir(), true)
	if err != nil {
		t.Fatalf("Materialize() error = %v", err)
	}
	data, err := os.ReadFile(paths[0])
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "built for 7.3.7" {
		t.Fatalf("drbd with no host is %q, want the latest", data)
	}
}

// A pinned version for another kernel has to fail before the first image is
// pulled: the catalog here points at a registry that does not exist, so a pull
// would fail with another error, and the destination has to stay empty.
func TestMaterializeRefusesAPinnedVersionThatDoesNotFitBeforePulling(t *testing.T) {
	unreachable := "127.0.0.1:1/extensions/drbd@sha256:" + strings.Repeat("a", 64)
	catalog := writeKernelCatalog(t, "9.3.5-k7.3.7", []kernelTag{
		{tag: "9.3.5-k7.3.7", kernel: "7.3.7", oci: unreachable},
		{tag: "9.3.5-k7.3.5", kernel: "7.3.5", oci: unreachable},
	}, "127.0.0.1:1/extensions/git@sha256:"+strings.Repeat("b", 64))

	destination := t.TempDir()
	// git would pull fine if it were reached, the failing request is second.
	_, err := Materialize(context.Background(), []string{catalog}, []Request{{Name: "git"}, {Name: "drbd", Version: "9.3.5-k7.3.7"}}, "amd64",
		sdkextensions.Host{Kernel: "7.3.5", Hadron: "v0.7.0"}, destination, true)
	if err == nil {
		t.Fatal("Materialize() succeeded, want the pinned version refused")
	}
	for _, want := range []string{`"drbd"`, "9.3.5-k7.3.7", "does not fit", "7.3.5"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("Materialize() error = %q, want it to mention %q", err, want)
		}
	}
	if strings.Contains(err.Error(), "pull") {
		t.Fatalf("Materialize() error = %q, the refusal has to come before any pull", err)
	}
	entries, readErr := os.ReadDir(destination)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if len(entries) != 0 {
		t.Fatalf("destination holds %d entries after a refused build, want none", len(entries))
	}
}

func TestCheckRequests(t *testing.T) {
	oci := "example.invalid/extensions/x@sha256:" + strings.Repeat("c", 64)
	catalog := writeKernelCatalog(t, "9.3.5-k7.3.7", []kernelTag{
		{tag: "9.3.5-k7.3.7", kernel: "7.3.7", oci: oci},
		{tag: "9.3.5-k7.3.5", kernel: "7.3.5", oci: oci},
	}, oci)
	catalogs, err := LoadCatalogs(context.Background(), []string{catalog})
	if err != nil {
		t.Fatal(err)
	}
	host := sdkextensions.Host{Kernel: "7.3.5", Hadron: "v0.7.0"}

	tests := []struct {
		name     string
		requests []Request
		host     sdkextensions.Host
		wantErr  string
	}{
		{name: "bare name resolves for the host", requests: []Request{{Name: "drbd"}}, host: host},
		{name: "pinned version that fits", requests: []Request{{Name: "drbd", Version: "9.3.5-k7.3.5"}}, host: host},
		{name: "pinned version for another kernel", requests: []Request{{Name: "drbd", Version: "9.3.5-k7.3.7"}}, host: host, wantErr: "does not fit"},
		{name: "unknown layer", requests: []Request{{Name: "nope"}}, host: host, wantErr: "not available"},
		{name: "unknown host accepts any published version", requests: []Request{{Name: "drbd", Version: "9.3.5-k7.3.7"}}},
		{name: "a local image names no catalog entry", requests: []Request{{Name: FileScheme + "/x/work.sysext.raw"}}, host: host},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := CheckRequests(catalogs, tt.requests, "amd64", tt.host)
			switch {
			case tt.wantErr == "" && err != nil:
				t.Fatalf("CheckRequests() error = %v", err)
			case tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)):
				t.Fatalf("CheckRequests() error = %v, want it to contain %q", err, tt.wantErr)
			}
		})
	}
}

func TestCompatListsEveryLayerAndSaysWhyOneDoesNotFit(t *testing.T) {
	oci := "example.invalid/extensions/x@sha256:" + strings.Repeat("c", 64)
	path := writeKernelCatalog(t, "9.3.5-k7.3.7", []kernelTag{
		{tag: "9.3.5-k7.3.7", kernel: "7.3.7", oci: oci},
		{tag: "9.3.5-k7.3.5", kernel: "7.3.5", oci: oci},
	}, oci)
	catalog, err := LoadCatalog(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}

	report := Compat(catalog, "amd64", sdkextensions.Host{Kernel: "7.3.5-hadron", Hadron: "v0.7.0"})
	if len(report.Layers) != 2 {
		t.Fatalf("report lists %d layers, want both of them", len(report.Layers))
	}
	drbd := report.Layers[0]
	if drbd.Name != "drbd" || !drbd.Compatible || drbd.Resolves != "9.3.5-k7.3.5" || drbd.Reason != "" {
		t.Fatalf("drbd = %+v, want compatible and resolving to the 7.3.5 build", drbd)
	}
	byTag := map[string]TagCompat{}
	for _, tag := range drbd.Tags {
		byTag[tag.Tag] = tag
	}
	if tag := byTag["9.3.5-k7.3.5"]; !tag.Compatible || tag.Reason != "" || tag.KernelCompat != "7.3.5" {
		t.Fatalf("the 7.3.5 tag = %+v, want compatible", tag)
	}
	if tag := byTag["9.3.5-k7.3.7"]; tag.Compatible || !strings.Contains(tag.Reason, "7.3.7") || tag.Kernel != "7.3.7" {
		t.Fatalf("the 7.3.7 tag = %+v, want incompatible with the claimed kernel in the reason", tag)
	}
	if git := report.Layers[1]; git.Name != "git" || !git.Compatible || git.Resolves != "2.55.0" {
		t.Fatalf("git = %+v, want compatible: it makes no kernel claim", git)
	}
}

func TestCompatMarksALayerWithNoFittingTag(t *testing.T) {
	oci := "example.invalid/extensions/x@sha256:" + strings.Repeat("c", 64)
	path := writeKernelCatalog(t, "9.3.5-k7.3.7", []kernelTag{
		{tag: "9.3.5-k7.3.7", kernel: "7.3.7", oci: oci},
	}, oci)
	catalog, err := LoadCatalog(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}

	report := Compat(catalog, "amd64", sdkextensions.Host{Kernel: "7.3.5", Hadron: "v0.7.0"})
	drbd := report.Layers[0]
	if drbd.Compatible || drbd.Resolves != "" || !strings.Contains(drbd.Reason, "7.3.5") || !strings.Contains(drbd.Reason, "7.3.7") {
		t.Fatalf("drbd = %+v, want incompatible, naming the host kernel and the published one", drbd)
	}
	if len(drbd.Tags) != 1 || drbd.Tags[0].Compatible {
		t.Fatalf("drbd tags = %+v, want the one tag listed as incompatible, not hidden", drbd.Tags)
	}
}

func TestCompatWithAnUnknownHostRulesNothingOut(t *testing.T) {
	oci := "example.invalid/extensions/x@sha256:" + strings.Repeat("c", 64)
	path := writeKernelCatalog(t, "9.3.5-k7.3.7", []kernelTag{
		{tag: "9.3.5-k7.3.7", kernel: "7.3.7", oci: oci},
	}, oci)
	catalog, err := LoadCatalog(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}

	for _, layer := range Compat(catalog, "amd64", sdkextensions.Host{}).Layers {
		if !layer.Compatible || layer.Reason != "" {
			t.Fatalf("%s = %+v, want compatible when nothing is known about the host", layer.Name, layer)
		}
	}
}
