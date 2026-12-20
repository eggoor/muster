package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/eggoor/muster/internal/paths"
)

// Load reads the host and user provider catalogs, merges them, applies defaults,
// and validates the result. Missing files are not errors. Invalid or unreadable
// files are returned as errors (with the file path in the message). Unknown JSON
// fields produce warnings.
func Load(dirs paths.Dirs) (Catalog, []Problem, error) {
	var problems []Problem
	var merged File

	hostPath := filepath.Join(dirs.HostConfig, "providers.json")
	userPath := filepath.Join(dirs.UserConfig, "providers.json")

	hostFile, hostProblems, hostErr := loadFile(hostPath)
	problems = append(problems, hostProblems...)
	if hostErr != nil {
		return Catalog{}, problems, hostErr
	}
	userFile, userProblems, userErr := loadFile(userPath)
	problems = append(problems, userProblems...)
	if userErr != nil {
		return Catalog{}, problems, userErr
	}

	merged = mergeFiles(hostFile, userFile)
	cat := catalogFromFile(merged)
	applyDefaults(&cat)
	problems = append(problems, Validate(cat)...)
	return cat, problems, nil
}

func loadFile(path string) (File, []Problem, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return File{}, nil, nil
		}
		return File{}, nil, fmt.Errorf("reading config %s: %w", path, err)
	}
	if len(bytes.TrimSpace(b)) == 0 {
		return File{}, nil, fmt.Errorf("reading config %s: empty file", path)
	}

	var strict File
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	strictErr := dec.Decode(&strict)
	if strictErr == nil {
		var extra any
		if err := dec.Decode(&extra); err == nil {
			return File{}, nil, fmt.Errorf("reading config %s: unexpected trailing JSON value", path)
		}
		problems := dupProviderProblems(strict, path)
		return strict, problems, nil
	}

	// If it's an unknown field error, retry leniently and warn.
	if isUnknownFieldError(strictErr) {
		var lenient File
		dec2 := json.NewDecoder(bytes.NewReader(b))
		if err := dec2.Decode(&lenient); err != nil {
			return File{}, nil, fmt.Errorf("reading config %s: %w", path, err)
		}
		var extra any
		if err := dec2.Decode(&extra); err == nil {
			return File{}, nil, fmt.Errorf("reading config %s: unexpected trailing JSON value", path)
		}
		problems := []Problem{{
			Severity: "warning",
			Path:     path,
			Message:  fmt.Sprintf("unknown JSON field: %v", strictErr),
		}}
		problems = append(problems, dupProviderProblems(lenient, path)...)
		return lenient, problems, nil
	}

	return File{}, nil, fmt.Errorf("reading config %s: %w", path, strictErr)
}

func dupProviderProblems(f File, path string) []Problem {
	seen := map[string]bool{}
	var problems []Problem
	for _, p := range f.Providers {
		if p.ID == "" {
			continue
		}
		if seen[p.ID] {
			problems = append(problems, Problem{
				Severity: "error",
				Path:     path,
				Message:  fmt.Sprintf("duplicate provider id %q", p.ID),
			})
		}
		seen[p.ID] = true
	}
	return problems
}

func isUnknownFieldError(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.HasPrefix(msg, "json: unknown field ")
}

func mergeFiles(host, user File) File {
	out := File{Schema: user.Schema}
	if out.Schema == 0 {
		out.Schema = host.Schema
	}
	if out.Schema == 0 {
		out.Schema = 1
	}

	// Merge providers by id: user replaces host entry with same id completely;
	// a user entry {"id":"x","remove":true} removes host entry x.
	order := make([]string, 0, len(host.Providers)+len(user.Providers))
	index := make(map[string]Provider)

	for _, p := range host.Providers {
		if p.ID == "" {
			// Keep invalid entries so validation can report them; use a synthetic key.
			key := "\x00host:" + fmt.Sprint(len(order))
			order = append(order, key)
			index[key] = p
			continue
		}
		if _, exists := index[p.ID]; !exists {
			order = append(order, p.ID)
		}
		index[p.ID] = p
	}

	for _, p := range user.Providers {
		if p.Remove {
			if p.ID != "" {
				delete(index, p.ID)
				// remove from order
				newOrder := make([]string, 0, len(order))
				for _, id := range order {
					if id != p.ID {
						newOrder = append(newOrder, id)
					}
				}
				order = newOrder
			}
			continue
		}
		if p.ID == "" {
			key := "\x00user:" + fmt.Sprint(len(order))
			order = append(order, key)
			index[key] = p
			continue
		}
		if _, exists := index[p.ID]; exists {
			index[p.ID] = p // replace completely
		} else {
			order = append(order, p.ID)
			index[p.ID] = p
		}
	}

	out.Providers = make([]Provider, 0, len(index))
	for _, id := range order {
		p, ok := index[id]
		if !ok {
			continue
		}
		out.Providers = append(out.Providers, p)
	}

	// Merge secrets by key, user over host.
	if len(host.Secrets) > 0 || len(user.Secrets) > 0 {
		out.Secrets = make(map[string]SecretSpec)
		for k, v := range host.Secrets {
			out.Secrets[k] = v
		}
		for k, v := range user.Secrets {
			out.Secrets[k] = v
		}
	}
	return out
}

func catalogFromFile(f File) Catalog {
	cat := Catalog{
		Providers: append([]Provider(nil), f.Providers...),
		Secrets:   map[string]SecretSpec{},
	}
	for k, v := range f.Secrets {
		cat.Secrets[k] = v
	}
	return cat
}

func applyDefaults(cat *Catalog) {
	for i := range cat.Providers {
		p := &cat.Providers[i]
		if p.Strength == 0 {
			p.Strength = 3
		}
		if p.Order == 0 {
			p.Order = 100
		}
		if p.Cost == "" {
			p.Cost = "paid"
		}
		if p.DataPolicy == "" {
			p.DataPolicy = "unknown"
		}
		if p.Kind == "agent" && len(p.Requires) == 0 && len(p.Command) > 0 {
			p.Requires = []string{p.Command[0]}
		}
		if p.Kind == "api" && p.API != nil && p.API.MaxOutputTokens == 0 {
			p.API.MaxOutputTokens = 8192
		}
		if p.MaxPromptBytes == 0 && p.Kind == "agent" {
			// DESIGN says default 100000 for agent max_prompt_bytes; not listed in task defaults
			// but mentioned in spec. Apply it as it's a sensible default from spec.
			p.MaxPromptBytes = 100000
		}
	}
}
