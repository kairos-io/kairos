package microvm

import (
	"fmt"
	"io"
)

// File type bits of the mode field of a cpio header.
const (
	cpioDir     = 0o040000
	cpioRegular = 0o100000
	cpioChar    = 0o020000
)

// cpioWriter writes a cpio archive in the "newc" format, the one the kernel
// unpacks an initramfs from. It writes what an initramfs needs and no more:
// directories, regular files and character devices, all owned by root, with a
// modification time of zero so that the same input gives the same bytes.
type cpioWriter struct {
	w   io.Writer
	ino uint32
	n   int64
	err error
}

func newCpioWriter(w io.Writer) *cpioWriter { return &cpioWriter{w: w} }

func (c *cpioWriter) write(b []byte) {
	if c.err != nil {
		return
	}
	n, err := c.w.Write(b)
	c.n += int64(n)
	c.err = err
}

// pad brings the archive to a multiple of four bytes, as the format wants
// after every name and every body.
func (c *cpioWriter) pad() {
	if rem := c.n % 4; rem != 0 {
		c.write(make([]byte, 4-rem))
	}
}

func (c *cpioWriter) entry(name string, mode uint32, rdevMajor, rdevMinor uint32, body []byte) {
	c.ino++
	nlink := uint32(1)
	if mode&cpioDir == cpioDir {
		nlink = 2
	}
	header := fmt.Sprintf("070701%08x%08x%08x%08x%08x%08x%08x%08x%08x%08x%08x%08x%08x",
		c.ino, mode, 0, 0, nlink, 0, len(body), 0, 0, rdevMajor, rdevMinor, len(name)+1, 0)
	c.write([]byte(header))
	c.write(append([]byte(name), 0))
	c.pad()
	c.write(body)
	c.pad()
}

func (c *cpioWriter) dir(name string) { c.entry(name, cpioDir|0o755, 0, 0, nil) }

func (c *cpioWriter) file(name string, perm uint32, body []byte) {
	c.entry(name, cpioRegular|perm, 0, 0, body)
}

func (c *cpioWriter) char(name string, perm, major, minor uint32) {
	c.entry(name, cpioChar|perm, major, minor, nil)
}

// close writes the trailer and returns the first error any write met.
func (c *cpioWriter) close() error {
	c.ino = 0xffffffff // the trailer's inode is 0 in what cpio(1) writes; entry adds one
	c.entry("TRAILER!!!", 0, 0, 0, nil)
	if rem := c.n % 512; rem != 0 && c.err == nil {
		c.write(make([]byte, 512-rem))
	}
	return c.err
}
