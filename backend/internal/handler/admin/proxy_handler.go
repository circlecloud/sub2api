package admin

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/handler/dto"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"

	"github.com/gin-gonic/gin"
)

// ProxyHandler handles admin proxy management
type ProxyHandler struct {
	adminService      service.AdminService
	poolObservability *service.ProxyPoolObservabilityService
}

// NewProxyHandler creates a new admin proxy handler
func NewProxyHandler(adminService service.AdminService, opts ...*service.ProxyPoolObservabilityService) *ProxyHandler {
	h := &ProxyHandler{
		adminService: adminService,
	}
	if len(opts) > 0 {
		h.poolObservability = opts[0]
	}
	return h
}

type proxyPoolMemberGeoRequest struct {
	MemberIDs []int64 `json:"member_ids"`
}

func normalizeProxyPoolMemberGeoRequestIDs(memberIDs []int64) ([]int64, error) {
	seen := make(map[int64]struct{}, len(memberIDs))
	out := make([]int64, 0, len(memberIDs))
	for _, memberID := range memberIDs {
		if memberID <= 0 {
			return nil, infraerrors.BadRequest("INVALID_PROXY_POOL_MEMBER_IDS", "member_ids must be positive")
		}
		if _, exists := seen[memberID]; exists {
			continue
		}
		seen[memberID] = struct{}{}
		out = append(out, memberID)
		if len(out) > service.MaxProxyPoolObservabilityPageSize {
			return nil, infraerrors.BadRequest("TOO_MANY_PROXY_POOL_MEMBER_IDS", "member_ids must contain at most 200 unique IDs")
		}
	}
	return out, nil
}

type proxyPoolRequestFields struct {
	PoolLinks                           string                       `json:"pool_links"`
	PoolStrategy                        string                       `json:"pool_strategy"`
	PoolEngine                          string                       `json:"pool_engine"`
	PoolHealthCheckURL                  string                       `json:"pool_health_check_url"`
	PoolCheckIntervalSeconds            int                          `json:"pool_check_interval_seconds" binding:"omitempty,min=0"`
	PoolFailThreshold                   int                          `json:"pool_fail_threshold" binding:"omitempty,min=0"`
	PoolRecoverySeconds                 int                          `json:"pool_recovery_seconds" binding:"omitempty,min=0"`
	PoolSwitchOnStatus                  bool                         `json:"pool_switch_on_status"`
	PoolAutoDisableOnFailure            bool                         `json:"pool_auto_disable_on_failure"`
	PoolSwitchStatusCodes               []int                        `json:"pool_switch_status_codes"`
	PoolCandidateEnabled                *bool                        `json:"pool_candidate_enabled"`
	PoolCandidateSize                   int                          `json:"pool_candidate_size" binding:"omitempty,min=0"`
	PoolCandidateRefillBelow            int                          `json:"pool_candidate_refill_below" binding:"omitempty,min=0"`
	PoolCandidateEntryTTLSeconds        int                          `json:"pool_candidate_entry_ttl_seconds" binding:"omitempty,min=0"`
	PoolCandidateProbeIntervalSeconds   int                          `json:"pool_candidate_probe_interval_seconds" binding:"omitempty,min=0"`
	PoolCandidateProbeTimeoutSeconds    int                          `json:"pool_candidate_probe_timeout_seconds" binding:"omitempty,min=0"`
	PoolCandidateProbeConcurrency       int                          `json:"pool_candidate_probe_concurrency" binding:"omitempty,min=0"`
	PoolCandidateFailureCooldownSeconds int                          `json:"pool_candidate_failure_cooldown_seconds" binding:"omitempty,min=0"`
	PoolCandidateScanBatchSize          int                          `json:"pool_candidate_scan_batch_size" binding:"omitempty,min=0"`
	PoolConfig                          *service.ProxyPoolJSONConfig `json:"pool_config"`
}

func (f *proxyPoolRequestFields) applyLegacySwitchOn429(raw json.RawMessage) {
	var payload struct {
		PoolSwitchOn429 *bool `json:"pool_switch_on_429"`
	}
	if json.Unmarshal(raw, &payload) == nil && payload.PoolSwitchOn429 != nil {
		f.PoolSwitchOnStatus = *payload.PoolSwitchOn429
	}
}

// CreateProxyRequest represents create proxy request
type CreateProxyRequest struct {
	Name           string `json:"name" binding:"required"`
	Protocol       string `json:"protocol" binding:"required"`
	Host           string `json:"host"`
	Port           int    `json:"port"`
	Username       string `json:"username"`
	Password       string `json:"password"`
	ExpiresAt      *int64 `json:"expires_at"`
	FallbackMode   string `json:"fallback_mode" binding:"omitempty,oneof=none proxy direct"`
	BackupProxyID  *int64 `json:"backup_proxy_id"`
	ExpiryWarnDays int    `json:"expiry_warn_days" binding:"omitempty,min=0"`

	PoolLinks                           string                       `json:"pool_links"`
	PoolStrategy                        string                       `json:"pool_strategy"`
	PoolEngine                          string                       `json:"pool_engine"`
	PoolHealthCheckURL                  string                       `json:"pool_health_check_url"`
	PoolCheckIntervalSeconds            int                          `json:"pool_check_interval_seconds" binding:"omitempty,min=0"`
	PoolFailThreshold                   int                          `json:"pool_fail_threshold" binding:"omitempty,min=0"`
	PoolRecoverySeconds                 int                          `json:"pool_recovery_seconds" binding:"omitempty,min=0"`
	PoolSwitchOnStatus                  bool                         `json:"pool_switch_on_status"`
	PoolAutoDisableOnFailure            bool                         `json:"pool_auto_disable_on_failure"`
	PoolSwitchStatusCodes               []int                        `json:"pool_switch_status_codes"`
	PoolCandidateEnabled                *bool                        `json:"pool_candidate_enabled"`
	PoolCandidateSize                   int                          `json:"pool_candidate_size" binding:"omitempty,min=0"`
	PoolCandidateRefillBelow            int                          `json:"pool_candidate_refill_below" binding:"omitempty,min=0"`
	PoolCandidateEntryTTLSeconds        int                          `json:"pool_candidate_entry_ttl_seconds" binding:"omitempty,min=0"`
	PoolCandidateProbeIntervalSeconds   int                          `json:"pool_candidate_probe_interval_seconds" binding:"omitempty,min=0"`
	PoolCandidateProbeTimeoutSeconds    int                          `json:"pool_candidate_probe_timeout_seconds" binding:"omitempty,min=0"`
	PoolCandidateProbeConcurrency       int                          `json:"pool_candidate_probe_concurrency" binding:"omitempty,min=0"`
	PoolCandidateFailureCooldownSeconds int                          `json:"pool_candidate_failure_cooldown_seconds" binding:"omitempty,min=0"`
	PoolCandidateScanBatchSize          int                          `json:"pool_candidate_scan_batch_size" binding:"omitempty,min=0"`
	PoolConfig                          *service.ProxyPoolJSONConfig `json:"pool_config"`
}

func (r *CreateProxyRequest) UnmarshalJSON(data []byte) error {
	type alias CreateProxyRequest
	var out alias
	if err := json.Unmarshal(data, &out); err != nil {
		return err
	}
	*r = CreateProxyRequest(out)
	fields := proxyPoolRequestFields{PoolSwitchOnStatus: r.PoolSwitchOnStatus}
	fields.applyLegacySwitchOn429(data)
	r.PoolSwitchOnStatus = fields.PoolSwitchOnStatus
	return nil
}

// UpdateProxyRequest represents update proxy request
type UpdateProxyRequest struct {
	Name           string                 `json:"name"`
	Protocol       string                 `json:"protocol"`
	Host           string                 `json:"host"`
	Port           int                    `json:"port"`
	Username       *string                `json:"username"`
	Password       *string                `json:"password"`
	Status         string                 `json:"status" binding:"omitempty,oneof=active inactive"`
	ExpiresAt      dto.NullableInt64Field `json:"expires_at"`
	FallbackMode   string                 `json:"fallback_mode" binding:"omitempty,oneof=none proxy direct"`
	BackupProxyID  dto.NullableInt64Field `json:"backup_proxy_id"`
	ExpiryWarnDays *int                   `json:"expiry_warn_days" binding:"omitempty,min=0"`

	PoolLinks                           string                       `json:"pool_links"`
	PoolStrategy                        string                       `json:"pool_strategy"`
	PoolEngine                          string                       `json:"pool_engine"`
	PoolHealthCheckURL                  string                       `json:"pool_health_check_url"`
	PoolCheckIntervalSeconds            int                          `json:"pool_check_interval_seconds" binding:"omitempty,min=0"`
	PoolFailThreshold                   int                          `json:"pool_fail_threshold" binding:"omitempty,min=0"`
	PoolRecoverySeconds                 int                          `json:"pool_recovery_seconds" binding:"omitempty,min=0"`
	PoolSwitchOnStatus                  bool                         `json:"pool_switch_on_status"`
	PoolAutoDisableOnFailure            bool                         `json:"pool_auto_disable_on_failure"`
	PoolSwitchStatusCodes               []int                        `json:"pool_switch_status_codes"`
	PoolCandidateEnabled                *bool                        `json:"pool_candidate_enabled"`
	PoolCandidateSize                   int                          `json:"pool_candidate_size" binding:"omitempty,min=0"`
	PoolCandidateRefillBelow            int                          `json:"pool_candidate_refill_below" binding:"omitempty,min=0"`
	PoolCandidateEntryTTLSeconds        int                          `json:"pool_candidate_entry_ttl_seconds" binding:"omitempty,min=0"`
	PoolCandidateProbeIntervalSeconds   int                          `json:"pool_candidate_probe_interval_seconds" binding:"omitempty,min=0"`
	PoolCandidateProbeTimeoutSeconds    int                          `json:"pool_candidate_probe_timeout_seconds" binding:"omitempty,min=0"`
	PoolCandidateProbeConcurrency       int                          `json:"pool_candidate_probe_concurrency" binding:"omitempty,min=0"`
	PoolCandidateFailureCooldownSeconds int                          `json:"pool_candidate_failure_cooldown_seconds" binding:"omitempty,min=0"`
	PoolCandidateScanBatchSize          int                          `json:"pool_candidate_scan_batch_size" binding:"omitempty,min=0"`
	PoolConfig                          *service.ProxyPoolJSONConfig `json:"pool_config"`
}

func (r *UpdateProxyRequest) UnmarshalJSON(data []byte) error {
	type alias UpdateProxyRequest
	var out alias
	if err := json.Unmarshal(data, &out); err != nil {
		return err
	}
	*r = UpdateProxyRequest(out)
	fields := proxyPoolRequestFields{PoolSwitchOnStatus: r.PoolSwitchOnStatus}
	fields.applyLegacySwitchOn429(data)
	r.PoolSwitchOnStatus = fields.PoolSwitchOnStatus
	return nil
}

func normalizeProxyProtocol(protocol string) string {
	return strings.ToLower(strings.TrimSpace(protocol))
}

func validateCreateProxyRequest(req CreateProxyRequest) string {
	protocol := normalizeProxyProtocol(req.Protocol)
	if !service.IsValidProxyProtocol(protocol) {
		return "proxy protocol is invalid"
	}
	if protocol == service.ProxyProtocolDirect {
		return ""
	}
	if protocol == service.ProxyProtocolPool {
		if strings.TrimSpace(req.PoolLinks) == "" {
			return "pool links are required"
		}
		return ""
	}
	if strings.TrimSpace(req.Host) == "" {
		return "proxy host is required"
	}
	if req.Port < 1 || req.Port > 65535 {
		return "proxy port is invalid"
	}
	return ""
}

func validateUpdateProxyRequest(req UpdateProxyRequest) string {
	protocol := normalizeProxyProtocol(req.Protocol)
	if protocol != "" && !service.IsValidProxyProtocol(protocol) {
		return "proxy protocol is invalid"
	}
	if protocol == service.ProxyProtocolDirect {
		return ""
	}
	if protocol == service.ProxyProtocolPool {
		if strings.TrimSpace(req.PoolLinks) == "" {
			return "pool links are required"
		}
		return ""
	}
	if protocol != "" {
		if strings.TrimSpace(req.Host) == "" {
			return "proxy host is required"
		}
		if req.Port < 1 || req.Port > 65535 {
			return "proxy port is invalid"
		}
	}
	if req.Port < 0 || req.Port > 65535 {
		return "proxy port is invalid"
	}
	return ""
}

// List handles listing all proxies with pagination
// GET /api/v1/admin/proxies
func (h *ProxyHandler) List(c *gin.Context) {
	if h.scopedAdminProxyRead(c) {
		return
	}
	page, pageSize := response.ParsePagination(c)
	protocol := c.Query("protocol")
	status := c.Query("status")
	search := c.Query("search")
	sortBy := c.DefaultQuery("sort_by", "id")
	sortOrder := c.DefaultQuery("sort_order", "desc")
	// 标准化和验证 search 参数
	search = strings.TrimSpace(search)
	if len(search) > 100 {
		search = search[:100]
	}

	proxies, total, err := h.adminService.ListProxiesWithAccountCount(c.Request.Context(), page, pageSize, protocol, status, search, sortBy, sortOrder)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	out := make([]dto.AdminProxyWithAccountCount, 0, len(proxies))
	for i := range proxies {
		out = append(out, *dto.ProxyWithAccountCountFromServiceAdmin(&proxies[i]))
	}
	response.Paginated(c, out, total, page, pageSize)
}

// GetAll handles getting all active proxies without pagination
// GET /api/v1/admin/proxies/all
// Optional query param: with_count=true to include account count per proxy
func (h *ProxyHandler) GetAll(c *gin.Context) {
	if h.scopedAdminProxyRead(c) {
		return
	}
	withCount := c.Query("with_count") == "true"

	if withCount {
		proxies, err := h.adminService.GetAllProxiesWithAccountCount(c.Request.Context())
		if err != nil {
			response.ErrorFrom(c, err)
			return
		}
		out := make([]dto.AdminProxyWithAccountCount, 0, len(proxies))
		for i := range proxies {
			out = append(out, *dto.ProxyWithAccountCountFromServiceAdmin(&proxies[i]))
		}
		response.Success(c, out)
		return
	}

	proxies, err := h.adminService.GetAllProxies(c.Request.Context())
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	out := make([]dto.AdminProxy, 0, len(proxies))
	for i := range proxies {
		out = append(out, *dto.ProxyFromServiceAdmin(&proxies[i]))
	}
	response.Success(c, out)
}

// GetByID handles getting a proxy by ID
// GET /api/v1/admin/proxies/:id
func (h *ProxyHandler) GetByID(c *gin.Context) {
	if h.scopedAdminProxyRead(c) {
		return
	}
	proxyID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		response.BadRequest(c, "Invalid proxy ID")
		return
	}

	proxy, err := h.adminService.GetProxy(c.Request.Context(), proxyID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	response.Success(c, dto.ProxyFromServiceAdmin(proxy))
}

// Create handles creating a new proxy
// POST /api/v1/admin/proxies
func (h *ProxyHandler) Create(c *gin.Context) {
	var req CreateProxyRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}
	if msg := validateCreateProxyRequest(req); msg != "" {
		response.BadRequest(c, msg)
		return
	}

	executeAdminIdempotentJSON(c, "admin.proxies.create", req, service.DefaultWriteIdempotencyTTL(), func(ctx context.Context) (any, error) {
		var expiresAt *time.Time
		if req.ExpiresAt != nil && *req.ExpiresAt > 0 {
			t := time.Unix(*req.ExpiresAt, 0).UTC()
			expiresAt = &t
		}
		proxy, err := h.adminService.CreateProxy(ctx, &service.CreateProxyInput{
			Name:           strings.TrimSpace(req.Name),
			Protocol:       normalizeProxyProtocol(req.Protocol),
			Host:           strings.TrimSpace(req.Host),
			Port:           req.Port,
			Username:       strings.TrimSpace(req.Username),
			Password:       req.Password,
			ExpiresAt:      expiresAt,
			FallbackMode:   strings.TrimSpace(req.FallbackMode),
			BackupProxyID:  req.BackupProxyID,
			ExpiryWarnDays: req.ExpiryWarnDays,

			PoolLinks:                           req.PoolLinks,
			PoolStrategy:                        strings.TrimSpace(req.PoolStrategy),
			PoolEngine:                          strings.TrimSpace(req.PoolEngine),
			PoolHealthCheckURL:                  strings.TrimSpace(req.PoolHealthCheckURL),
			PoolCheckIntervalSeconds:            req.PoolCheckIntervalSeconds,
			PoolFailThreshold:                   req.PoolFailThreshold,
			PoolRecoverySeconds:                 req.PoolRecoverySeconds,
			PoolSwitchOnStatus:                  req.PoolSwitchOnStatus,
			PoolAutoDisableOnFailure:            req.PoolAutoDisableOnFailure,
			PoolSwitchStatusCodes:               req.PoolSwitchStatusCodes,
			PoolCandidateEnabled:                req.PoolCandidateEnabled,
			PoolCandidateSize:                   req.PoolCandidateSize,
			PoolCandidateRefillBelow:            req.PoolCandidateRefillBelow,
			PoolCandidateEntryTTLSeconds:        req.PoolCandidateEntryTTLSeconds,
			PoolCandidateProbeIntervalSeconds:   req.PoolCandidateProbeIntervalSeconds,
			PoolCandidateProbeTimeoutSeconds:    req.PoolCandidateProbeTimeoutSeconds,
			PoolCandidateProbeConcurrency:       req.PoolCandidateProbeConcurrency,
			PoolCandidateFailureCooldownSeconds: req.PoolCandidateFailureCooldownSeconds,
			PoolCandidateScanBatchSize:          req.PoolCandidateScanBatchSize,
			PoolConfig:                          req.PoolConfig,
		})
		if err != nil {
			return nil, err
		}
		return dto.ProxyFromServiceAdmin(proxy), nil
	})
}

// Update handles updating a proxy
// PUT /api/v1/admin/proxies/:id
func (h *ProxyHandler) Update(c *gin.Context) {
	proxyID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		response.BadRequest(c, "Invalid proxy ID")
		return
	}

	var req UpdateProxyRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}
	if msg := validateUpdateProxyRequest(req); msg != "" {
		response.BadRequest(c, msg)
		return
	}

	var expiresAt *time.Time
	if req.ExpiresAt.Value != nil && *req.ExpiresAt.Value > 0 {
		t := time.Unix(*req.ExpiresAt.Value, 0).UTC()
		expiresAt = &t
	}
	if req.Username != nil {
		*req.Username = strings.TrimSpace(*req.Username)
	}
	proxy, err := h.adminService.UpdateProxy(c.Request.Context(), proxyID, &service.UpdateProxyInput{
		Name:           strings.TrimSpace(req.Name),
		Protocol:       normalizeProxyProtocol(req.Protocol),
		Host:           strings.TrimSpace(req.Host),
		Port:           req.Port,
		Username:       req.Username,
		Password:       req.Password,
		Status:         strings.TrimSpace(req.Status),
		ExpiresAt:      expiresAt,
		ClearExpiresAt: req.ExpiresAt.Set && expiresAt == nil,
		FallbackMode:   strings.TrimSpace(req.FallbackMode),
		BackupProxyID:  req.BackupProxyID.Value,
		ClearBackupID:  req.BackupProxyID.Set && req.BackupProxyID.Value == nil,
		ExpiryWarnDays: req.ExpiryWarnDays,

		PoolLinks:                           req.PoolLinks,
		PoolStrategy:                        strings.TrimSpace(req.PoolStrategy),
		PoolEngine:                          strings.TrimSpace(req.PoolEngine),
		PoolHealthCheckURL:                  strings.TrimSpace(req.PoolHealthCheckURL),
		PoolCheckIntervalSeconds:            req.PoolCheckIntervalSeconds,
		PoolFailThreshold:                   req.PoolFailThreshold,
		PoolRecoverySeconds:                 req.PoolRecoverySeconds,
		PoolSwitchOnStatus:                  req.PoolSwitchOnStatus,
		PoolAutoDisableOnFailure:            req.PoolAutoDisableOnFailure,
		PoolSwitchStatusCodes:               req.PoolSwitchStatusCodes,
		PoolCandidateEnabled:                req.PoolCandidateEnabled,
		PoolCandidateSize:                   req.PoolCandidateSize,
		PoolCandidateRefillBelow:            req.PoolCandidateRefillBelow,
		PoolCandidateEntryTTLSeconds:        req.PoolCandidateEntryTTLSeconds,
		PoolCandidateProbeIntervalSeconds:   req.PoolCandidateProbeIntervalSeconds,
		PoolCandidateProbeTimeoutSeconds:    req.PoolCandidateProbeTimeoutSeconds,
		PoolCandidateProbeConcurrency:       req.PoolCandidateProbeConcurrency,
		PoolCandidateFailureCooldownSeconds: req.PoolCandidateFailureCooldownSeconds,
		PoolCandidateScanBatchSize:          req.PoolCandidateScanBatchSize,
		PoolConfig:                          req.PoolConfig,
	})
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	response.Success(c, dto.ProxyFromServiceAdmin(proxy))
}

// Delete handles deleting a proxy
// DELETE /api/v1/admin/proxies/:id
func (h *ProxyHandler) Delete(c *gin.Context) {
	proxyID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		response.BadRequest(c, "Invalid proxy ID")
		return
	}

	err = h.adminService.DeleteProxy(c.Request.Context(), proxyID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	response.Success(c, gin.H{"message": "Proxy deleted successfully"})
}

// BatchDelete handles batch deleting proxies
// POST /api/v1/admin/proxies/batch-delete
func (h *ProxyHandler) BatchDelete(c *gin.Context) {
	type BatchDeleteRequest struct {
		IDs []int64 `json:"ids" binding:"required,min=1"`
	}

	var req BatchDeleteRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}

	result, err := h.adminService.BatchDeleteProxies(c.Request.Context(), req.IDs)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	response.Success(c, result)
}

// Test handles testing proxy connectivity
// POST /api/v1/admin/proxies/:id/test
func (h *ProxyHandler) Test(c *gin.Context) {
	proxyID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		response.BadRequest(c, "Invalid proxy ID")
		return
	}

	result, err := h.adminService.TestProxy(c.Request.Context(), proxyID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	response.Success(c, result)
}

// CheckQuality handles checking proxy quality across common AI targets.
// POST /api/v1/admin/proxies/:id/quality-check
func (h *ProxyHandler) CheckQuality(c *gin.Context) {
	proxyID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		response.BadRequest(c, "Invalid proxy ID")
		return
	}

	result, err := h.adminService.CheckProxyQuality(c.Request.Context(), proxyID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	response.Success(c, result)
}

// GetPoolObservability handles getting proxy pool observability snapshot.
// GET /api/v1/admin/proxies/:id/pool-observability
func (h *ProxyHandler) GetPoolObservability(c *gin.Context) {
	proxyID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		response.BadRequest(c, "Invalid proxy ID")
		return
	}
	if h.poolObservability == nil {
		response.InternalError(c, "proxy pool observability service unavailable")
		return
	}
	snapshot, err := h.poolObservability.GetSnapshot(c.Request.Context(), proxyID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, snapshot)
}

// ListPoolObservabilityMembers handles getting paginated proxy pool members.
// GET /api/v1/admin/proxies/:id/pool-observability/members
func (h *ProxyHandler) ListPoolObservabilityMembers(c *gin.Context) {
	proxyID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		response.BadRequest(c, "Invalid proxy ID")
		return
	}
	if h.poolObservability == nil {
		response.InternalError(c, "proxy pool observability service unavailable")
		return
	}
	page := parsePositiveIntDefault(c.Query("page"), 1)
	pageSize := parsePositiveIntDefault(c.Query("page_size"), service.DefaultProxyPoolObservabilityPageSize)
	members, err := h.poolObservability.ListMembers(c.Request.Context(), service.ProxyPoolObservabilityMemberQuery{
		PoolID:    proxyID,
		Page:      page,
		PageSize:  pageSize,
		Status:    c.Query("status"),
		Search:    c.Query("search"),
		SortBy:    c.Query("sort_by"),
		SortOrder: c.Query("sort_order"),
	})
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, members)
}

// GetPoolObservabilityMemberGeos handles batch reading cached member geo data.
// POST /api/v1/admin/proxies/:id/pool-observability/member-geos
func (h *ProxyHandler) GetPoolObservabilityMemberGeos(c *gin.Context) {
	proxyID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		response.BadRequest(c, "Invalid proxy ID")
		return
	}
	if h.poolObservability == nil {
		response.InternalError(c, "proxy pool observability service unavailable")
		return
	}
	var req proxyPoolMemberGeoRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request body")
		return
	}
	memberIDs, err := normalizeProxyPoolMemberGeoRequestIDs(req.MemberIDs)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	geos, err := h.poolObservability.GetMemberGeos(c.Request.Context(), proxyID, memberIDs)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, geos)
}

// GetPoolObservabilityMemberDetail handles getting proxy pool member detail.
// GET /api/v1/admin/proxies/:id/pool-observability/members/:member_id
func (h *ProxyHandler) GetPoolObservabilityMemberDetail(c *gin.Context) {
	proxyID, memberID, ok := parseProxyPoolMemberParams(c)
	if !ok {
		return
	}
	if h.poolObservability == nil {
		response.InternalError(c, "proxy pool observability service unavailable")
		return
	}
	limit := parsePositiveIntDefault(c.Query("limit"), service.DefaultProxyPoolSwitchLogQueryLimit)
	detail, err := h.poolObservability.GetMemberDetail(c.Request.Context(), proxyID, memberID, limit)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, detail)
}

func (h *ProxyHandler) TestPoolObservabilityMember(c *gin.Context) {
	proxyID, memberID, ok := parseProxyPoolMemberParams(c)
	if !ok {
		return
	}
	if h.poolObservability == nil {
		response.InternalError(c, "proxy pool observability service unavailable")
		return
	}
	result, err := h.poolObservability.TestMember(c.Request.Context(), proxyID, memberID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, result)
}

func (h *ProxyHandler) CheckPoolObservabilityMemberQuality(c *gin.Context) {
	proxyID, memberID, ok := parseProxyPoolMemberParams(c)
	if !ok {
		return
	}
	if h.poolObservability == nil {
		response.InternalError(c, "proxy pool observability service unavailable")
		return
	}
	result, err := h.poolObservability.CheckMemberQuality(c.Request.Context(), proxyID, memberID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, result)
}

func (h *ProxyHandler) DeletePoolObservabilityMember(c *gin.Context) {
	proxyID, memberID, ok := parseProxyPoolMemberParams(c)
	if !ok {
		return
	}
	if h.poolObservability == nil {
		response.InternalError(c, "proxy pool observability service unavailable")
		return
	}
	if err := h.poolObservability.DeleteMember(c.Request.Context(), proxyID, memberID); err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, gin.H{"message": "Proxy pool member deleted successfully"})
}

func parseProxyPoolMemberParams(c *gin.Context) (int64, int64, bool) {
	proxyID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || proxyID <= 0 {
		response.BadRequest(c, "Invalid proxy ID")
		return 0, 0, false
	}
	memberID, err := strconv.ParseInt(c.Param("member_id"), 10, 64)
	if err != nil || memberID <= 0 {
		response.BadRequest(c, "Invalid proxy pool member ID")
		return 0, 0, false
	}
	return proxyID, memberID, true
}

// GetPoolObservabilityLogs handles getting proxy pool switch logs.
// GET /api/v1/admin/proxies/:id/pool-observability/logs
func (h *ProxyHandler) GetPoolObservabilityLogs(c *gin.Context) {
	proxyID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		response.BadRequest(c, "Invalid proxy ID")
		return
	}
	if h.poolObservability == nil {
		response.InternalError(c, "proxy pool observability service unavailable")
		return
	}
	limit := parsePositiveIntDefault(c.Query("limit"), service.DefaultProxyPoolSwitchLogQueryLimit)
	logs, err := h.poolObservability.ListLogs(c.Request.Context(), proxyID, limit)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, logs)
}

func parsePositiveIntDefault(raw string, fallback int) int {
	if raw == "" {
		return fallback
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value <= 0 {
		return fallback
	}
	return value
}

// GetStats handles getting proxy statistics
// GET /api/v1/admin/proxies/:id/stats
func (h *ProxyHandler) GetStats(c *gin.Context) {
	proxyID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		response.BadRequest(c, "Invalid proxy ID")
		return
	}

	// Return mock data for now
	_ = proxyID
	response.Success(c, gin.H{
		"total_accounts":  0,
		"active_accounts": 0,
		"total_requests":  0,
		"success_rate":    100.0,
		"average_latency": 0,
	})
}

// GetProxyAccounts handles getting accounts using a proxy
// GET /api/v1/admin/proxies/:id/accounts
func (h *ProxyHandler) GetProxyAccounts(c *gin.Context) {
	proxyID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		response.BadRequest(c, "Invalid proxy ID")
		return
	}

	accounts, err := h.adminService.GetProxyAccounts(c.Request.Context(), proxyID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	out := make([]dto.ProxyAccountSummary, 0, len(accounts))
	for i := range accounts {
		out = append(out, *dto.ProxyAccountSummaryFromService(&accounts[i]))
	}
	response.Success(c, out)
}

// BatchCreateProxyItem represents a single proxy in batch create request
type BatchCreateProxyItem struct {
	Name     string `json:"name"`
	Protocol string `json:"protocol" binding:"required"`
	Host     string `json:"host"`
	Port     int    `json:"port"`
	Username string `json:"username"`
	Password string `json:"password"`
}

// BatchCreateRequest represents batch create proxies request
type BatchCreateRequest struct {
	Proxies []BatchCreateProxyItem `json:"proxies" binding:"required,min=1"`
}

// BatchCreate handles batch creating proxies
// POST /api/v1/admin/proxies/batch
func (h *ProxyHandler) BatchCreate(c *gin.Context) {
	var req BatchCreateRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}

	created := 0
	skipped := 0

	for _, item := range req.Proxies {
		// Normalize credentials consistently with persistence and duplicate detection.
		host := strings.TrimSpace(item.Host)
		protocol := normalizeProxyProtocol(item.Protocol)
		username := strings.TrimSpace(item.Username)
		password := service.NormalizeProxyPassword(protocol, item.Password)
		if msg := validateCreateProxyRequest(CreateProxyRequest{Protocol: protocol, Host: host, Port: item.Port}); msg != "" {
			skipped++
			continue
		}

		// Check for duplicates (same host, port, username, password)
		exists, err := h.adminService.CheckProxyExists(c.Request.Context(), host, item.Port, username, password)
		if err != nil {
			response.ErrorFrom(c, err)
			return
		}

		if exists {
			skipped++
			continue
		}

		name := strings.TrimSpace(item.Name)
		if name == "" {
			name = "default"
		}
		_, err = h.adminService.CreateProxy(c.Request.Context(), &service.CreateProxyInput{
			Name:     name,
			Protocol: protocol,
			Host:     host,
			Port:     item.Port,
			Username: username,
			Password: password,
		})
		if err != nil {
			// If creation fails due to duplicate, count as skipped
			skipped++
			continue
		}

		created++
	}

	response.Success(c, gin.H{
		"created": created,
		"skipped": skipped,
	})
}
