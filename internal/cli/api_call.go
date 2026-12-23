package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/eggoor/muster/internal/api"
	"github.com/eggoor/muster/internal/config"
	"github.com/eggoor/muster/internal/limits"
	"github.com/eggoor/muster/internal/secret"
	"github.com/eggoor/muster/internal/state"
	"github.com/eggoor/muster/internal/version"
)

// defaultMaxOutputTokens applies when a provider sets no api.max_output_tokens.
const defaultMaxOutputTokens = 8192

// apiConn is an API provider that is ready for requests.
type apiConn struct {
	p      config.Provider
	client *api.Client
	model  string
}

// connectAPI finds the provider's key and settles which model to use.
func connectAPI(ctx context.Context, d deps, sec secret.Store, store *state.Store, p config.Provider) (apiConn, error) {
	if p.API == nil {
		return apiConn{}, fmt.Errorf("provider %s: missing api config", p.ID)
	}
	key := ""
	if p.API.Secret != "" {
		var err error
		if key, err = sec.Get(p.API.Secret); err != nil {
			return apiConn{}, fmt.Errorf("secret: %w", err)
		}
	}
	client := api.New(p.API.BaseURL, key, d.httpClient, "muster/"+version.Version)
	model, err := resolveModel(ctx, client, store, p, d.now().UTC())
	if err != nil {
		return apiConn{}, err
	}
	return apiConn{p: p, client: client, model: model}, nil
}

func (c apiConn) maxTokens() int {
	if c.p.API.MaxOutputTokens == 0 {
		return defaultMaxOutputTokens
	}
	return c.p.API.MaxOutputTokens
}

// chat sends a conversation. The provider's own system prompt, if it has one,
// comes before system.
func (c apiConn) chat(ctx context.Context, system string, conversation []api.Message) (api.Response, error) {
	return c.client.Chat(ctx, api.Request{
		Model:       c.model,
		System:      strings.TrimSpace(c.p.API.System + "\n\n" + system),
		Messages:    conversation,
		MaxTokens:   c.maxTokens(),
		Temperature: c.p.API.Temperature,
	})
}

// apiOutcome classifies a failed call. When an "auto" provider no longer has
// the model picked for it, the pick is forgotten.
func apiOutcome(d deps, store *state.Store, p config.Provider, err error) limits.Outcome {
	var he *api.HTTPError
	if !errors.As(err, &he) {
		return limits.Outcome{Kind: limits.KindOther, Reason: err.Error()}
	}
	gone := he.Status == 404 || (he.Status == 400 && strings.Contains(strings.ToLower(string(he.Body)), "model"))
	if gone && p.API.Model == config.AutoModel && store != nil {
		_ = store.Update(func(f *state.File) error {
			f.ClearModel(p.ID)
			return nil
		})
	}
	return limits.FromHTTP(he.Status, he.Header, he.Body, limits.Patterns{Limit: p.LimitPatterns, Login: p.LoginPatterns}, d.now().UTC())
}
