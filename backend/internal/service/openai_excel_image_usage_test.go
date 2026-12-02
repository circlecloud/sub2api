package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptrace"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

func TestExcelImageUsageRecordExactPricingAndDedup(t *testing.T) {
	for _, tc := range []struct {
		name, usage string
		mode        BillingMode
		wantCost    float64
	}{
		{"tokens", `{"input_tokens":10,"output_tokens":20}`, BillingModeToken, 0.00005},
		{"tokens_observed_send", `{"input_tokens":10,"output_tokens":20}`, BillingModeToken, 0.00005},
		{"zero_tokens", `{"input_tokens":0,"output_tokens":0}`, BillingModeToken, 0},
		{"zero_tokens_observed_send", `{"input_tokens":0,"output_tokens":0}`, BillingModeToken, 0},
		{"actual_image_count", "", BillingModeImage, 0.03},
		{"group_only", "", BillingModeImage, 0.04},
		{"group_free", "", BillingModeImage, 0},
		{"group_mixed", "", BillingModeImage, 0.10},
		{"mixed_image_sizes", "", BillingModeImage, 0.08},
		{"no_request_id", `{"input_tokens":10,"output_tokens":20}`, BillingModeToken, 0.00005},
		{"protocol_failure", `{"input_tokens":10,"output_tokens":20}`, BillingModeToken, 0.00005},
		{"protocol_failure_observed_send", `{"input_tokens":10,"output_tokens":20}`, BillingModeToken, 0.00005},
		{"protocol_failure_zero", `{"input_tokens":0,"output_tokens":0}`, BillingModeToken, 0},
		{"protocol_failure_enabled", `{"input_tokens":10,"output_tokens":20,"input_tokens_details":{"image_tokens":5},"output_tokens_details":{"image_tokens":10}}`, BillingModeToken, 0.00005},
	} {
		t.Run(tc.name, func(t *testing.T) {
			parent, account, _ := excelResourceAccounts()
			parent.Credentials = excelTestParent().Credentials
			const model = "excel-image-explicit-price"
			account.Credentials = map[string]any{"model_mapping": map[string]any{"gpt-image-2": model}}
			usageRepo := &excelUsageDedupLogRepo{}
			ledger := &openAIRecordUsageDedupBillingRepoStub{}
			svc := newOpenAIRecordUsageServiceForTest(usageRepo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{}, nil)
			svc.cfg.Excel = config.DefaultExcelConfig()
			svc.accountRepo = &excelResourceAccountRepo{parent: parent, route: account}
			svc.rateLimitService = newExcelTestRateLimiter(t, svc.accountRepo)
			svc.usageBillingRepo = ledger
			gid := int64(103)
			key := &APIKey{ID: 102, UserID: 101, GroupID: &gid, Group: &Group{ID: gid, Platform: PlatformOpenAI, RateMultiplier: 1}}
			svc.resolver = newChannelPricingResolverForTest(t, gid, PlatformOpenAI, model, ChannelModelPricing{BillingMode: tc.mode, InputPrice: floatPtr(1e-6), OutputPrice: floatPtr(2e-6), PerRequestPrice: floatPtr(0.03)})
			if tc.name == "protocol_failure_enabled" {
				enabled := true
				key.Group.Extra.ImageTokenBillingEnabled = &enabled
			}
			protocolFailure := strings.HasPrefix(tc.name, "protocol_failure")
			observeSend := strings.HasSuffix(tc.name, "_observed_send")
			responseBody := excelImageResponseFixture(tc.usage)
			if protocolFailure {
				responseBody = `{"data":[],"usage":` + tc.usage + `}`
			}
			wantCount := 1
			if tc.name == "mixed_image_sizes" || tc.name == "group_mixed" {
				var buf bytes.Buffer
				require.NoError(t, png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 1025, 1))))
				responseBody = `{"data":[{"b64_json":"` + excelImageTestPNGBase64 + `"},{"b64_json":"` + base64.StdEncoding.EncodeToString(buf.Bytes()) + `"}]}`
				wantCount = 2
				svc.resolver = newChannelPricingResolverForTest(t, gid, PlatformOpenAI, model, ChannelModelPricing{BillingMode: BillingModeImage, PerRequestPrice: floatPtr(0.1), Intervals: []PricingInterval{{TierLabel: "1K", PerRequestPrice: floatPtr(0.03)}, {TierLabel: "2K", PerRequestPrice: floatPtr(0.05)}}})
			}
			if strings.HasPrefix(tc.name, "group_") {
				svc.resolver = nil
				key.Group.ImagePrice1K, key.Group.ImagePrice2K, key.Group.ImagePrice4K = floatPtr(0.04), floatPtr(0.06), floatPtr(0.08)
				if tc.name == "group_free" {
					key.Group.ImagePrice1K = floatPtr(0)
				}
			}
			svc.httpUpstream = &excelTestHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
				if observeSend {
					trace := httptrace.ContextClientTrace(req.Context())
					require.NotNil(t, trace)
					require.NotNil(t, trace.WroteRequest)
					trace.WroteRequest(httptrace.WroteRequestInfo{})
				}
				header := http.Header{"X-Request-Id": {"excel-image-dedup-" + tc.name}}
				if tc.name == "no_request_id" {
					header = http.Header{}
				}
				return &http.Response{StatusCode: 200, Header: header, Body: io.NopCloser(strings.NewReader(responseBody))}, nil
			}}
			task := excelImageTaskFixture()
			task.N = 3
			task.ExplicitN = true
			c, _ := excelTestContext("")
			c.Set("api_key", key)
			plan, err := PlanOpenAIImageRoute(OpenAIImageRoutePlanInput{Task: task, Account: account})
			require.NoError(t, err)
			result, err := svc.ForwardOpenAIImageByRoute(c.Request.Context(), c, account, task, plan, "")
			if protocolFailure {
				require.Error(t, err)
				require.NotNil(t, result)
				require.True(t, result.BillableFailure)
				require.Zero(t, result.ImageCount)
			} else {
				require.NoError(t, err)
				require.Equal(t, wantCount, result.ImageCount)
			}
			require.NotNil(t, result.FirstByteMs)
			if observeSend {
				require.NotNil(t, result.FirstTokenMs)
				require.NotNil(t, result.StreamFirstEventMs)
				require.InDelta(t, *result.FirstTokenMs, *result.FirstByteMs+*result.StreamFirstEventMs, 1)
			} else {
				require.Nil(t, result.FirstTokenMs, "no successful WroteRequest was observed")
				require.Nil(t, result.StreamFirstEventMs)
			}
			require.Equal(t, model, result.BillingModel)
			result.ClientDisconnected = true
			input := &OpenAIRecordUsageInput{Result: result, APIKey: key, User: &User{ID: 101}, Account: account, OriginalModel: task.Model, RequestPayloadHash: "excel-image-payload"}
			recorded, err := svc.RecordUsageWithResult(context.Background(), input)
			require.NoError(t, err)
			require.NotNil(t, recorded.UsageLog)
			require.Equal(t, result.FirstByteMs, recorded.UsageLog.FirstByteMs)
			require.Equal(t, result.FirstTokenMs, recorded.UsageLog.FirstTokenMs)
			require.Equal(t, result.StreamFirstEventMs, recorded.UsageLog.StreamFirstEventMs)
			require.Equal(t, parent.ID, recorded.UsageLog.AccountID)
			require.InDelta(t, tc.wantCost, recorded.UsageLog.TotalCost, 1e-12)
			repeated, err := svc.RecordUsageWithResult(context.Background(), input)
			require.NoError(t, err)
			require.True(t, recorded.Billing.Applied)
			require.False(t, repeated.Billing.Applied)
			require.Len(t, ledger.fingerprints, 1)
			require.Len(t, usageRepo.records, 1)
			require.Zero(t, result.Usage.TextInputTokens, "missing details are not estimated")
			if tc.name == "protocol_failure_enabled" {
				require.Equal(t, 10, result.Usage.ImageOutputTokens)
			} else {
				require.Zero(t, result.Usage.ImageOutputTokens)
			}
		})
	}
}

func TestExcelImageCountBillingRouteAdmissionAndUsage(t *testing.T) {
	for _, tc := range []struct {
		name         string
		size         string
		defaultPrice *float64
		tokenPricing bool
		wantCost     float64
		wantError    string
	}{
		{"both_flags_explicit_missing_tier", "1024x1024", nil, false, 0, "count price is not configured for 4K"},
		{"both_flags_auto_missing_tier", "auto", nil, false, 0, "count price is not configured for 4K"},
		{"both_flags_free_tier_without_usage", "auto", floatPtr(1), false, 0, ""},
		{"token_channel_forced_count_without_usage", "auto", nil, true, 0.6, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			parent, account, _ := excelResourceAccounts()
			parent.Credentials = excelTestParent().Credentials
			const model = "excel-image-explicit-price"
			account.Credentials = map[string]any{"model_mapping": map[string]any{"gpt-image-2": model}}
			usageRepo := &excelUsageDedupLogRepo{}
			ledger := &openAIRecordUsageDedupBillingRepoStub{}
			svc := newOpenAIRecordUsageServiceForTest(usageRepo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{}, nil)
			svc.cfg.Excel = config.DefaultExcelConfig()
			svc.accountRepo = &excelResourceAccountRepo{parent: parent, route: account}
			svc.rateLimitService = newExcelTestRateLimiter(t, svc.accountRepo)
			svc.usageBillingRepo = ledger
			imageTokenEnabled := !tc.tokenPricing
			pricing := ChannelModelPricing{Models: []string{model}, BillingMode: BillingModeImage, PerRequestPrice: tc.defaultPrice, Intervals: []PricingInterval{
				{TierLabel: "1K", PerRequestPrice: floatPtr(0)},
				{TierLabel: "2K", PerRequestPrice: floatPtr(0.2)},
			}}
			if tc.tokenPricing {
				pricing = ChannelModelPricing{Models: []string{model}, BillingMode: BillingModeToken, InputPrice: floatPtr(1e-6), OutputPrice: floatPtr(2e-6)}
			}
			group := &Group{ID: 103, Platform: PlatformOpenAI, RateMultiplier: 1, ImageCountBilling: true, ImagePrice1K: floatPtr(0.6), ImagePrice2K: floatPtr(0.7), ImagePrice4K: floatPtr(0.8), ModelPricing: []ChannelModelPricing{pricing}}
			group.Extra.ImageTokenBillingEnabled = &imageTokenEnabled
			key := &APIKey{ID: 102, UserID: 101, GroupID: &group.ID, Group: group}
			svc.resolver = NewModelPricingResolver(nil, svc.billingService)
			transport := &excelTestHTTP{do: func(*http.Request, string, int64, int) (*http.Response, error) {
				return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"X-Request-Id": {"count-pricing-" + tc.name}}, Body: io.NopCloser(strings.NewReader(excelImageResponseFixture("")))}, nil
			}}
			svc.httpUpstream = transport
			task := excelImageTaskFixture()
			task.Size = tc.size
			c, _ := excelTestContext("")
			c.Set("api_key", key)
			plan, err := PlanOpenAIImageRoute(OpenAIImageRoutePlanInput{Task: task, Account: account})
			require.NoError(t, err)
			result, err := svc.ForwardOpenAIImageByRoute(c.Request.Context(), c, account, task, plan, "")
			if tc.wantError != "" {
				require.ErrorContains(t, err, tc.wantError)
				require.Zero(t, transport.calls)
				require.Empty(t, usageRepo.records)
				return
			}
			require.NoError(t, err)
			require.Equal(t, 1, transport.calls)
			require.NotNil(t, result)
			require.True(t, result.ImageEndpoint)
			require.False(t, result.ResponsesFinalUsageCaptured)
			recorded, err := svc.RecordUsageWithResult(c.Request.Context(), &OpenAIRecordUsageInput{Result: result, APIKey: key, User: &User{ID: 101}, Account: account, OriginalModel: task.Model, RequestPayloadHash: "count-pricing-" + tc.name})
			require.NoError(t, err)
			require.NotNil(t, recorded.UsageLog)
			require.True(t, recorded.Billing.Applied)
			require.Equal(t, parent.ID, recorded.UsageLog.AccountID)
			require.InDelta(t, tc.wantCost, recorded.UsageLog.TotalCost, 1e-12)
			require.Len(t, usageRepo.records, 1)
		})
	}
}

func TestExcelImageRawInputMIMEAndUsageValidation(t *testing.T) {
	for _, url := range []string{"data:image/jpeg;base64," + excelImageTestPNGBase64, "data:image/png;base64," + excelImageTestPNGBase64[:12] + "\n" + excelImageTestPNGBase64[12:]} {
		raw := excelJSON(t, map[string]any{"model": "gpt-image-2", "prompt": "edit", "images": []any{map[string]any{"image_url": url}}})
		task := excelImageTaskFixture()
		task.Endpoint = openAIImagesEditsEndpoint
		task.Body = raw
		// Simulate the generic ingress's canonicalized URL. Excel must check raw input.
		task.InputImageURLs = []string{"data:image/png;base64," + excelImageTestPNGBase64}
		_, _, err := buildExcelImageBody(task, "gpt-image-2", config.DefaultExcelConfig())
		require.Error(t, err)
	}
	for _, usage := range []string{`{"input_tokens":"10","output_tokens":20}`, `{"input_tokens":null,"output_tokens":20}`, `{"input_tokens":-1,"output_tokens":20}`, `{"input_tokens":1.2,"output_tokens":20}`, `true`,
		`{"input_tokens":10,"output_tokens":20,"input_tokens_details":{"cached_tokens":11}}`,
		`{"input_tokens":10,"output_tokens":20,"input_tokens_details":{"text_tokens":8,"image_tokens":3}}`,
		`{"input_tokens":10,"output_tokens":20,"input_tokens_details":{"cached_tokens_details":{"image_tokens":-1}}}`,
		`{"input_tokens":10,"output_tokens":20,"input_tokens_details":{"cached_tokens_details":{"image_tokens":"2"}}}`,
		`{"input_tokens":10,"output_tokens":20,"input_tokens_details":{"cached_tokens_details":{"image_tokens":1.5}}}`,
		`{"input_tokens":10,"output_tokens":20,"input_tokens_details":{"image_tokens":5,"cached_tokens":2,"cached_tokens_details":{"image_tokens":3}}}`,
		`{"input_tokens":10,"output_tokens":20,"output_tokens_details":{"text_tokens":15,"image_tokens":10}}`,
		`{"input_tokens":10,"output_tokens":20,"total_tokens":25}`,
	} {
		tr := &excelTestHTTP{do: func(*http.Request, string, int64, int) (*http.Response, error) {
			return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(excelImageResponseFixture(usage)))}, nil
		}}
		c, _ := excelTestContext("")
		_, err := excelImageServiceFixture(tr).forwardExcelImages(c.Request.Context(), c, excelImageAccountFixture(), excelImageTaskFixture(), "")
		require.Error(t, err, usage)
	}
}

func TestExcelImageJSONAndMultipartIngressPreserveN(t *testing.T) {
	for _, n := range []int{0, 1, 3} {
		task := excelImageTaskFixture()
		task.Endpoint = openAIImagesEditsEndpoint
		task.InputImageURLs = []string{"data:image/png;base64," + excelImageTestPNGBase64}
		if n > 0 {
			task.N = n
			task.ExplicitN = true
		}
		body, ct, err := buildExcelImageBody(task, "gpt-image-2", config.DefaultExcelConfig())
		require.NoError(t, err)
		c, _ := excelTestContext(string(body))
		c.Request.URL.Path = openAIImagesEditsEndpoint
		c.Request.Header.Set("Content-Type", ct)
		svc := &OpenAIGatewayService{}
		parsed, err := svc.ParseOpenAIImagesRequest(c, body)
		require.NoError(t, err)
		require.Equal(t, n > 0, parsed.ExplicitN)
		converted, err := OpenAIImagesRequestToTask(parsed, body)
		require.NoError(t, err)
		require.Equal(t, n > 0, converted.ExplicitN)
		require.Equal(t, n > 0, cloneOpenAIImageTask(converted).ExplicitN)
		require.Equal(t, n > 0, converted.ToImagesRequest().ExplicitN)
		_, outCT, err := buildExcelImageBody(converted, "gpt-image-2", config.DefaultExcelConfig())
		require.NoError(t, err)
		require.Contains(t, outCT, "multipart/form-data")
	}
	raw := []byte(`{"model":"gpt-image-2","prompt":"edit","n":3,"images":[{"image_url":"data:image/png;base64,` + excelImageTestPNGBase64 + `"}]}`)
	c, _ := excelTestContext(string(raw))
	c.Request.URL.Path = openAIImagesEditsEndpoint
	c.Request.Header.Set("Content-Type", "application/json")
	parsed, err := (&OpenAIGatewayService{}).ParseOpenAIImagesRequest(c, raw)
	require.NoError(t, err)
	task, err := OpenAIImagesRequestToTask(parsed, raw)
	require.NoError(t, err)
	_, ct, err := buildExcelImageBody(task, "gpt-image-2", config.DefaultExcelConfig())
	require.NoError(t, err)
	require.Contains(t, ct, "multipart/form-data")
}
