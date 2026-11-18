package storage

import (
	"errors"
	"time"
)

var ErrProtectedSourceSecretSessionCapacity = errors.New("protected source secret session capacity reached")

// ProjectSecretCipher is encrypted provider material. Plaintext secret values
// never cross the storage package boundary.
type ProjectSecretCipher struct {
	ProjectID      string
	SecretName     string
	Provider       string
	Ciphertext     string
	WrappedKeyJSON string
	CreatedAt      time.Time
	UpdatedAt      time.Time
	CreatedBy      string
	// BoundValuesJSON is the canonical JSON array of the secret's plain bound
	// values (see secretstore.BoundValue); empty means none. It is not secret
	// material and is not part of the ciphertext's authenticated data.
	BoundValuesJSON string
	// ReplaceBoundValues makes ReplaceProjectSecretCipher also set
	// BoundValuesJSON, and only when the stored bound values still equal
	// ExpectedBoundValuesJSON. Without it a replace keeps the stored bound
	// values.
	ReplaceBoundValues      bool
	ExpectedBoundValuesJSON string
}

type ProjectSecretMetadata struct {
	ProjectID  string    `json:"project_id"`
	SecretName string    `json:"secret_name"`
	Provider   string    `json:"provider"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
	CreatedBy  string    `json:"created_by,omitempty"`
	// BoundValuesJSON, ReplaceBoundValues and ExpectedBoundValuesJSON mirror
	// ProjectSecretCipher. They are kept out of JSON: this struct is
	// serialized for cleanup previews.
	BoundValuesJSON         string `json:"-"`
	ReplaceBoundValues      bool   `json:"-"`
	ExpectedBoundValuesJSON string `json:"-"`
}

// ProjectSecretCipherStore is optional so existing Store test doubles do not
// gain plaintext-secret responsibilities. SQLiteStore and PostgresStore
// implement it.
type ProjectSecretCipherStore interface {
	CreateProjectSecretCipher(*ProjectSecretCipher) (bool, error)
	ReplaceProjectSecretCipher(*ProjectSecretCipher) (bool, error)
	// DeleteProjectSecretCipherIfCreatedBy is the compensation boundary for a
	// failed multi-step create. It must compare and delete atomically so a retry,
	// preexisting value, or administrator rotation can never be removed.
	DeleteProjectSecretCipherIfCreatedBy(projectID, secretName, createdBy string) (bool, error)
	GetProjectSecretCipher(projectID, secretName string) (*ProjectSecretCipher, error)
	ListProjectSecretMetadata(projectID string) ([]ProjectSecretMetadata, error)
}

// ProjectSecretCipherBoundValuesStore updates only the plain bound values of
// an encrypted secret row. The update is a compare-and-set: it changes the row
// only while its stored bound values equal expectedBoundValuesJSON, and then
// also records updatedAt. It never changes created_by, the row's owner for
// create rollback and runtime-credential retirement. It returns false,
// changing nothing, when the row is missing or the comparison fails.
type ProjectSecretCipherBoundValuesStore interface {
	UpdateProjectSecretCipherBoundValues(projectID, secretName, boundValuesJSON, expectedBoundValuesJSON string, updatedAt time.Time) (bool, error)
}

// ProjectSecretMetadataBoundValuesStore is the same compare-and-set for the
// value-free metadata row of an external-provider secret.
type ProjectSecretMetadataBoundValuesStore interface {
	UpdateProjectSecretMetadataBoundValues(projectID, secretName, boundValuesJSON, expectedBoundValuesJSON string, updatedAt time.Time) (bool, error)
}

// ProjectSecretMetadataStore is the durable, value-free index for managed
// external providers such as Azure Key Vault. Its atomic create claim prevents
// Set Secret from silently versioning an existing logical name.
type ProjectSecretMetadataStore interface {
	CreateProjectSecretMetadata(*ProjectSecretMetadata) (bool, error)
	ReplaceProjectSecretMetadata(*ProjectSecretMetadata) (bool, error)
	GetProjectSecretMetadata(projectID, secretName string) (*ProjectSecretMetadata, error)
	ListExternalProjectSecretMetadata(projectID string) ([]ProjectSecretMetadata, error)
	DeleteProjectSecretMetadata(projectID, secretName string) error
}

// ProtectedSourceSecretSessionCipher is the encrypted, short-lived handoff
// used between import inspection and source-secret migration. The actor,
// project, and expiry are value-free scope metadata; Values never cross the
// storage boundary outside Ciphertext.
type ProtectedSourceSecretSessionCipher struct {
	ID             string
	ProjectID      string
	Actor          string
	Ciphertext     string
	WrappedKeyJSON string
	ExpiresAt      time.Time
	CreatedAt      time.Time
}

// ProtectedSourceSecretSessionStore provides a shared, atomic single-use
// boundary for controller HA. A consumer first acquires a bounded claim, then
// either finalizes deletion after successful decryption or releases the claim
// after a transient failure. Implementations must compare claim tokens on every
// terminal operation so a stale controller cannot delete a re-claimed session.
type ProtectedSourceSecretSessionStore interface {
	CreateProtectedSourceSecretSession(*ProtectedSourceSecretSessionCipher) (bool, error)
	ClaimProtectedSourceSecretSession(id, projectID, actor, claimToken string, now, claimExpiresAt time.Time) (*ProtectedSourceSecretSessionCipher, error)
	FinalizeProtectedSourceSecretSession(id, projectID, actor, claimToken string) (bool, error)
	ReleaseProtectedSourceSecretSessionClaim(id, projectID, actor, claimToken string) (bool, error)
	DeleteExpiredProtectedSourceSecretSessions(now time.Time) (int64, error)
}
