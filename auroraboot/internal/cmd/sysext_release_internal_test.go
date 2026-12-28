package cmd

import (
	"strings"
	"testing"

	"github.com/urfave/cli/v2"
)

func TestExtensionRelease(t *testing.T) {
	tests := []struct {
		name           string
		buildType      string
		matchOSID      string
		matchOSVersion string
		serviceReload  bool
		want           string
	}{
		{
			name:      "a sysext without match fields matches any host",
			buildType: "sysext",
			want:      "ID=_any\nARCHITECTURE=x86-64",
		},
		{
			name:      "a confext without match fields matches any host",
			buildType: "confext",
			want:      "ID=_any\nARCHITECTURE=x86-64",
		},
		{
			name:      "the OS ID alone",
			buildType: "sysext",
			matchOSID: "hadron",
			want:      "ID=_any\nARCHITECTURE=x86-64\nMATCH_OS_ID=hadron",
		},
		{
			name:           "the OS version alone is written verbatim",
			buildType:      "sysext",
			matchOSVersion: ">=0.6.4 <0.7",
			want:           "ID=_any\nARCHITECTURE=x86-64\nMATCH_OS_VERSION=>=0.6.4 <0.7",
		},
		{
			name:           "a version glob is written verbatim",
			buildType:      "sysext",
			matchOSVersion: "0.6.*",
			want:           "ID=_any\nARCHITECTURE=x86-64\nMATCH_OS_VERSION=0.6.*",
		},
		{
			name:           "both match fields",
			buildType:      "sysext",
			matchOSID:      "hadron",
			matchOSVersion: "0.6.4",
			want:           "ID=_any\nARCHITECTURE=x86-64\nMATCH_OS_ID=hadron\nMATCH_OS_VERSION=0.6.4",
		},
		{
			name:          "service reload without match fields",
			buildType:     "sysext",
			serviceReload: true,
			want:          "ID=_any\nARCHITECTURE=x86-64\nEXTENSION_RELOAD_MANAGER=1",
		},
		{
			name:           "service reload with both match fields",
			buildType:      "sysext",
			matchOSID:      "hadron",
			matchOSVersion: ">=0.6.4",
			serviceReload:  true,
			want:           "ID=_any\nARCHITECTURE=x86-64\nMATCH_OS_ID=hadron\nMATCH_OS_VERSION=>=0.6.4\nEXTENSION_RELOAD_MANAGER=1",
		},
		{
			name:           "a confext carries the match fields but never the reload",
			buildType:      "confext",
			matchOSID:      "hadron",
			matchOSVersion: "0.6.4",
			serviceReload:  true,
			want:           "ID=_any\nARCHITECTURE=x86-64\nMATCH_OS_ID=hadron\nMATCH_OS_VERSION=0.6.4",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := extensionRelease(tt.buildType, "x86-64", tt.matchOSID, tt.matchOSVersion, tt.serviceReload)
			if got != tt.want {
				t.Errorf("extensionRelease() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestValidateReleaseValue(t *testing.T) {
	tests := []struct {
		name    string
		value   string
		wantErr bool
	}{
		{name: "a plain ID", value: "hadron"},
		{name: "a comparison with a space", value: ">=0.6.4 <0.7"},
		{name: "a glob", value: "0.6.*"},
		{name: "empty", value: "", wantErr: true},
		{name: "only whitespace", value: "  ", wantErr: true},
		{name: "a newline adds a field", value: "0.6.4\nID=fedora", wantErr: true},
		{name: "a carriage return", value: "0.6.4\r", wantErr: true},
		{name: "a tab", value: "0.6.4\t0.7", wantErr: true},
		{name: "a NUL byte", value: "hadron\x00", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateReleaseValue("match-os-version", tt.value)
			if tt.wantErr && err == nil {
				t.Fatalf("validateReleaseValue(%q) = nil, want an error", tt.value)
			}
			if !tt.wantErr && err != nil {
				t.Fatalf("validateReleaseValue(%q) = %v, want nil", tt.value, err)
			}
			if err != nil && !strings.Contains(err.Error(), "--match-os-version") {
				t.Errorf("error %q does not name the flag", err)
			}
		})
	}
}

// A bad value must stop the command in its Before hook, before any image is
// pulled, on both commands.
func TestMatchFlagsRejectedBeforeBuild(t *testing.T) {
	for _, command := range []*cli.Command{&SysextCmd, &ConfextCmd} {
		for _, args := range [][]string{
			{"--match-os-id", ""},
			{"--match-os-version", "0.6.4\nID=fedora"},
			{"--match-os-id", "hadron\r"},
		} {
			t.Run(command.Name+" "+args[0], func(t *testing.T) {
				c := *command
				c.Action = func(*cli.Context) error {
					t.Fatal("action ran despite an invalid match value")
					return nil
				}
				app := &cli.App{Commands: []*cli.Command{&c}}
				argv := append([]string{"auroraboot", c.Name}, args...)
				argv = append(argv, "name", "image:tag")
				err := app.Run(argv)
				if err == nil {
					t.Fatalf("running %v returned nil, want an error", argv[1:])
				}
				if !strings.Contains(err.Error(), args[0]) {
					t.Errorf("error %q does not name %s", err, args[0])
				}
			})
		}
	}
}
