package api

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jasonczech/apexload/pkg/internal/boundedtext"
	"github.com/jasonczech/apexload/pkg/keywrap"
	"github.com/jasonczech/apexload/pkg/scrub"
)

// HA-05, at start-up: every controller of an installation must use a wrapping
// key the installation knows, or the replica with another key cannot open what
// the others sealed (run adoption credentials, secrets).
//
// The installation keeps a set of key canaries in app_settings, one per key it
// has accepted, each a random value sealed under that key. A controller may
// contend for execution leadership only when its ACTIVE key opens at least one
// of them; otherwise it reports the metadata store not ready, logs the
// remediation, and waits. Canaries are only ever added, never rewrapped or
// replaced, except by an explicit REBIND.
//
//   - With no canary yet, the controller first tries its keys on data the
//     installation already sealed (installationSealedDataProbe). It records
//     nothing and refuses to lead when every configured key refuses an active
//     run's token, or when sealed data exists and none of it opens
//     (errInstallationWrappingKeyUnverified: either the key is wrong, or the
//     installation's key was replaced on purpose and the old data is
//     unreadable, which only a REBIND accepts). When some of it opens, older
//     data (ended runs, the authoring receipt key) that refuses the key only
//     warns: it may predate a deliberate key change. With no sealed data at
//     all any key is as good as another, and the first recorded defines the
//     installation.
//   - A configured PREVIOUS key (keywrap.NewConfiguredKeyWrapper builds a ring)
//     that opens no canary gets one sealed under it. This is how a rotation
//     registers the next key: phase 1 rolls out with the new key as previous,
//     phase 2 with the new key active and the old one previous. A mistyped new
//     key in phase 2 opens no canary and is refused; correctly configured
//     controllers, and old ones restarting mid-rollout, are never locked out.
//     A previous key whose canary could not be recorded (it cannot seal, the
//     store failed, or the set holds maxInstallationKeyCanaries already) is
//     reported by readiness (degraded) and retried in the background; a full
//     set is cleared by a REBIND with the intended keys configured.
//   - Only an authentication failure (keywrap.ErrUnwrapAuthentication) counts
//     against a key. A key service that cannot be reached is retried; after
//     wrappingKeyCheckTransientGrace of such failures in a row the controller
//     contends unverified, but never once a mismatch was seen in this process.
//   - APEXLOAD_WRAPPING_KEY_REBIND=1 replaces the set with a canary for the
//     active key at the first check of the process that completes; readiness
//     is degraded while the variable is set.
//   - A wrapping key that is configured but cannot be built keeps the
//     controller from leading (wrappingKeyCheck.configErr).
const (
	installationWrappingKeyCanariesSetting = "installation_wrapping_key_canaries_v2"
	// installationWrappingKeyCanarySetting is the single canary written before
	// the set; it is migrated into the set when read.
	installationWrappingKeyCanarySetting = "installation_wrapping_key_canary_v1"
	wrappingKeyRebindEnvVar              = "APEXLOAD_WRAPPING_KEY_REBIND"
	wrappingKeyCheckTransientGrace       = 30 * time.Second
	wrappingKeyCheckMismatchRetry        = 30 * time.Second
	wrappingKeyCanaryBytes               = 32
	// maxSealedDataProbes bounds the key-service calls of the probe.
	maxSealedDataProbes = 16
	// maxInstallationKeyCanaries bounds the set: each start may add one for
	// a previous key, and a mistyped one adds a useless canary.
	maxInstallationKeyCanaries = 32
)

var installationWrappingKeyCanaryAAD = []byte("apexload/installation-wrapping-key-canary/v1")

// unreadableKeyCanary stands for stored canaries that cannot be decoded: no
// key opens it, so only a REBIND replaces them.
const unreadableKeyCanary = "unreadable"

// errInstallationWrappingKeyMismatch means the configured wrapping key opens
// no canary of the installation, or no active run's sealed token.
var errInstallationWrappingKeyMismatch = errors.New("the configured wrapping key is not a key this installation knows")

// errInstallationWrappingKeyUnverified is the mismatch of a first check that
// found sealed data none of the configured keys opens.
var errInstallationWrappingKeyUnverified = errors.New("none of the installation's sealed data opens with the configured keys")

// wrappingKeyUnverifiedGuidance is logged beside errInstallationWrappingKeyUnverified.
const wrappingKeyUnverifiedGuidance = "either this controller has the wrong wrapping key (configure the installation's key), or the installation's key was replaced on purpose and what the old key sealed can no longer be opened: to accept that, stop the other controllers and start one once with " + wrappingKeyRebindEnvVar + "=1"

// wrappingKeyMismatchGuidance is logged beside a mismatch, outside any
// scrubbed field, so the variable names stay readable.
const wrappingKeyMismatchGuidance = "configure an active key the installation knows in APEXLOAD_WRAPPING_MASTER_KEY, APEXLOAD_WRAPPING_KEY_VAULT_KEY_ID or APEXLOAD_WRAPPING_KMS_KEY_ID; to rotate, first roll out the new key as APEXLOAD_WRAPPING_PREVIOUS_MASTER_KEY, APEXLOAD_WRAPPING_PREVIOUS_KEY_VAULT_KEY_ID or APEXLOAD_WRAPPING_PREVIOUS_KMS_KEY_ID, then make it active with the old key as previous; or, to adopt this key and lose what the old one sealed, stop the other controllers and start one once with " + wrappingKeyRebindEnvVar + "=1"

// installationKeyCanaryStore is the app_settings access the check needs.
type installationKeyCanaryStore interface {
	GetSetting(key string) (string, error)
	CompareAndSwapSetting(key, expected, value string) (bool, error)
}

// installationKeyCanaries is the stored set.
type installationKeyCanaries struct {
	Canaries []keywrap.WrappedKey `json:"canaries"`
}

// sealedDataProbe tries wrapper on data the installation already sealed. It
// reports how many items opened, how many active runs' tokens every
// configured key refused, and how many older items (ended runs, the authoring
// receipt key) it refused; err is any other failure (a key service that
// cannot be reached).
type sealedDataProbe func(ctx context.Context, wrapper keywrap.KeyWrapper) (opened, activeRefused, staleRefused int, err error)

// wrappingKeyCheckStatus is what a check that accepted the active key could
// not do: previous keys whose canary is not recorded, and whether the set was
// full.
type wrappingKeyCheckStatus struct {
	previousUnrecorded int
	canarySetFull      bool
}

// verifyInstallationWrappingKey is verifyInstallationWrappingKeyWithProbe
// without a sealed-data probe.
func verifyInstallationWrappingKey(ctx context.Context, store installationKeyCanaryStore, wrapper keywrap.KeyWrapper, rebind bool) error {
	return verifyInstallationWrappingKeyWithProbe(ctx, store, wrapper, rebind, nil)
}

// wrappingKeyParts splits a configured wrapper into its active key and its
// previous keys.
func wrappingKeyParts(wrapper keywrap.KeyWrapper) (keywrap.KeyWrapper, []keywrap.KeyWrapper) {
	if ring, ok := wrapper.(*keywrap.KeyRingWrapper); ok {
		return ring.Active(), ring.Previous()
	}
	return wrapper, nil
}

// verifyInstallationWrappingKeyWithProbe checks wrapper against the
// installation's canaries (see the comment above). It returns nil when the
// active key opens one, an error wrapping errInstallationWrappingKeyMismatch
// when it cannot (unless rebind replaces the set), and any other error when
// the check could not be made (a key service or database that cannot be
// reached).
func verifyInstallationWrappingKeyWithProbe(ctx context.Context, store installationKeyCanaryStore, wrapper keywrap.KeyWrapper, rebind bool, probe sealedDataProbe) error {
	_, err := verifyInstallationWrappingKeyStatus(ctx, store, wrapper, rebind, probe)
	return err
}

// verifyInstallationWrappingKeyStatus is verifyInstallationWrappingKeyWithProbe
// that also reports, when it accepts the key, what it could not record.
func verifyInstallationWrappingKeyStatus(ctx context.Context, store installationKeyCanaryStore, wrapper keywrap.KeyWrapper, rebind bool, probe sealedDataProbe) (wrappingKeyCheckStatus, error) {
	var status wrappingKeyCheckStatus
	if store == nil || wrapper == nil {
		return status, nil
	}
	active, previous := wrappingKeyParts(wrapper)
	for attempt := 0; attempt < 4; attempt++ {
		raw, set, err := loadInstallationKeyCanaries(store)
		if err != nil {
			return status, err
		}
		if rebind {
			swapped, err := storeInstallationKeyCanaries(ctx, store, raw, nil, active)
			if err != nil {
				return status, err
			}
			if !swapped {
				continue
			}
			slog.Warn("replaced the installation's wrapping key canaries with one for this controller's key; what other keys sealed cannot be opened", "env", wrappingKeyRebindEnvVar)
			rebind = false
			continue
		}
		if len(set.Canaries) == 0 {
			if probe != nil {
				opened, activeRefused, staleRefused, err := probe(ctx, wrapper)
				if err != nil {
					return status, fmt.Errorf("try the wrapping key on the installation's sealed data: %w", err)
				}
				if activeRefused > 0 {
					return status, fmt.Errorf("%w: no configured key opens the sealed token of %d active run(s)", errInstallationWrappingKeyMismatch, activeRefused)
				}
				if opened == 0 && staleRefused > 0 {
					return status, fmt.Errorf("%w: %w (%d item(s) tried)", errInstallationWrappingKeyMismatch, errInstallationWrappingKeyUnverified, staleRefused)
				}
				if staleRefused > 0 {
					slog.Warn("the configured wrapping key cannot open some older sealed data of this installation (ended runs or the authoring receipt key); recording its canary", "items", staleRefused, "opened", opened)
				}
			}
			swapped, err := storeInstallationKeyCanaries(ctx, store, raw, nil, active)
			if err != nil {
				return status, err
			}
			if !swapped {
				continue
			}
			continue
		}
		opens, err := keyOpensACanary(ctx, active, set.Canaries)
		if err != nil {
			return status, fmt.Errorf("open the installation's key canaries: %w", err)
		}
		if !opens {
			return status, fmt.Errorf("%w: the active key opens none of its %d key canaries", errInstallationWrappingKeyMismatch, len(set.Canaries))
		}
		status = wrappingKeyCheckStatus{}
		changed := false
		for _, key := range previous {
			opens, err := keyOpensACanary(ctx, key, set.Canaries)
			if err != nil {
				slog.Warn("could not check the previous wrapping key against the installation's canaries; it is retried", "error", err)
				status.previousUnrecorded++
				continue
			}
			if opens {
				continue
			}
			if len(set.Canaries) >= maxInstallationKeyCanaries {
				slog.Warn("the installation's wrapping key canary set is full; the previous key's canary is not recorded. Start one controller with the intended keys and "+wrappingKeyRebindEnvVar+"=1 to reset the set", "canaries", len(set.Canaries))
				status.previousUnrecorded++
				status.canarySetFull = true
				continue
			}
			swapped, err := storeInstallationKeyCanaries(ctx, store, raw, set.Canaries, key)
			if err != nil {
				slog.Warn("could not record a canary for the previous wrapping key; it is retried", "error", err)
				status.previousUnrecorded++
				continue
			}
			if swapped {
				slog.Info("recorded a wrapping key canary for the configured previous key")
			}
			changed = true
			break
		}
		if changed {
			continue
		}
		return status, nil
	}
	return status, errors.New("the installation's wrapping key canaries changed while they were checked")
}

// loadInstallationKeyCanaries reads the set, migrating a single canary of the
// earlier format into it.
func loadInstallationKeyCanaries(store installationKeyCanaryStore) (string, installationKeyCanaries, error) {
	var set installationKeyCanaries
	raw, err := store.GetSetting(installationWrappingKeyCanariesSetting)
	if err != nil {
		return "", set, fmt.Errorf("read the installation's key canaries: %w", err)
	}
	if strings.TrimSpace(raw) == "" {
		legacy, err := store.GetSetting(installationWrappingKeyCanarySetting)
		if err != nil {
			return "", set, fmt.Errorf("read the installation key canary: %w", err)
		}
		if strings.TrimSpace(legacy) == "" {
			return "", set, nil
		}
		var wrapped keywrap.WrappedKey
		if json.Unmarshal([]byte(legacy), &wrapped) != nil || strings.TrimSpace(wrapped.Ciphertext) == "" {
			// Unreadable: no key opens it, so only a REBIND replaces it.
			return "", installationKeyCanaries{Canaries: []keywrap.WrappedKey{{Ciphertext: unreadableKeyCanary}}}, nil
		}
		encoded, err := json.Marshal(installationKeyCanaries{Canaries: []keywrap.WrappedKey{wrapped}})
		if err != nil {
			return "", set, err
		}
		if _, err := store.CompareAndSwapSetting(installationWrappingKeyCanariesSetting, "", string(encoded)); err != nil {
			return "", set, fmt.Errorf("migrate the installation key canary: %w", err)
		}
		if raw, err = store.GetSetting(installationWrappingKeyCanariesSetting); err != nil {
			return "", set, fmt.Errorf("read the installation's key canaries: %w", err)
		}
	}
	if err := json.Unmarshal([]byte(raw), &set); err != nil {
		// Unreadable: no key opens it, so only a REBIND replaces it.
		return raw, installationKeyCanaries{Canaries: []keywrap.WrappedKey{{Ciphertext: unreadableKeyCanary}}}, nil
	}
	return raw, set, nil
}

// storeInstallationKeyCanaries replaces the stored set (raw) with existing
// plus a new canary sealed under key, and reports whether it was stored.
func storeInstallationKeyCanaries(ctx context.Context, store installationKeyCanaryStore, raw string, existing []keywrap.WrappedKey, key keywrap.KeyWrapper) (bool, error) {
	canary := make([]byte, wrappingKeyCanaryBytes)
	if _, err := rand.Read(canary); err != nil {
		return false, err
	}
	defer clear(canary)
	wrapped, err := key.WrapKey(ctx, canary, installationWrappingKeyCanaryAAD)
	if err != nil {
		return false, fmt.Errorf("seal a wrapping key canary: %w", err)
	}
	encoded, err := json.Marshal(installationKeyCanaries{Canaries: append(append([]keywrap.WrappedKey(nil), existing...), wrapped)})
	if err != nil {
		return false, err
	}
	swapped, err := store.CompareAndSwapSetting(installationWrappingKeyCanariesSetting, raw, string(encoded))
	if err != nil {
		return false, fmt.Errorf("record the installation's key canaries: %w", err)
	}
	return swapped, nil
}

// keyOpensACanary reports whether key opens at least one canary. An error
// other than an authentication failure is returned only when no canary
// opened.
func keyOpensACanary(ctx context.Context, key keywrap.KeyWrapper, canaries []keywrap.WrappedKey) (bool, error) {
	var transient error
	for _, canary := range canaries {
		if canary.Ciphertext == unreadableKeyCanary {
			continue
		}
		plaintext, err := key.UnwrapKey(ctx, canary, installationWrappingKeyCanaryAAD)
		if err == nil {
			clear(plaintext)
			return true, nil
		}
		if !errors.Is(err, keywrap.ErrUnwrapAuthentication) && transient == nil {
			transient = err
		}
	}
	return false, transient
}

// installationSealedDataProbe tries wrapper (every configured key) on what
// this installation already sealed: the run supervision tokens of stored
// continue-policy runs, active runs first and newest first, then ended ones,
// at most maxSealedDataProbes items, and the authoring receipt credential key.
func (s *Server) installationSealedDataProbe(ctx context.Context, wrapper keywrap.KeyWrapper) (opened, activeRefused, staleRefused int, err error) {
	try := func(wrapped keywrap.WrappedKey, aad []byte) (bool, error) {
		plaintext, err := wrapper.UnwrapKey(ctx, wrapped, aad)
		switch {
		case err == nil:
			clear(plaintext)
			opened++
			return false, nil
		case errors.Is(err, keywrap.ErrUnwrapAuthentication):
			return true, nil
		default:
			return false, err
		}
	}
	if s.runner != nil {
		type sealedToken struct {
			testID     string
			active     bool
			at         time.Time
			generation uint64
			token      keywrap.WrappedKey
		}
		var tokens []sealedToken
		s.runner.mu.RLock()
		for _, test := range s.runner.tests {
			checkpoint, present, err := decodeRunContinuityCheckpoint(test.continuityCheckpoint)
			if err != nil || !present || strings.TrimSpace(checkpoint.RunSupervisionToken.Ciphertext) == "" {
				continue
			}
			at := test.CreatedAt
			if test.StartedAt != nil {
				at = *test.StartedAt
			}
			tokens = append(tokens, sealedToken{testID: test.ID, active: !isTerminalTestStatus(test.Status), at: at, generation: checkpoint.ExecutionGeneration, token: checkpoint.RunSupervisionToken})
		}
		s.runner.mu.RUnlock()
		slices.SortFunc(tokens, func(a, b sealedToken) int {
			if a.active != b.active {
				if a.active {
					return -1
				}
				return 1
			}
			if c := b.at.Compare(a.at); c != 0 {
				return c
			}
			return cmp.Compare(a.testID, b.testID)
		})
		for i, sealed := range tokens {
			if i >= maxSealedDataProbes {
				break
			}
			refused, err := try(sealed.token, runSupervisionTokenAAD(sealed.testID, sealed.generation))
			if err != nil {
				return opened, activeRefused, staleRefused, err
			}
			if refused && sealed.active {
				activeRefused++
			} else if refused {
				staleRefused++
			}
		}
	}
	if s.store != nil {
		raw, err := s.store.GetSetting(authoringReceiptCredentialKeySetting)
		if err != nil {
			return opened, activeRefused, staleRefused, fmt.Errorf("read the authoring receipt credential key: %w", err)
		}
		var wrapped keywrap.WrappedKey
		if strings.TrimSpace(raw) != "" && json.Unmarshal([]byte(raw), &wrapped) == nil && strings.TrimSpace(wrapped.Ciphertext) != "" {
			refused, err := try(wrapped, []byte(authoringReceiptCredentialKeyAAD))
			if err != nil {
				return opened, activeRefused, staleRefused, err
			}
			if refused {
				staleRefused++
			}
		}
	}
	return opened, activeRefused, staleRefused, nil
}

// wrappingKeyCheck is this controller's verification state, read by
// readiness.
type wrappingKeyCheck struct {
	mu       sync.Mutex
	mismatch error
	// configErr is a wrapping key that is configured but could not be built.
	configErr error
	// rebindSet is whether APEXLOAD_WRAPPING_KEY_REBIND was set at the check;
	// rebindUsed, that a check of this process completed with it, so no later
	// one rebinds.
	rebindSet  bool
	rebindUsed bool
	// recheck, when set, replaces wrappingKeyCheckMismatchRetry (tests only).
	recheck time.Duration
	// status is what the latest accepting check could not record;
	// retrying is set while the background retry of it runs.
	status   wrappingKeyCheckStatus
	retrying bool
}

func (c *wrappingKeyCheck) recordStatus(status wrappingKeyCheckStatus) {
	c.mu.Lock()
	c.status = status
	c.mu.Unlock()
}

// checkStatus is what the latest accepting check could not record.
func (c *wrappingKeyCheck) checkStatus() wrappingKeyCheckStatus {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.status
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

// configError is the recorded configuration error, or nil.
func (c *wrappingKeyCheck) configError() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.configErr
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
// false. A configuration error or a mismatch keeps it waiting (a mismatch is
// rechecked every wrappingKeyCheckMismatchRetry) and is reported by
// readiness; once a mismatch was seen, the controller never contends
// unverified. A check that cannot be made is retried; after
// wrappingKeyCheckTransientGrace of such failures in a row, with no mismatch
// seen, the controller goes on unverified. A rebind requested with
// APEXLOAD_WRAPPING_KEY_REBIND applies until a check of the process completes.
func (s *Server) awaitInstallationWrappingKey(ctx context.Context) bool {
	if s == nil {
		return true
	}
	if err := s.wrappingKey.configError(); err != nil {
		slog.Error("refusing execution leadership: the configured wrapping key cannot be used",
			"error", boundedtext.TruncateUTF8(scrub.Value(err.Error(), scrub.Policy{}), 2048),
			"remediation", "fix the wrapping key variables (at most one active and one previous key, each well formed) and restart")
		<-ctx.Done()
		return false
	}
	if s.runner == nil || s.runner.continuityKeyWrapper == nil {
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
	s.wrappingKey.mu.Unlock()
	if requested {
		slog.Warn("the installation's wrapping key canaries will be replaced by one for this controller's key; stop the other controllers first, and unset the variable once this controller has started", "env", wrappingKeyRebindEnvVar)
	}
	var transientSince time.Time
	mismatchSeen := false
	delay := time.Second
	reported := false
	for {
		status, err := verifyInstallationWrappingKeyStatus(ctx, store, s.runner.continuityKeyWrapper, rebind, s.installationSealedDataProbe)
		if err == nil || errors.Is(err, errInstallationWrappingKeyMismatch) {
			// The check completed: a requested rebind has had its one chance.
			if rebind {
				rebind = false
				s.wrappingKey.mu.Lock()
				s.wrappingKey.rebindUsed = true
				s.wrappingKey.mu.Unlock()
			}
		}
		if err == nil {
			s.wrappingKey.record(nil)
			s.wrappingKey.recordStatus(status)
			if status.previousUnrecorded > 0 {
				s.retryPreviousKeyCanaries(ctx, store)
			}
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
				remediation := wrappingKeyMismatchGuidance
				if errors.Is(err, errInstallationWrappingKeyUnverified) {
					remediation = wrappingKeyUnverifiedGuidance
				}
				slog.Error("refusing execution leadership: wrapping key mismatch",
					"error", boundedtext.TruncateUTF8(scrub.Value(err.Error(), scrub.Policy{}), 2048),
					"remediation", remediation)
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

// retryPreviousKeyCanaries records, in the background until it succeeds or
// ctx ends, the canary of a configured previous key that the start-up check
// could not record. Readiness is degraded meanwhile: phase 2 of a rotation
// needs that canary.
func (s *Server) retryPreviousKeyCanaries(ctx context.Context, store installationKeyCanaryStore) {
	s.wrappingKey.mu.Lock()
	if s.wrappingKey.retrying {
		s.wrappingKey.mu.Unlock()
		return
	}
	s.wrappingKey.retrying = true
	s.wrappingKey.mu.Unlock()
	go func() {
		defer func() {
			s.wrappingKey.mu.Lock()
			s.wrappingKey.retrying = false
			s.wrappingKey.mu.Unlock()
		}()
		for {
			timer := time.NewTimer(s.wrappingKey.mismatchRetry())
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
			status, err := verifyInstallationWrappingKeyStatus(ctx, store, s.runner.continuityKeyWrapper, false, nil)
			if err != nil {
				slog.Warn("could not retry recording the previous wrapping key's canary", "error", err)
				continue
			}
			s.wrappingKey.recordStatus(status)
			if status.previousUnrecorded == 0 {
				slog.Info("recorded the previous wrapping key's canary")
				return
			}
		}
	}()
}
