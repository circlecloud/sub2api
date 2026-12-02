//go:build unit

package admin

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func connectionPoolSettingsResponse(t *testing.T, rec *httptest.ResponseRecorder) bool {
	t.Helper()
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var result struct {
		Data map[string]json.RawMessage `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &result))
	raw, exists := result.Data[service.SettingKeyConnectionPoolGroupSharingEnabled]
	require.True(t, exists, "the admin response must explicitly include the connection-pool setting")
	var enabled bool
	require.NoError(t, json.Unmarshal(raw, &enabled))
	return enabled
}

func getConnectionPoolSettings(t *testing.T, h *SettingHandler) bool {
	t.Helper()
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/admin/settings", nil)
	h.GetSettings(c)
	return connectionPoolSettingsResponse(t, rec)
}

func TestConnectionPoolSettingsGetDefaultsAndSavedValues(t *testing.T) {
	for _, tc := range []struct {
		name   string
		stored map[string]string
		want   bool
	}{
		{name: "missing"},
		{name: "invalid", stored: map[string]string{service.SettingKeyConnectionPoolGroupSharingEnabled: "invalid"}},
		{name: "disabled", stored: map[string]string{service.SettingKeyConnectionPoolGroupSharingEnabled: "false"}},
		{name: "enabled", stored: map[string]string{service.SettingKeyConnectionPoolGroupSharingEnabled: "true"}, want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, _ := newStepUpSwitchTestHandler(t, tc.stored)
			require.Equal(t, tc.want, getConnectionPoolSettings(t, h))
		})
	}
}

func TestConnectionPoolSettingsUpdateRoundTrip(t *testing.T) {
	h, repo := newStepUpSwitchTestHandler(t, map[string]string{service.SettingKeySiteName: "Example Gateway"})
	for _, enabled := range []bool{true, false} {
		rec := doUpdateSettings(t, h, map[string]any{service.SettingKeyConnectionPoolGroupSharingEnabled: enabled}, nil)
		require.Equal(t, enabled, connectionPoolSettingsResponse(t, rec))
		require.Equal(t, strconv.FormatBool(enabled), repo.values[service.SettingKeyConnectionPoolGroupSharingEnabled])
		require.Equal(t, enabled, h.settingService.IsConnectionPoolGroupSharingEnabled(t.Context()))
		require.Equal(t, enabled, getConnectionPoolSettings(t, h))
		require.Equal(t, "Example Gateway", repo.values[service.SettingKeySiteName])
		cold := service.NewSettingService(repo, nil)
		require.Equal(t, enabled, cold.WarmConnectionPoolGroupSharingEnabled(t.Context()))
	}
}

func TestConnectionPoolSettingsOmittedAndNullRetainValue(t *testing.T) {
	for _, payload := range []map[string]any{
		{"site_name": "changed"},
		{"site_name": "changed", service.SettingKeyConnectionPoolGroupSharingEnabled: nil},
	} {
		h, repo := newStepUpSwitchTestHandler(t, map[string]string{service.SettingKeyConnectionPoolGroupSharingEnabled: "true"})
		require.True(t, h.settingService.WarmConnectionPoolGroupSharingEnabled(t.Context()))
		rec := doUpdateSettings(t, h, payload, nil)
		require.True(t, connectionPoolSettingsResponse(t, rec))
		require.Equal(t, "true", repo.values[service.SettingKeyConnectionPoolGroupSharingEnabled])
		require.True(t, h.settingService.IsConnectionPoolGroupSharingEnabled(t.Context()))
	}
}

func TestConnectionPoolSettingsRejectInvalidType(t *testing.T) {
	for _, invalid := range []any{"true", "false", 1, map[string]any{}} {
		h, repo := newStepUpSwitchTestHandler(t, map[string]string{service.SettingKeyConnectionPoolGroupSharingEnabled: "true"})
		rec := doUpdateSettings(t, h, map[string]any{service.SettingKeyConnectionPoolGroupSharingEnabled: invalid}, nil)
		require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
		require.Zero(t, repo.setMultipleCalls)
		require.Equal(t, "true", repo.values[service.SettingKeyConnectionPoolGroupSharingEnabled])
	}
}

func TestConnectionPoolSettingsSaveFailureRetainsRuntime(t *testing.T) {
	h, repo := newStepUpSwitchTestHandler(t, map[string]string{service.SettingKeyConnectionPoolGroupSharingEnabled: "true"})
	require.True(t, h.settingService.WarmConnectionPoolGroupSharingEnabled(t.Context()))
	repo.setMultipleErr = errors.New("write unavailable")
	rec := doUpdateSettings(t, h, map[string]any{service.SettingKeyConnectionPoolGroupSharingEnabled: false}, nil)
	require.Equal(t, http.StatusInternalServerError, rec.Code, rec.Body.String())
	require.Equal(t, "true", repo.values[service.SettingKeyConnectionPoolGroupSharingEnabled])
	require.True(t, h.settingService.IsConnectionPoolGroupSharingEnabled(t.Context()))
}

func TestConnectionPoolSettingsAuditDetectsChanges(t *testing.T) {
	for _, beforeEnabled := range []bool{false, true} {
		before := &service.SystemSettings{ConnectionPoolGroupSharingEnabled: beforeEnabled}
		after := &service.SystemSettings{ConnectionPoolGroupSharingEnabled: !beforeEnabled}
		changed := diffSettings(before, after, nil, nil, UpdateSettingsRequest{})
		require.Contains(t, changed, service.SettingKeyConnectionPoolGroupSharingEnabled)
		require.NotContains(t, diffSettings(before, before, nil, nil, UpdateSettingsRequest{}), service.SettingKeyConnectionPoolGroupSharingEnabled)
	}
}
