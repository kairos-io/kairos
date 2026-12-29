package ciguard_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

const resolveHadronScript = "../../.github/public-cloud/resolve-hadron-container-image.sh"

// The stubs stand in for curl, docker and cosign. curl prints a fixed answer
// of the quay tag API, docker prints a fixed manifest and cosign records what
// it was asked to verify, so the tests can see which reference was checked and
// against which signer without a network.
const curlStub = `#!/bin/bash
echo "$@" >> "$STUB_DIR/curl.log"
cat "$STUB_DIR/tags.json"
`

var _ = Describe("resolve-hadron-container-image.sh", func() {
	var (
		dir      string
		manifest = []byte(`{"schemaVersion":2,"manifests":[{"digest":"sha256:bbbb"}]}`)
		digest   string
	)

	run := func(env []string, args ...string) (stdout, stderr string, err error) {
		cmd := exec.Command("bash", append([]string{resolveHadronScript}, args...)...)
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
		Expect(os.WriteFile(filepath.Join(dir, "curl"), []byte(curlStub), 0o755)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(dir, "docker"), []byte(dockerStub), 0o755)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(dir, "cosign"), []byte(cosignStub), 0o755)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(dir, "manifest"), manifest, 0o644)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(dir, "tags.json"), []byte(`{"tags":[
			{"name":"v0.6.2-core-amd64-generic-v4.8.0"},
			{"name":"v0.6.3-core-amd64-generic-v4.8.0"},
			{"name":"v0.6.3-core-amd64-generic-v4.8.0-extra"},
			{"name":"v0.6.3-core-amd64-generic-v4.8.1"}]}`), 0o644)).To(Succeed())
		sum := sha256.Sum256(manifest)
		digest = "sha256:" + hex.EncodeToString(sum[:])
	})

	It("prints the newest hadron image of the release by digest", func() {
		stdout, _, err := run(nil, "v4.8.0")
		Expect(err).ToNot(HaveOccurred())
		Expect(stdout).To(Equal("quay.io/kairos/hadron@" + digest + "\n"))
		Expect(logOf("docker.log")).To(ContainSubstring(
			"quay.io/kairos/hadron:v0.6.3-core-amd64-generic-v4.8.0"))
	})

	It("verifies the digest it resolved against the factory workflow of that tag", func() {
		_, _, err := run(nil, "v4.8.0")
		Expect(err).ToNot(HaveOccurred())
		verified := logOf("cosign.log")
		Expect(verified).To(HavePrefix("verify "))
		Expect(verified).To(ContainSubstring("quay.io/kairos/hadron@" + digest))
		Expect(verified).ToNot(ContainSubstring("hadron:v0.6.3"))
		Expect(verified).To(ContainSubstring(
			"--certificate-identity https://github.com/kairos-io/kairos/.github/workflows/reusable-factory.yaml@refs/tags/v4.8.0"))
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

	It("fails without verifying when no hadron image matches the release", func() {
		stdout, stderr, err := run(nil, "v4.9.0")
		Expect(err).To(HaveOccurred())
		Expect(stdout).To(BeEmpty())
		Expect(stderr).To(ContainSubstring("Could not resolve hadron version"))
		Expect(logOf("docker.log")).To(BeEmpty())
		Expect(logOf("cosign.log")).To(BeEmpty())
	})

	It("refuses an argument that is not a release tag", func() {
		stdout, _, err := run(nil, "master")
		Expect(err).To(HaveOccurred())
		Expect(stdout).To(BeEmpty())
		Expect(logOf("curl.log")).To(BeEmpty())
	})
})
