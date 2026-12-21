package config

import (
	"regexp"
	"strings"
	"time"
)

// File is the on-disk provider catalog format.
type File struct {
	Schema    int                   `json:"schema,omitempty"`
	Providers []Provider            `json:"providers,omitempty"`
	Secrets   map[string]SecretSpec `json:"secrets,omitempty"`
}

// Provider describes an agent CLI or an API endpoint.
type Provider struct {
	ID             string            `json:"id"`
	Kind           string            `json:"kind,omitempty"`
	Description    string            `json:"description,omitempty"`
	Capabilities   []string          `json:"capabilities,omitempty"`
	Strength       int               `json:"strength,omitempty"`
	Order          int               `json:"order,omitempty"`
	Cost           string            `json:"cost,omitempty"`
	Tier           string            `json:"tier,omitempty"`
	DataPolicy     string            `json:"data_policy,omitempty"`
	Requires       []string          `json:"requires,omitempty"`
	Command        []string          `json:"command,omitempty"`
	Stdin          string            `json:"stdin,omitempty"`
	Model          string            `json:"model,omitempty"`
	VersionCommand []string          `json:"version_command,omitempty"`
	Env            map[string]string `json:"env,omitempty"`
	Timeout        string            `json:"timeout,omitempty"`
	MaxPromptBytes int               `json:"max_prompt_bytes,omitempty"`
	LimitPatterns  []string          `json:"limit_patterns,omitempty"`
	LoginPatterns  []string          `json:"login_patterns,omitempty"`
	API            *APISpec          `json:"api,omitempty"`
	Remove         bool              `json:"remove,omitempty"`
}

// APISpec describes an OpenAI-compatible API provider.
type APISpec struct {
	BaseURL         string   `json:"base_url,omitempty"`
	Model           string   `json:"model,omitempty"`
	Secret          string   `json:"secret,omitempty"`
	KeysURL         string   `json:"keys_url,omitempty"`
	MaxOutputTokens int      `json:"max_output_tokens,omitempty"`
	Temperature     *float64 `json:"temperature,omitempty"`
	System          string   `json:"system,omitempty"`
}

// AutoModel as APISpec.Model means: pick a chat model from the provider's /models list at run time.
const AutoModel = "auto"

// SecretSpec describes where to find a named secret.
type SecretSpec struct {
	KeychainService string `json:"keychain_service,omitempty"`
	Service         string `json:"service,omitempty"`
	Target          string `json:"target,omitempty"`
	Env             string `json:"env,omitempty"`
}

// Catalog is the merged provider catalog.
type Catalog struct {
	Providers []Provider
	Secrets   map[string]SecretSpec
}

// Problem reports a validation or load issue.
type Problem struct {
	Severity string `json:"severity"`
	Path     string `json:"path,omitempty"`
	Message  string `json:"message"`
}

var idRE = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

var knownKinds = map[string]bool{"agent": true, "api": true}
var knownCosts = map[string]bool{"free": true, "paid": true}
var knownDataPolicies = map[string]bool{"no-training": true, "may-log": true, "trains": true, "unknown": true}

// TimeoutDuration returns the configured timeout duration, applying defaults
// based on the provider kind when the timeout field is empty.
func (p Provider) TimeoutDuration() time.Duration {
	if strings.TrimSpace(p.Timeout) != "" {
		d, err := time.ParseDuration(p.Timeout)
		if err == nil {
			return d
		}
		// Invalid durations are caught by validation; fall back to default.
	}
	if p.Kind == "api" {
		return 15 * time.Minute
	}
	return 45 * time.Minute
}

// Get returns the provider with the given id.
func (c Catalog) Get(id string) (Provider, bool) {
	for _, p := range c.Providers {
		if p.ID == id {
			return p, true
		}
	}
	return Provider{}, false
}
