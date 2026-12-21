package cli

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/eggoor/muster/internal/config"
	"github.com/eggoor/muster/internal/secret"
)

func TestCheckCollapsesMissingSecrets(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	d := baseDeps(now)
	d.lookPath = func(name string) (string, error) {
		if name == "agentbin" {
			return "/opt/bin/agentbin", nil
		}
		return "", os.ErrNotExist
	}
	withDeps(t, d)

	root := t.TempDir()
	configDir := filepath.Join(root, "config")
	stateDir := filepath.Join(root, "state")
	writeProviders(t, configDir, config.File{
		Schema: 1,
		Providers: []config.Provider{
			{ID: "ag", Kind: "agent", Capabilities: []string{"code"}, Command: []string{"agentbin", "{prompt}"}},
			{ID: "p-url", Kind: "api", Capabilities: []string{"text"}, API: &config.APISpec{
				BaseURL: "http://127.0.0.1:1",
				Model:   "m1",
				Secret:  "p-url",
				KeysURL: "https://example.invalid/keys",
			}},
			{ID: "p-nourl", Kind: "api", Capabilities: []string{"text"}, API: &config.APISpec{
				BaseURL: "http://127.0.0.1:1",
				Model:   "m2",
				Secret:  "p-nourl",
			}},
		},
	})
	base := []string{"--config-dir", configDir, "--state-dir", stateDir}

	tests := []struct {
		name       string
		args       []string
		wantCode   int
		wantOut    []string
		wantNotOut []string
		checkJSON  bool
	}{
		{
			name:     "default collapses missing-secret rows",
			args:     append(append([]string{}, base...), "check"),
			wantCode: exitOK,
			wantOut: []string{
				"ag",
				`2 missing-secret provider(s) (run "muster secret missing" or "muster check --all")`,
			},
			wantNotOut: []string{"p-url", "p-nourl"},
		},
		{
			name:     "all shows every missing-secret row with fix command and keys_url",
			args:     append(append([]string{}, base...), "check", "--all"),
			wantCode: exitOK,
			wantOut: []string{
				`secret "p-url" not set; run: muster secret set p-url (https://example.invalid/keys)`,
				`secret "p-nourl" not set; run: muster secret set p-nourl`,
			},
			wantNotOut: []string{"missing-secret provider(s)"},
		},
		{
			name:     "named missing-secret provider fails with actionable detail",
			args:     append(append([]string{}, base...), "check", "p-url"),
			wantCode: exitError,
			wantOut: []string{
				"p-url",
				"missing-secret",
				`secret "p-url" not set; run: muster secret set p-url (https://example.invalid/keys)`,
			},
			wantNotOut: []string{"p-nourl", "missing-secret provider(s)"},
		},
		{
			name:      "json always returns all items",
			args:      append(append([]string{}, base...), "--json", "check"),
			wantCode:  exitOK,
			checkJSON: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			code, out, errOut := runCLI(t, tc.args...)
			if code != tc.wantCode {
				t.Fatalf("exit=%d want=%d out=%q err=%q", code, tc.wantCode, out, errOut)
			}
			for _, w := range tc.wantOut {
				if !strings.Contains(out, w) {
					t.Fatalf("output missing %q:\n%s", w, out)
				}
			}
			for _, nw := range tc.wantNotOut {
				if strings.Contains(out, nw) {
					t.Fatalf("output unexpectedly contained %q:\n%s", nw, out)
				}
			}
			if tc.checkJSON {
				var items []checkItem
				if err := json.Unmarshal([]byte(out), &items); err != nil {
					t.Fatalf("unmarshal json: %v\n%s", err, out)
				}
				if len(items) != 3 {
					t.Fatalf("len(items)=%d want=3: %+v", len(items), items)
				}
				byID := map[string]checkItem{}
				for _, it := range items {
					byID[it.ID] = it
				}
				if got := byID["p-url"].Detail; got != `secret "p-url" not set; run: muster secret set p-url (https://example.invalid/keys)` {
					t.Fatalf("p-url detail=%q", got)
				}
				if got := byID["p-nourl"].Detail; got != `secret "p-nourl" not set; run: muster secret set p-nourl` {
					t.Fatalf("p-nourl detail=%q", got)
				}
			}
		})
	}
}

func TestSecretMissing(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	d := baseDeps(now)
	store := &fakeSecretStore{
		values: map[string]string{"spresent": "dummy-present-value"},
		where:  map[string]string{"spresent": "fake store spresent"},
	}
	d.newSecret = func(specs map[string]config.SecretSpec, userConfigDir string, env func(string) string) secret.Store {
		return store
	}
	withDeps(t, d)

	root := t.TempDir()
	configDir := filepath.Join(root, "config")
	stateDir := filepath.Join(root, "state")
	writeProviders(t, configDir, config.File{
		Schema: 1,
		Providers: []config.Provider{
			{ID: "a-paid", Kind: "api", Capabilities: []string{"text"}, Cost: "paid", DataPolicy: "no-training", Order: 10, Strength: 5,
				API: &config.APISpec{BaseURL: "http://127.0.0.1:1", Model: "m", Secret: "spaid", KeysURL: "https://example.invalid/paid"}},
			{ID: "b-free-low", Kind: "api", Capabilities: []string{"text"}, Cost: "free", DataPolicy: "may-log", Order: 20, Strength: 2,
				API: &config.APISpec{BaseURL: "http://127.0.0.1:1", Model: "m", Secret: "sfree2"}},
			{ID: "d-free-same", Kind: "api", Capabilities: []string{"text"}, Cost: "free", DataPolicy: "no-training", Order: 20, Strength: 4,
				API: &config.APISpec{BaseURL: "http://127.0.0.1:1", Model: "m", Secret: "sfree1"}},
			{ID: "c-free-high", Kind: "api", Capabilities: []string{"text"}, Cost: "free", DataPolicy: "no-training", Order: 20, Strength: 4,
				API: &config.APISpec{BaseURL: "http://127.0.0.1:1", Model: "m", Secret: "sfree1", KeysURL: "https://example.invalid/free1"}},
			{ID: "e-present", Kind: "api", Capabilities: []string{"text"}, Cost: "free", DataPolicy: "no-training", Order: 5, Strength: 5,
				API: &config.APISpec{BaseURL: "http://127.0.0.1:1", Model: "m", Secret: "spresent"}},
			{ID: "f-nokey", Kind: "api", Capabilities: []string{"text"}, Cost: "free", DataPolicy: "no-training", Order: 1, Strength: 5,
				API: &config.APISpec{BaseURL: "http://127.0.0.1:1", Model: "m"}},
		},
		Secrets: map[string]config.SecretSpec{
			"spaid":  {Env: "PAID_KEY"},
			"sfree1": {Env: "FREE1_KEY"},
		},
	})
	base := []string{"--config-dir", configDir, "--state-dir", stateDir}

	tests := []struct {
		name     string
		args     []string
		wantCode int
		wantIDs  []string
		wantOut  []string
		wantJSON string
	}{
		{
			name:     "json sorted by order strength id",
			args:     append(append([]string{}, base...), "--json", "secret", "missing"),
			wantCode: exitOK,
			wantIDs:  []string{"a-paid", "c-free-high", "d-free-same", "b-free-low"},
		},
		{
			name:     "human shows env and keys_url or fallback command",
			args:     append(append([]string{}, base...), "secret", "missing"),
			wantCode: exitOK,
			wantOut: []string{
				"a-paid",
				"env=PAID_KEY",
				"https://example.invalid/paid",
				"env=FREE1_KEY",
				"https://example.invalid/free1",
				"muster secret set sfree2",
			},
		},
		{
			name:     "filter cost free",
			args:     append(append([]string{}, base...), "--json", "secret", "missing", "--cost", "free"),
			wantCode: exitOK,
			wantIDs:  []string{"c-free-high", "d-free-same", "b-free-low"},
		},
		{
			name:     "filter cost paid",
			args:     append(append([]string{}, base...), "--json", "secret", "missing", "--cost", "paid"),
			wantCode: exitOK,
			wantIDs:  []string{"a-paid"},
		},
		{
			name:     "filter order",
			args:     append(append([]string{}, base...), "--json", "secret", "missing", "--order", "10"),
			wantCode: exitOK,
			wantIDs:  []string{"a-paid"},
		},
		{
			name:     "empty json array not null",
			args:     append(append([]string{}, base...), "--json", "secret", "missing", "--order", "0"),
			wantCode: exitOK,
			wantJSON: "[]",
		},
		{
			name:     "empty human message",
			args:     append(append([]string{}, base...), "secret", "missing", "--order", "0"),
			wantCode: exitOK,
			wantOut:  []string{"no missing secrets"},
		},
		{
			name:     "invalid cost returns usage error",
			args:     append(append([]string{}, base...), "secret", "missing", "--cost", "cheap"),
			wantCode: exitUsage,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			code, out, errOut := runCLI(t, tc.args...)
			if code != tc.wantCode {
				t.Fatalf("exit=%d want=%d out=%q err=%q", code, tc.wantCode, out, errOut)
			}
			if tc.wantJSON != "" {
				if strings.TrimSpace(out) != tc.wantJSON {
					t.Fatalf("json=%q want=%q", strings.TrimSpace(out), tc.wantJSON)
				}
			}
			if tc.wantIDs != nil {
				var items []missingSecretItem
				if err := json.Unmarshal([]byte(out), &items); err != nil {
					t.Fatalf("unmarshal json: %v\n%s", err, out)
				}
				got := make([]string, len(items))
				for i, it := range items {
					got[i] = it.ID
				}
				if !reflect.DeepEqual(got, tc.wantIDs) {
					t.Fatalf("ids=%v want=%v", got, tc.wantIDs)
				}
				if tc.name == "json sorted by order strength id" {
					if items[0].Env != "PAID_KEY" || items[0].KeysURL != "https://example.invalid/paid" {
						t.Fatalf("items[0]=%+v", items[0])
					}
				}
			}
			for _, w := range tc.wantOut {
				if !strings.Contains(out, w) {
					t.Fatalf("out missing %q:\n%s", w, out)
				}
			}
			if strings.Contains(out, "dummy-present-value") || strings.Contains(errOut, "dummy-present-value") {
				t.Fatalf("secret value leaked in output")
			}
		})
	}
}

func TestSecretImport(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	root := t.TempDir()
	configDir := filepath.Join(root, "config")
	stateDir := filepath.Join(root, "state")
	writeProviders(t, configDir, config.File{
		Schema: 1,
		Providers: []config.Provider{
			{ID: "p1", Kind: "api", Capabilities: []string{"text"}, API: &config.APISpec{BaseURL: "http://127.0.0.1:1", Model: "m", Secret: "alpha"}},
			{ID: "p2", Kind: "api", Capabilities: []string{"text"}, API: &config.APISpec{BaseURL: "http://127.0.0.1:1", Model: "m", Secret: "beta-one"}},
			{ID: "p3", Kind: "api", Capabilities: []string{"text"}, API: &config.APISpec{BaseURL: "http://127.0.0.1:1", Model: "m", Secret: "gamma"}},
		},
		Secrets: map[string]config.SecretSpec{
			"alpha": {Env: "TEST_ALPHA_ALIAS"},
			"gamma": {Env: "TEST_GAMMA_ALIAS"},
		},
	})
	base := []string{"--config-dir", configDir, "--state-dir", stateDir}

	dotenvPath := filepath.Join(root, ".env")
	dotenvContent := strings.Join([]string{
		"",
		"# comment line",
		`export TEST_ALPHA_ALIAS="alpha-from-dotenv=1"`,
		`MUSTER_SECRET_BETA_ONE='beta-from-dotenv'`,
		`TEST_GAMMA_ALIAS=gamma-alias-wins`,
		`MUSTER_SECRET_GAMMA=gamma-fallback-ignored`,
		`EMPTY_ONE=`,
		`EMPTY_QUOTED=""`,
		`UNRELATED=unrelated-val`,
	}, "\n")
	if err := os.WriteFile(dotenvPath, []byte(dotenvContent), 0o600); err != nil {
		t.Fatal(err)
	}

	badDotenvPath := filepath.Join(root, "bad.env")
	if err := os.WriteFile(badDotenvPath, []byte("NOT_A_PAIR_SENSITIVE_TOKEN\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	emptyDotenvPath := filepath.Join(root, "empty.env")
	if err := os.WriteFile(emptyDotenvPath, []byte("# nothing here\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	secretsToCheck := []string{
		"alpha-from-env",
		"beta-from-env",
		"gamma-env-alias",
		"gamma-env-fallback",
		"alpha-from-dotenv=1",
		"beta-from-dotenv",
		"gamma-alias-wins",
		"gamma-fallback-ignored",
		"unrelated-val",
		"NOT_A_PAIR_SENSITIVE_TOKEN",
	}

	tests := []struct {
		name       string
		args       []string
		env        map[string]string
		wantCode   int
		wantItems  []secretImportItem
		wantStored map[string]string
		wantOut    []string
	}{
		{
			name:     "requires one source flag",
			args:     append(append([]string{}, base...), "secret", "import"),
			wantCode: exitUsage,
		},
		{
			name:     "rejects both source flags",
			args:     append(append([]string{}, base...), "secret", "import", "--from-env", "--dotenv", dotenvPath),
			wantCode: exitUsage,
		},
		{
			name:     "from-env dry-run does not store",
			args:     append(append([]string{}, base...), "--json", "secret", "import", "--from-env", "--dry-run"),
			env:      map[string]string{"TEST_ALPHA_ALIAS": "alpha-from-env", "MUSTER_SECRET_BETA_ONE": "beta-from-env"},
			wantCode: exitOK,
			wantItems: []secretImportItem{
				{Name: "alpha", Source: "env TEST_ALPHA_ALIAS", Status: "would-import"},
				{Name: "beta-one", Source: "env MUSTER_SECRET_BETA_ONE", Status: "would-import"},
			},
			wantStored: map[string]string{},
		},
		{
			name: "from-env prefers configured alias and stores",
			args: append(append([]string{}, base...), "--json", "secret", "import", "--from-env"),
			env: map[string]string{
				"TEST_ALPHA_ALIAS":       "alpha-from-env",
				"MUSTER_SECRET_BETA_ONE": "beta-from-env",
				"TEST_GAMMA_ALIAS":       "gamma-env-alias",
				"MUSTER_SECRET_GAMMA":    "gamma-env-fallback",
			},
			wantCode: exitOK,
			wantItems: []secretImportItem{
				{Name: "alpha", Source: "env TEST_ALPHA_ALIAS", Status: "imported"},
				{Name: "beta-one", Source: "env MUSTER_SECRET_BETA_ONE", Status: "imported"},
				{Name: "gamma", Source: "env TEST_GAMMA_ALIAS", Status: "imported"},
			},
			wantStored: map[string]string{
				"alpha":    "alpha-from-env",
				"beta-one": "beta-from-env",
				"gamma":    "gamma-env-alias",
			},
		},
		{
			name:     "dotenv dry-run parses export and quotes without storing",
			args:     append(append([]string{}, base...), "--json", "secret", "import", "--dotenv", dotenvPath, "--dry-run"),
			wantCode: exitOK,
			wantItems: []secretImportItem{
				{Name: "alpha", Source: "dotenv TEST_ALPHA_ALIAS", Status: "would-import"},
				{Name: "beta-one", Source: "dotenv MUSTER_SECRET_BETA_ONE", Status: "would-import"},
				{Name: "gamma", Source: "dotenv TEST_GAMMA_ALIAS", Status: "would-import"},
			},
			wantStored: map[string]string{},
		},
		{
			name:     "dotenv imports and stores",
			args:     append(append([]string{}, base...), "secret", "import", "--dotenv", dotenvPath),
			wantCode: exitOK,
			wantOut: []string{
				"alpha", "dotenv TEST_ALPHA_ALIAS", "imported",
				"beta-one", "dotenv MUSTER_SECRET_BETA_ONE",
				"gamma", "dotenv TEST_GAMMA_ALIAS",
			},
			wantStored: map[string]string{
				"alpha":    "alpha-from-dotenv=1",
				"beta-one": "beta-from-dotenv",
				"gamma":    "gamma-alias-wins",
			},
		},
		{
			name:       "dotenv no matches json empty array",
			args:       append(append([]string{}, base...), "--json", "secret", "import", "--dotenv", emptyDotenvPath),
			wantCode:   exitOK,
			wantItems:  []secretImportItem{},
			wantStored: map[string]string{},
		},
		{
			name:       "dotenv no matches human message",
			args:       append(append([]string{}, base...), "secret", "import", "--dotenv", emptyDotenvPath),
			wantCode:   exitOK,
			wantOut:    []string{"no matching secrets found"},
			wantStored: map[string]string{},
		},
		{
			name:       "dotenv parse error never echoes line content",
			args:       append(append([]string{}, base...), "secret", "import", "--dotenv", badDotenvPath),
			wantCode:   exitError,
			wantStored: map[string]string{},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			d := baseDeps(now)
			store := &fakeSecretStore{values: map[string]string{}, where: map[string]string{}}
			d.newSecret = func(specs map[string]config.SecretSpec, userConfigDir string, env func(string) string) secret.Store {
				return store
			}
			withDeps(t, d)

			for _, k := range []string{"TEST_ALPHA_ALIAS", "MUSTER_SECRET_BETA_ONE", "TEST_GAMMA_ALIAS", "MUSTER_SECRET_GAMMA"} {
				t.Setenv(k, "")
			}
			for k, v := range tc.env {
				t.Setenv(k, v)
			}

			code, out, errOut := runCLI(t, tc.args...)
			if code != tc.wantCode {
				t.Fatalf("exit=%d want=%d out=%q err=%q", code, tc.wantCode, out, errOut)
			}
			for _, s := range secretsToCheck {
				if strings.Contains(out, s) || strings.Contains(errOut, s) {
					t.Fatalf("sensitive value %q leaked: out=%q err=%q", s, out, errOut)
				}
			}
			if tc.wantItems != nil {
				var got []secretImportItem
				if err := json.Unmarshal([]byte(out), &got); err != nil {
					t.Fatalf("unmarshal json: %v\n%s", err, out)
				}
				if !reflect.DeepEqual(got, tc.wantItems) {
					t.Fatalf("items=%+v want=%+v", got, tc.wantItems)
				}
			}
			for _, w := range tc.wantOut {
				if !strings.Contains(out, w) {
					t.Fatalf("out missing %q:\n%s", w, out)
				}
			}
			if tc.wantStored != nil && !reflect.DeepEqual(store.values, tc.wantStored) {
				t.Fatalf("stored=%v want=%v", store.values, tc.wantStored)
			}
		})
	}
}

func TestSecretSetVerification(t *testing.T) {
	const testToken = "fake-token-never-print"

	tests := []struct {
		name         string
		secretName   string
		extraFlags   []string
		status       int
		body         string
		wantHits     int
		wantOut      []string
		wantNotOut   []string
		wantVerified string
		jsonMode     bool
	}{
		{
			name:         "verifies ok against /models",
			secretName:   "svc",
			status:       http.StatusOK,
			body:         `{"data":[{"id":"m1"}]}`,
			wantHits:     1,
			wantOut:      []string{"stored svc", "verified: ok"},
			wantVerified: "ok",
		},
		{
			name:         "failed verification does not fail set and hides body",
			secretName:   "svc",
			status:       http.StatusUnauthorized,
			body:         `{"error":"bad token ` + testToken + `"}`,
			wantHits:     1,
			wantOut:      []string{"stored svc", "verified: failed (HTTP 401)"},
			wantVerified: "error",
		},
		{
			name:         "json mode includes verified ok",
			secretName:   "svc",
			status:       http.StatusOK,
			body:         `{"data":[{"id":"m1"}]}`,
			wantHits:     1,
			jsonMode:     true,
			wantVerified: "ok",
		},
		{
			name:       "no-check skips /models request",
			secretName: "svc",
			extraFlags: []string{"--no-check"},
			status:     http.StatusOK,
			body:       `{"data":[{"id":"m1"}]}`,
			wantHits:   0,
			wantOut:    []string{"stored svc"},
			wantNotOut: []string{"verified:"},
		},
		{
			name:       "no-check omits verified in json",
			secretName: "svc",
			extraFlags: []string{"--no-check"},
			status:     http.StatusOK,
			body:       `{"data":[{"id":"m1"}]}`,
			wantHits:   0,
			jsonMode:   true,
		},
		{
			name:       "secret with no matching provider skips check",
			secretName: "other",
			status:     http.StatusOK,
			body:       `{"data":[{"id":"m1"}]}`,
			wantHits:   0,
			wantOut:    []string{"stored other"},
			wantNotOut: []string{"verified:"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			hits := 0
			var gotAuth string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/models" {
					hits++
					gotAuth = r.Header.Get("Authorization")
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(tc.status)
					_, _ = io.WriteString(w, tc.body)
					return
				}
				http.NotFound(w, r)
			}))
			defer srv.Close()

			d := baseDeps(time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC))
			d.httpClient = srv.Client()
			store := &fakeSecretStore{values: map[string]string{}, where: map[string]string{}}
			d.newSecret = func(specs map[string]config.SecretSpec, userConfigDir string, env func(string) string) secret.Store {
				return store
			}
			withDeps(t, d)

			root := t.TempDir()
			configDir := filepath.Join(root, "config")
			stateDir := filepath.Join(root, "state")
			writeProviders(t, configDir, config.File{
				Schema: 1,
				Providers: []config.Provider{
					{ID: "svc-api", Kind: "api", Capabilities: []string{"text"}, API: &config.APISpec{
						BaseURL: srv.URL,
						Model:   "m1",
						Secret:  "svc",
					}},
				},
			})

			args := []string{"--config-dir", configDir, "--state-dir", stateDir}
			if tc.jsonMode {
				args = append(args, "--json")
			}
			args = append(args, "secret", "set")
			args = append(args, tc.extraFlags...)
			args = append(args, tc.secretName)

			code, out, errOut := runCLIWithInput(t, testToken+"\n", args...)
			if code != exitOK {
				t.Fatalf("exit=%d out=%q err=%q", code, out, errOut)
			}
			if store.values[tc.secretName] != testToken {
				t.Fatalf("secret not stored")
			}
			if hits != tc.wantHits {
				t.Fatalf("hits=%d want=%d", hits, tc.wantHits)
			}
			if tc.wantHits > 0 && gotAuth != "Bearer "+testToken {
				t.Fatalf("unexpected Authorization header")
			}
			if strings.Contains(out, testToken) || strings.Contains(errOut, testToken) {
				t.Fatalf("secret value leaked: out=%q err=%q", out, errOut)
			}
			for _, w := range tc.wantOut {
				if !strings.Contains(out, w) {
					t.Fatalf("out missing %q:\n%s", w, out)
				}
			}
			for _, nw := range tc.wantNotOut {
				if strings.Contains(out, nw) {
					t.Fatalf("out unexpectedly contained %q:\n%s", nw, out)
				}
			}
			if tc.jsonMode {
				var res map[string]any
				if err := json.Unmarshal([]byte(out), &res); err != nil {
					t.Fatalf("unmarshal json: %v\n%s", err, out)
				}
				v, has := res["verified"]
				if tc.wantVerified == "" {
					if has {
						t.Fatalf("expected verified omitted, got %v", v)
					}
				} else if v != tc.wantVerified {
					t.Fatalf("verified=%v want=%q", v, tc.wantVerified)
				}
			}
		})
	}
}

func TestMergeSecrets(t *testing.T) {
	tests := []struct {
		name      string
		raw       string
		builtin   map[string]config.SecretSpec
		wantAdded []string
		wantErr   bool
		check     func(t *testing.T, out []byte)
	}{
		{
			name:      "adds missing without clobbering existing or unknown fields",
			raw:       `{"schema":1,"extra":"keep","secrets":{"groq":{"keychain_service":"mine"}}}`,
			builtin:   map[string]config.SecretSpec{"groq": {Env: "GROQ_API_KEY"}, "openrouter": {Env: "OPENROUTER_API_KEY"}, "cerebras": {Env: "CEREBRAS_API_KEY"}},
			wantAdded: []string{"cerebras", "openrouter"},
			check: func(t *testing.T, out []byte) {
				var f struct {
					Extra   string                       `json:"extra"`
					Secrets map[string]map[string]string `json:"secrets"`
				}
				if err := json.Unmarshal(out, &f); err != nil {
					t.Fatal(err)
				}
				if f.Extra != "keep" {
					t.Fatalf("extra=%q", f.Extra)
				}
				if f.Secrets["groq"]["keychain_service"] != "mine" || f.Secrets["groq"]["env"] != "" {
					t.Fatalf("user groq overwritten: %+v", f.Secrets["groq"])
				}
				if f.Secrets["openrouter"]["env"] != "OPENROUTER_API_KEY" {
					t.Fatalf("openrouter=%+v", f.Secrets["openrouter"])
				}
				if f.Secrets["cerebras"]["env"] != "CEREBRAS_API_KEY" {
					t.Fatalf("cerebras=%+v", f.Secrets["cerebras"])
				}
			},
		},
		{
			name:      "empty builtin leaves input unchanged",
			raw:       `{"schema":1,"providers":[]}`,
			builtin:   nil,
			wantAdded: nil,
			check: func(t *testing.T, out []byte) {
				if string(out) != `{"schema":1,"providers":[]}` {
					t.Fatalf("changed: %s", out)
				}
			},
		},
		{
			name:      "all present leaves input unchanged",
			raw:       `{"schema":1,"secrets":{"groq":{"env":"CUSTOM"}}}`,
			builtin:   map[string]config.SecretSpec{"groq": {Env: "GROQ_API_KEY"}},
			wantAdded: nil,
			check: func(t *testing.T, out []byte) {
				if string(out) != `{"schema":1,"secrets":{"groq":{"env":"CUSTOM"}}}` {
					t.Fatalf("changed: %s", out)
				}
			},
		},
		{
			name:      "creates secrets map and schema when absent",
			raw:       `{"providers":[]}`,
			builtin:   map[string]config.SecretSpec{"openrouter": {Env: "OPENROUTER_API_KEY"}},
			wantAdded: []string{"openrouter"},
			check: func(t *testing.T, out []byte) {
				var f struct {
					Schema  int                          `json:"schema"`
					Secrets map[string]map[string]string `json:"secrets"`
				}
				if err := json.Unmarshal(out, &f); err != nil {
					t.Fatal(err)
				}
				if f.Schema != 1 || f.Secrets["openrouter"]["env"] != "OPENROUTER_API_KEY" {
					t.Fatalf("got schema=%d secrets=%+v", f.Schema, f.Secrets)
				}
			},
		},
		{
			name:      "handles null secrets field",
			raw:       `{"schema":1,"secrets":null}`,
			builtin:   map[string]config.SecretSpec{"groq": {Env: "GROQ_API_KEY"}},
			wantAdded: []string{"groq"},
			check: func(t *testing.T, out []byte) {
				var f struct {
					Secrets map[string]map[string]string `json:"secrets"`
				}
				if err := json.Unmarshal(out, &f); err != nil {
					t.Fatal(err)
				}
				if f.Secrets["groq"]["env"] != "GROQ_API_KEY" {
					t.Fatalf("secrets=%+v", f.Secrets)
				}
			},
		},
		{
			name:    "invalid json returns error",
			raw:     `{not json`,
			builtin: map[string]config.SecretSpec{"groq": {Env: "GROQ_API_KEY"}},
			wantErr: true,
		},
		{
			name:    "non-object json returns error",
			raw:     `null`,
			builtin: map[string]config.SecretSpec{"groq": {Env: "GROQ_API_KEY"}},
			wantErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			out, added, err := mergeSecrets([]byte(tc.raw), tc.builtin)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error, got nil")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !reflect.DeepEqual(added, tc.wantAdded) {
				t.Fatalf("added=%v want=%v", added, tc.wantAdded)
			}
			if tc.check != nil {
				tc.check(t, out)
			}
		})
	}
}
