package agent

import (
	"os"

	"github.com/kairos-io/kairos/v4/agent/pkg/constants"
	sdkFS "github.com/kairos-io/kairos/v4/sdk/types/fs"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/twpayne/go-vfs/v5/vfst"
)

var _ = Describe("hostConfigDirs", Label("upgrade", "k8s"), func() {
	var fs sdkFS.KairosFS

	// saveAndUnset stores the current value of an env var and unsets it, then
	// restores the original state (set or unset) after the spec.
	saveAndUnset := func(key string) {
		orig, present := os.LookupEnv(key)
		Expect(os.Unsetenv(key)).To(Succeed())
		DeferCleanup(func() {
			if present {
				Expect(os.Setenv(key, orig)).To(Succeed())
			} else {
				Expect(os.Unsetenv(key)).To(Succeed())
			}
		})
	}

	BeforeEach(func() {
		saveAndUnset("KUBERNETES_SERVICE_HOST")
		saveAndUnset("HOST_DIR")

		// GetHostDirForK8s only returns a host dir that exists, so the specs
		// need a filesystem that has one, whatever machine they run on.
		testFS, cleanup, err := vfst.NewTestFS(map[string]interface{}{
			"/host":        &vfst.Dir{Perm: 0o755},
			"/custom-host": &vfst.Dir{Perm: 0o755},
		})
		Expect(err).ToNot(HaveOccurred())
		DeferCleanup(cleanup)
		fs = testFS
	})

	// The assertions below are on the whole slice, not on ContainElement. The
	// defect this guards against added entries rather than losing them: the
	// list the upgrade scanned held one empty string per real directory, and
	// an empty scan directory is dropped by the collector without a word, so
	// nothing downstream could report it.
	It("returns one entry per directory, unchanged, outside kubernetes", func() {
		Expect(hostConfigDirs(fs, []string{"/oem", "/etc/kairos"})).
			To(Equal([]string{"/oem", "/etc/kairos"}))
	})

	It("returns one entry per directory, under the host prefix, in a pod", func() {
		Expect(os.Setenv("KUBERNETES_SERVICE_HOST", "10.0.0.1")).To(Succeed())

		Expect(hostConfigDirs(fs, []string{"/oem", "/etc/kairos"})).
			To(Equal([]string{"/host/oem", "/host/etc/kairos"}))
	})

	It("honours HOST_DIR when the pod mounts the node somewhere else", func() {
		Expect(os.Setenv("KUBERNETES_SERVICE_HOST", "10.0.0.1")).To(Succeed())
		Expect(os.Setenv("HOST_DIR", "/custom-host")).To(Succeed())

		Expect(hostConfigDirs(fs, []string{"/oem"})).To(Equal([]string{"/custom-host/oem"}))
	})

	// The documented Trusted Boot upgrade runs the agent under `chroot /host`,
	// where the node's files are at the plain paths and HOST_DIR is absent.
	It("returns the directories unchanged in a pod without the host dir", func() {
		Expect(os.Setenv("KUBERNETES_SERVICE_HOST", "10.0.0.1")).To(Succeed())
		Expect(os.Setenv("HOST_DIR", "/missing")).To(Succeed())

		Expect(hostConfigDirs(fs, []string{"/oem"})).To(Equal([]string{"/oem"}))
	})

	// What Upgrade actually passes. Four directories in, four out: the
	// upgrade must not scan a path nobody configured.
	It("scans exactly the directories the agent is configured to read", func() {
		dirs := constants.GetUserConfigDirs()

		Expect(hostConfigDirs(fs, dirs)).To(Equal(dirs))
	})

	It("returns an empty list for an empty list", func() {
		Expect(hostConfigDirs(fs, nil)).To(BeEmpty())
	})
})
