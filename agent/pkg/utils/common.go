/*
Copyright © 2022 SUSE LLC

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package utils

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"debug/pe"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"io/fs"
	random "math/rand"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/distribution/reference"
	"github.com/go-openapi/runtime"
	"github.com/google/go-containerregistry/pkg/name"
	ggcrv1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/joho/godotenv"
	cnst "github.com/kairos-io/kairos/v4/agent/pkg/constants"
	v1 "github.com/kairos-io/kairos/v4/agent/pkg/implementations/spec"
	fsutils "github.com/kairos-io/kairos/v4/agent/pkg/utils/fs"
	"github.com/kairos-io/kairos/v4/agent/pkg/utils/partitions"
	"github.com/kairos-io/kairos/v4/sdk/state"
	sdkConfig "github.com/kairos-io/kairos/v4/sdk/types/config"
	sdkFs "github.com/kairos-io/kairos/v4/sdk/types/fs"
	"github.com/kairos-io/kairos/v4/sdk/types/logger"
	sdkPartitions "github.com/kairos-io/kairos/v4/sdk/types/partitions"
	sdkRunner "github.com/kairos-io/kairos/v4/sdk/types/runner"
	protobundle "github.com/sigstore/protobuf-specs/gen/pb-go/bundle/v1"
	protocommon "github.com/sigstore/protobuf-specs/gen/pb-go/common/v1"
	rekorv1 "github.com/sigstore/protobuf-specs/gen/pb-go/rekor/v1"
	"github.com/sigstore/rekor/pkg/generated/models"
	rekortypes "github.com/sigstore/rekor/pkg/types"
	"github.com/sigstore/sigstore-go/pkg/bundle"
	"github.com/sigstore/sigstore-go/pkg/root"
	"github.com/sigstore/sigstore-go/pkg/verify"
	"github.com/twpayne/go-vfs/v5"
	"golang.org/x/sys/unix"
)

func CommandExists(command string) bool {
	_, err := exec.LookPath(command)
	return err == nil
}

// GetDeviceByLabel will try to return the device that matches the given label.
// attempts value sets the number of attempts to find the device, it
// waits a second between attempts.
func GetDeviceByLabel(config *sdkConfig.Config, label string, attempts int) (string, error) {
	for tries := 0; tries < attempts; tries++ {
		_, _ = config.Runner.Run("udevadm", "trigger")
		_, _ = config.Runner.Run("udevadm", "settle")
		parts, err := partitions.GetAllPartitions(&config.Logger)
		if err != nil {
			return "", err
		}
		part := v1.GetPartitionByNameOrLabel("", label, parts)
		if part != nil {
			return part.Path, nil
		}
		time.Sleep(1 * time.Second)
	}
	return "", errors.New("no device found")
}

// CopyFile Copies source file to target file using Fs interface. If target
// is  directory source is copied into that directory using source name file.
func CopyFile(fs sdkFs.KairosFS, source string, target string) (err error) {
	return ConcatFiles(fs, []string{source}, target)
}

// ConcatFiles Copies source files to target file using Fs interface.
// Source files are concatenated into target file in the given order.
// If target is a directory source is copied into that directory using
// 1st source name file.
// TODO: Log errors, return errors, whatever but dont ignore them
func ConcatFiles(fs sdkFs.KairosFS, sources []string, target string) (err error) {
	if len(sources) == 0 {
		return fmt.Errorf("empty sources list")
	}
	if dir, _ := fsutils.IsDir(fs, target); dir {
		target = filepath.Join(target, filepath.Base(sources[0]))
	}

	targetFile, err := fs.Create(target)
	if err != nil {
		return err
	}
	defer func() {
		if err == nil {
			err = targetFile.Close()
		} else {
			_ = fs.Remove(target)
		}
	}()

	for _, source := range sources {
		sourceFile, err := fs.Open(source)
		if err != nil {
			break
		}
		_, err = io.Copy(targetFile, sourceFile)
		if err != nil {
			break
		}
		err = sourceFile.Close()
		if err != nil {
			break
		}
	}

	return err
}

// Copies source file to target file using Fs interface
func CreateDirStructure(fs sdkFs.KairosFS, target string) error {
	for _, dir := range []string{"/run", "/dev", "/boot", "/usr/local", "/oem"} {
		err := fsutils.MkdirAll(fs, filepath.Join(target, dir), cnst.DirPerm)
		if err != nil {
			return err
		}
	}
	for _, dir := range []string{"/proc", "/sys"} {
		err := fsutils.MkdirAll(fs, filepath.Join(target, dir), cnst.NoWriteDirPerm)
		if err != nil {
			return err
		}
	}
	err := fsutils.MkdirAll(fs, filepath.Join(target, "/tmp"), cnst.DirPerm)
	if err != nil {
		return err
	}
	// Set /tmp permissions regardless the umask setup
	err = fs.Chmod(filepath.Join(target, "/tmp"), cnst.TempDirPerm)
	if err != nil {
		return err
	}
	return nil
}

// SyncData rsync's source folder contents to a target folder content,
// both are expected to exist beforehand.
func SyncData(log logger.KairosLogger, runner sdkRunner.Runner, fs sdkFs.KairosFS, source string, target string, excludes ...string) error {
	if fs != nil {
		if s, err := fs.RawPath(source); err == nil {
			source = s
		}
		if t, err := fs.RawPath(target); err == nil {
			target = t
			// create target path if it doesnt exists
			if _, err := os.Stat(target); err != nil {
				err = fsutils.MkdirAll(fs, target, cnst.DirPerm)
				if err != nil {
					log.Errorf("Error creating target path: %s", err.Error())
					return err
				}
			}
		}
	}

	if !strings.HasSuffix(source, "/") {
		source = fmt.Sprintf("%s/", source)
	}

	if !strings.HasSuffix(target, "/") {
		target = fmt.Sprintf("%s/", target)
	}

	log.Infof("Starting rsync...")
	// TODO: copy xattr if possible or needed for selinux contexts? Or do we just relabel those on first boot?
	args := []string{
		"--progress",
		"--partial",
		"--human-readable",
		"--archive", // recursive, symbolic links, permissions, owner, group, modification times, device files, special files
		"--acls",    // preserve ACLS and permissions
	}

	for _, e := range excludes {
		args = append(args, fmt.Sprintf("--exclude=%s", e))
	}

	args = append(args, source, target)

	done := displayProgress(log, 5*time.Second, "Syncing data...")

	out, err := runner.Run(cnst.Rsync, args...)

	close(done)
	if err != nil {
		log.Errorf("rsync finished with errors: %s, %s", err.Error(), string(out))
		return err
	}
	log.Info("Finished syncing")

	return nil
}

func displayProgress(log logger.KairosLogger, tick time.Duration, message string) chan bool {
	ticker := time.NewTicker(tick)
	done := make(chan bool)

	go func() {
		for {
			select {
			case <-done:
				ticker.Stop()
				return
			case <-ticker.C:
				log.Debug(message)
			}
		}
	}()

	return done
}

// Reboot reboots the system afater the given delay (in seconds) time passed.
func Reboot(runner sdkRunner.Runner, delay time.Duration) error {
	time.Sleep(delay * time.Second)
	_, err := runner.Run("reboot", "-f")
	return err
}

// Shutdown halts the system afater the given delay (in seconds) time passed.
func Shutdown(runner sdkRunner.Runner, delay time.Duration) error {
	time.Sleep(delay * time.Second)
	_, err := runner.Run("poweroff", "-f")
	return err
}

const (
	// cosignBundleAnnotation is the OCI layer annotation key for a Sigstore bundle.
	// cosign 1.x writes a legacy Rekor bundle here; cosign 2+ writes a protobuf bundle.
	cosignBundleAnnotation = "dev.sigstore.cosign/bundle"
	// cosignSigArtifactType is the OCI artifact type cosign 3.x uses when attaching
	// signature bundles via the OCI referrers API (OCI 1.1 distribution spec).
	cosignSigArtifactType = "application/vnd.dev.cosign.artifact.sig.v1+json"
	// cosignSignatureAnnotation holds the base64-encoded raw signature bytes (cosign 1.x).
	cosignSignatureAnnotation = "dev.cosignproject.cosign/signature"
	// cosignCertAnnotation holds the PEM-encoded Fulcio leaf certificate (cosign 1.x).
	cosignCertAnnotation = "dev.sigstore.cosign/certificate"
)

// legacyRekorBundle is the JSON shape of dev.sigstore.cosign/bundle written by cosign 1.x.
type legacyRekorBundle struct {
	SignedEntryTimestamp []byte `json:"SignedEntryTimestamp"`
	Payload              struct {
		Body           string `json:"body"`
		IntegratedTime int64  `json:"integratedTime"`
		LogIndex       int64  `json:"logIndex"`
		LogID          string `json:"logID"` //nolint:tagliatelle
	} `json:"Payload"`
}

// parseLegacyOCIBundle constructs a bundle.Bundle from the per-layer annotations
// written by cosign 1.x. It is called when the annotation cannot be parsed as a
// protobuf Sigstore bundle.
//
// The legacy annotation contains a Rekor bundle with SignedEntryTimestamp + Payload.
// The cert and raw signature are in separate annotations. Together they carry exactly
// the data needed for a bundle v0.1 MessageSignature bundle with InclusionPromise.
func parseLegacyOCIBundle(annotations map[string]string, payload []byte) (*bundle.Bundle, error) {
	bundleJSON, ok := annotations[cosignBundleAnnotation]
	if !ok {
		return nil, fmt.Errorf("missing %s annotation", cosignBundleAnnotation)
	}

	var lb legacyRekorBundle
	if err := json.Unmarshal([]byte(bundleJSON), &lb); err != nil {
		return nil, fmt.Errorf("parsing legacy bundle annotation: %w", err)
	}

	// Body is base64-encoded JSON of the Rekor log entry.
	bodyBytes, err := base64.StdEncoding.DecodeString(lb.Payload.Body)
	if err != nil {
		return nil, fmt.Errorf("decoding Rekor body: %w", err)
	}

	// Extract kind and version by unmarshalling the entry body.
	pe, err := models.UnmarshalProposedEntry(bytes.NewReader(bodyBytes), runtime.JSONConsumer())
	if err != nil {
		return nil, fmt.Errorf("parsing Rekor entry body: %w", err)
	}
	rekorEntry, err := rekortypes.UnmarshalEntry(pe)
	if err != nil {
		return nil, fmt.Errorf("unmarshalling Rekor entry: %w", err)
	}
	kind := pe.Kind()
	version := rekorEntry.APIVersion()

	// logID is a hex string in the legacy format.
	logIDBytes, err := hex.DecodeString(lb.Payload.LogID)
	if err != nil {
		return nil, fmt.Errorf("decoding logID: %w", err)
	}

	// Certificate PEM annotation.
	certPEM, ok := annotations[cosignCertAnnotation]
	if !ok {
		return nil, fmt.Errorf("missing %s annotation", cosignCertAnnotation)
	}
	block, _ := pem.Decode([]byte(certPEM))
	if block == nil {
		return nil, fmt.Errorf("failed to decode PEM certificate")
	}

	// Raw signature annotation (base64).
	sigB64, ok := annotations[cosignSignatureAnnotation]
	if !ok {
		return nil, fmt.Errorf("missing %s annotation", cosignSignatureAnnotation)
	}
	sigBytes, err := base64.StdEncoding.DecodeString(sigB64)
	if err != nil {
		return nil, fmt.Errorf("decoding signature: %w", err)
	}

	// MessageDigest is SHA-256 of the signed payload (the layer blob).
	digest := sha256.Sum256(payload)

	pb := &protobundle.Bundle{
		MediaType: "application/vnd.dev.sigstore.bundle+json;version=0.1",
		VerificationMaterial: &protobundle.VerificationMaterial{
			Content: &protobundle.VerificationMaterial_Certificate{
				Certificate: &protocommon.X509Certificate{RawBytes: block.Bytes},
			},
			TlogEntries: []*rekorv1.TransparencyLogEntry{
				{
					LogIndex:          lb.Payload.LogIndex,
					LogId:             &protocommon.LogId{KeyId: logIDBytes},
					IntegratedTime:    lb.Payload.IntegratedTime,
					CanonicalizedBody: bodyBytes,
					KindVersion:       &rekorv1.KindVersion{Kind: kind, Version: version},
					InclusionPromise: &rekorv1.InclusionPromise{
						SignedEntryTimestamp: lb.SignedEntryTimestamp,
					},
				},
			},
		},
		Content: &protobundle.Bundle_MessageSignature{
			MessageSignature: &protocommon.MessageSignature{
				MessageDigest: &protocommon.HashOutput{
					Algorithm: protocommon.HashAlgorithm_SHA2_256,
					Digest:    digest[:],
				},
				Signature: sigBytes,
			},
		},
	}

	return bundle.NewBundle(pb)
}

// KairosSigningWorkflowSANRegexp matches the GitHub Actions workflow identity used to sign
// official Kairos release images. It is anchored to tags only, not branch runs or PRs.
// The workflow path matches reusable-factory.yaml in the kairos-io/kairos repository.
const KairosSigningWorkflowSANRegexp = `^https://github\.com/kairos-io/kairos/\.github/workflows/reusable-factory\.yaml@refs/tags/.*$`

// KairosSigningOIDCIssuer is the OIDC token issuer for GitHub Actions keyless signing.
const KairosSigningOIDCIssuer = "https://token.actions.githubusercontent.com"

// signatureEntry pairs a Sigstore signed entity with the raw cosign simple signing payload
// bytes that the entity's signature covers. The payload is the OCI layer blob.
type signatureEntry struct {
	entity  verify.SignedEntity
	payload []byte
}

// CosignVerify verifies that image carries a valid Sigstore signature.
//
// When publicKey is non-empty the keyed path is used: the cosign binary must be present on
// the node and the signature is verified against the supplied PEM public key.
//
// When publicKey is empty the keyless path is used via the sigstore-go library (no binary
// required). certIdentity is a regexp matched against the signing certificate SAN;
// certOIDCIssuer is matched exactly against the OIDC issuer. When either is empty the Kairos
// release signing identity and GitHub Actions issuer are used as defaults, so "cosign: true"
// on its own verifies official images without additional configuration.
//
// Supplying publicKey together with certIdentity or certOIDCIssuer is a configuration error.
//
// remoteOpts are passed to every go-containerregistry call that fetches signature data.
// When omitted the default container keychain is used. Use this to supply credentials for
// private registries.
func CosignVerify(fs sdkFs.KairosFS, runner sdkRunner.Runner, image, publicKey, certIdentity, certOIDCIssuer string, remoteOpts ...remote.Option) error {
	if publicKey != "" && (certIdentity != "" || certOIDCIssuer != "") {
		return fmt.Errorf("cosign-key and cosign-cert-identity/cosign-oidc-issuer are mutually exclusive; use one or the other")
	}
	if publicKey != "" {
		return cosignVerifyKeyed(fs, runner, image, publicKey)
	}
	return cosignVerifyKeyless(image, certIdentity, certOIDCIssuer, remoteOpts)
}

// cosignVerifyKeyed shells out to the cosign binary for key-based verification.
// TODO(#3210-D): replace with an in-process sigstore-go keyed verifier once the
// key-bundle OCI format is mapped to sigstore-go's TrustedPublicKeyMaterial.
func cosignVerifyKeyed(fs sdkFs.KairosFS, runner sdkRunner.Runner, image, publicKey string) error {
	tmpDir, err := fsutils.TempDir(fs, "", "cosign-tuf-")
	if err != nil {
		return err
	}
	_ = os.Setenv("TUF_ROOT", tmpDir)
	defer func() {
		_ = fs.RemoveAll(tmpDir)
		_ = os.Unsetenv("TUF_ROOT")
	}()
	out, err := runner.Run("cosign", "verify", "--key", publicKey, image)
	if err != nil {
		return fmt.Errorf("cosign verify: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// cosignVerifyKeyless verifies image against the Sigstore transparency log using the
// sigstore-go library. No cosign binary is required on the node.
func cosignVerifyKeyless(image, certIdentity, certOIDCIssuer string, remoteOpts []remote.Option) error {
	ref, err := name.ParseReference(image)
	if err != nil {
		return err
	}
	digestRef, ok := ref.(name.Digest)
	if !ok {
		return fmt.Errorf("expected a digest reference, got tag %q; ensure pinToDigest ran first", ref.String())
	}

	entries, err := fetchOCISignatureBundles(digestRef, remoteOpts)
	if err != nil {
		return fmt.Errorf("fetching signatures for %s: %w", image, err)
	}

	trustedRoot, err := root.FetchTrustedRoot()
	if err != nil {
		return fmt.Errorf("fetching Sigstore trusted root: %w", err)
	}

	return cosignVerifyEntries(entries, certIdentity, certOIDCIssuer, digestRef.DigestStr(), trustedRoot)
}

// cosignVerifyEntries is the pure verification logic, separated from OCI and TUF network calls
// so it can be exercised in tests with a VirtualSigstore trusted root.
func cosignVerifyEntries(entries []signatureEntry, certIdentity, certOIDCIssuer, imageDigest string, trusted root.TrustedMaterial) error {
	if len(entries) == 0 {
		return fmt.Errorf("no sigstore bundles found; image may not be signed or may use an unsupported bundle format")
	}

	// User-supplied regexp must be anchored to prevent substring matches.
	// The built-in default is already anchored end-to-end.
	identity := certIdentity
	if identity == "" {
		identity = KairosSigningWorkflowSANRegexp
	} else {
		identity = `^(?:` + identity + `)$`
	}
	issuer := certOIDCIssuer
	if issuer == "" {
		issuer = KairosSigningOIDCIssuer
	}

	verifier, err := verify.NewVerifier(trusted,
		verify.WithTransparencyLog(1),
		verify.WithObserverTimestamps(1),
	)
	if err != nil {
		return err
	}

	certID, err := verify.NewShortCertificateIdentity(issuer, "", "", identity)
	if err != nil {
		return err
	}

	var lastErr error
	for _, e := range entries {
		policy := verify.NewPolicy(
			verify.WithArtifact(bytes.NewReader(e.payload)),
			verify.WithCertificateIdentity(certID),
		)
		if _, err := verifier.Verify(e.entity, policy); err != nil {
			lastErr = err
			continue
		}
		// Confirm the signed payload claims the same manifest digest as the image
		// reference we are verifying. This prevents a bundle signed for image A
		// from satisfying a verification request for image B.
		var cp struct {
			Critical struct {
				Image struct {
					DockerManifestDigest string `json:"docker-manifest-digest"`
				} `json:"image"`
			} `json:"critical"`
		}
		if err := json.Unmarshal(e.payload, &cp); err != nil {
			lastErr = fmt.Errorf("parsing cosign payload: %w", err)
			continue
		}
		if cp.Critical.Image.DockerManifestDigest != imageDigest {
			lastErr = fmt.Errorf("payload manifest digest %q does not match image digest %q",
				cp.Critical.Image.DockerManifestDigest, imageDigest)
			continue
		}
		return nil
	}
	return fmt.Errorf("no valid signature found: %w", lastErr)
}

// fetchOCISignatureBundles collects cosign signature bundles for digestRef from both
// the well-known sig tag (cosign 1.x/2.x) and OCI referrers (cosign 3.x). It returns
// entries from whichever path(s) succeed; it only returns an error when both paths fail
// and no entries were collected at all.
func fetchOCISignatureBundles(digestRef name.Digest, remoteOpts []remote.Option) ([]signatureEntry, error) {
	var entries []signatureEntry

	tagEntries, tagErr := fetchSigTagBundles(digestRef, remoteOpts)
	entries = append(entries, tagEntries...)

	refEntries, refErr := fetchReferrerBundles(digestRef, remoteOpts)
	entries = append(entries, refEntries...)

	if len(entries) == 0 {
		return nil, fmt.Errorf("no signature bundles found for %s (sig-tag: %v; referrers: %v)",
			digestRef.String(), tagErr, refErr)
	}
	return entries, nil
}

// fetchSigTagBundles fetches signature bundles from the sha256-<hex>.sig tag written
// by cosign 1.x and 2.x.
func fetchSigTagBundles(digestRef name.Digest, remoteOpts []remote.Option) ([]signatureEntry, error) {
	hexDigest := strings.TrimPrefix(digestRef.DigestStr(), "sha256:")
	sigTagRef, err := name.ParseReference(fmt.Sprintf("%s:sha256-%s.sig", digestRef.Context().String(), hexDigest))
	if err != nil {
		return nil, err
	}

	sigImage, err := remote.Image(sigTagRef, remoteOpts...)
	if err != nil {
		return nil, fmt.Errorf("fetching signature image %s: %w", sigTagRef.String(), err)
	}

	return extractBundlesFromImage(sigImage)
}

// fetchReferrerBundles fetches signature bundles from OCI referrers attached to
// digestRef. This is the default attachment method used by cosign 3.x.
func fetchReferrerBundles(digestRef name.Digest, remoteOpts []remote.Option) ([]signatureEntry, error) {
	opts := append([]remote.Option{remote.WithFilter("artifactType", cosignSigArtifactType)}, remoteOpts...)
	idx, err := remote.Referrers(digestRef, opts...)
	if err != nil {
		return nil, fmt.Errorf("fetching OCI referrers for %s: %w", digestRef.String(), err)
	}

	im, err := idx.IndexManifest()
	if err != nil {
		return nil, err
	}

	var entries []signatureEntry
	for _, desc := range im.Manifests {
		if desc.ArtifactType != cosignSigArtifactType {
			continue
		}
		ref := digestRef.Context().Digest(desc.Digest.String())
		img, err := remote.Image(ref, remoteOpts...)
		if err != nil {
			continue
		}
		more, _ := extractBundlesFromImage(img)
		entries = append(entries, more...)
	}
	return entries, nil
}

// extractBundlesFromImage reads every layer of img that carries a cosign bundle
// annotation and returns a signatureEntry per layer. It handles both the protobuf
// bundle format written by cosign 2+ and the legacy Rekor bundle format of cosign 1.x.
func extractBundlesFromImage(img ggcrv1.Image) ([]signatureEntry, error) {
	manifest, err := img.Manifest()
	if err != nil {
		return nil, err
	}

	layers, err := img.Layers()
	if err != nil {
		return nil, err
	}

	var entries []signatureEntry
	for i, desc := range manifest.Layers {
		if _, ok := desc.Annotations[cosignBundleAnnotation]; !ok {
			continue
		}

		rc, err := layers[i].Uncompressed()
		if err != nil {
			continue
		}
		// Limit to 64 KiB — the cosign simple-signing payload is always a small JSON
		// envelope. An unlimited read lets a malicious registry cause OOM before any
		// cryptographic check runs.
		payload, readErr := io.ReadAll(io.LimitReader(rc, 64*1024))
		_ = rc.Close()
		if readErr != nil {
			continue
		}

		var b bundle.Bundle
		if err := b.UnmarshalJSON([]byte(desc.Annotations[cosignBundleAnnotation])); err == nil {
			entries = append(entries, signatureEntry{entity: &b, payload: payload})
			continue
		}

		// Fall back to the legacy cosign 1.x bundle format.
		lb, legacyErr := parseLegacyOCIBundle(desc.Annotations, payload)
		if legacyErr != nil {
			continue
		}
		entries = append(entries, signatureEntry{entity: lb, payload: payload})
	}
	return entries, nil
}

// CreateSquashFS creates a squash file at destination from a source, with options
// TODO: Check validity of source maybe?
func CreateSquashFS(runner sdkRunner.Runner, logger logger.KairosLogger, source string, destination string, options []string) error {
	// create args
	args := []string{source, destination}
	// append options passed to args in order to have the correct order
	// protect against options passed together in the same string , i.e. "-x add" instead of "-x", "add"
	var optionsExpanded []string
	for _, op := range options {
		optionsExpanded = append(optionsExpanded, strings.Split(op, " ")...)
	}
	args = append(args, optionsExpanded...)
	out, err := runner.Run("mksquashfs", args...)
	if err != nil {
		logger.Debugf("Error running squashfs creation, stdout: %s", out)
		logger.Errorf("Error while creating squashfs from %s to %s: %s", source, destination, err)
		return err
	}
	return nil
}

// LoadEnvFile will try to parse the file given and return a map with the kye/values
func LoadEnvFile(fs sdkFs.KairosFS, file string) (map[string]string, error) {
	var envMap map[string]string
	var err error

	f, err := fs.Open(file)
	if err != nil {
		return envMap, err
	}
	defer f.Close()

	envMap, err = godotenv.Parse(f)
	if err != nil {
		return envMap, err
	}

	return envMap, err
}

func IsMounted(config *sdkConfig.Config, part *sdkPartitions.Partition) (bool, error) {
	if part == nil {
		return false, fmt.Errorf("nil partition")
	}

	if part.MountPoint == "" {
		return false, nil
	}
	// Using IsLikelyNotMountPoint seams to be safe as we are not checking
	// for bind mounts here
	notMnt, err := config.Mounter.IsLikelyNotMountPoint(part.MountPoint)
	if err != nil {
		return false, err
	}
	return !notMnt, nil
}

// GetTempDir returns the dir for storing related temporal files
// It will respect TMPDIR and use that if exists, fallback to try the persistent partition if its mounted
// and finally the default /tmp/ dir
// suffix is what is appended to the dir name elemental-suffix. If empty it will randomly generate a number
func GetTempDir(config *sdkConfig.Config, suffix string) string {
	// if we got a TMPDIR var, respect and use that
	if suffix == "" {
		// math/rand's global source has been auto-seeded since Go 1.20,
		// so a plain Uint32() is enough for a unique-per-call suffix.
		suffix = strconv.Itoa(int(random.Uint32()))
	}
	elementalTmpDir := fmt.Sprintf("elemental-%s", suffix)
	dir := os.Getenv("TMPDIR")
	if dir != "" {
		config.Logger.Debugf("Got tmpdir from TMPDIR var: %s", dir)
		return filepath.Join(dir, elementalTmpDir)
	}
	parts, err := partitions.GetAllPartitions(&config.Logger)
	if err != nil {
		config.Logger.Debug("Could not get partitions, defaulting to /tmp")
		return filepath.Join("/", "tmp", elementalTmpDir)
	}
	// Check persistent and if its mounted
	ep := v1.NewElementalPartitionsFromList(parts)
	persistent := ep.Persistent
	if persistent != nil {
		if mnt, _ := IsMounted(config, persistent); mnt {
			config.Logger.Debugf("Using tmpdir on persistent volume: %s", persistent.MountPoint)
			return filepath.Join(persistent.MountPoint, "tmp", elementalTmpDir)
		}
	}
	config.Logger.Debug("Could not get any valid tmpdir, defaulting to /tmp")
	return filepath.Join("/", "tmp", elementalTmpDir)
}

// IsLocalURI returns true if the uri has "file" scheme or no scheme and URI is
// not prefixed with a domain (container registry style). Returns false otherwise.
// Error is not nil only if the url can't be parsed.
func IsLocalURI(uri string) (bool, error) {
	u, err := url.Parse(uri)
	if err != nil {
		return false, err
	}
	if u.Scheme == "file" {
		return true, nil
	}
	if u.Scheme == "" {
		// Check first part of the path is not a domain (e.g. registry.suse.com/elemental)
		// reference.ParsedNamed expects a <domain>[:<port>]/<path>[:<tag>] form.
		if _, err = reference.ParseNamed(uri); err != nil {
			return true, nil
		}
	}
	return false, nil
}

// IsHTTPURI returns true if the uri has "http" or "https" scheme, returns false otherwise.
// Error is not nil only if the url can't be parsed.
func IsHTTPURI(uri string) (bool, error) {
	u, err := url.Parse(uri)
	if err != nil {
		return false, err
	}
	if u.Scheme == "http" || u.Scheme == "https" {
		return true, nil
	}
	return false, nil
}

// GetSource copies given source to destination, if source is a local path it simply
// copies files, if source is a remote URL it tries to download URL to destination.
func GetSource(config *sdkConfig.Config, source string, destination string) error {
	local, err := IsLocalURI(source)
	if err != nil {
		config.Logger.Errorf("Not a valid url: %s", source)
		return err
	}

	err = vfs.MkdirAll(config.Fs, filepath.Dir(destination), cnst.DirPerm)
	if err != nil {
		config.Logger.Debugf("Failed creating dir %s: %s\n", filepath.Dir(destination), err.Error())
		return err
	}
	if local {
		u, _ := url.Parse(source)
		_, err := config.Fs.Stat(u.Path)
		if err != nil {
			return fmt.Errorf("source %s does not exist", source)
		}
		err = CopyFile(config.Fs, u.Path, destination)
		if err != nil {
			config.Logger.Debugf("error copying source from %s to %s: %s\n", source, destination, err.Error())
			return err
		}
	} else {
		err = config.Client.GetURL(config.Logger, source, destination)
		if err != nil {
			return err
		}
	}
	return nil
}

// ValidContainerReferece returns true if the given string matches
// a container registry reference, false otherwise
func ValidContainerReference(ref string) bool {
	if _, err := reference.ParseNormalizedNamed(ref); err != nil {
		return false
	}
	return true
}

// ValidTaggedContainerReferece returns true if the given string matches
// a container registry reference including a tag, false otherwise.
func ValidTaggedContainerReference(ref string) bool {
	n, err := reference.ParseNormalizedNamed(ref)
	if err != nil {
		return false
	}
	if reference.IsNameOnly(n) {
		return false
	}
	return true
}

// FindFileWithPrefix looks for a file in the given path matching one of the given
// prefixes. Returns the found file path including the given path. It does not
// check subfolders recusively
func FindFileWithPrefix(fs sdkFs.KairosFS, path string, prefixes ...string) (string, error) {
	files, err := fs.ReadDir(path)
	if err != nil {
		return "", err
	}
	for _, f := range files {
		if f.IsDir() {
			continue
		}
		for _, p := range prefixes {
			if strings.HasPrefix(f.Name(), p) {
				info, _ := f.Info()
				if info.Mode()&os.ModeSymlink == os.ModeSymlink {
					found, err := fs.Readlink(filepath.Join(path, f.Name()))
					if err == nil {
						if !filepath.IsAbs(found) {
							found = filepath.Join(path, found)
						}
						if exists, _ := fsutils.Exists(fs, found); exists {
							return found, nil
						}
					}
				} else {
					return filepath.Join(path, f.Name()), nil
				}
			}
		}
	}
	return "", fmt.Errorf("no file found with prefixes: %v", prefixes)
}

// CalcFileChecksum opens the given file and returns the sha256 checksum of it.
func CalcFileChecksum(fs sdkFs.KairosFS, fileName string) (string, error) {
	f, err := fs.Open(fileName)
	if err != nil {
		return "", err
	}
	defer f.Close()

	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}

	return fmt.Sprintf("%x", h.Sum(nil)), nil
}

// FindCommand will search for the command(s) in the options given to find the current command
// If it cant find it returns the default value give. Useful for the same binaries with different names across OS
func FindCommand(fs sdkFs.KairosFS, defaultPath string, options []string) string {
	for _, p := range options {
		// If its a full path, check if it exists directly
		if strings.Contains(p, "/") {
			d, err := fs.Stat(p)
			if err != nil {
				continue
			}
			if d.IsDir() {
				continue
			}
			m := d.Mode()
			// Check if its executable
			if m&0111 != 0 {
				return p
			}
		} else {
			path, err := exec.LookPath(p)
			if err == nil {
				return path
			}
		}
	}

	// Otherwise return default
	return defaultPath
}

// IsUki returns true if the system is running in UKI mode. Checks the cmdline as UKI artifacts have the rd.immucore.uki flag
func IsUki() bool {
	cmdline, _ := os.ReadFile("/proc/cmdline")
	return strings.Contains(string(cmdline), "rd.immucore.uki")
}

// IsUkiWithFs checks if the system is running in UKI mode
// by checking the kernel command line for the rd.immucore.uki flag
// Uses a sdkFs.KairosFS interface to allow for testing
func IsUkiWithFs(fs sdkFs.KairosFS) bool {
	cmdline, _ := fs.ReadFile("/proc/cmdline")
	return strings.Contains(string(cmdline), "rd.immucore.uki")
}

const (
	UkiHDD            state.Boot = "uki_boot_mode"
	UkiRemovableMedia state.Boot = "uki_install_mode"
)

// UkiBootMode will return where the system is running from, either HDD or RemovableMedia
// HDD means we are booting from an already installed system
// RemovableMedia means we are booting from a live media like a CD or USB
func UkiBootMode() state.Boot {
	if IsUki() {
		_, err := os.Stat("/run/cos/uki_boot_mode")
		if err == nil {
			return UkiHDD
		}
		return UkiRemovableMedia
	}
	return state.Unknown
}

// SystemdBootConfReader reads a systemd-boot conf file and returns a map with the key/value pairs
// TODO: Move this to the sdk with the FS interface
func SystemdBootConfReader(vfs sdkFs.KairosFS, filePath string) (map[string]string, error) {
	file, err := vfs.Open(filePath)
	if err != nil {
		return nil, err
	}
	defer func(file fs.File) {
		_ = file.Close()
	}(file)

	result := make(map[string]string)
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := scanner.Text()
		parts := strings.SplitN(line, " ", 2)
		if len(parts) == 2 {
			result[parts[0]] = parts[1]
		}
		if len(parts) == 1 {
			result[parts[0]] = ""
		}
	}

	if err := scanner.Err(); err != nil {
		return nil, err
	}

	return result, nil
}

// SystemdBootConfWriter writes a map to a systemd-boot conf file
// TODO: Move this to the sdk with the FS interface
func SystemdBootConfWriter(fs sdkFs.KairosFS, filePath string, conf map[string]string) error {
	file, err := fs.Create(filePath)
	if err != nil {
		return err
	}
	defer func(file *os.File) {
		_ = file.Close()
	}(file)

	writer := bufio.NewWriter(file)
	for k, v := range conf {
		if v == "" {
			_, err = fmt.Fprintf(writer, "%s \n", k)
		} else {
			_, err = fmt.Fprintf(writer, "%s %s\n", k, v)
		}
		if err != nil {
			return err
		}
	}

	return writer.Flush()
}

// CheckFailedInstallation checks if the state file if present, and if it is, it will return true and the error with the file content indicating why we should abort the installation
func CheckFailedInstallation(stateFile string) (bool, error) {
	if _, err := os.Stat(stateFile); err == nil {
		content, err := os.ReadFile(stateFile)
		if err != nil {
			return true, err
		}
		return true, fmt.Errorf("installation failed: %s", string(content))
	}
	return false, nil
}

// AddBootAssessment adds boot assessment to files by appending +3 to the name
// Only for files that dont have it already as those are the ones upgraded
// Existing files that have a boot assessment will be left as is
// This should be called during install, upgrade and reset
// Mainly everything that updates the config files to point to a new artifact we need to reset the boot assessment
// as its a new artifact that needs to be assessed
func AddBootAssessment(fs sdkFs.KairosFS, artifactDir string, logger logger.KairosLogger) error {
	return fsutils.WalkDirFs(fs, artifactDir, func(path string, info os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		// Only do files that are conf files but dont match the loader.conf
		if !info.IsDir() && filepath.Ext(path) == ".conf" && !strings.Contains(info.Name(), "loader.conf") {
			dir := filepath.Dir(path)
			ext := filepath.Ext(path)
			base := strings.TrimSuffix(filepath.Base(path), ext)
			// Lets check if the file has a boot assessment already. If it does, we dont need to do anything
			// If it matches continue
			re := regexp.MustCompile(`\+\d+(-\d+)?$`)
			if re.MatchString(base) {
				logger.Logger.Debug().Str("file", path).Msg("Boot assessment already present in file")
				return nil
			}
			newBase := fmt.Sprintf("%s+3%s", base, ext)
			newPath := filepath.Join(dir, newBase)
			logger.Logger.Debug().Str("from", path).Str("to", newPath).Msg("Enabling boot assessment")
			err = fs.Rename(path, newPath)
			if err != nil {
				logger.Logger.Err(err).Str("from", path).Str("to", newPath).Msg("Error renaming file")
				return err
			}
		}

		return nil
	})
}

func ReadAssessmentFromEntry(fs sdkFs.KairosFS, entry string, logger logger.KairosLogger) (string, error) {
	// Read current config for boot assessment from current config. We should already have the final config name
	// Fix fallback and cos pointing to passive and active
	if strings.HasPrefix(entry, "fallback") {
		entry = strings.Replace(entry, "fallback", "passive", 1)
	}
	if strings.HasPrefix(entry, "cos") {
		entry = strings.Replace(entry, "cos", "active", 1)
	}
	efiPart, err := partitions.GetEfiPartition(&logger)
	if err != nil {
		return "", err
	}
	// We only want the ones that match the assessment
	currentfile, err := fsutils.GlobFs(fs, filepath.Join(efiPart.MountPoint, "loader/entries", entry+"+*.conf"))
	if err != nil {
		return "", err
	}
	if len(currentfile) == 0 {
		return "", nil
	}
	if len(currentfile) > 1 {
		return "", fmt.Errorf(cnst.MultipleEntriesAssessmentError, entry)
	}
	re := regexp.MustCompile(`(\+\d+(-\d+)?)\.conf$`)
	if !re.MatchString(currentfile[0]) {
		logger.Logger.Debug().Str("file", currentfile[0]).Msg(cnst.NoBootAssessmentWarning)
		return "", nil
	}
	return re.FindStringSubmatch(currentfile[0])[1], nil
}

// GetMajorImageVersion reads the MajorImageVersion field from the PE optional header
// of the EFI binary at path. Used to determine the version of systemd-boot.
func GetMajorImageVersion(path string) (uint16, error) {
	f, err := pe.Open(path)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	header, ok := f.OptionalHeader.(*pe.OptionalHeader64)
	if !ok {
		return 0, fmt.Errorf("unexpected PE optional header type for %s", path)
	}
	return header.MajorImageVersion, nil
}

// IsMountReadOnly checks if the given mountpoint is mounted as read-only
func IsMountReadOnly(mountpoint string) bool {
	var stat syscall.Statfs_t
	err := syscall.Statfs(mountpoint, &stat)
	if err != nil {
		return false
	}
	return stat.Flags&unix.ST_RDONLY != 0
}
