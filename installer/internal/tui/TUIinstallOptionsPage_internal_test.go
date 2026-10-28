package tui

import (
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	sdkLogger "github.com/kairos-io/kairos/v4/sdk/types/logger"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/kairos-io/kairos/v4/installer/internal/wizard"
)

// kairos-io/kairos#4412: choosing "Customize Further" with the default
// after-install action selected left the finish action unset, because only the
// "Start Install" branch set it.
var _ = Describe("the finish action (kairos-io/kairos#4412)", func() {
	BeforeEach(func() {
		logger := sdkLogger.NewKairosLogger("installer-test", "info", true)
		mainModel = InitialModel(&logger, "")
	})

	// The wizard spells "do nothing" as the empty string, so this checks that
	// the default choice went through Apply rather than being skipped.
	It("keeps the default when Customize Further is chosen", func() {
		mainModel.answers.FinishAction = "stale"
		p := newInstallOptionsPage()
		p.cursor = 1 // "Customize Further"
		if _, cmd := p.Update(tea.KeyMsg{Type: tea.KeyEnter}); cmd != nil {
			cmd()
		}
		Expect(mainModel.answers.FinishAction).To(BeEmpty(), "the finish action should default to nothing")
		Expect(normalizedFinishAction()).To(Equal("nothing"))
	})

	// A reboot or poweroff choice made before "Customize Further" has to
	// survive the detour through the customization pages.
	It("preserves a selected action through Customize Further", func() {
		p := newInstallOptionsPage()
		p.afterInstallIdx = 1 // "reboot"
		p.cursor = 1          // "Customize Further"
		if _, cmd := p.Update(tea.KeyMsg{Type: tea.KeyEnter}); cmd != nil {
			cmd()
		}
		Expect(mainModel.answers.FinishAction).To(Equal("reboot"))
	})

	// The completed install page must never render the blank "System will
	// shortly" message that resulted from an empty finish action reaching the
	// page, and a key press still has to exit in that case.
	DescribeTable("the completed install help never reads blank",
		func(finishAction string) {
			mainModel.answers.FinishAction = finishAction
			mainModel.currentPageID = "install_process"

			ip := findInstallProcessPage()
			ip.progress = len(ip.steps) - 1

			help := ip.Help()
			Expect(help).ToNot(ContainSubstring("System will  "))
			Expect(strings.TrimSpace(help)).ToNot(Equal("System will"))
			Expect(help).To(Equal("Press any key to exit"), "the safe-fallback exit prompt")

			_, cmd := mainModel.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'x'}})
			Expect(cmd).ToNot(BeNil(), "a key press should quit")
			Expect(cmd()).To(BeAssignableToTypeOf(tea.QuitMsg{}))
		},
		Entry("nothing", "nothing"),
		Entry("empty", ""),
		Entry("unknown", "bogus"),
	)

	// Once the install completes with a real reboot or poweroff action
	// selected, key presses must not exit the TUI early: the agent process
	// handles the reboot or poweroff itself.
	It("blocks keys on a completed install while a reboot is pending", func() {
		mainModel.answers.FinishAction = "reboot"
		mainModel.currentPageID = "install_process"

		ip := findInstallProcessPage()
		ip.progress = len(ip.steps) - 1

		Expect(ip.Help()).To(Equal("System will reboot shortly"))

		_, cmd := mainModel.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'x'}})
		Expect(cmd).To(BeNil(), "keys should be blocked while reboot is pending")
	})
})

func findInstallProcessPage() *installProcessPage {
	for _, p := range mainModel.pages {
		if ip, ok := p.(*installProcessPage); ok {
			return ip
		}
	}
	Fail("install_process page not found in mainModel.pages")
	return nil
}

var _ = Describe("the install options page", func() {
	BeforeEach(func() {
		l := sdkLogger.NewKairosLogger("test", "error", false)
		mainModel = InitialModel(&l, "")
	})

	It("offers the finish step's choices by label and applies their value", func() {
		p := newInstallOptionsPage()
		view := p.View()
		Expect(view).To(ContainSubstring("Nothing"))
		Expect(view).To(ContainSubstring("Reboot"))
		Expect(view).To(ContainSubstring("Power off"))
		p.Update(tea.KeyMsg{Type: tea.KeyRight})
		p.Update(tea.KeyMsg{Type: tea.KeyRight})
		_, cmd := p.Update(tea.KeyMsg{Type: tea.KeyEnter})
		Expect(cmd()).To(Equal(GoToPageMsg{PageID: "summary"}))
		Expect(mainModel.answers.FinishAction).To(Equal(wizard.FinishPoweroff))
	})

	It("shows the current finish action when the page is opened again", func() {
		mainModel.answers.FinishAction = wizard.FinishReboot
		p := newInstallOptionsPage()
		p.Init()
		_, cmd := p.Update(tea.KeyMsg{Type: tea.KeyEnter})
		Expect(cmd).ToNot(BeNil())
		Expect(mainModel.answers.FinishAction).To(Equal(wizard.FinishReboot))
	})

	It("hides Customize Further and the optional steps behind the branding switch", func() {
		env := newFakeWizardEnv()
		env.noAdvanced = true
		useFakeWizardEnv(env)
		l := sdkLogger.NewKairosLogger("test", "error", false)
		mainModel = InitialModel(&l, "")
		p := newInstallOptionsPage()
		Expect(p.View()).ToNot(ContainSubstring("Customize Further"))
		for _, pg := range mainModel.pages {
			Expect(pg.ID()).ToNot(Equal(wizard.StepUser))
		}
		Expect(newSummaryPage().View()).ToNot(ContainSubstring("Username"))
	})

	It("is where the disk step leads, after the prerequisites and the install mode page", func() {
		ids := []string{}
		for _, pg := range mainModel.pages {
			ids = append(ids, pg.ID())
		}
		Expect(ids).To(Equal([]string{welcomePageID, "prerequisites", installModePageID, wizard.StepDisk, "install_options", "customization",
			wizard.StepUser, wizard.StepSSHKeys, wizard.StepHostname, wizard.StepLocale, wizard.StepExtensions,
			"summary", editPageID, "install_process", DebugBundlePageID}))
	})
})
