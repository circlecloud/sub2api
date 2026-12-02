package repository

import (
	"context"
	"encoding/json"
	"testing"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/DATA-DOG/go-sqlmock"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestSIWCLockedAccountEditPreservesLatestManagedCatalog(t *testing.T) {
	for _, scenario := range []string{"empty form", "old form", "injected form", "database has no catalog"} {
		t.Run(scenario, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			require.NoError(t, err)
			t.Cleanup(func() { _ = db.Close() })
			client := dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, db)))
			t.Cleanup(func() { _ = client.Close() })
			credentials := map[string]any{"oauth_flow": "siwc", "access_token": "synthetic-access"}
			credentialJSON, err := json.Marshal(credentials)
			require.NoError(t, err)
			databaseExtra := map[string]any{service.OpenAISiwcModelCatalogExtraKey: map[string]any{"models": []any{"latest-model"}, "synced_at": "latest"}, service.OpenAISiwcModelCatalogRevisionExtraKey: float64(17)}
			if scenario == "database has no catalog" {
				databaseExtra = map[string]any{}
			}
			databaseJSON, err := json.Marshal(databaseExtra)
			require.NoError(t, err)
			form := map[string]any{"note": "edited"}
			if scenario != "empty form" {
				form[service.OpenAISiwcModelCatalogExtraKey] = map[string]any{"models": []any{"injected-model"}, "synced_at": "future"}
				form[service.OpenAISiwcModelCatalogRevisionExtraKey] = float64(999)
			}
			mock.ExpectQuery(`(?s)SELECT.*FOR NO KEY UPDATE`).WithArgs(int64(41), service.PlatformOpenAI, service.AccountTypeOAuth, string(credentialJSON), nil).
				WillReturnRows(sqlmock.NewRows([]string{"identity", "ollama_identity", "proxy_identity", "enabled", "rate_enabled", "snapshot", "ollama_session", "ollama_auto", "ollama_snapshot", "opencode_identity", "opencode_auto", "opencode_snapshot", "grok_models", "model_metadata", "group_enabled", "extra"}).AddRow(true, false, true, nil, nil, nil, nil, nil, nil, false, nil, nil, nil, nil, nil, databaseJSON))
			got, err := lockAndMergeAccountProbeExtra(context.Background(), client, &service.Account{ID: 41, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, Credentials: credentials, Extra: form}, service.AccountBillingSettingsUpdate{})
			require.NoError(t, err)
			require.Equal(t, "edited", got["note"])
			for _, key := range []string{service.OpenAISiwcModelCatalogExtraKey, service.OpenAISiwcModelCatalogRevisionExtraKey} {
				if value, exists := databaseExtra[key]; exists {
					require.Equal(t, value, got[key])
				} else {
					require.NotContains(t, got, key)
				}
			}
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}
