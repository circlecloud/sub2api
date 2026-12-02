package service

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/stretchr/testify/require"
)

type excelTempRuleHit struct {
	id     int64
	model  string
	until  time.Time
	reason string
}

type excelTempRuleRepo struct {
	excelHTTPSharedPolicyRepo
	parent    *Account
	route     *Account
	tempErr   error
	tempHits  []excelTempRuleHit
	modelHits []excelTempRuleHit
}

func (r *excelTempRuleRepo) GetByID(ctx context.Context, id int64) (*Account, error) {
	if r.route != nil && r.route.ID == id {
		return r.route, nil
	}
	if r.parent != nil && r.parent.ID == id {
		return r.parent, nil
	}
	return nil, ErrAccountNotFound
}

func (r *excelTempRuleRepo) SetRateLimited(ctx context.Context, id int64, until time.Time) error {
	if r.route != nil && r.route.ID == id {
		now := time.Now()
		r.route.RateLimitedAt, r.route.RateLimitResetAt = &now, &until
	}
	return r.excelHTTPSharedPolicyRepo.SetRateLimited(ctx, id, until)
}

func (r *excelTempRuleRepo) SetTempUnschedulable(_ context.Context, id int64, until time.Time, reason string) error {
	r.tempHits = append(r.tempHits, excelTempRuleHit{id: id, until: until, reason: reason})
	return r.tempErr
}

func (r *excelTempRuleRepo) SetModelRateLimit(_ context.Context, id int64, model string, until time.Time, reasons ...string) error {
	reason := ""
	if len(reasons) > 0 {
		reason = reasons[0]
	}
	r.modelHits = append(r.modelHits, excelTempRuleHit{id: id, model: model, until: until, reason: reason})
	return nil
}

func setExcelTempRuleSettings(t *testing.T, settings *SettingService, rules []TempUnschedulableRule) {
	t.Helper()
	encoded, err := json.Marshal(cloneOpenAIExcelTempUnschedulableRules(rules))
	require.NoError(t, err)
	require.NoError(t, settings.settingRepo.Set(context.Background(), SettingKeyOpenAIExcelTempUnschedulableRules, string(encoded)))
	gatewayForwardingCache.Store((*cachedGatewayForwardingSettings)(nil))
}

func excelTempRuleSettings(t *testing.T, rules ...TempUnschedulableRule) *SettingService {
	t.Helper()
	settings := excelRuntimeSettings(t, "[]", "50", "error")
	setExcelTempRuleSettings(t, settings, rules)
	return settings
}

func excelTempLocalRule(code int, keyword, scope string, duration int) map[string]any {
	return map[string]any{"error_code": code, "keywords": []any{keyword}, "scope": scope, "duration_minutes": duration}
}

type excelTempRuleSafetySpy struct {
	TempUnschedCache
	state       *TempUnschedState
	invalidated int
	recovered   int
}

func (s *excelTempRuleSafetySpy) InvalidateToken(context.Context, *Account) error {
	s.invalidated++
	return nil
}

func (s *excelTempRuleSafetySpy) TryEnqueueOpenAIOAuthRecovery(int64, string) error {
	s.recovered++
	return nil
}

func (s *excelTempRuleSafetySpy) SetTempUnsched(_ context.Context, _ int64, state *TempUnschedState) error {
	s.state = state
	return nil
}

func (s *excelTempRuleSafetySpy) GetTempUnsched(context.Context, int64) (*TempUnschedState, error) {
	return s.state, nil
}

func TestExcelLocalHTTPRulesOwnMatchedFailures(t *testing.T) {
	for _, tc := range []struct {
		name, code, keyword, scope, model string
		status                            int
		persistFailure                    bool
	}{
		{"network", "employee_api_key_requires_corporate_network", "CORPORATE_NETWORK", TempUnschedScopeAccount, "gpt-5.6-sol", 401, false},
		{"other-code", "route_authorization_pending", "authorization_pending", TempUnschedScopeAccount, "gpt-5.6-sol", 401, false},
		{"status-only-revoked", "token_revoked", "", TempUnschedScopeAccount, "gpt-5.6-sol", 401, false},
		{"model", "token_revoked", "", TempUnschedScopeModel, "gpt-5.6-sol", 401, false},
		{"unknown-model", "token_revoked", "", TempUnschedScopeModel, "", 401, false},
		{"quota", "usage_limit_reached", "", TempUnschedScopeAccount, "gpt-5.6-sol", 429, false},
		{"persistence-failure", "token_revoked", "", TempUnschedScopeAccount, "gpt-5.6-sol", 401, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			route, parent := excelTestAccount(), excelTestParent()
			repo := &excelTempRuleRepo{route: route, parent: parent}
			if tc.persistFailure {
				repo.tempErr = errors.New("fixture persistence failure")
			}
			spy := &excelTempRuleSafetySpy{}
			limiter := NewRateLimitService(repo, nil, &config.Config{}, nil, spy)
			limiter.SetTokenCacheInvalidator(spy)
			limiter.SetOpenAIOAuthRecoveryScheduler(spy)
			gateway := &OpenAIGatewayService{}
			limiter.SetAccountRuntimeBlocker(gateway)
			rule := TempUnschedulableRule{ErrorCode: tc.status, DurationMinutes: 5, Scope: tc.scope}
			if tc.keyword != "" {
				rule.Keywords = []string{tc.keyword}
			}
			ctx := withOpenAIExcelTempUnschedulableRules(context.Background(), OpenAIExcelSettings{TempUnschedulableRules: []TempUnschedulableRule{
				{ErrorCode: tc.status, Keywords: []string{"different local rule"}, DurationMinutes: 1},
				rule,
				{ErrorCode: tc.status, DurationMinutes: 9},
			}})
			body := excelJSON(t, map[string]any{"error": map[string]any{"code": tc.code}})
			modelScoped := tc.scope == TempUnschedScopeModel && tc.model != ""
			for attempt := 0; attempt < 2; attempt++ {
				disabled, matched := limiter.handleExcelUpstreamErrorPolicy(ctx, route, parent, tc.status, nil, body, tc.model)
				require.True(t, disabled)
				require.True(t, matched)
				hits := repo.tempHits
				if modelScoped {
					hits = repo.modelHits
					require.Empty(t, repo.tempHits)
				} else {
					require.Empty(t, repo.modelHits)
				}
				require.Len(t, hits, attempt+1, "repeated 401 must renew the route rule")
				hit := hits[attempt]
				require.Equal(t, route.ID, hit.id)
				var state TempUnschedState
				require.NoError(t, json.Unmarshal([]byte(hit.reason), &state))
				require.Equal(t, excelLocalTempRuleSource, state.Source)
				require.Equal(t, 1, state.RuleIndex, "the first actual match owns the failure")
				require.Equal(t, int64(5*60), state.UntilUnix-state.TriggeredAtUnix)
				require.True(t, isExcelLocalTempUnschedReason(hit.reason))
				if !modelScoped && !tc.persistFailure {
					route.TempUnschedulableUntil, route.TempUnschedulableReason = &hit.until, hit.reason
					cached, err := limiter.GetTempUnschedStatus(ctx, route.ID)
					require.NoError(t, err)
					require.Equal(t, excelLocalTempRuleSource, cached.Source)
					spy.state = nil
					reloaded, err := limiter.GetTempUnschedStatus(ctx, route.ID)
					require.NoError(t, err)
					require.Equal(t, cached, reloaded, "DB reload retains local provenance")
				}
			}
			require.Empty(t, repo.errorIDs)
			require.Empty(t, repo.extraUpdateIDs)
			require.Empty(t, repo.overloadedIDs)
			require.Zero(t, spy.invalidated)
			require.Zero(t, spy.recovered)
			require.False(t, gateway.peekOpenAIAccountRuntimeBlock(parent).blocked)
			require.Equal(t, !modelScoped, gateway.peekOpenAIAccountRuntimeBlock(route).blocked)
			if tc.persistFailure {
				require.Nil(t, spy.state, "failed persistence must not advertise a shared cache cooldown")
			}
		})
	}
}

func TestExcelLocalHTTPRuleForwardFailover(t *testing.T) {
	for _, tc := range []struct {
		name, ingress string
		status        int
		image         bool
	}{
		{"text", "responses", 401, false},
		{"validation-status", "chat", 422, false},
		{"chat-unavailable", "chat", 503, false},
		{"messages", "messages", 401, false},
		{"image", "", 401, true},
		{"image-unavailable", "", 503, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			transport := &excelTestHTTP{do: func(*http.Request, string, int64, int) (*http.Response, error) {
				return newOpenAIUpstreamErrorResponse(tc.status, `{"error":{"code":"employee_api_key_requires_corporate_network","message":"channel_policy route refused"},"diagnostic":"private-diagnostic"}`), nil
			}}
			svc, route := excelPublicTestService(t, transport), excelTestAccount()
			if tc.image {
				svc, route = excelImageServiceFixture(transport), excelImageAccountFixture()
			}
			repo := &excelTempRuleRepo{parent: excelTestParent(), route: route}
			svc.accountRepo = repo
			svc.rateLimitService = newExcelTestRateLimiter(t, repo)
			route.Credentials["temp_unschedulable_enabled"] = true
			route.Credentials["temp_unschedulable_rules"] = []any{excelTempLocalRule(tc.status, "channel_policy", TempUnschedScopeAccount, 5)}
			raw := excelJSON(t, excelPublicRequest(tc.ingress, false))
			c, w := excelTestContext(string(raw))
			var result any
			var err error
			if tc.image {
				result, err = svc.forwardExcelImages(c.Request.Context(), c, route, excelImageTaskFixture(), "")
			} else {
				result, err = excelPublicForward(svc, c, route, raw, tc.ingress)
			}
			var failover *UpstreamFailoverError
			require.ErrorAs(t, err, &failover)
			require.Nil(t, result, "the scheduler must be allowed to select the next account")
			require.Equal(t, tc.status, failover.StatusCode)
			require.False(t, c.Writer.Written(), w.Body.String())
			require.NotContains(t, string(failover.ResponseBody), "private-diagnostic")
			require.NotContains(t, err.Error(), "channel_policy")
			require.Len(t, repo.tempHits, 1, "one upstream failure executes account policy once")
			require.Equal(t, route.ID, repo.tempHits[0].id)
			require.Empty(t, repo.errorIDs)
			require.Equal(t, 1, transport.calls)
			events, _ := c.Get(OpsUpstreamErrorsKey)
			require.Len(t, events, 1, "the HTTP failure is registered once")
		})
	}
}

func TestExcelTempUnschedulableLocalInheritance(t *testing.T) {
	global := TempUnschedulableRule{ErrorCode: 503, Keywords: []string{"unavailable"}, DurationMinutes: 7, Scope: TempUnschedScopeAccount}
	local := excelTempLocalRule(503, "unavailable", TempUnschedScopeModel, 3)
	settings := excelTempRuleSettings(t, global)
	for _, tc := range []struct {
		name        string
		credentials map[string]any
		local       bool
		matched     bool
	}{
		{name: "missing", matched: true},
		{name: "missing-enable-with-rules", credentials: map[string]any{"temp_unschedulable_rules": []any{local}}, matched: true},
		{name: "null-enable-with-rules", credentials: map[string]any{"temp_unschedulable_enabled": nil, "temp_unschedulable_rules": []any{local}}, matched: true},
		{name: "enabled-invalid-rule-type", credentials: map[string]any{"temp_unschedulable_enabled": true, "temp_unschedulable_rules": "invalid"}, matched: true},
		{name: "null", credentials: map[string]any{"temp_unschedulable_enabled": nil, "temp_unschedulable_rules": nil}, matched: true},
		{name: "disabled-with-rules", credentials: map[string]any{"temp_unschedulable_enabled": false, "temp_unschedulable_rules": []any{local}}, matched: true},
		{name: "invalid-enable", credentials: map[string]any{"temp_unschedulable_enabled": "true", "temp_unschedulable_rules": []any{local}}, matched: true},
		{name: "enabled-missing-rules", credentials: map[string]any{"temp_unschedulable_enabled": true}, matched: true},
		{name: "enabled-null-rules", credentials: map[string]any{"temp_unschedulable_enabled": true, "temp_unschedulable_rules": nil}, matched: true},
		{name: "enabled-empty-rules", credentials: map[string]any{"temp_unschedulable_enabled": true, "temp_unschedulable_rules": []any{}}, matched: true},
		{name: "enabled-invalid-rules", credentials: map[string]any{"temp_unschedulable_enabled": true, "temp_unschedulable_rules": []any{nil, "invalid", map[string]any{"duration_minutes": 2}, excelTempLocalRule(99, "unavailable", "", 2), excelTempLocalRule(503, "unavailable", "", 0)}}, matched: true},
		{name: "enabled-local-rules", credentials: map[string]any{"temp_unschedulable_enabled": true, "temp_unschedulable_rules": []any{local}}, local: true, matched: true},
		{name: "local-no-match", credentials: map[string]any{"temp_unschedulable_enabled": true, "temp_unschedulable_rules": []any{nil, excelTempLocalRule(502, "unavailable", "", 3)}}, local: true},
		{name: "local-keyword-no-match", credentials: map[string]any{"temp_unschedulable_enabled": true, "temp_unschedulable_rules": []any{excelTempLocalRule(503, "different", "", 3)}}, local: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			account := excelTestAccount()
			for key, value := range tc.credentials {
				account.Credentials[key] = value
			}
			before := excelJSON(t, account.Credentials)
			repo := &excelTempRuleRepo{}
			svc := &RateLimitService{accountRepo: repo, settingService: settings}
			matched := svc.HandleTempUnschedulable(context.Background(), account, 503, []byte("UNAVAILABLE"), "gpt-5.6-sol")
			require.Equal(t, tc.matched, matched)
			require.JSONEq(t, string(before), string(excelJSON(t, account.Credentials)), "effective rules must never be persisted in credentials")
			if !tc.matched {
				require.Empty(t, repo.tempHits, "a valid local policy must not fall back after a miss")
				require.Empty(t, repo.modelHits)
			} else if tc.local {
				require.Empty(t, repo.tempHits)
				require.Len(t, repo.modelHits, 1)
				require.Equal(t, account.ID, repo.modelHits[0].id)
			} else {
				require.Len(t, repo.tempHits, 1)
				require.Equal(t, account.ID, repo.tempHits[0].id)
				require.Empty(t, repo.modelHits)
			}
		})
	}
}

func TestExcelTempUnschedulableEmptyGlobalAndMissingSettings(t *testing.T) {
	for _, settings := range []*SettingService{nil, excelTempRuleSettings(t)} {
		repo := &excelTempRuleRepo{}
		svc := &RateLimitService{accountRepo: repo, settingService: settings}
		account := excelTestAccount()
		require.False(t, svc.HandleTempUnschedulable(context.Background(), account, 503, nil, "gpt-5.6-sol"))
		account.Credentials["temp_unschedulable_enabled"] = true
		account.Credentials["temp_unschedulable_rules"] = []any{excelTempLocalRule(503, "unavailable", TempUnschedScopeAccount, 2)}
		require.True(t, svc.HandleTempUnschedulable(context.Background(), account, 503, []byte("unavailable"), "gpt-5.6-sol"))
		require.Len(t, repo.tempHits, 1)
	}
}

func TestExcelTempUnschedulableAccountIsolation(t *testing.T) {
	rule := TempUnschedulableRule{ErrorCode: 503, DurationMinutes: 7, Scope: TempUnschedScopeAccount}
	settings := excelTempRuleSettings(t, rule)
	ctx := withOpenAIExcelTempUnschedulableRules(context.Background(), settings.GetOpenAIExcelSettings(context.Background()))
	for _, kind := range []string{"ordinary", "excel-client-mother", "spark"} {
		t.Run(kind, func(t *testing.T) {
			account := excelTestAccount()
			switch kind {
			case "ordinary":
				account.ParentAccountID = nil
				account.Type = AccountTypeAPIKey
				account.UpstreamProtocol = UpstreamProtocolDefault
			case "excel-client-mother":
				account.ParentAccountID = nil
				account.Credentials["client_id"] = openai.ExcelWebOAuthClientID
			case "spark":
				account.UpstreamProtocol = UpstreamProtocolDefault
				account.QuotaDimension = QuotaDimensionSpark
			}
			repo := &excelTempRuleRepo{}
			svc := &RateLimitService{accountRepo: repo, settingService: settings}
			require.False(t, svc.HandleTempUnschedulable(ctx, account, 503, nil, "gpt-5.6-sol"))
			require.Empty(t, repo.tempHits)
			account.Credentials["temp_unschedulable_enabled"] = true
			account.Credentials["temp_unschedulable_rules"] = []any{excelTempLocalRule(503, "local", TempUnschedScopeAccount, 2)}
			require.True(t, svc.HandleTempUnschedulable(ctx, account, 503, []byte("local"), "gpt-5.6-sol"), "non-Excel local policies retain their behavior")
			require.Len(t, repo.tempHits, 1)
		})
	}
}

func TestExcelTempUnschedulableGlobalScopeAndMatching(t *testing.T) {
	for _, tc := range []struct {
		name, scope, model string
		status             int
		modelScoped        bool
	}{
		{"account", TempUnschedScopeAccount, "gpt-5.6-sol", 503, false},
		{"model", TempUnschedScopeModel, "gpt-5.6-sol", 503, true},
		{"default-model", "", "gpt-5.6-sol", 503, true},
		{"missing-model", TempUnschedScopeModel, "", 503, false},
		{"transport-model", TempUnschedScopeModel, "gpt-5.6-sol", 0, true},
		{"transport-account", TempUnschedScopeAccount, "gpt-5.6-sol", 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rules := []TempUnschedulableRule{
				{ErrorCode: tc.status, Keywords: []string{"different"}, DurationMinutes: 1, Scope: tc.scope},
				{ErrorCode: tc.status, Keywords: []string{"Unavailable"}, DurationMinutes: 7, Scope: tc.scope},
				{ErrorCode: tc.status, DurationMinutes: 9, Scope: tc.scope},
			}
			repo := &excelTempRuleRepo{}
			svc := &RateLimitService{accountRepo: repo, settingService: excelTempRuleSettings(t, rules...)}
			account := excelTestAccount()
			before := time.Now()
			require.True(t, svc.HandleTempUnschedulable(context.Background(), account, tc.status, []byte("UNAVAILABLE"), tc.model))
			hits := repo.tempHits
			if tc.modelScoped {
				hits = repo.modelHits
				require.Empty(t, repo.tempHits)
			} else {
				require.Empty(t, repo.modelHits)
			}
			require.Len(t, hits, 1)
			require.Equal(t, account.ID, hits[0].id)
			require.WithinDuration(t, before.Add(7*time.Minute), hits[0].until, time.Second)
			var state TempUnschedState
			require.NoError(t, json.Unmarshal([]byte(hits[0].reason), &state))
			require.Equal(t, 1, state.RuleIndex)
			require.Equal(t, "Unavailable", state.MatchedKeyword)
			require.Equal(t, tc.status, state.StatusCode)
			if tc.modelScoped {
				require.Equal(t, tc.model, state.Model)
				require.Equal(t, TempUnschedScopeModel, state.Scope)
			} else {
				require.Equal(t, TempUnschedScopeAccount, state.Scope)
			}
		})
	}
	for _, status := range []int{0, 503} {
		svc := &RateLimitService{}
		ctx := withOpenAIExcelTempUnschedulableRules(context.Background(), OpenAIExcelSettings{TempUnschedulableRules: []TempUnschedulableRule{{ErrorCode: status, DurationMinutes: 1}}})
		require.Len(t, matchTempUnschedulableRuleSet(svc.tempUnschedulableRules(ctx, excelTestAccount()), status, nil), 1, "empty keywords are status-only rules")
	}
}

func TestExcelTempUnschedulableParentRulesIgnored(t *testing.T) {
	parent := excelTestParent()
	parent.Credentials["temp_unschedulable_enabled"] = true
	parent.Credentials["temp_unschedulable_rules"] = []any{excelTempLocalRule(503, "unavailable", TempUnschedScopeAccount, 1)}
	before := excelJSON(t, parent.Credentials)
	route := excelTestAccount()
	runtime, err := ComposeExcelShadowRuntimeAccount(route, parent)
	require.NoError(t, err)
	repo := &excelTempRuleRepo{parent: parent, route: route}
	svc := &RateLimitService{accountRepo: repo, settingService: excelTempRuleSettings(t)}
	require.False(t, svc.handleExcelUpstreamError(context.Background(), runtime, parent, 503, nil, []byte("unavailable"), "gpt-5.6-sol"))
	setExcelTempRuleSettings(t, svc.settingService, []TempUnschedulableRule{{ErrorCode: 503, DurationMinutes: 7, Scope: TempUnschedScopeAccount}})
	require.True(t, svc.handleExcelUpstreamError(context.Background(), runtime, parent, 503, nil, []byte("unavailable"), "gpt-5.6-sol"))
	require.Len(t, repo.tempHits, 1)
	require.Equal(t, route.ID, repo.tempHits[0].id)
	require.JSONEq(t, string(before), string(excelJSON(t, parent.Credentials)))
	require.NotContains(t, route.Credentials, "temp_unschedulable_rules")
	require.NotContains(t, runtime.Credentials, "temp_unschedulable_rules")
}

func TestExcelTempUnschedulableSnapshotIsolation(t *testing.T) {
	rules := []TempUnschedulableRule{{ErrorCode: 503, Keywords: []string{"original"}, DurationMinutes: 7}}
	settings := excelTempRuleSettings(t, rules...)
	snapshot := settings.GetOpenAIExcelSettings(context.Background())
	ctx := withOpenAIExcelTempUnschedulableRules(context.Background(), snapshot)
	snapshot.TempUnschedulableRules[0].Keywords[0] = "mutated"
	snapshot.TempUnschedulableRules[0].DurationMinutes = 1
	setExcelTempRuleSettings(t, settings, []TempUnschedulableRule{{ErrorCode: 502, DurationMinutes: 3}})
	svc := &RateLimitService{settingService: settings}
	effective := svc.tempUnschedulableRules(ctx, excelTestAccount())
	require.Equal(t, rules, effective)
	empty := withOpenAIExcelTempUnschedulableRules(context.Background(), OpenAIExcelSettings{})
	require.Empty(t, svc.tempUnschedulableRules(empty, excelTestAccount()), "an empty request snapshot must not load a newer global version")
	require.Equal(t, 502, svc.tempUnschedulableRules(context.Background(), excelTestAccount())[0].ErrorCode)
}

func TestExcelTempUnschedulableForwardSnapshots(t *testing.T) {
	for _, protocol := range []string{"text", "image"} {
		for _, kind := range []string{"http", "transport"} {
			for _, scope := range []string{TempUnschedScopeAccount, TempUnschedScopeModel} {
				for _, initial := range []string{"rules", "empty"} {
					t.Run(protocol+"/"+kind+"/"+scope+"/"+initial, func(t *testing.T) {
						status := http.StatusServiceUnavailable
						if kind == "transport" {
							status = 0
						}
						rule := TempUnschedulableRule{ErrorCode: status, Keywords: []string{"unavailable"}, DurationMinutes: 7, Scope: scope}
						rules := []TempUnschedulableRule{rule}
						if initial == "empty" {
							rules = nil
						}
						settings := excelTempRuleSettings(t, rules...)
						parent := excelTestParent()
						parent.Credentials["temp_unschedulable_enabled"] = true
						parent.Credentials["temp_unschedulable_rules"] = []any{excelTempLocalRule(status, "unavailable", TempUnschedScopeAccount, 1)}
						parentBefore := excelJSON(t, parent.Credentials)
						repo := &excelTempRuleRepo{parent: parent}
						transport := &excelTestHTTP{do: func(req *http.Request, _ string, id int64, _ int) (*http.Response, error) {
							require.Equal(t, parent.ID, id, "authentication and transport resources still belong to the parent")
							if protocol == "image" {
								require.Nil(t, req.GetBody, "non-idempotent image requests cannot be replayed")
							}
							updated := rule
							updated.DurationMinutes = 3
							if initial == "rules" {
								updated.Keywords = []string{"different"}
							}
							setExcelTempRuleSettings(t, settings, []TempUnschedulableRule{updated})
							if kind == "transport" {
								return nil, errors.New("upstream unavailable")
							}
							return newOpenAIUpstreamErrorResponse(status, `{"error":{"message":"upstream UNAVAILABLE"}}`), nil
						}}
						var svc *OpenAIGatewayService
						account := excelTestAccount()
						if protocol == "image" {
							svc = excelImageServiceFixture(transport)
							account = excelImageAccountFixture()
						} else {
							svc = excelPublicTestService(t, transport)
						}
						repo.route = account
						svc.accountRepo = repo
						svc.settingService = settings
						svc.rateLimitService = newExcelTestRateLimiter(t, repo)
						svc.rateLimitService.SetSettingService(settings)
						before := excelJSON(t, account.Credentials)
						var forwardErr error
						if protocol == "image" {
							c, _ := excelTestContext("")
							result, err := svc.forwardExcelImages(c.Request.Context(), c, account, excelImageTaskFixture(), "")
							require.Nil(t, result)
							forwardErr = err
							var failover *UpstreamFailoverError
							require.Equal(t, kind == "http" && initial == "rules", errors.As(err, &failover))
						} else {
							raw := excelJSON(t, excelPublicRequest("responses", false))
							c, _ := excelTestContext(string(raw))
							result, err := excelPublicForward(svc, c, account, raw, "responses")
							require.Nil(t, result)
							forwardErr = err
						}
						require.Error(t, forwardErr)
						require.Equal(t, 1, transport.calls)
						require.JSONEq(t, string(before), string(excelJSON(t, account.Credentials)))
						require.JSONEq(t, string(parentBefore), string(excelJSON(t, parent.Credentials)))
						if initial == "empty" {
							require.Empty(t, repo.tempHits, "empty snapshots cannot pick up new rules or parent rules")
							require.Empty(t, repo.modelHits)
							return
						}
						hits := repo.tempHits
						if scope == TempUnschedScopeModel {
							hits = repo.modelHits
							require.Empty(t, repo.tempHits)
						} else {
							require.Empty(t, repo.modelHits)
						}
						require.Len(t, hits, 1)
						require.Equal(t, account.ID, hits[0].id, "global rules isolate only the failing route")
						var state TempUnschedState
						require.NoError(t, json.Unmarshal([]byte(hits[0].reason), &state))
						require.Equal(t, status, state.StatusCode)
						require.Equal(t, int64(7*60), state.UntilUnix-state.TriggeredAtUnix)
						if scope == TempUnschedScopeModel {
							wantModel := "gpt-5.6-sol"
							if protocol == "image" {
								wantModel = "gpt-image-2"
							}
							require.Equal(t, wantModel, hits[0].model)
							require.Equal(t, wantModel, state.Model)
						}
					})
				}
			}
		}
	}
}

func TestExcelTempUnschedulableForwardCancellation(t *testing.T) {
	for _, protocol := range []string{"text", "image"} {
		t.Run(protocol, func(t *testing.T) {
			settings := excelTempRuleSettings(t, TempUnschedulableRule{ErrorCode: 0, DurationMinutes: 7, Scope: TempUnschedScopeAccount})
			repo := &excelTempRuleRepo{parent: excelTestParent()}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			transport := &excelTestHTTP{do: func(*http.Request, string, int64, int) (*http.Response, error) {
				cancel()
				return nil, context.Canceled
			}}
			svc := excelPublicTestService(t, transport)
			account := excelTestAccount()
			if protocol == "image" {
				svc = excelImageServiceFixture(transport)
				account = excelImageAccountFixture()
			}
			repo.route = account
			svc.accountRepo = repo
			svc.settingService = settings
			svc.rateLimitService = newExcelTestRateLimiter(t, repo)
			svc.rateLimitService.SetSettingService(settings)
			c, _ := excelTestContext("")
			c.Request = c.Request.WithContext(ctx)
			var err error
			if protocol == "image" {
				_, err = svc.forwardExcelImages(ctx, c, account, excelImageTaskFixture(), "")
			} else {
				_, err = excelPublicForward(svc, c, account, excelJSON(t, excelPublicRequest("responses", false)), "responses")
			}
			require.ErrorIs(t, err, context.Canceled)
			require.Equal(t, 1, transport.calls)
			require.Empty(t, repo.tempHits)
			require.Empty(t, repo.modelHits)
		})
	}
}

func TestExcelTempUnschedulableSSEReconnectTransportFailure(t *testing.T) {
	for _, stream := range []bool{false, true} {
		for _, scope := range []string{TempUnschedScopeAccount, TempUnschedScopeModel} {
			for _, outcome := range []string{"rules", "empty", "canceled"} {
				name := map[bool]string{false: "buffered", true: "stream"}[stream] + "/" + scope + "/" + outcome
				t.Run(name, func(t *testing.T) {
					synctest.Test(t, func(t *testing.T) {
						rule := TempUnschedulableRule{ErrorCode: 0, Keywords: []string{"unavailable"}, DurationMinutes: 7, Scope: scope}
						settings := excelRuntimeSettings(t, "[1]", "50", "error")
						rules := []TempUnschedulableRule{rule}
						if outcome == "empty" {
							rules = nil
						}
						setExcelTempRuleSettings(t, settings, rules)
						parent := excelTestParent()
						parent.Credentials["temp_unschedulable_enabled"] = true
						parent.Credentials["temp_unschedulable_rules"] = []any{excelTempLocalRule(0, "unavailable", TempUnschedScopeAccount, 1)}
						repo := &excelTempRuleRepo{parent: parent}
						ctx, cancel := context.WithCancel(context.Background())
						defer cancel()
						attempts := 0
						transport := &excelTestHTTP{do: func(*http.Request, string, int64, int) (*http.Response, error) {
							attempts++
							if attempts == 1 {
								wire := excelFrame(t, map[string]any{"type": "response.failed", "response": map[string]any{"status": "failed", "error": map[string]any{"code": "rate_limit_exceeded", "message": "retry this accepted SSE request"}}})
								return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"text/event-stream"}, "Retry-After-Ms": []string{"1"}}, Body: io.NopCloser(strings.NewReader(wire))}, nil
							}
							require.Equal(t, 2, attempts, "a reconnect transport failure must not schedule another replay")
							updated := rule
							updated.DurationMinutes = 3
							if outcome != "empty" {
								updated.Keywords = []string{"different"}
							}
							setExcelTempRuleSettings(t, settings, []TempUnschedulableRule{updated})
							if outcome == "canceled" {
								cancel()
								return nil, context.Canceled
							}
							return nil, errors.New("reconnect upstream unavailable")
						}}
						svc := excelPublicTestService(t, transport)
						svc.accountRepo = repo
						svc.settingService = settings
						svc.rateLimitService = newExcelTestRateLimiter(t, repo)
						svc.rateLimitService.SetSettingService(settings)
						route := excelTestAccount()
						repo.route = route
						raw := excelJSON(t, excelPublicRequest("responses", stream))
						c, _ := excelTestContext(string(raw))
						c.Request = c.Request.WithContext(ctx)
						result, err := excelPublicForward(svc, c, route, raw, "responses")
						require.Error(t, err)
						require.Equal(t, 2, transport.calls, "the first HTTP 200 must reopen exactly once before the transport failure")
						var failover *UpstreamFailoverError
						require.False(t, errors.As(err, &failover), "accepted SSE failures remain stream errors")
						require.NotNil(t, result)
						require.False(t, result.StreamCompleted)
						require.False(t, result.HasExcelBillableUsage())
						if outcome != "rules" {
							require.Empty(t, repo.tempHits, "cancellation and empty snapshots must not cool down any account")
							require.Empty(t, repo.modelHits)
							if outcome == "canceled" {
								require.ErrorIs(t, ctx.Err(), context.Canceled)
							}
							return
						}
						hits := repo.tempHits
						if scope == TempUnschedScopeModel {
							hits = repo.modelHits
							require.Empty(t, repo.tempHits)
						} else {
							require.Empty(t, repo.modelHits)
						}
						require.Len(t, hits, 1)
						if scope == TempUnschedScopeModel {
							require.Equal(t, "gpt-5.6-sol", hits[0].model)
						}
						require.Equal(t, route.ID, hits[0].id)
						var state TempUnschedState
						require.NoError(t, json.Unmarshal([]byte(hits[0].reason), &state))
						require.Zero(t, state.StatusCode)
						require.Equal(t, int64(7*60), state.UntilUnix-state.TriggeredAtUnix, "reconnect uses the original settings snapshot")
					})
				})
			}
		}
	}
}

func TestExcelTempUnschedulableUnmatchedSharedErrors(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		status     int
		image      bool
	}{
		{"unauthorized", `{"error":{"message":"unauthorized"}}`, 401, false},
		{"invalid-credentials", `{"error":{"code":"token_revoked","message":"denied"}}`, 403, false},
		{"text-quota", `{"error":{"message":"rate limited"}}`, 429, false},
		{"image-quota", `{"error":{"message":"rate limited"}}`, 429, true},
		{"overload", `{"error":{"message":"busy"}}`, 529, false},
		{"request-capacity", `{"error":{"code":"server_is_overloaded","message":"The server is overloaded. Please try again later."}}`, 503, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			route, parent := excelTestAccount(), excelTestParent()
			repo := &excelTempRuleRepo{parent: parent, route: route}
			svc := NewRateLimitService(repo, nil, &config.Config{}, nil, nil)
			svc.SetSettingService(excelTempRuleSettings(t, TempUnschedulableRule{ErrorCode: tc.status, Keywords: []string{"different local rule"}, DurationMinutes: 7, Scope: TempUnschedScopeAccount}))
			ctx := context.Background()
			if tc.image {
				ctx = WithExcelImageAdmissionTask(ctx, excelImageTaskFixture())
			}
			svc.handleExcelUpstreamError(ctx, route, parent, tc.status, http.Header{"Retry-After": []string{"120"}}, []byte(tc.body), "gpt-5.6-sol")
			require.Empty(t, repo.tempHits, "unmatched rules retain dedicated ownership")
			switch tc.name {
			case "unauthorized", "invalid-credentials":
				require.Equal(t, []int64{parent.ID}, repo.errorIDs)
			case "text-quota":
				require.Equal(t, []int64{route.ID}, repo.rateLimitedIDs)
				require.NotNil(t, route.RateLimitResetAt)
				require.True(t, route.RateLimitResetAt.After(time.Now()))
			case "image-quota":
				require.Empty(t, repo.rateLimitedIDs)
				require.Nil(t, route.RateLimitResetAt)
			case "overload":
				require.Equal(t, []int64{route.ID}, repo.overloadedIDs)
			case "request-capacity":
				require.Empty(t, repo.errorIDs)
				require.Empty(t, repo.overloadedIDs)
			}
			require.Empty(t, repo.modelHits)
			if tc.name != "text-quota" {
				require.Empty(t, repo.rateLimitedIDs)
			}
		})
	}
}
