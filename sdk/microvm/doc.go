// Package microvm builds the initramfs of the microvm boot mode.
//
// In that mode (kernel command line word rd.immucore.microvm) the virtual
// machine monitor loads the kernel itself, the system image is a read-only
// drive, and immucore is the init of a small initramfs: it mounts the image
// with an overlay on tmpfs, moves into it and starts the init of the image.
//
// The initramfs holds three things, all taken from the system image it will
// boot, so that they always match its kernel:
//
//   - /init, which is the immucore of the image;
//   - the device nodes /dev/console and /dev/null, which have to be there
//     before the first process starts;
//   - under ModulesDir, the kernel modules that are needed to reach the image
//     and are not built into its kernel, uncompressed and numbered in the
//     order to load them. immucore loads every file there before it looks for
//     the root drive.
//
// A kernel that has those drivers built in needs no module, and its initramfs
// is immucore and the two device nodes.
package microvm
