package bundled_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/kairos-io/kairos/v4/kairos-init/pkg/bundled"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"gopkg.in/yaml.v3"
)

type pkiTrustStage struct {
	If       string   `yaml:"if"`
	Commands []string `yaml:"commands"`
}

func pkiTrustMigrateStage() pkiTrustStage {
	raw, err := bundled.EmbeddedConfigs.ReadFile("cloudconfigs/01_pki_trust_migrate.yaml")
	Expect(err).ToNot(HaveOccurred())

	var config struct {
		Stages map[string][]pkiTrustStage `yaml:"stages"`
	}
	Expect(yaml.Unmarshal(raw, &config)).To(Succeed())
	Expect(config.Stages).To(HaveLen(1))
	Expect(config.Stages["boot"]).To(HaveLen(1))
	return config.Stages["boot"][0]
}

// pkiTrustSandbox is a stand-in root. The stage and its condition are rewritten
// to point inside it, so nothing outside the temp dir is read or written.
type pkiTrustSandbox struct {
	root string
}

func newPkiTrustSandbox() *pkiTrustSandbox {
	s := &pkiTrustSandbox{root: GinkgoT().TempDir()}
	Expect(os.MkdirAll(filepath.Join(s.root, "bin"), 0o755)).To(Succeed())
	// update-ca-certificates needs root and a real trust store: log the call.
	stub := "#!/bin/sh\necho called >> \"" + s.path("update.log") + "\"\n"
	Expect(os.WriteFile(s.path("bin/update-ca-certificates"), []byte(stub), 0o755)).To(Succeed())
	return s
}

func (s *pkiTrustSandbox) path(p string) string { return filepath.Join(s.root, p) }

func (s *pkiTrustSandbox) rewrite(script string) string {
	for old, replacement := range map[string]string{
		"/etc/os-release":              s.path("etc/os-release"),
		"/usr/local/.state":            s.path("state"),
		"/etc/pki/trust/anchors":       s.path("etc/pki/trust/anchors"),
		"/usr/share/pki/trust/anchors": s.path("usr/share/pki/trust/anchors"),
	} {
		script = strings.ReplaceAll(script, old, replacement)
	}
	return script
}

func (s *pkiTrustSandbox) osRelease(content string) {
	Expect(os.MkdirAll(s.path("etc"), 0o755)).To(Succeed())
	Expect(os.WriteFile(s.path("etc/os-release"), []byte(content), 0o644)).To(Succeed())
}

func (s *pkiTrustSandbox) write(p, content string) {
	Expect(os.MkdirAll(filepath.Dir(s.path(p)), 0o755)).To(Succeed())
	Expect(os.WriteFile(s.path(p), []byte(content), 0o644)).To(Succeed())
}

func (s *pkiTrustSandbox) sh(script string) error {
	cmd := exec.Command("sh", "-c", s.rewrite(script))
	cmd.Env = append(os.Environ(), "PATH="+s.path("bin")+":"+os.Getenv("PATH"))
	out, err := cmd.CombinedOutput()
	GinkgoWriter.Printf("%s", out)
	return err
}

var _ = Describe("PKI trust migration cloud-config", func() {
	var stage pkiTrustStage

	BeforeEach(func() { stage = pkiTrustMigrateStage() })

	It("runs in the boot stage with a SUSE, old-directory and unmounted guard", func() {
		Expect(stage.If).To(ContainSubstring("suse"))
		Expect(stage.If).To(ContainSubstring("ID_LIKE"))
		Expect(stage.If).To(ContainSubstring("/usr/local/.state/usr-share-pki-trust-anchors.bind"))
		Expect(stage.If).To(ContainSubstring("/usr/local/.state/usr-share-pki-trust.bind/anchors"))
		Expect(stage.If).To(ContainSubstring("! mountpoint -q /usr/share/pki/trust/anchors"))
		Expect(stage.Commands).To(HaveLen(1))
	})

	It("is skipped unless the system is SUSE family and an old directory exists", func() {
		cases := []struct {
			name      string
			osRelease string
			oldDir    string
			want      bool
		}{
			{"Leap", "ID=\"opensuse-leap\"\nID_LIKE=\"suse opensuse\"\n", "state/usr-share-pki-trust-anchors.bind", true},
			{"SLES through ID_LIKE", "ID=\"sles\"\nID_LIKE=\"suse\"\n", "state/usr-share-pki-trust.bind/anchors", true},
			{"Tumbleweed", "ID=\"opensuse-tumbleweed\"\nID_LIKE=\"opensuse suse\"\n", "state/usr-share-pki-trust-anchors.bind", true},
			{"SUSE without the old directories", "ID=\"opensuse-leap\"\nID_LIKE=\"suse opensuse\"\n", "", false},
			{"Ubuntu", "ID=ubuntu\nID_LIKE=debian\n", "state/usr-share-pki-trust-anchors.bind", false},
			{"Fedora", "ID=fedora\n", "state/usr-share-pki-trust-anchors.bind", false},
			{"Alpine", "ID=alpine\n", "state/usr-share-pki-trust-anchors.bind", false},
			{"Hadron", "ID=hadron\n", "state/usr-share-pki-trust-anchors.bind", false},
			{"a suse word outside ID and ID_LIKE", "ID=ubuntu\nPRETTY_NAME=\"suse fan\"\n", "state/usr-share-pki-trust-anchors.bind", false},
		}
		for _, c := range cases {
			s := newPkiTrustSandbox()
			s.osRelease(c.osRelease)
			if c.oldDir != "" {
				Expect(os.MkdirAll(s.path(c.oldDir), 0o755)).To(Succeed())
			}
			err := s.sh(stage.If)
			if c.want {
				Expect(err).ToNot(HaveOccurred(), c.name)
			} else {
				Expect(err).To(HaveOccurred(), c.name)
			}
		}
	})

	It("copies new certs from both old directories, keeps existing files and the sources, and is a no-op on a second run", func() {
		s := newPkiTrustSandbox()
		s.write("state/usr-share-pki-trust-anchors.bind/one.pem", "one")
		s.write("state/usr-share-pki-trust-anchors.bind/clash.pem", "old clash")
		s.write("state/usr-share-pki-trust.bind/anchors/two.pem", "two")
		s.write("etc/pki/trust/anchors/clash.pem", "kept clash")

		Expect(s.sh(stage.Commands[0])).To(Succeed())

		for name, want := range map[string]string{"one.pem": "one", "two.pem": "two", "clash.pem": "kept clash"} {
			got, err := os.ReadFile(s.path("etc/pki/trust/anchors/" + name))
			Expect(err).ToNot(HaveOccurred())
			Expect(string(got)).To(Equal(want), name)
		}
		Expect(s.path("state/usr-share-pki-trust-anchors.bind/one.pem")).To(BeAnExistingFile())
		Expect(s.path("state/usr-share-pki-trust-anchors.bind/clash.pem")).To(BeAnExistingFile())
		Expect(s.path("state/usr-share-pki-trust.bind/anchors/two.pem")).To(BeAnExistingFile())
		log, err := os.ReadFile(s.path("update.log"))
		Expect(err).ToNot(HaveOccurred())
		Expect(string(log)).To(Equal("called\n"))

		Expect(s.sh(stage.Commands[0])).To(Succeed())
		log, err = os.ReadFile(s.path("update.log"))
		Expect(err).ToNot(HaveOccurred())
		Expect(string(log)).To(Equal("called\n"), "second run must not run update-ca-certificates again")
	})

	It("exits 0 and does not run update-ca-certificates when there is nothing to copy", func() {
		s := newPkiTrustSandbox()
		Expect(os.MkdirAll(s.path("state/usr-share-pki-trust-anchors.bind"), 0o755)).To(Succeed())
		Expect(s.sh(stage.Commands[0])).To(Succeed())
		Expect(s.path("update.log")).ToNot(BeAnExistingFile())
	})
})
