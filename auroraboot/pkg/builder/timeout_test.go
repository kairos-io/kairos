package builder_test

import (
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/kairos-io/kairos/auroraboot/pkg/builder"
)

var _ = Describe("ValidateTimeout", func() {
	DescribeTable("accepts",
		func(d time.Duration) {
			Expect(builder.ValidateTimeout("timeout", d)).To(Succeed())
		},
		Entry("zero", time.Duration(0)),
		Entry("one second", time.Second),
		Entry("two hours", 2*time.Hour),
		Entry("the maximum", builder.MaxTimeout),
	)

	DescribeTable("rejects",
		func(d time.Duration, reason string) {
			Expect(builder.ValidateTimeout("timeout", d)).To(MatchError(ContainSubstring(reason)))
		},
		Entry("negative", -time.Minute, "between 1s"),
		Entry("under one second", 500*time.Millisecond, "between 1s"),
		Entry("over the maximum", builder.MaxTimeout+time.Second, "between 1s"),
		Entry("not whole seconds", 1500*time.Millisecond, "whole number of seconds"),
	)
})
