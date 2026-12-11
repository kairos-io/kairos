package signatures

import (
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	iofs "io/fs"
	"strings"

	"github.com/kairos-io/kairos/v4/sdk/types/fs"
)

// UpgradeSignersFile lists the certificates, by SHA-256 fingerprint, that the
// running image allows an upgrade to be signed by in place of the certificate
// it booted with. One fingerprint per line; blank lines and lines starting
// with # are ignored.
//
// A fingerprint is that of the signing certificate itself, not of a CA above
// it. The agent compares it with the db certificate that verifies the image's
// signature, and that verification does not follow certificate chains, so the
// signing certificate must be enrolled in db. A certificate that only chains to
// a CA in db boots in the firmware but is not accepted. Compute the value with
// "openssl x509 -in cert.pem -outform der | sha256sum".
//
// The list is trusted because it comes from the signed image on the root
// tmpfs. That does not hold if /etc/kairos or /etc is listed in
// PERSISTENT_STATE_PATHS or CUSTOM_BIND_MOUNTS: the persisted copy survives
// later releases, so those paths must not be persisted.
const UpgradeSignersFile = "/etc/kairos/upgrade-signers"

// Fingerprint returns the lower-case hex SHA-256 of the certificate's DER
// encoding.
func Fingerprint(cert *x509.Certificate) string {
	sum := sha256.Sum256(cert.Raw)
	return hex.EncodeToString(sum[:])
}

// NormalizeFingerprint strips colons from s, lower-cases it and checks that
// what remains is exactly 64 hex digits, the form Fingerprint returns.
func NormalizeFingerprint(s string) (string, error) {
	n := strings.ToLower(strings.ReplaceAll(s, ":", ""))
	if len(n) != sha256.Size*2 {
		return "", fmt.Errorf("fingerprint %q has %d hex digits, want %d", s, len(n), sha256.Size*2)
	}
	if _, err := hex.DecodeString(n); err != nil {
		return "", fmt.Errorf("fingerprint %q is not hexadecimal: %w", s, err)
	}
	return n, nil
}

// ReadUpgradeSigners returns the normalized fingerprints listed in the file at
// path, without duplicates and in order of first appearance. A missing file
// yields nil and no error. An invalid line fails with an error naming the path
// and the 1-based line number.
func ReadUpgradeSigners(fs fs.KairosFS, path string) ([]string, error) {
	data, err := fs.ReadFile(path)
	if err != nil {
		if errors.Is(err, iofs.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("reading %s: %w", path, err)
	}

	var out []string
	seen := map[string]struct{}{}
	for i, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fp, err := NormalizeFingerprint(line)
		if err != nil {
			return nil, fmt.Errorf("%s line %d: %w", path, i+1, err)
		}
		if _, dup := seen[fp]; dup {
			continue
		}
		seen[fp] = struct{}{}
		out = append(out, fp)
	}
	return out, nil
}

// SignerPermitted returns the first certificate of target whose fingerprint
// equals that of any booted certificate or appears in allowed, and true. It
// returns nil and false when there is none. Every certificate that signs the
// running image may sign its successor, so a release signed additionally by a
// third-party key in db lets that key sign the next release.
func SignerPermitted(booted, target []*x509.Certificate, allowed []string) (*x509.Certificate, bool) {
	ok := map[string]struct{}{}
	for _, c := range booted {
		ok[Fingerprint(c)] = struct{}{}
	}
	for _, a := range allowed {
		ok[a] = struct{}{}
	}
	for _, c := range target {
		if _, found := ok[Fingerprint(c)]; found {
			return c, true
		}
	}
	return nil, false
}
