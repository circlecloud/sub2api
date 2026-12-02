package service

import (
	"context"
	"net/http"

	"github.com/Wei-Shaw/sub2api/internal/pkg/proberequest"
)

func (s *OpenAIGatewayService) resolveOpenAIRequestProxyURL(ctx context.Context, account *Account, req *http.Request) (string, error) {
	return s.ResolveAccountProxyURL(ctx, account, req.URL.String())
}

// prepareOpenAIAccountTestRequest resolves the account's ordinary request proxy.
func (s *AccountTestService) prepareOpenAIAccountTestRequest(req *http.Request, account *Account) (string, error) {
	gateway := s.openaiGatewayService
	if gateway == nil {
		gateway = &OpenAIGatewayService{proxyResolver: s.proxyResolver, settingService: s.settingService}
	}
	return gateway.resolveOpenAIRequestProxyURL(req.Context(), account, req)
}

func (s *OpenAIGatewayService) SetPluginManager(manager *PluginManager) {
	s.pluginManager = manager
}

// doOpenAIUpstream 只在 OpenAI OAuth 能力绑定已启用时把真实请求交给插件。
// 插件返回标准 http.Response，响应解析、错误映射、SSE 和计费仍由现有核心链处理。
func (s *OpenAIGatewayService) doOpenAIUpstream(request *http.Request, proxyURL string, account *Account) (*http.Response, error) {
	return s.doOpenAIUpstreamWithRouterGuard(request, proxyURL, account, true)
}

// doOpenAIHTTPUpstream retains the direct transport used by compatibility endpoints.
func (s *OpenAIGatewayService) doOpenAIHTTPUpstream(request *http.Request, proxyURL string, account *Account) (*http.Response, error) {
	return s.doOpenAIUpstreamWithRouterGuard(request, proxyURL, account, false)
}

func (s *OpenAIGatewayService) doOpenAIUpstreamWithRouterGuard(request *http.Request, proxyURL string, account *Account, usePlugin bool) (response *http.Response, err error) {
	isSIWC := account.IsOpenAISiwc()
	if isSIWC {
		request, err = rebuildOpenAISiwcUpstreamHeaders(request, account.ID)
		if err != nil {
			return nil, err
		}
	}
	var snapshot *ModelRouterBlockSnapshot
	var model string
	if account != nil && account.Platform == PlatformOpenAI {
		snapshot = s.settingService.GetOpenAIModelRouterBlockSnapshot(request.Context())
		if len(snapshot.pairs) > 0 {
			model = openAIOutboundRequestModel(request)
		}
	}
	var cancel context.CancelFunc
	if snapshot != nil && len(snapshot.pairs) > 0 {
		var ctx context.Context
		ctx, cancel = context.WithCancel(request.Context())
		request = request.Clone(ctx)
	}
	defer func() {
		if response != nil {
			// SIWC settlement needs the exact request snapshot even when the
			// upstream adapter supplies a different response.Request.
			if isSIWC || response.Request == nil || ExcelDashboardHTTPKind(request.Context()) == "" {
				response.Request = request
			}
			if response.StatusCode >= http.StatusOK && response.StatusCode < http.StatusMultipleChoices {
				s.ObserveCodexUsageHeaders(request.Context(), codexQuotaAccountForRequest(account, request.Header), response.Header)
			}
		}
		if err == nil {
			s.guardOpenAIModelRouterResponse(request, response, account, snapshot, model)
		}
		if cancel != nil {
			if response == nil || response.Body == nil {
				cancel()
			} else if guard, ok := response.Body.(*openAIModelRouterBody); ok {
				guard.cancel = cancel
			} else {
				response.Body = &openAIRequestContextReadCloser{ReadCloser: response.Body, cleanup: cancel}
			}
		}
	}()
	rememberAccountTestDiagnosticProxy(request, proxyURL)
	return observeAccountTestExchange(request, func() (*http.Response, error) {
		if usePlugin && s.pluginManager != nil {
			if proberequest.Enabled(request.Context()) && s.pluginManager.ShouldRouteOpenAIOAuth(account) {
				return nil, proberequest.ErrUnsupportedTransport
			}
			response, handled, err := s.pluginManager.RoundTripOpenAIOAuth(request.Context(), request, proxyURL, account)
			if handled {
				return response, err
			}
		}
		send := func(req *http.Request) (*http.Response, error) {
			return s.httpUpstream.Do(req, proxyURL, account.ID, account.Concurrency)
		}
		if kind := ExcelDashboardHTTPKind(request.Context()); kind != "" {
			return captureExcelDashboardHTTP(s.httpUpstream, request, kind, send)
		}
		return send(request)
	})
}

// doOpenAIAccountTestUpstream 让 OpenAI OAuth 账号测试与真实转发使用同一插件路径。
// API Key 和未命中插件的账号保持各自原有的 HTTPUpstream 行为。
func (s *AccountTestService) doOpenAIAccountTestUpstream(request *http.Request, proxyURL string, account *Account, useTLSFallback bool) (*http.Response, error) {
	rememberAccountTestDiagnosticProxy(request, proxyURL)
	return observeAccountTestExchange(request, func() (*http.Response, error) {
		return s.doOpenAIAccountTestUpstreamRaw(request, proxyURL, account, useTLSFallback)
	})
}

func (s *AccountTestService) doOpenAIAccountTestUpstreamRaw(
	request *http.Request,
	proxyURL string,
	account *Account,
	useTLSFallback bool,
) (*http.Response, error) {
	if s.pluginManager != nil {
		if proberequest.Enabled(request.Context()) && s.pluginManager.ShouldRouteOpenAIOAuth(account) {
			return nil, proberequest.ErrUnsupportedTransport
		}
		response, handled, err := s.pluginManager.RoundTripOpenAIOAuth(request.Context(), request, proxyURL, account)
		if handled {
			return response, err
		}
	}
	if useTLSFallback {
		return s.httpUpstream.DoWithTLS(
			request,
			proxyURL,
			account.ID,
			account.Concurrency,
			s.tlsFPProfileService.ResolveTLSProfile(account),
		)
	}
	return s.httpUpstream.Do(request, proxyURL, account.ID, account.Concurrency)
}
