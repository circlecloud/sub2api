package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"log/slog"
	"math"
	"math/big"
	"math/rand/v2"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/adminaccess"
	"github.com/Wei-Shaw/sub2api/internal/pkg/antigravity"
	httppool "github.com/Wei-Shaw/sub2api/internal/pkg/httpclient"
	"github.com/Wei-Shaw/sub2api/internal/pkg/kiro"
	openaipkg "github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/pkg/timezone"
	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	"github.com/Wei-Shaw/sub2api/internal/pkg/xai"
	"github.com/tidwall/gjson"
	"golang.org/x/sync/errgroup"
	"golang.org/x/sync/singleflight"
)

type UsageLogRepository interface {
	// Create creates a usage log and returns whether it was actually inserted.
	// inserted is false when the insert was skipped due to conflict (idempotent retries).
	Create(ctx context.Context, log *UsageLog) (inserted bool, err error)
	GetByID(ctx context.Context, id int64) (*UsageLog, error)
	Delete(ctx context.Context, id int64) error

	ListByUser(ctx context.Context, userID int64, params pagination.PaginationParams) ([]UsageLog, *pagination.PaginationResult, error)
	ListByAPIKey(ctx context.Context, apiKeyID int64, params pagination.PaginationParams) ([]UsageLog, *pagination.PaginationResult, error)
	ListByAccount(ctx context.Context, accountID int64, params pagination.PaginationParams) ([]UsageLog, *pagination.PaginationResult, error)

	ListByUserAndTimeRange(ctx context.Context, userID int64, startTime, endTime time.Time) ([]UsageLog, *pagination.PaginationResult, error)
	ListByAPIKeyAndTimeRange(ctx context.Context, apiKeyID int64, startTime, endTime time.Time) ([]UsageLog, *pagination.PaginationResult, error)
	ListByAccountAndTimeRange(ctx context.Context, accountID int64, startTime, endTime time.Time) ([]UsageLog, *pagination.PaginationResult, error)
	ListByModelAndTimeRange(ctx context.Context, modelName string, startTime, endTime time.Time) ([]UsageLog, *pagination.PaginationResult, error)

	GetAccountWindowStats(ctx context.Context, accountID int64, startTime time.Time) (*usagestats.AccountStats, error)
	GetAccountTodayStats(ctx context.Context, accountID int64) (*usagestats.AccountStats, error)

	// Admin dashboard stats
	GetDashboardStats(ctx context.Context) (*usagestats.DashboardStats, error)
	GetUsageTrendWithFilters(ctx context.Context, startTime, endTime time.Time, granularity string, userID, apiKeyID, accountID, groupID int64, model string, requestType *int16, stream *bool, billingType *int8) ([]usagestats.TrendDataPoint, error)
	GetModelStatsWithFilters(ctx context.Context, startTime, endTime time.Time, userID, apiKeyID, accountID, groupID int64, requestType *int16, stream *bool, billingType *int8) ([]usagestats.ModelStat, error)
	GetEndpointStatsWithFilters(ctx context.Context, startTime, endTime time.Time, userID, apiKeyID, accountID, groupID int64, model string, requestType *int16, stream *bool, billingType *int8) ([]usagestats.EndpointStat, error)
	GetUpstreamEndpointStatsWithFilters(ctx context.Context, startTime, endTime time.Time, userID, apiKeyID, accountID, groupID int64, model string, requestType *int16, stream *bool, billingType *int8) ([]usagestats.EndpointStat, error)
	GetGroupStatsWithFilters(ctx context.Context, startTime, endTime time.Time, userID, apiKeyID, accountID, groupID int64, requestType *int16, stream *bool, billingType *int8) ([]usagestats.GroupStat, error)
	GetUserBreakdownStats(ctx context.Context, startTime, endTime time.Time, dim usagestats.UserBreakdownDimension, limit int) ([]usagestats.UserBreakdownItem, error)
	GetAllGroupUsageSummary(ctx context.Context, todayStart time.Time) ([]usagestats.GroupUsageSummary, error)
	GetAPIKeyUsageTrend(ctx context.Context, startTime, endTime time.Time, granularity string, limit int) ([]usagestats.APIKeyUsageTrendPoint, error)
	GetUserUsageTrend(ctx context.Context, startTime, endTime time.Time, granularity string, limit int, metric string) ([]usagestats.UserUsageTrendPoint, error)
	GetUserSpendingRanking(ctx context.Context, startTime, endTime time.Time, limit int) (*usagestats.UserSpendingRankingResponse, error)
	GetBatchUserUsageStats(ctx context.Context, userIDs []int64, startTime, endTime time.Time) (map[int64]*usagestats.BatchUserUsageStats, error)
	GetBatchAPIKeyUsageStats(ctx context.Context, apiKeyIDs []int64, startTime, endTime time.Time) (map[int64]*usagestats.BatchAPIKeyUsageStats, error)

	// User dashboard stats
	GetUserDashboardStats(ctx context.Context, userID int64) (*usagestats.UserDashboardStats, error)
	GetAPIKeyDashboardStats(ctx context.Context, apiKeyID int64) (*usagestats.UserDashboardStats, error)
	GetUserUsageTrendByUserID(ctx context.Context, userID int64, startTime, endTime time.Time, granularity string) ([]usagestats.TrendDataPoint, error)
	GetUserModelStats(ctx context.Context, userID int64, startTime, endTime time.Time) ([]usagestats.ModelStat, error)

	// Admin usage listing/stats
	ListWithFilters(ctx context.Context, params pagination.PaginationParams, filters usagestats.UsageLogFilters) ([]UsageLog, *pagination.PaginationResult, error)
	GetGlobalStats(ctx context.Context, startTime, endTime time.Time) (*usagestats.UsageStats, error)
	GetStatsWithFilters(ctx context.Context, filters usagestats.UsageLogFilters) (*usagestats.UsageStats, error)

	// Account stats
	GetAccountUsageStats(ctx context.Context, accountID int64, startTime, endTime time.Time) (*usagestats.AccountUsageStatsResponse, error)

	// Aggregated stats (optimized)
	GetUserStatsAggregated(ctx context.Context, userID int64, startTime, endTime time.Time) (*usagestats.UsageStats, error)
	GetUserActualCostSummary(ctx context.Context, userID int64, dayStart, weekStart, monthStart, endTime time.Time) (*usagestats.UserActualCostSummary, error)
	GetAPIKeyStatsAggregated(ctx context.Context, apiKeyID int64, startTime, endTime time.Time) (*usagestats.UsageStats, error)
	GetAccountStatsAggregated(ctx context.Context, accountID int64, startTime, endTime time.Time) (*usagestats.UsageStats, error)
	GetModelStatsAggregated(ctx context.Context, modelName string, startTime, endTime time.Time) (*usagestats.UsageStats, error)
	GetDailyStatsAggregated(ctx context.Context, userID int64, startTime, endTime time.Time) ([]map[string]any, error)
}

type accountWindowStatsBatchReader interface {
	GetAccountWindowStatsBatch(ctx context.Context, accountIDs []int64, startTime time.Time) (map[int64]*usagestats.AccountStats, error)
}

// accountUpstreamErrorStatsReader 读取 ops_error_logs 中按账号归属的上游错误次数。
type accountUpstreamErrorStatsReader interface {
	GetAccountUpstreamErrorCountsBatch(ctx context.Context, accountIDs []int64, startTime time.Time) (map[int64]int64, error)
	GetAccountDailyUpstreamErrorCounts(ctx context.Context, accountID int64, startTime, endTime time.Time) (map[string]int64, error)
}

type opsMonitoringStatusReader interface {
	IsMonitoringEnabled(ctx context.Context) bool
}

type openAIUsageProbeMethodReader interface {
	GetOpenAIUsageProbeMethod(ctx context.Context) string
}

type KiroUsageFetcher interface {
	FetchUsageLimits(ctx context.Context, accessToken string, opts kiro.RequestOptions) (*kiro.UsageLimitsResponse, error)
}

// apiUsageCache 缓存从 Anthropic API 获取的使用率数据（utilization, resets_at）
// 同时支持缓存错误响应（负缓存），防止 429 等错误导致的重试风暴
type apiUsageCache struct {
	response  *ClaudeUsageResponse
	err       error // 非 nil 表示缓存的错误（负缓存）
	timestamp time.Time
}

// windowStatsCache 缓存从本地数据库查询的窗口统计（requests, tokens, cost）
type windowStatsCache struct {
	windows map[string]quotaWindowStatsCache
}

type quotaWindowStatsCache struct {
	stats                     *WindowStats
	start, resetAt, timestamp time.Time
	// Rolling fallback windows reuse their first query until the one-minute TTL.
	rolling bool
}

// antigravityUsageCache 缓存 Antigravity 额度数据
type antigravityUsageCache struct {
	usageInfo *UsageInfo
	timestamp time.Time
}

type openAIWebInitialUsageCache struct {
	updates   map[string]any
	expiresAt time.Time
}

type openAIWebUsageFlight struct {
	done    chan struct{}
	updates map[string]any
	err     error
}

const (
	errorCodeUnsupported    = "unsupported"
	apiCacheTTL             = 3 * time.Minute
	apiErrorCacheTTL        = 1 * time.Minute        // 负缓存 TTL：429 等错误缓存 1 分钟
	antigravityErrorTTL     = 1 * time.Minute        // Antigravity 错误缓存 TTL（可恢复错误）
	apiQueryMaxJitter       = 800 * time.Millisecond // 用量查询最大随机延迟
	windowStatsCacheTTL     = 1 * time.Minute
	openAIProbeCacheTTL     = 10 * time.Minute
	openAIWebInitialTTL     = 5 * time.Second
	grokProbeRetryTTL       = 1 * time.Minute
	grokFreeQuotaWindow     = 24 * time.Hour
	openAICodexProbeVersion = codexCLIVersion // 与网关出站身份同源，避免两处硬编码版本各自漂移
)

// openAIProbeFailure distinguishes a failed discovery from a refresh timestamp.
// It shares the resource probe cache; only real failures delay initialization.
type openAIProbeFailure struct {
	at time.Time
}

// UsageCache 封装账户使用量相关的缓存
type UsageCache struct {
	apiCache          sync.Map           // accountID -> *apiUsageCache
	windowStatsCache  sync.Map           // accountID -> *windowStatsCache（按 scope 隔离窗口）
	antigravityCache  sync.Map           // accountID -> *antigravityUsageCache
	apiFlight         singleflight.Group // 防止同一账号的并发请求击穿缓存（Anthropic）
	antigravityFlight singleflight.Group // 防止同一 Antigravity 账号的并发请求击穿缓存
	openAIProbeCache  sync.Map           // quota resource accountID -> last probe time
	excelUsageFlight  singleflight.Group // Excel reads of the same parent snapshot
	openAIUsageFlight singleflight.Group // Global quota reads keyed by parent identity
	grokProbeCache    sync.Map           // accountID -> last billing probe attempt

	openAIWebInitialUsageCache sync.Map // accountID -> map[string]any，供相邻首次查询复用
	openAIWebUsageFlightMu     sync.Mutex
	openAIWebUsageFlights      map[int64]*openAIWebUsageFlight
	openAIWebInitialUsageTTL   time.Duration // 可注入，便于测试主动过期清理
}

// NewUsageCache 创建 UsageCache 实例
func NewUsageCache() *UsageCache {
	return &UsageCache{
		openAIWebUsageFlights:    make(map[int64]*openAIWebUsageFlight),
		openAIWebInitialUsageTTL: openAIWebInitialTTL,
	}
}

// WindowStats 窗口期统计
//
// cost: 账号口径费用（total_cost * account_rate_multiplier）
// standard_cost: 标准费用（total_cost，不含倍率）
// user_cost: 账号统计用户显示费用（订阅按 total_cost × 当前有效分组的成本显示倍率计算，其他情况回退日志 actual_cost；不改变实际扣款）
type WindowStats struct {
	Requests     int64   `json:"requests"`
	Tokens       int64   `json:"tokens"`
	Cost         float64 `json:"cost"`
	StandardCost float64 `json:"standard_cost"`
	UserCost     float64 `json:"user_cost"`
	// UpstreamErrors 仅今日统计填充；运维监控关闭时为 nil。
	UpstreamErrors *int64 `json:"upstream_errors,omitempty"`
}

// UsagePrediction exposes server-calculated capacity and the latest recorded resets.
type UsagePrediction struct {
	currentResetPending bool
	Current             *QuotaPredictionSnapshot `json:"current"`
	RecentResets        []QuotaPredictionReset   `json:"recent_resets"`
	CurrentStart        time.Time                `json:"current_start"`
	CurrentEnd          time.Time                `json:"current_end"`
}

// UsageProgress 使用量进度
type UsageProgress struct {
	// Relative countdowns have only second precision; explicit reset times stay exact.
	resetAtRelative      bool
	UtilizationSampledAt *time.Time `json:"utilization_sampled_at,omitempty"`
	// Only absolute provider boundaries may anchor local quota statistics.
	resetTrusted bool
	// Nil means legacy/unspecified; zero explicitly marks invalid window metadata.
	WindowMinutes      *int             `json:"window_minutes,omitempty"`
	Prediction         *UsagePrediction `json:"prediction,omitempty"`
	Utilization        float64          `json:"utilization"`                   // 使用率百分比 (0-100+，100表示100%)
	UtilizationUnknown bool             `json:"utilization_unknown,omitempty"` // 仅有本地统计，上游使用率未知
	ResetsAt           *time.Time       `json:"resets_at"`                     // 重置时间
	RemainingSeconds   int              `json:"remaining_seconds"`             // 距重置剩余秒数
	WindowStats        *WindowStats     `json:"window_stats,omitempty"`        // 窗口期统计（从窗口开始到当前的使用量）
	UsedRequests       int64            `json:"used_requests,omitempty"`
	LimitRequests      int64            `json:"limit_requests,omitempty"`
	RemainingRequests  *float64         `json:"remaining_requests,omitempty"`
}

// AntigravityQuotaGroup is a group of Antigravity models that share their quota windows.
type AntigravityQuotaGroup struct {
	Key         string                    `json:"key"` // bucket prefix, e.g. "gemini" or "3p"
	Name        string                    `json:"name"`
	Description string                    `json:"description,omitempty"`
	Windows     []*AntigravityQuotaWindow `json:"windows"`
}

// AntigravityQuotaWindow is one window ("5h" or "weekly") of an Antigravity quota group.
type AntigravityQuotaWindow struct {
	// Invalid provider ratios may still be displayed, but cannot become samples.
	sampleInvalid        bool
	Window               string           `json:"window"`
	Utilization          float64          `json:"utilization"` // used percentage, 0-100
	ResetsAt             *time.Time       `json:"resets_at"`
	BucketID             string           `json:"bucket_id,omitempty"`
	WindowMinutes        *int             `json:"window_minutes,omitempty"`
	UtilizationSampledAt *time.Time       `json:"utilization_sampled_at,omitempty"`
	WindowStats          *WindowStats     `json:"window_stats,omitempty"`
	Prediction           *UsagePrediction `json:"prediction,omitempty"`
}

// AntigravityModelQuota Antigravity 单个模型的配额信息
type AntigravityModelQuota struct {
	Utilization float64 `json:"utilization"` // 使用率 0-100
	ResetTime   string  `json:"reset_time"`  // 重置时间 ISO8601
}

// AntigravityModelDetail Antigravity 单个模型的详细能力信息
type AntigravityModelDetail struct {
	DisplayName        string          `json:"display_name,omitempty"`
	SupportsImages     *bool           `json:"supports_images,omitempty"`
	SupportsThinking   *bool           `json:"supports_thinking,omitempty"`
	ThinkingBudget     *int            `json:"thinking_budget,omitempty"`
	Recommended        *bool           `json:"recommended,omitempty"`
	MaxTokens          *int            `json:"max_tokens,omitempty"`
	MaxOutputTokens    *int            `json:"max_output_tokens,omitempty"`
	SupportedMimeTypes map[string]bool `json:"supported_mime_types,omitempty"`
}

// AICredit 表示 Antigravity 账号的 AI Credits 余额信息。
type AICredit struct {
	CreditType     string  `json:"credit_type,omitempty"`
	Amount         float64 `json:"amount,omitempty"`
	MinimumBalance float64 `json:"minimum_balance,omitempty"`
}

// UsageInfo 账号使用量信息
type UsageInfo struct {
	SIWCParentUnavailable bool                   `json:"siwc_parent_unavailable,omitempty"`
	OpenAICreditsSnapshot *openAICreditsSnapshot `json:"openai_credits_snapshot,omitempty"`
	FireFlyAdobe          *FireFlyAdobeUsage     `json:"firefly_adobe,omitempty"`
	Source                string                 `json:"source,omitempty"`               // "passive" or "active"
	UpdateMethod          string                 `json:"update_method,omitempty"`        // OpenAI OAuth 实际更新方式: "usage" or "response"
	UpdatedAt             *time.Time             `json:"updated_at,omitempty"`           // 更新时间
	FiveHour              *UsageProgress         `json:"five_hour"`                      // 5小时窗口
	SevenDay              *UsageProgress         `json:"seven_day,omitempty"`            // 7天窗口
	SevenDaySonnet        *UsageProgress         `json:"seven_day_sonnet,omitempty"`     // 7天Sonnet窗口
	SevenDayFable         *UsageProgress         `json:"seven_day_fable,omitempty"`      // 7天Fable窗口（响应头 7d_oi）
	GeminiSharedDaily     *UsageProgress         `json:"gemini_shared_daily,omitempty"`  // Gemini shared pool RPD (Google One / Code Assist)
	GeminiProDaily        *UsageProgress         `json:"gemini_pro_daily,omitempty"`     // Gemini Pro 日配额
	GeminiFlashDaily      *UsageProgress         `json:"gemini_flash_daily,omitempty"`   // Gemini Flash 日配额
	GeminiSharedMinute    *UsageProgress         `json:"gemini_shared_minute,omitempty"` // Gemini shared pool RPM (Google One / Code Assist)
	GeminiProMinute       *UsageProgress         `json:"gemini_pro_minute,omitempty"`    // Gemini Pro RPM
	GeminiFlashMinute     *UsageProgress         `json:"gemini_flash_minute,omitempty"`  // Gemini Flash RPM

	// Antigravity 多模型配额
	AntigravityQuota map[string]*AntigravityModelQuota `json:"antigravity_quota,omitempty"`
	// Antigravity per-group 5-hour and weekly windows (retrieveUserQuotaSummary). Within a group
	// every model shares both windows; fetchAvailableModels cannot tell the two apart.
	AntigravityQuotaGroups []*AntigravityQuotaGroup `json:"antigravity_quota_groups,omitempty"`

	// Complete summary identity is independent of displayable ratios/windows.
	antigravityAttributionConfig *antigravityAttributionConfig

	// 媒体生成用量（按类型聚合）
	MediaUsage map[string]int64 `json:"media_usage,omitempty"`

	// Grok / xAI 被动额度快照
	GrokRequestQuota       *xai.QuotaWindow `json:"grok_request_quota,omitempty"`
	GrokTokenQuota         *xai.QuotaWindow `json:"grok_token_quota,omitempty"`
	GrokRetryAfterSeconds  *int             `json:"grok_retry_after_seconds,omitempty"`
	GrokEntitlementStatus  string           `json:"grok_entitlement_status,omitempty"`
	GrokQuotaSnapshotState string           `json:"grok_quota_snapshot_state,omitempty"`
	GrokLastQuotaProbeAt   string           `json:"grok_last_quota_probe_at,omitempty"`
	GrokLastHeadersSeenAt  string           `json:"grok_last_headers_seen_at,omitempty"`
	GrokLastStatusCode     int              `json:"grok_last_status_code,omitempty"`
	GrokFreeTokenLimit     int64            `json:"grok_free_token_limit,omitempty"`
	GrokLocalUsage         *WindowStats     `json:"grok_local_usage,omitempty"`
	GrokLocalUsage24h      *WindowStats     `json:"grok_local_usage_24h,omitempty"`
	GrokLocalUsage7d       *WindowStats     `json:"grok_local_usage_7d,omitempty"`
	GrokLocalUsageMonthly  *WindowStats     `json:"grok_local_usage_monthly,omitempty"`
	// ThirtyDay is the official monthly billing window (used/monthlyLimit %).
	ThirtyDay   *UsageProgress      `json:"thirty_day,omitempty"`
	GrokBilling *xai.BillingSummary `json:"grok_billing,omitempty"`

	// Antigravity 账号级信息
	SubscriptionTier    string `json:"subscription_tier,omitempty"`     // 归一化订阅等级: FREE/PRO/ULTRA/UNKNOWN
	SubscriptionTierRaw string `json:"subscription_tier_raw,omitempty"` // 上游原始订阅等级名称

	// Antigravity 模型详细能力信息（与 antigravity_quota 同 key）
	AntigravityQuotaDetails map[string]*AntigravityModelDetail `json:"antigravity_quota_details,omitempty"`

	// Antigravity AI Credits 余额
	AICredits []AICredit `json:"ai_credits,omitempty"`

	// Kiro Credit 使用量（Kiro 按 Credit 计量，不是 Anthropic 5h/7d 窗口）
	KiroCredit *kiro.KiroCreditUsage `json:"kiro_credit,omitempty"`

	// OpenAI Free（Login）账号的 ChatGPT init 额度信息。
	// 来源：chatgpt.com/backend-api/conversation/init 的 blocked_features / limits_progress。
	OpenAIImageGen             *UsageProgress `json:"openai_image_gen,omitempty"`
	OpenAIFileUpload           *UsageProgress `json:"openai_file_upload,omitempty"`
	OpenAIChatGPTInitUpdatedAt *time.Time     `json:"openai_chatgpt_init_updated_at,omitempty"`
	PlusPriority               *UsageProgress `json:"plus_priority,omitempty"`

	// Antigravity 废弃模型转发规则 (old_model_id -> new_model_id)
	ModelForwardingRules map[string]string `json:"model_forwarding_rules,omitempty"`

	// Antigravity 账号是否被上游禁止 (HTTP 403)
	IsForbidden     bool   `json:"is_forbidden,omitempty"`
	ForbiddenReason string `json:"forbidden_reason,omitempty"`
	ForbiddenType   string `json:"forbidden_type,omitempty"` // "validation" / "violation" / "forbidden"
	ValidationURL   string `json:"validation_url,omitempty"` // 验证/申诉链接

	// 状态标记（从 ForbiddenType / HTTP 错误码推导）
	NeedsVerify bool `json:"needs_verify,omitempty"` // 需要人工验证（forbidden_type=validation）
	IsBanned    bool `json:"is_banned,omitempty"`    // 账号被封（forbidden_type=violation）
	NeedsReauth bool `json:"needs_reauth,omitempty"` // token 失效需重新授权（401）

	// 错误码（机器可读）：unsupported / forbidden / unauthenticated / rate_limited / network_error
	ErrorCode string `json:"error_code,omitempty"`

	// 获取 usage 时的错误信息（降级返回，而非 500）
	Error string `json:"error,omitempty"`
}

// ClaudeUsageWindow Anthropic /api/oauth/usage 返回的单个用量窗口
type ClaudeUsageWindow struct {
	Utilization float64 `json:"utilization"`
	ResetsAt    string  `json:"resets_at"`
}

// ClaudeUsageResponse Anthropic API返回的usage结构
type ClaudeUsageResponse struct {
	sampledAt                  time.Time
	fiveHourUtilizationMissing bool
	sevenDayUtilizationMissing bool
	FiveHour                   struct {
		Utilization float64 `json:"utilization"`
		ResetsAt    string  `json:"resets_at"`
	} `json:"five_hour"`
	SevenDay struct {
		Utilization float64 `json:"utilization"`
		ResetsAt    string  `json:"resets_at"`
	} `json:"seven_day"`
	SevenDaySonnet struct {
		Utilization float64 `json:"utilization"`
		ResetsAt    string  `json:"resets_at"`
	} `json:"seven_day_sonnet"`
	// Fable 专属 7d 窗口（对应响应头 7d_oi，claim 名为 seven_day_overage_included，
	// 见 anthropic-ratelimit-unified-representative-claim 头）。上游 usage API
	// 若不下发该字段，先读取 limits[]，仍缺失时 GetUsage 用被动采样回填。
	SevenDayOverageIncluded ClaudeUsageWindow `json:"seven_day_overage_included"`
	Limits                  []struct {
		Kind     string   `json:"kind"`
		Group    string   `json:"group"`
		Percent  *float64 `json:"percent"`
		ResetsAt string   `json:"resets_at"`
		Scope    struct {
			Model struct {
				DisplayName string `json:"display_name"`
			} `json:"model"`
			Surface json.RawMessage `json:"surface"`
		} `json:"scope"`
	} `json:"limits"`
}

// ClaudeUsageFetchOptions 包含获取 Claude 用量数据所需的所有选项
type ClaudeUsageFetchOptions struct {
	AccessToken string                  // OAuth access token
	ProxyURL    string                  // 代理 URL（可选）
	AccountID   int64                   // 账号 ID（用于连接池隔离）
	TLSProfile  *tlsfingerprint.Profile // TLS 指纹 Profile（nil 表示不启用）
	Fingerprint *Fingerprint            // 缓存的指纹信息（User-Agent 等）
}

// ClaudeUsageFetcher fetches usage data from Anthropic OAuth API
type ClaudeUsageFetcher interface {
	FetchUsage(ctx context.Context, accessToken, proxyURL string) (*ClaudeUsageResponse, error)
	// FetchUsageWithOptions 使用完整选项获取用量数据，支持 TLS 指纹和自定义 User-Agent
	FetchUsageWithOptions(ctx context.Context, opts *ClaudeUsageFetchOptions) (*ClaudeUsageResponse, error)
}

// AccountUsageService 账号使用量查询服务
type AccountUsageService struct {
	fireFlyAdobeCredits     *FireFlyAdobeCreditsService
	accountRepo             AccountRepository
	usageLogRepo            UsageLogRepository
	usageFetcher            ClaudeUsageFetcher
	geminiQuotaService      *GeminiQuotaService
	antigravityQuotaFetcher *AntigravityQuotaFetcher
	grokQuotaFetcher        *GrokQuotaFetcher
	grokQuotaService        *GrokQuotaService
	openAIQuotaService      *OpenAIQuotaService
	quotaPredictionService  *QuotaPredictionService
	kiroUsageFetcher        KiroUsageFetcher
	kiroTokenProvider       *KiroTokenProvider
	cache                   *UsageCache
	identityCache           IdentityCache
	tlsFPProfileService     *TLSFingerprintProfileService
	agentIdentityTaskMu     sync.Mutex
	agentIdentityWS         agentIdentityWSConnectionInvalidator
	opsMonitoring           opsMonitoringStatusReader
	openAIProbeMethodReader openAIUsageProbeMethodReader
	settingService          *SettingService
	proxyResolver           *ProxyResolver
}

// NewAccountUsageService 创建AccountUsageService实例
func NewAccountUsageService(
	accountRepo AccountRepository,
	usageLogRepo UsageLogRepository,
	usageFetcher ClaudeUsageFetcher,
	geminiQuotaService *GeminiQuotaService,
	antigravityQuotaFetcher *AntigravityQuotaFetcher,
	grokQuotaFetcher *GrokQuotaFetcher,
	args ...any,
) *AccountUsageService {
	var grokQuotaService *GrokQuotaService
	var openAIQuotaService *OpenAIQuotaService
	var quotaPredictionService *QuotaPredictionService
	var kiroUsageFetcher KiroUsageFetcher
	var kiroTokenProvider *KiroTokenProvider
	var cache *UsageCache
	var identityCache IdentityCache
	var tlsFPProfileService *TLSFingerprintProfileService
	var openAIProbeMethodReader openAIUsageProbeMethodReader
	var settingService *SettingService
	var proxyResolver *ProxyResolver

	for _, arg := range args {
		switch value := arg.(type) {
		case *GrokQuotaService:
			grokQuotaService = value
		case *OpenAIQuotaService:
			openAIQuotaService = value
		case *QuotaPredictionService:
			quotaPredictionService = value
		case KiroUsageFetcher:
			kiroUsageFetcher = value
		case *KiroTokenProvider:
			kiroTokenProvider = value
		case *UsageCache:
			cache = value
		case IdentityCache:
			identityCache = value
		case *TLSFingerprintProfileService:
			tlsFPProfileService = value
		case *SettingService:
			settingService = value
			openAIProbeMethodReader = value
		case openAIUsageProbeMethodReader:
			openAIProbeMethodReader = value
		case *ProxyResolver:
			proxyResolver = value
		}
	}

	return &AccountUsageService{
		accountRepo:             accountRepo,
		usageLogRepo:            usageLogRepo,
		usageFetcher:            usageFetcher,
		geminiQuotaService:      geminiQuotaService,
		antigravityQuotaFetcher: antigravityQuotaFetcher,
		grokQuotaFetcher:        grokQuotaFetcher,
		grokQuotaService:        grokQuotaService,
		openAIQuotaService:      openAIQuotaService,
		quotaPredictionService:  quotaPredictionService,
		kiroUsageFetcher:        kiroUsageFetcher,
		kiroTokenProvider:       kiroTokenProvider,
		cache:                   cache,
		identityCache:           identityCache,
		tlsFPProfileService:     tlsFPProfileService,
		openAIProbeMethodReader: openAIProbeMethodReader,
		settingService:          settingService,
		proxyResolver:           proxyResolver,
	}
}

func (s *AccountUsageService) resolveAccountProxy(ctx context.Context, account *Account, targetURL string) (*ResolvedProxy, error) {
	if s == nil {
		return ResolveAccountProxy(ctx, nil, account, targetURL)
	}
	return ResolveAccountProxy(ctx, s.proxyResolver, account, targetURL)
}

func (s *AccountUsageService) reportProxyPoolUpstreamStatus(account *Account, resolved *ResolvedProxy, targetURL string, statusCode int) {
	if s != nil && s.proxyResolver != nil {
		s.proxyResolver.ReportResolvedUpstreamStatus(account, resolved, targetURL, statusCode)
	}
}

func (s *AccountUsageService) reportProxyPoolUpstreamError(account *Account, resolved *ResolvedProxy, targetURL string, err error) {
	if s != nil && s.proxyResolver != nil {
		s.proxyResolver.ReportResolvedUpstreamError(account, resolved, targetURL, err)
	}
}

func supportsAnthropicPassiveUsage(account *Account) bool {
	return account != nil && account.IsAnthropicOAuthOrSetupToken()
}

func batchUsageErrorMessage(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func (s *AccountUsageService) getUsageForAccount(ctx context.Context, account *Account, forceProbe bool) (*UsageInfo, error) {
	if account.IsSIWCShadow() {
		return s.getSIWCUsage(ctx, account, forceProbe, false)
	}
	if err := scopedAccountAccess(ctx, s.accountRepo, account, "accounts.usage.read", true); err != nil {
		return nil, err
	}
	if account == nil {
		return nil, fmt.Errorf("account is required")
	}
	if account.IsOpenAISiwc() {
		return buildUnsupportedUsageInfo(ErrOpenAISiwcInferenceUnavailable.Error()), nil
	}
	if account.IsBasispointsExcelShadow() {
		return s.getExcelUsage(ctx, account, forceProbe)
	}
	if account.IsFireFlyAdobe() {
		return s.fireFlyAdobeCredits.Get(ctx, account, account.Status == "" || account.Status == StatusActive, forceProbe), nil
	}
	accountID := account.ID

	// Dedicated UI load-test accounts must remain fully interactive without ever
	// contacting Anthropic with synthetic credentials. Reuse the same persisted
	// passive snapshot that the account table loads on mount.
	if account.IsSyntheticUITest() && account.IsAnthropicOAuthOrSetupToken() {
		return s.getPassiveUsageForAccount(ctx, account)
	}

	if IsOpenAIWebAccount(account) {
		return s.getOpenAIWebUsage(ctx, account, forceProbe), nil
	}

	if account.Platform == PlatformKiro {
		usage, err := s.getKiroUsage(ctx, account)
		if err == nil && usageAllowsRecoverableErrorClear(usage) {
			s.tryClearRecoverableAccountError(ctx, account)
		}
		return usage, err
	}

	if account.Platform == PlatformOpenAI && account.Type == AccountTypeOAuth {
		usage, err := s.getOpenAIUsage(ctx, account, forceProbe)
		if err == nil && usageAllowsRecoverableErrorClear(usage) {
			s.tryClearRecoverableAccountError(ctx, account)
		}
		return usage, err
	}

	if account.Platform == PlatformGemini {
		usage, err := s.getGeminiUsage(ctx, account)
		if err == nil && usageAllowsRecoverableErrorClear(usage) {
			s.tryClearRecoverableAccountError(ctx, account)
		}
		return usage, err
	}

	// Antigravity 平台：使用 AntigravityQuotaFetcher 获取额度
	if account.Platform == PlatformAntigravity {
		usage, err := s.getAntigravityUsage(ctx, account, forceProbe)
		if err == nil && usageAllowsRecoverableErrorClear(usage) {
			s.tryClearRecoverableAccountError(ctx, account)
		}
		return usage, err
	}

	if account.Platform == PlatformGrok {
		usage, err := s.getGrokUsage(ctx, account, forceProbe)
		if err == nil && usage != nil && usage.Error == "" {
			s.tryClearRecoverableAccountError(ctx, account)
		}
		return usage, err
	}

	// 只有oauth类型账号可以通过API获取usage（有profile scope）
	if account.CanGetUsage() {
		var apiResp *ClaudeUsageResponse

		// 1. 检查缓存（成功响应 3 分钟 / 错误响应 1 分钟）
		if cached, ok := s.cache.apiCache.Load(accountID); ok {
			if cache, ok := cached.(*apiUsageCache); ok {
				age := time.Since(cache.timestamp)
				if cache.err != nil && age < apiErrorCacheTTL {
					// 负缓存命中：返回缓存的错误，避免重试风暴
					return nil, cache.err
				}
				if cache.response != nil && age < apiCacheTTL {
					apiResp = cachedClaudeUsageResponse(cache)
				}
			}
		}

		// 2. 如果没有有效缓存，通过 singleflight 从 API 获取（防止并发击穿）
		if apiResp == nil {
			// 随机延迟：打散多账号并发请求，避免同一时刻大量相同 TLS 指纹请求
			// 触发上游反滥用检测。延迟范围 0~800ms，仅在缓存未命中时生效。
			jitter := time.Duration(rand.Int64N(int64(apiQueryMaxJitter)))
			select {
			case <-time.After(jitter):
			case <-ctx.Done():
				return nil, ctx.Err()
			}

			flightKey := fmt.Sprintf("usage:%d", accountID)
			result, flightErr, _ := s.cache.apiFlight.Do(flightKey, func() (any, error) {
				// 再次检查缓存（可能在等待 singleflight 期间被其他请求填充）
				if cached, ok := s.cache.apiCache.Load(accountID); ok {
					if cache, ok := cached.(*apiUsageCache); ok {
						age := time.Since(cache.timestamp)
						if cache.err != nil && age < apiErrorCacheTTL {
							return nil, cache.err
						}
						if cache.response != nil && age < apiCacheTTL {
							return cachedClaudeUsageResponse(cache), nil
						}
					}
				}
				resp, fetchErr := s.fetchOAuthUsageRaw(ctx, account)
				if fetchErr != nil {
					// 负缓存：缓存错误响应，防止后续请求重复触发 429
					s.cache.apiCache.Store(accountID, &apiUsageCache{
						err:       fetchErr,
						timestamp: time.Now(),
					})
					return nil, fetchErr
				}
				// Preserve the provider observation time across cache hits and singleflight.
				if resp != nil {
					resp.sampledAt = time.Now().UTC()
				}
				// 缓存成功响应
				s.cache.apiCache.Store(accountID, &apiUsageCache{
					response:  resp,
					timestamp: time.Now(),
				})
				return resp, nil
			})
			if flightErr != nil {
				return nil, flightErr
			}
			apiResp, _ = result.(*ClaudeUsageResponse)
		}

		// 3. 构建 UsageInfo（每次都重新计算 RemainingSeconds）
		now := time.Now()
		usage := s.buildUsageInfo(apiResp, &now)

		// 4. 添加窗口统计（有独立缓存，1 分钟）
		s.addWindowStats(ctx, account, usage)

		// 5. 将主动查询结果同步到被动缓存，下次 passive 加载即为最新值；
		// 其中还会在上游明确给出已回落的 7d_oi 用量时撤销窗口耗尽写入的模型级限流。
		s.syncActiveToPassive(ctx, account, usage)

		// 6. 上游 usage API 目前不一定下发 Fable 7d 窗口；缺失时回填被动采样
		// （7d_oi 响应头）的数据，避免主动查询后 7d F 进度条丢失。
		if usage.SevenDayFable == nil {
			usage.SevenDayFable = buildPassiveUsageWindow(account.Extra, "passive_usage_7d_oi_utilization", "passive_usage_7d_oi_reset")
		}

		s.tryClearRecoverableAccountError(ctx, account)
		return usage, nil
	}

	// Setup Token 没有 profile scope，复用响应头采样的窗口数据，不能主动调用 usage API。
	if account.Type == AccountTypeSetupToken {
		if supportsAnthropicPassiveUsage(account) {
			return s.getPassiveUsageForAccount(ctx, account)
		}
		usage := s.estimateSetupTokenUsage(account)
		s.addWindowStats(ctx, account, usage)
		return usage, nil
	}

	// API Key账号不支持usage查询
	return nil, fmt.Errorf("account type %s does not support usage query", account.Type)
}

// GetUsage 获取账号使用量
// OAuth账号: 调用Anthropic API获取真实数据（需要profile scope），API响应缓存10分钟，窗口统计缓存1分钟
// Setup Token账号: 返回响应头采样的5h/7d窗口；无5h采样时回退到session_window估算
// API Key账号: 不支持usage查询
func (s *AccountUsageService) GetUsage(ctx context.Context, accountID int64, force ...bool) (*UsageInfo, error) {
	forceProbe := len(force) > 0 && force[0]

	account, err := s.accountRepo.GetByID(ctx, accountID)
	if err != nil {
		return nil, fmt.Errorf("get account failed: %w", err)
	}

	if account.Status != "" && account.Status != StatusActive {
		return s.getCachedUsageForAccount(ctx, account)
	}
	return s.getUsageForAccount(ctx, account, forceProbe)
}

// getExcelUsage reads canonical parent windows, never the parent's ChatGPT view.
func (s *AccountUsageService) getExcelUsage(ctx context.Context, account *Account, force bool) (*UsageInfo, error) {
	read := func() (any, error) {
		parent, err := resolveCredentialAccount(ctx, s.accountRepo, account)
		if err != nil {
			return nil, err
		}
		now := time.Now()
		snapshot := &UsageInfo{}
		applyExtraToUsage(snapshot, parent.Extra, now)
		if account.Status != StatusActive || (parent.Status != "" && parent.Status != StatusActive) || excelQuotaSnapshotParentBlockReason(parent) != "" {
			return s.buildOpenAIResourceUsage(ctx, parent), nil
		}
		if openAIUsageBatchReads(ctx)[parent.ID] != nil {
			return s.readSharedOpenAIResourceUsage(ctx, parent, force)
		}
		if !force {
			missing := snapshot.FiveHour == nil && snapshot.SevenDay == nil
			if !shouldRefreshOpenAICodexSnapshot(parent, snapshot, now) ||
				(missing && !s.shouldInitializeOpenAICodexSnapshot(parent.ID, now)) ||
				(!missing && !s.shouldProbeOpenAICodexSnapshot(parent.ID, now)) {
				return s.buildOpenAIResourceUsage(ctx, parent), nil
			}
		}
		// Inference cooldowns do not prevent WHAM observation. Complete healthy
		// OAuth windows use the same ordinary recovery policy as other WHAM reads.
		if parent.IsRateLimited() {
			updates, _, err := s.probeOpenAICodexSnapshot(ctx, parent, func(current *Account) { parent = current })
			if err == nil && len(updates) > 0 {
				err = s.accountRepo.UpdateExtra(ctx, parent.ID, updates)
				if err == nil {
					mergeAccountExtra(parent, updates)
					if current, loadErr := s.accountRepo.GetByID(ctx, parent.ID); loadErr == nil && current != nil {
						parent = current
					}
				}
			}
			usage := s.buildOpenAIResourceUsage(ctx, parent)
			if s.cache != nil {
				if err != nil || (usage.FiveHour == nil && usage.SevenDay == nil) {
					s.cache.openAIProbeCache.Store(parent.ID, openAIProbeFailure{at: time.Now()})
				} else {
					s.cache.openAIProbeCache.Store(parent.ID, time.Now())
				}
			}
			if err != nil {
				return nil, err
			}
			return usage, nil
		}
		// Both OAuth and Web parents use the same WHAM refresh and ledger.
		// Persist before releasing the existing Excel flight.
		return s.readSharedOpenAIResourceUsage(ctx, parent, true)
	}
	if s.cache == nil {
		result, err := read()
		if err != nil {
			return nil, err
		}
		return result.(*UsageInfo), nil
	}
	// A force request cannot join a normal cache hit.
	key := fmt.Sprintf("%d:%t:%s", *account.ParentAccountID, force, openAIQuotaFlightScope(ctx))
	result, err, _ := s.cache.excelUsageFlight.Do(key, read)
	if err != nil {
		return nil, err
	}
	return result.(*UsageInfo), nil
}

func (s *AccountUsageService) buildOpenAIResourceUsage(ctx context.Context, account *Account) *UsageInfo {
	now := time.Now()
	usage := &UsageInfo{Source: "passive", UpdateMethod: "usage"}
	applyExtraToUsage(usage, account.Extra, now)
	s.addOpenAIWindowStats(ctx, account, usage, now)
	if usage.FiveHour == nil && usage.SevenDay == nil {
		usage.ErrorCode, usage.Error = "snapshot_unavailable", "OAuth quota snapshot is unavailable; refresh quota"
	}
	if s.quotaPredictionService != nil {
		attachOpenAIQuotaPrediction(usage, s.quotaPredictionService.Read(ctx, account, now, false))
	}
	enrichUsageWithAccountError(usage, account)
	return usage
}

// getCachedUsageForAccount 只读取既有缓存/被动快照，不探测上游，也不清除账号异常。
// 缓存未命中时保留未知状态，不生成不存在的 Excel 额度窗口。
func (s *AccountUsageService) getCachedUsageForAccount(ctx context.Context, account *Account) (*UsageInfo, error) {
	if account.IsSIWCShadow() {
		return s.getSIWCUsage(ctx, account, false, true)
	}
	if err := scopedAccountAccess(ctx, s.accountRepo, account, "accounts.usage.read", true); err != nil {
		return nil, err
	}
	if account.IsOpenAISiwc() {
		return buildUnsupportedUsageInfo(ErrOpenAISiwcInferenceUnavailable.Error()), nil
	}
	if account.IsBasispointsExcelShadow() {
		parent, err := resolveCredentialAccount(ctx, s.accountRepo, account)
		if err != nil {
			return nil, err
		}
		return s.buildOpenAIResourceUsage(ctx, parent), nil
	}
	if account.IsFireFlyAdobe() {
		return s.fireFlyAdobeCredits.Get(ctx, account, false, false), nil
	}
	now := time.Now()
	empty := &UsageInfo{UpdatedAt: &now}
	if IsOpenAIWebAccount(account) {
		if account.ChatGPTFreeInitUpdatedAt() == nil {
			updates, _ := s.loadOpenAIWebInitialUsage(account.ID)
			account = accountWithExtraUpdates(account, updates)
		}
		usage := s.buildChatGPTFreeLoginUsage(account)
		codex := s.buildOpenAIResourceUsage(ctx, account)
		usage.FiveHour, usage.SevenDay = codex.FiveHour, codex.SevenDay
		usage.UpdateMethod = codex.UpdateMethod
		usage.OpenAICreditsSnapshot = codex.OpenAICreditsSnapshot
		return usage, nil
	}
	if account.Platform == PlatformOpenAI && account.Type == AccountTypeOAuth {
		empty.Source = "passive"
		applyExtraToUsage(empty, account.Extra, now)
		s.addOpenAIWindowStats(ctx, account, empty, now)
		if s.quotaPredictionService != nil {
			prediction := s.quotaPredictionService.Read(ctx, account, now, false)
			attachOpenAIQuotaPrediction(empty, prediction)
		}
		return empty, nil
	}
	if account.Platform == PlatformAntigravity && s.cache != nil {
		if cached, ok := s.cache.antigravityCache.Load(account.ID); ok {
			if entry, ok := cached.(*antigravityUsageCache); ok && entry.usageInfo != nil && time.Since(entry.timestamp) < antigravityCacheTTL(entry.usageInfo) {
				return s.antigravityUsageWithPrediction(ctx, account, entry.usageInfo, now, false), nil
			}
		}
	}
	if supportsAnthropicPassiveUsage(account) {
		if s.cache != nil {
			if cached, ok := s.cache.apiCache.Load(account.ID); ok {
				if entry, ok := cached.(*apiUsageCache); ok && entry.response != nil && time.Since(entry.timestamp) < apiCacheTTL {
					usage := s.buildUsageInfo(cachedClaudeUsageResponse(entry), &entry.timestamp)
					s.addWindowStats(ctx, account, usage)
					return usage, nil
				}
			}
		}
		return s.getPassiveUsageForAccount(ctx, account)
	}
	if account.Platform == PlatformGrok && s.grokQuotaFetcher != nil {
		usage := s.grokQuotaFetcher.BuildUsageInfo(account)
		if usage.GrokBilling != nil || usage.GrokRequestQuota != nil || usage.GrokTokenQuota != nil {
			return usage, nil
		}
		return empty, nil
	}
	if account.Platform == PlatformKiro {
		if _, ok := account.Extra["kiro_credit_used"]; ok {
			empty.KiroCredit = &kiro.KiroCreditUsage{
				Used:              parseExtraFloat64(account.Extra["kiro_credit_used"]),
				Limit:             parseExtraFloat64(account.Extra["kiro_credit_limit"]),
				Remaining:         parseExtraFloat64(account.Extra["kiro_credit_remaining"]),
				Utilization:       parseExtraFloat64(account.Extra["kiro_credit_utilization"]),
				SubscriptionTitle: account.GetExtraString("kiro_subscription_title"),
				OverageStatus:     account.GetExtraString("kiro_overage_status"),
			}
			if resetAt, err := time.Parse(time.RFC3339, account.GetExtraString("kiro_credit_resets_at")); err == nil {
				empty.KiroCredit.ResetsAt = &resetAt
			}
		}
	}
	return empty, nil
}

// GetUsageForAccount 已加载账号的使用量直通入口（配额监控 fetcher 复用，
// 避免缓存未命中时账号被加载两次——每次 GetByID 含 proxies/groups 联查）。
func (s *AccountUsageService) GetUsageForAccount(ctx context.Context, account *Account, force ...bool) (*UsageInfo, error) {
	forceProbe := len(force) > 0 && force[0]
	return s.getUsageForAccount(ctx, account, forceProbe)
}

// GetUsageBatch 批量获取账号使用量。
// Anthropic OAuth/SetupToken 统一走 passive 链路，其他账号复用现有主动查询逻辑。
// 关闭调度不影响查询；非 active 账号仅返回缓存，不探测上游。
// 单个账号失败不会中断整批请求，错误会按账号返回。
func (s *AccountUsageService) GetUsageBatch(ctx context.Context, accountIDs []int64, force bool) (map[int64]*UsageInfo, map[int64]string, error) {
	if adminaccess.RestrictedFromContext(ctx) != nil {
		if len(accountIDs) > 100 {
			return nil, nil, fmt.Errorf("账户数量超过限制")
		}
		for _, id := range accountIDs {
			if id <= 0 {
				return nil, nil, fmt.Errorf("账户 ID 无效")
			}
		}
	}
	ctx, cancel := context.WithTimeout(ctx, fireFlyAdobeUsageBatchTimeout)
	defer cancel()
	uniqueIDs := make([]int64, 0, len(accountIDs))
	seen := make(map[int64]struct{}, len(accountIDs))
	for _, accountID := range accountIDs {
		if accountID <= 0 {
			continue
		}
		if _, ok := seen[accountID]; ok {
			continue
		}
		seen[accountID] = struct{}{}
		uniqueIDs = append(uniqueIDs, accountID)
	}

	usageByAccount := make(map[int64]*UsageInfo, len(uniqueIDs))
	errorsByAccount := make(map[int64]string)
	if len(uniqueIDs) == 0 {
		return usageByAccount, errorsByAccount, nil
	}

	accounts, err := s.accountRepo.GetByIDs(ctx, uniqueIDs)
	if err != nil {
		return nil, nil, fmt.Errorf("get accounts failed: %w", err)
	}

	accountsByID := make(map[int64]*Account, len(accounts))
	for _, account := range accounts {
		if account == nil {
			continue
		}
		accountsByID[account.ID] = account
	}

	parentReads := make(map[int64]*openAIUsageBatchRead)
	var missingParents, bindingIDs []int64
	for _, account := range accountsByID {
		if account.IsSIWCShadow() {
			parentID := account.ResourceAccountID()
			parentReads[parentID] = &openAIUsageBatchRead{results: make(map[string]openAIUsageResult)}
			bindingIDs = append(bindingIDs, account.ID, parentID)
			if accountsByID[parentID] == nil {
				missingParents = append(missingParents, parentID)
			}
		}
	}
	if len(parentReads) != 0 {
		parents := make(map[int64]*Account, len(parentReads))
		for id := range parentReads {
			parents[id] = accountsByID[id]
		}
		if len(missingParents) > 0 {
			rows, err := s.accountRepo.GetByIDs(ctx, NormalizePositiveInt64IDs(missingParents))
			if err != nil {
				return nil, nil, fmt.Errorf("get SIWC usage sources: %w", err)
			}
			for _, row := range rows {
				if row != nil {
					parents[row.ID] = row
				}
			}
		}
		ctx = context.WithValue(ctx, openAIUsageBatchKey{}, parentReads)
		ctx = context.WithValue(ctx, siwcUsageBatchParentsKey{}, parents)
	}
	if adminaccess.RestrictedFromContext(ctx) != nil {
		parents, _ := ctx.Value(siwcUsageBatchParentsKey{}).(map[int64]*Account)
		for _, id := range uniqueIDs {
			account := accountsByID[id]
			if err := scopedAccountAccess(ctx, s.accountRepo, account, "accounts.usage.read", !account.IsSIWCShadow()); err != nil {
				return nil, nil, err
			}
			if account.IsSIWCShadow() {
				parent := parents[account.ResourceAccountID()]
				if parent != nil && parent.IsShadow() {
					parent = nil
				}
				if err := scopedAccountAccess(ctx, s.accountRepo, parent, "accounts.usage.read", false); err != nil {
					return nil, nil, err
				}
			}
		}
	}
	var mu sync.Mutex
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(6)

	for _, accountID := range uniqueIDs {
		id := accountID
		account := accountsByID[id]
		if account == nil {
			mu.Lock()
			errorsByAccount[id] = ErrAccountNotFound.Error()
			mu.Unlock()
			continue
		}

		g.Go(func() error {
			var usage *UsageInfo
			var usageErr error
			if account.Status != "" && account.Status != StatusActive {
				usage, usageErr = s.getCachedUsageForAccount(gctx, account)
			} else if supportsAnthropicPassiveUsage(account) {
				usage, usageErr = s.getPassiveUsageForAccount(gctx, account)
			} else {
				usage, usageErr = s.getUsageForAccount(gctx, account, force)
			}
			mu.Lock()
			defer mu.Unlock()
			if usageErr != nil {
				errorsByAccount[id] = batchUsageErrorMessage(usageErr)
				return nil
			}
			usageByAccount[id] = usage
			return nil
		})
	}

	if err := g.Wait(); err != nil {
		return nil, nil, err
	}
	if len(bindingIDs) != 0 {
		rows, err := s.accountRepo.GetByIDs(ctx, NormalizePositiveInt64IDs(bindingIDs))
		if err != nil {
			return nil, nil, fmt.Errorf("recheck SIWC usage sources: %w", err)
		}
		current := make(map[int64]*Account, len(rows))
		for _, row := range rows {
			if row != nil {
				current[row.ID] = row
			}
		}
		for id, original := range accountsByID {
			if !original.IsSIWCShadow() || usageByAccount[id] == nil {
				continue
			}
			child, parent := current[id], current[original.ResourceAccountID()]
			if !SIWCQuotaParentMatches(child, parent) || !matchesSIWCUsageSourceBinding(WithSIWCUsageSourceBinding(ctx, original), parent) ||
				scopedAccountAccess(ctx, s.accountRepo, child, "accounts.usage.read", false) != nil ||
				scopedAccountAccess(ctx, s.accountRepo, parent, "accounts.usage.read", false) != nil {
				usageByAccount[id] = &UsageInfo{Source: "passive", SIWCParentUnavailable: true}
				continue
			}
			s.redactSIWCUsage(ctx, child, parent, usageByAccount[id])
		}
	}
	return usageByAccount, errorsByAccount, nil
}

// GetPassiveUsage 从 Account.Extra 中的被动采样数据构建 UsageInfo，不调用外部 API。
// 仅适用于 Anthropic OAuth / SetupToken 账号。
func (s *AccountUsageService) GetPassiveUsage(ctx context.Context, accountID int64) (*UsageInfo, error) {
	account, err := s.accountRepo.GetByID(ctx, accountID)
	if err != nil {
		return nil, fmt.Errorf("get account failed: %w", err)
	}
	if err := scopedAccountAccess(ctx, s.accountRepo, account, "accounts.usage.read", false); err != nil {
		return nil, err
	}

	if account.Status != "" && account.Status != StatusActive {
		return s.getCachedUsageForAccount(ctx, account)
	}
	if IsOpenAIWebAccount(account) {
		return s.buildChatGPTFreeLoginUsage(account), nil
	}

	return s.getPassiveUsageForAccount(ctx, account)
}

func (s *AccountUsageService) getPassiveUsageForAccount(ctx context.Context, account *Account) (*UsageInfo, error) {
	if account.IsSIWCShadow() {
		return s.getSIWCUsage(ctx, account, false, true)
	}
	if err := scopedAccountAccess(ctx, s.accountRepo, account, "accounts.usage.read", false); err != nil {
		return nil, err
	}
	if account.IsFireFlyAdobe() {
		return s.fireFlyAdobeCredits.Get(ctx, account, false, false), nil
	}
	if !supportsAnthropicPassiveUsage(account) {
		return nil, fmt.Errorf("passive usage only supported for Anthropic OAuth/SetupToken accounts")
	}

	// 复用 estimateSetupTokenUsage 构建 5h 窗口（OAuth 和 SetupToken 逻辑一致）
	info := s.estimateSetupTokenUsage(account)
	info.Source = "passive"

	// 设置采样时间
	if raw, ok := account.Extra["passive_usage_sampled_at"]; ok {
		if str, ok := raw.(string); ok {
			if t, err := time.Parse(time.RFC3339, str); err == nil {
				info.UpdatedAt = &t
			}
		}
	}

	// 构建 7d 窗口（从被动采样数据）
	info.SevenDay = buildPassiveUsageWindow(account.Extra, "passive_usage_7d_utilization", "passive_usage_7d_reset")

	// 构建 7d Fable 窗口（从被动采样的 7d_oi 响应头数据）
	info.SevenDayFable = buildPassiveUsageWindow(account.Extra, "passive_usage_7d_oi_utilization", "passive_usage_7d_oi_reset")

	applyAnthropicPassiveSamples(info, account.Extra, time.Now())
	// 添加窗口统计
	s.addWindowStats(ctx, account, info)
	if account.IsSyntheticUITest() {
		applySyntheticWindowStats(info, account.Extra)
	}

	return info, nil
}

func applySyntheticWindowStats(info *UsageInfo, extra map[string]any) {
	if info == nil || info.FiveHour == nil || len(extra) == 0 {
		return
	}
	raw, ok := extra["synthetic_window_stats"].(map[string]any)
	if !ok {
		return
	}
	info.FiveHour.WindowStats = &WindowStats{
		Requests:     int64(parseExtraInt(raw["requests"])),
		Tokens:       int64(parseExtraInt(raw["tokens"])),
		Cost:         parseExtraFloat64(raw["cost"]),
		StandardCost: parseExtraFloat64(raw["standard_cost"]),
		UserCost:     parseExtraFloat64(raw["user_cost"]),
	}
}

// buildPassiveUsageWindow 从 Extra 中的被动采样数据（utilization 为 0-1 小数、reset 为 Unix 秒）
// 构建用量窗口，无数据时返回 nil。
func buildPassiveUsageWindow(extra map[string]any, utilKey, resetKey string) *UsageProgress {
	util := parseExtraFloat64(extra[utilKey])
	resetRaw := parseExtraFloat64(extra[resetKey])
	if util <= 0 && resetRaw <= 0 {
		return nil
	}
	var resetAt *time.Time
	var remaining int
	if resetRaw > 0 {
		t := time.Unix(int64(resetRaw), 0)
		resetAt = &t
		remaining = int(time.Until(t).Seconds())
		if remaining < 0 {
			remaining = 0
		}
	}
	return &UsageProgress{
		Utilization:      util * 100,
		ResetsAt:         resetAt,
		RemainingSeconds: remaining,
		resetTrusted:     resetAt != nil,
	}
}

// syncActiveToPassive 将主动查询的最新数据回写到 Extra 被动缓存，
// 这样下次被动加载时能看到最新值。
//
// 主动查询是“重置卡生效后额度已恢复”最直接的观测点：这里在拿到 API 明确回报的
// 7d_oi 用量后，顺手撤销窗口耗尽写入的模型级限流。回填被动采样发生在调用方，
// 因此本函数的 usage.SevenDayFable 一定是上游返回值，不会把旧采样当成恢复依据。
func (s *AccountUsageService) syncActiveToPassive(ctx context.Context, account *Account, usage *UsageInfo) {
	if account == nil {
		return
	}
	accountID := account.ID
	extraUpdates := make(map[string]any, 4)

	if usage.FiveHour != nil {
		extraUpdates["session_window_utilization"] = usage.FiveHour.Utilization / 100
	}
	if usage.SevenDay != nil {
		extraUpdates["passive_usage_7d_utilization"] = usage.SevenDay.Utilization / 100
		if usage.SevenDay.ResetsAt != nil {
			extraUpdates["passive_usage_7d_reset"] = usage.SevenDay.ResetsAt.Unix()
		}
	}
	if usage.SevenDayFable != nil {
		extraUpdates["passive_usage_7d_oi_utilization"] = usage.SevenDayFable.Utilization / 100
		if usage.SevenDayFable.ResetsAt != nil {
			extraUpdates["passive_usage_7d_oi_reset"] = usage.SevenDayFable.ResetsAt.Unix()
		}
	}

	writeAnthropicSampleExtra(extraUpdates, "5h", usage.FiveHour)
	writeAnthropicSampleExtra(extraUpdates, "7d", usage.SevenDay)
	if len(extraUpdates) > 0 {
		updatedAt := time.Now().UTC()
		if usage.UpdatedAt != nil {
			updatedAt = *usage.UpdatedAt
		}
		extraUpdates["passive_usage_sampled_at"] = updatedAt.UTC().Format(time.RFC3339Nano)
		if err := s.accountRepo.UpdateExtra(ctx, accountID, extraUpdates); err != nil {
			slog.Warn("sync_active_to_passive_failed", "account_id", accountID, "error", err)
		}
	}

	// 5h ResetsAt 必须回写到 SessionWindowEnd column，estimateSetupTokenUsage
	// 读这个字段作为窗口结束时间；只塞 Extra 会让 UI 一直拿到上个窗口的过期时间。
	if usage.FiveHour != nil && usage.FiveHour.ResetsAt != nil {
		if err := s.accountRepo.UpdateSessionWindowEnd(ctx, accountID, *usage.FiveHour.ResetsAt); err != nil {
			slog.Warn("sync_active_to_passive_session_window_end_failed", "account_id", accountID, "error", err)
		}
	}

	if usage.SevenDayFable != nil {
		recoverAnthropicFableWindowLimit(ctx, s.accountRepo, account, usage.SevenDayFable.Utilization/100)
	}
}

// getOpenAIUsage reads and refreshes the global WHAM quota for OAuth and Web.
// ChatGPT product quotas are composed separately by the Web caller.
func (s *AccountUsageService) readOpenAIUsage(ctx context.Context, account *Account, forceRefresh bool) (*UsageInfo, error) {
	if account.IsOpenAISiwc() {
		return buildUnsupportedUsageInfo(ErrOpenAISiwcInferenceUnavailable.Error()), nil
	}
	now := time.Now()
	usage := &UsageInfo{Source: "passive"}
	if method := s.resolveOpenAIUsageUpdateMethod(ctx, account); method != "" {
		usage.UpdateMethod = method
	}

	if account == nil {
		return usage, nil
	}
	restricted := adminaccess.RestrictedFromContext(ctx) != nil
	// Fresh WHAM observations project rate limits in the probe; cached snapshots
	// only feed display/statistics and preserve the account's recovered state.
	defer func() {
		enrichUsageWithAccountError(usage, account)
		s.addOpenAIWindowStats(ctx, account, usage, time.Now())
		s.addOpenAIUsagePrediction(ctx, account, usage, time.Now(), forceRefresh)
	}()

	applyExtraToUsage(usage, account.Extra, now)
	missingSnapshot := usage.FiveHour == nil && usage.SevenDay == nil
	probeAttempted, probeFailed := false, false
	defer func() {
		if !probeAttempted || s.cache == nil {
			return
		}
		if probeFailed || usage.ErrorCode != "" || (usage.FiveHour == nil && usage.SevenDay == nil) {
			s.cache.openAIProbeCache.Store(account.ID, openAIProbeFailure{at: time.Now()})
		} else {
			s.cache.openAIProbeCache.Store(account.ID, time.Now())
		}
	}()

	applySnapshot := func(updates map[string]any) {
		localUpdates := make(map[string]any, len(updates)+1)
		for key, value := range updates {
			localUpdates[key] = value
		}
		markOpenAIQuotaPredictionSample(localUpdates)
		mergeAccountExtra(account, localUpdates)
		if s.accountRepo != nil {
			if current, err := s.accountRepo.GetByID(ctx, account.ID); err == nil && current != nil {
				account.RateLimitedAt = cloneTimePtr(current.RateLimitedAt)
				account.RateLimitResetAt = cloneTimePtr(current.RateLimitResetAt)
				account.OverloadUntil = cloneTimePtr(current.OverloadUntil)
				account.UpdatedAt = current.UpdatedAt
			}
		}
		applyExtraToUsage(usage, account.Extra, now)
		if hasOpenAIQuotaObservation(updates) {
			usage.Source = "active"
		}
	}

	usedCurrentSnapshot := false
	useCurrentSnapshot := func(current *Account) {
		// Rejected observations remain read-only. Display the accepted current
		// snapshot without mutating the account captured by the caller.
		account = current
		usedCurrentSnapshot = true
		applyExtraToUsage(usage, current.Extra, time.Now())
	}

	refreshShadowSnapshot := func() bool {
		if !account.IsSparkShadow() || s.openAIQuotaService == nil {
			return false
		}
		quotaUsage, err := s.openAIQuotaService.QueryUsage(WithScopedAdminAccountOperation(ctx, "accounts.usage.read"), account.ID)
		if err != nil {
			if forceRefresh {
				usage.ErrorCode = errorCodeQuotaRefreshFailed
				usage.Error = err.Error()
			}
			return true
		}
		if updates := buildCodexSparkWindowExtraUpdates(quotaUsage, now); hasOpenAIQuotaObservation(updates) {
			s.persistOpenAICodexProbeSnapshotContext(ctx, account.ID, updates)
			applySnapshot(updates)
			if account.ParentAccountID != nil {
				notifyOpenAIAutoReset(*account.ParentAccountID)
			}
		}
		return true
	}

	attemptedRefresh := false
	if restricted {
		// 受限额度读取只调用额度 API，不生成 /responses 合成请求或消费重置次数。
		if (forceRefresh || shouldRefreshOpenAICodexSnapshot(account, usage, now)) &&
			(forceRefresh || (missingSnapshot && s.shouldInitializeOpenAICodexSnapshot(account.ID, now)) ||
				(!missingSnapshot && s.shouldProbeOpenAICodexSnapshot(account.ID, now))) {
			attemptedRefresh = true
			if s.openAIQuotaService != nil {
				probeAttempted = true
				if quotaUsage, err := s.openAIQuotaService.QueryUsage(WithScopedAdminAccountOperation(ctx, "accounts.usage.read"), account.ID); err == nil {
					updates := buildOpenAIAutoResetUsageUpdates(quotaUsage, now)
					if account.IsSparkShadow() {
						updates = buildCodexSparkWindowExtraUpdates(quotaUsage, now)
					}
					if hasOpenAIQuotaObservation(updates) {
						mergeAccountExtra(account, updates)
						s.persistOpenAICodexProbeSnapshotContext(ctx, account.ID, updates)
						applyExtraToUsage(usage, account.Extra, now)
						usage.Source = "active"
					}
				} else {
					probeFailed = true
				}
			}
		}
	} else if forceRefresh {
		attemptedRefresh = true
		probeAttempted = true
		if !refreshShadowSnapshot() {
			updates, resetAt, err := s.probeOpenAICodexSnapshot(ctx, account, useCurrentSnapshot)
			if err != nil {
				switch {
				case isOpenAIUsageProbeAuthError(err):
					usage.ErrorCode = errorCodeUnauthenticated
					usage.NeedsReauth = true
				case isOpenAIUsageProbePaymentRequiredError(err):
					usage.ErrorCode = errorCodeForbidden
				default:
					usage.ErrorCode = errorCodeQuotaRefreshFailed
				}
				usage.Error = err.Error()
			} else if len(updates) > 0 || resetAt != nil {
				if err := s.applyOpenAICodexProbeSnapshot(ctx, account.ID, updates); err != nil {
					usage.ErrorCode = errorCodeNetworkError
					usage.Error = err.Error()
				} else {
					applySnapshot(updates)
				}
			}
		}
	} else if shouldRefreshOpenAICodexSnapshot(account, usage, now) &&
		((missingSnapshot && s.shouldInitializeOpenAICodexSnapshot(account.ID, now)) ||
			(!missingSnapshot && s.shouldProbeOpenAICodexSnapshot(account.ID, now))) {
		attemptedRefresh = true
		probeAttempted = true
		if !refreshShadowSnapshot() {
			updates, resetAt, err := s.probeOpenAICodexSnapshot(ctx, account, useCurrentSnapshot)
			if err != nil {
				probeFailed = true
			} else if len(updates) > 0 || resetAt != nil {
				if missingSnapshot {
					// Discovery succeeds only once the next read can reuse it.
					if err := s.applyOpenAICodexProbeSnapshot(ctx, account.ID, updates); err != nil {
						probeFailed = true
						usage.ErrorCode, usage.Error = errorCodeNetworkError, err.Error()
						return usage, nil
					}
				} else {
					s.persistOpenAICodexProbeSnapshotContext(ctx, account.ID, updates)
				}
				applySnapshot(updates)
			}
		}
	}
	if attemptedRefresh && !usedCurrentSnapshot && usage.Source != "active" && usage.ErrorCode == "" {
		// Keep the last observation available, but never turn a failed probe
		// (or a response without quota data) into a fresh successful read.
		usage.ErrorCode = errorCodeQuotaRefreshFailed
		usage.Error = "Unable to refresh OpenAI quota; displayed values may be from an earlier observation"
	}

	if s.usageLogRepo != nil {
		// Legacy missing windows remain unknown; explicit WHAM absence stays nil.
		// The deferred statistics helper applies the actual quota-cycle metadata.
		if _, observed := account.Extra["codex_5h_used_percent"]; usage.FiveHour == nil && !observed {
			usage.FiveHour = &UsageProgress{UtilizationUnknown: true}
		}
		if _, observed := account.Extra["codex_7d_used_percent"]; usage.SevenDay == nil && !observed {
			usage.SevenDay = &UsageProgress{UtilizationUnknown: true}
		}
	}

	enrichUsageWithAccountError(usage, account)
	return usage, nil
}

// addOpenAIWindowStats is read-only and uses the actual quota cycle length.
func (s *AccountUsageService) addOpenAIWindowStats(ctx context.Context, account *Account, usage *UsageInfo, now time.Time) {
	if s.usageLogRepo == nil || account == nil || usage == nil {
		return
	}
	for _, window := range []struct {
		progress **UsageProgress
		fallback time.Duration
	}{
		{&usage.FiveHour, 5 * time.Hour},
		{&usage.SevenDay, usagePredictionWindow},
	} {
		if *window.progress == nil {
			continue
		}
		progress := *window.progress
		progress.WindowStats = nil
		if _, valid := codexWindowDuration(progress, window.fallback); !valid {
			continue
		}
		if stats, err := s.usageLogRepo.GetAccountWindowStats(ctx, account.ID, codexWindowStatsStart(progress, window.fallback, now)); err == nil {
			progress.WindowStats = windowStatsFromAccountStats(stats)
		}
	}

}

func shouldRefreshOpenAICodexSnapshot(account *Account, usage *UsageInfo, now time.Time) bool {
	if account == nil {
		return false
	}
	if usage == nil {
		return true
	}
	if usage.FiveHour == nil || usage.SevenDay == nil {
		// Legacy/partial snapshots cannot prove that a missing window is absent.
		// All-unknown snapshots still need discovery, even with a timestamp.
		completeAt, err := parseTime(fmt.Sprint(account.Extra["codex_usage_complete_at"]))
		if (usage.FiveHour == nil && usage.SevenDay == nil) || err != nil || completeAt.After(now) || now.Sub(completeAt) >= openAIProbeCacheTTL {
			return true
		}
	}
	for _, progress := range []*UsageProgress{usage.FiveHour, usage.SevenDay} {
		if progress != nil && progress.ResetsAt != nil && !now.Before(*progress.ResetsAt) {
			return true
		}
	}
	if account.IsRateLimited() {
		return true
	}
	// Re-observe unknown or depleted balances when the plan is exhausted.
	if codexRateLimitResetAtFromExtra(account.Extra, now) != nil && !hasOpenAICodexCreditsBalance(account) {
		return true
	}
	return isOpenAICodexSnapshotStale(account, now)
}

func isOpenAICodexSnapshotStale(account *Account, now time.Time) bool {
	if account == nil || !account.IsOpenAIOAuth() {
		return false
	}
	// Snapshot freshness is independent of the transport's WSv2 switch.
	if account.Extra == nil {
		return true
	}
	raw, ok := account.Extra["codex_usage_updated_at"]
	if !ok {
		return true
	}
	ts, err := parseTime(fmt.Sprint(raw))
	if err != nil {
		return true
	}
	return ts.IsZero() || ts.After(now) || now.Sub(ts) >= openAIProbeCacheTTL
}

func (s *AccountUsageService) shouldInitializeOpenAICodexSnapshot(accountID int64, now time.Time) bool {
	if s == nil || s.cache == nil || accountID <= 0 {
		return true
	}
	if cached, ok := s.cache.openAIProbeCache.Load(accountID); ok {
		if failure, ok := cached.(openAIProbeFailure); ok {
			age := now.Sub(failure.at)
			return age < 0 || age >= apiErrorCacheTTL
		}
	}
	return true
}

func (s *AccountUsageService) shouldProbeOpenAICodexSnapshot(accountID int64, now time.Time, force ...bool) bool {
	if s == nil || s.cache == nil || accountID <= 0 {
		return true
	}
	forceProbe := len(force) > 0 && force[0]
	if !forceProbe {
		if cached, ok := s.cache.openAIProbeCache.Load(accountID); ok {
			switch entry := cached.(type) {
			case time.Time:
				if age := now.Sub(entry); age >= 0 && age < openAIProbeCacheTTL {
					return false
				}
			case openAIProbeFailure:
				if age := now.Sub(entry.at); age >= 0 && age < apiErrorCacheTTL {
					return false
				}
			}
		}
	}
	s.cache.openAIProbeCache.Store(accountID, now)
	return true
}

func (s *AccountUsageService) probeOpenAICodexSnapshot(ctx context.Context, account *Account, onRejected ...func(*Account)) (map[string]any, *time.Time, error) {
	if account == nil || !account.IsOpenAIOAuth() {
		return nil, nil, nil
	}
	// Quota reads use WHAM for both credential types, never an inference request.
	return s.probeOpenAICodexSnapshotViaWham(ctx, account, onRejected...)
}

func (s *AccountUsageService) getOpenAIUsageProbeMethod(ctx context.Context) string {
	if s == nil || s.openAIProbeMethodReader == nil {
		return string(OpenAIUsageProbeMethodWham)
	}
	return normalizeOpenAIUsageProbeMethod(s.openAIProbeMethodReader.GetOpenAIUsageProbeMethod(ctx))
}

func (s *AccountUsageService) resolveOpenAIUsageUpdateMethod(ctx context.Context, account *Account) string {
	if account == nil || !account.IsOpenAIOAuth() {
		return ""
	}
	return "usage"
}

func (s *AccountUsageService) probeOpenAICodexSnapshotViaResponses(ctx context.Context, account *Account) (map[string]any, *time.Time, error) {
	if account.IsOpenAISiwc() {
		return nil, nil, ErrOpenAISiwcInferenceUnavailable
	}
	if account == nil || IsOpenAIWebAccount(account) {
		return nil, nil, nil
	}
	accessToken := ""
	if !account.IsOpenAIAgentIdentity() {
		accessToken = account.GetOpenAIAccessToken()
	}
	if accessToken == "" && !account.IsOpenAIAgentIdentity() {
		return nil, nil, fmt.Errorf("no access token available")
	}
	modelID := openaipkg.CodexUsageProbeModel
	payload := createOpenAITestPayload(modelID, true)
	payloadBytes, err := json.Marshal(payload)
	if err != nil {
		return nil, nil, fmt.Errorf("marshal openai probe payload: %w", err)
	}

	reqCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, chatgptCodexURL, bytes.NewReader(payloadBytes))
	if err != nil {
		return nil, nil, fmt.Errorf("create openai probe request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if err := s.applyOpenAIUsageProbeHeaders(reqCtx, req, account, accessToken, "text/event-stream"); err != nil {
		return nil, nil, err
	}
	req.Header.Set("OpenAI-Beta", "responses=experimental")

	resp, err := s.doOpenAIUsageProbe(reqCtx, account, req)
	if err != nil {
		return nil, nil, fmt.Errorf("openai codex probe request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusUnauthorized {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 8192))
		probeErr := buildOpenAIUsageProbeUnauthorizedError(body)
		s.handleOpenAIUsageProbeUnauthorized(reqCtx, account, body, probeErr)
		return nil, nil, probeErr
	}
	if resp.StatusCode == http.StatusForbidden {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 8192))
		probeErr := buildOpenAIUsageProbeForbiddenError(body)
		s.handleOpenAIUsageProbeForbidden(reqCtx, account, body, probeErr)
		return nil, nil, probeErr
	}
	if resp.StatusCode == http.StatusPaymentRequired {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 8192))
		probeErr := buildOpenAIUsageProbePaymentRequiredError(body)
		s.handleOpenAIUsageProbePaymentRequired(reqCtx, account, body, probeErr)
		return nil, nil, probeErr
	}

	updates, resetAt, err := extractOpenAICodexProbeSnapshotForAccount(resp, account)
	if err != nil {
		return nil, nil, err
	}
	if len(updates) > 0 || resetAt != nil {
		return updates, resetAt, nil
	}
	return nil, nil, nil
}

var (
	errOpenAIUsageProbeUnauthorized    = errors.New("openai codex probe returned status 401")
	errOpenAIUsageProbePaymentRequired = errors.New("openai codex probe returned status 402")
)

func (s *AccountUsageService) applyOpenAIUsageProbeHeaders(ctx context.Context, req *http.Request, account *Account, accessToken, accept string) error {
	if req == nil || account == nil {
		return nil
	}
	req.Host = "chatgpt.com"
	req.Header.Set("Content-Type", "application/json")
	if account.IsOpenAIAgentIdentity() {
		authHeaders, authErr := buildAgentIdentityAuthenticationHeaders(ctx, s.accountRepo, s.agentIdentityWS, &s.agentIdentityTaskMu, account)
		if authErr != nil {
			return fmt.Errorf("build Agent Identity authentication: %w", authErr)
		}
		for key, values := range authHeaders {
			for _, value := range values {
				req.Header.Add(key, value)
			}
		}
	} else {
		req.Header.Set("Authorization", "Bearer "+accessToken)
	}
	req.Header.Set("Accept", accept)
	canonical := resolveCodexOutboundIdentity("")
	req.Header.Set("Originator", canonical.originator)
	req.Header.Set("Version", canonical.version)
	req.Header.Set("User-Agent", canonical.userAgent)
	if s != nil && s.identityCache != nil {
		if fp, fpErr := s.identityCache.GetFingerprint(ctx, account.ID); fpErr == nil && fp != nil && strings.TrimSpace(fp.UserAgent) != "" {
			req.Header.Set("User-Agent", strings.TrimSpace(fp.UserAgent))
		}
	}
	// 与真实转发一致：账号级自定义 UA 同样作为管理员显式配置传入。
	// 上面写进 header 的指纹缓存 UA 只在强制统一被关闭时才参与配对（保持回滚后的历史语义）；
	// 强制统一开启时客户端身份不参与构造，探针与真实转发用同一套规范身份出站。
	enforceCodexIdentityHeadersWithUA(req.Header, account.GetOpenAIUserAgent())
	setOpenAIChatGPTAccountHeaders(req.Header, account)
	return nil
}

func (s *AccountUsageService) doOpenAIUsageProbe(ctx context.Context, account *Account, req *http.Request) (*http.Response, error) {
	targetURL := ""
	if req != nil && req.URL != nil {
		targetURL = req.URL.String()
	}
	resolvedProxy, err := s.resolveAccountProxy(ctx, account, targetURL)
	if err != nil {
		return nil, fmt.Errorf("resolve openai probe proxy: %w", err)
	}
	client, err := httppool.GetClient(httppool.Options{
		ProxyURL:              resolvedProxy.URL(),
		Timeout:               15 * time.Second,
		ResponseHeaderTimeout: 10 * time.Second,
	})
	if err != nil {
		return nil, fmt.Errorf("build openai probe client: %w", err)
	}
	resp, err := client.Do(req.WithContext(ctx))
	if err != nil {
		s.reportProxyPoolUpstreamError(account, resolvedProxy, targetURL, err)
		return nil, err
	}
	if resp != nil {
		if account != nil && account.Proxy != nil && account.Proxy.IsPoolSwitchStatus(resp.StatusCode) {
			s.reportProxyPoolUpstreamStatus(account, resolvedProxy, targetURL, resp.StatusCode)
		} else if s.proxyResolver != nil {
			s.proxyResolver.ReportResolvedSuccess(ctx, resolvedProxy)
		}
	}
	return resp, nil
}

// extractOpenAIUsageProbeErrorCode keeps the Wham probe's flat OpenAI errors
// local to that endpoint. Shared failover and account policies intentionally
// ignore top-level codes used by other OpenAI-compatible providers.
func extractOpenAIUsageProbeErrorCode(body []byte) string {
	if code := strings.TrimSpace(extractUpstreamErrorCode(body)); code != "" {
		return code
	}
	if code := gjson.GetBytes(body, "code"); code.Type == gjson.String || code.Type == gjson.Number {
		return strings.TrimSpace(code.String())
	}
	return ""
}

func buildOpenAIUsageProbeUnauthorizedError(body []byte) error {
	msg := sanitizeUpstreamErrorMessage(strings.TrimSpace(extractUpstreamErrorMessage(body)))
	if msg != "" {
		msg = truncateForLog([]byte(msg), 512)
		return fmt.Errorf("%w: %s", errOpenAIUsageProbeUnauthorized, msg)
	}
	return errOpenAIUsageProbeUnauthorized
}

func buildOpenAIUsageProbeForbiddenError(body []byte) error {
	msg := sanitizeUpstreamErrorMessage(strings.TrimSpace(extractUpstreamErrorMessage(body)))
	if msg != "" {
		msg = truncateForLog([]byte(msg), 512)
		return fmt.Errorf("openai codex probe returned status 403: %s", msg)
	}
	return fmt.Errorf("openai codex probe returned status 403")
}

func buildOpenAIUsageProbePaymentRequiredError(body []byte) error {
	msg := sanitizeUpstreamErrorMessage(strings.TrimSpace(extractUpstreamErrorMessage(body)))
	if msg != "" {
		msg = truncateForLog([]byte(msg), 512)
		return fmt.Errorf("%w: %s", errOpenAIUsageProbePaymentRequired, msg)
	}
	if code := extractOpenAIUsageProbeErrorCode(body); code != "" {
		return fmt.Errorf("%w: %s", errOpenAIUsageProbePaymentRequired, truncateForLog([]byte(code), 512))
	}
	if raw := truncateForLog(body, 512); strings.TrimSpace(raw) != "" {
		return fmt.Errorf("%w: %s", errOpenAIUsageProbePaymentRequired, raw)
	}
	return errOpenAIUsageProbePaymentRequired
}

func isOpenAIUsageProbeAuthError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, errOpenAIUsageProbeUnauthorized) {
		return true
	}
	lower := strings.ToLower(strings.TrimSpace(err.Error()))
	return strings.Contains(lower, "openai codex probe returned status 401") ||
		strings.Contains(lower, "openai codex probe returned status 403") ||
		strings.Contains(lower, "unauthorized (401)") ||
		strings.Contains(lower, "forbidden (403)")
}

func isOpenAIUsageProbePaymentRequiredError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, errOpenAIUsageProbePaymentRequired) {
		return true
	}
	lower := strings.ToLower(strings.TrimSpace(err.Error()))
	return strings.Contains(lower, "openai codex probe returned status 402") ||
		strings.Contains(lower, "payment required (402)") ||
		strings.Contains(lower, "workspace deactivated (402)")
}

func (s *AccountUsageService) handleOpenAIUsageProbeUnauthorized(ctx context.Context, account *Account, body []byte, fallbackErr error) {
	if s == nil || s.accountRepo == nil || account == nil || account.ID <= 0 {
		return
	}
	upstreamMsg := sanitizeUpstreamErrorMessage(strings.TrimSpace(extractUpstreamErrorMessage(body)))
	if upstreamMsg != "" {
		upstreamMsg = truncateForLog([]byte(upstreamMsg), 512)
	}
	upstreamCode := extractOpenAIUsageProbeErrorCode(body)
	message := "Unauthorized (401): invalid or expired credentials"
	switch upstreamCode {
	case "token_invalidated", "token_revoked":
		message = "Token revoked (401): account authentication permanently revoked"
	case "account_deactivated":
		message = "Account deactivated (401): account has been deactivated"
	}
	if upstreamMsg != "" {
		switch upstreamCode {
		case "token_invalidated", "token_revoked":
			message = "Token revoked (401): " + upstreamMsg
		case "account_deactivated":
			message = "Account deactivated (401): " + upstreamMsg
		default:
			message = "Unauthorized (401): " + upstreamMsg
		}
	} else if fallbackErr != nil && strings.TrimSpace(fallbackErr.Error()) != "" {
		fallbackMsg := strings.TrimSpace(fallbackErr.Error())
		if !strings.Contains(strings.ToLower(fallbackMsg), "status 401") {
			message = fallbackMsg
		}
	}
	if err := s.accountRepo.SetError(ctx, account.ID, message); err != nil {
		slog.Warn("openai_usage_probe_set_error_failed", "account_id", account.ID, "error", err)
		return
	}
	account.Status = StatusError
	account.ErrorMessage = message
	slog.Warn("openai_usage_probe_account_marked_error", "account_id", account.ID, "message", message)
}

func (s *AccountUsageService) handleOpenAIUsageProbeForbidden(ctx context.Context, account *Account, body []byte, fallbackErr error) {
	if s == nil || s.accountRepo == nil || account == nil || account.ID <= 0 {
		return
	}
	upstreamMsg := sanitizeUpstreamErrorMessage(strings.TrimSpace(extractUpstreamErrorMessage(body)))
	if upstreamMsg != "" {
		upstreamMsg = truncateForLog([]byte(upstreamMsg), 512)
	}
	message := "Access forbidden (403): account may be suspended or lack permissions"
	if upstreamMsg != "" {
		message = "Access forbidden (403): " + upstreamMsg
	} else if fallbackErr != nil && strings.TrimSpace(fallbackErr.Error()) != "" {
		fallbackMsg := strings.TrimSpace(fallbackErr.Error())
		if !strings.Contains(strings.ToLower(fallbackMsg), "status 403") {
			message = fallbackMsg
		}
	}
	if err := s.accountRepo.SetError(ctx, account.ID, message); err != nil {
		slog.Warn("openai_usage_probe_set_error_failed", "account_id", account.ID, "error", err)
		return
	}
	account.Status = StatusError
	account.ErrorMessage = message
	slog.Warn("openai_usage_probe_account_marked_error", "account_id", account.ID, "message", message)
}

func (s *AccountUsageService) handleOpenAIUsageProbePaymentRequired(ctx context.Context, account *Account, body []byte, fallbackErr error) {
	if s == nil || s.accountRepo == nil || account == nil || account.ID <= 0 {
		return
	}
	upstreamMsg := sanitizeUpstreamErrorMessage(strings.TrimSpace(extractUpstreamErrorMessage(body)))
	if upstreamMsg != "" {
		upstreamMsg = truncateForLog([]byte(upstreamMsg), 512)
	}
	upstreamCode := extractOpenAIUsageProbeErrorCode(body)
	message := "Payment required (402): insufficient balance or billing issue"
	if upstreamCode == "deactivated_workspace" {
		message = "Workspace deactivated (402): workspace has been deactivated"
	}
	if upstreamMsg != "" {
		if upstreamCode == "deactivated_workspace" {
			message = "Workspace deactivated (402): " + upstreamMsg
		} else {
			message = "Payment required (402): " + upstreamMsg
		}
	} else if fallbackErr != nil && strings.TrimSpace(fallbackErr.Error()) != "" {
		fallbackMsg := strings.TrimSpace(fallbackErr.Error())
		if !strings.Contains(strings.ToLower(fallbackMsg), "status 402") {
			message = fallbackMsg
		}
	}
	if err := s.accountRepo.SetError(ctx, account.ID, message); err != nil {
		slog.Warn("openai_usage_probe_set_error_failed", "account_id", account.ID, "error", err)
		return
	}
	account.Status = StatusError
	account.ErrorMessage = message
	slog.Warn("openai_usage_probe_account_marked_error", "account_id", account.ID, "message", message)
}

func (s *AccountUsageService) applyOpenAICodexProbeSnapshot(ctx context.Context, accountID int64, updates map[string]any) error {
	if s == nil || s.accountRepo == nil || accountID <= 0 || len(updates) == 0 {
		return nil
	}
	return s.accountRepo.UpdateExtra(ctx, accountID, updates)
}

func codexSnapshotProvesAvailable(updates map[string]any) bool {
	if _, complete := updates["codex_usage_complete_at"]; !complete {
		return false
	}
	hasWindow := false
	for _, name := range []string{"primary", "secondary"} {
		value, declared := updates["codex_"+name+"_used_percent"]
		if !declared {
			return false
		}
		if value == nil {
			continue // Complete WHAM explicitly confirmed that this window is absent.
		}
		used, valid := parseCodexSnapshotPercent(value)
		if !valid || !(used >= 0 && used < 100) {
			return false
		}
		hasWindow = true
	}
	return hasWindow
}

func parseCodexSnapshotPercent(value any) (float64, bool) {
	switch v := value.(type) {
	case nil:
		return 0, false
	case float64:
		return v, true
	case float32:
		return float64(v), true
	case int:
		return float64(v), true
	case int64:
		return float64(v), true
	case int32:
		return float64(v), true
	case json.Number:
		f, err := v.Float64()
		return f, err == nil
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
		return f, err == nil
	default:
		return 0, false
	}
}

func (s *AccountUsageService) persistOpenAICodexProbeSnapshot(accountID int64, updates map[string]any) {
	s.persistOpenAICodexProbeSnapshotContext(context.Background(), accountID, updates)
}

func (s *AccountUsageService) persistOpenAICodexProbeSnapshotContext(ctx context.Context, accountID int64, updates map[string]any) {
	if s == nil || s.accountRepo == nil || accountID <= 0 || len(updates) == 0 {
		return
	}

	go func() {
		updateCtx, updateCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer updateCancel()
		if err := scopedAccountIDAccess(updateCtx, s.accountRepo, accountID, "accounts.usage.read", true); err != nil {
			return
		}
		restricted := adminaccess.RestrictedFromContext(updateCtx) != nil
		var err error
		if restricted {
			// 受限额度读取只更新快照，不改变调度状态或触发自动重置。
			err = s.accountRepo.UpdateExtra(updateCtx, accountID, updates)
		} else {
			err = s.applyOpenAICodexProbeSnapshot(updateCtx, accountID, updates)
		}
		if err != nil {
			slog.Warn("openai_codex_probe_snapshot_persist_failed", "account_id", accountID, "error", err)
		} else if !restricted && !isSIWCUsageSourceRequest(updateCtx) {
			notifyOpenAIAutoReset(accountID)
		}
	}()
}

func extractOpenAICodexProbeSnapshotForAccount(resp *http.Response, account *Account) (map[string]any, *time.Time, error) {
	updates, resetAt, err := extractOpenAICodexProbeSnapshot(resp)
	// Successful observations do not project plan cooldowns for credit-enabled
	// accounts. Actual 429s are classified after their forced balance refresh.
	if err == nil && resp != nil && resp.StatusCode >= 200 && resp.StatusCode < 300 && allowsOpenAICodexCredits(account) {
		resetAt = nil
	}
	return updates, resetAt, err
}

func extractOpenAICodexProbeSnapshot(resp *http.Response) (map[string]any, *time.Time, error) {
	if resp == nil {
		return nil, nil, nil
	}
	if snapshot := ParseCodexRateLimitHeaders(resp.Header); snapshot != nil {
		baseTime := time.Now()
		updates := buildCodexUsageExtraUpdates(snapshot, baseTime)
		resetAt := codexRateLimitResetAtFromSnapshot(snapshot, baseTime)
		if len(updates) > 0 {
			return updates, resetAt, nil
		}
		return nil, resetAt, nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 8192))
		resp.Body = io.NopCloser(bytes.NewReader(body))
		if msg := sanitizeUpstreamErrorMessage(strings.TrimSpace(extractUpstreamErrorMessage(body))); msg != "" {
			return nil, nil, fmt.Errorf("openai codex probe returned status %d: %s", resp.StatusCode, truncateForLog([]byte(msg), 512))
		}
		if raw := sanitizeUpstreamErrorMessage(strings.TrimSpace(string(body))); raw != "" {
			return nil, nil, fmt.Errorf("openai codex probe returned status %d: %s", resp.StatusCode, truncateForLog([]byte(raw), 512))
		}
		return nil, nil, fmt.Errorf("openai codex probe returned status %d", resp.StatusCode)
	}
	return nil, nil, nil
}

func extractOpenAICodexProbeUpdates(resp *http.Response) (map[string]any, error) {
	updates, _, err := extractOpenAICodexProbeSnapshot(resp)
	return updates, err
}

func extractCodexFiveHourResetAt(updates map[string]any) *time.Time {
	if len(updates) == 0 {
		return nil
	}
	value, ok := updates["codex_5h_reset_at"]
	if !ok {
		return nil
	}
	resetAtText, ok := value.(string)
	if !ok || strings.TrimSpace(resetAtText) == "" {
		return nil
	}
	resetAt, err := time.Parse(time.RFC3339, strings.TrimSpace(resetAtText))
	if err != nil {
		return nil
	}
	return &resetAt
}

func mergeAccountExtra(account *Account, updates map[string]any) {
	if account == nil || len(updates) == 0 {
		return
	}
	if account.Extra == nil {
		account.Extra = make(map[string]any, len(updates))
	}
	for k, v := range updates {
		account.Extra[k] = v
	}
}

// applyExtraToUsage rebuilds the codex 5h/7d windows in usage from the
// account's Extra map.  Called after mergeAccountExtra to make the in-memory
// UsageInfo consistent with the just-persisted Extra values.
func applyExtraToUsage(usage *UsageInfo, extra map[string]any, now time.Time) {
	if usage == nil {
		return
	}
	// updated_at is the upstream observation time, not the time the UI read
	// this cache. Legacy snapshots without a timestamp have unknown freshness.
	usage.UpdatedAt = nil
	if raw, ok := extra["codex_usage_updated_at"]; ok {
		if observedAt, err := parseTime(fmt.Sprint(raw)); err == nil && !observedAt.IsZero() {
			usage.UpdatedAt = &observedAt
		}
	}
	// Preserve the WHAM observation time, including observations without credits.
	// Usage refresh time is not evidence of a new credits observation.
	usage.OpenAICreditsSnapshot = nil
	if raw, ok := extra[openaiQuotaCreditsKey]; ok {
		encoded, err := json.Marshal(raw)
		var snapshot openAICreditsSnapshot
		if err == nil && json.Unmarshal(encoded, &snapshot) == nil && snapshot.FetchedAt > 0 {
			usage.OpenAICreditsSnapshot = &snapshot
		}
	}
	usage.FiveHour = buildCodexUsageProgressFromExtra(extra, "5h", now)
	usage.SevenDay = buildCodexUsageProgressFromExtra(extra, "7d", now)
}

// errorCodeQuotaRefreshFailed 标记 OpenAI OAuth 额度主动刷新失败：返回值仍是上次
// 观测（或未知），只说明额度数据可能陈旧，不代表账号不可用。
const errorCodeQuotaRefreshFailed = "quota_refresh_failed"

func hasOpenAIQuotaObservation(updates map[string]any) bool {
	_, has5h := updates["codex_5h_used_percent"]
	_, has7d := updates["codex_7d_used_percent"]
	if has5h || has7d {
		return true
	}
	// A full WHAM response also observes an explicitly absent credits balance.
	credits, ok := updates[openaiQuotaCreditsKey].(openAICreditsSnapshot)
	return ok && credits.FetchedAt > 0
}

func (s *AccountUsageService) getKiroUsage(ctx context.Context, account *Account) (*UsageInfo, error) {
	now := time.Now()
	usage := &UsageInfo{UpdatedAt: &now}
	if s.kiroUsageFetcher == nil {
		usage.ErrorCode = errorCodeUnsupported
		usage.Error = "kiro usage fetcher is not configured"
		return usage, nil
	}

	accessToken, err := s.kiroAccessTokenForUsage(ctx, account)
	if err != nil {
		usage.ErrorCode = errorCodeUnauthenticated
		usage.Error = err.Error()
		usage.NeedsReauth = account.Type == AccountTypeOAuth
		return usage, nil
	}
	limits, err := s.kiroUsageFetcher.FetchUsageLimits(ctx, accessToken, buildKiroRequestOptions(account))
	if err != nil {
		usage.ErrorCode = errorCodeNetworkError
		usage.Error = err.Error()
		return usage, nil
	}
	credit := limits.CreditUsage()
	usage.KiroCredit = &credit
	s.persistKiroSubscriptionSnapshot(ctx, account, credit)
	return usage, nil
}

func (s *AccountUsageService) persistKiroSubscriptionSnapshot(ctx context.Context, account *Account, credit kiro.KiroCreditUsage) {
	if account == nil || s == nil || s.accountRepo == nil {
		return
	}
	updates := map[string]any{}
	trimmedTitle := strings.TrimSpace(credit.SubscriptionTitle)
	if trimmedTitle != "" && account.GetExtraString("kiro_subscription_title") != trimmedTitle {
		updates["kiro_subscription_title"] = trimmedTitle
	}
	if strings.TrimSpace(credit.OverageStatus) != "" && account.GetExtraString("kiro_overage_status") != credit.OverageStatus {
		updates["kiro_overage_status"] = credit.OverageStatus
	}
	if existing := parseExtraFloat64(account.Extra["kiro_credit_used"]); existing != credit.Used {
		updates["kiro_credit_used"] = credit.Used
	}
	if existing := parseExtraFloat64(account.Extra["kiro_credit_limit"]); existing != credit.Limit {
		updates["kiro_credit_limit"] = credit.Limit
	}
	if existing := parseExtraFloat64(account.Extra["kiro_credit_remaining"]); existing != credit.Remaining {
		updates["kiro_credit_remaining"] = credit.Remaining
	}
	if existing := parseExtraFloat64(account.Extra["kiro_credit_utilization"]); existing != credit.Utilization {
		updates["kiro_credit_utilization"] = credit.Utilization
	}
	if credit.ResetsAt != nil {
		resetAt := credit.ResetsAt.UTC().Format(time.RFC3339)
		if account.GetExtraString("kiro_credit_resets_at") != resetAt {
			updates["kiro_credit_resets_at"] = resetAt
		}
	}
	if len(updates) == 0 {
		return
	}
	_ = s.accountRepo.UpdateExtra(ctx, account.ID, updates)
	if account.Extra == nil {
		account.Extra = map[string]any{}
	}
	for key, value := range updates {
		account.Extra[key] = value
	}
}

func (s *AccountUsageService) kiroAccessTokenForUsage(ctx context.Context, account *Account) (string, error) {
	if account == nil {
		return "", errors.New("account is nil")
	}
	if account.Type == AccountTypeAPIKey {
		apiKey := firstNonEmpty(account.GetCredential("api_key"), account.GetCredential("kiro_api_key"), account.GetCredential("kiroApiKey"))
		if apiKey == "" {
			return "", errors.New("kiro api_key not found")
		}
		return apiKey, nil
	}
	if account.Type == AccountTypeOAuth && s.kiroTokenProvider != nil {
		return s.kiroTokenProvider.GetAccessToken(ctx, account)
	}
	accessToken := strings.TrimSpace(account.GetCredential("access_token"))
	if accessToken == "" {
		return "", errors.New("kiro access_token not found")
	}
	return accessToken, nil
}

func (s *AccountUsageService) getGeminiUsage(ctx context.Context, account *Account) (*UsageInfo, error) {
	now := time.Now()
	usage := &UsageInfo{
		UpdatedAt: &now,
	}

	if s.geminiQuotaService == nil || s.usageLogRepo == nil {
		return usage, nil
	}

	quota, ok := s.geminiQuotaService.QuotaForAccount(ctx, account)
	if !ok {
		return usage, nil
	}

	dayStart := geminiDailyWindowStart(now)
	stats, err := s.usageLogRepo.GetModelStatsWithFilters(ctx, dayStart, now, 0, 0, account.ID, 0, nil, nil, nil)
	if err != nil {
		return nil, fmt.Errorf("get gemini usage stats failed: %w", err)
	}

	dayTotals := geminiAggregateUsage(stats)
	dailyResetAt := geminiDailyResetTime(now)

	// Daily window (RPD)
	if quota.SharedRPD > 0 {
		totalReq := dayTotals.ProRequests + dayTotals.FlashRequests
		totalTokens := dayTotals.ProTokens + dayTotals.FlashTokens
		totalCost := dayTotals.ProCost + dayTotals.FlashCost
		usage.GeminiSharedDaily = buildGeminiUsageProgress(totalReq, quota.SharedRPD, dailyResetAt, totalTokens, totalCost, now)
	} else {
		usage.GeminiProDaily = buildGeminiUsageProgress(dayTotals.ProRequests, quota.ProRPD, dailyResetAt, dayTotals.ProTokens, dayTotals.ProCost, now)
		usage.GeminiFlashDaily = buildGeminiUsageProgress(dayTotals.FlashRequests, quota.FlashRPD, dailyResetAt, dayTotals.FlashTokens, dayTotals.FlashCost, now)
	}

	// Minute window (RPM) - fixed-window approximation: current minute [truncate(now), truncate(now)+1m)
	minuteStart := now.Truncate(time.Minute)
	minuteResetAt := minuteStart.Add(time.Minute)
	minuteStats, err := s.usageLogRepo.GetModelStatsWithFilters(ctx, minuteStart, now, 0, 0, account.ID, 0, nil, nil, nil)
	if err != nil {
		return nil, fmt.Errorf("get gemini minute usage stats failed: %w", err)
	}
	minuteTotals := geminiAggregateUsage(minuteStats)

	if quota.SharedRPM > 0 {
		totalReq := minuteTotals.ProRequests + minuteTotals.FlashRequests
		totalTokens := minuteTotals.ProTokens + minuteTotals.FlashTokens
		totalCost := minuteTotals.ProCost + minuteTotals.FlashCost
		usage.GeminiSharedMinute = buildGeminiUsageProgress(totalReq, quota.SharedRPM, minuteResetAt, totalTokens, totalCost, now)
	} else {
		usage.GeminiProMinute = buildGeminiUsageProgress(minuteTotals.ProRequests, quota.ProRPM, minuteResetAt, minuteTotals.ProTokens, minuteTotals.ProCost, now)
		usage.GeminiFlashMinute = buildGeminiUsageProgress(minuteTotals.FlashRequests, quota.FlashRPM, minuteResetAt, minuteTotals.FlashTokens, minuteTotals.FlashCost, now)
	}

	return usage, nil
}

// cachedAntigravityUsage returns the account's cached usage while it is fresh, unless force is
// set: a manual refresh (the usage cell's query button, force=true) must reach Google, or an
// account upgraded or reset upstream keeps showing the old figures for the cache TTL.
func (s *AccountUsageService) cachedAntigravityUsage(accountID int64, force bool) (*UsageInfo, bool) {
	if force {
		return nil, false
	}
	cached, ok := s.cache.antigravityCache.Load(accountID)
	if !ok {
		return nil, false
	}
	cache, ok := cached.(*antigravityUsageCache)
	if !ok || cache == nil || cache.usageInfo == nil || time.Since(cache.timestamp) >= antigravityCacheTTL(cache.usageInfo) {
		return nil, false
	}
	usage := cloneAntigravityUsage(cache.usageInfo)
	// 重新计算 RemainingSeconds，避免返回过时的剩余秒数
	recalcAntigravityRemainingSeconds(usage)
	return usage, true
}

// getAntigravityUsage 获取 Antigravity 账户额度；force 跳过缓存（仍经 singleflight 合并并发请求）。
func (s *AccountUsageService) getAntigravityUsage(ctx context.Context, account *Account, force bool) (*UsageInfo, error) {
	if s.antigravityQuotaFetcher == nil || !s.antigravityQuotaFetcher.CanFetch(account) {
		now := time.Now()
		return &UsageInfo{UpdatedAt: &now}, nil
	}

	// 1. 检查缓存
	if usage, ok := s.cachedAntigravityUsage(account.ID, force); ok && usage != nil {
		return s.antigravityUsageWithPrediction(ctx, account, usage, time.Now(), false), nil
	}

	// 2. singleflight 防止并发击穿
	flightKey := fmt.Sprintf("ag-usage:%d", account.ID)
	result, flightErr, _ := s.cache.antigravityFlight.Do(flightKey, func() (any, error) {
		// 再次检查缓存（等待期间可能已被填充）
		if usage, ok := s.cachedAntigravityUsage(account.ID, force); ok && usage != nil {
			return s.antigravityUsageWithPrediction(ctx, account, usage, time.Now(), false), nil
		}

		// 使用独立 context，避免调用方 cancel 导致所有共享 flight 的请求失败
		fetchCtx, fetchCancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer fetchCancel()

		targetURL := ""
		if len(antigravity.BaseURLs) > 0 {
			targetURL = antigravity.BaseURLs[0]
		}
		resolvedProxy, err := s.resolveAccountProxy(fetchCtx, account, targetURL)
		if err != nil {
			degraded := buildAntigravityDegradedUsage(err)
			enrichUsageWithAccountError(degraded, account)
			s.cache.antigravityCache.Store(account.ID, &antigravityUsageCache{
				usageInfo: degraded,
				timestamp: time.Now(),
			})
			return degraded, nil
		}
		fetchResult, err := s.antigravityQuotaFetcher.FetchQuota(fetchCtx, account, resolvedProxy.URL())
		if err != nil {
			s.reportProxyPoolUpstreamError(account, resolvedProxy, targetURL, err)
			degraded := buildAntigravityDegradedUsage(err)
			enrichUsageWithAccountError(degraded, account)
			s.cache.antigravityCache.Store(account.ID, &antigravityUsageCache{
				usageInfo: degraded,
				timestamp: time.Now(),
			})
			return degraded, nil
		}

		if s.proxyResolver != nil {
			s.proxyResolver.ReportResolvedSuccess(fetchCtx, resolvedProxy)
		}
		enrichUsageWithAccountError(fetchResult.UsageInfo, account)
		s.cache.antigravityCache.Store(account.ID, &antigravityUsageCache{
			usageInfo: fetchResult.UsageInfo,
			timestamp: time.Now(),
		})
		return s.antigravityUsageWithPrediction(fetchCtx, account, fetchResult.UsageInfo, time.Now(), true), nil
	})

	if flightErr != nil {
		return nil, flightErr
	}
	usage, ok := result.(*UsageInfo)
	if !ok || usage == nil {
		now := time.Now()
		return &UsageInfo{UpdatedAt: &now}, nil
	}
	return cloneAntigravityUsage(usage), nil
}

func (s *AccountUsageService) getGrokUsage(ctx context.Context, account *Account, force bool) (*UsageInfo, error) {
	if s.grokQuotaFetcher == nil {
		now := time.Now()
		return &UsageInfo{UpdatedAt: &now}, nil
	}
	var billingProbeResult *GrokQuotaProbeResult
	if account != nil && account.IsGrokOAuth() && s.grokQuotaService != nil && (force || grokBillingSnapshotNeedsRefresh(account, time.Now())) && s.shouldProbeGrokBilling(account.ID, time.Now(), force) {
		result, err := s.grokQuotaService.ProbeBilling(ctx, account.ID)
		if err == nil && result != nil && result.Billing != nil {
			billingProbeResult = result
			mergeAccountExtra(account, map[string]any{grokBillingExtraKey: result.Billing})
		} else if err != nil && force {
			return nil, err
		}
	}
	usage := s.grokQuotaFetcher.BuildUsageInfo(account)
	if usage.GrokQuotaSnapshotState == "" {
		if usage.ErrorCode == "quota_unknown" {
			usage.GrokQuotaSnapshotState = "unknown_until_first_response"
		} else {
			usage.GrokQuotaSnapshotState = "observed"
		}
	}

	if account != nil {
		if s.usageLogRepo != nil {
			if stats, err := s.usageLogRepo.GetAccountTodayStats(ctx, account.ID); err == nil && stats != nil {
				usage.GrokLocalUsage = windowStatsFromAccountStats(stats)
			}
		}
		if billingProbeResult != nil {
			usage.GrokLocalUsage24h = billingProbeResult.LocalUsage24h
			usage.GrokLocalUsage7d = billingProbeResult.LocalUsage7d
			usage.GrokLocalUsageMonthly = billingProbeResult.LocalUsageMonthly
		} else if s.usageLogRepo != nil {
			usage.GrokLocalUsage24h, usage.GrokLocalUsage7d, usage.GrokLocalUsageMonthly = grokLocalUsageForQuota(
				ctx, s.usageLogRepo, account.ID, usage.GrokBilling, time.Now().UTC(),
			)
		}
		// Attach local window stats to official 7d/30d progress bars.
		if usage.SevenDay != nil && usage.GrokLocalUsage7d != nil {
			usage.SevenDay.WindowStats = usage.GrokLocalUsage7d
		}
		if usage.ThirtyDay != nil && usage.GrokLocalUsageMonthly != nil {
			usage.ThirtyDay.WindowStats = usage.GrokLocalUsageMonthly
		}
	}

	enrichUsageWithAccountError(usage, account)
	return usage, nil
}

func grokLocalUsageForQuota(
	ctx context.Context,
	repo UsageLogRepository,
	accountID int64,
	billing *xai.BillingSummary,
	now time.Time,
) (*WindowStats, *WindowStats, *WindowStats) {
	if grokBillingHasAuthoritativeQuota(billing) {
		weekly, monthly := grokLocalUsageForBilling(ctx, repo, accountID, billing, now)
		return nil, weekly, monthly
	}
	return grokLocalUsage24h(ctx, repo, accountID, now), nil, nil
}

func grokLocalUsage24h(ctx context.Context, repo UsageLogRepository, accountID int64, now time.Time) *WindowStats {
	if repo == nil || accountID <= 0 {
		return nil
	}
	start := now.UTC().Add(-grokFreeQuotaWindow)
	stats, err := repo.GetAccountWindowStats(ctx, accountID, start)
	if err != nil {
		slog.Warn("grok_rolling_24h_usage_query_failed", "account_id", accountID, "window_start", start, "error", err)
		return nil
	}
	return windowStatsFromAccountStats(stats)
}

func grokLocalUsageForBilling(
	ctx context.Context,
	repo UsageLogRepository,
	accountID int64,
	billing *xai.BillingSummary,
	now time.Time,
) (*WindowStats, *WindowStats) {
	var weekly *WindowStats
	var monthly *WindowStats
	if repo == nil || accountID <= 0 {
		return weekly, monthly
	}
	if start, ok := currentGrokBillingWindow(billing, true, now); ok {
		if stats, err := repo.GetAccountWindowStats(ctx, accountID, start); err == nil {
			weekly = windowStatsFromAccountStats(stats)
		} else {
			slog.Warn("grok_window_usage_query_failed", "account_id", accountID, "window_start", start, "error", err)
		}
	}
	if start, ok := currentGrokBillingWindow(billing, false, now); ok {
		if stats, err := repo.GetAccountWindowStats(ctx, accountID, start); err == nil {
			monthly = windowStatsFromAccountStats(stats)
		} else {
			slog.Warn("grok_monthly_usage_query_failed", "account_id", accountID, "window_start", start, "error", err)
		}
	}
	return weekly, monthly
}

func currentGrokBillingWindow(billing *xai.BillingSummary, weekly bool, now time.Time) (time.Time, bool) {
	if billing == nil {
		return time.Time{}, false
	}
	startRaw, endRaw := billing.BillingPeriodStart, billing.BillingPeriodEnd
	if weekly {
		if billing.PeriodType != "weekly" {
			return time.Time{}, false
		}
		startRaw, endRaw = billing.PeriodStart, billing.PeriodEnd
	}
	start, startErr := parseTime(strings.TrimSpace(startRaw))
	end, endErr := parseTime(strings.TrimSpace(endRaw))
	if startErr != nil || endErr != nil || now.Before(start) || !now.Before(end) {
		return time.Time{}, false
	}
	return start, true
}

func grokBillingSnapshotNeedsRefresh(account *Account, now time.Time) bool {
	if account == nil {
		return false
	}
	billing, err := grokBillingSnapshotFromExtra(account.Extra)
	if err != nil || billing == nil || billing.Partial || len(billing.FailedWindows) > 0 {
		return true
	}
	stamp := strings.TrimSpace(billing.UpdatedAt)
	if stamp == "" {
		stamp = strings.TrimSpace(billing.FetchedAt)
	}
	updatedAt, err := parseTime(stamp)
	return err != nil || now.Sub(updatedAt) >= openAIProbeCacheTTL
}

func (s *AccountUsageService) shouldProbeGrokBilling(accountID int64, now time.Time, force bool) bool {
	if force || s == nil || s.cache == nil || accountID <= 0 {
		return true
	}
	if cached, ok := s.cache.grokProbeCache.Load(accountID); ok {
		if ts, ok := cached.(time.Time); ok && now.Sub(ts) < grokProbeRetryTTL {
			return false
		}
	}
	s.cache.grokProbeCache.Store(accountID, now)
	return true
}

// recalcAntigravityRemainingSeconds 重新计算 Antigravity UsageInfo 中各窗口的 RemainingSeconds
// 用于从缓存取出时更新倒计时，避免返回过时的剩余秒数
func recalcAntigravityRemainingSeconds(info *UsageInfo) {
	if info == nil {
		return
	}
	if info.FiveHour != nil && info.FiveHour.ResetsAt != nil {
		remaining := int(time.Until(*info.FiveHour.ResetsAt).Seconds())
		if remaining < 0 {
			remaining = 0
		}
		info.FiveHour.RemainingSeconds = remaining
	}
}

// antigravityCacheTTL 根据 UsageInfo 内容决定缓存 TTL
// 403 forbidden 状态稳定，缓存与成功相同（3 分钟）；
// 其他错误（401/网络）可能快速恢复，缓存 1 分钟。
func antigravityCacheTTL(info *UsageInfo) time.Duration {
	if info == nil {
		return antigravityErrorTTL
	}
	if info.IsForbidden {
		return apiCacheTTL // 封号/验证状态不会很快变
	}
	if info.ErrorCode != "" || info.Error != "" {
		return antigravityErrorTTL
	}
	return apiCacheTTL
}

// buildAntigravityDegradedUsage 从 FetchQuota 错误构建降级 UsageInfo
func buildAntigravityDegradedUsage(err error) *UsageInfo {
	now := time.Now()
	errMsg := fmt.Sprintf("usage API error: %v", err)
	slog.Warn("antigravity usage fetch failed, returning degraded response", "error", err)

	info := &UsageInfo{
		UpdatedAt: &now,
		Error:     errMsg,
	}

	// 从错误信息推断 error_code 和状态标记
	// 错误格式来自 antigravity/client.go: "fetchAvailableModels 失败 (HTTP %d): ..."
	errStr := err.Error()
	switch {
	case strings.Contains(errStr, "HTTP 401") ||
		strings.Contains(errStr, "UNAUTHENTICATED") ||
		strings.Contains(errStr, "invalid_grant"):
		info.ErrorCode = errorCodeUnauthenticated
		info.NeedsReauth = true
	case strings.Contains(errStr, "HTTP 429"):
		info.ErrorCode = errorCodeRateLimited
	default:
		info.ErrorCode = errorCodeNetworkError
	}

	return info
}

// enrichUsageWithAccountError 结合账号错误状态修正 UsageInfo。
//
// 场景 1（成功路径）：账号已有上游永久错误（403 / 402），需要在正常 usage 数据上附加稳定错误分类。
// 场景 2（降级路径）：探测先返回 needs_reauth / network_error，但账号实际已被上游判定为永久不可用，需要覆盖为非网络错误。
func enrichUsageWithAccountError(info *UsageInfo, account *Account) {
	if info == nil || account == nil || account.Status != StatusError {
		return
	}
	msg := strings.ToLower(strings.TrimSpace(account.ErrorMessage))
	if msg == "" {
		return
	}
	if strings.Contains(msg, "402") || strings.Contains(msg, "payment required") || strings.Contains(msg, "workspace deactivated") {
		info.ErrorCode = errorCodeForbidden
		info.NeedsReauth = false
		return
	}
	if !strings.Contains(msg, "403") && !strings.Contains(msg, "forbidden") &&
		!strings.Contains(msg, "violation") && !strings.Contains(msg, "validation") {
		return
	}
	fbType := classifyForbiddenType(account.ErrorMessage)
	info.IsForbidden = true
	info.ForbiddenType = fbType
	info.ForbiddenReason = account.ErrorMessage
	info.NeedsVerify = fbType == forbiddenTypeValidation
	info.IsBanned = fbType == forbiddenTypeViolation
	info.ValidationURL = extractValidationURL(account.ErrorMessage)
	info.ErrorCode = errorCodeForbidden
	info.NeedsReauth = false
}

// addWindowStats 为 usage 数据添加窗口期统计
// 使用独立缓存（1 分钟），与 API 缓存分离
func (s *AccountUsageService) addWindowStats(ctx context.Context, account *Account, usage *UsageInfo) {
	s.addAnthropicWindowUsage(ctx, account, usage, time.Now())
}

type accountStatsIDs struct {
	ledger, upstreamErrors int64
}

func (s *AccountUsageService) accountStatsIDs(ctx context.Context, accountID int64, account *Account) (accountStatsIDs, error) {
	ids := accountStatsIDs{ledger: accountID, upstreamErrors: accountID}
	if err := scopedAccountAccess(ctx, s.accountRepo, account, "accounts.stats.read", false); err != nil {
		return ids, err
	}
	if account == nil {
		return ids, nil
	}
	ledgerID := account.ResourceAccountID()
	if ledgerID <= 0 || ledgerID == accountID {
		return ids, nil
	}
	if account.IsSIWCShadow() {
		parent, err := resolveSIWCQuotaParent(ctx, s.accountRepo, account, "accounts.stats.read")
		if err != nil {
			return ids, err
		}
		return accountStatsIDs{ledger: parent.ID, upstreamErrors: parent.ID}, nil
	}
	if err := scopedAccountIDAccess(ctx, s.accountRepo, ledgerID, "accounts.stats.read", false); err != nil {
		return ids, err
	}
	ids.ledger = ledgerID
	return ids, nil
}

func (s *AccountUsageService) loadAccountStatsIDs(ctx context.Context, accountID int64) (accountStatsIDs, error) {
	var account *Account
	if s.accountRepo != nil {
		var err error
		account, err = s.accountRepo.GetByID(ctx, accountID)
		if err != nil && !errors.Is(err, ErrAccountNotFound) {
			return accountStatsIDs{}, fmt.Errorf("get account for usage stats failed: %w", err)
		}
	}
	return s.accountStatsIDs(ctx, accountID, account)
}

// GetTodayStats 获取账号今日统计
func (s *AccountUsageService) GetTodayStats(ctx context.Context, accountID int64) (*WindowStats, error) {
	ids, err := s.loadAccountStatsIDs(ctx, accountID)
	if err != nil {
		return nil, err
	}
	stats, err := s.usageLogRepo.GetAccountTodayStats(ctx, ids.ledger)
	if err != nil {
		return nil, fmt.Errorf("get today stats failed: %w", err)
	}

	result := windowStatsFromAccountStats(stats)
	s.attachTodayUpstreamErrors(ctx, map[int64]*WindowStats{accountID: result}, []int64{accountID}, map[int64]accountStatsIDs{accountID: ids})
	return result, nil
}

// upstreamErrorStatsReader 返回上游错误统计读取器；运维监控关闭（不再写入错误日志）时返回 nil，
// 调用方据此不下发错误次数，避免前端把“未记录”误显示为 0。
func (s *AccountUsageService) upstreamErrorStatsReader(ctx context.Context) accountUpstreamErrorStatsReader {
	if s.opsMonitoring == nil || !s.opsMonitoring.IsMonitoringEnabled(ctx) {
		return nil
	}
	reader, ok := s.usageLogRepo.(accountUpstreamErrorStatsReader)
	if !ok {
		return nil
	}
	return reader
}

// attachTodayUpstreamErrors 按账本账号补充今日上游错误次数。
func (s *AccountUsageService) attachTodayUpstreamErrors(ctx context.Context, result map[int64]*WindowStats, rowIDs []int64, statsIDs map[int64]accountStatsIDs) {
	reader := s.upstreamErrorStatsReader(ctx)
	if reader == nil || len(rowIDs) == 0 {
		return
	}
	failureIDs := make([]int64, 0, len(rowIDs))
	seen := make(map[int64]struct{}, len(rowIDs))
	for _, rowID := range rowIDs {
		id := statsIDs[rowID].upstreamErrors
		if _, exists := seen[id]; !exists {
			seen[id] = struct{}{}
			failureIDs = append(failureIDs, id)
		}
	}
	counts, err := reader.GetAccountUpstreamErrorCountsBatch(ctx, failureIDs, timezone.Today())
	if err != nil {
		slog.Warn("account_today_upstream_errors_query_failed", "accounts", len(failureIDs), "error", err)
		return
	}
	for rowID, stats := range result {
		if stats == nil {
			continue
		}
		count := counts[statsIDs[rowID].upstreamErrors]
		stats.UpstreamErrors = &count
	}
}

// GetTodayStatsBatch 批量获取账号今日统计，优先走批量 SQL，失败时回退单账号查询。
func (s *AccountUsageService) GetTodayStatsBatch(ctx context.Context, accountIDs []int64) (map[int64]*WindowStats, error) {
	stats, _, err := s.GetTodayStatsBatchWithCacheEligibility(ctx, accountIDs)
	return stats, err
}

// GetTodayStatsBatchWithCacheEligibility marks SIWC data as requiring a fresh binding check on each request.
func (s *AccountUsageService) GetTodayStatsBatchWithCacheEligibility(ctx context.Context, accountIDs []int64) (map[int64]*WindowStats, bool, error) {
	if adminaccess.RestrictedFromContext(ctx) != nil {
		if len(accountIDs) > 100 {
			return nil, false, fmt.Errorf("账户数量超过限制")
		}
		for _, id := range accountIDs {
			if id <= 0 {
				return nil, false, ErrAccountNotFound
			}
		}
	}
	uniqueIDs := make([]int64, 0, len(accountIDs))
	seen := make(map[int64]struct{}, len(accountIDs))
	for _, accountID := range accountIDs {
		if accountID <= 0 {
			continue
		}
		if _, exists := seen[accountID]; exists {
			continue
		}
		seen[accountID] = struct{}{}
		uniqueIDs = append(uniqueIDs, accountID)
	}

	result := make(map[int64]*WindowStats, len(uniqueIDs))
	if len(uniqueIDs) == 0 {
		return result, true, nil
	}

	accountsByID := make(map[int64]*Account, len(uniqueIDs))
	if s.accountRepo != nil {
		accounts, err := s.accountRepo.GetByIDs(ctx, uniqueIDs)
		if err != nil {
			return nil, false, fmt.Errorf("get accounts for today stats failed: %w", err)
		}
		for _, account := range accounts {
			if account != nil {
				accountsByID[account.ID] = account
			}
		}
	}
	cacheable := true
	var missingSIWCParents []int64
	siwcParents := make(map[int64]*Account)
	for _, account := range accountsByID {
		if account.IsOpenAISiwc() {
			cacheable = false
		}
		if account.IsSIWCShadow() {
			id := account.ResourceAccountID()
			if parent := accountsByID[id]; parent != nil {
				siwcParents[id] = parent
			} else {
				missingSIWCParents = append(missingSIWCParents, id)
			}
		}
	}
	if len(missingSIWCParents) > 0 {
		rows, err := s.accountRepo.GetByIDs(ctx, NormalizePositiveInt64IDs(missingSIWCParents))
		if err != nil {
			return nil, false, fmt.Errorf("get SIWC accounts for today stats: %w", err)
		}
		for _, parent := range rows {
			if parent != nil {
				siwcParents[parent.ID] = parent
			}
		}
	}
	ctx = context.WithValue(ctx, siwcUsageBatchParentsKey{}, siwcParents)
	statsIDs := make(map[int64]accountStatsIDs, len(uniqueIDs))
	rowIDs := make([]int64, 0, len(uniqueIDs))
	ledgerIDs := make([]int64, 0, len(uniqueIDs))
	seenLedgers := make(map[int64]struct{}, len(uniqueIDs))
	for _, id := range uniqueIDs {
		ids, err := s.accountStatsIDs(ctx, id, accountsByID[id])
		if errors.Is(err, errSIWCQuotaUnavailable) {
			continue
		}
		if err != nil {
			return nil, false, err
		}
		rowIDs = append(rowIDs, id)
		statsIDs[id] = ids
		if _, exists := seenLedgers[ids.ledger]; !exists {
			seenLedgers[ids.ledger] = struct{}{}
			ledgerIDs = append(ledgerIDs, ids.ledger)
		}
	}

	if len(rowIDs) == 0 {
		return result, cacheable, nil
	}
	startTime := timezone.Today()
	if batchReader, ok := s.usageLogRepo.(accountWindowStatsBatchReader); ok {
		statsByAccount, err := batchReader.GetAccountWindowStatsBatch(ctx, ledgerIDs, startTime)
		if err == nil {
			for _, accountID := range rowIDs {
				result[accountID] = windowStatsFromAccountStats(statsByAccount[statsIDs[accountID].ledger])
			}
			s.attachTodayUpstreamErrors(ctx, result, rowIDs, statsIDs)
			return result, cacheable, nil
		}
	}

	statsByLedger := make(map[int64]*usagestats.AccountStats, len(ledgerIDs))
	var mu sync.Mutex
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(8)

	for _, accountID := range ledgerIDs {
		id := accountID
		g.Go(func() error {
			stats, err := s.usageLogRepo.GetAccountWindowStats(gctx, id, startTime)
			if err != nil {
				return nil
			}
			mu.Lock()
			statsByLedger[id] = stats
			mu.Unlock()
			return nil
		})
	}

	_ = g.Wait()

	for _, accountID := range rowIDs {
		stats, observed := statsByLedger[statsIDs[accountID].ledger]
		if observed || !accountsByID[accountID].IsSIWCShadow() {
			result[accountID] = windowStatsFromAccountStats(stats)
		}
	}
	s.attachTodayUpstreamErrors(ctx, result, rowIDs, statsIDs)
	return result, cacheable, nil
}

func windowStatsFromAccountStats(stats *usagestats.AccountStats) *WindowStats {
	if stats == nil {
		return &WindowStats{}
	}
	return &WindowStats{
		Requests:     stats.Requests,
		Tokens:       stats.Tokens,
		Cost:         stats.Cost,
		StandardCost: stats.StandardCost,
		UserCost:     stats.UserCost,
	}
}

func buildCodexUsageProgressFromExtra(extra map[string]any, window string, now time.Time) *UsageProgress {
	if len(extra) == 0 {
		return nil
	}

	var (
		usedPercentKey string
		resetAfterKey  string
		resetAtKey     string
	)

	switch window {
	case "5h":
		usedPercentKey = "codex_5h_used_percent"
		resetAfterKey = "codex_5h_reset_after_seconds"
		resetAtKey = "codex_5h_reset_at"
	case "7d":
		usedPercentKey = "codex_7d_used_percent"
		resetAfterKey = "codex_7d_reset_after_seconds"
		resetAtKey = "codex_7d_reset_at"
	default:
		return nil
	}

	usedRaw, ok := extra[usedPercentKey]
	if !ok || usedRaw == nil {
		return nil
	}

	percent, valid := parseCodexSnapshotPercent(usedRaw)
	if !valid || !validQuotaPercent(percent) {
		return nil
	}
	progress := &UsageProgress{Utilization: percent, WindowMinutes: codexWindowMinutes(extra, window)}
	if resetAtRaw, ok := extra[resetAtKey]; ok {
		if resetAt, err := parseTime(fmt.Sprint(resetAtRaw)); err == nil {
			// A countdown field alone cannot identify a synthesized absolute reset.
			progress.resetAtRelative, _ = extra[resetAtKey+"_relative"].(bool)
			progress.ResetsAt = &resetAt
			progress.RemainingSeconds = int(time.Until(resetAt).Seconds())
			if progress.RemainingSeconds < 0 {
				progress.RemainingSeconds = 0
			}
		}
	}
	if progress.ResetsAt == nil {
		if resetAfterSeconds, valid := positiveCodexInteger(extra[resetAfterKey], int64(math.MaxInt64/time.Second)); valid {
			base := now
			if updatedAtRaw, ok := extra["codex_usage_updated_at"]; ok {
				if updatedAt, err := parseTime(fmt.Sprint(updatedAtRaw)); err == nil {
					base = updatedAt
				}
			}
			resetAt := base.Truncate(time.Second).Add(time.Duration(resetAfterSeconds) * time.Second)
			progress.resetAtRelative = true
			progress.ResetsAt = &resetAt
			progress.RemainingSeconds = int(time.Until(resetAt).Seconds())
			if progress.RemainingSeconds < 0 {
				progress.RemainingSeconds = 0
			}
		}
	}

	// 窗口已过期（resetAt 在 now 之前）→ 额度已重置，归零
	if progress.ResetsAt != nil && !now.Before(*progress.ResetsAt) {
		progress.Utilization = 0
	}

	return progress
}

const usagePredictionWindow = 7 * 24 * time.Hour // Legacy long-window default.

// Bound before converting or multiplying: time.Duration silently wraps on overflow.
func positiveCodexInteger(raw any, max int64) (int64, bool) {
	switch raw.(type) {
	case string, json.Number, float64, float32, int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64:
	default:
		return 0, false
	}
	value, err := strconv.ParseFloat(strings.TrimSpace(fmt.Sprint(raw)), 64)
	if err != nil || math.IsNaN(value) || math.IsInf(value, 0) || value <= 0 || value > float64(max) || math.Trunc(value) != value {
		return 0, false
	}
	// Parse the original decimal as well: a fractional string must not become
	// an integer merely because float64 rounded it at a large magnitude.
	exact, ok := new(big.Rat).SetString(strings.TrimSpace(fmt.Sprint(raw)))
	if !ok || !exact.IsInt() || !exact.Num().IsInt64() {
		return 0, false
	}
	return exact.Num().Int64(), true
}

func codexWindowMinutes(extra map[string]any, window string) *int {
	raw, exists := extra["codex_"+window+"_window_minutes"]
	if !exists {
		return nil
	}
	minutes := 0
	if value, valid := positiveCodexInteger(raw, int64(math.MaxInt64/time.Minute)); valid {
		minutes = int(value)
	}
	return &minutes
}

func codexWindowDuration(progress *UsageProgress, fallback time.Duration) (time.Duration, bool) {
	if progress == nil || progress.WindowMinutes == nil {
		return fallback, true
	}
	minutes := *progress.WindowMinutes
	if minutes <= 0 || int64(minutes) > int64(math.MaxInt64/time.Minute) {
		return 0, false
	}
	return time.Duration(minutes) * time.Minute, true
}

// Prediction deliberately has stricter trust requirements than the existing rolling stats.
// In particular, a relative reset cannot be anchored to the time of this request.
func trustedOpenAIUsagePredictionEnd(extra map[string]any, progress *UsageProgress, now time.Time) (time.Time, bool) {
	if progress == nil || progress.ResetsAt == nil {
		return time.Time{}, false
	}
	duration, valid := codexWindowDuration(progress, usagePredictionWindow)
	if !valid {
		return time.Time{}, false
	}
	end := *progress.ResetsAt
	start := end.Add(-duration)
	if end.IsZero() || now.Before(start) || !now.Before(end) {
		return time.Time{}, false
	}

	var sampledAt time.Time
	if raw, exists := extra["codex_usage_updated_at"]; exists {
		var err error
		sampledAt, err = parseTime(fmt.Sprint(raw))
		if err != nil || sampledAt.IsZero() || sampledAt.Before(start) || sampledAt.After(now) {
			return time.Time{}, false
		}
	}
	if raw, exists := extra["codex_7d_reset_at"]; exists {
		if absoluteEnd, err := parseTime(fmt.Sprint(raw)); err == nil {
			return end, absoluteEnd.Equal(end)
		}
	}
	seconds, valid := positiveCodexInteger(extra["codex_7d_reset_after_seconds"], int64(duration/time.Second))
	if sampledAt.IsZero() || !valid {
		return time.Time{}, false
	}
	return end, sampledAt.Truncate(time.Second).Add(time.Duration(seconds) * time.Second).Equal(end)
}

func (s *AccountUsageService) addOpenAIUsagePrediction(ctx context.Context, account *Account, usage *UsageInfo, now time.Time, forceRefresh ...bool) {
	if usage == nil {
		return
	}
	if usage.SevenDay != nil {
		usage.SevenDay.Prediction = nil
	}
	if account == nil || !account.IsOpenAIOAuth() {
		return
	}
	predictionService := s.quotaPredictionService
	if predictionService == nil {
		predictionService = NewQuotaPredictionService(nil, s.usageLogRepo)
	}
	progress, sampledAt := openAIQuotaPredictionSample(account.Extra)
	sample, _ := account.Extra["quota_prediction_sample"].(map[string]any)
	_, trusted := trustedOpenAIUsagePredictionEnd(sample, progress, now)
	prediction := predictionService.Observe(ctx, account, progress, sampledAt, now, trusted, forceRefresh...)
	attachOpenAIQuotaPrediction(usage, prediction)
}

func validUsagePredictionStats(stats usagestats.AccountStats) bool {
	if stats.Requests < 1 || stats.Tokens < 0 {
		return false
	}
	for _, value := range []float64{stats.Cost, stats.StandardCost, stats.UserCost} {
		if value < 0 || math.IsNaN(value) || math.IsInf(value, 0) {
			return false
		}
	}
	return true
}

func codexWindowStatsStart(progress *UsageProgress, fallbackWindow time.Duration, now time.Time) time.Time {
	duration, valid := codexWindowDuration(progress, fallbackWindow)
	if !valid {
		return time.Time{} // Caller must skip statistics for explicitly invalid metadata.
	}
	if progress != nil && progress.ResetsAt != nil && now.Before(*progress.ResetsAt) {
		return progress.ResetsAt.Add(-duration)
	}
	return now.Add(-duration)
}

func (s *AccountUsageService) GetAccountUsageStats(ctx context.Context, accountID int64, startTime, endTime time.Time) (*usagestats.AccountUsageStatsResponse, error) {
	ids, err := s.loadAccountStatsIDs(ctx, accountID)
	if err != nil {
		return nil, err
	}
	stats, err := s.usageLogRepo.GetAccountUsageStats(ctx, ids.ledger, startTime, endTime)
	if err != nil {
		return nil, fmt.Errorf("get account usage stats failed: %w", err)
	}
	if reader := s.upstreamErrorStatsReader(ctx); reader != nil && stats != nil {
		counts, err := reader.GetAccountDailyUpstreamErrorCounts(ctx, ids.upstreamErrors, startTime, endTime)
		if err != nil {
			slog.Warn("account_daily_upstream_errors_query_failed", "account_id", accountID, "error", err)
		} else {
			mergeAccountDailyUpstreamErrors(stats, counts, timezone.Now().Format("2006-01-02"))
		}
	}
	return stats, nil
}

// mergeAccountDailyUpstreamErrors 将按日上游错误次数并入 history：已有日期直接填充，
// 只有错误没有成功请求的日期补入空用量行，保证趋势图不丢点。
func mergeAccountDailyUpstreamErrors(stats *usagestats.AccountUsageStatsResponse, counts map[string]int64, todayStr string) {
	seen := make(map[string]struct{}, len(stats.History))
	for i := range stats.History {
		h := &stats.History[i]
		count := counts[h.Date]
		h.UpstreamErrors = &count
		seen[h.Date] = struct{}{}
	}
	for date, count := range counts {
		if _, ok := seen[date]; ok {
			continue
		}
		t, err := time.Parse("2006-01-02", date)
		if err != nil {
			continue
		}
		stats.History = append(stats.History, usagestats.AccountUsageHistory{
			Date:           date,
			Label:          t.Format("01/02"),
			UpstreamErrors: &count,
		})
	}
	sort.Slice(stats.History, func(i, j int) bool { return stats.History[i].Date < stats.History[j].Date })

	var total int64
	for _, count := range counts {
		total += count
	}
	today := counts[todayStr]
	stats.Summary.TotalUpstreamErrors = &total
	stats.Summary.TodayUpstreamErrors = &today
}

// fetchOAuthUsageRaw 从 Anthropic API 获取原始响应（不构建 UsageInfo）
// 如果账号开启了 TLS 指纹，则使用 TLS 指纹伪装
// 如果有缓存的 Fingerprint，则使用缓存的 User-Agent 等信息
func (s *AccountUsageService) fetchOAuthUsageRaw(ctx context.Context, account *Account) (*ClaudeUsageResponse, error) {
	accessToken := account.GetCredential("access_token")
	if accessToken == "" {
		return nil, fmt.Errorf("no access token available")
	}

	const claudeUsageURL = "https://api.anthropic.com/api/oauth/usage"
	resolvedProxy, err := s.resolveAccountProxy(ctx, account, claudeUsageURL)
	if err != nil {
		return nil, fmt.Errorf("resolve claude usage proxy: %w", err)
	}
	proxyURL := resolvedProxy.URL()

	// 构建完整的选项
	opts := &ClaudeUsageFetchOptions{
		AccessToken: accessToken,
		ProxyURL:    proxyURL,
		AccountID:   account.ID,
		TLSProfile:  s.tlsFPProfileService.ResolveTLSProfile(account),
	}

	// 尝试获取缓存的 Fingerprint（包含 User-Agent 等信息）
	if s.identityCache != nil {
		if fp, err := s.identityCache.GetFingerprint(ctx, account.ID); err == nil && fp != nil {
			opts.Fingerprint = fp
		}
	}

	usage, err := s.usageFetcher.FetchUsageWithOptions(ctx, opts)
	if err != nil {
		s.reportProxyPoolUpstreamError(account, resolvedProxy, claudeUsageURL, err)
		return usage, err
	}
	if s.proxyResolver != nil {
		s.proxyResolver.ReportResolvedSuccess(ctx, resolvedProxy)
	}
	return usage, nil
}

// parseTime 尝试多种格式解析时间
func parseTime(s string) (time.Time, error) {
	formats := []string{
		time.RFC3339,
		time.RFC3339Nano,
		"2006-01-02T15:04:05Z",
		"2006-01-02T15:04:05.000Z",
	}
	for _, format := range formats {
		if t, err := time.Parse(format, s); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("unable to parse time: %s", s)
}

func buildUnsupportedUsageInfo(message string) *UsageInfo {
	now := time.Now()
	return &UsageInfo{
		UpdatedAt: &now,
		ErrorCode: errorCodeUnsupported,
		Error:     strings.TrimSpace(message),
	}
}

func usageAllowsRecoverableErrorClear(info *UsageInfo) bool {
	if info == nil {
		return false
	}
	if strings.TrimSpace(info.ErrorCode) != "" || strings.TrimSpace(info.Error) != "" {
		return false
	}
	if info.IsForbidden || info.NeedsVerify || info.IsBanned || info.NeedsReauth {
		return false
	}
	return true
}

func (s *AccountUsageService) tryClearRecoverableAccountError(ctx context.Context, account *Account) {
	// 额度读取不能隐式恢复账户状态或调度。
	if adminaccess.RestrictedFromContext(ctx) != nil {
		return
	}
	if account == nil || account.Status != StatusError {
		return
	}

	msg := strings.ToLower(strings.TrimSpace(account.ErrorMessage))
	if msg == "" {
		return
	}

	if !strings.Contains(msg, "token refresh failed") &&
		!strings.Contains(msg, "invalid_client") &&
		!strings.Contains(msg, "missing_project_id") &&
		!strings.Contains(msg, "unauthenticated") {
		return
	}

	if err := s.accountRepo.ClearError(ctx, account.ID); err != nil {
		log.Printf("[usage] failed to clear recoverable account error for account %d: %v", account.ID, err)
		return
	}

	account.Status = StatusActive
	account.ErrorMessage = ""
}

// buildUsageInfo 构建UsageInfo
func (s *AccountUsageService) buildUsageInfo(resp *ClaudeUsageResponse, updatedAt *time.Time) *UsageInfo {
	info := &UsageInfo{
		UpdatedAt: updatedAt,
	}

	// 5小时窗口 - 始终创建对象（即使 ResetsAt 为空）
	info.FiveHour = &UsageProgress{
		Utilization: resp.FiveHour.Utilization,
	}
	if resp.FiveHour.ResetsAt != "" {
		if fiveHourReset, err := parseTime(resp.FiveHour.ResetsAt); err == nil {
			info.FiveHour.ResetsAt = &fiveHourReset
			info.FiveHour.RemainingSeconds = int(time.Until(fiveHourReset).Seconds())
		} else {
			log.Printf("Failed to parse FiveHour.ResetsAt: %s, error: %v", resp.FiveHour.ResetsAt, err)
		}
	}

	// 7天窗口
	if resp.SevenDay.ResetsAt != "" {
		if sevenDayReset, err := parseTime(resp.SevenDay.ResetsAt); err == nil {
			info.SevenDay = &UsageProgress{
				Utilization:      resp.SevenDay.Utilization,
				ResetsAt:         &sevenDayReset,
				RemainingSeconds: int(time.Until(sevenDayReset).Seconds()),
			}
		} else {
			log.Printf("Failed to parse SevenDay.ResetsAt: %s, error: %v", resp.SevenDay.ResetsAt, err)
			info.SevenDay = &UsageProgress{
				Utilization: resp.SevenDay.Utilization,
			}
		}
	}

	if resp.SevenDay.ResetsAt == "" && !resp.sevenDayUtilizationMissing {
		info.SevenDay = &UsageProgress{Utilization: resp.SevenDay.Utilization}
	}
	sampledAt := resp.sampledAt
	if sampledAt.IsZero() && updatedAt != nil {
		sampledAt = *updatedAt
	}
	if !resp.sampledAt.IsZero() {
		at := resp.sampledAt
		info.UpdatedAt = &at
	}
	markAnthropicActiveSample(info.FiveHour, 300, !resp.fiveHourUtilizationMissing, sampledAt)
	markAnthropicActiveSample(info.SevenDay, 10080, !resp.sevenDayUtilizationMissing, sampledAt)

	// 7天Sonnet窗口
	if resp.SevenDaySonnet.ResetsAt != "" {
		if sonnetReset, err := parseTime(resp.SevenDaySonnet.ResetsAt); err == nil {
			info.SevenDaySonnet = &UsageProgress{
				Utilization:      resp.SevenDaySonnet.Utilization,
				ResetsAt:         &sonnetReset,
				RemainingSeconds: int(time.Until(sonnetReset).Seconds()),
			}
		} else {
			log.Printf("Failed to parse SevenDaySonnet.ResetsAt: %s, error: %v", resp.SevenDaySonnet.ResetsAt, err)
			info.SevenDaySonnet = &UsageProgress{
				Utilization: resp.SevenDaySonnet.Utilization,
			}
		}
	}

	// 7天Fable窗口（响应头 7d_oi 对应的窗口）
	fable := resp.SevenDayOverageIncluded
	if fable.ResetsAt == "" {
		// 新版 usage 将模型周窗口放在 limits[]。仅投影无 surface 限定的
		// Fable 周额度；percent 已是百分比，显式 0 也必须覆盖旧被动采样。
		for _, limit := range resp.Limits {
			if limit.Kind != "weekly_scoped" || limit.Group != "weekly" ||
				limit.Scope.Model.DisplayName != "Fable" || limit.Percent == nil || *limit.Percent < 0 {
				continue
			}
			if surface := bytes.TrimSpace(limit.Scope.Surface); len(surface) > 0 && !bytes.Equal(surface, []byte("null")) {
				continue
			}
			if _, err := parseTime(limit.ResetsAt); err != nil {
				continue
			}
			fable = ClaudeUsageWindow{Utilization: *limit.Percent, ResetsAt: limit.ResetsAt}
			break
		}
	}
	if fable.ResetsAt != "" {
		if fableReset, err := parseTime(fable.ResetsAt); err == nil {
			info.SevenDayFable = &UsageProgress{
				Utilization:      fable.Utilization,
				ResetsAt:         &fableReset,
				RemainingSeconds: int(time.Until(fableReset).Seconds()),
			}
		} else {
			log.Printf("Failed to parse SevenDayFable.ResetsAt: %s, error: %v", fable.ResetsAt, err)
			info.SevenDayFable = &UsageProgress{
				Utilization: fable.Utilization,
			}
		}
	}

	return info
}

// estimateSetupTokenUsage 根据session_window推算Setup Token账号的使用量
func (s *AccountUsageService) estimateSetupTokenUsage(account *Account) *UsageInfo {
	info := &UsageInfo{}

	// 如果有session_window信息
	if account.SessionWindowEnd != nil {
		remaining := int(time.Until(*account.SessionWindowEnd).Seconds())
		if remaining < 0 {
			remaining = 0
		}

		// 优先使用响应头中存储的真实 utilization 值（0-1 小数，转为 0-100 百分比）
		var utilization float64
		var found bool
		if stored, ok := account.Extra["session_window_utilization"]; ok {
			switch v := stored.(type) {
			case float64:
				utilization = v * 100
				found = true
			case json.Number:
				if f, err := v.Float64(); err == nil {
					utilization = f * 100
					found = true
				}
			}
		}

		// 如果没有存储的 utilization，回退到状态估算
		if !found {
			switch account.SessionWindowStatus {
			case "rejected":
				utilization = 100.0
			case "allowed_warning":
				utilization = 80.0
			}
		}

		info.FiveHour = &UsageProgress{
			Utilization:      utilization,
			ResetsAt:         account.SessionWindowEnd,
			RemainingSeconds: remaining,
			resetTrusted:     true,
		}

		// 窗口已过期（resetAt 在 now 之前）→ 额度已重置，归零；
		// 与 Codex 分支 buildCodexUsageProgressFromExtra 保持一致，避免
		// UI 在 active poll 没回写 SessionWindowEnd 时渲染矛盾状态。
		if info.FiveHour.ResetsAt != nil && !time.Now().Before(*info.FiveHour.ResetsAt) {
			info.FiveHour.Utilization = 0
			info.FiveHour.ResetsAt = nil
			info.FiveHour.RemainingSeconds = 0
		}
	} else {
		// 没有窗口信息，返回空数据
		info.FiveHour = &UsageProgress{
			Utilization:      0,
			RemainingSeconds: 0,
		}
	}

	// Real header samples can include the shared weekly window for Setup Tokens.
	applyAnthropicPassiveSamples(info, account.Extra, time.Now())
	return info
}

func buildGeminiUsageProgress(used, limit int64, resetAt time.Time, tokens int64, cost float64, now time.Time) *UsageProgress {
	// limit <= 0 means "no local quota window" (unknown or unlimited).
	if limit <= 0 {
		return nil
	}
	utilization := (float64(used) / float64(limit)) * 100
	remainingSeconds := int(resetAt.Sub(now).Seconds())
	if remainingSeconds < 0 {
		remainingSeconds = 0
	}
	resetCopy := resetAt
	return &UsageProgress{
		Utilization:      utilization,
		ResetsAt:         &resetCopy,
		RemainingSeconds: remainingSeconds,
		UsedRequests:     used,
		LimitRequests:    limit,
		WindowStats: &WindowStats{
			Requests: used,
			Tokens:   tokens,
			Cost:     cost,
		},
	}
}

// GetAccountWindowStats 获取账号在指定时间窗口内的使用统计
// 用于账号列表页面显示当前窗口费用
func (s *AccountUsageService) GetAccountWindowStats(ctx context.Context, accountID int64, startTime time.Time) (*usagestats.AccountStats, error) {
	return s.usageLogRepo.GetAccountWindowStats(ctx, accountID, startTime)
}

// buildChatGPTFreeLimitProgress 从 account.extra 构建某一 feature 的 UsageProgress，
// 数据缺失时返回 nil。Utilization 基于 (limit-remaining)/limit 推导；blocked 且 resetAt 未到时视作 100。
func buildChatGPTFreeLimitProgress(account *Account, feature string, now time.Time) *UsageProgress {
	if account == nil {
		return nil
	}
	remaining, limit, resetAt, blocked := account.ChatGPTFreeFeatureSnapshot(feature)
	if remaining == nil && limit == nil && resetAt == nil && !blocked {
		return nil
	}

	progress := &UsageProgress{ResetsAt: resetAt}
	if remaining != nil {
		remainingCopy := *remaining
		if remainingCopy < 0 {
			remainingCopy = 0
		}
		progress.RemainingRequests = &remainingCopy
	} else if blocked {
		remainingCopy := float64(0)
		progress.RemainingRequests = &remainingCopy
	}
	if resetAt != nil {
		if now.Before(*resetAt) {
			progress.RemainingSeconds = int(resetAt.Sub(now).Seconds())
		} else {
			progress.RemainingSeconds = 0
		}
	}

	switch {
	case blocked && resetAt != nil && now.Before(*resetAt):
		progress.Utilization = 100
	case limit != nil && *limit > 0 && remaining != nil:
		utilization := (*limit - *remaining) / *limit * 100
		if utilization < 0 {
			utilization = 0
		}
		if utilization > 100 {
			utilization = 100
		}
		progress.Utilization = utilization
	case blocked && remaining != nil && *remaining == 0:
		progress.Utilization = 100
	}

	if limit != nil && remaining != nil {
		progress.LimitRequests = int64(*limit)
		used := *limit - *remaining
		if used < 0 {
			used = 0
		}
		progress.UsedRequests = int64(used)
	}

	return progress
}

func (s *AccountUsageService) getOpenAIWebUsage(ctx context.Context, account *Account, forceRefresh bool) *UsageInfo {
	if account == nil {
		return s.buildChatGPTFreeLoginUsage(account)
	}

	// Keep request-local quota updates out of shared account snapshots.
	local := *account
	local.Extra = cloneAnyMap(account.Extra)
	codex, _ := s.getOpenAIUsage(ctx, &local, forceRefresh)
	var updates map[string]any
	var err error
	if forceRefresh || account.ChatGPTFreeInitUpdatedAt() == nil {
		updates, err = s.refreshCoordinatedChatGPTFreeLoginUsage(ctx, account, forceRefresh)
	}
	usage := s.buildChatGPTFreeLoginUsage(accountWithExtraUpdates(account, updates))
	usage.FiveHour, usage.SevenDay = codex.FiveHour, codex.SevenDay
	usage.UpdateMethod = codex.UpdateMethod
	usage.OpenAICreditsSnapshot = codex.OpenAICreditsSnapshot
	usage.Error, usage.ErrorCode = codex.Error, codex.ErrorCode
	usage.NeedsReauth, usage.IsForbidden, usage.ForbiddenReason = codex.NeedsReauth, codex.IsForbidden, codex.ForbiddenReason
	if err != nil {
		usage.Error = "failed to refresh OpenAI Web usage"
		usage.ErrorCode = "OPENAI_WEB_USAGE_REFRESH_FAILED"
	}
	return usage
}

func (s *AccountUsageService) refreshCoordinatedChatGPTFreeLoginUsage(ctx context.Context, account *Account, force bool) (map[string]any, error) {
	if s == nil || account == nil || !IsOpenAIWebAccount(account) {
		return nil, nil
	}
	if !force && account.ChatGPTFreeInitUpdatedAt() != nil {
		return nil, nil
	}
	if s.cache == nil {
		return s.refreshChatGPTFreeLoginUsage(ctx, account)
	}

	cache := s.cache
	cache.openAIWebUsageFlightMu.Lock()
	if flight := cache.openAIWebUsageFlights[account.ID]; flight != nil {
		cache.openAIWebUsageFlightMu.Unlock()
		select {
		case <-flight.done:
			return cloneAnyMap(flight.updates), flight.err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if !force {
		if updates, ok := s.loadOpenAIWebInitialUsage(account.ID); ok {
			cache.openAIWebUsageFlightMu.Unlock()
			return updates, nil
		}
	}
	flight := &openAIWebUsageFlight{done: make(chan struct{})}
	cache.openAIWebUsageFlights[account.ID] = flight
	cache.openAIWebUsageFlightMu.Unlock()

	updates, err := s.refreshChatGPTFreeLoginUsage(ctx, account)

	cache.openAIWebUsageFlightMu.Lock()
	if err == nil {
		s.storeOpenAIWebInitialUsage(account.ID, updates)
	}
	flight.updates = cloneAnyMap(updates)
	flight.err = err
	delete(cache.openAIWebUsageFlights, account.ID)
	close(flight.done)
	cache.openAIWebUsageFlightMu.Unlock()
	return updates, err
}

func accountWithExtraUpdates(account *Account, updates map[string]any) *Account {
	if account == nil || len(updates) == 0 {
		return account
	}
	cloned := *account
	cloned.Extra = cloneAnyMap(account.Extra)
	mergeAccountExtra(&cloned, preserveChatGPTLimitsProgress(account.Extra, updates))
	return &cloned
}

func cloneAnyMap(input map[string]any) map[string]any {
	if len(input) == 0 {
		return nil
	}
	cloned := make(map[string]any, len(input))
	for key, value := range input {
		cloned[key] = value
	}
	return cloned
}

func (s *AccountUsageService) storeOpenAIWebInitialUsage(accountID int64, updates map[string]any) {
	if s == nil || s.cache == nil || accountID <= 0 || len(updates) == 0 {
		return
	}
	ttl := s.cache.openAIWebInitialUsageTTL
	if ttl <= 0 {
		ttl = openAIWebInitialTTL
	}
	entry := &openAIWebInitialUsageCache{
		updates:   cloneAnyMap(updates),
		expiresAt: time.Now().Add(ttl),
	}
	s.cache.openAIWebInitialUsageCache.Store(accountID, entry)
	time.AfterFunc(ttl, func() {
		s.cache.openAIWebInitialUsageCache.CompareAndDelete(accountID, entry)
	})
}

func (s *AccountUsageService) loadOpenAIWebInitialUsage(accountID int64) (map[string]any, bool) {
	if s == nil || s.cache == nil || accountID <= 0 {
		return nil, false
	}
	cached, ok := s.cache.openAIWebInitialUsageCache.Load(accountID)
	if !ok {
		return nil, false
	}
	entry, ok := cached.(*openAIWebInitialUsageCache)
	if !ok || entry == nil || !time.Now().Before(entry.expiresAt) {
		s.cache.openAIWebInitialUsageCache.CompareAndDelete(accountID, cached)
		return nil, false
	}
	return cloneAnyMap(entry.updates), true
}

// refreshChatGPTFreeLoginUsage 主动调用 ChatGPT conversation/init 刷新 Login 账号的 Free 额度快照。
func (s *AccountUsageService) refreshChatGPTFreeLoginUsage(ctx context.Context, account *Account) (map[string]any, error) {
	if s == nil || account == nil || !IsOpenAIWebAccount(account) {
		return nil, nil
	}
	if !matchesSIWCUsageSourceBinding(ctx, account) {
		return nil, errSIWCQuotaUnavailable
	}
	accessToken, err := OpenAIWebAccessTokenFromAccount(account)
	if err != nil {
		return nil, err
	}
	accessToken = strings.TrimSpace(accessToken)
	if accessToken == "" {
		return nil, fmt.Errorf("openai web access token is empty")
	}
	targetURL := openAIChatGPTConversationInitRequestURL()
	resolvedProxy, err := s.resolveAccountProxy(ctx, account, targetURL)
	if err != nil {
		return nil, fmt.Errorf("resolve openai web usage proxy: %w", err)
	}
	client, err := openAIWebBackendAPIClientFactory(resolvedProxy.URL())
	if err != nil {
		return nil, fmt.Errorf("create openai web backend client: %w", err)
	}
	gateway := &OpenAIGatewayService{accountRepo: s.accountRepo, proxyResolver: s.proxyResolver}
	headers, err := gateway.buildOpenAIBackendAPIHeaders(ctx, account, accessToken)
	if err != nil {
		return nil, fmt.Errorf("build openai web backend headers: %w", err)
	}
	observedAt := time.Now()
	resp, err := probeOpenAIChatGPTInit(ctx, client, headers)
	if err != nil {
		s.reportProxyPoolUpstreamError(account, resolvedProxy, targetURL, err)
		return nil, fmt.Errorf("probe chatgpt init: %w", err)
	}
	if s.proxyResolver != nil {
		s.proxyResolver.ReportResolvedSuccess(ctx, resolvedProxy)
	}
	if isSIWCUsageSourceRequest(ctx) && s.accountRepo != nil {
		current, err := s.accountRepo.GetByID(ctx, account.ID)
		if err != nil || !matchesSIWCUsageSourceBinding(ctx, current) || openAICodexCreditsScope(current) != openAICodexCreditsScope(account) {
			return nil, errSIWCQuotaUnavailable
		}
		if err := scopedAccountAccess(ctx, s.accountRepo, current, "accounts.usage.read", false); err != nil {
			return nil, err
		}
		account = current
	}
	updates := preserveChatGPTLimitsProgress(account.Extra, buildOpenAIChatGPTInitExtraUpdates(resp, observedAt))
	if s.accountRepo != nil {
		if err := s.accountRepo.UpdateExtra(ctx, account.ID, updates); err != nil {
			return nil, fmt.Errorf("update openai web usage extra: %w", err)
		}
	}
	return updates, nil
}

// buildChatGPTFreeLoginUsage 为 OpenAI Login（Free）账号构建 UsageInfo。
// 无 chatgpt_init_updated_at 时返回 pending；否则填入 image_gen / file_upload 的进度。
func (s *AccountUsageService) buildChatGPTFreeLoginUsage(account *Account) *UsageInfo {
	if account == nil {
		return buildUnsupportedUsageInfo("OpenAI Web usage is not supported; backend images only")
	}
	updatedAt := account.ChatGPTFreeInitUpdatedAt()
	if updatedAt == nil {
		return &UsageInfo{Source: "passive"}
	}
	now := time.Now()
	info := &UsageInfo{
		Source:                     "passive",
		UpdatedAt:                  updatedAt,
		OpenAIChatGPTInitUpdatedAt: updatedAt,
	}
	if progress := buildChatGPTFreeLimitProgress(account, chatgptInitFeatureImageGen, now); progress != nil {
		info.OpenAIImageGen = progress
	}
	if progress := buildChatGPTFreeLimitProgress(account, chatgptInitFeatureFileUpload, now); progress != nil {
		info.OpenAIFileUpload = progress
	}
	return info
}
