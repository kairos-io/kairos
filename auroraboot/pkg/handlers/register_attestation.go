package handlers

import (
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/kairos-io/kairos/auroraboot/pkg/store"
	"github.com/kairos-io/kairos/v4/kcrypt/pkg/attestation"
	"github.com/labstack/echo/v4"
)

const (
	// registerChallengeTTL is how long a node has to answer a TPM challenge.
	registerChallengeTTL = time.Minute
	// maxPendingRegisterChallenges bounds the challenges kept in memory, so a
	// registration token holder cannot grow them without limit.
	maxPendingRegisterChallenges = 1024

	errTPMAttestationFailed   = "TPM attestation failed"
	errTPMAttestationRequired = "TPM attestation required"
)

// registerRequiredPCRs are the PCRs a register quote must cover: firmware, Secure Boot and the UKI.
var registerRequiredPCRs = []int{0, 7, 11}

// registerAttestation is the optional TPM part of a register request. The
// first request carries Init and gets a challenge back; the second carries
// ChallengeID and Proof.
type registerAttestation struct {
	Init        *attestation.Init  `json:"init,omitempty"`
	ChallengeID string             `json:"challengeID,omitempty"`
	Proof       *attestation.Proof `json:"proof,omitempty"`
}

// registerChallengeResponse is returned with 202 to a register request that
// started a TPM challenge.
type registerChallengeResponse struct {
	ChallengeID string `json:"challengeID"`
	attestation.Challenge
}

type pendingRegisterChallenge struct {
	machineID string
	init      *attestation.Init
	secret    []byte
	expiresAt time.Time
}

// registerChallenges holds the challenges sent to nodes until they answer.
// Each one is used at most once.
type registerChallenges struct {
	mu      sync.Mutex
	pending map[string]pendingRegisterChallenge
	now     func() time.Time
}

func newRegisterChallenges() *registerChallenges {
	return &registerChallenges{pending: map[string]pendingRegisterChallenge{}, now: time.Now}
}

var errTooManyChallenges = errors.New("too many pending TPM challenges")

func (r *registerChallenges) add(ch pendingRegisterChallenge) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	for id, p := range r.pending {
		if now.After(p.expiresAt) {
			delete(r.pending, id)
		}
	}
	if len(r.pending) >= maxPendingRegisterChallenges {
		return "", errTooManyChallenges
	}
	id := uuid.New().String()
	ch.expiresAt = now.Add(registerChallengeTTL)
	r.pending[id] = ch
	return id, nil
}

// take removes and returns the challenge id, if it exists and has not expired.
func (r *registerChallenges) take(id string) (pendingRegisterChallenge, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	ch, ok := r.pending[id]
	if !ok {
		return pendingRegisterChallenge{}, false
	}
	delete(r.pending, id)
	if r.now().After(ch.expiresAt) {
		return pendingRegisterChallenge{}, false
	}
	return ch, true
}

// attestRegistration runs the TPM part of a register request. It returns the
// proven attestation, or nil when the request carries none. done reports that
// a response (a challenge or an error) was already written.
func (h *NodeHandler) attestRegistration(c echo.Context, req *registerRequest) (*store.NodeAttestation, bool, error) {
	att := req.Attestation
	if att == nil {
		if h.requireTPM {
			return nil, true, c.JSON(http.StatusUnauthorized, APIError{Error: errTPMAttestationRequired})
		}
		return nil, false, nil
	}
	if att.Init != nil && att.ChallengeID == "" {
		return nil, true, h.sendRegisterChallenge(c, req.MachineID, att.Init)
	}
	if att.ChallengeID == "" || att.Proof == nil {
		return nil, true, c.JSON(http.StatusBadRequest, APIError{Error: "attestation needs init, or challengeID and proof"})
	}

	ch, ok := h.challenges.take(att.ChallengeID)
	if !ok || subtle.ConstantTimeCompare([]byte(ch.machineID), []byte(req.MachineID)) != 1 {
		return nil, true, c.JSON(http.StatusUnauthorized, APIError{Error: errTPMAttestationFailed})
	}
	proven, err := verifyRegisterProof(ch, att.Proof)
	if err != nil {
		c.Logger().Warnf("TPM attestation of machine %s failed: %v", req.MachineID, err)
		return nil, true, c.JSON(http.StatusUnauthorized, APIError{Error: errTPMAttestationFailed})
	}
	return proven, false, nil
}

func (h *NodeHandler) sendRegisterChallenge(c echo.Context, machineID string, init *attestation.Init) error {
	server := attestation.NewRemoteAttestationServer(nil)
	challenge, secret, err := server.GenerateChallenge(init)
	if err != nil {
		return c.JSON(http.StatusBadRequest, APIError{Error: "invalid attestation init"})
	}
	id, err := h.challenges.add(pendingRegisterChallenge{machineID: machineID, init: init, secret: secret})
	if err != nil {
		return c.JSON(http.StatusTooManyRequests, APIError{Error: err.Error()})
	}
	return c.JSON(http.StatusAccepted, registerChallengeResponse{ChallengeID: id, Challenge: *challenge})
}

func verifyRegisterProof(ch pendingRegisterChallenge, proof *attestation.Proof) (*store.NodeAttestation, error) {
	server := attestation.NewRemoteAttestationServer(nil)
	result, err := server.VerifyProof(ch.init, proof, ch.secret)
	if err != nil {
		return nil, err
	}
	if err := checkQuotedPCRs(result.PCRs); err != nil {
		return nil, err
	}
	ek, _, err := server.ParseInit(ch.init)
	if err != nil {
		return nil, err
	}
	tpmHash, err := attestation.ComputeTPMHashFromEK(ek)
	if err != nil {
		return nil, err
	}
	ekPEM, err := attestation.EncodeEKToPEM(ek)
	if err != nil {
		return nil, err
	}
	pcrs := make(map[int]string, len(result.PCRs))
	for i, v := range result.PCRs {
		pcrs[i] = hex.EncodeToString(v)
	}
	return &store.NodeAttestation{
		TPMHash:     tpmHash,
		EKPublicKey: string(ekPEM),
		PCRValues:   pcrs,
		AttestedAt:  time.Now(),
	}, nil
}

// checkQuotedPCRs refuses a quote that leaves out one of registerRequiredPCRs.
func checkQuotedPCRs(pcrs map[int][]byte) error {
	for _, i := range registerRequiredPCRs {
		if _, ok := pcrs[i]; !ok {
			return fmt.Errorf("quote does not cover PCR %d", i)
		}
	}
	return nil
}
