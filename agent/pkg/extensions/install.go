// Package extensions downloads system and configuration extensions into a
// directory. It sits below the action package so that both the agent's
// commands and the install-time hooks can install an extension: the action
// package imports the hooks, so the hooks cannot import it back.
package extensions

import (
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/distribution/reference"
	fsutils "github.com/kairos-io/kairos/v4/agent/pkg/utils/fs"
	"github.com/kairos-io/kairos/v4/sdk/extensions"
	sdkConfig "github.com/kairos-io/kairos/v4/sdk/types/config"
	extensiontypes "github.com/kairos-io/kairos/v4/sdk/types/extensions"
	sdkLogger "github.com/kairos-io/kairos/v4/sdk/types/logger"
	"github.com/twpayne/go-vfs/v5"
)

// ensureDir creates dir and any missing parent, and does nothing if it is
// already there.
//
// It cleans the path first because vfs.MkdirAll is not safe against a trailing
// slash: filepath.Dir strips the slash, so the recursion creates the leaf and
// the outer call then tries to create it a second time and returns a bare
// "file exists". See kairos-io/kairos#4535.
func ensureDir(cfg *sdkConfig.Config, dir string) error {
	dir = filepath.Clean(dir)
	if _, err := cfg.Fs.Stat(dir); !os.IsNotExist(err) {
		return nil
	}
	if err := vfs.MkdirAll(cfg.Fs, dir, 0755); err != nil {
		return fmt.Errorf("failed to create target dir %s: %w", dir, err)
	}
	return nil
}

// Install downloads the extension at uri into target, creating target when it
// does not exist yet.
func Install(cfg *sdkConfig.Config, uri, target string) error {
	download, err := parseURI(cfg, uri)
	if err != nil {
		return fmt.Errorf("failed to parse URI %s: %w", uri, err)
	}
	if err := ensureDir(cfg, target); err != nil {
		return err
	}
	return download.Download(target)
}

// ParseURI parses a URI and returns a SourceDownload
// implementation based on the scheme of the URI
func parseURI(cfg *sdkConfig.Config, uri string) (SourceDownload, error) {
	u, err := url.Parse(uri)
	if err != nil {
		return nil, err
	}
	scheme := u.Scheme
	value := u.Opaque
	if value == "" {
		value = filepath.Join(u.Host, u.Path)
	}
	switch scheme {
	case extensiontypes.SchemeOCI, extensiontypes.SchemeDocker, extensiontypes.SchemeContainer:
		n, err := reference.ParseNormalizedNamed(value)
		if err != nil {
			return nil, fmt.Errorf("invalid image reference %s", value)
		} else if reference.IsNameOnly(n) {
			value += ":latest"
		}
		return &dockerSource{value, cfg}, nil
	case extensiontypes.SchemeFile:
		return &fileSource{value, cfg}, nil
	case extensiontypes.SchemeHTTP, extensiontypes.SchemeHTTPS:
		// Pass the full uri including the protocol
		return &httpSource{uri, cfg}, nil
	default:
		return nil, fmt.Errorf("invalid URI reference %s", uri)
	}
}

// SourceDownload is an interface for downloading system extensions
// from different sources. It allows for different implementations
// for different sources of system extensions, such as files, directories,
// or docker images. The interface defines a single method, Download,
// which takes a destination path as an argument and returns an error
type SourceDownload interface {
	Download(string) error
}

// fileSource is a struct that implements the SourceDownload interface
// for downloading system extensions from a file. It has two fields,
// uri, which is the URI of the file to be downloaded and cfg which points to the Config
// The Download method takes a destination path as an argument and returns an error if the
// download fails.
type fileSource struct {
	uri string
	cfg *sdkConfig.Config
}

// Download streams the file to the destination with bounded memory usage
// Uses io.Copy instead of buffering the entire file to avoid OOM on pods with limited memory
//
// The copy goes to a temporary file next to the destination and is renamed
// over it only once complete, so a failed copy leaves an extension already
// installed under that name untouched. A source that already is the
// destination file is left as it is: opening the destination for writing
// would empty the source before it is read.
func (f *fileSource) Download(dst string) error {
	name := filepath.Base(f.uri)
	if err := checkExtensionFileName(f.uri, name); err != nil {
		return err
	}

	// Open source file for reading
	srcFile, err := f.cfg.Fs.Open(f.uri)
	if err != nil {
		return fmt.Errorf("failed to open file %s: %w", f.uri, err)
	}
	defer srcFile.Close()

	// Get file info for permissions
	stat, err := f.cfg.Fs.Stat(f.uri)
	if err != nil {
		return fmt.Errorf("failed to stat file %s: %w", f.uri, err)
	}

	dstFile := filepath.Join(dst, name)
	if dstStat, err := f.cfg.Fs.Stat(dstFile); err == nil && os.SameFile(stat, dstStat) {
		f.cfg.Logger.Logger.Info().Str("uri", f.uri).Str("target", dstFile).Msg("System extension is already in place, nothing to copy")
		return nil
	}

	// Create the temporary file with the same permissions as the source
	partial := filepath.Join(dst, "."+name+".partial")
	if _, err := f.cfg.Fs.Lstat(partial); err == nil {
		if err := f.cfg.Fs.Remove(partial); err != nil {
			return fmt.Errorf("failed to remove leftover file %s: %w", partial, err)
		}
	}
	partialHandle, err := f.cfg.Fs.OpenFile(partial, os.O_CREATE|os.O_EXCL|os.O_WRONLY, stat.Mode())
	if err != nil {
		return fmt.Errorf("failed to create file %s: %w", partial, err)
	}

	// Stream copy (bounded memory usage)
	f.cfg.Logger.Logger.Debug().Str("uri", f.uri).Str("target", dstFile).Msg("Copying system extension")
	_, copyErr := io.Copy(partialHandle, srcFile)
	closeErr := partialHandle.Close()
	if err := errors.Join(copyErr, closeErr); err != nil {
		_ = f.cfg.Fs.Remove(partial)
		return fmt.Errorf("failed to copy file %s to %s: %w", f.uri, dstFile, err)
	}
	if err := f.cfg.Fs.Rename(partial, dstFile); err != nil {
		_ = f.cfg.Fs.Remove(partial)
		return fmt.Errorf("failed to move %s to %s: %w", partial, dstFile, err)
	}

	return nil
}

type httpSource struct {
	uri string
	cfg *sdkConfig.Config
}

// Download fetches the extension into a temporary file next to the
// destination and renames it over the destination only once the transfer
// completed, so a failed download leaves an extension already installed under
// that name untouched and no truncated image behind.
func (h httpSource) Download(s string) error {
	name, err := extensionFileNameFromURI(h.uri)
	if err != nil {
		return err
	}
	target := filepath.Join(s, name)
	partial := filepath.Join(s, "."+name+".partial")
	if _, err := h.cfg.Fs.Lstat(partial); err == nil {
		if err := h.cfg.Fs.Remove(partial); err != nil {
			return fmt.Errorf("failed to remove leftover file %s: %w", partial, err)
		}
	}

	h.cfg.Logger.Logger.Debug().Str("uri", h.uri).Str("target", target).Msg("Downloading system extension")
	if err := h.cfg.Client.GetURL(sdkLogger.NewNullLogger(), h.uri, partial); err != nil {
		_ = h.cfg.Fs.Remove(partial)
		return fmt.Errorf("failed to download %s: %w", h.uri, err)
	}
	if err := h.cfg.Fs.Rename(partial, target); err != nil {
		_ = h.cfg.Fs.Remove(partial)
		return fmt.Errorf("failed to move %s to %s: %w", partial, target, err)
	}
	return nil
}

// extensionFileNameFromURI derives the on-disk filename for a downloaded
// extension from its source URI. It uses the basename of the URL path instead
// of the basename of the raw URI, so a `?token=...` query is not baked into
// the file name. A name with a query attached loses its `.raw` suffix, which
// ListExtensions relies on to find the extension again. Falls back to the raw
// basename when the URI does not parse or carries no path.
//
// The derived name is returned alongside the error, so a caller that wants to
// report the name does not have to derive it a second time.
func extensionFileNameFromURI(uri string) (string, error) {
	name := filepath.Base(uri)
	if u, err := url.Parse(uri); err == nil && u.Path != "" {
		name = filepath.Base(u.Path)
	}
	return name, checkExtensionFileName(uri, name)
}

// checkExtensionFileName refuses a name the merge could never pick up.
//
// ListExtensions keeps a directory entry only when its extension is ".raw", so
// a download written under any other name is dead the moment it lands: it is
// invisible to `sysext list`, to `sysext enable` and to the merge itself, and
// nothing in the log says so. Failing here turns that silent no-op into a
// diagnosis.
//
// A URL that carries the identity of the file in its query string rather than
// in its path is what made this worth checking. Pixiecore serves every
// artifact as `/_/file?name=<id>`, so the path basename of every extension in
// a netbooted node's `kairos.extensions=` is the literal string "file": one
// such extension installs as a file nothing will ever read, and two of them
// collide on that one name. See kairos-io/kairos#5369.
func checkExtensionFileName(uri, name string) error {
	if filepath.Ext(name) == ".raw" {
		return nil
	}
	return fmt.Errorf("the URI %s names the extension %q, and only a name ending in .raw is ever merged, so the download would be installed and then ignored", uri, name)
}

type dockerSource struct {
	uri string
	cfg *sdkConfig.Config
}

func (d dockerSource) Download(s string) error {
	// Download the file from the URI
	// and save it to the destination path
	err := d.cfg.ImageExtractor.ExtractImage(d.uri, s, "")
	if err != nil {
		return err
	}
	return nil
}

// FetchCatalogs downloads and parses the extension indexes at urls, in order.
//
// A catalog that cannot be fetched or parsed is logged and skipped rather than
// failing the call: with several catalogs configured, one unreachable index
// must not make every extension unresolvable. The error is returned only when
// no catalog at all could be read, so the caller can tell "nothing resolved
// because the name is unknown" from "nothing resolved because nothing was
// reachable".
func FetchCatalogs(cfg *sdkConfig.Config, urls []string) (extensions.Catalogs, error) {
	var (
		catalogs extensions.Catalogs
		failures []error
	)
	for _, url := range urls {
		catalog, err := fetchCatalog(cfg, url)
		if err != nil {
			cfg.Logger.Logger.Warn().Str("catalog", url).Err(err).Msg("Skipping unreadable extension catalog")
			failures = append(failures, fmt.Errorf("catalog %s: %w", url, err))
			continue
		}
		catalogs = append(catalogs, catalog)
	}
	if len(catalogs) == 0 && len(failures) > 0 {
		return nil, fmt.Errorf("no extension catalog could be read: %w", errors.Join(failures...))
	}
	return catalogs, nil
}

// fetchCatalog downloads one index through the configured HTTP client, which
// is what gives it the node's proxy and TLS settings.
func fetchCatalog(cfg *sdkConfig.Config, url string) (extensions.Catalog, error) {
	temporaryDir, err := fsutils.TempDir(cfg.Fs, "", "kairos-extension-catalog-")
	if err != nil {
		return extensions.Catalog{}, err
	}
	defer func() { _ = cfg.Fs.RemoveAll(temporaryDir) }()

	path := filepath.Join(temporaryDir, "releases.json")
	if err := cfg.Client.GetURL(cfg.Logger, url, path); err != nil {
		return extensions.Catalog{}, err
	}
	reader, err := cfg.Fs.Open(path)
	if err != nil {
		return extensions.Catalog{}, err
	}
	defer reader.Close()
	return extensions.Parse(reader)
}

// ExtensionURI turns one requested extension into a URI the install path can
// download, resolving a bare name against catalogs. An absolute path becomes a
// `file:` URI; a URI is passed through untouched.
//
// A bare name takes the newest tag that fits host, and a pinned version that
// does not fit it is an error. A reference is never matched against the host.
func ResolveURI(cfg *sdkConfig.Config, catalogs extensions.Catalogs, requested extensiontypes.Extension, host extensions.Host) (string, error) {
	if requested.IsReference() {
		if requested.Version != "" {
			return "", fmt.Errorf("extension %q refers to one image, it cannot also take version %q", requested.Name, requested.Version)
		}
		if strings.HasPrefix(requested.Name, "/") {
			return "file:" + requested.Name, nil
		}
		return requested.Name, nil
	}

	resolved, shadowed, err := catalogs.Resolve(requested.Name, requested.Version, cfg.Platform.GolangArch, host)
	if err != nil {
		return "", err
	}
	for _, repository := range shadowed {
		cfg.Logger.Logger.Info().
			Str("extension", requested.Name).
			Str("using", resolved.Repository).
			Str("shadowed", repository).
			Msg("Extension is published by more than one catalog, taking the first")
	}
	cfg.Logger.Logger.Info().
		Str("extension", requested.Name).
		Str("version", resolved.Version).
		Str("catalog", resolved.Repository).
		Str("artifact", resolved.OCI).
		Msg("Resolved extension")
	return "oci:" + resolved.OCI, nil
}

// InstallDeclared installs every extension in requested into target and
// returns the file names it installed there, in install order.
//
// The catalogs are fetched once, and only if some entry actually needs them,
// so a config that names nothing but URIs installs without network access to
// any index.
//
// Every entry downloads into its own staging directory inside target, and
// nothing is moved into target until all of them have been staged and their
// names checked against each other. Staging inside target keeps the move on
// one filesystem, so no image is written twice, and it records which file came
// from which entry. Without that, two entries resolving to the same file name
// overwrite each other and the node keeps one of the two versions asked for
// with nothing in the log to say which.
//
// Staging the whole set before moving any of it is what makes the refusal
// true. The name check used to run while the earlier entries were already in
// target, so "nothing was installed" named a state the node was not in: the
// images staged before the clash stayed on disk and were merged on the next
// boot. See kairos-io/kairos#5370.
//
// Names are resolved for the node the agent runs on, see DetectHost.
func InstallDeclared(cfg *sdkConfig.Config, requested extensiontypes.Extensions, target string) ([]string, error) {
	var host extensions.Host
	if requestedNeedsCatalog(requested) {
		host = DetectHost(cfg)
	}
	return InstallDeclaredFor(cfg, requested, target, host)
}

// InstallDeclaredFor is InstallDeclared for an explicit host, so what a name
// resolves to does not depend on the machine the code runs on.
func InstallDeclaredFor(cfg *sdkConfig.Config, requested extensiontypes.Extensions, target string, host extensions.Host) ([]string, error) {
	if len(requested) == 0 {
		return nil, nil
	}

	var catalogs extensions.Catalogs
	if requestedNeedsCatalog(requested) {
		var err error
		catalogs, err = FetchCatalogs(cfg, cfg.Extensions.CatalogURLs())
		if err != nil {
			return nil, err
		}
	}

	if err := ensureDir(cfg, target); err != nil {
		return nil, err
	}

	staged, err := stageDeclared(cfg, catalogs, requested, target, host)
	defer func() {
		for _, entry := range staged {
			if removeErr := cfg.Fs.RemoveAll(entry.staging); removeErr != nil {
				cfg.Logger.Logger.Warn().Str("dir", entry.staging).Err(removeErr).Msg("Could not remove the extension staging directory")
			}
		}
	}()
	if err != nil {
		return nil, err
	}

	return moveStaged(cfg, staged, target)
}

// stagedExtension is one declared extension downloaded into its own staging
// directory, with the names it put there in the order ReadDir returned them.
type stagedExtension struct {
	extension extensiontypes.Extension
	staging   string
	names     []string
	isDir     map[string]bool
}

// stageDeclared downloads every requested extension into its own staging
// directory under target and refuses a set in which two entries produce the
// same file name.
//
// The staged entries are returned on the error path too, so the caller can
// remove the directories that were created before the failure.
func stageDeclared(cfg *sdkConfig.Config, catalogs extensions.Catalogs, requested extensiontypes.Extensions, target string, host extensions.Host) ([]stagedExtension, error) {
	var staged []stagedExtension
	stagedBy := map[string]string{}
	for i, extension := range requested {
		uri, err := ResolveURI(cfg, catalogs, extension, host)
		if err != nil {
			return staged, fmt.Errorf("resolve extension %s: %w", extension, err)
		}

		entry, err := stageOne(cfg, uri, filepath.Join(target, fmt.Sprintf(".staging-%d", i)), extension, stagedBy)
		staged = append(staged, entry)
		if err != nil {
			return staged, err
		}
	}
	return staged, nil
}

// stageOne downloads one extension into staging and records the names it
// produced there, rejecting a name an earlier entry already staged.
//
// The returned entry always carries its staging path, including on the error
// path, because the directory may exist even when the download failed
// part-way.
func stageOne(cfg *sdkConfig.Config, uri, staging string, extension extensiontypes.Extension, stagedBy map[string]string) (stagedExtension, error) {
	entry := stagedExtension{extension: extension, staging: staging, isDir: map[string]bool{}}

	if err := Install(cfg, uri, staging); err != nil {
		return entry, fmt.Errorf("install extension %s: %w", extension, err)
	}

	dirEntries, err := cfg.Fs.ReadDir(staging)
	if err != nil {
		if os.IsNotExist(err) {
			return entry, nil
		}
		return entry, fmt.Errorf("reading what extension %s installed: %w", extension, err)
	}

	for _, dirEntry := range dirEntries {
		name := dirEntry.Name()
		if owner, clash := stagedBy[name]; clash {
			return entry, fmt.Errorf("extensions %s and %s both install %s: only one of the two would survive, so nothing was installed", owner, extension, name)
		}
		stagedBy[name] = extension.String()
		entry.names = append(entry.names, name)
		entry.isDir[name] = dirEntry.IsDir()
	}
	return entry, nil
}

// moveStaged moves every staged file into target and returns the file names it
// installed, in install order. Directories are moved but not reported, which
// is what an OCI source produces alongside the image.
//
// A rename can still fail here, and there is no filesystem transaction to undo
// the ones that already succeeded, so the error names what is on the node
// instead of claiming nothing is.
func moveStaged(cfg *sdkConfig.Config, staged []stagedExtension, target string) ([]string, error) {
	var installed, moved []string
	for _, entry := range staged {
		for _, name := range entry.names {
			if err := cfg.Fs.Rename(filepath.Join(entry.staging, name), filepath.Join(target, name)); err != nil {
				return nil, fmt.Errorf("moving %s from extension %s into %s%s: %w", name, entry.extension, target, alreadyInTarget(moved), err)
			}
			moved = append(moved, name)
			if !entry.isDir[name] {
				installed = append(installed, name)
			}
		}
		cfg.Logger.Logger.Info().Str("extension", entry.extension.String()).Str("target", target).Msg("Installed extension")
	}
	return installed, nil
}

// alreadyInTarget renders the clause naming what a failed move leaves behind,
// so the operator is not left to guess which half of the set reached the node.
func alreadyInTarget(moved []string) string {
	if len(moved) == 0 {
		return ", and nothing was installed"
	}
	return ", after installing " + strings.Join(moved, ", ")
}

// requestedNeedsCatalog reports whether any entry has to be looked up by name.
func requestedNeedsCatalog(requested extensiontypes.Extensions) bool {
	for _, extension := range requested {
		if !extension.IsReference() {
			return true
		}
	}
	return false
}
