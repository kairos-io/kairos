package state

import (
	"bytes"
	"errors"
	"fmt"
	"os"

	"github.com/foxboron/go-uefi/efi/attributes"
	"github.com/foxboron/go-uefi/efi/util"
	"github.com/foxboron/go-uefi/efivar"
	"github.com/foxboron/go-uefi/efivarfs/testfs"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// rawVar marshals bytes as they are, to seed a variable in the test store.
type rawVar []byte

func (r rawVar) Marshal(b *bytes.Buffer) { b.Write(r) }
func (r rawVar) Bytes() []byte           { return r }

// loaderEntriesValue builds a LoaderEntries value the way systemd-boot does:
// every identifier as a NUL-terminated UTF-16 string, one after the other.
func loaderEntriesValue(entries ...string) rawVar {
	var b bytes.Buffer
	for _, e := range entries {
		b.Write(util.MarshalUtf16Var(e))
	}
	return b.Bytes()
}

var _ = Describe("UKI standard installer fallback", func() {
	Describe("loaderEntries", func() {
		It("reads every identifier systemd-boot lists", func() {
			var entries loaderEntries
			Expect(entries.Unmarshal(bytes.NewBuffer(loaderEntriesValue("norole.conf", "kairos-standard.conf", "auto-reboot-to-firmware-setup")))).To(Succeed())
			Expect([]string(entries)).To(Equal([]string{"norole.conf", "kairos-standard.conf", "auto-reboot-to-firmware-setup"}))
		})
	})

	Describe("scheduleUKIFallback", func() {
		var vars *testfs.TestFS

		BeforeEach(func() {
			vars = testfs.NewTestFS()
			vars.Open()
		})

		It("sets LoaderEntryOneShot to an entry the boot loader lists", func() {
			Expect(vars.WriteVar(efivar.LoaderEntries, loaderEntriesValue("norole.conf", "kairos-standard.conf"))).To(Succeed())

			Expect(scheduleUKIFallback(vars, "kairos-standard.conf")).To(Succeed())

			var oneShot efivar.Efistring
			attrs, err := vars.GetVarWithAttributes(loaderEntryOneShot, &oneShot)
			Expect(err).ToNot(HaveOccurred())
			Expect(string(oneShot)).To(Equal("kairos-standard.conf"))
			Expect(attrs&attributes.EFI_VARIABLE_NON_VOLATILE).ToNot(BeZero(), "a volatile LoaderEntryOneShot does not survive the reboot, and firmware refuses to create one at runtime")
		})

		It("refuses an entry the boot loader does not list, so the next boot cannot loop", func() {
			Expect(vars.WriteVar(efivar.LoaderEntries, loaderEntriesValue("norole.conf"))).To(Succeed())

			err := scheduleUKIFallback(vars, "kairos-standard.conf")
			Expect(errors.Is(err, errFallbackEntryNotInMenu)).To(BeTrue(), fmt.Sprint(err))

			var oneShot efivar.Efistring
			Expect(vars.GetVar(loaderEntryOneShot, &oneShot)).ToNot(Succeed(), "LoaderEntryOneShot was written")
		})

		It("fails when the boot loader published no entry list", func() {
			Expect(scheduleUKIFallback(vars, "kairos-standard.conf")).To(MatchError(ContainSubstring("reading LoaderEntries")))
		})
	})

	Describe("leaveInitrdPCRFailure", func() {
		It("keeps the plain reason for a TPM error other than a missing device", func() {
			Expect(leaveInitrdPCRFailure(errors.New("TPM_RC_LOCALITY"))).To(Equal("failed to extend PCR (leave-initrd): TPM_RC_LOCALITY"))
		})

		It("keeps the plain reason for a missing TPM when no fallback entry is set", func() {
			err := &os.PathError{Op: "stat", Path: "/dev/tpm0", Err: os.ErrNotExist}
			Expect(leaveInitrdPCRFailure(err)).To(Equal("failed to extend PCR (leave-initrd): stat /dev/tpm0: file does not exist"))
		})
	})
})
