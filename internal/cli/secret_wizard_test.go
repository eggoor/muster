package cli

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/eggoor/muster/internal/config"
	"github.com/eggoor/muster/internal/secret"
)

func TestSecretWizard(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/models" {
			t.Fatalf("path=%s", r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer test-key" {
			t.Errorf("authorization=%q", got)
		}
		_, _ = w.Write([]byte(`{"data":[{"id":"model-a"}]}`))
	}))
	defer srv.Close()
	root := t.TempDir()
	configDir, stateDir := filepath.Join(root, "config"), filepath.Join(root, "state")
	writeProviders(t, configDir, config.File{Schema: 1, Providers: []config.Provider{
		{ID: "b-paid", Kind: "api", Description: "Paid provider", Cost: "paid", Order: 1, API: &config.APISpec{BaseURL: srv.URL, Model: "model-a", Secret: "paid", KeysURL: "https://example.invalid/paid"}},
		{ID: "a-free", Kind: "api", Description: "Free provider", Cost: "free", DataPolicy: "no-training", Order: 2, API: &config.APISpec{BaseURL: srv.URL, Model: "model-a", Secret: "free", KeysURL: "https://example.invalid/free"}},
		{ID: "c-free", Kind: "api", Cost: "free", Order: 3, API: &config.APISpec{BaseURL: srv.URL, Model: "model-a", Secret: "later"}},
	}, Secrets: map[string]config.SecretSpec{}})
	store := &fakeSecretStore{}
	d := baseDeps(time.Now())
	d.newSecret = func(map[string]config.SecretSpec, string, func(string) string) secret.Store { return store }
	opened := ""
	d.openURL = func(url string) error { opened = url; return nil }
	withDeps(t, d)
	args := []string{"--config-dir", configDir, "--state-dir", stateDir, "secret", "wizard", "--free-only"}
	code, out, errOut := runCLIWithInput(t, "o\ntest-key\ns\n", args...)
	if code != exitOK {
		t.Fatalf("exit=%d out=%q err=%q", code, out, errOut)
	}
	if opened != "https://example.invalid/free" {
		t.Fatalf("opened=%q", opened)
	}
	if store.values["free"] != "test-key" {
		t.Fatalf("stored key not found")
	}
	if !strings.Contains(errOut, "a-free: stored and verified") || !strings.Contains(errOut, "c-free") {
		t.Fatalf("err=%q", errOut)
	}
	if strings.Contains(out+errOut, "test-key") {
		t.Fatalf("secret value leaked: out=%q err=%q", out, errOut)
	}
}

func TestSecretWizardDisablePersists(t *testing.T) {
	root := t.TempDir()
	configDir, stateDir := filepath.Join(root, "config"), filepath.Join(root, "state")
	writeProviders(t, configDir, config.File{Schema: 1, Providers: []config.Provider{{ID: "alpha", Kind: "api", Cost: "free", API: &config.APISpec{BaseURL: "http://127.0.0.1", Model: "m", Secret: "alpha"}}}})
	d := baseDeps(time.Now())
	d.newSecret = func(map[string]config.SecretSpec, string, func(string) string) secret.Store {
		return &fakeSecretStore{}
	}
	d.openURL = func(string) error { return nil }
	withDeps(t, d)
	args := []string{"--config-dir", configDir, "--state-dir", stateDir, "secret", "wizard", "--no-browser"}
	if code, _, errOut := runCLIWithInput(t, "d\n", args...); code != exitOK {
		t.Fatalf("exit=%d err=%q", code, errOut)
	}
	if code, out, errOut := runCLIWithInput(t, "", args...); code != exitOK || strings.Contains(errOut, "alpha —") {
		t.Fatalf("exit=%d out=%q err=%q", code, out, errOut)
	}
	if _, err := os.Stat(filepath.Join(stateDir, "secret-wizard-disabled.json")); err != nil {
		t.Fatal(err)
	}
}

func TestProviderTierFallback(t *testing.T) {
	tests := []struct {
		name string
		p    config.Provider
		want string
	}{
		{name: "explicit tier", p: config.Provider{Tier: "trial", Order: 200}, want: "trial"},
		{name: "permanent order", p: config.Provider{Order: 200}, want: "permanent"},
		{name: "renewable order", p: config.Provider{Order: 300}, want: "renewable"},
		{name: "trial order", p: config.Provider{Order: 400}, want: "trial"},
		{name: "unknown order", p: config.Provider{Order: 99}, want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := providerTier(tt.p); got != tt.want {
				t.Fatalf("providerTier()=%q want=%q", got, tt.want)
			}
		})
	}
}
