package ciguard_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Signing isolation permission inheritance", func() {
	problemsFor := func(workflow string) []string {
		w, err := parseSigningWorkflow([]byte(workflow))
		Expect(err).ToNot(HaveOccurred())
		return buildStepProblems(w)
	}

	It("counts a job without a permissions block as holding the workflow-level token", func() {
		Expect(problemsFor(`
permissions:
  id-token: write
jobs:
  build:
    steps:
      - name: Build
        run: docker build .
`)).To(ConsistOf(ContainSubstring("build: step Build runs docker build")))
	})

	It("lets a job override the workflow-level token with an empty block", func() {
		Expect(problemsFor(`
permissions:
  id-token: write
jobs:
  build:
    permissions: {}
    steps:
      - name: Build
        run: docker build .
`)).To(BeEmpty())
	})

	It("lets a job override the workflow-level token with a lower level", func() {
		Expect(problemsFor(`
permissions:
  id-token: write
jobs:
  build:
    permissions:
      id-token: none
      contents: read
    steps:
      - name: Build
        run: docker build .
`)).To(BeEmpty())
	})

	It("counts a job that asks for the token itself", func() {
		Expect(problemsFor(`
permissions: {}
jobs:
  build:
    permissions:
      id-token: write
    steps:
      - name: Build
        uses: docker/build-push-action@abc123
`)).To(ConsistOf(ContainSubstring("build: step Build uses docker/build-push-action@abc123")))
	})

	It("accepts a signing job that runs no build step", func() {
		Expect(problemsFor(`
permissions: {}
jobs:
  sign:
    permissions:
      id-token: write
    steps:
      - name: Sign
        run: cosign sign "$IMAGE"
`)).To(BeEmpty())
	})
})
