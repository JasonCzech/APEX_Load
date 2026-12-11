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
	"github.com/jasonczech/apexload/pkg/secretstore"
	"github.com/jasonczech/apexload/pkg/storage"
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
//     installation already sealed (installationSealedDataProbe): what stored
//     runs sealed, a bounded sample of the wrapped data keys of the
//     other stores the same wrapper seals (project and application secrets,
//     protected-source sessions, business keys, live tables, cluster and
//     cloud connection credentials), and the authoring receipt key. The
//     store sample is the newest keys of two index windows of each store (see
//     storage.SampleSealedKeys): the last rows by primary key, and a window
//     that walks the store, starting further on at every recheck, so a
//     correct key whose recent data lies elsewhere in a large store is
//     accepted once a recheck reaches it, while a key that opens nothing is
//     refused at every one. Once sealed data none of which opens is first
//     found, the rest of the walk in progress follows sealedDataWalkPause
//     apart instead of every recheck interval (evidenceWalkPending); after it,
//     the recheck interval applies. A key that opens nothing records the first
//     canary only once this process's walk has read every store to its end
//     with nothing sealed found (errInstallationWrappingKeyWalking until
//     then: the controller does not contend, and the walk's steps follow one
//     another sealedDataWalkPause apart). It
//     records nothing and refuses to lead when every configured key refuses
//     an active run's token, or when something a run or a store sealed
//     refuses them and nothing it tried opens
//     (errInstallationWrappingKeyUnverified: either the key is wrong, or the
//     data was sealed under a key the installation no longer configures, such
//     as long-lived items sealed before a rotation whose old key was dropped;
//     that data is unreadable already, and only a REBIND, which opens nothing,
//     accepts the key). What a run sealed is its
//     token, its sealed pinned-secret key, and what an evacuation journal
//     nests; a terminal run keeps only the pinned-secret keys (HA-16), so an
//     ended run's token is found only in rows written before that. When some
//     of it opens, an ended run's token or any other item that refuses the key
//     only warns: it may predate a deliberate key change. The authoring
//     receipt key alone never refuses a
//     key, it only warns: it is sealed once and never again, so it predates
//     any key change made since. With no sealed data at all any key is as
//     good as another, and the first recorded defines the installation.
//   - A controller with no wrapping key opens nothing sealed: it does not
//     contend while the installation has a canary or, with none, sealed data
//     (errInstallationWrappingKeyMissing), unless a REBIND made without a key
//     marked the installation keyless. It contends only once it has walked
//     every store to its end (the same windows, advanced step by step) and
//     found nothing sealed. Once it contends, a background check
//     keeps it from contending again when a canary appears.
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
	// maxSealedDataProbes bounds the key-service calls of the probe for what
	// stored runs sealed, and maxStoredSealedProbes for the other stores,
	// sampled at most storedSealedSamplesPerSource per store; the whole probe
	// ends after sealedDataProbeTimeout (a failure, retried like an outage).
	maxSealedDataProbes          = 16
	maxStoredSealedProbes        = 16
	storedSealedSamplesPerSource = 2
	sealedDataProbeTimeout       = time.Minute
	// wrappingKeyRequirementTimeout bounds one check of whether the
	// installation requires a wrapping key (installationRequiresWrappingKey):
	// the canary reads, then the store sample, whose queries are each bounded
	// on their own (storage.SealedKeySampleTimeout in all), so a slow but
	// working database completes the check.
	wrappingKeyRequirementTimeout = storage.SealedKeySampleTimeout + 5*time.Second
	// maxInstallationKeyCanaries bounds the set: each start may add one for
	// a previous key, and a mistyped one adds a useless canary.
	maxInstallationKeyCanaries = 32
	// sealedDataWalkWindow is the walking window the probe and the keyless
	// requirement check ask each store for (storage.SealedKeySampleRequest.
	// WalkWindow), and sealedDataWalkPause the pause between two steps of a
	// walk that has not concluded yet.
	sealedDataWalkWindow = 1024
	sealedDataWalkPause  = 50 * time.Millisecond
	// sealedDataWindowFailureLimit is how many probes in a row may fail on the
	// same windows while opening a stored item before the next one skips the
	// items that fail (sealedDataProbeResult.unchecked).
	sealedDataWindowFailureLimit = 3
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
// The data tried may also be only long-lived items (business keys, connection
// credentials, secrets not edited since) sealed under a key the installation
// dropped after a rotation: those are unreadable with the configured keys
// already, and a REBIND only records the configured key. Each recheck samples
// further rows of each store, so a correct key is accepted once one reaches
// data sealed under it.
const wrappingKeyUnverifiedGuidance = "either this controller has the wrong wrapping key: configure the installation's key; or the data tried was sealed under a key the installation no longer configures (one replaced, or dropped after a rotation): every recheck samples further rows of each store and accepts the key once it opens one, so if data sealed under this key exists the controller contends once a recheck reaches it; if that older key still exists, configure it as APEXLOAD_WRAPPING_PREVIOUS_MASTER_KEY, APEXLOAD_WRAPPING_PREVIOUS_KEY_VAULT_KEY_ID or APEXLOAD_WRAPPING_PREVIOUS_KMS_KEY_ID and the data opens again; if it is gone, that data is already unreadable with the configured keys, and starting one controller once with " + wrappingKeyRebindEnvVar + "=1 (the other controllers stopped) records the configured key as the installation's key: a rebind opens, re-seals and deletes nothing, so that data stays unreadable until it is re-entered or recreated"

// errInstallationWrappingKeyWalking is the result of a first check whose key
// opened nothing and found nothing sealed before this process's walk of the
// stores has reached the end of every one: not a mismatch, and not a
// completed check. The controller does not contend; the next step follows
// sealedDataWalkPause later.
var errInstallationWrappingKeyWalking = errors.New("checking the installation's sealed data before recording the first wrapping key canary")

// errInstallationWrappingKeyRequirementUnknown is recorded for a controller
// with no wrapping key whose check of whether the installation requires one
// (installationRequiresWrappingKey) has failed for wrappingKeyCheckTransientGrace:
// it does not contend until a check completes (fail closed: a controller
// without the key leading an installation that uses one could open nothing
// the others sealed).
var errInstallationWrappingKeyRequirementUnknown = errors.New("could not check whether this installation uses a wrapping key, and this controller has none")

// errInstallationWrappingKeyMissing is the mismatch of a controller with no
// wrapping key in an installation that uses one: it has key canaries, or,
// with none, sealed data.
var errInstallationWrappingKeyMissing = errors.New("this controller has no wrapping key, but this installation uses one")

// wrappingKeyMissingGuidance is logged beside errInstallationWrappingKeyMissing.
const wrappingKeyMissingGuidance = "configure the installation's wrapping key in APEXLOAD_WRAPPING_MASTER_KEY, APEXLOAD_WRAPPING_KEY_VAULT_KEY_ID or APEXLOAD_WRAPPING_KMS_KEY_ID; or, to run the installation without a wrapping key, stop the other controllers and start one without a key once with " + wrappingKeyRebindEnvVar + "=1: controllers without a key may then contend, and none of them can open what the key sealed (a rebind opens, re-seals and deletes nothing)"

// wrappingKeyMismatchGuidance is logged beside a mismatch, outside any
// scrubbed field, so the variable names stay readable.
const wrappingKeyMismatchGuidance = "configure an active key the installation knows in APEXLOAD_WRAPPING_MASTER_KEY, APEXLOAD_WRAPPING_KEY_VAULT_KEY_ID or APEXLOAD_WRAPPING_KMS_KEY_ID; to rotate, first roll out the new key as APEXLOAD_WRAPPING_PREVIOUS_MASTER_KEY, APEXLOAD_WRAPPING_PREVIOUS_KEY_VAULT_KEY_ID or APEXLOAD_WRAPPING_PREVIOUS_KMS_KEY_ID, then make it active with the old key as previous; only if the installation's key is gone (what it sealed is then already unreadable with this key), stop the other controllers and start one once with " + wrappingKeyRebindEnvVar + "=1 to record this key as the installation's key: a rebind opens, re-seals and deletes nothing"

// installationKeyCanaryStore is the app_settings access the check needs.
type installationKeyCanaryStore interface {
	GetSetting(key string) (string, error)
	CompareAndSwapSetting(key, expected, value string) (bool, error)
}

// installationKeyCanaries is the stored set. Keyless, with no canary, is a
// REBIND made by a controller with no wrapping key: controllers without one
// may then contend over sealed data, and the first keyed check replaces it.
type installationKeyCanaries struct {
	Canaries []keywrap.WrappedKey `json:"canaries"`
	Keyless  bool                 `json:"keyless,omitempty"`
}

// sealedDataProbe tries wrapper on data the installation already sealed; err
// is any failure other than a refusal (a key service that cannot be reached).
type sealedDataProbe func(ctx context.Context, wrapper keywrap.KeyWrapper) (sealedDataProbeResult, error)

// sealedDataProbeResult is what a sealed-data probe found: how many items
// opened, how many active runs' tokens, ended runs' tokens and other sealed
// items of stored runs every configured key refused, and whether the authoring
// receipt key refused them.
type sealedDataProbeResult struct {
	opened        int
	activeRefused int
	staleRefused  int
	// retainedRefused counts the other sealed items of stored runs every
	// configured key refused: a run's sealed pinned-secret key (which a
	// terminal run keeps once its token is retired, HA-16) and the tokens and
	// pinned-secret keys an evacuation journal nests. Like an ended run's
	// token, they are evidence only when nothing opens.
	retainedRefused int
	// storedRefused counts the sampled wrapped data keys of the other stores
	// (secrets, sessions, business keys, live tables, connection credentials)
	// every configured key refused; evidence only when nothing opens.
	storedRefused  int
	receiptRefused bool
	// evidenceSeen reports that an earlier probe of this process found
	// sealed evidence (refused items) for the installation. The probe samples
	// further rows of each store on every recheck, so a later check may
	// happen to find no sealed item at all; once evidence was seen, only a
	// key that opens something may record the first canary.
	evidenceSeen bool
	// activeUnusable counts active runs' tokens no configured key can open
	// for a reason of the envelope (keywrap.ErrEnvelopeUnusable, as when the
	// key that sealed them is refused): evidence against the keys when
	// nothing opened. An ended run's is skipped.
	activeUnusable int
	// walkIncomplete reports that this process's walk of the stores has not
	// yet read every store to its end: a key that opened nothing does not
	// record the first canary until it has.
	walkIncomplete bool
	// unchecked counts the stored items the last complete walk skipped because
	// opening them failed the same way sealedDataWindowFailureLimit times in a
	// row (not an authentication failure, not a refusal): they are neither
	// evidence nor opened, so a key that opened nothing is not verified.
	unchecked int
}

// wrappingKeyCheckStatus is what a check that accepted the active key could
// not do: previous keys whose canary is not recorded, and whether the set was
// full. unverified is set while the controller contends without a completed
// check (the transient grace); walking while it does not contend because its
// walk of the stores has not concluded (errInstallationWrappingKeyWalking, or
// the keyless requirement check's walk).
type wrappingKeyCheckStatus struct {
	previousUnrecorded int
	canarySetFull      bool
	unverified         bool
	walking            bool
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
				if evidence := found.sealedEvidence(); found.opened == 0 && (evidence > 0 || found.evidenceSeen) {
					// What a run or a store sealed is evidence; the receipt key
					// alone is not.
					if evidence == 0 {
						return status, fmt.Errorf("%w: %w (this check sampled no sealed item, but an earlier check of this controller found sealed data none of which opened)", errInstallationWrappingKeyMismatch, errInstallationWrappingKeyUnverified)
					}
					return status, fmt.Errorf("%w: %w (%d sealed item(s) of stored runs and stores refused the configured keys, none opened)", errInstallationWrappingKeyMismatch, errInstallationWrappingKeyUnverified, evidence)
				}
				// A key that opened nothing defines the installation only once
				// every store was read to its end with nothing sealed found: a
				// sample that happens to hold no sealed item proves nothing.
				if found.opened == 0 && found.walkIncomplete {
					return status, errInstallationWrappingKeyWalking
				}
				if found.opened == 0 && found.unchecked > 0 {
					return status, fmt.Errorf("could not verify the wrapping key: %d sealed item(s) failed to open the same way at %d checks in a row and were skipped, and nothing else sealed was found", found.unchecked, sealedDataWindowFailureLimit)
				}
				if found.staleRefused > 0 || found.retainedRefused > 0 || found.storedRefused > 0 || found.receiptRefused {
					slog.Warn("the configured wrapping key cannot open some older sealed data of this installation (ended runs, runs' sealed secrets or evacuation journals, stored secrets, sessions, business keys, live tables or connection credentials, or the authoring receipt key); recording its canary",
						"ended_run_tokens", found.staleRefused, "run_sealed_items", found.retainedRefused, "stored_sealed_items", found.storedRefused, "authoring_receipt_key", found.receiptRefused, "opened", found.opened)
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
	return loadInstallationKeyCanariesContext(context.Background(), store)
}

// contextSettingReader is a store whose settings reads end with a context.
type contextSettingReader interface {
	GetSettingContext(ctx context.Context, key string) (string, error)
}

// loadInstallationKeyCanariesContext is loadInstallationKeyCanaries whose
// reads end with ctx when the store supports it.
func loadInstallationKeyCanariesContext(ctx context.Context, store installationKeyCanaryStore) (string, installationKeyCanaries, error) {
	getSetting := store.GetSetting
	if reader, ok := store.(contextSettingReader); ok {
		getSetting = func(key string) (string, error) { return reader.GetSettingContext(ctx, key) }
	}
	var set installationKeyCanaries
	raw, err := getSetting(installationWrappingKeyCanariesSetting)
	if err != nil {
		return "", set, fmt.Errorf("read the installation's key canaries: %w", err)
	}
	if strings.TrimSpace(raw) == "" {
		legacy, err := getSetting(installationWrappingKeyCanarySetting)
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
		if raw, err = getSetting(installationWrappingKeyCanariesSetting); err != nil {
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
// this installation already sealed: what stored continue-policy runs sealed
// (storedRunSealedItems), active runs' tokens first, then every other item
// newest run first, at most maxSealedDataProbes items; a bounded sample of the
// wrapped data keys of the other stores (storedSealedKeyEnvelopes), at most
// maxStoredSealedProbes; and the authoring receipt credential key. A terminal
// run's token is retired with the run (HA-16), so an ended run is evidence
// through its token only in rows written before that, and otherwise through
// the sealed pinned secrets it keeps. Only data keys are opened, never the
// values they seal, and what opens is cleared at once.
//
// The store sample walks every store across probes (see advanceProbeWalk).
// While a walk goes on with nothing opened and nothing sealed found (the
// previous probe's result was walking), the runs' items and the receipt key
// are tried only at the step that completes the walk: they do not change from
// one step to the next, and decoding every stored run's record at each step
// would cost the runner's lock for nothing.
func (s *Server) installationSealedDataProbe(ctx context.Context, wrapper keywrap.KeyWrapper) (found sealedDataProbeResult, err error) {
	ctx, cancel := context.WithTimeout(ctx, sealedDataProbeTimeout)
	defer cancel()
	s.wrappingKey.mu.Lock()
	// The walk that goes on at the walk's pace after evidence was first found
	// (evidenceWalkPending) skips them likewise: they were tried at the first
	// step of the walk, and are tried again at the step that completes it.
	walking := s.wrappingKey.probeWalking || s.wrappingKey.evidenceWalkPending
	// The windows are those of the failed probes before (a failed probe leaves
	// them where they were): at the last allowed failure in a row, the items
	// that fail are skipped instead.
	skipFailing := s.wrappingKey.storedFailures >= sealedDataWindowFailureLimit-1
	s.wrappingKey.mu.Unlock()
	var sample storedSealedSample
	sampled, storedFailed, skipped := false, false, 0
	defer func() {
		s.wrappingKey.mu.Lock()
		defer s.wrappingKey.mu.Unlock()
		// Evidence found by any probe of this process stays evidence, even when
		// the probe then failed: a later window that happens to hold no sealed
		// item must not let a key that opened nothing record the first canary
		// (the walking sample changes on every recheck). Only a walk that reads
		// every store to its end with no evidence clears it.
		if found.sealedEvidence() > 0 || found.activeRefused > 0 {
			if !s.wrappingKey.sealedEvidenceSeen && found.activeRefused == 0 && found.opened == 0 {
				// Newly seen: the rest of the walk follows at the walk's pace
				// (evidenceWalkPending). An active run's refused token refuses
				// the key on its own, and is rechecked at the recheck interval.
				s.wrappingKey.evidenceWalkPending = true
			}
			s.wrappingKey.sealedEvidenceSeen = true
			s.wrappingKey.probeCycleEvidence = true
		}
		switch {
		case err == nil:
			s.wrappingKey.storedFailures = 0
		case storedFailed:
			s.wrappingKey.storedFailures++
		}
		// The walking windows move on only after a probe that completed: one
		// that fails (a key service outage while opening the sample, a
		// timeout) leaves them where they were, so the next probe samples the
		// same windows instead of skipping them for a whole cycle.
		if err == nil && sampled {
			s.wrappingKey.advanceProbeWalk(sample, skipped)
		}
		found.evidenceSeen = s.wrappingKey.sealedEvidenceSeen
		found.walkIncomplete = !s.wrappingKey.probeWalkComplete
		found.unchecked = s.wrappingKey.probeLastUnchecked
		if err == nil {
			s.wrappingKey.probeWalking = found.opened == 0 && found.sealedEvidence() == 0 && !found.evidenceSeen && found.walkIncomplete
		}
	}()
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
	stored, sample, err := s.storedSealedKeyEnvelopes(ctx, storedSealedSamplesPerSource)
	if err != nil {
		return found, err
	}
	sampled = true
	settled := !walking || s.wrappingKey.probeWalkCompletes(sample)
	if settled && s.runner != nil {
		items := s.storedRunsSealedItems()
		slices.SortFunc(items, func(a, b runSealedItem) int {
			// Active runs' tokens first: only they refuse a key on their own.
			if aActive, bActive := a.kind == runSealedActiveToken, b.kind == runSealedActiveToken; aActive != bActive {
				if aActive {
					return -1
				}
				return 1
			}
			if c := b.at.Compare(a.at); c != 0 {
				return c
			}
			if c := cmp.Compare(a.testID, b.testID); c != 0 {
				return c
			}
			return cmp.Compare(a.rank, b.rank)
		})
		for i, sealed := range items {
			if i >= maxSealedDataProbes {
				break
			}
			refused, unusable, err := try(sealed.wrapped, sealed.aad)
			if err != nil {
				return found, err
			}
			switch {
			case refused && sealed.kind == runSealedActiveToken:
				found.activeRefused++
			case refused && sealed.kind == runSealedEndedToken:
				found.staleRefused++
			case refused:
				found.retainedRefused++
			case unusable && sealed.kind == runSealedActiveToken:
				found.activeUnusable++
			}
		}
	}
	for i, sealed := range stored {
		if i >= maxStoredSealedProbes {
			break
		}
		// An envelope unusable for a reason of its own is skipped, like a
		// run's item other than an active token.
		refused, _, err := try(sealed.wrapped, sealed.aad)
		if err != nil {
			if skipFailing {
				// It failed this way at every probe of these windows: it is
				// skipped, so the walk moves on, and counted as unchecked.
				skipped++
				slog.Warn("skipping a sealed item of the installation that failed to open at several checks in a row; it is neither opened nor evidence against the key",
					"store", string(sealed.source), "checks", sealedDataWindowFailureLimit, "error", err)
				continue
			}
			storedFailed = true
			return found, err
		}
		if refused {
			found.storedRefused++
		}
	}
	if settled && s.store != nil {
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

// storedRunsSealedItems lists what every stored run sealed
// (storedRunSealedItems), under the runner's read lock.
func (s *Server) storedRunsSealedItems() []runSealedItem {
	if s.runner == nil {
		return nil
	}
	s.runner.mu.RLock()
	defer s.runner.mu.RUnlock()
	var items []runSealedItem
	for _, test := range s.runner.tests {
		items = append(items, storedRunSealedItems(test)...)
	}
	return items
}

// probeWalkCompletes reports whether a probe that completes with sample
// completes the current walk (advanceProbeWalk).
func (c *wrappingKeyCheck) probeWalkCompletes(sample storedSealedSample) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !sample.walkable {
		return true
	}
	ended := len(c.probeEnded)
	for _, source := range sample.ended {
		if !c.probeEnded[source] {
			ended++
		}
	}
	return ended >= storage.SealedKeySampleStores
}

// advanceProbeWalk records a completed probe's step of the walk (the caller
// holds c.mu): its cursors, the stores whose end it reached, and the items it
// skipped. A walk starts with no cursors (at the beginning of every store) and
// is complete once every store has reached its end since it started (a store
// that ends early starts over and is read again meanwhile); with no store
// sampler there is nothing to walk. When a walk completes, the next starts
// over from the beginning of every store, the probe walk counts as complete
// for the rest of the process (probeWalkComplete), what it skipped is
// remembered (probeLastUnchecked), the fast pace after evidence ends
// (evidenceWalkPending), and evidence seen earlier is forgotten if this walk
// found none (the unreadable items were removed).
func (c *wrappingKeyCheck) advanceProbeWalk(sample storedSealedSample, skipped int) {
	c.sampleCursors = sample.next
	c.probeCycleUnchecked += skipped
	if c.probeEnded == nil {
		c.probeEnded = map[storage.SealedKeySource]bool{}
	}
	for _, source := range sample.ended {
		c.probeEnded[source] = true
	}
	if sample.walkable && len(c.probeEnded) < storage.SealedKeySampleStores {
		return
	}
	c.probeWalkComplete = true
	c.evidenceWalkPending = false
	c.probeLastUnchecked = c.probeCycleUnchecked
	if !c.probeCycleEvidence {
		c.sealedEvidenceSeen = false
	}
	c.sampleCursors, c.probeEnded, c.probeCycleEvidence, c.probeCycleUnchecked = nil, nil, false, 0
}

// runSealedItemKind is how the probe counts an item of a stored run.
type runSealedItemKind int

const (
	// runSealedActiveToken is the run supervision token of an active run's
	// checkpoint: a successor must open it, and every arm seals it again
	// under the active key, so its refusal refuses a key. Nothing else is:
	// pinned secrets are carried unchanged from an earlier arm when no group
	// holds them, and an evacuation journal's nested tokens copy an earlier
	// arm's, so either may predate a deliberate key change.
	runSealedActiveToken runSealedItemKind = iota
	// runSealedEndedToken is the token of an ended run's checkpoint, written
	// before terminal runs retired it (HA-16; no migration rewrites those
	// rows).
	runSealedEndedToken
	// runSealedRetained is any other item: a sealed pinned-secret key (a
	// retired checkpoint keeps it) or a token or pinned-secret key an
	// evacuation journal nests.
	runSealedRetained
)

// runSealedItem is one value a stored run sealed under the installation's key.
type runSealedItem struct {
	testID  string
	kind    runSealedItemKind
	at      time.Time
	rank    int
	wrapped keywrap.WrappedKey
	aad     []byte
}

// storedRunSealedItems lists what test's stored continuity record holds
// sealed under the installation's wrapping key, in the order the probe tries
// them: a checkpoint's token, then its pinned-secret key; for an evacuation
// journal, the tokens of its nested checkpoints (prior, roll-forward,
// restart), then their pinned-secret keys. An item two nested checkpoints
// share is listed once. A terminal run's retired record (HA-16) holds only
// its pinned-secret keys, and none when the run pinned no secrets. The caller
// holds the runner's lock.
func storedRunSealedItems(test *ManagedTest) []runSealedItem {
	if test == nil || strings.TrimSpace(test.continuityCheckpoint) == "" {
		return nil
	}
	raw := test.continuityCheckpoint
	at := test.CreatedAt
	if test.StartedAt != nil {
		at = *test.StartedAt
	}
	var items []runSealedItem
	seen := map[string]bool{}
	add := func(kind runSealedItemKind, wrapped keywrap.WrappedKey, aad []byte) {
		if strings.TrimSpace(wrapped.Ciphertext) == "" {
			return
		}
		key := wrapped.Ciphertext + "\x00" + string(aad)
		if seen[key] {
			return
		}
		seen[key] = true
		items = append(items, runSealedItem{testID: test.ID, kind: kind, at: at, rank: len(items), wrapped: wrapped, aad: aad})
	}
	addPinned := func(checkpoint *runContinuityCheckpoint) {
		if checkpoint != nil && checkpoint.PinnedSecretKey != nil {
			add(runSealedRetained, *checkpoint.PinnedSecretKey, runSecretSnapshotAAD(test.ID))
		}
	}
	if interruptedRunEvacuation(raw) {
		var journal runEvacuationCheckpoint
		if json.Unmarshal([]byte(raw), &journal) != nil {
			return nil
		}
		nested := []*runContinuityCheckpoint{&journal.Prior, journal.RollForwardCheckpoint, journal.RestartCheckpoint}
		for _, checkpoint := range nested {
			if checkpoint != nil {
				add(runSealedRetained, checkpoint.RunSupervisionToken, runSupervisionTokenAAD(test.ID, checkpoint.ExecutionGeneration))
			}
		}
		for _, checkpoint := range nested {
			addPinned(checkpoint)
		}
		return items
	}
	checkpoint, present, err := decodeRunContinuityCheckpoint(raw)
	if err != nil || !present {
		return nil
	}
	kind := runSealedEndedToken
	if !isTerminalTestStatus(test.Status) {
		kind = runSealedActiveToken
	}
	add(kind, checkpoint.RunSupervisionToken, runSupervisionTokenAAD(test.ID, checkpoint.ExecutionGeneration))
	addPinned(&checkpoint)
	return items
}

// installationSealedKeySampler is the read the probe makes of the stores
// that keep data keys wrapped by the installation's key.
type installationSealedKeySampler interface {
	SampleSealedKeys(ctx context.Context, request storage.SealedKeySampleRequest) (storage.SealedKeySampleSet, error)
}

// storedSealedEnvelope is one wrapped data key of a store and its binding.
type storedSealedEnvelope struct {
	source  storage.SealedKeySource
	wrapped keywrap.WrappedKey
	aad     []byte
}

// storedSealedSample is where a store sample leaves the probe's walk: the
// cursors the next sample resumes at, the stores whose end it reached, and
// whether there is a store sampler at all (with none there is nothing to
// walk).
type storedSealedSample struct {
	next     storage.SealedKeySampleCursors
	ended    []storage.SealedKeySource
	walkable bool
}

// storedSealedKeyEnvelopes reads at most perSource wrapped data keys of each
// store the installation's key wrapper seals besides runs, from bounded
// windows of the store's rows (see storage.SampleSealedKeys; the walking
// windows are sealedDataWalkWindow rows), each with the binding its store
// seals it with. Each call resumes walking the stores where this controller's
// previous completed probe stopped, and returns where the next one resumes,
// which the probe records only once it has tried every envelope (a probe that
// fails, as on a key service outage, samples the same windows again), so
// successive checks see every row. A sample that cannot be decoded, or whose
// store this build does not know, is left out. Nothing is opened here.
func (s *Server) storedSealedKeyEnvelopes(ctx context.Context, perSource int) (envelopes []storedSealedEnvelope, walk storedSealedSample, err error) {
	sampler, ok := s.store.(installationSealedKeySampler)
	if !ok || sampler == nil {
		return nil, walk, nil
	}
	s.wrappingKey.mu.Lock()
	cursors := s.wrappingKey.sampleCursors
	s.wrappingKey.mu.Unlock()
	sampled, err := sampler.SampleSealedKeys(ctx, storage.SealedKeySampleRequest{PerSource: perSource, Cursors: cursors, WalkWindow: s.wrappingKey.walkRows()})
	if err != nil {
		return nil, walk, fmt.Errorf("read the installation's sealed stores: %w", err)
	}
	envelopes = make([]storedSealedEnvelope, 0, len(sampled.Samples))
	for _, sample := range sampled.Samples {
		if envelope, ok := storedSealedKeyEnvelope(sample); ok {
			envelopes = append(envelopes, envelope)
		}
	}
	return envelopes, storedSealedSample{next: sampled.Cursors, ended: sampled.Ended, walkable: true}, nil
}

// storedSealedKeyEnvelope is sample's wrapped key and the binding its store
// seals it with: the same as each store's own open uses.
func storedSealedKeyEnvelope(sample storage.SealedKeySample) (storedSealedEnvelope, bool) {
	envelope := storedSealedEnvelope{source: sample.Source}
	wrappedJSON := sample.Wrapped
	switch sample.Source {
	case storage.SealedKeyProjectSecret:
		envelope.aad = secretstore.SecretKeyAAD(sample.ID, sample.Name)
	case storage.SealedKeyApplicationSecret:
		envelope.aad = secretstore.SecretKeyAAD(storage.ApplicationSecretScopeID(sample.ID), sample.Name)
	case storage.SealedKeyProtectedSourceSession:
		envelope.aad = secretstore.ProtectedSourceSessionKeyAAD(sample.ID, sample.ProjectID, sample.Actor, sample.ExpiresAt)
	case storage.SealedKeyBusinessKey:
		envelope.aad = businessKeyAAD(sample.ID)
	case storage.SealedKeyRunLiveTable, storage.SealedKeyProjectLiveTable:
		// The sample is the "key" member of the table's seed metadata
		// (liveTablePrivateMetadata.Key).
		envelope.aad = liveTableKeyAAD(sample.ID)
	case storage.SealedKeyClusterConnection:
		kind, ok := map[string]clusterCredentialKind{
			storage.SealedKeyClientSecret:  clusterCredentialAADClientSecret,
			storage.SealedKeyStaticToken:   clusterCredentialStaticToken,
			storage.SealedKeyAWSSecretKey:  clusterCredentialAWSSecretKey,
			storage.SealedKeyAWSExternalID: clusterCredentialAWSExternalID,
		}[sample.Name]
		if !ok {
			return envelope, false
		}
		envelope.aad = clusterCredentialAAD(sample.ID, kind)
	case storage.SealedKeyCloudConnection:
		kind, ok := map[string]cloudCredentialKind{
			storage.SealedKeyClientSecret:  cloudCredentialAzureClientSecret,
			storage.SealedKeyAWSSecretKey:  cloudCredentialAWSSecretKey,
			storage.SealedKeyAWSExternalID: cloudCredentialAWSExternalID,
		}[sample.Name]
		if !ok {
			return envelope, false
		}
		envelope.aad = cloudCredentialAAD(sample.ID, kind)
	default:
		return envelope, false
	}
	if json.Unmarshal([]byte(wrappedJSON), &envelope.wrapped) != nil || strings.TrimSpace(envelope.wrapped.Ciphertext) == "" {
		return envelope, false
	}
	return envelope, true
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
	// recheck, when set, replaces wrappingKeyCheckMismatchRetry, grace
	// wrappingKeyCheckTransientGrace, and requirement
	// wrappingKeyRequirementTimeout (tests only).
	recheck     time.Duration
	grace       time.Duration
	requirement time.Duration
	// status is what the latest accepting check could not record, or that
	// the controller contends unverified; retrying is set while the
	// background recheck of it runs.
	status   wrappingKeyCheckStatus
	retrying bool
	verified bool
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
	// keylessWatching is set while watchKeylessInstallation runs.
	keylessWatching bool
	// sampleCursors is where the next store sample of the sealed-data probe
	// resumes walking each store (storage.SampleSealedKeys). probeEnded lists
	// the stores the current walk has read to their end, probeCycleEvidence
	// and probeCycleUnchecked what it found and skipped; probeWalkComplete is
	// set once a walk of this process completed, and probeLastUnchecked is
	// what the last complete walk skipped (advanceProbeWalk). probeWalking is
	// set while the previous probe's result was a walk going on with nothing
	// found; storedFailures counts the probes in a row that failed opening a
	// stored item of the same windows.
	sampleCursors       storage.SealedKeySampleCursors
	probeEnded          map[storage.SealedKeySource]bool
	probeCycleEvidence  bool
	probeCycleUnchecked int
	probeWalkComplete   bool
	probeLastUnchecked  int
	probeWalking        bool
	storedFailures      int
	// walkWindow and walkPause, when set, replace sealedDataWalkWindow and
	// sealedDataWalkPause (tests only).
	walkWindow int
	walkPause  time.Duration
	// keylessCursors and keylessEnded are the walk of a controller with no
	// wrapping key (installationRequiresWrappingKey): where its next store
	// sample resumes, and the stores it has walked to the end since the walk
	// began.
	keylessCursors storage.SealedKeySampleCursors
	keylessEnded   map[storage.SealedKeySource]bool
	// sealedEvidenceSeen is set once a probe of this process found sealed
	// evidence (sealedDataProbeResult.evidenceSeen), until a later walk of
	// every store finds none.
	sealedEvidenceSeen bool
	// evidenceWalkPending is set when a probe finds sealed evidence that was
	// not seen before (and no active run's token refused the keys), until the
	// walk in progress completes (advanceProbeWalk): meanwhile a refused key's
	// rechecks follow one another sealedDataWalkPause apart, not every recheck
	// interval, so a correct key whose data lies deep in a large store is
	// accepted once the walk reaches it, not hours later (evidenceWalking).
	evidenceWalkPending bool
}

// evidenceWalking reports whether the walk in progress when sealed evidence
// was first found has not completed yet (evidenceWalkPending).
func (c *wrappingKeyCheck) evidenceWalking() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.evidenceWalkPending
}

func (c *wrappingKeyCheck) walkRows() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.walkWindow > 0 {
		return c.walkWindow
	}
	return sealedDataWalkWindow
}

func (c *wrappingKeyCheck) walkStepPause() time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.walkPause > 0 {
		return c.walkPause
	}
	return sealedDataWalkPause
}

// setWalking records whether the controller does not contend because its walk
// of the stores goes on (wrappingKeyCheckStatus.walking).
func (c *wrappingKeyCheck) setWalking(walking bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.status.walking = walking
}

// sealedEvidence counts the probe's refused sealed items that are evidence
// against the configured keys when nothing opens (the receipt key alone is
// not).
func (r sealedDataProbeResult) sealedEvidence() int {
	return r.staleRefused + r.retainedRefused + r.activeUnusable + r.storedRefused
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
	c.verified = true
}

// wrappingKeyCondition names the kind of a check's refusal, for logging each
// kind once.
func wrappingKeyCondition(err error) string {
	switch {
	case errors.Is(err, errInstallationWrappingKeyMissing):
		return "missing"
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
	if mismatch == nil {
		c.verified = true
	}
	c.mu.Unlock()
}

func (c *wrappingKeyCheck) isVerified() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.verified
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

func (c *wrappingKeyCheck) requirementTimeout() time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.requirement > 0 {
		return c.requirement
	}
	return wrappingKeyRequirementTimeout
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
// A controller with no wrapping key is judged by
// awaitInstallationWithoutWrappingKey.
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
	if s.runner == nil {
		return true
	}
	keyless := s.runner.continuityKeyWrapper == nil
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
	// A walk of the stores that has not concluded keeps the controller from
	// contending too (it is set only while this wait goes on).
	s.leadership.setContendGate(func() bool {
		return s.wrappingKey.mismatchError() == nil && !s.wrappingKey.checkStatus().walking
	})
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
	if keyless {
		return s.awaitInstallationWithoutWrappingKey(ctx, store, rebind)
	}
	if requested {
		slog.Warn("the installation's wrapping key canaries will be replaced by one for this controller's key; stop the other controllers first, and unset the variable once this controller has started", "env", wrappingKeyRebindEnvVar)
	}
	var transientSince time.Time
	mismatchSeen, walkReported := false, false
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
		switch {
		case errors.Is(err, errInstallationWrappingKeyWalking):
			// The first canary waits for the walk of every store: the
			// controller does not contend meanwhile (readiness says so), and
			// the next step follows shortly. Each step is a completed read.
			transientSince = time.Time{}
			s.wrappingKey.setWalking(true)
			if !walkReported {
				slog.Info("the configured wrapping key opened none of the sealed data sampled so far, and none was found: reading every store of the installation before recording the first wrapping key canary and contending for execution leadership")
				walkReported = true
			}
			wait = s.wrappingKey.walkStepPause()
		case errors.Is(err, errInstallationWrappingKeyMismatch):
			mismatchSeen, transientSince = true, time.Time{}
			s.wrappingKey.setWalking(false)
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
			if errors.Is(err, errInstallationWrappingKeyUnverified) && s.wrappingKey.evidenceWalking() {
				// Sealed data none of which opened was just found: the rest of
				// the walk follows at the walk's pace, so a key whose data lies
				// further on in a large store is accepted once the walk reaches
				// it; after that walk, the recheck interval applies.
				wait = s.wrappingKey.walkStepPause()
			}
			if refused {
				// A refusal may last (a key pending deletion); back off.
				refusedWait = min(max(2*refusedWait, wait), wrappingKeyRecheckMaxWait*wait)
				wait = refusedWait
			}
		default:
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

// keylessInstallationCanaries is the set a rebind made without a wrapping key
// stores: no canary, and controllers without a key may contend.
const keylessInstallationCanaries = `{"canaries":[],"keyless":true}`

// installationRequiresWrappingKey reports why a controller with no wrapping
// key must not contend ("" when it may): the installation has key canaries,
// or, with none and not marked keyless, holds sealed data (what stored runs
// sealed, or a wrapped data key of another store). One sealed item is enough,
// so each store sample stops at the first store holding one. The stores are
// walked across calls like the keyed probe's sample (storage.SampleSealedKeys):
// each call reads the next windows of each store, resuming where the previous
// call stopped, and "no requirement" is concluded only once every store has
// been walked to its end with nothing sealed found; until then walking is
// set (and the reason is ""), and the caller checks again. The walking
// windows are sealedDataWalkWindow rows. What stored runs sealed is counted
// at the first step of a walk and at the step that completes it, not at the
// steps between (decoding every stored run's record takes the runner's lock).
// A call that finds a requirement starts the walk over, and a failed call
// leaves it where it was. With canariesOnly it reads only the canaries, and
// never walks. Each
// call ends after the requirement timeout (wrappingKeyRequirementTimeout), an
// error the callers retry like any other failed read.
func (s *Server) installationRequiresWrappingKey(ctx context.Context, store installationKeyCanaryStore, canariesOnly bool) (reason string, walking bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, s.wrappingKey.requirementTimeout())
	defer cancel()
	_, set, err := loadInstallationKeyCanariesContext(ctx, store)
	if err != nil {
		return "", false, err
	}
	if len(set.Canaries) > 0 {
		return fmt.Sprintf("the installation has %d wrapping key canaries", len(set.Canaries)), false, nil
	}
	if set.Keyless || canariesOnly {
		return "", false, nil
	}
	runsSealed := func() string {
		if items := len(s.storedRunsSealedItems()); items > 0 {
			s.wrappingKey.restartKeylessWalk()
			return fmt.Sprintf("stored runs hold %d sealed item(s)", items)
		}
		return ""
	}
	s.wrappingKey.mu.Lock()
	cursors := s.wrappingKey.keylessCursors
	inProgress := s.wrappingKey.keylessEnded != nil
	s.wrappingKey.mu.Unlock()
	if !inProgress {
		if reason := runsSealed(); reason != "" {
			return reason, false, nil
		}
	}
	sampler, ok := s.store.(installationSealedKeySampler)
	if !ok || sampler == nil {
		return "", false, nil
	}
	sampled, err := sampler.SampleSealedKeys(ctx, storage.SealedKeySampleRequest{PerSource: 1, First: true, Cursors: cursors, WalkWindow: s.wrappingKey.walkRows()})
	if err != nil {
		return "", false, fmt.Errorf("read the installation's sealed stores: %w", err)
	}
	if len(sampled.Samples) > 0 {
		// Any wrapped key counts, even one this build could not decode: the
		// row was sealed under a key.
		s.wrappingKey.restartKeylessWalk()
		return fmt.Sprintf("the %s store holds sealed data", strings.ReplaceAll(string(sampled.Samples[0].Source), "_", " ")), false, nil
	}
	s.wrappingKey.mu.Lock()
	s.wrappingKey.keylessCursors = sampled.Cursors
	if s.wrappingKey.keylessEnded == nil {
		s.wrappingKey.keylessEnded = map[storage.SealedKeySource]bool{}
	}
	for _, source := range sampled.Ended {
		s.wrappingKey.keylessEnded[source] = true
	}
	complete := len(s.wrappingKey.keylessEnded) >= storage.SealedKeySampleStores
	if complete {
		// Every store was walked to its end: the walk is complete, and a later
		// call starts it over.
		s.wrappingKey.keylessCursors, s.wrappingKey.keylessEnded = nil, nil
	}
	s.wrappingKey.mu.Unlock()
	if !complete {
		return "", true, nil
	}
	if inProgress {
		// A run may have sealed something since the walk's first step.
		if reason := runsSealed(); reason != "" {
			return reason, false, nil
		}
	}
	return "", false, nil
}

// restartKeylessWalk starts the walk of installationRequiresWrappingKey over
// from the beginning of every store.
func (c *wrappingKeyCheck) restartKeylessWalk() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.keylessCursors, c.keylessEnded = nil, nil
}

// markInstallationKeyless applies a rebind requested by a controller with no
// wrapping key: the canaries are replaced by keylessInstallationCanaries. It
// reports whether the set is keyless now.
func markInstallationKeyless(store installationKeyCanaryStore) (bool, error) {
	raw, set, err := loadInstallationKeyCanaries(store)
	if err != nil {
		return false, err
	}
	if set.Keyless && len(set.Canaries) == 0 {
		return true, nil
	}
	swapped, err := store.CompareAndSwapSetting(installationWrappingKeyCanariesSetting, raw, keylessInstallationCanaries)
	if err != nil {
		return false, fmt.Errorf("record the installation as keyless: %w", err)
	}
	return swapped, nil
}

// awaitInstallationWithoutWrappingKey is awaitInstallationWrappingKey for a
// controller with no wrapping key: it waits, reporting the mismatch
// (errInstallationWrappingKeyMissing), while the installation requires a key
// (installationRequiresWrappingKey), and returns true once a check completes
// that finds it does not: one whose walk of every store to its end found
// nothing sealed. The walk's steps follow one another sealedDataWalkPause
// apart (each a bounded read of each store), so an installation with large
// stores takes longer to conclude; readiness is not ready meanwhile
// (wrappingKeyCheckStatus.walking), so a rolling update waits for it. Nothing
// persists the conclusion: every start walks again (a persisted keyless
// conclusion would have to be invalidated by every writer of sealed data). A
// requirement found is rechecked every recheck interval, the walk starting
// over. A check that cannot be made is
// retried and never
// lets the controller contend (fail closed); after
// wrappingKeyCheckTransientGrace of failures with no requirement seen,
// readiness reports errInstallationWrappingKeyRequirementUnknown. rebind (a
// rebind requested for this start) marks the installation keyless first.
// Once contending, watchKeylessInstallation keeps checking.
func (s *Server) awaitInstallationWithoutWrappingKey(ctx context.Context, store installationKeyCanaryStore, rebind bool) bool {
	if rebind {
		slog.Warn("this controller has no wrapping key: the installation's wrapping key canaries will be removed and controllers without a key allowed to contend; what the installation's key sealed cannot be opened by them. Stop the other controllers first, and unset the variable once this controller has started", "env", wrappingKeyRebindEnvVar)
	}
	var transientSince time.Time
	requirementSeen, unknownReported, walkReported := false, false, false
	delay := time.Second
	for {
		wait := delay
		var err error
		if rebind {
			var marked bool
			if marked, err = markInstallationKeyless(store); err == nil && marked {
				rebind = false
				s.wrappingKey.mu.Lock()
				s.wrappingKey.rebindUsed = true
				s.wrappingKey.mu.Unlock()
				slog.Warn("marked the installation keyless: controllers without a wrapping key may contend", "env", wrappingKeyRebindEnvVar)
			}
		}
		reason, walking := "", false
		if err == nil && !rebind {
			reason, walking, err = s.installationRequiresWrappingKey(ctx, store, false)
		}
		switch {
		case err == nil && walking:
			// The walk goes on after a short pause: each step is a bounded
			// read, and the controller does not contend until it ends. A
			// recorded unknown requirement stays until the walk concludes.
			transientSince = time.Time{}
			s.wrappingKey.setWalking(true)
			if !walkReported {
				slog.Info("this controller has no wrapping key: checking every store of the installation for sealed data before contending for execution leadership")
				walkReported = true
			}
			wait = s.wrappingKey.walkStepPause()
		case err != nil || rebind:
			if transientSince.IsZero() {
				transientSince = time.Now()
			}
			switch {
			case err != nil && !requirementSeen && !rebind && time.Since(transientSince) >= s.wrappingKey.transientGrace():
				// Fail closed: without the key this controller could open
				// nothing an installation that uses one sealed, and it cannot
				// tell. It keeps checking and contends once a check completes.
				s.wrappingKey.record(fmt.Errorf("%w: %w", errInstallationWrappingKeyRequirementUnknown, err))
				if !unknownReported {
					slog.Error("refusing execution leadership: this controller has no wrapping key and could not check whether this installation uses one; it contends once a check completes",
						"error", err, "remediation", "restore the database's responsiveness, or configure the installation's wrapping key on this controller")
					unknownReported = true
				}
			case err != nil:
				slog.Warn("could not check whether this installation uses a wrapping key yet", "error", err)
			}
			delay = min(2*delay, 10*time.Second)
		case reason == "":
			if requirementSeen || unknownReported {
				slog.Info("this installation does not require a wrapping key; contending for execution leadership")
			}
			s.wrappingKey.setWalking(false)
			s.wrappingKey.accept()
			s.watchKeylessInstallation(ctx, store)
			return true
		default:
			transientSince = time.Time{}
			mismatch := fmt.Errorf("%w: %w (%s)", errInstallationWrappingKeyMismatch, errInstallationWrappingKeyMissing, reason)
			s.wrappingKey.setWalking(false)
			s.wrappingKey.recordMismatch(mismatch)
			if !requirementSeen {
				slog.Error("refusing execution leadership: this controller has no wrapping key",
					"error", boundedtext.TruncateUTF8(scrub.Value(mismatch.Error(), scrub.Policy{}), 2048),
					"remediation", wrappingKeyMissingGuidance)
			}
			requirementSeen = true
			wait = s.wrappingKey.mismatchRetry()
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

// watchKeylessInstallation checks, in the background while ctx lasts, every
// recheck interval, whether a controller with no wrapping key that contends
// may still: once the installation records a canary (a keyed controller's
// first check), the mismatch is recorded, so the controller does not contend
// again, and a leading controller steps down. A rebind without a key that
// marks the installation keyless again lets it contend. Read failures are
// retried at the next interval.
func (s *Server) watchKeylessInstallation(ctx context.Context, store installationKeyCanaryStore) {
	s.wrappingKey.mu.Lock()
	if s.wrappingKey.keylessWatching {
		s.wrappingKey.mu.Unlock()
		return
	}
	s.wrappingKey.keylessWatching = true
	s.wrappingKey.mu.Unlock()
	done := func() {
		s.wrappingKey.mu.Lock()
		s.wrappingKey.keylessWatching = false
		s.wrappingKey.mu.Unlock()
	}
	started := s.launchBackground(func() {
		defer done()
		interval := s.wrappingKey.mismatchRetry()
		for {
			timer := time.NewTimer(interval)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
			reason, _, err := s.installationRequiresWrappingKey(ctx, store, true)
			if err != nil {
				if ctx.Err() != nil {
					return
				}
				slog.Warn("could not recheck whether this installation uses a wrapping key; it is retried", "error", err)
				continue
			}
			blocked := errors.Is(s.wrappingKey.mismatchError(), errInstallationWrappingKeyMissing)
			if reason == "" {
				if blocked {
					slog.Info("this installation no longer requires a wrapping key; contending for execution leadership again")
					s.wrappingKey.accept()
				}
				continue
			}
			if !blocked {
				mismatch := fmt.Errorf("%w: %w (%s)", errInstallationWrappingKeyMismatch, errInstallationWrappingKeyMissing, reason)
				s.wrappingKey.recordMismatch(mismatch)
				slog.Error("the installation now uses a wrapping key, and this controller has none; it does not contend for execution leadership",
					"error", boundedtext.TruncateUTF8(scrub.Value(mismatch.Error(), scrub.Policy{}), 2048),
					"remediation", wrappingKeyMissingGuidance)
			}
			// On every check, not only the first: a term acquired while the
			// mismatch was being recorded is given up at the next one.
			s.stepDownForWrappingKeyMismatch()
		}
	})
	if !started {
		done()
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
		wait, backoff := interval, interval
		for {
			timer := time.NewTimer(wait)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
			unverified := s.wrappingKey.checkStatus().unverified
			var probe sealedDataProbe
			if unverified {
				probe = s.installationSealedDataProbe
			}
			status, err := verifyInstallationWrappingKeyStatus(ctx, store, s.runner.continuityKeyWrapper, rebind, probe)
			if errors.Is(err, errInstallationWrappingKeyWalking) {
				// The probe's walk goes on (the controller contends unverified
				// meanwhile): its next step follows shortly, without backing off.
				wait = s.wrappingKey.walkStepPause()
				continue
			}
			if errors.Is(err, errInstallationWrappingKeyUnverified) && s.wrappingKey.evidenceWalking() {
				// As at start-up: the walk after sealed evidence was first found
				// goes on at the walk's pace, without backing off.
				wait = s.wrappingKey.walkStepPause()
			} else {
				backoff = min(2*backoff, wrappingKeyRecheckMaxWait*interval)
				wait = backoff
			}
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
	// A standalone term has no successor to step down to.
	if s.leadership == nil || s.leadership.standalone || !s.leadership.IsLeader() {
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
