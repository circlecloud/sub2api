package service

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/pkg/httpclient"
	"github.com/Wei-Shaw/sub2api/internal/pkg/kiro"
	"github.com/google/uuid"
)

const (
	kiroListAvailableModelsTarget = "AmazonCodeWhispererService.ListAvailableModels"
	kiroListModelsOrigin          = "AI_EDITOR"
	kiroListModelsMaxResults      = 100
	maxKiroListModelsPages        = 20
)

type KiroModelFetcher interface {
	FetchAvailableModels(ctx context.Context, accessToken string, opts kiro.RequestOptions) ([]kiro.Model, error)
}

type kiroProxyAwareModelFetcher interface {
	FetchAvailableModelsWithProxy(ctx context.Context, accessToken string, opts kiro.RequestOptions, proxyURL string) ([]kiro.Model, error)
}

type defaultKiroModelFetcher struct {
	httpClient *http.Client
	baseURL    string
}

func NewKiroModelFetcher() KiroModelFetcher {
	return &defaultKiroModelFetcher{httpClient: http.DefaultClient}
}

func (f *defaultKiroModelFetcher) FetchAvailableModels(ctx context.Context, accessToken string, opts kiro.RequestOptions) ([]kiro.Model, error) {
	return f.fetchAvailableModels(ctx, accessToken, opts, "")
}

func (f *defaultKiroModelFetcher) FetchAvailableModelsWithProxy(ctx context.Context, accessToken string, opts kiro.RequestOptions, proxyURL string) ([]kiro.Model, error) {
	return f.fetchAvailableModels(ctx, accessToken, opts, proxyURL)
}

func (f *defaultKiroModelFetcher) fetchAvailableModels(ctx context.Context, accessToken string, opts kiro.RequestOptions, proxyURL string) ([]kiro.Model, error) {
	if strings.TrimSpace(accessToken) == "" {
		return nil, fmt.Errorf("kiro access token is required")
	}
	client := f.httpClient
	if strings.TrimSpace(proxyURL) != "" {
		var err error
		client, err = httpclient.GetClient(httpclient.Options{ProxyURL: proxyURL})
		if err != nil {
			return nil, fmt.Errorf("build kiro model proxy client: %w", err)
		}
	}
	if client == nil {
		client = http.DefaultClient
	}

	region := firstNonEmpty(opts.APIRegion, opts.Region, kiroDefaultRegion)
	host := fmt.Sprintf("q.%s.amazonaws.com", region)
	models := make([]kiro.Model, 0)
	nextToken := ""
	for page := 0; page < maxKiroListModelsPages; page++ {
		body := map[string]any{
			"origin":     kiroListModelsOrigin,
			"maxResults": kiroListModelsMaxResults,
		}
		if profileARN := strings.TrimSpace(opts.ProfileARN); profileARN != "" {
			body["profileArn"] = profileARN
		}
		if nextToken != "" {
			body["nextToken"] = nextToken
		}
		bodyBytes, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}

		reqURL, err := f.listAvailableModelsURL(host, opts.ProfileARN, nextToken)
		if err != nil {
			return nil, err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, reqURL, bytes.NewReader(bodyBytes))
		if err != nil {
			return nil, err
		}
		applyKiroListModelsHeaders(req, accessToken, opts, host)

		resp, err := client.Do(req)
		if err != nil {
			return nil, err
		}
		responseBody, readErr := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if readErr != nil {
			return nil, readErr
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return nil, fmt.Errorf("kiro list available models failed: http %d: %s", resp.StatusCode, strings.TrimSpace(string(responseBody)))
		}
		parsed, err := kiro.ParseAvailableModels(responseBody)
		if err != nil {
			return nil, err
		}
		models = append(models, kiro.ModelsFromAvailableModels(parsed.Models)...)
		nextToken = strings.TrimSpace(parsed.NextToken)
		if nextToken == "" {
			return models, nil
		}
	}
	return nil, fmt.Errorf("kiro list available models exceeded %d pages", maxKiroListModelsPages)
}

func (f *defaultKiroModelFetcher) listAvailableModelsURL(host string, profileARN string, nextToken string) (string, error) {
	baseURL := strings.TrimSpace(f.baseURL)
	if baseURL == "" {
		baseURL = "https://" + host
	}
	parsed, err := url.Parse(strings.TrimRight(baseURL, "/") + "/")
	if err != nil {
		return "", err
	}
	query := parsed.Query()
	query.Set("origin", kiroListModelsOrigin)
	query.Set("maxResults", strconv.Itoa(kiroListModelsMaxResults))
	if profileARN = strings.TrimSpace(profileARN); profileARN != "" {
		query.Set("profileArn", profileARN)
	}
	if nextToken = strings.TrimSpace(nextToken); nextToken != "" {
		query.Set("nextToken", nextToken)
	}
	parsed.RawQuery = query.Encode()
	return parsed.String(), nil
}

func applyKiroListModelsHeaders(req *http.Request, accessToken string, opts kiro.RequestOptions, host string) {
	version := firstNonEmpty(opts.KiroVersion, kiro.KiroVersion)
	req.Host = host
	req.Header.Set("Content-Type", "application/x-amz-json-1.0")
	req.Header.Set("X-Amz-Target", kiroListAvailableModelsTarget)
	req.Header.Set("User-Agent", fmt.Sprintf("AmazonQ-For-CLI/Version/%s", version))
	req.Header.Set("Amz-Sdk-Invocation-Id", uuid.NewString())
	req.Header.Set("Amz-Sdk-Request", "attempt=1; max=1")
	req.Header.Set("Authorization", "Bearer "+accessToken)
	if opts.IsAPIKey {
		req.Header.Set("tokentype", "API_KEY")
	}
}

type KiroModelService struct {
	tokenProvider *KiroTokenProvider
	fetcher       KiroModelFetcher
	proxyResolver *ProxyResolver
}

func NewKiroModelService(tokenProvider *KiroTokenProvider, fetcher KiroModelFetcher, proxyResolver *ProxyResolver) *KiroModelService {
	if fetcher == nil {
		fetcher = NewKiroModelFetcher()
	}
	return &KiroModelService{tokenProvider: tokenProvider, fetcher: fetcher, proxyResolver: proxyResolver}
}

func (s *KiroModelService) FetchAvailableModelsForAccount(ctx context.Context, account *Account) ([]kiro.Model, error) {
	if account == nil {
		return nil, fmt.Errorf("account is nil")
	}
	if account.Platform != PlatformKiro {
		return nil, fmt.Errorf("not a kiro account")
	}
	fetcher := s.fetcher
	if fetcher == nil {
		fetcher = NewKiroModelFetcher()
	}
	accessToken, err := s.accessTokenForAccount(ctx, account)
	if err != nil {
		return nil, err
	}
	opts := buildKiroRequestOptions(account)
	proxyURL, err := ResolveAccountProxyURL(ctx, s.proxyResolver, account, kiroListAvailableModelsProxyTarget(opts))
	if err != nil {
		return nil, fmt.Errorf("resolve kiro model proxy: %w", err)
	}
	if proxyFetcher, ok := fetcher.(kiroProxyAwareModelFetcher); ok {
		return proxyFetcher.FetchAvailableModelsWithProxy(ctx, accessToken, opts, proxyURL)
	}
	return fetcher.FetchAvailableModels(ctx, accessToken, opts)
}

func kiroListAvailableModelsProxyTarget(opts kiro.RequestOptions) string {
	region := firstNonEmpty(opts.APIRegion, opts.Region, kiroDefaultRegion)
	return fmt.Sprintf("https://q.%s.amazonaws.com/", region)
}

func (s *KiroModelService) accessTokenForAccount(ctx context.Context, account *Account) (string, error) {
	switch account.Type {
	case AccountTypeAPIKey:
		apiKey := strings.TrimSpace(account.GetCredential("api_key"))
		if apiKey == "" {
			return "", fmt.Errorf("kiro api_key not found")
		}
		return apiKey, nil
	case AccountTypeOAuth:
		if s != nil && s.tokenProvider != nil {
			return s.tokenProvider.GetAccessToken(ctx, account)
		}
		accessToken := strings.TrimSpace(account.GetCredential("access_token"))
		if accessToken == "" {
			return "", fmt.Errorf("kiro access_token not found")
		}
		return accessToken, nil
	default:
		return "", fmt.Errorf("unsupported kiro account type: %s", account.Type)
	}
}
