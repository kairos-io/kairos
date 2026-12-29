// Package extensions parses and resolves published system extension catalogs.
package extensions

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/Masterminds/semver/v3"
)

var (
	immutableOCIReference = regexp.MustCompile(`^[^@[:space:]]+@sha256:[0-9a-fA-F]{64}$`)

	// kernelRelease picks the numeric version out of a kernel release such as
	// "7.3.7-hadron" or "6.12.0-arch1-1".
	kernelRelease = regexp.MustCompile(`^v?(\d+)\.(\d+)(?:\.(\d+))?`)
	// kernelSeries is a series claim such as "7.3.x" or "7.x".
	kernelSeries = regexp.MustCompile(`^(\d+)(?:\.(\d+))?\.x$`)
)

// anyCompat is the value of kernel_compat and hadron_compat that makes no
// claim. A missing field means the same.
const anyCompat = "*"

// Catalog describes the extension layers published by a repository.
type Catalog struct {
	Repository string  `json:"repo"`
	Layers     []Layer `json:"layers"`
}

// Layer describes the available versions of one extension layer.
type Layer struct {
	Name   string `json:"name"`
	Latest string `json:"latest"`
	Tags   []Tag  `json:"tags"`
}

// Tag describes the artifacts published for one layer version.
type Tag struct {
	Version string              `json:"tag"`
	Sysext  map[string]Artifact `json:"sysext"`
	// Kernel is the kernel a kernel module layer was built for, such as
	// "7.3.7". Layers without a kernel module leave it empty.
	Kernel string `json:"kernel,omitempty"`
	// KernelCompat says which kernels the tag loads on: "*" for any, an exact
	// kernel such as "7.3.7", or a series such as "7.3.x". Empty means "*".
	KernelCompat string `json:"kernel_compat,omitempty"`
	// HadronCompat is a semver range of Hadron releases the tag works on, or
	// "*" for any. Empty means "*".
	HadronCompat string `json:"hadron_compat,omitempty"`
}

// Host describes the system a layer is resolved for. A field left empty is
// unknown and filters nothing, so the zero Host selects as if there were no
// compatibility data at all.
type Host struct {
	// Kernel is a kernel release, "7.3.7-hadron" or "7.3.7". Only the numeric
	// version is compared.
	Kernel string
	// Hadron is the Hadron release, such as "0.5.1". Leave it empty on a node
	// that does not run Hadron.
	Hadron string
}

// KernelVersion returns the numeric kernel version of the host, "7.3.7" for
// "7.3.7-hadron". A release with no leading version is returned as it is.
func (host Host) KernelVersion() string {
	return normalizeKernel(host.Kernel)
}

func normalizeKernel(release string) string {
	release = strings.TrimSpace(release)
	match := kernelRelease.FindStringSubmatch(release)
	if match == nil {
		return release
	}
	patch := match[3]
	if patch == "" {
		patch = "0"
	}
	return match[1] + "." + match[2] + "." + patch
}

// Artifact identifies a published system extension image.
type Artifact struct {
	OCI string `json:"oci"`
}

// Resolved identifies one immutable system extension artifact.
type Resolved struct {
	Repository   string
	Name         string
	Version      string
	Architecture string
	OCI          string
}

// Parse reads a catalog JSON document.
func Parse(reader io.Reader) (Catalog, error) {
	var catalog Catalog
	if err := json.NewDecoder(reader).Decode(&catalog); err != nil {
		return Catalog{}, fmt.Errorf("parse extension catalog: %w", err)
	}
	return catalog, nil
}

// Resolve finds an immutable system extension artifact for host.
//
// An empty version means the newest version the layer publishes that fits the
// host. A version that matches a published tag exactly selects that tag, so
// tags that are not valid semver still work. Anything else is read as a semver
// constraint (see
// https://github.com/Masterminds/semver#checking-version-constraints) and the
// highest published version satisfying it wins.
//
// Only tags that fit the host are considered (see Tag.Fits). A version that
// is asked for by name and does not fit is an error, never a silent other
// tag. Pass the zero Host to filter nothing.
func (catalog Catalog) Resolve(name, version, architecture string, host Host) (Resolved, error) {
	for _, layer := range catalog.Layers {
		if layer.Name != name {
			continue
		}

		resolvedVersion, err := layer.resolveVersion(version, host)
		if err != nil {
			return Resolved{}, err
		}
		for _, tag := range layer.Tags {
			if tag.Version != resolvedVersion {
				continue
			}

			artifact, found := tag.Sysext[architecture]
			if !found {
				// A layer can be published as a base image only, with its
				// system extension build switched off on purpose. Saying the
				// architecture is unavailable sends the reader looking for a
				// node of another architecture, and there is none to find.
				if len(tag.Sysext) == 0 {
					return Resolved{}, fmt.Errorf("layer %q version %q publishes no system extension image", name, resolvedVersion)
				}
				return Resolved{}, fmt.Errorf("architecture %q is not available for layer %q version %q", architecture, name, resolvedVersion)
			}
			if !immutableOCIReference.MatchString(artifact.OCI) {
				return Resolved{}, fmt.Errorf("OCI reference for layer %q version %q architecture %q must end with @sha256: and 64 hexadecimal characters", name, resolvedVersion, architecture)
			}

			return Resolved{
				Repository:   catalog.Repository,
				Name:         name,
				Version:      resolvedVersion,
				Architecture: architecture,
				OCI:          artifact.OCI,
			}, nil
		}
		return Resolved{}, fmt.Errorf("version %q is not available for layer %q", resolvedVersion, name)
	}

	return Resolved{}, fmt.Errorf("layer %q is not available", name)
}

// resolveVersion turns a requested version into one published tag that fits
// host.
func (layer Layer) resolveVersion(requested string, host Host) (string, error) {
	if requested == "" {
		return layer.newest(host)
	}
	for _, tag := range layer.Tags {
		if tag.Version != requested {
			continue
		}
		if !tag.Fits(host) {
			return "", layer.misfit(tag, host)
		}
		return requested, nil
	}

	constraint, err := semver.NewConstraint(requested)
	if err != nil {
		// Not a published tag and not a constraint either: report the request
		// as the missing version rather than as a syntax error, which is what
		// it is from the caller's point of view.
		return requested, nil
	}

	var best, bestMisfit *semver.Version
	var bestTag string
	var misfit *Tag
	for i, tag := range layer.Tags {
		candidate, ok := tag.orderVersion()
		if !ok || !constraint.Check(candidate) {
			continue
		}
		if !tag.Fits(host) {
			if bestMisfit == nil || candidate.GreaterThan(bestMisfit) {
				bestMisfit, misfit = candidate, &layer.Tags[i]
			}
			continue
		}
		if best == nil || candidate.GreaterThan(best) {
			best, bestTag = candidate, tag.Version
		}
	}
	if best == nil {
		if misfit != nil {
			return "", layer.misfit(*misfit, host)
		}
		return "", fmt.Errorf("no version of layer %q satisfies %q", layer.Name, requested)
	}
	return bestTag, nil
}

// newest returns the tag to use when no version was asked for: the layer's own
// latest when it fits the host, else the highest semver tag that does.
func (layer Layer) newest(host Host) (string, error) {
	published := false
	for _, tag := range layer.Tags {
		if tag.Version != layer.Latest {
			continue
		}
		published = true
		if tag.Fits(host) {
			return layer.Latest, nil
		}
	}
	if !published {
		// Leave the missing tag to the caller, which names it in the error.
		return layer.Latest, nil
	}

	var best *semver.Version
	var bestTag string
	for _, tag := range layer.Tags {
		candidate, ok := tag.orderVersion()
		if !ok || !tag.Fits(host) {
			continue
		}
		if best == nil || candidate.GreaterThan(best) {
			best, bestTag = candidate, tag.Version
		}
	}
	if best == nil {
		return "", layer.noFit(host)
	}
	return bestTag, nil
}

// orderVersion is the version a tag is ordered and matched by. A kernel build
// such as "9.3.5-k7.3.7" parses as a semver prerelease, which sorts below the
// plain "9.3.5" and never satisfies a constraint like ">= 9.3", so such a tag
// is read as the release it was built from.
func (tag Tag) orderVersion() (*semver.Version, bool) {
	version, err := semver.NewVersion(tag.Version)
	if err != nil {
		return nil, false
	}
	if tag.Kernel != "" && version.Prerelease() != "" {
		core, err := semver.NewVersion(fmt.Sprintf("%d.%d.%d", version.Major(), version.Minor(), version.Patch()))
		if err == nil {
			return core, true
		}
	}
	return version, true
}

// Fits reports whether the tag works on host. kernel_compat has to be "*", the
// exact kernel of the host or a series that contains it, and hadron_compat has
// to be "*" or a semver range that contains the Hadron version. A field the
// host leaves empty, or one the tag does not set, filters nothing. A claim
// this code cannot read does not fit: it cannot be shown to load.
func (tag Tag) Fits(host Host) bool {
	return tag.fitsKernel(host) && tag.fitsHadron(host)
}

func (tag Tag) fitsKernel(host Host) bool {
	compat := strings.TrimSpace(tag.KernelCompat)
	if compat == "" || compat == anyCompat || strings.TrimSpace(host.Kernel) == "" {
		return true
	}
	kernel := host.KernelVersion()
	if series := kernelSeries.FindStringSubmatch(compat); series != nil {
		match := kernelRelease.FindStringSubmatch(kernel)
		if match == nil || match[1] != series[1] {
			return false
		}
		return series[2] == "" || match[2] == series[2]
	}
	return normalizeKernel(compat) == kernel
}

func (tag Tag) fitsHadron(host Host) bool {
	compat := strings.TrimSpace(tag.HadronCompat)
	if compat == "" || compat == anyCompat || strings.TrimSpace(host.Hadron) == "" {
		return true
	}
	constraint, err := semver.NewConstraint(compat)
	if err != nil {
		return false
	}
	version, err := semver.NewVersion(strings.TrimSpace(host.Hadron))
	if err != nil {
		// A host version that is not semver cannot be tested against a
		// range; treat it as unknown rather than refusing every layer.
		return true
	}
	// A release candidate or a build of a release works where the release
	// does, but the semver library never matches a prerelease against a range
	// that names none, so the range is tested on the release itself.
	release, err := version.SetPrerelease("")
	if err != nil {
		return true
	}
	release, err = release.SetMetadata("")
	if err != nil {
		return true
	}
	return constraint.Check(&release)
}

// misfit explains why one named tag does not fit the host.
func (layer Layer) misfit(tag Tag, host Host) error {
	var needs []string
	if !tag.fitsKernel(host) {
		needs = append(needs, fmt.Sprintf("kernel %s, the host runs %s", tag.KernelCompat, host.KernelVersion()))
	}
	if !tag.fitsHadron(host) {
		needs = append(needs, fmt.Sprintf("Hadron %s, the host runs %s", tag.HadronCompat, strings.TrimSpace(host.Hadron)))
	}
	return fmt.Errorf("version %q of layer %q does not fit this host: it needs %s%s",
		tag.Version, layer.Name, strings.Join(needs, " and "), layer.published())
}

// noFit explains why no tag of the layer fits the host.
func (layer Layer) noFit(host Host) error {
	var running []string
	if strings.TrimSpace(host.Kernel) != "" {
		running = append(running, "kernel "+host.KernelVersion())
	}
	if strings.TrimSpace(host.Hadron) != "" {
		running = append(running, "Hadron "+strings.TrimSpace(host.Hadron))
	}
	return fmt.Errorf("no version of layer %q fits this host (%s)%s",
		layer.Name, strings.Join(running, ", "), layer.published())
}

// published lists the kernels and Hadron ranges the layer has tags for, as a
// tail for an error message.
func (layer Layer) published() string {
	kernels := map[string]struct{}{}
	ranges := map[string]struct{}{}
	for _, tag := range layer.Tags {
		kernel := tag.Kernel
		if kernel == "" {
			kernel = strings.TrimSpace(tag.KernelCompat)
		}
		if kernel != "" && kernel != anyCompat {
			kernels[kernel] = struct{}{}
		}
		if compat := strings.TrimSpace(tag.HadronCompat); compat != "" && compat != anyCompat {
			ranges[compat] = struct{}{}
		}
	}
	var parts []string
	if len(kernels) > 0 {
		parts = append(parts, "kernels published: "+strings.Join(sortedKernels(kernels), ", "))
	}
	if len(ranges) > 0 {
		parts = append(parts, "Hadron ranges published: "+strings.Join(sortedKeys(ranges), ", "))
	}
	if len(parts) == 0 {
		return ""
	}
	return "; " + strings.Join(parts, "; ")
}

func sortedKeys(set map[string]struct{}) []string {
	keys := make([]string, 0, len(set))
	for key := range set {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// sortedKernels orders kernel versions numerically, so 7.3.10 follows 7.3.9.
// A series sorts after the exact kernels of the same release.
func sortedKernels(set map[string]struct{}) []string {
	kernels := sortedKeys(set)
	key := func(kernel string) [3]int {
		var out [3]int
		for i, part := range strings.SplitN(strings.TrimSuffix(kernel, ".x"), ".", 3) {
			out[i], _ = strconv.Atoi(part)
		}
		if strings.HasSuffix(kernel, ".x") {
			out[2] = 1 << 30
		}
		return out
	}
	sort.SliceStable(kernels, func(a, b int) bool {
		ka, kb := key(kernels[a]), key(kernels[b])
		for i := range ka {
			if ka[i] != kb[i] {
				return ka[i] < kb[i]
			}
		}
		return false
	})
	return kernels
}

// Catalogs is an ordered list of catalogs searched as one. Order is
// significant: the first catalog that publishes a name wins, so a node can put
// its own index ahead of the default one and override what a name means.
type Catalogs []Catalog

// Resolve finds an artifact in the first catalog that publishes name.
//
// Catalogs later in the list that publish the same name are returned as
// shadowed, identified by their repository, so the caller can say what it
// ignored. When no catalog resolves the name, the error carries every
// catalog's reason.
func (list Catalogs) Resolve(name, version, architecture string, host Host) (Resolved, []string, error) {
	var (
		resolved Resolved
		found    bool
		shadowed []string
		reasons  []error
	)
	for _, catalog := range list {
		candidate, err := catalog.Resolve(name, version, architecture, host)
		if err != nil {
			reasons = append(reasons, fmt.Errorf("catalog %s: %w", catalog.identity(), err))
			continue
		}
		if found {
			shadowed = append(shadowed, candidate.Repository)
			continue
		}
		resolved, found = candidate, true
	}
	if !found {
		if len(reasons) == 0 {
			return Resolved{}, nil, fmt.Errorf("extension %q cannot be resolved: no catalog is configured", name)
		}
		return Resolved{}, nil, fmt.Errorf("extension %q cannot be resolved: %w", name, errors.Join(reasons...))
	}
	return resolved, shadowed, nil
}

// identity names a catalog in an error message. The index carries the
// repository it was built from, which is more useful than its position, but it
// is optional, so fall back to something that is never empty.
func (catalog Catalog) identity() string {
	if catalog.Repository != "" {
		return catalog.Repository
	}
	return "(unnamed)"
}
