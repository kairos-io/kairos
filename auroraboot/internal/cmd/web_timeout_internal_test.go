package cmd

import (
	"strings"
	"testing"
	"time"

	"github.com/urfave/cli/v2"

	"github.com/kairos-io/kairos/auroraboot/internal/builder/operator"
)

// TestWebTimeoutFlags parses the real WebCMD flag set, so a renamed or dropped flag fails here.
func TestWebTimeoutFlags(t *testing.T) {
	tests := []struct {
		name       string
		args       []string
		wantBuild  time.Duration
		wantExport time.Duration
	}{
		{name: "unset", args: []string{"web"}, wantExport: operator.DefaultExportTimeout},
		{
			name:       "both set",
			args:       []string{"web", "--" + flagBuilderTimeout, "90m", "--" + flagBuilderExportTimeout, "30m"},
			wantBuild:  90 * time.Minute,
			wantExport: 30 * time.Minute,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var gotBuild, gotExport time.Duration
			app := &cli.App{
				Commands: []*cli.Command{{
					Name:  "web",
					Flags: WebCMD.Flags,
					Action: func(c *cli.Context) error {
						gotBuild = c.Duration(flagBuilderTimeout)
						gotExport = c.Duration(flagBuilderExportTimeout)
						return nil
					},
				}},
			}
			if err := app.Run(append([]string{"auroraboot"}, tt.args...)); err != nil {
				t.Fatalf("parsing %v: %v", tt.args, err)
			}
			if gotBuild != tt.wantBuild {
				t.Errorf("%s = %s, want %s", flagBuilderTimeout, gotBuild, tt.wantBuild)
			}
			if gotExport != tt.wantExport {
				t.Errorf("%s = %s, want %s", flagBuilderExportTimeout, gotExport, tt.wantExport)
			}
		})
	}
}

// TestWebRejectsExportTimeout runs the real runWeb, which must refuse these
// values before it starts anything.
func TestWebRejectsExportTimeout(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		wantErr string
	}{
		{
			name:    "set with the local builder",
			args:    []string{"--builder=local", "--" + flagBuilderExportTimeout, "30m"},
			wantErr: "applies only to --builder=operator",
		},
		{
			name:    "zero",
			args:    []string{"--builder=operator", "--" + flagBuilderExportTimeout, "0"},
			wantErr: "must be greater than 0",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app := &cli.App{
				Commands: []*cli.Command{{
					Name:   "web",
					Flags:  WebCMD.Flags,
					Action: runWeb,
				}},
			}
			args := append([]string{"auroraboot", "web"}, tt.args...)
			err := app.Run(args)
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("runWeb(%v) = %v, want an error containing %q", args, err, tt.wantErr)
			}
		})
	}
}
