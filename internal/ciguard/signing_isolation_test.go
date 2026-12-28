package ciguard_test

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"gopkg.in/yaml.v3"
)

type signingStep struct {
	Name string         `yaml:"name"`
	Uses string         `yaml:"uses"`
	Run  string         `yaml:"run"`
	With map[string]any `yaml:"with"`
}

type signingJob struct {
	Permissions yaml.Node     `yaml:"permissions"`
	Steps       []signingStep `yaml:"steps"`
}

type signingWorkflow struct {
	Permissions yaml.Node             `yaml:"permissions"`
	Jobs        map[string]signingJob `yaml:"jobs"`
}

// buildActions are the actions that run or prepare a build. A job that
// holds an OIDC token must not use them: the token is what Sigstore
// signs provenance with, and a build step that can read it can forge
// provenance for any artifact.
var buildActions = []string{
	"actions/checkout",
	"docker/build-push-action",
	"docker/setup-buildx-action",
	"actions/setup-go",
}

var buildCommand = regexp.MustCompile(`\b(docker (build|run|buildx)|auroraboot|go (build|run|test)|make|skopeo)\b`)

func parseSigningWorkflow(data []byte) (signingWorkflow, error) {
	var w signingWorkflow
	err := yaml.Unmarshal(data, &w)
	return w, err
}

func loadSigningWorkflow(file string) signingWorkflow {
	data, err := os.ReadFile(filepath.Join(workflowsDir, file))
	Expect(err).ToNot(HaveOccurred())
	w, err := parseSigningWorkflow(data)
	Expect(err).ToNot(HaveOccurred())
	return w
}

// holdsIDToken reports whether the job runs with id-token: write. A job
// without a permissions block inherits the workflow-level one, and a block
// of its own, even an empty one, replaces it.
func (w signingWorkflow) holdsIDToken(j signingJob) bool {
	node := j.Permissions
	if node.Kind == 0 {
		node = w.Permissions
	}
	p, err := parsePermissions(node)
	Expect(err).ToNot(HaveOccurred())
	return p.level("id-token") == levels["write"]
}

// buildStepProblems lists the build steps that run in a job holding
// id-token: write.
func buildStepProblems(w signingWorkflow) []string {
	var problems []string
	for name, j := range w.Jobs {
		if !w.holdsIDToken(j) {
			continue
		}
		for _, s := range j.Steps {
			for _, a := range buildActions {
				if strings.HasPrefix(s.Uses, a+"@") {
					problems = append(problems, name+": step "+s.Name+" uses "+s.Uses)
				}
			}
			if m := buildCommand.FindString(s.Run); m != "" {
				problems = append(problems, name+": step "+s.Name+" runs "+m)
			}
		}
	}
	sort.Strings(problems)
	return problems
}

var _ = Describe("Factory signing isolation", func() {
	var workflow signingWorkflow

	BeforeEach(func() {
		workflow = loadSigningWorkflow("reusable-factory.yaml")
	})

	// Build L3 asks that the signing material is out of reach of the
	// user-defined build steps (kairos-io/kairos#215, item 2.1).
	It("runs no build step in a job that holds id-token: write", func() {
		problems := buildStepProblems(workflow)
		Expect(problems).To(BeEmpty(), "jobs holding id-token: write run build steps:\n  %s",
			strings.Join(problems, "\n  "))
	})

	It("keeps a job that signs and attests what the build produced", func() {
		signers := 0
		for _, j := range workflow.Jobs {
			if !workflow.holdsIDToken(j) {
				continue
			}
			signers++
			attests := false
			for _, s := range j.Steps {
				if strings.HasPrefix(s.Uses, "actions/attest-build-provenance@") {
					attests = true
				}
			}
			Expect(attests).To(BeTrue(), "a job with id-token: write must attest provenance")
		}
		Expect(signers).To(BeNumerically(">=", 1), "expected a job holding id-token: write to sign and attest")
	})
})
