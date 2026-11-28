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
// The canary is opened through the configured wrapper, so a key ring whose
// active key is new but whose previous key sealed the canary is accepted; the
// canary is then sealed again under the active key, so the previous key can be
// retired later. Only an authentication failure (keywrap.ErrUnwrapAuthentication)
// is a mismatch: a key service that cannot be reached is retried, and after
// wrappingKeyCheckTransientGrace the controller contends unverified (run
// adoption still classifies each run's key failure). An operator who replaced
// the key on purpose, knowing what the old one sealed is lost, sets
// APEXLOAD_WRAPPING_KEY_REBIND=1 for one start to record a new canary.
const (
	installationWrappingKeyCanarySetting = "installation_wrapping_key_canary_v1"
	wrappingKeyRebindEnvVar              = "APEXLOAD_WRAPPING_KEY_REBIND"
	wrappingKeyCheckTransientGrace       = 30 * time.Second
	wrappingKeyCheckMismatchRetry        = 30 * time.Second
	wrappingKeyCanaryBytes               = 32
)

var installationWrappingKeyCanaryAAD = []byte("apexload/installation-wrapping-key-canary/v1")

// errInstallationWrappingKeyMismatch means the configured wrapping key cannot
// open the installation's key canary.
var errInstallationWrappingKeyMismatch = errors.New("the configured wrapping key is not the key this installation's other controllers use (it cannot open the installation key canary); configure the same APEXLOAD_WRAPPING_MASTER_KEY, Key Vault or KMS key on every controller, or set " + wrappingKeyRebindEnvVar + "=1 once to adopt this key, losing what the old key sealed")

// installationKeyCanaryStore is the app_settings access the check needs.
type installationKeyCanaryStore interface {
	GetSetting(key string) (string, error)
	CompareAndSwapSetting(key, expected, value string) (bool, error)
}

// verifyInstallationWrappingKey checks wrapper against the installation's key
// canary, recording one when none exists. It returns nil when the key opens
// it, an error wrapping errInstallationWrappingKeyMismatch when it cannot
// (unless rebind records a new canary), and any other error when the check
// could not be made (a key service or database that cannot be reached).
func verifyInstallationWrappingKey(ctx context.Context, store installationKeyCanaryStore, wrapper keywrap.KeyWrapper, rebind bool) error {
	if store == nil || wrapper == nil {
		return nil
	}
	for attempt := 0; attempt < 3; attempt++ {
		raw, err := store.GetSetting(installationWrappingKeyCanarySetting)
		if err != nil {
			return fmt.Errorf("read the installation key canary: %w", err)
		}
		if strings.TrimSpace(raw) == "" {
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
				return fmt.Errorf("%w: %w", errInstallationWrappingKeyMismatch, openErr)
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

// wrappingKeyCheck is this controller's latest verification outcome, read by
// readiness.
type wrappingKeyCheck struct {
	mu       sync.Mutex
	mismatch error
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

// awaitInstallationWrappingKey blocks until this controller's wrapping key is
// verified against the installation, returning true, or ctx ends, returning
// false. A mismatch keeps it waiting (rechecked every
// wrappingKeyCheckMismatchRetry, in case the canary is rebound) and is
// reported by readiness. A check that cannot be made is retried for
// wrappingKeyCheckTransientGrace, then the controller goes on unverified.
func (s *Server) awaitInstallationWrappingKey(ctx context.Context) bool {
	if s == nil || s.runner == nil || s.runner.continuityKeyWrapper == nil {
		return true
	}
	store, ok := s.store.(installationKeyCanaryStore)
	if !ok || store == nil {
		return true
	}
	rebind := envBool(wrappingKeyRebindEnvVar)
	grace := time.Now().Add(wrappingKeyCheckTransientGrace)
	delay := time.Second
	reported := false
	for {
		err := verifyInstallationWrappingKey(ctx, store, s.runner.continuityKeyWrapper, rebind)
		if err == nil {
			s.wrappingKey.record(nil)
			if reported {
				slog.Info("the configured wrapping key now matches this installation; contending for execution leadership")
			}
			return true
		}
		wait := delay
		if errors.Is(err, errInstallationWrappingKeyMismatch) {
			s.wrappingKey.record(err)
			if !reported {
				slog.Error("refusing execution leadership: wrapping key mismatch", "error", boundedtext.TruncateUTF8(scrub.Value(err.Error(), scrub.Policy{}), 2048))
				reported = true
			}
			wait = wrappingKeyCheckMismatchRetry
		} else {
			if time.Now().After(grace) {
				slog.Warn("could not verify the wrapping key against this installation; contending for execution leadership unverified", "error", err)
				return true
			}
			slog.Warn("could not verify the wrapping key against this installation yet", "error", err)
			delay = min(2*delay, 10*time.Second)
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
