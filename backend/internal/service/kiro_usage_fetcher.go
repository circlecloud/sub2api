package service

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/pkg/kiro"
	"github.com/google/uuid"
)

type defaultKiroUsageFetcher struct {
	httpClient *http.Client
}

func NewKiroUsageFetcher() KiroUsageFetcher {
	return &defaultKiroUsageFetcher{httpClient: http.DefaultClient}
}

func (f *defaultKiroUsageFetcher) FetchUsageLimits(ctx context.Context, accessToken string, opts kiro.RequestOptions) (*kiro.UsageLimitsResponse, error) {
	if strings.TrimSpace(accessToken) == "" {
		return nil, fmt.Errorf("kiro access token is required")
	}
	client := f.httpClient
	if client == nil {
		client = http.DefaultClient
	}

	region := firstNonEmpty(opts.APIRegion, opts.Region, kiroDefaultRegion)
	host := fmt.Sprintf("q.%s.amazonaws.com", region)
	usageURL := fmt.Sprintf("https://%s/getUsageLimits?origin=AI_EDITOR&resourceType=AGENTIC_REQUEST", host)
	if arn := strings.TrimSpace(opts.ProfileARN); arn != "" {
		usageURL += "&profileArn=" + url.QueryEscape(arn)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, usageURL, nil)
	if err != nil {
		return nil, err
	}
	applyKiroUsageHeaders(req, accessToken, opts, host)

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("kiro usage limits failed: http %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return kiro.ParseUsageLimits(body)
}

func applyKiroUsageHeaders(req *http.Request, accessToken string, opts kiro.RequestOptions, host string) {
	machineID := firstNonEmpty(opts.MachineID, "0000000000000000000000000000000000000000000000000000000000000000")
	version := firstNonEmpty(opts.KiroVersion, kiro.KiroVersion)
	systemVersion := firstNonEmpty(opts.SystemVersion, "darwin#24.6.0")
	nodeVersion := firstNonEmpty(opts.NodeVersion, "22.22.0")

	req.Host = host
	req.Header.Set("X-Amz-User-Agent", fmt.Sprintf("aws-sdk-js/1.0.0 KiroIDE-%s-%s", version, machineID))
	req.Header.Set("User-Agent", fmt.Sprintf("aws-sdk-js/1.0.0 ua/2.1 os/%s lang/js md/nodejs#%s api/codewhispererruntime#1.0.0 m/N,E KiroIDE-%s-%s", systemVersion, nodeVersion, version, machineID))
	req.Header.Set("Amz-Sdk-Invocation-Id", uuid.NewString())
	req.Header.Set("Amz-Sdk-Request", "attempt=1; max=1")
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Connection", "close")
	if opts.IsAPIKey {
		req.Header.Set("tokentype", "API_KEY")
	}
}
