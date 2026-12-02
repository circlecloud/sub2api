package service

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/proxyurl"
	"github.com/Wei-Shaw/sub2api/internal/pkg/proxyutil"
)

type ProxyPoolCandidateProber interface {
	Probe(ctx context.Context, member ProxyPoolMember, healthCheckURL string, timeout time.Duration) (latencyMs int, err error)
}

type ProxyPoolCandidateExitInfoProber interface {
	ProbeExitInfo(ctx context.Context, member ProxyPoolMember, timeout time.Duration) (*ProxyExitInfo, error)
}

type HTTPProxyPoolCandidateProber struct{}

func (HTTPProxyPoolCandidateProber) Probe(ctx context.Context, member ProxyPoolMember, healthCheckURL string, timeout time.Duration) (int, error) {
	if strings.TrimSpace(healthCheckURL) == "" {
		healthCheckURL = DefaultProxyPoolHealthCheckURL
	}
	client, probeCtx, cancel, err := proxyPoolCandidateHTTPClient(ctx, member, timeout)
	if err != nil {
		return 0, err
	}
	defer cancel()
	defer client.CloseIdleConnections()
	start := time.Now()
	req, err := http.NewRequestWithContext(probeCtx, http.MethodHead, healthCheckURL, nil)
	if err != nil {
		return 0, err
	}
	resp, err := client.Do(req)
	if err != nil {
		req, reqErr := http.NewRequestWithContext(probeCtx, http.MethodGet, healthCheckURL, nil)
		if reqErr != nil {
			return 0, reqErr
		}
		resp, err = client.Do(req)
	}
	if err != nil {
		return 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	return int(time.Since(start).Milliseconds()), nil
}

func (HTTPProxyPoolCandidateProber) ProbeExitInfo(ctx context.Context, member ProxyPoolMember, timeout time.Duration) (*ProxyExitInfo, error) {
	client, probeCtx, cancel, err := proxyPoolCandidateHTTPClient(ctx, member, timeout)
	if err != nil {
		return nil, err
	}
	defer cancel()
	defer client.CloseIdleConnections()
	req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, "http://ip-api.com/json/?lang=zh-CN", nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("exit info probe status: %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if err != nil {
		return nil, err
	}
	var payload struct {
		Status      string `json:"status"`
		Message     string `json:"message"`
		Query       string `json:"query"`
		City        string `json:"city"`
		Region      string `json:"region"`
		RegionName  string `json:"regionName"`
		Country     string `json:"country"`
		CountryCode string `json:"countryCode"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, err
	}
	if strings.ToLower(payload.Status) != "success" {
		if payload.Message == "" {
			payload.Message = "ip-api request failed"
		}
		return nil, fmt.Errorf("exit info probe failed: %s", payload.Message)
	}
	region := payload.RegionName
	if region == "" {
		region = payload.Region
	}
	return &ProxyExitInfo{IP: payload.Query, City: payload.City, Region: region, Country: payload.Country, CountryCode: payload.CountryCode}, nil
}

func proxyPoolCandidateHTTPClient(ctx context.Context, member ProxyPoolMember, timeout time.Duration) (*http.Client, context.Context, context.CancelFunc, error) {
	if timeout <= 0 {
		timeout = time.Duration(DefaultProxyPoolCandidateProbeTimeoutSeconds) * time.Second
	}
	normalizedProxy, parsedProxy, err := proxyurl.Parse(member.NormalizedURL)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("parse candidate proxy: %w", err)
	}
	if normalizedProxy == "" || parsedProxy == nil {
		return nil, nil, nil, fmt.Errorf("candidate proxy is empty")
	}
	transport := &http.Transport{MaxIdleConns: 1, IdleConnTimeout: 10 * time.Second}
	if err := proxyutil.ConfigureTransportProxy(transport, parsedProxy); err != nil {
		return nil, nil, nil, fmt.Errorf("configure candidate proxy: %w", err)
	}
	probeCtx, cancel := context.WithTimeout(ctx, timeout)
	return &http.Client{Timeout: timeout, Transport: transport}, probeCtx, cancel, nil
}
