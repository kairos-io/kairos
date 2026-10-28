package microvm

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestMicroVM(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "MicroVM Suite")
}
