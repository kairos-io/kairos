package phonehome_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"time"

	"github.com/kairos-io/kairos/v4/agent/internal/phonehome"
	sdkLogger "github.com/kairos-io/kairos/v4/sdk/types/logger"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// serverCAPEM is the certificate a TLS test server presents. httptest's
// certificate signs itself, so it is also the server's CA.
func serverCAPEM(s *httptest.Server) string {
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: s.Certificate().Raw}))
}

// otherCAPEM is a CA that signed nothing the test servers present.
func otherCAPEM() string {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	Expect(err).ToNot(HaveOccurred())
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "other-ca"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	Expect(err).ToNot(HaveOccurred())
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
}

var _ = Describe("PhoneHome pinned server CA", func() {
	var (
		ms     *mockServer
		tmpDir string
	)

	BeforeEach(func() {
		var err error
		tmpDir, err = os.MkdirTemp("", "phonehome-ca")
		Expect(err).ToNot(HaveOccurred())
	})

	AfterEach(func() {
		if ms != nil {
			ms.close()
			ms = nil
		}
		os.RemoveAll(tmpDir)
	})

	newClient := func(url, caCert string) *phonehome.Client {
		cfg := &phonehome.Config{
			URL:               url,
			RegistrationToken: "test-token",
			CACert:            caCert,
			HeartbeatInterval: 100 * time.Millisecond,
			ReconnectBackoff:  50 * time.Millisecond,
		}
		return phonehome.NewClient(cfg,
			phonehome.WithCredentialsPath(filepath.Join(tmpDir, "creds.yaml")),
			phonehome.WithMachineIDFunc(func() string { return "test-machine-id" }),
			phonehome.WithLogger(sdkLogger.NewNullLogger()),
		)
	}

	registrations := func() int {
		ms.mu.Lock()
		defer ms.mu.Unlock()
		return ms.regCalls
	}

	It("registers and opens the WebSocket to a server the CA signed", func() {
		ms = newTLSMockServer("test-token")
		client := newClient(ms.server.URL, serverCAPEM(ms.server))

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		go func() { _ = client.Run(ctx) }()

		Eventually(ms.wsConnected, 5*time.Second).Should(Receive())
		Expect(registrations()).To(Equal(1))
	})

	It("opens the WebSocket to a server that also speaks HTTP/2", func() {
		ms = startMockServer("test-token", func(h http.Handler) *httptest.Server {
			s := httptest.NewUnstartedServer(h)
			s.EnableHTTP2 = true
			s.StartTLS()
			return s
		})
		client := newClient(ms.server.URL, serverCAPEM(ms.server))

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		go func() { _ = client.Run(ctx) }()

		Eventually(ms.wsConnected, 5*time.Second).Should(Receive())
		Expect(registrations()).To(Equal(1))
	})

	It("refuses a server that another CA signed", func() {
		ms = newTLSMockServer("test-token")
		client := newClient(ms.server.URL, otherCAPEM())

		err := client.Register(context.Background())

		var unknown x509.UnknownAuthorityError
		Expect(errors.As(err, &unknown)).To(BeTrue(), "got %v", err)
		Expect(registrations()).To(Equal(0))
	})

	It("refuses the WebSocket of a server that another CA signed", func() {
		ms = newTLSMockServer("test-token")
		Expect(os.WriteFile(filepath.Join(tmpDir, "creds.yaml"),
			[]byte("node_id: test-node-id\napi_key: test-api-key\n"), 0600)).To(Succeed())
		client := newClient(ms.server.URL, otherCAPEM())
		Expect(client.Register(context.Background())).To(Succeed())

		err := client.Connect(context.Background())

		var unknown x509.UnknownAuthorityError
		Expect(errors.As(err, &unknown)).To(BeTrue(), "got %v", err)
		Consistently(ms.wsConnected, 200*time.Millisecond).ShouldNot(Receive())
	})

	It("stops at once on an http url, without contacting the server", func() {
		ms = newMockServer("test-token")
		client := newClient(ms.server.URL, otherCAPEM())

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		Expect(client.Run(ctx)).ToNot(Succeed())
		Expect(ctx.Err()).ToNot(HaveOccurred())
		Expect(registrations()).To(Equal(0))
	})

	It("stops at once when ca_cert holds no certificate", func() {
		ms = newTLSMockServer("test-token")
		client := newClient(ms.server.URL, "not a certificate")

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		Expect(client.Run(ctx)).ToNot(Succeed())
		Expect(ctx.Err()).ToNot(HaveOccurred())
		Expect(registrations()).To(Equal(0))
	})
})
