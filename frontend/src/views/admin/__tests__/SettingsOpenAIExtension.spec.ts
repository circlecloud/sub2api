import { flushPromises, mount, RouterLinkStub } from "@vue/test-utils";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { defineComponent, h, reactive } from "vue";
import { createMemoryHistory, createRouter, type Router } from "vue-router";

import { adminAPI } from "@/api";
import type { OpenAIExcelToolProtocol, OpenAIModelListAccountCandidate, SystemSettings } from "@/api/admin/settings";
import SettingsOpenAIExtension from "../SettingsOpenAIExtension.vue";
import { defaultExcelJSONRawFields, excelJSONRawMethodRows, type ExcelJSONRawMethodRow } from '@/utils/openaiExcelJSONRawFields';
import ModelTagInput from '@/components/admin/channel/ModelTagInput.vue';
import { getModelsByPlatform } from '@/composables/useModelWhitelist';
import { createExcelToolTransportRow, excelToolTransportRows, type ExcelToolTransportRow } from '@/utils/openaiExcelToolTransport';

const {
  getOpenAIModelListAccounts,
  syncOpenAIModelList,
  getOpenAIExcelModelListAccounts,
  syncOpenAIExcelModelList,
  showSuccess,
  showError,
} = vi.hoisted(() => ({
  getOpenAIModelListAccounts: vi.fn(),
  syncOpenAIModelList: vi.fn(),
  getOpenAIExcelModelListAccounts: vi.fn(),
  syncOpenAIExcelModelList: vi.fn(),
  showSuccess: vi.fn(),
  showError: vi.fn(),
}));

vi.mock("@/api", () => ({
  adminAPI: {
    settings: {
      getOpenAIModelListAccounts,
      syncOpenAIModelList,
      getOpenAIExcelModelListAccounts,
      syncOpenAIExcelModelList,
      testOpenAIChatImageObjectStorage: vi.fn(),
    },
  },
}));

vi.mock("@/stores", () => ({
  useAppStore: () => ({ showSuccess, showError }),
}));

vi.mock("@/utils/apiError", () => ({
  extractApiErrorMessage: (_error: unknown, fallback: string) => fallback,
}));

vi.mock("vue-i18n", async () => {
  const actual = await vi.importActual<typeof import("vue-i18n")>("vue-i18n");
  const { default: enLocale } = await import("@/i18n/locales/en");
  const resolvedLocaleKeys = new Set([
    "admin.excelDashboard.title",
    "admin.settings.openaiRectifier.responseHeaderPhaseTitle",
    "admin.settings.openaiRectifier.firstTokenPhaseTitle",
    "admin.settings.openaiRectifier.phaseEnabledLabel",
    "admin.settings.openaiStickySessionNoSlotAction.label",
    "admin.settings.openaiStickySessionNoSlotAction.hint",
    "admin.settings.openaiStickySessionNoSlotAction.optionWait",
    "admin.settings.openaiStickySessionNoSlotAction.optionSwitchAccount",
    "admin.settings.openaiStickySessionNoSlotAction.optionExceedConcurrency",
  ]);
  const resolveLocaleKey = (key: string): unknown =>
    key.split(".").reduce<unknown>((value, segment) => {
      if (!value || typeof value !== "object") return undefined;
      return (value as Record<string, unknown>)[segment];
    }, enLocale);

  return {
    ...actual,
    useI18n: () => ({
      locale: { value: 'en' },
      t: (key: string) => {
        if (!resolvedLocaleKeys.has(key)) return key;
        const resolved = resolveLocaleKey(key);
        return typeof resolved === "string" ? resolved : key;
      },
    }),
  };
});

const SelectStub = defineComponent({
  props: {
    modelValue: {
      type: [String, Number, Boolean],
      default: "",
    },
    options: {
      type: Array,
      default: () => [],
    },
    searchable: {
      type: [Boolean, String],
      default: "auto",
    },
    valueKey: {
      type: String,
      default: "value",
    },
    labelKey: {
      type: String,
      default: "label",
    },
  },
  emits: ["update:modelValue", "search"],
  setup(props, { attrs, emit }) {
    return () =>
      h(
        "select",
        {
          ...attrs,
          value: props.modelValue,
          "data-searchable": String(props.searchable),
          onChange: (event: Event) => {
            const raw = (event.target as HTMLSelectElement).value;
            const selected = (props.options as Array<Record<string, unknown>>).find(
              (option) => String(option[props.valueKey]) === raw,
            );
            emit("update:modelValue", selected?.[props.valueKey] ?? raw);
          },
        },
        (props.options as Array<Record<string, unknown>>).map((option) =>
          h("option", { value: option[props.valueKey] as string | number }, String(option[props.labelKey] ?? "")),
        ),
      );
  },
});

const ToggleStub = defineComponent({
  props: { modelValue: { type: Boolean, default: false } },
  emits: ["update:modelValue"],
  setup(props, { attrs, emit }) {
    return () =>
      h("input", {
        ...attrs,
        type: "checkbox",
        checked: props.modelValue,
        onChange: (event: Event) => emit("update:modelValue", (event.target as HTMLInputElement).checked),
      });
  },
});

function createForm(overrides: Partial<SystemSettings> = {}) {
  return reactive({
    openai_excel_protocol_repair_enabled: false,
    openai_excel_tool_transport: { default: 'raw', models: {} },
    openai_excel_json_raw_fields: defaultExcelJSONRawFields(),
    openai_excel_tool_filter: { mode: 'whitelist', names: [] },
    openai_excel_retry_intervals: [],
    openai_excel_retry_status_codes: [429],
    openai_excel_retry_sse_error_codes: ['rate_limit_exceeded'],
    enable_openai_stream_rectifier: true,
    enable_openai_stream_response_header_rectifier: true,
    enable_openai_stream_first_token_rectifier: true,
    openai_stream_response_header_rectifier_timeouts: [8, 10],
    openai_stream_first_token_rectifier_timeouts: [5, 8],
    enable_openai_stream_rectifier_adaptive: false,
    openai_stream_rectifier_adaptive: {
      window_seconds: 300,
      window_max_samples: 200,
      min_samples: 20,
      min_success_samples: 10,
      response_header_quantile: 0.9,
      first_token_quantile: 0.95,
      ewma_alpha: 0.3,
      response_header_min_seconds: 3,
      response_header_max_seconds: 30,
      response_header_hard_max_seconds: 60,
      first_token_min_seconds: 3,
      first_token_max_seconds: 30,
      first_token_hard_max_seconds: 60,
      max_increase_ratio: 0.5,
      max_decrease_ratio: 0.3,
      retry_rate_high_watermark: 0.2,
      retry_success_increase_threshold: 0.6,
      retry_success_freeze_threshold: 0.2,
      upstream_error_rate_gate: 0.3,
      exhausted_rate_gate: 0.3,
      decision_ttl_seconds: 60,
      freeze_min_seconds: 120,
      freeze_bad_windows: 2,
      recovery_good_windows: 2,
      probation_seconds: 120,
      min_retry_samples_for_gate: 5,
    },
    openai_usage_probe_method: "wham",
    openai_responses_developer_prefix_models: ['gpt-6.2-sol', 'gpt-6.2-astra'],
    openai_model_router_block: { enabled: false, rules: [] },
    openai_sticky_session_no_slot_action: "wait",
    openai_image_stream_keepalive_enabled: true,
    openai_image_stream_keepalive_interval_seconds: 10,
    openai_login_image_request_cooldown_seconds: 60,





    openai_web_backend_config: {
      timezone: "America/New_York",
      prompt_max_length: 1024,
      poll_timeout_seconds: 300,
      poll_min_interval_seconds: 10,
    },
    openai_free_model_ids: ["free-a", "free-b"],
    openai_paid_model_ids: ["paid-a", "paid-b"],
    openai_image_backend_config: {
      timezone: "America/New_York",
      prompt_max_length: 1024,
      poll_timeout_seconds: 300,
      poll_min_interval_seconds: 10,
    },
    openai_chat_image_object_storage: {
      enabled: false,
      endpoint: "",
      region: "",
      bucket: "",
      access_key_id: "",
      secret_access_key: "",
      secret_access_key_configured: false,
      prefix: "",
      force_path_style: false,
      url_strategy: "public_url",
      public_base_url: "",
      presign_ttl_seconds: 3600,
      upload_timeout_seconds: 15,
      max_bytes: 10485760,
      mirror_remote_url: false,
      fallback_to_data_url: true,
      proxy_id: null,
    },
    openai_web_backend_model_mapping: { default_model: "auto", model_mapping: {} },
    openai_image_backend_model_mapping: { default_model: "auto", model_mapping: {} },
    openai_image_responses_model_mapping: { default_model: "", model_mapping: {} },
    openai_warm_pool_enabled: false,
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
    openai_warm_pool_startup_group_ids: [],
    openai_warm_pool_release_inactive_startup_groups: false,
    ...overrides,
  } as unknown as SystemSettings);
}

function createModelListAccount(
  id: number,
  name: string,
  overrides: Partial<OpenAIModelListAccountCandidate> = {},
): OpenAIModelListAccountCandidate {
  return {
    id,
    name,
    email: `${name.replace(/\s+/g, ".")}@example.com`,
    plan_type: "plus",
    type: "oauth",
    status: "active",
    ...overrides,
  };
}

function mountExtension(form = createForm(), excelToolTransportLoaded = true, excelJSONRawFieldsLoaded = true, selectStub: typeof SelectStub | false = SelectStub, router?: Router) {
  const rows = reactive(excelToolTransportRows(form.openai_excel_tool_transport.models));
  const methodRows = reactive(excelJSONRawMethodRows(form.openai_excel_json_raw_fields));
  const wrapper = mount(SettingsOpenAIExtension, {
    attachTo: router ? document.body : undefined,
    props: {
      form,
      responsesDeveloperPrefixModelOptions: [...getModelsByPlatform('openai'), ...form.openai_free_model_ids, ...form.openai_paid_model_ids],
      excelTempRules: [],
      excelTempRulesLoaded: true,
      excelToolTransportRows: rows,
      excelToolTransportLoaded,
      excelJSONRawFieldsLoaded,
      excelJSONRawMethodRows: methodRows,
      excelToolFilterLoaded: true,
      excelToolFilterNamesDraft: form.openai_excel_tool_filter.names.join('\n'),
      'onUpdate:excelToolFilterNamesDraft': (value: string) => { void wrapper.setProps({ excelToolFilterNamesDraft: value }); },
      'onUpdate:excelJSONRawMethodRows': (value: ExcelJSONRawMethodRow[]) => {
        methodRows.splice(0, methodRows.length, ...value);
      },
      'onUpdate:excelToolTransportRows': (value: ExcelToolTransportRow[]) => {
        rows.splice(0, rows.length, ...value);
      },
      activeGroups: [],
      proxies: [],
    },
    global: {
      plugins: router ? [router] : [],
      stubs: {
        RouterLink: router ? false : RouterLinkStub,
        Select: selectStub,
        Toggle: ToggleStub,
        ProxySelector: true,
        GroupSelector: true,
      },
    },
  });
  return wrapper;
}

async function openOpenAISection(
  wrapper: ReturnType<typeof mountExtension>,
  section: "request-processing" | "rectifier" | "model-list" | "warm-pool" | "web-capability",
) {
  await wrapper.get(`[data-testid="openai-section-tab-${section}"]`).trigger("click");
  await flushPromises();
}

async function openWebCapabilitySection(wrapper: ReturnType<typeof mountExtension>) {
  await openOpenAISection(wrapper, "web-capability");
}

async function openWebCapabilityTab(
  wrapper: ReturnType<typeof mountExtension>,
  tab: "web-settings" | "image-model-mapping",
) {
  await openWebCapabilitySection(wrapper);
  await wrapper.get(`[data-testid="openai-web-capability-tab-${tab}"]`).trigger("click");
  await flushPromises();
}

describe("SettingsOpenAIExtension", () => {
  beforeEach(() => {
    vi.useRealTimers();
    vi.clearAllMocks();
    getOpenAIExcelModelListAccounts.mockReset().mockImplementation(async ({ tier }) => [
      { id: tier === 'free' ? 301 : 302, name: 'Excel shadow', email: 'excel@example.com', plan_type: tier === 'free' ? 'free' : 'plus', type: 'oauth', status: 'active' },
      { id: tier === 'free' ? 303 : 304, name: 'Excel two', email: '', plan_type: tier === 'free' ? 'free' : 'plus', type: 'oauth', status: 'active' },
    ]);
    syncOpenAIExcelModelList.mockReset();
    vi.mocked(adminAPI.settings.getOpenAIModelListAccounts).mockImplementation(async ({ tier, q }) => [
      {
        id: tier === "free" ? 101 : 202,
        name: `${tier} account ${q}`.trim(),
        email: `${tier}@example.com`,
        plan_type: tier === "free" ? "free" : "plus",
        type: "oauth",
        status: "active",
      },
    ]);
  });

  it('opens the built-in observability page from the Excel tab while rule settings are unavailable', async () => {
    const dashboard = '/admin/excel-dashboard';
    const routeComponent = { template: '<div />' };
    const router = createRouter({
      history: createMemoryHistory(),
      routes: [
        { path: '/admin/settings', component: routeComponent },
        { path: dashboard, component: routeComponent },
      ],
    });
    await router.push('/admin/settings');
    const wrapper = mountExtension(createForm(), false, false, SelectStub, router);
    await wrapper.setProps({ excelToolFilterLoaded: false, excelTempRulesLoaded: false });

    const panel = wrapper.get('[data-testid="openai-section-excel"]');
    const link = panel.get(`a[href="${dashboard}"]`);
    expect(panel.element.firstElementChild).toBe(link.element);
    const excelTab = wrapper.get('[data-testid="openai-section-tab-excel"]');
    for (const tab of wrapper.get('[data-testid="openai-section-tabs"]').findAll('[role="tab"]')) {
      if (tab.attributes('id') === excelTab.attributes('id')) continue;
      await tab.trigger('click');
      expect(link.isVisible()).toBe(false);
    }

    await excelTab.trigger('click');
    expect(link.isVisible()).toBe(true);
    expect(link.text()).toBe('Excel Request Observability');
    await link.trigger('click');
    await flushPromises();
    expect(router.currentRoute.value.path).toBe(dashboard);
    wrapper.unmount();
  });

  it('switches filter modes over one retained list and disables list editing in off mode', async () => {
    const form = createForm({ openai_excel_tool_filter: { mode: 'whitelist', names: ['private.compute', '执行'] } });
    const wrapper = mountExtension(form);
    const card = wrapper.get('[data-testid="openai-excel-tool-filter-card"]');
    const names = card.get<HTMLInputElement>('[data-testid="openai-excel-tool-filter-names"]');
    const tags = () => card.findAll('[data-testid="tool-filter-tag-value"]').map(tag => tag.text());
    const mode = card.get('[data-testid="openai-excel-tool-filter-mode"]');
    expect(tags()).toEqual(['private.compute', '执行']);
    expect(card.get('label[for="openai-excel-tool-filter-mode"]').exists()).toBe(true);
    expect(card.get('label[for="openai-excel-tool-filter-names"]').text()).toContain('toolFilterWhitelist');
    await names.trigger('paste', { clipboardData: { getData: () => 'private.compute\nPrivate.compute\n℘tool' } });
    await names.setValue('pending.tool');
    const draft = wrapper.vm.snapshotExcelToolFilterInputDraft();
    await mode.setValue('blacklist');
    expect(card.get('label[for="openai-excel-tool-filter-names"]').text()).toContain('toolFilterBlacklist');
    expect(tags()).toEqual(['private.compute', '执行', 'Private.compute', '℘tool']);
    expect(names.element.value).toBe('pending.tool');
    await mode.setValue('off');
    expect(names.element.matches(':disabled')).toBe(true);
    expect(card.findAll<HTMLButtonElement>('[data-testid="tool-filter-tag-remove"], [data-testid="tool-filter-tag-add"]').every(button => button.element.disabled)).toBe(true);
    expect(names.element.value).toBe('pending.tool');
    expect(wrapper.vm.snapshotExcelToolFilterInputDraft()).toBe(draft);
    expect(() => wrapper.vm.validateExcelToolFilter()).toThrow('toolFilterPendingName');
    await mode.setValue('whitelist');
    expect(names.element.matches(':disabled')).toBe(false);
    await names.trigger('keydown', { key: 'Enter' });
    expect(tags()).toEqual(['private.compute', '执行', 'Private.compute', '℘tool', 'pending.tool']);
    expect(() => wrapper.vm.validateExcelToolFilter()).not.toThrow();
    expect(form.openai_excel_tool_filter.names).toEqual(['private.compute', '执行']);
    wrapper.unmount();
  });

  it('disables untrusted filter configuration and exposes accessible validation errors', async () => {
    const wrapper = mountExtension();
    const card = wrapper.get('[data-testid="openai-excel-tool-filter-card"]');
    const names = card.get('[data-testid="openai-excel-tool-filter-names"]');
    await names.setValue('bad*name');
    expect(names.attributes('aria-invalid')).toBe('true');
    expect(names.attributes('aria-describedby')).toBe(card.get('[data-testid="openai-excel-tool-filter-error"]').attributes('id'));
    expect(card.get('[role="alert"]').text()).toContain('toolFilterInvalidName');
    expect(() => wrapper.vm.validateExcelToolFilter()).toThrow('toolFilterInvalidName');
    await wrapper.setProps({ excelToolFilterLoaded: false });
    expect(card.get('[data-testid="openai-excel-tool-filter-unavailable"]').attributes('role')).toBe('alert');
    expect(names.element.matches(':disabled')).toBe(true);
    expect((names.element as HTMLInputElement).value).toBe('bad*name');
    expect(() => wrapper.vm.validateExcelToolFilter()).not.toThrow();
    wrapper.unmount();
  });

  it('shows the default Responses migration tags and selects, filters and removes existing models', async () => {
    const form = createForm();
    const wrapper = mountExtension(form);
    await openOpenAISection(wrapper, 'request-processing');
    const models = wrapper.get('[data-testid="openai-responses-developer-prefix-models"]');
    const input = models.get('input');
    expect(models.findAll('span.inline-flex').map(tag => tag.text())).toEqual(['gpt-6.2-sol', 'gpt-6.2-astra']);
    expect(models.findComponent(ModelTagInput).props('restrictToSuggestions')).toBe(true);
    expect(wrapper.get('label[for="openai-responses-developer-prefix-models"]').exists()).toBe(true);
    await input.trigger('focus');
    expect(models.find('[data-testid="model-suggestion-gpt-6.2-sol"]').exists()).toBe(false);
    await input.setValue('FREE-A');
    expect(models.findAll('[data-testid^="model-suggestion-"]').map(option => option.text())).toEqual(['free-a']);
    await models.get('[data-testid="model-suggestion-free-a"]').trigger('mousedown');
    expect(form.openai_responses_developer_prefix_models).toEqual(['gpt-6.2-sol', 'gpt-6.2-astra', 'free-a']);
    await models.findAll('span.inline-flex button')[2]!.trigger('click');
    expect(form.openai_responses_developer_prefix_models).toEqual(['gpt-6.2-sol', 'gpt-6.2-astra']);
    await input.trigger('focus');
    await input.setValue('gpt-6.1-sol');
    await models.get('[data-testid="model-suggestion-gpt-6.1-sol"]').trigger('mousedown');
    expect(form.openai_responses_developer_prefix_models).toContain('gpt-6.1-sol');
    wrapper.unmount();
  });

  it('rejects models outside the directory on Enter, Tab, blur and paste, and allows removing every tag', async () => {
    const form = createForm();
    const wrapper = mountExtension(form);
    await openOpenAISection(wrapper, 'request-processing');
    const models = wrapper.get('[data-testid="openai-responses-developer-prefix-models"]');
    const input = models.get('input');
    await input.trigger('focus');
    for (const value of ['not-in-model-directory', 'GPT-6.1-SOL']) {
      await input.setValue(value);
      await input.trigger('keydown', { key: 'Enter' });
      await input.trigger('keydown', { key: 'Tab' });
      await input.trigger('blur');
      expect(form.openai_responses_developer_prefix_models).toEqual(['gpt-6.2-sol', 'gpt-6.2-astra']);
    }
    await input.trigger('paste', { clipboardData: { getData: () => 'not-in-model-directory,gpt-6.1-sol,claude-opus-5' } });
    expect(form.openai_responses_developer_prefix_models).toEqual(['gpt-6.2-sol', 'gpt-6.2-astra', 'gpt-6.1-sol']);
    for (let index = 0; index < 3; index++) {
      await models.get('span.inline-flex button').trigger('click');
    }
    expect(form.openai_responses_developer_prefix_models).toEqual([]);
    expect(models.findAll('span.inline-flex')).toHaveLength(0);
    expect(input.attributes('placeholder')).toBe('admin.settings.openaiResponsesDeveloperPrefix.placeholder');
    wrapper.unmount();
  });

  it('edits RAW/JSON/JSON RAW defaults and exact custom model overrides as drafts', async () => {
    const form = createForm({
      openai_excel_tool_transport: { default: 'raw', models: { 'GPT-Custom-Suffix': 'json' } },
      openai_excel_free_models: ['catalog-model', 'shared', 'Case-ID'],
      openai_excel_paid_models: ['shared', 'case-id'],
    });
    const wrapper = mountExtension(form);
    await flushPromises();
    const card = wrapper.get('[data-testid="openai-excel-tool-transport-card"]');
    expect(card.get('h2').text()).toBe('admin.settings.openaiExcel.toolTransportTitle');
    expect(card.text()).toContain('admin.settings.openaiExcel.toolTransportFallback');
    expect(card.get('[data-testid="openai-excel-tool-transport-default"]').findAll('option').map(option => option.text())).toEqual(['RAW', 'JSON', 'JSON RAW']);
    expect(card.get('[data-testid="openai-excel-tool-transport-protocol-0"]').findAll('option').map(option => option.text())).toEqual(['RAW', 'JSON', 'JSON RAW']);
    const firstModels = card.get('[data-testid="openai-excel-tool-transport-model-0"]');
    expect(card.findAllComponents(ModelTagInput)[0]?.props('rawPaste')).toBe(true);
    expect(firstModels.text()).toContain('GPT-Custom-Suffix');
    await firstModels.get('input').trigger('focus');
    expect(firstModels.findAll('[data-testid^="model-suggestion-"]').map(option => option.text())).toEqual(['catalog-model', 'shared', 'Case-ID', 'case-id']);
    await firstModels.get('input').setValue('Another-Model');
    await firstModels.get('input').trigger('keydown', { key: 'Enter' });
    await card.get('[data-testid="openai-excel-tool-transport-default"]').setValue('json_raw');
    expect(form.openai_excel_tool_transport.default).toBe('json_raw');
    const firstRow = card.get('[data-testid="openai-excel-tool-transport-row-0"]');
    expect(firstRow.text()).toContain('common.actions');
    expect(card.find('[data-testid="openai-excel-tool-transport-add"]').exists()).toBe(false);
    for (const [action, symbol, label] of [['remove', '-', 'common.delete'], ['add', '+', 'admin.settings.openaiExcel.toolTransportAdd']]) {
      const button = firstRow.get(`[data-testid="openai-excel-tool-transport-${action}-0"]`);
      expect(button.text()).toBe(symbol);
      expect(button.attributes('type')).toBe('button');
      expect(button.attributes('aria-label')).toBe(label);
      expect(button.attributes('title')).toBe(label);
    }
    await firstRow.get('[data-testid="openai-excel-tool-transport-add-0"]').trigger('click');
    expect(wrapper.props('excelToolTransportRows')[1]?.protocol).toBe('json_raw');
    await card.get('[data-testid="openai-excel-tool-transport-model-1"] input').setValue('gpt-custom-suffix');
    await card.get('[data-testid="openai-excel-tool-transport-protocol-1"]').setValue('raw');
    expect(() => wrapper.vm.validateExcelToolTransport()).not.toThrow();
    expect(wrapper.props('excelToolTransportRows')).toEqual([
      { id: expect.any(Number), models: ['GPT-Custom-Suffix', 'Another-Model'], protocol: 'json' },
      { id: expect.any(Number), models: ['gpt-custom-suffix'], protocol: 'raw' },
    ]);
    expect(form.openai_excel_tool_transport.models).toEqual({ 'GPT-Custom-Suffix': 'json' });
    await card.get('[data-testid="openai-excel-tool-transport-remove-0"]').trigger('click');
    expect(wrapper.props('excelToolTransportRows')).toEqual([{ id: expect.any(Number), models: ['gpt-custom-suffix'], protocol: 'raw' }]);
    await card.get('[data-testid="openai-excel-tool-transport-remove-0"]').trigger('click');
    expect(form.openai_excel_tool_transport.default).toBe('json_raw');
    expect(wrapper.props('excelToolTransportRows')).toEqual([]);
    const emptyAdd = card.get('[data-testid="openai-excel-tool-transport-add"]');
    expect(emptyAdd.text()).toBe('+');
    expect(emptyAdd.attributes('type')).toBe('button');
    expect(emptyAdd.attributes('aria-label')).toBe('admin.settings.openaiExcel.toolTransportAdd');
    expect(emptyAdd.attributes('title')).toBe('admin.settings.openaiExcel.toolTransportAdd');
    await emptyAdd.trigger('click');
    expect(wrapper.props('excelToolTransportRows')).toEqual([{ id: expect.any(Number), models: [], protocol: 'json_raw' }]);
    expect(card.find('[data-testid="openai-excel-tool-transport-add"]').exists()).toBe(false);
    expect(card.find('[data-testid="openai-excel-tool-transport-reset"]').exists()).toBe(false);
    expect(card.find('[data-testid="openai-excel-json-raw-reset"]').exists()).toBe(false);
    expect(syncOpenAIExcelModelList).not.toHaveBeenCalled();
    wrapper.unmount();
  });

  it('renders the complete JSON RAW label in the default and override Select triggers', async () => {
    const wrapper = mountExtension(createForm({ openai_excel_tool_transport: { default: 'json_raw', models: { 'Exact-ID': 'json_raw' } } }), true, true, false);
    await wrapper.get('[data-testid="openai-section-tab-excel"]').trigger('click');
    await flushPromises();
    for (const id of ['default', 'protocol-0']) {
      const select = wrapper.get(`[data-testid="openai-excel-tool-transport-${id}"]`);
      expect(select.get('button').isVisible()).toBe(true);
      expect(select.get('.select-value').text()).toBe('JSON RAW');
    }
    wrapper.unmount();
  });

  it('shows an invalid model ID error without changing the draft', async () => {
    const model = ' leading';
    const wrapper = mountExtension();
    await wrapper.setProps({ excelToolTransportRows: [createExcelToolTransportRow('json', [model])] });
    expect(() => wrapper.vm.validateExcelToolTransport()).toThrow('admin.settings.openaiExcel.toolTransportInvalidModel');
    const error = wrapper.get('[data-testid="openai-excel-tool-transport-error"]');
    expect(error.attributes('role')).toBe('alert');
    expect(error.text()).toContain('admin.settings.openaiExcel.toolTransportInvalidModel');
    expect(wrapper.props('excelToolTransportRows')[0]?.models).toEqual([model]);
    wrapper.unmount();
  });

  it('rejects duplicate exact IDs and invalid protocols while retaining all rows', async () => {
    const wrapper = mountExtension();
    await wrapper.setProps({ excelToolTransportRows: [createExcelToolTransportRow('json', ['Other', 'GPT-Custom']), createExcelToolTransportRow('raw', ['GPT-Custom'])] });
    expect(() => wrapper.vm.validateExcelToolTransport()).toThrow('admin.settings.openaiExcel.toolTransportDuplicateModel');
    expect(wrapper.findAll('[data-testid^="openai-excel-tool-transport-row-"]')).toHaveLength(2);
    await wrapper.setProps({ excelToolTransportRows: [createExcelToolTransportRow('json', ['GPT-Custom']), createExcelToolTransportRow('raw', ['gpt-custom'])] });
    expect(() => wrapper.vm.validateExcelToolTransport()).not.toThrow();
    wrapper.props('form').openai_excel_tool_transport.default = 'invalid' as OpenAIExcelToolProtocol;
    expect(() => wrapper.vm.validateExcelToolTransport()).toThrow('admin.settings.openaiExcel.toolTransportInvalidProtocol');
    wrapper.props('form').openai_excel_tool_transport.default = 'raw';
    await wrapper.setProps({ excelToolTransportRows: [createExcelToolTransportRow('invalid' as OpenAIExcelToolProtocol, ['valid'])] });
    expect(() => wrapper.vm.validateExcelToolTransport()).toThrow('admin.settings.openaiExcel.toolTransportInvalidProtocol');
    wrapper.unmount();
  });

  it('keeps pending model drafts on their stable row when another row is removed and commits before validation', async () => {
    const wrapper = mountExtension(createForm({ openai_excel_tool_transport: { default: 'raw', models: { first: 'raw', second: 'json' } } }));
    const second = wrapper.props('excelToolTransportRows')[1]!;
    await wrapper.get('[data-testid="openai-excel-tool-transport-model-1"] input').setValue('pending');
    const snapshot = wrapper.vm.snapshotExcelToolTransportInputDrafts();
    await wrapper.get('[data-testid="openai-excel-tool-transport-remove-0"]').trigger('click');
    expect(wrapper.props('excelToolTransportRows')[0]?.id).toBe(second.id);
    expect(wrapper.get<HTMLInputElement>('[data-testid="openai-excel-tool-transport-model-0"] input').element.value).toBe('pending');
    expect(wrapper.vm.snapshotExcelToolTransportInputDrafts()).toEqual(snapshot);
    expect(() => wrapper.vm.validateExcelToolTransport()).not.toThrow();
    expect(second.models).toEqual(['second', 'pending']);
    await wrapper.vm.$nextTick();
    await wrapper.get('[data-testid="openai-excel-tool-transport-model-0"] input').trigger('compositionstart');
    expect(() => wrapper.vm.validateExcelToolTransport()).toThrow('toolTransportInvalidModel');
    await wrapper.get('[data-testid="openai-excel-tool-transport-remove-0"]').trigger('click');
    expect(wrapper.vm.snapshotExcelToolTransportInputDrafts()).toEqual([]);
    await wrapper.get('[data-testid="openai-excel-tool-transport-add"]').trigger('click');
    expect(() => wrapper.vm.validateExcelToolTransport()).toThrow('toolTransportInvalidModel');
    wrapper.unmount();
  });

  it('disables protocol editing until its settings have loaded', async () => {
    const wrapper = mountExtension(createForm(), false);
    const card = wrapper.get('[data-testid="openai-excel-tool-transport-card"]');
    expect(card.get('[data-testid="openai-excel-tool-transport-unavailable"]').attributes('role')).toBe('alert');
    expect(card.get('[data-testid="openai-excel-tool-transport-default"]').element.matches(':disabled')).toBe(true);
    expect(card.get('[data-testid="openai-excel-tool-transport-add"]').element.matches(':disabled')).toBe(true);
    await wrapper.setProps({ excelToolTransportRows: [createExcelToolTransportRow('json', ['Stored-ID'])] });
    expect(card.get('[data-testid="openai-excel-tool-transport-add-0"]').element.matches(':disabled')).toBe(true);
    expect(card.get('[data-testid="openai-excel-tool-transport-remove-0"]').element.matches(':disabled')).toBe(true);
    wrapper.unmount();
  });

  it('lays out global and method JSON RAW fields as responsive rows with aligned actions', async () => {
    const fields = { ...defaultExcelJSONRawFields(), methods: { Run: { code: ['Source'], references: [], extended_summary: [] } } };
    const wrapper = mountExtension(createForm({ openai_excel_json_raw_fields: fields }));
    const config = wrapper.get('[data-testid="openai-excel-json-raw-config"]');
    for (const scope of ['global', 'method-0']) {
      const rows = ['code', 'references', 'extended_summary'].map(group => config.get(`[data-testid="openai-excel-json-raw-${scope}-${group}"]`));
      expect(rows[0]!.element.parentElement?.children).toHaveLength(3);
      expect(rows[0]!.element.parentElement?.classList.contains('divide-y')).toBe(true);
      expect(rows[0]!.element.parentElement?.classList.contains('lg:grid-cols-3')).toBe(false);
      for (const row of rows) {
        expect(row.classes()).toEqual(expect.arrayContaining(['grid', 'min-w-0', 'grid-cols-1', 'sm:grid-cols-[11rem_minmax(0,1fr)]']));
        expect(row.get('label').attributes('for')).toBe(row.get('[data-testid="json-raw-tags-input"]').attributes('id'));
      }
    }
    const addMethod = config.get('[data-testid="openai-excel-json-raw-method-add"]');
    expect(addMethod.element.parentElement!.querySelector('h4')).not.toBeNull();
    expect(addMethod.element.parentElement!.classList.contains('items-center')).toBe(true);
    expect(addMethod.element.matches(':disabled')).toBe(false);
    const [method] = wrapper.props('excelJSONRawMethodRows');
    await wrapper.setProps({ excelJSONRawMethodRows: Array.from({ length: 32 }, (_, index) => ({ ...method!, id: index + 1, name: `Run${index}` })) });
    expect(addMethod.element.matches(':disabled')).toBe(true);
    wrapper.unmount();
  });

  it('edits global and complete method field groups with case-preserving tags and method uniqueness validation', async () => {
    const form = createForm();
    const wrapper = mountExtension(form);
    const config = wrapper.get('[data-testid="openai-excel-json-raw-config"]');
    expect(config.findAll('[data-testid="json-raw-tags-input"]')).toHaveLength(3);
    expect(config.text()).toContain('admin.settings.openaiExcel.jsonRawMethodsHint');
    const code = config.get('[data-testid="openai-excel-json-raw-global-code"]');
    await code.get('input').setValue('Code');
    expect(() => wrapper.vm.validateExcelJSONRawFields()).toThrow('jsonRawPendingField');
    await code.get('input').trigger('keydown', { key: 'Enter' });
    expect(form.openai_excel_json_raw_fields.code).toEqual([...defaultExcelJSONRawFields().code, 'Code']);
    const references = config.get('[data-testid="openai-excel-json-raw-global-references"]');
    await references.get('input').setValue('code');
    await references.get('input').trigger('keydown', { key: 'Enter' });
    expect(() => wrapper.vm.validateExcelJSONRawFields()).toThrow('jsonRawDuplicateField');
    expect(references.get<HTMLInputElement>('input').element.value).toBe('code');
    await references.get('input').setValue('');
    await config.get('[data-testid="openai-excel-json-raw-method-add"]').trigger('click');
    expect(config.findAll('[data-testid="json-raw-tags-input"]')).toHaveLength(6);
    expect(() => wrapper.vm.validateExcelJSONRawFields()).toThrow('jsonRawInvalidMethod');
    await config.get('[data-testid="openai-excel-json-raw-method-name-0"]').setValue('Excel.Run');
    const method = config.get('[data-testid="openai-excel-json-raw-method-0"]');
    expect(method.findAll('[data-testid="json-raw-tag-value"]')).toHaveLength(0);
    expect(wrapper.props('excelJSONRawMethodRows')[0]).toMatchObject({ name: 'Excel.Run', code: [], references: [], extended_summary: [] });
    await method.get('[data-testid="openai-excel-json-raw-method-0-references"] input').setValue('ExactRef');
    await method.get('[data-testid="openai-excel-json-raw-method-0-references"] input').trigger('keydown', { key: 'Enter' });
    expect(wrapper.props('excelJSONRawMethodRows')[0]).toMatchObject({ name: 'Excel.Run', code: [], references: ['ExactRef'], extended_summary: [] });
    expect(form.openai_excel_json_raw_fields.references).toEqual([]);
    expect(() => wrapper.vm.validateExcelJSONRawFields()).not.toThrow();
    await config.get('[data-testid="openai-excel-json-raw-method-add"]').trigger('click');
    await config.get('[data-testid="openai-excel-json-raw-method-name-1"]').setValue('EXCEL.RUN');
    expect(() => wrapper.vm.validateExcelJSONRawFields()).toThrow('jsonRawDuplicateMethod');
    await config.get('[data-testid="openai-excel-json-raw-method-name-1"]').setValue('Run');
    expect(() => wrapper.vm.validateExcelJSONRawFields()).not.toThrow();
    await config.get('[data-testid="openai-excel-json-raw-method-1-code"] input').setValue('PendingSource');
    await config.get('[data-testid="openai-excel-json-raw-method-remove-0"]').trigger('click');
    expect(config.get<HTMLInputElement>('[data-testid="openai-excel-json-raw-method-0-code"] input').element.value).toBe('PendingSource');
    expect(() => wrapper.vm.validateExcelJSONRawFields()).toThrow('jsonRawPendingField');
    wrapper.unmount();
  });

  it('disables unavailable JSON RAW fields and preserves local tags and pending drafts', async () => {
    const form = createForm();
    const wrapper = mountExtension(form);
    const config = wrapper.get('[data-testid="openai-excel-json-raw-config"]');
    await config.get('[data-testid="openai-excel-json-raw-global-references"] input').setValue('DraftRef');
    await config.get('[data-testid="openai-excel-json-raw-method-add"]').trigger('click');
    await config.get('[data-testid="openai-excel-json-raw-method-name-0"]').setValue('Run');
    await wrapper.setProps({ excelJSONRawFieldsLoaded: false });
    expect(config.get('[data-testid="openai-excel-json-raw-unavailable"]').attributes('role')).toBe('alert');
    for (const control of config.findAll('input, button')) {
      expect(control.element.matches(':disabled')).toBe(true);
    }
    expect(config.get<HTMLInputElement>('[data-testid="openai-excel-json-raw-global-references"] input').element.value).toBe('DraftRef');
    expect(form.openai_excel_json_raw_fields).toEqual(defaultExcelJSONRawFields());
    expect(() => wrapper.vm.validateExcelJSONRawFields()).not.toThrow();
    await wrapper.setProps({ excelJSONRawFieldsLoaded: true });
    expect(config.get('[data-testid="openai-excel-json-raw-method-add"]').element.matches(':disabled')).toBe(false);
    expect(() => wrapper.vm.validateExcelJSONRawFields()).toThrow('jsonRawPendingField');
    wrapper.unmount();
  });

  it('updates deduplicated protocol candidates on catalog edits and sync without clearing custom overrides', async () => {
    const form = createForm({
      openai_excel_free_models: ['old-free', 'shared'],
      openai_excel_paid_models: ['shared', 'paid'],
      openai_excel_tool_transport: { default: 'json', models: { 'Custom-Model-Suffix': 'raw' } },
    });
    const wrapper = mountExtension(form);
    await flushPromises();
    const models = wrapper.get('[data-testid="openai-excel-tool-transport-model-0"]');
    await models.get('input').setValue('Edited-Custom-Suffix');
    await models.get('input').trigger('keydown', { key: 'Enter' });
    syncOpenAIExcelModelList.mockResolvedValueOnce({ tier: 'free', models: ['new-free', 'shared', 'new-free'] });
    await wrapper.get('[data-testid="openai-excel-free-sync-button"]').trigger('click');
    await flushPromises();
    await models.get('input').trigger('focus');
    const candidates = () => models.findAll('[data-testid^="model-suggestion-"]').map(option => option.text());
    expect(candidates()).toEqual(['new-free', 'shared', 'paid']);
    await wrapper.get('[data-testid="openai-excel-paid-models"]').setValue('shared\nManual-ID\nmanual-id\nManual-ID');
    expect(candidates()).toEqual(['new-free', 'shared', 'Manual-ID', 'manual-id']);
    expect(form.openai_excel_tool_transport).toEqual({ default: 'json', models: { 'Custom-Model-Suffix': 'raw' } });
    expect(wrapper.props('excelToolTransportRows')).toEqual([{ id: expect.any(Number), models: ['Custom-Model-Suffix', 'Edited-Custom-Suffix'], protocol: 'raw' }]);
    wrapper.unmount();
  });

  it('binds protocol repair to the shared form in both directions with an off default', async () => {
    const form = createForm();
    const wrapper = mountExtension(form);
    await flushPromises();
    const toggle = wrapper.get<HTMLInputElement>('[data-testid="openai-excel-protocol-repair-enabled"]');
    expect(toggle.element.checked).toBe(false);
    await toggle.setValue(true);
    expect(form.openai_excel_protocol_repair_enabled).toBe(true);
    form.openai_excel_protocol_repair_enabled = false;
    await flushPromises();
    expect(toggle.element.checked).toBe(false);
    expect(wrapper.get('[data-testid="openai-excel-protocol-repair-card"]').text()).toContain('admin.settings.openaiExcel.protocolRepairHint');
    wrapper.unmount();
  });

  it.each(['free', 'paid'] as const)('fetches and saves only the Excel %s list below its textarea', async tier => {
    const form = createForm({ openai_excel_free_models: ['old-free'], openai_excel_paid_models: ['old-paid'], openai_excel_context_compact_threshold: 12345 });
    const wrapper = mountExtension(form);
    await flushPromises();
    const card = wrapper.get(`[data-testid="openai-excel-${tier}-model-card"]`);
    expect(card.html().indexOf('<textarea')).toBeLessThan(card.html().indexOf('<select'));
    expect(wrapper.get('[data-testid="openai-excel-model-list-grid"]').classes()).toContain('lg:grid-cols-2');
    syncOpenAIExcelModelList.mockResolvedValue({ tier, models: ['future-model'] });
    await wrapper.get(`[data-testid="openai-excel-${tier}-sync-button"]`).trigger('click');
    await flushPromises();
    expect(syncOpenAIExcelModelList).toHaveBeenCalledWith({ tier, account_id: tier === 'free' ? 301 : 302 });
    expect(form[`openai_excel_${tier}_models`]).toEqual(['future-model']);
    expect(form[tier === 'free' ? 'openai_excel_paid_models' : 'openai_excel_free_models']).toEqual([tier === 'free' ? 'old-paid' : 'old-free']);
    expect(form.openai_excel_context_compact_threshold).toBe(12345);
    expect(showSuccess).toHaveBeenCalledWith('admin.settings.openaiExcel.syncSuccess');
    wrapper.unmount();
  });

  it.each(['failure', 'empty'])('preserves Excel settings on %s', async mode => {
    const form = createForm({ openai_excel_free_models: ['existing'] });
    const wrapper = mountExtension(form);
    await flushPromises();
    if (mode === 'failure') syncOpenAIExcelModelList.mockRejectedValue(new Error('denied'));
    else syncOpenAIExcelModelList.mockResolvedValue({ tier: 'free', models: [] });
    await wrapper.get('[data-testid="openai-excel-free-sync-button"]').trigger('click');
    await flushPromises();
    expect(form.openai_excel_free_models).toEqual(['existing']);
    expect(showError).toHaveBeenCalled();
    wrapper.unmount();
  });

  it.each(['selection', 'unmount', 'editing'])('isolates late Excel sync after %s', async action => {
    const form = createForm({ openai_excel_free_models: ['existing'] });
    const wrapper = mountExtension(form);
    await flushPromises();
    let resolve!: (value: unknown) => void;
    syncOpenAIExcelModelList.mockReturnValue(new Promise(done => { resolve = done }));
    await wrapper.get('[data-testid="openai-excel-free-sync-button"]').trigger('click');
    if (action === 'selection') {
      await wrapper.get('[data-testid="openai-excel-free-account-select"]').setValue(303);
      expect(wrapper.get('[data-testid="openai-excel-free-sync-button"]').attributes('disabled')).toBeDefined();
    }
    if (action === 'unmount') wrapper.unmount();
    if (action === 'editing') await wrapper.get('[data-testid="openai-excel-free-models"]').setValue('manual-edit');
    resolve({ tier: 'free', models: ['late-model'] });
    await flushPromises();
    expect(form.openai_excel_free_models).not.toEqual(['late-model']);
    if (action === 'editing') expect((wrapper.get('[data-testid="openai-excel-free-models"]').element as HTMLTextAreaElement).value).toBe('manual-edit');
    if (action !== 'unmount') wrapper.unmount();
  });

  it('ignores out-of-order Excel account search results', async () => {
    const wrapper = mountExtension();
    await flushPromises();
    const select = wrapper.findAllComponents(SelectStub).find(item => item.attributes('data-testid') === 'openai-excel-free-account-select')!;
    let finishOld!: (value: unknown) => void;
    getOpenAIExcelModelListAccounts.mockReturnValueOnce(new Promise(resolve => { finishOld = resolve }));
    select.vm.$emit('search', 'old');
    await flushPromises();
    getOpenAIExcelModelListAccounts.mockResolvedValueOnce([{ id: 900, name: 'Latest', email: '', plan_type: 'free', type: 'oauth', status: 'active' }]);
    select.vm.$emit('search', 'latest');
    await flushPromises();
    finishOld([{ id: 800, name: 'Stale', email: '', plan_type: 'free', type: 'oauth', status: 'active' }]);
    await flushPromises();
    expect(select.props('options')).toEqual(expect.arrayContaining([expect.objectContaining({ value: 900 })]));
    expect(select.props('options')).not.toEqual(expect.arrayContaining([expect.objectContaining({ value: 800 })]));
    wrapper.unmount();
  });

  it('disables Excel discovery without eligible accounts', async () => {
    getOpenAIExcelModelListAccounts.mockResolvedValue([]);
    const wrapper = mountExtension();
    await flushPromises();
    expect(wrapper.get('[data-testid="openai-excel-free-sync-button"]').attributes('disabled')).toBeDefined();
    expect(wrapper.text()).toContain('admin.settings.openaiExcel.noAccounts');
    wrapper.unmount();
  });

  it("keeps platform request settings in the OpenAI extension", async () => {
    const wrapper = mountExtension();
    await openOpenAISection(wrapper, 'request-processing');
    const panel = wrapper.get('[data-testid="openai-section-request-processing"]');
    expect(panel.findAll('.card').map(card => card.attributes('data-testid'))).toEqual([
      'openai-section-usage-probe',
      'openai-section-scheduling',
      'openai-section-responses-developer-prefix',
      'openai-section-model-router-block',
      'openai-section-group-redaction',
    ]);
    const scheduling = panel.get('[data-testid="openai-section-scheduling"]');
    const responses = panel.get('[data-testid="openai-section-responses-developer-prefix"]');
    expect(scheduling.element.nextElementSibling).toBe(responses.element);
    expect(responses.element.parentElement).toBe(panel.element);
    wrapper.unmount();
  });

  it("renders resolved rectifier phase labels and accessible toggle names", async () => {
    const wrapper = mountExtension();
    await flushPromises();
    await openOpenAISection(wrapper, "rectifier");

    const responseHeaderCard = wrapper.get('[data-testid="openai-stream-response-header-rectifier-phase-card"]');
    const firstTokenCard = wrapper.get('[data-testid="openai-stream-first-token-rectifier-phase-card"]');
    const responseHeaderToggle = wrapper.get('[data-testid="openai-stream-response-header-rectifier-enabled"]');
    const firstTokenToggle = wrapper.get('[data-testid="openai-stream-first-token-rectifier-enabled"]');

    expect(responseHeaderCard.text()).toContain("Response header phase");
    expect(firstTokenCard.text()).toContain("First byte phase");
    expect(responseHeaderToggle.attributes("aria-labelledby")).toBe("openai-stream-response-header-rectifier-phase-title");
    expect(firstTokenToggle.attributes("aria-labelledby")).toBe("openai-stream-first-token-rectifier-phase-title");
    expect(wrapper.get("#openai-stream-response-header-rectifier-phase-title").text()).toBe("Response header phase");
    expect(wrapper.get("#openai-stream-first-token-rectifier-phase-title").text()).toBe("First byte phase");
    expect(responseHeaderToggle.attributes("aria-label")).toBeUndefined();
    expect(firstTokenToggle.attributes("aria-label")).toBeUndefined();
  });

  it("binds usage refresh and Login image cooldown settings", async () => {
    const form = createForm({
      openai_usage_probe_method: "wham",
      openai_login_image_request_cooldown_seconds: 75,
    });
    const wrapper = mountExtension(form);
    await flushPromises();

    const usageProbeMethod = wrapper.get<HTMLSelectElement>('[data-testid="openai-usage-probe-method"]');
    expect(usageProbeMethod.isVisible()).toBe(true);
    expect(usageProbeMethod.element.value).toBe("wham");

    await usageProbeMethod.setValue("responses");
    await openWebCapabilitySection(wrapper);

    const cooldownInput = wrapper.get<HTMLInputElement>(
      '[data-testid="openai-login-image-request-cooldown-seconds"]',
    );
    expect(cooldownInput.attributes()).toMatchObject({ type: "number", min: "0", max: "3600", step: "1" });
    expect(cooldownInput.element.value).toBe("75");

    await cooldownInput.setValue("30");

    expect(form.openai_usage_probe_method).toBe("responses");
    expect(form.openai_login_image_request_cooldown_seconds).toBe(30);
  });

  it("always binds the sticky-session no-slot action outside warm-pool controls", async () => {
    const form = createForm({
      openai_warm_pool_enabled: false,
      openai_sticky_session_no_slot_action: "switch_account",
    });
    const wrapper = mountExtension(form);
    await flushPromises();

    const actionSelect = wrapper.get<HTMLSelectElement>(
      '[data-testid="openai-sticky-session-no-slot-action"]',
    );
    expect(actionSelect.isVisible()).toBe(true);
    expect(actionSelect.element.value).toBe("switch_account");
    expect(wrapper.text()).toContain("When a sticky session has no available slot");
    expect(wrapper.text()).toContain("increase upstream rate-limit or account health risks");

    await actionSelect.setValue("exceed_concurrency");
    expect(form.openai_sticky_session_no_slot_action).toBe("exceed_concurrency");

    await openOpenAISection(wrapper, "warm-pool");
  });

  it("binds Web backend polling through the normalized form field", async () => {
    const webBackendConfig = {
      timezone: "America/New_York",
      prompt_max_length: 1024,
      poll_timeout_seconds: 360,
      poll_min_interval_seconds: 12,
    };
    const form = createForm({
      openai_web_backend_config: { ...webBackendConfig },
      openai_image_backend_config: { ...webBackendConfig },
    });
    const wrapper = mountExtension(form);
    await flushPromises();
    await openWebCapabilitySection(wrapper);

    const timeoutInput = wrapper.get<HTMLInputElement>(
      '[data-testid="openai-image-backend-poll-timeout-seconds"]',
    );
    const minIntervalInput = wrapper.get<HTMLInputElement>(
      '[data-testid="openai-image-backend-poll-min-interval-seconds"]',
    );

    const timezoneInput = wrapper.get<HTMLInputElement>('[data-testid="openai-image-backend-timezone"]');
    expect(timezoneInput.element.value).toBe("America/New_York");
    expect(wrapper.text()).toContain("admin.settings.openaiImageBackendConfig.timezoneHint");
    await timezoneInput.setValue("Asia/Shanghai");
    expect(form.openai_image_backend_config.timezone).toBe("Asia/Shanghai");
    expect(form.openai_web_backend_config?.timezone).toBe("America/New_York");
    expect(timeoutInput.element.value).toBe("360");
    expect(minIntervalInput.element.value).toBe("12");
    expect(timeoutInput.attributes("min")).toBe("30");
    expect(timeoutInput.attributes("max")).toBe("600");
    expect(minIntervalInput.attributes("max")).toBe("60");

    await timeoutInput.setValue("30");
    expect(minIntervalInput.attributes("max")).toBe("29");
    await timeoutInput.setValue("420");
    await minIntervalInput.setValue("15");

    expect(form.openai_image_backend_config.poll_timeout_seconds).toBe(420);
    expect(form.openai_image_backend_config.poll_min_interval_seconds).toBe(15);
    expect(form.openai_web_backend_config?.poll_timeout_seconds).toBe(360);
    expect(form.openai_web_backend_config?.poll_min_interval_seconds).toBe(12);
  });

  it("edits the Web backend model mapping through the normalized form field", async () => {
    const webBackendModelMapping = {
      default_model: "auto",
      model_mapping: {},
    };
    const form = createForm({
      openai_web_backend_model_mapping: { ...webBackendModelMapping, model_mapping: {} },
      openai_image_backend_model_mapping: { ...webBackendModelMapping, model_mapping: {} },
    });
    const wrapper = mountExtension(form);
    await flushPromises();
    await openWebCapabilityTab(wrapper, "image-model-mapping");

    const defaultModelInput = wrapper.get<HTMLInputElement>(
      '[data-testid="openai-image-backend-default-model"]',
    );
    expect(defaultModelInput.isVisible()).toBe(true);
    expect(defaultModelInput.element.value).toBe("auto");

    await defaultModelInput.setValue("gpt-5.4");

    expect(form.openai_image_backend_model_mapping.default_model).toBe("gpt-5.4");
    expect(form.openai_web_backend_model_mapping?.default_model).toBe("auto");
  });

  it("keeps backend mapping row edits synchronized with the normalized form field", async () => {
    const mapping = {
      default_model: "auto",
      model_mapping: { "gpt-image-2": "gpt-5.4" },
    };
    const form = createForm({
      openai_web_backend_model_mapping: { ...mapping, model_mapping: { ...mapping.model_mapping } },
      openai_image_backend_model_mapping: { ...mapping, model_mapping: { ...mapping.model_mapping } },
    });
    const wrapper = mountExtension(form);
    await flushPromises();
    await openWebCapabilityTab(wrapper, "image-model-mapping");

    const requestModel = wrapper.get<HTMLInputElement>('[data-testid="openai-image-backend-request-model-0"]');
    const targetModel = wrapper.get<HTMLInputElement>('[data-testid="openai-image-backend-target-model-0"]');

    expect(requestModel.element.value).toBe("gpt-image-2");
    expect(targetModel.element.value).toBe("gpt-5.4");

    await targetModel.setValue("gpt-5.5");

    expect(form.openai_image_backend_model_mapping.model_mapping).toEqual({
      "gpt-image-2": "gpt-5.5",
    });
    expect(form.openai_web_backend_model_mapping?.model_mapping).toEqual({
      "gpt-image-2": "gpt-5.4",
    });
  });

  it("normalizes a custom Web backend model and defaults an empty target to auto", async () => {
    const mapping = { default_model: "auto", model_mapping: {} };
    const form = createForm({
      openai_web_backend_model_mapping: { ...mapping, model_mapping: { ...mapping.model_mapping } },
      openai_image_backend_model_mapping: { ...mapping, model_mapping: { ...mapping.model_mapping } },
    });
    const wrapper = mountExtension(form);
    await flushPromises();
    await openWebCapabilityTab(wrapper, "image-model-mapping");

    const addMappingButton = wrapper
      .findAll("button")
      .find((button) => button.text() === "admin.settings.openaiImageBackendModelMapping.addMapping");
    if (!addMappingButton) throw new Error("Web backend add mapping button not found");

    await addMappingButton.trigger("click");
    await wrapper.get('[data-testid="openai-image-backend-request-model-0"]').setValue(" custom-image ");
    await wrapper.get('[data-testid="openai-image-backend-target-model-0"]').setValue(" ");

    (wrapper.vm as unknown as { validateOpenAIImageBackendModelMapping: () => void })
      .validateOpenAIImageBackendModelMapping();

    expect(form.openai_image_backend_model_mapping.model_mapping).toEqual({
      "custom-image": "auto",
    });
    expect(form.openai_web_backend_model_mapping?.model_mapping).toEqual({});
  });

  it("preserves phase settings while the shared rectifier prerequisite is disabled", async () => {
    const form = createForm({
      enable_openai_stream_rectifier: false,
      enable_openai_stream_response_header_rectifier: true,
      enable_openai_stream_first_token_rectifier: false,
    });
    const wrapper = mountExtension(form);
    await flushPromises();
    await openOpenAISection(wrapper, "rectifier");

    const rectifierSection = wrapper.get('[data-testid="openai-section-rectifier"]');
    const toggles = rectifierSection.findAll<HTMLInputElement>('input[type="checkbox"]');
    const masterToggle = toggles[0];
    const responseHeaderToggle = wrapper.get<HTMLInputElement>(
      '[data-testid="openai-stream-response-header-rectifier-enabled"]',
    );
    const firstTokenToggle = wrapper.get<HTMLInputElement>(
      '[data-testid="openai-stream-first-token-rectifier-enabled"]',
    );

    expect(masterToggle?.element.checked).toBe(false);
    expect(responseHeaderToggle.element.checked).toBe(true);
    expect(firstTokenToggle.element.checked).toBe(false);

    await masterToggle?.setValue(true);

    expect(form.enable_openai_stream_rectifier).toBe(true);
    expect(form.enable_openai_stream_response_header_rectifier).toBe(true);
    expect(form.enable_openai_stream_first_token_rectifier).toBe(false);
  });

  it("keeps usage probing in request processing and moves rectifier settings to their own tab", async () => {
    const wrapper = mountExtension();
    await flushPromises();

    expect(wrapper.findAll('[data-testid="openai-section-tabs"] [role="tab"]')).toHaveLength(6);
    expect(wrapper.get('[data-testid="openai-section-request-processing"]').isVisible()).toBe(true);
    expect(wrapper.get('[data-testid="openai-section-usage-probe"]').isVisible()).toBe(true);
    expect(wrapper.get('[data-testid="openai-section-rectifier"]').isVisible()).toBe(false);
    expect(wrapper.get('[data-testid="openai-section-login-image-request-cooldown"]').isVisible()).toBe(false);
    expect(wrapper.get('[data-testid="openai-section-image-backend-config"]').isVisible()).toBe(false);
    expect(wrapper.get('[data-testid="openai-section-image-stream-keepalive"]').isVisible()).toBe(false);

    await openOpenAISection(wrapper, "rectifier");

    expect(wrapper.get('[data-testid="openai-section-tab-rectifier"]').attributes("aria-selected")).toBe("true");
    expect(wrapper.get('[data-testid="openai-section-rectifier-panel"]').attributes("style")).not.toContain("display: none");
    expect(wrapper.get('[data-testid="openai-section-rectifier"]').exists()).toBe(true);
    expect(wrapper.get('[data-testid="openai-section-request-processing"]').attributes("style")).toContain("display: none");
  });

  it("groups Web settings and image model mapping under Web capability tabs", async () => {
    const wrapper = mountExtension();
    await flushPromises();

    expect(wrapper.find('[data-testid="openai-section-tab-image-model-mapping"]').exists()).toBe(false);
    expect(wrapper.find('[data-testid="openai-section-tab-chat-image-object-storage"]').exists()).toBe(false);

    await openWebCapabilitySection(wrapper);

    expect(wrapper.get('[data-testid="openai-web-capability-tabs"]').isVisible()).toBe(true);
    expect(wrapper.get('[data-testid="openai-web-capability-tab-web-settings"]').attributes("aria-selected")).toBe(
      "true",
    );
    expect(wrapper.get('[data-testid="openai-web-capability-web-settings"]').isVisible()).toBe(true);
    expect(wrapper.get('[data-testid="openai-section-usage-probe"]').isVisible()).toBe(false);
    expect(wrapper.get('[data-testid="openai-section-login-image-request-cooldown"]').isVisible()).toBe(true);
    expect(wrapper.get('[data-testid="openai-section-image-backend-config"]').isVisible()).toBe(true);
    expect(wrapper.get('[data-testid="openai-section-image-stream-keepalive"]').isVisible()).toBe(true);

    await openWebCapabilityTab(wrapper, "image-model-mapping");
    expect(wrapper.get('[data-testid="openai-web-capability-image-model-mapping"]').isVisible()).toBe(true);
    expect(wrapper.get('[data-testid="openai-image-backend-default-model"]').isVisible()).toBe(true);
    expect(wrapper.get('[data-testid="openai-image-responses-default-model"]').isVisible()).toBe(true);

    expect(wrapper.find('[data-testid="openai-web-capability-tab-image-object-storage"]').exists()).toBe(false);
    expect(wrapper.find('[data-testid="openai-chat-image-object-storage-endpoint"]').exists()).toBe(false);
  });

  it.each([
    ["chatgptpro", "Pro"],
    ["prolite", "ProLite"],
    ["promax", "ProMax"],
    ["team", "Team"],
    ["self_serve_business_prolite", "Team ProLite"],
    ["unknown_plan", "unknown_plan"],
  ])("labels model list accounts with %s as %s while preserving account data", async (planType, label) => {
    const account = createModelListAccount(303, "sync account", { plan_type: planType });
    vi.mocked(adminAPI.settings.getOpenAIModelListAccounts).mockResolvedValue([account]);
    const wrapper = mountExtension();
    await flushPromises();
    await openOpenAISection(wrapper, "model-list");

    for (const tier of ["free", "paid"]) {
      const option = wrapper.get(`[data-testid="openai-${tier}-account-select"] option[value="303"]`);
      expect(option.text()).toBe(`sync account <sync.account@example.com> (${label})`);
    }
    expect(account.id).toBe(303);
    expect(account.plan_type).toBe(planType);
    wrapper.unmount();
  });

  it("adds a model list sub tab, initializes textareas, and loads default account candidates", async () => {
    const wrapper = mountExtension();
    await flushPromises();

    expect(wrapper.get('[data-testid="openai-section-tab-model-list"]').text()).toBe(
      "admin.settings.openaiSectionTabs.modelList",
    );
    expect(adminAPI.settings.getOpenAIModelListAccounts).toHaveBeenCalledWith({ tier: "free", q: "" });
    expect(adminAPI.settings.getOpenAIModelListAccounts).toHaveBeenCalledWith({ tier: "paid", q: "" });

    await wrapper.get('[data-testid="openai-section-tab-model-list"]').trigger("click");
    await flushPromises();

    expect(wrapper.get<HTMLTextAreaElement>('[data-testid="openai-free-model-list"]').element.value).toBe(
      "free-a\nfree-b",
    );
    expect(wrapper.get<HTMLTextAreaElement>('[data-testid="openai-paid-model-list"]').element.value).toBe(
      "paid-a\npaid-b",
    );
    expect(wrapper.get('[data-testid="openai-model-list-grid"]').classes()).toEqual(
      expect.arrayContaining(["min-w-0", "grid-cols-1", "lg:grid-cols-2"]),
    );
    expect(wrapper.get('[data-testid="openai-free-model-card"]').classes()).toEqual(
      expect.arrayContaining(["min-w-0", "max-w-full"]),
    );
    expect(wrapper.get('[data-testid="openai-paid-model-card"]').classes()).toEqual(
      expect.arrayContaining(["min-w-0", "max-w-full"]),
    );
    expect(wrapper.get('[data-testid="openai-free-model-list"]').classes()).toEqual(
      expect.arrayContaining(["min-w-0", "max-w-full"]),
    );
    expect(wrapper.get('[data-testid="openai-paid-model-list"]').classes()).toEqual(
      expect.arrayContaining(["min-w-0", "max-w-full"]),
    );
    const freeSelect = wrapper.get('[data-testid="openai-free-account-select"]');
    const paidSelect = wrapper.get('[data-testid="openai-paid-account-select"]');
    expect(freeSelect.text()).toContain("free account");
    expect(paidSelect.text()).toContain("paid account");
    expect(freeSelect.attributes("data-searchable")).toBe("true");
    expect(paidSelect.attributes("data-searchable")).toBe("true");
    expect(freeSelect.classes()).toEqual(
      expect.arrayContaining(["w-full", "min-w-0", "max-w-full", "flex-1"]),
    );
    expect(paidSelect.classes()).toEqual(
      expect.arrayContaining(["w-full", "min-w-0", "max-w-full", "flex-1"]),
    );
    expect(wrapper.get('[data-testid="openai-free-sync-button"]').classes()).toEqual(
      expect.arrayContaining([
        "min-w-0",
        "w-full",
        "max-w-full",
        "whitespace-normal",
        "break-words",
        "sm:w-auto",
        "sm:flex-none",
        "sm:whitespace-nowrap",
      ]),
    );
    expect(wrapper.get('[data-testid="openai-paid-sync-button"]').classes()).toEqual(
      expect.arrayContaining([
        "min-w-0",
        "w-full",
        "max-w-full",
        "whitespace-normal",
        "break-words",
        "sm:w-auto",
        "sm:flex-none",
        "sm:whitespace-nowrap",
      ]),
    );
    expect(wrapper.find('[data-testid="openai-free-account-search"]').exists()).toBe(false);
    expect(wrapper.find('[data-testid="openai-paid-account-search"]').exists()).toBe(false);
  });

  it("normalizes model lists on validation and rejects empty lists", async () => {
    const form = createForm();
    const wrapper = mountExtension(form);
    await flushPromises();
    await wrapper.get('[data-testid="openai-section-tab-model-list"]').trigger("click");

    await wrapper.get('[data-testid="openai-free-model-list"]').setValue(" free-1\nfree-2, free-1\n\nfree-3 ");
    await wrapper.get('[data-testid="openai-paid-model-list"]').setValue("paid-2, paid-1\npaid-2");

    (wrapper.vm as unknown as { validateOpenAIModelLists: () => void }).validateOpenAIModelLists();

    expect(form.openai_free_model_ids).toEqual(["free-1", "free-2", "free-3"]);
    expect(form.openai_paid_model_ids).toEqual(["paid-2", "paid-1"]);
    await flushPromises();

    await wrapper.get('[data-testid="openai-free-model-list"]').setValue("\n,  ");

    expect(() =>
      (wrapper.vm as unknown as { validateOpenAIModelLists: () => void }).validateOpenAIModelLists(),
    ).toThrow("admin.settings.openaiModelList.modelListEmpty");
  });

  it("keeps the latest account load result when older requests resolve later", async () => {
    const freeResolvers: Array<(accounts: OpenAIModelListAccountCandidate[]) => void> = [];

    vi.mocked(adminAPI.settings.getOpenAIModelListAccounts).mockImplementation(({ tier }) => {
      if (tier === "paid") {
        return Promise.resolve([createModelListAccount(202, "paid account")]);
      }

      return new Promise((resolve) => {
        freeResolvers.push(resolve);
      });
    });

    const wrapper = mountExtension();
    await flushPromises();

    await wrapper.get('[data-testid="openai-section-tab-model-list"]').trigger("click");
    await flushPromises();

    freeResolvers[1]?.([createModelListAccount(303, "latest free account")]);
    await flushPromises();

    expect(wrapper.get('[data-testid="openai-free-account-select"]').text()).toContain(
      "latest free account",
    );
    expect(wrapper.get('[data-testid="openai-free-sync-button"]').attributes("disabled")).toBeUndefined();

    freeResolvers[0]?.([createModelListAccount(101, "stale free account")]);
    await flushPromises();

    expect(wrapper.get('[data-testid="openai-free-account-select"]').text()).toContain(
      "latest free account",
    );
    expect(wrapper.get('[data-testid="openai-free-account-select"]').text()).not.toContain(
      "stale free account",
    );
    expect(wrapper.get('[data-testid="openai-free-sync-button"]').attributes("disabled")).toBeUndefined();
  });

  it("shows empty account prompts for empty candidates", async () => {
    vi.mocked(adminAPI.settings.getOpenAIModelListAccounts).mockResolvedValue([]);

    const wrapper = mountExtension();
    await flushPromises();
    await wrapper.get('[data-testid="openai-section-tab-model-list"]').trigger("click");
    await flushPromises();

    expect(wrapper.get('[data-testid="openai-free-account-empty"]').text()).toBe(
      "admin.settings.openaiModelList.noAvailableAccount",
    );
    expect(wrapper.get('[data-testid="openai-paid-account-empty"]').text()).toBe(
      "admin.settings.openaiModelList.noAvailableAccount",
    );
    expect(wrapper.get('[data-testid="openai-free-sync-button"]').attributes("disabled")).toBeDefined();
    expect(wrapper.get('[data-testid="openai-paid-sync-button"]').attributes("disabled")).toBeDefined();
  });

  it("disables sync while loading candidates or when no account is selected", async () => {
    let resolveSlowLoad: ((accounts: OpenAIModelListAccountCandidate[]) => void) | undefined;
    let freeCallCount = 0;

    vi.mocked(adminAPI.settings.getOpenAIModelListAccounts).mockImplementation(({ tier }) => {
      if (tier === "paid") {
        return Promise.resolve([createModelListAccount(202, "paid account")]);
      }
      freeCallCount += 1;
      if (freeCallCount === 2) {
        return new Promise((resolve) => {
          resolveSlowLoad = resolve;
        });
      }
      return Promise.resolve([createModelListAccount(101, "free account")]);
    });

    const wrapper = mountExtension();
    await flushPromises();

    const freeSyncButton = () => wrapper.get('[data-testid="openai-free-sync-button"]');
    expect(freeSyncButton().attributes("disabled")).toBeUndefined();

    await wrapper.get('[data-testid="openai-free-account-select"]').setValue("0");
    expect(freeSyncButton().attributes("disabled")).toBeDefined();

    await wrapper.get('[data-testid="openai-free-account-select"]').setValue("101");
    expect(freeSyncButton().attributes("disabled")).toBeUndefined();

    await wrapper.get('[data-testid="openai-section-tab-model-list"]').trigger("click");
    await flushPromises();

    expect(wrapper.get('[data-testid="openai-free-account-select"]').text()).toContain("free account");
    expect(freeSyncButton().attributes("disabled")).toBeDefined();

    resolveSlowLoad?.([createModelListAccount(404, "slow free account")]);
    await flushPromises();
  });

  it("syncs model lists through the selected Free and Paid accounts", async () => {
    vi.mocked(adminAPI.settings.syncOpenAIModelList)
      .mockResolvedValueOnce({
        ...createForm(),
        openai_free_model_ids: ["synced-free-a", "synced-free-b"],
      } as SystemSettings)
      .mockResolvedValueOnce({
        ...createForm(),
        openai_paid_model_ids: ["synced-paid-a", "synced-paid-b"],
      } as SystemSettings);

    const wrapper = mountExtension();
    await flushPromises();
    await wrapper.get('[data-testid="openai-section-tab-model-list"]').trigger("click");

    await wrapper.get('[data-testid="openai-free-sync-button"]').trigger("click");
    await flushPromises();

    expect(adminAPI.settings.syncOpenAIModelList).toHaveBeenCalledWith({ tier: "free", account_id: 101 });
    expect(wrapper.get<HTMLTextAreaElement>('[data-testid="openai-free-model-list"]').element.value).toBe(
      "synced-free-a\nsynced-free-b",
    );

    await wrapper.get('[data-testid="openai-paid-sync-button"]').trigger("click");
    await flushPromises();

    expect(adminAPI.settings.syncOpenAIModelList).toHaveBeenCalledWith({ tier: "paid", account_id: 202 });
    expect(wrapper.get<HTMLTextAreaElement>('[data-testid="openai-paid-model-list"]').element.value).toBe(
      "synced-paid-a\nsynced-paid-b",
    );
    expect(showSuccess).toHaveBeenCalledWith("admin.settings.openaiModelList.syncSuccess");
  });
});
