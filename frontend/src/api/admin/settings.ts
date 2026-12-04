/**
 * Admin Settings API endpoints
 * Handles system settings management for administrators
 */

import { apiClient } from "../client";
import { listPlatformIds } from "@/constants/platformCatalog";
import type {
  AccountPlatform,
  CustomEndpoint,
  CustomMenuItem,
  LoginAgreementDocument,
  NotifyEmailEntry,
  TempUnschedulableRule,
} from "@/types";
import type { RechargeBonusTier } from "@/utils/rechargeBonus";

export interface DefaultSubscriptionSetting {
  group_id: number;
  validity_days: number;
}

// ── 平台限额类型 ──────────────────────────────────────────────────
/** 可设置默认限额的平台：平台清单中的全部具体平台（与后端 AllowedQuotaPlatforms 同源）。 */
export type PlatformType = AccountPlatform
export type QuotaWindowType = "daily" | "weekly" | "monthly"

/** 单平台三档限额；null = 不限制，undefined = 未填（等价 null） */
export interface PlatformQuotaLimits {
  daily:   number | null
  weekly:  number | null
  monthly: number | null
}

/** 全平台默认限额 map（key = PlatformType） */
export type DefaultPlatformQuotasMap = Partial<Record<PlatformType, PlatformQuotaLimits>>

export type SchedulingThresholdPlatformType =
  | "openai"
  | "anthropic"
  | "grok"
  | "kimi"
  | "zhipu"
  | "minimax"
  | "opencode_go"
  | "command_code"

export type AccountSchedulingThresholdsMap = Record<SchedulingThresholdPlatformType, number>

// 与后端 AllowedSchedulingThresholdPlatforms 保持一致（deepseek 为余额型，
// 走余额检测而非用量阈值；minimax Coding/Token Plan、OpenCode GO 与 Command Code 有滚动窗口）。
export const SCHEDULING_THRESHOLD_PLATFORMS: SchedulingThresholdPlatformType[] = [
  "openai",
  "anthropic",
  "grok",
  "kimi",
  "zhipu",
  "minimax",
  "opencode_go",
  "command_code",
]

export function normalizeAccountSchedulingThresholdsMap(
  input?: Partial<Record<SchedulingThresholdPlatformType, number>> | null,
): AccountSchedulingThresholdsMap {
  const result = {} as AccountSchedulingThresholdsMap
  for (const platform of SCHEDULING_THRESHOLD_PLATFORMS) {
    const value = input?.[platform]
    result[platform] = typeof value === "number" && Number.isFinite(value)
      ? Math.min(100, Math.max(1, Math.trunc(value)))
      : 100
  }
  return result
}

export function sanitizeAccountSchedulingThresholdsMap(
  input?: Partial<Record<SchedulingThresholdPlatformType, number>> | null,
): AccountSchedulingThresholdsMap {
  return normalizeAccountSchedulingThresholdsMap(input)
}

/** 归一化为全部平台 × 3 窗口（缺失填 null），供模板非空绑定 */
export function normalizePlatformQuotasMap(input?: DefaultPlatformQuotasMap | null): DefaultPlatformQuotasMap {
  const result: DefaultPlatformQuotasMap = {}
  for (const p of listPlatformIds()) {
    const src = input?.[p]
    result[p] = {
      daily:   typeof src?.daily === "number" ? src.daily : null,
      weekly:  typeof src?.weekly === "number" ? src.weekly : null,
      monthly: typeof src?.monthly === "number" ? src.monthly : null,
    }
  }
  return result
}

/** 提交前清洗：非有限数/负数/空字符串 → null（保留 0 = 显式禁用），返回全部平台嵌套 map */
export function sanitizePlatformQuotasMap(input?: DefaultPlatformQuotasMap | null): DefaultPlatformQuotasMap {
  const clean = (v: unknown): number | null => (typeof v === "number" && Number.isFinite(v) && v >= 0 ? v : null)
  const result: DefaultPlatformQuotasMap = {}
  for (const p of listPlatformIds()) {
    const src = input?.[p]
    result[p] = { daily: clean(src?.daily), weekly: clean(src?.weekly), monthly: clean(src?.monthly) }
  }
  return result
}

export type AuthSourceType =
  | "email"
  | "linuxdo"
  | "oidc"
  | "wechat"
  | "github"
  | "google"
  | "dingtalk";

export interface AuthSourceDefaultsValue {
  balance: number;
  concurrency: number;
  subscriptions: DefaultSubscriptionSetting[];
  grant_on_signup: boolean;
  grant_on_first_bind: boolean;
  // ★ 新增：平台限额覆盖（key = PlatformType）
  platform_quotas: DefaultPlatformQuotasMap;
}

export type AuthSourceDefaultsState = Record<
  AuthSourceType,
  AuthSourceDefaultsValue
>;
export type PaymentVisibleMethod = "alipay" | "wxpay";
export type PaymentVisibleMethodSource =
  | ""
  | "official_alipay"
  | "easypay_alipay"
  | "official_wxpay"
  | "easypay_wxpay";
export type WeChatConnectMode = "open" | "mp" | "mobile";

export interface PaymentVisibleMethodSourceOption {
  value: PaymentVisibleMethodSource;
  labelZh: string;
  labelEn: string;
}

export interface WeChatConnectModeOption {
  value: WeChatConnectMode;
  labelZh: string;
  labelEn: string;
}

const AUTH_SOURCE_TYPES: AuthSourceType[] = [
  "email",
  "linuxdo",
  "oidc",
  "wechat",
  "github",
  "google",
  "dingtalk",
];
const AUTH_SOURCE_DEFAULT_BALANCE = 0;
const AUTH_SOURCE_DEFAULT_CONCURRENCY = 5;
const PAYMENT_VISIBLE_METHOD_SOURCE_OPTIONS: Record<
  PaymentVisibleMethod,
  PaymentVisibleMethodSourceOption[]
> = {
  alipay: [
    { value: "", labelZh: "未配置", labelEn: "Not configured" },
    {
      value: "official_alipay",
      labelZh: "支付宝官方",
      labelEn: "Official Alipay",
    },
    {
      value: "easypay_alipay",
      labelZh: "易支付支付宝",
      labelEn: "EasyPay Alipay",
    },
  ],
  wxpay: [
    { value: "", labelZh: "未配置", labelEn: "Not configured" },
    {
      value: "official_wxpay",
      labelZh: "微信官方",
      labelEn: "Official WeChat Pay",
    },
    {
      value: "easypay_wxpay",
      labelZh: "易支付微信",
      labelEn: "EasyPay WeChat Pay",
    },
  ],
};
const PAYMENT_VISIBLE_METHOD_SOURCE_ALIASES: Record<
  PaymentVisibleMethod,
  Record<string, PaymentVisibleMethodSource>
> = {
  alipay: {
    official_alipay: "official_alipay",
    alipay: "official_alipay",
    alipay_direct: "official_alipay",
    official: "official_alipay",
    easypay_alipay: "easypay_alipay",
    easypay: "easypay_alipay",
  },
  wxpay: {
    official_wxpay: "official_wxpay",
    wxpay: "official_wxpay",
    wxpay_direct: "official_wxpay",
    wechat: "official_wxpay",
    official: "official_wxpay",
    easypay_wxpay: "easypay_wxpay",
    easypay: "easypay_wxpay",
  },
};
const WECHAT_CONNECT_MODE_OPTIONS: WeChatConnectModeOption[] = [
  { value: "open", labelZh: "PC 应用", labelEn: "PC App" },
  {
    value: "mp",
    labelZh: "公众号",
    labelEn: "Official Account",
  },
  {
    value: "mobile",
    labelZh: "移动应用",
    labelEn: "Mobile App",
  },
];
const WECHAT_CONNECT_MODE_ALIASES: Record<string, WeChatConnectMode> = {
  open: "open",
  open_platform: "open",
  official: "open",
  wx_open: "open",
  mp: "mp",
  official_account: "mp",
  wechat_mp: "mp",
  mini_program: "mp",
  mobile: "mobile",
  mobile_app: "mobile",
  native_app: "mobile",
};

export function normalizeDefaultSubscriptionSettings(
  subscriptions: DefaultSubscriptionSetting[] | null | undefined,
): DefaultSubscriptionSetting[] {
  if (!Array.isArray(subscriptions)) return [];

  return subscriptions
    .filter((item) => item.group_id > 0 && item.validity_days > 0)
    .map((item) => ({
      group_id: Math.floor(item.group_id),
      validity_days: Math.min(
        36500,
        Math.max(1, Math.floor(item.validity_days)),
      ),
    }));
}

export function buildAuthSourceDefaultsState(
  settings: Partial<SystemSettings>,
): AuthSourceDefaultsState {
  const raw = settings as Record<string, unknown>;

  return AUTH_SOURCE_TYPES.reduce((acc, source) => {
    const subscriptions = raw[`auth_source_default_${source}_subscriptions`];
    acc[source] = {
      balance: Number(
        raw[`auth_source_default_${source}_balance`] ??
          AUTH_SOURCE_DEFAULT_BALANCE,
      ),
      concurrency: Math.max(
        1,
        Number(
          raw[`auth_source_default_${source}_concurrency`] ??
            AUTH_SOURCE_DEFAULT_CONCURRENCY,
        ),
      ),
      subscriptions: normalizeDefaultSubscriptionSettings(
        Array.isArray(subscriptions)
          ? (subscriptions as DefaultSubscriptionSetting[])
          : [],
      ),
      grant_on_signup:
        raw[`auth_source_default_${source}_grant_on_signup`] === true,
      grant_on_first_bind:
        raw[`auth_source_default_${source}_grant_on_first_bind`] === true,
      platform_quotas: normalizePlatformQuotasMap(raw[`auth_source_default_${source}_platform_quotas`] as DefaultPlatformQuotasMap | undefined),
    };
    return acc;
  }, {} as AuthSourceDefaultsState);
}

export function appendAuthSourceDefaultsToUpdateRequest(
  payload: UpdateSettingsRequest,
  authSourceDefaults: Partial<AuthSourceDefaultsState>,
): UpdateSettingsRequest {
  const target = payload as Record<string, unknown>;

  for (const source of AUTH_SOURCE_TYPES) {
    const current: AuthSourceDefaultsValue = authSourceDefaults[source] ?? {
      balance: AUTH_SOURCE_DEFAULT_BALANCE,
      concurrency: AUTH_SOURCE_DEFAULT_CONCURRENCY,
      subscriptions: [],
      grant_on_signup: false,
      grant_on_first_bind: false,
      platform_quotas: normalizePlatformQuotasMap(),
    };
    target[`auth_source_default_${source}_balance`] =
      Number(current.balance) || 0;
    target[`auth_source_default_${source}_concurrency`] = Math.max(
      1,
      Math.floor(
        Number(current.concurrency) || AUTH_SOURCE_DEFAULT_CONCURRENCY,
      ),
    );
    target[`auth_source_default_${source}_subscriptions`] =
      normalizeDefaultSubscriptionSettings(current.subscriptions);
    target[`auth_source_default_${source}_grant_on_signup`] =
      current.grant_on_signup;
    target[`auth_source_default_${source}_grant_on_first_bind`] =
      current.grant_on_first_bind;
    target[`auth_source_default_${source}_platform_quotas`] =
      sanitizePlatformQuotasMap(current.platform_quotas);
  }

  return payload;
}

export function getPaymentVisibleMethodSourceOptions(
  method: PaymentVisibleMethod,
): PaymentVisibleMethodSourceOption[] {
  return PAYMENT_VISIBLE_METHOD_SOURCE_OPTIONS[method];
}

export function normalizePaymentVisibleMethodSource(
  method: PaymentVisibleMethod,
  source: unknown,
): PaymentVisibleMethodSource {
  if (typeof source !== "string") return "";

  const normalized = source.trim().toLowerCase();
  if (!normalized) return "";

  return PAYMENT_VISIBLE_METHOD_SOURCE_ALIASES[method][normalized] ?? "";
}

export function getWeChatConnectModeOptions(): WeChatConnectModeOption[] {
  return WECHAT_CONNECT_MODE_OPTIONS;
}

export function normalizeWeChatConnectMode(source: unknown): WeChatConnectMode {
  if (typeof source !== "string") return "open";

  const normalized = source.trim().toLowerCase();
  if (!normalized) return "open";

  return WECHAT_CONNECT_MODE_ALIASES[normalized] ?? "open";
}

export function defaultWeChatConnectScopesForMode(mode: unknown): string {
  switch (normalizeWeChatConnectMode(mode)) {
    case "mp":
      return "snsapi_userinfo";
    case "mobile":
      return "";
    default:
      return "snsapi_login";
  }
}

export function resolveWeChatConnectModeCapabilities(
  openEnabled: unknown,
  mpEnabled: unknown,
  mobileEnabled: unknown,
  legacyMode: unknown,
): { openEnabled: boolean; mpEnabled: boolean; mobileEnabled: boolean } {
  if (
    typeof openEnabled === "boolean" ||
    typeof mpEnabled === "boolean" ||
    typeof mobileEnabled === "boolean"
  ) {
    return {
      openEnabled: openEnabled === true,
      mpEnabled: mpEnabled === true,
      mobileEnabled: mobileEnabled === true,
    };
  }

  switch (normalizeWeChatConnectMode(legacyMode)) {
    case "mp":
      return { openEnabled: false, mpEnabled: true, mobileEnabled: false };
    case "mobile":
      return { openEnabled: false, mpEnabled: false, mobileEnabled: true };
    default:
      return { openEnabled: true, mpEnabled: false, mobileEnabled: false };
  }
}

export function deriveWeChatConnectStoredMode(
  openEnabled: boolean,
  mpEnabled: boolean,
  mobileEnabled: boolean,
  legacyMode: unknown,
): WeChatConnectMode {
  if (mpEnabled) return "mp";
  if (mobileEnabled) return "mobile";
  if (openEnabled) return "open";
  return normalizeWeChatConnectMode(legacyMode);
}

/**
 * System settings interface
 */
export type OpenAIChatImageObjectStorageURLStrategy =
  | "public_url"
  | "presigned_url";

export interface OpenAIChatImageObjectStorageSettings {
  enabled: boolean;
  endpoint: string;
  region: string;
  bucket: string;
  access_key_id: string;
  secret_access_key?: string;
  secret_access_key_configured: boolean;
  prefix: string;
  force_path_style: boolean;
  url_strategy: OpenAIChatImageObjectStorageURLStrategy;
  public_base_url: string;
  presign_ttl_seconds: number;
  upload_timeout_seconds: number;
  max_bytes: number;
  mirror_remote_url: boolean;
  fallback_to_data_url: boolean;
  proxy_id: number | null;
}

export interface OpenAIImageBackendModelMappingSettings {
  default_model: string;
  model_mapping: Record<string, string>;
}

export type OpenAIWebBackendModelMappingSettings = OpenAIImageBackendModelMappingSettings;

export interface OpenAIImageBackendConfig {
  timezone: string;
  prompt_max_length: number;
  poll_timeout_seconds: number;
  poll_min_interval_seconds: number;
}

export type OpenAIWebBackendConfig = OpenAIImageBackendConfig;

export interface OpenAIImageResponsesModelMappingSettings {
  default_model: string;
  model_mapping: Record<string, string>;
}

export interface OpenAIStreamRectifierAdaptiveSettings {
  window_seconds: number;
  window_max_samples: number;
  min_samples: number;
  min_success_samples: number;
  response_header_quantile: number;
  first_token_quantile: number;
  ewma_alpha: number;
  response_header_min_seconds: number;
  response_header_max_seconds: number;
  response_header_hard_max_seconds: number;
  first_token_min_seconds: number;
  first_token_max_seconds: number;
  first_token_hard_max_seconds: number;
  max_increase_ratio: number;
  max_decrease_ratio: number;
  retry_rate_high_watermark: number;
  retry_success_increase_threshold: number;
  retry_success_freeze_threshold: number;
  upstream_error_rate_gate: number;
  exhausted_rate_gate: number;
  decision_ttl_seconds: number;
  freeze_min_seconds: number;
  freeze_bad_windows: number;
  recovery_good_windows: number;
  probation_seconds: number;
  min_retry_samples_for_gate: number;
}

export interface OpenAIStreamRectifierPhaseMetrics {
  sample_count: number;
  success_count: number;
  timeout_count: number;
  failure_count: number;
  retry_succeeded_count: number;
  exhausted_count: number;
  p50_ms: number;
  p90_ms: number;
  p95_ms: number;
  avg_ms: number;
  timeout_rate: number;
  retry_rate: number;
  retry_success_rate: number;
}

export interface OpenAIStreamRectifierRequestMetrics {
  request_count: number;
  retry_count: number;
  retry_rate: number;
  retry_success_rate: number;
  exhausted_rate: number;
  upstream_error_rate: number;
}

export interface OpenAIStreamRectifierAdaptiveStatus {
  model?: string;
  upstream_model?: string;
  enabled: boolean;
  applied: boolean;
  source: string;
  reason: string;
  updated_at: string;
  response_header_enabled: boolean;
  first_token_enabled: boolean;
  static_response_header_timeouts: number[];
  static_first_token_timeouts: number[];
  suggested_response_header_timeouts: number[];
  suggested_first_token_timeouts: number[];
  effective_response_header_timeouts: number[];
  effective_first_token_timeouts: number[];
  response_header: OpenAIStreamRectifierPhaseMetrics;
  first_token: OpenAIStreamRectifierPhaseMetrics;
  request: OpenAIStreamRectifierRequestMetrics;
}

export interface OpenAIStreamRectifierModelAdaptiveStatus {
  model: string;
  upstream_model: string;
  enabled: boolean;
  applied: boolean;
  source: string;
  reason: string;
  updated_at: string;
  response_header_enabled: boolean;
  first_token_enabled: boolean;
  static_response_header_timeouts: number[];
  static_first_token_timeouts: number[];
  suggested_response_header_timeouts: number[];
  suggested_first_token_timeouts: number[];
  effective_response_header_timeouts: number[];
  effective_first_token_timeouts: number[];
  response_header: OpenAIStreamRectifierPhaseMetrics;
  first_token: OpenAIStreamRectifierPhaseMetrics;
  request: OpenAIStreamRectifierRequestMetrics;
}

export interface OpenAIStreamRectifierModelAdaptiveStatusListResponse {
  items: OpenAIStreamRectifierModelAdaptiveStatus[];
  global: OpenAIStreamRectifierModelAdaptiveStatus;
  total: number;
  updated_at: string;
}

export interface SystemSettings {
  // Registration settings
  frontend_access_verification_enabled: boolean;
  registration_enabled: boolean;
  email_verify_enabled: boolean;
  registration_email_suffix_whitelist: string[];
  registration_email_domain_quota_enabled: boolean;
  promo_code_enabled: boolean;
  password_reset_enabled: boolean;
  frontend_url: string;
  invitation_code_enabled: boolean;
  totp_enabled: boolean; // TOTP 双因素认证
  totp_encryption_key_configured: boolean; // TOTP 加密密钥是否已配置
  passkey_enabled: boolean;
  passkey_configured: boolean;
  passkey_rp_id: string;
  passkey_rp_origins: string[];
  session_binding_enabled: boolean; // 会话 IP/UA 绑定
  step_up_enabled: boolean; // 敏感操作 step-up 2FA
  audit_log_retention_days: number; // 审计日志保留天数
  login_agreement_enabled: boolean;
  login_agreement_mode: "modal" | "checkbox" | string;
  login_agreement_updated_at: string;
  login_agreement_documents: LoginAgreementDocument[];
  // Default settings
  default_balance: number;
  affiliate_rebate_rate: number;
  affiliate_rebate_freeze_hours: number;
  affiliate_rebate_duration_days: number;
  affiliate_rebate_per_invitee_cap: number;
  affiliate_admin_recharge_enabled: boolean;
  default_concurrency: number;
  default_user_rpm_limit: number;
  default_subscriptions: DefaultSubscriptionSetting[];
  auth_source_default_email_balance?: number;
  auth_source_default_email_concurrency?: number;
  auth_source_default_email_subscriptions?: DefaultSubscriptionSetting[];
  auth_source_default_email_grant_on_signup?: boolean;
  auth_source_default_email_grant_on_first_bind?: boolean;
  auth_source_default_linuxdo_balance?: number;
  auth_source_default_linuxdo_concurrency?: number;
  auth_source_default_linuxdo_subscriptions?: DefaultSubscriptionSetting[];
  auth_source_default_linuxdo_grant_on_signup?: boolean;
  auth_source_default_linuxdo_grant_on_first_bind?: boolean;
  auth_source_default_oidc_balance?: number;
  auth_source_default_oidc_concurrency?: number;
  auth_source_default_oidc_subscriptions?: DefaultSubscriptionSetting[];
  auth_source_default_oidc_grant_on_signup?: boolean;
  auth_source_default_oidc_grant_on_first_bind?: boolean;
  auth_source_default_wechat_balance?: number;
  auth_source_default_wechat_concurrency?: number;
  auth_source_default_wechat_subscriptions?: DefaultSubscriptionSetting[];
  auth_source_default_wechat_grant_on_signup?: boolean;
  auth_source_default_wechat_grant_on_first_bind?: boolean;
  auth_source_default_dingtalk_balance?: number;
  auth_source_default_dingtalk_concurrency?: number;
  auth_source_default_dingtalk_subscriptions?: DefaultSubscriptionSetting[];
  auth_source_default_dingtalk_grant_on_signup?: boolean;
  auth_source_default_dingtalk_grant_on_first_bind?: boolean;
  auth_source_default_github_balance?: number;
  auth_source_default_github_concurrency?: number;
  auth_source_default_github_subscriptions?: DefaultSubscriptionSetting[];
  auth_source_default_github_grant_on_signup?: boolean;
  auth_source_default_github_grant_on_first_bind?: boolean;
  auth_source_default_google_balance?: number;
  auth_source_default_google_concurrency?: number;
  auth_source_default_google_subscriptions?: DefaultSubscriptionSetting[];
  auth_source_default_google_grant_on_signup?: boolean;
  auth_source_default_google_grant_on_first_bind?: boolean;
  force_email_on_third_party_signup?: boolean;
  // ── 平台限额（嵌套 JSON，系统层 + 7 auth-source 层）────────────────────────────────
  default_platform_quotas?: DefaultPlatformQuotasMap;
  auth_source_default_email_platform_quotas?: DefaultPlatformQuotasMap;
  auth_source_default_linuxdo_platform_quotas?: DefaultPlatformQuotasMap;
  auth_source_default_oidc_platform_quotas?: DefaultPlatformQuotasMap;
  auth_source_default_wechat_platform_quotas?: DefaultPlatformQuotasMap;
  auth_source_default_github_platform_quotas?: DefaultPlatformQuotasMap;
  auth_source_default_google_platform_quotas?: DefaultPlatformQuotasMap;
  auth_source_default_dingtalk_platform_quotas?: DefaultPlatformQuotasMap;
  // OEM settings
  site_name: string;
  site_logo: string;
  site_subtitle: string;
  api_base_url: string;
  contact_info: string;
  doc_url: string;
  home_content: string;
  compact_home_enabled: boolean;
  hide_ccs_import_button: boolean;
  purchase_subscription_enabled: boolean;
  purchase_subscription_url: string;
  table_default_page_size: number;
  table_page_size_options: number[];
  backend_mode_enabled: boolean;
  custom_menu_items: CustomMenuItem[];
  custom_endpoints: CustomEndpoint[];
  // SMTP settings
  smtp_host: string;
  smtp_port: number;
  smtp_username: string;
  smtp_password_configured: boolean;
  smtp_from_email: string;
  smtp_from_name: string;
  smtp_use_tls: boolean;
  // Cloudflare Turnstile settings
  turnstile_enabled: boolean;
  turnstile_site_key: string;
  turnstile_secret_key_configured: boolean;
  tencent_captcha_enabled: boolean;
  tencent_captcha_app_id: string;
  tencent_captcha_app_secret_key_configured: boolean;
  tencent_captcha_cloud_secret_id_configured: boolean;
  tencent_captcha_cloud_secret_key_configured: boolean;
  tencent_captcha_region: string;
  aliyun_captcha_enabled: boolean;
  aliyun_captcha_access_key_id: string;
  aliyun_captcha_access_key_secret_configured: boolean;
  aliyun_captcha_scene_id: string;
  aliyun_captcha_prefix: string;
  aliyun_captcha_region: string;
  api_key_acl_trust_forwarded_ip: boolean;
  forwarded_client_ip_headers: string[];

  // GeeTest settings
  geetest_enabled: boolean;
  geetest_captcha_id: string;
  geetest_captcha_key_configured: boolean;
  geetest_popup_on_submit: boolean;

  // LinuxDo Connect OAuth settings
  linuxdo_connect_enabled: boolean;
  linuxdo_connect_client_id: string;
  linuxdo_connect_client_secret_configured: boolean;
  linuxdo_connect_redirect_url: string;

  // DingTalk Connect OAuth settings
  dingtalk_connect_enabled: boolean;
  dingtalk_connect_client_id: string;
  dingtalk_connect_client_secret_configured: boolean;
  dingtalk_connect_redirect_url: string;
  dingtalk_connect_corp_restriction_policy: string;
  dingtalk_connect_internal_corp_id: string;
  dingtalk_connect_bypass_registration: boolean;
  dingtalk_connect_sync_corp_email: boolean;
  dingtalk_connect_sync_display_name: boolean;
  dingtalk_connect_sync_dept: boolean;
  dingtalk_connect_sync_corp_email_attr_key: string;
  dingtalk_connect_sync_display_name_attr_key: string;
  dingtalk_connect_sync_dept_attr_key: string;
  dingtalk_connect_sync_corp_email_attr_name: string;
  dingtalk_connect_sync_display_name_attr_name: string;
  dingtalk_connect_sync_dept_attr_name: string;

  // WeChat Connect OAuth settings
  wechat_connect_enabled: boolean;
  wechat_connect_app_id: string;
  wechat_connect_app_secret_configured: boolean;
  wechat_connect_open_app_id?: string;
  wechat_connect_open_app_secret_configured?: boolean;
  wechat_connect_mp_app_id?: string;
  wechat_connect_mp_app_secret_configured?: boolean;
  wechat_connect_mobile_app_id?: string;
  wechat_connect_mobile_app_secret_configured?: boolean;
  wechat_connect_open_enabled?: boolean;
  wechat_connect_mp_enabled?: boolean;
  wechat_connect_mobile_enabled?: boolean;
  wechat_connect_mode: string;
  wechat_connect_scopes: string;
  wechat_connect_redirect_url: string;
  wechat_connect_frontend_redirect_url: string;

  // Generic OIDC OAuth settings
  oidc_connect_enabled: boolean;
  oidc_connect_provider_name: string;
  oidc_connect_client_id: string;
  oidc_connect_client_secret_configured: boolean;
  oidc_connect_issuer_url: string;
  oidc_connect_discovery_url: string;
  oidc_connect_authorize_url: string;
  oidc_connect_token_url: string;
  oidc_connect_userinfo_url: string;
  oidc_connect_jwks_url: string;
  oidc_connect_scopes: string;
  oidc_connect_redirect_url: string;
  oidc_connect_frontend_redirect_url: string;
  oidc_connect_token_auth_method: string;
  oidc_connect_use_pkce: boolean;
  oidc_connect_validate_id_token: boolean;
  oidc_connect_allowed_signing_algs: string;
  oidc_connect_clock_skew_seconds: number;
  oidc_connect_require_email_verified: boolean;
  oidc_connect_userinfo_email_path: string;
  oidc_connect_userinfo_id_path: string;
  oidc_connect_userinfo_username_path: string;
  github_oauth_enabled: boolean;
  github_oauth_client_id: string;
  github_oauth_client_secret_configured: boolean;
  github_oauth_redirect_url: string;
  github_oauth_frontend_redirect_url: string;
  google_oauth_enabled: boolean;
  google_oauth_client_id: string;
  google_oauth_client_secret_configured: boolean;
  google_oauth_redirect_url: string;
  google_oauth_frontend_redirect_url: string;

  // Model fallback configuration
  enable_model_fallback: boolean;
  fallback_model_anthropic: string;
  fallback_model_openai: string;
  fallback_model_gemini: string;
  fallback_model_antigravity: string;
  grok_default_text_model: string;
  grok_cross_client_model_map_enabled: boolean;
  grok_default_base_url_mode: string;

  // Per-platform account auto-pause thresholds (100 = disabled)
  account_scheduling_thresholds: AccountSchedulingThresholdsMap;

  // Identity patch configuration (Claude -> Gemini)
  enable_identity_patch: boolean;
  identity_patch_prompt: string;

  // Ops Monitoring (vNext)
  ops_monitoring_enabled: boolean;
  ops_realtime_monitoring_enabled: boolean;
  ops_query_mode_default: "auto" | "raw" | "preagg" | string;
  ops_metrics_interval_seconds: number;

  // Claude Code version check
  min_claude_code_version: string;
  max_claude_code_version: string;

  // 分组隔离
  allow_ungrouped_key_scheduling: boolean;

  // Shared HTTP upstream connection pool (optional for older servers).
  connection_pool_group_sharing_enabled?: boolean;

  // Gateway forwarding behavior
  openai_ttft_mode: string;
  enable_fingerprint_unification: boolean;
  enable_metadata_passthrough: boolean;
  enable_cch_signing: boolean;
  enable_claude_oauth_system_prompt_injection: boolean;
  claude_oauth_system_prompt: string;
  claude_oauth_system_prompt_blocks: string;
  enable_anthropic_cache_ttl_1h_injection: boolean;
  rewrite_message_cache_control: boolean;
  enable_client_dateline_normalization: boolean;
  antigravity_user_agent_version: string;
  openai_codex_user_agent: string;
  openai_codex_client_version: string;
  openai_codex_client_version_synced: string;
  openai_codex_version_auto_sync_enabled: boolean;
  claude_code_client_version: string;
  claude_code_client_version_synced: string;
  claude_code_version_auto_sync_enabled: boolean;
  // codex_cli_only 加固
  min_codex_version: string;
  max_codex_version: string;
  codex_cli_only_blacklist: string;
  codex_cli_only_whitelist: string;
  codex_cli_only_allow_app_server_clients: boolean;
  codex_cli_only_engine_fingerprint_signals: string;
  enable_openai_stream_rectifier: boolean;
  enable_openai_stream_response_header_rectifier: boolean;
  enable_openai_stream_first_token_rectifier: boolean;
  openai_stream_response_header_rectifier_timeouts: number[];
  openai_stream_first_token_rectifier_timeouts: number[];
  enable_openai_stream_rectifier_adaptive: boolean;
  openai_stream_rectifier_adaptive: OpenAIStreamRectifierAdaptiveSettings;
  openai_stream_rectifier_adaptive_status?: OpenAIStreamRectifierAdaptiveStatus;
  openai_excel_protocol_repair_enabled: boolean;
  openai_excel_tool_transport: OpenAIExcelToolTransport;
  openai_excel_json_raw_fields: OpenAIExcelJSONRawFields;
  openai_excel_tool_filter: OpenAIExcelToolFilter;
  openai_excel_fast_billing_enabled: boolean;
  openai_excel_fast_billing_models: string[];
  openai_excel_free_models: string[];
  openai_excel_paid_models: string[];
  openai_excel_context_compact_threshold: number;
  openai_excel_temp_unschedulable_rules: TempUnschedulableRule[];
  openai_excel_retry_intervals: number[];
  openai_excel_retry_status_codes: number[];
  openai_excel_retry_sse_error_codes: string[];
  openai_excel_blank_delta_threshold: number;
  openai_excel_blank_delta_action: "error" | "complete_tools";
  openai_intelligence_detection: OpenAIIntelligenceDetectionConfig;
  openai_usage_probe_method: "responses" | "wham" | string;
  openai_responses_developer_prefix_models: string[];
  openai_hide_group_name_in_errors: boolean;
  openai_model_router_block: OpenAIModelRouterBlockSettings;
  openai_free_model_ids: string[];
  openai_paid_model_ids: string[];
  openai_image_stream_keepalive_enabled: boolean;
  openai_image_stream_keepalive_interval_seconds: number;
  openai_login_image_request_cooldown_seconds: number;
  openai_scheduling_mode: 'default' | 'lru' | 'single_first' | 'load_balance' | 'subscription_priority';
  openai_subscription_priority_reset_enabled: boolean;
  openai_subscription_priority_expiry_enabled: boolean;
  openai_sticky_session_capacity_ratio: number;
  openai_sticky_session_ttl_seconds: number;
  openai_sticky_session_renewal_seconds: number;
  openai_chat_image_object_storage: OpenAIChatImageObjectStorageSettings;
  openai_web_backend_model_mapping?: OpenAIWebBackendModelMappingSettings;
  openai_web_backend_config?: OpenAIWebBackendConfig;
  openai_image_backend_model_mapping: OpenAIImageBackendModelMappingSettings;
  openai_image_backend_config: OpenAIImageBackendConfig;
  openai_image_responses_model_mapping: OpenAIImageResponsesModelMappingSettings;
  openai_warm_pool_enabled: boolean;
  openai_sticky_session_no_slot_action: "wait" | "switch_account" | "exceed_concurrency";
  openai_warm_pool_bucket_target_size: number;
  openai_warm_pool_bucket_refill_below: number;
  openai_warm_pool_bucket_sync_fill_min: number;
  openai_warm_pool_bucket_entry_ttl_seconds: number;
  openai_warm_pool_bucket_refill_cooldown_seconds: number;
  openai_warm_pool_bucket_refill_interval_seconds: number;
  openai_warm_pool_global_target_size: number;
  openai_warm_pool_global_refill_below: number;
  openai_warm_pool_global_entry_ttl_seconds: number;
  openai_warm_pool_global_refill_cooldown_seconds: number;
  openai_warm_pool_global_refill_interval_seconds: number;
  openai_warm_pool_network_error_pool_size: number;
  openai_warm_pool_network_error_entry_ttl_seconds: number;
  openai_warm_pool_probe_max_candidates: number;
  openai_warm_pool_probe_concurrency: number;
  openai_warm_pool_probe_timeout_seconds: number;
  openai_warm_pool_probe_failure_cooldown_seconds: number;
  openai_warm_pool_startup_group_ids: number[];
  openai_warm_pool_release_inactive_startup_groups: boolean;
  web_search_emulation_enabled?: boolean;

  // Payment configuration
  payment_enabled: boolean;
  risk_control_enabled: boolean;

  // Cyber session block
  cyber_policy_user_allowlist: string;
  cyber_session_block_enabled: boolean;
  cyber_session_block_ttl_seconds: number;

  payment_min_amount: number;
  payment_max_amount: number;
  payment_daily_limit: number;
  payment_order_timeout_minutes: number;
  payment_max_pending_orders: number;
  payment_enabled_types: string[];
  payment_balance_disabled: boolean;
  payment_balance_recharge_multiplier: number;
  payment_subscription_usd_to_cny_rate: number;
  payment_recharge_fee_rate: number;
  payment_recharge_bonus_tiers?: RechargeBonusTier[];
  payment_recharge_bonus_mode?: string;
  payment_recharge_bonus_notice?: string;
  payment_load_balance_strategy: string;
  payment_product_name_prefix: string;
  payment_product_name_suffix: string;
  payment_help_image_url: string;
  payment_help_text: string;
  payment_cancel_rate_limit_enabled: boolean;
  payment_cancel_rate_limit_max: number;
  payment_cancel_rate_limit_window: number;
  payment_cancel_rate_limit_unit: string;
  payment_cancel_rate_limit_window_mode: string;
  payment_alipay_force_qrcode?: boolean;
  payment_alipay_mobile_precreate_deep_link?: boolean;
  payment_visible_method_alipay_source?: string;
  payment_visible_method_wxpay_source?: string;
  payment_visible_method_alipay_enabled?: boolean;
  payment_visible_method_wxpay_enabled?: boolean;
  openai_low_upstream_rate_priority_enabled?: boolean;
  openai_oauth_scheduling_rate_multiplier?: number | null;
  openai_advanced_scheduler_enabled?: boolean;
  openai_advanced_scheduler_sticky_weighted_enabled?: boolean;
  openai_advanced_scheduler_subscription_priority_enabled?: boolean;
  openai_advanced_scheduler_lb_top_k?: string;
  openai_advanced_scheduler_weight_priority?: string;
  openai_advanced_scheduler_weight_load?: string;
  openai_advanced_scheduler_weight_queue?: string;
  openai_advanced_scheduler_weight_error_rate?: string;
  openai_advanced_scheduler_weight_ttft?: string;
  openai_advanced_scheduler_weight_reset?: string;
  openai_advanced_scheduler_weight_quota_headroom?: string;
  openai_advanced_scheduler_weight_upstream_cost?: string;
  openai_advanced_scheduler_weight_previous_response?: string;
  openai_advanced_scheduler_weight_session_sticky?: string;
  openai_advanced_scheduler_effective_lb_top_k?: string;
  openai_advanced_scheduler_effective_weight_priority?: string;
  openai_advanced_scheduler_effective_weight_load?: string;
  openai_advanced_scheduler_effective_weight_queue?: string;
  openai_advanced_scheduler_effective_weight_error_rate?: string;
  openai_advanced_scheduler_effective_weight_ttft?: string;
  openai_advanced_scheduler_effective_weight_reset?: string;
  openai_advanced_scheduler_effective_weight_quota_headroom?: string;
  openai_advanced_scheduler_effective_weight_upstream_cost?: string;
  openai_advanced_scheduler_effective_weight_previous_response?: string;
  openai_advanced_scheduler_effective_weight_session_sticky?: string;

  // 余额、订阅到期与账号限额通知
  balance_low_notify_enabled: boolean;
  balance_low_notify_threshold: number;
  balance_low_notify_recharge_url: string;
  subscription_expiry_notify_enabled: boolean;
  account_quota_notify_enabled: boolean;
  account_quota_notify_emails: NotifyEmailEntry[];

  // Channel Monitor feature switch
  channel_monitor_enabled: boolean;
  channel_monitor_mode?: 'v1' | 'v2';
  channel_monitor_default_interval_seconds: number;
  channel_monitor_hide_throughput?: boolean;
  channel_monitor_show_quota?: boolean;
  channel_monitor_hide_user_ranking?: boolean;

  // Available Channels feature switch
  available_channels_enabled: boolean;

  // Subscription feature switch (user sidebar "My Subscriptions" entry)
  subscription_enabled: boolean;

  // Model Plaza feature switches + description
  model_plaza_enabled: boolean;
  model_plaza_require_auth: boolean;
  model_plaza_description: string;
  plugin_management_enabled: boolean;

  // Affiliate (邀请返利) feature switch
  affiliate_enabled: boolean;

  // OpenAI fast/flex policy
  openai_fast_policy_settings?: OpenAIFastPolicySettings;

  // Allow user view error requests
  allow_user_view_error_requests: boolean;
}

export interface OpenAIIntelligenceAttachment {
  filename: string;
  mime_type: string;
  size: number;
  data_base64?: string;
  sha256?: string;
  redis_key?: string;
  availability?: "available" | "missing";
}

export type OpenAIIntelligenceMode = "observe" | "enable" | "disabled";

export interface OpenAIIntelligenceRule {
  model: string;
  mode?: OpenAIIntelligenceMode | "";
  expected_model_id?: string;
  question?: string;
  expected_answer?: string;
  attachments?: OpenAIIntelligenceAttachment[];
}

export interface OpenAIIntelligenceDegradedModelRule {
  request_models: string[];
  target_models: string[];
}

export interface OpenAIIntelligenceLinkedModelRule {
  id: string;
  request_models: string[];
  blocked_request_models: string[];
}

export interface OpenAIIntelligenceDetectionConfig {
  enabled: boolean;
  global_default_enabled?: boolean;
  bank_auto_update_enabled?: boolean;
  parallel_requests?: boolean;
  loose_mode?: boolean;
  match_pass_rate?: number;
  mismatch_pass_rate?: number;
  request_error_retry_count?: number;
  auto_max_accounts?: number;
  auto_max_tasks_per_account?: number;
  interval_minutes: number;
  trigger_mode?: 'interval' | 'condition';
  condition_rules?: import('@/types').IntelligenceConditionRule[];
  history_count: number;
  rules: OpenAIIntelligenceRule[];
  model_mappings?: Array<{ model: string; expected_model_id: string }>;
  degraded_model_rules?: OpenAIIntelligenceDegradedModelRule[];
  linked_model_rules?: OpenAIIntelligenceLinkedModelRule[];
  linked_model_rules_oauth_only?: boolean;
  engine: 'lm-detector';
  revision?: string;
}

export interface IntelligenceBankStatus {
  engine: 'lm-detector';
  metadata?: { built_at?: string; model_count?: number; [key: string]: unknown };
  configured: boolean;
  models: string[];
  hash: string;
  activation_revision: string;
  available: boolean;
  last_checked_at?: string | null;
  last_updated_at?: string | null;
  source: string;
  error?: string;
  error_code?: string;
  update_error?: string;
  update_error_code?: string;
  auto_update_enabled: boolean;
}

function requireIntelligenceBank(data: IntelligenceBankStatus): IntelligenceBankStatus {
  if (data.engine !== 'lm-detector') throw new Error('invalid_intelligence_engine');
  return data;
}

export async function getIntelligenceBank(): Promise<IntelligenceBankStatus> {
  const { data } = await apiClient.get<IntelligenceBankStatus>("/admin/openai/intelligence/bank");
  return requireIntelligenceBank(data);
}

export async function updateIntelligenceBank(): Promise<IntelligenceBankStatus> {
  const { data } = await apiClient.post<IntelligenceBankStatus>("/admin/openai/intelligence/bank");
  return requireIntelligenceBank(data);
}

export async function importIntelligenceBank(file: File): Promise<IntelligenceBankStatus> {
  const body = new FormData();
  body.append('file', file);
  const { data } = await apiClient.post<IntelligenceBankStatus>("/admin/openai/intelligence/bank/import", body, { headers: { "Content-Type": 'multipart/form-data' } });
  return requireIntelligenceBank(data);
}

export type OpenAIExcelToolFilterMode = "whitelist" | "blacklist" | "off";

export interface OpenAIExcelToolFilter {
  mode: OpenAIExcelToolFilterMode;
  names: string[];
}

export type OpenAIExcelToolProtocol = "raw" | "json" | "json_raw";

export interface OpenAIExcelJSONRawFieldGroups {
  code: string[];
  references: string[];
  extended_summary: string[];
}

export interface OpenAIExcelJSONRawFields extends OpenAIExcelJSONRawFieldGroups {
  methods: Record<string, OpenAIExcelJSONRawFieldGroups>;
}

export interface OpenAIExcelToolTransport {
  default: OpenAIExcelToolProtocol;
  models: Record<string, OpenAIExcelToolProtocol>;
}

export interface OpenAIModelRouterBlockSettings {
  enabled: boolean;
  rules: { request_model: string; response_model: string; cooldown_minutes: number }[];
}

export interface OpenAISiwcModelLists {
  openai_siwc_free_model_ids: string[];
  openai_siwc_paid_model_ids: string[];
}

export interface OpenAISettings extends Partial<OpenAISiwcModelLists> {
  openai_excel_capture_text_enabled: boolean;
  openai_excel_capture_image_enabled: boolean;
  /** Computed request-side Web image catalog, exposed only by GET. */
  readonly openai_web_image_model_ids?: string[];
  enable_openai_stream_rectifier: boolean;
  enable_openai_stream_response_header_rectifier: boolean;
  enable_openai_stream_first_token_rectifier: boolean;
  openai_stream_response_header_rectifier_timeouts: number[];
  openai_stream_first_token_rectifier_timeouts: number[];
  enable_openai_stream_rectifier_adaptive: boolean;
  openai_stream_rectifier_adaptive: OpenAIStreamRectifierAdaptiveSettings;
  openai_stream_rectifier_adaptive_status?: OpenAIStreamRectifierAdaptiveStatus;
  openai_excel_protocol_repair_enabled: boolean;
  openai_excel_tool_transport: OpenAIExcelToolTransport;
  openai_excel_json_raw_fields: OpenAIExcelJSONRawFields;
  openai_excel_tool_filter: OpenAIExcelToolFilter;
  openai_excel_fast_billing_enabled: boolean;
  openai_excel_fast_billing_models: string[];
  openai_excel_free_models: string[];
  openai_excel_paid_models: string[];
  openai_excel_context_compact_threshold: number;
  openai_excel_temp_unschedulable_rules: TempUnschedulableRule[];
  openai_excel_retry_intervals: number[];
  openai_excel_retry_status_codes: number[];
  openai_excel_retry_sse_error_codes: string[];
  openai_excel_blank_delta_threshold: number;
  openai_excel_blank_delta_action: "error" | "complete_tools";
  openai_intelligence_detection: OpenAIIntelligenceDetectionConfig;
  openai_usage_probe_method: "responses" | "wham" | string;
  openai_responses_developer_prefix_models: string[];
  openai_hide_group_name_in_errors: boolean;
  openai_model_router_block: OpenAIModelRouterBlockSettings;
  openai_free_model_ids: string[];
  openai_paid_model_ids: string[];
  openai_image_stream_keepalive_enabled: boolean;
  openai_image_stream_keepalive_interval_seconds: number;
  openai_login_image_request_cooldown_seconds: number;
  openai_scheduling_mode: 'default' | 'lru' | 'single_first' | 'load_balance' | 'subscription_priority';
  openai_subscription_priority_reset_enabled: boolean;
  openai_subscription_priority_expiry_enabled: boolean;
  openai_sticky_session_capacity_ratio: number;
  openai_sticky_session_ttl_seconds: number;
  openai_sticky_session_renewal_seconds: number;
  openai_chat_image_object_storage: OpenAIChatImageObjectStorageSettings;
  openai_web_backend_model_mapping?: OpenAIWebBackendModelMappingSettings;
  openai_web_backend_config?: OpenAIWebBackendConfig;
  openai_image_backend_model_mapping: OpenAIImageBackendModelMappingSettings;
  openai_image_backend_config: OpenAIImageBackendConfig;
  openai_image_responses_model_mapping: OpenAIImageResponsesModelMappingSettings;
  openai_warm_pool_enabled: boolean;
  openai_sticky_session_no_slot_action: "wait" | "switch_account" | "exceed_concurrency";
  openai_warm_pool_bucket_target_size: number;
  openai_warm_pool_bucket_refill_below: number;
  openai_warm_pool_bucket_sync_fill_min: number;
  openai_warm_pool_bucket_entry_ttl_seconds: number;
  openai_warm_pool_bucket_refill_cooldown_seconds: number;
  openai_warm_pool_bucket_refill_interval_seconds: number;
  openai_warm_pool_global_target_size: number;
  openai_warm_pool_global_refill_below: number;
  openai_warm_pool_global_entry_ttl_seconds: number;
  openai_warm_pool_global_refill_cooldown_seconds: number;
  openai_warm_pool_global_refill_interval_seconds: number;
  openai_warm_pool_network_error_pool_size: number;
  openai_warm_pool_network_error_entry_ttl_seconds: number;
  openai_warm_pool_probe_max_candidates: number;
  openai_warm_pool_probe_concurrency: number;
  openai_warm_pool_probe_timeout_seconds: number;
  openai_warm_pool_probe_failure_cooldown_seconds: number;
  openai_warm_pool_startup_group_ids: number[];
  openai_warm_pool_release_inactive_startup_groups: boolean;
}

export type UpdateOpenAISettingsRequest = Partial<Omit<OpenAISettings, 'openai_web_image_model_ids' | 'openai_excel_tool_transport' | 'openai_excel_json_raw_fields' | 'openai_excel_tool_filter'>> & {
  openai_excel_tool_transport?: OpenAIExcelToolTransport | null;
  openai_excel_json_raw_fields?: OpenAIExcelJSONRawFields | null;
  openai_excel_tool_filter?: OpenAIExcelToolFilter | null;
};

export type OpenAIModelListTier = "free" | "paid";

export interface OpenAIModelListAccountCandidate {
  id: number;
  name: string;
  email: string;
  plan_type: string;
  type: string;
  status: string;
}

export interface OpenAIModelListAccountsParams {
  tier: OpenAIModelListTier;
  q?: string;
}

export interface SyncOpenAIModelListRequest {
  tier: OpenAIModelListTier;
  account_id: number;
}

export interface UpdateSettingsRequest {
  openai_excel_tool_filter?: OpenAIExcelToolFilter | null;
  openai_excel_protocol_repair_enabled?: boolean;
  openai_excel_tool_transport?: OpenAIExcelToolTransport | null;
  openai_excel_json_raw_fields?: OpenAIExcelJSONRawFields | null;
  openai_excel_temp_unschedulable_rules?: TempUnschedulableRule[];
  frontend_access_verification_enabled?: boolean;
  registration_enabled?: boolean;
  email_verify_enabled?: boolean;
  registration_email_suffix_whitelist?: string[];
  registration_email_domain_quota_enabled?: boolean;
  promo_code_enabled?: boolean;
  password_reset_enabled?: boolean;
  frontend_url?: string;
  invitation_code_enabled?: boolean;
  totp_enabled?: boolean; // TOTP 双因素认证
  passkey_enabled?: boolean;
  session_binding_enabled?: boolean; // 会话 IP/UA 绑定
  step_up_enabled?: boolean; // 敏感操作 step-up 2FA
  audit_log_retention_days?: number; // 审计日志保留天数
  login_agreement_enabled?: boolean;
  login_agreement_mode?: "modal" | "checkbox" | string;
  login_agreement_updated_at?: string;
  login_agreement_documents?: LoginAgreementDocument[];
  default_balance?: number;
  affiliate_rebate_rate?: number;
  affiliate_rebate_freeze_hours?: number;
  affiliate_rebate_duration_days?: number;
  affiliate_rebate_per_invitee_cap?: number;
  affiliate_admin_recharge_enabled?: boolean;
  default_concurrency?: number;
  default_user_rpm_limit?: number;
  default_subscriptions?: DefaultSubscriptionSetting[];
  auth_source_default_email_balance?: number;
  auth_source_default_email_concurrency?: number;
  auth_source_default_email_subscriptions?: DefaultSubscriptionSetting[];
  auth_source_default_email_grant_on_signup?: boolean;
  auth_source_default_email_grant_on_first_bind?: boolean;
  auth_source_default_linuxdo_balance?: number;
  auth_source_default_linuxdo_concurrency?: number;
  auth_source_default_linuxdo_subscriptions?: DefaultSubscriptionSetting[];
  auth_source_default_linuxdo_grant_on_signup?: boolean;
  auth_source_default_linuxdo_grant_on_first_bind?: boolean;
  auth_source_default_oidc_balance?: number;
  auth_source_default_oidc_concurrency?: number;
  auth_source_default_oidc_subscriptions?: DefaultSubscriptionSetting[];
  auth_source_default_oidc_grant_on_signup?: boolean;
  auth_source_default_oidc_grant_on_first_bind?: boolean;
  auth_source_default_wechat_balance?: number;
  auth_source_default_wechat_concurrency?: number;
  auth_source_default_wechat_subscriptions?: DefaultSubscriptionSetting[];
  auth_source_default_wechat_grant_on_signup?: boolean;
  auth_source_default_wechat_grant_on_first_bind?: boolean;
  auth_source_default_dingtalk_balance?: number;
  auth_source_default_dingtalk_concurrency?: number;
  auth_source_default_dingtalk_subscriptions?: DefaultSubscriptionSetting[];
  auth_source_default_dingtalk_grant_on_signup?: boolean;
  auth_source_default_dingtalk_grant_on_first_bind?: boolean;
  auth_source_default_github_balance?: number;
  auth_source_default_github_concurrency?: number;
  auth_source_default_github_subscriptions?: DefaultSubscriptionSetting[];
  auth_source_default_github_grant_on_signup?: boolean;
  auth_source_default_github_grant_on_first_bind?: boolean;
  auth_source_default_google_balance?: number;
  auth_source_default_google_concurrency?: number;
  auth_source_default_google_subscriptions?: DefaultSubscriptionSetting[];
  auth_source_default_google_grant_on_signup?: boolean;
  auth_source_default_google_grant_on_first_bind?: boolean;
  force_email_on_third_party_signup?: boolean;
  // ── 平台限额（嵌套 JSON，系统层 + 7 auth-source 层）────────────────────────────────
  default_platform_quotas?: DefaultPlatformQuotasMap;
  auth_source_default_email_platform_quotas?: DefaultPlatformQuotasMap;
  auth_source_default_linuxdo_platform_quotas?: DefaultPlatformQuotasMap;
  auth_source_default_oidc_platform_quotas?: DefaultPlatformQuotasMap;
  auth_source_default_wechat_platform_quotas?: DefaultPlatformQuotasMap;
  auth_source_default_github_platform_quotas?: DefaultPlatformQuotasMap;
  auth_source_default_google_platform_quotas?: DefaultPlatformQuotasMap;
  auth_source_default_dingtalk_platform_quotas?: DefaultPlatformQuotasMap;
  site_name?: string;
  site_logo?: string;
  site_subtitle?: string;
  api_base_url?: string;
  contact_info?: string;
  doc_url?: string;
  home_content?: string;
  compact_home_enabled?: boolean;
  hide_ccs_import_button?: boolean;
  purchase_subscription_enabled?: boolean;
  purchase_subscription_url?: string;
  table_default_page_size?: number;
  table_page_size_options?: number[];
  backend_mode_enabled?: boolean;
  custom_menu_items?: CustomMenuItem[];
  custom_endpoints?: CustomEndpoint[];
  smtp_host?: string;
  smtp_port?: number;
  smtp_username?: string;
  smtp_password?: string;
  smtp_from_email?: string;
  smtp_from_name?: string;
  smtp_use_tls?: boolean;
  turnstile_enabled?: boolean;
  turnstile_site_key?: string;
  turnstile_secret_key?: string;
  tencent_captcha_enabled?: boolean;
  tencent_captcha_app_id?: string;
  tencent_captcha_app_secret_key?: string;
  tencent_captcha_cloud_secret_id?: string;
  tencent_captcha_cloud_secret_key?: string;
  tencent_captcha_region?: string;
  aliyun_captcha_enabled?: boolean;
  aliyun_captcha_access_key_id?: string;
  aliyun_captcha_access_key_secret?: string;
  aliyun_captcha_scene_id?: string;
  aliyun_captcha_prefix?: string;
  aliyun_captcha_region?: string;
  api_key_acl_trust_forwarded_ip?: boolean;
  forwarded_client_ip_headers?: string[];
  geetest_enabled?: boolean;
  geetest_captcha_id?: string;
  geetest_captcha_key?: string;
  geetest_popup_on_submit?: boolean;
  linuxdo_connect_enabled?: boolean;
  linuxdo_connect_client_id?: string;
  linuxdo_connect_client_secret?: string;
  linuxdo_connect_redirect_url?: string;
  dingtalk_connect_enabled?: boolean;
  dingtalk_connect_client_id?: string;
  dingtalk_connect_client_secret?: string;
  dingtalk_connect_redirect_url?: string;
  dingtalk_connect_corp_restriction_policy?: string;
  dingtalk_connect_internal_corp_id?: string;
  dingtalk_connect_bypass_registration?: boolean;
  dingtalk_connect_sync_corp_email?: boolean;
  dingtalk_connect_sync_display_name?: boolean;
  dingtalk_connect_sync_dept?: boolean;
  dingtalk_connect_sync_corp_email_attr_key?: string;
  dingtalk_connect_sync_display_name_attr_key?: string;
  dingtalk_connect_sync_dept_attr_key?: string;
  dingtalk_connect_sync_corp_email_attr_name?: string;
  dingtalk_connect_sync_display_name_attr_name?: string;
  dingtalk_connect_sync_dept_attr_name?: string;
  wechat_connect_enabled?: boolean;
  wechat_connect_app_id?: string;
  wechat_connect_app_secret?: string;
  wechat_connect_open_app_id?: string;
  wechat_connect_open_app_secret?: string;
  wechat_connect_mp_app_id?: string;
  wechat_connect_mp_app_secret?: string;
  wechat_connect_mobile_app_id?: string;
  wechat_connect_mobile_app_secret?: string;
  wechat_connect_open_enabled?: boolean;
  wechat_connect_mp_enabled?: boolean;
  wechat_connect_mobile_enabled?: boolean;
  wechat_connect_mode?: string;
  wechat_connect_scopes?: string;
  wechat_connect_redirect_url?: string;
  wechat_connect_frontend_redirect_url?: string;
  oidc_connect_enabled?: boolean;
  oidc_connect_provider_name?: string;
  oidc_connect_client_id?: string;
  oidc_connect_client_secret?: string;
  oidc_connect_issuer_url?: string;
  oidc_connect_discovery_url?: string;
  oidc_connect_authorize_url?: string;
  oidc_connect_token_url?: string;
  oidc_connect_userinfo_url?: string;
  oidc_connect_jwks_url?: string;
  oidc_connect_scopes?: string;
  oidc_connect_redirect_url?: string;
  oidc_connect_frontend_redirect_url?: string;
  oidc_connect_token_auth_method?: string;
  oidc_connect_use_pkce?: boolean;
  oidc_connect_validate_id_token?: boolean;
  oidc_connect_allowed_signing_algs?: string;
  oidc_connect_clock_skew_seconds?: number;
  oidc_connect_require_email_verified?: boolean;
  oidc_connect_userinfo_email_path?: string;
  oidc_connect_userinfo_id_path?: string;
  oidc_connect_userinfo_username_path?: string;
  github_oauth_enabled?: boolean;
  github_oauth_client_id?: string;
  github_oauth_client_secret?: string;
  github_oauth_redirect_url?: string;
  github_oauth_frontend_redirect_url?: string;
  google_oauth_enabled?: boolean;
  google_oauth_client_id?: string;
  google_oauth_client_secret?: string;
  google_oauth_redirect_url?: string;
  google_oauth_frontend_redirect_url?: string;
  enable_model_fallback?: boolean;
  fallback_model_anthropic?: string;
  fallback_model_openai?: string;
  fallback_model_gemini?: string;
  fallback_model_antigravity?: string;
  grok_default_text_model?: string;
  grok_cross_client_model_map_enabled?: boolean;
  grok_default_base_url_mode?: string;
  account_scheduling_thresholds?: AccountSchedulingThresholdsMap;
  enable_identity_patch?: boolean;
  identity_patch_prompt?: string;
  ops_monitoring_enabled?: boolean;
  ops_realtime_monitoring_enabled?: boolean;
  ops_query_mode_default?: "auto" | "raw" | "preagg" | string;
  ops_metrics_interval_seconds?: number;
  min_claude_code_version?: string;
  max_claude_code_version?: string;
  allow_ungrouped_key_scheduling?: boolean;
  connection_pool_group_sharing_enabled?: boolean;
  openai_ttft_mode?: string;
  enable_fingerprint_unification?: boolean;
  enable_metadata_passthrough?: boolean;
  enable_cch_signing?: boolean;
  enable_claude_oauth_system_prompt_injection?: boolean;
  claude_oauth_system_prompt?: string;
  claude_oauth_system_prompt_blocks?: string;
  enable_anthropic_cache_ttl_1h_injection?: boolean;
  rewrite_message_cache_control?: boolean;
  enable_client_dateline_normalization?: boolean;
  antigravity_user_agent_version?: string;
  openai_codex_user_agent?: string;
  openai_codex_client_version?: string;
  openai_codex_version_auto_sync_enabled?: boolean;
  claude_code_client_version?: string;
  claude_code_client_version_synced?: string;
  claude_code_version_auto_sync_enabled?: boolean;
  // codex_cli_only 加固
  min_codex_version?: string;
  max_codex_version?: string;
  codex_cli_only_blacklist?: string;
  codex_cli_only_whitelist?: string;
  codex_cli_only_allow_app_server_clients?: boolean;
  codex_cli_only_engine_fingerprint_signals?: string;
  // Payment configuration
  payment_enabled?: boolean;
  risk_control_enabled?: boolean;

  // Cyber session block
  cyber_policy_user_allowlist?: string;
  cyber_session_block_enabled?: boolean;
  cyber_session_block_ttl_seconds?: number;

  payment_min_amount?: number;
  payment_max_amount?: number;
  payment_daily_limit?: number;
  payment_order_timeout_minutes?: number;
  payment_max_pending_orders?: number;
  payment_enabled_types?: string[];
  payment_balance_disabled?: boolean;
  payment_balance_recharge_multiplier?: number;
  payment_subscription_usd_to_cny_rate?: number;
  payment_recharge_fee_rate?: number;
  payment_recharge_bonus_tiers?: RechargeBonusTier[];
  payment_recharge_bonus_mode?: string;
  payment_recharge_bonus_notice?: string;
  payment_load_balance_strategy?: string;
  payment_product_name_prefix?: string;
  payment_product_name_suffix?: string;
  payment_help_image_url?: string;
  payment_help_text?: string;
  payment_cancel_rate_limit_enabled?: boolean;
  payment_cancel_rate_limit_max?: number;
  payment_cancel_rate_limit_window?: number;
  payment_cancel_rate_limit_unit?: string;
  payment_cancel_rate_limit_window_mode?: string;
  payment_alipay_force_qrcode?: boolean;
  payment_alipay_mobile_precreate_deep_link?: boolean;
  payment_visible_method_alipay_source?: string;
  payment_visible_method_wxpay_source?: string;
  payment_visible_method_alipay_enabled?: boolean;
  payment_visible_method_wxpay_enabled?: boolean;
  openai_low_upstream_rate_priority_enabled?: boolean;
  openai_oauth_scheduling_rate_multiplier?: number | null;
  openai_advanced_scheduler_enabled?: boolean;
  openai_advanced_scheduler_sticky_weighted_enabled?: boolean;
  openai_advanced_scheduler_subscription_priority_enabled?: boolean;
  openai_advanced_scheduler_lb_top_k?: string;
  openai_advanced_scheduler_weight_priority?: string;
  openai_advanced_scheduler_weight_load?: string;
  openai_advanced_scheduler_weight_queue?: string;
  openai_advanced_scheduler_weight_error_rate?: string;
  openai_advanced_scheduler_weight_ttft?: string;
  openai_advanced_scheduler_weight_reset?: string;
  openai_advanced_scheduler_weight_quota_headroom?: string;
  openai_advanced_scheduler_weight_upstream_cost?: string;
  openai_advanced_scheduler_weight_previous_response?: string;
  openai_advanced_scheduler_weight_session_sticky?: string;
  // 余额、订阅到期与账号限额通知
  balance_low_notify_enabled?: boolean;
  balance_low_notify_threshold?: number;
  balance_low_notify_recharge_url?: string;
  subscription_expiry_notify_enabled?: boolean;
  account_quota_notify_enabled?: boolean;
  account_quota_notify_emails?: NotifyEmailEntry[];

  // Channel Monitor feature switch
  channel_monitor_enabled?: boolean;
  channel_monitor_mode?: 'v1' | 'v2';
  channel_monitor_default_interval_seconds?: number;
  channel_monitor_hide_throughput?: boolean;
  channel_monitor_show_quota?: boolean;
  channel_monitor_hide_user_ranking?: boolean;

  // Available Channels feature switch
  available_channels_enabled?: boolean;

  // Subscription feature switch
  subscription_enabled?: boolean;

  // Model Plaza feature switches + description
  model_plaza_enabled?: boolean;
  model_plaza_require_auth?: boolean;
  model_plaza_description?: string;
  plugin_management_enabled?: boolean;

  // Affiliate (邀请返利) feature switch
  affiliate_enabled?: boolean;

  // OpenAI fast/flex policy
  openai_fast_policy_settings?: OpenAIFastPolicySettings;

  allow_user_view_error_requests?: boolean;
}

/**
 * Get all system settings
 * @returns System settings
 */
export async function getSettings(): Promise<SystemSettings> {
  const { data } = await apiClient.get<SystemSettings>("/admin/settings");
  return data;
}

/**
 * Update system settings
 * @param settings - Partial settings to update
 * @returns Updated settings
 */
export async function updateSettings(
  settings: UpdateSettingsRequest,
): Promise<SystemSettings> {
  const { data } = await apiClient.put<SystemSettings>(
    "/admin/settings",
    settings,
  );
  return data;
}

export interface AntigravityHiddenQuotaWindow {
  group_key: string;
  window: string;
}

export type GoogleModelListSource = "recommended" | "all";

export interface GoogleModelCatalog {
  recommended: string[] | null;
  all: string[];
  source: GoogleModelListSource | null;
}

export interface AntigravityQuotaTagPrefix extends AntigravityHiddenQuotaWindow {
  tag_prefix: string;
}

export interface AntigravityQuotaBucketCatalogEntry extends AntigravityHiddenQuotaWindow {
  group_name: string;
  group_description: string;
  bucket_ids: string[];
}

export interface GoogleSettings {
  antigravity_model_ids: string[];
  antigravity_free_model_ids: string[] | null;
  antigravity_paid_model_ids: string[] | null;
  antigravity_free_model_catalog: GoogleModelCatalog | null;
  antigravity_paid_model_catalog: GoogleModelCatalog | null;
  antigravity_hidden_quota_windows: AntigravityHiddenQuotaWindow[];
  antigravity_quota_tag_prefixes: AntigravityQuotaTagPrefix[];
  antigravity_quota_bucket_catalog: AntigravityQuotaBucketCatalogEntry[];
}

export type GoogleSettingsUpdate = Partial<Omit<GoogleSettings, "antigravity_free_model_catalog" | "antigravity_paid_model_catalog">> & {
  antigravity_free_model_source?: GoogleModelListSource;
  antigravity_paid_model_source?: GoogleModelListSource;
};
export type GoogleModelListTier = "free" | "paid";

export interface GoogleModelListSyncResult extends GoogleSettings {
  model_sync_warnings?: Array<{ code: string; count?: number }>;
}

export interface GoogleModelListAccount {
  id: number;
  name: string;
  email: string;
  plan_type: string;
  type: string;
  status: string;
}

const googleIdentifierInvalidCharacters = /[\p{Cc}\uFEFF]/u;

export function normalizeAntigravityModelIds(values: readonly string[], allowEmpty = false): string[] {
  const models: string[] = [];
  for (const raw of values) {
    if (typeof raw !== "string" || googleIdentifierInvalidCharacters.test(raw)) {
      throw new Error("Invalid Antigravity model ID");
    }
    const model = raw.trim();
    if (!model) continue;
    if (/[\s*]/u.test(model)) throw new Error("Invalid Antigravity model ID");
    if (!models.includes(model)) models.push(model);
  }
  if (!allowEmpty && models.length === 0) throw new Error("Antigravity model catalog must not be empty");
  return models;
}

export function formatAntigravityModelIdsText(models: readonly string[]): string {
  return models.map((model) => /[,"\\]/u.test(model) ? JSON.stringify(model) : model).join("\n");
}

export function parseAntigravityModelIdsText(text: string, allowEmpty = false): string[] {
  const values: string[] = [];
  let token = "";
  let quoted = false;
  let escaped = false;
  const append = () => {
    if (googleIdentifierInvalidCharacters.test(token)) throw new Error("Invalid Antigravity model ID");
    const value = token.trim();
    values.push(value.startsWith('"') ? JSON.parse(value) : value);
    token = "";
  };
  for (const character of text) {
    if (quoted) {
      token += character;
      if (escaped) escaped = false;
      else if (character === "\\") escaped = true;
      else if (character === '"') quoted = false;
    } else if (character === "," || character === "\n" || character === "\r") {
      append();
    } else {
      if (character === '"' && token.trim() === "") quoted = true;
      token += character;
    }
  }
  if (quoted) throw new Error("Unclosed quoted Antigravity model ID");
  append();
  return normalizeAntigravityModelIds(values, allowEmpty);
}

export function normalizeAntigravityQuotaIdentifier(raw: string): string {
  if (typeof raw !== "string" || googleIdentifierInvalidCharacters.test(raw)) {
    throw new Error("Invalid Antigravity quota identifier");
  }
  const identifier = raw.trim().toLowerCase();
  if (!identifier) {
    throw new Error("Invalid Antigravity quota identifier");
  }
  return identifier;
}

export function normalizeAntigravityQuotaTagPrefix(raw: string): string {
  if (typeof raw !== "string" || /[\p{Cc}\p{Zl}\p{Zp}\uFEFF]/u.test(raw)) {
    throw new Error("Invalid Antigravity quota tag prefix");
  }
  const prefix = raw.trim();
  if ([...prefix].length > 12) throw new Error("Antigravity quota tag prefix is too long");
  return prefix;
}

function parseGoogleModelCatalog(value: unknown): GoogleModelCatalog | null {
  if (value == null) return null;
  if (typeof value !== "object") throw new Error("Invalid Google model catalog");
  const data = value as Record<string, unknown>;
  if (!Array.isArray(data.all) || (data.recommended != null && !Array.isArray(data.recommended)) ||
      (data.source != null && data.source !== "recommended" && data.source !== "all")) {
    throw new Error("Invalid Google model catalog");
  }
  return {
    recommended: data.recommended == null ? null : normalizeAntigravityModelIds(data.recommended as string[], true),
    all: normalizeAntigravityModelIds(data.all, true),
    source: data.source as GoogleModelListSource | null ?? null,
  };
}

function parseGoogleSettingsResponse(value: unknown): GoogleSettings {
  if (!value || typeof value !== "object") throw new Error("Invalid Google settings response");
  const data = value as Record<string, unknown>;
  if (!Array.isArray(data.antigravity_model_ids) || !Array.isArray(data.antigravity_hidden_quota_windows)) {
    throw new Error("Invalid Google settings response");
  }
  const models = normalizeAntigravityModelIds(data.antigravity_model_ids);
  const hidden = data.antigravity_hidden_quota_windows.map((entry: unknown) => {
    if (!entry || typeof entry !== "object") throw new Error("Invalid Google settings response");
    const row = entry as Record<string, unknown>;
    if (typeof row.group_key !== "string" || typeof row.window !== "string") {
      throw new Error("Invalid Google settings response");
    }
    return {
      group_key: normalizeAntigravityQuotaIdentifier(row.group_key),
      window: normalizeAntigravityQuotaIdentifier(row.window),
    };
  });
  const tierModels = (key: string): string[] | null => {
    if (data[key] == null) return null;
    if (!Array.isArray(data[key])) throw new Error("Invalid Google settings response");
    return normalizeAntigravityModelIds(data[key], true);
  };
  const rawCatalog = data.antigravity_quota_bucket_catalog ?? [];
  if (!Array.isArray(rawCatalog)) throw new Error("Invalid Google quota bucket catalog");
  const quotaCatalog = rawCatalog.map((entry: unknown): AntigravityQuotaBucketCatalogEntry => {
    if (!entry || typeof entry !== "object") throw new Error("Invalid Google quota bucket catalog entry");
    const row = entry as Record<string, unknown>;
    if (typeof row.group_key !== "string" || typeof row.window !== "string" || typeof row.group_name !== "string" ||
        (row.group_description != null && typeof row.group_description !== "string") || !Array.isArray(row.bucket_ids)) {
      throw new Error("Invalid Google quota bucket catalog entry");
    }
    const bucketIDs = row.bucket_ids.map((id: unknown) => {
      if (typeof id !== "string" || !id.trim()) throw new Error("Invalid Google quota bucket ID");
      return id.trim();
    });
    return {
      group_key: normalizeAntigravityQuotaIdentifier(row.group_key),
      window: normalizeAntigravityQuotaIdentifier(row.window),
      group_name: row.group_name.trim(),
      group_description: row.group_description as string | undefined ?? "",
      bucket_ids: [...new Set(bucketIDs)],
    };
  });
  const rawPrefixes = data.antigravity_quota_tag_prefixes ?? [];
  if (!Array.isArray(rawPrefixes)) throw new Error("Invalid Google quota tag prefixes");
  const prefixes = rawPrefixes.map((entry: unknown): AntigravityQuotaTagPrefix => {
    if (!entry || typeof entry !== "object") throw new Error("Invalid Google quota tag prefix");
    const row = entry as Record<string, unknown>;
    if (typeof row.group_key !== "string" || typeof row.window !== "string" || typeof row.tag_prefix !== "string") {
      throw new Error("Invalid Google quota tag prefix");
    }
    return {
      group_key: normalizeAntigravityQuotaIdentifier(row.group_key),
      window: normalizeAntigravityQuotaIdentifier(row.window),
      tag_prefix: normalizeAntigravityQuotaTagPrefix(row.tag_prefix),
    };
  }).filter((row) => row.tag_prefix !== "");
  return {
    antigravity_model_ids: models,
    antigravity_free_model_ids: tierModels("antigravity_free_model_ids"),
    antigravity_paid_model_ids: tierModels("antigravity_paid_model_ids"),
    antigravity_free_model_catalog: parseGoogleModelCatalog(data.antigravity_free_model_catalog),
    antigravity_paid_model_catalog: parseGoogleModelCatalog(data.antigravity_paid_model_catalog),
    antigravity_hidden_quota_windows: hidden,
    antigravity_quota_tag_prefixes: prefixes,
    antigravity_quota_bucket_catalog: quotaCatalog,
  };
}

export async function getGoogleModelListAccounts(params: { tier?: GoogleModelListTier; q?: string } = {}): Promise<GoogleModelListAccount[]> {
  const { data } = await apiClient.get<GoogleModelListAccount[]>("/admin/settings/google/model-lists/accounts", { params });
  return data;
}

export async function syncGoogleModelList(params: { tier: GoogleModelListTier; account_id: number }): Promise<GoogleModelListSyncResult> {
  const { data } = await apiClient.post<unknown>("/admin/settings/google/model-lists/sync", params);
  const settings = parseGoogleSettingsResponse(data);
  const warnings = (data as Record<string, unknown>).model_sync_warnings;
  if (warnings == null) return settings;
  if (!Array.isArray(warnings)) throw new Error("Invalid Google model sync warnings");
  return { ...settings, model_sync_warnings: warnings.map((entry: unknown) => {
    if (!entry || typeof entry !== "object" || typeof (entry as Record<string, unknown>).code !== "string") {
      throw new Error("Invalid Google model sync warning");
    }
    const warning = entry as { code: string; count?: number };
    return { code: warning.code, ...(Number.isSafeInteger(warning.count) && warning.count! >= 0 ? { count: warning.count } : {}) };
  }) };
}

export interface GoogleQuotaBucket {
  group_key: string;
  window: string;
  bucket_id: string;
  display_name: string;
  group_name: string;
  group_description: string;
  mappable: boolean;
  warning?: string;
}

export async function fetchGoogleQuotaBuckets(params: { account_id: number }): Promise<{ buckets: GoogleQuotaBucket[] }> {
  const { data } = await apiClient.post<{ buckets: GoogleQuotaBucket[] }>("/admin/settings/google/quota-buckets/fetch", params);
  return data;
}

export async function getGoogleSettings(): Promise<GoogleSettings> {
  const { data } = await apiClient.get<unknown>("/admin/settings/google");
  return parseGoogleSettingsResponse(data);
}

export async function updateGoogleSettings(settings: GoogleSettingsUpdate): Promise<GoogleSettings> {
  const { data } = await apiClient.put<unknown>("/admin/settings/google", settings);
  return parseGoogleSettingsResponse(data);
}

export async function getOpenAISettings(): Promise<OpenAISettings> {
  const { data } = await apiClient.get<OpenAISettings>("/admin/settings/openai");
  return data;
}

export async function getOpenAIStreamRectifierAdaptiveStatus(): Promise<OpenAIStreamRectifierAdaptiveStatus> {
  const { data } = await apiClient.get<OpenAIStreamRectifierAdaptiveStatus>(
    "/admin/settings/openai/stream-rectifier/adaptive-status",
  );
  return data;
}

export async function getOpenAIStreamRectifierAdaptiveModelStatuses(params?: {
  model?: string | string[];
  limit?: number;
}): Promise<OpenAIStreamRectifierModelAdaptiveStatusListResponse> {
  const query: Record<string, string | number> = {};
  if (params?.model !== undefined) {
    const models = Array.isArray(params.model) ? params.model : [params.model];
    const value = models.map((model) => String(model).trim()).filter(Boolean).join(",");
    if (value) query.model = value;
  }
  if (params?.limit !== undefined) {
    query.limit = params.limit;
  }
  const { data } = await apiClient.get<OpenAIStreamRectifierModelAdaptiveStatusListResponse>(
    "/admin/settings/openai/stream-rectifier/adaptive-model-statuses",
    Object.keys(query).length > 0 ? { params: query } : undefined,
  );
  return data;
}

export async function updateOpenAISettings(
  settings: UpdateOpenAISettingsRequest,
): Promise<OpenAISettings> {
  const { data } = await apiClient.put<OpenAISettings>(
    "/admin/settings/openai",
    settings,
  );
  return data;
}

export async function getOpenAIModelListAccounts(
  params: OpenAIModelListAccountsParams,
): Promise<OpenAIModelListAccountCandidate[]> {
  const { data } = await apiClient.get<OpenAIModelListAccountCandidate[]>(
    "/admin/settings/openai/model-lists/accounts",
    { params: { tier: params.tier, q: params.q ?? "" } },
  );
  return data;
}

export interface OpenAIModelListSyncResult {
  tier: OpenAIModelListTier;
  models: string[];
}

export async function getOpenAISiwcModelListAccounts(
  params: OpenAIModelListAccountsParams,
): Promise<OpenAIModelListAccountCandidate[]> {
  const { data } = await apiClient.get<OpenAIModelListAccountCandidate[]>(
    "/admin/settings/openai/siwc/model-lists/accounts",
    { params: { tier: params.tier, q: params.q ?? "" } },
  );
  return data;
}

export async function syncOpenAISiwcModelList(
  payload: SyncOpenAIModelListRequest,
): Promise<OpenAIModelListSyncResult> {
  const { data } = await apiClient.post<OpenAIModelListSyncResult>(
    "/admin/settings/openai/siwc/model-lists/sync",
    payload,
  );
  return data;
}

export async function getOpenAIExcelModelListAccounts(
  params: OpenAIModelListAccountsParams,
): Promise<OpenAIModelListAccountCandidate[]> {
  const { data } = await apiClient.get<OpenAIModelListAccountCandidate[]>(
    "/admin/settings/openai/excel/model-lists/accounts",
    { params: { tier: params.tier, q: params.q ?? "" } },
  );
  return data;
}

export async function syncOpenAIExcelModelList(
  payload: SyncOpenAIModelListRequest,
): Promise<OpenAIModelListSyncResult> {
  const { data } = await apiClient.post<OpenAIModelListSyncResult>(
    "/admin/settings/openai/excel/model-lists/sync",
    payload,
  );
  return data;
}

export async function syncOpenAIModelList(
  payload: SyncOpenAIModelListRequest,
): Promise<OpenAISettings> {
  const { data } = await apiClient.post<OpenAISettings>(
    "/admin/settings/openai/model-lists/sync",
    payload,
  );
  return data;
}

export async function testOpenAIChatImageObjectStorage(
  config: OpenAIChatImageObjectStorageSettings,
): Promise<{ ok: boolean; message: string }> {
  const { data } = await apiClient.post<{ ok: boolean; message: string }>(
    "/admin/settings/openai/chat-image-object-storage/test",
    config,
  );
  return data;
}

/**
 * Test SMTP connection request
 */
export interface TestSmtpRequest {
  smtp_host: string;
  smtp_port: number;
  smtp_username: string;
  smtp_password: string;
  smtp_use_tls: boolean;
}

/**
 * Test SMTP connection with provided config
 * @param config - SMTP configuration to test
 * @returns Test result message
 */
export async function testSmtpConnection(
  config: TestSmtpRequest,
): Promise<{ message: string }> {
  const { data } = await apiClient.post<{ message: string }>(
    "/admin/settings/test-smtp",
    config,
  );
  return data;
}

/**
 * Send test email request
 */
export interface SendTestEmailRequest {
  email: string;
  smtp_host: string;
  smtp_port: number;
  smtp_username: string;
  smtp_password: string;
  smtp_from_email: string;
  smtp_from_name: string;
  smtp_use_tls: boolean;
}

/**
 * Send test email with provided SMTP config
 * @param request - Email address and SMTP config
 * @returns Test result message
 */
export async function sendTestEmail(
  request: SendTestEmailRequest,
): Promise<{ message: string }> {
  const { data } = await apiClient.post<{ message: string }>(
    "/admin/settings/send-test-email",
    request,
  );
  return data;
}

// ==================== Email Template Settings ====================

export interface EmailTemplateOption {
  value: string;
  label?: string;
  description?: string;
  category?: string;
  optional?: boolean;
}

export type EmailTemplateEventOption = string | EmailTemplateOption;

export interface EmailTemplateSummary {
  event: string;
  locale: string;
  subject: string;
  is_custom?: boolean;
  updated_at?: string;
}

export interface EmailTemplateListResponse {
  events: EmailTemplateEventOption[];
  locales: string[];
  templates?: EmailTemplateSummary[];
  placeholders?: string[];
}

export interface EmailTemplateDetail {
  event: string;
  locale: string;
  subject: string;
  html: string;
  is_custom?: boolean;
  updated_at?: string;
  placeholders?: string[];
}

export interface UpdateEmailTemplateRequest {
  subject: string;
  html: string;
}

export interface PreviewEmailTemplateRequest extends UpdateEmailTemplateRequest {
  event: string;
  locale: string;
}

export interface EmailTemplatePreviewResponse {
  subject: string;
  html: string;
}

export async function getEmailTemplates(): Promise<EmailTemplateListResponse> {
  const { data } = await apiClient.get<EmailTemplateListResponse>(
    "/admin/settings/email-templates",
  );
  return data;
}

export async function getEmailTemplate(
  event: string,
  locale: string,
): Promise<EmailTemplateDetail> {
  const { data } = await apiClient.get<EmailTemplateDetail>(
    `/admin/settings/email-templates/${encodeURIComponent(event)}/${encodeURIComponent(locale)}`,
  );
  return data;
}

export async function updateEmailTemplate(
  event: string,
  locale: string,
  request: UpdateEmailTemplateRequest,
): Promise<EmailTemplateDetail> {
  const { data } = await apiClient.put<EmailTemplateDetail>(
    `/admin/settings/email-templates/${encodeURIComponent(event)}/${encodeURIComponent(locale)}`,
    request,
  );
  return data;
}

export async function restoreOfficialEmailTemplate(
  event: string,
  locale: string,
): Promise<EmailTemplateDetail> {
  const { data } = await apiClient.post<EmailTemplateDetail>(
    `/admin/settings/email-templates/${encodeURIComponent(event)}/${encodeURIComponent(locale)}/restore-official`,
  );
  return data;
}

export async function previewEmailTemplate(
  request: PreviewEmailTemplateRequest,
): Promise<EmailTemplatePreviewResponse> {
  const { data } = await apiClient.post<EmailTemplatePreviewResponse>(
    "/admin/settings/email-template-preview",
    request,
  );
  return data;
}

/**
 * Admin API Key status response
 */
export interface AdminApiKeyStatus {
  exists: boolean;
  masked_key: string;
}

/**
 * Get admin API key status
 * @returns Status indicating if key exists and masked version
 */
export async function getAdminApiKey(): Promise<AdminApiKeyStatus> {
  const { data } = await apiClient.get<AdminApiKeyStatus>(
    "/admin/settings/admin-api-key",
  );
  return data;
}

/**
 * Regenerate admin API key
 * @returns The new full API key (only shown once)
 */
export async function regenerateAdminApiKey(): Promise<{ key: string }> {
  const { data } = await apiClient.post<{ key: string }>(
    "/admin/settings/admin-api-key/regenerate",
  );
  return data;
}

/**
 * Delete admin API key
 * @returns Success message
 */
export async function deleteAdminApiKey(): Promise<{ message: string }> {
  const { data } = await apiClient.delete<{ message: string }>(
    "/admin/settings/admin-api-key",
  );
  return data;
}

// ==================== Overload Cooldown Settings ====================

/**
 * Overload cooldown settings interface (529 handling)
 */
export interface OverloadCooldownSettings {
  enabled: boolean;
  cooldown_minutes: number;
}

export async function getOverloadCooldownSettings(): Promise<OverloadCooldownSettings> {
  const { data } = await apiClient.get<OverloadCooldownSettings>(
    "/admin/settings/overload-cooldown",
  );
  return data;
}

export async function updateOverloadCooldownSettings(
  settings: OverloadCooldownSettings,
): Promise<OverloadCooldownSettings> {
  const { data } = await apiClient.put<OverloadCooldownSettings>(
    "/admin/settings/overload-cooldown",
    settings,
  );
  return data;
}

// ==================== 429 Rate Limit Cooldown Settings ====================

export interface RateLimit429CooldownSettings {
  enabled: boolean;
  cooldown_seconds: number;
}

export async function getRateLimit429CooldownSettings(): Promise<RateLimit429CooldownSettings> {
  const { data } = await apiClient.get<RateLimit429CooldownSettings>(
    "/admin/settings/rate-limit-429-cooldown",
  );
  return data;
}

export async function updateRateLimit429CooldownSettings(
  settings: RateLimit429CooldownSettings,
): Promise<RateLimit429CooldownSettings> {
  const { data } = await apiClient.put<RateLimit429CooldownSettings>(
    "/admin/settings/rate-limit-429-cooldown",
    settings,
  );
  return data;
}

// ==================== Panel Rate Limit Settings ====================

/**
 * Panel API rate limit settings.
 * Authenticated panel endpoints are limited per user account (reverse-proxy
 * safe); public endpoints are limited per publicly routable client IP.
 */
export interface PanelRateLimitSettings {
  enabled: boolean;
  user_rpm: number;
  heavy_rpm: number;
  exempt_admin: boolean;
  public_ip_rpm: number;
}

/** Exact registration email blacklist (matched by inbox identity). */
export interface RegistrationEmailBlacklist {
  emails: string[];
  max: number;
}

export interface UpdateRegistrationEmailBlacklistResponse extends RegistrationEmailBlacklist {
  /** Entries not present in the previously saved list. */
  added: string[];
}

export async function getRegistrationEmailBlacklist(): Promise<RegistrationEmailBlacklist> {
  const { data } = await apiClient.get<RegistrationEmailBlacklist>(
    "/admin/settings/registration-email-blacklist",
  );
  return data;
}

/** Replace the whole exact email blacklist; an empty array clears it. */
export async function updateRegistrationEmailBlacklist(
  emails: string[],
): Promise<UpdateRegistrationEmailBlacklistResponse> {
  const { data } = await apiClient.put<UpdateRegistrationEmailBlacklistResponse>(
    "/admin/settings/registration-email-blacklist",
    { emails },
  );
  return data;
}

export async function getPanelRateLimitSettings(): Promise<PanelRateLimitSettings> {
  const { data } = await apiClient.get<PanelRateLimitSettings>(
    "/admin/settings/panel-rate-limit",
  );
  return data;
}

export async function updatePanelRateLimitSettings(
  settings: PanelRateLimitSettings,
): Promise<PanelRateLimitSettings> {
  const { data } = await apiClient.put<PanelRateLimitSettings>(
    "/admin/settings/panel-rate-limit",
    settings,
  );
  return data;
}

// ==================== Stream Timeout Settings ====================

/**
 * Stream timeout settings interface
 */
export interface StreamTimeoutSettings {
  enabled: boolean;
  action: "temp_unsched" | "error" | "none";
  temp_unsched_minutes: number;
  threshold_count: number;
  threshold_window_minutes: number;
}

/**
 * Get stream timeout settings
 * @returns Stream timeout settings
 */
export async function getStreamTimeoutSettings(): Promise<StreamTimeoutSettings> {
  const { data } = await apiClient.get<StreamTimeoutSettings>(
    "/admin/settings/stream-timeout",
  );
  return data;
}

/**
 * Update stream timeout settings
 * @param settings - Stream timeout settings to update
 * @returns Updated settings
 */
export async function updateStreamTimeoutSettings(
  settings: StreamTimeoutSettings,
): Promise<StreamTimeoutSettings> {
  const { data } = await apiClient.put<StreamTimeoutSettings>(
    "/admin/settings/stream-timeout",
    settings,
  );
  return data;
}

// ==================== Rectifier Settings ====================

/**
 * Rectifier settings interface
 */
export interface RectifierSettings {
  enabled: boolean;
  thinking_signature_enabled: boolean;
  thinking_budget_enabled: boolean;
  apikey_signature_enabled: boolean;
  apikey_signature_patterns: string[];
}

/**
 * Get rectifier settings
 * @returns Rectifier settings
 */
export async function getRectifierSettings(): Promise<RectifierSettings> {
  const { data } = await apiClient.get<RectifierSettings>(
    "/admin/settings/rectifier",
  );
  return data;
}

/**
 * Update rectifier settings
 * @param settings - Rectifier settings to update
 * @returns Updated settings
 */
export async function updateRectifierSettings(
  settings: RectifierSettings,
): Promise<RectifierSettings> {
  const { data } = await apiClient.put<RectifierSettings>(
    "/admin/settings/rectifier",
    settings,
  );
  return data;
}

// ==================== OpenAI Fast Policy Settings ====================

/**
 * OpenAI fast/flex policy rule interface.
 * Matches backend dto.OpenAIFastPolicyRule.
 */
export interface OpenAIFastPolicyRule {
  service_tier: "all" | "priority" | "flex" | "ultrafast" | "missing";
  action: "pass" | "filter" | "block" | "force_priority";
  scope: "all" | "oauth" | "apikey" | "bedrock";
  user_ids?: number[];
  error_message?: string;
  model_whitelist?: string[];
  fallback_action?: "pass" | "filter" | "block" | "force_priority";
  fallback_error_message?: string;
}

/**
 * OpenAI fast/flex policy settings interface.
 */
export interface OpenAIFastPolicySettings {
  rules: OpenAIFastPolicyRule[];
}

// ==================== Beta Policy Settings ====================

/**
 * Beta policy rule interface
 */
export interface BetaPolicyRule {
  beta_token: string;
  action: "pass" | "filter" | "block";
  scope: "all" | "oauth" | "apikey" | "bedrock";
  error_message?: string;
  model_whitelist?: string[];
  fallback_action?: "pass" | "filter" | "block";
  fallback_error_message?: string;
}

/**
 * Beta policy settings interface
 */
export interface BetaPolicySettings {
  rules: BetaPolicyRule[];
}

/**
 * Get beta policy settings
 * @returns Beta policy settings
 */
export async function getBetaPolicySettings(): Promise<BetaPolicySettings> {
  const { data } = await apiClient.get<BetaPolicySettings>(
    "/admin/settings/beta-policy",
  );
  return data;
}

/**
 * Update beta policy settings
 * @param settings - Beta policy settings to update
 * @returns Updated settings
 */
export async function updateBetaPolicySettings(
  settings: BetaPolicySettings,
): Promise<BetaPolicySettings> {
  const { data } = await apiClient.put<BetaPolicySettings>(
    "/admin/settings/beta-policy",
    settings,
  );
  return data;
}

// --- Web Search Emulation Config ---

export interface WebSearchProviderConfig {
  type: "brave" | "tavily" | "exa";
  api_key: string;
  api_key_configured: boolean;
  quota_limit: number | null;
  subscribed_at: number | null;
  quota_used?: number;
  proxy_id: number | null;
  expires_at: number | null;
}

export interface WebSearchEmulationConfig {
  enabled: boolean;
  providers: WebSearchProviderConfig[];
}

export interface WebSearchTestResult {
  provider: string;
  results: { url: string; title: string; snippet: string; page_age?: string }[];
  query: string;
}

export async function getWebSearchEmulationConfig(): Promise<WebSearchEmulationConfig> {
  const { data } = await apiClient.get<WebSearchEmulationConfig>(
    "/admin/settings/web-search-emulation",
  );
  return data;
}

export async function updateWebSearchEmulationConfig(
  config: WebSearchEmulationConfig,
): Promise<WebSearchEmulationConfig> {
  const { data } = await apiClient.put<WebSearchEmulationConfig>(
    "/admin/settings/web-search-emulation",
    config,
  );
  return data;
}

export async function testWebSearchEmulation(
  query: string,
): Promise<WebSearchTestResult> {
  const { data } = await apiClient.post<WebSearchTestResult>(
    "/admin/settings/web-search-emulation/test",
    { query },
  );
  return data;
}

export async function resetWebSearchUsage(payload: {
  provider_type: string;
}): Promise<void> {
  await apiClient.post(
    "/admin/settings/web-search-emulation/reset-usage",
    payload,
  );
}

// IDE Extension Settings
export interface IDEExtensionSettings {
  event_user_agent_keywords: string[];
  block_upstream_events: boolean;
}

export async function getIDEExtensionSettings(): Promise<IDEExtensionSettings> {
  const { data } = await apiClient.get<IDEExtensionSettings>(
    "/admin/settings/ide-extension",
  );
  return data;
}

export async function updateIDEExtensionSettings(
  payload: IDEExtensionSettings,
): Promise<IDEExtensionSettings> {
  const { data } = await apiClient.put<IDEExtensionSettings>(
    "/admin/settings/ide-extension",
    payload,
  );
  return data;
}

// Kiro Settings
export interface KiroSettings {
  credit_usd_rate: number;
  default_region: string;
  default_profile_arn: string;
  free_model_ids: string[];
  paid_model_ids: string[];
  default_context_window: number;
  account_request_interval_seconds: number;
  account_queue_timeout_seconds: number;
  account_queue_max_size: number;
  model_context_windows: Record<string, number>;
  keep_history_images_enabled: boolean;
  many_image_downscale_enabled: boolean;
}

export async function getKiroSettings(): Promise<KiroSettings> {
  const { data } = await apiClient.get<KiroSettings>("/admin/settings/kiro");
  return data;
}

export async function updateKiroSettings(
  payload: Partial<KiroSettings>,
): Promise<KiroSettings> {
  const { data } = await apiClient.put<KiroSettings>(
    "/admin/settings/kiro",
    payload,
  );
  return data;
}

export async function syncKiroModelList(payload: {
  tier: "free" | "paid";
  account_id: number;
}): Promise<KiroSettings> {
  const { data } = await apiClient.post<KiroSettings>(
    "/admin/settings/kiro/model-lists/sync",
    payload,
  );
  return data;
}

export interface ImageUpscaleSettings {
  service_url: string;
  api_key_configured: boolean;
  enabled_group_ids: number[];
  timeout_seconds: number;
}

export type UpdateImageUpscaleSettingsRequest = Omit<ImageUpscaleSettings, "api_key_configured"> & {
  api_key?: string;
};

export type ImageUpscaleHealthCheck = "healthz" | "readyz";
export interface ImageUpscaleHealthResult {
  check: ImageUpscaleHealthCheck;
  ok: boolean;
  status_code: number;
  body: Record<string, boolean>;
}

export async function getImageUpscaleSettings(): Promise<ImageUpscaleSettings> {
  const { data } = await apiClient.get<ImageUpscaleSettings>("/admin/settings/image-upscale");
  return data;
}

export async function updateImageUpscaleSettings(settings: UpdateImageUpscaleSettingsRequest): Promise<ImageUpscaleSettings> {
  const { data } = await apiClient.put<ImageUpscaleSettings>("/admin/settings/image-upscale", settings);
  return data;
}

export async function checkImageUpscaleHealth(check: ImageUpscaleHealthCheck): Promise<ImageUpscaleHealthResult> {
  const { data } = await apiClient.post<ImageUpscaleHealthResult>("/admin/settings/image-upscale/health", { check });
  return data;
}

// FireFly Settings
export interface FireFlyModelMapping {
  model_id: string;
  upstream_model_id: string;
  upstream_model_version: string;
}

export interface FireFlySettings {
  firefly_base_url: string;
  firefly_ims_token_url: string;
  firefly_generate_path: string;
  firefly_upload_image_path: string;
  firefly_client_id: string;
  firefly_origin: string;
  firefly_referer: string;
  firefly_user_agent: string;
  firefly_token_scope: string;
  firefly_feature_auth_profile_url: string;
  firefly_ims_validate_token_url: string;
  firefly_poll_attempts: number;
  firefly_poll_interval_seconds: number;
  firefly_device_ttl_seconds: number;
  firefly_default_model_id: string;
  firefly_session_pool_mode: 'account' | 'global_proxy' | string;
  firefly_session_warm_pool_enabled: boolean;
  firefly_session_warm_pool_target_ready: number;
  firefly_session_warm_pool_low_watermark: number;
  firefly_session_warm_pool_per_proxy_target: number;
  firefly_session_warm_pool_refill_batch_size: number;
  firefly_session_warm_pool_refill_interval_seconds: number;
  firefly_session_warm_pool_proxy_cooldown_seconds: number;
  firefly_429_session_switches: number;
  firefly_reference_download_retries: number;
  firefly_result_download_retries: number;
  firefly_model_mappings: FireFlyModelMapping[];
}

export class InvalidFireFlySettingsResponseError extends Error {
  constructor() {
    super("Invalid FireFly settings response");
    this.name = "InvalidFireFlySettingsResponseError";
  }
}

const isString = (value: unknown): value is string => typeof value === "string";
const isNumber = (value: unknown): value is number =>
  typeof value === "number" && Number.isFinite(value);
const isBoolean = (value: unknown): value is boolean => typeof value === "boolean";
const isModelMappings = (value: unknown): value is FireFlyModelMapping[] =>
  Array.isArray(value) &&
  value.every(
    (mapping) =>
      typeof mapping === "object" &&
      mapping !== null &&
      isString((mapping as Record<string, unknown>).model_id) &&
      isString((mapping as Record<string, unknown>).upstream_model_id) &&
      isString((mapping as Record<string, unknown>).upstream_model_version),
  );

const fireFlySettingsValidators = {
  firefly_base_url: isString,
  firefly_ims_token_url: isString,
  firefly_generate_path: isString,
  firefly_upload_image_path: isString,
  firefly_client_id: isString,
  firefly_origin: isString,
  firefly_referer: isString,
  firefly_user_agent: isString,
  firefly_token_scope: isString,
  firefly_feature_auth_profile_url: isString,
  firefly_ims_validate_token_url: isString,
  firefly_poll_attempts: isNumber,
  firefly_poll_interval_seconds: isNumber,
  firefly_device_ttl_seconds: isNumber,
  firefly_default_model_id: isString,
  firefly_session_pool_mode: isString,
  firefly_session_warm_pool_enabled: isBoolean,
  firefly_session_warm_pool_target_ready: isNumber,
  firefly_session_warm_pool_low_watermark: isNumber,
  firefly_session_warm_pool_per_proxy_target: isNumber,
  firefly_session_warm_pool_refill_batch_size: isNumber,
  firefly_session_warm_pool_refill_interval_seconds: isNumber,
  firefly_session_warm_pool_proxy_cooldown_seconds: isNumber,
  firefly_429_session_switches: isNumber,
  firefly_reference_download_retries: isNumber,
  firefly_result_download_retries: isNumber,
  firefly_model_mappings: isModelMappings,
} satisfies Record<keyof FireFlySettings, (value: unknown) => boolean>;

export function normalizeFireFlySettingsResponse(response: unknown): FireFlySettings {
  if (typeof response !== "object" || response === null || Array.isArray(response)) {
    throw new InvalidFireFlySettingsResponseError();
  }

  const values = response as Record<string, unknown>;
  for (const [key, validate] of Object.entries(fireFlySettingsValidators)) {
    if (!Object.prototype.hasOwnProperty.call(values, key) || !validate(values[key])) {
      throw new InvalidFireFlySettingsResponseError();
    }
  }

  const normalized = Object.fromEntries(
    Object.keys(fireFlySettingsValidators).map((key) => [key, values[key]]),
  ) as unknown as FireFlySettings;
  normalized.firefly_model_mappings = normalized.firefly_model_mappings.map((mapping) => ({
    model_id: mapping.model_id,
    upstream_model_id: mapping.upstream_model_id,
    upstream_model_version: mapping.upstream_model_version,
  }));
  return normalized;
}

export async function getFireFlySettings(): Promise<FireFlySettings> {
  const { data } = await apiClient.get<unknown>("/admin/settings/firefly");
  return normalizeFireFlySettingsResponse(data);
}

export async function updateFireFlySettings(
  payload: Partial<FireFlySettings>,
): Promise<FireFlySettings> {
  const { data } = await apiClient.put<unknown>(
    "/admin/settings/firefly",
    payload,
  );
  return normalizeFireFlySettingsResponse(data);
}

export const settingsAPI = {
  getSettings,
  getGoogleSettings,
  updateGoogleSettings,
  getGoogleModelListAccounts,
  syncGoogleModelList,
  fetchGoogleQuotaBuckets,
  getOpenAISettings,
  getOpenAIStreamRectifierAdaptiveStatus,
  getOpenAIStreamRectifierAdaptiveModelStatuses,
  updateSettings,
  updateOpenAISettings,
  getOpenAIModelListAccounts,
  syncOpenAIModelList,
  getOpenAISiwcModelListAccounts,
  syncOpenAISiwcModelList,
  getOpenAIExcelModelListAccounts,
  syncOpenAIExcelModelList,
  testOpenAIChatImageObjectStorage,
  testSmtpConnection,
  sendTestEmail,
  getEmailTemplates,
  getEmailTemplate,
  updateEmailTemplate,
  restoreOfficialEmailTemplate,
  previewEmailTemplate,
  getAdminApiKey,
  regenerateAdminApiKey,
  deleteAdminApiKey,
  getOverloadCooldownSettings,
  updateOverloadCooldownSettings,
  getRateLimit429CooldownSettings,
  updateRateLimit429CooldownSettings,
  getRegistrationEmailBlacklist,
  updateRegistrationEmailBlacklist,
  getPanelRateLimitSettings,
  updatePanelRateLimitSettings,
  getStreamTimeoutSettings,
  updateStreamTimeoutSettings,
  getRectifierSettings,
  updateRectifierSettings,
  getBetaPolicySettings,
  updateBetaPolicySettings,
  getWebSearchEmulationConfig,
  updateWebSearchEmulationConfig,
  testWebSearchEmulation,
  resetWebSearchUsage,
  getIDEExtensionSettings,
  updateIDEExtensionSettings,
  getKiroSettings,
  updateKiroSettings,
  syncKiroModelList,
  getFireFlySettings,
  updateFireFlySettings,
  getImageUpscaleSettings,
  updateImageUpscaleSettings,
  checkImageUpscaleHealth,
};

export default settingsAPI;
