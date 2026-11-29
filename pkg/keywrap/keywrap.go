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

	// A previous key, while rotating: envelopes it sealed still open, and new
	// ones are sealed with the active key above. At most one may be set.
	PreviousMasterKeyEnvVar     = "APEXLOAD_WRAPPING_PREVIOUS_MASTER_KEY"
	PreviousKeyVaultKeyIDEnvVar = "APEXLOAD_WRAPPING_PREVIOUS_KEY_VAULT_KEY_ID"
	PreviousKMSKeyIDEnvVar      = "APEXLOAD_WRAPPING_PREVIOUS_KMS_KEY_ID"
)

// ErrUnwrapAuthentication reports that a wrapped key cannot be opened with the
// configured key: the envelope failed authentication (it was sealed under a
// different master key, or for a different context) or it names a different
// provider key. Retrying with the same key cannot succeed, so callers may treat
// it as permanent; an unreachable key service never returns it.
var ErrUnwrapAuthentication = errors.New("wrapped key cannot be opened with the configured key")

// ErrKeyServiceRefused reports that the key service refuses the key itself,
// not the envelope, in a way retrying does not change: the key is disabled,
// deleted or pending deletion, or this identity may not use it. Unlike
// ErrUnwrapAuthentication it says nothing about which key sealed the
// envelope. A key ring reports it only when its ACTIVE key is refused.
var ErrKeyServiceRefused = errors.New("the key service refuses the wrapping key (disabled, deleted, or access denied)")

// ErrEnvelopeUnusable reports that no configured key can open this envelope,
// for a reason that is the envelope's, not this caller's access to its active
// key: the envelope lacks a binding its key requires (an AWS KMS ciphertext
// without its encryption context), or the key ring's active key rejected it
// and the key that sealed it (a previous key) is refused by its key service.
// Retrying does not change it.
var ErrEnvelopeUnusable = errors.New("the wrapped key cannot be opened: the key that sealed it is refused, or the envelope lacks a binding its key requires")

// envelopeUnusable marks err as ErrEnvelopeUnusable, keeping its message.
type envelopeUnusable struct{ error }

func (e envelopeUnusable) Unwrap() error { return e.error }

func (e envelopeUnusable) Is(target error) bool { return target == ErrEnvelopeUnusable }

// KeyRingError is a key ring's unwrap failure: Active is the active key's own
// error, Previous each previous key's, in order. It reads (Error, errors.Is)
// as the joined errors, permanent only as joinKeyRingUnwrapErrors decides.
type KeyRingError struct {
	Active   error
	Previous []error
	joined   error
}

func (e *KeyRingError) Error() string { return e.joined.Error() }

func (e *KeyRingError) Unwrap() error { return e.joined }

type WrappedKey struct {
	Ciphertext string         `json:"ciphertext"`
	Metadata   map[string]any `json:"metadata"`
}

type KeyWrapper interface {
	WrapKey(context.Context, []byte, []byte) (WrappedKey, error)
	UnwrapKey(context.Context, WrappedKey, []byte) ([]byte, error)
}
