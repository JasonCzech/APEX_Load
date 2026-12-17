package storage

import (
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"net"
	"net/netip"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strconv"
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

var (
	confluenceGlobalSpaceKeyPattern   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,254}$`)
	confluencePersonalSpaceKeyPattern = regexp.MustCompile(`^~[A-Za-z0-9][A-Za-z0-9._@-]{0,254}$`)

	confluenceApprovedPrivateSupernets = []netip.Prefix{
		netip.MustParsePrefix("10.0.0.0/8"),
		netip.MustParsePrefix("172.16.0.0/12"),
		netip.MustParsePrefix("192.168.0.0/16"),
		netip.MustParsePrefix("100.64.0.0/10"),
		netip.MustParsePrefix("fc00::/7"),
	}
	confluenceAzureWireserverIP = netip.MustParseAddr("168.63.129.16")
	confluenceAWSIPv6IMDSIP     = netip.MustParseAddr("fd00:ec2::254")
)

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

func isValidConfluenceSpaceKey(key string) bool {
	if strings.HasPrefix(key, "~") {
		return !strings.Contains(key, "..") && confluencePersonalSpaceKeyPattern.MatchString(key)
	}
	return confluenceGlobalSpaceKeyPattern.MatchString(key)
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

// NormalizeConfluencePrivatePrefix validates that a CIDR prefix belongs solely
// to RFC 1918, RFC 6598 (CGNAT, used by Azure AKS/VNet peering), or RFC 4193
// private space while blocking loopback, link-local (IMDS), multicast,
// unspecified, Azure wireserver, and AWS IPv6 IMDS addresses. IPv4-mapped IPv6
// prefixes are unmapped to canonical IPv4 prefixes.
func NormalizeConfluencePrivatePrefix(prefix netip.Prefix) (netip.Prefix, bool) {
	if !prefix.IsValid() {
		return netip.Prefix{}, false
	}
	if prefix.Addr().Is4In6() {
		if prefix.Bits() < 96 {
			return netip.Prefix{}, false
		}
		prefix = netip.PrefixFrom(prefix.Addr().Unmap(), prefix.Bits()-96)
	}
	prefix = prefix.Masked()
	addr := prefix.Addr()
	if prefix.Bits() == 0 || addr.IsLoopback() || addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() || addr.IsMulticast() || addr.IsUnspecified() {
		return netip.Prefix{}, false
	}
	if prefix.Contains(confluenceAzureWireserverIP) || prefix.Contains(confluenceAWSIPv6IMDSIP) {
		return netip.Prefix{}, false
	}
	for _, supernet := range confluenceApprovedPrivateSupernets {
		if supernet.Addr().Is4() == addr.Is4() && supernet.Contains(addr) && prefix.Bits() >= supernet.Bits() {
			return prefix, true
		}
	}
	return netip.Prefix{}, false
}

// CanonicalConfluenceSiteURL validates and normalizes a Confluence site/base
// URL into canonical form (lowercase host, default :443 stripped, Cloud /wiki
// suffix trimmed, DC context path path-cleaned and trailing-slash stripped).
func CanonicalConfluenceSiteURL(deploymentType, rawURL string) (string, error) {
	trimmed := strings.TrimRight(strings.TrimSpace(rawURL), "/")
	if trimmed == "" {
		return "", nil
	}
	if strings.ContainsAny(trimmed, "\x00\r\n\\") {
		return "", errors.New("Confluence site URL contains invalid control characters")
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return "", errors.New("Confluence site URL must be an https URL without credentials, query or fragment")
	}
	if port := u.Port(); port != "" {
		parsedPort, perr := strconv.ParseUint(port, 10, 16)
		if perr != nil || parsedPort == 0 || strings.HasPrefix(port, "0") {
			return "", errors.New("Confluence site URL contains an invalid port")
		}
	}
	lowerHost := strings.ToLower(strings.TrimSpace(u.Hostname()))
	if port := u.Port(); port != "" && port != "443" {
		u.Host = net.JoinHostPort(lowerHost, port)
	} else if strings.Contains(lowerHost, ":") {
		u.Host = "[" + lowerHost + "]"
	} else {
		u.Host = lowerHost
	}
	deployment := strings.ToLower(strings.TrimSpace(deploymentType))
	if deployment == "" {
		deployment = ConfluenceDeploymentCloud
	}
	if deployment == ConfluenceDeploymentCloud {
		if u.Path != "" && u.Path != "/" && u.Path != "/wiki" {
			return "", errors.New("Confluence site URL must be an https Cloud site URL without credentials, query or fragment")
		}
		u.Path = ""
		u.RawPath = ""
		return strings.TrimRight(u.String(), "/"), nil
	}
	if len(u.Path) > confluenceMaxContextBytes {
		return "", errors.New("Confluence Data Center context path is too long")
	}
	escapedLower := strings.ToLower(u.EscapedPath())
	if strings.ContainsAny(u.Path, ";\\") || strings.Contains(escapedLower, "%2e") || strings.Contains(escapedLower, "%2f") || strings.Contains(escapedLower, "%5c") {
		return "", errors.New("Confluence Data Center site URL path contains invalid traversal or path-parameter sequences")
	}
	for _, seg := range strings.Split(u.Path, "/") {
		if seg == ".." || seg == "." {
			return "", errors.New("Confluence Data Center site URL path cannot contain '..' or '.'")
		}
	}
	cleanPath := ""
	if strings.TrimSpace(u.Path) != "" && u.Path != "/" {
		cleanPath = strings.TrimRight(path.Clean(u.Path), "/")
	}
	u.Path = cleanPath
	u.RawPath = ""
	return strings.TrimRight(u.String(), "/"), nil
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
		norm, ok := NormalizeConfluencePrivatePrefix(prefix)
		if !ok {
			return nil, errors.New("Confluence approved_cidrs must be within RFC 1918, RFC 6598, or RFC 4193 private ranges and cannot include loopback, link-local, multicast, or cloud metadata addresses")
		}
		canonical := norm.String()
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
// CanonicalConfluenceSpaceKey normalizes global Confluence Data Center space
// keys to uppercase while preserving exact username casing on personal spaces
// (which start with "~").
func CanonicalConfluenceSpaceKey(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed != "" && !strings.HasPrefix(trimmed, "~") {
		return strings.ToUpper(trimmed)
	}
	return trimmed
}

func (c *ConfluenceConnection) ComputeTargetFingerprint() string {
	if c == nil || c.SiteURL == "" || c.ParentPageID == "" {
		return ""
	}
	deployment := c.DeploymentType
	if deployment == "" {
		deployment = ConfluenceDeploymentCloud
	}
	site := strings.ToLower(strings.TrimRight(c.SiteURL, "/"))
	if canon, err := CanonicalConfluenceSiteURL(deployment, c.SiteURL); err == nil && canon != "" {
		site = canon
	}
	var spaceCoord string
	if deployment == ConfluenceDeploymentCloud {
		if c.SpaceID == "" {
			return ""
		}
		spaceCoord = c.SpaceID
	} else {
		if c.SpaceKey == "" {
			return ""
		}
		spaceCoord = CanonicalConfluenceSpaceKey(c.SpaceKey)
	}
	raw := strings.Join([]string{
		deployment,
		site,
		spaceCoord,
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
		c.SpaceKey = ""
		c.Username = ""
		c.CAPEM = ""
		c.ApprovedCIDRs = nil
	case ConfluenceDeploymentDataCenter:
		if c.AuthMode != ConfluenceAuthBearerPAT && c.AuthMode != ConfluenceAuthBasic {
			return errors.New("Confluence Data Center auth_mode must be bearer_pat or basic")
		}
		c.SpaceID = ""
		c.Email = ""
		c.SpaceKey = CanonicalConfluenceSpaceKey(c.SpaceKey)
		if c.AuthMode == ConfluenceAuthBearerPAT {
			c.Username = ""
		}
	default:
		return errors.New("Confluence deployment_type must be cloud or data_center")
	}

	if c.SiteURL != "" {
		canonicalURL, err := CanonicalConfluenceSiteURL(c.DeploymentType, c.SiteURL)
		if err != nil {
			return err
		}
		c.SiteURL = canonicalURL
	}

	if c.ParentPageID != "" && !confluenceDigitsOnly(c.ParentPageID) {
		return errors.New("Confluence parent page ID must be numeric")
	}
	if c.SpaceID != "" && !confluenceDigitsOnly(c.SpaceID) {
		return errors.New("Confluence space ID must be numeric")
	}
	if c.SpaceKey != "" && !isValidConfluenceSpaceKey(c.SpaceKey) {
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
