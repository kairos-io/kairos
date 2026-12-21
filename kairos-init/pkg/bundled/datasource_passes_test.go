package bundled_test

import (
	"path/filepath"
	"slices"

	"github.com/kairos-io/kairos/v4/kairos-init/pkg/bundled"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"gopkg.in/yaml.v3"
)

// The datasource step runs in three stages of a boot that has no user data
// yet: rootfs.before, initramfs.before and network. The first two run in the
// same initramfs, a fraction of a second apart. A provider that reads a
// metadata service over the network does not fail at once when the network is
// up and no such service exists: it waits for its timeout, 2 seconds. Asking
// those providers twice in the initramfs cost 2 seconds on every such boot, so
// the second stage only asks the providers that do not use the network.
var _ = Describe("datasource passes in the shipped cloud-config", func() {
	const pull = "Pull data from provider"

	// The providers yip reads without the network: seed disks, and VMware
	// guestinfo through the hypervisor. yip probes these one at a time before
	// it starts any network provider.
	local := []string{"cdrom", "config-drive", "vmware"}

	type datasource struct {
		Providers []string `yaml:"providers"`
		Path      string   `yaml:"path"`
	}
	type stage struct {
		Name       string     `yaml:"name"`
		If         string     `yaml:"if"`
		Datasource datasource `yaml:"datasource"`
	}
	type config struct {
		Stages map[string][]stage `yaml:"stages"`
	}

	var c config

	pass := func(phase string) stage {
		GinkgoHelper()
		for _, st := range c.Stages[phase] {
			if st.Name == pull {
				return st
			}
		}
		Fail("no step named " + pull + " in " + phase)
		return stage{}
	}

	BeforeEach(func() {
		raw, err := bundled.EmbeddedConfigs.ReadFile(filepath.Join("cloudconfigs", "00_datasource.yaml"))
		Expect(err).ToNot(HaveOccurred())
		c = config{}
		// yaml.v3 honours the << merge key, and a key written next to it
		// replaces the merged one.
		Expect(yaml.Unmarshal(raw, &c)).To(Succeed())
	})

	It("asks only the local providers in initramfs.before", func() {
		Expect(pass("initramfs.before").Datasource.Providers).To(ConsistOf(local))
	})

	It("loses no local provider of the full list in initramfs.before", func() {
		// A seed disk can appear between the two initramfs stages.
		second := pass("initramfs.before").Datasource.Providers
		for _, name := range pass("rootfs.before").Datasource.Providers {
			if slices.Contains(local, name) {
				Expect(second).To(ContainElement(name))
			}
		}
	})

	DescribeTable("asks the network providers where the network can answer",
		func(phase string) {
			providers := pass(phase).Datasource.Providers
			Expect(providers).To(ContainElements(local))
			Expect(providers).To(ContainElements("aws", "gcp", "azure", "openstack"))
		},
		// The first look, for a machine whose network is already up.
		Entry("rootfs.before", "rootfs.before"),
		// The last look, once the system has brought the network up.
		Entry("network", "network"),
	)

	It("asks the same providers in rootfs.before and network", func() {
		Expect(pass("network").Datasource.Providers).To(Equal(pass("rootfs.before").Datasource.Providers))
	})

	It("keeps the condition and the destination of the step in every stage", func() {
		first := pass("rootfs.before")
		Expect(first.If).ToNot(BeEmpty())
		Expect(first.Datasource.Path).ToNot(BeEmpty())
		for _, phase := range []string{"initramfs.before", "network"} {
			st := pass(phase)
			Expect(st.If).To(Equal(first.If), phase)
			Expect(st.Datasource.Path).To(Equal(first.Datasource.Path), phase)
		}
	})
})
