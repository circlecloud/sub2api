package service

import (
	"context"
	"net/http"

	"github.com/Wei-Shaw/sub2api/internal/exceldashboard"
)

// StartExcelDashboardAccount binds the shadow route before its local validation.
func StartExcelDashboardAccount(ctx context.Context, account *Account) {
	if account != nil && account.IsBasispointsExcelShadow() {
		exceldashboard.Start(ctx, account.ID, account.Name)
	}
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
