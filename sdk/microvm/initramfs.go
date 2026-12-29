package microvm

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"strings"
)

// ModulesDir is where the initramfs keeps the kernel modules immucore loads
// before it looks for the root drive. Every regular file in it is loaded, in
// the order of the file names.
const ModulesDir = "/usr/lib/immucore/microvm-modules"

// RequiredModules are the drivers the microvm boot mode cannot do without: the
// block device the image is on, the filesystem of the image, and the overlay
// that makes it writable. Each one has to be built into the kernel of the
// image or shipped with it as a module.
var RequiredModules = []string{"virtio_blk", "squashfs", "overlay"}

// OptionalModules are the two buses a virtual machine monitor presents virtio
// devices on. Firecracker uses the memory-mapped one, Cloud Hypervisor and
// QEMU use PCI, so both go in when the kernel has them as modules. A kernel
// that has neither, built in or not, is not an error here: nothing in the
// image says which bus the guest will see.
var OptionalModules = []string{"virtio_mmio", "virtio_pci"}

// immucorePaths are where the immucore of a system image is looked for. In a
// Kairos image it is a symbolic link to the multi-call kairos binary, which
// runs immucore when it is started as init.
var immucorePaths = []string{"usr/bin/immucore", "usr/sbin/immucore", "bin/immucore", "sbin/immucore"}

// Options change what WriteInitramfs puts in the initramfs. The zero value
// builds the initramfs for the only kernel of the image, with
// RequiredModules and OptionalModules.
type Options struct {
	// KernelRelease is the kernel to take the modules of, as in
	// /usr/lib/modules/<release>. It is only needed for an image that ships
	// more than one.
	KernelRelease string
	// Modules replaces RequiredModules: every name has to be built into the
	// kernel or shipped as a module. Use it for an image that is not a
	// squashfs, for example {"virtio_blk", "erofs", "overlay"}.
	Modules []string
	// Init is the immucore binary to use as /init, in place of the one of the
	// image.
	Init []byte
}

// Result says what WriteInitramfs put in the initramfs.
type Result struct {
	// KernelRelease is the kernel the modules were taken from.
	KernelRelease string
	// Modules are the modules that were packed, in the order immucore loads
	// them. The ones the kernel has built in are not in the list.
	Modules []string
	// InitPath is where in the image /init was taken from. It is empty when
	// Options.Init was given.
	InitPath string
}

// WriteInitramfs writes to w the initramfs that boots the system image in
// root in the microvm boot mode. The archive is not compressed: unpacking is
// then a copy, and a compressor would have to be one the kernel was built
// with.
//
// root is the root directory of the image, for example os.DirFS of an
// unpacked container image. Symbolic links are followed inside root when it
// implements fs.ReadLinkFS, which os.DirFS does.
func WriteInitramfs(w io.Writer, root fs.FS, opts Options) (*Result, error) {
	res := &Result{}

	init := opts.Init
	if init == nil {
		var err error
		if init, res.InitPath, err = readImmucore(root); err != nil {
			return nil, err
		}
	}

	tree, err := findModuleTree(root, opts.KernelRelease)
	if err != nil {
		return nil, err
	}
	res.KernelRelease = path.Base(tree.dir)
	required := opts.Modules
	if required == nil {
		required = RequiredModules
	}
	if res.Modules, err = tree.loadOrder(required, OptionalModules); err != nil {
		return nil, fmt.Errorf("kernel %s: %w", res.KernelRelease, err)
	}

	c := newCpioWriter(w)
	c.dir("dev")
	// With no console on the kernel command line the kernel gives init no
	// open files, and the Go runtime then opens /dev/null before main runs.
	// Without the node immucore dies there and the kernel panics.
	c.char("dev/null", 0o666, 1, 3)
	c.char("dev/console", 0o600, 5, 1)
	c.file("init", 0o755, init)
	if len(res.Modules) > 0 {
		dir := ""
		for _, part := range strings.Split(strings.TrimPrefix(ModulesDir, "/"), "/") {
			dir = path.Join(dir, part)
			c.dir(dir)
		}
		for i, name := range res.Modules {
			body, err := tree.readModule(root, name)
			if err != nil {
				return nil, err
			}
			c.file(path.Join(dir, fmt.Sprintf("%02d-%s.ko", i, name)), 0o644, body)
		}
	}
	if err := c.close(); err != nil {
		return nil, fmt.Errorf("writing the initramfs: %w", err)
	}
	return res, nil
}

// readImmucore returns the immucore of the image and the path it was found
// at.
func readImmucore(root fs.FS) ([]byte, string, error) {
	for _, p := range immucorePaths {
		target, err := resolve(root, p)
		if err != nil {
			continue
		}
		b, err := fs.ReadFile(root, target)
		if err != nil {
			continue
		}
		return b, target, nil
	}
	return nil, "", fmt.Errorf("the image has no immucore at any of %s", strings.Join(immucorePaths, ", "))
}

// resolve follows the symbolic links of the last element of name, inside
// root: a link to /usr/bin/kairos is read as usr/bin/kairos of the image and
// never as a file of the machine this runs on.
func resolve(root fs.FS, name string) (string, error) {
	links, ok := root.(fs.ReadLinkFS)
	if !ok {
		return name, nil
	}
	for range 16 {
		info, err := links.Lstat(name)
		if err != nil {
			return "", err
		}
		if info.Mode()&fs.ModeSymlink == 0 {
			return name, nil
		}
		target, err := links.ReadLink(name)
		if err != nil {
			return "", err
		}
		if path.IsAbs(target) {
			name = strings.TrimPrefix(path.Clean(target), "/")
		} else {
			name = path.Join(path.Dir(name), target)
		}
		if !fs.ValidPath(name) {
			return "", fmt.Errorf("%s: the link points outside the image", target)
		}
	}
	return "", errors.New(name + ": too many levels of symbolic links")
}
