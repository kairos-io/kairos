package bus_test

import (
	"os"
	"testing"

	"github.com/kairos-io/kairos/v4/agent/internal/bus"
	"github.com/mudler/go-pluggable"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// publishChildEnv names a provider directory the test binary, when started
// again by a spec, publishes agent.bootstrap to with a plain Publish before
// returning, so the spec can see whether that publish ends the process.
const publishChildEnv = "BUS_TEST_PUBLISH_CHILD"

func TestBus(t *testing.T) {
	if dir := os.Getenv(publishChildEnv); dir != "" {
		b := bus.NewBus()
		b.Initialize(dir)
		_, _ = b.Publish(pluggable.EventType("agent.bootstrap"), map[string]string{})
		return
	}
	RegisterFailHandler(Fail)
	RunSpecs(t, "Bus Suite")
}
