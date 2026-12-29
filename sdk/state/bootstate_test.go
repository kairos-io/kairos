package state

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/twpayne/go-vfs/v4/vfst"
)

var _ = DescribeTable("getNonUKIBootState",
	func(cmdline string, want Boot) { Expect(getNonUKIBootState(cmdline)).To(Equal(want)) },
	Entry("active", "root=LABEL=COS_ACTIVE ro", Active),
	Entry("passive", "root=LABEL=COS_PASSIVE ro", Passive),
	Entry("recovery", "root=LABEL=COS_RECOVERY ro", Recovery),
	Entry("recovery via recovery-mode", "root=/dev/sda2 recovery-mode ro", Recovery),
	// The statereset boot carries kairos.reset on a COS_RECOVERY command line;
	// kairos.reset must win => AutoReset, not Recovery.
	Entry("autoreset (statereset)", "root=LABEL=COS_RECOVERY vga=795 kairos.reset", AutoReset),
	Entry("livecd", "root=live:LABEL=COS_LIVE ro", LiveCD),
	Entry("livecd via netboot", "root=/dev/nfs netboot ip=dhcp", LiveCD),
	Entry("microvm", "root=/dev/vda ro rd.immucore.microvm ip=10.0.0.2::10.0.0.1:255.255.255.0::eth0:off", MicroVM),
	Entry("microvm wins over a live word", "root=/dev/vda ro netboot rd.immucore.microvm", MicroVM),
	Entry("a longer word that starts like the microvm word", "root=LABEL=COS_ACTIVE rd.immucore.microvmx", Active),
	Entry("microvm with a value", "root=/dev/vda ro rd.immucore.microvm=1", MicroVM),
	Entry("microvm turned off by its value", "root=LABEL=COS_ACTIVE rd.immucore.microvm=0", Active),
	Entry("microvm=false and =no are off too", "root=LABEL=COS_PASSIVE rd.immucore.microvm=false rd.immucore.microvm=no", Passive),
	Entry("the last microvm word wins", "root=/dev/vda rd.immucore.microvm=0 rd.immucore.microvm", MicroVM),
	// A cmdline with no known marker must NOT be reported as a false "active".
	Entry("no marker => Unknown", "root=/dev/vda1 ro quiet", Unknown),
)

var _ = DescribeTable("DetectInRAM",
	func(cmdline string, want bool) { Expect(DetectInRAM(cmdline)).To(Equal(want)) },
	Entry("absent", "root=LABEL=COS_ACTIVE ro quiet", false),
	Entry("bare toggle", "kairos.ram", true),
	Entry("bare toggle alongside livecd", "root=live:LABEL=COS_LIVE ro kairos.ram rd.live.ram=1", true),
	Entry("bare toggle alongside recovery", "root=LABEL=COS_RECOVERY kairos.ram", true),
	Entry("bare toggle with ignored value", "kairos.ram=yes", true),
	Entry("child kairos.ram.auto_create_partitions", "root=LABEL=COS_ACTIVE kairos.ram.auto_create_partitions", true),
	Entry("child kairos.ram.oem=64", "root=LABEL=COS_ACTIVE kairos.ram.oem=64", true),
	Entry("child kairos.ram.wipe", "root=LABEL=COS_ACTIVE kairos.ram.wipe", true),
	Entry("substring without namespace boundary must NOT match", "root=/dev/sda1 kairos.ramnottreally=1", false),
	Entry("empty cmdline", "", false),
)

var _ = Describe("DetectInRAMWithVFS", func() {
	withCmdline := func(cmdline string) *vfst.TestFS {
		fs, _, err := vfst.NewTestFS(map[string]interface{}{"/proc/cmdline": cmdline})
		Expect(err).ToNot(HaveOccurred())
		return fs
	}

	It("returns true when kairos.ram is present", func() {
		v, err := DetectInRAMWithVFS(withCmdline("root=live:LABEL=COS_LIVE ro kairos.ram"))
		Expect(err).ToNot(HaveOccurred())
		Expect(v).To(BeTrue())
	})

	It("returns false when kairos.ram is absent", func() {
		v, err := DetectInRAMWithVFS(withCmdline("root=LABEL=COS_ACTIVE ro"))
		Expect(err).ToNot(HaveOccurred())
		Expect(v).To(BeFalse())
	})

	It("returns an error when /proc/cmdline is unreadable", func() {
		fs, _, err := vfst.NewTestFS(map[string]interface{}{})
		Expect(err).ToNot(HaveOccurred())
		v, err := DetectInRAMWithVFS(fs)
		Expect(err).To(HaveOccurred())
		Expect(v).To(BeFalse())
	})
})

var _ = Describe("DetectBootWithVFS", func() {
	withCmdline := func(cmdline string) *vfst.TestFS {
		fs, _, err := vfst.NewTestFS(map[string]interface{}{"/proc/cmdline": cmdline})
		Expect(err).ToNot(HaveOccurred())
		return fs
	}

	It("recognises the statereset (autoreset) boot", func() {
		b, err := DetectBootWithVFS(withCmdline("root=LABEL=COS_RECOVERY kairos.reset"))
		Expect(err).ToNot(HaveOccurred())
		Expect(b).To(Equal(AutoReset))
	})

	It("recognises an active boot", func() {
		b, err := DetectBootWithVFS(withCmdline("root=LABEL=COS_ACTIVE ro"))
		Expect(err).ToNot(HaveOccurred())
		Expect(b).To(Equal(Active))
	})

	It("classifies an in-RAM boot as Active even from a live medium", func() {
		b, err := DetectBootWithVFS(withCmdline("root=live:LABEL=COS_LIVE ro kairos.ram rd.live.ram=1"))
		Expect(err).ToNot(HaveOccurred())
		Expect(b).To(Equal(Active))
	})

	It("recognises a microvm boot, whatever other mode words are there", func() {
		for _, cmdline := range []string{
			"root=/dev/vda ro rd.immucore.microvm",
			"root=/dev/vda ro rd.immucore.microvm kairos.ram",
			"root=/dev/vda ro netboot rd.immucore.microvm",
		} {
			b, err := DetectBootWithVFS(withCmdline(cmdline))
			Expect(err).ToNot(HaveOccurred())
			Expect(b).To(Equal(MicroVM), cmdline)
		}
	})

	It("returns an error (and Unknown) when /proc/cmdline is unreadable", func() {
		fs, _, err := vfst.NewTestFS(map[string]interface{}{})
		Expect(err).ToNot(HaveOccurred())
		b, err := DetectBootWithVFS(fs)
		Expect(err).To(HaveOccurred())
		Expect(b).To(Equal(Unknown))
	})
})

var _ = Describe("DetectWriteProtectedWithVFS", func() {
	It("reports write-protected media when immucore wrote the sentinel", func() {
		fs, _, err := vfst.NewTestFS(map[string]interface{}{WriteProtectedSentinel: "1"})
		Expect(err).ToNot(HaveOccurred())
		Expect(DetectWriteProtectedWithVFS(fs)).To(BeTrue())
	})

	It("reports writable media when there is no sentinel", func() {
		// Read from the sentinel rather than probed again: immucore resolved
		// this once and acted on it for the whole boot, and re-deriving it here
		// would let the two disagree.
		fs, _, err := vfst.NewTestFS(map[string]interface{}{})
		Expect(err).ToNot(HaveOccurred())
		Expect(DetectWriteProtectedWithVFS(fs)).To(BeFalse())
	})
})

var _ = DescribeTable("UKIEntryName",
	func(raw string, want string) { Expect(UKIEntryName([]byte(raw))).To(Equal(want)) },
	// efivarfs prefixes the value with 4 attribute bytes and the name is UTF-16.
	Entry("a role", "\x06\x00\x00\x00a\x00c\x00t\x00i\x00v\x00e\x00.\x00c\x00o\x00n\x00f\x00\x00\x00", "active"),
	Entry("plain text", "testentry.conf", "testentry"),
	Entry("with boot assessment counters", "active+2-1.conf", "active"),
	Entry("with only a tries left counter", "passive+3.conf", "passive"),
	Entry("a name that holds a plus sign", "my+entry.conf", "my+entry"),
	Entry("not a loader entry", "auto-windows", ""),
	Entry("empty", "", ""),
)

// detectBoot asks this before it looks for Trusted Boot, so these words decide
// the boot state there too.
var _ = DescribeTable("bootStateBeforeUKI",
	func(cmdline string, want Boot, decided bool) {
		b, ok := bootStateBeforeUKI(cmdline)
		Expect(ok).To(Equal(decided))
		Expect(b).To(Equal(want))
	},
	Entry("microvm", "root=/dev/vda ro rd.immucore.microvm", MicroVM, true),
	Entry("microvm wins over kairos.ram", "root=/dev/vda ro rd.immucore.microvm kairos.ram", MicroVM, true),
	Entry("microvm wins over a Trusted Boot word", "root=/dev/vda ro rd.immucore.uki rd.immucore.microvm", MicroVM, true),
	Entry("kairos.ram alone is Active", "root=live:LABEL=COS_LIVE ro kairos.ram", Active, true),
	Entry("a Trusted Boot command line is left to the next check", "rd.immucore.uki console=ttyS0", Unknown, false),
	Entry("an installed system is left to the labels", "root=LABEL=COS_ACTIVE ro", Unknown, false),
)
