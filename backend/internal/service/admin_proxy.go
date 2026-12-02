package service

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/httpclient"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/pkg/proxyuri"
	"github.com/Wei-Shaw/sub2api/internal/pkg/proxyutil"
	"github.com/Wei-Shaw/sub2api/internal/util/httputil"
)

func (s *adminServiceImpl) proxyPoolMemberIDsForObservabilityCleanup(ctx context.Context, proxy *Proxy) []int64 {
	if proxy == nil || !proxy.IsPool() {
		return nil
	}
	return s.proxyPoolMemberIDsByPoolIDForObservabilityCleanup(ctx, proxy.ID)
}

func (s *adminServiceImpl) proxyPoolMemberIDsByPoolIDForObservabilityCleanup(ctx context.Context, poolID int64) []int64 {
	if s == nil || poolID <= 0 || s.proxyPoolMemberRepo == nil || s.proxyResolver == nil || s.proxyResolver.observabilityCache == nil {
		return nil
	}
	members, err := s.proxyPoolMemberRepo.ListMembersByProxyID(ctx, poolID)
	if err != nil {
		logger.LegacyPrintf("service.admin", "Warning: load proxy pool members for observability cleanup failed: pool_id=%d err=%v", poolID, err)
		return nil
	}
	memberIDs := make([]int64, 0, len(members))
	for _, member := range members {
		if member.ID > 0 {
			memberIDs = append(memberIDs, member.ID)
		}
	}
	return memberIDs
}

func buildProxyPoolMembersForInput(proxy *Proxy, links string) ([]ProxyPoolMember, error) {
	if proxy == nil || !proxy.IsPool() {
		return nil, nil
	}
	if strings.TrimSpace(links) == "" {
		return nil, infraerrors.BadRequest("PROXY_POOL_LINKS_REQUIRED", "pool_links is required when protocol=pool")
	}
	proxy.NormalizePool()
	parsed, result := proxyuri.ParsePoolLinks(links, proxyuri.ParseOptions{})
	if len(result.Errors) > 0 {
		first := result.Errors[0]
		return nil, infraerrors.BadRequest("PROXY_POOL_LINKS_INVALID", fmt.Sprintf("pool_links line %d: %s", first.Line, first.Message))
	}
	if len(parsed) == 0 {
		return nil, infraerrors.BadRequest("PROXY_POOL_LINKS_REQUIRED", "pool_links must contain at least one member")
	}
	members := make([]ProxyPoolMember, 0, len(parsed))
	for _, item := range parsed {
		members = append(members, ProxyPoolMember{
			RawURL:        item.RawURL,
			NormalizedURL: item.NormalizedURL,
			Scheme:        item.Scheme,
			Name:          item.Name,
			Status:        ProxyPoolMemberStatusActive,
			Enabled:       true,
			Weight:        item.Weight,
			Priority:      item.Priority,
			SortOrder:     item.SortOrder,
		})
	}
	return members, nil
}

// Proxy management implementations
func (s *adminServiceImpl) ListProxies(ctx context.Context, page, pageSize int, protocol, status, search string, sortBy, sortOrder string) ([]Proxy, int64, error) {
	params := pagination.PaginationParams{Page: page, PageSize: pageSize, SortBy: sortBy, SortOrder: sortOrder}
	proxies, result, err := s.proxyRepo.ListWithFilters(ctx, params, protocol, status, search)
	if err != nil {
		return nil, 0, err
	}
	return proxies, result.Total, nil
}

func (s *adminServiceImpl) ListProxiesWithAccountCount(ctx context.Context, page, pageSize int, protocol, status, search string, sortBy, sortOrder string) ([]ProxyWithAccountCount, int64, error) {
	params := pagination.PaginationParams{Page: page, PageSize: pageSize, SortBy: sortBy, SortOrder: sortOrder}
	proxies, result, err := s.proxyRepo.ListWithFiltersAndAccountCount(ctx, params, protocol, status, search)
	if err != nil {
		return nil, 0, err
	}
	s.attachProxyLatency(ctx, proxies)
	return proxies, result.Total, nil
}

func (s *adminServiceImpl) GetAllProxies(ctx context.Context) ([]Proxy, error) {
	return s.proxyRepo.ListActive(ctx)
}

func (s *adminServiceImpl) GetAllProxiesWithAccountCount(ctx context.Context) ([]ProxyWithAccountCount, error) {
	proxies, err := s.proxyRepo.ListActiveWithAccountCount(ctx)
	if err != nil {
		return nil, err
	}
	s.attachProxyLatency(ctx, proxies)
	return proxies, nil
}

func (s *adminServiceImpl) GetProxy(ctx context.Context, id int64) (*Proxy, error) {
	proxy, err := s.proxyRepo.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if proxy != nil && proxy.IsPool() && s.proxyPoolMemberRepo != nil {
		members, err := s.proxyPoolMemberRepo.ListMembersByProxyID(ctx, proxy.ID)
		if err != nil {
			return nil, err
		}
		links := make([]string, 0, len(members))
		for _, member := range members {
			links = append(links, member.RawURL)
		}
		proxy.PoolLinks = strings.Join(links, "\n")
	}
	return proxy, nil
}

func (s *adminServiceImpl) GetProxiesByIDs(ctx context.Context, ids []int64) ([]Proxy, error) {
	return s.proxyRepo.ListByIDs(ctx, ids)
}

func (s *adminServiceImpl) CreateProxy(ctx context.Context, input *CreateProxyInput) (*Proxy, error) {
	if !isJSONTimeInRange(input.ExpiresAt) {
		return nil, infraerrors.BadRequest("PROXY_EXPIRY_INVALID", "proxy expiry year must be between 0 and 9999")
	}
	// 规范化 fallback_mode
	mode := input.FallbackMode
	if mode == "" {
		mode = FallbackModeNone
	}
	// 校验：mode=proxy 必须有 backup
	if mode == FallbackModeProxy && input.BackupProxyID == nil {
		return nil, infraerrors.BadRequest("PROXY_BACKUP_REQUIRED", "backup proxy required when fallback_mode=proxy")
	}
	if input.ExpiryWarnDays < 0 {
		return nil, infraerrors.BadRequest("PROXY_WARN_DAYS_INVALID", "expiry_warn_days must be >= 0")
	}

	proxy := &Proxy{
		Name:                                input.Name,
		Protocol:                            input.Protocol,
		Host:                                input.Host,
		Port:                                input.Port,
		Username:                            input.Username,
		Password:                            NormalizeProxyPassword(input.Protocol, input.Password),
		Status:                              StatusActive,
		ExpiresAt:                           input.ExpiresAt,
		FallbackMode:                        mode,
		BackupProxyID:                       input.BackupProxyID,
		ExpiryWarnDays:                      input.ExpiryWarnDays,
		PoolLinks:                           input.PoolLinks,
		PoolStrategy:                        input.PoolStrategy,
		PoolEngine:                          input.PoolEngine,
		PoolHealthCheckURL:                  input.PoolHealthCheckURL,
		PoolCheckIntervalSeconds:            input.PoolCheckIntervalSeconds,
		PoolFailThreshold:                   input.PoolFailThreshold,
		PoolRecoverySeconds:                 input.PoolRecoverySeconds,
		PoolSwitchOnStatus:                  input.PoolSwitchOnStatus,
		PoolAutoDisableOnFailure:            input.PoolAutoDisableOnFailure,
		PoolSwitchStatusCodes:               input.PoolSwitchStatusCodes,
		PoolCandidateSize:                   input.PoolCandidateSize,
		PoolCandidateRefillBelow:            input.PoolCandidateRefillBelow,
		PoolCandidateEntryTTLSeconds:        input.PoolCandidateEntryTTLSeconds,
		PoolCandidateProbeIntervalSeconds:   input.PoolCandidateProbeIntervalSeconds,
		PoolCandidateProbeTimeoutSeconds:    input.PoolCandidateProbeTimeoutSeconds,
		PoolCandidateProbeConcurrency:       input.PoolCandidateProbeConcurrency,
		PoolCandidateFailureCooldownSeconds: input.PoolCandidateFailureCooldownSeconds,
		PoolCandidateScanBatchSize:          input.PoolCandidateScanBatchSize,
		PoolAllowSharedAccounts:             true,
		PoolAllowSharedAccountsSet:          true,
	}
	if input.PoolCandidateEnabled != nil {
		proxy.PoolCandidateEnabled = *input.PoolCandidateEnabled
		proxy.PoolCandidateEnabledSet = true
	}
	if input.PoolConfig != nil && input.PoolConfig.AccountIPBinding != nil {
		proxy.PoolAllowSharedAccounts = input.PoolConfig.AccountIPBinding.AllowSharedAccounts
	}
	members, err := buildProxyPoolMembersForInput(proxy, input.PoolLinks)
	if err != nil {
		return nil, err
	}
	proxy.NormalizeSpecialProtocol()
	if err := validateShadowsocksProxy(proxy); err != nil {
		return nil, err
	}
	if proxy.IsPool() {
		if err := s.proxyRepo.CreateWithPoolMembers(ctx, proxy, members); err != nil {
			return nil, err
		}
	} else if err := s.proxyRepo.Create(ctx, proxy); err != nil {
		return nil, err
	}
	if !proxy.IsPool() {
		// Probe latency asynchronously so creation isn't blocked by network timeout.
		go s.probeProxyLatency(context.Background(), proxy)
	}
	return proxy, nil
}

func (s *adminServiceImpl) UpdateProxy(ctx context.Context, id int64, input *UpdateProxyInput) (*Proxy, error) {
	if !isJSONTimeInRange(input.ExpiresAt) {
		return nil, infraerrors.BadRequest("PROXY_EXPIRY_INVALID", "proxy expiry year must be between 0 and 9999")
	}
	// 校验：backup_proxy_id 不能是自身
	if input.BackupProxyID != nil && *input.BackupProxyID == id {
		return nil, infraerrors.BadRequest("PROXY_BACKUP_SELF", "backup proxy cannot be itself")
	}
	proxy, err := s.proxyRepo.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	previousMemberIDs := s.proxyPoolMemberIDsForObservabilityCleanup(ctx, proxy)
	previousAllowShared := proxy.PoolAllowsSharedAccounts()

	// Merge only supplied fields, then validate the resulting fallback configuration.
	mode := proxy.FallbackMode
	if input.FallbackMode != "" {
		mode = input.FallbackMode
	}
	backupID := proxy.BackupProxyID
	if input.BackupProxyID != nil || input.ClearBackupID {
		backupID = input.BackupProxyID
	}
	if mode == FallbackModeProxy && backupID == nil {
		return nil, infraerrors.BadRequest("PROXY_BACKUP_REQUIRED", "backup proxy required when fallback_mode=proxy")
	}
	if input.ExpiryWarnDays != nil && *input.ExpiryWarnDays < 0 {
		return nil, infraerrors.BadRequest("PROXY_WARN_DAYS_INVALID", "expiry_warn_days must be >= 0")
	}

	if input.Name != "" {
		proxy.Name = input.Name
	}
	if input.Protocol != "" {
		proxy.Protocol = input.Protocol
	}
	if input.Host != "" {
		proxy.Host = input.Host
	}
	if input.Port != 0 {
		proxy.Port = input.Port
	}
	if input.Username != nil {
		proxy.Username = *input.Username
	}
	if input.Password != nil {
		proxy.Password = NormalizeProxyPassword(proxy.Protocol, *input.Password)
	}
	if input.Status != "" {
		proxy.Status = input.Status
	}
	if input.ExpiresAt != nil || input.ClearExpiresAt {
		proxy.ExpiresAt = input.ExpiresAt
	}
	proxy.FallbackMode = mode
	proxy.BackupProxyID = backupID
	if input.ExpiryWarnDays != nil {
		proxy.ExpiryWarnDays = *input.ExpiryWarnDays
	}
	proxy.PoolLinks = input.PoolLinks
	if input.PoolStrategy != "" {
		proxy.PoolStrategy = input.PoolStrategy
	}
	if input.PoolEngine != "" {
		proxy.PoolEngine = input.PoolEngine
	}
	proxy.PoolHealthCheckURL = input.PoolHealthCheckURL
	proxy.PoolCheckIntervalSeconds = input.PoolCheckIntervalSeconds
	proxy.PoolFailThreshold = input.PoolFailThreshold
	proxy.PoolRecoverySeconds = input.PoolRecoverySeconds
	proxy.PoolSwitchOnStatus = input.PoolSwitchOnStatus
	proxy.PoolAutoDisableOnFailure = input.PoolAutoDisableOnFailure
	proxy.PoolSwitchStatusCodes = input.PoolSwitchStatusCodes
	proxy.PoolCandidateSize = input.PoolCandidateSize
	proxy.PoolCandidateRefillBelow = input.PoolCandidateRefillBelow
	proxy.PoolCandidateEntryTTLSeconds = input.PoolCandidateEntryTTLSeconds
	proxy.PoolCandidateProbeIntervalSeconds = input.PoolCandidateProbeIntervalSeconds
	proxy.PoolCandidateProbeTimeoutSeconds = input.PoolCandidateProbeTimeoutSeconds
	proxy.PoolCandidateProbeConcurrency = input.PoolCandidateProbeConcurrency
	proxy.PoolCandidateFailureCooldownSeconds = input.PoolCandidateFailureCooldownSeconds
	proxy.PoolCandidateScanBatchSize = input.PoolCandidateScanBatchSize
	if input.PoolCandidateEnabled != nil {
		proxy.PoolCandidateEnabled = *input.PoolCandidateEnabled
		proxy.PoolCandidateEnabledSet = true
	}
	if input.PoolConfig != nil && input.PoolConfig.AccountIPBinding != nil {
		proxy.PoolAllowSharedAccounts = input.PoolConfig.AccountIPBinding.AllowSharedAccounts
		proxy.PoolAllowSharedAccountsSet = true
	}
	members, err := buildProxyPoolMembersForInput(proxy, input.PoolLinks)
	if err != nil {
		return nil, err
	}
	proxy.NormalizeSpecialProtocol()
	if err := validateShadowsocksProxy(proxy); err != nil {
		return nil, err
	}
	if proxy.IsPool() {
		if err := s.proxyRepo.UpdateWithPoolMembers(ctx, proxy, members); err != nil {
			return nil, err
		}
	} else if err := s.proxyRepo.Update(ctx, proxy); err != nil {
		return nil, err
	}
	if s.proxyResolver != nil && proxy.IsPool() {
		// Pool replacement is the explicit rebuild path: invalidate old probe
		// generations and allow any normally recreated member IDs again.
		s.proxyResolver.RefreshProxyPoolMembers(proxy.ID)
	}
	if s.proxyResolver != nil && len(previousMemberIDs) > 0 {
		s.proxyResolver.DeleteProxyPoolMemberObservabilityStates(ctx, proxy.ID, previousMemberIDs)
	}
	if previousAllowShared != proxy.PoolAllowsSharedAccounts() && s.proxyResolver != nil {
		s.proxyResolver.ClearProxyPoolAssignments(ctx, proxy.ID)
	}
	return proxy, nil
}

func (s *adminServiceImpl) DeleteProxy(ctx context.Context, id int64) error {
	count, err := s.proxyRepo.CountAccountsByProxyID(ctx, id)
	if err != nil {
		return err
	}
	if count > 0 {
		return ErrProxyInUse
	}
	var memberIDs []int64
	if proxy, getErr := s.proxyRepo.GetByID(ctx, id); getErr == nil {
		memberIDs = s.proxyPoolMemberIDsForObservabilityCleanup(ctx, proxy)
	}
	if err := s.proxyRepo.Delete(ctx, id); err != nil {
		return err
	}
	if s.proxyResolver != nil && len(memberIDs) > 0 {
		s.proxyResolver.DeleteProxyPoolMemberObservabilityStates(ctx, id, memberIDs)
	}
	return nil
}

func (s *adminServiceImpl) BatchDeleteProxies(ctx context.Context, ids []int64) (*ProxyBatchDeleteResult, error) {
	result := &ProxyBatchDeleteResult{}
	if len(ids) == 0 {
		return result, nil
	}

	for _, id := range ids {
		count, err := s.proxyRepo.CountAccountsByProxyID(ctx, id)
		if err != nil {
			result.Skipped = append(result.Skipped, ProxyBatchDeleteSkipped{
				ID:     id,
				Reason: err.Error(),
			})
			continue
		}
		if count > 0 {
			result.Skipped = append(result.Skipped, ProxyBatchDeleteSkipped{
				ID:     id,
				Reason: ErrProxyInUse.Error(),
			})
			continue
		}
		var memberIDs []int64
		if proxy, getErr := s.proxyRepo.GetByID(ctx, id); getErr == nil {
			memberIDs = s.proxyPoolMemberIDsForObservabilityCleanup(ctx, proxy)
		}
		if err := s.proxyRepo.Delete(ctx, id); err != nil {
			result.Skipped = append(result.Skipped, ProxyBatchDeleteSkipped{
				ID:     id,
				Reason: err.Error(),
			})
			continue
		}
		if s.proxyResolver != nil && len(memberIDs) > 0 {
			s.proxyResolver.DeleteProxyPoolMemberObservabilityStates(ctx, id, memberIDs)
		}
		result.DeletedIDs = append(result.DeletedIDs, id)
	}

	return result, nil
}

func (s *adminServiceImpl) GetProxyAccounts(ctx context.Context, proxyID int64) ([]ProxyAccountSummary, error) {
	return s.proxyRepo.ListAccountSummariesByProxyID(ctx, proxyID)
}

func (s *adminServiceImpl) CheckProxyExists(ctx context.Context, host string, port int, username, password string) (bool, error) {
	return s.proxyRepo.ExistsByHostPortAuth(ctx, host, port, username, password)
}

// validateShadowsocksProxy constructs a dialer only; configuration validation never dials.
func validateShadowsocksProxy(proxy *Proxy) error {
	if !strings.EqualFold(strings.TrimSpace(proxy.Protocol), ProxyProtocolSS) {
		return nil
	}
	if _, err := validateProbeProxyURL(proxy.URL()); err != nil {
		// Transport errors may contain credentials or user-controlled method names.
		return infraerrors.BadRequest("PROXY_SS_CONFIG_INVALID", "invalid Shadowsocks server, port, method or password")
	}
	return nil
}

func validateProbeProxyURL(raw string) (*url.URL, error) {
	invalid := fmt.Errorf("invalid proxy configuration")
	u, err := url.Parse(raw)
	if err != nil || u == nil || u.Hostname() == "" || u.Opaque != "" || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return nil, invalid
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil || port < 1 || port > 65535 {
		return nil, invalid
	}
	transport := &http.Transport{}
	defer transport.CloseIdleConnections()
	if err := proxyutil.ConfigureTransportProxy(transport, u); err != nil {
		return nil, invalid
	}
	return u, nil
}

// resolveProxyProbeURL must fail closed for pools; an empty URL means direct to clients.
func (s *adminServiceImpl) resolveProxyProbeURL(ctx context.Context, proxy *Proxy) (string, error) {
	if !proxy.IsPool() {
		return proxy.URL(), nil
	}
	if s.proxyResolver == nil {
		return "", fmt.Errorf("proxy pool resolver is not configured")
	}
	resolved, err := s.proxyResolver.Resolve(ctx, ResolveProxyInput{Proxy: proxy})
	if err != nil {
		return "", fmt.Errorf("proxy pool has no available member")
	}
	if resolved == nil || !resolved.IsPool || resolved.ProxyID != proxy.ID || resolved.MemberID == nil || *resolved.MemberID <= 0 || resolved.IsDirect || strings.EqualFold(strings.TrimSpace(resolved.Scheme), ProxyProtocolDirect) {
		return "", fmt.Errorf("selected pool member cannot be used for proxy probing")
	}
	if _, err := validateProbeProxyURL(resolved.ProxyURL); err != nil {
		return "", fmt.Errorf("selected pool member has invalid proxy configuration")
	}
	return resolved.ProxyURL, nil
}

func (s *adminServiceImpl) TestProxy(ctx context.Context, id int64) (*ProxyTestResult, error) {
	proxy, err := s.proxyRepo.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}

	proxyURL, err := s.resolveProxyProbeURL(ctx, proxy)
	var exitInfo *ProxyExitInfo
	var latencyMs int64
	if err == nil {
		if s.proxyProber == nil {
			err = fmt.Errorf("proxy probe service is not configured")
		} else {
			exitInfo, latencyMs, err = s.proxyProber.ProbeProxy(ctx, proxyURL)
			if err != nil || exitInfo == nil {
				err = fmt.Errorf("proxy connectivity probe failed")
			}
		}
	}
	if err != nil {
		s.saveProxyLatency(ctx, id, &ProxyLatencyInfo{
			Success:   false,
			Message:   err.Error(),
			UpdatedAt: time.Now(),
		})
		return &ProxyTestResult{
			Success: false,
			Message: err.Error(),
		}, nil
	}

	latency := latencyMs
	s.saveProxyLatency(ctx, id, &ProxyLatencyInfo{
		Success:     true,
		LatencyMs:   &latency,
		Message:     "Proxy is accessible",
		IPAddress:   exitInfo.IP,
		Country:     exitInfo.Country,
		CountryCode: exitInfo.CountryCode,
		Region:      exitInfo.Region,
		City:        exitInfo.City,
		UpdatedAt:   time.Now(),
	})
	return &ProxyTestResult{
		Success:     true,
		Message:     "Proxy is accessible",
		LatencyMs:   latencyMs,
		IPAddress:   exitInfo.IP,
		City:        exitInfo.City,
		Region:      exitInfo.Region,
		Country:     exitInfo.Country,
		CountryCode: exitInfo.CountryCode,
	}, nil
}

func (s *adminServiceImpl) CheckProxyQuality(ctx context.Context, id int64) (*ProxyQualityCheckResult, error) {
	proxy, err := s.proxyRepo.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	proxyURL, resolveErr := s.resolveProxyProbeURL(ctx, proxy)
	var result *ProxyQualityCheckResult
	var exitInfo *ProxyExitInfo
	if resolveErr != nil {
		result = &ProxyQualityCheckResult{
			ProxyID: id, CheckedAt: time.Now().Unix(), FailedCount: 1,
			Items: []ProxyQualityCheckItem{{Target: "base_connectivity", Status: "fail", Message: resolveErr.Error()}},
		}
		finalizeProxyQualityResult(result)
	} else {
		targets := s.proxyQualityProbeTargets
		if targets == nil {
			targets = proxyQualityTargets
		}
		result, exitInfo = runProxyQualityCheckWithTargets(ctx, id, proxyURL, s.proxyProber, targets)
	}
	s.saveProxyQualitySnapshot(ctx, id, result, exitInfo)
	return result, nil
}

func runProxyQualityCheck(ctx context.Context, proxyID int64, proxyURL string, prober ProxyExitInfoProber) (*ProxyQualityCheckResult, *ProxyExitInfo) {
	return runProxyQualityCheckWithTargets(ctx, proxyID, proxyURL, prober, proxyQualityTargets)
}

func runProxyQualityCheckWithTargets(ctx context.Context, proxyID int64, proxyURL string, prober ProxyExitInfoProber, targets []proxyQualityTarget) (*ProxyQualityCheckResult, *ProxyExitInfo) {
	result := &ProxyQualityCheckResult{
		ProxyID:   proxyID,
		Score:     100,
		Grade:     "A",
		CheckedAt: time.Now().Unix(),
		Items:     make([]ProxyQualityCheckItem, 0, len(targets)+1),
	}
	if prober == nil {
		result.Items = append(result.Items, ProxyQualityCheckItem{Target: "base_connectivity", Status: "fail", Message: "代理探测服务未配置"})
		result.FailedCount++
		finalizeProxyQualityResult(result)
		return result, nil
	}

	exitInfo, latencyMs, err := prober.ProbeProxy(ctx, proxyURL)
	if err != nil {
		result.Items = append(result.Items, ProxyQualityCheckItem{Target: "base_connectivity", Status: "fail", LatencyMs: latencyMs, Message: "代理出口连通检测失败"})
		result.FailedCount++
		finalizeProxyQualityResult(result)
		return result, nil
	}
	if exitInfo != nil {
		result.ExitIP = exitInfo.IP
		result.Country = exitInfo.Country
		result.CountryCode = exitInfo.CountryCode
		result.Region = exitInfo.Region
		result.City = exitInfo.City
	}
	result.BaseLatencyMs = latencyMs
	result.Items = append(result.Items, ProxyQualityCheckItem{Target: "base_connectivity", Status: "pass", LatencyMs: latencyMs, Message: "代理出口连通正常"})
	result.PassedCount++

	client, err := httpclient.GetClient(httpclient.Options{
		ProxyURL:              proxyURL,
		Timeout:               proxyQualityRequestTimeout,
		ResponseHeaderTimeout: proxyQualityResponseHeaderTimeout,
	})
	if err != nil {
		result.Items = append(result.Items, ProxyQualityCheckItem{Target: "http_client", Status: "fail", Message: "创建检测客户端失败：代理配置无效"})
		result.FailedCount++
		finalizeProxyQualityResult(result)
		return result, exitInfo
	}
	for _, target := range targets {
		item := runProxyQualityTarget(ctx, client, target)
		result.Items = append(result.Items, item)
		switch item.Status {
		case "pass":
			result.PassedCount++
		case "warn":
			result.WarnCount++
		case "challenge":
			result.ChallengeCount++
		default:
			result.FailedCount++
		}
	}
	finalizeProxyQualityResult(result)
	return result, exitInfo
}

func runProxyQualityTarget(ctx context.Context, client *http.Client, target proxyQualityTarget) ProxyQualityCheckItem {
	item := ProxyQualityCheckItem{
		Target: target.Target,
	}

	req, err := http.NewRequestWithContext(ctx, target.Method, target.URL, nil)
	if err != nil {
		item.Status = "fail"
		item.Message = fmt.Sprintf("构建请求失败: %v", err)
		return item
	}
	req.Header.Set("Accept", "application/json,text/html,*/*")
	for key, values := range target.Headers {
		for _, value := range values {
			req.Header.Add(key, value)
		}
	}
	userAgent := strings.TrimSpace(target.UserAgent)
	if userAgent == "" {
		userAgent = proxyQualityClientUserAgent
	}
	req.Header.Set("User-Agent", userAgent)

	start := time.Now()
	resp, err := client.Do(req)
	if err != nil {
		item.Status = "fail"
		item.LatencyMs = time.Since(start).Milliseconds()
		item.Message = "请求失败：代理连接或目标不可用"
		return item
	}
	defer func() { _ = resp.Body.Close() }()
	item.LatencyMs = time.Since(start).Milliseconds()
	item.HTTPStatus = resp.StatusCode

	body, readErr := io.ReadAll(io.LimitReader(resp.Body, proxyQualityMaxBodyBytes+1))
	if readErr != nil {
		item.Status = "fail"
		item.Message = fmt.Sprintf("读取响应失败: %v", readErr)
		return item
	}
	if int64(len(body)) > proxyQualityMaxBodyBytes {
		body = body[:proxyQualityMaxBodyBytes]
	}

	// Cloudflare challenge 检测
	if httputil.IsCloudflareChallengeResponse(resp.StatusCode, resp.Header, body) {
		item.Status = "challenge"
		item.CFRay = httputil.ExtractCloudflareRayID(resp.Header, body)
		item.Message = "命中 Cloudflare challenge"
		return item
	}

	if _, ok := target.AllowedStatuses[resp.StatusCode]; ok {
		// 白名单内的状态码均代表目标可达：2xx 表示接口直接可用，
		// 401/405 等是无鉴权探测的预期结果，同样视为连通正常，不再扣分。
		item.Status = "pass"
		if resp.StatusCode >= http.StatusOK && resp.StatusCode < http.StatusMultipleChoices {
			item.Message = fmt.Sprintf("HTTP %d", resp.StatusCode)
		} else {
			item.Message = fmt.Sprintf("HTTP %d（目标可达）", resp.StatusCode)
		}
		return item
	}

	if resp.StatusCode == http.StatusTooManyRequests {
		item.Status = "warn"
		item.Message = "目标返回 429，可能存在频控"
		return item
	}

	item.Status = "fail"
	item.Message = fmt.Sprintf("非预期状态码: %d", resp.StatusCode)
	return item
}

func finalizeProxyQualityResult(result *ProxyQualityCheckResult) {
	if result == nil {
		return
	}
	score := 100 - result.WarnCount*10 - result.FailedCount*22 - result.ChallengeCount*30
	if score < 0 {
		score = 0
	}
	result.Score = score
	result.Grade = proxyQualityGrade(score)
	result.Summary = fmt.Sprintf(
		"通过 %d 项，告警 %d 项，失败 %d 项，挑战 %d 项",
		result.PassedCount,
		result.WarnCount,
		result.FailedCount,
		result.ChallengeCount,
	)
}

func proxyQualityGrade(score int) string {
	switch {
	case score >= 90:
		return "A"
	case score >= 75:
		return "B"
	case score >= 60:
		return "C"
	case score >= 40:
		return "D"
	default:
		return "F"
	}
}

func proxyQualityOverallStatus(result *ProxyQualityCheckResult) string {
	if result == nil {
		return ""
	}
	if result.ChallengeCount > 0 {
		return "challenge"
	}
	if result.FailedCount > 0 {
		return "failed"
	}
	if result.WarnCount > 0 {
		return "warn"
	}
	if result.PassedCount > 0 {
		return "healthy"
	}
	return "failed"
}

func proxyQualityFirstCFRay(result *ProxyQualityCheckResult) string {
	if result == nil {
		return ""
	}
	for _, item := range result.Items {
		if item.CFRay != "" {
			return item.CFRay
		}
	}
	return ""
}

func proxyQualityBaseConnectivityPass(result *ProxyQualityCheckResult) bool {
	if result == nil {
		return false
	}
	for _, item := range result.Items {
		if item.Target == "base_connectivity" {
			return item.Status == "pass"
		}
	}
	return false
}

func (s *adminServiceImpl) saveProxyQualitySnapshot(ctx context.Context, proxyID int64, result *ProxyQualityCheckResult, exitInfo *ProxyExitInfo) {
	if result == nil {
		return
	}
	score := result.Score
	checkedAt := result.CheckedAt
	info := &ProxyLatencyInfo{
		Success:          proxyQualityBaseConnectivityPass(result),
		Message:          result.Summary,
		QualityStatus:    proxyQualityOverallStatus(result),
		QualityScore:     &score,
		QualityGrade:     result.Grade,
		QualitySummary:   result.Summary,
		QualityCheckedAt: &checkedAt,
		QualityCFRay:     proxyQualityFirstCFRay(result),
		UpdatedAt:        time.Now(),
	}
	if result.BaseLatencyMs > 0 {
		latency := result.BaseLatencyMs
		info.LatencyMs = &latency
	}
	if exitInfo != nil {
		info.IPAddress = exitInfo.IP
		info.Country = exitInfo.Country
		info.CountryCode = exitInfo.CountryCode
		info.Region = exitInfo.Region
		info.City = exitInfo.City
	}
	s.saveProxyLatency(ctx, proxyID, info)
}

func (s *adminServiceImpl) probeProxyLatency(ctx context.Context, proxy *Proxy) {
	if s.proxyProber == nil || proxy == nil {
		return
	}
	exitInfo, latencyMs, err := s.proxyProber.ProbeProxy(ctx, proxy.URL())
	if err != nil || exitInfo == nil {
		s.saveProxyLatency(ctx, proxy.ID, &ProxyLatencyInfo{
			Success:   false,
			Message:   "proxy connectivity probe failed",
			UpdatedAt: time.Now(),
		})
		return
	}

	latency := latencyMs
	s.saveProxyLatency(ctx, proxy.ID, &ProxyLatencyInfo{
		Success:     true,
		LatencyMs:   &latency,
		Message:     "Proxy is accessible",
		IPAddress:   exitInfo.IP,
		Country:     exitInfo.Country,
		CountryCode: exitInfo.CountryCode,
		Region:      exitInfo.Region,
		City:        exitInfo.City,
		UpdatedAt:   time.Now(),
	})
}

func (s *adminServiceImpl) attachProxyLatency(ctx context.Context, proxies []ProxyWithAccountCount) {
	if s.proxyLatencyCache == nil || len(proxies) == 0 {
		return
	}

	ids := make([]int64, 0, len(proxies))
	for i := range proxies {
		ids = append(ids, proxies[i].ID)
	}

	latencies, err := s.proxyLatencyCache.GetProxyLatencies(ctx, ids)
	if err != nil {
		logger.LegacyPrintf("service.admin", "Warning: load proxy latency cache failed: %v", err)
		return
	}

	for i := range proxies {
		info := latencies[proxies[i].ID]
		if info == nil {
			continue
		}
		if info.Success {
			proxies[i].LatencyStatus = "success"
			proxies[i].LatencyMs = info.LatencyMs
		} else {
			proxies[i].LatencyStatus = "failed"
		}
		proxies[i].LatencyMessage = info.Message
		proxies[i].IPAddress = info.IPAddress
		proxies[i].Country = info.Country
		proxies[i].CountryCode = info.CountryCode
		proxies[i].Region = info.Region
		proxies[i].City = info.City
		proxies[i].QualityStatus = info.QualityStatus
		proxies[i].QualityScore = info.QualityScore
		proxies[i].QualityGrade = info.QualityGrade
		proxies[i].QualitySummary = info.QualitySummary
		proxies[i].QualityChecked = info.QualityCheckedAt
		if !info.UpdatedAt.IsZero() {
			checkedAt := info.UpdatedAt
			proxies[i].LatencyChecked = &checkedAt
		}
	}
}

func (s *adminServiceImpl) saveProxyLatency(ctx context.Context, proxyID int64, info *ProxyLatencyInfo) {
	if s.proxyLatencyCache == nil || info == nil {
		return
	}

	merged := *info
	if latencies, err := s.proxyLatencyCache.GetProxyLatencies(ctx, []int64{proxyID}); err == nil {
		if existing := latencies[proxyID]; existing != nil {
			if merged.Success && merged.QualityCheckedAt == nil &&
				merged.QualityScore == nil &&
				merged.QualityGrade == "" &&
				merged.QualityStatus == "" &&
				merged.QualitySummary == "" &&
				merged.QualityCFRay == "" {
				merged.QualityStatus = existing.QualityStatus
				merged.QualityScore = existing.QualityScore
				merged.QualityGrade = existing.QualityGrade
				merged.QualitySummary = existing.QualitySummary
				merged.QualityCheckedAt = existing.QualityCheckedAt
				merged.QualityCFRay = existing.QualityCFRay
			}
		}
	}

	if err := s.proxyLatencyCache.SetProxyLatency(ctx, proxyID, &merged); err != nil {
		logger.LegacyPrintf("service.admin", "Warning: store proxy latency cache failed: %v", err)
	}
}
