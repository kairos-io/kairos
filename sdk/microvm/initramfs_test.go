package microvm

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"io/fs"
	"strconv"
	"testing/fstest"

	"github.com/klauspost/compress/zstd"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/ulikunitz/xz"
)

// cpioEntry is one member of a newc archive, as the kernel would unpack it.
type cpioEntry struct {
	name         string
	mode         uint32
	major, minor uint32
	body         []byte
}

// readCpio parses a newc archive. It is written from the format, not from
// cpioWriter, so that it checks the writer and does not mirror it.
func readCpio(b []byte) []cpioEntry {
	var out []cpioEntry
	field := func(h []byte, i int) uint32 {
		v, err := strconv.ParseUint(string(h[6+8*i:14+8*i]), 16, 32)
		Expect(err).ToNot(HaveOccurred())
		return uint32(v)
	}
	align := func(n int) int { return (n + 3) &^ 3 }
	for off := 0; ; {
		Expect(len(b)).To(BeNumerically(">=", off+110), "archive ends without a trailer")
		h := b[off : off+110]
		Expect(string(h[:6])).To(Equal("070701"))
		size, nameSize := int(field(h, 6)), int(field(h, 11))
		name := string(b[off+110 : off+110+nameSize-1])
		Expect(b[off+110+nameSize-1]).To(BeZero(), "the name is not NUL-terminated")
		bodyOff := align(off + 110 + nameSize)
		if name == "TRAILER!!!" {
			return out
		}
		out = append(out, cpioEntry{
			name: name, mode: field(h, 1), major: field(h, 9), minor: field(h, 10),
			body: b[bodyOff : bodyOff+size],
		})
		off = align(bodyOff + size)
	}
}

func zstdOf(s string) []byte {
	var buf bytes.Buffer
	w, err := zstd.NewWriter(&buf)
	Expect(err).ToNot(HaveOccurred())
	_, err = w.Write([]byte(s))
	Expect(err).ToNot(HaveOccurred())
	Expect(w.Close()).To(Succeed())
	return buf.Bytes()
}

func xzOf(s string) []byte {
	var buf bytes.Buffer
	w, err := xz.NewWriter(&buf)
	Expect(err).ToNot(HaveOccurred())
	_, err = w.Write([]byte(s))
	Expect(err).ToNot(HaveOccurred())
	Expect(w.Close()).To(Succeed())
	return buf.Bytes()
}

func gzipOf(s string) []byte {
	var buf bytes.Buffer
	w := gzip.NewWriter(&buf)
	_, err := w.Write([]byte(s))
	Expect(err).ToNot(HaveOccurred())
	Expect(w.Close()).To(Succeed())
	return buf.Bytes()
}

// hadronLike is the shape of a Kairos Hadron image: immucore is a link to the
// multi-call binary, virtio_blk and virtio_pci are built in, squashfs and
// overlay are zstd-compressed modules.
func hadronLike() fstest.MapFS {
	const rel = "usr/lib/modules/7.3.0-hadron/"
	return fstest.MapFS{
		"usr/bin/kairos":   {Data: []byte("the kairos binary"), Mode: 0o755},
		"usr/bin/immucore": {Data: []byte("/usr/bin/kairos"), Mode: fs.ModeSymlink | 0o777},
		rel + "modules.dep": {Data: []byte(
			"kernel/fs/squashfs/squashfs.ko.zst:\n" +
				"kernel/fs/overlayfs/overlay.ko.zst:\n" +
				"kernel/drivers/virtio/virtio_mmio.ko.zst:\n" +
				"kernel/drivers/net/virtio_net.ko.zst: kernel/drivers/net/net_failover.ko.zst kernel/net/core/failover.ko.zst\n")},
		rel + "modules.builtin": {Data: []byte(
			"kernel/drivers/block/virtio_blk.ko\nkernel/drivers/virtio/virtio_pci.ko\nkernel/fs/ext4/ext4.ko\n")},
		rel + "kernel/fs/squashfs/squashfs.ko.zst":       {Data: zstdOf("squashfs module")},
		rel + "kernel/fs/overlayfs/overlay.ko.zst":       {Data: zstdOf("overlay module")},
		rel + "kernel/drivers/virtio/virtio_mmio.ko.zst": {Data: zstdOf("virtio_mmio module")},
	}
}

func build(root fs.FS, opts Options) ([]cpioEntry, *Result, error) {
	var buf bytes.Buffer
	res, err := WriteInitramfs(&buf, root, opts)
	if err != nil {
		return nil, nil, err
	}
	Expect(buf.Len()%512).To(BeZero(), "the archive is not padded to a block")
	return readCpio(buf.Bytes()), res, nil
}

func entryNamed(entries []cpioEntry, name string) cpioEntry {
	for _, e := range entries {
		if e.name == name {
			return e
		}
	}
	Fail(fmt.Sprintf("no %s in the archive", name))
	return cpioEntry{}
}

var _ = Describe("WriteInitramfs", func() {
	It("packs the immucore of the image as /init, following the link inside the image", func() {
		entries, res, err := build(hadronLike(), Options{})
		Expect(err).ToNot(HaveOccurred())
		init := entryNamed(entries, "init")
		Expect(string(init.body)).To(Equal("the kairos binary"))
		Expect(init.mode).To(Equal(uint32(cpioRegular | 0o755)))
		Expect(res.InitPath).To(Equal("usr/bin/kairos"))
	})

	// The kernel gives init no open files when there is no console, and the Go
	// runtime then needs /dev/null before main runs.
	It("packs the two device nodes the first process needs", func() {
		entries, _, err := build(hadronLike(), Options{})
		Expect(err).ToNot(HaveOccurred())
		null := entryNamed(entries, "dev/null")
		Expect(null.mode & cpioChar).To(Equal(uint32(cpioChar)))
		Expect([]uint32{null.major, null.minor}).To(Equal([]uint32{1, 3}))
		console := entryNamed(entries, "dev/console")
		Expect([]uint32{console.major, console.minor}).To(Equal([]uint32{5, 1}))
		Expect(entries[0].name).To(Equal("dev"), "a directory has to come before what is in it")
	})

	It("packs the modules the kernel does not have built in, uncompressed and in load order", func() {
		entries, res, err := build(hadronLike(), Options{})
		Expect(err).ToNot(HaveOccurred())
		Expect(res.KernelRelease).To(Equal("7.3.0-hadron"))
		// virtio_blk and virtio_pci are built in. The optional bus comes
		// first: a block device needs its bus.
		Expect(res.Modules).To(Equal([]string{"virtio_mmio", "squashfs", "overlay"}))
		dir := ModulesDir[1:]
		Expect(string(entryNamed(entries, dir+"/00-virtio_mmio.ko").body)).To(Equal("virtio_mmio module"))
		Expect(string(entryNamed(entries, dir+"/01-squashfs.ko").body)).To(Equal("squashfs module"))
		Expect(string(entryNamed(entries, dir+"/02-overlay.ko").body)).To(Equal("overlay module"))
		Expect(entryNamed(entries, dir).mode & cpioDir).To(Equal(uint32(cpioDir)))
	})

	It("loads what a module depends on before it", func() {
		root := hadronLike()
		const rel = "usr/lib/modules/7.3.0-hadron/"
		root[rel+"modules.dep"] = &fstest.MapFile{Data: []byte(
			"kernel/fs/squashfs/squashfs.ko.xz: kernel/lib/lz4hc-decompress.ko.gz\n" +
				"kernel/lib/lz4hc-decompress.ko.gz: kernel/lib/base.ko\n" +
				"kernel/lib/base.ko:\n" +
				"kernel/fs/overlayfs/overlay.ko.zst:\n")}
		root[rel+"kernel/fs/squashfs/squashfs.ko.xz"] = &fstest.MapFile{Data: xzOf("squashfs from xz")}
		root[rel+"kernel/lib/lz4hc-decompress.ko.gz"] = &fstest.MapFile{Data: gzipOf("lz4 from gzip")}
		root[rel+"kernel/lib/base.ko"] = &fstest.MapFile{Data: []byte("plain module")}

		entries, res, err := build(root, Options{})
		Expect(err).ToNot(HaveOccurred())
		// The dash of the file name is the underscore of the module name.
		Expect(res.Modules).To(Equal([]string{"base", "lz4hc_decompress", "squashfs", "overlay"}))
		dir := ModulesDir[1:]
		Expect(string(entryNamed(entries, dir+"/00-base.ko").body)).To(Equal("plain module"))
		Expect(string(entryNamed(entries, dir+"/01-lz4hc_decompress.ko").body)).To(Equal("lz4 from gzip"))
		Expect(string(entryNamed(entries, dir+"/02-squashfs.ko").body)).To(Equal("squashfs from xz"))
	})

	It("packs no module directory for a kernel that has everything built in", func() {
		root := hadronLike()
		const rel = "usr/lib/modules/7.3.0-hadron/"
		root[rel+"modules.dep"] = &fstest.MapFile{Data: []byte("kernel/drivers/net/virtio_net.ko.zst:\n")}
		root[rel+"modules.builtin"] = &fstest.MapFile{Data: []byte(
			"kernel/drivers/block/virtio_blk.ko\nkernel/fs/squashfs/squashfs.ko\nkernel/fs/overlayfs/overlay.ko\n")}
		entries, res, err := build(root, Options{})
		Expect(err).ToNot(HaveOccurred())
		Expect(res.Modules).To(BeEmpty())
		for _, e := range entries {
			Expect(e.name).ToNot(HavePrefix("usr"))
		}
	})

	It("refuses an image whose kernel cannot mount the image at all", func() {
		root := hadronLike()
		const rel = "usr/lib/modules/7.3.0-hadron/"
		root[rel+"modules.dep"] = &fstest.MapFile{Data: []byte("kernel/fs/overlayfs/overlay.ko.zst:\n")}
		_, _, err := build(root, Options{})
		Expect(err).To(MatchError(ContainSubstring("module squashfs")))
		Expect(err).To(MatchError(ContainSubstring("7.3.0-hadron")))
	})

	It("takes another image filesystem when asked", func() {
		root := hadronLike()
		const rel = "usr/lib/modules/7.3.0-hadron/"
		root[rel+"modules.dep"] = &fstest.MapFile{Data: []byte(
			"kernel/fs/erofs/erofs.ko.zst:\nkernel/fs/overlayfs/overlay.ko.zst:\n")}
		root[rel+"kernel/fs/erofs/erofs.ko.zst"] = &fstest.MapFile{Data: zstdOf("erofs module")}
		_, res, err := build(root, Options{Modules: []string{"virtio_blk", "erofs", "overlay"}})
		Expect(err).ToNot(HaveOccurred())
		Expect(res.Modules).To(Equal([]string{"erofs", "overlay"}))
	})

	It("asks which kernel to use when the image has two", func() {
		root := hadronLike()
		root["usr/lib/modules/6.12.0-other/modules.dep"] = &fstest.MapFile{Data: []byte("")}
		_, _, err := build(root, Options{})
		Expect(err).To(MatchError(ContainSubstring("more than one kernel release")))

		_, res, err := build(root, Options{KernelRelease: "7.3.0-hadron"})
		Expect(err).ToNot(HaveOccurred())
		Expect(res.KernelRelease).To(Equal("7.3.0-hadron"))
	})

	It("finds the modules of an image that keeps them in /lib", func() {
		root := fstest.MapFS{"usr/bin/immucore": {Data: []byte("immucore"), Mode: 0o755}}
		for name, f := range hadronLike() {
			if len(name) > 4 && name[:8] == "usr/lib/" {
				root[name[4:]] = f
			}
		}
		_, res, err := build(root, Options{})
		Expect(err).ToNot(HaveOccurred())
		Expect(res.Modules).To(ContainElement("squashfs"))
	})

	It("says so when the image has no immucore", func() {
		root := hadronLike()
		delete(root, "usr/bin/immucore")
		_, _, err := build(root, Options{})
		Expect(err).To(MatchError(ContainSubstring("no immucore")))
	})

	It("does not follow a link out of the image", func() {
		root := hadronLike()
		root["usr/bin/immucore"] = &fstest.MapFile{Data: []byte("../../../etc/passwd"), Mode: fs.ModeSymlink | 0o777}
		_, _, err := build(root, Options{})
		Expect(err).To(MatchError(ContainSubstring("no immucore")))
	})

	It("uses the init it is given in place of the one of the image", func() {
		root := hadronLike()
		delete(root, "usr/bin/immucore")
		entries, res, err := build(root, Options{Init: []byte("another immucore")})
		Expect(err).ToNot(HaveOccurred())
		Expect(string(entryNamed(entries, "init").body)).To(Equal("another immucore"))
		Expect(res.InitPath).To(BeEmpty())
	})

	It("writes the same bytes for the same image", func() {
		var a, b bytes.Buffer
		_, err := WriteInitramfs(&a, hadronLike(), Options{})
		Expect(err).ToNot(HaveOccurred())
		_, err = WriteInitramfs(&b, hadronLike(), Options{})
		Expect(err).ToNot(HaveOccurred())
		Expect(a.Bytes()).To(Equal(b.Bytes()))
	})
})
