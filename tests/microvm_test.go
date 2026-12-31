package mos_test

import (
	"context"
	"fmt"
	"io"
	iofs "io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	diskfs "github.com/diskfs/go-diskfs"
	"github.com/diskfs/go-diskfs/backend/file"
	"github.com/diskfs/go-diskfs/filesystem/squashfs"
	"github.com/kairos-io/kairos/v4/sdk/microvm"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/spectrocloud/peg/matcher"
	"github.com/spectrocloud/peg/pkg/machine"
	"github.com/spectrocloud/peg/pkg/machine/types"
)

const microVMUserData = `#cloud-config
users:
- name: kairos
  passwd: kairos
  groups:
  - admin
`

// Boot test for the microvm boot mode: the kernel is loaded by the virtual
// machine monitor, the system image is a read-only drive, and immucore is the
// init of an initramfs that holds nothing but itself and the kernel modules
// it needs.
//
// The three files come out of the ISO under test, so that the kernel, its
// modules and immucore are the ones this build made: the kernel and the
// squashfs are copied out as they are, and the initramfs is built from the
// squashfs by sdk/microvm. There is no firmware, no bootloader and no disk to
// install to in the machine. The squashfs is /dev/vda and a NoCloud seed is
// /dev/vdb.
var _ = Describe("kairos microvm boot mode", Label("microvm"), func() {
	var vm VM

	BeforeEach(func() {
		stateDir, err := os.MkdirTemp("", "")
		Expect(err).ToNot(HaveOccurred())

		kernel, initramfs, image := microVMBootFiles(os.Getenv("ISO"), stateDir)

		seed := microVMSeed(stateDir, microVMUserData)

		opts := append(vmOptsNoDrives(stateDir, false), func(m *types.MachineConfig) error {
			// No installer medium and no CD-ROM seed: the only drives are
			// the image and the seed, as virtio block devices, in this order.
			m.ISO = ""
			m.DataSource = ""
			m.Drives = []string{image, seed}
			// The serial port goes to serial.log and nothing answers on it,
			// so without the systemd.tty arguments systemd waits about 1 s
			// for replies to its terminal queries. This is the command line
			// that immucore/README.md recommends for the mode.
			m.Args = append(m.Args, "-kernel", kernel, "-initrd", initramfs,
				"-append", "console=ttyS0 systemd.tty.term.console=vt220 systemd.tty.rows.console=24 systemd.tty.columns.console=80 root=/dev/vda ro rd.immucore.microvm")
			return nil
		})
		m, err := machine.New(opts...)
		Expect(err).ToNot(HaveOccurred())
		vm = NewVM(m, stateDir)
		_, err = vm.Start(context.Background())
		Expect(err).ToNot(HaveOccurred())
		vm.EventuallyConnects(1200)
	})

	AfterEach(func() {
		if CurrentSpecReport().Failed() {
			serial, _ := os.ReadFile(filepath.Join(vm.StateDir, "serial.log"))
			_ = os.MkdirAll("logs", os.ModePerm|os.ModeDir)
			_ = os.WriteFile(filepath.Join("logs", "serial.log"), serial, os.ModePerm)
			fmt.Println(string(serial))
			gatherLogs(vm)
		}
		Expect(vm.Destroy(nil)).To(Succeed())
	})

	It("boots the image read-only with its writes in RAM", func() {
		By("checking the boot state and its sentinel", func() {
			out, err := vm.Sudo("ls /run/cos")
			Expect(err).ToNot(HaveOccurred(), out)
			Expect(out).To(ContainSubstring("microvm_mode"), out)
			// It is not a live boot and not an installed system: none of
			// their sentinels may be there, or the stages gated on them run.
			for _, other := range []string{"live_mode", "active_mode", "passive_mode", "recovery_mode", "uki_"} {
				Expect(out).ToNot(ContainSubstring(other), out)
			}

			out, err = vm.Sudo("kairos-agent state get boot")
			Expect(err).ToNot(HaveOccurred(), out)
			Expect(out).To(ContainSubstring("microvm_boot"), out)
		})

		By("checking the root is an overlay on RAM over the read-only image", func() {
			out, err := vm.Sudo("findmnt -no FSTYPE,OPTIONS /")
			Expect(err).ToNot(HaveOccurred(), out)
			Expect(out).To(ContainSubstring("overlay"), out)
			Expect(out).To(ContainSubstring("lowerdir=/run/rootfsbase"), out)
			Expect(out).To(ContainSubstring("upperdir=/run/microvm/upper"), out)

			out, err = vm.Sudo("findmnt -no SOURCE,FSTYPE,OPTIONS /run/rootfsbase")
			Expect(err).ToNot(HaveOccurred(), out)
			Expect(out).To(ContainSubstring("/dev/vda"), out)
			Expect(out).To(ContainSubstring("squashfs"), out)
			Expect(out).To(MatchRegexp(`\bro\b`), out)

			out, err = vm.Sudo("findmnt -no FSTYPE /run/microvm")
			Expect(err).ToNot(HaveOccurred(), out)
			Expect(out).To(ContainSubstring("tmpfs"), out)
		})

		By("checking the boot got to the end without a failed unit", func() {
			Eventually(func() string {
				out, _ := vm.Sudo("systemctl is-system-running")
				return out
			}, 5*time.Minute, 2*time.Second).Should(ContainSubstring("running"), func() string {
				out, _ := vm.Sudo("systemctl --failed --no-pager")
				return out
			})
		})

		By("checking the seed drive was read", func() {
			out, err := vm.Sudo("ls /oem/95_userdata")
			Expect(err).ToNot(HaveOccurred(), out)
			Expect(out).To(ContainSubstring("userdata"), out)
		})

		By("checking there is no installed system to upgrade", func() {
			out, err := vm.Sudo("kairos-agent upgrade --source oci:registry.invalid/none:1")
			Expect(err).To(HaveOccurred(), out)
			Expect(out).To(ContainSubstring("cannot upgrade a microvm guest"), out)
		})

		By("checking immucore refuses to assemble the root a second time", func() {
			before, err := vm.Sudo("wc -l < /proc/mounts")
			Expect(err).ToNot(HaveOccurred(), before)
			out, err := vm.Sudo("immucore")
			Expect(err).To(HaveOccurred(), out)
			Expect(out).To(ContainSubstring("not the init of the initramfs"), out)
			after, err := vm.Sudo("wc -l < /proc/mounts")
			Expect(err).ToNot(HaveOccurred(), after)
			Expect(after).To(Equal(before))
		})

		By("checking a write to the root is gone after a reboot", func() {
			out, err := vm.Sudo("sh -c 'echo kept > /etc/microvm-marker && sync && cat /etc/microvm-marker'")
			Expect(err).ToNot(HaveOccurred(), out)
			Expect(out).To(ContainSubstring("kept"), out)

			vm.Reboot(1200)

			out, err = vm.Sudo("ls /run/cos")
			Expect(err).ToNot(HaveOccurred(), out)
			Expect(out).To(ContainSubstring("microvm_mode"), out)
			out, _ = vm.Sudo("ls /etc/microvm-marker")
			Expect(out).To(ContainSubstring("No such file"), out)
		})
	})
})

// microVMBootFiles takes the three files of a microvm boot out of iso into
// dir: the kernel and the system image as they are, and the initramfs that
// sdk/microvm builds from the image.
func microVMBootFiles(iso, dir string) (kernel, initramfs, image string) {
	d, err := diskfs.Open(iso, diskfs.WithOpenMode(diskfs.ReadOnly))
	Expect(err).ToNot(HaveOccurred())
	defer d.Close()
	isoFS, err := d.GetFilesystem(0)
	Expect(err).ToNot(HaveOccurred())

	copyOut := func(from, to string) {
		in, err := isoFS.OpenFile(from, os.O_RDONLY)
		Expect(err).ToNot(HaveOccurred(), from)
		out, err := os.Create(to)
		Expect(err).ToNot(HaveOccurred(), to)
		_, err = io.Copy(out, in)
		Expect(err).ToNot(HaveOccurred(), from)
		Expect(out.Close()).To(Succeed())
	}
	kernel = filepath.Join(dir, "kernel")
	image = filepath.Join(dir, "rootfs.squashfs")
	copyOut("/boot/kernel", kernel)
	copyOut("/rootfs.squashfs", image)

	img, err := os.Open(image)
	Expect(err).ToNot(HaveOccurred())
	defer img.Close()
	info, err := img.Stat()
	Expect(err).ToNot(HaveOccurred())
	sq, err := squashfs.Read(file.New(img, true), info.Size(), 0, 0)
	Expect(err).ToNot(HaveOccurred())

	initramfs = filepath.Join(dir, "initramfs")
	out, err := os.Create(initramfs)
	Expect(err).ToNot(HaveOccurred())
	res, err := microvm.WriteInitramfs(out, squashRoot{sq}, microvm.Options{})
	Expect(err).ToNot(HaveOccurred())
	Expect(out.Close()).To(Succeed())
	GinkgoLogr.Info("Built the microvm initramfs", "kernel", res.KernelRelease, "init", res.InitPath, "modules", res.Modules)
	return kernel, initramfs, image
}

// microVMSeed writes a NoCloud seed (volume label cidata) holding userData and
// returns its path.
//
// It is made with the ISO tool of the host and not with CreateDatasource. The
// seed of a microvm guest is a virtio block drive, not a CD-ROM, and the
// datasource stage does not recognise an image written by go-diskfs there
// (it does as a CD-ROM, which is how the other specs attach it), while it
// recognises one written by mkisofs. The runner installs mkisofs for the
// suite already.
func microVMSeed(dir, userData string) string {
	src := filepath.Join(dir, "seed")
	Expect(os.MkdirAll(src, 0o755)).To(Succeed())
	Expect(os.WriteFile(filepath.Join(src, "user-data"), []byte(userData), 0o600)).To(Succeed())
	Expect(os.WriteFile(filepath.Join(src, "meta-data"), nil, 0o600)).To(Succeed())
	seed := filepath.Join(dir, "seed.iso")
	args := []string{"-quiet", "-o", seed, "-V", "cidata", "-J", "-R",
		filepath.Join(src, "user-data"), filepath.Join(src, "meta-data")}
	for _, tool := range [][]string{{"mkisofs"}, {"genisoimage"}, {"xorriso", "-as", "mkisofs"}} {
		bin, err := exec.LookPath(tool[0])
		if err != nil {
			continue
		}
		out, err := exec.Command(bin, append(tool[1:], args...)...).CombinedOutput()
		Expect(err).ToNot(HaveOccurred(), string(out))
		return seed
	}
	Fail("no ISO tool on the host to write the seed with: install mkisofs, genisoimage or xorriso")
	return ""
}

// squashRoot lets sdk/microvm follow the symbolic links of a squashfs image:
// immucore is one, to the multi-call kairos binary.
type squashRoot struct{ *squashfs.FileSystem }

// Lstat is Stat: the squashfs reader does not follow links.
func (r squashRoot) Lstat(name string) (iofs.FileInfo, error) { return r.Stat(name) }

func (r squashRoot) ReadLink(name string) (string, error) {
	info, err := r.Stat(name)
	if err != nil {
		return "", err
	}
	link, ok := info.(interface{ Readlink() (string, error) })
	if !ok {
		return "", &iofs.PathError{Op: "readlink", Path: name, Err: iofs.ErrInvalid}
	}
	return link.Readlink()
}
