package extensions

import (
	"io"
	"strings"

	"github.com/joho/godotenv"
	"github.com/kairos-io/kairos/v4/sdk/extensions"
	sdkConfig "github.com/kairos-io/kairos/v4/sdk/types/config"
	"golang.org/x/sys/unix"
)

// osReleaseFile is where Hadron writes ID and VERSION_ID.
const osReleaseFile = "/etc/os-release"

// DetectHost describes the node the agent runs on, so a bare extension name
// resolves to the catalog tag built for this kernel and Hadron release.
//
// The kernel is the running one (uname -r). The Hadron version comes from
// VERSION_ID in os-release. A node that does not run Hadron, or one whose
// kernel or os-release cannot be read, gets an empty host: nothing is
// filtered and the newest tag wins, as it did before tags carried
// compatibility data.
func DetectHost(cfg *sdkConfig.Config) extensions.Host {
	var uts unix.Utsname
	if err := unix.Uname(&uts); err != nil {
		return extensions.Host{}
	}
	release := unix.ByteSliceToString(uts.Release[:])

	file, err := cfg.Fs.Open(osReleaseFile)
	if err != nil {
		return extensions.Host{}
	}
	defer func() { _ = file.Close() }()
	return HostFromRelease(release, file)
}

// HostFromRelease builds the host from a kernel release and the content of an
// os-release file. It is DetectHost without the reads, for callers that
// already hold both.
func HostFromRelease(kernelRelease string, osRelease io.Reader) extensions.Host {
	values, err := godotenv.Parse(osRelease)
	if err != nil || !isHadron(values) {
		return extensions.Host{}
	}
	return extensions.Host{
		Kernel: strings.TrimSpace(kernelRelease),
		Hadron: strings.TrimSpace(values["VERSION_ID"]),
	}
}

func isHadron(osRelease map[string]string) bool {
	if strings.EqualFold(osRelease["ID"], "hadron") {
		return true
	}
	for _, id := range strings.Fields(osRelease["ID_LIKE"]) {
		if strings.EqualFold(id, "hadron") {
			return true
		}
	}
	return false
}
