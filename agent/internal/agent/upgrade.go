package agent

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	hook "github.com/kairos-io/kairos/v4/agent/internal/agent/hooks"
	"github.com/kairos-io/kairos/v4/agent/internal/bus"
	"github.com/kairos-io/kairos/v4/agent/pkg/action"
	"github.com/kairos-io/kairos/v4/agent/pkg/config"
	"github.com/kairos-io/kairos/v4/agent/pkg/uki"
	internalutils "github.com/kairos-io/kairos/v4/agent/pkg/utils"
	k8sutils "github.com/kairos-io/kairos/v4/agent/pkg/utils/k8s"
	"github.com/kairos-io/kairos/v4/sdk/collector"
	sdkConfig "github.com/kairos-io/kairos/v4/sdk/types/config"
	"github.com/kairos-io/kairos/v4/sdk/utils"
	"github.com/kairos-io/kairos/v4/sdk/versioneer"
	"github.com/twpayne/go-vfs/v5"
)

func CurrentImage(registry string) (string, error) {
	artifact, err := versioneer.NewArtifactFromOSRelease()
	if err != nil {
		return "", fmt.Errorf("creating an Artifact from kairos-release: %w", err)
	}

	return artifact.ContainerName(registry)
}

func ListAllReleases(includePrereleases bool, registry string) ([]string, error) {
	var err error

	tagList, err := allReleases(registry)
	if err != nil {
		return []string{}, err
	}

	if !includePrereleases {
		tagList = tagList.NoPrereleases()
	}

	return tagList.FullImages()
}

func ListNewerReleases(includePrereleases bool, registry string) ([]string, error) {
	var err error

	tagList, err := newerReleases(registry)
	if err != nil {
		return []string{}, err
	}

	if !includePrereleases {
		tagList = tagList.NoPrereleases()
	}

	return tagList.FullImages()
}

func Upgrade(
	source string, strictValidations bool, dirs []string, upgradeEntry string, allowInsecureRegistries bool, dryRun bool, excludes ...string) error {
	uki := internalutils.UkiBootMode() == internalutils.UkiHDD
	if err := checkUkiExcludes(uki, excludes); err != nil {
		return err
	}

	bus.Manager.Initialize()

	fixedDirs := make([]string, len(dirs))
	// Check and fix dirs if we are under k8s, so we read the actual running system configs instead of only
	// the container configs
	// we can run it blindly as it will return an empty string if not under k8s
	hostdir := k8sutils.GetHostDirForK8s(vfs.OSFS)
	for _, dir := range dirs {
		fixedDirs = append(fixedDirs, filepath.Join(hostdir, dir))
	}

	if uki {
		return upgradeUki(source, fixedDirs, upgradeEntry, strictValidations, allowInsecureRegistries, dryRun)
	} else {
		return upgrade(source, fixedDirs, upgradeEntry, strictValidations, allowInsecureRegistries, dryRun, excludes...)
	}
}

func upgrade(sourceImageURL string, dirs []string, upgradeEntry string, strictValidations bool, allowInsecureRegistries bool, dryRun bool, excludes ...string) error {
	c, err := getConfig(sourceImageURL, dirs, upgradeEntry, strictValidations, allowInsecureRegistries, excludes...)
	if err != nil {
		return err
	}
	utils.SetEnv(c.Env)

	err = config.CheckConfigForUsers(c)
	if err != nil {
		return err
	}

	// Load the upgrade Config from the system
	upgradeSpec, err := config.ReadUpgradeSpecFromConfig(c)
	if err != nil {
		return err
	}
	err = upgradeSpec.Sanitize()
	if err != nil {
		return err
	}

	if dryRun {
		writeUpgradeSummary(os.Stdout, upgradeSpec)
		return nil
	}

	upgradeAction := action.NewUpgradeAction(c, upgradeSpec)

	err = upgradeAction.Run()
	if err != nil {
		return err
	}

	return hook.Run(*c, upgradeSpec, hook.FinishUpgrade...)
}

func upgradeUki(sourceImageURL string, dirs []string, upgradeEntry string, strictValidations bool, allowInsecureRegistries bool, dryRun bool) error {
	c, err := getConfig(sourceImageURL, dirs, upgradeEntry, strictValidations, allowInsecureRegistries)
	if err != nil {
		return err
	}
	if hasCloudConfigExcludedPaths(c) {
		c.Logger.Warnf("upgrade.excluded-paths is ignored on Trusted Boot nodes: the upgrade replaces the EFI image as a whole")
	}
	utils.SetEnv(c.Env)

	err = config.CheckConfigForUsers(c)
	if err != nil {
		return err
	}

	// Load the upgrade Config from the system
	upgradeSpec, err := config.ReadUkiUpgradeSpecFromConfig(c)
	if err != nil {
		return err
	}

	err = upgradeSpec.Sanitize()
	if err != nil {
		return err
	}

	if dryRun {
		writeUkiUpgradeSummary(os.Stdout, upgradeSpec)
		return nil
	}

	upgradeAction := uki.NewUpgradeAction(c, upgradeSpec)

	err = upgradeAction.Run()
	if err != nil {
		return err
	}

	return hook.Run(*c, upgradeSpec, hook.FinishUpgrade...)
}

// checkUkiExcludes refuses --exclude-path on a Trusted Boot node, where the
// upgrade installs a single EFI image and there is no file tree to exclude from.
func checkUkiExcludes(uki bool, excludes []string) error {
	if uki && len(excludes) > 0 {
		return fmt.Errorf("--exclude-path is not supported on Trusted Boot nodes: the upgrade replaces the EFI image as a whole")
	}
	return nil
}

// hasCloudConfigExcludedPaths reports whether upgrade.excluded-paths is set to
// a non-empty value in the loaded configuration.
func hasCloudConfigExcludedPaths(c *sdkConfig.Config) bool {
	upgradeVal, ok := c.Collector.Values["upgrade"].(collector.ConfigValues)
	if !ok {
		return false
	}
	switch paths := upgradeVal["excluded-paths"].(type) {
	case []interface{}:
		return len(paths) > 0
	case []string:
		return len(paths) > 0
	case string:
		return paths != ""
	}
	return false
}

func getConfig(sourceImageURL string, dirs []string, upgradeEntry string, strictValidations bool, allowInsecureRegistries bool, excludes ...string) (*sdkConfig.Config, error) {
	cliConf, err := generateUpgradeConfForCLIArgs(sourceImageURL, upgradeEntry, allowInsecureRegistries, excludes...)
	if err != nil {
		return nil, err
	}

	c, err := config.Scan(collector.Directories(dirs...),
		collector.Readers(strings.NewReader(cliConf)),
		collector.StrictValidation(strictValidations))
	if err != nil {
		return nil, err
	}
	return c, err

}

func allReleases(registry string) (versioneer.TagList, error) {
	artifact, err := versioneer.NewArtifactFromOSRelease()
	if err != nil {
		return versioneer.TagList{}, err
	}

	tagList, err := artifact.TagList(registry)
	if err != nil {
		return tagList, err
	}

	return tagList.OtherAnyVersion().RSorted(), nil
}

// newerReleases lists the releases a node can upgrade to. It uses
// NewerAllVersions rather than NewerAnyVersion so that a newer Kairos version
// built against an older Kubernetes version is left out: Kubernetes does not
// support downgrades, so those tags are not upgrade candidates
// (kairos-io/kairos#3382). `list-releases --all` still shows every other tag.
func newerReleases(registry string) (versioneer.TagList, error) {
	artifact, err := versioneer.NewArtifactFromOSRelease()
	if err != nil {
		return versioneer.TagList{}, err
	}

	tagList, err := artifact.TagList(registry)
	if err != nil {
		return tagList, err
	}
	return tagList.NewerAllVersions().RSorted(), nil
}

// generateUpgradeConfForCLIArgs creates a kairos configuration for `--source` and `--recovery` and `--excluded-paths`
// command line arguments. It will be added to the rest of the configurations.
func generateUpgradeConfForCLIArgs(source, upgradeEntry string, allowInsecureRegistries bool, excludes ...string) (string, error) {
	upgradeConfig := ExtraConfigUpgrade{P2PSource: UpgradeP2PFlags}

	upgradeConfig.Upgrade.Entry = upgradeEntry
	upgradeConfig.Upgrade.AllowInsecureRegistries = allowInsecureRegistries

	// Set uri both for active and recovery because we don't know what we are
	// actually upgrading. The "upgradeRecovery" is just the command line argument.
	// The user might have set it to "true" in the kairos config. Since we don't
	// have access to that yet, we just set both uri values which shouldn't matter
	// anyway, the right one will be used later in the process.
	if source != "" {
		upgradeConfig.Upgrade.RecoverySystem.Source = source
		upgradeConfig.Upgrade.System.Source = source
	}
	if len(excludes) > 0 {
		upgradeConfig.Upgrade.ExcludedPaths = excludes
	}

	d, err := json.Marshal(upgradeConfig)
	return string(d), err
}

// ExtraConfigUpgrade is the struct that holds the upgrade options that come from flags and events
type ExtraConfigUpgrade struct {
	Upgrade struct {
		Entry          string `json:"entry,omitempty"`
		RecoverySystem struct {
			Source string `json:"source,omitempty"`
		} `json:"recovery-system,omitempty"`
		System struct {
			Source string `json:"source,omitempty"`
		} `json:"system,omitempty"`
		ExcludedPaths           []string `json:"excluded-paths,omitempty"`
		AllowInsecureRegistries bool     `json:"allow-insecure-registries,omitempty"`
	} `json:"upgrade,omitempty"`
	// P2PSource carries the (experimental) --p2p-* flags, it is merged under
	// the p2p-source block of the cloud-config files.
	P2PSource *ExtraConfigP2PSource `json:"p2p-source,omitempty"`
}

// UpgradeP2PFlags holds the (experimental) --p2p-* flags of `upgrade`, set by the command.
var UpgradeP2PFlags *ExtraConfigP2PSource

// ExtraConfigP2PSource is the p2p-source block built from command line flags.
type ExtraConfigP2PSource struct {
	Experimental bool     `json:"experimental,omitempty"`
	Bind         string   `json:"bind,omitempty"`
	Port         int      `json:"port,omitempty"`
	Allow        []string `json:"allow,omitempty"`
	Insecure     bool     `json:"insecure,omitempty"`
}
