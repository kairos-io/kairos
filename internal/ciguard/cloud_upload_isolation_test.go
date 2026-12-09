package ciguard_test

import (
	"sort"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// cloudLogins are the actions that give a job access to a cloud account.
var cloudLogins = []string{
	"google-github-actions/auth",
	"aws-actions/configure-aws-credentials",
	"azure/login",
}

func usesAny(s signingStep, prefixes []string) bool {
	for _, p := range prefixes {
		if strings.HasPrefix(s.Uses, p+"@") {
			return true
		}
	}
	return false
}

// buildsImage reports whether the job runs a container as root against the
// Docker socket to build a disk image.
func buildsImage(j signingJob) bool {
	for _, s := range j.Steps {
		if strings.Contains(s.Run, "docker run") {
			return true
		}
	}
	return false
}

func logsIn(j signingJob) bool {
	for _, s := range j.Steps {
		if usesAny(s, cloudLogins) {
			return true
		}
	}
	return false
}

var _ = Describe("Cloud image upload isolation", func() {
	var workflow signingWorkflow

	BeforeEach(func() {
		workflow = loadSigningWorkflow("upload-cloud-images.yaml")
	})

	// The AuroraBoot container runs privileged with the Docker socket. A job
	// that also holds a cloud login lets it reach the cloud credentials
	// (kairos-io/kairos#6316).
	It("builds disk images in jobs that hold no cloud login", func() {
		var problems []string
		builders := 0
		for name, j := range workflow.Jobs {
			if !buildsImage(j) {
				continue
			}
			builders++
			if workflow.holdsIDToken(j) {
				problems = append(problems, name+" holds id-token: write")
			}
			if logsIn(j) {
				problems = append(problems, name+" logs in to a cloud")
			}
		}
		sort.Strings(problems)
		Expect(builders).To(BeNumerically(">=", 1), "expected a job that builds a disk image")
		Expect(problems).To(BeEmpty(), "jobs that build an image hold cloud access:\n  %s",
			strings.Join(problems, "\n  "))
	})
})
