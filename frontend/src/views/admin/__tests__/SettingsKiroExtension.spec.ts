import { flushPromises, mount } from "@vue/test-utils";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { defineComponent, h } from "vue";

import { adminAPI } from "@/api";
import SettingsKiroExtension from "../SettingsKiroExtension.vue";

const {
  getKiroSettings,
  updateKiroSettings,
  syncKiroModelList,
  listAccounts,
  showSuccess,
  showError,
} = vi.hoisted(() => ({
  getKiroSettings: vi.fn(),
  updateKiroSettings: vi.fn(),
  syncKiroModelList: vi.fn(),
  listAccounts: vi.fn(),
  showSuccess: vi.fn(),
  showError: vi.fn(),
}));

vi.mock("@/api", () => ({
  adminAPI: {
    settings: {
      getKiroSettings,
      updateKiroSettings,
      syncKiroModelList,
    },
    accounts: {
      list: listAccounts,
    },
  },
}));

vi.mock("@/stores", () => ({
  useAppStore: () => ({ showSuccess, showError }),
}));

vi.mock("vue-i18n", () => ({
  useI18n: () => ({ t: (key: string) => key }),
}));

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
  emits: ["update:modelValue"],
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

const mountExtension = (options: Record<string, unknown> = {}) => {
  const globalOptions = (options.global as Record<string, unknown> | undefined) ?? {};
  return mount(SettingsKiroExtension, {
    ...options,
    global: {
      ...globalOptions,
      stubs: {
        Select: SelectStub,
        ...((globalOptions.stubs as Record<string, unknown> | undefined) ?? {}),
      },
    },
  });
};

const baseSettings = {
  credit_usd_rate: 0.08,
  default_region: "eu-west-1",
  default_profile_arn: "arn:aws:codewhisperer:eu-west-1:123456789012:profile/test",
  free_model_ids: ["kiro-free-a", "kiro-free-b"],
  paid_model_ids: ["kiro-paid-b", "kiro-paid-a"],
  default_context_window: 200000,
  account_request_interval_seconds: 0,
  account_queue_timeout_seconds: 30,
  account_queue_max_size: 100,
  model_context_windows: {
    "kiro-paid-a": 111000,
    "kiro-paid-b": 222000,
    "orphan-model": 333000,
  },
  keep_history_images_enabled: false,
  many_image_downscale_enabled: false,
};

const byTestId = (testId: string) => `[data-testid="${testId}"]`;
const contextWindowModel = (model: string) => byTestId(`kiro-context-window-model-${model}`);
const contextWindowInput = (model: string) => byTestId(`kiro-context-window-input-${model}`);

const accountListResponse = {
  items: [
    {
      id: 101,
      name: "Free Account",
      platform: "kiro",
      credentials: { plan_type: "free" },
      extra: { kiro_subscription_title: "Free" },
    },
    {
      id: 202,
      name: "Paid Account",
      platform: "kiro",
      credentials: { plan_type: "paid" },
      extra: { kiro_subscription_title: "Pro" },
    },
  ],
  total: 2,
  pages: 1,
  page: 1,
  page_size: 200,
};

describe("SettingsKiroExtension", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    vi.mocked(adminAPI.settings.getKiroSettings).mockResolvedValue({ ...baseSettings });
    vi.mocked(adminAPI.accounts.list).mockResolvedValue(accountListResponse as any);
  });

  it("loads model lists and exposes save for the parent settings footer", async () => {
    vi.mocked(adminAPI.settings.updateKiroSettings).mockImplementation(async (payload) => ({
      ...baseSettings,
      ...payload,
    }));

    const wrapper = mountExtension();
    await flushPromises();

    expect(adminAPI.settings.getKiroSettings).toHaveBeenCalledTimes(1);
    expect(adminAPI.accounts.list).toHaveBeenCalledWith(1, 200, { platform: "kiro" });
    expect(wrapper.findAll("button").some((button) => button.text() === "common.save")).toBe(false);

    expect(wrapper.find('[data-testid="kiro-section-tabs"]').exists()).toBe(true);
    expect(wrapper.find('[data-testid="kiro-section-general"]').isVisible()).toBe(true);
    expect(wrapper.find('[data-testid="kiro-section-model-list"]').isVisible()).toBe(false);
    expect(wrapper.find('[data-testid="kiro-section-rate-limit"]').isVisible()).toBe(false);

    await wrapper.find('[data-testid="kiro-section-tab-model-list"]').trigger("click");
    await flushPromises();
    expect(wrapper.find<HTMLElement>('[data-testid="kiro-section-model-list"]').element.style.display).not.toBe(
      "none",
    );
    expect(wrapper.find<HTMLElement>('[data-testid="kiro-section-general"]').element.style.display).toBe(
      "none",
    );

    const syncButtonTexts = wrapper
      .findAll('[data-testid^="kiro-sync-model-list-"]')
      .map((button) => button.text());
    expect(syncButtonTexts).toEqual([
      "admin.settings.kiro.fetchModelList",
      "admin.settings.kiro.fetchModelList",
    ]);

    await wrapper.find<HTMLInputElement>('[data-testid="kiro-credit-usd-rate"]').setValue("0.09");
    await wrapper.find<HTMLInputElement>('[data-testid="kiro-default-context-window"]').setValue("1000000");
    await wrapper.find<HTMLInputElement>('[data-testid="kiro-default-region"]').setValue("us-west-2");
    await wrapper
      .find<HTMLInputElement>('[data-testid="kiro-default-profile-arn"]')
      .setValue("arn:aws:codewhisperer:us-west-2:123456789012:profile/test");

    const freeModelList = wrapper.find<HTMLTextAreaElement>(byTestId("kiro-free-model-list"));
    const paidModelList = wrapper.find<HTMLTextAreaElement>(byTestId("kiro-paid-model-list"));
    expect(freeModelList.element.value).toBe("kiro-free-a\nkiro-free-b");
    expect(paidModelList.element.value).toBe("kiro-paid-b\nkiro-paid-a");
    expect(wrapper.find(byTestId("kiro-context-windows-section")).exists()).toBe(true);

    const paidBContextModel = wrapper.find(contextWindowModel("kiro-paid-b"));
    const paidAContextModel = wrapper.find(contextWindowModel("kiro-paid-a"));
    expect(paidBContextModel.text()).toBe("kiro-paid-b");
    expect(paidAContextModel.text()).toBe("kiro-paid-a");
    expect(paidBContextModel.classes()).toContain("flex");
    expect(paidBContextModel.classes()).toContain("items-center");
    expect(wrapper.find<HTMLInputElement>(contextWindowInput("kiro-paid-b")).element.value).toBe("222000");
    expect(wrapper.find<HTMLInputElement>(contextWindowInput("kiro-paid-a")).element.value).toBe("111000");

    await freeModelList.setValue(" free-1\nfree-2, free-1\n\nfree-3 ");
    await paidModelList.setValue("paid-2, paid-1\npaid-2");
    await flushPromises();
    expect(wrapper.find(contextWindowModel("paid-2")).text()).toBe("paid-2");
    expect(wrapper.find(contextWindowModel("paid-1")).text()).toBe("paid-1");
    await wrapper.find<HTMLInputElement>(contextWindowInput("paid-2")).setValue("123456");
    await wrapper.find<HTMLInputElement>(contextWindowInput("paid-1")).setValue("654321");

    await wrapper.find('[data-testid="kiro-section-tab-rate-limit"]').trigger("click");
    await flushPromises();
    expect(wrapper.find<HTMLElement>('[data-testid="kiro-section-rate-limit"]').element.style.display).not.toBe(
      "none",
    );
    expect(wrapper.find('[data-testid="kiro-rate-limit-hint"]').text()).toContain(
      "admin.settings.kiro.accountQueue429Hint",
    );
    await wrapper
      .find<HTMLInputElement>('[data-testid="kiro-account-request-interval-seconds"]')
      .setValue("2");
    const queueTimeoutInput = wrapper.find<HTMLInputElement>(byTestId("kiro-account-queue-timeout-seconds"));
    expect(queueTimeoutInput.attributes("min")).toBe("1");
    await queueTimeoutInput.setValue("45");
    await wrapper.find<HTMLInputElement>('[data-testid="kiro-account-queue-max-size"]').setValue("12");
    const keepHistoryToggle = wrapper.find(byTestId("kiro-keep-history-images-enabled"));
    expect(keepHistoryToggle.attributes("aria-checked")).toBe("false");
    expect(wrapper.find(byTestId("kiro-many-image-downscale-enabled")).exists()).toBe(false);
    await keepHistoryToggle.trigger("click");
    expect(keepHistoryToggle.attributes("aria-checked")).toBe("true");
    const downscaleToggle = wrapper.find(byTestId("kiro-many-image-downscale-enabled"));
    expect(downscaleToggle.exists()).toBe(true);
    expect(downscaleToggle.attributes("aria-checked")).toBe("false");
    await downscaleToggle.trigger("click");
    expect(downscaleToggle.attributes("aria-checked")).toBe("true");

    await (wrapper.vm as unknown as { saveKiroSettings: () => Promise<void> }).saveKiroSettings();
    await flushPromises();

    expect(adminAPI.settings.updateKiroSettings).toHaveBeenCalledWith({
      credit_usd_rate: 0.09,
      default_region: "us-west-2",
      default_profile_arn: "arn:aws:codewhisperer:us-west-2:123456789012:profile/test",
      free_model_ids: ["free-1", "free-2", "free-3"],
      paid_model_ids: ["paid-2", "paid-1"],
      default_context_window: 1000000,
      account_request_interval_seconds: 2,
      account_queue_timeout_seconds: 45,
      account_queue_max_size: 12,
      model_context_windows: {
        "paid-2": 123456,
        "paid-1": 654321,
      },
      keep_history_images_enabled: true,
      many_image_downscale_enabled: true,
    });
    expect(showSuccess).toHaveBeenCalledWith("admin.settings.kiro.saved");
  });

  it("renders model list account selectors with the same searchable flex style as OpenAI", async () => {
    const wrapper = mountExtension();
    await flushPromises();

    await wrapper.find('[data-testid="kiro-section-tab-model-list"]').trigger("click");
    await flushPromises();

    const freeSelect = wrapper.get(byTestId("kiro-free-account-select"));
    const paidSelect = wrapper.get(byTestId("kiro-paid-account-select"));

    expect(freeSelect.text()).toContain("Free Account (Free)");
    expect(paidSelect.text()).toContain("Paid Account (Pro)");
    expect(freeSelect.attributes("data-searchable")).toBe("true");
    expect(paidSelect.attributes("data-searchable")).toBe("true");
    expect(freeSelect.classes()).toEqual(expect.arrayContaining(["min-w-0", "flex-1", "text-sm"]));
    expect(paidSelect.classes()).toEqual(expect.arrayContaining(["min-w-0", "flex-1", "text-sm"]));
  });

  it("syncs Free and Paid account model lists and refreshes textareas", async () => {
    vi.mocked(adminAPI.settings.syncKiroModelList)
      .mockResolvedValueOnce({
        ...baseSettings,
        free_model_ids: ["synced-free-a", "synced-free-b"],
      })
      .mockResolvedValueOnce({
        ...baseSettings,
        paid_model_ids: ["synced-paid-a", "synced-paid-b"],
      });

    const wrapper = mountExtension();
    await flushPromises();

    await wrapper.find('[data-testid="kiro-section-tab-model-list"]').trigger("click");
    await flushPromises();

    await wrapper.find<HTMLSelectElement>(byTestId("kiro-free-account-select")).setValue("101");
    await wrapper.find('[data-testid="kiro-sync-model-list-free"]').trigger("click");
    await flushPromises();

    expect(adminAPI.settings.syncKiroModelList).toHaveBeenCalledWith({
      tier: "free",
      account_id: 101,
    });
    expect(wrapper.find<HTMLTextAreaElement>(byTestId("kiro-free-model-list")).element.value).toBe(
      "synced-free-a\nsynced-free-b",
    );

    await wrapper.find<HTMLSelectElement>(byTestId("kiro-paid-account-select")).setValue("202");
    await wrapper.find('[data-testid="kiro-sync-model-list-paid"]').trigger("click");
    await flushPromises();

    expect(adminAPI.settings.syncKiroModelList).toHaveBeenCalledWith({
      tier: "paid",
      account_id: 202,
    });
    expect(wrapper.find<HTMLTextAreaElement>(byTestId("kiro-paid-model-list")).element.value).toBe(
      "synced-paid-a\nsynced-paid-b",
    );
    expect(wrapper.find(contextWindowModel("synced-paid-a")).text()).toBe("synced-paid-a");
    expect(wrapper.find(contextWindowModel("synced-paid-b")).text()).toBe("synced-paid-b");
    expect(showSuccess).toHaveBeenCalledWith("admin.settings.kiro.syncSuccess");
  });

  it("supports accessible Kiro section tabs and keyboard navigation", async () => {
    const wrapper = mountExtension({ attachTo: document.body });
    await flushPromises();

    const tabList = wrapper.find('[role="tablist"]');
    expect(tabList.exists()).toBe(true);
    expect(tabList.attributes("aria-label")).toBe("admin.settings.kiro.sectionTabs.tabListLabel");

    const generalTab = wrapper.find<HTMLButtonElement>(byTestId("kiro-section-tab-general"));
    const modelListTab = wrapper.find<HTMLButtonElement>(byTestId("kiro-section-tab-model-list"));
    const rateLimitTab = wrapper.find<HTMLButtonElement>(byTestId("kiro-section-tab-rate-limit"));
    expect(generalTab.attributes("role")).toBe("tab");
    expect(generalTab.attributes("aria-selected")).toBe("true");

    await generalTab.trigger("keydown", { key: "ArrowRight" });
    await flushPromises();
    expect(modelListTab.attributes("aria-selected")).toBe("true");
    expect(document.activeElement).toBe(modelListTab.element);

    await modelListTab.trigger("keydown", { key: "End" });
    await flushPromises();
    expect(rateLimitTab.attributes("aria-selected")).toBe("true");
    expect(document.activeElement).toBe(rateLimitTab.element);

    await rateLimitTab.trigger("keydown", { key: "Home" });
    await flushPromises();
    expect(generalTab.attributes("aria-selected")).toBe("true");
    expect(document.activeElement).toBe(generalTab.element);

    wrapper.unmount();
  });

  it("prevents saving when either model list is empty", async () => {
    const wrapper = mountExtension();
    await flushPromises();

    await wrapper.find<HTMLTextAreaElement>(byTestId("kiro-free-model-list")).setValue("\n,  \n");
    await wrapper.find<HTMLTextAreaElement>(byTestId("kiro-paid-model-list")).setValue("paid-1");
    await (wrapper.vm as unknown as { saveKiroSettings: () => Promise<void> }).saveKiroSettings();
    await flushPromises();

    expect(adminAPI.settings.updateKiroSettings).not.toHaveBeenCalled();
    expect(showError).toHaveBeenCalledWith("admin.settings.kiro.modelListEmpty");
  });

  it("prevents saving invalid model context window values", async () => {
    const wrapper = mountExtension();
    await flushPromises();

    await wrapper.find<HTMLInputElement>(contextWindowInput("kiro-paid-b")).setValue("0");
    await (wrapper.vm as unknown as { saveKiroSettings: () => Promise<void> }).saveKiroSettings();
    await flushPromises();

    expect(adminAPI.settings.updateKiroSettings).not.toHaveBeenCalled();
    expect(showError).toHaveBeenCalledWith("admin.settings.kiro.modelContextWindowsInvalid");
  });

  it("shows save failure message", async () => {
    vi.mocked(adminAPI.settings.updateKiroSettings).mockRejectedValue(new Error("boom"));

    const wrapper = mountExtension();
    await flushPromises();
    await (wrapper.vm as unknown as { saveKiroSettings: () => Promise<void> }).saveKiroSettings();
    await flushPromises();

    expect(showError).toHaveBeenCalled();
  });
});
