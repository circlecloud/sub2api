package service

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

func codexAdmissionTestAccount(t *testing.T, id int64) *Account {
	t.Helper()
	return &Account{ID: id, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Credentials: map[string]any{"access_token": t.Name()}, Extra: map[string]any{"auto_pause_5h_disabled": true, "auto_pause_7d_disabled": true}}
}




func TestCodexQuotaRateLimitEventsAndPartitions(t *testing.T) {
	for _, bucket := range []string{"", "codex", "codex_bengalfox"} {
		t.Run("bucket="+bucket, func(t *testing.T) {
			a := codexAdmissionTestAccount(t, 98404)
			repo := newCodexQuotaStateRepo(a)
			svc := &OpenAIGatewayService{accountRepo: repo}
			payload := []byte(fmt.Sprintf(`{"type":"codex.rate_limits","metered_limit_name":%q,"rate_limits":{"primary":{"used_percent":100,"reset_at":%d,"window_minutes":300}},"credits":{"has_credits":true}}`, bucket, time.Now().Add(time.Hour).Unix()))
			original := string(payload)
			svc.observeCodexQuotaEvent(context.Background(), a, payload)
			require.Equal(t, original, string(payload))
			require.Equal(t, bucket != "codex_bengalfox", codexQuotaTestLimited(t, repo, a.ID))
		})
	}
}



func TestCodexQuotaWSIdentityCompatibility(t *testing.T) {
	account := codexAdmissionTestAccount(t, 98409)
	first, second := http.Header{"Authorization": {"Bearer first"}}, http.Header{"Authorization": {"Bearer second"}}
	require.NotEqual(t, normalizeOpenAIWSHandshakeCompatibility(account, first), normalizeOpenAIWSHandshakeCompatibility(account, second))
	first.Set("ChatGPT-Account-ID", "workspace-a")
	second.Set("ChatGPT-Account-ID", "workspace-a")
	require.Equal(t, normalizeOpenAIWSHandshakeCompatibility(account, first), normalizeOpenAIWSHandshakeCompatibility(account, second))
	second.Set("ChatGPT-Account-ID", "workspace-b")
	require.NotEqual(t, normalizeOpenAIWSHandshakeCompatibility(account, first), normalizeOpenAIWSHandshakeCompatibility(account, second))
}

func TestCodexQuotaRateLimitSchedulerSelection(t *testing.T) {
	for _, mode := range []string{"sticky", "batch"} {
		t.Run(mode, func(t *testing.T) {
			exhausted, healthy := codexAdmissionTestAccount(t, 98410), codexAdmissionTestAccount(t, 98411)
			groupID := int64(1)
			for _, a := range []*Account{exhausted, healthy} {
				a.Concurrency, a.Priority, a.GroupIDs = 6, 1, []int64{groupID}
			}
			reset := time.Now().Add(time.Hour)
			exhausted.RateLimitResetAt = &reset
			repo := stubOpenAIAccountRepo{accounts: []Account{*exhausted, *healthy}}
			cache := &stubGatewayCache{sessionBindings: map[string]int64{}}
			if mode == "sticky" {
				cache.sessionBindings["openai:quota-state"] = exhausted.ID
			}
			cfg := &config.Config{RunMode: config.RunModeStandard}
			cfg.Gateway.Scheduling.LoadBatchEnabled = true
			concurrency := stubConcurrencyCache{acquireResults: map[int64]bool{exhausted.ID: true, healthy.ID: true}, loadMap: map[int64]*AccountLoadInfo{exhausted.ID: {AccountID: exhausted.ID, LoadRate: 0}, healthy.ID: {AccountID: healthy.ID, LoadRate: 50}}}
			svc := &OpenAIGatewayService{accountRepo: repo, cache: cache, cfg: cfg, concurrencyService: NewConcurrencyService(concurrency)}
			selection, err := svc.SelectAccountWithLoadAwareness(context.Background(), &groupID, "quota-state", "gpt-5", nil)
			require.NoError(t, err)
			require.NotNil(t, selection)
			require.Equal(t, healthy.ID, selection.Account.ID)
			if selection.ReleaseFunc != nil {
				selection.ReleaseFunc()
			}
		})
	}
}



func TestCodexQuotaRateLimitScopeExclusions(t *testing.T) {
	for _, kind := range []string{"apikey", "other platform", "shadow", "web", "excel", "spark"} {
		t.Run(kind, func(t *testing.T) {
			a := codexAdmissionTestAccount(t, 98406)
			switch kind {
			case "apikey":
				a.Type = AccountTypeAPIKey
			case "other platform":
				a.Platform = PlatformAnthropic
			case "shadow":
				parent := int64(1)
				a.ParentAccountID = &parent
			case "web":
				a.Type = AccountTypeWeb
			case "excel":
				a.UpstreamProtocol = UpstreamProtocolExcel
			case "spark":
				a.QuotaDimension = QuotaDimensionSpark
			}
			repo := newCodexQuotaStateRepo(a)
			(&OpenAIGatewayService{accountRepo: repo}).ObserveCodexUsageHeaders(context.Background(), a, http.Header{"X-Codex-Primary-Used-Percent": {"100"}, "X-Codex-Primary-Reset-After-Seconds": {"3600"}})
			require.False(t, codexQuotaTestLimited(t, repo, a.ID))
			require.NoError(t, attachAccountWaitPlanValidator(repo, &AccountWaitPlan{AccountID: a.ID}, isOpenAIDefaultAccountAdmissionEligible).Validate(context.Background()))
		})
	}
}
