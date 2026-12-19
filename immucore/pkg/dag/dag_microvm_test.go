package dag_test

import (
	cnst "github.com/kairos-io/kairos/v4/immucore/internal/constants"
	internalUtils "github.com/kairos-io/kairos/v4/immucore/internal/utils"
	"github.com/kairos-io/kairos/v4/immucore/pkg/dag"
	"github.com/kairos-io/kairos/v4/immucore/pkg/state"
	"github.com/kairos-io/kairos/v4/sdk/types/logger"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/spectrocloud-labs/herd"
)

var _ = Describe("the microvm boot dag", func() {
	var steps map[string]herd.GraphEntry

	BeforeEach(func() {
		internalUtils.KLog = logger.NewKairosLogger("immucore-test", "error", true)
		g := herd.DAG(herd.EnableInit)
		Expect(dag.RegisterMicroVM(&state.State{Rootdir: "/"}, g)).To(Succeed())
		steps = entries(g)
	})

	It("writes the sentinel, runs both stages and hands over to init", func() {
		Expect(steps).To(HaveKey(cnst.OpSentinel))
		Expect(steps).To(HaveKey(cnst.OpRootfsHook))
		Expect(steps).To(HaveKey(cnst.OpInitramfsHook))
		Expect(steps).To(HaveKey(cnst.OpMicroVMInit))
	})

	// The root is already assembled when this graph runs, and the guest has
	// no disk of its own: a step that looks for a partition would only wait
	// for its timeout.
	It("mounts nothing and waits for nothing", func() {
		for _, op := range []string{
			cnst.OpWaitForSysroot, cnst.OpMountOEM, cnst.OpMountRoot, cnst.OpMountState,
			cnst.OpMountBind, cnst.OpKcryptUnlock, cnst.OpUkiKcrypt, cnst.OpUkiUdev,
		} {
			Expect(steps).NotTo(HaveKey(op), op)
		}
	})

	It("runs the stages in order and init last", func() {
		Expect(steps[cnst.OpRootfsHook].Dependencies).To(ContainElement(cnst.OpSentinel))
		Expect(steps[cnst.OpInitramfsHook].Dependencies).To(ContainElement(cnst.OpRootfsHook))
		Expect(steps[cnst.OpMicroVMInit].WeakDependencies).To(ContainElements(cnst.OpRootfsHook, cnst.OpInitramfsHook))
	})
})
