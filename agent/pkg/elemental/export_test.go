package elemental

import (
	"context"
	"os"
	"time"

	"github.com/kairos-io/kairos/v4/agent/pkg/sshimage"
	sdkImages "github.com/kairos-io/kairos/v4/sdk/types/images"
)

// SetPartLabelDevice replaces the /dev/disk/by-partlabel lookup used by
// PartitionAndFormatDevice and returns a restorer for the host lookup.
func SetPartLabelDevice(fn func(name string) (string, error)) func() {
	prev := partLabelDevice
	partLabelDevice = fn
	return func() { partLabelDevice = prev }
}

// SetIsDeviceMapper replaces the device-mapper detection used by
// PartitionAndFormatDevice and returns a restorer.
func SetIsDeviceMapper(fn func(device string) bool) func() {
	prev := isDeviceMapper
	isDeviceMapper = fn
	return func() { isDeviceMapper = prev }
}

// SetFetchSSH replaces the SSH image fetch and returns a restorer.
func SetFetchSSH(fn func(ctx context.Context, o sshimage.Options, t sdkImages.SSHTarget, dst *os.File) (sshimage.Header, error)) func() {
	prev := fetchSSH
	fetchSSH = fn
	return func() { fetchSSH = prev }
}

// UnmountBusyAttempts is how many times an unmount is tried while the target is busy.
const UnmountBusyAttempts = unmountBusyAttempts

// SetUnmountBusyDelay replaces the wait between busy unmount retries and
// returns a restorer.
func SetUnmountBusyDelay(d time.Duration) func() {
	prev := unmountBusyDelay
	unmountBusyDelay = d
	return func() { unmountBusyDelay = prev }
}
