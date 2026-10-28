package extensions

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	sdkextensions "github.com/kairos-io/kairos/v4/sdk/extensions"
)

func writeRootfsFile(t *testing.T, rootfs, name, content string) {
	t.Helper()
	path := filepath.Join(rootfs, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestRootfsHost(t *testing.T) {
	hadronRelease := "NAME=\"Hadron Linux\"\nID=hadron\nBUILD_ID=rolling\nVERSION_ID=\"v0.7.1\"\n"

	tests := []struct {
		name     string
		files    map[string]string
		symlinks map[string]string
		want     sdkextensions.Host
	}{
		{
			name: "hadron with one kernel",
			files: map[string]string{
				"etc/os-release":                    hadronRelease,
				"usr/lib/modules/7.3.7/modules.dep": "",
			},
			want: sdkextensions.Host{Kernel: "7.3.7", Hadron: "v0.7.1"},
		},
		{
			name: "kernel release keeps its suffix",
			files: map[string]string{
				"etc/os-release": hadronRelease,
				"usr/lib/modules/7.3.0-hadron/modules.dep": "",
			},
			want: sdkextensions.Host{Kernel: "7.3.0-hadron", Hadron: "v0.7.1"},
		},
		{
			name: "modules under lib",
			files: map[string]string{
				"etc/os-release":                hadronRelease,
				"lib/modules/7.3.5/modules.dep": "",
			},
			want: sdkextensions.Host{Kernel: "7.3.5", Hadron: "v0.7.1"},
		},
		{
			name: "hadron version from kairos-release",
			files: map[string]string{
				"etc/os-release":                    "ID=hadron\n",
				"etc/kairos-release":                "KAIROS_FLAVOR=\"hadron\"\nKAIROS_FLAVOR_RELEASE=\"v0.8.0\"\n",
				"usr/lib/modules/7.3.7/modules.dep": "",
			},
			want: sdkextensions.Host{Kernel: "7.3.7", Hadron: "v0.8.0"},
		},
		{
			name: "several kernels cannot be told apart",
			files: map[string]string{
				"etc/os-release":                    hadronRelease,
				"usr/lib/modules/7.3.7/modules.dep": "",
				"usr/lib/modules/7.3.5/modules.dep": "",
			},
			want: sdkextensions.Host{Hadron: "v0.7.1"},
		},
		{
			name:  "hadron without modules",
			files: map[string]string{"etc/os-release": hadronRelease},
			want:  sdkextensions.Host{Hadron: "v0.7.1"},
		},
		{
			name: "hadron that does not say its version still has a kernel",
			files: map[string]string{
				"etc/os-release":                    "ID=hadron\n",
				"usr/lib/modules/7.3.7/modules.dep": "",
			},
			want: sdkextensions.Host{Kernel: "7.3.7"},
		},
		{
			name: "not hadron claims nothing",
			files: map[string]string{
				"etc/os-release": "ID=ubuntu\nVERSION_ID=\"24.04\"\n",
				"usr/lib/modules/6.8.0-45-generic/modules.dep": "",
			},
			want: sdkextensions.Host{},
		},
		{
			name:  "empty rootfs",
			files: map[string]string{},
			want:  sdkextensions.Host{},
		},
		{
			// An absolute link in the image points at the build host's own
			// /usr/lib when followed from the outside.
			name:     "absolute symlink does not reach the host",
			files:    map[string]string{"etc/os-release": hadronRelease},
			symlinks: map[string]string{"lib": "/usr/lib"},
			want:     sdkextensions.Host{Hadron: "v0.7.1"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rootfs := t.TempDir()
			for name, content := range tt.files {
				writeRootfsFile(t, rootfs, name, content)
			}
			for name, target := range tt.symlinks {
				if err := os.Symlink(target, filepath.Join(rootfs, name)); err != nil {
					t.Fatal(err)
				}
			}
			if got := RootfsHost(rootfs); got != tt.want {
				t.Fatalf("RootfsHost() = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestRootfsHostMissingDirectory(t *testing.T) {
	if got := RootfsHost(filepath.Join(t.TempDir(), "absent")); got != (sdkextensions.Host{}) {
		t.Fatalf("RootfsHost() = %+v, want the zero Host", got)
	}
}

func TestImageHost(t *testing.T) {
	// What running ls and cat in a Hadron based Kairos image prints.
	osRelease := "NAME=\"Hadron Linux\"\nID=hadron\nVERSION_ID=\"v0.6.3\"\n"
	kairosRelease := "KAIROS_FLAVOR=\"hadron\"\nKAIROS_FLAVOR_RELEASE=\"v0.6.3\"\n"

	fake := func(files map[string]string) func(context.Context, ...string) ([]byte, error) {
		return func(_ context.Context, args ...string) ([]byte, error) {
			// docker run --rm --network none --entrypoint <command> <image> <arguments...>
			if len(args) < 7 || args[0] != "run" || args[2] != "--network" || args[3] != "none" || args[4] != "--entrypoint" {
				t.Fatalf("unexpected docker arguments %v", args)
			}
			command, rest := args[5], args[7:]
			output, found := files[command+" "+strings.Join(rest, " ")]
			if !found {
				return nil, errors.New("exit status 1")
			}
			return []byte(output), nil
		}
	}
	original := dockerOutput
	t.Cleanup(func() { dockerOutput = original })

	dockerOutput = fake(map[string]string{
		"ls -1 /usr/lib/modules":  "7.3.0-hadron\n",
		"cat /etc/os-release":     osRelease,
		"cat /etc/kairos-release": kairosRelease,
	})
	want := sdkextensions.Host{Kernel: "7.3.0-hadron", Hadron: "v0.6.3"}
	if got := ImageHost(context.Background(), "quay.io/kairos/hadron:v0.6.3"); got != want {
		t.Fatalf("ImageHost() = %+v, want %+v", got, want)
	}

	// Falls back to /lib/modules when /usr/lib/modules is not listed.
	dockerOutput = fake(map[string]string{
		"ls -1 /lib/modules":  "7.3.5\n",
		"cat /etc/os-release": osRelease,
	})
	want = sdkextensions.Host{Kernel: "7.3.5", Hadron: "v0.6.3"}
	if got := ImageHost(context.Background(), "quay.io/kairos/hadron:v0.6.3"); got != want {
		t.Fatalf("ImageHost() with /lib/modules = %+v, want %+v", got, want)
	}

	// An image that cannot be run tells nothing, and so filters nothing.
	dockerOutput = fake(map[string]string{})
	if got := ImageHost(context.Background(), "quay.io/kairos/hadron:v0.6.3"); got != (sdkextensions.Host{}) {
		t.Fatalf("ImageHost() of an image that does not run = %+v, want the zero Host", got)
	}

	dockerOutput = func(context.Context, ...string) ([]byte, error) {
		t.Fatal("docker ran for a reference that is an option")
		return nil, nil
	}
	if got := ImageHost(context.Background(), "--privileged"); got != (sdkextensions.Host{}) {
		t.Fatalf("ImageHost() of an option = %+v, want the zero Host", got)
	}

	if got := ImageHost(context.Background(), " "); got != (sdkextensions.Host{}) {
		t.Fatalf("ImageHost() of an empty reference = %+v, want the zero Host", got)
	}
}
