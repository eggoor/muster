package main

import (
	"strings"
	"testing"

	"github.com/eggoor/muster/internal/config"
)

func TestConvert_Filtering(t *testing.T) {
	tests := []struct {
		name string
		p    awesomeProvider
		keep bool
	}{
		{
			name: "keeps matching llm openai compatible with base_url",
			p:    awesomeProvider{ID: "ok", Name: "OK", Cat: "llm", Tier: "permanent", BaseURL: "https://x.test/v1", OpenAICompatible: true, Free: "free"},
			keep: true,
		},
		{name: "drops non-llm", p: awesomeProvider{ID: "a", Name: "A", Cat: "coding", Tier: "permanent", BaseURL: "https://x.test/v1", OpenAICompatible: true, Free: "free"}},
		{name: "drops not openai compatible", p: awesomeProvider{ID: "b", Name: "B", Cat: "llm", Tier: "permanent", BaseURL: "https://x.test/v1", OpenAICompatible: false, Free: "free"}},
		{name: "drops empty base_url", p: awesomeProvider{ID: "c", Name: "C", Cat: "llm", Tier: "permanent", BaseURL: "", OpenAICompatible: true, Free: "free"}},
		{name: "drops whitespace base_url", p: awesomeProvider{ID: "d", Name: "D", Cat: "llm", Tier: "permanent", BaseURL: "   ", OpenAICompatible: true, Free: "free"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, warnings := convert([]awesomeProvider{tt.p}, nil)
			if len(warnings) != 0 {
				t.Fatalf("unexpected warnings: %v", warnings)
			}
			if tt.keep {
				if len(got.Providers) != 1 || got.Providers[0].ID != tt.p.ID {
					t.Fatalf("expected provider kept, got %+v", got.Providers)
				}
			} else {
				if len(got.Providers) != 0 {
					t.Fatalf("expected provider dropped, got %+v", got.Providers)
				}
			}
		})
	}
}

func TestConvert_InvalidID(t *testing.T) {
	ps := []awesomeProvider{
		{ID: "Bad!", Name: "Bad", Cat: "llm", Tier: "permanent", BaseURL: "https://x.test/v1", OpenAICompatible: true, Free: "free"},
		{ID: "good", Name: "Good", Cat: "llm", Tier: "permanent", BaseURL: "https://x.test/v1", OpenAICompatible: true, Free: "free"},
	}
	got, warnings := convert(ps, nil)
	if len(got.Providers) != 1 || got.Providers[0].ID != "good" {
		t.Fatalf("providers = %+v", got.Providers)
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], "Bad!") {
		t.Fatalf("warnings = %v", warnings)
	}
}

func TestConvert_TierOrderCost(t *testing.T) {
	tests := []struct {
		tier      string
		wantOrder int
		wantCost  string
	}{
		{tier: "permanent", wantOrder: 200, wantCost: "free"},
		{tier: "renewable", wantOrder: 300, wantCost: "free"},
		{tier: "trial", wantOrder: 400, wantCost: "paid"},
		{tier: "lifetime-deal", wantOrder: 400, wantCost: "paid"},
	}
	for _, tt := range tests {
		t.Run(tt.tier, func(t *testing.T) {
			got, _ := convert([]awesomeProvider{{
				ID: "p", Name: "P", Cat: "llm", Tier: tt.tier,
				BaseURL: "https://x.test/v1", OpenAICompatible: true, Free: "free",
			}}, nil)
			if len(got.Providers) != 1 {
				t.Fatalf("len=%d", len(got.Providers))
			}
			p := got.Providers[0]
			if p.Order != tt.wantOrder {
				t.Fatalf("order=%d want %d", p.Order, tt.wantOrder)
			}
			if p.Cost != tt.wantCost {
				t.Fatalf("cost=%q want %q", p.Cost, tt.wantCost)
			}
		})
	}
}

func TestConvert_DataPolicy(t *testing.T) {
	tests := []struct {
		name   string
		free   string
		limits string
		want   string
	}{
		// "trains" examples from spec
		{name: "used to improve", free: "Free tier", limits: "content used to improve Google products", want: "trains"},
		{name: "log and train on prompts", free: "Free", limits: "providers that log and train on prompts", want: "trains"},
		{name: "stores and uses them for training", free: "Free", limits: "stores inputs and outputs and uses them for training", want: "trains"},
		{name: "opt-in data sharing required", free: "Opt-in data sharing required", limits: "", want: "trains"},

		// "may-log" examples from spec
		{name: "prompts and responses logged for research", free: "Free", limits: "prompts and responses logged for research", want: "may-log"},
		{name: "content and logs retained", free: "Free", limits: "content and logs retained", want: "may-log"},
		{name: "usage data collected", free: "Free", limits: "usage data collected", want: "may-log"},

		// must stay "unknown" per spec
		{name: "priced at $0.00 for prefill sample and train", free: "Free", limits: "priced at $0.00 for prefill, sample and train", want: "unknown"},
		{name: "login required is not log", free: "Free tier, login required", limits: "rate limited", want: "unknown"},
		{name: "cached input storage is not log", free: "Free", limits: "cached input storage", want: "unknown"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, _ := convert([]awesomeProvider{{
				ID: "p", Name: "P", Cat: "llm", Tier: "permanent",
				BaseURL: "https://x.test/v1", OpenAICompatible: true,
				Free: tt.free, Limits: tt.limits,
			}}, nil)
			if got.Providers[0].DataPolicy != tt.want {
				t.Fatalf("data_policy=%q want %q", got.Providers[0].DataPolicy, tt.want)
			}
		})
	}
}

func TestConvert_ModelSelection(t *testing.T) {
	provider := awesomeProvider{
		ID: "someprov", Name: "SomeProv", Cat: "llm", Tier: "permanent",
		BaseURL: "https://someprov.test/v1", OpenAICompatible: true, Free: "free",
	}
	tests := []struct {
		name   string
		models []awesomeModel
		want   string
	}{
		{
			name: "smallest $0 endpoint",
			models: []awesomeModel{
				{Provider: "someprov", Model: "z-model:free", How: "$0 endpoint"},
				{Provider: "someprov", Model: "a-model:free", How: "$0 endpoint"},
				{Provider: "someprov", Model: "m-model:free", How: "free tier"},
			},
			want: "a-model:free",
		},
		{
			name: "free tier counts",
			models: []awesomeModel{
				{Provider: "someprov", Model: "b-model", How: "free tier"},
				{Provider: "someprov", Model: "a-model", How: "one-time promo credit"},
			},
			want: "b-model",
		},
		{
			name: "auto when only credit rows exist",
			models: []awesomeModel{
				{Provider: "someprov", Model: "credit-model", How: "one-time promo credit"},
				{Provider: "someprov", Model: "pollen-model", How: "daily free pollen"},
			},
			want: "auto",
		},
		{
			name:   "auto when no models",
			models: nil,
			want:   "auto",
		},
		{
			name: "ignores other providers",
			models: []awesomeModel{
				{Provider: "other", Model: "a-model:free", How: "$0 endpoint"},
			},
			want: "auto",
		},
		{
			name: "modelpick picks router id among candidates",
			models: []awesomeModel{
				{Provider: "someprov", Model: "a-model:free", How: "$0 endpoint"},
				{Provider: "someprov", Model: "someprov/free", How: "$0 endpoint"},
			},
			want: "someprov/free",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, _ := convert([]awesomeProvider{provider}, tt.models)
			if got.Providers[0].API.Model != tt.want {
				t.Fatalf("model=%q want %q", got.Providers[0].API.Model, tt.want)
			}
		})
	}
}

func TestConvert_RecommendedModels(t *testing.T) {
	// Recommended models override models.json rows.
	ms := []awesomeModel{
		{Provider: "openrouter", Model: "z-model:free", How: "$0 endpoint"},
		{Provider: "groq", Model: "llama-3", How: "$0 endpoint"},
		{Provider: "nvidia-nim", Model: "other", How: "$0 endpoint"},
	}
	tests := []struct {
		provider string
		want     string
	}{
		{provider: "openrouter", want: "openrouter/free"},
		{provider: "kilo-gateway", want: "kilo-auto/free"},
		{provider: "groq", want: "openai/gpt-oss-120b"},
		{provider: "nvidia-nim", want: "qwen/qwen4-35b-a3b"},
		{provider: "google-ai-studio", want: "gemini-3.8-flash"},
	}
	for _, tt := range tests {
		t.Run(tt.provider, func(t *testing.T) {
			got, _ := convert([]awesomeProvider{{
				ID: tt.provider, Name: "P", Cat: "llm", Tier: "permanent",
				BaseURL: "https://x.test/v1", OpenAICompatible: true, Free: "free",
			}}, ms)
			if len(got.Providers) != 1 {
				t.Fatalf("len=%d", len(got.Providers))
			}
			if got.Providers[0].API.Model != tt.want {
				t.Fatalf("model=%q want %q", got.Providers[0].API.Model, tt.want)
			}
		})
	}
}

func TestConvert_ModelPickUsedForNonRecommended(t *testing.T) {
	provider := awesomeProvider{
		ID: "someprov", Name: "Some", Cat: "llm", Tier: "permanent",
		BaseURL: "https://x.test/v1", OpenAICompatible: true, Free: "free",
	}
	ms := []awesomeModel{
		{Provider: "someprov", Model: "a-model:free", How: "$0 endpoint"},
		{Provider: "someprov", Model: "someprov/free", How: "$0 endpoint"},
	}
	got, _ := convert([]awesomeProvider{provider}, ms)
	if len(got.Providers) != 1 {
		t.Fatalf("len=%d", len(got.Providers))
	}
	if got.Providers[0].API.Model != "someprov/free" {
		t.Fatalf("model=%q want %q", got.Providers[0].API.Model, "someprov/free")
	}
}

func TestConvert_NormalizationAndShape(t *testing.T) {
	ps := []awesomeProvider{
		{ID: "zeta", Name: "Zeta", Cat: "llm", Tier: "renewable", BaseURL: "https://z.test/v1/", OpenAICompatible: true, Free: "Z free", Limits: "Z limits"},
		{ID: "alpha", Name: "Alpha", Cat: "llm", Tier: "permanent", BaseURL: "https://a.test/v1", OpenAICompatible: true, Free: "A free", Limits: "A limits"},
	}
	ms := []awesomeModel{{Provider: "alpha", Model: "m1", How: "$0 endpoint"}}
	got, warnings := convert(ps, ms)
	if len(warnings) != 0 {
		t.Fatalf("warnings: %v", warnings)
	}
	if got.Schema != 1 {
		t.Fatalf("schema=%d", got.Schema)
	}
	if got.Secrets != nil {
		t.Fatalf("secrets should be nil/empty: %+v", got.Secrets)
	}
	if len(got.Providers) != 2 {
		t.Fatalf("len=%d", len(got.Providers))
	}
	if got.Providers[0].ID != "alpha" || got.Providers[1].ID != "zeta" {
		t.Fatalf("not sorted by id: %s, %s", got.Providers[0].ID, got.Providers[1].ID)
	}

	a := got.Providers[0]
	if a.Kind != "api" {
		t.Fatalf("kind=%q", a.Kind)
	}
	if a.Description != "Alpha: A free" {
		t.Fatalf("description=%q", a.Description)
	}
	if len(a.Capabilities) != 2 || a.Capabilities[0] != "text" || a.Capabilities[1] != "review" {
		t.Fatalf("capabilities=%v", a.Capabilities)
	}
	if a.API == nil || a.API.BaseURL != "https://a.test/v1" {
		t.Fatalf("base_url=%+v", a.API)
	}
	if a.API.Model != "m1" || a.API.Secret != "alpha" {
		t.Fatalf("api=%+v", a.API)
	}
	// Other fields must be empty/zero so defaults apply.
	if a.Strength != 0 || a.Timeout != "" || a.MaxPromptBytes != 0 || len(a.Requires) != 0 || len(a.Command) != 0 || len(a.Env) != 0 || a.Stdin != "" || a.Model != "" {
		t.Fatalf("unexpected non-empty fields: %+v", a)
	}
	if a.API.MaxOutputTokens != 0 || a.API.Temperature != nil || a.API.System != "" {
		t.Fatalf("unexpected api fields: %+v", a.API)
	}

	z := got.Providers[1]
	if z.API.BaseURL != "https://z.test/v1" {
		t.Fatalf("trailing slash not removed: %q", z.API.BaseURL)
	}
	if z.API.Model != "auto" {
		t.Fatalf("model=%q", z.API.Model)
	}
}

func TestConvert_PlaceholderURLSkipped(t *testing.T) {
	ps := []awesomeProvider{
		{ID: "cf", Name: "Cloudflare", Cat: "llm", Tier: "permanent", BaseURL: "https://api.cloudflare.com/client/v4/accounts/{account_id}/ai/v1", OpenAICompatible: true, Free: "free"},
		{ID: "ok", Name: "OK", Cat: "llm", Tier: "permanent", BaseURL: "https://x.test/v1", OpenAICompatible: true, Free: "free"},
	}
	got, warnings := convert(ps, nil)
	if len(got.Providers) != 1 || got.Providers[0].ID != "ok" {
		t.Fatalf("providers=%+v", got.Providers)
	}
	if len(warnings) != 1 {
		t.Fatalf("warnings=%v", warnings)
	}
	w := warnings[0]
	if !strings.Contains(w, "cf") {
		t.Fatalf("warning should name id: %q", w)
	}
	if !strings.Contains(w, "account-specific") {
		t.Fatalf("warning should mention account-specific value: %q", w)
	}
}

func TestConvert_DuplicateIDs(t *testing.T) {
	tests := []struct {
		name       string
		providers  []awesomeProvider
		wantIDs    []string
		wantWarn   string
		wantNoWarn bool
	}{
		{
			name: "identical duplicate dropped",
			providers: []awesomeProvider{
				{ID: "p", Name: "P", Cat: "llm", Tier: "permanent", BaseURL: "https://x.test/v1", OpenAICompatible: true, Free: "free"},
				{ID: "p", Name: "P", Cat: "llm", Tier: "permanent", BaseURL: "https://x.test/v1", OpenAICompatible: true, Free: "free"},
			},
			wantIDs:  []string{"p"},
			wantWarn: "duplicate entry",
		},
		{
			name: "same id different base_url and tier gets suffix; permanent keeps id",
			providers: []awesomeProvider{
				{ID: "siliconflow", Name: "SiliconFlow CN", Cat: "llm", Tier: "permanent", BaseURL: "https://api.siliconflow.cn/v1", OpenAICompatible: true, Free: "free"},
				{ID: "siliconflow", Name: "SiliconFlow COM", Cat: "llm", Tier: "trial", BaseURL: "https://api.siliconflow.com/v1", OpenAICompatible: true, Free: "trial"},
			},
			wantIDs:    []string{"siliconflow", "siliconflow-trial"},
			wantNoWarn: true,
		},
		{
			name: "best tier wins regardless of input order; tie keeps first in input order",
			providers: []awesomeProvider{
				{ID: "p", Name: "P trial", Cat: "llm", Tier: "trial", BaseURL: "https://trial.test/v1", OpenAICompatible: true, Free: "trial"},
				{ID: "p", Name: "P permanent 1", Cat: "llm", Tier: "permanent", BaseURL: "https://p1.test/v1", OpenAICompatible: true, Free: "free1"},
				{ID: "p", Name: "P permanent 2", Cat: "llm", Tier: "permanent", BaseURL: "https://p2.test/v1", OpenAICompatible: true, Free: "free2"},
			},
			wantIDs: []string{"p", "p-permanent", "p-trial"},
		},
		{
			name: "suffix collision is skipped with warning",
			providers: []awesomeProvider{
				{ID: "p", Name: "P perm", Cat: "llm", Tier: "permanent", BaseURL: "https://a.test/v1", OpenAICompatible: true, Free: "free"},
				{ID: "p", Name: "P trial 1", Cat: "llm", Tier: "trial", BaseURL: "https://b.test/v1", OpenAICompatible: true, Free: "trial1"},
				{ID: "p", Name: "P trial 2", Cat: "llm", Tier: "trial", BaseURL: "https://c.test/v1", OpenAICompatible: true, Free: "trial2"},
			},
			wantIDs:  []string{"p", "p-trial"},
			wantWarn: "already taken",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, warnings := convert(tt.providers, nil)
			ids := make([]string, 0, len(got.Providers))
			for _, p := range got.Providers {
				ids = append(ids, p.ID)
			}
			if strings.Join(ids, ",") != strings.Join(tt.wantIDs, ",") {
				t.Fatalf("ids=%v want %v warnings=%v", ids, tt.wantIDs, warnings)
			}
			if tt.wantNoWarn && len(warnings) != 0 {
				t.Fatalf("unexpected warnings: %v", warnings)
			}
			if tt.wantWarn != "" {
				found := false
				for _, w := range warnings {
					if strings.Contains(w, tt.wantWarn) {
						found = true
						break
					}
				}
				if !found {
					t.Fatalf("warnings=%v want substring %q", warnings, tt.wantWarn)
				}
			}
		})
	}
}

func TestConvert_DuplicateIDs_Properties(t *testing.T) {
	// same id with permanent .cn and trial .com URLs -> "siliconflow" (permanent) and "siliconflow-trial"
	ps := []awesomeProvider{
		{ID: "siliconflow", Name: "SiliconFlow CN", Cat: "llm", Tier: "permanent", BaseURL: "https://api.siliconflow.cn/v1", OpenAICompatible: true, Free: "free cn"},
		{ID: "siliconflow", Name: "SiliconFlow COM", Cat: "llm", Tier: "trial", BaseURL: "https://api.siliconflow.com/v1", OpenAICompatible: true, Free: "trial com"},
	}
	got, warnings := convert(ps, nil)
	if len(warnings) != 0 {
		t.Fatalf("warnings=%v", warnings)
	}
	if len(got.Providers) != 2 {
		t.Fatalf("len=%d", len(got.Providers))
	}
	byID := map[string]struct {
		baseURL string
		order   int
		cost    string
		secret  string
	}{}
	for _, p := range got.Providers {
		byID[p.ID] = struct {
			baseURL string
			order   int
			cost    string
			secret  string
		}{baseURL: p.API.BaseURL, order: p.Order, cost: p.Cost, secret: p.API.Secret}
	}
	p, ok := byID["siliconflow"]
	if !ok {
		t.Fatalf("missing siliconflow: %+v", got.Providers)
	}
	if p.baseURL != "https://api.siliconflow.cn/v1" || p.order != 200 || p.cost != "free" || p.secret != "siliconflow" {
		t.Fatalf("siliconflow=%+v", p)
	}
	trial, ok := byID["siliconflow-trial"]
	if !ok {
		t.Fatalf("missing siliconflow-trial: %+v", got.Providers)
	}
	if trial.baseURL != "https://api.siliconflow.com/v1" || trial.order != 400 || trial.cost != "paid" || trial.secret != "siliconflow-trial" {
		t.Fatalf("siliconflow-trial=%+v", trial)
	}
}

func TestConvert_FinalIDsUnique(t *testing.T) {
	ps := []awesomeProvider{
		{ID: "dup", Name: "Dup1", Cat: "llm", Tier: "permanent", BaseURL: "https://a.test/v1", OpenAICompatible: true, Free: "free"},
		{ID: "dup", Name: "Dup2", Cat: "llm", Tier: "permanent", BaseURL: "https://a.test/v1", OpenAICompatible: true, Free: "free"},
		{ID: "dup", Name: "Dup3", Cat: "llm", Tier: "trial", BaseURL: "https://b.test/v1", OpenAICompatible: true, Free: "trial"},
		{ID: "dup", Name: "Dup4", Cat: "llm", Tier: "trial", BaseURL: "https://c.test/v1", OpenAICompatible: true, Free: "trial2"},
		{ID: "other", Name: "Other", Cat: "llm", Tier: "renewable", BaseURL: "https://o.test/v1", OpenAICompatible: true, Free: "free"},
		{ID: "cf", Name: "CF", Cat: "llm", Tier: "permanent", BaseURL: "https://api.cloudflare.com/client/v4/accounts/{account_id}/ai/v1", OpenAICompatible: true, Free: "free"},
	}
	got, _ := convert(ps, nil)
	seen := map[string]bool{}
	for _, p := range got.Providers {
		if seen[p.ID] {
			t.Fatalf("duplicate id %q in %+v", p.ID, got.Providers)
		}
		seen[p.ID] = true
	}
}

func TestSecretFor(t *testing.T) {
	tests := []struct {
		free, limits string
		want         string
	}{
		{"9 open-source models free, no key, no wallet, no signup", "10 requests/minute", ""},
		{"Free community-run generation, usable anonymously with no account", "Queue-based; anonymous users get lower priority", ""},
		{"13 of 33 catalog models are priced at $0", "Anonymous access without an API key works", ""},
		{"Free plan with per-model limits", "Free plan limits are lower than Developer plan", "p"},
		{"Free models with 200 requests per day", "No credit card, no trial expiry", "p"},
	}
	for _, tt := range tests {
		t.Run(tt.free, func(t *testing.T) {
			if got := secretFor(awesomeProvider{Free: tt.free, Limits: tt.limits}, "p"); got != tt.want {
				t.Fatalf("secretFor = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestAddExtras(t *testing.T) {
	gen := config.File{Schema: 1, Providers: []config.Provider{{ID: "b"}, {ID: "d", Description: "generated"}}}
	got, warnings := addExtras(gen, []config.Provider{{ID: "c"}, {ID: "d", Description: "extra"}, {ID: "a"}})
	var ids []string
	for _, p := range got.Providers {
		ids = append(ids, p.ID)
	}
	if strings.Join(ids, ",") != "a,b,c,d" {
		t.Fatalf("ids=%v", ids)
	}
	if got.Providers[3].Description != "extra" {
		t.Fatalf("d not replaced: %+v", got.Providers[3])
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], `"d"`) {
		t.Fatalf("warnings=%v", warnings)
	}
}

func TestConvert_NonHTTPBaseURLSkipped(t *testing.T) {
	tests := []struct {
		name     string
		baseURL  string
		wantKeep bool
		wantURL  string
	}{
		{name: "not published dropped", baseURL: "not published", wantKeep: false},
		{name: "ftp scheme dropped", baseURL: "ftp://x.test/v1", wantKeep: false},
		{name: "missing scheme dropped", baseURL: "api.example.com/v1", wantKeep: false},
		{name: "http allowed", baseURL: "http://localhost:8080/v1/", wantKeep: true, wantURL: "http://localhost:8080/v1"},
		{name: "https with surrounding whitespace trimmed", baseURL: "  https://x.test/v1/  ", wantKeep: true, wantURL: "https://x.test/v1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ps := []awesomeProvider{
				{ID: "prov", Name: "Prov", Cat: "llm", Tier: "permanent", BaseURL: tt.baseURL, OpenAICompatible: true, Free: "free"},
			}
			got, warnings := convert(ps, nil)
			if tt.wantKeep {
				if len(warnings) != 0 {
					t.Fatalf("unexpected warnings: %v", warnings)
				}
				if len(got.Providers) != 1 || got.Providers[0].API.BaseURL != tt.wantURL {
					t.Fatalf("providers=%+v, want base_url %q", got.Providers, tt.wantURL)
				}
			} else {
				if len(got.Providers) != 0 {
					t.Fatalf("expected provider dropped, got %+v", got.Providers)
				}
				if len(warnings) != 1 || !strings.Contains(warnings[0], "prov") || !strings.Contains(warnings[0], "http(s)") {
					t.Fatalf("warnings=%v, want warning naming prov and http(s)", warnings)
				}
			}
		})
	}
}

func TestConvert_KeysURL(t *testing.T) {
	tests := []struct {
		name string
		ps   []awesomeProvider
		want map[string]string
	}{
		{
			name: "prefers recommendedKeyURLs over p.URL",
			ps: []awesomeProvider{
				{ID: "openrouter", Name: "OpenRouter", Cat: "llm", Tier: "permanent", URL: "https://example.com/landing", BaseURL: "https://openrouter.ai/api/v1", OpenAICompatible: true, Free: "free"},
			},
			want: map[string]string{"openrouter": recommendedKeyURLs["openrouter"]},
		},
		{
			name: "uses suffixed id entry over base id for siliconflow-trial",
			ps: []awesomeProvider{
				{ID: "siliconflow", Name: "SiliconFlow CN", Cat: "llm", Tier: "permanent", URL: "https://siliconflow.cn", BaseURL: "https://api.siliconflow.cn/v1", OpenAICompatible: true, Free: "free"},
				{ID: "siliconflow", Name: "SiliconFlow COM", Cat: "llm", Tier: "trial", URL: "https://siliconflow.com", BaseURL: "https://api.siliconflow.com/v1", OpenAICompatible: true, Free: "trial"},
			},
			want: map[string]string{
				"siliconflow":       recommendedKeyURLs["siliconflow"],
				"siliconflow-trial": recommendedKeyURLs["siliconflow-trial"],
			},
		},
		{
			name: "falls back to valid p.URL trimmed",
			ps: []awesomeProvider{
				{ID: "custom", Name: "Custom", Cat: "llm", Tier: "permanent", URL: "  https://custom.test/keys  ", BaseURL: "https://custom.test/v1", OpenAICompatible: true, Free: "free"},
			},
			want: map[string]string{"custom": "https://custom.test/keys"},
		},
		{
			name: "ignores invalid p.URL",
			ps: []awesomeProvider{
				{ID: "custom-bad", Name: "Custom", Cat: "llm", Tier: "permanent", URL: "not a url", BaseURL: "https://custom.test/v1", OpenAICompatible: true, Free: "free"},
				{ID: "custom-ftp", Name: "Custom", Cat: "llm", Tier: "permanent", URL: "ftp://custom.test/keys", BaseURL: "https://custom2.test/v1", OpenAICompatible: true, Free: "free"},
			},
			want: map[string]string{"custom-bad": "", "custom-ftp": ""},
		},
		{
			name: "omits keys_url for keyless providers even with recommended or valid URL",
			ps: []awesomeProvider{
				{ID: "openrouter", Name: "OpenRouter", Cat: "llm", Tier: "permanent", URL: "https://openrouter.ai", BaseURL: "https://openrouter.ai/api/v1", OpenAICompatible: true, Free: "free, no api key"},
				{ID: "anon", Name: "Anon", Cat: "llm", Tier: "permanent", URL: "https://anon.test", BaseURL: "https://anon.test/v1", OpenAICompatible: true, Free: "anonymous access"},
			},
			want: map[string]string{"openrouter": "", "anon": ""},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, _ := convert(tt.ps, nil)
			if len(got.Providers) != len(tt.want) {
				t.Fatalf("len(providers)=%d want %d: %+v", len(got.Providers), len(tt.want), got.Providers)
			}
			for _, p := range got.Providers {
				wantURL := tt.want[p.ID]
				if p.API.KeysURL != wantURL {
					t.Errorf("%s: keys_url=%q want %q", p.ID, p.API.KeysURL, wantURL)
				}
			}
		})
	}
}

func TestConvert_Secrets(t *testing.T) {
	tests := []struct {
		name string
		ps   []awesomeProvider
		want map[string]config.SecretSpec
	}{
		{
			name: "populates known env vars for kept keyed providers only",
			ps: []awesomeProvider{
				{ID: "openrouter", Name: "OpenRouter", Cat: "llm", Tier: "permanent", BaseURL: "https://openrouter.ai/api/v1", OpenAICompatible: true, Free: "free"},
				{ID: "google-ai-studio", Name: "Google", Cat: "llm", Tier: "permanent", BaseURL: "https://generativelanguage.googleapis.com/v1beta/openai", OpenAICompatible: true, Free: "free"},
				{ID: "groq", Name: "Groq Dropped", Cat: "llm", Tier: "permanent", BaseURL: "not published", OpenAICompatible: true, Free: "free"},
				{ID: "cerebras", Name: "Cerebras Keyless", Cat: "llm", Tier: "permanent", BaseURL: "https://api.cerebras.ai/v1", OpenAICompatible: true, Free: "free, no key required"},
				{ID: "unknown-prov", Name: "Unknown", Cat: "llm", Tier: "permanent", BaseURL: "https://unknown.test/v1", OpenAICompatible: true, Free: "free"},
			},
			want: map[string]config.SecretSpec{
				"openrouter":       {Env: "OPENROUTER_API_KEY"},
				"google-ai-studio": {Env: "GEMINI_API_KEY"},
			},
		},
		{
			name: "nil secrets when no emitted provider matches knownEnvVars",
			ps: []awesomeProvider{
				{ID: "unknown-prov", Name: "Unknown", Cat: "llm", Tier: "permanent", BaseURL: "https://unknown.test/v1", OpenAICompatible: true, Free: "free"},
				{ID: "groq", Name: "Groq Keyless", Cat: "llm", Tier: "permanent", BaseURL: "https://api.groq.com/openai/v1", OpenAICompatible: true, Free: "no api key"},
			},
			want: nil,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, _ := convert(tt.ps, nil)
			if tt.want == nil {
				if got.Secrets != nil {
					t.Fatalf("secrets=%+v, want nil", got.Secrets)
				}
				return
			}
			if len(got.Secrets) != len(tt.want) {
				t.Fatalf("secrets=%+v, want %+v", got.Secrets, tt.want)
			}
			for k, wantSpec := range tt.want {
				if gotSpec, ok := got.Secrets[k]; !ok || gotSpec != wantSpec {
					t.Errorf("secrets[%q]=%+v (ok=%v), want %+v", k, gotSpec, ok, wantSpec)
				}
			}
		})
	}
}
