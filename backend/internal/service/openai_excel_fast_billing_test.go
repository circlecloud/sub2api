package service

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

func TestExcelFastBillingPolicy(t *testing.T) {
	for _, tc := range []struct {
		name   string
		global bool
		models []string
		local  any
		want   bool
	}{
		{name: "default off"},
		{name: "global all", global: true, want: true},
		{name: "global match", global: true, models: []string{"gpt-5.6-sol"}, want: true},
		{name: "global miss", global: true, models: []string{"gpt-6-sol"}},
		{name: "local off", global: true, local: map[string]any{"enabled": false}},
		{name: "local all overrides global off", local: map[string]any{"enabled": true}, want: true},
		{name: "local all overrides global list", global: true, models: []string{"gpt-6-sol"}, local: map[string]any{"enabled": true}, want: true},
		{name: "local match", local: map[string]any{"enabled": true, "models": []string{" gpt-5.6-sol ", "gpt-5.6-sol"}}, want: true},
		{name: "local miss overrides global all", global: true, local: map[string]any{"enabled": true, "models": []string{"gpt-6-sol"}}},
		{name: "malformed local does not charge fast", global: true, local: map[string]any{"enabled": "true"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			account := excelTestAccount()
			account.Credentials[excelFastBillingCredentialKey] = tc.local
			tier := excelFastBillingTier(account, OpenAIExcelSettings{FastBillingEnabled: tc.global, FastBillingModels: tc.models}, "gpt-5.6-sol")
			if tc.want {
				require.Equal(t, "priority", *tier)
			} else {
				require.Nil(t, tier)
			}
		})
	}
}

func TestExcelFastBillingAccountUpdate(t *testing.T) {
	ctx := context.Background()
	parent, route := excelTestParent(), excelTestAccount()
	repo := &excelLifecycleRepo{accounts: map[int64]*Account{parent.ID: parent, route.ID: route}}
	svc := &adminServiceImpl{accountRepo: repo, cfg: &config.Config{}}
	update := func(value any) {
		t.Helper()
		_, err := svc.UpdateAccount(ctx, route.ID, &UpdateAccountInput{Credentials: map[string]any{excelFastBillingCredentialKey: value}})
		require.NoError(t, err)
	}
	update(map[string]any{"enabled": true, "models": []any{" gpt-5.6-sol ", "gpt-5.6-sol"}})
	require.Equal(t, map[string]any{"enabled": true, "models": []string{"gpt-5.6-sol"}}, repo.accounts[route.ID].Credentials[excelFastBillingCredentialKey])
	_, err := svc.UpdateAccount(ctx, route.ID, &UpdateAccountInput{Credentials: map[string]any{"model_mapping": map[string]any{"alias": "gpt-5.6-sol"}}})
	require.NoError(t, err)
	require.NotNil(t, repo.accounts[route.ID].Credentials[excelFastBillingCredentialKey], "older clients omitting the policy must preserve it")
	projected, err := ComposeExcelShadowRuntimeAccount(repo.accounts[route.ID], parent)
	require.NoError(t, err)
	require.Equal(t, "priority", *excelFastBillingTier(projected, OpenAIExcelSettings{}, "gpt-5.6-sol"))
	update(map[string]any{"enabled": false})
	require.Nil(t, excelFastBillingTier(repo.accounts[route.ID], OpenAIExcelSettings{FastBillingEnabled: true}, "gpt-5.6-sol"))
	update(nil)
	require.NotContains(t, repo.accounts[route.ID].Credentials, excelFastBillingCredentialKey)
	require.NotContains(t, parent.Credentials, excelFastBillingCredentialKey)
	for _, bad := range []any{true, map[string]any{}, map[string]any{"enabled": "true"}, map[string]any{"enabled": true, "models": []any{123}}, map[string]any{"enabled": true, "models": []string{" "}}} {
		_, err := svc.UpdateAccount(ctx, route.ID, &UpdateAccountInput{Credentials: map[string]any{excelFastBillingCredentialKey: bad}})
		require.Error(t, err)
	}
	spark := *route
	spark.UpstreamProtocol, spark.QuotaDimension = UpstreamProtocolDefault, QuotaDimensionSpark
	require.False(t, isAllowedShadowCredentialsUpdate(&spark, map[string]any{excelFastBillingCredentialKey: nil}))
	parent.Credentials[excelFastBillingCredentialKey] = map[string]any{"enabled": true}
	projected, err = ComposeExcelShadowRuntimeAccount(repo.accounts[route.ID], parent)
	require.NoError(t, err)
	require.NotContains(t, projected.Credentials, excelFastBillingCredentialKey, "parent account must not override Excel global inheritance")
}

func TestExcelFastBillingAcrossIngress(t *testing.T) {
	for _, ingress := range []string{"responses", "chat", "messages"} {
		for _, stream := range []bool{false, true} {
			for _, enabled := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/stream=%v/fast=%v", ingress, stream, enabled), func(t *testing.T) {
					transport := &excelTestHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
						raw, err := io.ReadAll(req.Body)
						require.NoError(t, err)
						require.NotContains(t, excelObject(t, raw), "service_tier", "billing policy must not change Excel wire speed")
						wire := excelFrame(t, map[string]any{"type": "response.completed", "response": excelCompletedResponse([]any{})})
						return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(wire))}, nil
					}}
					svc := excelPublicTestService(t, transport)
					svc.settingService = excelRuntimeSettings(t, "[]", "50", "error")
					require.NoError(t, svc.settingService.settingRepo.Set(context.Background(), SettingKeyOpenAIExcelFastBillingEnabled, fmt.Sprint(enabled)))
					require.NoError(t, svc.settingService.settingRepo.Set(context.Background(), SettingKeyOpenAIExcelFastBillingModels, `["gpt-5.6-sol"]`))
					route := excelTestAccount()
					route.Credentials["model_mapping"] = map[string]any{"alias": "gpt-5.6-sol"}
					svc.accountRepo.(*excelTestRepo).route = route
					payload := excelPublicRequest(ingress, stream)
					payload["model"] = "alias"
					payload["service_tier"] = "priority"
					raw := excelJSON(t, payload)
					c, w := excelTestContext(string(raw))
					result, err := excelPublicForward(svc, c, route, raw, ingress)
					require.NoError(t, err, w.Body.String())
					if enabled {
						require.Equal(t, "priority", *result.ServiceTier)
					} else {
						require.Nil(t, result.ServiceTier, "client cannot enable billing")
					}
					usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
					usageService := newOpenAIRecordUsageServiceForTest(usageRepo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{}, nil)
					usageService.accountRepo = &excelResourceAccountRepo{parent: excelTestParent(), route: route}
					require.NoError(t, usageService.RecordUsage(context.Background(), &OpenAIRecordUsageInput{Result: result, APIKey: &APIKey{ID: 12}, User: &User{ID: 11}, Account: route, OriginalModel: result.Model, UpstreamEndpoint: result.UpstreamEndpoint}))
					require.NotNil(t, usageRepo.lastLog)
					require.Equal(t, result.ServiceTier, usageRepo.lastLog.ServiceTier)
					require.Positive(t, usageRepo.lastLog.TotalCost)
					if enabled {
						fastCost := usageRepo.lastLog.TotalCost
						standard := *result
						standard.ServiceTier = nil
						standard.RequestID += "-standard"
						require.NoError(t, usageService.RecordUsage(context.Background(), &OpenAIRecordUsageInput{Result: &standard, APIKey: &APIKey{ID: 12}, User: &User{ID: 11}, Account: route, OriginalModel: standard.Model, UpstreamEndpoint: standard.UpstreamEndpoint}))
						require.Greater(t, fastCost, usageRepo.lastLog.TotalCost, "use existing Fast pricing, not only a usage label")
					}
				})
			}
		}
	}
}
