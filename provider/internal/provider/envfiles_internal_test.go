package provider

import (
	"bytes"
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	loggerpkg "github.com/kairos-io/kairos/v4/sdk/types/logger"
	"github.com/kairos-io/kairos/v4/sdk/utils"
)

// A node bootstrapped by an older release never writes its service env files
// again, so an upgrade has to bring their mode down by itself.
// See kairos-io/kairos#4761.
var _ = Describe("Tightening the env files an older release wrote", func() {
	const content = "K3S_TOKEN=\"a-join-token\"\n"

	var (
		rootDir string
		logs    *bytes.Buffer
		logger  loggerpkg.KairosLogger
	)

	BeforeEach(func() {
		rootDir = GinkgoT().TempDir()
		logs = &bytes.Buffer{}
		logger = loggerpkg.NewBufferLogger(logs)
	})

	DescribeTable("makes the file readable by root only and keeps its content",
		func(path string) {
			file := filepath.Join(rootDir, path)
			Expect(os.MkdirAll(filepath.Dir(file), 0755)).To(Succeed())
			Expect(os.WriteFile(file, []byte(content), 0644)).To(Succeed())

			tightenEnvFiles(logger, rootDir)

			info, err := os.Stat(file)
			Expect(err).NotTo(HaveOccurred())
			Expect(info.Mode().Perm()).To(Equal(os.FileMode(utils.EnvFileMode)))
			Expect(os.ReadFile(file)).To(BeEquivalentTo(content))
		},
		Entry("k3s server, systemd", "/etc/sysconfig/k3s"),
		Entry("k3s agent, systemd", "/etc/sysconfig/k3s-agent"),
		Entry("k0s controller, systemd", "/etc/sysconfig/k0scontroller"),
		Entry("k0s worker, systemd", "/etc/sysconfig/k0sworker"),
		Entry("k3s server, openrc", "/etc/rancher/k3s/k3s.env"),
		Entry("k3s agent, openrc", "/etc/rancher/k3s/k3s-agent.env"),
		Entry("k0s controller, openrc", "/etc/k0s/k0scontroller.env"),
		Entry("k0s worker, openrc", "/etc/k0s/k0sworker.env"),
		Entry("edgevpn", EdgeVPNEnvFile),
	)

	It("creates nothing and stays quiet on a node that has none of them", func() {
		tightenEnvFiles(logger, rootDir)

		Expect(os.ReadDir(rootDir)).To(BeEmpty())
		Expect(logs.String()).To(BeEmpty())
	})

	It("warns about a file it cannot change and still handles the others", func() {
		// /etc/rancher is a file, so the paths below it fail with ENOTDIR.
		Expect(os.MkdirAll(filepath.Join(rootDir, "/etc/sysconfig"), 0755)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(rootDir, "/etc/rancher"), nil, 0644)).To(Succeed())
		file := filepath.Join(rootDir, "/etc/sysconfig/k0sworker")
		Expect(os.WriteFile(file, []byte(content), 0644)).To(Succeed())

		tightenEnvFiles(logger, rootDir)

		info, err := os.Stat(file)
		Expect(err).NotTo(HaveOccurred())
		Expect(info.Mode().Perm()).To(Equal(os.FileMode(utils.EnvFileMode)))
		Expect(logs.String()).To(ContainSubstring("/etc/rancher/k3s/k3s.env"))
	})
})
