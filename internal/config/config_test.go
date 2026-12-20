package config

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/eggoor/muster/internal/paths"
)

func TestExampleValidatesWithoutErrors(t *testing.T) {
	ex := Example()
	if len(ex.Providers) == 0 {
		t.Fatal("example has no providers")
	}
	for _, p := range ex.Providers {
		if p.Kind != "api" {
			t.Fatalf("example provider %q kind=%q, want api", p.ID, p.Kind)
		}
	}
	cat := catalogFromFile(ex)
	applyDefaults(&cat)
	problems := Validate(cat)
	for _, p := range problems {
		if p.Severity == "error" {
			t.Fatalf("unexpected error: %+v", p)
		}
	}
}

func TestLoadMissingFiles(t *testing.T) {
	dir := t.TempDir()
	dirs := paths.Dirs{
		HostConfig: filepath.Join(dir, "host"),
		UserConfig: filepath.Join(dir, "user"),
		State:      filepath.Join(dir, "state"),
	}
	cat, problems, err := Load(dirs)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(cat.Providers) != 0 {
		t.Fatalf("expected no providers, got %d", len(cat.Providers))
	}
	for _, p := range problems {
		if p.Severity == "error" {
			t.Fatalf("unexpected error problem: %+v", p)
		}
	}
}

func TestLoadInvalidJSONReportsPath(t *testing.T) {
	dir := t.TempDir()
	host := filepath.Join(dir, "host")
	user := filepath.Join(dir, "user")
	if err := os.MkdirAll(host, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(user, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(host, "providers.json")
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, _, err := Load(paths.Dirs{HostConfig: host, UserConfig: user, State: filepath.Join(dir, "state")})
	if err == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(err.Error(), path) {
		t.Fatalf("error %q does not contain path %q", err.Error(), path)
	}
}

func TestLoadUnknownFieldWarning(t *testing.T) {
	dir := t.TempDir()
	host := filepath.Join(dir, "host")
	user := filepath.Join(dir, "user")
	if err := os.MkdirAll(user, 0o755); err != nil {
		t.Fatal(err)
	}
	// host missing, user has unknown field
	path := filepath.Join(user, "providers.json")
	data := `{"schema":1,"bogus":true,"providers":[{"id":"a","kind":"api","api":{"base_url":"https://example.com","model":"m"}}]}`
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	cat, problems, err := Load(paths.Dirs{HostConfig: host, UserConfig: user, State: filepath.Join(dir, "state")})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(cat.Providers) != 1 || cat.Providers[0].ID != "a" {
		t.Fatalf("unexpected providers: %+v", cat.Providers)
	}
	found := false
	for _, p := range problems {
		if p.Severity == "warning" && strings.Contains(p.Message, "unknown") {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected unknown-field warning, got: %+v", problems)
	}
}

func TestMergeReplaceRemove(t *testing.T) {
	dir := t.TempDir()
	host := filepath.Join(dir, "host")
	user := filepath.Join(dir, "user")
	if err := os.MkdirAll(host, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(user, 0o755); err != nil {
		t.Fatal(err)
	}
	hostJSON := `{
  "schema": 1,
  "providers": [
    {"id":"a","kind":"agent","command":["echo","{prompt}"],"description":"host a"},
    {"id":"b","kind":"api","api":{"base_url":"https://h","model":"m1"}},
    {"id":"c","kind":"api","api":{"base_url":"https://h","model":"m2"}}
  ],
  "secrets": {"s1":{"env":"H1"}, "s2":{"env":"H2"}}
}`
	userJSON := `{
  "schema": 1,
  "providers": [
    {"id":"b","kind":"api","description":"user b","api":{"base_url":"https://u","model":"m1b"}},
    {"id":"c","remove":true},
    {"id":"d","kind":"agent","command":["run","{prompt}"]}
  ],
  "secrets": {"s2":{"env":"U2"}, "s3":{"env":"U3"}}
}`
	if err := os.WriteFile(filepath.Join(host, "providers.json"), []byte(hostJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(user, "providers.json"), []byte(userJSON), 0o600); err != nil {
		t.Fatal(err)
	}

	cat, problems, err := Load(paths.Dirs{HostConfig: host, UserConfig: user, State: filepath.Join(dir, "state")})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	for _, p := range problems {
		if p.Severity == "error" {
			t.Fatalf("unexpected error: %+v", p)
		}
	}

	// a preserved, b replaced, c removed, d added.
	ids := make([]string, 0, len(cat.Providers))
	for _, p := range cat.Providers {
		ids = append(ids, p.ID)
	}
	wantIDs := []string{"a", "b", "d"}
	if strings.Join(ids, ",") != strings.Join(wantIDs, ",") {
		t.Fatalf("ids = %v, want %v", ids, wantIDs)
	}
	b, ok := cat.Get("b")
	if !ok {
		t.Fatal("missing b")
	}
	if b.Description != "user b" || b.API == nil || b.API.BaseURL != "https://u" {
		t.Fatalf("b not replaced: %+v", b)
	}
	if _, ok := cat.Get("c"); ok {
		t.Fatal("c should be removed")
	}

	// Secrets merged by key, user over host.
	if cat.Secrets["s1"].Env != "H1" {
		t.Fatalf("s1: %+v", cat.Secrets["s1"])
	}
	if cat.Secrets["s2"].Env != "U2" {
		t.Fatalf("s2 not overridden: %+v", cat.Secrets["s2"])
	}
	if cat.Secrets["s3"].Env != "U3" {
		t.Fatalf("s3: %+v", cat.Secrets["s3"])
	}
}

func TestDefaults(t *testing.T) {
	dir := t.TempDir()
	host := filepath.Join(dir, "host")
	user := filepath.Join(dir, "user")
	if err := os.MkdirAll(user, 0o755); err != nil {
		t.Fatal(err)
	}
	// minimal agent and api providers
	data := `{"schema":1,"providers":[
		{"id":"ag","kind":"agent","command":["myagent","run"]},
		{"id":"ap","kind":"api","api":{"base_url":"https://x","model":"m"}}
	]}`
	if err := os.WriteFile(filepath.Join(user, "providers.json"), []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	cat, _, err := Load(paths.Dirs{HostConfig: host, UserConfig: user, State: filepath.Join(dir, "state")})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	ag, _ := cat.Get("ag")
	if ag.Strength != 3 || ag.Order != 100 || ag.Cost != "paid" || ag.DataPolicy != "unknown" {
		t.Fatalf("agent defaults wrong: %+v", ag)
	}
	if len(ag.Requires) != 1 || ag.Requires[0] != "myagent" {
		t.Fatalf("agent requires default wrong: %+v", ag.Requires)
	}
	if ag.TimeoutDuration().Minutes() != 45 {
		t.Fatalf("agent timeout default: %v", ag.TimeoutDuration())
	}
	ap, _ := cat.Get("ap")
	if ap.API.MaxOutputTokens != 8192 {
		t.Fatalf("api max_output_tokens default: %d", ap.API.MaxOutputTokens)
	}
	if ap.TimeoutDuration().Minutes() != 15 {
		t.Fatalf("api timeout default: %v", ap.TimeoutDuration())
	}
}

func TestValidateRules(t *testing.T) {
	tests := []struct {
		name    string
		cat     Catalog
		wantErr string // substring expected in some error problem
	}{
		{
			name: "bad id",
			cat: Catalog{Providers: []Provider{
				{ID: "Bad!", Kind: "agent", Command: []string{"x"}, Strength: 3, Order: 100, Cost: "paid", DataPolicy: "unknown"},
			}},
			wantErr: "invalid id",
		},
		{
			name: "duplicate id",
			cat: Catalog{Providers: []Provider{
				{ID: "dup", Kind: "agent", Command: []string{"x"}, Strength: 3, Order: 100, Cost: "paid", DataPolicy: "unknown"},
				{ID: "dup", Kind: "agent", Command: []string{"y"}, Strength: 3, Order: 100, Cost: "paid", DataPolicy: "unknown"},
			}},
			wantErr: "duplicate provider id",
		},
		{
			name: "missing command for agent",
			cat: Catalog{Providers: []Provider{
				{ID: "a", Kind: "agent", Strength: 3, Order: 100, Cost: "paid", DataPolicy: "unknown"},
			}},
			wantErr: "requires a command",
		},
		{
			name: "missing api for api kind",
			cat: Catalog{Providers: []Provider{
				{ID: "a", Kind: "api", Strength: 3, Order: 100, Cost: "paid", DataPolicy: "unknown"},
			}},
			wantErr: "requires an api spec",
		},
		{
			name: "bad kind",
			cat: Catalog{Providers: []Provider{
				{ID: "a", Kind: "magic", Strength: 3, Order: 100, Cost: "paid", DataPolicy: "unknown"},
			}},
			wantErr: "invalid kind",
		},
		{
			name: "bad cost",
			cat: Catalog{Providers: []Provider{
				{ID: "a", Kind: "agent", Command: []string{"x"}, Strength: 3, Order: 100, Cost: "expensive", DataPolicy: "unknown"},
			}},
			wantErr: "invalid cost",
		},
		{
			name: "bad data_policy",
			cat: Catalog{Providers: []Provider{
				{ID: "a", Kind: "agent", Command: []string{"x"}, Strength: 3, Order: 100, Cost: "paid", DataPolicy: "maybe"},
			}},
			wantErr: "invalid data_policy",
		},
		{
			name: "bad strength low",
			cat: Catalog{Providers: []Provider{
				{ID: "a", Kind: "agent", Command: []string{"x"}, Strength: 0, Order: 100, Cost: "paid", DataPolicy: "unknown"},
			}},
			wantErr: "strength must be between 1 and 5",
		},
		{
			name: "bad strength high",
			cat: Catalog{Providers: []Provider{
				{ID: "a", Kind: "agent", Command: []string{"x"}, Strength: 6, Order: 100, Cost: "paid", DataPolicy: "unknown"},
			}},
			wantErr: "strength must be between 1 and 5",
		},
		{
			name: "bad timeout",
			cat: Catalog{Providers: []Provider{
				{ID: "a", Kind: "agent", Command: []string{"x"}, Strength: 3, Order: 100, Cost: "paid", DataPolicy: "unknown", Timeout: "not-a-duration"},
			}},
			wantErr: "invalid timeout",
		},
		{
			name: "bad regex in limit_patterns",
			cat: Catalog{Providers: []Provider{
				{ID: "a", Kind: "agent", Command: []string{"x"}, Strength: 3, Order: 100, Cost: "paid", DataPolicy: "unknown", LimitPatterns: []string{"(unclosed"}},
			}},
			wantErr: "invalid regex",
		},
		{
			name: "bad regex in login_patterns",
			cat: Catalog{Providers: []Provider{
				{ID: "a", Kind: "agent", Command: []string{"x"}, Strength: 3, Order: 100, Cost: "paid", DataPolicy: "unknown", LoginPatterns: []string{"[bad"}},
			}},
			wantErr: "invalid regex",
		},
		{
			name: "missing api base_url",
			cat: Catalog{Providers: []Provider{
				{ID: "a", Kind: "api", Strength: 3, Order: 100, Cost: "paid", DataPolicy: "unknown", API: &APISpec{Model: "m"}},
			}},
			wantErr: "base_url is required",
		},
		{
			name: "missing api model",
			cat: Catalog{Providers: []Provider{
				{ID: "a", Kind: "api", Strength: 3, Order: 100, Cost: "paid", DataPolicy: "unknown", API: &APISpec{BaseURL: "https://x"}},
			}},
			wantErr: "model is required",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			problems := Validate(tt.cat)
			found := false
			for _, p := range problems {
				if p.Severity == "error" && strings.Contains(p.Message, tt.wantErr) {
					found = true
				}
			}
			if !found {
				t.Fatalf("expected error containing %q, got %+v", tt.wantErr, problems)
			}
		})
	}
}

func TestSavePermissionsUnix(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("permissions test is unix-only")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "sub", "providers.json")
	if err := Save(path, Example()); err != nil {
		t.Fatalf("Save: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("Stat: %v", err)
	}
	perm := info.Mode().Perm()
	if perm != 0o600 {
		t.Fatalf("permissions = %o, want 600", perm)
	}

	// Round-trip.
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "\"openrouter\"") {
		t.Fatalf("saved file missing content: %s", string(b))
	}
}

func TestSaveRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "providers.json")
	ex := Example()
	if err := Save(path, ex); err != nil {
		t.Fatalf("Save: %v", err)
	}
	got, problems, err := loadFile(path)
	if err != nil {
		t.Fatalf("loadFile: %v", err)
	}
	for _, p := range problems {
		if p.Severity == "error" {
			t.Fatalf("unexpected problem: %+v", p)
		}
	}
	if len(got.Providers) != len(ex.Providers) {
		t.Fatalf("providers len = %d, want %d", len(got.Providers), len(ex.Providers))
	}
}

func TestLoadInvalidJSONReportsPathUser(t *testing.T) {
	dir := t.TempDir()
	host := filepath.Join(dir, "host")
	user := filepath.Join(dir, "user")
	if err := os.MkdirAll(host, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(user, 0o755); err != nil {
		t.Fatal(err)
	}
	// valid host, invalid user
	if err := os.WriteFile(filepath.Join(host, "providers.json"), []byte(`{"schema":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	badPath := filepath.Join(user, "providers.json")
	if err := os.WriteFile(badPath, []byte(`{"schema":`), 0o600); err != nil {
		t.Fatal(err)
	}
	_, _, err := Load(paths.Dirs{HostConfig: host, UserConfig: user, State: filepath.Join(dir, "state")})
	if err == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(err.Error(), badPath) {
		t.Fatalf("error %q does not contain path %q", err.Error(), badPath)
	}
}
