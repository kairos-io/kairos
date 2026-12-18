package handlers

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/kairos-io/kairos/auroraboot/pkg/builder"
	"github.com/kairos-io/kairos/auroraboot/pkg/extensions"
	sdkextensions "github.com/kairos-io/kairos/v4/sdk/extensions"
	"github.com/labstack/echo/v4"
)

// extensionCatalogCompatTimeout bounds one compatibility lookup: reading the
// catalog, and running the base image to read its kernel, which pulls it when
// the server does not have it yet.
const extensionCatalogCompatTimeout = 3 * time.Minute

// ExtensionCatalogHandler answers questions about the extension catalogs a
// build resolves names against.
type ExtensionCatalogHandler struct {
	// loadCatalog reads a catalog. Replaced in tests.
	loadCatalog func(ctx context.Context, source string) (sdkextensions.Catalog, error)
	// baseHost reads the kernel and Hadron version of a base image. Replaced
	// in tests. Without a container runtime it reads nothing, and then no
	// layer is ruled out.
	baseHost func(ctx context.Context, image string) sdkextensions.Host
}

// NewExtensionCatalogHandler returns a handler that reads catalogs over http
// and base images through the local container runtime.
func NewExtensionCatalogHandler() *ExtensionCatalogHandler {
	return &ExtensionCatalogHandler{
		loadCatalog: extensions.LoadCatalog,
		baseHost:    extensions.ImageHost,
	}
}

// WithBaseHost replaces how the kernel and Hadron version of a base image are
// read. It returns the handler for chaining.
func (h *ExtensionCatalogHandler) WithBaseHost(read func(ctx context.Context, image string) sdkextensions.Host) *ExtensionCatalogHandler {
	h.baseHost = read
	return h
}

// ExtensionHost is the system a layer has to work on: the kernel and the Hadron
// version of the base image of a build. An empty field is unknown and rules
// nothing out.
type ExtensionHost struct {
	Kernel string `json:"kernel,omitempty"`
	Hadron string `json:"hadron,omitempty"`
}

// ExtensionCatalogCompatResponse is the body of GET
// /api/v1/extension-catalog/compat.
type ExtensionCatalogCompatResponse struct {
	// Catalog is the catalog that was read.
	Catalog string `json:"catalog"`
	// Host is what the layers were checked against.
	Host ExtensionHost `json:"host"`
	// HostKnown is false when neither the kernel nor the Hadron version could
	// be told. Every layer is then reported compatible, because nothing was
	// checked, and a client should not present that as a finding.
	HostKnown bool `json:"hostKnown"`
	// Layers lists every layer of the catalog, compatible or not.
	Layers []extensions.LayerCompat `json:"layers"`
}

// Compat handles GET /api/v1/extension-catalog/compat.
//
//	@Summary		Check which extension layers fit a base image
//	@Description	Reads an extension catalog and says, for every layer and every tag, whether it works with the kernel and the Hadron version of a base image, using the same rules a build resolves with. Nothing is hidden: a layer that does not fit is listed with the reason. The host is the baseImage, read through the server's container runtime, or an explicit kernel and hadron, which win. When the host cannot be told, hostKnown is false and every layer is reported compatible.
//	@Tags			Extensions
//	@Produce		json
//	@Security		AdminBearer
//	@Param			catalog		query		string	true	"Catalog URL (http or https)"
//	@Param			arch		query		string	true	"Architecture of the build: amd64, arm64 or riscv64"
//	@Param			baseImage	query		string	false	"Base image of the build"
//	@Param			kernel		query		string	false	"Kernel release of the base, such as 7.3.7"
//	@Param			hadron		query		string	false	"Hadron version of the base, such as v0.7.0"
//	@Success		200			{object}	ExtensionCatalogCompatResponse
//	@Failure		400			{object}	APIError
//	@Failure		502			{object}	APIError
//	@Router			/api/v1/extension-catalog/compat [get]
func (h *ExtensionCatalogHandler) Compat(c echo.Context) error {
	source := strings.TrimSpace(c.QueryParam("catalog"))
	if err := validateCatalogURL(source); err != nil {
		return c.JSON(http.StatusBadRequest, APIError{Error: "catalog: " + err.Error()})
	}
	arch := strings.TrimSpace(c.QueryParam("arch"))
	switch arch {
	case "amd64", "arm64", "riscv64":
	default:
		return c.JSON(http.StatusBadRequest, APIError{Error: "arch must be amd64, arm64, or riscv64"})
	}
	baseImage := strings.TrimSpace(c.QueryParam("baseImage"))
	if baseImage != "" {
		// The reference becomes an argument of docker run, where a leading
		// dash would be read as one of its options.
		if err := builder.ValidateImageRef("baseImage", baseImage); err != nil || strings.HasPrefix(baseImage, "-") {
			return c.JSON(http.StatusBadRequest, APIError{Error: "invalid baseImage " + strconv.Quote(baseImage) + ": not an image reference"})
		}
	}

	ctx, cancel := context.WithTimeout(c.Request().Context(), extensionCatalogCompatTimeout)
	defer cancel()

	host := sdkextensions.Host{
		Kernel: strings.TrimSpace(c.QueryParam("kernel")),
		Hadron: strings.TrimSpace(c.QueryParam("hadron")),
	}
	if host == (sdkextensions.Host{}) && baseImage != "" {
		host = h.baseHost(ctx, baseImage)
	}

	catalog, err := h.loadCatalog(ctx, source)
	if err != nil {
		return c.JSON(http.StatusBadGateway, APIError{Error: "could not read the catalog", Detail: err.Error()})
	}
	report := extensions.Compat(catalog, arch, host)
	return c.JSON(http.StatusOK, ExtensionCatalogCompatResponse{
		Catalog:   source,
		Host:      ExtensionHost{Kernel: host.Kernel, Hadron: host.Hadron},
		HostKnown: host != (sdkextensions.Host{}),
		Layers:    report.Layers,
	})
}
