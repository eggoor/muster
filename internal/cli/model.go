package cli

import (
	"context"
	"fmt"
	"time"

	"github.com/eggoor/muster/internal/api"
	"github.com/eggoor/muster/internal/config"
	"github.com/eggoor/muster/internal/modelpick"
	"github.com/eggoor/muster/internal/state"
)

// autoModelMaxAge is how long a model picked for an "auto" provider is reused.
const autoModelMaxAge = 24 * time.Hour

// resolveModel returns the model to call for API provider p.
func resolveModel(ctx context.Context, client *api.Client, store *state.Store, p config.Provider, now time.Time) (string, error) {
	if p.API == nil {
		return "", fmt.Errorf("provider %s: missing api config", p.ID)
	}
	if p.API.Model != config.AutoModel {
		return p.API.Model, nil
	}
	if store != nil {
		snap, err := store.Snapshot()
		if err == nil {
			if model, ok := state.CachedModel(snap.Providers[p.ID], now, autoModelMaxAge); ok {
				return model, nil
			}
		}
	}
	ids, err := client.Models(ctx)
	if err != nil {
		return "", err
	}
	model, ok := modelpick.Pick(ids)
	if !ok {
		return "", fmt.Errorf("provider %s: no chat model in /models", p.ID)
	}
	if store != nil {
		_ = store.Update(func(f *state.File) error {
			f.SetModel(p.ID, model, now)
			return nil
		})
	}
	return model, nil
}
