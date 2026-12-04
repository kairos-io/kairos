package config

import (
	"github.com/kairos-io/kairos/v4/sdk/collector"
	"github.com/kairos-io/kairos/v4/sdk/imagesum"
	"github.com/kairos-io/kairos/v4/sdk/types/bundles"
	"github.com/kairos-io/kairos/v4/sdk/types/cloudinitrunner"
	extensiontypes "github.com/kairos-io/kairos/v4/sdk/types/extensions"
	"github.com/kairos-io/kairos/v4/sdk/types/fs"
	"github.com/kairos-io/kairos/v4/sdk/types/http"
	"github.com/kairos-io/kairos/v4/sdk/types/images"
	"github.com/kairos-io/kairos/v4/sdk/types/install"
	"github.com/kairos-io/kairos/v4/sdk/types/logger"
	log "github.com/kairos-io/kairos/v4/sdk/types/logs"
	"github.com/kairos-io/kairos/v4/sdk/types/platform"
	"github.com/kairos-io/kairos/v4/sdk/types/runner"
	"github.com/kairos-io/kairos/v4/sdk/types/syscall"
	"k8s.io/mount-utils"
)

// You would probably be thinking, why is the Config struct in here? Well, the types
// package is already imported everywhere, so putting it here avoids cyclic imports
// and makes it easier to use across the codebase.
// Plus things like providers can import them in order to modify and send back the install info
// so its nice that its in a central place for providers to consume and be able to alter install behavior easily.

type Config struct {
	Install                   *install.Install                `yaml:"install,omitempty"`
	Collector                 collector.Config                `yaml:"-"`
	ConfigURL                 string                          `yaml:"config_url,omitempty"`
	Options                   map[string]string               `yaml:"options,omitempty"`
	FailOnBundleErrors        bool                            `yaml:"fail_on_bundles_errors,omitempty"`
	Bundles                   bundles.Bundles                 `yaml:"bundles,omitempty"`
	GrubOptions               map[string]string               `yaml:"grub_options,omitempty"`
	Env                       []string                        `yaml:"env,omitempty"`
	Debug                     bool                            `yaml:"debug,omitempty" mapstructure:"debug"`
	Strict                    bool                            `yaml:"strict,omitempty" mapstructure:"strict"`
	CloudInitPaths            []string                        `yaml:"cloud-init-paths,omitempty" mapstructure:"cloud-init-paths"`
	EjectCD                   bool                            `yaml:"eject-cd,omitempty" mapstructure:"eject-cd"`
	Logger                    logger.KairosLogger             `yaml:"-"`
	Fs                        fs.KairosFS                     `yaml:"-"`
	Mounter                   mount.Interface                 `yaml:"-"`
	Runner                    runner.Runner                   `yaml:"-"`
	Syscall                   syscall.Interface               `yaml:"-"`
	CloudInitRunner           cloudinitrunner.CloudInitRunner `yaml:"-"`
	ImageExtractor            images.ImageExtractor           `yaml:"-"`
	Client                    http.Client                     `yaml:"-"`
	SSHSource                 *images.SSHSourceOptions        `yaml:"-"` // how to authenticate when an image is fetched from another node over SSH
	Platform                  *platform.Platform              `yaml:"-"`
	P2PSource                 *images.P2POptions              `yaml:"-"` // how this node shares and fetches images with the experimental p2p source
	Cosign                    bool                            `yaml:"cosign,omitempty" mapstructure:"cosign"`
	Verify                    bool                            `yaml:"verify,omitempty" mapstructure:"verify"`
	CosignPubKey              string                          `yaml:"cosign-key,omitempty" mapstructure:"cosign-key"`
	CosignCertIdentity        string                          `yaml:"cosign-cert-identity,omitempty" mapstructure:"cosign-cert-identity"`
	CosignCertOIDCIssuer      string                          `yaml:"cosign-oidc-issuer,omitempty" mapstructure:"cosign-oidc-issuer"`
	Arch                      string                          `yaml:"arch,omitempty" mapstructure:"arch"`
	SquashFsCompressionConfig []string                        `yaml:"squash-compression,omitempty" mapstructure:"squash-compression"`
	SquashFsNoCompression     bool                            `yaml:"squash-no-compression,omitempty" mapstructure:"squash-no-compression"`
	UkiMaxEntries             int                             `yaml:"uki-max-entries,omitempty" mapstructure:"uki-max-entries"`
	BindPCRs                  []string                        `yaml:"bind-pcrs,omitempty" mapstructure:"bind-pcrs"`
	BindPublicPCRs            []string                        `yaml:"bind-public-pcrs,omitempty" mapstructure:"bind-public-pcrs"`
	Logs                      *log.LogsConfig                 `yaml:"logs,omitempty"`
	Extensions                extensiontypes.Config           `yaml:"extensions,omitempty" mapstructure:"extensions"`
	ImageChecksum             imagesum.Config                 `yaml:"image-checksum,omitempty" mapstructure:"image-checksum"`
}
