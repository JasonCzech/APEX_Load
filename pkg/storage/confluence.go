package storage

import (
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"net/netip"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"
)

const (
	ConfluenceDeploymentCloud      = "cloud"
	ConfluenceDeploymentDataCenter = "data_center"

	ConfluenceAuthBasic     = "basic"
	ConfluenceAuthBearerPAT = "bearer_pat"

	confluenceMaxCAPEMBytes   = 64 * 1024
	confluenceMaxCIDREntries  = 32
	confluenceMaxContextBytes = 128
)

var confluenceSpaceKeyPattern = regexp.MustCompile(`^~?[A-Za-z0-9][A-Za-z0-9_-]{0,254}$`)

// ConfluenceConnection is project scoped. API token/password values live only
// in the project secret provider; TokenSecretName and CAPEM are never serialized
// to API clients.
type ConfluenceConnection struct {
	ID                string     `json:"id"`
	ProjectID         string     `json:"project_id"`
	Name              string     `json:"name"`
	Enabled           bool       `json:"enabled"`
	DeploymentType    string     `json:"deployment_type"`
	SiteURL           string     `json:"site_url"`
	AuthMode          string     `json:"auth_mode"`
	Email             string     `json:"email"`
	Username          string     `json:"username,omitempty"`
	SpaceID           string     `json:"space_id"`
	SpaceKey          string     `json:"space_key,omitempty"`
	ParentPageID      string     `json:"parent_page_id"`
	TokenSecretName   string     `json:"-"`
	CAPEM             string     `json:"-"`
	ApprovedCIDRs     []string   `json:"approved_cidrs,omitempty"`
	TargetFingerprint string     `json:"target_fingerprint,omitempty"`
	AutoPublish       bool       `json:"auto_publish"`
	LastCheckedAt     *time.Time `json:"last_checked_at,omitempty"`
	LastCheckStatus   string     `json:"last_check_status,omitempty"`
	LastCheckMessage  string     `json:"last_check_message,omitempty"`
	CreatedAt         time.Time  `json:"created_at"`
	UpdatedAt         time.Time  `json:"updated_at"`
}

func confluenceDigitsOnly(value string) bool {
	if value == "" {
		return false
	}
	for _, r := range value {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func validateConfluenceCAPEM(raw string) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	if len(trimmed) > confluenceMaxCAPEMBytes {
		return errors.New("Confluence custom CA PEM exceeds 64 KiB")
	}
	rest := []byte(trimmed)
	parsedCerts := 0
	for {
		block, next := pem.Decode(rest)
		if block == nil {
			break
		}
		if block.Type != "CERTIFICATE" {
			return errors.New("Confluence custom CA PEM must contain only CERTIFICATE blocks")
		}
		if _, err := x509.ParseCertificate(block.Bytes); err != nil {
			return errors.New("Confluence custom CA PEM contains an invalid X.509 certificate")
		}
		parsedCerts++
		rest = next
	}
	if parsedCerts == 0 || len(strings.TrimSpace(string(rest))) > 0 {
		return errors.New("Confluence custom CA PEM must be valid PEM-encoded X.509 certificate data")
	}
	return nil
}

func normalizeConfluenceApprovedCIDRs(cidrs []string) ([]string, error) {
	if len(cidrs) == 0 {
		return nil, nil
	}
	seen := make(map[string]struct{}, len(cidrs))
	out := make([]string, 0, len(cidrs))
	for _, raw := range cidrs {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		prefix, err := netip.ParsePrefix(trimmed)
		if err != nil {
			return nil, errors.New("Confluence approved_cidrs contains an invalid CIDR prefix")
		}
		prefix = prefix.Masked()
		addr := prefix.Addr().Unmap()
		if prefix.Bits() == 0 || addr.IsLoopback() || addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() || addr.IsMulticast() || addr.IsUnspecified() {
			return nil, errors.New("Confluence approved_cidrs cannot include wildcard, loopback, link-local, or multicast ranges")
		}
		canonical := prefix.String()
		if _, ok := seen[canonical]; ok {
			continue
		}
		seen[canonical] = struct{}{}
		out = append(out, canonical)
		if len(out) > confluenceMaxCIDREntries {
			return nil, errors.New("Confluence approved_cidrs cannot exceed 32 entries")
		}
	}
	slices.Sort(out)
	return out, nil
}

// ComputeTargetFingerprint hashes the immutable destination coordinates of a
// Confluence connection so in-place migration (for example Data Center -> Cloud)
// cleanly detaches from stale page IDs on republish.
func (c *ConfluenceConnection) ComputeTargetFingerprint() string {
	if c == nil || c.SiteURL == "" || c.ParentPageID == "" {
		return ""
	}
	deployment := c.DeploymentType
	if deployment == "" {
		deployment = ConfluenceDeploymentCloud
	}
	if deployment == ConfluenceDeploymentCloud && c.SpaceID == "" {
		return ""
	}
	if deployment == ConfluenceDeploymentDataCenter && c.SpaceKey == "" {
		return ""
	}
	raw := strings.Join([]string{
		deployment,
		strings.ToLower(strings.TrimRight(c.SiteURL, "/")),
		strings.ToUpper(c.SpaceKey),
		c.SpaceID,
		c.ParentPageID,
	}, "\x00")
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:16])
}

func (c *ConfluenceConnection) Validate() error {
	if c == nil {
		return errors.New("Confluence connection is required")
	}
	c.ID = strings.TrimSpace(c.ID)
	c.ProjectID = strings.TrimSpace(c.ProjectID)
	c.Name = strings.TrimSpace(c.Name)
	c.DeploymentType = strings.ToLower(strings.TrimSpace(c.DeploymentType))
	if c.DeploymentType == "" {
		c.DeploymentType = ConfluenceDeploymentCloud
	}
	c.AuthMode = strings.ToLower(strings.TrimSpace(c.AuthMode))
	if c.AuthMode == "" {
		if c.DeploymentType == ConfluenceDeploymentDataCenter {
			c.AuthMode = ConfluenceAuthBearerPAT
		} else {
			c.AuthMode = ConfluenceAuthBasic
		}
	}
	c.SiteURL = strings.TrimRight(strings.TrimSpace(c.SiteURL), "/")
	c.Email = strings.TrimSpace(c.Email)
	c.Username = strings.TrimSpace(c.Username)
	c.SpaceID = strings.TrimSpace(c.SpaceID)
	c.SpaceKey = strings.TrimSpace(c.SpaceKey)
	c.ParentPageID = strings.TrimSpace(c.ParentPageID)
	c.TokenSecretName = strings.TrimSpace(c.TokenSecretName)
	c.CAPEM = strings.TrimSpace(c.CAPEM)

	if c.ID == "" || c.ProjectID == "" || c.Name == "" {
		return errors.New("connection id, project id and name are required")
	}
	switch c.DeploymentType {
	case ConfluenceDeploymentCloud:
		if c.AuthMode != ConfluenceAuthBasic {
			return errors.New("Confluence Cloud connections require basic authentication")
		}
	case ConfluenceDeploymentDataCenter:
		if c.AuthMode != ConfluenceAuthBearerPAT && c.AuthMode != ConfluenceAuthBasic {
			return errors.New("Confluence Data Center auth_mode must be bearer_pat or basic")
		}
	default:
		return errors.New("Confluence deployment_type must be cloud or data_center")
	}

	if c.SiteURL != "" {
		if strings.ContainsAny(c.SiteURL, "\x00\r\n") {
			return errors.New("Confluence site URL contains invalid control characters")
		}
		u, err := url.Parse(c.SiteURL)
		if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			return errors.New("Confluence site URL must be an https URL without credentials, query or fragment")
		}
		if c.DeploymentType == ConfluenceDeploymentCloud {
			if u.Path != "" && u.Path != "/wiki" {
				return errors.New("Confluence site URL must be an https Cloud site URL without credentials, query or fragment")
			}
			c.SiteURL = strings.TrimSuffix(c.SiteURL, "/wiki")
		} else {
			if len(u.Path) > confluenceMaxContextBytes {
				return errors.New("Confluence Data Center context path is too long")
			}
			for _, seg := range strings.Split(u.Path, "/") {
				if seg == ".." {
					return errors.New("Confluence Data Center site URL path cannot contain '..'")
				}
			}
			cleanPath := ""
			if strings.TrimSpace(u.Path) != "" && u.Path != "/" {
				cleanPath = strings.TrimRight(path.Clean(u.Path), "/")
			}
			u.Path = cleanPath
			u.RawPath = ""
			c.SiteURL = strings.TrimRight(u.String(), "/")
		}
	}

	if c.ParentPageID != "" && !confluenceDigitsOnly(c.ParentPageID) {
		return errors.New("Confluence parent page ID must be numeric")
	}
	if c.SpaceID != "" && !confluenceDigitsOnly(c.SpaceID) {
		return errors.New("Confluence space ID must be numeric")
	}
	if c.SpaceKey != "" && !confluenceSpaceKeyPattern.MatchString(c.SpaceKey) {
		return errors.New("Confluence space key contains invalid characters")
	}
	if err := validateConfluenceCAPEM(c.CAPEM); err != nil {
		return err
	}
	approved, err := normalizeConfluenceApprovedCIDRs(c.ApprovedCIDRs)
	if err != nil {
		return err
	}
	c.ApprovedCIDRs = approved

	if c.Enabled {
		if c.SiteURL == "" || c.ParentPageID == "" || c.TokenSecretName == "" {
			return errors.New("enabled Confluence connection requires site URL, parent page ID and secret reference")
		}
		if c.DeploymentType == ConfluenceDeploymentCloud {
			if c.Email == "" || c.SpaceID == "" {
				return errors.New("enabled Confluence Cloud connection requires email and numeric space ID")
			}
		} else {
			if c.SpaceKey == "" {
				return errors.New("enabled Confluence Data Center connection requires space key")
			}
			if c.AuthMode == ConfluenceAuthBasic && c.Username == "" {
				return errors.New("enabled Confluence Data Center Basic Auth connection requires username")
			}
		}
	}
	if c.AutoPublish && !c.Enabled {
		return errors.New("automatic publishing requires an enabled connection")
	}
	c.TargetFingerprint = c.ComputeTargetFingerprint()
	return nil
}

type ConfluencePublication struct {
	TestID            string    `json:"test_id"`
	ProjectID         string    `json:"project_id"`
	ConnectionID      string    `json:"connection_id"`
	PageID            string    `json:"page_id,omitempty"`
	PageURL           string    `json:"page_url,omitempty"`
	TargetFingerprint string    `json:"target_fingerprint,omitempty"`
	Status            string    `json:"status"`
	Automatic         bool      `json:"automatic"`
	Error             string    `json:"error,omitempty"`
	Attempts          int       `json:"attempts"`
	RequestedBy       string    `json:"requested_by,omitempty"`
	CreatedAt         time.Time `json:"created_at"`
	UpdatedAt         time.Time `json:"updated_at"`
}

type ConfluenceStore interface {
	CreateConfluenceConnection(*ConfluenceConnection) error
	GetConfluenceConnection(id string) (*ConfluenceConnection, error)
	ListConfluenceConnections(projectID string) ([]*ConfluenceConnection, error)
	UpdateConfluenceConnectionIfUnchanged(*ConfluenceConnection, time.Time) (bool, error)
	UpdateConfluenceConnectionHealth(id, projectID, status, message string, checkedAt, expectedUpdatedAt time.Time) error
	DeleteConfluenceConnection(id, projectID string) (bool, error)
	GetConfluencePublication(testID, connectionID string) (*ConfluencePublication, error)
	ListConfluencePublications(testID string) ([]*ConfluencePublication, error)
	ClaimConfluencePublication(testID, projectID, connectionID, actor string, automatic bool) (*ConfluencePublication, bool, error)
	FinishConfluencePublication(testID, connectionID, status, pageID, pageURL, message string) error
	FinishConfluencePublicationWithTarget(testID, connectionID, status, pageID, pageURL, targetFingerprint, message string) error
	AbandonConfluencePublication(testID, connectionID, message string) error
	ListPendingConfluencePublications(limit int) ([]*ConfluencePublication, error)
}
