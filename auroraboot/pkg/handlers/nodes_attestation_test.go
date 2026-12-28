package handlers_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/kairos-io/kairos/auroraboot/pkg/handlers"
	"github.com/kairos-io/kairos/auroraboot/pkg/store"
	"github.com/kairos-io/kairos/auroraboot/pkg/ws"
	"github.com/kairos-io/kairos/v4/kcrypt/pkg/attestation"
	tpmhelpers "github.com/kairos-io/tpm-helpers"
	"github.com/labstack/echo/v4"
)

const testRegToken = "reg-token"

var testQuotePCRs = []int{0, 7, 11}

type testRegisterAttestation struct {
	Init        *attestation.Init  `json:"init,omitempty"`
	ChallengeID string             `json:"challengeID,omitempty"`
	Proof       *attestation.Proof `json:"proof,omitempty"`
}

type testRegisterBody struct {
	RegistrationToken string                   `json:"registrationToken"`
	MachineID         string                   `json:"machineID"`
	Attestation       *testRegisterAttestation `json:"attestation,omitempty"`
}

type testChallengeResponse struct {
	ChallengeID string `json:"challengeID"`
	attestation.Challenge
}

func postRegister(e *echo.Echo, handler *handlers.NodeHandler, body testRegisterBody) *httptest.ResponseRecorder {
	raw, err := json.Marshal(body)
	ExpectWithOffset(2, err).NotTo(HaveOccurred())
	req := httptest.NewRequest(http.MethodPost, "/api/v1/nodes/register", strings.NewReader(string(raw)))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	ExpectWithOffset(2, handler.Register(e.NewContext(req, rec))).To(Succeed())
	return rec
}

// startChallenge sends the init and returns the challenge the server sent back.
func startChallenge(e *echo.Echo, handler *handlers.NodeHandler, machineID string,
	tpm *attestation.RemoteAttestationClient) testChallengeResponse {
	init, err := tpm.CreateInit()
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	rec := postRegister(e, handler, testRegisterBody{
		RegistrationToken: testRegToken,
		MachineID:         machineID,
		Attestation:       &testRegisterAttestation{Init: init},
	})
	ExpectWithOffset(1, rec.Code).To(Equal(http.StatusAccepted), rec.Body.String())
	var ch testChallengeResponse
	ExpectWithOffset(1, json.Unmarshal(rec.Body.Bytes(), &ch)).To(Succeed())
	ExpectWithOffset(1, ch.ChallengeID).NotTo(BeEmpty())
	return ch
}

func answerChallenge(e *echo.Echo, handler *handlers.NodeHandler, machineID string,
	tpm *attestation.RemoteAttestationClient, ch testChallengeResponse) *httptest.ResponseRecorder {
	proof, err := tpm.HandleChallenge(&ch.Challenge, testQuotePCRs)
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	return postRegister(e, handler, testRegisterBody{
		RegistrationToken: testRegToken,
		MachineID:         machineID,
		Attestation:       &testRegisterAttestation{ChallengeID: ch.ChallengeID, Proof: proof},
	})
}

func registerWithTPM(e *echo.Echo, handler *handlers.NodeHandler, machineID string,
	tpm *attestation.RemoteAttestationClient) *httptest.ResponseRecorder {
	return answerChallenge(e, handler, machineID, tpm, startChallenge(e, handler, machineID, tpm))
}

func newEmulatedTPM(seed int64) *attestation.RemoteAttestationClient {
	tpm, err := attestation.NewRemoteAttestationClient(tpmhelpers.Emulated, tpmhelpers.WithSeed(seed))
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	DeferCleanup(tpm.Close)
	return tpm
}

func apiKeyOf(rec *httptest.ResponseRecorder) string {
	var resp map[string]any
	ExpectWithOffset(1, json.Unmarshal(rec.Body.Bytes(), &resp)).To(Succeed())
	key, _ := resp["apiKey"].(string)
	return key
}

var _ = Describe("NodeHandler Register with a TPM", func() {
	var (
		e       *echo.Echo
		ns      *fakeNodeStore
		handler *handlers.NodeHandler
		tpm     *attestation.RemoteAttestationClient
	)

	BeforeEach(func() {
		e = echo.New()
		ns = &fakeNodeStore{}
		handler = handlers.NewNodeHandler(ns, &fakeCommandStore{}, &fakeGroupStore{}, ws.NewHub(), testRegToken,
			"http://localhost:8080")
		tpm = newEmulatedTPM(1)
	})

	It("records the proven TPM on a new node", func() {
		rec := registerWithTPM(e, handler, "machine-1", tpm)
		Expect(rec.Code).To(Equal(http.StatusCreated), rec.Body.String())

		Expect(ns.nodes).To(HaveLen(1))
		node := ns.nodes[0]
		Expect(node.TPMHash).To(HaveLen(64))
		Expect(node.EKPublicKey).To(ContainSubstring("PUBLIC KEY"))
		Expect(node.PCRValues).To(HaveKey(0))
		Expect(node.PCRValues).To(HaveKey(7))
		Expect(node.PCRValues).To(HaveKey(11))
		Expect(node.AttestedAt).NotTo(BeNil())
	})

	It("gives the API key back to the same TPM", func() {
		first := registerWithTPM(e, handler, "machine-1", tpm)
		Expect(first.Code).To(Equal(http.StatusCreated))

		again := registerWithTPM(e, handler, "machine-1", tpm)
		Expect(again.Code).To(Equal(http.StatusOK), again.Body.String())
		Expect(apiKeyOf(again)).To(Equal(apiKeyOf(first)))
	})

	It("refuses a re-register without a TPM once the node has one", func() {
		Expect(registerWithTPM(e, handler, "machine-1", tpm).Code).To(Equal(http.StatusCreated))

		rec := postRegister(e, handler, testRegisterBody{RegistrationToken: testRegToken, MachineID: "machine-1"})
		Expect(rec.Code).To(Equal(http.StatusUnauthorized))
		Expect(rec.Body.String()).NotTo(ContainSubstring("apiKey"))
	})

	It("refuses a re-register with a different TPM", func() {
		Expect(registerWithTPM(e, handler, "machine-1", tpm).Code).To(Equal(http.StatusCreated))
		hash := ns.nodes[0].TPMHash
		// The emulated TPM is one global simulator: only one can be open.
		Expect(tpm.Close()).To(Succeed())

		rec := registerWithTPM(e, handler, "machine-1", newEmulatedTPM(2))
		Expect(rec.Code).To(Equal(http.StatusConflict))
		Expect(rec.Body.String()).NotTo(ContainSubstring("apiKey"))
		Expect(ns.nodes[0].TPMHash).To(Equal(hash))
	})

	It("leaves a node that registered without a TPM unbound", func() {
		ns.nodes = []*store.ManagedNode{{ID: "existing-id", MachineID: "machine-1", APIKey: "existing-key"}}

		rec := registerWithTPM(e, handler, "machine-1", tpm)
		Expect(rec.Code).To(Equal(http.StatusOK), rec.Body.String())
		Expect(apiKeyOf(rec)).To(Equal("existing-key"))
		Expect(ns.nodes[0].TPMHash).To(BeEmpty())
	})

	It("refuses a wrong proof", func() {
		ch := startChallenge(e, handler, "machine-1", tpm)
		proof, err := tpm.HandleChallenge(&ch.Challenge, testQuotePCRs)
		Expect(err).NotTo(HaveOccurred())
		proof.Secret[0] ^= 0xff

		rec := postRegister(e, handler, testRegisterBody{
			RegistrationToken: testRegToken,
			MachineID:         "machine-1",
			Attestation:       &testRegisterAttestation{ChallengeID: ch.ChallengeID, Proof: proof},
		})
		Expect(rec.Code).To(Equal(http.StatusUnauthorized))
		Expect(ns.nodes).To(BeEmpty())
	})

	It("refuses a proof sent with another challenge's id", func() {
		first := startChallenge(e, handler, "machine-1", tpm)
		second := startChallenge(e, handler, "machine-1", tpm)
		proof, err := tpm.HandleChallenge(&first.Challenge, testQuotePCRs)
		Expect(err).NotTo(HaveOccurred())

		rec := postRegister(e, handler, testRegisterBody{
			RegistrationToken: testRegToken,
			MachineID:         "machine-1",
			Attestation:       &testRegisterAttestation{ChallengeID: second.ChallengeID, Proof: proof},
		})
		Expect(rec.Code).To(Equal(http.StatusUnauthorized))
		Expect(ns.nodes).To(BeEmpty())
	})

	It("refuses a quote that leaves out a required PCR", func() {
		ch := startChallenge(e, handler, "machine-1", tpm)
		proof, err := tpm.HandleChallenge(&ch.Challenge, []int{0, 7})
		Expect(err).NotTo(HaveOccurred())

		rec := postRegister(e, handler, testRegisterBody{
			RegistrationToken: testRegToken,
			MachineID:         "machine-1",
			Attestation:       &testRegisterAttestation{ChallengeID: ch.ChallengeID, Proof: proof},
		})
		Expect(rec.Code).To(Equal(http.StatusUnauthorized))
		Expect(ns.nodes).To(BeEmpty())
	})

	It("refuses an init with a broken EK", func() {
		init, err := tpm.CreateInit()
		Expect(err).NotTo(HaveOccurred())
		init.EKPublic = []byte("not a key")

		rec := postRegister(e, handler, testRegisterBody{
			RegistrationToken: testRegToken,
			MachineID:         "machine-1",
			Attestation:       &testRegisterAttestation{Init: init},
		})
		Expect(rec.Code).To(Equal(http.StatusBadRequest))
	})

	It("refuses a new challenge once too many are pending", func() {
		init, err := tpm.CreateInit()
		Expect(err).NotTo(HaveOccurred())
		body := testRegisterBody{
			RegistrationToken: testRegToken,
			MachineID:         "machine-1",
			Attestation:       &testRegisterAttestation{Init: init},
		}
		for range handlers.MaxPendingRegisterChallengesForTest {
			Expect(postRegister(e, handler, body).Code).To(Equal(http.StatusAccepted))
		}

		Expect(postRegister(e, handler, body).Code).To(Equal(http.StatusTooManyRequests))
	})

	It("uses a challenge only once", func() {
		ch := startChallenge(e, handler, "machine-1", tpm)
		Expect(answerChallenge(e, handler, "machine-1", tpm, ch).Code).To(Equal(http.StatusCreated))

		Expect(answerChallenge(e, handler, "machine-1", tpm, ch).Code).To(Equal(http.StatusUnauthorized))
	})

	It("refuses a proof sent for another machine", func() {
		ch := startChallenge(e, handler, "machine-1", tpm)

		Expect(answerChallenge(e, handler, "machine-2", tpm, ch).Code).To(Equal(http.StatusUnauthorized))
		Expect(ns.nodes).To(BeEmpty())
	})

	It("refuses an expired challenge", func() {
		ch := startChallenge(e, handler, "machine-1", tpm)
		handler.SetRegisterChallengeClockForTest(func() time.Time {
			return time.Now().Add(time.Hour)
		})

		Expect(answerChallenge(e, handler, "machine-1", tpm, ch).Code).To(Equal(http.StatusUnauthorized))
	})

	It("refuses an attestation with neither init nor proof", func() {
		rec := postRegister(e, handler, testRegisterBody{
			RegistrationToken: testRegToken,
			MachineID:         "machine-1",
			Attestation:       &testRegisterAttestation{},
		})
		Expect(rec.Code).To(Equal(http.StatusBadRequest))
	})

	Context("when a TPM is required", func() {
		BeforeEach(func() {
			handler.WithRequireTPM(true)
		})

		It("refuses a node without a TPM", func() {
			rec := postRegister(e, handler, testRegisterBody{RegistrationToken: testRegToken, MachineID: "machine-1"})
			Expect(rec.Code).To(Equal(http.StatusUnauthorized))
			Expect(ns.nodes).To(BeEmpty())
		})

		It("refuses a known node without a TPM", func() {
			ns.nodes = []*store.ManagedNode{{ID: "existing-id", MachineID: "machine-1", APIKey: "existing-key"}}

			rec := postRegister(e, handler, testRegisterBody{RegistrationToken: testRegToken, MachineID: "machine-1"})
			Expect(rec.Code).To(Equal(http.StatusUnauthorized))
			Expect(rec.Body.String()).NotTo(ContainSubstring("existing-key"))
		})

		It("binds a node that registered without a TPM to the first TPM it proves", func() {
			ns.nodes = []*store.ManagedNode{{ID: "existing-id", MachineID: "machine-1", APIKey: "existing-key"}}

			rec := registerWithTPM(e, handler, "machine-1", tpm)
			Expect(rec.Code).To(Equal(http.StatusOK), rec.Body.String())
			Expect(apiKeyOf(rec)).To(Equal("existing-key"))
			Expect(ns.nodes[0].TPMHash).NotTo(BeEmpty())
		})

		It("registers a node that passes the challenge", func() {
			Expect(registerWithTPM(e, handler, "machine-1", tpm).Code).To(Equal(http.StatusCreated))
		})
	})
})
