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
	Name string `yaml:"name"`
	Uses string `yaml:"uses"`
	Run  string `yaml:"run"`
}

type signingJob struct {
	Permissions yaml.Node     `yaml:"permissions"`
	Steps       []signingStep `yaml:"steps"`
}

type signingWorkflow struct {
	Jobs map[string]signingJob `yaml:"jobs"`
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

func loadSigningWorkflow(file string) signingWorkflow {
	data, err := os.ReadFile(filepath.Join(workflowsDir, file))
	Expect(err).ToNot(HaveOccurred())
	var w signingWorkflow
	Expect(yaml.Unmarshal(data, &w)).To(Succeed())
	return w
}

func holdsIDToken(j signingJob) bool {
	p, err := parsePermissions(j.Permissions)
	Expect(err).ToNot(HaveOccurred())
	return p.level("id-token") == levels["write"]
}

var _ = Describe("Factory signing isolation", func() {
	var jobs map[string]signingJob

	BeforeEach(func() {
		jobs = loadSigningWorkflow("reusable-factory.yaml").Jobs
	})

	// Build L3 asks that the signing material is out of reach of the
	// user-defined build steps (kairos-io/kairos#215, item 2.1).
	It("runs no build step in a job that holds id-token: write", func() {
		var problems []string
		for name, j := range jobs {
			if !holdsIDToken(j) {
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
		Expect(problems).To(BeEmpty(), "jobs holding id-token: write run build steps:\n  %s",
			strings.Join(problems, "\n  "))
	})

	It("keeps a job that signs and attests what the build produced", func() {
		signers := 0
		for _, j := range jobs {
			if !holdsIDToken(j) {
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
