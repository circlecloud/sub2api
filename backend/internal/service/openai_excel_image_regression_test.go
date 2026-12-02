package service

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestExcelImageGenerationRealJSONIngress(t *testing.T) {
	for _, raw := range []string{`{"model":"gpt-image-2","prompt":"draw a cat"}`, `{"model":"gpt-image-2","prompt":"draw a cat","n":3}`} {
		tr := &excelTestHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
			require.Nil(t, req.GetBody)
			body, err := io.ReadAll(req.Body)
			require.NoError(t, err)
			require.Equal(t, "draw a cat", gjson.GetBytes(body, "prompt").String())
			require.Equal(t, gjson.Get(raw, "n").Exists(), gjson.GetBytes(body, "n").Exists())
			return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(excelImageResponseFixture(`{"input_tokens":10,"output_tokens":20}`)))}, nil
		}}
		svc := excelImageServiceFixture(tr)
		c, rec := excelTestContext(raw)
		c.Request.URL.Path = openAIImagesGenerationsEndpoint
		c.Request.Header.Set("Content-Type", "application/json")
		parsed, err := svc.ParseOpenAIImagesRequest(c, []byte(raw))
		require.NoError(t, err)
		task, err := OpenAIImagesRequestToTask(parsed, []byte(raw))
		require.NoError(t, err)
		parent, shadow, _ := excelResourceAccounts()
		parent.Schedulable = false
		shadow.Credentials = excelImageAccountFixture().Credentials
		const gid = int64(91827)
		shadow.GroupIDs = []int64{gid}
		svc.accountRepo = &schedulerTestOpenAIAccountRepo{accounts: []Account{*parent, *shadow}}
		svc.cache = &schedulerTestGatewayCache{sessionBindings: map[string]int64{}}
		ctx := WithExcelImageAdmissionTask(WithOpenAIImagesEndpoint(WithOpenAIImageGenerationIntent(c.Request.Context())), task)
		groupID := gid
		selected, _, err := svc.SelectAccountWithSchedulerForImagesEndpoint(ctx, &groupID, "", task.Model, nil, OpenAIEndpointCapabilityImagesGenerations, OpenAIImagesCapabilityNative)
		require.NoError(t, err)
		require.Equal(t, shadow.ID, selected.Account.ID)
		if selected.ReleaseFunc != nil {
			defer selected.ReleaseFunc()
		}
		parent.Credentials = excelTestParent().Credentials
		svc.accountRepo = &excelResourceAccountRepo{parent: parent, route: shadow}
		plan, err := PlanOpenAIImageRoute(OpenAIImageRoutePlanInput{Task: task, Account: selected.Account})
		require.NoError(t, err)
		result, err := svc.ForwardOpenAIImageByRoute(ctx, c, selected.Account, task, plan, "")
		require.NoError(t, err)
		require.Equal(t, 1, result.ImageCount)
		require.Equal(t, 1, tr.calls)
		require.Equal(t, 200, rec.Code)
	}
	for _, field := range []string{"image", "images", "file_id"} {
		task := excelImageTaskFixture()
		task.Body = []byte(`{"model":"gpt-image-2","prompt":"draw","` + field + `":[]}`)
		require.Error(t, validateExcelImageTask(task))
	}
}

type excelImageErrorBody struct {
	err    error
	closed bool
}

func (b *excelImageErrorBody) Read([]byte) (int, error) { return 0, b.err }
func (b *excelImageErrorBody) Close() error             { b.closed = true; return nil }

func TestExcelImageResponseReadCancellationAndTimeout(t *testing.T) {
	for _, cause := range []error{context.Canceled, context.DeadlineExceeded, io.ErrUnexpectedEOF} {
		body := &excelImageErrorBody{err: cause}
		tr := &excelTestHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
			require.Nil(t, req.GetBody)
			return &http.Response{StatusCode: 200, Header: http.Header{}, Body: body}, nil
		}}
		c, _ := excelTestContext("")
		result, err := excelImageServiceFixture(tr).forwardExcelImages(c.Request.Context(), c, excelImageAccountFixture(), excelImageTaskFixture(), "")
		require.Error(t, err)
		require.Nil(t, result)
		require.True(t, body.closed)
		require.Equal(t, 1, tr.calls)
		var failover *UpstreamFailoverError
		require.False(t, errors.As(err, &failover))
		if cause == context.Canceled {
			require.ErrorIs(t, err, context.Canceled)
		} else {
			var upstream *OpenAIImagesUpstreamError
			require.ErrorAs(t, err, &upstream)
			if cause == context.DeadlineExceeded {
				require.Equal(t, 504, upstream.StatusCode)
			} else {
				require.Equal(t, 502, upstream.StatusCode)
			}
		}
	}
}

func TestExcelImageRejectsCorruptPixelsAndDropsUpstreamURL(t *testing.T) {
	good, err := base64.StdEncoding.DecodeString(excelImageTestPNGBase64)
	require.NoError(t, err)
	corrupt := append([]byte(nil), good...)
	corrupt[len(corrupt)-16] ^= 1
	for _, invalid := range [][]byte{good[:len(good)-12], corrupt} {
		require.NotEmpty(t, invalid)
		_, err := validateExcelImageBytes(invalid)
		require.Error(t, err)
		task := excelImageTaskFixture()
		task.Endpoint = openAIImagesEditsEndpoint
		task.Uploads = []OpenAIImagesUpload{{FieldName: "image", ContentType: "image/png", Data: invalid}}
		_, _, err = buildExcelImageBody(task, "gpt-image-2", config.DefaultExcelConfig())
		require.Error(t, err)
		tr := &excelTestHTTP{do: func(*http.Request, string, int64, int) (*http.Response, error) {
			return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"data":[{"b64_json":"` + base64.StdEncoding.EncodeToString(invalid) + `"}],"usage":{"input_tokens":10,"output_tokens":20}}`))}, nil
		}}
		c, _ := excelTestContext("")
		result, err := excelImageServiceFixture(tr).forwardExcelImages(c.Request.Context(), c, excelImageAccountFixture(), excelImageTaskFixture(), "")
		require.Error(t, err)
		require.NotNil(t, result)
		require.True(t, result.BillableFailure)
		require.Zero(t, result.ImageCount)
		require.Equal(t, 10, result.Usage.InputTokens)
	}
	tr := &excelTestHTTP{do: func(*http.Request, string, int64, int) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"data":[{"b64_json":"` + excelImageTestPNGBase64 + `","url":"https://untrusted.invalid/image.png"}],"usage":{"input_tokens":0,"output_tokens":0}}`))}, nil
	}}
	c, _ := excelTestContext("")
	result, err := excelImageServiceFixture(tr).forwardExcelImages(c.Request.Context(), c, excelImageAccountFixture(), excelImageTaskFixture(), "")
	require.NoError(t, err)
	require.Empty(t, result.Images[0].URL)
	require.Empty(t, result.Images[0].PublicURL)
}

func TestExcelImageCountPricingRequiresApplicablePrice(t *testing.T) {
	for _, tc := range []struct {
		name    string
		price   ChannelModelPricing
		allowed bool
		want    float64
	}{
		{"unmatched", ChannelModelPricing{BillingMode: BillingModeImage, Intervals: []PricingInterval{{TierLabel: "4K", MinTokens: 100, PerRequestPrice: floatPtr(1)}}}, false, 0},
		{"free_default", ChannelModelPricing{BillingMode: BillingModeImage, PerRequestPrice: floatPtr(0)}, true, 0},
		{"free_tier", ChannelModelPricing{BillingMode: BillingModeImage, PerRequestPrice: floatPtr(1), Intervals: []PricingInterval{{TierLabel: "1K", PerRequestPrice: floatPtr(0)}}}, true, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tr := &excelTestHTTP{do: func(*http.Request, string, int64, int) (*http.Response, error) {
				return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(excelImageResponseFixture("")))}, nil
			}}
			svc := excelImageServiceFixture(tr)
			gid := int64(193)
			key := &APIKey{GroupID: &gid, Group: &Group{ID: gid, Platform: PlatformOpenAI}}
			svc.resolver = newChannelPricingResolverForTest(t, gid, PlatformOpenAI, "gpt-image-2", tc.price)
			c, _ := excelTestContext("")
			c.Set("api_key", key)
			task := excelImageTaskFixture()
			task.Size = "1024x1024"
			_, err := svc.forwardExcelImages(c.Request.Context(), c, excelImageAccountFixture(), task, "")
			if !tc.allowed {
				require.Error(t, err)
				require.Zero(t, tr.calls)
				return
			}
			require.NoError(t, err)
			cost, err := svc.calculateExcelImageCountCost(context.Background(), "gpt-image-2", key, 1, "1024x1024", 1)
			require.NoError(t, err)
			require.Equal(t, tc.want, cost.TotalCost)
		})
	}
}
