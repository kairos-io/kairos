package schema

import (
	jsonschemago "github.com/swaggest/jsonschema-go"
)

// InstallSchema represents the install block in the Kairos configuration. It is used to drive automatic installations without user interaction.
type InstallSchema struct {
	_                   struct{}          `title:"Kairos Schema: Install block" description:"The install block is to drive automatic installations without user interaction."`
	Auto                bool              `json:"auto,omitempty" description:"Set to true when installing without Pairing"`
	BindMounts          []string          `json:"bind_mounts,omitempty"`
	Bundles             []BundleSchema    `json:"bundles,omitempty" description:"Add bundles in runtime"`
	NoFormat            bool              `json:"no-format,omitempty" description:"Skip formatting the partitions and reuse the existing layout"`
	NoFormatDeprecated  bool              `json:"no_format,omitempty" deprecated:"true" description:"Deprecated and ignored: it was never read by the installer. Use no-format instead"`
	Device              string            `json:"device,omitempty" pattern:"^(auto|/dev/.+|script://.+)$" description:"Device for automated installs" examples:"[\"auto\",\"/dev/sda\",\"script:///usr/local/bin/pick-disk.sh\"]"`
	EphemeralMounts     []string          `json:"ephemeral_mounts,omitempty"`
	EncryptedPartitions []string          `json:"encrypted_partitions,omitempty"`
	Env                 []interface{}     `json:"env,omitempty"`
	Extensions          []ExtensionSchema `json:"extensions,omitempty" description:"System extensions to install onto the node."`
	GrubOptionsSchema   `json:"grub_options,omitempty"`
	SelinuxOptions      `json:"selinux,omitempty"`
	Source              string `json:"source,omitempty" description:"Container image to install the system from, e.g. oci://quay.io/kairos/opensuse:latest. This is the key the installer reads."`
	ImageDeprecated     string `json:"image,omitempty" deprecated:"true" description:"Deprecated and ignored: it was never read by the installer. Use source instead"`
	NoUsers             bool   `json:"nousers,omitempty" description:"Skip the check that the config declares at least one administrative user. Intended for images that provision users by other means."`
	PowerManagement
	Partitions      ElementalPartitions `json:"partitions,omitempty"`
	GrubDefEntry    string              `json:"grub-entry-name,omitempty"`
	ExtraPartitions []*ExtraPartition   `json:"extra-partitions,omitempty" description:"Extra partitions to create on the install device, after the Kairos ones"`
	Force           bool                `json:"force,omitempty"`
	ExtraDirsRootfs []string            `json:"extra-dirs-rootfs,omitempty"`
	SSHHardening    bool                `json:"ssh_hardening,omitempty" description:"Enforce the DevSec ssh-baseline auth-mode controls on the installed system (PasswordAuthentication no, AuthenticationMethods publickey, ChallengeResponseAuthentication no). Requires at least one user with ssh_authorized_keys; a password on the same user is unusable and flagged as a warning."`
	OEMFiles        []OEMFileSchema     `json:"oem_files,omitempty" description:"Cloud-config files to write into the OEM partition of the installed system, which it reads as /oem, so they are applied on its first boot. The install fails if the target has no mounted OEM partition."`
	Active          Image               `json:"system,omitempty"`
	Recovery        Image               `json:"recovery-system,omitempty"`
	Passive         Image               `json:"passive,omitempty"`
	// Keys below are decoded into InstallSpec and InstallUkiSpec by
	// unmarshallFullSpec(cfg, "install", spec), not into types/config.Config.
	Firmware                string              `json:"firmware,omitempty" enum:"[\"efi\",\"bios\"]" description:"Firmware to install for. Defaults to what the installing machine reports, so set it only to install for a machine other than the one running the installer"`
	PartTable               string              `json:"part-table,omitempty" enum:"[\"gpt\"]" description:"Partition table to write. Only gpt is supported, for both efi and bios firmware"`
	CloudInit               []string            `json:"cloud-init,omitempty" description:"Extra cloud-config files to copy onto the installed system, on top of the config that drove the install. Each entry is one file, given as a path or as a URL to download. A directory is not copied"`
	Iso                     string              `json:"iso,omitempty" description:"URL or path of an ISO to install from, instead of the running installation medium"`
	Tty                     string              `json:"tty,omitempty" description:"Console the installed system gets a getty on, in addition to the default one" examples:"[\"ttyS0\",\"tty1\"]"`
	SkipEntries             []string            `json:"skip-entries,omitempty" description:"Trusted Boot only: boot entries to leave out of the installed system. Added to the entries Kairos skips by default"`
	AllowInsecureRegistries bool                `json:"allow-insecure-registries,omitempty" description:"Pull the install image from a registry served over plain HTTP or presenting an untrusted certificate"`
	RegistryAuth            *RegistryAuthSchema `json:"registry-auth,omitempty" nullable:"true" description:"Explicit credentials for this operation. Credentials may be persisted in the copied cloud-config."`
	SSHSource               *SSHSourceSchema    `json:"ssh-source,omitempty" nullable:"true" description:"How to authenticate to the node an ssh:// source points to. Overrides the root ssh-source block key by key."`
}

// SSHSourceSchema tells how to authenticate when a system image is fetched from
// another node with an ssh://[user@]host[:port][/path] source. A block at the
// root applies to install, upgrade and reset, a block inside one of them
// overrides it key by key. It only names files, a private key is never accepted
// inline. Host keys are always checked.
type SSHSourceSchema struct {
	User                string   `json:"user,omitempty" description:"Account to connect with when the source names none. Defaults to the user running the agent."`
	IdentityFile        string   `json:"identity-file,omitempty" description:"Path to the private key this node authenticates with. Must not be readable by other users. Without it ssh uses its own configuration and agent."`
	KnownHostsFile      string   `json:"known-hosts-file,omitempty" description:"Path to a known_hosts file with the host key of the serving node. Without it and without host-key-fingerprints the known_hosts files of the user running the agent apply."`
	HostKeyFingerprints []string `json:"host-key-fingerprints,omitempty" description:"Accepted host key fingerprints of the serving node, as printed by ssh-keygen -lf." examples:"[\"SHA256:Zq3m...\"]"`
}

var _ jsonschemago.Preparer = InstallSchema{}

// PrepareJSONSchema closes the block to keys it does not declare.
//
// kairos-io/kairos#5833 is the cost of leaving it open: a config written from
// an old doc set install.encryption, which nothing reads, validated clean, and
// installed its partitions unencrypted. The readers decode the keys they know
// and drop the rest without a word, so the schema is the only place that can
// name a key that does nothing.
//
// Closing the block is safe because the list above is the whole of what the
// block's readers honour, and agent/pkg/config/schema_blocks_test.go keeps it
// that way. The readers are sdk/types/install.Install, through
// sdk/types/config.Config; InstallSpec and InstallUkiSpec, through
// unmarshallFullSpec(cfg, "install", spec); readRegistryOptions, for
// registry-auth; and the kcrypt encrypt-on-boot policy, which reads
// encrypted_partitions, a key Install already declares. no_format and image
// stay declared: they are read by nothing, and warnDeprecatedKeys names the
// key to use instead, which says more than an unknown key would.
//
// reboot and poweroff are declared again here, as plain booleans. They come
// from PowerManagement's oneOf branches, and additionalProperties only counts
// the properties of the schema it is on, so without them both keys would be
// refused. The branches still refuse setting both.
func (InstallSchema) PrepareJSONSchema(schema *jsonschemago.Schema) error {
	for key, description := range map[string]string{
		"reboot":   "Reboot after installation",
		"poweroff": "Power off after installation",
	} {
		property := (&jsonschemago.Schema{}).WithType(jsonschemago.Boolean.Type()).WithDescription(description)
		schema.WithPropertiesItem(key, property.ToSchemaOrBool())
	}
	schema.WithAdditionalProperties(*(&jsonschemago.SchemaOrBool{}).WithTypeBoolean(false))

	return nil
}

// RegistryAuthSchema describes one explicit registry credential form. Exactly
// one form is accepted by the agent at runtime.
type RegistryAuthSchema struct {
	File          string `json:"file,omitempty" description:"Path to a YAML credential object available before the operation starts. Cannot be combined with inline credentials."`
	Username      string `json:"username,omitempty" description:"Registry username. Must be provided with password."`
	Password      string `json:"password,omitempty" description:"Registry password."`
	Auth          string `json:"auth,omitempty" description:"Base64 encoded username:password."`
	IdentityToken string `json:"identity-token,omitempty" description:"Registry identity token."`
	RegistryToken string `json:"registry-token,omitempty" description:"Registry bearer token."`
}

// OEMFileSchema represents one entry of the install.oem_files block. The file
// lands as <name>.yaml, so name has to be a plain file name.
type OEMFileSchema struct {
	Name    string `json:"name,omitempty" required:"true" pattern:"^[^/]+$" description:"File name, without the yaml extension" examples:"[\"foo\"]"`
	Content string `json:"content,omitempty" required:"true" description:"Content of the file, a cloud-config document"`
}

// Image describes one of the install block's image slots (system,
// recovery-system, passive). Mirrors sdk/types/images.Image, which is what the
// runtime decodes these into: there, URI is marked "deprecated, use Source
// instead", so `source` is the key to offer and `uri` the one to retire.
type Image struct {
	Size          uint   `json:"size,omitempty"`
	Source        string `json:"source,omitempty" description:"Image to install this slot from, e.g. oci://quay.io/kairos/opensuse:latest. ssh://user@host/active copies the image of another Kairos node, see ssh-source. p2p://peer/active fetches the image from other Kairos nodes (EXPERIMENTAL), see p2p-source"`
	URIDeprecated string `json:"uri,omitempty" deprecated:"true" description:"Deprecated: use source instead. Still honoured on system, recovery-system and passive"`
}

type Partition struct {
	Name string `json:"name,omitempty"`
	Size uint   `json:"size,omitempty"`
	FS   string `json:"fs,omitempty"`
}

// ExtraPartition is one entry of install.extra-partitions. It is a separate
// type from Partition because the extra partitions are the only ones whose
// filesystem label comes from the config: SetDefaultLabels overwrites the
// label of oem, state, recovery and persistent with the constant an installed
// system looks itself up by.
type ExtraPartition struct {
	Name  string `json:"name" required:"true" description:"GPT partition name. The installer looks the device up at /dev/disk/by-partlabel/<name> to format it"`
	Size  uint   `json:"size,omitempty" description:"Size in MiB. 0, which is also the default, means take whatever is left on the disk, so at most one extra partition can omit it"`
	FS    string `json:"fs,omitempty" description:"Filesystem to create, e.g. ext4. Use \"-\", \"none\" or \"noformat\" to partition the disk but leave the partition unformatted"`
	Label string `json:"label,omitempty" description:"Filesystem label to give the partition. Also what the partition UUID is derived from, so two extra partitions that share a label share a PARTUUID"`
}

// EFIPartition is install.partitions.efi. Only the size is read: the name,
// filesystem and label of the ESP are fixed by SetFirmwarePartitions, because
// the bootloader and the installed system find it by them.
type EFIPartition struct {
	Size uint `json:"size,omitempty" description:"Size of the EFI system partition in MiB. Defaults to 64. Platforms that stage a firmware capsule on the ESP, such as Jetson Thor, need a larger one"`
}

type ElementalPartitions struct {
	EFI        *EFIPartition `json:"efi,omitempty"`
	OEM        *Partition    `json:"oem,omitempty"`
	Recovery   *Partition    `json:"recovery,omitempty"`
	State      *Partition    `json:"state,omitempty"`
	Persistent *Partition    `json:"persistent,omitempty"`
}

// BundleSchema represents the bundle block which can be used in different places of the Kairos configuration. It is used to reference a bundle and its confguration.
type BundleSchema struct {
	DB         string   `json:"db_path,omitempty"`
	LocalFile  bool     `json:"local_file,omitempty"`
	Repository string   `json:"repository,omitempty"`
	Rootfs     string   `json:"rootfs_path,omitempty"`
	Targets    []string `json:"targets,omitempty"`
}

// GrubOptionsSchema represents the grub options block which can be used in different places of the Kairos configuration. It is used to configure grub.
type GrubOptionsSchema struct {
	DefaultFallback      string `json:"default_fallback,omitempty" description:"Sets default fallback logic"`
	DefaultMenuEntry     string `json:"default_menu_entry,omitempty" description:"Change GRUB menu entry"`
	ExtraActiveCmdline   string `json:"extra_active_cmdline,omitempty" description:"Additional Kernel option cmdline to apply just for active"`
	ExtraCmdline         string `json:"extra_cmdline,omitempty" description:"Additional Kernel option cmdline to apply"`
	ExtraPassiveCmdline  string `json:"extra_passive_cmdline,omitempty" description:"Additional Kernel option cmdline to apply just for passive"`
	ExtraRecoveryCmdline string `json:"extra_recovery_cmdline,omitempty" description:"Set additional boot commands when booting into recovery"`
	NextEntry            string `json:"next_entry,omitempty" description:"Set the next reboot entry."`
	SavedEntry           string `json:"saved_entry,omitempty" description:"Set the default boot entry."`
}

// SelinuxOptions controls SELinux on the installed system (RHEL and SUSE
// families). When enabled, the system boots with selinux=1
// and the kairos-selinux-relabel unit runs on every non-recovery boot.
//
// Trusted Boot is supported as well, with one difference: the UKI cmdline is
// signed when the image is built, so AuroraBoot reads these options from the
// cloud-config passed to "auroraboot build-uki" rather than from the one the
// node boots with.
type SelinuxOptions struct {
	Enabled bool   `json:"enabled,omitempty" description:"Install SELinux packages and boot with SELinux active (RHEL and SUSE families, incl. openSUSE Tumbleweed). On Trusted Boot the cmdline is signed at build time, so this is read from the cloud-config given to 'auroraboot build-uki', not from the one the node boots with"`
	Mode    string `json:"mode,omitempty" enum:"[\"enforcing\",\"permissive\"]" description:"SELinux mode: enforcing or permissive (default permissive). Enforcing is applied after the post-boot relabel, not from early boot"`
}

// PowerManagement is a meta structure to hold the different rules for managing power, which are not compatible between each other.
type PowerManagement struct{}

// NoPowerManagement is a meta structure used when the user does not define any power management options or when the user does not want to reboot or poweroff the machine.
type NoPowerManagement struct {
	Reboot   bool `json:"reboot,omitempty" const:"false" default:"false" description:"Reboot after installation"`
	Poweroff bool `json:"poweroff,omitempty" const:"false" default:"false" description:"Power off after installation"`
}

// RebootOnly is a meta structure used to enforce that when the reboot option is set, the poweroff option is not set.
type RebootOnly struct {
	Reboot   bool `json:"reboot,omitempty" const:"true" default:"false" required:"true" description:"Reboot after installation"`
	Poweroff bool `json:"poweroff,omitempty" const:"false" default:"false" description:"Power off after installation"`
}

// PowerOffOnly is a meta structure used to enforce that when the poweroff option is set, the reboot option is not set.
type PowerOffOnly struct {
	Reboot   bool `json:"reboot,omitempty" const:"false" default:"false" description:"Reboot after installation"`
	Poweroff bool `json:"poweroff,omitempty" const:"true" default:"false" required:"true" description:"Power off after installation"`
}

var _ jsonschemago.OneOfExposer = PowerManagement{}

// The OneOfModel interface is only needed for the tests that check the new schema contain all needed fields
// it can be removed once the new schema is the single source of truth.
type OneOfModel interface {
	JSONSchemaOneOf() []interface{}
}

// JSONSchemaOneOf defines that different which are the different valid power management rules and states that one and only one of them needs to be validated for the entire schema to be valid.
func (PowerManagement) JSONSchemaOneOf() []interface{} {
	return []interface{}{
		NoPowerManagement{}, RebootOnly{}, PowerOffOnly{},
	}
}

var _ jsonschemago.Preparer = SSHSourceSchema{}

// PrepareJSONSchema closes the block to keys it does not declare. A typo here
// would otherwise look like a working setting, and the agent refuses
// unknown keys at runtime, so the schema should say so first.
func (SSHSourceSchema) PrepareJSONSchema(schema *jsonschemago.Schema) error {
	schema.WithAdditionalProperties(*(&jsonschemago.SchemaOrBool{}).WithTypeBoolean(false))

	return nil
}
