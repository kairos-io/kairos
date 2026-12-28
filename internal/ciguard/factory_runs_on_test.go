package ciguard_test

import (
	"os"
	"path/filepath"
	"sort"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"gopkg.in/yaml.v3"
)

type factoryInput struct {
	Type     string    `yaml:"type"`
	Required bool      `yaml:"required"`
	Default  yaml.Node `yaml:"default"`
}

type factoryJob struct {
	RunsOn string `yaml:"runs-on"`
}

type factoryWorkflow struct {
	On struct {
		WorkflowCall struct {
			Inputs map[string]factoryInput `yaml:"inputs"`
		} `yaml:"workflow_call"`
	} `yaml:"on"`
	Jobs map[string]factoryJob `yaml:"jobs"`
}

// factoryDefaultRunners is the runner each job of reusable-factory.yaml
// picks when the caller does not set runs_on. A caller that never heard
// of the input must get exactly these GitHub-hosted runners.
var factoryDefaultRunners = map[string]string{
	"build": "(inputs.arch == 'arm64' && 'ubuntu-24.04-arm' || 'ubuntu-24.04')",
	"sign":  "'ubuntu-24.04'",
}

var _ = Describe("reusable-factory.yaml runner selection", func() {
	var w factoryWorkflow

	BeforeEach(func() {
		data, err := os.ReadFile(filepath.Join(workflowsDir, "reusable-factory.yaml"))
		Expect(err).ToNot(HaveOccurred())
		Expect(yaml.Unmarshal(data, &w)).To(Succeed())
	})

	It("offers an optional runs_on input that is empty by default", func() {
		in, ok := w.On.WorkflowCall.Inputs["runs_on"]
		Expect(ok).To(BeTrue(), "reusable-factory.yaml has no runs_on input")
		Expect(in.Type).To(Equal("string"))
		Expect(in.Required).To(BeFalse())
		Expect(in.Default.Kind).To(Equal(yaml.ScalarNode), "runs_on needs an explicit default")
		Expect(in.Default.Value).To(BeEmpty())
	})

	// A caller on self-hosted runners has to be able to move every job,
	// or the run waits forever for a GitHub-hosted runner it cannot use.
	It("runs every job on runs_on when it is set and on the GitHub-hosted default otherwise", func() {
		names := make([]string, 0, len(w.Jobs))
		for name := range w.Jobs {
			names = append(names, name)
		}
		sort.Strings(names)
		Expect(names).To(ConsistOf(keysOf(factoryDefaultRunners)),
			"a job was added or removed: give it a default runner in factoryDefaultRunners")

		for _, name := range names {
			want := "${{ inputs.runs_on != '' && fromJSON(inputs.runs_on) || " +
				factoryDefaultRunners[name] + " }}"
			Expect(w.Jobs[name].RunsOn).To(Equal(want), "job %s", name)
		}
	})
})

func keysOf(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}
