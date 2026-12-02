package repository

import (
	"context"
	"database/sql/driver"
	"encoding/json"
	"regexp"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestUpdateProxyPoolConfigWritesPoolConfigJSONB(t *testing.T) {
	t.Parallel()

	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherRegexp))
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	mock.ExpectExec(regexp.QuoteMeta(`
		UPDATE proxies
		SET pool_config = COALESCE(pool_config, '{}'::jsonb) || $2::jsonb
		WHERE id = $1 AND deleted_at IS NULL
	`)).
		WithArgs(int64(9), jsonConfigArg{t: t}).
		WillReturnResult(sqlmock.NewResult(0, 1))

	err = updateProxyPoolConfig(context.Background(), db, &service.Proxy{
		ID:                         9,
		Protocol:                   service.ProxyProtocolPool,
		PoolStrategy:               service.PoolStrategyRoundRobin,
		PoolEngine:                 service.PoolEngineNative,
		PoolHealthCheckURL:         "https://example.com/health",
		PoolCheckIntervalSeconds:   30,
		PoolFailThreshold:          2,
		PoolRecoverySeconds:        120,
		PoolSwitchOnStatus:         true,
		PoolAutoDisableOnFailure:   true,
		PoolSwitchStatusCodes:      []int{503, 502},
		PoolAllowSharedAccounts:    false,
		PoolAllowSharedAccountsSet: true,
	})
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestProxyPoolConfigFromJSONCompatibility(t *testing.T) {
	t.Parallel()

	cfg := proxyPoolConfigFromJSON([]byte(`{
		"pool_strategy":"random",
		"pool_engine":"native",
		"pool_health_check_url":"https://example.com/check",
		"pool_check_interval_seconds":15,
		"pool_fail_threshold":4,
		"pool_recovery_seconds":90,
		"pool_allow_direct":true,
		"allow_direct":true,
		"pool_switch_on_429":true,
		"pool_auto_disable_on_failure":true,
		"pool_switch_status_codes":[502,503],
		"account_ip_binding":{"allow_shared_accounts":false}
	}`))

	require.Equal(t, service.PoolStrategyRandom, cfg.Strategy)
	require.Equal(t, service.PoolEngineNative, cfg.Engine)
	require.Equal(t, "https://example.com/check", cfg.HealthCheckURL)
	require.Equal(t, 15, cfg.CheckIntervalSeconds)
	require.Equal(t, 4, cfg.FailThreshold)
	require.Equal(t, 90, cfg.RecoverySeconds)
	require.True(t, cfg.SwitchOnStatus)
	require.True(t, cfg.AutoDisableOnFailure)
	require.Equal(t, []int{502, 503}, cfg.SwitchStatusCodes)
	require.NotNil(t, cfg.AccountIPBinding)
	require.False(t, cfg.AccountIPBinding.AllowSharedAccounts)

	cfg = proxyPoolConfigFromJSON([]byte(`{"switch_on_429":true}`))
	require.True(t, cfg.SwitchOnStatus)
}

type jsonConfigArg struct {
	t *testing.T
}

func (a jsonConfigArg) Match(v driver.Value) bool {
	s, ok := v.(string)
	if !ok {
		return false
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(s), &payload); err != nil {
		return false
	}
	require.NotContains(a.t, payload, "pool_switch_on_429")
	require.NotContains(a.t, payload, "switch_on_429")
	require.NotContains(a.t, payload, "pool_allow_direct")
	require.NotContains(a.t, payload, "allow_direct")
	require.Equal(a.t, service.PoolStrategyRoundRobin, payload["pool_strategy"])
	require.Equal(a.t, service.PoolEngineNative, payload["pool_engine"])
	require.Equal(a.t, "https://example.com/health", payload["pool_health_check_url"])
	require.Equal(a.t, float64(30), payload["pool_check_interval_seconds"])
	require.Equal(a.t, float64(2), payload["pool_fail_threshold"])
	require.Equal(a.t, float64(120), payload["pool_recovery_seconds"])
	require.Equal(a.t, true, payload["pool_switch_on_status"])
	require.Equal(a.t, true, payload["pool_auto_disable_on_failure"])
	require.Equal(a.t, []any{float64(502), float64(503)}, payload["pool_switch_status_codes"])
	binding, ok := payload["account_ip_binding"].(map[string]any)
	require.True(a.t, ok)
	require.Equal(a.t, false, binding["allow_shared_accounts"])
	return true
}
