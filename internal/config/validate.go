package config

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Validate checks the catalog and returns problems. It does not modify the catalog.
func Validate(cat Catalog) []Problem {
	var problems []Problem
	seen := map[string]int{}

	for i, p := range cat.Providers {
		prefix := fmt.Sprintf("providers[%d]", i)
		if p.ID != "" {
			prefix = fmt.Sprintf("providers[%q]", p.ID)
		}

		if p.ID == "" {
			problems = append(problems, Problem{Severity: "error", Path: prefix + ".id", Message: "id is required"})
		} else if !idRE.MatchString(p.ID) {
			problems = append(problems, Problem{Severity: "error", Path: prefix + ".id", Message: fmt.Sprintf("invalid id %q (must match %s)", p.ID, idRE.String())})
		}

		if p.ID != "" {
			seen[p.ID]++
			if seen[p.ID] == 2 {
				problems = append(problems, Problem{Severity: "error", Path: prefix + ".id", Message: fmt.Sprintf("duplicate provider id %q", p.ID)})
			}
		}

		if p.Kind == "" {
			problems = append(problems, Problem{Severity: "error", Path: prefix + ".kind", Message: "kind is required"})
		} else if !knownKinds[p.Kind] {
			problems = append(problems, Problem{Severity: "error", Path: prefix + ".kind", Message: fmt.Sprintf("invalid kind %q (must be agent or api)", p.Kind)})
		}

		if p.Cost != "" && !knownCosts[p.Cost] {
			problems = append(problems, Problem{Severity: "error", Path: prefix + ".cost", Message: fmt.Sprintf("invalid cost %q (must be free or paid)", p.Cost)})
		}
		if p.DataPolicy != "" && !knownDataPolicies[p.DataPolicy] {
			problems = append(problems, Problem{Severity: "error", Path: prefix + ".data_policy", Message: fmt.Sprintf("invalid data_policy %q", p.DataPolicy)})
		}

		if p.Strength < 1 || p.Strength > 5 {
			problems = append(problems, Problem{Severity: "error", Path: prefix + ".strength", Message: fmt.Sprintf("strength must be between 1 and 5, got %d", p.Strength)})
		}

		if strings.TrimSpace(p.Timeout) != "" {
			if _, err := time.ParseDuration(p.Timeout); err != nil {
				problems = append(problems, Problem{Severity: "error", Path: prefix + ".timeout", Message: fmt.Sprintf("invalid timeout %q: %v", p.Timeout, err)})
			}
		}

		if p.Kind == "agent" {
			if len(p.Command) == 0 {
				problems = append(problems, Problem{Severity: "error", Path: prefix + ".command", Message: "agent provider requires a command"})
			}
			if p.API != nil {
				problems = append(problems, Problem{Severity: "warning", Path: prefix + ".api", Message: "api spec is ignored for agent providers"})
			}
		}
		if p.Kind == "api" {
			if p.API == nil {
				problems = append(problems, Problem{Severity: "error", Path: prefix + ".api", Message: "api provider requires an api spec"})
			} else {
				if strings.TrimSpace(p.API.BaseURL) == "" {
					problems = append(problems, Problem{Severity: "error", Path: prefix + ".api.base_url", Message: "base_url is required"})
				}
				if strings.TrimSpace(p.API.Model) == "" {
					problems = append(problems, Problem{Severity: "error", Path: prefix + ".api.model", Message: "model is required"})
				}
			}
			if len(p.Command) > 0 {
				problems = append(problems, Problem{Severity: "warning", Path: prefix + ".command", Message: "command is ignored for api providers"})
			}
		}

		// Validate regex patterns.
		for j, pat := range p.LimitPatterns {
			if _, err := regexp.Compile(pat); err != nil {
				problems = append(problems, Problem{Severity: "error", Path: fmt.Sprintf("%s.limit_patterns[%d]", prefix, j), Message: fmt.Sprintf("invalid regex %q: %v", pat, err)})
			}
		}
		for j, pat := range p.LoginPatterns {
			if _, err := regexp.Compile(pat); err != nil {
				problems = append(problems, Problem{Severity: "error", Path: fmt.Sprintf("%s.login_patterns[%d]", prefix, j), Message: fmt.Sprintf("invalid regex %q: %v", pat, err)})
			}
		}
	}

	// Validate secret specs keys.
	secretKeys := make([]string, 0, len(cat.Secrets))
	for k := range cat.Secrets {
		secretKeys = append(secretKeys, k)
	}
	sort.Strings(secretKeys)
	for _, k := range secretKeys {
		if !idRE.MatchString(k) {
			problems = append(problems, Problem{Severity: "error", Path: fmt.Sprintf("secrets[%q]", k), Message: fmt.Sprintf("invalid secret name %q", k)})
		}
	}

	return problems
}
