package handlers_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/kairos-io/kairos/auroraboot/pkg/handlers"
	sdkextensions "github.com/kairos-io/kairos/v4/sdk/extensions"
	"github.com/labstack/echo/v4"
)

// kernelCatalog is shaped like the published hadron-layers index: drbd has a
// build per kernel, git makes no kernel claim.
const kernelCatalog = `{
  "repo": "kairos-io/hadron-layers",
  "layers": [
    {"name": "drbd", "latest": "9.3.5-k7.3.7", "tags": [
      {"tag": "9.3.5-k7.3.7", "kernel": "7.3.7", "kernel_compat": "7.3.7", "hadron_compat": "*",
       "sysext": {"amd64": {"oci": "ghcr.io/kairos-io/hadron-layers/sysext/drbd@sha256:1111111111111111111111111111111111111111111111111111111111111111"}}},
      {"tag": "9.3.5-k7.3.5", "kernel": "7.3.5", "kernel_compat": "7.3.5", "hadron_compat": "*",
       "sysext": {"amd64": {"oci": "ghcr.io/kairos-io/hadron-layers/sysext/drbd@sha256:2222222222222222222222222222222222222222222222222222222222222222"}}}
    ]},
    {"name": "git", "latest": "2.55.0", "tags": [
      {"tag": "2.55.0", "kernel_compat": "*", "hadron_compat": "*",
       "sysext": {"amd64": {"oci": "ghcr.io/kairos-io/hadron-layers/sysext/git@sha256:3333333333333333333333333333333333333333333333333333333333333333"}}}
    ]}
  ]
}`

var _ = Describe("ExtensionCatalogHandler Compat", func() {
	var (
		e       *echo.Echo
		catalog *httptest.Server
		handler *handlers.ExtensionCatalogHandler
		asked   []string
	)

	BeforeEach(func() {
		e = echo.New()
		catalog = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(kernelCatalog))
		}))
		DeferCleanup(catalog.Close)
		asked = nil
		handler = handlers.NewExtensionCatalogHandler().WithBaseHost(func(_ context.Context, image string) sdkextensions.Host {
			asked = append(asked, image)
			return sdkextensions.Host{Kernel: "7.3.5-hadron", Hadron: "v0.7.0"}
		})
	})

	get := func(query url.Values) (*httptest.ResponseRecorder, handlers.ExtensionCatalogCompatResponse) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/extension-catalog/compat?"+query.Encode(), nil)
		rec := httptest.NewRecorder()
		Expect(handler.Compat(e.NewContext(req, rec))).To(Succeed())
		var resp handlers.ExtensionCatalogCompatResponse
		if rec.Code == http.StatusOK {
			Expect(json.Unmarshal(rec.Body.Bytes(), &resp)).To(Succeed())
		}
		return rec, resp
	}

	layer := func(resp handlers.ExtensionCatalogCompatResponse, name string) (index int) {
		for i, l := range resp.Layers {
			if l.Name == name {
				return i
			}
		}
		Fail("layer " + name + " is not in the response")
		return -1
	}

	It("reads the host from the base image and marks each layer and tag", func() {
		rec, resp := get(url.Values{"catalog": {catalog.URL}, "arch": {"amd64"}, "baseImage": {"ghcr.io/kairos-io/hadron:v0.7.0"}})
		Expect(rec.Code).To(Equal(http.StatusOK))
		Expect(asked).To(Equal([]string{"ghcr.io/kairos-io/hadron:v0.7.0"}))
		Expect(resp.HostKnown).To(BeTrue())
		Expect(resp.Host).To(Equal(handlers.ExtensionHost{Kernel: "7.3.5-hadron", Hadron: "v0.7.0"}))
		Expect(resp.Layers).To(HaveLen(2))

		drbd := resp.Layers[layer(resp, "drbd")]
		Expect(drbd.Compatible).To(BeTrue())
		Expect(drbd.Resolves).To(Equal("9.3.5-k7.3.5"))
		Expect(drbd.Tags).To(HaveLen(2))
		for _, tag := range drbd.Tags {
			switch tag.Tag {
			case "9.3.5-k7.3.5":
				Expect(tag.Compatible).To(BeTrue())
			case "9.3.5-k7.3.7":
				Expect(tag.Compatible).To(BeFalse())
				Expect(tag.Reason).To(ContainSubstring("7.3.7"))
			}
		}
		Expect(resp.Layers[layer(resp, "git")].Compatible).To(BeTrue())
	})

	It("lists an incompatible layer instead of hiding it", func() {
		handler = handlers.NewExtensionCatalogHandler()
		rec, resp := get(url.Values{"catalog": {catalog.URL}, "arch": {"amd64"}, "kernel": {"6.1.0"}, "hadron": {"v0.7.0"}})
		Expect(rec.Code).To(Equal(http.StatusOK))
		drbd := resp.Layers[layer(resp, "drbd")]
		Expect(drbd.Compatible).To(BeFalse())
		Expect(drbd.Resolves).To(BeEmpty())
		Expect(drbd.Reason).To(ContainSubstring("6.1.0"))
		Expect(drbd.Tags).To(HaveLen(2))
	})

	It("lets an explicit kernel win over the base image", func() {
		_, resp := get(url.Values{"catalog": {catalog.URL}, "arch": {"amd64"}, "baseImage": {"ghcr.io/kairos-io/hadron:v0.7.0"}, "kernel": {"7.3.7"}})
		Expect(asked).To(BeEmpty())
		Expect(resp.Host).To(Equal(handlers.ExtensionHost{Kernel: "7.3.7"}))
		Expect(resp.Layers[layer(resp, "drbd")].Resolves).To(Equal("9.3.5-k7.3.7"))
	})

	It("says the host is unknown, and rules nothing out, when it cannot be told", func() {
		handler = handlers.NewExtensionCatalogHandler().WithBaseHost(func(context.Context, string) sdkextensions.Host {
			return sdkextensions.Host{}
		})
		_, resp := get(url.Values{"catalog": {catalog.URL}, "arch": {"amd64"}, "baseImage": {"docker.io/library/ubuntu:24.04"}})
		Expect(resp.HostKnown).To(BeFalse())
		for _, l := range resp.Layers {
			Expect(l.Compatible).To(BeTrue(), l.Name)
		}
	})

	DescribeTable("rejects a request it cannot answer",
		func(query url.Values, want string) {
			rec, _ := get(query)
			Expect(rec.Code).To(Equal(http.StatusBadRequest))
			Expect(rec.Body.String()).To(ContainSubstring(want))
			Expect(asked).To(BeEmpty())
		},
		Entry("no catalog", url.Values{"arch": {"amd64"}}, "catalog"),
		Entry("a catalog that is a file path", url.Values{"catalog": {"/etc/passwd"}, "arch": {"amd64"}}, "http or https"),
		Entry("no architecture", url.Values{"catalog": {"https://example.test/releases.json"}}, "arch"),
		Entry("a base image that is a flag", url.Values{"catalog": {"https://example.test/releases.json"}, "arch": {"amd64"}, "baseImage": {"--privileged"}}, "baseImage"),
	)

	It("answers 502 when the catalog cannot be read", func() {
		failing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "nope", http.StatusInternalServerError)
		}))
		DeferCleanup(failing.Close)
		rec, _ := get(url.Values{"catalog": {failing.URL}, "arch": {"amd64"}})
		Expect(rec.Code).To(Equal(http.StatusBadGateway))
		Expect(strings.ToLower(rec.Body.String())).To(ContainSubstring("catalog"))
	})
})
