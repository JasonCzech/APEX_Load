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
//     run's token, or when a run's token refuses them and nothing it tried
//     opens (errInstallationWrappingKeyUnverified: either the key is wrong, or
//     the installation's key was replaced on purpose and the old data is
//     unreadable, which only a REBIND accepts). When some of it opens, an
//     ended run's token that refuses the key only warns: it may predate a
//     deliberate key change. The authoring receipt key alone never refuses a
//     key, it only warns: it is sealed once and never again, so it predates
//     any key change made since. With no sealed data at all any key is as
//     good as another, and the first recorded defines the installation.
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
//     against a key. An active key its key service refuses for good
//     (keywrap.ErrKeyServiceRefused: disabled, deleted, or not usable by this
//     identity) keeps the controller from contending like a mismatch
//     (errInstallationWrappingKeyRefused; readiness not_ready,
//     wrapping_key_refused) and is rechecked with a backoff until a check
//     succeeds. A key service that cannot be reached is retried; after
//     wrappingKeyCheckTransientGrace of such failures in a row the controller
//     contends unverified, but never once a mismatch or refusal was seen in
//     this process; readiness is degraded (wrapping_key_unverified) and the
//     check is completed in the background, recording any previous key's
//     canary.
//   - Once the controller contends, a cheap periodic check
//     (watchActiveWrappingKey) seals and opens a random value with the active
//     key; while it fails, readiness is degraded (wrapping_key_unreachable).
//     It never affects leadership.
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

// errInstallationWrappingKeyRefused means the key service refuses this
// controller's active key itself (keywrap.ErrKeyServiceRefused). It reads as
// errInstallationWrappingKeyMismatch too, so the controller does not contend,
// but it is not a completed check: a requested rebind is not used up by it.
var errInstallationWrappingKeyRefused = errors.New("the key service refuses this controller's active wrapping key")

// refusedActiveKeyError is errInstallationWrappingKeyRefused for err.
type refusedActiveKeyError struct{ err error }

func (e refusedActiveKeyError) Error() string {
	return errInstallationWrappingKeyRefused.Error() + ": " + e.err.Error()
}

func (e refusedActiveKeyError) Unwrap() error { return e.err }

func (e refusedActiveKeyError) Is(target error) bool {
	return target == errInstallationWrappingKeyRefused || target == errInstallationWrappingKeyMismatch
}

// activeKeyRefusal is err as errInstallationWrappingKeyRefused when the key
// service refuses the active key for good, and err otherwise.
func activeKeyRefusal(err error) error {
	if err != nil && errors.Is(err, keywrap.ErrKeyServiceRefused) {
		return refusedActiveKeyError{err}
	}
	return err
}

// wrappingKeyRefusedGuidance is logged beside errInstallationWrappingKeyRefused.
const wrappingKeyRefusedGuidance = "the key service refuses this controller's active wrapping key: enable the key (or cancel its deletion), or grant this controller's identity permission to encrypt and decrypt with it; the controller rechecks and contends once the key is usable"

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

// sealedDataProbe tries wrapper on data the installation already sealed; err
// is any failure other than a refusal (a key service that cannot be reached).
type sealedDataProbe func(ctx context.Context, wrapper keywrap.KeyWrapper) (sealedDataProbeResult, error)

// sealedDataProbeResult is what a sealed-data probe found: how many items
// opened, how many active runs' tokens and how many ended runs' tokens every
// configured key refused, and whether the authoring receipt key refused them.
type sealedDataProbeResult struct {
	opened         int
	activeRefused  int
	staleRefused   int
	receiptRefused bool
	// activeUnusable counts active runs' tokens no configured key can open
	// for a reason of the envelope (keywrap.ErrEnvelopeUnusable, as when the
	// key that sealed them is refused): evidence against the keys when
	// nothing opened. An ended run's is skipped.
	activeUnusable int
}

// wrappingKeyCheckStatus is what a check that accepted the active key could
// not do: previous keys whose canary is not recorded, and whether the set was
// full. unverified is set while the controller contends without a completed
// check (the transient grace).
type wrappingKeyCheckStatus struct {
	previousUnrecorded int
	canarySetFull      bool
	unverified         bool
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
				// A refused active key is not a completed check: the rebind
				// waits for a check that can seal.
				return status, activeKeyRefusal(err)
			}
			if !swapped {
				continue
			}
			slog.Warn("replaced the installation's wrapping key canaries with one for this controller's key; what other keys sealed cannot be opened", "env", wrappingKeyRebindEnvVar)
			rebind = false
			continue
		}
		if len(set.Canaries) == 0 {
			// The active key alone first: in a ring, its refusal would read as
			// an outage when another key fails transiently.
			if err := activeWrappingKeyRoundTrip(ctx, active); err != nil {
				return status, activeKeyRefusal(fmt.Errorf("use the active wrapping key: %w", err))
			}
			if probe != nil {
				found, err := probe(ctx, wrapper)
				if err != nil {
					return status, activeKeyRefusal(fmt.Errorf("try the wrapping key on the installation's sealed data: %w", err))
				}
				if found.activeRefused > 0 {
					return status, fmt.Errorf("%w: no configured key opens the sealed token of %d active run(s)", errInstallationWrappingKeyMismatch, found.activeRefused)
				}
				if found.opened == 0 && (found.staleRefused > 0 || found.activeUnusable > 0) {
					// A run's token is evidence; the receipt key alone is not.
					return status, fmt.Errorf("%w: %w (%d run token(s) tried)", errInstallationWrappingKeyMismatch, errInstallationWrappingKeyUnverified, found.staleRefused+found.activeUnusable)
				}
				if found.staleRefused > 0 || found.receiptRefused {
					slog.Warn("the configured wrapping key cannot open some older sealed data of this installation (ended runs or the authoring receipt key); recording its canary",
						"ended_run_tokens", found.staleRefused, "authoring_receipt_key", found.receiptRefused, "opened", found.opened)
				}
			}
			// Whether this swap or a concurrent writer's won, the next pass
			// re-reads the set and judges the key against it.
			if _, err := storeInstallationKeyCanaries(ctx, store, raw, nil, active); err != nil {
				return status, activeKeyRefusal(err)
			}
			continue
		}
		opens, err := keyOpensACanary(ctx, active, set.Canaries)
		if err != nil {
			return status, activeKeyRefusal(fmt.Errorf("open the installation's key canaries: %w", err))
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
			return "", installationKeyCanaries{Canaries: []keywrap.WrappedKey{{Ciphertext: unreadableKeyCanary}}}, nil //nolint:nilerr // an unreadable legacy canary is a canary no key opens, not a read error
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
		return raw, installationKeyCanaries{Canaries: []keywrap.WrappedKey{{Ciphertext: unreadableKeyCanary}}}, nil //nolint:nilerr // an unreadable canary set is a canary no key opens, not a read error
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
func (s *Server) installationSealedDataProbe(ctx context.Context, wrapper keywrap.KeyWrapper) (found sealedDataProbeResult, err error) {
	// try reports whether every configured key refused the item, or whether
	// it cannot be opened for a reason of its own (unusable: the key that
	// sealed it is refused, or it lacks a binding).
	try := func(wrapped keywrap.WrappedKey, aad []byte) (refused, unusable bool, err error) {
		plaintext, err := wrapper.UnwrapKey(ctx, wrapped, aad)
		switch {
		case err == nil:
			clear(plaintext)
			found.opened++
			return false, false, nil
		case errors.Is(err, keywrap.ErrUnwrapAuthentication):
			return true, false, nil
		case errors.Is(err, keywrap.ErrEnvelopeUnusable):
			return false, true, nil
		default:
			return false, false, err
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
			refused, unusable, err := try(sealed.token, runSupervisionTokenAAD(sealed.testID, sealed.generation))
			if err != nil {
				return found, err
			}
			switch {
			case refused && sealed.active:
				found.activeRefused++
			case refused:
				found.staleRefused++
			case unusable && sealed.active:
				found.activeUnusable++
			}
		}
	}
	if s.store != nil {
		raw, err := s.store.GetSetting(authoringReceiptCredentialKeySetting)
		if err != nil {
			return found, fmt.Errorf("read the authoring receipt credential key: %w", err)
		}
		var wrapped keywrap.WrappedKey
		if strings.TrimSpace(raw) != "" && json.Unmarshal([]byte(raw), &wrapped) == nil && strings.TrimSpace(wrapped.Ciphertext) != "" {
			refused, _, err := try(wrapped, []byte(authoringReceiptCredentialKeyAAD))
			if err != nil {
				return found, err
			}
			found.receiptRefused = refused
		}
	}
	return found, nil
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
	// recheck, when set, replaces wrappingKeyCheckMismatchRetry, and grace
	// wrappingKeyCheckTransientGrace (tests only).
	recheck time.Duration
	grace   time.Duration
	// status is what the latest accepting check could not record, or that
	// the controller contends unverified; retrying is set while the
	// background recheck of it runs.
	status   wrappingKeyCheckStatus
	retrying bool
	// unreachable is the last periodic active-key check's failure, or nil;
	// watching is set while that check runs; health, when set, replaces
	// wrappingKeyHealthInterval (tests only).
	unreachable error
	watching    bool
	health      time.Duration
	// refusedWhileLeading is a refusal of the active key the background
	// recheck saw while this controller led: like the periodic check, it
	// degrades readiness and leaves leadership alone.
	refusedWhileLeading error
}

// leadingRefusal is the refusal the background recheck saw while leading,
// or nil.
func (c *wrappingKeyCheck) leadingRefusal() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.refusedWhileLeading
}

// The methods below each change the mismatch and the leading refusal in one
// critical section. The contention block (promoteLeadingRefusal, run by the
// leadership's tick) and the background recheck (the others) run
// concurrently; split into separate sections, a block could record a refusal
// as the mismatch after a recheck accepted the key and exited, leaving the
// controller unable to contend until a restart.

// recordRefusalWhileLeading records err as a refusal seen while leading. A
// refusal recorded as the mismatch while the leader bit was briefly clear is
// this leader's own, not a block, and is cleared. It reports whether no
// leading refusal was recorded before.
func (c *wrappingKeyCheck) recordRefusalWhileLeading(err error) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	first := c.refusedWhileLeading == nil
	c.refusedWhileLeading = err
	if errors.Is(c.mismatch, errInstallationWrappingKeyRefused) {
		c.mismatch = nil
	}
	return first
}

// promoteLeadingRefusal turns a recorded leading refusal into the mismatch
// that closes the contend gate, only if one is still recorded (a recheck that
// accepted the key, or recorded a mismatch of its own, meanwhile wins).
func (c *wrappingKeyCheck) promoteLeadingRefusal() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.refusedWhileLeading == nil {
		return
	}
	c.mismatch = c.refusedWhileLeading
	c.refusedWhileLeading = nil
}

// recordMismatch records a check's mismatch, which replaces a leading
// refusal.
func (c *wrappingKeyCheck) recordMismatch(err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.mismatch = err
	c.refusedWhileLeading = nil
}

// accept records that a check accepted the key: no mismatch and no leading
// refusal.
func (c *wrappingKeyCheck) accept() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.mismatch = nil
	c.refusedWhileLeading = nil
}

// wrappingKeyCondition names the kind of a check's refusal, for logging each
// kind once.
func wrappingKeyCondition(err error) string {
	switch {
	case errors.Is(err, errInstallationWrappingKeyRefused):
		return "refused"
	case errors.Is(err, errInstallationWrappingKeyUnverified):
		return "unverified"
	case errors.Is(err, errInstallationWrappingKeyMismatch):
		return "mismatch"
	}
	return ""
}

// unreachableError is the last periodic active-key check's failure, or nil.
func (c *wrappingKeyCheck) unreachableError() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.unreachable
}

func (c *wrappingKeyCheck) healthInterval() time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.health > 0 {
		return c.health
	}
	return wrappingKeyHealthInterval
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

func (c *wrappingKeyCheck) transientGrace() time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.grace > 0 {
		return c.grace
	}
	return wrappingKeyCheckTransientGrace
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
	// Once the installation refuses this controller's key (a background
	// recheck), the controller does not contend again until a check passes.
	// The gate has no side effect: the leader consults it too (recovery,
	// admission, rotation), and a refusal seen while leading must not end
	// that leadership. Such a refusal becomes that block once another
	// controller has held the lease, which the leadership decides from the
	// lease row's last owner when this replica, not leading, contends
	// (executionLeadership.tick): a term end of its own (an idle term release,
	// a rotation that stepped down, a renewal outage, a recovery failure) with
	// no other controller after it is not one. (The periodic check never
	// blocks contention.)
	s.leadership.setContendGate(func() bool { return s.wrappingKey.mismatchError() == nil })
	s.leadership.setLeadingRefusalHooks(
		func() bool { return s.wrappingKey.leadingRefusal() != nil },
		s.wrappingKey.promoteLeadingRefusal)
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
	reported := ""
	var refusedWait time.Duration
	for {
		status, err := verifyInstallationWrappingKeyStatus(ctx, store, s.runner.continuityKeyWrapper, rebind, s.installationSealedDataProbe)
		if err == nil || (errors.Is(err, errInstallationWrappingKeyMismatch) && !errors.Is(err, errInstallationWrappingKeyRefused)) {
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
			s.recordWrappingKeyStatus(status)
			if status.previousUnrecorded > 0 && !status.canarySetFull {
				// A full set is cleared only by a rebind: retrying would
				// only repeat the warning.
				s.recheckInstallationWrappingKey(ctx, store, false)
			}
			if reported != "" {
				slog.Info("the configured wrapping key now matches this installation; contending for execution leadership")
			}
			s.watchActiveWrappingKey(ctx)
			return true
		}
		wait := delay
		if errors.Is(err, errInstallationWrappingKeyMismatch) {
			mismatchSeen, transientSince = true, time.Time{}
			s.wrappingKey.record(err)
			refused := errors.Is(err, errInstallationWrappingKeyRefused)
			if condition := wrappingKeyCondition(err); condition != reported {
				// Each distinct condition is logged once.
				message, remediation := "refusing execution leadership: wrapping key mismatch", wrappingKeyMismatchGuidance
				switch {
				case refused:
					message, remediation = "refusing execution leadership: the key service refuses the active wrapping key", wrappingKeyRefusedGuidance
				case errors.Is(err, errInstallationWrappingKeyUnverified):
					remediation = wrappingKeyUnverifiedGuidance
				}
				slog.Error(message,
					"error", boundedtext.TruncateUTF8(scrub.Value(err.Error(), scrub.Policy{}), 2048),
					"remediation", remediation)
				reported = condition
			}
			wait = s.wrappingKey.mismatchRetry()
			if refused {
				// A refusal may last (a key pending deletion); back off.
				refusedWait = min(max(2*refusedWait, wait), wrappingKeyRecheckMaxWait*wait)
				wait = refusedWait
			}
		} else {
			if transientSince.IsZero() {
				transientSince = time.Now()
			}
			switch {
			case mismatchSeen:
				// The key was refused before; an outage proves nothing new.
				slog.Warn("could not recheck the wrapping key against this installation; still refusing execution leadership", "error", err)
				wait = s.wrappingKey.mismatchRetry()
			case time.Since(transientSince) >= s.wrappingKey.transientGrace():
				// Readiness says so until the check completes in the background,
				// which also records a previous key's canary: phase 2 of a
				// rotation needs it.
				slog.Warn("could not verify the wrapping key against this installation; contending for execution leadership unverified, and retrying the check in the background", "error", err)
				// A rebind requested for this start, not used yet (no check
				// completed), is applied by that check.
				s.recordWrappingKeyStatus(wrappingKeyCheckStatus{unverified: true})
				s.recheckInstallationWrappingKey(ctx, store, rebind)
				s.watchActiveWrappingKey(ctx)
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

// wrappingKeyRecheckMaxWait bounds the backoff of the background recheck, as
// a multiple of the recheck interval.
const wrappingKeyRecheckMaxWait = 8

// recordWrappingKeyStatus records status for readiness.
func (s *Server) recordWrappingKeyStatus(status wrappingKeyCheckStatus) {
	s.wrappingKey.recordStatus(status)
}

// recheckInstallationWrappingKey completes, in the background, a check the
// start-up check could not complete: verification itself, when the controller
// contends unverified (applying rebind, a rebind requested for this start that
// no check has used yet), or the canary of a configured previous key that
// could not be recorded. It runs until nothing is left (readiness is degraded
// meanwhile), the set is full (only a rebind clears it), or ctx ends.
//
// When the installation refuses the key (a key the outage hid, or a rebind
// elsewhere), the mismatch is recorded, a leading controller steps down and
// hands its runs off, and the controller does not contend again
// (setContendGate) until a later recheck accepts its key. Failed attempts
// back off from the recheck interval up to wrappingKeyRecheckMaxWait times
// it. Shutdown waits for it.
func (s *Server) recheckInstallationWrappingKey(ctx context.Context, store installationKeyCanaryStore, rebind bool) {
	s.wrappingKey.mu.Lock()
	if s.wrappingKey.retrying {
		s.wrappingKey.mu.Unlock()
		return
	}
	s.wrappingKey.retrying = true
	s.wrappingKey.mu.Unlock()
	done := func() {
		s.wrappingKey.mu.Lock()
		s.wrappingKey.retrying = false
		s.wrappingKey.mu.Unlock()
	}
	started := s.launchBackground(func() {
		defer done()
		interval := s.wrappingKey.mismatchRetry()
		wait := interval
		for {
			timer := time.NewTimer(wait)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
			wait = min(2*wait, wrappingKeyRecheckMaxWait*interval)
			unverified := s.wrappingKey.checkStatus().unverified
			var probe sealedDataProbe
			if unverified {
				probe = s.installationSealedDataProbe
			}
			status, err := verifyInstallationWrappingKeyStatus(ctx, store, s.runner.continuityKeyWrapper, rebind, probe)
			if rebind && (err == nil || (errors.Is(err, errInstallationWrappingKeyMismatch) && !errors.Is(err, errInstallationWrappingKeyRefused))) {
				// The check completed: the rebind has had its one chance.
				rebind = false
				s.wrappingKey.mu.Lock()
				s.wrappingKey.rebindUsed = true
				s.wrappingKey.mu.Unlock()
			}
			if errors.Is(err, errInstallationWrappingKeyRefused) && s.leadership != nil {
				// While leading, a refusal of the active key is treated like the
				// periodic check's: readiness is degraded, no mismatch is
				// recorded, and leadership is left alone. "Leading" is decided
				// and recorded under the leadership's lock, so tick cannot
				// contend between the two: holding the leader bit (a term
				// rotation's own loss cleanup counts), or, between terms, a
				// lease row whose last owner this replica knows of is its own
				// (withLeadingForRefusal); tick turns the refusal into the block
				// at contention once another controller has held the lease. Not
				// leading, it keeps the controller from contending (below).
				leading, first := false, false
				s.leadership.withLeadingForRefusal(func(holds bool) {
					if !holds {
						return
					}
					leading = true
					first = s.wrappingKey.recordRefusalWhileLeading(err)
				})
				if leading {
					if first {
						slog.Error("the key service refuses this controller's active wrapping key; continue-policy runs this controller would adopt at a takeover would be held",
							"error", boundedtext.TruncateUTF8(scrub.Value(err.Error(), scrub.Policy{}), 2048),
							"remediation", wrappingKeyRefusedGuidance)
					}
					continue
				}
			}
			if errors.Is(err, errInstallationWrappingKeyMismatch) {
				first := wrappingKeyCondition(s.wrappingKey.mismatchError()) != wrappingKeyCondition(err)
				s.wrappingKey.recordMismatch(err)
				if first {
					remediation := wrappingKeyMismatchGuidance
					switch {
					case errors.Is(err, errInstallationWrappingKeyRefused):
						remediation = wrappingKeyRefusedGuidance
					case errors.Is(err, errInstallationWrappingKeyUnverified):
						remediation = wrappingKeyUnverifiedGuidance
					}
					slog.Error("the installation refuses this controller's wrapping key",
						"error", boundedtext.TruncateUTF8(scrub.Value(err.Error(), scrub.Policy{}), 2048),
						"remediation", remediation)
				}
				// On every mismatch, not only the first: a term acquired while the
				// mismatch was being recorded (the contend gate had passed) is
				// given up at the next check. It is a no-op while not leading. A
				// refusal reaches here only while not leading.
				if !errors.Is(err, errInstallationWrappingKeyRefused) {
					s.stepDownForWrappingKeyMismatch()
				}
				continue
			}
			if err != nil {
				slog.Warn("could not complete the wrapping key check in the background; it is retried", "error", err, "retry_in", wait)
				continue
			}
			if s.wrappingKey.mismatchError() != nil {
				slog.Info("the configured wrapping key now matches this installation; contending for execution leadership again")
			} else if unverified {
				slog.Info("verified the wrapping key against this installation")
			}
			s.wrappingKey.accept()
			s.recordWrappingKeyStatus(status)
			switch {
			case status.previousUnrecorded == 0:
				if !unverified {
					slog.Info("recorded the previous wrapping key's canary")
				}
				return
			case status.canarySetFull:
				// Logged by the check; only a rebind clears it.
				return
			}
		}
	})
	if !started {
		done()
	}
}

// stepDownForWrappingKeyMismatch ends this replica's leadership when the
// installation refuses its wrapping key while it leads: it could open nothing
// the other controllers seal, and they could open nothing it seals. Its
// adoptable runs are handed off to a successor.
func (s *Server) stepDownForWrappingKeyMismatch() {
	if s.leadership == nil || !s.leadership.IsLeader() {
		return
	}
	_, generation := s.leadership.executionLeaseTerm()
	marked := 0
	if s.runner != nil {
		marked = s.runner.markContinuityHandoff(generation)
	}
	slog.Error("stepping down from execution leadership: the installation refuses this controller's wrapping key; it does not contend again until its key is accepted",
		"handed_off_runs", marked)
	s.leadership.relinquishAfterRecoveryFailure(executionRecoveryCooldown)
}

// wrappingKeyHealthInterval is how often a contending controller checks that
// its active wrapping key still works; a failing check is repeated from the
// recheck interval, backing off to this interval.
const wrappingKeyHealthInterval = 5 * time.Minute

// wrappingKeyHealthAAD binds the periodic check's sealed value.
var wrappingKeyHealthAAD = []byte("apexload/wrapping-key-health/v1")

// watchActiveWrappingKey checks, in the background while ctx lasts, that the
// active wrapping key still seals and opens: two key-service calls every
// wrappingKeyHealthInterval. A failure (a key service that stopped
// answering, a permission removed, a key disabled after start-up) degrades
// readiness (wrapping_key_unreachable) until a check passes again: a
// takeover would hold the runs it cannot open. It never affects leadership.
func (s *Server) watchActiveWrappingKey(ctx context.Context) {
	if s.runner == nil || s.runner.continuityKeyWrapper == nil {
		return
	}
	s.wrappingKey.mu.Lock()
	if s.wrappingKey.watching {
		s.wrappingKey.mu.Unlock()
		return
	}
	s.wrappingKey.watching = true
	s.wrappingKey.mu.Unlock()
	done := func() {
		s.wrappingKey.mu.Lock()
		s.wrappingKey.watching = false
		s.wrappingKey.mu.Unlock()
	}
	active, _ := wrappingKeyParts(s.runner.continuityKeyWrapper)
	started := s.launchBackground(func() {
		defer done()
		interval := s.wrappingKey.healthInterval()
		wait := interval
		var retry time.Duration
		for {
			timer := time.NewTimer(wait)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
			err := activeWrappingKeyRoundTrip(ctx, active)
			if ctx.Err() != nil {
				return
			}
			s.wrappingKey.mu.Lock()
			previous := s.wrappingKey.unreachable
			s.wrappingKey.unreachable = err
			s.wrappingKey.mu.Unlock()
			switch {
			case err != nil && previous == nil:
				slog.Error("the active wrapping key could not be used; continue-policy runs this controller would adopt at a takeover would be held",
					"error", boundedtext.TruncateUTF8(scrub.Value(err.Error(), scrub.Policy{}), 2048))
			case err == nil && previous != nil:
				slog.Info("the active wrapping key works again")
			}
			if err != nil {
				// Recheck sooner while it fails, backing off to the interval.
				if retry == 0 {
					retry = s.wrappingKey.mismatchRetry()
				} else {
					retry = 2 * retry
				}
				wait = min(retry, interval)
				continue
			}
			retry, wait = 0, interval
		}
	})
	if !started {
		done()
	}
}

// activeWrappingKeyRoundTrip seals a random value with key and opens it.
func activeWrappingKeyRoundTrip(ctx context.Context, key keywrap.KeyWrapper) error {
	callCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	value := make([]byte, wrappingKeyCanaryBytes)
	if _, err := rand.Read(value); err != nil {
		return err
	}
	defer clear(value)
	wrapped, err := key.WrapKey(callCtx, value, wrappingKeyHealthAAD)
	if err != nil {
		return fmt.Errorf("seal with the active wrapping key: %w", err)
	}
	opened, err := key.UnwrapKey(callCtx, wrapped, wrappingKeyHealthAAD)
	if err != nil {
		return fmt.Errorf("open with the active wrapping key: %w", err)
	}
	defer clear(opened)
	if string(opened) != string(value) {
		return errors.New("the active wrapping key opened a different value than it sealed")
	}
	return nil
}
