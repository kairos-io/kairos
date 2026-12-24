package agent

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/kairos-io/kairos/v4/agent/internal/bus"
	events "github.com/kairos-io/kairos/v4/sdk/bus"
	sdkConfig "github.com/kairos-io/kairos/v4/sdk/types/config"
	sdkInstall "github.com/kairos-io/kairos/v4/sdk/types/install"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("autoInstallRequested", func() {
	It("is false without a config", func() {
		Expect(autoInstallRequested(nil)).To(BeFalse())
	})

	It("is false without an install block", func() {
		Expect(autoInstallRequested(&sdkConfig.Config{})).To(BeFalse())
	})

	It("is false when auto is not set", func() {
		Expect(autoInstallRequested(&sdkConfig.Config{Install: &sdkInstall.Install{}})).To(BeFalse())
	})

	It("is true when auto is set", func() {
		Expect(autoInstallRequested(&sdkConfig.Config{Install: &sdkInstall.Install{Auto: true}})).To(BeTrue())
	})
})

var _ = Describe("AutoInstall", func() {
	var configDir string

	BeforeEach(func() {
		configDir = filepath.Join(GinkgoT().TempDir(), "config")
		Expect(os.MkdirAll(configDir, 0o755)).To(Succeed())
	})

	writeConfig := func(body string) {
		Expect(os.WriteFile(filepath.Join(configDir, "config.yaml"), []byte(body), 0o644)).To(Succeed())
	}

	It("reports nothing to do when no config was written", func() {
		installed, _, scanErr, err := AutoInstall("", false, configDir)
		Expect(scanErr).ToNot(HaveOccurred())
		Expect(err).ToNot(HaveOccurred())
		Expect(installed).To(BeFalse())
	})

	It("hands back the scan error of a config it could not read, without installing", func() {
		writeConfig("#cloud-config\ninstall:\n  auto: true\n  ssh_hardening: true\n  device: /dev/nonexistent\n")

		ran := false
		original := runInstallFn
		runInstallFn = func(*sdkConfig.Config) error {
			ran = true
			return nil
		}
		DeferCleanup(func() { runInstallFn = original })

		installed, cc, scanErr, err := AutoInstall("", false, configDir)
		Expect(scanErr).To(MatchError(ContainSubstring("ssh_hardening")))
		Expect(err).ToNot(HaveOccurred())
		Expect(installed).To(BeFalse())
		Expect(cc).ToNot(BeNil())
		Expect(ran).To(BeFalse())
	})

	It("reports nothing to do for a config without install.auto", func() {
		writeConfig("#cloud-config\ninstall:\n  device: /dev/nonexistent\n")

		installed, _, _, err := AutoInstall("", false, configDir)
		Expect(err).ToNot(HaveOccurred())
		Expect(installed).To(BeFalse())
	})

	It("reports nothing to do when install.auto is explicitly false", func() {
		writeConfig("#cloud-config\ninstall:\n  auto: false\n  device: /dev/nonexistent\n")

		installed, _, _, err := AutoInstall("", false, configDir)
		Expect(err).ToNot(HaveOccurred())
		Expect(installed).To(BeFalse())
	})

	// install.auto set means AutoInstall owns the boot, so it reports true even
	// when the install itself fails. Swap the install out rather than letting
	// the spec run a real one: which check RunInstall fails first depends on
	// the host filesystem, e.g. /etc/kairos/.nousers makes the user check pass
	// and the spec fall through into an install against /dev/nonexistent.
	It("takes over the boot when install.auto is set", func() {
		writeConfig("#cloud-config\ninstall:\n  auto: true\n  device: /dev/nonexistent\n")

		sentinel := errors.New("install ran")
		var got *sdkConfig.Config
		original := runInstallFn
		runInstallFn = func(cc *sdkConfig.Config) error {
			got = cc
			return sentinel
		}
		DeferCleanup(func() { runInstallFn = original })

		installed, cc, _, err := AutoInstall("", false, configDir)
		Expect(installed).To(BeTrue())
		Expect(err).To(MatchError(sentinel))
		Expect(got).ToNot(BeNil())
		Expect(got.Install.Auto).To(BeTrue())
		Expect(got.Install.Device).To(Equal("/dev/nonexistent"))
		Expect(cc).To(BeIdenticalTo(got))
	})

	It("hands the scanned config back when there is nothing to install", func() {
		writeConfig("#cloud-config\ninstall:\n  device: /dev/nonexistent\n")

		installed, cc, _, err := AutoInstall("", false, configDir)
		Expect(err).ToNot(HaveOccurred())
		Expect(installed).To(BeFalse())
		Expect(cc).ToNot(BeNil())
		Expect(cc.Install.Device).To(Equal("/dev/nonexistent"))
	})
})

// fakeInstallProvider writes an agent-provider into dir that records the event
// it was sent in received and answers agent.install with answer.
func fakeInstallProvider(dir, received string, answer map[string]string) {
	data, err := json.Marshal(answer)
	Expect(err).ToNot(HaveOccurred())
	resp, err := json.Marshal(map[string]string{"data": string(data)})
	Expect(err).ToNot(HaveOccurred())
	respFile := filepath.Join(dir, "response.json")
	Expect(os.WriteFile(respFile, resp, 0o644)).To(Succeed())
	script := fmt.Sprintf("#!/bin/sh\necho \"$1\" > %q\ncat >> %q\ncat %q\n", received, received, respFile)
	Expect(os.WriteFile(filepath.Join(dir, "agent-provider-fake"), []byte(script), 0o755)).To(Succeed())
}

// failingInstallProvider writes an agent-provider into dir that answers every
// event with the error the bundled k3s provider gives when it has no token.
func failingInstallProvider(dir string) {
	script := "#!/bin/sh\ncat >/dev/null\necho '{\"error\": \"no token supplied\"}'\n"
	Expect(os.WriteFile(filepath.Join(dir, "agent-provider-failing"), []byte(script), 0o755)).To(Succeed())
}

var _ = Describe("agent.install on unattended installs", func() {
	var configDir, providerDir, received string

	BeforeEach(func() {
		tmp := GinkgoT().TempDir()
		configDir = filepath.Join(tmp, "config")
		providerDir = filepath.Join(tmp, "providers")
		received = filepath.Join(tmp, "received")
		Expect(os.MkdirAll(configDir, 0o755)).To(Succeed())
		Expect(os.MkdirAll(providerDir, 0o755)).To(Succeed())

		orig := bus.Manager
		bus.Manager = bus.NewBus()
		DeferCleanup(func() { bus.Manager = orig })
	})

	stubInstall := func() **sdkConfig.Config {
		var got *sdkConfig.Config
		original := runInstallFn
		runInstallFn = func(cc *sdkConfig.Config) error {
			_, err := os.Stat(received)
			Expect(err).ToNot(HaveOccurred(), "agent.install was not published before the install")
			got = cc
			return nil
		}
		DeferCleanup(func() { runInstallFn = original })
		return &got
	}

	Context("AutoInstall", func() {
		BeforeEach(func() {
			Expect(os.WriteFile(filepath.Join(configDir, "config.yaml"),
				[]byte("#cloud-config\ndebug: true\ninstall:\n  auto: true\n  reboot: true\n  device: /dev/fromconfig\n"), 0o644)).To(Succeed())
		})

		// The provider's cloud config replaces whole top-level keys, as it
		// does for the provider flow, so its install block has to carry
		// reboot for the spec not to stop at the "press enter" prompt.
		It("publishes agent.install before installing and installs the cloud config the provider answers with", func() {
			fakeInstallProvider(providerDir, received, map[string]string{
				"cc": "#cloud-config\ninstall:\n  auto: true\n  reboot: true\n  device: /dev/fromprovider\n",
			})
			bus.Manager.Initialize(providerDir)
			got := stubInstall()

			installed, cc, _, err := AutoInstall("", false, configDir)
			Expect(err).ToNot(HaveOccurred())
			Expect(installed).To(BeTrue())

			sent, err := os.ReadFile(received)
			Expect(err).ToNot(HaveOccurred())
			Expect(string(sent)).To(HavePrefix(string(events.EventInstall) + "\n"))
			Expect(string(sent)).To(ContainSubstring("/dev/fromconfig"))
			Expect(string(sent)).To(ContainSubstring(`\"type\":\"auto\"`))

			Expect(*got).ToNot(BeNil())
			Expect((*got).Install.Device).To(Equal("/dev/fromprovider"))
			Expect((*got).Debug).To(BeTrue())
			Expect(cc).To(BeIdenticalTo(*got))
		})

		It("keeps the scanned config when the provider answers without a cloud config", func() {
			fakeInstallProvider(providerDir, received, map[string]string{})
			bus.Manager.Initialize(providerDir)
			got := stubInstall()

			installed, _, _, err := AutoInstall("", false, configDir)
			Expect(err).ToNot(HaveOccurred())
			Expect(installed).To(BeTrue())
			Expect((*got).Install.Device).To(Equal("/dev/fromconfig"))
		})

		It("installs the scanned config unchanged when there are no providers", func() {
			bus.Manager.Initialize(providerDir)
			Expect(bus.Manager.HasRegisteredPlugins()).To(BeFalse())

			var got *sdkConfig.Config
			original := runInstallFn
			runInstallFn = func(cc *sdkConfig.Config) error {
				got = cc
				return nil
			}
			DeferCleanup(func() { runInstallFn = original })

			installed, cc, _, err := AutoInstall("", false, configDir)
			Expect(err).ToNot(HaveOccurred())
			Expect(installed).To(BeTrue())
			Expect(got).To(BeIdenticalTo(cc))
			Expect(got.Install.Device).To(Equal("/dev/fromconfig"))
		})

		It("installs the scanned config when a provider fails the event", func() {
			failingInstallProvider(providerDir)
			bus.Manager.Initialize(providerDir)

			var got *sdkConfig.Config
			original := runInstallFn
			runInstallFn = func(cc *sdkConfig.Config) error {
				got = cc
				return nil
			}
			DeferCleanup(func() { runInstallFn = original })

			installed, cc, _, err := AutoInstall("", false, configDir)
			Expect(err).ToNot(HaveOccurred())
			Expect(installed).To(BeTrue())
			Expect(got).ToNot(BeNil())
			Expect(got).To(BeIdenticalTo(cc))
			Expect(got.Install.Device).To(Equal("/dev/fromconfig"))
			Expect(got.Debug).To(BeTrue())
		})

		It("still installs the cloud config a provider answered with when another one fails the event", func() {
			fakeInstallProvider(providerDir, received, map[string]string{
				"cc": "#cloud-config\ninstall:\n  auto: true\n  reboot: true\n  device: /dev/fromprovider\n",
			})
			failingInstallProvider(providerDir)
			bus.Manager.Initialize(providerDir)
			got := stubInstall()

			installed, _, _, err := AutoInstall("", false, configDir)
			Expect(err).ToNot(HaveOccurred())
			Expect(installed).To(BeTrue())
			Expect(*got).ToNot(BeNil())
			Expect((*got).Install.Device).To(Equal("/dev/fromprovider"))
			Expect((*got).Debug).To(BeTrue())
		})
	})

	Context("ManualInstall", func() {
		var configFile string

		BeforeEach(func() {
			configFile = filepath.Join(configDir, "manual.yaml")
			Expect(os.WriteFile(configFile,
				[]byte("#cloud-config\ndebug: true\ninstall:\n  device: /dev/fromconfig\n"), 0o644)).To(Succeed())
		})

		It("publishes agent.install before installing and installs the cloud config the provider answers with", func() {
			fakeInstallProvider(providerDir, received, map[string]string{
				"cc": "#cloud-config\ninstall:\n  device: /dev/fromprovider\n",
			})
			bus.Manager.Initialize(providerDir)
			got := stubInstall()

			Expect(ManualInstall(configFile, "", "", false, false, false, false, false)).To(Succeed())

			sent, err := os.ReadFile(received)
			Expect(err).ToNot(HaveOccurred())
			Expect(string(sent)).To(HavePrefix(string(events.EventInstall) + "\n"))
			Expect(string(sent)).To(ContainSubstring(`\"type\":\"manual\"`))

			Expect(*got).ToNot(BeNil())
			Expect((*got).Install.Device).To(Equal("/dev/fromprovider"))
			Expect((*got).Debug).To(BeTrue())
		})

		It("tells the providers the install is interactive when the installer started it", func() {
			fakeInstallProvider(providerDir, received, map[string]string{})
			bus.Manager.Initialize(providerDir)
			stubInstall()
			GinkgoT().Setenv(events.EnvInstallType, events.InstallTypeInteractive)

			Expect(ManualInstall(configFile, "", "", false, false, false, false, false)).To(Succeed())

			sent, err := os.ReadFile(received)
			Expect(err).ToNot(HaveOccurred())
			Expect(string(sent)).To(ContainSubstring(`\"type\":\"interactive\"`))
		})

		It("installs the scanned config unchanged when there are no providers", func() {
			bus.Manager.Initialize(providerDir)

			var got *sdkConfig.Config
			original := runInstallFn
			runInstallFn = func(cc *sdkConfig.Config) error {
				got = cc
				return nil
			}
			DeferCleanup(func() { runInstallFn = original })

			Expect(ManualInstall(configFile, "", "/dev/fromflag", false, false, false, false, false)).To(Succeed())
			Expect(got).ToNot(BeNil())
			Expect(got.Install.Device).To(Equal("/dev/fromflag"))
		})

		It("installs the scanned config when a provider fails the event", func() {
			failingInstallProvider(providerDir)
			bus.Manager.Initialize(providerDir)

			var got *sdkConfig.Config
			original := runInstallFn
			runInstallFn = func(cc *sdkConfig.Config) error {
				got = cc
				return nil
			}
			DeferCleanup(func() { runInstallFn = original })

			Expect(ManualInstall(configFile, "", "", false, false, false, false, false)).To(Succeed())
			Expect(got).ToNot(BeNil())
			Expect(got.Install.Device).To(Equal("/dev/fromconfig"))
			Expect(got.Debug).To(BeTrue())
		})

		It("still installs the cloud config a provider answered with when another one fails the event", func() {
			fakeInstallProvider(providerDir, received, map[string]string{
				"cc": "#cloud-config\ninstall:\n  device: /dev/fromprovider\n",
			})
			failingInstallProvider(providerDir)
			bus.Manager.Initialize(providerDir)
			got := stubInstall()

			Expect(ManualInstall(configFile, "", "", false, false, false, false, false)).To(Succeed())
			Expect(*got).ToNot(BeNil())
			Expect((*got).Install.Device).To(Equal("/dev/fromprovider"))
			Expect((*got).Debug).To(BeTrue())
		})
	})
})
