package extensions

import (
	sdkextensions "github.com/kairos-io/kairos/v4/sdk/extensions"
)

// TagCompat says whether one published tag of a layer fits a host.
type TagCompat struct {
	// Tag is the published version.
	Tag string `json:"tag"`
	// Compatible is true when the tag fits the host. It is also true when the
	// host is unknown, since nothing can be ruled out then.
	Compatible bool `json:"compatible"`
	// Kernel is the kernel a kernel module tag was built for.
	Kernel string `json:"kernel,omitempty"`
	// KernelCompat and HadronCompat are the ranges the catalog claims.
	KernelCompat string `json:"kernelCompat,omitempty"`
	HadronCompat string `json:"hadronCompat,omitempty"`
	// Reason says why the tag does not fit. Empty when it does.
	Reason string `json:"reason,omitempty"`
}

// LayerCompat says whether a layer has a tag that fits a host.
type LayerCompat struct {
	Name string `json:"name"`
	// Compatible is true when at least one tag fits the host, so a bare name
	// resolves to something that loads.
	Compatible bool `json:"compatible"`
	// Resolves is the tag a bare name picks for the host, empty when none fits.
	Resolves string `json:"resolves,omitempty"`
	// Reason says why no tag fits. Empty when one does.
	Reason string      `json:"reason,omitempty"`
	Tags   []TagCompat `json:"tags"`
}

// CatalogCompat is the compatibility of every layer of one catalog with a
// host. Nothing is left out: a layer that does not fit is listed as such.
type CatalogCompat struct {
	Layers []LayerCompat `json:"layers"`
}

// Compat reports, for every layer and tag of the catalog, whether it fits
// host. It uses the same filter a build resolves with, so what it reports is
// what the build would pick. The architecture only decides which tag a bare
// name resolves to.
func Compat(catalog sdkextensions.Catalog, architecture string, host sdkextensions.Host) CatalogCompat {
	report := CatalogCompat{Layers: make([]LayerCompat, 0, len(catalog.Layers))}
	for _, layer := range catalog.Layers {
		entry := LayerCompat{Name: layer.Name, Tags: make([]TagCompat, 0, len(layer.Tags))}
		for _, tag := range layer.Tags {
			fits := tag.Fits(host)
			item := TagCompat{
				Tag:          tag.Version,
				Compatible:   fits,
				Kernel:       tag.Kernel,
				KernelCompat: tag.KernelCompat,
				HadronCompat: tag.HadronCompat,
			}
			if fits {
				entry.Compatible = true
			} else if _, err := catalog.Resolve(layer.Name, tag.Version, architecture, host); err != nil {
				// Naming the tag makes Resolve check the fit before anything
				// else, so this is the reason, worded as a build reports it.
				item.Reason = err.Error()
			}
			entry.Tags = append(entry.Tags, item)
		}
		resolved, err := catalog.Resolve(layer.Name, "", architecture, host)
		switch {
		case err == nil:
			entry.Resolves = resolved.Version
		case !entry.Compatible:
			entry.Reason = err.Error()
		}
		report.Layers = append(report.Layers, entry)
	}
	return report
}
