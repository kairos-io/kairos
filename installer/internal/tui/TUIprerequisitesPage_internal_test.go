package tui

import (
	"fmt"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/kairos-io/kairos/v4/installer/prereqs"
)

// makePrereqMultiPage builds a loaded prerequisites page holding a single
// multiselect check with n options — the shape a check plugin returns when it
// finds many candidates (e.g. the diskwipe plugin listing every disk that
// carries leftover Kairos partitions).
func makePrereqMultiPage(n int) *prerequisitesPage {
	opts := make([]prereqs.Option, n)
	for i := range opts {
		opts[i] = prereqs.Option{
			ID:    fmt.Sprintf("/dev/sd%d", i),
			Label: fmt.Sprintf("/dev/sd%d (COS_STATE, COS_OEM)", i),
		}
	}
	p := newPrerequisitesPage()
	p.checks = []prereqs.Check{{
		ID:         "diskwipe",
		Title:      "Leftover Kairos data detected",
		Message:    fmt.Sprintf("%d disk(s) hold partitions from a previous installation", n),
		Severity:   prereqs.SeverityWarning,
		Prompt:     prereqs.PromptMultiSelect,
		PromptText: "Select disks to wipe (all data on them will be destroyed):",
		Options:    opts,
	}}
	p.buildFields()
	p.loaded = true
	return p
}

// prereqFocusVisible reports whether the focused field's line falls inside the
// resolved scroll window.
func prereqFocusVisible(p *prerequisitesPage) bool {
	_, focus, offset, vc := p.window()
	return focus >= offset && focus < offset+vc
}

var _ = Describe("the prerequisites page scrolling", func() {
	BeforeEach(func() {
		// Small terminal so a long option list overflows the content area.
		mainModel = Model{width: 80, height: 24}
	})

	// Walks the cursor across every option of a multiselect check that
	// overflows the viewport and asserts the focused line never leaves the
	// scroll window. This is the prerequisites analogue of the disk-list scroll
	// fix (kairos-agent#1237).
	It("keeps the cursor visible while walking a list that overflows the viewport", func() {
		p := makePrereqMultiPage(40)

		region, _, _, vc := p.window()
		Expect(len(region)).To(BeNumerically(">", vc), "the region should overflow the visible window")
		Expect(p.fields).To(HaveLen(40))

		// Walk all the way down. The focused line must remain visible at every step.
		for i := 0; i < len(p.fields)-1; i++ {
			p.moveCursor(1)
			_, focus, offset, vc := p.window()
			Expect(prereqFocusVisible(p)).To(BeTrue(),
				"focus line %d not visible after %d downs: offset=%d vc=%d", focus, i+1, offset, vc)
		}
		Expect(p.cursor).To(Equal(len(p.fields) - 1))

		// Walk back up. Same invariant.
		for i := 0; i < len(p.fields)-1; i++ {
			p.moveCursor(-1)
			_, focus, offset, vc := p.window()
			Expect(prereqFocusVisible(p)).To(BeTrue(),
				"focus line %d not visible going up: offset=%d vc=%d", focus, offset, vc)
		}
		Expect(p.cursor).To(Equal(0))
	})

	// Guards the common single-multiselect case (the diskwipe plugin): when the
	// page is first shown, the scroll window starts at the top so the check
	// title and prompt are visible, even when the option list overflows.
	It("shows the check title on first entry", func() {
		p := makePrereqMultiPage(40)

		out := p.View()
		Expect(p.offset).To(Equal(0))
		Expect(out).To(ContainSubstring("Leftover Kairos data detected"))
		Expect(out).ToNot(ContainSubstring("more above"))
	})

	It("shows no scroll indicators and never scrolls when the list fits", func() {
		p := makePrereqMultiPage(2)

		out := p.View()
		Expect(out).ToNot(ContainSubstring("more above"))
		Expect(out).ToNot(ContainSubstring("more below"))
		Expect(p.offset).To(Equal(0))
	})

	// The scroll indicators have to appear at the right times and the rendered
	// content must never exceed Model.View's slice budget (height-10), which is
	// what caused the cursor to disappear before.
	It("shows the scroll indicators at the right times and stays within the view budget", func() {
		p := makePrereqMultiPage(40)

		// At the top: only the "below" indicator.
		top := p.View()
		Expect(top).ToNot(ContainSubstring("more above"))
		Expect(top).To(ContainSubstring("more below"))

		// Move into the middle: both indicators present.
		for i := 0; i < 20; i++ {
			p.moveCursor(1)
		}
		mid := p.View()
		Expect(mid).To(ContainSubstring("more above"))
		Expect(mid).To(ContainSubstring("more below"))

		// strings.Count counts trailing-newline-terminated rows.
		_, h := effectiveSize(mainModel.width, mainModel.height)
		budget := h - 10
		Expect(strings.Count(mid, "\n")).To(BeNumerically("<=", budget),
			"rendered content exceeds budget %d:\n%s", budget, mid)
	})

	// Validates the line-offset math against the real box render: for every
	// option, the computed line must be the rendered line actually holding that
	// option's label.
	It("maps each field's line offset to the rendered option", func() {
		p := makePrereqMultiPage(6)

		c := p.checks[0]
		contentW := p.boxWidth()
		lines := strings.Split(p.renderBox(c, p.checkInner(0, c), contentW), "\n")

		for oi := 0; oi < len(c.Options); oi++ {
			p.cursor = oi                             // fields map 1:1 to options for a single multiselect
			idx := 1 + p.fieldLineOffset(c, contentW) // +1 for the top border line
			Expect(idx).To(BeNumerically(">=", 0), "option %d", oi)
			Expect(idx).To(BeNumerically("<", len(lines)), "option %d: computed line out of range", oi)
			Expect(lines[idx]).To(ContainSubstring(c.Options[oi].Label),
				"option %d: computed line %d does not hold its label\nbox:\n%s", oi, idx, strings.Join(lines, "\n"))
		}
	})

	// An apply error has to be scrolled into view even when the option list
	// above it overflows the viewport.
	It("scrolls an apply error into view", func() {
		p := makePrereqMultiPage(40)
		p.failure = failRequired
		p.applyErr = "Required action(s) failed. Fix the issue and retry."

		Expect(p.View()).To(ContainSubstring("Required action(s) failed"))
	})
})
