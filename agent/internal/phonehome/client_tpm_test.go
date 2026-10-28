package phonehome_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"

	"github.com/kairos-io/kairos/v4/agent/internal/phonehome"
	"github.com/kairos-io/kairos/v4/kcrypt/pkg/attestation"
	sdkLogger "github.com/kairos-io/kairos/v4/sdk/types/logger"
	tpmhelpers "github.com/kairos-io/tpm-helpers"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func noTPM() (phonehome.TPMAttestor, error) {
	return nil, errors.New("no TPM")
}

func emulatedTPM() (phonehome.TPMAttestor, error) {
	return attestation.NewRemoteAttestationClient(tpmhelpers.Emulated, tpmhelpers.WithSeed(1))
}

// tpmServer runs the server half of the register TPM challenge with the same
// kcrypt code AuroraBoot uses.
type tpmServer struct {
	server *httptest.Server
	// ignoreTPM makes it behave like a server that does not know the challenge.
	ignoreTPM bool
	// refuseProof makes it refuse every proof.
	refuseProof bool

	mu       sync.Mutex
	requests []phonehome.RegisterRequest
	init     *attestation.Init
	secret   []byte
	verified bool
}

func newTPMServer() *tpmServer {
	ts := &tpmServer{}
	ts.server = httptest.NewServer(http.HandlerFunc(ts.register))
	return ts
}

func (ts *tpmServer) register(w http.ResponseWriter, r *http.Request) {
	var req phonehome.RegisterRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	ts.mu.Lock()
	defer ts.mu.Unlock()
	ts.requests = append(ts.requests, req)

	att := req.Attestation
	if ts.ignoreTPM || att == nil {
		writeCredentials(w)
		return
	}
	server := attestation.NewRemoteAttestationServer(nil)
	if att.Init != nil {
		ch, secret, err := server.GenerateChallenge(att.Init)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		ts.init, ts.secret = att.Init, secret
		w.WriteHeader(http.StatusAccepted)
		_ = json.NewEncoder(w).Encode(phonehome.RegisterChallengeResponse{ChallengeID: "ch-1", Challenge: *ch})
		return
	}
	if ts.refuseProof || att.ChallengeID != "ch-1" {
		http.Error(w, `{"error":"TPM attestation failed"}`, http.StatusUnauthorized)
		return
	}
	if _, err := server.VerifyProof(ts.init, att.Proof, ts.secret); err != nil {
		http.Error(w, err.Error(), http.StatusUnauthorized)
		return
	}
	ts.verified = true
	writeCredentials(w)
}

func writeCredentials(w http.ResponseWriter) {
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(phonehome.Credentials{NodeID: "test-node-id", APIKey: "test-api-key"})
}

var _ = Describe("PhoneHome Client Register with a TPM", func() {
	var ts *tpmServer

	BeforeEach(func() {
		ts = newTPMServer()
		DeferCleanup(ts.server.Close)
	})

	newClient := func(open func() (phonehome.TPMAttestor, error)) *phonehome.Client {
		cfg := &phonehome.Config{URL: ts.server.URL, RegistrationToken: "test-token"}
		return phonehome.NewClient(cfg,
			phonehome.WithCredentialsPath(filepath.Join(GinkgoT().TempDir(), "creds.yaml")),
			phonehome.WithMachineIDFunc(func() string { return "test-machine-id" }),
			phonehome.WithLogger(sdkLogger.NewNullLogger()),
			phonehome.WithTPMOpener(open),
		)
	}

	It("answers the TPM challenge", func() {
		client := newClient(emulatedTPM)

		Expect(client.Register(context.Background())).To(Succeed())
		Expect(client.APIKey()).To(Equal("test-api-key"))
		Expect(ts.verified).To(BeTrue())
		Expect(ts.requests).To(HaveLen(2))
		Expect(ts.requests[0].Attestation.Init).NotTo(BeNil())
		Expect(ts.requests[1].Attestation.ChallengeID).To(Equal("ch-1"))
		Expect(ts.requests[1].Attestation.Proof).NotTo(BeNil())
	})

	It("registers at once with a server that does not know the challenge", func() {
		ts.ignoreTPM = true
		client := newClient(emulatedTPM)

		Expect(client.Register(context.Background())).To(Succeed())
		Expect(client.APIKey()).To(Equal("test-api-key"))
		Expect(ts.requests).To(HaveLen(1))
	})

	It("registers without attestation when the node has no TPM", func() {
		client := newClient(noTPM)

		Expect(client.Register(context.Background())).To(Succeed())
		Expect(ts.requests).To(HaveLen(1))
		Expect(ts.requests[0].Attestation).To(BeNil())
	})

	It("fails when the server refuses the proof", func() {
		ts.refuseProof = true
		client := newClient(emulatedTPM)

		err := client.Register(context.Background())
		Expect(err).To(MatchError(ContainSubstring("TPM attestation refused")))
		Expect(client.APIKey()).To(BeEmpty())
	})
})
