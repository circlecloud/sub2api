package admin

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func setupProxyPoolObservabilityRouter(adminSvc service.AdminService, obs *service.ProxyPoolObservabilityService) *gin.Engine {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	h := NewProxyHandler(adminSvc, obs)
	proxies := router.Group("/admin/proxies")
	proxies.GET("/:id/pool-observability", h.GetPoolObservability)
	proxies.GET("/:id/pool-observability/members", h.ListPoolObservabilityMembers)
	proxies.POST("/:id/pool-observability/member-geos", h.GetPoolObservabilityMemberGeos)
	proxies.GET("/:id/pool-observability/members/:member_id", h.GetPoolObservabilityMemberDetail)
	proxies.POST("/:id/pool-observability/members/:member_id/test", h.TestPoolObservabilityMember)
	proxies.POST("/:id/pool-observability/members/:member_id/quality-check", h.CheckPoolObservabilityMemberQuality)
	proxies.DELETE("/:id/pool-observability/members/:member_id", h.DeletePoolObservabilityMember)
	proxies.GET("/:id/pool-observability/logs", h.GetPoolObservabilityLogs)
	return router
}

func TestProxyHandlerGetPoolObservabilitySuccess(t *testing.T) {
	t.Parallel()

	obs, _ := newProxyPoolObservabilityHandlerService(t, &handlerProxyPoolMemberRepo{counts: service.ProxyPoolMemberCounts{Total: 2, Available: 2}}, &service.Proxy{ID: 7, Name: "pool", Protocol: service.ProxyProtocolPool})
	router := setupProxyPoolObservabilityRouter(&stubAdminService{}, obs)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/admin/proxies/7/pool-observability", nil)
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	data := body["data"].(map[string]any)
	summary := data["summary"].(map[string]any)
	require.Equal(t, float64(2), summary["member_count"])
}

func TestProxyHandlerListPoolObservabilityMembersClampsPageSize(t *testing.T) {
	t.Parallel()

	obs, _ := newProxyPoolObservabilityHandlerService(t, &handlerProxyPoolMemberRepo{members: []service.ProxyPoolMember{{ID: 11, ProxyID: 7, Status: service.ProxyPoolMemberStatusActive, Enabled: true}}, total: 1}, &service.Proxy{ID: 7, Protocol: service.ProxyProtocolPool})
	router := setupProxyPoolObservabilityRouter(&stubAdminService{}, obs)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/admin/proxies/7/pool-observability/members?page_size=500", nil)
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	data := body["data"].(map[string]any)
	require.Equal(t, float64(200), data["page_size"])
}

func TestProxyHandlerGetPoolObservabilityMemberGeosNormalizesIDsAndReturnsVerifiedHits(t *testing.T) {
	t.Parallel()

	memberRepo := &handlerProxyPoolMemberRepo{members: []service.ProxyPoolMember{{ID: 102, ProxyID: 7}}}
	obs, _ := newProxyPoolObservabilityHandlerService(t, memberRepo, &service.Proxy{ID: 7, Protocol: service.ProxyProtocolPool})
	geoCache := &handlerProxyPoolGeoCache{geos: map[int64]service.ProxyPoolMemberGeo{
		101: {MemberID: 101, ExitIP: "203.0.113.9", CountryCode: "JP"},
		102: {MemberID: 102, ExitIP: "198.51.100.2", CountryCode: "US"},
	}}
	obs.WithMemberGeoCache(geoCache)
	router := setupProxyPoolObservabilityRouter(&stubAdminService{}, obs)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/admin/proxies/7/pool-observability/member-geos", strings.NewReader(`{"member_ids":[102,999,102]}`))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	data := body["data"].([]any)
	require.Len(t, data, 1)
	require.Equal(t, float64(102), data[0].(map[string]any)["member_id"])
	require.Equal(t, []int64{102}, geoCache.requestedMemberIDs)
	require.Equal(t, []int64{102, 999}, memberRepo.lastQuery.MemberIDs)
}

func TestProxyHandlerGetPoolObservabilityMemberGeosEmptyIDsReturnsEmpty(t *testing.T) {
	t.Parallel()

	obs, _ := newProxyPoolObservabilityHandlerService(t, &handlerProxyPoolMemberRepo{}, &service.Proxy{ID: 7, Protocol: service.ProxyProtocolPool})
	router := setupProxyPoolObservabilityRouter(&stubAdminService{}, obs)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/admin/proxies/7/pool-observability/member-geos", strings.NewReader(`{"member_ids":[]}`))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	require.Empty(t, body["data"].([]any))
}

func TestProxyHandlerGetPoolObservabilityMemberGeosRejectsNonPositiveID(t *testing.T) {
	t.Parallel()

	obs, _ := newProxyPoolObservabilityHandlerService(t, &handlerProxyPoolMemberRepo{}, &service.Proxy{ID: 7, Protocol: service.ProxyProtocolPool})
	router := setupProxyPoolObservabilityRouter(&stubAdminService{}, obs)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/admin/proxies/7/pool-observability/member-geos", strings.NewReader(`{"member_ids":[101,0]}`))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusBadRequest, rec.Code)
	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	require.Equal(t, "INVALID_PROXY_POOL_MEMBER_IDS", body["reason"])
}

func TestProxyHandlerGetPoolObservabilityMemberGeosRejectsMoreThanMaxUniqueIDs(t *testing.T) {
	t.Parallel()

	obs, _ := newProxyPoolObservabilityHandlerService(t, &handlerProxyPoolMemberRepo{}, &service.Proxy{ID: 7, Protocol: service.ProxyProtocolPool})
	router := setupProxyPoolObservabilityRouter(&stubAdminService{}, obs)
	memberIDs := make([]int64, service.MaxProxyPoolObservabilityPageSize+1)
	for i := range memberIDs {
		memberIDs[i] = int64(i + 1)
	}
	payload, err := json.Marshal(proxyPoolMemberGeoRequest{MemberIDs: memberIDs})
	require.NoError(t, err)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/admin/proxies/7/pool-observability/member-geos", strings.NewReader(string(payload)))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusBadRequest, rec.Code)
	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	require.Equal(t, "TOO_MANY_PROXY_POOL_MEMBER_IDS", body["reason"])
}

func TestProxyHandlerGetPoolObservabilityMemberDetail(t *testing.T) {
	t.Parallel()

	repo := &handlerProxyPoolMemberRepo{members: []service.ProxyPoolMember{{ID: 101, ProxyID: 7, RawURL: "http://user:pass@1.2.3.4:8080", Status: service.ProxyPoolMemberStatusActive, Enabled: true}}, total: 1}
	obs, telemetry := newProxyPoolObservabilityHandlerService(t, repo, &service.Proxy{ID: 7, Protocol: service.ProxyProtocolPool})
	telemetry.RecordSwitch(service.ProxyPoolSwitchLogEntry{PoolID: 7, MemberID: 101, Reason: "member"})
	telemetry.RecordSwitch(service.ProxyPoolSwitchLogEntry{PoolID: 7, FromMemberID: 102, Reason: "other"})
	router := setupProxyPoolObservabilityRouter(&stubAdminService{}, obs)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/admin/proxies/7/pool-observability/members/101?limit=999", nil)
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	data := body["data"].(map[string]any)
	member := data["member"].(map[string]any)
	require.Equal(t, "1.2.3.4", member["display_address"])
	logs := data["logs"].(map[string]any)
	require.Equal(t, float64(500), logs["limit"])
	items := logs["items"].([]any)
	require.Len(t, items, 1)
}

func TestProxyHandlerGetPoolObservabilityMemberDetailInvalidMemberIDReturns400(t *testing.T) {
	t.Parallel()

	obs, _ := newProxyPoolObservabilityHandlerService(t, &handlerProxyPoolMemberRepo{}, &service.Proxy{ID: 7, Protocol: service.ProxyProtocolPool})
	router := setupProxyPoolObservabilityRouter(&stubAdminService{}, obs)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/admin/proxies/7/pool-observability/members/bad", nil)
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusBadRequest, rec.Code)
}

func TestProxyHandlerTestPoolObservabilityMember(t *testing.T) {
	t.Parallel()

	baseRepo := &handlerProxyPoolMemberRepo{members: []service.ProxyPoolMember{{ID: 101, ProxyID: 7, NormalizedURL: "socks5h://proxy.example:1080", Status: service.ProxyPoolMemberStatusActive, Enabled: true}}}
	memberRepo := &handlerProxyPoolAdminMemberRepo{handlerProxyPoolMemberRepo: baseRepo}
	prober := &handlerProxyPoolProber{exitInfo: &service.ProxyExitInfo{IP: "203.0.113.8", CountryCode: "US"}, latency: 23}
	obs := newProxyPoolObservabilityHandlerOperationService(memberRepo, baseRepo, prober)
	router := setupProxyPoolObservabilityRouter(&stubAdminService{}, obs)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/admin/proxies/7/pool-observability/members/101/test", nil)
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	data := body["data"].(map[string]any)
	require.Equal(t, true, data["success"])
	require.Equal(t, float64(23), data["latency_ms"])
	require.Equal(t, "203.0.113.8", data["ip_address"])
	require.Equal(t, []string{"socks5h://proxy.example:1080"}, prober.urls)
	require.Empty(t, memberRepo.probeSuccesses)
	require.Empty(t, memberRepo.probeFailures)
}

func TestProxyHandlerCheckPoolObservabilityMemberQualityReturnsFailureReport(t *testing.T) {
	t.Parallel()

	baseRepo := &handlerProxyPoolMemberRepo{members: []service.ProxyPoolMember{{ID: 101, ProxyID: 7, NormalizedURL: "http://proxy.example:8080", Status: service.ProxyPoolMemberStatusActive, Enabled: true}}}
	prober := &handlerProxyPoolProber{latency: 17, err: errors.New("dial timeout: http://probe-user:probe-secret@proxy.example:8080")}
	obs := newProxyPoolObservabilityHandlerOperationService(baseRepo, baseRepo, prober)
	router := setupProxyPoolObservabilityRouter(&stubAdminService{}, obs)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/admin/proxies/7/pool-observability/members/101/quality-check", nil)
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	data := body["data"].(map[string]any)
	require.Equal(t, float64(1), data["failed_count"])
	items := data["items"].([]any)
	require.Len(t, items, 1)
	require.Equal(t, "代理出口连通检测失败", items[0].(map[string]any)["message"])
	require.NotContains(t, rec.Body.String(), "probe-user")
	require.NotContains(t, rec.Body.String(), "probe-secret")
}

func TestProxyHandlerDeletePoolObservabilityMember(t *testing.T) {
	t.Parallel()

	baseRepo := &handlerProxyPoolMemberRepo{members: []service.ProxyPoolMember{{ID: 101, ProxyID: 7, Status: service.ProxyPoolMemberStatusActive, Enabled: true}}}
	memberRepo := &handlerProxyPoolAdminMemberRepo{handlerProxyPoolMemberRepo: baseRepo}
	obs := newProxyPoolObservabilityHandlerOperationService(memberRepo, baseRepo, nil)
	router := setupProxyPoolObservabilityRouter(&stubAdminService{}, obs)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodDelete, "/admin/proxies/7/pool-observability/members/101", nil)
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, int64(7), memberRepo.deletedPoolID)
	require.Equal(t, int64(101), memberRepo.deletedMemberID)
	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	require.Equal(t, "Proxy pool member deleted successfully", body["data"].(map[string]any)["message"])
}

func TestProxyHandlerGetPoolObservabilityLogsClampsLimit(t *testing.T) {
	t.Parallel()

	repo := &handlerProxyPoolMemberRepo{}
	obs, telemetry := newProxyPoolObservabilityHandlerService(t, repo, &service.Proxy{ID: 7, Protocol: service.ProxyProtocolPool})
	for i := 0; i < 550; i++ {
		telemetry.RecordSwitch(service.ProxyPoolSwitchLogEntry{PoolID: 7})
	}
	router := setupProxyPoolObservabilityRouter(&stubAdminService{}, obs)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/admin/proxies/7/pool-observability/logs?limit=999", nil)
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	data := body["data"].(map[string]any)
	require.Equal(t, float64(500), data["limit"])
	items := data["items"].([]any)
	require.Len(t, items, 500)
}

func TestProxyHandlerGetPoolObservabilityLogsRedactsSensitiveTargetURL(t *testing.T) {
	t.Parallel()

	repo := &handlerProxyPoolMemberRepo{}
	obs, telemetry := newProxyPoolObservabilityHandlerService(t, repo, &service.Proxy{ID: 7, Protocol: service.ProxyProtocolPool})
	telemetry.RecordSwitch(service.ProxyPoolSwitchLogEntry{
		PoolID:       7,
		FromMemberID: 101,
		TargetURL:    "https://user:password@api.example.test/v1/responses?api_key=secret-token&session=private#fragment",
		TargetHost:   "api.example.test",
	})
	router := setupProxyPoolObservabilityRouter(&stubAdminService{}, obs)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/admin/proxies/7/pool-observability/logs", nil)
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	data := body["data"].(map[string]any)
	items := data["items"].([]any)
	require.Len(t, items, 1)
	entry := items[0].(map[string]any)
	require.Equal(t, "https://api.example.test", entry["target_url"])
	require.Equal(t, "api.example.test", entry["target_host"])
	require.NotContains(t, rec.Body.String(), "secret-token")
	require.NotContains(t, rec.Body.String(), "password")
	require.NotContains(t, rec.Body.String(), "/v1/responses")
}

func TestProxyHandlerGetPoolObservabilityLogsDefaultLimit(t *testing.T) {
	t.Parallel()

	repo := &handlerProxyPoolMemberRepo{}
	obs, telemetry := newProxyPoolObservabilityHandlerService(t, repo, &service.Proxy{ID: 7, Protocol: service.ProxyProtocolPool})
	for i := 0; i < 120; i++ {
		telemetry.RecordSwitch(service.ProxyPoolSwitchLogEntry{PoolID: 7})
	}
	router := setupProxyPoolObservabilityRouter(&stubAdminService{}, obs)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/admin/proxies/7/pool-observability/logs", nil)
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	data := body["data"].(map[string]any)
	require.Equal(t, float64(100), data["limit"])
	items := data["items"].([]any)
	require.Len(t, items, 100)
}

func TestProxyHandlerPoolObservabilityInvalidIDReturns400(t *testing.T) {
	t.Parallel()

	obs, _ := newProxyPoolObservabilityHandlerService(t, &handlerProxyPoolMemberRepo{}, &service.Proxy{ID: 7, Protocol: service.ProxyProtocolPool})
	router := setupProxyPoolObservabilityRouter(&stubAdminService{}, obs)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/admin/proxies/bad/pool-observability", nil)
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusBadRequest, rec.Code)
}

func TestProxyHandlerPoolObservabilityNonPoolReturns400(t *testing.T) {
	t.Parallel()

	obs, _ := newProxyPoolObservabilityHandlerService(t, &handlerProxyPoolMemberRepo{}, &service.Proxy{ID: 7, Protocol: service.ProxyProtocolHTTP})
	router := setupProxyPoolObservabilityRouter(&stubAdminService{}, obs)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/admin/proxies/7/pool-observability", nil)
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusBadRequest, rec.Code)
	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	require.Equal(t, "PROXY_NOT_POOL", body["reason"])
}

type handlerProxyPoolGeoCache struct {
	geos               map[int64]service.ProxyPoolMemberGeo
	err                error
	requestedMemberIDs []int64
}

func (c *handlerProxyPoolGeoCache) SetMemberGeo(ctx context.Context, poolID, memberID int64, geo service.ProxyPoolMemberGeo, ttl time.Duration) error {
	return c.err
}
func (c *handlerProxyPoolGeoCache) GetMemberGeos(ctx context.Context, poolID int64, memberIDs []int64) (map[int64]service.ProxyPoolMemberGeo, error) {
	c.requestedMemberIDs = append([]int64(nil), memberIDs...)
	return c.geos, c.err
}

type handlerProxyPoolMemberRepo struct {
	counts    service.ProxyPoolMemberCounts
	members   []service.ProxyPoolMember
	total     int64
	lastQuery service.ProxyPoolMemberPageQuery
	resolver  *service.ProxyResolver
}

func (r *handlerProxyPoolMemberRepo) ReplaceMembers(ctx context.Context, poolID int64, members []service.ProxyPoolMember) error {
	return nil
}
func (r *handlerProxyPoolMemberRepo) ListAvailableMembers(ctx context.Context, poolID int64, now time.Time) ([]service.ProxyPoolMember, error) {
	return nil, nil
}
func (r *handlerProxyPoolMemberRepo) ListMembersByProxyID(ctx context.Context, poolID int64) ([]service.ProxyPoolMember, error) {
	return nil, nil
}
func (r *handlerProxyPoolMemberRepo) CountMembersByProxyID(ctx context.Context, poolID int64, now time.Time) (service.ProxyPoolMemberCounts, error) {
	return r.counts, nil
}
func (r *handlerProxyPoolMemberRepo) ListMembersByProxyIDPage(ctx context.Context, input service.ProxyPoolMemberPageQuery) ([]service.ProxyPoolMember, int64, error) {
	r.lastQuery = input
	allowed := make(map[int64]struct{}, len(input.MemberIDs))
	for _, memberID := range input.MemberIDs {
		allowed[memberID] = struct{}{}
	}
	members := make([]service.ProxyPoolMember, 0, len(r.members))
	for _, member := range r.members {
		if member.ProxyID != input.PoolID || member.DeletedAt != nil {
			continue
		}
		if len(allowed) > 0 {
			if _, ok := allowed[member.ID]; !ok {
				continue
			}
		}
		members = append(members, member)
	}
	return members, int64(len(members)), nil
}

type handlerProxyPoolAdminMemberRepo struct {
	*handlerProxyPoolMemberRepo
	deletedPoolID   int64
	deletedMemberID int64
	probeSuccesses  []service.ProxyPoolMemberProbeSuccessInput
	probeFailures   []service.ProxyPoolMemberProbeFailureInput
}

func (r *handlerProxyPoolAdminMemberRepo) SoftDeleteProxyPoolMember(ctx context.Context, poolID, memberID int64) error {
	r.deletedPoolID = poolID
	r.deletedMemberID = memberID
	return nil
}
func (r *handlerProxyPoolAdminMemberRepo) ListPersistedReadyMembers(ctx context.Context, input service.ProxyPoolPersistedReadyQuery) ([]service.ProxyPoolMember, error) {
	return nil, nil
}
func (r *handlerProxyPoolAdminMemberRepo) ListCandidateProbeMembers(ctx context.Context, input service.ProxyPoolCandidateProbeQuery) ([]service.ProxyPoolMember, error) {
	return nil, nil
}
func (r *handlerProxyPoolAdminMemberRepo) RecordProxyPoolMemberProbeSuccess(ctx context.Context, input service.ProxyPoolMemberProbeSuccessInput) error {
	r.probeSuccesses = append(r.probeSuccesses, input)
	return nil
}
func (r *handlerProxyPoolAdminMemberRepo) RecordProxyPoolMemberProbeFailure(ctx context.Context, input service.ProxyPoolMemberProbeFailureInput) error {
	r.probeFailures = append(r.probeFailures, input)
	return nil
}

type handlerProxyPoolProber struct {
	exitInfo *service.ProxyExitInfo
	latency  int64
	err      error
	urls     []string
}

func (p *handlerProxyPoolProber) ProbeProxy(ctx context.Context, proxyURL string) (*service.ProxyExitInfo, int64, error) {
	p.urls = append(p.urls, proxyURL)
	return p.exitInfo, p.latency, p.err
}

func newProxyPoolObservabilityHandlerOperationService(memberRepo service.ProxyPoolMemberRepository, resolverRepo *handlerProxyPoolMemberRepo, prober service.ProxyExitInfoProber) *service.ProxyPoolObservabilityService {
	adminSvc := &stubAdminService{proxies: []service.Proxy{{ID: 7, Protocol: service.ProxyProtocolPool}}}
	proxyRepo := &handlerProxyRepo{adminSvc: adminSvc}
	resolver := service.NewProxyResolver(resolverRepo)
	return service.ProvideProxyPoolObservabilityService(proxyRepo, memberRepo, resolver, prober, nil, nil)
}

func newProxyPoolObservabilityHandlerService(t *testing.T, memberRepo *handlerProxyPoolMemberRepo, proxies ...*service.Proxy) (*service.ProxyPoolObservabilityService, *service.ProxyPoolTelemetry) {
	t.Helper()
	adminSvc := &stubAdminService{}
	for _, proxy := range proxies {
		adminSvc.proxies = append(adminSvc.proxies, *proxy)
	}
	proxyRepo := &handlerProxyRepo{adminSvc: adminSvc}
	resolver := service.NewProxyResolver(memberRepo)
	memberRepo.resolver = resolver
	return service.NewProxyPoolObservabilityService(proxyRepo, memberRepo, resolver), resolver.Telemetry()
}

type handlerProxyRepo struct{ adminSvc *stubAdminService }

func (r *handlerProxyRepo) GetByID(ctx context.Context, id int64) (*service.Proxy, error) {
	return r.adminSvc.GetProxy(ctx, id)
}
func (r *handlerProxyRepo) Create(ctx context.Context, proxy *service.Proxy) error { return nil }
func (r *handlerProxyRepo) CreateWithPoolMembers(ctx context.Context, proxy *service.Proxy, members []service.ProxyPoolMember) error {
	return nil
}
func (r *handlerProxyRepo) ListByIDs(ctx context.Context, ids []int64) ([]service.Proxy, error) {
	return nil, nil
}
func (r *handlerProxyRepo) Update(ctx context.Context, proxy *service.Proxy) error { return nil }
func (r *handlerProxyRepo) UpdateWithPoolMembers(ctx context.Context, proxy *service.Proxy, members []service.ProxyPoolMember) error {
	return nil
}
func (r *handlerProxyRepo) Delete(ctx context.Context, id int64) error { return nil }
func (r *handlerProxyRepo) List(ctx context.Context, params pagination.PaginationParams) ([]service.Proxy, *pagination.PaginationResult, error) {
	return nil, nil, nil
}
func (r *handlerProxyRepo) ListWithFilters(ctx context.Context, params pagination.PaginationParams, protocol, status, search string) ([]service.Proxy, *pagination.PaginationResult, error) {
	return nil, nil, nil
}
func (r *handlerProxyRepo) ListWithFiltersAndAccountCount(ctx context.Context, params pagination.PaginationParams, protocol, status, search string) ([]service.ProxyWithAccountCount, *pagination.PaginationResult, error) {
	return nil, nil, nil
}
func (r *handlerProxyRepo) ListActive(ctx context.Context) ([]service.Proxy, error) { return nil, nil }
func (r *handlerProxyRepo) ListActiveWithAccountCount(ctx context.Context) ([]service.ProxyWithAccountCount, error) {
	return nil, nil
}
func (r *handlerProxyRepo) ExistsByHostPortAuth(ctx context.Context, host string, port int, username, password string) (bool, error) {
	return false, nil
}
func (r *handlerProxyRepo) CountAccountsByProxyID(ctx context.Context, proxyID int64) (int64, error) {
	return 0, nil
}
func (r *handlerProxyRepo) ListAccountSummariesByProxyID(ctx context.Context, proxyID int64) ([]service.ProxyAccountSummary, error) {
	return nil, nil
}
func (r *handlerProxyRepo) SweepExpiredProxies(ctx context.Context, now time.Time) (int64, error) {
	return 0, nil
}
func (r *handlerProxyRepo) ListAllForFallback(ctx context.Context) ([]service.Proxy, error) {
	return nil, nil
}
func (r *handlerProxyRepo) CountExpired(ctx context.Context) (int64, error) { return 0, nil }
func (r *handlerProxyRepo) CountExpiringSoon(ctx context.Context, now time.Time) (int64, error) {
	return 0, nil
}
