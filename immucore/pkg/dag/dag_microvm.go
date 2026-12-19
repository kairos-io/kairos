package dag

import (
	cnst "github.com/kairos-io/kairos/v4/immucore/internal/constants"
	"github.com/kairos-io/kairos/v4/immucore/pkg/state"
	"github.com/spectrocloud-labs/herd"
)

// RegisterMicroVM registers the dag of the second half of a microvm boot.
// The first half, state.EnterMicroVMRoot, has already assembled the root and
// moved into it, so this graph mounts nothing: it writes the sentinel, runs
// the rootfs and initramfs stages in the real root, and starts its init.
//
// There is no OEM and no persistent partition in this mode. Configuration
// reaches the guest through the datasources, and state does not outlive it.
func RegisterMicroVM(s *state.State, g *herd.Graph) error {
	err := s.LogIfErrorAndReturn(s.WriteSentinelDagStep(g), "write sentinel")

	s.LogIfError(s.RootfsStageDagStep(g, herd.WithDeps(cnst.OpSentinel)), "rootfs stage")
	s.LogIfError(s.InitramfsStageDagStep(g, herd.WithDeps(cnst.OpSentinel, cnst.OpRootfsHook)), "initramfs stage")

	// Handover to /sbin/init
	s.LogIfError(s.MicroVMInitDagStep(g), "microvm init")
	return err
}
