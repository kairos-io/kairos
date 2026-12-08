package disks

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestDisks(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Disks Suite")
}
