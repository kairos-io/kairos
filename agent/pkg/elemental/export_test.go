package elemental

import (
	"context"
	"os"

	"github.com/kairos-io/kairos/v4/agent/pkg/sshimage"
	sdkImages "github.com/kairos-io/kairos/v4/sdk/types/images"
)

// SetPartitionDevice replaces the sysfs lookup of a partition device used by
// PartitionAndFormatDevice and returns a restorer for the host lookup.
func SetPartitionDevice(fn func(disk string, number int) (string, error)) func() {
	prev := partitionDevice
	partitionDevice = fn
	return func() { partitionDevice = prev }
}

// SetFetchSSH replaces the SSH image fetch and returns a restorer.
func SetFetchSSH(fn func(ctx context.Context, o sshimage.Options, t sdkImages.SSHTarget, dst *os.File) (sshimage.Header, error)) func() {
	prev := fetchSSH
	fetchSSH = fn
	return func() { fetchSSH = prev }
}
