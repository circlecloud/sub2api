package service

import (
	"context"
	"net/http"

	"github.com/Wei-Shaw/sub2api/internal/exceldashboard"
	"github.com/tidwall/gjson"
)

// StartExcelDashboardAccount binds the selected Excel text route before local validation.
func StartExcelDashboardAccount(ctx context.Context, account *Account) {
	startExcelDashboardAccount(ctx, account, exceldashboard.CaptureText)
}

// StartExcelDashboardImageAccount binds the selected Excel image execution path.
func StartExcelDashboardImageAccount(ctx context.Context, account *Account) {
	startExcelDashboardAccount(ctx, account, exceldashboard.CaptureImage)
}

// StartExcelDashboardToolAccount uses the same forced-task check as Responses
// and Chat forwarding. Ordinary multimodal text requests follow the text path.
func StartExcelDashboardToolAccount(ctx context.Context, account *Account) {
	if openAIForcedImageToolTaskFromContext(ctx) != nil {
		StartExcelDashboardImageAccount(ctx, account)
		return
	}
	StartExcelDashboardAccount(ctx, account)
}

func startExcelDashboardAccount(ctx context.Context, account *Account, kind exceldashboard.CaptureKind) {
	if account != nil && account.IsBasispointsExcelShadow() {
		exceldashboard.StartKind(ctx, kind, account.ID, account.Name)
	}
}

// IsExcelDashboardImageIngress identifies explicit image requests that fail
// before a path is selected. A complete model or tool choice may be available
// even when the rest of the JSON is malformed.
func IsExcelDashboardImageIngress(body []byte, specialFormatSupported bool) bool {
	if IsOpenAIImageGenerationModel(gjson.GetBytes(body, "model").Str) {
		return true
	}
	choice := gjson.GetBytes(body, "tool_choice")
	return (gjson.Valid(choice.Raw) && openAIJSONToolChoiceSelectsExplicitImageGeneration(choice)) ||
		(specialFormatSupported && IsOpenAIImageSpecialFormatRequest(body))
}

// HasExcelDashboardCandidate reuses the OpenAI account inventory only when an
// authenticated gateway request has already failed ingress parsing.
func (s *OpenAIGatewayService) HasExcelDashboardCandidate(ctx context.Context, groupID int64) bool {
	if s == nil || groupID <= 0 || ctx.Err() != nil {
		return false
	}
	var accounts []Account
	var err error
	if s.schedulerSnapshot != nil {
		accounts, _, err = s.schedulerSnapshot.ListSchedulableAccounts(ctx, &groupID, PlatformOpenAI, false)
	} else if s.accountRepo != nil {
		accounts, err = s.listSchedulableAccountsFromDBForPlatform(ctx, &groupID, PlatformOpenAI)
	}
	if err != nil {
		return false
	}
	for i := range accounts {
		if accounts[i].IsBasispointsExcelShadow() {
			return true
		}
	}
	return false
}

type excelDashboardHTTPKindKey struct{}

func WithExcelDashboardHTTPKind(req *http.Request, kind string) *http.Request {
	return req.WithContext(context.WithValue(req.Context(), excelDashboardHTTPKindKey{}, kind))
}

func ExcelDashboardHTTPKind(ctx context.Context) string {
	kind, _ := ctx.Value(excelDashboardHTTPKindKey{}).(string)
	return kind
}

func captureExcelDashboardHTTP(upstream HTTPUpstream, req *http.Request, kind string, send func(*http.Request) (*http.Response, error)) (*http.Response, error) {
	if !exceldashboard.Enabled(req.Context()) {
		return send(req)
	}
	if _, native := upstream.(interface{ ExcelDashboardCaptureAtTransport() }); native {
		return send(WithExcelDashboardHTTPKind(req, kind))
	}
	return exceldashboard.CaptureHTTP(req.Context(), kind, req, func() (*http.Response, error) { return send(req) })
}

func (s *OpenAIGatewayService) doDashboardCountTokensUpstream(req *http.Request, proxy string, account *Account) (*http.Response, error) {
	if account.IsBasispointsExcelShadow() && exceldashboard.Enabled(req.Context()) {
		req = WithExcelDashboardHTTPKind(req, "initial")
	}
	return s.doOpenAIUpstream(req, proxy, account)
}

func recordExcelDashboardError(ctx context.Context, stage string, err error) {
	if err != nil {
		exceldashboard.RecordError(ctx, exceldashboard.Error{Stage: stage, Err: err})
	}
}
