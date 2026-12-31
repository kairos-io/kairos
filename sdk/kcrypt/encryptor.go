package kcrypt

import (
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/gofrs/uuid"
	"github.com/kairos-io/kairos/v4/sdk/collector"
	"github.com/kairos-io/kairos/v4/sdk/kcrypt/bus"
	"github.com/kairos-io/kairos/v4/sdk/kcrypt/lookup"
	"github.com/kairos-io/kairos/v4/sdk/retry"
	"github.com/kairos-io/kairos/v4/sdk/state"
	sdkLogger "github.com/kairos-io/kairos/v4/sdk/types/logger"
	"github.com/kairos-io/kairos/v4/sdk/types/partitions"
	"github.com/kairos-io/kairos/v4/sdk/utils"
	"github.com/mudler/go-pluggable"
)

// unlockPartitionAttempts and unlockPartitionBackoffUnit are shared by all
// three PartitionEncryptor implementations' unlockPartition: up to 10 tries,
// linear backoff of attempt-index seconds (0s, 1s, 2s, ... up to 9s) between
// them.
const (
	unlockPartitionAttempts    = 10
	unlockPartitionBackoffUnit = 1 * time.Second
)

// PartitionEncryptor defines the interface for encrypting and decrypting partitions.
type PartitionEncryptor interface {
	Encrypt(partitions []string) error
	Unlock(partitions []string) error
	Name() string
	Validate() error
}

// RemoteKMSEncryptor encrypts partitions using a remote KMS (kcrypt-challenger).
type RemoteKMSEncryptor struct {
	logger       sdkLogger.KairosLogger
	kcryptConfig *bus.KcryptConfig
}

func (e *RemoteKMSEncryptor) Encrypt(partitions []string) error {
	e.logger.Logger.Info().Str("method", e.Name()).Strs("partitions", partitions).Msg("Encrypting partitions")

	for _, partition := range partitions {
		e.logger.Logger.Info().Str("partition", partition).Msg("Encrypting partition")

		_, err := e.luksify(partition)
		if err != nil {
			return fmt.Errorf("failed to encrypt partition %s: %w", partition, err)
		}

		e.logger.Logger.Info().Str("partition", partition).Msg("Successfully encrypted partition")
	}

	return nil
}

func (e *RemoteKMSEncryptor) Unlock(partitions []string) error {
	e.logger.Logger.Info().Str("method", e.Name()).Strs("partitions", partitions).Msg("Unlocking encrypted partitions")

	// Unlock each partition and wait for it to be ready
	for _, partitionLabel := range partitions {
		if err := e.unlockPartition(partitionLabel); err != nil {
			return fmt.Errorf("failed to unlock partition %s: %w", partitionLabel, err)
		}
	}

	e.logger.Logger.Info().Msg("All partitions unlocked successfully")
	return nil
}

func (e *RemoteKMSEncryptor) unlockPartition(partitionLabel string) error {
	attempt := 0
	err := retry.Do(func() error {
		if attempt > 0 {
			e.logger.Logger.Info().
				Str("partition", partitionLabel).
				Int("attempt", attempt).
				Msg("Retrying unlock")
		}
		attempt++

		// Find partition information
		info, err := findPartitionByLabel(partitionLabel)
		if err != nil {
			e.logger.Logger.Debug().
				Str("partition", partitionLabel).
				Err(err).
				Msg("Failed to find partition, will retry")
			return err
		}

		// If partition is already unlocked, we're done
		if !partitionLocked(info) {
			return nil
		}

		e.logger.Logger.Debug().Msg("partition name: " + info.Name)

		// Get passphrase from remote KMS
		pass, err := e.getPasswordFromChallenger(info)
		if err != nil {
			err = fmt.Errorf("failed to get password: %w", err)
			e.logger.Logger.Warn().
				Str("partition", partitionLabel).
				Err(err).
				Msg("Failed to get password, will retry")
			return err
		}

		err = luksUnlock(info.Path, info.Name, pass, &e.logger)
		if err != nil {
			err = fmt.Errorf("unlock failed: %w", err)
			e.logger.Logger.Warn().
				Str("partition", partitionLabel).
				Err(err).
				Msg("Unlock failed, will retry")
			return err
		}

		// Verify the mapper device the unlock should have created is there. The
		// filesystem label stays on the LUKS container, so a lookup by label
		// answers the same before and after the unlock and cannot verify it.
		if !partitionLocked(info) {
			e.logger.Logger.Info().
				Str("partition", partitionLabel).
				Msg("Partition unlocked and verified")
			return nil
		}

		return fmt.Errorf("unlock reported success but %s was not created", lookup.MapperPath(info))
	}, retry.Config{Attempts: unlockPartitionAttempts, Delay: retry.Linear(unlockPartitionBackoffUnit, 0)})

	if err != nil {
		return fmt.Errorf("failed after %d attempts: %w", unlockPartitionAttempts, err)
	}
	return nil
}

func (e *RemoteKMSEncryptor) Name() string {
	return "Remote KMS"
}

func (e *RemoteKMSEncryptor) Validate() error {
	// No special validation needed for remote KMS
	// The actual connection will be validated when encrypting
	return nil
}

// luksify Take a part label, and recreates it with LUKS. IT OVERWRITES DATA!.
// On success, it returns a machine parseable string with the partition information
// (label:name:uuid) so that it can be stored by the caller for later use.
// This is because the label of the encrypted partition is not accessible unless
// the partition is decrypted first and the uuid changed after encryption so
// any stored information needs to be updated (by the caller).
func (e *RemoteKMSEncryptor) luksify(label string, argsCreate ...string) (string, error) {
	var pass string

	// Only settle (no trigger) - we haven't made device changes yet, just need pending events to complete
	e.logger.Logger.Info().Msg("Waiting for udevadm to settle before finding partition")
	if err := UdevAdmSettle(&e.logger, udevTimeout); err != nil {
		return "", err
	}

	e.logger.Logger.Info().Str("label", label).Msg("Finding partition")
	info, err := findPartitionByLabel(label)
	if err != nil {
		e.logger.Err(err).Msg("find partition")
		return "", err
	}

	// Compute the outer LUKS label now and send THAT to the challenger, not
	// the raw partition label ghw currently reports. This function will write
	// outerLabel on the LUKS header a few lines down (via --label in
	// extraArgs); on the next boot the SDK's unlock path reads that same
	// label off the header and sends it on the wire. If we sent the raw
	// partition label here instead, TOFU would key the secret by the raw
	// name at encrypt time and by the outer name at unlock time, and every
	// unlock would fail with "passphrase does not match". See
	// kairos-io/kairos#4403.
	outerLabel := lookup.OuterLUKSLabel(label)
	info.FilesystemLabel = outerLabel

	e.logger.Logger.Info().Str("partition", outerLabel).Msg("Getting password from kcrypt-challenger")
	pass, err = e.getPasswordFromChallenger(info)
	if err != nil {
		e.logger.Err(err).Msg("get password")
		return "", err
	}

	// Log that we received a passphrase (without revealing it)
	e.logger.Logger.Info().
		Str("partition", outerLabel).
		Int("passphrase_length", len(pass)).
		Msg("ENCRYPTION: Received passphrase from kcrypt-challenger")

	mapper := lookup.MapperPath(info)
	device := info.Path

	extraArgs := []string{"--uuid", uuid.NewV5(uuid.NamespaceURL, label).String()}
	extraArgs = append(extraArgs, "--label", outerLabel)
	extraArgs = append(extraArgs, argsCreate...)

	// Unmount the device if it's mounted before attempting to encrypt it
	e.logger.Logger.Info().Str("device", device).Msg("Checking if device is mounted")
	if err := unmountIfMounted(device, e.logger); err != nil {
		e.logger.Err(err).Msg("unmount device")
		return "", err
	}

	e.logger.Logger.Info().Str("device", device).Msg("Creating LUKS container")
	if err := createLuks(device, pass, extraArgs...); err != nil {
		e.logger.Err(err).Msg("create luks")
		return "", err
	}

	e.logger.Logger.Info().Str("device", device).Str("label", label).Msg("Formatting LUKS container")
	err = formatLuks(device, info.Name, mapper, label, pass, e.logger)
	if err != nil {
		e.logger.Err(err).Msg("format luks")
		return "", err
	}

	e.logger.Logger.Info().Str("label", label).Msg("Partition encryption completed")
	return fmt.Sprintf("%s:%s:%s", info.FilesystemLabel, info.Name, info.UUID), nil
}

// getPasswordFromChallenger gets the password for a types.Partition using KcryptConfig.
// It constructs the DiscoveryPasswordPayload internally for communication with the plugin.
func (e *RemoteKMSEncryptor) getPasswordFromChallenger(b *partitions.Partition) (password string, err error) {
	// Get a logger for debugging
	log := sdkLogger.NewKairosLogger("kcrypt-getPassword", "info", false)
	defer log.Close()

	log.Logger.Info().
		Str("partition_name", b.Name).
		Str("partition_label", b.FilesystemLabel).
		Str("partition_uuid", b.UUID).
		Msg("Requesting password for partition")

	bus.Reload()

	bus.Manager.Response(bus.EventDiscoveryPassword, func(_ *pluggable.Plugin, r *pluggable.EventResponse) {
		password = r.Data
		if r.Errored() {
			err = fmt.Errorf("failed discovery: %s", r.Error)
			log.Logger.Error().Err(err).Msg("Plugin returned error")
		} else {
			log.Logger.Info().
				Int("password_length", len(password)).
				Str("partition", b.Name).
				Msg("DECRYPTION: Received password from plugin")
		}
	})

	// Use kcryptConfig from the encryptor, scanning if not provided
	kcryptConfig := e.kcryptConfig
	if kcryptConfig == nil {
		kcryptConfig = ScanKcryptConfig(e.logger)
	}

	// Construct DiscoveryPasswordPayload from KcryptConfig + partition
	// This is where we create the payload that will be sent to kcrypt-challenger
	var payload bus.DiscoveryPasswordPayload
	payload.Partition = b
	if kcryptConfig != nil {
		payload.ChallengerServer = kcryptConfig.ChallengerServer
		payload.MDNS = kcryptConfig.MDNS
		log.Logger.Info().
			Str("challenger_server", payload.ChallengerServer).
			Msg("Using provided kcrypt config")
	} else {
		log.Logger.Info().Msg("No kcrypt config provided, using local encryption")
	}

	_, err = bus.Manager.Publish(bus.EventDiscoveryPassword, payload)
	if err != nil {
		log.Logger.Error().Err(err).Msg("Failed to publish event to bus")
		return password, err
	}

	if password == "" {
		log.Logger.Error().Msg("Received empty password from plugin")
		return password, fmt.Errorf("received empty password")
	}

	log.Logger.Info().Msg("Password retrieval successful")
	return
}

// TPMWithPCREncryptor encrypts partitions using TPM with PCR policy (UKI mode).
type TPMWithPCREncryptor struct {
	logger         sdkLogger.KairosLogger
	bindPublicPCRs []string
	bindPCRs       []string
	// bindingErr is set when the PCR bindings in the configuration could not be
	// read. Only Encrypt consumes the bindings, so the error waits here until a
	// partition is about to be enrolled rather than failing the unlock paths
	// that build this encryptor on every boot.
	bindingErr error
}

func (e *TPMWithPCREncryptor) Encrypt(partitions []string) error {
	if e.bindingErr != nil {
		return e.bindingErr
	}

	e.logger.Logger.Info().Str("method", e.Name()).Strs("partitions", partitions).Msg("Encrypting partitions")

	for _, partition := range partitions {
		e.logger.Logger.Info().Str("partition", partition).Msg("Encrypting partition")

		err := luksifyMeasurements(partition, e.bindPublicPCRs, e.bindPCRs, e.logger)
		if err != nil {
			return fmt.Errorf("failed to encrypt partition %s: %w", partition, err)
		}

		e.logger.Logger.Info().Str("partition", partition).Msg("Successfully encrypted partition")
	}

	return nil
}

func (e *TPMWithPCREncryptor) Unlock(partitions []string) error {
	e.logger.Logger.Info().Str("method", e.Name()).Strs("partitions", partitions).Msg("Unlocking encrypted partitions")

	// TPM with PCR uses TPM-based unlock with systemd
	_ = os.Setenv("SYSTEMD_LOG_LEVEL", "debug")
	defer os.Unsetenv("SYSTEMD_LOG_LEVEL")

	// Unlock each partition and wait for it to be ready
	for _, partitionLabel := range partitions {
		if err := e.unlockPartition(partitionLabel); err != nil {
			return fmt.Errorf("failed to unlock partition %s: %w", partitionLabel, err)
		}
	}

	e.logger.Logger.Info().Msg("All partitions unlocked successfully")
	return nil
}

func (e *TPMWithPCREncryptor) unlockPartition(partitionLabel string) error {
	attempt := 0
	err := retry.Do(func() error {
		if attempt > 0 {
			e.logger.Logger.Info().
				Str("partition", partitionLabel).
				Int("attempt", attempt).
				Msg("Retrying unlock")
		}
		attempt++

		// Find partition information
		info, err := findPartitionByLabel(partitionLabel)
		if err != nil {
			e.logger.Logger.Debug().
				Str("partition", partitionLabel).
				Err(err).
				Msg("Failed to find partition, will retry")
			return err
		}

		// If partition is already unlocked, we're done
		if !partitionLocked(info) {
			return nil
		}

		// Attempt to unlock with TPM. headless=1: when the TPM cannot unseal
		// and the container also has a passphrase keyslot (a recovery
		// passphrase), systemd-cryptsetup would otherwise ask for it through
		// a password agent. On a UKI boot there is none, so it waited
		// forever and kcrypt.passphrase_fallback never got its turn.
		out, err := utils.SH(fmt.Sprintf("/usr/lib/systemd/systemd-cryptsetup attach %s %s - tpm2-device=auto,headless=1", info.Name, info.Path))
		if err != nil {
			err = fmt.Errorf("TPM unlock failed: %w (output: %s)", err, out)
			e.logger.Logger.Warn().
				Str("partition", partitionLabel).
				Err(err).
				Msg("TPM unlock failed, will retry")
			return err
		}

		// Verify the mapper device the unlock should have created is there. The
		// filesystem label stays on the LUKS container, so a lookup by label
		// answers the same before and after the unlock and cannot verify it.
		if !partitionLocked(info) {
			e.logger.Logger.Info().
				Str("partition", partitionLabel).
				Msg("Partition unlocked and verified")
			return nil
		}

		return fmt.Errorf("unlock reported success but %s was not created", lookup.MapperPath(info))
	}, retry.Config{Attempts: unlockPartitionAttempts, Delay: retry.Linear(unlockPartitionBackoffUnit, 0)})

	if err != nil {
		return fmt.Errorf("failed after %d attempts: %w", unlockPartitionAttempts, err)
	}
	return nil
}

func (e *TPMWithPCREncryptor) Name() string {
	return "TPM with PCR policy"
}

func (e *TPMWithPCREncryptor) Validate() error {
	// Validate systemd version (need >= 252 for systemd-cryptenroll)
	if err := validateSystemdVersion(e.logger, 252); err != nil {
		return err
	}

	// Validate TPM 2.0 device exists
	if err := validateTPMDevice(e.logger); err != nil {
		return err
	}

	return nil
}

// LocalTPMNVEncryptor encrypts partitions using local TPM NV passphrase storage.
type LocalTPMNVEncryptor struct {
	logger       sdkLogger.KairosLogger
	kcryptConfig *bus.KcryptConfig
}

func (e *LocalTPMNVEncryptor) Encrypt(partitions []string) error {
	e.logger.Logger.Info().Str("method", e.Name()).Strs("partitions", partitions).Msg("Encrypting partitions")

	// Extract TPM configuration
	nvIndex := DefaultLocalPassphraseNVIndex
	cIndex := ""
	tpmDevice := ""

	if e.kcryptConfig != nil {
		if e.kcryptConfig.NVIndex != "" {
			nvIndex = e.kcryptConfig.NVIndex
		}
		cIndex = e.kcryptConfig.CIndex
		tpmDevice = e.kcryptConfig.TPMDevice
	}

	for _, partition := range partitions {
		e.logger.Logger.Info().Str("partition", partition).Msg("Encrypting partition")

		_, err := encryptWithLocalTPMPassphrase(partition, nvIndex, cIndex, tpmDevice, e.logger)
		if err != nil {
			return fmt.Errorf("failed to encrypt partition %s: %w", partition, err)
		}

		e.logger.Logger.Info().Str("partition", partition).Msg("Successfully encrypted partition")
	}

	return nil
}

func (e *LocalTPMNVEncryptor) Unlock(partitions []string) error {
	e.logger.Logger.Info().Str("method", e.Name()).Strs("partitions", partitions).Msg("Unlocking encrypted partitions")

	// Unlock each partition and wait for it to be ready
	for _, partitionLabel := range partitions {
		if err := e.unlockPartition(partitionLabel); err != nil {
			return fmt.Errorf("failed to unlock partition %s: %w", partitionLabel, err)
		}
	}

	e.logger.Logger.Info().Msg("All partitions unlocked successfully")
	return nil
}

func (e *LocalTPMNVEncryptor) unlockPartition(partitionLabel string) error {
	attempt := 0
	err := retry.Do(func() error {
		if attempt > 0 {
			e.logger.Logger.Info().
				Str("partition", partitionLabel).
				Int("attempt", attempt).
				Msg("Retrying unlock")
		}
		attempt++

		// Find partition information
		info, err := findPartitionByLabel(partitionLabel)
		if err != nil {
			e.logger.Logger.Debug().
				Str("partition", partitionLabel).
				Err(err).
				Msg("Failed to find partition, will retry")
			return err
		}

		// If partition is already unlocked, we're done
		if !partitionLocked(info) {
			return nil
		}

		// Extract TPM configuration
		nvIndex := DefaultLocalPassphraseNVIndex
		cIndex := ""
		tpmDevice := ""
		if e.kcryptConfig != nil {
			if e.kcryptConfig.NVIndex != "" {
				nvIndex = e.kcryptConfig.NVIndex
			}
			cIndex = e.kcryptConfig.CIndex
			tpmDevice = e.kcryptConfig.TPMDevice
		}

		// Get passphrase from local TPM NV memory (not from remote)
		passphrase, err := getOrCreateLocalTPMPassphrase(nvIndex, cIndex, tpmDevice)
		if err != nil {
			err = fmt.Errorf("failed to get passphrase from local TPM: %w", err)
			e.logger.Logger.Warn().
				Str("partition", partitionLabel).
				Err(err).
				Msg("Failed to get local TPM passphrase, will retry")
			return err
		}

		// Unlock directly with the local passphrase
		err = luksUnlock(info.Path, info.Name, passphrase, &e.logger)
		if err != nil {
			err = fmt.Errorf("unlock failed: %w", err)
			e.logger.Logger.Warn().
				Str("partition", partitionLabel).
				Err(err).
				Msg("Unlock failed, will retry")
			return err
		}

		// Verify the mapper device the unlock should have created is there. The
		// filesystem label stays on the LUKS container, so a lookup by label
		// answers the same before and after the unlock and cannot verify it.
		if !partitionLocked(info) {
			e.logger.Logger.Info().
				Str("partition", partitionLabel).
				Msg("Partition unlocked and verified")
			return nil
		}

		return fmt.Errorf("unlock reported success but %s was not created", lookup.MapperPath(info))
	}, retry.Config{Attempts: unlockPartitionAttempts, Delay: retry.Linear(unlockPartitionBackoffUnit, 0)})

	if err != nil {
		return fmt.Errorf("failed after %d attempts: %w", unlockPartitionAttempts, err)
	}
	return nil
}

func (e *LocalTPMNVEncryptor) Name() string {
	return "Local TPM NV passphrase"
}

func (e *LocalTPMNVEncryptor) Validate() error {
	// Validate TPM 2.0 device exists
	return validateTPMDevice(e.logger)
}

// GetEncryptor returns the appropriate encryptor based on system configuration.
// It automatically:
// 1. Scans for kcrypt configuration (challenger server, mdns, etc.)
// 2. Detects UKI mode
// 3. Extracts PCR bindings from config
// 4. Returns the appropriate encryptor implementation
//
// Decision logic:
// 0. If kcrypt.method is passphrase -> Passphrase (asked for at boot)
// 1. If challenger_server configured OR mdns enabled -> Remote KMS
// 2. Else if UKI mode -> TPM + PCR policy (requires systemd >= 252 and TPM 2.0)
// 3. Else (non-UKI, no remote) -> Local TPM NV passphrase.
func GetEncryptor(logger sdkLogger.KairosLogger) (PartitionEncryptor, error) {
	collectorConfig, err := ScanCollectorConfig(logger)
	if err != nil {
		// Selecting an encryptor is not destructive, so a failed scan keeps
		// the historical behaviour and falls back to the no-config default
		// rather than failing the unlock paths that run this on every boot.
		logger.Debugf("GetEncryptor: %v", err)
		collectorConfig = nil
	}

	return GetEncryptorFromConfig(logger, collectorConfig)
}

// GetEncryptorFromConfig is GetEncryptor for a caller that has already
// scanned the configuration (immucore's encrypt-pending step), so the boot
// path does not walk the config directories once per consumer. A nil config
// selects the local TPM default.
func GetEncryptorFromConfig(logger sdkLogger.KairosLogger, collectorConfig *collector.Config) (PartitionEncryptor, error) {
	var kcryptConfig *bus.KcryptConfig
	if collectorConfig != nil {
		kcryptConfig = extractKcryptConfigFromCollector(*collectorConfig, logger)
	}

	isUKI := detectUKIMode(logger)

	var bindPCRs, bindPublicPCRs []string
	var bindingErr error
	if isUKI && collectorConfig != nil {
		bindPCRs, bindPublicPCRs, bindingErr = extractPCRBindingsFromCollector(*collectorConfig, logger)
		if bindingErr != nil {
			// Enrolling with whatever is left of the bindings the user asked
			// for, which for bind-pcrs is nothing at all, is not acceptable,
			// so the error has to reach the caller. It cannot be raised here:
			// the unlock paths build an encryptor on every boot and never read
			// the bindings, so failing now would leave already-encrypted
			// partitions locked over a configuration problem they do not
			// depend on. TPMWithPCREncryptor carries it to Encrypt instead.
			bindingErr = fmt.Errorf("reading the PCR bindings: %w", bindingErr)
			logger.Logger.Warn().Err(bindingErr).Msg("PCR bindings will be rejected if an encryption is requested")
		}
	}

	useRemoteKMS := kcryptConfig != nil && (kcryptConfig.ChallengerServer != "" || kcryptConfig.MDNS)

	var encryptor PartitionEncryptor

	if kcryptConfig != nil && kcryptConfig.Method == PassphraseMethod {
		logger.Logger.Info().Msg("Using a passphrase for encryption")
		encryptor = &PassphraseEncryptor{
			logger:       logger,
			kcryptConfig: kcryptConfig,
		}
	} else if useRemoteKMS {
		logger.Logger.Info().
			Str("challenger_server", kcryptConfig.ChallengerServer).
			Bool("mdns", kcryptConfig.MDNS).
			Msg("Using remote KMS for encryption")
		encryptor = &RemoteKMSEncryptor{
			logger:       logger,
			kcryptConfig: kcryptConfig,
		}
	} else if isUKI {
		logger.Logger.Info().Msg("Using TPM with PCR policy for encryption (UKI mode)")
		encryptor = &TPMWithPCREncryptor{
			logger:         logger,
			bindPublicPCRs: bindPublicPCRs,
			bindPCRs:       bindPCRs,
			bindingErr:     bindingErr,
		}
	} else {
		logger.Logger.Info().Msg("Using local TPM NV passphrase for encryption")
		encryptor = &LocalTPMNVEncryptor{
			logger:       logger,
			kcryptConfig: kcryptConfig,
		}
	}

	if err := encryptor.Validate(); err != nil {
		return nil, fmt.Errorf("encryptor validation failed: %w", err)
	}

	return encryptor, nil
}

// detectUKIMode detects if the system is running in UKI mode
// This checks for the presence of UKI-specific indicators.
func detectUKIMode(logger sdkLogger.KairosLogger) bool {
	cmdline, err := os.ReadFile("/proc/cmdline")
	if err != nil {
		logger.Logger.Debug().Err(err).Msg("Error reading /proc/cmdline file " + err.Error())
		return false
	}

	return state.DetectUKIboot(string(cmdline))
}

// partitionLocked returns true if the partition is currently locked (encrypted and not unlocked).
func partitionLocked(p *partitions.Partition) bool {
	if p == nil {
		return false
	}
	return !utils.Exists(lookup.MapperPath(p))
}

// findPartitionByLabel is the encrypt-time / unlock-time partition lookup.
// It intentionally accepts any FS type: at encrypt time no LUKS exists yet,
// at unlock time only the LUKS container carries the label (pre-mapper).
// Post-mapper label collisions are handled by callers reaching for the
// type-filtered lookup.FindLUKSContainerByLabel / lookup.FindMapperByLabel.
func findPartitionByLabel(partitionLabel string) (*partitions.Partition, error) {
	return lookup.FindByLabel(partitionLabel)
}

// validateSystemdVersion checks if systemd version is >= required version.
func validateSystemdVersion(logger sdkLogger.KairosLogger, minVersion int) error {
	run, err := utils.SH("systemctl --version | head -1 | awk '{ print $2}'")
	systemdVersion := strings.TrimSpace(string(run))
	if err != nil {
		logger.Errorf("could not get systemd version: %s", err)
		return fmt.Errorf("could not get systemd version: %w", err)
	}
	if systemdVersion == "" {
		return fmt.Errorf("could not get systemd version: empty output")
	}

	// Extract the numeric portion of the version string using a regular expression.
	re := regexp.MustCompile(`\d+`)
	matches := re.FindString(systemdVersion)
	if matches == "" {
		return fmt.Errorf("could not extract numeric part from systemd version: %s", systemdVersion)
	}

	systemdVersionInt, err := strconv.Atoi(matches)
	if err != nil {
		return fmt.Errorf("could not convert systemd version to int: %w", err)
	}

	if systemdVersionInt < minVersion {
		return fmt.Errorf("systemd version is %d, we need %d or higher for encrypting partitions with PCR policy", systemdVersionInt, minVersion)
	}

	logger.Logger.Info().Int("version", systemdVersionInt).Int("required", minVersion).Msg("Systemd version check passed")
	return nil
}

// tpmDevicePath is the TPM 2.0 character device. It is a variable so that
// tests can point the check at a temporary path.
var tpmDevicePath = "/dev/tpmrm0"

// tpmCmdlinePath is the kernel command line source. It is a variable so
// tests can provide a temporary file.
var tpmCmdlinePath = "/proc/cmdline"

// tpmDevicePollInterval is the delay between checks when retries are enabled.
var tpmDevicePollInterval = time.Second

const tpmDeviceRetryCmdlineArg = "rd.immucore.retry-tpm="

// tpmDeviceRetryTimeout returns the optional retry window in seconds from the
// kernel command line. Without a positive integer value, validation performs
// one immediate check and fails if the device is absent.
func tpmDeviceRetryTimeout(cmdline string) time.Duration {
	for _, arg := range strings.Fields(cmdline) {
		if !strings.HasPrefix(arg, tpmDeviceRetryCmdlineArg) {
			continue
		}
		seconds, err := strconv.ParseInt(strings.TrimPrefix(arg, tpmDeviceRetryCmdlineArg), 10, 64)
		if err != nil || seconds <= 0 || seconds > int64((1<<63-1)/int64(time.Second)) {
			return 0
		}
		return time.Duration(seconds) * time.Second
	}
	return 0
}

// validateTPMDevice checks if TPM 2.0 device exists. Waiting for a device that
// probes slowly is opt-in through rd.immucore.retry-tpm=<seconds> so systems
// without a TPM do not incur a boot delay by default.
func validateTPMDevice(logger sdkLogger.KairosLogger) error {
	// Check for a TPM 2.0 device as it's needed to encrypt
	// Exposed by the kernel to userspace as /dev/tpmrm0 since kernel 4.12
	// https://git.kernel.org/pub/scm/linux/kernel/git/torvalds/linux.git/commit/?id=fdc915f7f71939ad5a3dda3389b8d2d7a7c5ee66
	var retryTimeout time.Duration
	if cmdline, err := os.ReadFile(tpmCmdlinePath); err == nil {
		retryTimeout = tpmDeviceRetryTimeout(string(cmdline))
	}
	deadline := time.Now().Add(retryTimeout)
	for {
		_, err := os.Stat(tpmDevicePath)
		if err == nil {
			logger.Logger.Info().Msgf("TPM 2.0 device found at %s", tpmDevicePath)
			return nil
		}
		if retryTimeout == 0 || !time.Now().Before(deadline) {
			logger.Warnf("Could not find TPM 2.0 device at %s", tpmDevicePath)
			return fmt.Errorf("could not find TPM 2.0 device at %s: %w", tpmDevicePath, err)
		}
		wait := time.Until(deadline)
		if wait > tpmDevicePollInterval {
			wait = tpmDevicePollInterval
		}
		time.Sleep(wait)
	}
}
