package bundled_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/kairos-io/kairos/v4/kairos-init/pkg/bundled"
	"github.com/kairos-io/kairos/v4/kairos-init/pkg/values"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"gopkg.in/yaml.v3"
)

// networkdBinary is where every distro Kairos builds keeps the daemon, and
// where dracut's 01systemd-networkd module installs it in the initramfs. The
// build steps in kairos-init/pkg/stages/steps_init.go test the same path.
const networkdBinary = "/usr/lib/systemd/systemd-networkd"

// kernelCmdline is where the DHCP stages read the kernel arguments from.
const kernelCmdline = "/proc/cmdline"

type networkStage struct {
	Name     string `yaml:"name"`
	If       string `yaml:"if"`
	OnlyIfOs string `yaml:"only_os"`
	Commands []string
	Files    []struct {
		Path string `yaml:"path"`
	} `yaml:"files"`
	Directories []struct {
		Path string `yaml:"path"`
	} `yaml:"directories"`
	Systemctl struct {
		Enable []string `yaml:"enable"`
	} `yaml:"systemctl"`
}

// networkStages returns every stage of the shipped 05_network.yaml, in file
// order, regardless of which stage name it hangs off.
func networkStages() []networkStage {
	raw, err := bundled.EmbeddedConfigs.ReadFile("cloudconfigs/05_network.yaml")
	Expect(err).ToNot(HaveOccurred())

	var config struct {
		Stages map[string][]networkStage `yaml:"stages"`
	}
	Expect(yaml.Unmarshal(raw, &config)).To(Succeed())

	var all []networkStage
	for _, stages := range config.Stages {
		all = append(all, stages...)
	}
	Expect(all).ToNot(BeEmpty())
	return all
}

// touchesNetworkd reports whether the stage only makes sense on a system that
// actually runs systemd-networkd: it writes into /etc/systemd/network, or it
// drives the daemon through networkctl.
func touchesNetworkd(stage networkStage) bool {
	for _, file := range stage.Files {
		if strings.HasPrefix(file.Path, "/etc/systemd/network") {
			return true
		}
	}
	for _, dir := range stage.Directories {
		if strings.HasPrefix(dir.Path, "/etc/systemd/network") {
			return true
		}
	}
	for _, command := range stage.Commands {
		if strings.Contains(command, "networkctl") {
			return true
		}
	}
	return false
}

var _ = Describe("NetworkConfig", func() {
	// The RHEL family ships NetworkManager and no systemd-networkd, so these
	// stages used to write two .network files nothing reads and then run
	// networkctl, which is not installed. That failed the initramfs stage on
	// every boot of every Rocky, AlmaLinux, CentOS, Oracle Linux and Fedora
	// image. Gating on the OS name cannot answer this, because the family
	// supports systemd-networkd when the user puts it in the base image.
	It("guards every systemd-networkd stage on the daemon being installed", func() {
		guarded := 0
		for _, stage := range networkStages() {
			if !touchesNetworkd(stage) {
				continue
			}
			Expect(stage.If).To(ContainSubstring(networkdBinary),
				"stage %q configures systemd-networkd without testing for it", stage.Name)
			guarded++
		}
		Expect(guarded).To(Equal(2), "expected the rootfs.before and initramfs DHCP stages")
	})

	// A yip `if` runs through `sh -c`, which is dash on Debian and busybox ash
	// on Alpine, so assert the guard is a real shell test rather than trusting
	// it reads like one.
	It("writes a guard that a POSIX shell evaluates against the real path", func() {
		var guard string
		for _, stage := range networkStages() {
			if touchesNetworkd(stage) {
				guard = stage.If
				break
			}
		}
		Expect(guard).ToNot(BeEmpty())

		root := GinkgoT().TempDir()
		Expect(os.MkdirAll(filepath.Join(root, "usr/lib/systemd"), 0o755)).To(Succeed())

		// The guard hardcodes absolute paths, so point the test at copies
		// rooted in the temp dir rather than at the machine running the suite.
		rooted := strings.ReplaceAll(guard, networkdBinary, filepath.Join(root, networkdBinary))
		rooted = strings.ReplaceAll(rooted, kernelCmdline, filepath.Join(root, "cmdline"))
		Expect(os.WriteFile(filepath.Join(root, "cmdline"), []byte("root=LABEL=COS_ACTIVE ro\n"), 0o600)).To(Succeed())

		Expect(exec.Command("sh", "-c", rooted).Run()).To(HaveOccurred(),
			"guard passed with no daemon installed")

		Expect(os.WriteFile(filepath.Join(root, networkdBinary), []byte("#!/bin/sh\n"), 0o755)).To(Succeed())
		Expect(exec.Command("sh", "-c", rooted).Run()).To(Succeed(),
			"guard failed with the daemon installed")
	})

	// The DHCP files sort before anything systemd-network-generator writes
	// from a kernel ip= argument, so with them in place a static address on
	// the command line is replaced by a DHCP lease, or by nothing where no
	// DHCP server answers. Both stages that write the files have to stand
	// down for a static address, and only for that: the autoconfiguration
	// forms of ip= are a request for exactly what the files do.
	DescribeTable("writes the DHCP files unless the kernel command line sets a static address",
		func(cmdline string, writes bool) {
			root := GinkgoT().TempDir()
			Expect(os.MkdirAll(filepath.Join(root, "usr/lib/systemd"), 0o755)).To(Succeed())
			Expect(os.WriteFile(filepath.Join(root, networkdBinary), []byte("#!/bin/sh\n"), 0o755)).To(Succeed())
			Expect(os.WriteFile(filepath.Join(root, "cmdline"), []byte(cmdline+"\n"), 0o600)).To(Succeed())

			checked := 0
			for _, stage := range networkStages() {
				if !touchesNetworkd(stage) {
					continue
				}
				Expect(stage.If).To(ContainSubstring(kernelCmdline),
					"stage %q writes the DHCP files without reading the kernel command line", stage.Name)
				rooted := strings.ReplaceAll(stage.If, networkdBinary, filepath.Join(root, networkdBinary))
				rooted = strings.ReplaceAll(rooted, kernelCmdline, filepath.Join(root, "cmdline"))

				// Run it where there are files to match: a word of the
				// command line must not be expanded against them.
				guard := exec.Command("sh", "-c", rooted)
				guard.Dir = root
				err := guard.Run()
				if writes {
					Expect(err).ToNot(HaveOccurred(), "stage %q is skipped for %q", stage.Name, cmdline)
				} else {
					Expect(err).To(HaveOccurred(), "stage %q runs for %q", stage.Name, cmdline)
				}
				checked++
			}
			Expect(checked).To(Equal(2), "expected the rootfs.before and initramfs DHCP stages")
		},
		Entry("no ip= at all", "root=LABEL=COS_ACTIVE ro console=ttyS0", true),
		Entry("the kernel form with every field", "ip=10.0.0.2::10.0.0.1:255.255.255.0:host:eth0:off", false),
		Entry("the kernel form with no interface", "ip=10.0.0.2::10.0.0.1:255.255.255.0:host::off", false),
		Entry("autoconfiguration set to none", "ip=10.0.0.2::10.0.0.1:24:host:eth0:none", false),
		Entry("autoconfiguration left empty", "ip=10.0.0.2::10.0.0.1:255.255.255.0:host:eth0", false),
		Entry("an address and nothing else", "ip=10.0.0.2", false),
		Entry("further fields after autoconfiguration", "ip=10.0.0.2::10.0.0.1:255.255.255.0:host:eth0:off:10.0.0.53", false),
		Entry("an IPv6 address", "ip=[2001:db8::2]::[2001:db8::1]:64:host:eth0:none", false),
		Entry("a static address among other arguments", "console=ttyS0 ip=10.0.0.2::10.0.0.1:255.255.255.0:host:eth0:off quiet", false),
		Entry("one static interface and one on DHCP", "ip=eth1:dhcp ip=10.0.0.2::10.0.0.1:255.255.255.0:host:eth0:none", false),
		Entry("ip=dhcp", "ip=dhcp", true),
		Entry("ip=on", "ip=on", true),
		Entry("ip=any", "ip=any", true),
		Entry("ip=off", "ip=off", true),
		Entry("DHCP with the leading fields empty", "ip=::::::dhcp", true),
		Entry("DHCP on a named interface", "ip=eth0:dhcp", true),
		Entry("IPv6 autoconfiguration", "ip=auto6", true),
		Entry("an address offered as a hint to DHCP", "ip=10.0.0.2::10.0.0.1:255.255.255.0:host:eth0:dhcp", true),
		Entry("another argument that ends in ip=", "nfsip=10.0.0.2 rd.neednet=1", true),
		Entry("a word the shell would expand", "c* ip=dhcp", true),
	)

	// Only RHEL's PRETTY_NAME contains "Red Hat", and yip matches only_os
	// against PRETTY_NAME. A stage meant for the whole family has to name the
	// rest of it, the way values.RHELFamilyRegex does.
	It("enables the RHEL family services on the whole family", func() {
		prettyNames := []string{
			"Red Hat Enterprise Linux 9.4 (Plow)",
			"Rocky Linux 9.8 (Blue Onyx)",
			"AlmaLinux 9.4 (Seafoam Ocelot)",
			"CentOS Stream 9",
			"Oracle Linux Server 9.4",
			"Fedora Linux 40 (Container Image)",
		}

		checked := 0
		for _, stage := range networkStages() {
			enabled := strings.Join(stage.Systemctl.Enable, " ")
			if !strings.Contains(enabled, "systemd-networkd") && !strings.Contains(enabled, "systemd-resolved") {
				continue
			}
			if !strings.Contains(stage.If, "/usr/lib/systemd/systemd-") {
				continue
			}
			pattern, err := regexp.Compile(stage.OnlyIfOs)
			Expect(err).ToNot(HaveOccurred())

			for _, name := range prettyNames {
				Expect(pattern.MatchString(name)).To(BeTrue(),
					"stage %q skips %q", stage.Name, name)
			}
			checked++
		}
		Expect(checked).To(Equal(2), "expected the networkd and resolved enable stages")
	})

	// The same list already exists in Go. If the two drift again, the stages
	// above start disagreeing with the build steps that enable the same units.
	It("covers the same distributions as the build steps", func() {
		family, err := regexp.Compile(values.RHELFamilyRegex)
		Expect(err).ToNot(HaveOccurred())

		for _, stage := range networkStages() {
			if !strings.Contains(strings.Join(stage.Systemctl.Enable, " "), "systemd-") {
				continue
			}
			if !strings.Contains(stage.If, "/usr/lib/systemd/systemd-") {
				continue
			}
			pattern, err := regexp.Compile(stage.OnlyIfOs)
			Expect(err).ToNot(HaveOccurred())

			for _, name := range []string{
				"Rocky Linux 9.8 (Blue Onyx)",
				"AlmaLinux 9.4 (Seafoam Ocelot)",
				"Red Hat Enterprise Linux 9.4 (Plow)",
			} {
				Expect(pattern.MatchString(name)).To(Equal(family.MatchString(name)),
					"stage %q disagrees with values.RHELFamilyRegex on %q", stage.Name, name)
			}
		}
	})
})
