package mos_test

import (
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"

	sdkConstants "github.com/kairos-io/kairos/v4/sdk/constants"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/spectrocloud/peg/matcher"
	"gopkg.in/yaml.v3"
)

var installationOutput string
var installError error
var vm VM

var _ = Describe("kcrypt encryption", func() {
	var config string

	BeforeEach(func() {
		RegisterFailHandler(printInstallationOutput)
		_, vm = startVM()
		fmt.Printf("\nvm.StateDir = %+v\n", vm.StateDir)

		vm.EventuallyConnects(1200)
	})

	JustBeforeEach(func() {
		configFile, err := os.CreateTemp("", "")
		Expect(err).ToNot(HaveOccurred())
		defer os.Remove(configFile.Name())

		err = os.WriteFile(configFile.Name(), []byte(config), 0744)
		Expect(err).ToNot(HaveOccurred())

		err = vm.Scp(configFile.Name(), "/tmp/config.yaml", "0744")
		Expect(err).ToNot(HaveOccurred())
		By("Manually installing")
		installationOutput, installError = vm.Sudo("kairos-agent --debug manual-install --device auto /tmp/config.yaml")
	})

	AfterEach(func() {
		if CurrentSpecReport().Failed() {
			gatherLogs(vm)
			serial, _ := os.ReadFile(filepath.Join(vm.StateDir, "serial.log"))
			_ = os.MkdirAll("logs", os.ModePerm|os.ModeDir)
			_ = os.WriteFile(filepath.Join("logs", "serial.log"), serial, os.ModePerm)
			fmt.Println(string(serial))
		}
		err := vm.Destroy(func(vm VM) {
			// Stop TPM emulator
			tpmPID, err := os.ReadFile(path.Join(vm.StateDir, "tpm", "pid"))
			Expect(err).ToNot(HaveOccurred())

			if len(tpmPID) != 0 {
				pid, err := strconv.Atoi(string(tpmPID))
				Expect(err).ToNot(HaveOccurred())

				syscall.Kill(pid, syscall.SIGKILL)
			}
		})
		Expect(err).ToNot(HaveOccurred())
	})

	// https://kairos.io/docs/advanced/partition_encryption/#offline-mode
	When("doing local encryption", Label("encryption-local"), func() {
		BeforeEach(func() {
			config = `#cloud-config

install:
  grub_options:
    extra_cmdline: "rd.immucore.debug"
  encrypted_partitions:
    - COS_PERSISTENT
  reboot: false # we will reboot manually

stages:
  initramfs:
    - name: "Set user and password"
      users:
        kairos:
          passwd: "kairos"
          groups:
            - "admin"
      hostname: kairos-{{ trunc 4 .Random }}
`
		})

		It("boots and has an encrypted partition", func() {
			Expect(installError).ToNot(HaveOccurred(), installationOutput)
			By("Rebooting")
			vm.Reboot()
			vm.EventuallyConnects(1200)
			By("Checking the partition")
			out, err := vm.Sudo("blkid")
			Expect(err).ToNot(HaveOccurred(), out)
			Expect(out).To(MatchRegexp("TYPE=\"crypto_LUKS\" PARTLABEL=\"persistent\""), out)
			verifyPersistentFstabUsesMapper(vm)
		})
	})

	When("using the kairos-agent kcrypt subcommands on a locally encrypted install", Label("encryption-kcrypt-cli"), func() {
		BeforeEach(func() {
			config = `#cloud-config

install:
  grub_options:
    extra_cmdline: "rd.immucore.debug"
  encrypted_partitions:
    - COS_PERSISTENT
  reboot: false # we will reboot manually

stages:
  initramfs:
    - name: "Set user and password"
      users:
        kairos:
          passwd: "kairos"
          groups:
            - "admin"
      hostname: kairos-{{ trunc 4 .Random }}
`
		})

		It("checks, reads and cleans up the local passphrase NV index", func() {
			Expect(installError).ToNot(HaveOccurred(), installationOutput)

			By("rebooting into the installed system")
			vm.Reboot()
			vm.EventuallyConnects(1200)

			By("confirming the persistent partition is a LUKS volume")
			out, err := vm.Sudo("blkid")
			Expect(err).ToNot(HaveOccurred(), out)
			Expect(out).To(MatchRegexp("TYPE=\"crypto_LUKS\" PARTLABEL=\"persistent\""), out)
			verifyPersistentFstabUsesMapper(vm)

			By("running kairos-agent kcrypt checknv on the default NV index")
			out, err = vm.Sudo("kairos-agent kcrypt checknv")
			Expect(err).ToNot(HaveOccurred(), out)
			Expect(out).To(ContainSubstring("NV index 0x1500000 contains data"), out)

			By("reading the passphrase back with kairos-agent kcrypt readnv")
			out, err = vm.Sudo("kairos-agent kcrypt readnv")
			Expect(err).ToNot(HaveOccurred(), out)
			Expect(out).ToNot(BeEmpty(), out)
			Expect(out).ToNot(ContainSubstring("Decryption failed"), out)

			By("cleaning up the default NV index with kairos-agent kcrypt cleanupnv")
			out, err = vm.Sudo("kairos-agent kcrypt cleanupnv --i-know-what-i-am-doing")
			Expect(err).ToNot(HaveOccurred(), out)
			Expect(out).To(ContainSubstring("Successfully cleaned up NV index 0x1500000"), out)

			By("verifying kairos-agent kcrypt checknv now reports the NV index as gone")
			out, err = vm.Sudo("kairos-agent kcrypt checknv")
			Expect(err).To(HaveOccurred(), out)
			Expect(out).To(ContainSubstring("NV index 0x1500000 does not exist or is empty"), out)
		})
	})

	//https://kairos.io/docs/advanced/partition_encryption/#online-mode
	When("using a remote key management server (automated passphrase generation)", Label("encryption-remote-auto"), func() {
		// This test uses TOFU (Trust On First Use) mode where the server automatically
		// creates both the SealedVolume and the secret on first attestation.
		// The challenger server handles deferred PCR enrollment automatically when it
		// detects LiveCD mode (boot from ISO), so we don't need to pre-create anything.

		BeforeEach(func() {
			Expect(installError).ToNot(HaveOccurred(), installationOutput)

			config = fmt.Sprintf(`#cloud-config

hostname: metal-{{ trunc 4 .MachineID }}
users:
- name: kairos
  passwd: kairos
  groups:
    - "admin"

install:
  encrypted_partitions:
  - COS_PERSISTENT
  grub_options:
    extra_cmdline: "rd.neednet=1"
  reboot: false # we will reboot manually

kcrypt:
  challenger:
    challenger_server: "http://%s"
    nv_index: ""
    c_index: ""
    tpm_device: ""
`, os.Getenv("KMS_ADDRESS"))
		})

		AfterEach(func() {
			// Clean up the TOFU-created SealedVolume
			// The name format is "tofu-{tpmHash[:32]}-{partitionLabel}"
			tpmHash := getTPMHash(vm)
			tofuName := getSealedVolumeName(tpmHash) + "-cos-persistent-luks"
			cmd := exec.Command("kubectl", "delete", "sealedvolume", tofuName, "--ignore-not-found")
			out, err := cmd.CombinedOutput()
			Expect(err).ToNot(HaveOccurred(), out)
		})

		It("creates a passphrase and a key/pair to decrypt it", func() {
			Expect(installError).ToNot(HaveOccurred(), installationOutput)
			// Expect a LUKS partition
			By("rebooting")
			vm.Reboot(750)
			vm.EventuallyConnects(1200)
			By("checking the partition")
			out, err := vm.Sudo("blkid")
			Expect(err).ToNot(HaveOccurred(), out)
			Expect(out).To(MatchRegexp("TYPE=\"crypto_LUKS\" PARTLABEL=\"persistent\""), out)
			verifyPersistentFstabUsesMapper(vm)

			By("Expecting the secret to be created")
			// TOFU mode creates secrets with name format: "tofu-{tpmHash[:32]}-{partitionLabel}"
			tpmHash := getTPMHash(vm)
			expectedSecretName := getSealedVolumeName(tpmHash) + "-cos-persistent-luks"
			cmd := exec.Command("kubectl", "get", "secrets", expectedSecretName)

			secretOut, err := cmd.CombinedOutput()
			Expect(err).ToNot(HaveOccurred(), string(secretOut))
		})
	})

	// A reinstalled machine gets new partition UUIDs but keeps its labels. The
	// challenger refuses to reuse the stored passphrase until the operator
	// removes the stale entry (kairos-io/kairos#6094).
	When("the SealedVolume holds an entry with the right label and a stale UUID", Label("encryption-remote-stale-entry"), func() {
		var tpmHash string
		var volumeName string

		BeforeEach(func() {
			tpmHash = getTPMHash(vm)
			volumeName = fmt.Sprintf("stale-%s", tpmHash[:8])

			kubectlApplyYaml(fmt.Sprintf(`---
apiVersion: v1
kind: Secret
metadata:
  name: %[1]s
  namespace: default
type: Opaque
stringData:
  pass: "awesome-plaintext-passphrase"
`, volumeName))

			// Empty PCR values enable deferred PCR enrollment, as in the static keys scenario.
			kubectlApplyYaml(fmt.Sprintf(`---
apiVersion: keyserver.kairos.io/v1alpha1
kind: SealedVolume
metadata:
  name: "%[1]s"
  namespace: default
spec:
  TPMHash: "%[2]s"
  partitions:
    - label: %[3]s
      uuid: "00000000-0000-0000-0000-00000000dead"
      secret:
        name: "%[1]s"
        path: pass
  quarantined: false
  attestation:
    pcrValues:
      pcrs:
        "0": ""
        "7": ""
        "11": ""
`, volumeName, tpmHash, sdkConstants.PersistentLUKSLabel))

			config = fmt.Sprintf(`#cloud-config

stages:
  initramfs:
    - name: "Set user and password"
      users:
        kairos:
          passwd: "kairos"
          groups:
            - "admin"
      hostname: kairos-{{ trunc 4 .Random }}

install:
  encrypted_partitions:
  - COS_PERSISTENT
  grub_options:
    extra_cmdline: "rd.neednet=1"
  reboot: false # we will reboot manually

kcrypt:
  challenger:
    challenger_server: "http://%s"
    nv_index: ""
    c_index: ""
    tpm_device: ""
`, os.Getenv("KMS_ADDRESS"))
		})

		AfterEach(func() {
			out, err := exec.Command("kubectl", "delete", "sealedvolume", volumeName, "--ignore-not-found").CombinedOutput()
			Expect(err).ToNot(HaveOccurred(), string(out))

			out, err = exec.Command("kubectl", "delete", "secret", volumeName, "--ignore-not-found").CombinedOutput()
			Expect(err).ToNot(HaveOccurred(), string(out))
		})

		It("fails to install until the stale entry is removed", func() {
			By("expecting the first install to fail and name the SealedVolume")
			Expect(installError).To(HaveOccurred(), installationOutput)
			Expect(installationOutput).To(ContainSubstring(volumeName), installationOutput)

			By("removing the stale entry from spec.partitions")
			out, err := exec.Command("kubectl", "patch", "sealedvolume", volumeName, "--type=json",
				"-p", `[{"op":"remove","path":"/spec/partitions/0"}]`).CombinedOutput()
			Expect(err).ToNot(HaveOccurred(), string(out))

			unmountTargetDisk(vm)

			By("installing again")
			installationOutput, installError = vm.Sudo("kairos-agent --debug manual-install --device auto /tmp/config.yaml")
			Expect(installError).ToNot(HaveOccurred(), installationOutput)

			By("rebooting and checking the partition is encrypted")
			vm.Reboot()
			vm.EventuallyConnects(1200)
			out2, err := vm.Sudo("blkid")
			Expect(err).ToNot(HaveOccurred(), out2)
			Expect(out2).To(MatchRegexp("TYPE=\"crypto_LUKS\" PARTLABEL=\"persistent\""), out2)
			verifyPersistentFstabUsesMapper(vm)
		})

		It("installs once the stale entry's uuid is updated to the current partition UUID", func() {
			Expect(installError).To(HaveOccurred(), installationOutput)
			Expect(installationOutput).To(ContainSubstring(volumeName), installationOutput)

			By("reading the current partition UUID the way an operator would")
			m := regexp.MustCompile(`partition_uuid=\S*?([0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12})`).FindStringSubmatch(installationOutput)
			Expect(m).ToNot(BeNil(), installationOutput)
			currentUUID := m[1]
			lsblk, err := vm.Sudo("lsblk -no PARTUUID /dev/vda")
			Expect(err).ToNot(HaveOccurred(), lsblk)
			Expect(lsblk).To(ContainSubstring(currentUUID), lsblk)

			By("replacing the stale uuid in the entry")
			out, err := exec.Command("kubectl", "patch", "sealedvolume", volumeName, "--type=json",
				"-p", fmt.Sprintf(`[{"op":"replace","path":"/spec/partitions/0/uuid","value":%q}]`, currentUUID)).CombinedOutput()
			Expect(err).ToNot(HaveOccurred(), string(out))

			unmountTargetDisk(vm)

			By("installing again")
			installationOutput, installError = vm.Sudo("kairos-agent --debug manual-install --device auto /tmp/config.yaml")
			Expect(installError).ToNot(HaveOccurred(), installationOutput)
			Expect(installationOutput).ToNot(ContainSubstring("different UUID"), installationOutput)

			By("rebooting and checking the partition is encrypted")
			vm.Reboot()
			vm.EventuallyConnects(1200)
			out2, err := vm.Sudo("blkid")
			Expect(err).ToNot(HaveOccurred(), out2)
			Expect(out2).To(MatchRegexp("TYPE=\"crypto_LUKS\" PARTLABEL=\"persistent\""), out2)
			verifyPersistentFstabUsesMapper(vm)
		})
	})

	// https://kairos.io/docs/advanced/partition_encryption/#scenario-static-keys
	When("using a remote key management server (static keys)", Label("encryption-remote-static"), func() {
		var tpmHash string
		// shortName is used for resource names (SealedVolume, Secret) to comply with
		// kcrypt-challenger's kube.SafeKubeName() which truncates names > 63 chars.
		// The full tpmHash (64 chars) would be truncated and cause lookup mismatches.
		// See: github.com/kairos-io/kairos-challenger/pkg/kube.SafeKubeName
		var shortName string

		BeforeEach(func() {
			Expect(installError).ToNot(HaveOccurred(), installationOutput)
			tpmHash = getTPMHash(vm)
			shortName = fmt.Sprintf("static-%s", tpmHash[:8])

			kubectlApplyYaml(fmt.Sprintf(`---
apiVersion: v1
kind: Secret
metadata:
  name: %[1]s
  namespace: default
type: Opaque
stringData:
  pass: "awesome-plaintext-passphrase"
`, shortName))

			// Create SealedVolume with empty attestation/PCR values to enable deferred PCR enrollment.
			// During install (booted from ISO), PCR values differ from the installed system.
			// By pre-populating empty PCRs, the challenger will defer PCR enrollment until
			// after reboot when the correct PCR values can be captured.
			kubectlApplyYaml(fmt.Sprintf(`---
apiVersion: keyserver.kairos.io/v1alpha1
kind: SealedVolume
metadata:
  name: "%[1]s"
  namespace: default
spec:
  TPMHash: "%[2]s"
  partitions:
    - label: %[3]s
      secret:
        name: "%[1]s"
        path: pass
  quarantined: false
  attestation:
    pcrValues:
      pcrs:
        "0": ""
        "7": ""
        "11": ""
`, shortName, tpmHash, sdkConstants.PersistentLUKSLabel))

			config = fmt.Sprintf(`#cloud-config

stages:
  initramfs:
    - name: "Set user and password"
      users:
        kairos:
          passwd: "kairos"
          groups:
            - "admin"
      hostname: kairos-{{ trunc 4 .Random }}

install:
  encrypted_partitions:
  - COS_PERSISTENT
  grub_options:
    extra_cmdline: "rd.neednet=1"
  reboot: false # we will reboot manually

kcrypt:
  challenger:
    challenger_server: "http://%s"
    nv_index: ""
    c_index: ""
    tpm_device: ""

`, os.Getenv("KMS_ADDRESS"))
		})

		AfterEach(func() {
			cmd := exec.Command("kubectl", "delete", "sealedvolume", shortName)
			out, err := cmd.CombinedOutput()
			Expect(err).ToNot(HaveOccurred(), out)

			cmd = exec.Command("kubectl", "delete", "secret", shortName)
			out, err = cmd.CombinedOutput()
			Expect(err).ToNot(HaveOccurred(), out)
		})

		It("creates uses the existing passphrase to decrypt it", func() {
			Expect(installError).ToNot(HaveOccurred(), installationOutput)
			By("Rebooting")
			// Expect a LUKS partition
			vm.Reboot()
			vm.EventuallyConnects(1200)
			By("checking the partition")
			out, err := vm.Sudo("blkid")
			Expect(err).ToNot(HaveOccurred(), out)
			Expect(out).To(MatchRegexp("TYPE=\"crypto_LUKS\" PARTLABEL=\"persistent\""), out)
			Expect(out).To(MatchRegexp("/dev/mapper.*LABEL=\"COS_PERSISTENT\""), out)
			verifyPersistentFstabUsesMapper(vm)
		})
	})

	When("the key management server is listening on https", func() {
		// These tests use TOFU (Trust On First Use) mode where the server automatically
		// creates both the SealedVolume and the secret on first attestation.
		// The challenger server handles deferred PCR enrollment automatically when it
		// detects LiveCD mode (boot from ISO), so we don't need to pre-create anything.
		Expect(installError).ToNot(HaveOccurred(), installationOutput)

		AfterEach(func() {
			// Clean up the TOFU-created SealedVolume
			// The name format is "tofu-{tpmHash[:32]}-{partitionLabel}"
			tpmHash := getTPMHash(vm)
			tofuName := getSealedVolumeName(tpmHash) + "-cos-persistent-luks"
			cmd := exec.Command("kubectl", "delete", "sealedvolume", tofuName, "--ignore-not-found")
			cmd.CombinedOutput() // Ignore errors - cleanup is best effort
		})

		When("the certificate is pinned on the configuration", Label("encryption-remote-https-pinned"), func() {
			BeforeEach(func() {
				cert := getChallengerServerCert()
				kcryptConfig := createConfigWithCert(fmt.Sprintf("https://%s", kmsHTTPSAddress()), cert)
				kcryptConfigBytes, err := yaml.Marshal(kcryptConfig)
				Expect(err).ToNot(HaveOccurred())
				config = fmt.Sprintf(`#cloud-config

stages:
  initramfs:
    - name: "Set user and password"
      users:
        kairos:
          passwd: "kairos"
          groups:
            - "admin"
      hostname: kairos-{{ trunc 4 .Random }}
install:
  encrypted_partitions:
  - COS_PERSISTENT
  grub_options:
    extra_cmdline: "rd.neednet=1"
  reboot: false # we will reboot manually

%s

`, string(kcryptConfigBytes))
			})

			It("successfully talks to the server", func() {
				Expect(installError).ToNot(HaveOccurred(), installationOutput)
				By("rebooting")
				vm.Reboot()
				vm.EventuallyConnects(1200)
				By("checking the partition")
				out, err := vm.Sudo("blkid")
				Expect(err).ToNot(HaveOccurred(), out)
				Expect(out).To(MatchRegexp("TYPE=\"crypto_LUKS\" PARTLABEL=\"persistent\""), out)
				Expect(out).To(MatchRegexp("/dev/(mapper|dm).*LABEL=\"COS_PERSISTENT\""), out)
				verifyPersistentFstabUsesMapper(vm)
			})
		})

		When("the no certificate is set in the configuration", Label("encryption-remote-https-bad-cert"), func() {

			BeforeEach(func() {
				config = fmt.Sprintf(`#cloud-config

hostname: metal-{{ trunc 4 .MachineID }}
users:
- name: kairos
  passwd: kairos
  groups:
    - "admin"

install:
  encrypted_partitions:
  - COS_PERSISTENT
  grub_options:
    extra_cmdline: "rd.neednet=1"
  reboot: false # we will reboot manually

kcrypt:
  challenger:
    challenger_server: "https://%s"
    nv_index: ""
    c_index: ""
    tpm_device: ""
`, kmsHTTPSAddress())
			})

			It("fails to talk to the server", func() {
				// Should have failed the install
				Expect(installError).To(HaveOccurred(), installationOutput)
				Expect(installationOutput).To(MatchRegexp("failed to verify certificate: x509: certificate signed by unknown authority"))
			})
		})
	})
})

func printInstallationOutput(message string, callerSkip ...int) {
	fmt.Printf("This is the installation output in case it's useful:\n%s\n", installationOutput)

	// Ensures the correct line numbers are reported
	Fail(message, callerSkip[0]+1)
}

func kubectlApplyYaml(yamlData string) {
	yamlFile, err := os.CreateTemp("", "")
	Expect(err).ToNot(HaveOccurred())
	defer os.Remove(yamlFile.Name())

	err = os.WriteFile(yamlFile.Name(), []byte(yamlData), 0744)
	Expect(err).ToNot(HaveOccurred())

	cmd := exec.Command("kubectl", "apply", "-f", yamlFile.Name())
	out, err := cmd.CombinedOutput()
	Expect(err).ToNot(HaveOccurred(), string(out))
}

// kmsHTTPSAddress is where the challenger answers HTTPS. encryption-tests.sh
// publishes it on host port 443 when that port is free and on another one
// otherwise, and sets KMS_HTTPS_ADDRESS to host:port in that case.
func kmsHTTPSAddress() string {
	if addr := os.Getenv("KMS_HTTPS_ADDRESS"); addr != "" {
		return addr
	}
	return os.Getenv("KMS_ADDRESS")
}

func getChallengerServerCert() string {
	cmd := exec.Command(
		"kubectl", "get", "secret", "-n", "default", "kms-tls",
		"-o", `go-template={{ index .data "ca.crt" | base64decode }}`)
	out, err := cmd.CombinedOutput()
	Expect(err).ToNot(HaveOccurred(), string(out))

	return string(out)
}

type Config struct {
	Kcrypt struct {
		Challenger struct {
			Server string `yaml:"challenger_server,omitempty"`
			// Non-volatile index memory: where we store the encrypted passphrase (offline mode)
			NVIndex string `yaml:"nv_index,omitempty"`
			// Certificate index: this is where the rsa pair that decrypts the passphrase lives
			CIndex      string `yaml:"c_index,omitempty"`
			TPMDevice   string `yaml:"tpm_device,omitempty"`
			Certificate string `yaml:"certificate,omitempty"`
		}
	}
}

func createConfigWithCert(server, cert string) Config {
	return Config{
		Kcrypt: struct {
			Challenger struct {
				Server      string "yaml:\"challenger_server,omitempty\""
				NVIndex     string "yaml:\"nv_index,omitempty\""
				CIndex      string "yaml:\"c_index,omitempty\""
				TPMDevice   string "yaml:\"tpm_device,omitempty\""
				Certificate string "yaml:\"certificate,omitempty\""
			}
		}{
			Challenger: struct {
				Server      string "yaml:\"challenger_server,omitempty\""
				NVIndex     string "yaml:\"nv_index,omitempty\""
				CIndex      string "yaml:\"c_index,omitempty\""
				TPMDevice   string "yaml:\"tpm_device,omitempty\""
				Certificate string "yaml:\"certificate,omitempty\""
			}{
				Server:      server,
				NVIndex:     "",
				CIndex:      "",
				TPMDevice:   "",
				Certificate: cert,
			},
		},
	}
}

func getTPMHash(vm VM) string {
	tpmHashOutput, err := vm.Sudo("/system/discovery/kcrypt-discovery-challenger; echo")
	Expect(err).ToNot(HaveOccurred(), tpmHashOutput)
	// Extract only the hash (first line, trimmed) - ignore any error messages that may be appended
	lines := strings.Split(strings.TrimSpace(tpmHashOutput), "\n")
	return strings.TrimSpace(lines[0])
}

// unmountTargetDisk releases what a failed install left mounted from the
// target disk, because the agent refuses to install on a disk with mounted
// partitions. A failing lsblk or umount fails the spec here, with its own
// output, instead of later at the installer's mounted-partitions check. Mount
// points are released deepest first, and a disk with nothing mounted is fine.
func unmountTargetDisk(vm VM) {
	By("unmounting the partitions the failed install left mounted")
	out, err := vm.Sudo(`mounts=$(lsblk -nrpo MOUNTPOINT /dev/vda) || exit 1
for m in $(printf '%s\n' "$mounts" | grep . | sort -r); do
  umount -l "$m" || exit 1
done`)
	Expect(err).ToNot(HaveOccurred(), out)
}
