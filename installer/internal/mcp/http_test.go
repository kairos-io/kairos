package mcp

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// endpointPath is where these specs mount the handler. The real route is
// registered by the package that owns the web installer's router; this is only
// so a spec has a URL to talk to.
const endpointPath = "/mcp"

// httpServer serves s over the real streamable HTTP transport and returns the
// endpoint, so the specs below exercise what an agent on the network reaches
// rather than an in-memory pipe.
func httpServer(s *Server) string {
	GinkgoHelper()

	mux := http.NewServeMux()
	mux.Handle(endpointPath, handlerFor(s))

	ts := httptest.NewServer(mux)
	DeferCleanup(ts.Close)

	return ts.URL + endpointPath
}

func httpClient(endpoint string) *mcp.ClientSession {
	GinkgoHelper()

	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "v1"}, nil)
	session, err := client.Connect(context.Background(), &mcp.StreamableClientTransport{Endpoint: endpoint}, nil)
	Expect(err).ToNot(HaveOccurred(), "connecting over HTTP")
	DeferCleanup(func() { session.Close() })

	return session
}

// postToolsList sends a tools/list request to endpoint with the given extra
// headers and returns the status code.
func postToolsList(endpoint string, headers map[string]string) int {
	GinkgoHelper()

	req, err := http.NewRequest(http.MethodPost, endpoint, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	Expect(err).ToNot(HaveOccurred())
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}

	resp, err := http.DefaultClient.Do(req)
	Expect(err).ToNot(HaveOccurred())
	defer resp.Body.Close()

	return resp.StatusCode
}

var _ = Describe("the MCP HTTP transport", func() {
	It("makes the tools reachable", func() {
		s := newFakeServer(nil)
		session := httpClient(httpServer(s))

		tools, err := session.ListTools(context.Background(), nil)
		Expect(err).ToNot(HaveOccurred(), "listing tools over HTTP")
		Expect(tools.Tools).ToNot(BeEmpty(), "no tools advertised over HTTP")

		res := call(session, ToolListDisks, listDisksInput{})
		Expect(res.IsError).To(BeFalse(), "list_disks over HTTP: %s", resultText(res))
		Expect(resultText(res)).To(ContainSubstring("/dev/sda"))
	})

	// The stdio server got one install per process because it got one client per
	// process. Over HTTP anyone can open a second session, so the guard has to
	// live on the shared Server or a client gets a second wipe by reconnecting.
	It("refuses a second install on a new session", func() {
		fake := &fakeInstaller{agentBin: "/usr/bin/kairos-agent"}
		s := newFakeServer(func(s *Server) { s.installer = fake })
		endpoint := httpServer(s)

		args := installInput{Device: "/dev/sda", Confirm: true, FinishAction: FinishNone}

		first := call(httpClient(endpoint), ToolInstall, args)
		Expect(first.IsError).To(BeFalse(), "first install: %s", resultText(first))

		second := call(httpClient(endpoint), ToolInstall, args)
		Expect(second.IsError).To(BeTrue(), "a second HTTP session was allowed to install again")
		Expect(fake.calls).To(Equal(1), "the installer should have run once")
	})

	// A person driving the TUI has a browser on the same machine. Without this,
	// any page they open could POST an install to the installer's port.
	It("rejects a cross-origin POST", func() {
		endpoint := httpServer(newFakeServer(nil))

		status := postToolsList(endpoint, map[string]string{"Sec-Fetch-Site": "cross-site"})

		Expect(status).To(Equal(http.StatusForbidden), "a cross-site POST")
	})

	// The cross-origin wrapper is a browser control, not an authorization one:
	// http.CrossOriginProtection decides on Sec-Fetch-Site and Origin, and a
	// non-browser caller sends neither. Pinning that here so the spec above is
	// not read as saying the port is protected. Anything that can reach it can
	// call every tool, which is the same exposure the web UI has on :8080 today.
	It("does not reject a request with no browser headers", func() {
		endpoint := httpServer(newFakeServer(nil))

		status := postToolsList(endpoint, map[string]string{"Accept": "application/json, text/event-stream"})

		Expect(status).ToNot(Equal(http.StatusForbidden),
			"a plain POST with no Origin and no Sec-Fetch-Site was rejected: "+
				"the cross-origin wrapper is not what keeps a non-browser caller out")
	})
})
