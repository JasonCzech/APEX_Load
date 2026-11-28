package api

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/jasonczech/apexload/pkg/internal/boundedtext"
	"github.com/jasonczech/apexload/pkg/keywrap"
	"github.com/jasonczech/apexload/pkg/scrub"
)

// HA-05, at start-up: every controller of an installation must use the same
// wrapping key, or the replica with another key cannot open what the others
// sealed (run adoption credentials, secrets). The installation records a key
// canary, a random value sealed by the first controller that checks, in
// app_settings. A controller whose key cannot open it does not contend for
// execution leadership and reports the metadata store not ready, with a clear
// error, instead of leading and holding every continue-policy run it cannot
// adopt.
//
// Before recording the first canary a controller tries its key on data the
// installation already sealed (sealedDataProbe): when it opens none of it and
// is refused by some, its key is not the installation's and it records nothing.
// With no sealed data yet any key is as good as another: nothing it could not
// open exists, and the first key recorded defines the installation from then
// on.
//
// The canary is opened through the configured wrapper. When a previous key is
// configured (keywrap.NewConfiguredKeyWrapper builds a key ring), a canary
// the previous key sealed is accepted and sealed again under the active key,
// so the previous key can be retired later. Only an authentication failure
// (keywrap.ErrUnwrapAuthentication) is a mismatch. A key service that cannot be
// reached is retried; after wrappingKeyCheckTransientGrace of such failures
// in a row the controller contends unverified (run adoption still classifies
// each run's key failure), but never once a mismatch was seen in this process.
// An operator who replaced the key on purpose, knowing what the old one
// sealed is lost, sets APEXLOAD_WRAPPING_KEY_REBIND=1: the first check of the
// process then records a new canary, and readiness reports it degraded while
// the variable is set.
const (
	installationWrappingKeyCanarySetting = "installation_wrapping_key_canary_v1"
	wrappingKeyRebindEnvVar              = "APEXLOAD_WRAPPING_KEY_REBIND"
	wrappingKeyCheckTransientGrace       = 30 * time.Second
	wrappingKeyCheckMismatchRetry        = 30 * time.Second
	wrappingKeyCanaryBytes               = 32
	// maxSealedDataProbes bounds the key-service calls of the probe.
	maxSealedDataProbes = 16
)

var installationWrappingKeyCanaryAAD = []byte("apexload/installation-wrapping-key-canary/v1")

// errInstallationWrappingKeyMismatch means the configured wrapping key cannot
// open the installation's key canary or the data it already sealed.
var errInstallationWrappingKeyMismatch = errors.New("the configured wrapping key is not the key this installation's other controllers use")

// wrappingKeyMismatchGuidance is logged beside a mismatch, outside any
// scrubbed field, so the variable names stay readable.
const wrappingKeyMismatchGuidance = "configure the same APEXLOAD_WRAPPING_MASTER_KEY, APEXLOAD_WRAPPING_KEY_VAULT_KEY_ID or APEXLOAD_WRAPPING_KMS_KEY_ID on every controller (a previous key may be added with APEXLOAD_WRAPPING_PREVIOUS_MASTER_KEY, APEXLOAD_WRAPPING_PREVIOUS_KEY_VAULT_KEY_ID or APEXLOAD_WRAPPING_PREVIOUS_KMS_KEY_ID while rotating), or, to adopt this key and lose what the old one sealed, start one controller once with " + wrappingKeyRebindEnvVar + "=1"

// installationKeyCanaryStore is the app_settings access the check needs.
type installationKeyCanaryStore interface {
	GetSetting(key string) (string, error)
	CompareAndSwapSetting(key, expected, value string) (bool, error)
}

// sealedDataProbe tries wrapper on data the installation already sealed. It
// reports how many items opened and how many refused the key; err is any
// other failure (a key service that cannot be reached).
type sealedDataProbe func(ctx context.Context, wrapper keywrap.KeyWrapper) (opened, refused int, err error)

// verifyInstallationWrappingKey is verifyInstallationWrappingKeyWithProbe
// without a sealed-data probe.
func verifyInstallationWrappingKey(ctx context.Context, store installationKeyCanaryStore, wrapper keywrap.KeyWrapper, rebind bool) error {
	return verifyInstallationWrappingKeyWithProbe(ctx, store, wrapper, rebind, nil)
}

// verifyInstallationWrappingKeyWithProbe checks wrapper against the
// installation's key canary, recording one when none exists and probe finds no
// sealed data that refuses the key. It returns nil when the key opens it, an
// error wrapping errInstallationWrappingKeyMismatch when it cannot (unless
// rebind records a new canary), and any other error when the check could not
// be made (a key service or database that cannot be reached).
func verifyInstallationWrappingKeyWithProbe(ctx context.Context, store installationKeyCanaryStore, wrapper keywrap.KeyWrapper, rebind bool, probe sealedDataProbe) error {
	if store == nil || wrapper == nil {
		return nil
	}
	for attempt := 0; attempt < 3; attempt++ {
		raw, err := store.GetSetting(installationWrappingKeyCanarySetting)
		if err != nil {
			return fmt.Errorf("read the installation key canary: %w", err)
		}
		if strings.TrimSpace(raw) == "" {
			if probe != nil && !rebind {
				opened, refused, err := probe(ctx, wrapper)
				if err != nil {
					return fmt.Errorf("try the wrapping key on the installation's sealed data: %w", err)
				}
				if refused > 0 && opened == 0 {
					return fmt.Errorf("%w: it cannot open the %d sealed item(s) of this installation it tried", errInstallationWrappingKeyMismatch, refused)
				}
			}
			// The first controller to check records the canary; one that
			// loses the race checks the winner's.
			swapped, err := recordInstallationKeyCanary(ctx, store, wrapper, "")
			if err != nil || swapped {
				return err
			}
			continue
		}
		var wrapped keywrap.WrappedKey
		var plaintext []byte
		openErr := json.Unmarshal([]byte(raw), &wrapped)
		if openErr != nil {
			openErr = fmt.Errorf("%w: the canary is unreadable", keywrap.ErrUnwrapAuthentication)
		} else {
			plaintext, openErr = wrapper.UnwrapKey(ctx, wrapped, installationWrappingKeyCanaryAAD)
		}
		if errors.Is(openErr, keywrap.ErrUnwrapAuthentication) {
			if !rebind {
				return fmt.Errorf("%w: it cannot open the installation key canary: %w", errInstallationWrappingKeyMismatch, openErr)
			}
			swapped, err := recordInstallationKeyCanary(ctx, store, wrapper, raw)
			if err != nil {
				return err
			}
			if swapped {
				slog.Warn("recorded a new installation key canary for this controller's wrapping key; what the previous key sealed cannot be opened", "env", wrappingKeyRebindEnvVar)
				return nil
			}
			continue
		}
		if openErr != nil {
			return fmt.Errorf("open the installation key canary: %w", openErr)
		}
		rewrapUnderActiveKey(ctx, store, wrapper, raw, wrapped, plaintext)
		clear(plaintext)
		return nil
	}
	return errors.New("the installation key canary changed while it was checked")
}

// recordInstallationKeyCanary seals a new canary and stores it in place of
// expected ("" when there is none). It reports whether it was stored.
func recordInstallationKeyCanary(ctx context.Context, store installationKeyCanaryStore, wrapper keywrap.KeyWrapper, expected string) (bool, error) {
	canary := make([]byte, wrappingKeyCanaryBytes)
	if _, err := rand.Read(canary); err != nil {
		return false, err
	}
	defer clear(canary)
	wrapped, err := wrapper.WrapKey(ctx, canary, installationWrappingKeyCanaryAAD)
	if err != nil {
		return false, fmt.Errorf("seal the installation key canary: %w", err)
	}
	encoded, err := json.Marshal(wrapped)
	if err != nil {
		return false, err
	}
	swapped, err := store.CompareAndSwapSetting(installationWrappingKeyCanarySetting, expected, string(encoded))
	if err != nil {
		return false, fmt.Errorf("record the installation key canary: %w", err)
	}
	return swapped, nil
}

// rewrapUnderActiveKey seals the canary again under a key ring's active key
// when only a previous key opens it, so retiring that key later does not make
// the canary unreadable. It is best effort: a lost race leaves the other
// controller's canary, and a failure is retried at the next start.
func rewrapUnderActiveKey(ctx context.Context, store installationKeyCanaryStore, wrapper keywrap.KeyWrapper, raw string, wrapped keywrap.WrappedKey, plaintext []byte) {
	ring, ok := wrapper.(*keywrap.KeyRingWrapper)
	if !ok {
		return
	}
	active, err := ring.Active().UnwrapKey(ctx, wrapped, installationWrappingKeyCanaryAAD)
	if err == nil {
		clear(active)
		return
	}
	if !errors.Is(err, keywrap.ErrUnwrapAuthentication) {
		return
	}
	rewrapped, err := ring.WrapKey(ctx, plaintext, installationWrappingKeyCanaryAAD)
	if err != nil {
		slog.Warn("could not seal the installation key canary under the active wrapping key", "error", err)
		return
	}
	encoded, err := json.Marshal(rewrapped)
	if err != nil {
		return
	}
	if _, err := store.CompareAndSwapSetting(installationWrappingKeyCanarySetting, raw, string(encoded)); err != nil {
		slog.Warn("could not record the installation key canary under the active wrapping key", "error", err)
	}
}

// installationSealedDataProbe tries wrapper on what this installation already
// sealed under its wrapping key: the authoring receipt credential key and the
// run supervision tokens of stored continue-policy runs (kept after the runs
// end), at most maxSealedDataProbes items.
func (s *Server) installationSealedDataProbe(ctx context.Context, wrapper keywrap.KeyWrapper) (opened, refused int, err error) {
	try := func(wrapped keywrap.WrappedKey, aad []byte) error {
		plaintext, err := wrapper.UnwrapKey(ctx, wrapped, aad)
		switch {
		case err == nil:
			clear(plaintext)
			opened++
		case errors.Is(err, keywrap.ErrUnwrapAuthentication):
			refused++
		default:
			return err
		}
		return nil
	}
	if s.store != nil {
		raw, err := s.store.GetSetting(authoringReceiptCredentialKeySetting)
		if err != nil {
			return opened, refused, fmt.Errorf("read the authoring receipt credential key: %w", err)
		}
		var wrapped keywrap.WrappedKey
		if strings.TrimSpace(raw) != "" && json.Unmarshal([]byte(raw), &wrapped) == nil && strings.TrimSpace(wrapped.Ciphertext) != "" {
			if err := try(wrapped, []byte(authoringReceiptCredentialKeyAAD)); err != nil {
				return opened, refused, err
			}
		}
	}
	if s.runner == nil {
		return opened, refused, nil
	}
	type sealedToken struct {
		testID     string
		generation uint64
		token      keywrap.WrappedKey
	}
	var tokens []sealedToken
	s.runner.mu.RLock()
	for _, test := range s.runner.tests {
		if len(tokens) >= maxSealedDataProbes {
			break
		}
		checkpoint, present, err := decodeRunContinuityCheckpoint(test.continuityCheckpoint)
		if err != nil || !present || strings.TrimSpace(checkpoint.RunSupervisionToken.Ciphertext) == "" {
			continue
		}
		tokens = append(tokens, sealedToken{testID: test.ID, generation: checkpoint.ExecutionGeneration, token: checkpoint.RunSupervisionToken})
	}
	s.runner.mu.RUnlock()
	for _, sealed := range tokens {
		if err := try(sealed.token, runSupervisionTokenAAD(sealed.testID, sealed.generation)); err != nil {
			return opened, refused, err
		}
	}
	return opened, refused, nil
}

// wrappingKeyCheck is this controller's verification state, read by
// readiness.
type wrappingKeyCheck struct {
	mu       sync.Mutex
	mismatch error
	// rebindSet is whether APEXLOAD_WRAPPING_KEY_REBIND was set at the check;
	// rebindUsed, that a check of this process already had the chance to
	// rebind, so no later one does.
	rebindSet  bool
	rebindUsed bool
	// recheck, when set, replaces wrappingKeyCheckMismatchRetry (tests only).
	recheck time.Duration
}

func (c *wrappingKeyCheck) record(mismatch error) {
	c.mu.Lock()
	c.mismatch = mismatch
	c.mu.Unlock()
}

// mismatchError is the recorded mismatch, or nil.
func (c *wrappingKeyCheck) mismatchError() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.mismatch
}

func (c *wrappingKeyCheck) rebindRequested() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.rebindSet
}

func (c *wrappingKeyCheck) mismatchRetry() time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.recheck > 0 {
		return c.recheck
	}
	return wrappingKeyCheckMismatchRetry
}

// awaitInstallationWrappingKey blocks until this controller's wrapping key is
// verified against the installation, returning true, or ctx ends, returning
// false. A mismatch keeps it waiting (rechecked every
// wrappingKeyCheckMismatchRetry, in case the canary is rebound) and is
// reported by readiness; once one was seen, the controller never contends
// unverified. A check that cannot be made is retried; after
// wrappingKeyCheckTransientGrace of such failures in a row, with no mismatch
// seen, the controller goes on unverified. A rebind requested with
// APEXLOAD_WRAPPING_KEY_REBIND applies to the first check only.
func (s *Server) awaitInstallationWrappingKey(ctx context.Context) bool {
	if s == nil || s.runner == nil || s.runner.continuityKeyWrapper == nil {
		return true
	}
	store, ok := s.store.(installationKeyCanaryStore)
	if !ok || store == nil {
		return true
	}
	requested := envBool(wrappingKeyRebindEnvVar)
	s.wrappingKey.mu.Lock()
	s.wrappingKey.rebindSet = requested
	rebind := requested && !s.wrappingKey.rebindUsed
	s.wrappingKey.rebindUsed = s.wrappingKey.rebindUsed || requested
	s.wrappingKey.mu.Unlock()
	if rebind {
		slog.Warn("the wrapping key canary will be recorded again for this controller's key if it does not match; unset the variable once the controller has started", "env", wrappingKeyRebindEnvVar)
	}
	var transientSince time.Time
	mismatchSeen := false
	delay := time.Second
	reported := false
	for {
		err := verifyInstallationWrappingKeyWithProbe(ctx, store, s.runner.continuityKeyWrapper, rebind, s.installationSealedDataProbe)
		// The rebind applies to one check of this process, never to a later one.
		rebind = false
		if err == nil {
			s.wrappingKey.record(nil)
			if reported {
				slog.Info("the configured wrapping key now matches this installation; contending for execution leadership")
			}
			return true
		}
		wait := delay
		if errors.Is(err, errInstallationWrappingKeyMismatch) {
			mismatchSeen, transientSince = true, time.Time{}
			s.wrappingKey.record(err)
			if !reported {
				slog.Error("refusing execution leadership: wrapping key mismatch",
					"error", boundedtext.TruncateUTF8(scrub.Value(err.Error(), scrub.Policy{}), 2048),
					"remediation", wrappingKeyMismatchGuidance)
				reported = true
			}
			wait = s.wrappingKey.mismatchRetry()
		} else {
			if transientSince.IsZero() {
				transientSince = time.Now()
			}
			switch {
			case mismatchSeen:
				// The key was refused before; an outage proves nothing new.
				slog.Warn("could not recheck the wrapping key against this installation; still refusing execution leadership", "error", err)
				wait = s.wrappingKey.mismatchRetry()
			case time.Since(transientSince) >= wrappingKeyCheckTransientGrace:
				slog.Warn("could not verify the wrapping key against this installation; contending for execution leadership unverified", "error", err)
				return true
			default:
				slog.Warn("could not verify the wrapping key against this installation yet", "error", err)
				delay = min(2*delay, 10*time.Second)
			}
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return false
		case <-timer.C:
		}
	}
}
