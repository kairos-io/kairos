package ciguard_test

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"gopkg.in/yaml.v3"
)

type factoryStep struct {
	Name string            `yaml:"name"`
	ID   string            `yaml:"id"`
	If   string            `yaml:"if"`
	Uses string            `yaml:"uses"`
	Run  string            `yaml:"run"`
	Env  map[string]string `yaml:"env"`
	With map[string]any    `yaml:"with"`
}

// factoryBuildSteps returns the steps of the build job of
// reusable-factory.yaml, in order.
func factoryBuildSteps() []factoryStep {
	data, err := os.ReadFile(filepath.Join(workflowsDir, "reusable-factory.yaml"))
	Expect(err).ToNot(HaveOccurred())
	var w struct {
		Jobs map[string]struct {
			Steps []factoryStep `yaml:"steps"`
		} `yaml:"jobs"`
	}
	Expect(yaml.Unmarshal(data, &w)).To(Succeed())
	build, ok := w.Jobs["build"]
	Expect(ok).To(BeTrue(), "reusable-factory.yaml has no build job")
	return build.Steps
}

func stepIndex(steps []factoryStep, match func(factoryStep) bool) int {
	for i, s := range steps {
		if match(s) {
			return i
		}
	}
	return -1
}

// factoryStubs stand in for docker and go. Each records its arguments, so a
// test can see what a step ran without a daemon or a toolchain.
const factoryStub = `#!/bin/bash
echo "$@" >> "$STUB_DIR/$(basename "$0").log"
`

// The reusable factory is called from other repositories, and every relative
// path in its steps resolves against the caller's checkout. These specs run
// the steps in a directory that holds none of the kairos-io/kairos source,
// which is what such a caller looks like.
var _ = Describe("reusable-factory.yaml test keys", func() {
	var (
		steps    []factoryStep
		stubDir  string
		workDir  string
		runner   string
		outFile  string
		stubLogs = func(name string) string {
			data, err := os.ReadFile(filepath.Join(stubDir, name+".log"))
			if os.IsNotExist(err) {
				return ""
			}
			Expect(err).ToNot(HaveOccurred())
			return string(data)
		}
	)

	runStep := func(s factoryStep, env ...string) (string, error) {
		cmd := exec.Command("bash", "-e", "-c", s.Run)
		cmd.Dir = workDir
		cmd.Env = append([]string{
			"PATH=" + stubDir + ":/usr/bin:/bin",
			"STUB_DIR=" + stubDir,
			"RUNNER_TEMP=" + runner,
			"GITHUB_OUTPUT=" + outFile,
		}, env...)
		var out bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &out
		err := cmd.Run()
		return out.String(), err
	}

	BeforeEach(func() {
		steps = factoryBuildSteps()
		stubDir = GinkgoT().TempDir()
		workDir = GinkgoT().TempDir()
		runner = GinkgoT().TempDir()
		outFile = filepath.Join(GinkgoT().TempDir(), "github_output")
		for _, name := range []string{"docker", "go"} {
			Expect(os.WriteFile(filepath.Join(stubDir, name), []byte(factoryStub), 0o755)).To(Succeed())
		}
	})

	It("generates the keys with the selected AuroraBoot image, not the caller's source", func() {
		i := stepIndex(steps, func(s factoryStep) bool { return s.ID == "test-keys" })
		Expect(i).ToNot(Equal(-1), "no step with id test-keys")
		s := steps[i]
		Expect(s.If).To(Equal("inputs.generate_test_keys"))
		Expect(s.Env).To(HaveKeyWithValue("AURORABOOT_IMAGE", "${{ steps.aurora.outputs.image }}"))

		out, err := runStep(s, "AURORABOOT_IMAGE=example.org/auroraboot:ci")
		Expect(err).ToNot(HaveOccurred(), out)

		keys := filepath.Join(runner, "test-keys")
		Expect(keys).To(BeADirectory())
		Expect(stubLogs("go")).To(BeEmpty())
		Expect(stubLogs("docker")).To(Equal(fmt.Sprintf(
			"run --rm --user %d:%d -v %s:/keys example.org/auroraboot:ci genkey -e 30 -o /keys kairos-test\n",
			os.Getuid(), os.Getgid(), keys)))

		output, err := os.ReadFile(outFile)
		Expect(err).ToNot(HaveOccurred())
		Expect(string(output)).To(Equal("keys_dir=" + keys + "\n"))
	})

	It("sets up Go and builds nothing from source when only the keys are asked for", func() {
		var problems []string
		for _, s := range steps {
			needsSource := strings.HasPrefix(s.Uses, "actions/setup-go@") ||
				strings.Contains(s.Run, "go build") ||
				strings.Contains(s.Run, "go run") ||
				strings.Contains(s.Run, "cd auroraboot")
			if needsSource && strings.Contains(s.If, "generate_test_keys") {
				problems = append(problems, s.Name+" runs when generate_test_keys is set: "+s.If)
			}
		}
		Expect(problems).To(BeEmpty(), "\n  %s", strings.Join(problems, "\n  "))
	})

	// genkey -o /keys writes PK, KEK and db as .key, .pem, .der, .esl and
	// .auth, and tpm2-pcr-private.pem, at the root of /keys.
	It("hands the generated directory to the trusted boot build and the upload", func() {
		iso := stepIndex(steps, func(s factoryStep) bool { return s.ID == "generate-iso" })
		Expect(iso).ToNot(Equal(-1))
		Expect(steps[iso].Env).To(HaveKeyWithValue("KEYS_DIR_INPUT",
			"${{ steps.test-keys.outputs.keys_dir || inputs.keys_dir }}"))
		Expect(steps[iso].Run).To(ContainSubstring(`-v "$KEYS_DIR_INPUT:/keys"`))
		for _, flag := range []string{
			"--public-keys /keys",
			"--tpm-pcr-private-key /keys/tpm2-pcr-private.pem",
			"--sb-key /keys/db.key --sb-cert /keys/db.pem",
		} {
			Expect(steps[iso].Run).To(ContainSubstring(flag))
		}

		upload := stepIndex(steps, func(s factoryStep) bool {
			return strings.HasPrefix(s.Uses, "actions/upload-artifact@") &&
				strings.Contains(fmt.Sprint(s.With["name"]), ".test-keys")
		})
		Expect(upload).ToNot(Equal(-1))
		Expect(steps[upload].With).To(HaveKeyWithValue("path", "${{ steps.test-keys.outputs.keys_dir }}"))
	})

	Describe("the test system extensions", func() {
		var check int

		BeforeEach(func() {
			check = stepIndex(steps, func(s factoryStep) bool {
				return s.If == "inputs.generate_test_sysext" && strings.Contains(s.Run, "cmd/test-artifacts/main.go")
			})
			Expect(check).ToNot(Equal(-1), "no step checks that cmd/test-artifacts is in the checkout")
		})

		It("stop a caller whose checkout lacks the generator, before the image is built", func() {
			out, err := runStep(steps[check], "GITHUB_REPOSITORY=example/elsewhere")
			Expect(err).To(HaveOccurred())
			Expect(out).To(ContainSubstring("::error::"))
			Expect(out).To(ContainSubstring("example/elsewhere"))
			Expect(out).To(ContainSubstring("sysext_dir"))

			firstBuild := stepIndex(steps, func(s factoryStep) bool {
				return strings.HasPrefix(s.Uses, "docker/build-push-action@")
			})
			Expect(firstBuild).ToNot(Equal(-1))
			Expect(check).To(BeNumerically("<", firstBuild))
		})

		It("go ahead in a checkout of kairos-io/kairos", func() {
			Expect(os.MkdirAll(filepath.Join(workDir, "cmd", "test-artifacts"), 0o755)).To(Succeed())
			Expect(os.WriteFile(filepath.Join(workDir, "cmd", "test-artifacts", "main.go"), nil, 0o644)).To(Succeed())
			out, err := runStep(steps[check], "GITHUB_REPOSITORY=kairos-io/kairos")
			Expect(err).ToNot(HaveOccurred(), out)
		})

		It("are signed with the generated keys on a trusted boot build", func() {
			i := stepIndex(steps, func(s factoryStep) bool { return s.ID == "test-sysext" })
			Expect(i).ToNot(Equal(-1), "no step with id test-sysext")
			Expect(i).To(BeNumerically(">", stepIndex(steps, func(s factoryStep) bool { return s.ID == "test-keys" })))
			Expect(steps[i].Env).To(HaveKeyWithValue("KEYS_DIR", "${{ steps.test-keys.outputs.keys_dir }}"))
			Expect(steps[i].Run).To(ContainSubstring(`--key "$KEYS_DIR/db.key" --cert "$KEYS_DIR/db.pem"`))

			iso := stepIndex(steps, func(s factoryStep) bool { return s.ID == "generate-iso" })
			Expect(iso).ToNot(Equal(-1))
			Expect(steps[iso].Env).To(HaveKeyWithValue("SYSEXT_DIR_INPUT",
				"${{ steps.test-sysext.outputs.sysext_dir || inputs.sysext_dir }}"))
		})
	})
})
