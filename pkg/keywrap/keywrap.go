// Package keywrap defines protocol-neutral envelope-key wrapping contracts.
package keywrap

import (
	"context"
	"errors"
)

const (
	MasterKeyEnvVar     = "APEXLOAD_WRAPPING_MASTER_KEY"
	KeyVaultKeyIDEnvVar = "APEXLOAD_WRAPPING_KEY_VAULT_KEY_ID"
	KMSKeyIDEnvVar      = "APEXLOAD_WRAPPING_KMS_KEY_ID"
)

// ErrUnwrapAuthentication reports that a wrapped key cannot be opened with the
// configured key: the envelope failed authentication (it was sealed under a
// different master key, or for a different context) or it names a different
// provider key. Retrying with the same key cannot succeed, so callers may treat
// it as permanent; an unreachable key service never returns it.
var ErrUnwrapAuthentication = errors.New("wrapped key cannot be opened with the configured key")

type WrappedKey struct {
	Ciphertext string         `json:"ciphertext"`
	Metadata   map[string]any `json:"metadata"`
}

type KeyWrapper interface {
	WrapKey(context.Context, []byte, []byte) (WrappedKey, error)
	UnwrapKey(context.Context, WrappedKey, []byte) ([]byte, error)
}
