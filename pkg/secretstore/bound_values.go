package secretstore

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jasonczech/apexload/pkg/credential"
	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/storage"
)

// BoundValue is one named, non-secret value stored with a secret, such as the
// user name that belongs to a password. Scripts read it as
// {{secret.NAME:field}}. Bound values are plain: they are listed in clear and
// are never registered as redaction material.
type BoundValue struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

const (
	// MaxBoundValues bounds how many bound values one secret carries.
	MaxBoundValues = 16
	// MaxBoundValueBytes bounds one bound value.
	MaxBoundValueBytes = 1024
)

var (
	// ErrBoundValuesUnsupported means the provider that owns the secret cannot
	// store bound values (the read-only environment namespace, or a store
	// without the capability).
	ErrBoundValuesUnsupported = errors.New("this secret's provider cannot store bound values")
	// ErrBoundValuesConflict means the stored bound values changed since the
	// caller read the revision it supplied.
	ErrBoundValuesConflict = errors.New("bound values changed; refresh the secret before saving")
	// ErrBoundValuesConflictAfterRotation means an external provider's value
	// was rotated, but the bound values changed between the revision check and
	// the metadata write, so the requested bound values were not saved.
	ErrBoundValuesConflictAfterRotation = errors.New("the secret value was rotated, but its bound values changed meanwhile; refresh the secret and save the bound values again")
)

// CanonicalBoundValues validates bound values for the secret secretName and
// returns them with lower-case names, sorted by name. An empty input returns
// nil.
func CanonicalBoundValues(secretName string, values []BoundValue) ([]BoundValue, error) {
	if len(values) == 0 {
		return nil, nil
	}
	if len(values) > MaxBoundValues {
		return nil, fmt.Errorf("a secret can carry at most %d bound values", MaxBoundValues)
	}
	secretName = strings.TrimSpace(secretName)
	result := make([]BoundValue, 0, len(values))
	seen := make(map[string]struct{}, len(values))
	for _, item := range values {
		name, err := credential.CheckBoundValueName(item.Name)
		if err != nil {
			return nil, err
		}
		if _, duplicate := seen[name]; duplicate {
			return nil, fmt.Errorf("bound value %q is listed more than once", name)
		}
		seen[name] = struct{}{}
		if secretName != "" && len(credential.BoundValueKey(secretName, name)) > credential.MaxLogicalNameBytes {
			return nil, fmt.Errorf("secret name and bound value name %q together exceed %d characters", name, credential.MaxLogicalNameBytes)
		}
		if err := checkBoundValueValue(name, item.Value); err != nil {
			return nil, err
		}
		result = append(result, BoundValue{Name: name, Value: item.Value})
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Name < result[j].Name })
	return result, nil
}

func checkBoundValueValue(name, value string) error {
	if len(value) == 0 || len(value) > MaxBoundValueBytes {
		return fmt.Errorf("bound value %q must contain 1-%d bytes", name, MaxBoundValueBytes)
	}
	if value != strings.TrimSpace(value) {
		return fmt.Errorf("bound value %q cannot start or end with whitespace", name)
	}
	if !utf8.ValidString(value) {
		return fmt.Errorf("bound value %q cannot contain control characters", name)
	}
	for _, r := range value {
		if r < 0x20 || r == 0x7f {
			return fmt.Errorf("bound value %q cannot contain control characters", name)
		}
	}
	if strings.EqualFold(value, "[REDACTED]") {
		return fmt.Errorf("bound value %q cannot be the [REDACTED] sentinel", name)
	}
	return nil
}

// EncodeBoundValues returns the stored form of canonical bound values: a JSON
// array, or "" for none.
func EncodeBoundValues(values []BoundValue) string {
	if len(values) == 0 {
		return ""
	}
	encoded, err := json.Marshal(values)
	if err != nil {
		// []BoundValue of strings always marshals.
		return ""
	}
	return string(encoded)
}

// DecodeBoundValues parses the stored form. "" decodes to nil.
func DecodeBoundValues(stored string) ([]BoundValue, error) {
	stored = strings.TrimSpace(stored)
	if stored == "" {
		return nil, nil
	}
	var values []BoundValue
	if err := json.Unmarshal([]byte(stored), &values); err != nil {
		return nil, errors.New("stored bound values are not valid JSON")
	}
	if len(values) == 0 {
		return nil, nil
	}
	return values, nil
}

// BoundValuesRevision is the compare token for a set of canonical bound
// values: the lower-case hex SHA-256 of their stored form, with none
// canonicalized to "[]" so the revision is never empty.
func BoundValuesRevision(values []BoundValue) string {
	encoded := EncodeBoundValues(values)
	if encoded == "" {
		encoded = "[]"
	}
	sum := sha256.Sum256([]byte(encoded))
	return hex.EncodeToString(sum[:])
}

// BoundValue returns the named bound value, matched case-insensitively.
func (m Metadata) BoundValue(name string) (string, bool) {
	name = strings.ToLower(strings.TrimSpace(name))
	for _, item := range m.BoundValues {
		if item.Name == name {
			return item.Value, true
		}
	}
	return "", false
}

// HasBoundValue reports whether the named bound value is set.
func (m Metadata) HasBoundValue(name string) bool {
	_, ok := m.BoundValue(name)
	return ok
}

// applyStoredBoundValues sets metadata's bound values and revision from their
// stored form.
func applyStoredBoundValues(metadata *Metadata, stored string) error {
	values, err := DecodeBoundValues(stored)
	if err != nil {
		return err
	}
	metadata.BoundValues = values
	metadata.BoundValuesRevision = BoundValuesRevision(values)
	return nil
}

// listedBoundValues is applyStoredBoundValues for listings: a row whose stored
// bound values cannot be decoded is still listed, without them, so one corrupt
// row does not hide the rest. Resolution (Get) fails closed instead.
func listedBoundValues(metadata *Metadata, stored string) {
	if err := applyStoredBoundValues(metadata, stored); err != nil {
		slog.Warn("secret bound values could not be decoded; listing the secret without them",
			"secret", metadata.Name, "provider", metadata.Provider)
		metadata.BoundValues = nil
		metadata.BoundValuesRevision = ""
	}
}

// BoundValuesStore is the optional capability to store bound values with a
// secret. Values passed in must already be canonical (CanonicalBoundValues).
// expectedRevision is the BoundValuesRevision the caller read; a stale one
// returns ErrBoundValuesConflict without changing anything.
type BoundValuesStore interface {
	// CreateWithBoundValues is Store.Create that also stores bound values.
	CreateWithBoundValues(ctx context.Context, projectID, name, value string, bound []BoundValue, actor string) (Metadata, error)
	// ReplaceWithBoundValues is Store.Replace that also replaces the bound
	// values in the same write.
	ReplaceWithBoundValues(ctx context.Context, projectID, name, value string, bound []BoundValue, expectedRevision, actor string) (Metadata, error)
	// SetBoundValues replaces only the bound values; the secret value is
	// untouched.
	SetBoundValues(ctx context.Context, projectID, name string, bound []BoundValue, expectedRevision, actor string) (Metadata, error)
}

type boundValuesCapability interface {
	BoundValuesSupported() bool
}

// SupportsBoundValues reports whether store can store bound values for the
// secrets it writes.
func SupportsBoundValues(store Store) bool {
	if store == nil || !store.Writable() {
		return false
	}
	if _, ok := store.(BoundValuesStore); !ok {
		return false
	}
	if capability, ok := store.(boundValuesCapability); ok {
		return capability.BoundValuesSupported()
	}
	return true
}

// CreateWithBoundValues creates through the first writable store, exactly as
// Chain.Create does, and refuses when that store cannot keep bound values.
func (c Chain) CreateWithBoundValues(ctx context.Context, projectID, name, value string, bound []BoundValue, actor string) (Metadata, error) {
	if len(bound) == 0 {
		return c.Create(ctx, projectID, name, value, actor)
	}
	target := c.firstWritable()
	if target == nil {
		return Metadata{}, ErrReadOnly
	}
	if !SupportsCreate(target) {
		return Metadata{}, ErrCreateUnsupported
	}
	writer, ok := target.(BoundValuesStore)
	if !ok || !SupportsBoundValues(target) {
		return Metadata{}, ErrBoundValuesUnsupported
	}
	if err := c.refuseExisting(ctx, projectID, name); err != nil {
		return Metadata{}, err
	}
	return writer.CreateWithBoundValues(ctx, projectID, name, value, bound, actor)
}

// ReplaceWithBoundValues replaces through the store that owns name, exactly as
// Chain.Replace does.
func (c Chain) ReplaceWithBoundValues(ctx context.Context, projectID, name, value string, bound []BoundValue, expectedRevision, actor string) (Metadata, error) {
	owner, err := c.owner(ctx, projectID, name)
	if err != nil {
		return Metadata{}, err
	}
	writer, ok := owner.(BoundValuesStore)
	if !ok || !SupportsBoundValues(owner) {
		return Metadata{}, ErrBoundValuesUnsupported
	}
	return writer.ReplaceWithBoundValues(ctx, projectID, name, value, bound, expectedRevision, actor)
}

// SetBoundValues sets the bound values on the store that owns name.
func (c Chain) SetBoundValues(ctx context.Context, projectID, name string, bound []BoundValue, expectedRevision, actor string) (Metadata, error) {
	owner, err := c.owner(ctx, projectID, name)
	if err != nil {
		return Metadata{}, err
	}
	writer, ok := owner.(BoundValuesStore)
	if !ok || !SupportsBoundValues(owner) {
		return Metadata{}, ErrBoundValuesUnsupported
	}
	return writer.SetBoundValues(ctx, projectID, name, bound, expectedRevision, actor)
}

// BoundValuesSupported reports whether the store that receives new secrets
// can keep bound values.
func (c Chain) BoundValuesSupported() bool {
	target := c.firstWritable()
	return target != nil && SupportsBoundValues(target)
}

func (c Chain) firstWritable() Store {
	for _, store := range c.Stores {
		if store != nil && store.Writable() {
			return store
		}
	}
	return nil
}

func (c Chain) refuseExisting(ctx context.Context, projectID, name string) error {
	for _, store := range c.Stores {
		if store == nil {
			continue
		}
		if _, _, err := store.Get(ctx, projectID, name); err == nil {
			return ErrAlreadyExists
		} else if !errors.Is(err, ErrNotFound) {
			return err
		}
	}
	if engine.ProjectKeyVaultBindingAllowlisted(projectID, name) {
		return ErrReservedBinding
	}
	return nil
}

// owner returns the store that holds name, as Chain.Replace finds it: a
// read-only owner is ErrReadOnly.
func (c Chain) owner(ctx context.Context, projectID, name string) (Store, error) {
	for _, store := range c.Stores {
		if store == nil {
			continue
		}
		if _, _, err := store.Get(ctx, projectID, name); err == nil {
			if !store.Writable() {
				return nil, ErrReadOnly
			}
			return store, nil
		} else if !errors.Is(err, ErrNotFound) {
			return nil, err
		}
	}
	if engine.ProjectKeyVaultBindingAllowlisted(projectID, name) {
		return nil, ErrReadOnly
	}
	return nil, ErrNotFound
}

// BoundValuesSupported reports whether the encrypted record store can keep
// bound values.
func (s *DatabaseStore) BoundValuesSupported() bool {
	if !s.Writable() {
		return false
	}
	_, ok := s.Records.(storage.ProjectSecretCipherBoundValuesStore)
	return ok
}

func (s *DatabaseStore) CreateWithBoundValues(ctx context.Context, projectID, name, value string, bound []BoundValue, actor string) (Metadata, error) {
	if !s.Writable() {
		return Metadata{}, ErrReadOnly
	}
	if engine.ProjectKeyVaultBindingAllowlisted(projectID, name) {
		return Metadata{}, ErrReservedBinding
	}
	record, err := s.encryptedRecord(ctx, projectID, name, value, actor)
	if err != nil {
		return Metadata{}, err
	}
	record.BoundValuesJSON = EncodeBoundValues(bound)
	return s.createRecord(record)
}

func (s *DatabaseStore) ReplaceWithBoundValues(ctx context.Context, projectID, name, value string, bound []BoundValue, expectedRevision, actor string) (Metadata, error) {
	if !s.Writable() {
		return Metadata{}, ErrReadOnly
	}
	projectID, name, err := validateIdentity(projectID, name)
	if err != nil {
		return Metadata{}, err
	}
	existing, err := s.Records.GetProjectSecretCipher(projectID, name)
	if err != nil {
		return Metadata{}, err
	}
	if err := checkStoredRevision(existing.BoundValuesJSON, expectedRevision); err != nil {
		return Metadata{}, err
	}
	record, err := s.encryptedRecord(ctx, projectID, name, value, actor)
	if err != nil {
		return Metadata{}, err
	}
	record.CreatedAt = existing.CreatedAt
	record.ReplaceBoundValues = true
	record.BoundValuesJSON = EncodeBoundValues(bound)
	record.ExpectedBoundValuesJSON = existing.BoundValuesJSON
	replaced, err := s.Records.ReplaceProjectSecretCipher(record)
	if err != nil {
		return Metadata{}, err
	}
	if !replaced {
		return Metadata{}, s.missingOrConflict(projectID, name)
	}
	return metadataFromRecord(record, true), nil
}

func (s *DatabaseStore) SetBoundValues(ctx context.Context, projectID, name string, bound []BoundValue, expectedRevision, actor string) (Metadata, error) {
	if !s.Writable() {
		return Metadata{}, ErrReadOnly
	}
	updater, ok := s.Records.(storage.ProjectSecretCipherBoundValuesStore)
	if !ok {
		return Metadata{}, ErrBoundValuesUnsupported
	}
	projectID, name, err := validateIdentity(projectID, name)
	if err != nil {
		return Metadata{}, err
	}
	if err := ctx.Err(); err != nil {
		return Metadata{}, err
	}
	existing, err := s.Records.GetProjectSecretCipher(projectID, name)
	if err != nil {
		return Metadata{}, err
	}
	if err := checkStoredRevision(existing.BoundValuesJSON, expectedRevision); err != nil {
		return Metadata{}, err
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	encoded := EncodeBoundValues(bound)
	updated, err := updater.UpdateProjectSecretCipherBoundValues(projectID, name, encoded, existing.BoundValuesJSON, now)
	if err != nil {
		return Metadata{}, err
	}
	if !updated {
		return Metadata{}, s.missingOrConflict(projectID, name)
	}
	existing.BoundValuesJSON = encoded
	existing.UpdatedAt = now
	return metadataFromRecord(existing, true), nil
}

func (s *DatabaseStore) missingOrConflict(projectID, name string) error {
	if _, err := s.Records.GetProjectSecretCipher(projectID, name); errors.Is(err, ErrNotFound) {
		return ErrNotFound
	} else if err != nil {
		return err
	}
	return ErrBoundValuesConflict
}

// checkStoredRevision compares a caller's revision with the stored bound
// values.
func checkStoredRevision(stored, expectedRevision string) error {
	values, err := DecodeBoundValues(stored)
	if err != nil {
		return err
	}
	if strings.TrimSpace(expectedRevision) != BoundValuesRevision(values) {
		return ErrBoundValuesConflict
	}
	return nil
}

// externalBoundValues implements the capability for providers that hold the
// value remotely and the bound values on their value-free metadata row.
type externalBoundValues struct {
	provider string
	metadata storage.ProjectSecretMetadataStore
	writable bool
	discover func(context.Context, string, []string) error
	write    func(context.Context, string, string, string, string) (Metadata, error)
}

func (e externalBoundValues) supported() bool {
	if !e.writable || e.metadata == nil {
		return false
	}
	_, ok := e.metadata.(storage.ProjectSecretMetadataBoundValuesStore)
	return ok
}

func (e externalBoundValues) existing(ctx context.Context, projectID, name string) (*storage.ProjectSecretMetadata, error) {
	existing, err := e.metadata.GetProjectSecretMetadata(projectID, name)
	if errors.Is(err, ErrNotFound) {
		if discoverErr := e.discover(ctx, projectID, []string{name}); discoverErr != nil {
			return nil, discoverErr
		}
		existing, err = e.metadata.GetProjectSecretMetadata(projectID, name)
	}
	if err != nil {
		return nil, err
	}
	if existing.Provider != e.provider {
		return nil, ErrReadOnly
	}
	return existing, nil
}

func (e externalBoundValues) set(ctx context.Context, projectID, name string, bound []BoundValue, expectedRevision, actor string) (Metadata, error) {
	if !e.writable {
		return Metadata{}, ErrReadOnly
	}
	updater, ok := e.metadata.(storage.ProjectSecretMetadataBoundValuesStore)
	if !ok {
		return Metadata{}, ErrBoundValuesUnsupported
	}
	projectID, name, err := validateIdentity(projectID, name)
	if err != nil {
		return Metadata{}, err
	}
	existing, err := e.existing(ctx, projectID, name)
	if err != nil {
		return Metadata{}, err
	}
	if err := checkStoredRevision(existing.BoundValuesJSON, expectedRevision); err != nil {
		return Metadata{}, err
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	encoded := EncodeBoundValues(bound)
	updated, err := updater.UpdateProjectSecretMetadataBoundValues(projectID, name, encoded, existing.BoundValuesJSON, now)
	if err != nil {
		return Metadata{}, err
	}
	if !updated {
		if _, err := e.metadata.GetProjectSecretMetadata(projectID, name); errors.Is(err, ErrNotFound) {
			return Metadata{}, ErrNotFound
		}
		return Metadata{}, ErrBoundValuesConflict
	}
	metadata := Metadata{
		ProjectID: projectID,
		Name:      name,
		Provider:  e.provider,
		Writable:  true,
		CreatedAt: existing.CreatedAt,
		UpdatedAt: now,
		CreatedBy: existing.CreatedBy,
	}
	metadata.BoundValues = bound
	metadata.BoundValuesRevision = BoundValuesRevision(bound)
	return metadata, nil
}

func (e externalBoundValues) replace(ctx context.Context, projectID, name, value string, bound []BoundValue, expectedRevision, actor string) (Metadata, error) {
	if !e.writable {
		return Metadata{}, ErrReadOnly
	}
	projectID, name, err := validateIdentity(projectID, name)
	if err != nil {
		return Metadata{}, err
	}
	existing, err := e.existing(ctx, projectID, name)
	if err != nil {
		return Metadata{}, err
	}
	if err := checkStoredRevision(existing.BoundValuesJSON, expectedRevision); err != nil {
		return Metadata{}, err
	}
	metadata, err := e.write(ctx, projectID, name, value, actor)
	if err != nil {
		return Metadata{}, err
	}
	encoded := EncodeBoundValues(bound)
	claim := &storage.ProjectSecretMetadata{
		ProjectID:               projectID,
		SecretName:              name,
		Provider:                e.provider,
		CreatedAt:               existing.CreatedAt,
		UpdatedAt:               metadata.UpdatedAt,
		CreatedBy:               strings.TrimSpace(actor),
		ReplaceBoundValues:      true,
		BoundValuesJSON:         encoded,
		ExpectedBoundValuesJSON: existing.BoundValuesJSON,
	}
	replaced, err := e.metadata.ReplaceProjectSecretMetadata(claim)
	if err != nil {
		// The remote write already succeeded; see Replace.
		return Metadata{}, fmt.Errorf("%w: %v", ErrMetadataCommit, err)
	}
	if !replaced {
		// The remote value is already rotated. A row whose bound values
		// changed after the revision check is a conflict the caller can fix
		// by saving the bound values again, not an ambiguous commit.
		if current, readErr := e.metadata.GetProjectSecretMetadata(projectID, name); readErr == nil &&
			current.BoundValuesJSON != existing.BoundValuesJSON {
			// Still record the rotation itself (updated_at, created_by), so
			// the metadata attests to the value now in the provider; only the
			// requested bound values are not saved.
			claim.ReplaceBoundValues = false
			if recorded, recordErr := e.metadata.ReplaceProjectSecretMetadata(claim); recordErr != nil || !recorded {
				return Metadata{}, ErrMetadataCommit
			}
			return Metadata{}, ErrBoundValuesConflictAfterRotation
		}
		return Metadata{}, ErrMetadataCommit
	}
	metadata.CreatedAt = existing.CreatedAt
	metadata.BoundValues = bound
	metadata.BoundValuesRevision = BoundValuesRevision(bound)
	return metadata, nil
}

func (s *AzureKeyVaultStore) boundValues() externalBoundValues {
	return externalBoundValues{provider: keyVaultProvider, metadata: s.Metadata, writable: s.Writable(), discover: s.DiscoverManagedMetadata, write: s.write}
}

// BoundValuesSupported reports whether Key Vault secrets can carry bound
// values; they live on the value-free metadata row.
func (s *AzureKeyVaultStore) BoundValuesSupported() bool { return s.boundValues().supported() }

// CreateWithBoundValues is unsupported: Key Vault cannot create (see Create).
func (s *AzureKeyVaultStore) CreateWithBoundValues(ctx context.Context, projectID, name, value string, _ []BoundValue, actor string) (Metadata, error) {
	return s.Create(ctx, projectID, name, value, actor)
}

func (s *AzureKeyVaultStore) ReplaceWithBoundValues(ctx context.Context, projectID, name, value string, bound []BoundValue, expectedRevision, actor string) (Metadata, error) {
	return s.boundValues().replace(ctx, projectID, name, value, bound, expectedRevision, actor)
}

func (s *AzureKeyVaultStore) SetBoundValues(ctx context.Context, projectID, name string, bound []BoundValue, expectedRevision, actor string) (Metadata, error) {
	return s.boundValues().set(ctx, projectID, name, bound, expectedRevision, actor)
}

func (s *AwsSecretsManagerStore) boundValues() externalBoundValues {
	return externalBoundValues{provider: secretsManagerProvider, metadata: s.Metadata, writable: s.Writable(), discover: s.DiscoverManagedMetadata, write: s.write}
}

// BoundValuesSupported reports whether Secrets Manager secrets can carry
// bound values; they live on the value-free metadata row.
func (s *AwsSecretsManagerStore) BoundValuesSupported() bool { return s.boundValues().supported() }

// CreateWithBoundValues is unsupported: see CreateSupported.
func (s *AwsSecretsManagerStore) CreateWithBoundValues(ctx context.Context, projectID, name, value string, _ []BoundValue, actor string) (Metadata, error) {
	return s.Create(ctx, projectID, name, value, actor)
}

func (s *AwsSecretsManagerStore) ReplaceWithBoundValues(ctx context.Context, projectID, name, value string, bound []BoundValue, expectedRevision, actor string) (Metadata, error) {
	return s.boundValues().replace(ctx, projectID, name, value, bound, expectedRevision, actor)
}

func (s *AwsSecretsManagerStore) SetBoundValues(ctx context.Context, projectID, name string, bound []BoundValue, expectedRevision, actor string) (Metadata, error) {
	return s.boundValues().set(ctx, projectID, name, bound, expectedRevision, actor)
}

var (
	_ BoundValuesStore = Chain{}
	_ BoundValuesStore = (*DatabaseStore)(nil)
	_ BoundValuesStore = (*AzureKeyVaultStore)(nil)
	_ BoundValuesStore = (*AwsSecretsManagerStore)(nil)
)
