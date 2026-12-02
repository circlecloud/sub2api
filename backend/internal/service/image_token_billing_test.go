package service

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestImageTokenBillingMeasuredAndFallback(t *testing.T) {
	for _, tc := range []struct {
		name                          string
		enabled, measured, zero, free bool
		mode                          BillingMode
		want                          float64
		countBilling, imageEndpoint   bool
	}{
		{"measured_overrides_count_card", true, true, false, false, BillingModeToken, 0.000385, false, false},
		{"true_zero", true, true, true, false, BillingModeToken, 0, false, false},
		{"explicit_free_image_tokens", true, true, false, true, BillingModeToken, 0.000115, false, false},
		{"missing_details_fallback", true, false, false, false, BillingModeImage, 0.04, false, false},
		{"disabled_count_card", false, true, false, false, BillingModeImage, 0.04, false, false},
		{"count_billing_dedicated_measured", true, true, false, false, BillingModeImage, 0.04, true, true},
		{"count_billing_mixed_measured", true, true, false, false, BillingModeToken, 0.000385, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			enabled := tc.enabled
			group := &Group{ID: 1, ImageCountBilling: tc.countBilling, Extra: domain.GroupExtra{ImageTokenBillingEnabled: &enabled}, ModelPricing: []ChannelModelPricing{{Models: []string{"gpt-5.4"}, BillingMode: BillingModeImage, PerRequestPrice: floatPtr(0.04)}}}
			key := &APIKey{Group: group, GroupID: &group.ID}
			pricing := &ModelPricing{InputPricePerToken: 1e-6, OutputPricePerToken: 2e-6, ImageInputPricePerToken: 3e-6, ImageOutputPricePerToken: 4e-6, CacheReadPricePerToken: 0.5e-6, ImageCacheReadPricePerToken: 1e-6}
			if tc.free {
				pricing.ImageInputPricePerToken = 0
				pricing.ImageOutputPricePerToken = 0
				pricing.ImageInputPriceExplicit = true
				pricing.ImageOutputPriceExplicit = true
			}
			billing := &BillingService{fallbackPrices: map[string]*ModelPricing{"gpt-5.4": pricing}}
			svc := &OpenAIGatewayService{billingService: billing, resolver: NewModelPricingResolver(nil, billing)}
			usage := OpenAIUsage{InputTokens: 170, TextInputTokens: 70, ImageInputTokens: 100, OutputTokens: 40, ImageOutputTokens: 30, TextOutputTokens: 10, CacheReadInputTokens: 100, ImageCacheReadTokens: 50}
			if tc.zero {
				usage = OpenAIUsage{}
			}
			result := &OpenAIForwardResult{ImageEndpoint: tc.imageEndpoint, ImageCount: 1, ImageSize: "1K", UpstreamEndpoint: excelImagesEndpointPrefix + "generations", measuredImageUsage: &usage, imageUsagePresence: openAIImageUsagePresence{input: true, output: true, imageInput: tc.measured, imageOutput: tc.measured, imageCacheRead: true}}
			cost, err := svc.calculateOpenAIRecordUsageCost(context.Background(), result, key, []string{"gpt-5.4"}, 1, 1, 1, 1, UsageTokens{InputTokens: 999999}, "", nil, time.Time{})
			require.NoError(t, err)
			require.Equal(t, string(tc.mode), cost.BillingMode)
			require.InDelta(t, tc.want, cost.TotalCost, 1e-12)
			if tc.enabled && !tc.measured {
				require.Equal(t, "missing_trusted_image_tokens", result.imageBillingReason)
			}
		})
	}
}

func TestImageCountBillingPreservesNonExcelSizePricing(t *testing.T) {
	for _, measured := range []bool{false, true} {
		for _, tc := range []struct {
			name  string
			sizes []string
			want  float64
		}{
			{"mixed_sizes", []string{"2K", "4K"}, 1.0},
			{"missing_sizes", nil, 1.6},
		} {
			t.Run(fmt.Sprintf("measured_%t/%s", measured, tc.name), func(t *testing.T) {
				const model = "gpt-image-2"
				enabled := true
				group := &Group{ID: 1, ImageCountBilling: true, ImagePrice2K: floatPtr(0.2), ImagePrice4K: floatPtr(0.8), Extra: domain.GroupExtra{ImageTokenBillingEnabled: &enabled}}
				key := &APIKey{Group: group, GroupID: &group.ID}
				billing := &BillingService{}
				svc := &OpenAIGatewayService{billingService: billing}
				usage := OpenAIUsage{InputTokens: 10, TextInputTokens: 10, OutputTokens: 20, ImageOutputTokens: 20}
				result := &OpenAIForwardResult{ImageEndpoint: true, ImageCount: 2, ImageSize: "4K", ImageOutputSizes: tc.sizes, UpstreamEndpoint: openAIImagesGenerationsEndpoint}
				if measured {
					result.measuredImageUsage = &usage
					result.imageUsagePresence = openAIImageUsagePresence{input: true, output: true, imageInput: true, imageOutput: true}
				}
				require.Equal(t, measured, hasTrustedImageTokenUsage(result))
				cost, err := svc.calculateOpenAIRecordUsageCost(context.Background(), result, key, []string{model}, 1, 2, 1, 1, UsageTokens{}, "", nil, time.Time{})
				require.NoError(t, err)
				require.Equal(t, string(BillingModeImage), cost.BillingMode)
				require.InDelta(t, tc.want, cost.TotalCost, 1e-12)
				require.InDelta(t, tc.want*2, cost.ActualCost, 1e-12)
				require.InDelta(t, tc.want, cost.ImageOutputCost, 1e-12)
			})
		}
	}
}

func TestExcelImageCountBillingPreservesSizePricing(t *testing.T) {
	for _, tc := range []struct {
		name         string
		sizes        []string
		size         string
		defaultPrice *float64
		tokenPricing bool
		want         float64
		wantError    string
	}{
		{"free_tier", []string{"1K"}, "1K", floatPtr(1), false, 0, ""},
		{"mixed_image_sizes", []string{"1K", "2K"}, "2K", floatPtr(1), false, 0.2, ""},
		{"missing_actual_tier", []string{"4K"}, "4K", nil, false, 0, "count price is not configured for 4K"},
		{"token_channel_forced_count", []string{"1K"}, "1K", nil, true, 0.6, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const model = "gpt-image-2"
			imageTokenEnabled := !tc.tokenPricing
			pricing := ChannelModelPricing{Models: []string{model}, BillingMode: BillingModeImage, PerRequestPrice: tc.defaultPrice, Intervals: []PricingInterval{
				{TierLabel: "1K", PerRequestPrice: floatPtr(0)},
				{TierLabel: "2K", PerRequestPrice: floatPtr(0.2)},
			}}
			if tc.tokenPricing {
				pricing = ChannelModelPricing{Models: []string{model}, BillingMode: BillingModeToken, InputPrice: floatPtr(1e-6), OutputPrice: floatPtr(2e-6)}
			}
			group := &Group{ID: 1, ImageCountBilling: true, ImagePrice1K: floatPtr(0.6), Extra: domain.GroupExtra{ImageTokenBillingEnabled: &imageTokenEnabled}, ModelPricing: []ChannelModelPricing{pricing}}
			key := &APIKey{Group: group, GroupID: &group.ID}
			billing := &BillingService{fallbackPrices: map[string]*ModelPricing{model: {InputPricePerToken: 1e-6, OutputPricePerToken: 2e-6, ImageInputPricePerToken: 3e-6, ImageOutputPricePerToken: 4e-6}}}
			svc := &OpenAIGatewayService{billingService: billing, resolver: NewModelPricingResolver(nil, billing)}
			usage := OpenAIUsage{InputTokens: 10, TextInputTokens: 10, OutputTokens: 20, ImageOutputTokens: 20}
			result := &OpenAIForwardResult{ImageEndpoint: true, ImageCount: len(tc.sizes), ImageSize: tc.size, ImageOutputSizes: tc.sizes, UpstreamEndpoint: excelImagesEndpointPrefix + "generations", measuredImageUsage: &usage, imageUsagePresence: openAIImageUsagePresence{input: true, output: true, imageInput: true, imageOutput: true}}
			if tc.tokenPricing {
				require.False(t, svc.excelImagesHaveCountPricing(context.Background(), model, key))
			}
			cost, err := svc.calculateOpenAIRecordUsageCost(context.Background(), result, key, []string{model}, 1, 1, 1, 1, UsageTokens{}, "", nil, time.Time{})
			if tc.wantError != "" {
				require.ErrorContains(t, err, tc.wantError)
				require.Nil(t, cost)
				return
			}
			require.NoError(t, err)
			require.Equal(t, string(BillingModeImage), cost.BillingMode)
			require.InDelta(t, tc.want, cost.TotalCost, 1e-12)
			require.InDelta(t, tc.want, cost.ActualCost, 1e-12)
			require.Zero(t, cost.ImageOutputCost)
		})
	}
}

func TestExcelImageTokenBillingProtocolFailureWithCountFallback(t *testing.T) {
	const trustedUsage = `{"input_tokens":10,"output_tokens":20,"input_tokens_details":{"image_tokens":0},"output_tokens_details":{"image_tokens":20}}`
	for _, enabled := range []bool{true, false} {
		for _, data := range []string{`[]`, `[{"b64_json":"invalid"}]`} {
			t.Run(fmt.Sprintf("enabled_%t/data_%s", enabled, data), func(t *testing.T) {
				tr := &excelTestHTTP{do: func(*http.Request, string, int64, int) (*http.Response, error) {
					return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"data":` + data + `,"usage":` + trustedUsage + `}`))}, nil
				}}
				svc := excelImageServiceFixture(tr)
				group := &Group{ID: 1, ImageCountBilling: true, Extra: domain.GroupExtra{ImageTokenBillingEnabled: &enabled}, ModelPricing: []ChannelModelPricing{{Models: []string{"gpt-image-2"}, BillingMode: BillingModeImage, PerRequestPrice: floatPtr(0.04)}}}
				key := &APIKey{Group: group, GroupID: &group.ID}
				svc.resolver = newChannelPricingResolverForTest(t, group.ID, PlatformOpenAI, "gpt-image-2", ChannelModelPricing{BillingMode: BillingModeToken, InputPrice: floatPtr(1e-6), OutputPrice: floatPtr(2e-6), ImageInputPrice: floatPtr(1e-6), ImageOutputPrice: floatPtr(2e-6)})
				c, _ := excelTestContext("")
				c.Set("api_key", key)
				task := excelImageTaskFixture()
				result, err := svc.forwardExcelImages(c.Request.Context(), c, excelImageAccountFixture(), task, "")
				require.Error(t, err)
				require.NotNil(t, result)
				require.True(t, result.UpstreamError)
				require.Equal(t, enabled, result.BillableFailure)
				require.Zero(t, result.ImageCount)
				require.Equal(t, 1, tr.calls)
				if enabled {
					forward := openAIImageResultToForwardResult(task, result)
					require.True(t, hasTrustedImageTokenUsage(forward))
					cost, err := svc.calculateOpenAIRecordUsageCost(context.Background(), forward, key, []string{"gpt-image-2"}, 1, 1, 1, 1, UsageTokens{}, "", nil, time.Time{})
					require.NoError(t, err)
					require.Equal(t, string(BillingModeToken), cost.BillingMode)
					require.InDelta(t, 0.00005, cost.TotalCost, 1e-12)
					billingRepo := &openAIRecordUsageDedupBillingRepoStub{}
					recorder := newOpenAIRecordUsageServiceWithBillingRepoForTest(&openAIRecordUsageLogRepoStub{inserted: true}, billingRepo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{}, nil)
					recorder.billingService, recorder.resolver, recorder.accountRepo = svc.billingService, svc.resolver, svc.accountRepo
					input := &OpenAIRecordUsageInput{Result: forward, APIKey: key, User: &User{ID: 2}, Account: excelImageAccountFixture()}
					first, err := recorder.RecordUsageWithResult(context.Background(), input)
					require.NoError(t, err)
					require.True(t, first.Billing.Applied)
					require.InDelta(t, 0.00005, first.UsageLog.TotalCost, 1e-12)
					second, err := recorder.RecordUsageWithResult(context.Background(), input)
					require.NoError(t, err)
					require.False(t, second.Billing.Applied)
					require.Len(t, billingRepo.fingerprints, 1)
				}
			})
		}
	}
}

func TestExcelImageTokenBillingDeferredCountTierValidation(t *testing.T) {
	for _, tc := range []struct {
		name, usage, tier string
		enabled           bool
		price             *float64
		wantError         bool
	}{
		{"trusted_usage", `{"input_tokens":10,"output_tokens":20,"input_tokens_details":{"image_tokens":0},"output_tokens_details":{"image_tokens":20}}`, "2K", true, floatPtr(0.04), false},
		{"missing_usage_missing_actual_tier", "", "2K", true, floatPtr(0.04), true},
		{"missing_usage_unpriced_actual_tier", "", "1K", true, nil, true},
		{"missing_usage_free_actual_tier", "", "1K", true, floatPtr(0), false},
		{"disabled_requires_all_auto_tiers", "", "2K", false, floatPtr(0.04), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tr := &excelTestHTTP{do: func(*http.Request, string, int64, int) (*http.Response, error) {
				return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(excelImageResponseFixture(tc.usage)))}, nil
			}}
			svc := excelImageServiceFixture(tr)
			group := &Group{ID: 1, Extra: domain.GroupExtra{ImageTokenBillingEnabled: &tc.enabled}, ModelPricing: []ChannelModelPricing{{Models: []string{"gpt-image-2"}, BillingMode: BillingModeImage, Intervals: []PricingInterval{{TierLabel: tc.tier, PerRequestPrice: tc.price}}}}}
			key := &APIKey{Group: group, GroupID: &group.ID}
			svc.resolver = newChannelPricingResolverForTest(t, group.ID, PlatformOpenAI, "gpt-image-2", ChannelModelPricing{BillingMode: BillingModeToken, InputPrice: floatPtr(1e-6), OutputPrice: floatPtr(2e-6), ImageInputPrice: floatPtr(1e-6), ImageOutputPrice: floatPtr(2e-6)})
			c, _ := excelTestContext("")
			c.Set("api_key", key)
			task := excelImageTaskFixture()
			task.Size = "auto"
			result, err := svc.forwardExcelImages(c.Request.Context(), c, excelImageAccountFixture(), task, "")
			if !tc.enabled {
				require.ErrorContains(t, err, "count price is not configured for 1K")
				require.Zero(t, tr.calls)
				return
			}
			require.NoError(t, err)
			require.Equal(t, 1, tr.calls)
			forward := openAIImageResultToForwardResult(task, result)
			repo := &openAIRecordUsageLogRepoStub{inserted: true}
			recorder := newOpenAIRecordUsageServiceForTest(repo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{}, nil)
			recorder.billingService, recorder.resolver, recorder.accountRepo = svc.billingService, svc.resolver, svc.accountRepo
			recorded, err := recorder.RecordUsageWithResult(context.Background(), &OpenAIRecordUsageInput{Result: forward, APIKey: key, User: &User{ID: 2}, Account: excelImageAccountFixture()})
			if tc.wantError {
				require.ErrorContains(t, err, "count price is not configured for 1K")
				require.Zero(t, repo.calls)
				return
			}
			require.NoError(t, err)
			require.NotNil(t, recorded.UsageLog)
			if tc.usage == "" {
				require.Zero(t, recorded.UsageLog.TotalCost)
				require.Equal(t, "missing_trusted_image_tokens", forward.imageBillingReason)
			} else {
				require.InDelta(t, 0.00005, recorded.UsageLog.TotalCost, 1e-12)
			}
		})
	}
}

func TestImageTokenBillingTokenCardWithoutDetailsUsesDefaultImagePrice(t *testing.T) {
	enabled := true
	group := &Group{ID: 1, Extra: domain.GroupExtra{ImageTokenBillingEnabled: &enabled}, ModelPricing: []ChannelModelPricing{{Models: []string{"custom-image"}, BillingMode: BillingModeToken, InputPrice: floatPtr(1), OutputPrice: floatPtr(2)}}}
	billing := &BillingService{}
	svc := &OpenAIGatewayService{billingService: billing, resolver: NewModelPricingResolver(nil, billing)}
	key := &APIKey{Group: group, GroupID: &group.ID}
	result := &OpenAIForwardResult{ImageCount: 1, ImageSize: "1K", UpstreamEndpoint: excelImagesEndpointPrefix + "generations"}
	cost, err := svc.calculateOpenAIRecordUsageCost(context.Background(), result, key, []string{"custom-image"}, 3, 2, 1, 1, UsageTokens{InputTokens: 100, OutputTokens: 100}, "", nil, time.Time{})
	require.NoError(t, err)
	require.Equal(t, string(BillingModeImage), cost.BillingMode)
	require.InDelta(t, defaultImageGenerationPrice, cost.TotalCost, 1e-12)
	require.InDelta(t, 2*defaultImageGenerationPrice, cost.ActualCost, 1e-12)
	require.Zero(t, cost.InputCost)
	require.Zero(t, cost.OutputCost)
}

func TestImageTokenBillingTokenPricingResolution(t *testing.T) {
	billing := &BillingService{fallbackPrices: map[string]*ModelPricing{"known-image": {InputPricePerToken: 1, OutputPricePerToken: 2, ImageInputPricePerToken: 3, ImageOutputPricePerToken: 4}}}
	resolver := NewModelPricingResolver(nil, billing)
	group := &Group{ModelPricing: []ChannelModelPricing{{Models: []string{"known-image"}, BillingMode: BillingModeToken, ImageInputPrice: floatPtr(0), ImageOutputPrice: floatPtr(0)}}}
	resolved := resolver.ResolveImageTokens(context.Background(), PricingInput{Model: "known-image", Group: group})
	cost, err := billing.CalculateCostUnified(CostInput{Model: "known-image", Resolved: resolved, Resolver: resolver, Tokens: UsageTokens{InputTokens: 10, ImageInputTokens: 10, OutputTokens: 10, ImageOutputTokens: 10}, RateMultiplier: 1})
	require.NoError(t, err)
	require.Zero(t, cost.TotalCost)
	group.ModelPricing = []ChannelModelPricing{{Models: []string{"unknown-image"}, BillingMode: BillingModeImage, PerRequestPrice: floatPtr(0.1)}}
	resolved = resolver.ResolveImageTokens(context.Background(), PricingInput{Model: "unknown-image", Group: group})
	_, err = billing.CalculateCostUnified(CostInput{Model: "unknown-image", Resolved: resolved, Resolver: resolver, RateMultiplier: 1})
	require.ErrorIs(t, err, ErrModelPricingUnavailable)
	enabled := true
	group.Extra.ImageTokenBillingEnabled = &enabled
	repo := &openAIRecordUsageLogRepoStub{inserted: true}
	svc := newOpenAIRecordUsageServiceForTest(repo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{}, nil)
	svc.billingService, svc.resolver = billing, resolver
	usage := OpenAIUsage{InputTokens: 1, ImageInputTokens: 1, OutputTokens: 1, ImageOutputTokens: 1}
	result := &OpenAIForwardResult{Model: "unknown-image", ImageCount: 1, Usage: usage, measuredImageUsage: &usage, imageUsagePresence: openAIImageUsagePresence{input: true, output: true, imageInput: true, imageOutput: true}}
	_, err = svc.RecordUsageWithResult(context.Background(), &OpenAIRecordUsageInput{Result: result, APIKey: &APIKey{ID: 1, Group: group}, User: &User{ID: 2}, Account: &Account{ID: 3, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}})
	require.ErrorIs(t, err, ErrModelPricingUnavailable)
	require.Zero(t, repo.calls)
}

func TestImageTokenBillingRawSnapshotAndPresence(t *testing.T) {
	task := excelImageTaskFixture()
	result := &OpenAIImageResult{UpstreamProtocol: OpenAIImageProtocolImages, Images: []OpenAIImageArtifact{{Width: 1024, Height: 1024}}}
	applyOpenAIImageTokenUsageFallback(task, result)
	require.NotNil(t, result.measuredImageUsage)
	require.Zero(t, result.measuredImageUsage.ImageOutputTokens)
	require.Positive(t, result.Usage.ImageOutputTokens)
	forward := openAIImageResultToForwardResult(task, result)
	require.False(t, hasTrustedImageTokenUsage(forward))
	applyOpenAIImageTokenUsageFallback(task, result)
	require.Zero(t, result.measuredImageUsage.ImageOutputTokens)
	for _, raw := range []string{`null`, `-1`, `1.2`, `"0"`} {
		value := gjson.Parse(`{"input_tokens":0,"output_tokens":0,"input_tokens_details":{"image_tokens":` + raw + `},"output_tokens_details":{"image_tokens":0}}`)
		forward.measuredImageUsage = &OpenAIUsage{}
		forward.imageUsagePresence = imageUsagePresence(value)
		require.False(t, hasTrustedImageTokenUsage(forward), raw)
	}
	usage := OpenAIUsage{ImageCacheReadTokens: 50}
	presence := openAIImageUsagePresence{imageCacheRead: true}
	mergeImageUsageSnapshot(&usage, &presence, OpenAIUsage{}, imageUsagePresence(gjson.Parse(`{"input_tokens_details":{"cached_tokens_details":{"image_tokens":0}}}`)))
	require.Zero(t, usage.ImageCacheReadTokens)
	require.True(t, presence.imageCacheRead)
	usage.CacheReadInputTokens, usage.CacheCreationInputTokens, usage.TextOutputTokens = 100, 30, 50
	declared := imageUsagePresence(gjson.Parse(`{"input_tokens_details":{"cached_tokens":0,"cache_write_tokens":0},"output_tokens_details":{"text_tokens":0}}`))
	mergeImageUsageSnapshot(&usage, &presence, OpenAIUsage{}, declared)
	require.Zero(t, usage.CacheReadInputTokens)
	require.Zero(t, usage.CacheCreationInputTokens)
	require.Zero(t, usage.TextOutputTokens)
	presence.imageOutput = true
	mergeImageUsageSnapshot(&usage, &presence, OpenAIUsage{OutputTokens: 9, ImageOutputTokens: 9}, nativeImageUsagePresence(gjson.Parse(`{"output_tokens":9}`)))
	require.Equal(t, 9, usage.OutputTokens)
	require.Zero(t, usage.ImageOutputTokens)
}

func TestImageTokenBillingMeasuredLogMatchesCost(t *testing.T) {
	repo := &openAIRecordUsageLogRepoStub{inserted: true}
	svc := newOpenAIRecordUsageServiceForTest(repo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{}, nil)
	enabled := true
	group := &Group{ID: 1, RateMultiplier: 1, Extra: domain.GroupExtra{ImageTokenBillingEnabled: &enabled}}
	key := &APIKey{ID: 1, UserID: 2, GroupID: &group.ID, Group: group}
	usage := OpenAIUsage{InputTokens: 170, TextInputTokens: 70, ImageInputTokens: 100, OutputTokens: 40, TextOutputTokens: 10, ImageOutputTokens: 30, CacheReadInputTokens: 100, ImageCacheReadTokens: 50}
	svc.billingService = &BillingService{fallbackPrices: map[string]*ModelPricing{"gpt-5.4": {InputPricePerToken: 1e-6, OutputPricePerToken: 2e-6, ImageInputPricePerToken: 3e-6, ImageOutputPricePerToken: 4e-6, CacheReadPricePerToken: 0.5e-6, ImageCacheReadPricePerToken: 1e-6}}}
	svc.resolver = NewModelPricingResolver(nil, svc.billingService)
	result := &OpenAIForwardResult{Model: "gpt-5.4", RequestID: "image-token-cache", ImageCount: 1, Usage: OpenAIUsage{InputTokens: 999999}, measuredImageUsage: &usage, imageUsagePresence: openAIImageUsagePresence{input: true, output: true, imageInput: true, imageOutput: true, imageCacheRead: true}, ImageInputCount: 1, FileInputCount: 2}
	recorded, err := svc.RecordUsageWithResult(context.Background(), &OpenAIRecordUsageInput{Result: result, APIKey: key, User: &User{ID: 2}, Account: &Account{ID: 3, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, RateMultiplier: floatPtr(1)}})
	require.NoError(t, err)
	require.Equal(t, 20, recorded.UsageLog.TextInputTokens)
	require.Equal(t, 50, recorded.UsageLog.ImageInputTokens)
	require.Equal(t, 2, recorded.UsageLog.FileInputCount)
	require.InDelta(t, 0.000385, recorded.UsageLog.TotalCost, 1e-12)
	require.InDelta(t, 0.000150, recorded.UsageLog.ImageInputCost, 1e-12)
}

func TestImageTokenBillingCacheClassificationAndExcelUsage(t *testing.T) {
	text, image := adjustOpenAIInputBreakdownForCache(70, 100, 70, 100, 50)
	require.Equal(t, 20, text)
	require.Equal(t, 50, image)
	var raw map[string]any
	require.NoError(t, json.Unmarshal([]byte(`{"input_tokens":170,"output_tokens":40,"input_tokens_details":{"text_tokens":70,"image_tokens":100,"cached_tokens":100,"cache_write_tokens":3,"cached_tokens_details":{"image_tokens":50}},"output_tokens_details":{"text_tokens":10,"image_tokens":30}}`), &raw))
	usage := excelUsage(raw)
	require.Equal(t, 70, usage.TextInputTokens)
	require.Equal(t, 100, usage.ImageInputTokens)
	require.Equal(t, 50, usage.ImageCacheReadTokens)
	require.Equal(t, 3, usage.CacheCreationInputTokens)
	require.Equal(t, 10, usage.TextOutputTokens)
	require.Equal(t, 30, usage.ImageOutputTokens)
}

func TestExcelImageInputMediaSnapshot(t *testing.T) {
	for _, withImage := range []bool{false, true} {
		task := excelImageTaskFixture()
		task.Downstream = OpenAIImageProtocolResponses
		refs := `{"type":"input_file","filename":"one.txt","file_data":"data:text/plain;base64,b25l"},{"type":"input_file","filename":"two.txt","file_data":"data:text/plain;base64,dHdv"}`
		wantImages := 0
		if withImage {
			refs += `,{"type":"input_image","image_url":"data:image/png;base64,` + excelImageTestPNGBase64 + `"}`
			wantImages = 1
		}
		task.Body = []byte(`{"model":"gpt-image-2","prompt":"draw a cat","input":[{"role":"user","content":[` + refs + `]}]}`)
		ingress, err := ParseOpenAIResponsesImageTask(task.Body)
		require.NoError(t, err)
		require.Equal(t, openAIImagesEditsEndpoint, ingress.Endpoint)
		preparedIngress, err := prepareExcelImageTask(ingress)
		require.NoError(t, err)
		require.Equal(t, &[2]int{wantImages, 2}, preparedIngress.excelInputMediaCounts)
		// Retain Body-only references while using the real ingress route selection.
		task.Endpoint = ingress.Endpoint
		prepared, err := prepareExcelImageTask(task)
		require.NoError(t, err)
		require.Equal(t, &[2]int{wantImages, 2}, prepared.excelInputMediaCounts)
		twice, err := prepareExcelImageTask(prepared)
		require.NoError(t, err)
		require.Equal(t, prepared.excelInputMediaCounts, twice.excelInputMediaCounts)
		cloned := cloneOpenAIImageTask(prepared)
		cloned.excelInputMediaCounts[1] = 99
		require.Equal(t, 2, prepared.excelInputMediaCounts[1], "clone owns its media snapshot")
		tr := &excelTestHTTP{do: func(*http.Request, string, int64, int) (*http.Response, error) {
			return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(excelImageResponseFixture(`{"input_tokens":1,"output_tokens":1}`)))}, nil
		}}
		c, _ := excelTestContext("")
		result, err := excelImageServiceFixture(tr).forwardExcelImages(c.Request.Context(), c, excelImageAccountFixture(), twice, "")
		require.NoError(t, err)
		forward := openAIImageResultToForwardResult(twice, result)
		require.Equal(t, wantImages, forward.ImageInputCount)
		require.Equal(t, 2, forward.FileInputCount)
		require.NotNil(t, forward.FirstByteMs)
		require.Nil(t, forward.FirstTokenMs)
	}
}
