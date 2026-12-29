package agent

import (
	"github.com/kairos-io/kairos/v4/sdk/collector"
	sdkConfig "github.com/kairos-io/kairos/v4/sdk/types/config"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("upgrade excludes on Trusted Boot", func() {
	Describe("checkUkiExcludes", func() {
		It("refuses --exclude-path on a Trusted Boot node", func() {
			err := checkUkiExcludes(true, []string{"/var/lib/foo"})
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("--exclude-path is not supported on Trusted Boot nodes"))
		})

		It("accepts a Trusted Boot upgrade without --exclude-path", func() {
			Expect(checkUkiExcludes(true, nil)).To(Succeed())
		})

		It("accepts --exclude-path on a non Trusted Boot node", func() {
			Expect(checkUkiExcludes(false, []string{"/var/lib/foo"})).To(Succeed())
		})
	})

	Describe("hasCloudConfigExcludedPaths", func() {
		withValues := func(v collector.ConfigValues) *sdkConfig.Config {
			c := &sdkConfig.Config{}
			c.Collector.Values = v
			return c
		}

		It("is true when upgrade.excluded-paths lists paths", func() {
			c := withValues(collector.ConfigValues{
				"upgrade": collector.ConfigValues{
					"excluded-paths": []interface{}{"/var/lib/foo"},
				},
			})
			Expect(hasCloudConfigExcludedPaths(c)).To(BeTrue())
		})

		It("is false when upgrade.excluded-paths is empty", func() {
			c := withValues(collector.ConfigValues{
				"upgrade": collector.ConfigValues{
					"excluded-paths": []interface{}{},
				},
			})
			Expect(hasCloudConfigExcludedPaths(c)).To(BeFalse())
		})

		It("is false when the upgrade block has no excluded-paths", func() {
			c := withValues(collector.ConfigValues{
				"upgrade": collector.ConfigValues{"entry": "active"},
			})
			Expect(hasCloudConfigExcludedPaths(c)).To(BeFalse())
		})

		It("is false without any configuration", func() {
			Expect(hasCloudConfigExcludedPaths(withValues(nil))).To(BeFalse())
		})
	})
})
