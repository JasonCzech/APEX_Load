package credential

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode"
)

// Bound values are named, non-secret values stored with a project or
// application secret, such as the user name that belongs to a password. A
// script reads one as {{secret.NAME:field}}. The ":" separator is outside the
// logical-name grammar, so a bound reference can never collide with an
// existing secret name (a dot cannot be used: {{secret.A.username}} already
// names the secret A_USERNAME).
const (
	// BoundValueSeparator separates the secret name from the bound value name
	// inside a {{secret.NAME:field}} reference.
	BoundValueSeparator = ":"
	// MaxBoundValueNameBytes bounds a bound value name.
	MaxBoundValueNameBytes = 32
	// BoundValueNameInputPattern is the bound value name grammar. Names are
	// case-insensitive and stored lower-case.
	BoundValueNameInputPattern = `[A-Za-z][A-Za-z0-9_]{0,31}`
)

var boundValueNamePattern = regexp.MustCompile(`^` + BoundValueNameInputPattern + `$`)

// reservedBoundValueNames would read as the secret itself.
var reservedBoundValueNames = map[string]struct{}{
	"value":  {},
	"secret": {},
	"name":   {},
}

// ErrBoundValueNameGrammar is returned for a bound value name outside
// BoundValueNameInputPattern.
var ErrBoundValueNameGrammar = errors.New("bound value name must start with a letter and contain 1-32 letters, digits, or underscores")

// NormalizeBoundValueName validates the grammar of a bound value name and
// returns its canonical lower-case form. It does not apply the reserved or
// credential-name policy; CheckBoundValueName does.
func NormalizeBoundValueName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if !boundValueNamePattern.MatchString(name) {
		return "", ErrBoundValueNameGrammar
	}
	return strings.ToLower(name), nil
}

// CheckBoundValueName applies the full storage policy to a bound value name:
// the grammar, the reserved names, and the refusal of credential-looking names
// (bound values are shown in clear, so a password, token or key must be its
// own secret).
func CheckBoundValueName(raw string) (string, error) {
	name, err := NormalizeBoundValueName(raw)
	if err != nil {
		return "", err
	}
	if _, reserved := reservedBoundValueNames[name]; reserved {
		return "", fmt.Errorf("bound value name %q is reserved; choose another name", name)
	}
	if credentialLikeBoundValueName(strings.TrimSpace(raw)) && !NonCredentialName(name) {
		return "", fmt.Errorf("bound value %q looks like a credential; bound values are shown in clear, so store it as its own secret", name)
	}
	return name, nil
}

// boundValueCredentialWords are credential words refused anywhere in a bound
// value name, run together or not (dbPassword, adminpwd, accesstoken).
var boundValueCredentialWords = []string{
	"accesskey", "apikey", "bearer", "cookie", "credential", "jwt", "passcode", "passphrase",
	"passwd", "password", "privatekey", "privkey", "saskey", "secret", "signature", "token",
}

// credentialLikeBoundValueName applies the credential vocabulary to a bound
// value name as typed. camelCase word breaks are kept (dbPassword is checked
// as db_password), and run-together credential words are refused too, since
// a bound value is stored and shown in clear.
func credentialLikeBoundValueName(raw string) bool {
	var words strings.Builder
	runes := []rune(raw)
	for index, r := range runes {
		if index > 0 && unicode.IsUpper(r) && (unicode.IsLower(runes[index-1]) || unicode.IsDigit(runes[index-1])) {
			words.WriteByte('_')
		}
		words.WriteRune(r)
	}
	if SensitiveName(words.String()) || PasswordLikeName(raw) {
		return true
	}
	normalized := NormalizeName(raw)
	for _, word := range boundValueCredentialWords {
		if strings.Contains(normalized, word) {
			return true
		}
	}
	return false
}

// BoundValueKey returns the resolution key for one bound value of a secret.
func BoundValueKey(secretName, field string) string {
	return secretName + BoundValueSeparator + field
}

// ParseSecretReferenceTarget splits the text after "secret." in a template
// reference. A plain target returns the canonical secret name and an empty
// field. A bound target (NAME:field) returns the canonical secret name and the
// lower-case field. Whitespace around the separator, a second separator, an
// empty half, or a target longer than MaxLogicalNameBytes is an error.
func ParseSecretReferenceTarget(raw string) (name, field string, err error) {
	target := strings.TrimSpace(raw)
	rawName, rawField, bound := strings.Cut(target, BoundValueSeparator)
	if !bound {
		name, err = NormalizeLogicalName(target)
		return name, "", err
	}
	if strings.Contains(rawField, BoundValueSeparator) {
		return "", "", errors.New("secret reference contains more than one bound value separator")
	}
	if rawName != strings.TrimSpace(rawName) || rawField != strings.TrimSpace(rawField) {
		return "", "", errors.New("secret reference cannot contain whitespace around the bound value separator")
	}
	if len(target) > MaxLogicalNameBytes {
		return "", "", fmt.Errorf("secret name and bound value name together exceed %d characters", MaxLogicalNameBytes)
	}
	name, err = NormalizeLogicalName(rawName)
	if err != nil {
		return "", "", err
	}
	field, err = NormalizeBoundValueName(rawField)
	if err != nil {
		return "", "", err
	}
	return name, field, nil
}
