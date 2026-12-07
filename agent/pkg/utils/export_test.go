/*
Copyright © 2026 Kairos authors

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
	"github.com/sigstore/sigstore-go/pkg/root"
	"github.com/sigstore/sigstore-go/pkg/verify"
)

// SignatureEntry exposes the internal signatureEntry type to the utils_test package.
type SignatureEntry = signatureEntry

// NewSignatureEntry builds a SignatureEntry from an entity and its payload bytes.
// Used in tests to inject a VirtualSigstore-backed entity without an OCI registry.
func NewSignatureEntry(entity verify.SignedEntity, payload []byte) SignatureEntry {
	return signatureEntry{entity: entity, payload: payload}
}

// CosignVerifyEntriesForTest exposes cosignVerifyEntries to the utils_test package.
var CosignVerifyEntriesForTest = func(entries []SignatureEntry, certIdentity, certOIDCIssuer, imageDigest string, trusted root.TrustedMaterial) error {
	return cosignVerifyEntries(entries, certIdentity, certOIDCIssuer, imageDigest, trusted)
}
