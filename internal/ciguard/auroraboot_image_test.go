package ciguard_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"gopkg.in/yaml.v3"
)

const resolveScript = "../../.github/public-cloud/resolve-auroraboot-image.sh"

// The stubs stand in for docker and cosign. docker prints a fixed manifest
// and cosign records what it was asked to verify, so the tests can see which
// reference was checked and against which signer without a network.
const dockerStub = `#!/bin/bash
echo "$@" >> "$STUB_DIR/docker.log"
if [ -n "$STUB_DOCKER_FAIL" ]; then
  echo "docker: no such image" >&2
  exit 1
fi
cat "$STUB_DIR/manifest"
`

const cosignStub = `#!/bin/bash
echo "$@" >> "$STUB_DIR/cosign.log"
echo '[{"verified":"noise on stdout"}]'
if [ -n "$STUB_COSIGN_FAIL" ]; then
  echo "Error: no matching signatures" >&2
  exit 1
fi
`

var _ = Describe("resolve-auroraboot-image.sh", func() {
	var (
		dir      string
		manifest = []byte(`{"schemaVersion":2,"manifests":[{"digest":"sha256:aaaa"}]}`)
		digest   string
	)

	run := func(env []string, args ...string) (stdout, stderr string, err error) {
		cmd := exec.Command("bash", append([]string{resolveScript}, args...)...)
		cmd.Env = append([]string{"PATH=" + dir + ":/usr/bin:/bin", "STUB_DIR=" + dir}, env...)
		var out, errOut bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &errOut
		err = cmd.Run()
		return out.String(), errOut.String(), err
	}

	logOf := func(name string) string {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if os.IsNotExist(err) {
			return ""
		}
		Expect(err).ToNot(HaveOccurred())
		return string(data)
	}

	BeforeEach(func() {
		dir = GinkgoT().TempDir()
		Expect(os.WriteFile(filepath.Join(dir, "docker"), []byte(dockerStub), 0o755)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(dir, "cosign"), []byte(cosignStub), 0o755)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(dir, "manifest"), manifest, 0o644)).To(Succeed())
		sum := sha256.Sum256(manifest)
		digest = "sha256:" + hex.EncodeToString(sum[:])
	})

	It("verifies the digest it resolved against the release workflow of that tag", func() {
		_, _, err := run(nil, "v4.8.0")
		Expect(err).ToNot(HaveOccurred())
		verified := logOf("cosign.log")
		Expect(verified).To(HavePrefix("verify "))
		Expect(verified).To(ContainSubstring("quay.io/kairos/auroraboot@" + digest))
		Expect(verified).ToNot(ContainSubstring("auroraboot:v4.8.0"))
		Expect(verified).To(ContainSubstring(
			"--certificate-identity https://github.com/kairos-io/kairos/.github/workflows/_attest-image.yaml@refs/tags/v4.8.0"))
		Expect(verified).To(ContainSubstring(
			"--certificate-oidc-issuer https://token.actions.githubusercontent.com"))
	})

	It("prints nothing and fails when the signature does not verify", func() {
		stdout, stderr, err := run([]string{"STUB_COSIGN_FAIL=1"}, "v4.8.0")
		Expect(err).To(HaveOccurred())
		Expect(stdout).To(BeEmpty())
		Expect(stderr).To(ContainSubstring("no matching signatures"))
	})

	It("prints nothing and fails when the registry does not return the image", func() {
		stdout, _, err := run([]string{"STUB_DOCKER_FAIL=1"}, "v4.8.0")
		Expect(err).To(HaveOccurred())
		Expect(stdout).To(BeEmpty())
		Expect(logOf("cosign.log")).To(BeEmpty())
	})

	It("fails without verifying when the registry returns an empty manifest", func() {
		Expect(os.WriteFile(filepath.Join(dir, "manifest"), nil, 0o644)).To(Succeed())
		stdout, _, err := run(nil, "v4.8.0")
		Expect(err).To(HaveOccurred())
		Expect(stdout).To(BeEmpty())
		Expect(logOf("cosign.log")).To(BeEmpty())
	})
})

type cloudStep struct {
	Name string `yaml:"name"`
	Uses string `yaml:"uses"`
	Run  string `yaml:"run"`
}

type cloudJob struct {
	Steps []cloudStep `yaml:"steps"`
}

var _ = Describe("upload-cloud-images.yaml", func() {
	var jobs map[string]cloudJob

	BeforeEach(func() {
		data, err := os.ReadFile(filepath.Join(workflowsDir, "upload-cloud-images.yaml"))
		Expect(err).ToNot(HaveOccurred())
		var w struct {
			Jobs map[string]cloudJob `yaml:"jobs"`
		}
		Expect(yaml.Unmarshal(data, &w)).To(Succeed())
		jobs = w.Jobs
	})

	// The image runs privileged with the docker socket in a job that holds
	// cloud credentials (kairos-io/kairos#6316).
	It("runs AuroraBoot only from a digest that was verified", func() {
		var problems []string
		for name, j := range jobs {
			runsAuroraBoot, resolves, installsCosign := false, false, false
			for _, s := range j.Steps {
				if strings.Contains(s.Run, "docker run") {
					runsAuroraBoot = true
				}
				if strings.Contains(s.Run, "resolve-auroraboot-image.sh") {
					resolves = true
				}
				if strings.HasPrefix(s.Uses, "sigstore/cosign-installer@") {
					installsCosign = true
				}
				if strings.Contains(s.Run, "kairos/auroraboot:") {
					problems = append(problems, name+": step "+s.Name+" names the AuroraBoot image by tag")
				}
			}
			if !runsAuroraBoot {
				continue
			}
			if !resolves {
				problems = append(problems, name+": does not call resolve-auroraboot-image.sh")
			}
			if !installsCosign {
				problems = append(problems, name+": does not install cosign")
			}
		}
		Expect(problems).To(BeEmpty(), "\n  %s", strings.Join(problems, "\n  "))
	})
})
