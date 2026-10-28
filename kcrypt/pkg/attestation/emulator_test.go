package attestation_test

import (
	tpmhelpers "github.com/kairos-io/tpm-helpers"
	"github.com/kairos-io/tpm-helpers/emulator"
)

// The emulated TPM in these tests is the tpm-helpers simulator.
func init() {
	tpmhelpers.UseEmulator(emulator.Simulator{})
}
