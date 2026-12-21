package extensions_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	agentConfig "github.com/kairos-io/kairos/v4/agent/pkg/config"
	installer "github.com/kairos-io/kairos/v4/agent/pkg/extensions"
	v1mock "github.com/kairos-io/kairos/v4/agent/tests/mocks"
	sdkextensions "github.com/kairos-io/kairos/v4/sdk/extensions"
	sdkConfig "github.com/kairos-io/kairos/v4/sdk/types/config"
	extensiontypes "github.com/kairos-io/kairos/v4/sdk/types/extensions"
	sdkLogger "github.com/kairos-io/kairos/v4/sdk/types/logger"
	"github.com/twpayne/go-vfs/v5"
	"github.com/twpayne/go-vfs/v5/vfst"
)

const gitDigest = "1111111111111111111111111111111111111111111111111111111111111111"
const inHouseDigest = "2222222222222222222222222222222222222222222222222222222222222222"

const hadronCatalog = `{
  "repo": "kairos-io/hadron-layers",
  "layers": [{"name": "git", "latest": "2.55.0", "tags": [
    {"tag": "2.55.0", "sysext": {"amd64": {"oci": "ghcr.io/kairos-io/hadron-layers/sysext/git@sha256:` + gitDigest + `"}}},
    {"tag": "2.50.0", "sysext": {"amd64": {"oci": "ghcr.io/kairos-io/hadron-layers/sysext/git@sha256:` + gitDigest + `"}}}
  ]}]
}`

const privateCatalog = `{
  "repo": "example/private-layers",
  "layers": [{"name": "in-house", "latest": "1.0.0", "tags": [
    {"tag": "1.0.0", "sysext": {"amd64": {"oci": "registry.example.org/private/sysext/in-house@sha256:` + inHouseDigest + `"}}}
  ]}]
}`

// catalogClient serves catalog documents by URL onto the test filesystem, the
// way the real HTTP client writes a download to a path. A URL with no document
// registered fails, which is how an unreachable catalog is simulated.
type catalogClient struct {
	fs        vfs.FS
	documents map[string]string
	requested []string
}

func (c *catalogClient) GetURL(_ sdkLogger.KairosLogger, url, destination string) error {
	c.requested = append(c.requested, url)
	document, found := c.documents[url]
	if !found {
		return errors.New("connection refused")
	}
	return c.fs.WriteFile(destination, []byte(document), 0644)
}

func testConfig(t *testing.T, documents map[string]string) (*sdkConfig.Config, *catalogClient, *v1mock.FakeImageExtractor) {
	t.Helper()
	fs, cleanup, err := vfst.NewTestFS(map[string]interface{}{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cleanup)

	logger := sdkLogger.NewNullLogger()
	client := &catalogClient{fs: fs, documents: documents}
	extractor := v1mock.NewFakeImageExtractor(logger)
	cfg := agentConfig.NewConfig(
		agentConfig.WithFs(fs),
		agentConfig.WithLogger(logger),
		agentConfig.WithClient(client),
		agentConfig.WithImageExtractor(extractor),
	)
	cfg.Platform.GolangArch = "amd64"
	return cfg, client, extractor
}

func TestResolveURIForACatalogName(t *testing.T) {
	cfg, _, _ := testConfig(t, map[string]string{"https://one.test/releases.json": hadronCatalog})
	catalogs, err := installer.FetchCatalogs(cfg, []string{"https://one.test/releases.json"})
	if err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name      string
		requested extensiontypes.Extension
		want      string
	}{
		{
			name:      "newest version",
			requested: extensiontypes.Extension{Name: "git"},
			want:      "oci:ghcr.io/kairos-io/hadron-layers/sysext/git@sha256:" + gitDigest,
		},
		{
			name:      "exact version",
			requested: extensiontypes.Extension{Name: "git", Version: "2.50.0"},
			want:      "oci:ghcr.io/kairos-io/hadron-layers/sysext/git@sha256:" + gitDigest,
		},
		{
			name:      "constraint",
			requested: extensiontypes.Extension{Name: "git", Version: "< 2.55"},
			want:      "oci:ghcr.io/kairos-io/hadron-layers/sysext/git@sha256:" + gitDigest,
		},
		{
			name:      "OCI reference",
			requested: extensiontypes.Extension{Name: "oci://ghcr.io/example/tools.sysext.raw"},
			want:      "oci://ghcr.io/example/tools.sysext.raw",
		},
		{
			name:      "absolute path becomes a file URI",
			requested: extensiontypes.Extension{Name: "/run/initramfs/live/tools.sysext.raw"},
			want:      "file:/run/initramfs/live/tools.sysext.raw",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := installer.ResolveURI(cfg, catalogs, tt.requested, sdkextensions.Host{})
			if err != nil {
				t.Fatal(err)
			}
			if got != tt.want {
				t.Fatalf("ResolveURI(%#v) = %q, want %q", tt.requested, got, tt.want)
			}
		})
	}
}

func TestResolveURIRejectsAVersionOnAReference(t *testing.T) {
	cfg, _, _ := testConfig(t, nil)

	_, err := installer.ResolveURI(cfg, nil, extensiontypes.Extension{Name: "oci://ghcr.io/example/tools", Version: "1.0.0"}, sdkextensions.Host{})
	if err == nil || !strings.Contains(err.Error(), "cannot also take version") {
		t.Fatalf("error = %v, want it to refuse a version on a reference", err)
	}
}

func TestFetchCatalogsSkipsUnreachableOnes(t *testing.T) {
	cfg, client, _ := testConfig(t, map[string]string{"https://two.test/releases.json": privateCatalog})

	catalogs, err := installer.FetchCatalogs(cfg, []string{"https://one.test/releases.json", "https://two.test/releases.json"})
	if err != nil {
		t.Fatalf("one unreachable catalog must not fail the fetch: %v", err)
	}
	if len(catalogs) != 1 || catalogs[0].Repository != "example/private-layers" {
		t.Fatalf("catalogs = %#v, want only the reachable one", catalogs)
	}
	if len(client.requested) != 2 {
		t.Fatalf("requested %q, want both catalogs to be attempted", client.requested)
	}

	// The extension still resolves through the catalog that answered.
	if _, err := installer.ResolveURI(cfg, catalogs, extensiontypes.Extension{Name: "in-house"}, sdkextensions.Host{}); err != nil {
		t.Fatalf("ResolveURI(in-house): %v", err)
	}
}

func TestFetchCatalogsFailsWhenNoneAreReachable(t *testing.T) {
	cfg, _, _ := testConfig(t, nil)

	_, err := installer.FetchCatalogs(cfg, []string{"https://one.test/releases.json", "https://two.test/releases.json"})
	if err == nil {
		t.Fatal("FetchCatalogs succeeded with no reachable catalog")
	}
	// Both URLs have to be named, otherwise an operator cannot tell which one
	// is wrong.
	for _, want := range []string{"one.test", "two.test", "connection refused"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error = %q, want it to mention %q", err, want)
		}
	}
}

func TestFetchCatalogsRemovesItsTemporaryFiles(t *testing.T) {
	cfg, _, _ := testConfig(t, map[string]string{"https://one.test/releases.json": hadronCatalog})

	if _, err := installer.FetchCatalogs(cfg, []string{"https://one.test/releases.json"}); err != nil {
		t.Fatal(err)
	}
	leftovers, err := filepath.Glob(filepath.Join(os.TempDir(), "kairos-extension-catalog-*"))
	if err != nil {
		t.Fatal(err)
	}
	if len(leftovers) != 0 {
		t.Fatalf("temporary catalog directories left behind: %q", leftovers)
	}
}

func TestInstallDeclaredResolvesEveryEntry(t *testing.T) {
	cfg, client, extractor := testConfig(t, map[string]string{
		"https://one.test/releases.json": hadronCatalog,
		"https://two.test/releases.json": privateCatalog,
	})
	cfg.Extensions.Catalogs = []string{"https://one.test/releases.json", "https://two.test/releases.json"}

	if err := vfs.MkdirAll(cfg.Fs, "/live", 0755); err != nil {
		t.Fatal(err)
	}
	if err := cfg.Fs.WriteFile("/live/local.sysext.raw", []byte("local image"), 0644); err != nil {
		t.Fatal(err)
	}

	target := "/target/extensions"
	requested := extensiontypes.Extensions{
		{Name: "git", Version: "< 2.55"},
		{Name: "in-house"},
		{Name: "oci://ghcr.io/example/tools.sysext.raw"},
		{Name: "/live/local.sysext.raw"},
	}
	installed, err := installer.InstallDeclared(cfg, requested, target)
	if err != nil {
		t.Fatal(err)
	}

	// The two catalog names and the OCI reference all go through the image
	// extractor. Each entry lands in its own staging directory under the
	// target, so that what it produced can be told from what came before.
	var pulled []string
	for _, call := range extractor.ClientCalls {
		if filepath.Dir(call.Destination) != target {
			t.Errorf("extension pulled into %q, want a directory under %q", call.Destination, target)
		}
		pulled = append(pulled, call.ImageRef)
	}
	want := []string{
		"ghcr.io/kairos-io/hadron-layers/sysext/git@sha256:" + gitDigest,
		"registry.example.org/private/sysext/in-house@sha256:" + inHouseDigest,
		"ghcr.io/example/tools.sysext.raw:latest",
	}
	if len(pulled) != len(want) {
		t.Fatalf("pulled %q, want %q", pulled, want)
	}
	for i := range want {
		if pulled[i] != want[i] {
			t.Errorf("pull %d = %q, want %q", i, pulled[i], want[i])
		}
	}

	// The local path is copied rather than pulled.
	copied, err := cfg.Fs.ReadFile(filepath.Join(target, "local.sysext.raw"))
	if err != nil {
		t.Fatalf("the local extension was not installed: %v", err)
	}
	if string(copied) != "local image" {
		t.Fatalf("local extension content = %q", copied)
	}

	// Only the entry that produced a file is reported as installed: the fake
	// extractor pulls without writing anything.
	if len(installed) != 1 || installed[0] != "local.sysext.raw" {
		t.Fatalf("installed = %q, want the one entry that wrote a file", installed)
	}
	// Both catalogs were fetched once, not once per extension.
	if len(client.requested) != 2 {
		t.Fatalf("catalog requests = %q, want each catalog fetched once", client.requested)
	}
}

// A config that names nothing but references must install without reaching
// for a catalog at all, so a node with no route to the index still works.
func TestInstallDeclaredSkipsTheCatalogWhenNothingNeedsIt(t *testing.T) {
	cfg, client, extractor := testConfig(t, nil)

	requested := extensiontypes.Extensions{{Name: "oci://ghcr.io/example/tools.sysext.raw"}}
	if _, err := installer.InstallDeclared(cfg, requested, "/target/extensions"); err != nil {
		t.Fatal(err)
	}
	if len(client.requested) != 0 {
		t.Fatalf("catalogs requested = %q, want none", client.requested)
	}
	if len(extractor.ClientCalls) != 1 {
		t.Fatalf("extractor calls = %d, want 1", len(extractor.ClientCalls))
	}
}

func TestInstallDeclaredNamesTheExtensionThatFailed(t *testing.T) {
	cfg, _, _ := testConfig(t, map[string]string{"https://one.test/releases.json": hadronCatalog})
	cfg.Extensions.Catalogs = []string{"https://one.test/releases.json"}

	_, err := installer.InstallDeclared(cfg, extensiontypes.Extensions{{Name: "git"}, {Name: "nowhere", Version: "1.0.0"}}, "/target")
	if err == nil {
		t.Fatal("InstallDeclared succeeded with an unresolvable extension")
	}
	if !strings.Contains(err.Error(), "nowhere@1.0.0") {
		t.Fatalf("error = %q, want it to name the extension that failed", err)
	}
}

func TestInstallDeclaredWithNothingRequested(t *testing.T) {
	cfg, client, extractor := testConfig(t, nil)

	if _, err := installer.InstallDeclared(cfg, nil, "/target"); err != nil {
		t.Fatal(err)
	}
	if len(client.requested) != 0 || len(extractor.ClientCalls) != 0 {
		t.Fatal("InstallDeclared did work with nothing requested")
	}
}

// Every entry has to be attributable to the file it wrote, because the boot
// state links are made from that list. Only entries that produced a file are
// reported, and the staging directories they went through are gone.
func TestInstallDeclaredReportsWhatItInstalled(t *testing.T) {
	cfg, _, extractor := testConfig(t, nil)
	extractor.SideEffect = writeImage(cfg, map[string]string{
		"ghcr.io/example/one.sysext.raw:latest": "one.sysext.raw",
		"ghcr.io/example/two.sysext.raw:latest": "two.sysext.raw",
	})

	target := "/target/extensions"
	requested := extensiontypes.Extensions{
		{Name: "oci://ghcr.io/example/one.sysext.raw"},
		{Name: "oci://ghcr.io/example/two.sysext.raw"},
	}
	installed, err := installer.InstallDeclared(cfg, requested, target)
	if err != nil {
		t.Fatal(err)
	}
	if len(installed) != 2 || installed[0] != "one.sysext.raw" || installed[1] != "two.sysext.raw" {
		t.Fatalf("installed = %q, want both images in the order requested", installed)
	}

	var present []string
	entries, err := cfg.Fs.ReadDir(target)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		present = append(present, entry.Name())
	}
	if len(present) != 2 {
		t.Fatalf("%s holds %q, want only the two images with no staging left behind", target, present)
	}
}

// Two entries that resolve to the same file name silently leave the node with
// one of the two versions asked for, so refuse instead of picking one.
func TestInstallDeclaredRefusesTwoEntriesWithOneFileName(t *testing.T) {
	cfg, _, extractor := testConfig(t, map[string]string{"https://one.test/releases.json": hadronCatalog})
	cfg.Extensions.Catalogs = []string{"https://one.test/releases.json"}
	extractor.SideEffect = writeImage(cfg, map[string]string{
		"ghcr.io/kairos-io/hadron-layers/sysext/git@sha256:" + gitDigest: "git.sysext.raw",
	})

	requested := extensiontypes.Extensions{{Name: "git", Version: "2.55.0"}, {Name: "git", Version: "2.50.0"}}
	_, err := installer.InstallDeclared(cfg, requested, "/target/extensions")
	if err == nil {
		t.Fatal("InstallDeclared installed two versions of one extension over each other")
	}
	for _, want := range []string{"git@2.55.0", "git@2.50.0", "git.sysext.raw"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error = %q, want it to name %q", err, want)
		}
	}
}

// writeImage returns an extractor side effect that drops the named file into
// the destination it was asked to extract into, which is what a real pull of
// an extension image leaves behind.
func writeImage(cfg *sdkConfig.Config, files map[string]string) func(string, string, string) error {
	return func(imageRef, destination, _ string) error {
		name, published := files[imageRef]
		if !published {
			return nil
		}
		return cfg.Fs.WriteFile(filepath.Join(destination, name), []byte(imageRef), 0644)
	}
}

// Install has to survive a target written with a trailing slash whose parent is
// also missing, which is the shape that broke the first install in #4535:
// vfs.MkdirAll recurses on filepath.Dir, which strips the slash, so the leaf
// gets created twice and the second attempt returns a bare "file exists".
func TestInstallCreatesATargetWrittenWithATrailingSlash(t *testing.T) {
	cfg, _, _ := testConfig(t, nil)
	if err := vfs.MkdirAll(cfg.Fs, "/src", 0755); err != nil {
		t.Fatal(err)
	}
	if err := cfg.Fs.WriteFile("/src/tools.sysext.raw", []byte("extension"), 0644); err != nil {
		t.Fatal(err)
	}

	// Neither /var/lib/kairos nor its children exist yet.
	if err := installer.Install(cfg, "file:/src/tools.sysext.raw", "/var/lib/kairos/extensions/"); err != nil {
		t.Fatalf("installing into a target with a trailing slash: %v", err)
	}

	if _, err := cfg.Fs.Stat("/var/lib/kairos/extensions/tools.sysext.raw"); err != nil {
		t.Fatalf("extension was not written: %v", err)
	}
}

// Pixiecore mints every served URL as /_/file?name=<id>, so the path basename
// of every extension in a netbooted node's kairos.extensions= is the literal
// string "file". Writing the download under that name installs an image the
// merge never picks up, and `sysext list` reports nothing, with no error to
// explain it. The install refuses before it writes or fetches anything. See
// kairos-io/kairos#5369.
func TestInstallRefusesAnHTTPURIThatNamesNothingMergeable(t *testing.T) {
	cfg, client, _ := testConfig(t, nil)
	const uri = "http://10.0.0.1:8090/_/file?name=other-2"

	err := installer.Install(cfg, uri, "/var/lib/kairos/extensions")
	if err == nil {
		t.Fatal("Install accepted a URI whose path basename is \"file\"")
	}
	for _, want := range []string{uri, `"file"`, ".raw"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error %q does not mention %s", err, want)
		}
	}
	if len(client.requested) != 0 {
		t.Fatalf("the image was fetched anyway: %v", client.requested)
	}
	entries, err := cfg.Fs.ReadDir("/var/lib/kairos/extensions")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("the target is not empty: %v", entries)
	}
}

// The same rule holds for a local image: a file whose name the merge skips is
// refused rather than copied into the extensions directory.
func TestInstallRefusesAFileURIThatNamesNothingMergeable(t *testing.T) {
	cfg, _, _ := testConfig(t, nil)
	if err := vfs.MkdirAll(cfg.Fs, "/src", 0755); err != nil {
		t.Fatal(err)
	}
	if err := cfg.Fs.WriteFile("/src/tools.sysext", []byte("extension"), 0644); err != nil {
		t.Fatal(err)
	}

	err := installer.Install(cfg, "file:/src/tools.sysext", "/var/lib/kairos/extensions")
	if err == nil {
		t.Fatal("Install accepted a local image with no .raw suffix")
	}
	if !strings.Contains(err.Error(), `"tools.sysext"`) {
		t.Fatalf("error %q does not name the file it refused", err)
	}
	if _, err := cfg.Fs.Stat("/var/lib/kairos/extensions/tools.sysext"); !os.IsNotExist(err) {
		t.Fatalf("the image was copied in anyway: %v", err)
	}
}

// Two pixiecore URLs used to collide on the name "file" and only then be
// reported, which named the collision rather than its cause. The first entry
// is now refused on its own, and the message points at the URI.
func TestInstallDeclaredRefusesAPixiecoreServedExtension(t *testing.T) {
	cfg, _, _ := testConfig(t, nil)
	requested := extensiontypes.Extensions{
		{Name: "http://10.0.0.1:8090/_/file?name=other-2"},
		{Name: "http://10.0.0.1:8090/_/file?name=other-3"},
	}

	installed, err := installer.InstallDeclared(cfg, requested, "/var/lib/kairos/extensions")
	if err == nil {
		t.Fatal("InstallDeclared accepted two URIs that both derive the name \"file\"")
	}
	if len(installed) != 0 {
		t.Fatalf("InstallDeclared reported installing %v", installed)
	}
	if !strings.Contains(err.Error(), "http://10.0.0.1:8090/_/file?name=other-2") {
		t.Fatalf("error %q does not name the entry it refused", err)
	}
	if !strings.Contains(err.Error(), ".raw") {
		t.Fatalf("error %q does not say what the name has to end in", err)
	}
}

// A refusal has to leave the node in the state it claims: "nothing was
// installed" used to be written while the entries staged before the clash were
// already in the target, so they were merged on the next boot. See #5370.
func TestInstallDeclaredLeavesTheTargetEmptyWhenTwoEntriesClash(t *testing.T) {
	cfg, _, extractor := testConfig(t, nil)
	extractor.SideEffect = writeImage(cfg, map[string]string{
		"ghcr.io/example/first:latest":  "first.sysext.raw",
		"ghcr.io/example/second:latest": "shared.sysext.raw",
		"ghcr.io/example/third:latest":  "shared.sysext.raw",
	})

	target := "/target/extensions"
	requested := extensiontypes.Extensions{
		{Name: "oci://ghcr.io/example/first"},
		{Name: "oci://ghcr.io/example/second"},
		{Name: "oci://ghcr.io/example/third"},
	}
	installed, err := installer.InstallDeclared(cfg, requested, target)
	if err == nil {
		t.Fatal("InstallDeclared installed two entries that produce one file name")
	}
	if !strings.Contains(err.Error(), "shared.sysext.raw") {
		t.Errorf("error = %q, want it to name the file the two entries share", err)
	}
	if installed != nil {
		t.Errorf("installed = %q, want nothing reported on a refusal", installed)
	}

	entries, readErr := cfg.Fs.ReadDir(target)
	if readErr != nil {
		t.Fatal(readErr)
	}
	var present []string
	for _, entry := range entries {
		present = append(present, entry.Name())
	}
	if len(present) != 0 {
		t.Fatalf("%s holds %q, want nothing: the error says nothing was installed", target, present)
	}
}

// Installing a file that already sits in the target used to open the target
// with O_TRUNC before reading the source, which emptied the extension and then
// copied zero bytes from it, with success reported. Both spellings of a file
// URI reach that path.
func TestInstallLeavesAnExtensionAlreadyInTheTargetAlone(t *testing.T) {
	for _, uri := range []string{
		"file:///var/lib/kairos/extensions/tools.sysext.raw",
		"file:/var/lib/kairos/extensions/tools.sysext.raw",
	} {
		t.Run(uri, func(t *testing.T) {
			cfg, _, _ := testConfig(t, nil)
			if err := vfs.MkdirAll(cfg.Fs, "/var/lib/kairos/extensions", 0755); err != nil {
				t.Fatal(err)
			}
			if err := cfg.Fs.WriteFile("/var/lib/kairos/extensions/tools.sysext.raw", []byte("extension"), 0644); err != nil {
				t.Fatal(err)
			}

			if err := installer.Install(cfg, uri, "/var/lib/kairos/extensions"); err != nil {
				t.Fatalf("installing an extension already in place: %v", err)
			}

			assertFileContent(t, cfg, "/var/lib/kairos/extensions/tools.sysext.raw", "extension")
			assertOnlyEntries(t, cfg, "/var/lib/kairos/extensions", "tools.sysext.raw")
		})
	}
}

// The same file can be reached under another path, here through a target
// that is a symlink to the directory the source lives in.
func TestInstallLeavesAnExtensionReachedThroughASymlinkAlone(t *testing.T) {
	cfg, _, _ := testConfig(t, nil)
	if err := vfs.MkdirAll(cfg.Fs, "/src", 0755); err != nil {
		t.Fatal(err)
	}
	if err := cfg.Fs.WriteFile("/src/tools.sysext.raw", []byte("extension"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := cfg.Fs.Symlink("/src", "/extensions"); err != nil {
		t.Fatal(err)
	}

	if err := installer.Install(cfg, "file:/src/tools.sysext.raw", "/extensions"); err != nil {
		t.Fatalf("installing an extension already in place: %v", err)
	}

	assertFileContent(t, cfg, "/src/tools.sysext.raw", "extension")
}

// A copy that fails part-way must not leave the extension already installed
// under that name emptied, nor a half-written file in the target.
func TestInstallKeepsTheInstalledExtensionWhenTheCopyFails(t *testing.T) {
	cfg, _, _ := testConfig(t, nil)
	// A directory opens fine but cannot be read, so the copy itself fails.
	if err := vfs.MkdirAll(cfg.Fs, "/src/tools.sysext.raw", 0755); err != nil {
		t.Fatal(err)
	}
	if err := vfs.MkdirAll(cfg.Fs, "/var/lib/kairos/extensions", 0755); err != nil {
		t.Fatal(err)
	}
	if err := cfg.Fs.WriteFile("/var/lib/kairos/extensions/tools.sysext.raw", []byte("installed"), 0644); err != nil {
		t.Fatal(err)
	}

	if err := installer.Install(cfg, "file:/src/tools.sysext.raw", "/var/lib/kairos/extensions"); err == nil {
		t.Fatal("Install reported success for a source that cannot be read")
	}

	assertFileContent(t, cfg, "/var/lib/kairos/extensions/tools.sysext.raw", "installed")
	assertOnlyEntries(t, cfg, "/var/lib/kairos/extensions", "tools.sysext.raw")
}

// A successful copy replaces the file and leaves nothing else behind, not
// even a temporary file an earlier interrupted copy left in the target.
func TestInstallReplacesAnInstalledExtension(t *testing.T) {
	cfg, _, _ := testConfig(t, nil)
	if err := vfs.MkdirAll(cfg.Fs, "/src", 0755); err != nil {
		t.Fatal(err)
	}
	if err := cfg.Fs.WriteFile("/src/tools.sysext.raw", []byte("new"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := vfs.MkdirAll(cfg.Fs, "/var/lib/kairos/extensions", 0755); err != nil {
		t.Fatal(err)
	}
	if err := cfg.Fs.WriteFile("/var/lib/kairos/extensions/tools.sysext.raw", []byte("old and longer"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := cfg.Fs.WriteFile("/var/lib/kairos/extensions/.tools.sysext.raw.partial", []byte("stale"), 0600); err != nil {
		t.Fatal(err)
	}

	if err := installer.Install(cfg, "file:/src/tools.sysext.raw", "/var/lib/kairos/extensions"); err != nil {
		t.Fatal(err)
	}

	assertFileContent(t, cfg, "/var/lib/kairos/extensions/tools.sysext.raw", "new")
	assertOnlyEntries(t, cfg, "/var/lib/kairos/extensions", "tools.sysext.raw")
}

func assertFileContent(t *testing.T, cfg *sdkConfig.Config, path, want string) {
	t.Helper()
	got, err := cfg.Fs.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != want {
		t.Fatalf("%s holds %q, want %q", path, got, want)
	}
}

func assertOnlyEntries(t *testing.T, cfg *sdkConfig.Config, dir string, want ...string) {
	t.Helper()
	entries, err := cfg.Fs.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var present []string
	for _, entry := range entries {
		present = append(present, entry.Name())
	}
	if strings.Join(present, ",") != strings.Join(want, ",") {
		t.Fatalf("%s holds %q, want %q", dir, present, want)
	}
}
