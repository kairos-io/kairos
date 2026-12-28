package config_test

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/kairos-io/kairos/auroraboot/internal/config"
)

var _ = Describe("downloadFile", func() {
	It("returns the body of a normal response", func() {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte("#cloud-config\nhostname: test\n"))
		}))
		defer srv.Close()

		content, err := config.DownloadFile(srv.URL)
		Expect(err).NotTo(HaveOccurred())
		Expect(content).To(Equal("#cloud-config\nhostname: test\n"))
	})

	It("fails on a non-200 status", func() {
		srv := httptest.NewServer(http.NotFoundHandler())
		defer srv.Close()

		_, err := config.DownloadFile(srv.URL)
		Expect(err).To(MatchError(ContainSubstring("bad status")))
	})

	It("times out when the server stalls after sending headers", func() {
		restore := config.SetConfigDownloadTimeout(200 * time.Millisecond)
		defer restore()

		release := make(chan struct{})
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Length", "100")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("partial"))
			w.(http.Flusher).Flush()
			select {
			case <-release:
			case <-r.Context().Done():
			}
		}))
		defer srv.Close()
		defer close(release)

		start := time.Now()
		_, err := config.DownloadFile(srv.URL)
		Expect(err).To(HaveOccurred())
		Expect(time.Since(start)).To(BeNumerically("<", 5*time.Second))
	})

	It("refuses a declared Content-Length over the limit without reading the body", func() {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Length", strconv.Itoa(config.MaxConfigDownloadSize+1))
			w.WriteHeader(http.StatusOK)
		}))
		defer srv.Close()

		_, err := config.DownloadFile(srv.URL)
		Expect(err).To(MatchError(ContainSubstring("byte limit")))
	})

	It("refuses a chunked body that grows over the limit", func() {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
			chunk := []byte(strings.Repeat("a", 1<<20))
			for i := 0; i < 11; i++ {
				if _, err := w.Write(chunk); err != nil {
					return
				}
				w.(http.Flusher).Flush()
			}
		}))
		defer srv.Close()

		_, err := config.DownloadFile(srv.URL)
		Expect(err).To(MatchError(ContainSubstring("byte limit")))
	})

	It("accepts a chunked body right at the limit", func() {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
			chunk := []byte(strings.Repeat("a", 1<<20))
			for i := 0; i < 10; i++ {
				_, _ = w.Write(chunk)
				w.(http.Flusher).Flush()
			}
		}))
		defer srv.Close()

		content, err := config.DownloadFile(srv.URL)
		Expect(err).NotTo(HaveOccurred())
		Expect(content).To(HaveLen(config.MaxConfigDownloadSize))
	})
})
