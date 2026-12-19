package listener

import (
	"os"
	"strings"

	"github.com/google/uuid"
	"gopkg.in/yaml.v3"
)

// Profile defines a malleable communication profile.
type Profile struct {
	Name          string            `yaml:"name"`
	RegisterURI   string            `yaml:"register_uri"`
	CheckInURI    string            `yaml:"checkin_uri"`
	RegisterURIs  []string          `yaml:"register_uris"`
	CheckInURIs   []string          `yaml:"checkin_uris"`
	DecoyURIs     []string          `yaml:"decoy_uris"`
	UserAgent     string            `yaml:"user_agent"`
	Headers       map[string]string `yaml:"headers"`
	ContentType   string            `yaml:"content_type"`
	DecoyResponse string            `yaml:"decoy_response"`
	FrontDomain   string            `yaml:"front_domain"`   // CDN domain for SNI-based domain fronting
	HostHeader    string            `yaml:"host_header"`    // Actual C2 Host header override for domain fronting
	AllowedHosts  []string          `yaml:"allowed_hosts"`  // Whitelist of Host headers; empty = allow all
	Client        ProfileClient     `yaml:"client"`         // Nested client block (redirector-style profiles)
	Server        ProfileServer     `yaml:"server"`         // Nested server block (response shaping)
	Decoy         DecoyConfig       `yaml:"decoy"`          // Nested decoy block (status/body/redirect)
}

// ProfileClient is the nested "client:" section used by malleable profiles.
type ProfileClient struct {
	UserAgent     string            `yaml:"user_agent"`
	Headers       map[string]string `yaml:"headers"`
	RegisterURI   string            `yaml:"register_uri"`
	CheckInURI    string            `yaml:"checkin_uri"`
	RegisterURIs  []string          `yaml:"register_uris"`
	CheckInURIs   []string          `yaml:"checkin_uris"`
	Method        string            `yaml:"method"`
	DataTransform string            `yaml:"data_transform"`
	ParamName     string            `yaml:"param_name"`
}

// ProfileServer is the nested "server:" section used by malleable profiles.
type ProfileServer struct {
	Headers       map[string]string `yaml:"headers"`
	ContentType   string            `yaml:"content_type"`
	StatusCode    int               `yaml:"status_code"`
	DataTransform string            `yaml:"data_transform"`
	Prepend       string            `yaml:"prepend"`
	Append        string            `yaml:"append"`
}

// Normalize merges nested client/server blocks into the flat fields and
// collapses singular/plural URI fields into consistent lists.
func (p *Profile) Normalize() {
	if p.RegisterURI == "" {
		p.RegisterURI = p.Client.RegisterURI
	}
	if p.RegisterURI == "" && len(p.Client.RegisterURIs) > 0 {
		p.RegisterURI = p.Client.RegisterURIs[0]
	}
	if p.RegisterURI == "" && len(p.RegisterURIs) > 0 {
		p.RegisterURI = p.RegisterURIs[0]
	}
	if p.CheckInURI == "" {
		p.CheckInURI = p.Client.CheckInURI
	}
	if p.CheckInURI == "" && len(p.Client.CheckInURIs) > 0 {
		p.CheckInURI = p.Client.CheckInURIs[0]
	}
	if p.CheckInURI == "" && len(p.CheckInURIs) > 0 {
		p.CheckInURI = p.CheckInURIs[0]
	}

	p.RegisterURIs = mergeURIs(p.RegisterURI, p.RegisterURIs, p.Client.RegisterURIs)
	p.CheckInURIs = mergeURIs(p.CheckInURI, p.CheckInURIs, p.Client.CheckInURIs)

	if p.UserAgent == "" {
		p.UserAgent = p.Client.UserAgent
	}
	if len(p.Headers) == 0 && len(p.Server.Headers) > 0 {
		p.Headers = p.Server.Headers
	}
	if p.ContentType == "" {
		p.ContentType = p.Server.ContentType
	}
	if p.DecoyResponse == "" && p.Decoy.Body != "" {
		p.DecoyResponse = p.Decoy.Body
	}
	if p.Client.Method == "" {
		p.Client.Method = "POST"
	}
	if p.Client.DataTransform == "" {
		p.Client.DataTransform = "body"
	}
}

// mergeURIs builds a de-duplicated URI list starting with the primary URI.
func mergeURIs(primary string, lists ...[]string) []string {
	seen := map[string]bool{}
	var out []string
	add := func(u string) {
		if u != "" && !seen[u] {
			seen[u] = true
			out = append(out, u)
		}
	}
	add(primary)
	for _, l := range lists {
		for _, u := range l {
			add(u)
		}
	}
	return out
}

// BeaconURIs returns every register/checkin URI for this profile (deduplicated).
func (p *Profile) BeaconURIs() []string {
	return mergeURIs("", p.RegisterURIs, p.CheckInURIs, []string{p.RegisterURI, p.CheckInURI})
}

// IsAllowedHost returns true if the given host is whitelisted (or no whitelist is set).
func (p *Profile) IsAllowedHost(host string) bool {
	if len(p.AllowedHosts) == 0 {
		return true
	}
	// Strip port
	if idx := strings.LastIndex(host, ":"); idx != -1 {
		host = host[:idx]
	}
	for _, allowed := range p.AllowedHosts {
		if strings.EqualFold(host, allowed) {
			return true
		}
		// Wildcard: *.example.com
		if strings.HasPrefix(allowed, "*.") {
			suffix := allowed[1:] // .example.com
			if strings.HasSuffix(strings.ToLower(host), strings.ToLower(suffix)) {
				return true
			}
		}
	}
	return false
}

// ProfileFile wraps the YAML structure.
type ProfileFile struct {
	Profile Profile `yaml:"profile"`
}

// LoadProfile reads a profile from a YAML file.
func LoadProfile(path string) (*Profile, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}

	var pf ProfileFile
	if err := yaml.Unmarshal(data, &pf); err != nil {
		return nil, err
	}

	// Merge nested client/server blocks before applying defaults
	pf.Profile.Normalize()

	// Set defaults
	if pf.Profile.ContentType == "" {
		pf.Profile.ContentType = "application/json"
	}
	if pf.Profile.RegisterURI == "" {
		pf.Profile.RegisterURI = "/api/v1/auth"
	}
	if pf.Profile.CheckInURI == "" {
		pf.Profile.CheckInURI = "/api/v1/status"
	}
	pf.Profile.Normalize()

	return &pf.Profile, nil
}

// DefaultProfile returns a basic default profile.
func DefaultProfile() *Profile {
	return &Profile{
		Name:        "default",
		RegisterURI: "/api/v1/auth",
		CheckInURI:  "/api/v1/status",
		DecoyURIs:   []string{"/api/v1/health"},
		UserAgent:   "",
		Headers: map[string]string{
			"Server":       "nginx/1.24.0",
			"Cache-Control": "no-cache, no-store",
		},
		ContentType:   "application/json",
		DecoyResponse: `{"status":"ok","version":"2.1.0"}`,
	}
}

// ResolveHeaders processes header templates (e.g., {{uuid}}).
func (p *Profile) ResolveHeaders() map[string]string {
	resolved := make(map[string]string, len(p.Headers))
	for k, v := range p.Headers {
		if strings.Contains(v, "{{uuid}}") {
			v = strings.ReplaceAll(v, "{{uuid}}", uuid.New().String())
		}
		resolved[k] = v
	}
	return resolved
}

// IsC2URI checks if a URI path matches a C2 communication endpoint.
func (p *Profile) IsC2URI(path string) bool {
	if path == p.RegisterURI || path == p.CheckInURI {
		return true
	}
	for _, u := range p.RegisterURIs {
		if path == u {
			return true
		}
	}
	for _, u := range p.CheckInURIs {
		if path == u {
			return true
		}
	}
	return false
}

// IsDecoyURI checks if a URI path matches a decoy endpoint.
func (p *Profile) IsDecoyURI(path string) bool {
	for _, uri := range p.DecoyURIs {
		if path == uri {
			return true
		}
	}
	return false
}
