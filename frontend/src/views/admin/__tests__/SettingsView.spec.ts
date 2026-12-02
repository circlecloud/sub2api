import { readFileSync } from "node:fs";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { defineComponent, h } from "vue";
import { flushPromises, mount } from "@vue/test-utils";

import enCommon from "@/i18n/locales/en/common";
import enSettings from "@/i18n/locales/en/admin/settings";
import zhCommon from "@/i18n/locales/zh/common";
import zhSettings from "@/i18n/locales/zh/admin/settings";
import SettingsView from "../SettingsView.vue";
import SettingsOpenAIExtension from '../SettingsOpenAIExtension.vue';
import ModelTagInput from '@/components/admin/channel/ModelTagInput.vue';
import { useGoogleSettingsStore } from '@/stores/googleSettings';
import { defaultExcelJSONRawFields } from '@/utils/openaiExcelJSONRawFields';
import enLocale from "@/i18n/locales/en";
import zhLocale from "@/i18n/locales/zh";

const {
  getSettings,
  updateSettings,
  updateOpenAISettings,
  getOpenAIModelListAccounts,
  syncOpenAIModelList,
  testOpenAIChatImageObjectStorage,
  getOpenAIStreamRectifierAdaptiveStatus,
  getOpenAIStreamRectifierAdaptiveModelStatuses,
  getWebSearchEmulationConfig,
  updateWebSearchEmulationConfig,
  getAdminApiKey,
  getOverloadCooldownSettings,
  getRateLimit429CooldownSettings,
  updateRateLimit429CooldownSettings,
  getPanelRateLimitSettings,
  updatePanelRateLimitSettings,
  getStreamTimeoutSettings,
  getRectifierSettings,
  getBetaPolicySettings,
  getUpstreamBillingProbeSettings,
  updateUpstreamBillingProbeSettings,
  getOllamaCloudUsageSettings,
  updateOllamaCloudUsageSettings,
  getGroups,
  getAllWithCount,
  listProxies,
  getProviders,
  updateProvider,
  createProvider,
  deleteProvider,
  fetchPublicSettings,
  adminSettingsFetch,
  showError,
  showSuccess,
} = vi.hoisted(() => ({
  getSettings: vi.fn(),
  updateSettings: vi.fn(),
  updateOpenAISettings: vi.fn(),
  getOpenAIModelListAccounts: vi.fn(),
  syncOpenAIModelList: vi.fn(),
  testOpenAIChatImageObjectStorage: vi.fn(),
  getOpenAIStreamRectifierAdaptiveStatus: vi.fn(),
  getOpenAIStreamRectifierAdaptiveModelStatuses: vi.fn(),
  getWebSearchEmulationConfig: vi.fn(),
  updateWebSearchEmulationConfig: vi.fn(),
  getAdminApiKey: vi.fn(),
  getOverloadCooldownSettings: vi.fn(),
  getRateLimit429CooldownSettings: vi.fn(),
  updateRateLimit429CooldownSettings: vi.fn(),
  getPanelRateLimitSettings: vi.fn().mockResolvedValue({
    enabled: true,
    user_rpm: 240,
    heavy_rpm: 60,
    exempt_admin: true,
    public_ip_rpm: 300,
  }),
  updatePanelRateLimitSettings: vi.fn().mockImplementation(async (payload) => payload),
  getStreamTimeoutSettings: vi.fn(),
  getRectifierSettings: vi.fn(),
  getBetaPolicySettings: vi.fn(),
  getUpstreamBillingProbeSettings: vi.fn().mockResolvedValue({
    enabled: true,
    interval_minutes: 30,
  }),
  updateUpstreamBillingProbeSettings: vi.fn().mockImplementation(async (payload) => payload),
  getOllamaCloudUsageSettings: vi.fn().mockResolvedValue({
    enabled: false,
    interval_minutes: 60,
    debounce_minutes: 1,
  }),
  updateOllamaCloudUsageSettings: vi.fn().mockImplementation(async (payload) => payload),
  getGroups: vi.fn(),
  getAllWithCount: vi.fn(),
  listProxies: vi.fn(),
  getProviders: vi.fn(),
  updateProvider: vi.fn(),
  createProvider: vi.fn(),
  deleteProvider: vi.fn(),
  fetchPublicSettings: vi.fn(),
  adminSettingsFetch: vi.fn(),
  showError: vi.fn(),
  showSuccess: vi.fn(),
}));

const localeRef = vi.hoisted(() => ({ value: "zh-CN" }));
const settingsFireFlyExtensionSave = vi.hoisted(() => vi.fn());
const settingsKiroExtensionSave = vi.hoisted(() => vi.fn());
const settingsIDEExtensionSave = vi.hoisted(() => vi.fn());

vi.mock("@/api", () => ({
  adminAPI: {
    settings: {
      getSettings,
      getOpenAISettings,
      updateSettings,
      updateOpenAISettings,
      getOpenAIModelListAccounts,
      syncOpenAIModelList,
      testOpenAIChatImageObjectStorage,
      getOpenAIStreamRectifierAdaptiveStatus,
      getOpenAIStreamRectifierAdaptiveModelStatuses,
      getWebSearchEmulationConfig,
      updateWebSearchEmulationConfig,
      getAdminApiKey,
      getOverloadCooldownSettings,
      getRateLimit429CooldownSettings,
      updateRateLimit429CooldownSettings,
      getPanelRateLimitSettings,
      updatePanelRateLimitSettings,
      getStreamTimeoutSettings,
      getRectifierSettings,
      getBetaPolicySettings,
      getRegistrationEmailBlacklist: vi.fn().mockResolvedValue({ emails: [], max: 20000 }),
    },
    accounts: {
      getUpstreamBillingProbeSettings,
      updateUpstreamBillingProbeSettings,
      getOllamaCloudUsageSettings,
      updateOllamaCloudUsageSettings,
      getOpenCodeGoUsageSettings: vi.fn().mockResolvedValue({
        enabled: true,
        debounce_minutes: 5,
        interval_minutes: 30,
      }),
    },
    groups: {
      getAll: getGroups,
    },
    proxies: {
      getAllWithCount,
      list: listProxies,
    },
    payment: {
      getProviders,
      updateProvider,
      createProvider,
      deleteProvider,
    },
  },
}));

vi.mock("@/stores", () => ({
  useAuthStore: () => ({
    isSimpleMode: false,
  }),
  useAppStore: () => ({
    showError,
    showSuccess,
    showWarning: vi.fn(),
    showInfo: vi.fn(),
    fetchPublicSettings,
  }),
}));

vi.mock("@/stores/adminSettings", () => ({
  useAdminSettingsStore: () => ({
    fetch: adminSettingsFetch,
  }),
}));

vi.mock("@/composables/useClipboard", () => ({
  useClipboard: () => ({
    copyToClipboard: vi.fn(),
  }),
}));

vi.mock("@/utils/apiError", () => ({
  extractApiErrorMessage: () => "error",
}));

vi.mock("vue-i18n", async () => {
  const actual = await vi.importActual<typeof import("vue-i18n")>("vue-i18n");
  const { default: schedulingLocale } = await import("@/i18n/locales/zh/admin/settings");
  const { default: englishSettings } = await import("@/i18n/locales/en/admin/settings");
  const openCodeTranslations = {
    "zh-CN": schedulingLocale.settings.opencodeGoUsage,
    "en-US": englishSettings.settings.opencodeGoUsage,
  };
  const schedulingHintKeys = ["defaultHint", "lruHint", "singleFirstHint", "loadBalanceHint", "subscriptionPriorityHint"] as const;
  const translations: Record<string, string> = {
    ...Object.fromEntries(schedulingHintKeys.map((key) => [
      `admin.settings.openaiScheduling.${key}`,
      schedulingLocale.settings.openaiScheduling[key],
    ])),
    "admin.settings.wechatConnect.title": "微信登录",
    "admin.settings.wechatConnect.description": "用于微信开放平台或公众号/小程序的第三方登录配置。",
    "admin.settings.wechatConnect.enabledLabel": "启用微信登录",
    "admin.settings.wechatConnect.enabledHint": "开启后可使用微信第三方登录回调与授权配置。",
    "admin.settings.wechatConnect.appIdLabel": "AppID",
    "admin.settings.wechatConnect.appIdPlaceholder": "微信开放平台 AppID",
    "admin.settings.wechatConnect.appSecretLabel": "AppSecret",
    "admin.settings.wechatConnect.appSecretConfiguredPlaceholder": "密钥已配置，留空以保留当前值。",
    "admin.settings.wechatConnect.appSecretPlaceholder": "微信开放平台 AppSecret",
    "admin.settings.wechatConnect.appSecretConfiguredHint": "密钥已配置，留空以保留当前值。",
    "admin.settings.wechatConnect.appSecretHint": "填写后会覆盖当前微信密钥。",
    "admin.settings.wechatConnect.modeLabel": "模式",
    "admin.settings.wechatConnect.openModeLabel": "非微信环境使用开放平台",
    "admin.settings.wechatConnect.openModeHint": "浏览器不在微信内时，自动走开放平台扫码授权。",
    "admin.settings.wechatConnect.mpModeLabel": "微信环境使用公众号",
    "admin.settings.wechatConnect.mpModeHint": "浏览器在微信内时，自动走公众号授权。",
    "admin.settings.wechatConnect.redirectUrlLabel": "回调地址",
    "admin.settings.wechatConnect.redirectUrlPlaceholder": "https://your-site.com/api/v1/auth/oauth/wechat/callback",
    "admin.settings.wechatConnect.generateAndCopy": "使用当前站点生成并复制",
    "admin.settings.wechatConnect.redirectUrlSetAndCopied": "已使用当前站点生成回调地址并复制到剪贴板",
    "admin.settings.wechatConnect.frontendRedirectUrlLabel": "前端回调地址",
    "admin.settings.wechatConnect.frontendRedirectUrlPlaceholder": "/auth/wechat/callback",
    "admin.settings.wechatConnect.frontendRedirectUrlHint": "通常用于前端路由回调地址，需与后端配置保持一致。",
    "admin.settings.openaiUsageProbe.optionResponses": "responses（兼容旧行为）",
    "admin.settings.openaiUsageProbe.optionWham": "WHAM（推荐）",
    "admin.settings.openaiImageBackendModelMapping.addMapping": "添加映射",
    "admin.settings.openaiImageBackendModelMapping.duplicateSource": "图片模型映射存在重复请求模型：{model}",
    "admin.settings.openaiImageBackendModelMapping.presetImage15": "Image 1.5 → auto",
    "admin.settings.openaiImageBackendModelMapping.presetImage2": "Image 2 → GPT-5.4",
    "admin.settings.openaiImageBackendModelMapping.presetAllImages": "全部图片 → auto",
    "admin.settings.openaiSectionTabs.tabListLabel": "OpenAI 配置分区",
    "admin.settings.openaiSectionTabs.rectifier": "整流器",
    "admin.settings.openaiSectionTabs.webCapability": "生图能力配置",
    "admin.settings.openaiRectifier.statusSources.static": "静态配置",
    "admin.settings.openaiRectifier.statusReasons.adaptiveDisabled": "动态整流未启用",
    "common.delete": "删除",
    "admin.settings.openaiChatImageObjectStorage.secretConfiguredPlaceholder": "密钥已配置，留空以保留当前值。",
    "admin.settings.openaiChatImageObjectStorage.secretAccessKeyPlaceholder": "对象存储 Secret Access Key",
    "admin.settings.openaiChatImageObjectStorage.urlStrategyPublic": "公开 URL",
    "admin.settings.openaiChatImageObjectStorage.urlStrategyPresigned": "预签名 URL",
    "admin.settings.openaiChatImageObjectStorage.testConnection": "测试连接",
    "admin.settings.openaiChatImageObjectStorage.testing": "测试中...",
    "admin.settings.openaiChatImageObjectStorage.testSucceeded": "对象存储连接测试成功",
    "admin.settings.openaiChatImageObjectStorage.proxy": "代理",
    "admin.settings.authSourceDefaults.title": "认证来源默认值",
    "admin.settings.authSourceDefaults.description": "按注册来源配置新用户默认余额、并发、订阅与授权策略。",
    "admin.settings.authSourceDefaults.requireEmailLabel": "第三方注册强制补充邮箱",
    "admin.settings.authSourceDefaults.requireEmailHint": "启用后，Linux DO、OIDC、微信注册缺少邮箱时必须先补充邮箱地址。",
    "admin.settings.authSourceDefaults.enabledHint": "以下默认值会在该来源注册新用户时发放；首次绑定时授权仅作用于已有账号绑定该来源。",
    "admin.settings.authSourceDefaults.sources.email.title": "邮箱注册",
    "admin.settings.authSourceDefaults.sources.email.description": "适用于邮箱密码注册的新用户默认配额。",
    "admin.settings.authSourceDefaults.sources.linuxdo.title": "Linux DO 登录",
    "admin.settings.authSourceDefaults.sources.linuxdo.description": "适用于 Linux DO 第三方注册的新用户默认配额。",
    "admin.settings.authSourceDefaults.sources.oidc.title": "OIDC 登录",
    "admin.settings.authSourceDefaults.sources.oidc.description": "适用于 OIDC 第三方注册的新用户默认配额。",
    "admin.settings.authSourceDefaults.sources.wechat.title": "微信登录",
    "admin.settings.authSourceDefaults.sources.wechat.description": "适用于微信第三方注册的新用户默认配额。",
    "admin.settings.authSourceDefaults.grantOnFirstBindLabel": "首次绑定时授权",
    "admin.settings.authSourceDefaults.grantOnFirstBindHint": "已有账号首次绑定该来源时发放默认权益。",
    "admin.settings.authSourceDefaults.defaultSubscriptionsLabel": "默认订阅",
    "admin.settings.authSourceDefaults.defaultSubscriptionsHint": "仅对当前认证来源生效，未配置时不追加来源专属订阅。",
    "admin.settings.authSourceDefaults.noSourceSubscriptions": "当前来源未配置专属默认订阅。",
    "admin.settings.paymentVisibleMethods.methodLabel": "{title} 可见方式",
    "admin.settings.paymentVisibleMethods.methodHint": "控制前台结算页是否展示该方式，以及展示时使用的来源键。",
    "admin.settings.paymentVisibleMethods.sourceLabel": "支付来源",
    "admin.settings.paymentVisibleMethods.sourceHint": "启用后必须明确选择一个来源；未配置状态不会对外展示该支付方式。",
    "admin.settings.paymentVisibleMethods.sourceRequiredError": "{title} 已启用，请先选择支付来源。",
    "admin.settings.payment.configGuide": "查看支付配置说明",
    "admin.settings.payment.findProvider": "查看支持的支付方式",
    "admin.settings.openaiExperimentalScheduler.title": "OpenAI 实验调度策略",
    "admin.settings.openaiExperimentalScheduler.description": "默认关闭。开启后仅影响本网关在 OpenAI 账号间的实验性调度选择逻辑，不代表上游 OpenAI 官方能力。",
    "admin.settings.openaiExperimentalScheduler.lowRatePriorityTitle": "低倍率优先",
    "admin.settings.openaiExperimentalScheduler.lowRatePriorityDescription": "开启后优先选择计费倍率较低的账号；倍率相同时，再比较账号优先级和当前负载等。启用实验调度策略后，此开关不生效。",
    "admin.settings.openaiExperimentalScheduler.oauthRateTitle": "OAuth 调度参考倍率",
    "admin.settings.openaiExperimentalScheduler.oauthRatePriorityDescription": schedulingLocale.settings.openaiExperimentalScheduler.oauthRatePriorityDescription,
    "admin.settings.openaiExperimentalScheduler.oauthRateWeightedDescription": schedulingLocale.settings.openaiExperimentalScheduler.oauthRateWeightedDescription,
    "admin.settings.openaiExperimentalScheduler.oauthRateInvalid": schedulingLocale.settings.openaiExperimentalScheduler.oauthRateInvalid,
    "admin.settings.openaiExperimentalScheduler.stickyWeightedTitle": "粘性加权",
    "admin.settings.openaiExperimentalScheduler.stickyWeightedDescription": "开启后 previous_response_id 和 session_hash 粘性进入高级调度打分；关闭时仍按旧逻辑硬命中粘性账号。",
    "admin.settings.openaiExperimentalScheduler.subscriptionPriorityTitle": "订阅优先",
    "admin.settings.openaiExperimentalScheduler.subscriptionPriorityDescription": "开启后先在 ChatGPT 订阅账号池中按权值选取；订阅池拿不到席位时再回退到非订阅账号池。",
    "admin.settings.openaiExperimentalScheduler.weightsTitle": "调度权值覆盖",
    "admin.settings.openaiExperimentalScheduler.weightsDescription": "留空时使用配置/环境变量值；配置未设置时使用内置默认值。页面非空设置优先。",
    "admin.settings.openaiExperimentalScheduler.defaultPlaceholder": "配置/默认：{value}",
    "admin.settings.openaiExperimentalScheduler.topKLabel": "TopK",
    "admin.settings.openaiExperimentalScheduler.priorityWeight": "优先级",
    "admin.settings.openaiExperimentalScheduler.loadWeight": "负载",
    "admin.settings.openaiExperimentalScheduler.queueWeight": "排队",
    "admin.settings.openaiExperimentalScheduler.errorRateWeight": "错误率",
    "admin.settings.openaiExperimentalScheduler.ttftWeight": "首包延迟",
    "admin.settings.openaiExperimentalScheduler.resetWeight": "重置窗口",
    "admin.settings.openaiExperimentalScheduler.quotaHeadroomWeight": "额度余量",
    "admin.settings.openaiExperimentalScheduler.upstreamCostWeight": "计费倍率",
    "admin.settings.openaiExperimentalScheduler.previousResponseWeight": "previous_response 粘性",
    "admin.settings.openaiExperimentalScheduler.sessionStickyWeight": "session_hash 粘性",
    "admin.settings.upstreamBillingProbe.title": "上游倍率自动探测",
    "admin.settings.upstreamBillingProbe.description": "定期获取 OpenAI API Key 所连接上游 Sub2API 站点声明的计费倍率。",
    "admin.settings.upstreamBillingProbe.enabled": "启用全局自动探测",
    "admin.settings.upstreamBillingProbe.enabledHint": "开启后，仅对账号自身已启用自动检测的账号执行定时探测。",
    "admin.settings.upstreamBillingProbe.intervalMinutes": "探测周期（分钟）",
    "admin.settings.upstreamBillingProbe.intervalHint": "范围 5–1440 分钟。",
    "admin.settings.upstreamBillingProbe.saved": "上游倍率自动探测设置已保存",
    "admin.settings.upstreamBillingProbe.saveFailed": "保存上游倍率自动探测设置失败",
    "admin.settings.openaiFastPolicy.summaryTargetModels": "目标模型",
    "admin.settings.openaiFastPolicy.summaryAllModels": "全部模型",
    "admin.settings.openaiFastPolicy.summaryOtherModels": "其他模型",
    "admin.settings.openaiFastPolicy.summaryAction.filter": "过滤",
    "admin.settings.openaiFastPolicy.summaryAction.pass": "透传",
    "admin.settings.security.passkeyDeploymentHint":
      "请由服务器运维在部署配置中将 webauthn.enabled 设为 true，填写 webauthn.rp_id（仅域名）与 webauthn.rp_origins（完整 HTTPS 来源），然后重启服务。",
    "admin.settings.site.uploadImage": "上传图片",
    "admin.settings.site.remove": "移除",
    "admin.settings.platformQuota.platform": "平台",
    "admin.settings.platformQuota.daily": "日限额 (USD)",
    "admin.settings.platformQuota.weekly": "周限额 (USD)",
    "admin.settings.platformQuota.monthly": "月限额 (USD, 30天滚动)",
    "admin.settings.platformQuota.placeholder": "不限",
    "admin.settings.platformQuota.platforms.anthropic": "Anthropic",
    "admin.settings.platformQuota.platforms.openai": "OpenAI",
    "admin.settings.platformQuota.platforms.gemini": "Gemini",
    "admin.settings.platformQuota.platforms.antigravity": "Antigravity",
    "admin.settings.platformQuota.platforms.grok": "Grok",
    "admin.settings.platformQuota.platforms.kiro": "Kiro",
    "admin.settings.defaults.defaultPlatformQuotas": "默认平台限额（注册时分配）",
    "admin.settings.defaults.defaultPlatformQuotasHint": "新用户注册时自动写入平台限额记录；已有用户不受影响。留空 = 该平台该窗口不限制。",
    "admin.settings.defaults.platformQuotaNotice": "月限额为 30 天滚动窗口，非自然月",
    "admin.settings.authSourceDefaults.platformQuotasOverride": "平台限额覆盖",
    "admin.settings.authSourceDefaults.platformQuotasOverrideHint": "留空的字段继承「系统默认平台限额」；填 0 表示禁止该窗口使用。",
  };
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string, params?: Record<string, string>) => {
        if (key.startsWith("admin.settings.opencodeGoUsage.")) {
          const copy = openCodeTranslations[localeRef.value as keyof typeof openCodeTranslations];
          return copy[key.split(".").at(-1) as keyof typeof copy] ?? key;
        }
        return (translations[key] ?? key).replace(/\{(\w+)\}/g, (_, token) => params?.[token] ?? `{${token}}`);
      },
      locale: localeRef,
    }),
  };
});

const AppLayoutStub = { template: "<div><slot /></div>" };
const ToggleStub = defineComponent({
  props: {
    modelValue: {
      type: Boolean,
      default: false,
    },
  },
  emits: ["update:modelValue"],
  inheritAttrs: false,
  setup(props, { attrs, emit }) {
    return () =>
      h("input", {
        ...attrs,
        class: "toggle-stub",
        type: "checkbox",
        checked: props.modelValue,
        onChange: (event: Event) => {
          emit("update:modelValue", (event.target as HTMLInputElement).checked);
        },
      });
  },
});

const SelectStub = defineComponent({
  props: {
    modelValue: {
      type: [String, Number, Boolean, null],
      default: "",
    },
    options: {
      type: Array,
      default: () => [],
    },
    placeholder: {
      type: String,
      default: "",
    },
  },
  emits: ["update:modelValue", "change"],
  setup(props, { emit }) {
    const onChange = (event: Event) => {
      const target = event.target as HTMLSelectElement;
      emit("update:modelValue", target.value);
      const option =
        (props.options as Array<Record<string, unknown>>).find(
          (item) => String(item.value ?? "") === target.value,
        ) ?? null;
      emit("change", target.value, option);
    };

    return () =>
      h(
        "select",
        {
          class: "select-stub select-trigger",
          value: props.modelValue ?? "",
          "data-placeholder": props.placeholder,
          onChange,
        },
        (props.options as Array<Record<string, unknown>>).map((option) =>
          h(
            "option",
            {
              key: `${String(option.value ?? "")}:${String(option.label ?? "")}`,
              value: option.value as string,
            },
            String(option.label ?? ""),
          ),
        ),
      );
  },
});

const GroupSelectorStub = defineComponent({
  props: {
    modelValue: {
      type: Array,
      default: () => [],
    },
  },
  setup(props) {
    return () =>
      h("div", {
        class: "group-selector-stub",
        "data-model-value": JSON.stringify(props.modelValue),
      });
  },
});

const ProxySelectorStub = defineComponent({
  props: {
    modelValue: {
      type: [Number, null],
      default: null,
    },
    proxies: {
      type: Array,
      default: () => [],
    },
  },
  emits: ["update:modelValue"],
  setup(props, { attrs, emit }) {
    return () => {
      const testId = String(attrs["data-testid"] ?? "proxy-selector");
      return h(
        "div",
        {
          ...attrs,
          class: ["proxy-selector-stub", attrs.class],
          "data-model-value": props.modelValue ?? "null",
          "data-proxy-count": (props.proxies as Array<unknown>).length,
        },
        [
          h(
            "button",
            {
              type: "button",
              "data-testid": `${testId}-none`,
              onClick: () => emit("update:modelValue", null),
            },
            "No Proxy",
          ),
          ...(props.proxies as Array<Record<string, unknown>>).map((proxy) =>
            h(
              "button",
              {
                type: "button",
                "data-testid": `${testId}-${String(proxy.id)}`,
                onClick: () => emit("update:modelValue", Number(proxy.id)),
              },
              String(proxy.name ?? proxy.id),
            ),
          ),
        ],
      );
    };
  },
});

const ImageUploadStub = defineComponent({
  props: {
    modelValue: {
      type: String,
      default: "",
    },
    uploadLabel: {
      type: String,
      default: "",
    },
    removeLabel: {
      type: String,
      default: "",
    },
    placeholder: {
      type: String,
      default: "",
    },
  },
  setup(props) {
    return () =>
      h("div", {
        class: "image-upload-stub",
        "data-model-value": props.modelValue,
        "data-upload-label": props.uploadLabel,
        "data-remove-label": props.removeLabel,
        "data-placeholder": props.placeholder,
      });
  },
});

const SettingsFireFlyExtensionStub = defineComponent({
  name: "SettingsFireFlyExtension",
  setup(_props, { expose }) {
    expose({ saveFireFlySettings: settingsFireFlyExtensionSave });
    return () => h("div", { "data-testid": "settings-firefly-extension-stub" });
  },
});

const SettingsKiroExtensionStub = defineComponent({
  name: "SettingsKiroExtension",
  setup(_props, { expose }) {
    expose({ saveKiroSettings: settingsKiroExtensionSave });
    return () => h("div", { "data-testid": "settings-kiro-extension-stub" });
  },
});

const SettingsIDEExtensionStub = defineComponent({
  name: "SettingsIDEExtension",
  setup(_props, { expose }) {
    expose({ saveIDEExtensionSettings: settingsIDEExtensionSave });
    return () => h("div", { "data-testid": "settings-ide-extension-stub" });
  },
});

const baseOpenAIChatImageObjectStorage = {
  enabled: false,
  endpoint: "",
  region: "us-east-1",
  bucket: "",
  access_key_id: "",
  secret_access_key: "",
  secret_access_key_configured: false,
  prefix: "openai-images",
  force_path_style: true,
  url_strategy: "presigned_url",
  public_base_url: "",
  presign_ttl_seconds: 86400,
  upload_timeout_seconds: 30,
  max_bytes: 20971520,
  mirror_remote_url: true,
  fallback_to_data_url: false,
  proxy_id: null,
};

const baseAdaptiveSettings = {
  window_seconds: 120,
  window_max_samples: 300,
  min_samples: 50,
  min_success_samples: 20,
  response_header_quantile: 0.9,
  first_token_quantile: 0.95,
  ewma_alpha: 0.25,
  response_header_min_seconds: 3,
  response_header_max_seconds: 30,
  response_header_hard_max_seconds: 120,
  first_token_min_seconds: 3,
  first_token_max_seconds: 45,
  first_token_hard_max_seconds: 180,
  max_increase_ratio: 0.2,
  max_decrease_ratio: 0.25,
  retry_rate_high_watermark: 0.5,
  retry_success_increase_threshold: 0.6,
  retry_success_freeze_threshold: 0.3,
  upstream_error_rate_gate: 0.3,
  exhausted_rate_gate: 0.2,
  decision_ttl_seconds: 20,
  freeze_min_seconds: 180,
  freeze_bad_windows: 2,
  recovery_good_windows: 4,
  probation_seconds: 120,
  min_retry_samples_for_gate: 20,
};

const baseAdaptiveStatus = {
  enabled: false,
  applied: false,
  source: "static",
  reason: "adaptive_disabled",
  updated_at: "2026-05-03T10:00:00Z",
  response_header_enabled: true,
  first_token_enabled: true,
  static_response_header_timeouts: [11, 13],
  static_first_token_timeouts: [7, 9],
  suggested_response_header_timeouts: [12, 15],
  suggested_first_token_timeouts: [8, 11],
  effective_response_header_timeouts: [11, 13],
  effective_first_token_timeouts: [7, 9],
  response_header: {
    sample_count: 30,
    success_count: 28,
    timeout_count: 2,
    failure_count: 0,
    retry_succeeded_count: 1,
    exhausted_count: 0,
    p50_ms: 1000,
    p90_ms: 2000,
    p95_ms: 2500,
    avg_ms: 1200,
    timeout_rate: 0.05,
  },
  first_token: {
    sample_count: 25,
    success_count: 24,
    timeout_count: 1,
    failure_count: 0,
    retry_succeeded_count: 1,
    exhausted_count: 0,
    p50_ms: 1500,
    p90_ms: 2800,
    p95_ms: 3200,
    avg_ms: 1700,
    timeout_rate: 0.04,
  },
  request: {
    request_count: 100,
    retry_count: 10,
    retry_rate: 0.1,
    retry_success_rate: 0.7,
    exhausted_rate: 0.02,
    upstream_error_rate: 0.03,
  },
};

const backendDefaultOpenAIChatImageObjectStorage = {
  enabled: false,
  endpoint: "",
  region: "us-east-1",
  bucket: "",
  access_key_id: "",
  secret_access_key: "",
  secret_access_key_configured: false,
  prefix: "openai-images",
  force_path_style: true,
  url_strategy: "presigned_url",
  public_base_url: "",
  presign_ttl_seconds: 86400,
  upload_timeout_seconds: 30,
  max_bytes: 20971520,
  mirror_remote_url: true,
  fallback_to_data_url: false,
  proxy_id: null,
};

const baseSettingsResponse = {
  registration_enabled: true,
  email_verify_enabled: false,
  registration_email_suffix_whitelist: [],
  promo_code_enabled: true,
  invitation_code_enabled: false,
  password_reset_enabled: false,
  totp_enabled: false,
  totp_encryption_key_configured: false,
  passkey_enabled: true,
  passkey_configured: true,
  passkey_rp_id: "sub3.nebula-spaces.com",
  passkey_rp_origins: ["https://sub3.nebula-spaces.com"],
  default_balance: 0,
  default_concurrency: 1,
  default_subscriptions: [],
  site_name: "Sub2API",
  site_logo: "",
  site_subtitle: "",
  api_base_url: "",
  contact_info: "",
  doc_url: "",
  home_content: "",
  compact_home_enabled: false,
  hide_ccs_import_button: false,
  table_default_page_size: 20,
  table_page_size_options: [10, 20, 50, 100],
  backend_mode_enabled: false,
  custom_menu_items: [],
  custom_endpoints: [],
  frontend_url: "",
  smtp_host: "",
  smtp_port: 587,
  smtp_username: "",
  smtp_password_configured: false,
  smtp_from_email: "",
  smtp_from_name: "",
  smtp_use_tls: true,
  turnstile_enabled: false,
  turnstile_site_key: "",
  turnstile_secret_key_configured: false,
  tencent_captcha_enabled: false,
  tencent_captcha_app_id: "",
  tencent_captcha_app_secret_key_configured: false,
  tencent_captcha_cloud_secret_id_configured: false,
  tencent_captcha_cloud_secret_key_configured: false,
  api_key_acl_trust_forwarded_ip: true,
  forwarded_client_ip_headers: [],
  geetest_enabled: false,
  geetest_captcha_id: "",
  geetest_captcha_key_configured: false,
  geetest_popup_on_submit: false,
  linuxdo_connect_enabled: false,
  linuxdo_connect_client_id: "",
  linuxdo_connect_client_secret_configured: false,
  linuxdo_connect_redirect_url: "",
  wechat_connect_enabled: true,
  wechat_connect_app_id: "wx-app-id-123",
  wechat_connect_app_secret_configured: true,
  wechat_connect_open_enabled: false,
  wechat_connect_mp_enabled: true,
  wechat_connect_mode: "mp",
  wechat_connect_scopes: "",
  wechat_connect_redirect_url:
    "https://admin.example.com/api/v1/auth/oauth/wechat/callback",
  wechat_connect_frontend_redirect_url: "/auth/wechat/callback",
  oidc_connect_enabled: false,
  oidc_connect_provider_name: "OIDC",
  oidc_connect_client_id: "",
  oidc_connect_client_secret_configured: false,
  oidc_connect_issuer_url: "",
  oidc_connect_discovery_url: "",
  oidc_connect_authorize_url: "",
  oidc_connect_token_url: "",
  oidc_connect_userinfo_url: "",
  oidc_connect_jwks_url: "",
  oidc_connect_scopes: "openid email profile",
  oidc_connect_redirect_url: "",
  oidc_connect_frontend_redirect_url: "/auth/oidc/callback",
  oidc_connect_token_auth_method: "client_secret_post",
  oidc_connect_use_pkce: true,
  oidc_connect_validate_id_token: true,
  oidc_connect_allowed_signing_algs: "RS256,ES256,PS256",
  oidc_connect_clock_skew_seconds: 120,
  oidc_connect_require_email_verified: false,
  oidc_connect_userinfo_email_path: "",
  oidc_connect_userinfo_id_path: "",
  oidc_connect_userinfo_username_path: "",
  enable_model_fallback: false,
  fallback_model_anthropic: "",
  fallback_model_openai: "",
  fallback_model_gemini: "",
  fallback_model_antigravity: "",
  grok_default_text_model: "grok-4.5",
  grok_cross_client_model_map_enabled: false,
  enable_identity_patch: false,
  identity_patch_prompt: "",
  ops_monitoring_enabled: false,
  ops_realtime_monitoring_enabled: false,
  ops_query_mode_default: "auto",
  ops_metrics_interval_seconds: 60,
  min_claude_code_version: "",
  max_claude_code_version: "",
  allow_ungrouped_key_scheduling: false,
  openai_ttft_mode: "semantic",
  enable_fingerprint_unification: true,
  enable_metadata_passthrough: false,
  enable_cch_signing: false,
  enable_claude_oauth_system_prompt_injection: true,
  claude_oauth_system_prompt: "",
  claude_oauth_system_prompt_blocks: "",
  enable_anthropic_cache_ttl_1h_injection: false,
  rewrite_message_cache_control: false,
  enable_client_dateline_normalization: true,
  antigravity_user_agent_version: "",
  openai_codex_user_agent: "",
  min_codex_version: "",
  max_codex_version: "",
  codex_cli_only_blacklist: "",
  codex_cli_only_whitelist: "",
  codex_cli_only_allow_app_server_clients: false,
  codex_cli_only_engine_fingerprint_signals: "",
  payment_enabled: true,
  payment_min_amount: 1,
  payment_max_amount: 10000,
  payment_daily_limit: 50000,
  payment_order_timeout_minutes: 30,
  payment_max_pending_orders: 3,
  payment_enabled_types: [],
  payment_balance_disabled: false,
  payment_balance_recharge_multiplier: 1,
  payment_subscription_usd_to_cny_rate: 0,
  payment_recharge_fee_rate: 0,
  payment_recharge_bonus_tiers: [],
  payment_recharge_bonus_mode: "bonus",
  payment_recharge_bonus_notice: "",
  payment_load_balance_strategy: "round-robin",
  payment_product_name_prefix: "",
  payment_product_name_suffix: "",
  payment_help_image_url: "",
  payment_help_text: "",
  payment_cancel_rate_limit_enabled: false,
  payment_cancel_rate_limit_max: 10,
  payment_cancel_rate_limit_window: 1,
  payment_cancel_rate_limit_unit: "day",
  payment_cancel_rate_limit_window_mode: "rolling",
  payment_visible_method_alipay_source: "alipay_direct",
  payment_visible_method_wxpay_source: "invalid-source",
  payment_visible_method_alipay_enabled: true,
  payment_visible_method_wxpay_enabled: true,
  openai_low_upstream_rate_priority_enabled: false,
  openai_oauth_scheduling_rate_multiplier: 1,
  openai_advanced_scheduler_enabled: false,
  openai_advanced_scheduler_sticky_weighted_enabled: false,
  openai_advanced_scheduler_subscription_priority_enabled: false,
  openai_advanced_scheduler_lb_top_k: "",
  openai_advanced_scheduler_weight_priority: "",
  openai_advanced_scheduler_weight_load: "",
  openai_advanced_scheduler_weight_queue: "",
  openai_advanced_scheduler_weight_error_rate: "",
  openai_advanced_scheduler_weight_ttft: "",
  openai_advanced_scheduler_weight_reset: "",
  openai_advanced_scheduler_weight_quota_headroom: "",
  openai_advanced_scheduler_weight_upstream_cost: "",
  openai_advanced_scheduler_weight_previous_response: "",
  openai_advanced_scheduler_weight_session_sticky: "",
  openai_advanced_scheduler_effective_lb_top_k: "7",
  openai_advanced_scheduler_effective_weight_priority: "1",
  openai_advanced_scheduler_effective_weight_load: "1",
  openai_advanced_scheduler_effective_weight_queue: "0.7",
  openai_advanced_scheduler_effective_weight_error_rate: "0.8",
  openai_advanced_scheduler_effective_weight_ttft: "0.5",
  openai_advanced_scheduler_effective_weight_reset: "0",
  openai_advanced_scheduler_effective_weight_quota_headroom: "0",
  openai_advanced_scheduler_effective_weight_upstream_cost: "0",
  openai_advanced_scheduler_effective_weight_previous_response: "5",
  openai_advanced_scheduler_effective_weight_session_sticky: "3",
  openai_chat_image_object_storage: baseOpenAIChatImageObjectStorage,
  balance_low_notify_enabled: false,
  balance_low_notify_threshold: 0,
  balance_low_notify_recharge_url: "",
  subscription_expiry_notify_enabled: true,
  account_quota_notify_enabled: false,
  account_quota_notify_emails: [],
  // 平台限额嵌套字段（新后端契约）
  default_platform_quotas: {
    anthropic:   { daily: null, weekly: null, monthly: null },
    openai:      { daily: null, weekly: 12.5, monthly: null },
    gemini:      { daily: null, weekly: null, monthly: 200 },
    antigravity: { daily: null, weekly: null, monthly: null },
  openai_excel_temp_unschedulable_rules: [],
  enable_openai_stream_rectifier: true,
  enable_openai_stream_response_header_rectifier: true,
  enable_openai_stream_first_token_rectifier: true,
  openai_stream_response_header_rectifier_timeouts: [11, 13],
  openai_stream_first_token_rectifier_timeouts: [7, 9],
  enable_openai_stream_rectifier_adaptive: false,
  openai_stream_rectifier_adaptive: baseAdaptiveSettings,
  openai_stream_rectifier_adaptive_status: baseAdaptiveStatus,
  openai_usage_probe_method: "wham",
  openai_free_model_ids: ["free-a"],
  openai_paid_model_ids: ["paid-a"],
  openai_chat_image_object_storage: baseOpenAIChatImageObjectStorage,
  openai_image_stream_keepalive_enabled: true,
  openai_image_stream_keepalive_interval_seconds: 10,
  openai_login_image_request_cooldown_seconds: 60,
  openai_web_backend_config: {
    timezone: "America/New_York",
    prompt_max_length: 1024,
    poll_timeout_seconds: 300,
    poll_min_interval_seconds: 10,
  },
  openai_image_backend_config: {
    timezone: "America/New_York",
    prompt_max_length: 1024,
    poll_timeout_seconds: 300,
    poll_min_interval_seconds: 10,
  },
  openai_warm_pool_enabled: true,
  openai_sticky_session_no_slot_action: "wait",
  openai_warm_pool_bucket_target_size: 10,
  openai_warm_pool_bucket_refill_below: 3,
  openai_warm_pool_bucket_sync_fill_min: 1,
  openai_warm_pool_bucket_entry_ttl_seconds: 30,
  openai_warm_pool_bucket_refill_cooldown_seconds: 15,
  openai_warm_pool_bucket_refill_interval_seconds: 30,
  openai_warm_pool_global_target_size: 30,
  openai_warm_pool_global_refill_below: 10,
  openai_warm_pool_global_entry_ttl_seconds: 300,
  openai_warm_pool_global_refill_cooldown_seconds: 60,
  openai_warm_pool_global_refill_interval_seconds: 300,
  openai_warm_pool_network_error_pool_size: 3,
  openai_warm_pool_network_error_entry_ttl_seconds: 120,
  openai_warm_pool_probe_max_candidates: 24,
  openai_warm_pool_probe_concurrency: 4,
  openai_warm_pool_probe_timeout_seconds: 15,
  openai_warm_pool_probe_failure_cooldown_seconds: 120,
  openai_warm_pool_startup_group_ids: [11],
  openai_warm_pool_release_inactive_startup_groups: true,
  openai_web_backend_model_mapping: {
    default_model: "auto",
    model_mapping: {},
  },
  },
};

function mountView() {
  return mount(SettingsView, {
    global: {
      stubs: {
        AppLayout: AppLayoutStub,
        RouterLink: true,
        Select: SelectStub,
        Toggle: ToggleStub,
        GroupSelector: GroupSelectorStub,
        Icon: true,
        ConfirmDialog: true,
        PaymentProviderList: true,
        PaymentProviderDialog: true,
        GroupBadge: true,
        GroupOptionItem: true,
        ProxySelector: ProxySelectorStub,
        ImageUpload: ImageUploadStub,
        SettingsFireFlyExtension: SettingsFireFlyExtensionStub,
        SettingsKiroExtension: SettingsKiroExtensionStub,
        SettingsIDEExtension: SettingsIDEExtensionStub,
        BackupSettings: true,
      },
    },
  });
}

async function openPaymentTab(wrapper: ReturnType<typeof mountView>) {
  const paymentTabButton = wrapper
    .findAll("button")
    .find((node) => node.text().includes("admin.settings.tabs.payment"));

  expect(paymentTabButton).toBeDefined();
  await paymentTabButton?.trigger("click");
  await flushPromises();
}

async function openSecurityTab(wrapper: ReturnType<typeof mountView>) {
  const securityTabButton = wrapper
    .findAll("button")
    .find((node) => node.text().includes("admin.settings.tabs.security"));

  expect(securityTabButton).toBeDefined();
  await securityTabButton?.trigger("click");
  await flushPromises();
}

async function openGatewayTab(wrapper: ReturnType<typeof mountView>) {
  const gatewayTabButton = wrapper
    .findAll("button")
    .find((node) => node.text().includes("admin.settings.tabs.gateway"));

  expect(gatewayTabButton).toBeDefined();
  await gatewayTabButton?.trigger("click");
  await flushPromises();
}

async function openUsersTab(wrapper: ReturnType<typeof mountView>) {
  const usersTabButton = wrapper
    .findAll("button")
    .find((node) => node.text().includes("admin.settings.tabs.users"));

  expect(usersTabButton).toBeDefined();
  await usersTabButton?.trigger("click");
  await flushPromises();
}

describe("admin SettingsView email domain quota copy", () => {
  it("documents the email domain quota and empty-whitelist behavior in both locales", () => {
    expect(zhCommon.auth.emailDomainRegistrationLimit).toContain("主流邮箱");
    expect(zhCommon.auth.emailDomainRegistrationLimit).toContain("联系客服");
    expect(enCommon.auth.emailDomainRegistrationLimit).toContain("mainstream email");
    expect(enCommon.auth.emailDomainRegistrationLimit).toContain("contact support");

    // 白名单 hint 描述严格默认语义；额度语义移入独立开关的 hint。
    const zhWhitelistHint = zhSettings.settings.registration.emailSuffixWhitelistHint;
    const enWhitelistHint = enSettings.settings.registration.emailSuffixWhitelistHint;
    expect(zhWhitelistHint).toContain("留空则不限制");
    expect(enWhitelistHint).toContain("leave empty for no restriction");

    const zhQuotaHint = zhSettings.settings.registration.emailDomainQuotaHint;
    const enQuotaHint = enSettings.settings.registration.emailDomainQuotaHint;
    expect(zhQuotaHint).toContain("其他可注册主域名各限注册一个账户");
    expect(zhQuotaHint).toContain("关闭时非白名单域名直接拒绝");
    expect(enQuotaHint).toContain("one account");
    expect(enQuotaHint).toContain("When disabled");
  });
});

describe("admin SettingsView OpenAI sticky-session no-slot copy", () => {
  it("documents switch fallback and concurrency risk in both locales", () => {
    const zhHint = zhSettings.settings.openaiStickySessionNoSlotAction.hint;
    const enHint = enSettings.settings.openaiStickySessionNoSlotAction.hint;

    expect(zhHint).toContain("没有其他即时容量时仍会等待原账号");
    expect(zhHint).toContain("突破账号并发限制");
    expect(zhHint).toContain("上游限流或账号异常风险");
    expect(enHint).toContain("waits for the original account");
    expect(enHint).toContain("breach the account limit");
    expect(enHint).toContain("rate-limit or account health risks");
  });
});

async function openOpenAITab(wrapper: ReturnType<typeof mountView>) {
  const openaiTabButton = wrapper
    .findAll("button")
    .find((node) => node.text().includes("admin.settings.tabs.openai"));

  expect(openaiTabButton).toBeDefined();
  await openaiTabButton?.trigger("click");
  await flushPromises();
}

async function openFireFlyTab(wrapper: ReturnType<typeof mountView>) {
  const fireFlyTabButton = wrapper
    .findAll("button")
    .find((node) => node.text().includes("admin.settings.tabs.firefly"));

  expect(fireFlyTabButton).toBeDefined();
  await fireFlyTabButton?.trigger("click");
  await flushPromises();
}

async function openImageObjectStorageTab(wrapper: ReturnType<typeof mountView>) {
  await openFireFlyTab(wrapper);
  await wrapper.get('[data-testid="image-settings-tab-objectStorage"]').trigger('click');
  await flushPromises();
}

async function openKiroTab(wrapper: ReturnType<typeof mountView>) {
  const kiroTabButton = wrapper
    .findAll("button")
    .find((node) => node.text().includes("admin.settings.tabs.kiro"));

  expect(kiroTabButton).toBeDefined();
  await kiroTabButton?.trigger("click");
  await flushPromises();
}

async function openIDEExtensionTab(wrapper: ReturnType<typeof mountView>) {
  const ideExtensionTabButton = wrapper
    .findAll("button")
    .find((node) => node.text().includes("admin.settings.tabs.ideExtension"));

  expect(ideExtensionTabButton).toBeDefined();
  await ideExtensionTabButton?.trigger("click");
  await flushPromises();
}

async function openOpenAISectionTab(
  wrapper: ReturnType<typeof mountView>,
  section:
    | "request-processing"
    | "rectifier"
    | "model-list"
    | "warm-pool"
    | "web-capability"
    | "excel",
) {
  await wrapper
    .get(`[data-testid="openai-section-tab-${section}"]`)
    .trigger("click");
  await flushPromises();
}

async function openOpenAIWebCapabilityTab(
  wrapper: ReturnType<typeof mountView>,
  tab: "web-settings" | "image-model-mapping",
) {
  await openOpenAISectionTab(wrapper, "web-capability");
  await wrapper
    .get(`[data-testid="openai-web-capability-tab-${tab}"]`)
    .trigger("click");
  await flushPromises();
}

function findButtonByText(
  wrapper: ReturnType<typeof mountView>,
  text: string,
) {
  return wrapper.findAll("button").find((node) => node.text().includes(text));
}

function assertOpenAIChatImageObjectStorageDefaults(
  wrapper: ReturnType<typeof mountView>,
) {
  expect(
    (
      wrapper.get('[data-testid="openai-chat-image-object-storage-endpoint"]')
        .element as HTMLInputElement
    ).value,
  ).toBe("");
  expect(
    (
      wrapper.get('[data-testid="openai-chat-image-object-storage-region"]')
        .element as HTMLInputElement
    ).value,
  ).toBe("us-east-1");
  expect(
    (
      wrapper.get('[data-testid="openai-chat-image-object-storage-bucket"]')
        .element as HTMLInputElement
    ).value,
  ).toBe("");
  expect(
    (
      wrapper.get('[data-testid="openai-chat-image-object-storage-prefix"]')
        .element as HTMLInputElement
    ).value,
  ).toBe("openai-images");
  expect(
    (
      wrapper.get(
        '[data-testid="openai-chat-image-object-storage-force-path-style"]',
      ).element as HTMLInputElement
    ).checked,
  ).toBe(true);
  expect(
    (
      wrapper.get(
        '[data-testid="openai-chat-image-object-storage-secret-access-key"]',
      ).element as HTMLInputElement
    ).value,
  ).toBe("");
}

describe("admin SettingsView regression guards", () => {
  beforeEach(() => {
    getSettings.mockReset();
    getOpenAISettings.mockReset();
    updateSettings.mockReset();
    updateOpenAISettings.mockReset();
    getOpenAIModelListAccounts.mockReset();
    syncOpenAIModelList.mockReset();
    testOpenAIChatImageObjectStorage.mockReset();
    getOpenAIStreamRectifierAdaptiveStatus.mockReset();
    getOpenAIStreamRectifierAdaptiveModelStatuses.mockReset();
    getWebSearchEmulationConfig.mockReset();

    updateWebSearchEmulationConfig.mockReset();
    getAdminApiKey.mockReset();
    getOverloadCooldownSettings.mockReset();
    getRateLimit429CooldownSettings.mockReset();
    updateRateLimit429CooldownSettings.mockReset();
    getStreamTimeoutSettings.mockReset();
    getRectifierSettings.mockReset();
    getBetaPolicySettings.mockReset();
    getUpstreamBillingProbeSettings.mockReset();
    updateUpstreamBillingProbeSettings.mockReset();
    getOllamaCloudUsageSettings.mockReset();
    updateOllamaCloudUsageSettings.mockReset();
    getGroups.mockReset();
    getAllWithCount.mockReset();
    listProxies.mockReset();
    getProviders.mockReset();
    updateProvider.mockReset();
    createProvider.mockReset();
    deleteProvider.mockReset();
    fetchPublicSettings.mockReset();
    adminSettingsFetch.mockReset();
    showError.mockReset();
    showSuccess.mockReset();
    settingsFireFlyExtensionSave.mockReset();
    settingsKiroExtensionSave.mockReset();
    settingsIDEExtensionSave.mockReset();

    getSettings.mockResolvedValue({
      ...baseSettingsResponse,
      openai_usage_probe_method: "wham",
      openai_warm_pool_enabled: true,
      openai_warm_pool_startup_group_ids: [11],
      openai_warm_pool_release_inactive_startup_groups: true,
    });
    getOpenAISettings.mockResolvedValue({
      ...baseOpenAISettingsResponse,
    });
    getOpenAIModelListAccounts.mockResolvedValue([]);
    syncOpenAIModelList.mockImplementation(async () => ({
      ...baseOpenAISettingsResponse,
    }));
    updateSettings.mockImplementation(async (payload) => ({
      ...baseSettingsResponse,
      ...payload,
    }));
    updateOpenAISettings.mockImplementation(async (payload) => ({
      openai_usage_probe_method: payload.openai_usage_probe_method ?? "wham",
      openai_free_model_ids: payload.openai_free_model_ids ?? ["free-a"],
      openai_paid_model_ids: payload.openai_paid_model_ids ?? ["paid-a"],
      openai_image_stream_keepalive_enabled:
        payload.openai_image_stream_keepalive_enabled ?? true,
      openai_image_stream_keepalive_interval_seconds:
        payload.openai_image_stream_keepalive_interval_seconds ?? 10,
      openai_login_image_request_cooldown_seconds:
        payload.openai_login_image_request_cooldown_seconds ?? 60,
      openai_web_backend_config: payload.openai_web_backend_config ?? {
        timezone: "America/New_York",
        prompt_max_length: 1024,
        poll_timeout_seconds: 300,
        poll_min_interval_seconds: 10,
      },
      enable_openai_stream_rectifier:
        payload.enable_openai_stream_rectifier ?? true,
      enable_openai_stream_response_header_rectifier:
        payload.enable_openai_stream_response_header_rectifier ?? true,
      enable_openai_stream_first_token_rectifier:
        payload.enable_openai_stream_first_token_rectifier ?? true,
      openai_stream_response_header_rectifier_timeouts:
        payload.openai_stream_response_header_rectifier_timeouts ?? [11, 13],
      openai_stream_first_token_rectifier_timeouts:
        payload.openai_stream_first_token_rectifier_timeouts ?? [7, 9],
      enable_openai_stream_rectifier_adaptive:
        payload.enable_openai_stream_rectifier_adaptive ?? false,
      openai_stream_rectifier_adaptive:
        payload.openai_stream_rectifier_adaptive ?? baseAdaptiveSettings,
      openai_stream_rectifier_adaptive_status: baseAdaptiveStatus,
      openai_warm_pool_enabled: payload.openai_warm_pool_enabled ?? true,
      openai_sticky_session_no_slot_action:
        payload.openai_sticky_session_no_slot_action ?? "wait",
      openai_warm_pool_bucket_target_size:
        payload.openai_warm_pool_bucket_target_size ?? 10,
      openai_warm_pool_bucket_refill_below:
        payload.openai_warm_pool_bucket_refill_below ?? 3,
      openai_warm_pool_bucket_sync_fill_min:
        payload.openai_warm_pool_bucket_sync_fill_min ?? 1,
      openai_warm_pool_bucket_entry_ttl_seconds:
        payload.openai_warm_pool_bucket_entry_ttl_seconds ?? 30,
      openai_warm_pool_bucket_refill_cooldown_seconds:
        payload.openai_warm_pool_bucket_refill_cooldown_seconds ?? 15,
      openai_warm_pool_bucket_refill_interval_seconds:
        payload.openai_warm_pool_bucket_refill_interval_seconds ?? 30,
      openai_warm_pool_global_target_size:
        payload.openai_warm_pool_global_target_size ?? 30,
      openai_warm_pool_global_refill_below:
        payload.openai_warm_pool_global_refill_below ?? 10,
      openai_warm_pool_global_entry_ttl_seconds:
        payload.openai_warm_pool_global_entry_ttl_seconds ?? 300,
      openai_warm_pool_global_refill_cooldown_seconds:
        payload.openai_warm_pool_global_refill_cooldown_seconds ?? 60,
      openai_warm_pool_global_refill_interval_seconds:
        payload.openai_warm_pool_global_refill_interval_seconds ?? 300,
      openai_warm_pool_network_error_pool_size:
        payload.openai_warm_pool_network_error_pool_size ?? 3,
      openai_warm_pool_network_error_entry_ttl_seconds:
        payload.openai_warm_pool_network_error_entry_ttl_seconds ?? 120,
      openai_warm_pool_probe_max_candidates:
        payload.openai_warm_pool_probe_max_candidates ?? 24,
      openai_warm_pool_probe_concurrency:
        payload.openai_warm_pool_probe_concurrency ?? 4,
      openai_warm_pool_probe_timeout_seconds:
        payload.openai_warm_pool_probe_timeout_seconds ?? 15,
      openai_warm_pool_probe_failure_cooldown_seconds:
        payload.openai_warm_pool_probe_failure_cooldown_seconds ?? 120,
      openai_warm_pool_startup_group_ids:
        payload.openai_warm_pool_startup_group_ids ?? [11],
      openai_warm_pool_release_inactive_startup_groups:
        payload.openai_warm_pool_release_inactive_startup_groups ?? false,
      openai_chat_image_object_storage:
        payload.openai_chat_image_object_storage ?? baseOpenAIChatImageObjectStorage,
    }));
    getWebSearchEmulationConfig.mockResolvedValue({
      enabled: false,
      providers: [],
    });
    updateWebSearchEmulationConfig.mockResolvedValue({
      enabled: false,
      providers: [],
    });
    testOpenAIChatImageObjectStorage.mockResolvedValue({
      ok: true,
      message: "object storage ok",
    });
    getOpenAIStreamRectifierAdaptiveModelStatuses.mockResolvedValue({
      items: [],
      global: {
        ...baseAdaptiveStatus,
        model: "all",
        upstream_model: "all",
      },
      total: 0,
      updated_at: baseAdaptiveStatus.updated_at,
    });
    getOpenAIStreamRectifierAdaptiveStatus.mockResolvedValue(baseAdaptiveStatus);
    getAdminApiKey.mockResolvedValue({
      exists: false,
      masked_key: "",
    });
    getOverloadCooldownSettings.mockResolvedValue({
      enabled: true,
      cooldown_minutes: 10,
    });
    getRateLimit429CooldownSettings.mockResolvedValue({
      enabled: true,
      cooldown_seconds: 5,
    });
    updateRateLimit429CooldownSettings.mockImplementation(async (payload) => payload);
    getStreamTimeoutSettings.mockResolvedValue({
      enabled: true,
      action: "temp_unsched",
      temp_unsched_minutes: 5,
      threshold_count: 3,
      threshold_window_minutes: 10,
    });
    getRectifierSettings.mockResolvedValue({
      enabled: true,
      thinking_signature_enabled: true,
      thinking_budget_enabled: true,
      apikey_signature_enabled: false,
      apikey_signature_patterns: [],
    });
    getBetaPolicySettings.mockResolvedValue({
      rules: [],
    });
    getUpstreamBillingProbeSettings.mockResolvedValue({
      enabled: true,
      interval_minutes: 30,
    });
    updateUpstreamBillingProbeSettings.mockImplementation(async (payload) => payload);
    getOllamaCloudUsageSettings.mockResolvedValue({
      enabled: false,
      interval_minutes: 60,
      debounce_minutes: 1,
    });
    updateOllamaCloudUsageSettings.mockImplementation(async (payload) => payload);
    getGroups.mockResolvedValue([
      {
        id: 11,
        name: "Warm Pool Group",
        platform: "openai",
        status: "active",
        subscription_type: "standard",
        rate_multiplier: 1,
        account_count: 2,
      },
      {
        id: 2,
        name: "Second Warm Pool Group",
        platform: "openai",
        status: "active",
        subscription_type: "standard",
        rate_multiplier: 1,
        account_count: 1,
      },
    ]);
    getAllWithCount.mockResolvedValue([]);
    listProxies.mockResolvedValue({ items: [] });
    getProviders.mockResolvedValue({ data: [] });
    fetchPublicSettings.mockResolvedValue(undefined);
    adminSettingsFetch.mockResolvedValue(undefined);
  });

  it("places request configuration first in the gateway tab with a labelled selector and tooltip", async () => {
    const wrapper = mountView();
    await flushPromises();
    await openGatewayTab(wrapper);

    const card = wrapper.get('[data-testid="gateway-request-settings"]');
    expect(card.element.parentElement?.firstElementChild).toBe(card.element);
    expect(card.element.nextElementSibling?.querySelector("h2")?.textContent?.trim())
      .toBe("admin.settings.overloadCooldown.title");
    expect(card.get("h2").text()).toBe("admin.settings.requestConfig.title");
    expect(card.get('label[for="connection-pool-mode"]').text())
      .toBe("admin.settings.requestConfig.connectionPool");
    expect(card.get("#connection-pool-mode").attributes("aria-label"))
      .toBe("admin.settings.requestConfig.connectionPool");
    expect(card.find('button[type="submit"]').exists()).toBe(false);
    expect(card.find("p").exists()).toBe(false);

    const help = card.get('button[aria-label="admin.settings.requestConfig.connectionPoolHelp"]');
    await help.trigger("focusin");
    const tooltipId = help.attributes("aria-describedby");
    expect(tooltipId).toBeTruthy();
    expect(document.getElementById(tooltipId)?.textContent)
      .toContain("admin.settings.requestConfig.connectionPoolHint");
    wrapper.unmount();
  });

  it.each([
    { value: false, mode: "upstream" },
    { value: true, mode: "group" },
    { value: undefined, mode: "upstream" },
    { value: "false", mode: "upstream" },
  ])("loads connection pool setting $value as $mode", async ({ value, mode }) => {
    getSettings.mockResolvedValueOnce({
      ...baseSettingsResponse,
      ...(value === undefined ? {} : { connection_pool_group_sharing_enabled: value }),
    });
    const wrapper = mountView();
    await flushPromises();
    await openGatewayTab(wrapper);

    const select = wrapper.get<HTMLSelectElement>("#connection-pool-mode");
    expect(select.element.value).toBe(mode);
    expect(select.findAll("option").map(option => option.text())).toEqual([
      "admin.settings.requestConfig.upstream",
      "admin.settings.requestConfig.groupSharing",
    ]);
    wrapper.unmount();
  });

  it.each([
    { initial: false, mode: "group", enabled: true },
    { initial: true, mode: "upstream", enabled: false },
  ])("saves connection pool $mode as a boolean through the shared save and reloads it", async ({ initial, mode, enabled }) => {
    let saved = initial;
    getSettings.mockImplementation(async () => ({
      ...baseSettingsResponse,
      connection_pool_group_sharing_enabled: saved,
    }));
    updateSettings.mockImplementation(async (payload) => {
      saved = payload.connection_pool_group_sharing_enabled;
      return { ...baseSettingsResponse, ...payload };
    });
    const wrapper = mountView();
    await flushPromises();
    await openGatewayTab(wrapper);
    await wrapper.get("#connection-pool-mode").setValue(mode);
    await wrapper.get("form").trigger("submit.prevent");
    await flushPromises();

    expect(updateSettings).toHaveBeenCalledOnce();
    expect(updateSettings.mock.calls[0]?.[0]).toMatchObject({
      connection_pool_group_sharing_enabled: enabled,
      registration_enabled: baseSettingsResponse.registration_enabled,
      openai_ttft_mode: baseSettingsResponse.openai_ttft_mode,
      enable_fingerprint_unification: baseSettingsResponse.enable_fingerprint_unification,
    });
    expect(updateOpenAISettings).not.toHaveBeenCalled();
    expect(showSuccess).toHaveBeenCalledWith("admin.settings.settingsSaved");
    wrapper.unmount();

    const reloaded = mountView();
    await flushPromises();
    await openGatewayTab(reloaded);
    expect(reloaded.get<HTMLSelectElement>("#connection-pool-mode").element.value).toBe(mode);
    reloaded.unmount();
  });

  it("uses the save response to refill the connection pool selector", async () => {
    updateSettings.mockResolvedValueOnce({
      ...baseSettingsResponse,
      connection_pool_group_sharing_enabled: false,
    });
    const wrapper = mountView();
    await flushPromises();
    await openGatewayTab(wrapper);
    await wrapper.get("#connection-pool-mode").setValue("group");
    await wrapper.get("form").trigger("submit.prevent");
    await flushPromises();

    expect(getPanelRateLimitSettings).toHaveBeenCalled();
    expect(wrapper.text()).toContain("admin.settings.panelRateLimit.title");
    expect(wrapper.text()).toContain("admin.settings.panelRateLimit.proxySafeNote");

    const userRpmInput = wrapper.find('[data-testid="panel-rate-limit-user-rpm"]');
    expect(userRpmInput.exists()).toBe(true);
    await userRpmInput.setValue("120");

  it("keeps connection pool selection on save failure and reports no success", async () => {
    updateSettings.mockRejectedValueOnce(new Error("save failed"));
    const wrapper = mountView();
    await flushPromises();
    await openGatewayTab(wrapper);
    await wrapper.get("#connection-pool-mode").setValue("group");
    await wrapper.get("form").trigger("submit.prevent");
    await flushPromises();

    expect(wrapper.get<HTMLSelectElement>("#connection-pool-mode").element.value).toBe("group");
    expect(showError).toHaveBeenCalledWith("error");
    expect(showSuccess).not.toHaveBeenCalled();
    wrapper.unmount();
  });

  it("provides connection pool labels and shared HTTP scope and refresh timing in both locales", () => {
    expect(zhSettings.settings.requestConfig).toMatchObject({
      title: "请求配置",
      connectionPool: "连接池配置",
      upstream: "上游（默认）",
      groupSharing: "本地分组共享",
    });
    for (const copy of [zhSettings.settings.requestConfig, enSettings.settings.requestConfig]) {
      expect(copy.connectionPoolHelp).toBeTruthy();
      expect(copy.connectionPoolHint).toContain("HTTP");
      expect(copy.connectionPoolHint).toContain("TLS");
      expect(copy.connectionPoolHint).toContain("60");
    }
    expect(zhSettings.settings.requestConfig.connectionPoolHint).toContain("保存后");
    expect(enSettings.settings.requestConfig.connectionPoolHint).toContain("After saving");
  });

  it('defaults Responses migration to the two GPT-6.2 tags when the dedicated setting is omitted', async () => {
    getSettings.mockResolvedValueOnce({ ...baseSettingsResponse, openai_responses_developer_prefix_models: [] });
    const wrapper = mountView();
    await flushPromises();
    await openOpenAITab(wrapper);
    const models = wrapper.get('[data-testid="openai-responses-developer-prefix-models"]');
    expect(models.findAll('span.inline-flex').map(tag => tag.text())).toEqual(['gpt-6.2-sol', 'gpt-6.2-astra']);
    await wrapper.get('form').trigger('submit.prevent');
    await flushPromises();
    expect(updateOpenAISettings.mock.calls[0]?.[0]).toMatchObject({
      openai_responses_developer_prefix_models: ['gpt-6.2-sol', 'gpt-6.2-astra'],
      openai_usage_probe_method: 'wham',
      openai_stream_response_header_rectifier_timeouts: [11, 13],
    });
    expect(updateSettings).not.toHaveBeenCalled();
    wrapper.unmount();
  });

  it.each([
    { stored: [' gpt-6.1-sol ', '', 'gpt-6.1-sol', 'GPT-Custom'], expected: ['gpt-6.1-sol', 'GPT-Custom'] },
    { stored: [], expected: [] },
  ])('loads and saves the configured Responses migration model list: $expected', async ({ stored, expected }) => {
    getOpenAISettings.mockResolvedValueOnce({ ...baseOpenAISettingsResponse, openai_responses_developer_prefix_models: stored });
    updateOpenAISettings.mockResolvedValueOnce({ openai_responses_developer_prefix_models: ['gpt-6.2-astra'] });
    const wrapper = mountView();
    await flushPromises();
    await openOpenAITab(wrapper);
    const form = wrapper.getComponent(SettingsOpenAIExtension).props('form');
    expect(form.openai_responses_developer_prefix_models).toEqual(expected);
    expect(wrapper.get('[data-testid="openai-responses-developer-prefix-models"]').findAll('span.inline-flex').map(tag => tag.text())).toEqual(expected);
    await wrapper.get('form').trigger('submit.prevent');
    await flushPromises();
    expect(updateOpenAISettings.mock.calls[0]?.[0].openai_responses_developer_prefix_models).toEqual(expected);
    expect(form.openai_responses_developer_prefix_models).toEqual(['gpt-6.2-astra']);
    wrapper.unmount();
  });

  it('selects Responses migration models from the OpenAI catalog and configured lists', async () => {
    getOpenAISettings.mockResolvedValueOnce({
      ...baseOpenAISettingsResponse,
      openai_free_model_ids: ['free-custom', 'shared-custom'],
      openai_paid_model_ids: ['paid-custom', 'shared-custom'],
      openai_excel_free_models: ['excel-free-custom'],
      openai_excel_paid_models: ['excel-paid-custom'],
    });
    const wrapper = mountView();
    await flushPromises();
    await openOpenAITab(wrapper);
    const extension = wrapper.getComponent(SettingsOpenAIExtension);
    const candidates = extension.props('responsesDeveloperPrefixModelOptions');
    expect(candidates).toEqual(expect.arrayContaining(['gpt-6.2-sol', 'gpt-6.2-astra', 'gpt-6.1-sol', 'free-custom', 'paid-custom', 'shared-custom', 'excel-free-custom', 'excel-paid-custom']));
    expect(candidates.filter(model => model === 'shared-custom')).toHaveLength(1);
    expect(candidates).not.toContain('claude-opus-5');
    const models = wrapper.get('[data-testid="openai-responses-developer-prefix-models"]');
    await models.get('input').trigger('focus');
    await models.get('input').setValue('paid-custom');
    await models.get('[data-testid="model-suggestion-paid-custom"]').trigger('mousedown');
    await wrapper.get('form').trigger('submit.prevent');
    await flushPromises();
    expect(updateOpenAISettings.mock.calls[0]?.[0].openai_responses_developer_prefix_models).toEqual(['gpt-6.2-sol', 'gpt-6.2-astra', 'paid-custom']);
    wrapper.unmount();
  });

    const masterToggle = wrapper.get('[data-testid="captcha-enabled-toggle"]');
    await masterToggle.setValue(true);
    // 默认选中 Turnstile
    expect(wrapper.text()).toContain("admin.settings.turnstile.siteKey");

    await wrapper.get('[data-testid="captcha-provider-tencent"]').trigger("click");
    await flushPromises();

    const card = wrapper
      .findAll(".card")
      .find((node) => node.text().includes("admin.settings.captcha.title"));
    expect(card).toBeDefined();
    expect(card!.text()).not.toContain("admin.settings.turnstile.siteKey");
    expect(card!.get('a[href="https://console.cloud.tencent.com/captcha"]').exists()).toBe(true);
    expect(card!.get('a[href="https://console.cloud.tencent.com/cam/capi"]').exists()).toBe(true);
    expect(
      card!.get('a[href="https://cloud.tencent.com/document/product/1110/36841"]').exists(),
    ).toBe(true);
    const inputs = card!.findAll("input").filter((input) => input.attributes("type") !== "checkbox");
    await inputs[0]!.setValue("123456789");
    await inputs[1]!.setValue("app-secret-value");
    await inputs[2]!.setValue("cloud-secret-id-value");
    await inputs[3]!.setValue("cloud-secret-key-value");

    await wrapper.find("form").trigger("submit.prevent");
    await flushPromises();

    expect(updateSettings).toHaveBeenCalledWith(
      expect.objectContaining({
        turnstile_enabled: false,
        tencent_captcha_enabled: true,
        aliyun_captcha_enabled: false,
        tencent_captcha_app_id: "123456789",
        tencent_captcha_app_secret_key: "app-secret-value",
        tencent_captcha_cloud_secret_id: "cloud-secret-id-value",
        tencent_captcha_cloud_secret_key: "cloud-secret-key-value",
        tencent_captcha_region: "cn",
      }),
    );
  });

  it("腾讯天御切换到国际站后保存站点并更新控制台入口", async () => {
    const wrapper = mountView();
    await flushPromises();
    await openSecurityTab(wrapper);

    await wrapper.get('[data-testid="captcha-enabled-toggle"]').setValue(true);
    await wrapper.get('[data-testid="captcha-provider-tencent"]').trigger("click");
    await wrapper.get('[data-testid="tencent-captcha-region-intl"]').trigger("click");

    const card = wrapper
      .findAll(".card")
      .find((node) => node.text().includes("admin.settings.captcha.title"));
    expect(card).toBeDefined();
    expect(card!.get('a[href="https://console.tencentcloud.com/captcha/graphical"]').exists()).toBe(
      true,
    );
    expect(card!.get('a[href="https://console.tencentcloud.com/cam/capi"]').exists()).toBe(true);

    await wrapper.find("form").trigger("submit.prevent");
    await flushPromises();

    expect(updateSettings).toHaveBeenCalledWith(
      expect.objectContaining({
        tencent_captcha_enabled: true,
        tencent_captcha_region: "intl",
      }),
    );
  });

  it("人机验证切换到阿里云并保存配置", async () => {
    const wrapper = mountView();
    await flushPromises();
    await openSecurityTab(wrapper);

    const masterToggle = wrapper.get('[data-testid="captcha-enabled-toggle"]');
    await masterToggle.setValue(true);

    await wrapper.get('[data-testid="captcha-provider-aliyun"]').trigger("click");
    await flushPromises();

    const card = wrapper
      .findAll(".card")
      .find((node) => node.text().includes("admin.settings.captcha.title"));
    expect(card).toBeDefined();
    expect(card!.text()).toContain("admin.settings.aliyunCaptcha.region");
    expect(card!.text()).not.toContain("admin.settings.turnstile.siteKey");
    const inputs = card!.findAll("input").filter((input) => input.attributes("type") !== "checkbox");
    await inputs[0]!.setValue("prefix-1");
    await inputs[1]!.setValue("scene-1");
    await inputs[2]!.setValue("ak-id");
    await inputs[3]!.setValue("ak-secret-value");

    await wrapper.find("form").trigger("submit.prevent");
    await flushPromises();

    expect(updateSettings).toHaveBeenCalledWith(
      expect.objectContaining({
        turnstile_enabled: false,
        tencent_captcha_enabled: false,
        aliyun_captcha_enabled: true,
        aliyun_captcha_prefix: "prefix-1",
        aliyun_captcha_scene_id: "scene-1",
        aliyun_captcha_access_key_id: "ak-id",
        aliyun_captcha_access_key_secret: "ak-secret-value",
        aliyun_captcha_region: "cn",
      }),
    );
  });

  it("关闭人机验证总开关会同时关闭所有服务商", async () => {
    getSettings.mockResolvedValueOnce({
      ...baseSettingsResponse,
      tencent_captcha_enabled: true,
      tencent_captcha_app_id: "123456789",
      tencent_captcha_app_secret_key_configured: true,
      tencent_captcha_cloud_secret_id_configured: true,
      tencent_captcha_cloud_secret_key_configured: true,
    });
    const wrapper = mountView();
    await flushPromises();
    await openSecurityTab(wrapper);

    const masterToggle = wrapper.get('[data-testid="captcha-enabled-toggle"]');
    expect((masterToggle.element as HTMLInputElement).checked).toBe(true);
    // 加载后选中项跟随已启用的服务商
    expect(wrapper.text()).toContain("admin.settings.tencentCaptcha.appId");

    await masterToggle.setValue(false);
    await wrapper.find("form").trigger("submit.prevent");
    await flushPromises();

    expect(updateSettings).toHaveBeenCalledWith(
      expect.objectContaining({
        turnstile_enabled: false,
        tencent_captcha_enabled: false,
        aliyun_captcha_enabled: false,
      }),
    );
  });

  it("disables passkey sign-in when the RP configuration is unavailable", async () => {
    getSettings.mockResolvedValueOnce({
      ...baseSettingsResponse,
      passkey_enabled: false,
      passkey_configured: false,
      passkey_rp_id: "",
      passkey_rp_origins: [],
    });
    const wrapper = mountView();

    await flushPromises();
    await openSecurityTab(wrapper);

    const settings = wrapper.get('[data-testid="passkey-settings"]');
    expect(settings.get('[data-testid="passkey-toggle"]').attributes("disabled")).toBeDefined();
    const status = settings.get('[data-testid="passkey-config-status"]');
    expect(status.text()).toContain(
      "admin.settings.security.passkeyNotConfigured",
    );
    expect(status.text()).toContain("webauthn.enabled");
    expect(status.text()).toContain("webauthn.rp_id");
    expect(status.text()).toContain("webauthn.rp_origins");
    expect(status.text()).toContain("然后重启服务");
  });

  it("loads, edits, validates, and saves forwarded client-IP headers", async () => {
    getSettings.mockResolvedValueOnce({
      ...baseSettingsResponse,
      api_key_acl_trust_forwarded_ip: false,
      forwarded_client_ip_headers: ["cf-connecting-ip", "X-Real-IP"],
    });
    const wrapper = mountView();

    await flushPromises();
    await openSecurityTab(wrapper);

    const card = wrapper
      .findAll(".card")
      .find((node) => node.text().includes("admin.settings.apiKeyAcl.title"));
    expect(card).toBeDefined();
    const toggle = card!.get('input[type="checkbox"]');
    expect((toggle.element as HTMLInputElement).checked).toBe(false);
    expect(card!.find('[data-testid="forwarded-client-ip-headers-input"]').exists()).toBe(false);

    await toggle.setValue(true);
    expect(card!.findAll('[data-testid="forwarded-client-ip-header-tag"]')).toHaveLength(2);
    expect(card!.text()).toContain("Cf-Connecting-Ip");
    expect(card!.text()).toContain("X-Real-Ip");
    showError.mockClear();

    const input = card!.get('[data-testid="forwarded-client-ip-headers-input"]');
    await input.setValue("x-client-ip");
    await input.trigger("keydown", { key: "Enter" });
    await input.setValue("X-CLIENT-IP");
    await input.trigger("keydown", { key: "Enter" });
    await input.setValue("invalid header");
    await input.trigger("keydown", { key: "Enter" });
    expect(showError).toHaveBeenCalledTimes(1);
    expect(card!.findAll('[data-testid="forwarded-client-ip-header-tag"]')).toHaveLength(3);

    const realIpTag = card!
      .findAll('[data-testid="forwarded-client-ip-header-tag"]')
      .find((tag) => tag.text().includes("X-Real-Ip"));
    expect(realIpTag).toBeDefined();
    await realIpTag!.get("button").trigger("click");
    expect(card!.text()).not.toContain("X-Real-Ip");

    await toggle.setValue(false);
    expect(card!.find('[data-testid="forwarded-client-ip-headers-input"]').exists()).toBe(false);
    await toggle.setValue(true);
    expect(card!.text()).toContain("X-Client-Ip");

    await wrapper.find("form").trigger("submit.prevent");
    await flushPromises();

    expect(updateSettings).toHaveBeenCalledWith(
      expect.objectContaining({
        api_key_acl_trust_forwarded_ip: true,
        forwarded_client_ip_headers: ["Cf-Connecting-Ip", "X-Client-Ip"],
      }),
    );
  });

  it("loads, edits, and saves recharge bonus tiers and the notice", async () => {
    getSettings.mockResolvedValueOnce({
      ...baseSettingsResponse,
      payment_recharge_bonus_tiers: [
        { min_amount: 500, bonus_percent: 30 },
        { min_amount: 100, bonus_percent: 20 },
      ],
      payment_recharge_bonus_notice: "满 100 送 20%",
    });
    const wrapper = mountView();

    await flushPromises();
    await openPaymentTab(wrapper);

    // 回填按阈值升序，并渲染区间预览（首段为「不赠送」）
    let rows = wrapper.findAll('[data-testid="recharge-bonus-tier-row"]');
    expect(rows).toHaveLength(2);
    const minValue = (row: (typeof rows)[number]) =>
      (row.get('[data-testid="recharge-bonus-tier-min-input"]').element as HTMLInputElement).value;
    expect(minValue(rows[0]!)).toBe("100");
    expect(minValue(rows[1]!)).toBe("500");
    expect(wrapper.get('[data-testid="recharge-bonus-tier-preview"]').text()).toContain(
      "admin.settings.payment.rechargeBonus.previewRangeNone",
    );

    await wrapper.get('[data-testid="recharge-bonus-tier-add"]').trigger("click");
    rows = wrapper.findAll('[data-testid="recharge-bonus-tier-row"]');
    expect(rows).toHaveLength(3);
    expect(rows[2]!.find('[data-testid="recharge-bonus-tier-incomplete"]').exists()).toBe(true);

    // 与已有档位重复的阈值行内报错，改成新阈值后消失
    await rows[2]!.get('[data-testid="recharge-bonus-tier-min-input"]').setValue("100");
    await rows[2]!.get('[data-testid="recharge-bonus-tier-percent-input"]').setValue("25");
    rows = wrapper.findAll('[data-testid="recharge-bonus-tier-row"]');
    expect(rows[2]!.find('[data-testid="recharge-bonus-tier-error"]').exists()).toBe(true);
    await rows[2]!.get('[data-testid="recharge-bonus-tier-min-input"]').setValue("1000");
    rows = wrapper.findAll('[data-testid="recharge-bonus-tier-row"]');
    expect(rows[2]!.find('[data-testid="recharge-bonus-tier-error"]').exists()).toBe(false);

    // 切到折扣模式：百分比 ≥ 100 行内报错，改回 < 100 后消失
    await wrapper.get('[data-testid="recharge-bonus-mode-discount"]').trigger("click");
    rows = wrapper.findAll('[data-testid="recharge-bonus-tier-row"]');
    await rows[2]!.get('[data-testid="recharge-bonus-tier-percent-input"]').setValue("100");
    rows = wrapper.findAll('[data-testid="recharge-bonus-tier-row"]');
    expect(rows[2]!.get('[data-testid="recharge-bonus-tier-error"]').text()).toContain("invalidDiscountPercent");
    await rows[2]!.get('[data-testid="recharge-bonus-tier-percent-input"]').setValue("25");
    rows = wrapper.findAll('[data-testid="recharge-bonus-tier-row"]');
    expect(rows[2]!.find('[data-testid="recharge-bonus-tier-error"]').exists()).toBe(false);
    expect(wrapper.get('[data-testid="recharge-bonus-tier-preview"]').text()).toContain(
      "admin.settings.payment.rechargeBonus.previewRangeDiscount",
    );

    const notice = wrapper.get('[data-testid="recharge-bonus-notice-input"]');
    expect((notice.element as HTMLTextAreaElement).value).toBe("满 100 送 20%");
    await notice.setValue("**新活动**");

    await wrapper.find("form").trigger("submit.prevent");
    await flushPromises();

    expect(updateSettings).toHaveBeenCalledWith(
      expect.objectContaining({
        payment_recharge_bonus_tiers: [
          { min_amount: 100, bonus_percent: 20 },
          { min_amount: 500, bonus_percent: 30 },
          { min_amount: 1000, bonus_percent: 25 },
        ],
        payment_recharge_bonus_mode: "discount",
        payment_recharge_bonus_notice: "**新活动**",
      }),
    );
  });

  it("drops incomplete recharge bonus rows and submits an empty list when cleared", async () => {
    getSettings.mockResolvedValueOnce({
      ...baseSettingsResponse,
      payment_recharge_bonus_tiers: [{ min_amount: 100, bonus_percent: 20 }],
    });
    const wrapper = mountView();

    await flushPromises();
    await openPaymentTab(wrapper);

    await wrapper.get('[data-testid="recharge-bonus-tier-remove"]').trigger("click");
    await wrapper.get('[data-testid="recharge-bonus-tier-add"]').trigger("click");
    expect(wrapper.findAll('[data-testid="recharge-bonus-tier-row"]')).toHaveLength(1);

    await wrapper.find("form").trigger("submit.prevent");
    await flushPromises();

    expect(updateSettings).toHaveBeenCalledWith(
      expect.objectContaining({ payment_recharge_bonus_tiers: [] }),
    );
  });

  it("links the payment docs and uses platform and image generation icons", async () => {
    const zhPaymentDoc = readFileSync("../docs/PAYMENT_CN.md", "utf8");
    const enPaymentDoc = readFileSync("../docs/PAYMENT.md", "utf8");
    expect(zhPaymentDoc).toContain("## 支持的支付方式");
    expect(enPaymentDoc).toContain("## Supported Payment Methods");

    localeRef.value = "zh-CN";
    const wrapper = mountView();

    await flushPromises();
    await openPaymentTab(wrapper);

    const guideLink = wrapper
      .findAll("a")
      .find((node) => node.text().includes("查看支付配置说明"));
    const methodsLink = wrapper
      .findAll("a")
      .find((node) => node.text().includes("查看支持的支付方式"));

    expect(guideLink).toBeDefined();
    expect(methodsLink).toBeDefined();
    expect(guideLink?.attributes("href")).toBe(
      "https://github.com/Wei-Shaw/sub2api/blob/main/docs/PAYMENT_CN.md",
    );
    expect(methodsLink?.attributes("href")).toBe(
      "https://github.com/Wei-Shaw/sub2api/blob/main/docs/PAYMENT_CN.md#支持的支付方式",
    );

    localeRef.value = "en-US";
    const enWrapper = mountView();
    try {
      await flushPromises();
      await openPaymentTab(enWrapper);

      const enGuideLink = enWrapper
        .findAll("a")
        .find((node) => node.text().includes("查看支付配置说明"));
      const enMethodsLink = enWrapper
        .findAll("a")
        .find((node) => node.text().includes("查看支持的支付方式"));
      expect(enGuideLink?.attributes("href")).toBe(
        "https://github.com/Wei-Shaw/sub2api/blob/main/docs/PAYMENT.md",
      );
      expect(enMethodsLink?.attributes("href")).toBe(
        "https://github.com/Wei-Shaw/sub2api/blob/main/docs/PAYMENT.md#supported-payment-methods",
      );
    } finally {
      enWrapper.unmount();
      localeRef.value = "zh-CN";
    }

    const tabByLabel = (label: string) =>
      wrapper
        .findAll("button[role='tab']")
        .find((node) => node.text().includes(label));

    expect(
      tabByLabel("admin.settings.tabs.openai")
        ?.findComponent({ name: "PlatformIcon" })
        .props("platform"),
    ).toBe("openai");
    expect(
      tabByLabel("admin.settings.tabs.kiro")
        ?.findComponent({ name: "PlatformIcon" })
        .props("platform"),
    ).toBe("kiro");

    const fireflyTab = tabByLabel("admin.settings.tabs.firefly");
    expect(fireflyTab?.findComponent({ name: "Icon" }).props("name")).toBe("photo");
    expect(fireflyTab?.find('[data-testid="adobe-experience-cloud-icon"]').exists()).toBe(false);
    expect(fireflyTab?.findComponent({ name: "PlatformIcon" }).exists()).toBe(false);
    expect(wrapper.get('[data-testid="image-settings-tab-firefly"]').find('[data-testid="adobe-experience-cloud-icon"]').exists()).toBe(true);
  });

  it("blocks openai save when rectifier timeout arrays are invalid", async () => {
    const wrapper = mountView();

    await flushPromises();
    await openOpenAITab(wrapper);

    const setupState = wrapper.vm.$.setupState as any;
    setupState.form.openai_stream_response_header_rectifier_timeouts = [];
    setupState.form.openai_stream_first_token_rectifier_timeouts = [7, 9];
    showError.mockClear();

    await wrapper.get("form").trigger("submit.prevent");
    await flushPromises();

    expect(updateOpenAISettings).not.toHaveBeenCalled();
    expect(showError).toHaveBeenCalledTimes(1);
    expect(String(showError.mock.calls[0]?.[0] ?? "")).toContain(
      "admin.settings.openaiRectifier.responseHeaderTimeouts",
    );
  });

  it.each([
    ["openai_sticky_session_capacity_ratio", 0, "capacityRatioError"],
    ["openai_sticky_session_capacity_ratio", -1, "capacityRatioError"],
    ["openai_sticky_session_capacity_ratio", Infinity, "capacityRatioError"],
    ["openai_sticky_session_capacity_ratio", NaN, "capacityRatioError"],
    ["openai_sticky_session_capacity_ratio", "", "capacityRatioError"],
    ["openai_sticky_session_ttl_seconds", 0, "ttlError"],
    ["openai_sticky_session_ttl_seconds", 1.5, "ttlError"],
    ["openai_sticky_session_ttl_seconds", 604801, "ttlError"],
    ["openai_sticky_session_renewal_seconds", -1, "renewalError"],
    ["openai_sticky_session_renewal_seconds", 0.5, "renewalError"],
    ["openai_sticky_session_renewal_seconds", 604801, "renewalError"],
  ])("blocks invalid session setting %s=%s before saving", async (field, value, errorKey) => {
    const wrapper = mountView();
    await flushPromises();
    await openOpenAITab(wrapper);
    const setupState = wrapper.vm.$.setupState as any;
    setupState.form[field] = value;
    showError.mockClear();
    await wrapper.get("form").trigger("submit.prevent");
    await flushPromises();
    expect(updateOpenAISettings).not.toHaveBeenCalled();
    expect(showError).toHaveBeenCalledWith(`admin.settings.openaiScheduling.${errorKey}`);
  });

  it("saves subscription priority false flags and preserves them across modes", async () => {
    getOpenAISettings.mockResolvedValueOnce({ ...baseOpenAISettingsResponse,
      openai_scheduling_mode: "subscription_priority",
      openai_subscription_priority_reset_enabled: false,
      openai_subscription_priority_expiry_enabled: true,
    });
    const wrapper = mountView();
    await flushPromises();
    await openOpenAITab(wrapper);
    const state = wrapper.vm.$.setupState as any;
    expect(state.form.openai_subscription_priority_reset_enabled).toBe(false);
    expect(wrapper.find('[data-testid="openai-subscription-priority-options"]').exists()).toBe(true);
    state.form.openai_subscription_priority_expiry_enabled = false;
    await wrapper.get("form").trigger("submit.prevent");
    await flushPromises();
    expect(updateOpenAISettings).toHaveBeenCalledWith(expect.objectContaining({
      openai_scheduling_mode: "subscription_priority",
      openai_subscription_priority_reset_enabled: false,
      openai_subscription_priority_expiry_enabled: false,
    }));
    state.form.openai_scheduling_mode = "load_balance";
    await flushPromises();
    expect(wrapper.find('[data-testid="openai-subscription-priority-options"]').exists()).toBe(false);
    expect(state.form.openai_subscription_priority_reset_enabled).toBe(false);
    expect(state.form.openai_subscription_priority_expiry_enabled).toBe(false);
  });

  it("defaults model route blocking to disabled and supports adding, saving, disabling and clearing rules", async () => {
    const wrapper = mountView();
    await flushPromises();
    await openOpenAITab(wrapper);
    const state = wrapper.vm.$.setupState as any;
    expect(state.form.openai_model_router_block).toEqual({ enabled: false, rules: [] });
    expect(wrapper.get('[data-testid="openai-section-model-router-block"]').isVisible()).toBe(true);
    expect(wrapper.find('[data-testid="openai-model-router-block-rules"]').exists()).toBe(false);
    await wrapper.get('[data-testid="openai-model-router-block-enabled"]').setValue(true);
    expect(wrapper.find('[data-testid="openai-model-router-block-rules"]').exists()).toBe(true);
    expect(wrapper.find('[data-testid="openai-model-router-block-cooldown-hint"]').exists()).toBe(true);
    await wrapper.get('[data-testid="openai-model-router-block-add"]').trigger("click");
    expect(wrapper.get('[data-testid="openai-model-router-block-cooldown-minutes-0"]').element.parentElement?.textContent).toContain('admin.settings.openaiModelRouterBlock.cooldownMinutes');
    expect(wrapper.get('[data-testid="openai-model-router-block-remove-0"]').text()).toBe('-');
    expect(wrapper.get('[data-testid="openai-model-router-block-add-0"]').text()).toBe('+');
    expect(wrapper.get('[data-testid="openai-model-router-block-remove-0"]').attributes('title')).toBe('admin.settings.openaiModelRouterBlock.removeRule');
    expect(wrapper.get('[data-testid="openai-model-router-block-add-0"]').attributes('title')).toBe('admin.settings.openaiModelRouterBlock.addRule');
    await wrapper.get('[data-testid="openai-model-router-block-request-0"]').setValue("gpt-6-astra");
    await wrapper.get('[data-testid="openai-model-router-block-response-0"]').setValue("gpt-5.6-luna");
    await wrapper.get('[data-testid="openai-model-router-block-enabled"]').setValue(true);
    const rules = [{ request_model: "gpt-6-astra", response_model: "gpt-5.6-luna", cooldown_minutes: 0 }];
    await wrapper.get("form").trigger("submit.prevent");
    await flushPromises();
    expect(updateOpenAISettings).toHaveBeenLastCalledWith(expect.objectContaining({
      openai_model_router_block: { enabled: true, rules },
    }));
    await wrapper.get('[data-testid="openai-model-router-block-enabled"]').setValue(false);
    expect(wrapper.find('[data-testid="openai-model-router-block-rules"]').exists()).toBe(false);
    await wrapper.get("form").trigger("submit.prevent");
    await flushPromises();
    expect(updateOpenAISettings).toHaveBeenLastCalledWith(expect.objectContaining({
      openai_model_router_block: { enabled: false, rules },
    }));
    await wrapper.get('[data-testid="openai-model-router-block-enabled"]').setValue(true);
    await wrapper.get('[data-testid="openai-model-router-block-remove-0"]').trigger("click");
    expect(wrapper.get<HTMLButtonElement>('[data-testid="openai-model-router-block-add"]').element.disabled).toBe(false);
    await wrapper.get("form").trigger("submit.prevent");
    await flushPromises();
    expect(updateOpenAISettings).toHaveBeenLastCalledWith(expect.objectContaining({
      openai_model_router_block: { enabled: true, rules: [] },
    }));
    expect(updateSettings).not.toHaveBeenCalled();
    wrapper.unmount();
  });

  it.each([-1, 1.5, 1441])("rejects invalid model route cooldown minutes: %s", async (minutes) => {
    const wrapper = mountView();
    await flushPromises();
    await openOpenAITab(wrapper);
    await wrapper.get('[data-testid="openai-model-router-block-enabled"]').setValue(true);
    await wrapper.get('[data-testid="openai-model-router-block-add"]').trigger("click");
    await wrapper.get('[data-testid="openai-model-router-block-request-0"]').setValue("a");
    await wrapper.get('[data-testid="openai-model-router-block-response-0"]').setValue("b");
    await wrapper.get('[data-testid="openai-model-router-block-cooldown-minutes-0"]').setValue(minutes);
    await wrapper.get("form").trigger("submit.prevent");
    await flushPromises();
    expect(updateOpenAISettings).not.toHaveBeenCalled();
    expect(showError).toHaveBeenCalled();
    wrapper.unmount();
  });

  it("saves cooldown controls independently for each model route rule", async () => {
    const wrapper = mountView();
    await flushPromises();
    await openOpenAITab(wrapper);
    await wrapper.get('[data-testid="openai-model-router-block-enabled"]').setValue(true);
    for (let i = 0; i < 2; i++) {
      await wrapper.get(`[data-testid="openai-model-router-block-add${i ? '-0' : ''}"]`).trigger("click");
      await wrapper.get(`[data-testid="openai-model-router-block-request-${i}"]`).setValue(`a${i}`);
      await wrapper.get(`[data-testid="openai-model-router-block-response-${i}"]`).setValue("b");
      const input = wrapper.get<HTMLInputElement>(`[data-testid="openai-model-router-block-cooldown-minutes-${i}"]`);
      expect(input.element.disabled).toBe(false);
      expect(input.element.value).toBe("0");
      expect(input.element.parentElement?.parentElement?.querySelector(`[data-testid="openai-model-router-block-add-${i}"]`)).not.toBeNull();
      await input.setValue(i ? 0 : 35);
    }
    await wrapper.get("form").trigger("submit.prevent");
    await flushPromises();
    expect(updateOpenAISettings).toHaveBeenLastCalledWith(expect.objectContaining({
      openai_model_router_block: { enabled: true, rules: [
        { request_model: "a0", response_model: "b", cooldown_minutes: 35 },
        { request_model: "a1", response_model: "b", cooldown_minutes: 0 },
      ] },
    }));
    await wrapper.get('[data-testid="openai-model-router-block-remove-0"]').trigger("click");
    expect(wrapper.get<HTMLInputElement>('[data-testid="openai-model-router-block-request-0"]').element.value).toBe("a1");
    expect(wrapper.get<HTMLInputElement>('[data-testid="openai-model-router-block-cooldown-minutes-0"]').element.value).toBe("0");
    wrapper.unmount();
  });

  it("preserves zero cooldown minutes when reopening and saving rules", async () => {
    getOpenAISettings.mockResolvedValueOnce({ ...baseOpenAISettingsResponse, openai_model_router_block: {
      enabled: true, rules: [{ request_model: "a", response_model: "b", cooldown_minutes: 0 }, { request_model: "c", response_model: "d", cooldown_minutes: 0 }],
    } });
    const wrapper = mountView();
    await flushPromises();
    await openOpenAITab(wrapper);
    const expected = { enabled: true, rules: [
      { request_model: "a", response_model: "b", cooldown_minutes: 0 },
      { request_model: "c", response_model: "d", cooldown_minutes: 0 },
    ] };
    expect((wrapper.vm.$.setupState as any).form.openai_model_router_block).toEqual(expected);
    await wrapper.get("form").trigger("submit.prevent");
    await flushPromises();
    expect(updateOpenAISettings).toHaveBeenLastCalledWith(expect.objectContaining({ openai_model_router_block: expected }));
    wrapper.unmount();
  });

  it("loads and reapplies model route rules from the OpenAI endpoint", async () => {
    const config = { enabled: true, rules: [{ request_model: "Custom-MODEL", response_model: "custom-model", cooldown_minutes: 25 }, { request_model: "second", response_model: "other", cooldown_minutes: 0 }] };
    getSettings.mockResolvedValueOnce({ ...baseSettingsResponse, openai_model_router_block: { enabled: false, rules: [] } });
    getOpenAISettings.mockResolvedValueOnce({ ...baseOpenAISettingsResponse, openai_model_router_block: config });
    const wrapper = mountView();
    await flushPromises();
    await openOpenAITab(wrapper);
    expect(wrapper.get<HTMLInputElement>('[data-testid="openai-model-router-block-request-0"]').element.value).toBe("Custom-MODEL");
    await wrapper.get('[data-testid="openai-model-router-block-request-0"]').setValue("edited");
    expect(config.rules[0]?.request_model).toBe("Custom-MODEL");
    updateOpenAISettings.mockResolvedValueOnce({ ...baseOpenAISettingsResponse, openai_model_router_block: config });
    await wrapper.get("form").trigger("submit.prevent");
    await flushPromises();
    expect(wrapper.get<HTMLInputElement>('[data-testid="openai-model-router-block-request-0"]').element.value).toBe("Custom-MODEL");
    wrapper.unmount();
    getOpenAISettings.mockResolvedValueOnce({ ...baseOpenAISettingsResponse, openai_model_router_block: config });
    const reloaded = mountView();
    await flushPromises();
    expect((reloaded.vm.$.setupState as any).form.openai_model_router_block).toEqual(config);
    reloaded.unmount();
  });

  it.each(["", " leading", "trailing ", "a\nb", "a\u007fb", "a\u0085b", "\u3000model", "a".repeat(257), "模".repeat(86)])(
    "rejects invalid model route names without changing input: %j",
    async (model) => {
      const wrapper = mountView();
      await flushPromises();
      await openOpenAITab(wrapper);
      const state = wrapper.vm.$.setupState as any;
      await wrapper.get('[data-testid="openai-model-router-block-enabled"]').setValue(true);
      state.form.openai_model_router_block = { enabled: true, rules: [{ request_model: model, response_model: "valid", cooldown_minutes: 0 }] };
      await wrapper.get("form").trigger("submit.prevent");
      await flushPromises();
      expect(updateOpenAISettings).not.toHaveBeenCalled();
      expect(showError).toHaveBeenCalled();
      expect(wrapper.find('[data-testid="openai-model-router-block-error"]').exists()).toBe(true);
      expect(state.form.openai_model_router_block.rules[0].request_model).toBe(model);
      state.form.openai_model_router_block.rules[0] = { request_model: "valid", response_model: model, cooldown_minutes: 0 };
      await wrapper.get("form").trigger("submit.prevent");
      await flushPromises();
      expect(updateOpenAISettings).not.toHaveBeenCalled();
      wrapper.unmount();
    },
  );

  it("validates duplicate pairs and rule limits while preserving exact model names", async () => {
    const wrapper = mountView();
    await flushPromises();
    await openOpenAITab(wrapper);
    await wrapper.get('[data-testid="openai-model-router-block-enabled"]').setValue(true);
    const state = wrapper.vm.$.setupState as any;
    const pair = { request_model: "a", response_model: "b", cooldown_minutes: 0 };
    state.form.openai_model_router_block.rules = [{ ...pair }, { ...pair }];
    await wrapper.get("form").trigger("submit.prevent");
    await flushPromises();
    expect(updateOpenAISettings).not.toHaveBeenCalled();
    state.form.openai_model_router_block.rules = Array.from({ length: 101 }, (_, i) => ({ ...pair, request_model: `m-${i}` }));
    await wrapper.get("form").trigger("submit.prevent");
    await flushPromises();
    expect(updateOpenAISettings).not.toHaveBeenCalled();
    state.form.openai_model_router_block.rules.pop();
    await flushPromises();
    expect(wrapper.get<HTMLButtonElement>('[data-testid="openai-model-router-block-add-0"]').element.disabled).toBe(true);
    await wrapper.get("form").trigger("submit.prevent");
    await flushPromises();
    expect(updateOpenAISettings).toHaveBeenCalledTimes(1);
    const rules = [pair, { ...pair, request_model: "A" }, { ...pair, request_model: "b", response_model: "a" }, { ...pair, response_model: "a" }, { ...pair, request_model: "模".repeat(85) + "x", response_model: "x".repeat(256) }];
    state.form.openai_model_router_block.rules = rules;
    await wrapper.get("form").trigger("submit.prevent");
    await flushPromises();
    expect(updateOpenAISettings).toHaveBeenLastCalledWith(expect.objectContaining({ openai_model_router_block: { enabled: true, rules } }));
    wrapper.unmount();
  });

  it("provides matching Chinese and English model route blocking copy", () => {
    const zh = zhSettings.settings.openaiModelRouterBlock;
    const en = enSettings.settings.openaiModelRouterBlock;
    expect(Object.keys(zh).sort()).toEqual(Object.keys(en).sort());
    for (const value of [...Object.values(zh), ...Object.values(en)]) expect(value.length).toBeGreaterThan(0);
  });

  it("preserves default session parameters and accepts zero renewal", async () => {
    const wrapper = mountView();
    await flushPromises();
    await openOpenAITab(wrapper);
    const setupState = wrapper.vm.$.setupState as any;
    expect(setupState.form.openai_scheduling_mode).toBe("default");
    expect(setupState.form.openai_sticky_session_capacity_ratio).toBe(1.5);
    expect(setupState.form.openai_sticky_session_ttl_seconds).toBe(3600);
    expect(setupState.form.openai_sticky_session_renewal_seconds).toBe(3600);
    setupState.form.openai_sticky_session_renewal_seconds = 0;
    await wrapper.get("form").trigger("submit.prevent");
    await flushPromises();
    expect(updateOpenAISettings).toHaveBeenCalledWith(expect.objectContaining({
      openai_scheduling_mode: "default", openai_sticky_session_capacity_ratio: 1.5,
      openai_sticky_session_ttl_seconds: 3600, openai_sticky_session_renewal_seconds: 0,
    }));
  });

  it("normalizes warm pool startup group ids loaded from backend", async () => {
    getOpenAISettings.mockResolvedValueOnce({
      ...baseOpenAISettingsResponse,
      openai_usage_probe_method: "wham",
      openai_stream_response_header_rectifier_timeouts: [11, 13],
      openai_stream_first_token_rectifier_timeouts: [7, 9],
      openai_warm_pool_enabled: true,
      openai_warm_pool_startup_group_ids: [11, "2", 0, -1, 11, 3.5],
      openai_warm_pool_release_inactive_startup_groups: true,
    });

    const wrapper = mountView();

    await flushPromises();

    const setupState = wrapper.vm.$.setupState as any;
    expect(setupState.form.openai_warm_pool_startup_group_ids).toEqual([11, 2]);
  });

  it("defaults the sticky-session no-slot action to wait when omitted", async () => {
    const { openai_sticky_session_no_slot_action: _omitted, ...settingsWithoutAction } =
      baseOpenAISettingsResponse;
    getOpenAISettings.mockResolvedValueOnce(settingsWithoutAction);

    const wrapper = mountView();
    await flushPromises();

    const setupState = wrapper.vm.$.setupState as any;
    expect(setupState.form.openai_sticky_session_no_slot_action).toBe("wait");
  });

  it("loads and saves the sticky-session no-slot action", async () => {
    getOpenAISettings.mockResolvedValueOnce({
      ...baseOpenAISettingsResponse,
      openai_warm_pool_enabled: false,
      openai_sticky_session_no_slot_action: "switch_account",
    });

    const wrapper = mountView();
    await flushPromises();
    await openOpenAITab(wrapper);

    const actionSelect = wrapper.get<HTMLSelectElement>(
      '[data-testid="openai-sticky-session-no-slot-action"]',
    );
    expect(actionSelect.isVisible()).toBe(true);
    expect(actionSelect.element.value).toBe("switch_account");

    await actionSelect.setValue("exceed_concurrency");
    await wrapper.get("form").trigger("submit.prevent");
    await flushPromises();

    expect(updateOpenAISettings).toHaveBeenCalledWith(
      expect.objectContaining({
        openai_sticky_session_no_slot_action: "exceed_concurrency",
      }),
    );
  });
});

describe("admin SettingsView payment visible method controls", () => {
  beforeEach(() => {
    getSettings.mockReset();
    getOpenAISettings.mockReset();
    updateSettings.mockReset();
    updateOpenAISettings.mockReset();
    getOpenAIModelListAccounts.mockReset();
    syncOpenAIModelList.mockReset();
    testOpenAIChatImageObjectStorage.mockReset();
    getOpenAIStreamRectifierAdaptiveStatus.mockReset();
    getOpenAIStreamRectifierAdaptiveModelStatuses.mockReset();
    getWebSearchEmulationConfig.mockReset();

    updateWebSearchEmulationConfig.mockReset();
    getAdminApiKey.mockReset();
    getOverloadCooldownSettings.mockReset();
    getStreamTimeoutSettings.mockReset();
    getRectifierSettings.mockReset();
    getBetaPolicySettings.mockReset();
    getGroups.mockReset();
    getAllWithCount.mockReset();
    listProxies.mockReset();
    getProviders.mockReset();
    updateProvider.mockReset();
    createProvider.mockReset();
    deleteProvider.mockReset();
    fetchPublicSettings.mockReset();
    adminSettingsFetch.mockReset();
    showError.mockReset();
    showSuccess.mockReset();
    settingsFireFlyExtensionSave.mockReset();
    settingsKiroExtensionSave.mockReset();
    settingsIDEExtensionSave.mockReset();

    getSettings.mockResolvedValue({
      ...baseSettingsResponse,
      openai_usage_probe_method: "wham",
      openai_warm_pool_enabled: true,
      openai_warm_pool_startup_group_ids: [11],
      openai_warm_pool_release_inactive_startup_groups: true,
    });
    getOpenAISettings.mockResolvedValue({
      ...baseOpenAISettingsResponse,
    });
    getOpenAIModelListAccounts.mockResolvedValue([]);
    syncOpenAIModelList.mockImplementation(async () => ({
      ...baseOpenAISettingsResponse,
    }));
    updateSettings.mockImplementation(async (payload) => ({
      ...baseSettingsResponse,
      ...payload,
    }));
    updateOpenAISettings.mockImplementation(async (payload) => ({
      openai_usage_probe_method: payload.openai_usage_probe_method ?? "wham",
      openai_free_model_ids: payload.openai_free_model_ids ?? ["free-a"],
      openai_paid_model_ids: payload.openai_paid_model_ids ?? ["paid-a"],
      openai_image_stream_keepalive_enabled:
        payload.openai_image_stream_keepalive_enabled ?? true,
      openai_image_stream_keepalive_interval_seconds:
        payload.openai_image_stream_keepalive_interval_seconds ?? 10,
      openai_login_image_request_cooldown_seconds:
        payload.openai_login_image_request_cooldown_seconds ?? 60,
      openai_web_backend_config: payload.openai_web_backend_config ?? {
        timezone: "America/New_York",
        prompt_max_length: 1024,
        poll_timeout_seconds: 300,
        poll_min_interval_seconds: 10,
      },
      enable_openai_stream_rectifier:
        payload.enable_openai_stream_rectifier ?? true,
      enable_openai_stream_response_header_rectifier:
        payload.enable_openai_stream_response_header_rectifier ?? true,
      enable_openai_stream_first_token_rectifier:
        payload.enable_openai_stream_first_token_rectifier ?? true,
      openai_stream_response_header_rectifier_timeouts:
        payload.openai_stream_response_header_rectifier_timeouts ?? [11, 13],
      openai_stream_first_token_rectifier_timeouts:
        payload.openai_stream_first_token_rectifier_timeouts ?? [7, 9],
      enable_openai_stream_rectifier_adaptive:
        payload.enable_openai_stream_rectifier_adaptive ?? false,
      openai_stream_rectifier_adaptive:
        payload.openai_stream_rectifier_adaptive ?? baseAdaptiveSettings,
      openai_stream_rectifier_adaptive_status: baseAdaptiveStatus,
      openai_warm_pool_enabled: payload.openai_warm_pool_enabled ?? true,
      openai_sticky_session_no_slot_action:
        payload.openai_sticky_session_no_slot_action ?? "wait",
      openai_warm_pool_bucket_target_size:
        payload.openai_warm_pool_bucket_target_size ?? 10,
      openai_warm_pool_bucket_refill_below:
        payload.openai_warm_pool_bucket_refill_below ?? 3,
      openai_warm_pool_bucket_sync_fill_min:
        payload.openai_warm_pool_bucket_sync_fill_min ?? 1,
      openai_warm_pool_bucket_entry_ttl_seconds:
        payload.openai_warm_pool_bucket_entry_ttl_seconds ?? 30,
      openai_warm_pool_bucket_refill_cooldown_seconds:
        payload.openai_warm_pool_bucket_refill_cooldown_seconds ?? 15,
      openai_warm_pool_bucket_refill_interval_seconds:
        payload.openai_warm_pool_bucket_refill_interval_seconds ?? 30,
      openai_warm_pool_global_target_size:
        payload.openai_warm_pool_global_target_size ?? 30,
      openai_warm_pool_global_refill_below:
        payload.openai_warm_pool_global_refill_below ?? 10,
      openai_warm_pool_global_entry_ttl_seconds:
        payload.openai_warm_pool_global_entry_ttl_seconds ?? 300,
      openai_warm_pool_global_refill_cooldown_seconds:
        payload.openai_warm_pool_global_refill_cooldown_seconds ?? 60,
      openai_warm_pool_global_refill_interval_seconds:
        payload.openai_warm_pool_global_refill_interval_seconds ?? 300,
      openai_warm_pool_network_error_pool_size:
        payload.openai_warm_pool_network_error_pool_size ?? 3,
      openai_warm_pool_network_error_entry_ttl_seconds:
        payload.openai_warm_pool_network_error_entry_ttl_seconds ?? 120,
      openai_warm_pool_probe_max_candidates:
        payload.openai_warm_pool_probe_max_candidates ?? 24,
      openai_warm_pool_probe_concurrency:
        payload.openai_warm_pool_probe_concurrency ?? 4,
      openai_warm_pool_probe_timeout_seconds:
        payload.openai_warm_pool_probe_timeout_seconds ?? 15,
      openai_warm_pool_probe_failure_cooldown_seconds:
        payload.openai_warm_pool_probe_failure_cooldown_seconds ?? 120,
      openai_warm_pool_startup_group_ids:
        payload.openai_warm_pool_startup_group_ids ?? [11],
      openai_warm_pool_release_inactive_startup_groups:
        payload.openai_warm_pool_release_inactive_startup_groups ?? false,
      openai_chat_image_object_storage:
        payload.openai_chat_image_object_storage ?? baseOpenAIChatImageObjectStorage,
    }));
    getWebSearchEmulationConfig.mockResolvedValue({
      enabled: false,
      providers: [],
    });
    updateWebSearchEmulationConfig.mockResolvedValue({
      enabled: false,
      providers: [],
    });
    testOpenAIChatImageObjectStorage.mockResolvedValue({
      ok: true,
      message: "object storage ok",
    });
    getOpenAIStreamRectifierAdaptiveModelStatuses.mockResolvedValue({
      items: [],
      global: {
        ...baseAdaptiveStatus,
        model: "all",
        upstream_model: "all",
      },
      total: 0,
      updated_at: baseAdaptiveStatus.updated_at,
    });
    getOpenAIStreamRectifierAdaptiveStatus.mockResolvedValue(baseAdaptiveStatus);
    getAdminApiKey.mockResolvedValue({
      exists: false,
      masked_key: "",
    });
    getOverloadCooldownSettings.mockResolvedValue({
      enabled: true,
      cooldown_minutes: 10,
    });
    getStreamTimeoutSettings.mockResolvedValue({
      enabled: true,
      action: "temp_unsched",
      temp_unsched_minutes: 5,
      threshold_count: 3,
      threshold_window_minutes: 10,
    });
    getRectifierSettings.mockResolvedValue({
      enabled: true,
      thinking_signature_enabled: true,
      thinking_budget_enabled: true,
      apikey_signature_enabled: false,
      apikey_signature_patterns: [],
    });
    getBetaPolicySettings.mockResolvedValue({
      rules: [],
    });
    getGroups.mockResolvedValue([
      {
        id: 11,
        name: "Warm Pool Group",
        platform: "openai",
        status: "active",
        subscription_type: "standard",
        rate_multiplier: 1,
        account_count: 2,
      },
    ]);
    getAllWithCount.mockResolvedValue([]);
    listProxies.mockResolvedValue({
      items: [],
    });
    getProviders.mockResolvedValue({
      data: [],
    });
    fetchPublicSettings.mockResolvedValue(undefined);
    adminSettingsFetch.mockResolvedValue(undefined);
  });

  it("does not render legacy visible payment method controls", async () => {
    const wrapper = mountView();

    await flushPromises();
    await openPaymentTab(wrapper);

    expect(wrapper.text()).not.toContain("可见方式");
    expect(wrapper.text()).not.toContain("支付来源");
  });

  it("does not submit legacy visible payment method settings", async () => {
    const wrapper = mountView();

    await flushPromises();
    await openPaymentTab(wrapper);
    await wrapper.find("form").trigger("submit.prevent");
    await flushPromises();

    expect(updateSettings).toHaveBeenCalledTimes(1);
    const payload = updateSettings.mock.calls[0]?.[0];
    expect(payload).not.toHaveProperty("payment_visible_method_alipay_source");
    expect(payload).not.toHaveProperty("payment_visible_method_wxpay_source");
    expect(payload).not.toHaveProperty("payment_visible_method_alipay_enabled");
    expect(payload).not.toHaveProperty("payment_visible_method_wxpay_enabled");
  });

  it("keeps generic settings available when dedicated OpenAI settings fail to load", async () => {
    getSettings.mockResolvedValueOnce({
      ...baseSettingsResponse,
      site_name: "Control Center",
      openai_usage_probe_method: undefined,
    });
    getOpenAISettings.mockRejectedValueOnce(new Error("openai settings failed"));

    const wrapper = mountView();

    await flushPromises();

    expect(getSettings).toHaveBeenCalledTimes(1);
    expect(getOpenAISettings).toHaveBeenCalledTimes(1);
    expect(getWebSearchEmulationConfig).toHaveBeenCalledTimes(1);
    expect(
      (
        wrapper.get('input[placeholder="admin.settings.site.siteNamePlaceholder"]')
          .element as HTMLInputElement
      ).value,
    ).toBe("Control Center");
    expect(wrapper.get('button[type="submit"]').attributes("disabled")).toBeUndefined();

    await openOpenAITab(wrapper);

    expect(
      (
        wrapper.get('[data-testid="openai-image-backend-default-model"]')
          .element as HTMLInputElement
      ).value,
    ).toBe("auto");
    expect((wrapper.vm.$.setupState as any).form.openai_usage_probe_method).toBe("wham");
    expect((wrapper.vm.$.setupState as any).form.openai_image_backend_config).toEqual({
      timezone: "America/New_York",
      prompt_max_length: 1024,
      poll_timeout_seconds: 300,
      poll_min_interval_seconds: 10,
    });
  });

  it("blocks saving duplicate image backend mapping sources", async () => {
    const wrapper = mountView();

    await flushPromises();
    await openOpenAITab(wrapper);

    const addMappingButton = findButtonByText(wrapper, '添加映射');

    expect(addMappingButton).toBeDefined();
    await addMappingButton?.trigger('click');
    await addMappingButton?.trigger('click');
    await flushPromises();

    await wrapper
      .get('[data-testid="openai-image-backend-request-model-0"]')
      .setValue('gpt-image-2');
    await wrapper
      .get('[data-testid="openai-image-backend-target-model-0"]')
      .setValue('auto');
    await wrapper
      .get('[data-testid="openai-image-backend-request-model-1"]')
      .setValue('  gpt-image-2  ');
    await wrapper
      .get('[data-testid="openai-image-backend-target-model-1"]')
      .setValue('gpt-5.4');

    await wrapper.find('form').trigger('submit.prevent');
    await flushPromises();

    expect(showError).toHaveBeenCalledWith('图片模型映射存在重复请求模型：gpt-image-2');
    expect(updateOpenAISettings).not.toHaveBeenCalled();
  });

  it("removes image backend mapping rows before save", async () => {
    getOpenAISettings.mockResolvedValueOnce({
      ...baseOpenAISettingsResponse,
      openai_web_backend_model_mapping: {
        default_model: "auto",
        model_mapping: {
          "gpt-image-1.5": "auto",
          "gpt-image-2": "gpt-5.4",
        },
      },
    });

    const wrapper = mountView();

    await flushPromises();
    await openOpenAITab(wrapper);

    expect(
      (
        wrapper.get('[data-testid="openai-image-backend-request-model-0"]')
          .element as HTMLInputElement
      ).value,
    ).toBe("gpt-image-1.5");
    expect(
      (
        wrapper.get('[data-testid="openai-image-backend-request-model-1"]')
          .element as HTMLInputElement
      ).value,
    ).toBe("gpt-image-2");

    const firstRowDeleteButton = wrapper
      .get('[data-testid="openai-image-backend-request-model-0"]')
      .element.closest('.grid')
      ?.querySelector('button');

    expect(firstRowDeleteButton).not.toBeNull();
    (firstRowDeleteButton as HTMLButtonElement).click();
    await flushPromises();

    expect(
      (
        wrapper.get('[data-testid="openai-image-backend-request-model-0"]')
          .element as HTMLInputElement
      ).value,
    ).toBe("gpt-image-2");
    expect(
      wrapper.find('[data-testid="openai-image-backend-request-model-1"]').exists(),
    ).toBe(false);

    await wrapper.find("form").trigger("submit.prevent");
    await flushPromises();

    const payload = updateOpenAISettings.mock.calls[0]?.[0] as Record<string, unknown>;
    expect(payload).toEqual(
      expect.objectContaining({
        openai_web_backend_model_mapping: {
          default_model: "auto",
          model_mapping: {
            "gpt-image-2": "gpt-5.4",
          },
        },
      }),
    );
    expect(payload).not.toHaveProperty("openai_image_backend_model_mapping");
    expect(payload).not.toHaveProperty("openai_image_backend_config");
  });

  it("applies all image backend mapping presets", async () => {
    const wrapper = mountView();

    await flushPromises();
    await openOpenAITab(wrapper);

    const image15PresetButton = findButtonByText(wrapper, 'Image 1.5 → auto');
    const image2PresetButton = findButtonByText(wrapper, 'Image 2 → GPT-5.4');
    const allImagesPresetButton = findButtonByText(wrapper, '全部图片 → auto');

    expect(image15PresetButton).toBeDefined();
    expect(image2PresetButton).toBeDefined();
    expect(allImagesPresetButton).toBeDefined();

    await image15PresetButton?.trigger('click');
    await image2PresetButton?.trigger('click');
    await allImagesPresetButton?.trigger('click');
    await flushPromises();

    expect(
      (
        wrapper.get('[data-testid="openai-image-backend-request-model-0"]')
          .element as HTMLInputElement
      ).value,
    ).toBe('gpt-image-1.5');
    expect(
      (
        wrapper.get('[data-testid="openai-image-backend-target-model-0"]')
          .element as HTMLInputElement
      ).value,
    ).toBe('auto');
    expect(
      (
        wrapper.get('[data-testid="openai-image-backend-request-model-1"]')
          .element as HTMLInputElement
      ).value,
    ).toBe('gpt-image-2');
    expect(
      (
        wrapper.get('[data-testid="openai-image-backend-target-model-1"]')
          .element as HTMLInputElement
      ).value,
    ).toBe('gpt-5.4');
    expect(
      (
        wrapper.get('[data-testid="openai-image-backend-request-model-2"]')
          .element as HTMLInputElement
      ).value,
    ).toBe('gpt-image-*');
    expect(
      (
        wrapper.get('[data-testid="openai-image-backend-target-model-2"]')
          .element as HTMLInputElement
      ).value,
    ).toBe('auto');
  });

  it("prefers new Web Backend fields over legacy image backend fields", async () => {
    getSettings.mockResolvedValueOnce({
      ...baseSettingsResponse,
      openai_usage_probe_method: 'responses',
      openai_warm_pool_enabled: false,
      openai_warm_pool_startup_group_ids: [],
      openai_warm_pool_release_inactive_startup_groups: false,
      openai_image_backend_model_mapping: {
        default_model: 'legacy-default',
        model_mapping: {
          'gpt-image-2': 'legacy-model',
        },
      },
    });
    getOpenAISettings.mockResolvedValueOnce({
      ...baseOpenAISettingsResponse,
      openai_usage_probe_method: 'wham',
      openai_image_backend_model_mapping: {
        default_model: 'legacy-default',
        model_mapping: {
          'gpt-image-2': 'legacy-model',
        },
      },
      openai_web_backend_model_mapping: {
        default_model: 'auto',
        model_mapping: {
          'gpt-image-2': 'gpt-5.4',
        },
      },
    });

    const wrapper = mountView();

    await flushPromises();
    await openOpenAITab(wrapper);

    const probeMethod = wrapper.get('[data-testid="openai-usage-probe-method"]');
    expect(probeMethod.text()).toContain('WHAM');
    expect(
      (
        wrapper.get('[data-testid="openai-image-backend-default-model"]')
          .element as HTMLInputElement
      ).value,
    ).toBe('auto');
    expect(
      (
        wrapper.get('[data-testid="openai-image-backend-target-model-0"]')
          .element as HTMLInputElement
      ).value,
    ).toBe('gpt-5.4');
  });

  it("loads dedicated OpenAI settings and saves Web Backend model mapping", async () => {
    getSettings.mockResolvedValueOnce({
      ...baseSettingsResponse,
    });
    getOpenAISettings.mockResolvedValueOnce({
      ...baseOpenAISettingsResponse,
      openai_web_backend_model_mapping: {
        default_model: "auto",
        model_mapping: {
          "gpt-image-2": "gpt-5.4",
        },
      },
    });

    const wrapper = mountView();

    await flushPromises();
    await openOpenAITab(wrapper);

    expect(getOpenAISettings).toHaveBeenCalledTimes(1);
    expect(
      (
        wrapper.get('[data-testid="openai-image-backend-default-model"]')
          .element as HTMLInputElement
      ).value,
    ).toBe("auto");
    expect(
      (
        wrapper.get('[data-testid="openai-image-backend-request-model-0"]')
          .element as HTMLInputElement
      ).value,
    ).toBe("gpt-image-2");
    expect(
      (
        wrapper.get('[data-testid="openai-image-backend-target-model-0"]')
          .element as HTMLInputElement
      ).value,
    ).toBe("gpt-5.4");

    await wrapper.find("form").trigger("submit.prevent");
    await flushPromises();

    expect(updateOpenAISettings).toHaveBeenCalledTimes(1);
    const payload = updateOpenAISettings.mock.calls[0]?.[0] as Record<string, unknown>;
    expect(payload).toEqual(
      expect.objectContaining({
        openai_web_backend_model_mapping: {
          default_model: "auto",
          model_mapping: {
            "gpt-image-2": "gpt-5.4",
          },
        },
      }),
    );
    expect(payload).not.toHaveProperty("openai_image_backend_model_mapping");
    expect(payload).not.toHaveProperty("openai_image_backend_config");
    expect(updateSettings).not.toHaveBeenCalled();
  });

  it("saves normalized OpenAI model lists in the OpenAI payload", async () => {
    const wrapper = mountView();

    await flushPromises();
    await openOpenAITab(wrapper);
    await openOpenAISectionTab(wrapper, "model-list");

    await wrapper
      .get('[data-testid="openai-free-model-list"]')
      .setValue(" free-x\nfree-y, free-x\n\nfree-z ");
    await wrapper
      .get('[data-testid="openai-paid-model-list"]')
      .setValue("paid-y, paid-x\npaid-y");

    await wrapper.find("form").trigger("submit.prevent");
    await flushPromises();

    expect(updateOpenAISettings).toHaveBeenCalledWith(
      expect.objectContaining({
        openai_free_model_ids: ["free-x", "free-y", "free-z"],
        openai_paid_model_ids: ["paid-y", "paid-x"],
      }),
    );
    expect(updateSettings).not.toHaveBeenCalled();
  });

  it.each([undefined, "", "   ", " Asia/Tokyo "])("normalizes backend timezone %s in the form and canonical payload", async (timezone) => {
    getOpenAISettings.mockResolvedValueOnce({
      ...baseOpenAISettingsResponse,
      openai_web_backend_config: { ...baseOpenAISettingsResponse.openai_web_backend_config, timezone },
    });
    const wrapper = mountView();
    await flushPromises();
    await openOpenAITab(wrapper);
    const expected = timezone?.trim() || "America/New_York";
    expect(wrapper.get<HTMLInputElement>('[data-testid="openai-image-backend-timezone"]').element.value).toBe(expected);
    await wrapper.find("form").trigger("submit.prevent");
    await flushPromises();
    expect(updateOpenAISettings).toHaveBeenCalledWith(expect.objectContaining({
      openai_web_backend_config: expect.objectContaining({ timezone: expected }),
    }));
  });

  it("renders OpenAI tab and saves OpenAI extension fields", async () => {
    getOpenAISettings.mockResolvedValueOnce({
      ...baseOpenAISettingsResponse,
      openai_usage_probe_method: "wham",
      openai_stream_response_header_rectifier_timeouts: [11, 13],
      openai_stream_first_token_rectifier_timeouts: [7, 9],
      openai_image_stream_keepalive_enabled: true,
      openai_image_stream_keepalive_interval_seconds: 15,
      openai_login_image_request_cooldown_seconds: 75,
      openai_web_backend_config: {
        timezone: "America/New_York",
        prompt_max_length: 2048,
        poll_timeout_seconds: 360,
        poll_min_interval_seconds: 12,
      },
      openai_warm_pool_enabled: false,
      openai_warm_pool_startup_group_ids: [],
      openai_warm_pool_release_inactive_startup_groups: false,
    });

    const wrapper = mountView();

    await flushPromises();
    await openOpenAITab(wrapper);

    const probeMethod = wrapper.get('[data-testid="openai-usage-probe-method"]');
    expect(
      probeMethod.classes().includes("select-trigger") ||
        probeMethod.find(".select-trigger").exists(),
    ).toBe(true);
    expect(probeMethod.text()).toContain("WHAM");
    expect((probeMethod.element as HTMLElement).closest(".rounded-xl.border")).toBeNull();

    expect(
      (
        wrapper.get('[data-testid="openai-image-stream-keepalive-enabled"]')
          .element as HTMLInputElement
      ).checked,
    ).toBe(true);
    expect(
      (
        wrapper.get('[data-testid="openai-image-stream-keepalive-interval-seconds"]')
          .element as HTMLInputElement
      ).value,
    ).toBe("15");
    expect(
      (
        wrapper.get('[data-testid="openai-login-image-request-cooldown-seconds"]')
          .element as HTMLInputElement
      ).value,
    ).toBe("75");
    expect(
      (
        wrapper.get('[data-testid="openai-image-backend-poll-timeout-seconds"]')
          .element as HTMLInputElement
      ).value,
    ).toBe("360");
    expect(
      (
        wrapper.get('[data-testid="openai-image-backend-poll-min-interval-seconds"]')
          .element as HTMLInputElement
      ).value,
    ).toBe("12");

    (wrapper.vm.$.setupState as any).form.openai_usage_probe_method = "responses";
    (wrapper.vm.$.setupState as any).form.enable_openai_stream_rectifier = false;
    (wrapper.vm.$.setupState as any).form.openai_stream_response_header_rectifier_timeouts = [11, 13];
    (wrapper.vm.$.setupState as any).form.openai_stream_first_token_rectifier_timeouts = [7, 9];
    (wrapper.vm.$.setupState as any).form.openai_image_stream_keepalive_enabled = false;
    (wrapper.vm.$.setupState as any).form.openai_image_stream_keepalive_interval_seconds = 20;
    (wrapper.vm.$.setupState as any).form.openai_login_image_request_cooldown_seconds = 30;
    (wrapper.vm.$.setupState as any).form.openai_image_backend_config = {
      timezone: "America/New_York",
      prompt_max_length: 2048,
      poll_timeout_seconds: 10.9,
      poll_min_interval_seconds: 99,
    };

    await wrapper.find("form").trigger("submit.prevent");
    await flushPromises();

    expect(updateOpenAISettings).toHaveBeenCalledTimes(1);
    expect(updateOpenAISettings).toHaveBeenCalledWith(
      expect.objectContaining({
        enable_openai_stream_rectifier: false,
        openai_stream_response_header_rectifier_timeouts: [11, 13],
        openai_stream_first_token_rectifier_timeouts: [7, 9],
        enable_openai_stream_rectifier_adaptive: false,
        openai_stream_rectifier_adaptive: baseAdaptiveSettings,
        openai_usage_probe_method: "responses",
        openai_image_stream_keepalive_enabled: false,
        openai_image_stream_keepalive_interval_seconds: 20,
        openai_login_image_request_cooldown_seconds: 30,
        openai_web_backend_config: {
          timezone: "America/New_York",
          prompt_max_length: 2048,
          poll_timeout_seconds: 30,
          poll_min_interval_seconds: 29,
        },
        openai_warm_pool_enabled: false,
        openai_warm_pool_startup_group_ids: [],
        openai_warm_pool_release_inactive_startup_groups: false,
      }),
    );
    const payload = updateOpenAISettings.mock.calls[0]?.[0] as Record<string, unknown>;
    expect(payload).not.toHaveProperty("openai_image_backend_model_mapping");
    expect(payload).not.toHaveProperty("openai_image_backend_config");
    expect(updateSettings).not.toHaveBeenCalled();
  });

  it("keeps rectifier configuration visible and moves adaptive stats out of settings", async () => {
    const wrapper = mountView();

    await flushPromises();
    await openOpenAITab(wrapper);
    await openOpenAISectionTab(wrapper, "rectifier");

    expect(
      wrapper.get('[data-testid="openai-stream-rectifier-adaptive-enabled"]').exists(),
    ).toBe(true);
    expect(wrapper.find('[data-testid="openai-stream-rectifier-adaptive-status"]').exists()).toBe(false);
    expect(wrapper.find('[data-testid="openai-stream-rectifier-model-table"]').exists()).toBe(false);
    expect(getOpenAIStreamRectifierAdaptiveStatus).not.toHaveBeenCalled();
    expect(getOpenAIStreamRectifierAdaptiveModelStatuses).not.toHaveBeenCalled();

    const adaptiveConfig = wrapper.get('[data-testid="openai-stream-rectifier-adaptive-config"]');
    expect(adaptiveConfig.element.tagName.toLowerCase()).not.toBe("details");
    expect(adaptiveConfig.find("summary").exists()).toBe(false);
    expect(wrapper.get('[data-testid="openai-stream-rectifier-adaptive-window_seconds"]').exists()).toBe(true);
  });
  it("renders OpenAI request controls in sibling cards", async () => {
    const wrapper = mountView();
    await flushPromises();
    await openOpenAITab(wrapper);
    await openOpenAISectionTab(wrapper, "request-processing");

    const panel = wrapper.get('[data-testid="openai-section-request-processing"]');
    const cards = panel.findAll(".card");
    expect(cards).toHaveLength(5);
    expect(panel.get('[data-testid="openai-section-scheduling"]').element.nextElementSibling).toBe(panel.get('[data-testid="openai-section-responses-developer-prefix"]').element);
    const expectedCards = [
      {
        id: "openai-section-usage-probe",
        title: "admin.settings.openaiUsageProbe.title",
        controls: ["openai-usage-probe-method"],
      },
      {
        id: "openai-section-scheduling",
        title: "admin.settings.openaiScheduling.title",
        controls: [
          "openai-scheduling-mode",
          "openai-sticky-session-capacity-ratio",
          "openai-sticky-session-ttl-seconds",
          "openai-sticky-session-renewal-seconds",
          "openai-sticky-session-no-slot-action",
        ],
      },
      {
        id: "openai-section-responses-developer-prefix",
        title: "admin.settings.openaiResponsesDeveloperPrefix.title",
        controls: ["openai-responses-developer-prefix-models"],
      },
      {
        id: "openai-section-model-router-block",
        title: "admin.settings.openaiModelRouterBlock.title",
        controls: ["openai-model-router-block-enabled"],
      },
      {
        id: "openai-section-group-redaction",
        title: "admin.settings.openaiGroupRedaction.title",
        controls: ["openai-hide-group-name-in-errors"],
      },
    ];

    expectedCards.forEach(({ id, title, controls }, index) => {
      const card = cards[index]!;
      expect(card.attributes("data-testid")).toBe(id);
      expect(card.element.parentElement).toBe(panel.element);
      expect(card.isVisible()).toBe(true);
      expect(card.get("h2").text()).toBe(title);
      expectedCards.flatMap((item) => item.controls).forEach((control) => {
        expect(card.find(`[data-testid="${control}"]`).exists()).toBe(
          controls.includes(control),
        );
      });
    });
  });

  it("groups sticky-session controls below scheduling options without disabling the no-slot action", async () => {
    const wrapper = mountView();
    await flushPromises();
    await openOpenAITab(wrapper);
    await openOpenAISectionTab(wrapper, "request-processing");

    const card = wrapper.get('[data-testid="openai-section-scheduling"]');
    const mode = card.get('[data-testid="openai-scheduling-mode"]');
    await mode.setValue("subscription_priority");
    const section = card.get('[data-testid="openai-sticky-session-config"]');
    const fieldset = section.get("fieldset");
    const noSlot = section.get('[data-testid="openai-sticky-session-no-slot-action"]');
    expect(section.classes()).toContain("border-t");
    expect(section.get("h3").text()).toBe("admin.settings.openaiScheduling.stickySessionTitle");
    expect(section.element.firstElementChild).toBe(section.get("h3").element);
    expect(fieldset.element.parentElement).toBe(section.element);
    expect(fieldset.findAll("input")).toHaveLength(3);
    for (const name of ["capacity-ratio", "ttl-seconds", "renewal-seconds"]) {
      expect(fieldset.find(`[data-testid="openai-sticky-session-${name}"]`).exists()).toBe(true);
    }
    expect(noSlot.element.parentElement?.parentElement).toBe(section.element);
    expect(noSlot.element.closest("fieldset")).toBeNull();
    expect(section.findAll(".border-t, hr")).toHaveLength(0);
    expect(section.text()).toContain("admin.settings.openaiStickySessionNoSlotAction.hint");
    expect(section.find('[data-testid="openai-scheduling-mode"]').exists()).toBe(false);
    const subscription = card.get('[data-testid="openai-subscription-priority-options"]');
    expect(section.element.previousElementSibling).toBe(subscription.element);
    expect(subscription.text()).toContain("admin.settings.openaiScheduling.subscriptionHint");
    expect(fieldset.attributes("disabled")).toBeUndefined();

    await mode.setValue("default");
    expect(fieldset.attributes("disabled")).toBeDefined();
    expect(noSlot.element.matches(":disabled")).toBe(false);
    await noSlot.setValue("switch_account");
    expect((noSlot.element as HTMLSelectElement).value).toBe("switch_account");
  });

  it("keeps scheduling and session hints visible in every mode and subscription rules beside their switches", async () => {
    const wrapper = mountView();
    await flushPromises();
    await openOpenAITab(wrapper);
    await openOpenAISectionTab(wrapper, "request-processing");
    const card = wrapper.get('[data-testid="openai-section-scheduling"]');
    const mode = card.get('[data-testid="openai-scheduling-mode"]');

    const hints = {
      subscription_priority: "subscriptionPriorityHint",
      default: "defaultHint",
      lru: "lruHint",
      single_first: "singleFirstHint",
      load_balance: "loadBalanceHint",
    } as const;
    const displayedHints = new Set<string>();
    for (const [value, hintKey] of Object.entries(hints)) {
      await mode.setValue(value);
      const schedulingHint = card.get('[data-testid="openai-scheduling-hint"]');
      const session = card.get('[data-testid="openai-sticky-session-config"]');
      const sessionHint = session.get('[data-testid="openai-sticky-session-hint"]');
      expect(schedulingHint.isVisible()).toBe(true);
      expect(schedulingHint.text()).toBe(zhSettings.settings.openaiScheduling[hintKey]);
      expect(displayedHints.has(schedulingHint.text())).toBe(false);
      displayedHints.add(schedulingHint.text());
      for (const otherKey of Object.values(hints).filter((key) => key !== hintKey)) {
        expect(card.text()).not.toContain(zhSettings.settings.openaiScheduling[otherKey]);
      }
      expect(schedulingHint.element.previousElementSibling).toBe(mode.element);
      expect(sessionHint.isVisible()).toBe(true);
      expect(sessionHint.text()).toBe("admin.settings.openaiScheduling.stickySessionHint");
      expect(sessionHint.element.previousElementSibling).toBe(session.get("h3").element);
      expect(sessionHint.element.nextElementSibling).toBe(session.get("fieldset").element);
      expect(session.text()).not.toContain("admin.settings.openaiScheduling.subscriptionHint");
      const subscription = card.find('[data-testid="openai-subscription-priority-options"]');
      expect(subscription.exists()).toBe(value === "subscription_priority");
      if (subscription.exists()) {
        const hint = subscription.get("p");
        expect(hint.isVisible()).toBe(true);
        expect(hint.text()).toBe("admin.settings.openaiScheduling.subscriptionHint");
        expect(hint.element.previousElementSibling).toBe(subscription.findAll("label")[1]!.element);
        expect(subscription.text()).not.toContain("admin.settings.openaiScheduling.stickySessionHint");
      } else {
        expect(card.text()).not.toContain("admin.settings.openaiScheduling.subscriptionHint");
      }
    }
  });

  it("falls back to the default scheduling hint for an unknown mode", async () => {
    const wrapper = mountView();
    await flushPromises();
    await openOpenAITab(wrapper);
    await openOpenAISectionTab(wrapper, "request-processing");
    await wrapper.get('[data-testid="openai-scheduling-mode"]').setValue("lru");
    const state = wrapper.vm.$.setupState as any;
    state.form.openai_scheduling_mode = "unknown";
    await flushPromises();
    const hint = wrapper.get('[data-testid="openai-scheduling-hint"]');
    expect(hint.isVisible()).toBe(true);
    expect(hint.text()).toBe(zhSettings.settings.openaiScheduling.defaultHint);
    expect(wrapper.text()).not.toContain(zhSettings.settings.openaiScheduling.lruHint);
  });

  it("separates strategy, subscription date, and session parameter descriptions in both locales", () => {
    for (const locale of [zhSettings, enSettings]) {
      const copy = locale.settings.openaiScheduling;
      const hintKeys = ["defaultHint", "lruHint", "singleFirstHint", "loadBalanceHint", "subscriptionPriorityHint"] as const;
      const hints = hintKeys.map((key) => copy[key]);
      expect(new Set(hints).size).toBe(5);
      for (const hint of hints) {
        expect(typeof hint).toBe("string");
        expect(hint.trim().length).toBeGreaterThan(0);
        expect(hint).not.toContain("TTL");
        expect(hint).not.toContain("subscription_expires_at");
      }
      expect(copy.stickySessionHint).toContain("TTL");
      expect(copy.stickySessionHint).not.toContain("LRU");
      expect(copy.stickySessionHint).not.toContain("subscription_expires_at");
      expect(copy.subscriptionHint).toContain("subscription_expires_at");
      expect(copy.subscriptionHint).not.toContain("TTL");
    }
    expect(zhSettings.settings.openaiScheduling.stickySessionHint).toContain("默认模式下，容量比例、TTL 和续期参数不生效");
    expect(enSettings.settings.openaiScheduling.stickySessionHint).toContain("In Default mode, capacity ratio, TTL, and renewal parameters do not apply");
  });

  it("provides request processing card titles in both locales", () => {
    expect(zhSettings.settings.openaiUsageProbe.title).toBe("用量查询");
    expect(zhSettings.settings.openaiScheduling.title).toBe("调度配置");
    expect(zhSettings.settings.openaiScheduling.stickySessionTitle).toBe("粘性会话配置");
    expect(enSettings.settings.openaiScheduling.stickySessionTitle).toBe("Sticky Session Configuration");
    expect(zhSettings.settings.openaiGroupRedaction.title).toBe("分组信息脱敏");
    expect(enSettings.settings.openaiUsageProbe.title).toBe("Usage Probe");
    expect(enSettings.settings.openaiScheduling.title).toBe("Scheduling Configuration");
    expect(enSettings.settings.openaiGroupRedaction.title).toBe("Group Information Redaction");
  });

  it("groups adaptive rectifier parameters and edits ratio fields as percentages", async () => {
    const wrapper = mountView();

    await flushPromises();
    await openOpenAITab(wrapper);
    await openOpenAISectionTab(wrapper, "rectifier");

    expect(wrapper.get('[data-testid="openai-stream-rectifier-adaptive-group-sampling"]').exists()).toBe(true);
    expect(wrapper.get('[data-testid="openai-stream-rectifier-adaptive-group-latency"]').exists()).toBe(true);
    expect(wrapper.get('[data-testid="openai-stream-rectifier-adaptive-group-smoothing"]').exists()).toBe(true);
    expect(wrapper.get('[data-testid="openai-stream-rectifier-adaptive-group-circuitBreaker"]').exists()).toBe(true);
    expect(wrapper.text()).toContain('admin.settings.openaiRectifier.adaptiveConfigDescriptions.retryRateHighWatermark');

    const retryRateInput = wrapper.get('[data-testid="openai-stream-rectifier-adaptive-retry_rate_high_watermark"]');
    expect((retryRateInput.element as HTMLInputElement).value).toBe("50");

    await retryRateInput.setValue("10");
    await wrapper.find("form").trigger("submit.prevent");
    await flushPromises();

    expect(updateOpenAISettings).toHaveBeenCalledWith(
      expect.objectContaining({
        openai_stream_rectifier_adaptive: expect.objectContaining({
          retry_rate_high_watermark: 0.1,
        }),
      }),
    );
  });

  it("renders OpenAI secondary tabs and defaults to request processing", async () => {
    const wrapper = mountView();

    await flushPromises();
    await openOpenAITab(wrapper);

    expect(
      wrapper.findAll('[data-testid="openai-section-tabs"] [role="tab"]').length,
    ).toBe(6);
    expect(
      wrapper.get('[data-testid="openai-section-tab-rectifier"]').text(),
    ).toContain("整流器");
    expect(
      wrapper.get('[data-testid="openai-section-tab-web-capability"]').text(),
    ).toContain("生图能力配置");
    expect(
      wrapper.find('[data-testid="openai-section-tab-image-model-mapping"]').exists(),
    ).toBe(false);
    expect(
      wrapper
        .find('[data-testid="openai-section-tab-chat-image-object-storage"]')
        .exists(),
    ).toBe(false);
    expect(
      wrapper.get('[data-testid="openai-section-tab-request-processing"]').attributes(
        "aria-selected",
      ),
    ).toBe("true");
    expect(
      wrapper.get('[data-testid="openai-section-request-processing"]').isVisible(),
    ).toBe(true);
    expect(
      wrapper.get('[data-testid="openai-section-usage-probe"]').isVisible(),
    ).toBe(true);
    expect(
      wrapper.get('[data-testid="openai-section-rectifier"]').isVisible(),
    ).toBe(false);
    expect(
      wrapper.get('[data-testid="openai-section-web-capability"]').isVisible(),
    ).toBe(false);
    expect(
      wrapper.find('[data-testid="openai-section-tab-usage-probe"]').exists(),
    ).toBe(false);
    expect(
      wrapper.get('[data-testid="openai-section-tab-rectifier"]').attributes("aria-selected"),
    ).toBe("false");
  });

  it("falls back to legacy image backend mapping after switching OpenAI secondary tabs", async () => {
    const { openai_web_backend_model_mapping: _webMapping, ...legacyOpenAISettings } = baseOpenAISettingsResponse;
    getOpenAISettings.mockResolvedValueOnce({
      ...legacyOpenAISettings,
      openai_image_backend_model_mapping: {
        default_model: "auto",
        model_mapping: {
          "gpt-image-2": "gpt-5.4",
        },
      },
    });

    const wrapper = mountView();

    await flushPromises();
    await openOpenAITab(wrapper);
    await openOpenAIWebCapabilityTab(wrapper, "image-model-mapping");

    expect(
      wrapper.get('[data-testid="openai-section-web-capability"]').isVisible(),
    ).toBe(true);
    expect(
      wrapper
        .get('[data-testid="openai-web-capability-image-model-mapping"]')
        .isVisible(),
    ).toBe(true);
    expect(
      wrapper.get('[data-testid="openai-image-backend-default-model"]').isVisible(),
    ).toBe(true);
    expect(
      wrapper.get('[data-testid="openai-image-responses-default-model"]').isVisible(),
    ).toBe(true);
    expect(
      (
        wrapper.get('[data-testid="openai-image-backend-default-model"]')
          .element as HTMLInputElement
      ).value,
    ).toBe("auto");
    expect(
      (
        wrapper.get('[data-testid="openai-image-backend-request-model-0"]')
          .element as HTMLInputElement
      ).value,
    ).toBe("gpt-image-2");
    expect(
      (
        wrapper.get('[data-testid="openai-image-backend-target-model-0"]')
          .element as HTMLInputElement
      ).value,
    ).toBe("gpt-5.4");
  });

  it("supports keyboard navigation between OpenAI secondary tabs", async () => {
    const wrapper = mountView({ attachTo: document.body });

    await flushPromises();
    await openOpenAITab(wrapper);

    const requestProcessingTab = wrapper.get(
      '[data-testid="openai-section-tab-request-processing"]',
    );
    const rectifierTab = wrapper.get('[data-testid="openai-section-tab-rectifier"]');
    const rectifierFocusSpy = vi.spyOn(
      rectifierTab.element as HTMLButtonElement,
      "focus",
    );

    (requestProcessingTab.element as HTMLButtonElement).focus();
    await requestProcessingTab.trigger("keydown", { key: "ArrowRight" });
    await flushPromises();

    expect(requestProcessingTab.attributes("aria-selected")).toBe("false");
    expect(requestProcessingTab.attributes("tabindex")).toBe("-1");
    expect(rectifierTab.attributes("aria-selected")).toBe("true");
    expect(rectifierTab.attributes("tabindex")).toBe("0");
    expect(wrapper.get('[data-testid="openai-section-rectifier-panel"]').isVisible()).toBe(true);
    expect(rectifierFocusSpy).toHaveBeenCalled();

    wrapper.unmount();
  });

  it("moves to the last OpenAI secondary tab when pressing End", async () => {
    const wrapper = mountView({ attachTo: document.body });

    await flushPromises();
    await openOpenAITab(wrapper);

    const requestProcessingTab = wrapper.get(
      '[data-testid="openai-section-tab-request-processing"]',
    );
    const excelTab = wrapper.get(
      '[data-testid="openai-section-tab-excel"]',
    );
    const excelFocusSpy = vi.spyOn(
      excelTab.element as HTMLButtonElement,
      "focus",
    );

    (requestProcessingTab.element as HTMLButtonElement).focus();
    await requestProcessingTab.trigger("keydown", { key: "End" });
    await flushPromises();

    expect(excelTab.attributes("aria-selected")).toBe("true");
    expect(excelTab.attributes("tabindex")).toBe("0");
    expect(
      wrapper.get('[data-testid="openai-section-excel"]').isVisible(),
    ).toBe(true);
    expect(excelFocusSpy).toHaveBeenCalled();

    wrapper.unmount();
  });

  it("uses the translated aria-label for the OpenAI secondary tablist", async () => {
    const wrapper = mountView();

    await flushPromises();
    await openOpenAITab(wrapper);

    const tabList = wrapper.get('[data-testid="openai-section-tabs"] [role="tablist"]');

    expect(tabList.attributes("aria-label")).toBe("OpenAI 配置分区");
    expect(tabList.attributes("aria-label")).not.toBe("OpenAI settings sections");
  });

  it("uses concise image generation capability labels", () => {
    expect(zhLocale.admin.settings.openaiSectionTabs.webCapability).toBe("生图能力配置");
    expect(zhLocale.admin.settings.openaiWebCapabilityTabs.webSettings).toBe("基础配置");
    expect(zhLocale.admin.settings.openaiWebCapabilityTabs.imageModelMapping).toBe("模型映射");
    expect(zhLocale.admin.settings.openaiWebCapabilityTabs.imageObjectStorage).toBe("对象存储");
    expect(zhLocale.admin.settings.openaiSectionTabs.chatImageObjectStorage).toBe(
      "对象存储",
    );
    expect(zhLocale.admin.settings.openaiChatImageObjectStorage.title).toBe(
      "对象存储",
    );
    expect(zhLocale.admin.settings.openaiChatImageObjectStorage.title).not.toContain(
      "Chat",
    );
    expect(enLocale.admin.settings.openaiSectionTabs.webCapability).toBe("Image Generation");
    expect(enLocale.admin.settings.openaiWebCapabilityTabs.webSettings).toBe("Basic Settings");
    expect(enLocale.admin.settings.openaiWebCapabilityTabs.imageModelMapping).toBe("Model Mapping");
    expect(enLocale.admin.settings.openaiWebCapabilityTabs.imageObjectStorage).toBe("Object Storage");
    expect(enLocale.admin.settings.openaiSectionTabs.chatImageObjectStorage).toBe(
      "Object Storage",
    );
    expect(enLocale.admin.settings.openaiChatImageObjectStorage.title).toBe(
      "Object Storage",
    );
    expect(enLocale.admin.settings.openaiChatImageObjectStorage.title).not.toContain(
      "Chat",
    );
  });

  it("saves object storage alone and preserves unsaved OpenAI fields", async () => {
    const wrapper = mountView();
    await flushPromises();
    await openOpenAITab(wrapper);
    const probe = wrapper.get('[data-testid="openai-usage-probe-method"]');
    await probe.setValue('responses');
    await openImageObjectStorageTab(wrapper);
    await wrapper.get('[data-testid="openai-chat-image-object-storage-prefix"]').setValue('draft-prefix');
    await wrapper.find('form').trigger('submit.prevent');
    await flushPromises();
    expect(Object.keys(updateOpenAISettings.mock.calls[0]![0])).toEqual(['openai_chat_image_object_storage']);
    expect((probe.element as HTMLSelectElement).value).toBe('responses');
    expect(settingsFireFlyExtensionSave).not.toHaveBeenCalled();
    expect(updateSettings).not.toHaveBeenCalled();
  });

  it("saves OpenAI without persisting or replacing object storage drafts", async () => {
    const wrapper = mountView();
    await flushPromises();
    await openImageObjectStorageTab(wrapper);
    const prefix = wrapper.get('[data-testid="openai-chat-image-object-storage-prefix"]');
    await prefix.setValue('unsaved-storage-prefix');
    await openOpenAITab(wrapper);
    await wrapper.find('form').trigger('submit.prevent');
    await flushPromises();
    expect(updateOpenAISettings).toHaveBeenCalledTimes(1);
    expect(updateOpenAISettings.mock.calls[0]![0]).not.toHaveProperty('openai_chat_image_object_storage');
    expect((prefix.element as HTMLInputElement).value).toBe('unsaved-storage-prefix');
  });

  it("keeps saving chat image object storage payload after switching secondary tabs", async () => {
    const wrapper = mountView();

    await flushPromises();
    await openImageObjectStorageTab(wrapper);

    await wrapper
      .get('[data-testid="openai-chat-image-object-storage-enabled"]')
      .setValue(true);
    await wrapper
      .get('[data-testid="openai-chat-image-object-storage-endpoint"]')
      .setValue("https://files.example.com");
    await wrapper
      .get('[data-testid="openai-chat-image-object-storage-bucket"]')
      .setValue("chat-images");
    await wrapper.find("form").trigger("submit.prevent");
    await flushPromises();

    expect(updateOpenAISettings).toHaveBeenCalledWith(
      expect.objectContaining({
        openai_chat_image_object_storage: expect.objectContaining({
          enabled: true,
          endpoint: "https://files.example.com",
          bucket: "chat-images",
        }),
      }),
    );
  });

  it("places FireFly, object storage and upscaling under image generation", async () => {
    const wrapper = mountView();
    await flushPromises();
    await openFireFlyTab(wrapper);
    expect(wrapper.findAll('[id^="image-settings-tab-"]').map(tab => tab.attributes('data-testid'))).toEqual([
      'image-settings-tab-firefly', 'image-settings-tab-objectStorage', 'image-settings-tab-upscale',
    ]);
    expect(wrapper.find('[data-testid="openai-web-capability-tab-image-object-storage"]').exists()).toBe(false);
    expect(zhLocale.admin.settings.tabs.firefly).toBe('生图配置');
    expect(enLocale.admin.settings.tabs.firefly).toBe('Image Generation');

    const imageTabs = wrapper.get('[data-testid="image-settings-tabs"]');
    const openAITabs = wrapper.get('[data-testid="openai-section-tabs"]');
    expect(imageTabs.classes()).toEqual(openAITabs.classes());
    expect(imageTabs.get('[role="tablist"]').element.tagName).toBe('NAV');
    expect(imageTabs.get('[role="tablist"]').classes()).toEqual(openAITabs.get('[role="tablist"]').classes());
    const expectMatchingTabStyles = () => {
      for (const selected of ['true', 'false']) {
        expect(imageTabs.get(`[aria-selected="${selected}"]`).classes()).toEqual(
          openAITabs.get(`[aria-selected="${selected}"]`).classes(),
        );
      }
    };
    expectMatchingTabStyles();
    await imageTabs.get('[data-testid="image-settings-tab-objectStorage"]').trigger('click');
    expectMatchingTabStyles();
  });

  it("submits safe defaults when saving disabled unconfigured chat image object storage", async () => {
    getOpenAISettings.mockResolvedValueOnce({
      ...baseOpenAISettingsResponse,
      openai_usage_probe_method: "wham",
      openai_stream_response_header_rectifier_timeouts: [11, 13],
      openai_stream_first_token_rectifier_timeouts: [7, 9],
      openai_warm_pool_enabled: false,
      openai_warm_pool_startup_group_ids: [],
      openai_warm_pool_release_inactive_startup_groups: false,
      openai_chat_image_object_storage: {
        ...backendDefaultOpenAIChatImageObjectStorage,
      },
    });

    const wrapper = mountView();

    await flushPromises();
    await openImageObjectStorageTab(wrapper);
    await wrapper.find("form").trigger("submit.prevent");
    await flushPromises();

    expect(updateOpenAISettings).toHaveBeenCalledWith(
      expect.objectContaining({
        openai_chat_image_object_storage: {
          ...backendDefaultOpenAIChatImageObjectStorage,
          proxy_id: 0,
        },
      }),
    );
  });

  it("submits the admin recharge affiliate rebate setting", async () => {
    getSettings.mockResolvedValueOnce({
      ...baseSettingsResponse,
      affiliate_enabled: true,
      affiliate_admin_recharge_enabled: true,
    });

    const wrapper = mountView();

    await flushPromises();
    await wrapper.find("form").trigger("submit.prevent");
    await flushPromises();

    expect(updateSettings).toHaveBeenCalledTimes(1);
    expect(updateSettings).toHaveBeenCalledWith(
      expect.objectContaining({
        affiliate_admin_recharge_enabled: true,
      }),
    );
  });

  it("submits Anthropic cache TTL injection gateway setting", async () => {
    getSettings.mockResolvedValueOnce({
      ...baseSettingsResponse,
      enable_anthropic_cache_ttl_1h_injection: true,
    });

    const wrapper = mountView();

    await flushPromises();
    await wrapper.find("form").trigger("submit.prevent");
    await flushPromises();

    expect(updateSettings).toHaveBeenCalledTimes(1);
    expect(updateSettings).toHaveBeenCalledWith(
      expect.objectContaining({
        enable_anthropic_cache_ttl_1h_injection: true,
      }),
    );
  });

  it("submits message cache_control rewrite gateway setting", async () => {
    getSettings.mockResolvedValueOnce({
      ...baseSettingsResponse,
      rewrite_message_cache_control: true,
    });

    const wrapper = mountView();

    await flushPromises();
    await wrapper.find("form").trigger("submit.prevent");
    await flushPromises();

    expect(updateSettings).toHaveBeenCalledTimes(1);
    expect(updateSettings).toHaveBeenCalledWith(
      expect.objectContaining({
        rewrite_message_cache_control: true,
      }),
    );
  });

  it("submits Claude OAuth system prompt injection gateway settings", async () => {
    const blocks = `[{"type":"text","text":"custom block","cache_control":true}]`;
    getSettings.mockResolvedValueOnce({
      ...baseSettingsResponse,
      enable_claude_oauth_system_prompt_injection: false,
      claude_oauth_system_prompt_blocks: blocks,
    });

    const wrapper = mountView();

    await flushPromises();
    await wrapper.find("form").trigger("submit.prevent");
    await flushPromises();

    expect(updateSettings).toHaveBeenCalledTimes(1);
    expect(updateSettings).toHaveBeenCalledWith(
      expect.objectContaining({
        enable_claude_oauth_system_prompt_injection: false,
      }),
    );
    const payload = updateSettings.mock.calls[0][0] as {
      claude_oauth_system_prompt_blocks: string;
    };
    expect(JSON.parse(payload.claude_oauth_system_prompt_blocks)).toEqual([
      {
        enabled: true,
        type: "text",
        text: "custom block",
        cache_control: {
          type: "ephemeral",
          ttl: "5m",
        },
      },
    ]);
  });

  it("submits Antigravity user agent version gateway setting", async () => {
    getSettings.mockResolvedValueOnce({
      ...baseSettingsResponse,
      antigravity_user_agent_version: "1.23.2",
    });

    const wrapper = mountView();

    await flushPromises();
    await wrapper.find("form").trigger("submit.prevent");
    await flushPromises();

    expect(updateSettings).toHaveBeenCalledTimes(1);
    expect(updateSettings).toHaveBeenCalledWith(
      expect.objectContaining({
        antigravity_user_agent_version: "1.23.2",
      }),
    );
  });

  it("does not fill private object storage values when only enabling previously unconfigured chat image object storage", async () => {
    getOpenAISettings.mockResolvedValueOnce({
      ...baseOpenAISettingsResponse,
      openai_usage_probe_method: "wham",
      openai_stream_response_header_rectifier_timeouts: [11, 13],
      openai_stream_first_token_rectifier_timeouts: [7, 9],
      openai_warm_pool_enabled: false,
      openai_warm_pool_startup_group_ids: [],
      openai_warm_pool_release_inactive_startup_groups: false,
      openai_chat_image_object_storage: {
        ...backendDefaultOpenAIChatImageObjectStorage,
      },
    });

    const wrapper = mountView();

    await flushPromises();
    await openImageObjectStorageTab(wrapper);

    assertOpenAIChatImageObjectStorageDefaults(wrapper);
    await wrapper
      .get('[data-testid="openai-chat-image-object-storage-enabled"]')
      .setValue(true);
    await wrapper.find("form").trigger("submit.prevent");
    await flushPromises();

    expect(updateOpenAISettings).toHaveBeenCalledWith(
      expect.objectContaining({
        openai_chat_image_object_storage: {
          ...backendDefaultOpenAIChatImageObjectStorage,
          enabled: true,
          proxy_id: 0,
        },
      }),
    );
    expect(
      (
        wrapper.get(
          '[data-testid="openai-chat-image-object-storage-secret-access-key"]',
        ).element as HTMLInputElement
      ).value,
    ).toBe("");
  });

  it("loads a backend custom prefix instead of reverting to defaults", async () => {
    getOpenAISettings.mockResolvedValueOnce({
      ...baseOpenAISettingsResponse,
      openai_usage_probe_method: "wham",
      openai_stream_response_header_rectifier_timeouts: [11, 13],
      openai_stream_first_token_rectifier_timeouts: [7, 9],
      openai_warm_pool_enabled: false,
      openai_warm_pool_startup_group_ids: [],
      openai_warm_pool_release_inactive_startup_groups: false,
      openai_chat_image_object_storage: {
        ...backendDefaultOpenAIChatImageObjectStorage,
        prefix: "openai-images/team-a",
      },
    });

    const wrapper = mountView();

    await flushPromises();
    await openImageObjectStorageTab(wrapper);

    expect(
      (
        wrapper.get('[data-testid="openai-chat-image-object-storage-prefix"]')
          .element as HTMLInputElement
      ).value,
    ).toBe("openai-images/team-a");
    expect(
      (
        wrapper.get(
          '[data-testid="openai-chat-image-object-storage-secret-access-key"]',
        ).element as HTMLInputElement
      ).value,
    ).toBe("");
  });

  it("preserves a custom prefix when saving disabled chat image object storage after starting from defaults", async () => {
    getOpenAISettings.mockResolvedValueOnce({
      ...baseOpenAISettingsResponse,
      openai_usage_probe_method: "wham",
      openai_stream_response_header_rectifier_timeouts: [11, 13],
      openai_stream_first_token_rectifier_timeouts: [7, 9],
      openai_warm_pool_enabled: false,
      openai_warm_pool_startup_group_ids: [],
      openai_warm_pool_release_inactive_startup_groups: false,
      openai_chat_image_object_storage: {
        ...backendDefaultOpenAIChatImageObjectStorage,
      },
    });

    const wrapper = mountView();

    await flushPromises();
    await openImageObjectStorageTab(wrapper);

    assertOpenAIChatImageObjectStorageDefaults(wrapper);
    await wrapper
      .get('[data-testid="openai-chat-image-object-storage-prefix"]')
      .setValue("openai-images/team-a");
    await wrapper.find("form").trigger("submit.prevent");
    await flushPromises();

    expect(updateOpenAISettings).toHaveBeenCalledWith(
      expect.objectContaining({
        openai_chat_image_object_storage: {
          ...backendDefaultOpenAIChatImageObjectStorage,
          prefix: "openai-images/team-a",
          proxy_id: 0,
        },
      }),
    );
    expect(
      (
        wrapper.get(
          '[data-testid="openai-chat-image-object-storage-secret-access-key"]',
        ).element as HTMLInputElement
      ).value,
    ).toBe("");
  });

  it("preserves a changed presign ttl when saving disabled chat image object storage", async () => {
    getOpenAISettings.mockResolvedValueOnce({
      ...baseOpenAISettingsResponse,
      openai_usage_probe_method: "wham",
      openai_stream_response_header_rectifier_timeouts: [11, 13],
      openai_stream_first_token_rectifier_timeouts: [7, 9],
      openai_warm_pool_enabled: false,
      openai_warm_pool_startup_group_ids: [],
      openai_warm_pool_release_inactive_startup_groups: false,
      openai_chat_image_object_storage: {
        ...backendDefaultOpenAIChatImageObjectStorage,
      },
    });

    const wrapper = mountView();

    await flushPromises();
    await openImageObjectStorageTab(wrapper);

    await wrapper
      .get('[data-testid="openai-chat-image-object-storage-presign-ttl-seconds"]')
      .setValue("7200");
    await wrapper.find("form").trigger("submit.prevent");
    await flushPromises();

    expect(updateOpenAISettings).toHaveBeenCalledWith(
      expect.objectContaining({
        openai_chat_image_object_storage: {
          ...backendDefaultOpenAIChatImageObjectStorage,
          presign_ttl_seconds: 7200,
          proxy_id: 0,
        },
      }),
    );
  });

  it("falls back to safe defaults when backend chat image object storage config is empty", async () => {
    getOpenAISettings.mockResolvedValueOnce({
      ...baseOpenAISettingsResponse,
      openai_usage_probe_method: "wham",
      openai_stream_response_header_rectifier_timeouts: [11, 13],
      openai_stream_first_token_rectifier_timeouts: [7, 9],
      openai_warm_pool_enabled: false,
      openai_warm_pool_startup_group_ids: [],
      openai_warm_pool_release_inactive_startup_groups: false,
      openai_chat_image_object_storage: {
        enabled: false,
        endpoint: "",
        region: "",
        bucket: "",
        access_key_id: "",
        secret_access_key: "backend-secret-should-not-echo",
        secret_access_key_configured: false,
        prefix: "",
        force_path_style: false,
        url_strategy: "",
        public_base_url: "",
        presign_ttl_seconds: 0,
        upload_timeout_seconds: 0,
        max_bytes: 0,
        mirror_remote_url: false,
        fallback_to_data_url: false,
      },
    });

    const wrapper = mountView();

    await flushPromises();
    await openImageObjectStorageTab(wrapper);

    assertOpenAIChatImageObjectStorageDefaults(wrapper);
  });

  it("falls back to safe defaults for the backend's unconfigured dto shape", async () => {
    getOpenAISettings.mockResolvedValueOnce({
      ...baseOpenAISettingsResponse,
      openai_usage_probe_method: "wham",
      openai_stream_response_header_rectifier_timeouts: [11, 13],
      openai_stream_first_token_rectifier_timeouts: [7, 9],
      openai_warm_pool_enabled: false,
      openai_warm_pool_startup_group_ids: [],
      openai_warm_pool_release_inactive_startup_groups: false,
      openai_chat_image_object_storage: {
        enabled: false,
        endpoint: "",
        region: "us-east-1",
        bucket: "",
        access_key_id: "",
        secret_access_key: "backend-secret-should-not-echo",
        secret_access_key_configured: false,
        prefix: "openai-images",
        force_path_style: true,
        url_strategy: "presigned_url",
        public_base_url: "",
        presign_ttl_seconds: 86400,
        upload_timeout_seconds: 30,
        max_bytes: 20971520,
        mirror_remote_url: true,
        fallback_to_data_url: false,
      },
    });

    const wrapper = mountView();

    await flushPromises();
    await openImageObjectStorageTab(wrapper);

    assertOpenAIChatImageObjectStorageDefaults(wrapper);
  });

  it("loads chat image object storage secret status without echoing secret values", async () => {
    getOpenAISettings.mockResolvedValueOnce({
      ...baseOpenAISettingsResponse,
      openai_usage_probe_method: "wham",
      openai_stream_response_header_rectifier_timeouts: [11, 13],
      openai_stream_first_token_rectifier_timeouts: [7, 9],
      openai_warm_pool_enabled: false,
      openai_warm_pool_startup_group_ids: [],
      openai_warm_pool_release_inactive_startup_groups: false,
      openai_chat_image_object_storage: {
        ...baseOpenAIChatImageObjectStorage,
        access_key_id: "ak-server",
        secret_access_key: "server-secret-should-not-echo",
        secret_access_key_configured: true,
      },
    });

    const wrapper = mountView();

    await flushPromises();
    await openImageObjectStorageTab(wrapper);

    const secretInput = wrapper.get(
      '[data-testid="openai-chat-image-object-storage-secret-access-key"]',
    );
    expect((secretInput.element as HTMLInputElement).value).toBe("");
    expect(secretInput.attributes("placeholder")).toContain("密钥已配置");
  });

  it("saves chat image object storage config in the OpenAI payload", async () => {
    updateOpenAISettings.mockImplementationOnce(async (payload) => ({
      openai_usage_probe_method: payload.openai_usage_probe_method ?? "wham",
      openai_free_model_ids: payload.openai_free_model_ids ?? ["free-a"],
      openai_paid_model_ids: payload.openai_paid_model_ids ?? ["paid-a"],
      openai_image_stream_keepalive_enabled:
        payload.openai_image_stream_keepalive_enabled ?? true,
      openai_image_stream_keepalive_interval_seconds:
        payload.openai_image_stream_keepalive_interval_seconds ?? 10,
      openai_login_image_request_cooldown_seconds:
        payload.openai_login_image_request_cooldown_seconds ?? 60,
      openai_web_backend_config: payload.openai_web_backend_config ?? {
        timezone: "America/New_York",
        prompt_max_length: 1024,
        poll_timeout_seconds: 300,
        poll_min_interval_seconds: 10,
      },
      enable_openai_stream_rectifier:
        payload.enable_openai_stream_rectifier ?? true,
      enable_openai_stream_response_header_rectifier:
        payload.enable_openai_stream_response_header_rectifier ?? true,
      enable_openai_stream_first_token_rectifier:
        payload.enable_openai_stream_first_token_rectifier ?? true,
      openai_stream_response_header_rectifier_timeouts:
        payload.openai_stream_response_header_rectifier_timeouts ?? [11, 13],
      openai_stream_first_token_rectifier_timeouts:
        payload.openai_stream_first_token_rectifier_timeouts ?? [7, 9],
      enable_openai_stream_rectifier_adaptive:
        payload.enable_openai_stream_rectifier_adaptive ?? false,
      openai_stream_rectifier_adaptive:
        payload.openai_stream_rectifier_adaptive ?? baseAdaptiveSettings,
      openai_stream_rectifier_adaptive_status: baseAdaptiveStatus,
      openai_warm_pool_enabled: payload.openai_warm_pool_enabled ?? true,
      openai_sticky_session_no_slot_action:
        payload.openai_sticky_session_no_slot_action ?? "wait",
      openai_warm_pool_bucket_target_size:
        payload.openai_warm_pool_bucket_target_size ?? 10,
      openai_warm_pool_bucket_refill_below:
        payload.openai_warm_pool_bucket_refill_below ?? 3,
      openai_warm_pool_bucket_sync_fill_min:
        payload.openai_warm_pool_bucket_sync_fill_min ?? 1,
      openai_warm_pool_bucket_entry_ttl_seconds:
        payload.openai_warm_pool_bucket_entry_ttl_seconds ?? 30,
      openai_warm_pool_bucket_refill_cooldown_seconds:
        payload.openai_warm_pool_bucket_refill_cooldown_seconds ?? 15,
      openai_warm_pool_bucket_refill_interval_seconds:
        payload.openai_warm_pool_bucket_refill_interval_seconds ?? 30,
      openai_warm_pool_global_target_size:
        payload.openai_warm_pool_global_target_size ?? 30,
      openai_warm_pool_global_refill_below:
        payload.openai_warm_pool_global_refill_below ?? 10,
      openai_warm_pool_global_entry_ttl_seconds:
        payload.openai_warm_pool_global_entry_ttl_seconds ?? 300,
      openai_warm_pool_global_refill_cooldown_seconds:
        payload.openai_warm_pool_global_refill_cooldown_seconds ?? 60,
      openai_warm_pool_global_refill_interval_seconds:
        payload.openai_warm_pool_global_refill_interval_seconds ?? 300,
      openai_warm_pool_network_error_pool_size:
        payload.openai_warm_pool_network_error_pool_size ?? 3,
      openai_warm_pool_network_error_entry_ttl_seconds:
        payload.openai_warm_pool_network_error_entry_ttl_seconds ?? 120,
      openai_warm_pool_probe_max_candidates:
        payload.openai_warm_pool_probe_max_candidates ?? 24,
      openai_warm_pool_probe_concurrency:
        payload.openai_warm_pool_probe_concurrency ?? 4,
      openai_warm_pool_probe_timeout_seconds:
        payload.openai_warm_pool_probe_timeout_seconds ?? 15,
      openai_warm_pool_probe_failure_cooldown_seconds:
        payload.openai_warm_pool_probe_failure_cooldown_seconds ?? 120,
      openai_warm_pool_startup_group_ids:
        payload.openai_warm_pool_startup_group_ids ?? [11],
      openai_warm_pool_release_inactive_startup_groups:
        payload.openai_warm_pool_release_inactive_startup_groups ?? false,
      openai_chat_image_object_storage: {
        ...baseOpenAIChatImageObjectStorage,
        ...payload.openai_chat_image_object_storage,
        secret_access_key: "server-secret-should-not-echo",
        secret_access_key_configured: true,
      },
    }));

    const wrapper = mountView();

    await flushPromises();
    await openImageObjectStorageTab(wrapper);

    await wrapper
      .get('[data-testid="openai-chat-image-object-storage-enabled"]')
      .setValue(true);
    await wrapper
      .get('[data-testid="openai-chat-image-object-storage-endpoint"]')
      .setValue("https://files.example.com");
    await wrapper
      .get('[data-testid="openai-chat-image-object-storage-bucket"]')
      .setValue("chat-images");
    await wrapper
      .get('[data-testid="openai-chat-image-object-storage-access-key-id"]')
      .setValue("ak-live");
    await wrapper
      .get('[data-testid="openai-chat-image-object-storage-secret-access-key"]')
      .setValue("  new-secret  ");
    await wrapper
      .get('[data-testid="openai-chat-image-object-storage-url-strategy"]')
      .setValue("public_url");
    await wrapper
      .get('[data-testid="openai-chat-image-object-storage-public-base-url"]')
      .setValue("https://cdn.example.com");
    await wrapper.find("form").trigger("submit.prevent");
    await flushPromises();

    expect(updateOpenAISettings).toHaveBeenCalledWith(
      expect.objectContaining({
        openai_chat_image_object_storage: expect.objectContaining({
          enabled: true,
          endpoint: "https://files.example.com",
          bucket: "chat-images",
          access_key_id: "ak-live",
          secret_access_key: "new-secret",
          url_strategy: "public_url",
          public_base_url: "https://cdn.example.com",
        }),
      }),
    );
    expect(updateSettings).not.toHaveBeenCalled();
    expect(
      (
        wrapper.get(
          '[data-testid="openai-chat-image-object-storage-secret-access-key"]',
        ).element as HTMLInputElement
      ).value,
    ).toBe("");
  });

  it("renders external object storage URL as a compact field immediately after upload endpoint", async () => {
    const wrapper = mountView();

    await flushPromises();
    await openImageObjectStorageTab(wrapper);

    expect(
      (wrapper.get('[data-testid="openai-chat-image-object-storage-url-strategy"]')
        .element as HTMLSelectElement).value,
    ).toBe("presigned_url");

    const endpointInput = wrapper.get(
      '[data-testid="openai-chat-image-object-storage-endpoint"]',
    );
    const publicURLRow = wrapper.get(
      '[data-testid="openai-chat-image-object-storage-public-base-url-row"]',
    );

    expect(publicURLRow.classes()).not.toContain("md:col-span-2");
    expect(
      publicURLRow
        .find('[data-testid="openai-chat-image-object-storage-public-base-url"]')
        .exists(),
    ).toBe(true);
    expect(endpointInput.element.closest("div")?.nextElementSibling).toBe(
      publicURLRow.element,
    );
  });

  it("tests chat image object storage connection without saving first", async () => {
    testOpenAIChatImageObjectStorage.mockResolvedValueOnce({
      ok: true,
      message: "storage connection ok",
    });

    const wrapper = mountView();

    await flushPromises();
    await openOpenAITab(wrapper);

    await wrapper
      .get('[data-testid="openai-chat-image-object-storage-enabled"]')
      .setValue(true);
    await wrapper
      .get('[data-testid="openai-chat-image-object-storage-endpoint"]')
      .setValue("https://files.example.com");

    await wrapper
      .get('[data-testid="openai-chat-image-object-storage-test-connection"]')
      .trigger("click");
    await flushPromises();

    expect(testOpenAIChatImageObjectStorage).toHaveBeenCalledWith(
      expect.objectContaining({
        enabled: true,
        endpoint: "https://files.example.com",
      }),
    );
    expect(updateOpenAISettings).not.toHaveBeenCalled();
    expect(showSuccess).toHaveBeenCalledWith("对象存储连接测试成功");
  });

  it("renders proxy selector and sends proxy_id for chat image object storage save/test", async () => {
    getAllWithCount.mockResolvedValueOnce([
      {
        id: 42,
        name: "Storage Proxy",
        protocol: "http",
        host: "127.0.0.1",
        port: 8080,
        status: "active",
        account_count: 0,
      },
    ]);

    const wrapper = mountView();

    await flushPromises();
    await openImageObjectStorageTab(wrapper);

    const selector = wrapper.get(
      '[data-testid="openai-chat-image-object-storage-proxy"]',
    );
    expect(selector.text()).toContain("Storage Proxy");
    expect(selector.attributes("data-model-value")).toBe("null");
    expect(selector.attributes("data-proxy-count")).toBe("1");

    const mainGrid = wrapper.get(
      '[data-testid="openai-chat-image-object-storage-main-grid"]',
    );
    const proxyRow = wrapper.get(
      '[data-testid="openai-chat-image-object-storage-proxy-row"]',
    );
    const maxBytesInput = wrapper.get(
      '[data-testid="openai-chat-image-object-storage-max-bytes"]',
    );
    expect(proxyRow.classes()).not.toContain("w-full");
    expect(
      proxyRow
        .find('[data-testid="openai-chat-image-object-storage-proxy"]')
        .exists(),
    ).toBe(true);
    expect(
      mainGrid
        .find('[data-testid="openai-chat-image-object-storage-proxy-row"]')
        .exists(),
    ).toBe(true);
    expect(maxBytesInput.element.closest("div")?.nextElementSibling).toBe(
      proxyRow.element,
    );

    await wrapper
      .get('[data-testid="openai-chat-image-object-storage-test-connection"]')
      .trigger("click");
    await flushPromises();

    expect(testOpenAIChatImageObjectStorage).toHaveBeenLastCalledWith(
      expect.objectContaining({ proxy_id: 0 }),
    );

    await wrapper
      .get('[data-testid="openai-chat-image-object-storage-proxy-42"]')
      .trigger("click");
    await flushPromises();

    await wrapper
      .get('[data-testid="openai-chat-image-object-storage-test-connection"]')
      .trigger("click");
    await flushPromises();

    expect(testOpenAIChatImageObjectStorage).toHaveBeenLastCalledWith(
      expect.objectContaining({ proxy_id: 42 }),
    );

    await wrapper.find("form").trigger("submit.prevent");
    await flushPromises();

    expect(updateOpenAISettings).toHaveBeenLastCalledWith(
      expect.objectContaining({
        openai_chat_image_object_storage: expect.objectContaining({
          proxy_id: 42,
        }),
      }),
    );
  });

  it("submits Claude OAuth system prompt injection gateway settings", async () => {
    const blocks = `[{"type":"text","text":"custom block","cache_control":true}]`;
    getSettings.mockResolvedValueOnce({
      ...baseSettingsResponse,
      enable_claude_oauth_system_prompt_injection: false,
      claude_oauth_system_prompt_blocks: blocks,
    });

    const wrapper = mountView();

    await wrapper
      .get('[data-testid="openai-chat-image-object-storage-proxy-none"]')
      .trigger("click");
    await flushPromises();

    await wrapper.find("form").trigger("submit.prevent");
    await flushPromises();

    expect(updateOpenAISettings).toHaveBeenLastCalledWith(
      expect.objectContaining({
        openai_chat_image_object_storage: expect.objectContaining({
          proxy_id: 0,
        }),
      }),
    );
  });

  it("restores the test connection button state and shows an error when chat image object storage test fails", async () => {
    testOpenAIChatImageObjectStorage.mockRejectedValueOnce(new Error("boom"));

    const wrapper = mountView();

    await flushPromises();
    await openOpenAITab(wrapper);

    const testButton = wrapper.get(
      '[data-testid="openai-chat-image-object-storage-test-connection"]',
    );

    await testButton.trigger("click");
    await flushPromises();

    expect(showError).toHaveBeenCalledWith("error");
    expect(testButton.attributes("disabled")).toBeUndefined();
  });

  it("updates provider enablement immediately and reloads providers", async () => {
    const provider = {
      id: 7,
      provider_key: "alipay",
      name: "Official Alipay",
      config: {},
      supported_types: ["alipay"],
      enabled: false,
      payment_mode: "",
      refund_enabled: false,
      allow_user_refund: false,
      limits: "",
      sort_order: 0,
    };
    getProviders.mockReset();
    getProviders
      .mockResolvedValueOnce({ data: [provider] })
      .mockResolvedValueOnce({ data: [{ ...provider, enabled: true }] });
    updateProvider.mockResolvedValue({ data: { ...provider, enabled: true } });

    const PaymentProviderListStub = defineComponent({
      emits: ["toggleField"],
      setup(_, { emit }) {
        return () =>
          h(
            "button",
            {
              class: "provider-toggle-stub",
              onClick: () => emit("toggleField", provider, "enabled"),
            },
            "toggle provider",
          );
      },
    });

    const wrapper = mount(SettingsView, {
      global: {
        stubs: {
          AppLayout: AppLayoutStub,
          RouterLink: true,
          Select: SelectStub,
          Toggle: ToggleStub,
          GroupSelector: GroupSelectorStub,
          Icon: true,
          ConfirmDialog: true,
          PaymentProviderList: PaymentProviderListStub,
          PaymentProviderDialog: true,
          GroupBadge: true,
          GroupOptionItem: true,
          ProxySelector: ProxySelectorStub,
          ImageUpload: ImageUploadStub,
          SettingsFireFlyExtension: SettingsFireFlyExtensionStub,
          SettingsKiroExtension: SettingsKiroExtensionStub,
          SettingsIDEExtension: SettingsIDEExtensionStub,
          BackupSettings: true,
        },
      },
    });

    await flushPromises();
    await openPaymentTab(wrapper);
    await wrapper.get(".provider-toggle-stub").trigger("click");
    await flushPromises();

    expect(updateProvider).toHaveBeenCalledWith(7, { enabled: true });
    expect(getProviders).toHaveBeenCalledTimes(2);
  });

  it("exposes Miaopay as an independent payment type and provider key", async () => {
    const wrapper = mountView();

    await flushPromises();
    await openPaymentTab(wrapper);

    const setupState = wrapper.vm.$.setupState as any;
    expect(
      setupState.allPaymentTypes.some(
        (option: { value: string }) => option.value === "miaopay",
      ),
    ).toBe(true);
    expect(
      setupState.providerKeyOptions.some(
        (option: { value: string }) => option.value === "miaopay",
      ),
    ).toBe(true);

    setupState.form.payment_enabled_types = ["miaopay"];
    await flushPromises();

    expect(setupState.enabledProviderKeyOptions).toEqual(
      expect.arrayContaining([
        expect.objectContaining({ value: "miaopay" }),
      ]),
    );
  });

  it("renders advanced scheduler copy as local experimental gateway policy", async () => {
    const wrapper = mountView();

    await flushPromises();

    expect(wrapper.text()).toContain("OpenAI 实验调度策略");
    expect(wrapper.text()).toContain(
      "默认关闭。开启后仅影响本网关在 OpenAI 账号间的实验性调度选择逻辑",
    );
    expect(wrapper.text()).not.toContain("OpenAI 高级调度器");
  });

  it("summarizes target and other-model actions, then switches to all models", async () => {
    getSettings.mockResolvedValueOnce({
      ...baseSettingsResponse,
      openai_fast_policy_settings: {
        rules: [
          {
            service_tier: "all",
            action: "filter",
            scope: "all",
            model_whitelist: ["gpt-5.6-sol"],
            fallback_action: "pass",
          },
        ],
      },
    });
    const wrapper = mountView();

    await flushPromises();
    await openGatewayTab(wrapper);

    const summary = wrapper.get('[data-testid="openai-fast-policy-summary-0"]');
    expect(summary.text()).toContain("目标模型");
    expect(summary.text()).toContain("过滤");
    expect(summary.text()).toContain("其他模型");
    expect(summary.text()).toContain("透传");

    await wrapper
      .get(
        '[role="group"][aria-labelledby="openai-fast-policy-models-label-0"] input[type="text"]',
      )
      .setValue("");
    expect(summary.text()).toContain("全部模型");
    expect(summary.text()).toContain("过滤");
    expect(summary.text()).not.toContain("其他模型");
    expect(summary.text()).not.toContain("透传");
  });

  it("loads and saves upstream billing probe settings from the gateway tab", async () => {
    getUpstreamBillingProbeSettings.mockResolvedValueOnce({
      enabled: false,
      interval_minutes: 45,
    });

    const wrapper = mountView();

    await flushPromises();
    await openGatewayTab(wrapper);

    const card = wrapper.get('[data-testid="upstream-billing-probe-settings"]');
    expect(card.isVisible()).toBe(true);
    expect(card.text()).toContain("上游倍率自动探测");
    expect(
      (card.get('[data-testid="upstream-billing-probe-enabled"]').element as HTMLInputElement)
        .checked,
    ).toBe(false);
    expect(card.find('[data-testid="upstream-billing-probe-interval"]').exists()).toBe(false);

    await card.get('[data-testid="upstream-billing-probe-enabled"]').setValue(true);
    await card.get('[data-testid="upstream-billing-probe-interval"]').setValue(60);
    await card.get('[data-testid="upstream-billing-probe-save"]').trigger("click");
    await flushPromises();

    expect(updateUpstreamBillingProbeSettings).toHaveBeenCalledWith({
      enabled: true,
      interval_minutes: 60,
    });
    expect(showSuccess).toHaveBeenCalledWith("上游倍率自动探测设置已保存");
  });

  it("loads and saves configurable Grok cross-client model mapping", async () => {
    getSettings.mockResolvedValueOnce({
      ...baseSettingsResponse,
      grok_default_text_model: "grok-4.1-fast",
      grok_cross_client_model_map_enabled: true,
    });
    const wrapper = mountView();

    await flushPromises();
    await openGatewayTab(wrapper);

    const modelInput = wrapper.get('[data-testid="grok-default-text-model"]');
    const mappingToggle = wrapper.get(
      '[data-testid="grok-cross-client-model-map-toggle"]',
    );
    expect((modelInput.element as HTMLInputElement).value).toBe("grok-4.1-fast");
    expect((mappingToggle.element as HTMLInputElement).checked).toBe(true);

    await modelInput.setValue("grok-custom-text");
    await mappingToggle.setValue(false);
    await wrapper.find("form").trigger("submit.prevent");
    await flushPromises();

    const payload = updateSettings.mock.calls.at(-1)?.[0] as Record<string, unknown>;
    expect(payload.grok_default_text_model).toBe("grok-custom-text");
    expect(payload.grok_cross_client_model_map_enabled).toBe(false);
  });

  it("loads and saves the OpenAI Responses first-token metric mode", async () => {
    getSettings.mockResolvedValueOnce({
      ...baseSettingsResponse,
      openai_ttft_mode: "visible",
    });
    const wrapper = mountView();

    await flushPromises();
    await openGatewayTab(wrapper);

    const modeSelect = wrapper.get('[data-testid="openai-ttft-mode"]');
    expect((modeSelect.element as HTMLSelectElement).value).toBe("visible");

    await modeSelect.setValue("semantic");
    await wrapper.find("form").trigger("submit.prevent");
    await flushPromises();

    const payload = updateSettings.mock.calls.at(-1)?.[0] as Record<string, unknown>;
    expect(payload.openai_ttft_mode).toBe("semantic");
  });

  describe("OpenCode Go request-driven usage copy", () => {
    it("distinguishes request debounce, maximum wait, and both switches in both locales", () => {
      const zh = zhSettings.settings.opencodeGoUsage;
      const en = enSettings.settings.opencodeGoUsage;
      expect(Object.keys(en).sort()).toEqual(Object.keys(zh).sort());
      expect(zh.debounceHint).toContain("最后一次模型请求后的安静期");
      expect(zh.debounceHint).toContain("小于最长等待时间");
      expect(en.debounceHint).toContain("Quiet period after the last model request");
      expect(en.debounceHint).toContain("shorter than the maximum wait");
      expect(zh.intervalHint).toContain("从上次刷新起");
      expect(en.intervalHint).toContain("since the previous refresh");
      expect(zh.enabledHint).toContain("全局开关与账号的自动刷新开关均开启");
      expect(en.enabledHint).toContain("Both the global switch and the account auto-refresh switch");
    });

    it.each(["zh-CN", "en-US"])("renders usage hints and preserves input ranges in %s", async (locale) => {
      localeRef.value = locale;
      const wrapper = mountView();
      try {
        await flushPromises();
        await openGatewayTab(wrapper);
        const copy = (locale === "zh-CN" ? zhSettings : enSettings).settings.opencodeGoUsage;
        const card = wrapper.get('[data-testid="opencode-go-usage-global-settings"]');
        for (const key of ["description", "enabledHint", "debounceHint", "intervalHint"] as const) {
          expect(card.text()).toContain(copy[key]);
        }
        const debounce = card.get('[data-testid="opencode-go-usage-global-debounce"]');
        const interval = card.get('[data-testid="opencode-go-usage-global-interval"]');
        expect(debounce.attributes("min")).toBe("1");
        expect(debounce.attributes("max")).toBe("60");
        expect(interval.attributes("min")).toBe("5");
        expect(interval.attributes("max")).toBe("1440");
      } finally {
        wrapper.unmount();
        localeRef.value = "zh-CN";
      }
    });
  });

  it("loads fail-safe-off Ollama Cloud usage refresh settings and saves an explicit opt-in", async () => {
    const wrapper = mountView();

    await flushPromises();
    await openGatewayTab(wrapper);

    const card = wrapper.get('[data-testid="ollama-cloud-usage-global-settings"]');
    expect(card.isVisible()).toBe(true);
    expect(
      (card.get('[data-testid="ollama-cloud-usage-global-enabled"]').element as HTMLInputElement)
        .checked,
    ).toBe(false);
    expect(card.find('[data-testid="ollama-cloud-usage-global-interval"]').exists()).toBe(false);

    await card.get('[data-testid="ollama-cloud-usage-global-enabled"]').setValue(true);
    await card.get('[data-testid="ollama-cloud-usage-global-debounce"]').setValue(3);
    await card.get('[data-testid="ollama-cloud-usage-global-interval"]').setValue(90);
    await card.get('[data-testid="ollama-cloud-usage-global-save"]').trigger("click");
    await flushPromises();

    expect(updateOllamaCloudUsageSettings).toHaveBeenCalledWith({
      enabled: true,
      interval_minutes: 90,
      debounce_minutes: 3,
    });
  });

  it.each([false, true])("clears the OAuth rate without losing zero (weighted=%s)", async (weighted) => {
    getSettings.mockResolvedValueOnce({
      ...baseSettingsResponse,
      openai_low_upstream_rate_priority_enabled: !weighted,
      openai_advanced_scheduler_enabled: weighted,
      openai_oauth_scheduling_rate_multiplier: 0.7,
    });
    const wrapper = mountView();
    await flushPromises();
    const input = wrapper.get('[data-testid="openai-oauth-scheduling-rate-multiplier"]');
    expect(input.attributes("required")).toBeUndefined();
    await input.setValue("");
    await wrapper.find("form").trigger("submit.prevent");
    await flushPromises();
    expect(updateSettings).toHaveBeenLastCalledWith(expect.objectContaining({
      openai_oauth_scheduling_rate_multiplier: null,
    }));
    await input.setValue("0");
    await wrapper.find("form").trigger("submit.prevent");
    await flushPromises();
    expect(updateSettings).toHaveBeenLastCalledWith(expect.objectContaining({
      openai_oauth_scheduling_rate_multiplier: 0,
    }));
    updateSettings.mockClear();
    await input.setValue("-1");
    await wrapper.find("form").trigger("submit.prevent");
    await flushPromises();
    expect(updateSettings).not.toHaveBeenCalled();
    expect(showError).toHaveBeenCalledWith(zhSettings.settings.openaiExperimentalScheduler.oauthRateInvalid);
  });

  describe("OAuth scheduling reference rate validation", () => {
    it("documents the default reference rate in both locales", () => {
      for (const locale of [zhSettings, enSettings]) {
        const copy = locale.settings.openaiExperimentalScheduler;
        for (const key of ["oauthRatePriorityDescription", "oauthRateWeightedDescription", "oauthRateInvalid"] as const) {
          expect(copy[key]).toContain("1.0");
        }
      }
    });

    it.each([false, true])("saves a finite OAuth reference rate (weighted=%s)", async (weighted) => {
      getSettings.mockResolvedValueOnce({
        ...baseSettingsResponse,
        openai_low_upstream_rate_priority_enabled: !weighted,
        openai_advanced_scheduler_enabled: weighted,
      });
      const wrapper = mountView();
      await flushPromises();
      await wrapper.get('[data-testid="openai-oauth-scheduling-rate-multiplier"]').setValue("0.7");
      await wrapper.find("form").trigger("submit.prevent");
      await flushPromises();
      expect(updateSettings).toHaveBeenCalledWith(expect.objectContaining({
        openai_oauth_scheduling_rate_multiplier: 0.7,
      }));
    });

    it.each([-1, Number.NaN, Number.POSITIVE_INFINITY, Number.NEGATIVE_INFINITY])(
      "rejects an invalid OAuth reference rate (%s)", async (value) => {
        const wrapper = mountView();
        await flushPromises();
        // Native number inputs sanitize non-finite values; exercise the save guard directly.
        const state = wrapper.vm.$.setupState as any;
        state.form.openai_oauth_scheduling_rate_multiplier = value;
        await wrapper.find("form").trigger("submit.prevent");
        await flushPromises();
        expect(updateSettings).not.toHaveBeenCalled();
        expect(showError).toHaveBeenCalledWith(zhSettings.settings.openaiExperimentalScheduler.oauthRateInvalid);
      },
    );
  });

  it("loads and preserves an explicitly cleared OAuth rate", async () => {
    getSettings.mockResolvedValueOnce({
      ...baseSettingsResponse,
      openai_advanced_scheduler_enabled: true,
      openai_oauth_scheduling_rate_multiplier: null,
    });
    const wrapper = mountView();
    await flushPromises();
    const input = wrapper.get<HTMLInputElement>('[data-testid="openai-oauth-scheduling-rate-multiplier"]');
    expect(input.element.value).toBe("");
    await wrapper.find("form").trigger("submit.prevent");
    await flushPromises();
    expect(updateSettings).toHaveBeenCalledWith(expect.objectContaining({
      openai_oauth_scheduling_rate_multiplier: null,
    }));
  });

  it("places and explains rate controls for both scheduling modes", async () => {
    const wrapper = mountView();

    await flushPromises();
    expect(
      wrapper.find('[data-testid="openai-oauth-scheduling-rate-multiplier"]').exists(),
    ).toBe(false);

    const lowRateToggle = wrapper.get('[data-testid="openai-low-rate-priority-toggle"]');
    await lowRateToggle.setValue(true);
    const priorityModeText = wrapper.text();
    expect(priorityModeText).toContain(
      zhSettings.settings.openaiExperimentalScheduler.oauthRatePriorityDescription,
    );
    expect(priorityModeText.indexOf("低倍率优先")).toBeLessThan(
      priorityModeText.indexOf("OAuth 调度参考倍率"),
    );
    expect(priorityModeText.indexOf("OAuth 调度参考倍率")).toBeLessThan(
      priorityModeText.indexOf("OpenAI 实验调度策略"),
    );

    const oauthRateInput = wrapper.get(
      '[data-testid="openai-oauth-scheduling-rate-multiplier"]',
    );
    await oauthRateInput.setValue("0.05");
    await wrapper.find("form").trigger("submit.prevent");
    await flushPromises();

    expect(updateSettings).toHaveBeenCalledWith(
      expect.objectContaining({
        openai_low_upstream_rate_priority_enabled: true,
        openai_oauth_scheduling_rate_multiplier: 0.05,
      }),
    );

    await wrapper
      .get('[data-testid="openai-advanced-scheduler-toggle"]')
      .setValue(true);
    expect(
      wrapper.find('[data-testid="openai-low-rate-priority-toggle"]').exists(),
    ).toBe(false);
    expect(
      wrapper.find('[data-testid="openai-oauth-scheduling-rate-multiplier"]').exists(),
    ).toBe(true);
    const weightedModeText = wrapper.text();
    expect(weightedModeText).toContain(
      zhSettings.settings.openaiExperimentalScheduler.oauthRateWeightedDescription,
    );
    expect(weightedModeText).not.toContain(
      zhSettings.settings.openaiExperimentalScheduler.oauthRatePriorityDescription,
    );
    expect(weightedModeText.indexOf("订阅优先")).toBeLessThan(
      weightedModeText.indexOf("OAuth 调度参考倍率"),
    );
    expect(weightedModeText.indexOf("OAuth 调度参考倍率")).toBeLessThan(
      weightedModeText.indexOf("调度权值覆盖"),
    );
    expect(weightedModeText).toContain("计费倍率");
  });

  it("passes translated upload and remove labels to the payment help image uploader", async () => {
    const wrapper = mountView();

    await flushPromises();
    await openPaymentTab(wrapper);

    const imageUploads = wrapper.findAll(".image-upload-stub");
    expect(imageUploads.length).toBeGreaterThan(0);

    const paymentHelpImageUpload = imageUploads.find(
      (node) => node.attributes("data-placeholder") === "admin.settings.payment.helpImagePlaceholder",
    );

    expect(paymentHelpImageUpload).toBeDefined();
    expect(paymentHelpImageUpload?.attributes("data-upload-label")).toBe("上传图片");
    expect(paymentHelpImageUpload?.attributes("data-remove-label")).toBe("移除");
  });

  it("normalizes null supported_types from API so provider card stays visible", async () => {
    // Backend returns null for supported_types when the list is empty
    // (Go nil slice → JSON null). Without normalization, ProviderCard's
    // isSelected() throws TypeError on null.includes(), causing the card
    // to vanish from the list.
    const providerWithNullTypes = {
      id: 42,
      provider_key: "easypay",
      name: "EasyPay",
      config: {},
      supported_types: null as unknown as string[],
      enabled: true,
      payment_mode: "",
      refund_enabled: false,
      allow_user_refund: false,
      limits: "",
      sort_order: 0,
    };
    getProviders.mockReset();
    getProviders.mockResolvedValue({ data: [providerWithNullTypes] });

    let receivedProviders: Array<Record<string, unknown>> = [];
    const PaymentProviderListCapture = defineComponent({
      props: {
        providers: {
          type: Array,
          default: () => [],
        },
      },
      setup(props) {
        receivedProviders = props.providers as Array<Record<string, unknown>>;
        return () => h("div", { class: "provider-list-capture" });
      },
    });

    const wrapper = mount(SettingsView, {
      global: {
        stubs: {
          AppLayout: AppLayoutStub,
          Select: SelectStub,
          Toggle: ToggleStub,
          Icon: true,
          ConfirmDialog: true,
          PaymentProviderList: PaymentProviderListCapture,
          PaymentProviderDialog: true,
          GroupBadge: true,
          GroupOptionItem: true,
          ProxySelector: true,
          ImageUpload: ImageUploadStub,
          BackupSettings: true,
        },
      },
    });

    await flushPromises();
    await openPaymentTab(wrapper);

    // The provider should still be in the list
    expect(receivedProviders.length).toBe(1);
    // supported_types should be normalized to an empty array, not null
    expect(Array.isArray(receivedProviders[0].supported_types)).toBe(true);
    expect(receivedProviders[0].supported_types).toEqual([]);
  });
});

describe("admin SettingsView wechat connect controls", () => {
  beforeEach(() => {
    getSettings.mockReset();
    getOpenAISettings.mockReset();
    updateSettings.mockReset();
    updateOpenAISettings.mockReset();
    getOpenAIModelListAccounts.mockReset();
    syncOpenAIModelList.mockReset();
    testOpenAIChatImageObjectStorage.mockReset();
    getOpenAIStreamRectifierAdaptiveStatus.mockReset();
    getOpenAIStreamRectifierAdaptiveModelStatuses.mockReset();
    getWebSearchEmulationConfig.mockReset();
    updateWebSearchEmulationConfig.mockReset();
    getAdminApiKey.mockReset();
    getOverloadCooldownSettings.mockReset();
    getRateLimit429CooldownSettings.mockReset();
    updateRateLimit429CooldownSettings.mockReset();
    getStreamTimeoutSettings.mockReset();
    getRectifierSettings.mockReset();
    getBetaPolicySettings.mockReset();
    getGroups.mockReset();
    getAllWithCount.mockReset();
    listProxies.mockReset();
    getProviders.mockReset();
    updateProvider.mockReset();
    createProvider.mockReset();
    deleteProvider.mockReset();
    fetchPublicSettings.mockReset();
    adminSettingsFetch.mockReset();
    showError.mockReset();
    showSuccess.mockReset();
    settingsFireFlyExtensionSave.mockReset();
    settingsKiroExtensionSave.mockReset();
    settingsIDEExtensionSave.mockReset();

    getSettings.mockResolvedValue({
      ...baseSettingsResponse,
      payment_visible_method_wxpay_source: "official_wxpay",
    });
    getOpenAISettings.mockResolvedValue({
      ...baseOpenAISettingsResponse,
    });
    getOpenAIModelListAccounts.mockResolvedValue([]);
    syncOpenAIModelList.mockImplementation(async () => ({
      ...baseOpenAISettingsResponse,
    }));
    updateSettings.mockImplementation(async (payload) => ({
      ...baseSettingsResponse,
      payment_visible_method_wxpay_source: "official_wxpay",
      ...payload,
    }));
    getWebSearchEmulationConfig.mockResolvedValue({
      enabled: false,
      providers: [],
    });
    updateWebSearchEmulationConfig.mockResolvedValue({
      enabled: false,
      providers: [],
    });
    testOpenAIChatImageObjectStorage.mockResolvedValue({
      ok: true,
      message: "object storage ok",
    });
    getOpenAIStreamRectifierAdaptiveModelStatuses.mockResolvedValue({
      items: [],
      global: {
        ...baseAdaptiveStatus,
        model: "all",
        upstream_model: "all",
      },
      total: 0,
      updated_at: baseAdaptiveStatus.updated_at,
    });
    getOpenAIStreamRectifierAdaptiveStatus.mockResolvedValue(baseAdaptiveStatus);
    getAdminApiKey.mockResolvedValue({
      exists: false,
      masked_key: "",
    });
    getOverloadCooldownSettings.mockResolvedValue({
      enabled: true,
      cooldown_minutes: 10,
    });
    getRateLimit429CooldownSettings.mockResolvedValue({
      enabled: true,
      cooldown_seconds: 5,
    });
    updateRateLimit429CooldownSettings.mockImplementation(async (payload) => payload);
    getStreamTimeoutSettings.mockResolvedValue({
      enabled: true,
      action: "temp_unsched",
      temp_unsched_minutes: 5,
      threshold_count: 3,
      threshold_window_minutes: 10,
    });
    getRectifierSettings.mockResolvedValue({
      enabled: true,
      thinking_signature_enabled: true,
      thinking_budget_enabled: true,
      apikey_signature_enabled: false,
      apikey_signature_patterns: [],
    });
    getBetaPolicySettings.mockResolvedValue({
      rules: [],
    });
    getGroups.mockResolvedValue([]);
    getAllWithCount.mockResolvedValue([]);
    listProxies.mockResolvedValue({
      items: [],
    });
    getProviders.mockResolvedValue({
      data: [],
    });
    fetchPublicSettings.mockResolvedValue(undefined);
    adminSettingsFetch.mockResolvedValue(undefined);
  });

  it("loads and echoes WeChat Connect fields from the backend payload", async () => {
    const wrapper = mountView();

    await flushPromises();
    await openSecurityTab(wrapper);

    expect(
      (
        wrapper.get('[data-testid="wechat-connect-mp-app-id"]')
          .element as HTMLInputElement
      ).value,
    ).toBe("wx-app-id-123");
    expect(
      (
        wrapper.get('[data-testid="wechat-connect-open-enabled"]')
          .element as HTMLInputElement
      ).checked,
    ).toBe(false);
    expect(
      (
        wrapper.get('[data-testid="wechat-connect-mp-enabled"]')
          .element as HTMLInputElement
      ).checked,
    ).toBe(true);
    expect(wrapper.find('[data-testid="wechat-connect-scopes"]').exists()).toBe(
      false,
    );
    expect(
      wrapper
        .get('[data-testid="wechat-connect-mp-app-secret"]')
        .attributes("placeholder"),
    ).toContain("密钥已配置");
    expect(
      (
        wrapper.get('[data-testid="wechat-connect-frontend-redirect-url"]')
          .element as HTMLInputElement
      ).value,
    ).toBe("/auth/wechat/callback");
  });

  it("links GitHub OAuth Apps guide to GitHub developer settings", async () => {
    getSettings.mockResolvedValueOnce({
      ...baseSettingsResponse,
      github_oauth_enabled: true,
    });

    const wrapper = mountView();

    await flushPromises();
    await openSecurityTab(wrapper);

    const link = wrapper.get('[data-testid="github-oauth-apps-guide-link"]');
    expect(link.text()).toContain("OAuth Apps");
    expect(link.attributes("href")).toBe("https://github.com/settings/developers");
    expect(link.attributes("target")).toBe("_blank");
    expect(link.attributes("rel")).toContain("noopener");
  });

  it("saves WeChat Connect fields using the backend contract and clears the secret after save", async () => {
    const wrapper = mountView();

    await flushPromises();
    await openSecurityTab(wrapper);

    await wrapper
      .get('[data-testid="wechat-connect-mp-app-id"]')
      .setValue("wx-app-id-updated");
    await wrapper
      .get('[data-testid="wechat-connect-mp-app-secret"]')
      .setValue("new-secret");
    await wrapper
      .get('[data-testid="wechat-connect-open-enabled"]')
      .setValue(true);
    await wrapper
      .get('[data-testid="wechat-connect-mp-enabled"]')
      .setValue(true);
    await wrapper
      .get('[data-testid="wechat-connect-redirect-url"]')
      .setValue("https://admin.example.com/api/v1/auth/oauth/wechat/callback");
    await wrapper
      .get('[data-testid="wechat-connect-frontend-redirect-url"]')
      .setValue("/auth/wechat/callback");
    await wrapper.find("form").trigger("submit.prevent");
    await flushPromises();

    expect(updateSettings).toHaveBeenCalledTimes(1);
    expect(updateSettings).toHaveBeenCalledWith(
      expect.objectContaining({
        wechat_connect_enabled: true,
        wechat_connect_app_id: "wx-app-id-updated",
        wechat_connect_open_enabled: true,
        wechat_connect_mp_enabled: true,
        wechat_connect_mp_app_id: "wx-app-id-updated",
        wechat_connect_mp_app_secret: "new-secret",
        wechat_connect_redirect_url:
          "https://admin.example.com/api/v1/auth/oauth/wechat/callback",
        wechat_connect_frontend_redirect_url: "/auth/wechat/callback",
      }),
    );
    const payload = updateSettings.mock.calls[0]?.[0];
    expect(payload).not.toHaveProperty("enable_openai_stream_rectifier");
    expect(payload).not.toHaveProperty("openai_usage_probe_method");
    expect(payload).not.toHaveProperty("openai_responses_developer_prefix_models");
    expect(payload).not.toHaveProperty("openai_warm_pool_enabled");
    expect(payload).not.toHaveProperty("openai_warm_pool_startup_group_ids");
    expect(payload).not.toHaveProperty(
      "openai_warm_pool_release_inactive_startup_groups",
    );
    expect(
      (
        wrapper.get('[data-testid="wechat-connect-mp-app-secret"]')
          .element as HTMLInputElement
      ).value,
    ).toBe("");
    expect(
      wrapper
        .get('[data-testid="wechat-connect-mp-app-secret"]')
        .attributes("placeholder"),
    ).toContain("密钥已配置");
  });

  it("collapses auth source defaults until the source is enabled", async () => {
    const wrapper = mountView();

    await flushPromises();
    await openUsersTab(wrapper);

    expect(
      (
        wrapper.get('[data-testid="auth-source-email-enabled"]')
          .element as HTMLInputElement
      ).checked,
    ).toBe(false);
    expect(
      wrapper.find('[data-testid="auth-source-email-panel"]').exists(),
    ).toBe(false);
    expect(wrapper.text()).not.toContain("注册即授权");

    await wrapper
      .get('[data-testid="auth-source-email-enabled"]')
      .setValue(true);

    expect(
      wrapper.find('[data-testid="auth-source-email-panel"]').exists(),
    ).toBe(true);
    expect(wrapper.text()).toContain("首次绑定时授权");
  });

  it("preserves optional OIDC compatibility flags instead of forcing them on save", async () => {
    getSettings.mockResolvedValueOnce({
      ...baseSettingsResponse,
      oidc_connect_enabled: true,
      oidc_connect_use_pkce: false,
      oidc_connect_validate_id_token: false,
    });

    const wrapper = mountView();

    await flushPromises();
    await openSecurityTab(wrapper);
    await wrapper.find("form").trigger("submit.prevent");
    await flushPromises();

    expect(updateSettings).toHaveBeenCalledTimes(1);
    expect(updateSettings).toHaveBeenCalledWith(
      expect.objectContaining({
        oidc_connect_use_pkce: false,
        oidc_connect_validate_id_token: false,
      }),
    );
  });
});

describe("admin SettingsView platform quota matrix", () => {
  beforeEach(() => {
    getSettings.mockReset();
    updateSettings.mockReset();
    getWebSearchEmulationConfig.mockReset();
    updateWebSearchEmulationConfig.mockReset();
    getAdminApiKey.mockReset();
    getOverloadCooldownSettings.mockReset();
    getRateLimit429CooldownSettings.mockReset();
    updateRateLimit429CooldownSettings.mockReset();
    getStreamTimeoutSettings.mockReset();
    getRectifierSettings.mockReset();
    getBetaPolicySettings.mockReset();
    getGroups.mockReset();
    listProxies.mockReset();
    getProviders.mockReset();
    updateProvider.mockReset();
    createProvider.mockReset();
    deleteProvider.mockReset();
    fetchPublicSettings.mockReset();
    adminSettingsFetch.mockReset();
    showError.mockReset();
    showSuccess.mockReset();
    localeRef.value = "zh-CN";

    getSettings.mockResolvedValue({ ...baseSettingsResponse });
    updateSettings.mockImplementation(async (payload) => ({
      ...baseSettingsResponse,
      ...payload,
    }));
    getWebSearchEmulationConfig.mockResolvedValue({ enabled: false, providers: [] });
    updateWebSearchEmulationConfig.mockResolvedValue({ enabled: false, providers: [] });
    getAdminApiKey.mockResolvedValue({ exists: false, masked_key: "" });
    getOverloadCooldownSettings.mockResolvedValue({});
    getRateLimit429CooldownSettings.mockResolvedValue({});
    updateRateLimit429CooldownSettings.mockResolvedValue({});
    getStreamTimeoutSettings.mockResolvedValue({});
    getRectifierSettings.mockResolvedValue({});
    getBetaPolicySettings.mockResolvedValue({});
    getGroups.mockResolvedValue([]);
    listProxies.mockResolvedValue({ items: [] });
    getProviders.mockResolvedValue({ data: [] });
  });

  it("从 baseSettings 加载默认平台配额数据并在 Users tab 渲染 7 平台行", async () => {
    const wrapper = mountView();
    await flushPromises();
    await openUsersTab(wrapper);

    expect(getSettings).toHaveBeenCalled();

    for (const platform of [
      "anthropic",
      "openai",
      "gemini",
      "antigravity",
      "grok",
      "typesafe",
      "kiro",
    ]) {
      expect(
        wrapper.get(`[data-testid="default-platform-quota-row-${platform}"]`).exists(),
      ).toBe(true);
    }
    expect(
      wrapper.get('[data-testid="default-platform-quota-row-kiro"]').text(),
    ).toContain("Kiro");
    expect(zhLocale.admin.settings.platformQuota.platforms.kiro).toBe("Kiro");
    expect(enLocale.admin.settings.platformQuota.platforms.kiro).toBe("Kiro");
  });

  it("保存时 updateSettings payload 应包含嵌套 default_platform_quotas 对象（含全 7 平台）", async () => {
    const wrapper = mountView();
    await flushPromises();
    await openUsersTab(wrapper);

    await wrapper.find("form").trigger("submit.prevent");
    await flushPromises();

    expect(updateSettings).toHaveBeenCalled();
    const lastCallArgs = updateSettings.mock.calls.at(-1);
    expect(lastCallArgs).toBeDefined();
    const payload = lastCallArgs![0] as Record<string, unknown>;

    // 应携带嵌套对象，而非扁平字段
    expect(payload).toHaveProperty("default_platform_quotas");
    const quotas = payload["default_platform_quotas"] as Record<string, unknown>;
    const platforms = [
      "anthropic",
      "openai",
      "gemini",
      "antigravity",
      "grok",
      "typesafe",
      "kiro",
    ];
    for (const p of platforms) {
      expect(quotas).toHaveProperty(p);
      const pq = quotas[p] as Record<string, unknown>;
      expect(pq).toHaveProperty("daily");
      expect(pq).toHaveProperty("weekly");
      expect(pq).toHaveProperty("monthly");
    }

    // 不应存在旧扁平字段
    expect(payload).not.toHaveProperty("default_platform_quota_anthropic_daily");
    expect(payload).not.toHaveProperty("default_platform_quota_openai_weekly");
  });

  it("加载并保存无关设置时保留系统和全部认证来源的 Kiro 配额", async () => {
    const authSources = [
      "email",
      "linuxdo",
      "oidc",
      "wechat",
      "github",
      "google",
      "dingtalk",
    ] as const;
    const authSourceKiroQuotas = Object.fromEntries(
      authSources.map((source, index) => [
        `auth_source_default_${source}_platform_quotas`,
        {
          kiro: {
            daily: index + 1,
            weekly: (index + 1) * 10,
            monthly: (index + 1) * 100,
          },
        },
      ]),
    );
    getSettings.mockResolvedValueOnce({
      ...baseSettingsResponse,
      ...authSourceKiroQuotas,
      default_platform_quotas: {
        ...baseSettingsResponse.default_platform_quotas,
        kiro: { daily: 6, weekly: 30, monthly: 120 },
      },
    });

    const wrapper = mountView();
    await flushPromises();
    await openSecurityTab(wrapper);
    (wrapper.vm.$.setupState as any).form.site_subtitle = "Unrelated settings change";
    await wrapper.find("form").trigger("submit.prevent");
    await flushPromises();

    const payload = updateSettings.mock.calls.at(-1)![0] as Record<string, unknown>;
    const systemQuotas = payload.default_platform_quotas as Record<
      string,
      Record<string, number | null>
    >;
    expect(systemQuotas.kiro).toEqual({ daily: 6, weekly: 30, monthly: 120 });

    for (const [index, source] of authSources.entries()) {
      const quotas = payload[
        `auth_source_default_${source}_platform_quotas`
      ] as Record<string, Record<string, number | null>>;
      expect(quotas.kiro).toEqual({
        daily: index + 1,
        weekly: (index + 1) * 10,
        monthly: (index + 1) * 100,
      });
    }
  });

  it("加载后 form.default_platform_quotas 含全 7 平台，从嵌套 JSON 正确读取数值", async () => {
    getSettings.mockResolvedValueOnce({
      ...baseSettingsResponse,
      default_platform_quotas: {
        anthropic: { daily: 5, weekly: null, monthly: null },
        openai:    { daily: null, weekly: 12.5, monthly: null },
        // gemini / antigravity / grok / typesafe / kiro 缺失 → 应被归一化为全 null
      },
    });

    const wrapper = mountView();
    await flushPromises();
    await openUsersTab(wrapper);

    await wrapper.find("form").trigger("submit.prevent");
    await flushPromises();

    const payload = updateSettings.mock.calls.at(-1)![0] as Record<string, unknown>;
    const quotas = payload["default_platform_quotas"] as Record<string, Record<string, unknown>>;

    expect(quotas["anthropic"]?.["daily"]).toBe(5);
    expect(quotas["openai"]?.["weekly"]).toBe(12.5);
    // 缺失平台应补全为 null
    expect(quotas["gemini"]).toEqual({ daily: null, weekly: null, monthly: null });
    expect(quotas["antigravity"]).toEqual({ daily: null, weekly: null, monthly: null });
    expect(quotas["typesafe"]).toEqual({ daily: null, weekly: null, monthly: null });
    expect(quotas["grok"]).toEqual({ daily: null, weekly: null, monthly: null });
    expect(quotas["kiro"]).toEqual({ daily: null, weekly: null, monthly: null });
  });

  it("空输入（v-model.number 产出 \"\"）在提交时清洗为 null 而非空字符串", async () => {
    // 模拟后端返回带有 anthropic daily 值的配额
    getSettings.mockResolvedValueOnce({
      ...baseSettingsResponse,
      default_platform_quotas: {
        anthropic: { daily: 10, weekly: null, monthly: null },
        openai:    { daily: null, weekly: null, monthly: null },
        gemini:    { daily: null, weekly: null, monthly: null },
        antigravity: { daily: null, weekly: null, monthly: null },
      },
    });

    const wrapper = mountView();
    await flushPromises();
    await openUsersTab(wrapper);

    // 找到 anthropic daily 输入框并清空（模拟用户删除值）
    const anthropicDailyInput = wrapper
      .get('[data-testid="default-platform-quota-row-anthropic"]')
      .find('input[type="number"]');

    // 设置为空字符串，模拟 v-model.number 在清空时产出 ""
    await anthropicDailyInput.setValue("");

    await wrapper.find("form").trigger("submit.prevent");
    await flushPromises();

    const payload = updateSettings.mock.calls.at(-1)![0] as Record<string, unknown>;
    const quotas = payload["default_platform_quotas"] as Record<string, Record<string, unknown>>;
    // 不管输入是什么，提交值应为 null（而非 "" 或 NaN）
    expect(quotas["anthropic"]?.["daily"]).toBe(null);
  });
});
