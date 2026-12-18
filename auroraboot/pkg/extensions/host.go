package extensions

import (
	"context"
	"os"
	"os/exec"
	"strings"

	"github.com/joho/godotenv"
	sdkextensions "github.com/kairos-io/kairos/v4/sdk/extensions"
)

// hadronID is the os-release ID of a Hadron image.
const hadronID = "hadron"

// moduleDirs are where an image keeps the module directory of its kernel. The
// directory is named after the kernel release.
var moduleDirs = []string{"usr/lib/modules", "lib/modules"}

// RootfsHost reads the host a build produces, the kernel release and the
// Hadron version, out of the root filesystem of the image it is made from.
// This is what the agent reads on a running node (uname -r and os-release),
// taken from the files that end up on that node.
//
// A field is empty when it cannot be told: a rootfs without a kernel module
// directory, or one with several kernels, since there is no telling which one
// boots. A base that is not Hadron gives the zero Host. An empty field claims
// nothing, so nothing is filtered on it.
func RootfsHost(rootfs string) sdkextensions.Host {
	root, err := os.OpenRoot(rootfs)
	if err != nil {
		return sdkextensions.Host{}
	}
	defer root.Close()

	var kernels []string
	for _, dir := range moduleDirs {
		// Reads go through os.Root so an absolute symlink inside the image,
		// such as /lib pointing at /usr/lib, cannot send the lookup to the
		// build host.
		handle, err := root.Open(dir)
		if err != nil {
			continue
		}
		entries, err := handle.ReadDir(-1)
		handle.Close()
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if entry.IsDir() {
				kernels = append(kernels, entry.Name())
			}
		}
		break
	}
	return hostFromFiles(kernels, readRootFile(root, "etc/os-release"), readRootFile(root, "etc/kairos-release"))
}

func readRootFile(root *os.Root, name string) string {
	content, err := root.ReadFile(name)
	if err != nil {
		return ""
	}
	return string(content)
}

// dockerOutput runs docker and returns its standard output. It is the seam
// the tests replace, so reading an image needs no daemon.
var dockerOutput = func(ctx context.Context, args ...string) ([]byte, error) {
	return exec.CommandContext(ctx, "docker", args...).Output()
}

// ImageHost reads the same thing as RootfsHost from a container image, by
// running cat and ls from it, which is how the builder already reads
// /etc/kairos-release. It is for answering before a build starts which host
// an image will be, so an image that cannot be run, or has no such tools,
// gives the zero Host rather than an error: nothing is filtered on it.
func ImageHost(ctx context.Context, image string) sdkextensions.Host {
	// The reference is an argument of docker run, so one that starts with a
	// dash would be read as an option.
	if image = strings.TrimSpace(image); image == "" || strings.HasPrefix(image, "-") {
		return sdkextensions.Host{}
	}
	// Only ls and cat run, and neither needs a network.
	run := func(command string, args ...string) string {
		out, err := dockerOutput(ctx, append([]string{"run", "--rm", "--network", "none", "--entrypoint", command, image}, args...)...)
		if err != nil {
			return ""
		}
		return string(out)
	}

	var kernels []string
	for _, dir := range moduleDirs {
		listing := run("ls", "-1", "/"+dir)
		if listing == "" {
			continue
		}
		kernels = strings.Fields(listing)
		break
	}
	return hostFromFiles(kernels, run("cat", "/etc/os-release"), run("cat", "/etc/kairos-release"))
}

// hostFromFiles builds the Host from what an image holds: the entries of its
// module directory and the text of its os-release and kairos-release.
func hostFromFiles(kernels []string, osRelease, kairosRelease string) sdkextensions.Host {
	hadron, isHadron := hadronVersion(osRelease, kairosRelease)
	if !isHadron {
		// The published layers are built for Hadron only. A base that is not
		// Hadron has no catalog compatibility to speak of, so it is not
		// filtered at all, as the agent does on such a node.
		return sdkextensions.Host{}
	}
	host := sdkextensions.Host{Hadron: hadron}
	if len(kernels) == 1 {
		host.Kernel = kernels[0]
	}
	return host
}

// hadronVersion returns the Hadron release of an image, and whether the image
// is Hadron at all; the release is empty when the image does not say. os-release carries it as ID=hadron and VERSION_ID. An image
// that kairos-init turned into a Kairos image keeps that file and says the
// same in kairos-release, which is the fallback.
func hadronVersion(osRelease, kairosRelease string) (string, bool) {
	var version string
	isHadron := false
	if values, err := godotenv.Unmarshal(osRelease); err == nil && strings.EqualFold(values["ID"], hadronID) {
		isHadron, version = true, strings.TrimSpace(values["VERSION_ID"])
	}
	if version != "" {
		return version, true
	}
	if values, err := godotenv.Unmarshal(kairosRelease); err == nil && strings.EqualFold(values["KAIROS_FLAVOR"], hadronID) {
		isHadron, version = true, strings.TrimSpace(values["KAIROS_FLAVOR_RELEASE"])
	}
	return version, isHadron
}
