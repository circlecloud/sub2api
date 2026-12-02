<template>
  <div class="space-y-6">
    <div
      class="overflow-x-auto rounded-2xl border border-gray-100 bg-white/80 p-1 shadow-sm backdrop-blur-sm dark:border-dark-700/50 dark:bg-dark-800/80"
      data-testid="kiro-section-tabs"
    >
      <nav
        class="inline-flex min-w-full gap-1 sm:flex"
        :aria-label="t('admin.settings.kiro.sectionTabs.tabListLabel')"
        role="tablist"
      >
        <button
          v-for="section in kiroSectionTabs"
          :id="section.tabId"
          :key="section.key"
          :ref="(element) => setKiroSectionTabRef(section.key, element)"
          type="button"
          role="tab"
          :aria-controls="section.panelId"
          :aria-selected="activeKiroSection === section.key"
          :tabindex="activeKiroSection === section.key ? 0 : -1"
          :data-testid="section.tabId"
          :class="[
            'flex flex-1 items-center justify-center whitespace-nowrap rounded-xl px-3 py-2 text-sm font-medium transition-all duration-200',
            activeKiroSection === section.key
              ? 'bg-primary-500/10 text-primary-600 shadow-sm dark:bg-primary-400/15 dark:text-primary-400'
              : 'text-gray-500 hover:bg-black/[0.03] hover:text-gray-700 dark:text-dark-400 dark:hover:bg-white/[0.04] dark:hover:text-gray-300',
          ]"
          @click="activateKiroSection(section.key)"
          @keydown="onKiroSectionTabKeydown($event, section.key)"
        >
          {{ section.label }}
        </button>
      </nav>
    </div>

    <div v-if="loading" class="card flex items-center justify-center py-12">
      <div class="h-8 w-8 animate-spin rounded-full border-b-2 border-primary-600"></div>
    </div>

    <template v-else>
      <section
        v-show="activeKiroSection === 'general'"
        id="kiro-section-panel-general"
        data-testid="kiro-section-general"
        role="tabpanel"
        aria-labelledby="kiro-section-tab-general"
        class="space-y-6"
      >
        <div class="card">
          <div class="border-b border-gray-100 px-6 py-4 dark:border-dark-700">
            <h2 class="text-lg font-semibold text-gray-900 dark:text-white">
              {{ t('admin.settings.kiro.title') }}
            </h2>
            <p class="mt-1 text-sm text-gray-500 dark:text-gray-400">
              {{ t('admin.settings.kiro.description') }}
            </p>
          </div>

          <div class="grid gap-4 p-6 md:grid-cols-2">
            <div>
              <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
                {{ t('admin.settings.kiro.creditUsdRate') }}
              </label>
              <input
                v-model.number="form.credit_usd_rate"
                type="number"
                min="0.001"
                step="0.001"
                class="input font-mono text-sm"
                data-testid="kiro-credit-usd-rate"
                placeholder="0.04"
              />
              <p class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">
                {{ t('admin.settings.kiro.creditUsdRateTip') }}
              </p>
            </div>

            <div>
              <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
                {{ t('admin.settings.kiro.defaultContextWindow') }}
              </label>
              <input
                v-model.number="form.default_context_window"
                type="number"
                min="1"
                step="1"
                class="input font-mono text-sm"
                data-testid="kiro-default-context-window"
                placeholder="200000"
              />
              <p class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">
                {{ t('admin.settings.kiro.defaultContextWindowTip') }}
              </p>
            </div>

            <div>
              <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
                {{ t('admin.settings.kiro.defaultRegion') }}
              </label>
              <input
                v-model="form.default_region"
                type="text"
                class="input font-mono text-sm"
                data-testid="kiro-default-region"
                placeholder="us-east-1"
              />
            </div>

            <div>
              <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
                {{ t('admin.settings.kiro.defaultProfileArn') }}
              </label>
              <input
                v-model="form.default_profile_arn"
                type="text"
                class="input font-mono text-sm"
                data-testid="kiro-default-profile-arn"
                placeholder="arn:aws:codewhisperer:us-east-1:..."
              />
            </div>

            <div class="flex items-start justify-between gap-4 md:col-span-2">
              <div>
                <label class="block text-sm font-medium text-gray-700 dark:text-gray-300">
                  {{ t('admin.settings.kiro.keepHistoryImagesEnabled') }}
                </label>
                <p class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">
                  {{ t('admin.settings.kiro.keepHistoryImagesEnabledTip') }}
                </p>
              </div>
              <Toggle
                v-model="form.keep_history_images_enabled"
                data-testid="kiro-keep-history-images-enabled"
              />
            </div>

            <div
              v-if="form.keep_history_images_enabled"
              class="flex items-start justify-between gap-4 md:col-span-2"
            >
              <div>
                <label class="block text-sm font-medium text-gray-700 dark:text-gray-300">
                  {{ t('admin.settings.kiro.manyImageDownscaleEnabled') }}
                </label>
                <p class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">
                  {{ t('admin.settings.kiro.manyImageDownscaleEnabledTip') }}
                </p>
              </div>
              <Toggle
                v-model="form.many_image_downscale_enabled"
                data-testid="kiro-many-image-downscale-enabled"
              />
            </div>
          </div>
        </div>
      </section>

      <section
        v-show="activeKiroSection === 'modelList'"
        id="kiro-section-panel-model-list"
        data-testid="kiro-section-model-list"
        role="tabpanel"
        aria-labelledby="kiro-section-tab-model-list"
        class="space-y-6"
      >
        <div class="card">
          <div class="border-b border-gray-100 px-6 py-4 dark:border-dark-700">
            <h2 class="text-lg font-semibold text-gray-900 dark:text-white">
              {{ t('admin.settings.kiro.modelListTitle') }}
            </h2>
            <p class="mt-1 text-sm text-gray-500 dark:text-gray-400">
              {{ t('admin.settings.kiro.modelListDescription') }}
            </p>
          </div>

          <div class="space-y-6 p-6">
            <div class="grid gap-6 lg:grid-cols-2">
              <div class="space-y-3 rounded-lg border border-gray-200 p-4 dark:border-dark-700">
                <div>
                  <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
                    {{ t('admin.settings.kiro.freeModelList') }}
                  </label>
                  <textarea
                    v-model="freeModelListText"
                    rows="8"
                    class="input font-mono text-sm"
                    data-testid="kiro-free-model-list"
                    data-lpignore="true"
                    data-1p-ignore="true"
                    :placeholder="t('admin.settings.kiro.modelListPlaceholder')"
                  ></textarea>
                  <p class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">
                    {{ t('admin.settings.kiro.modelListTip') }}
                  </p>
                </div>
                <div class="flex flex-col gap-3 sm:flex-row">
                  <Select
                    v-model="selectedFreeAccountId"
                    :options="freeAccountOptions"
                    :searchable="true"
                    :placeholder="t('admin.settings.kiro.selectFreeAccount')"
                    :dropdown-match-trigger="true"
                    class="min-w-0 flex-1 text-sm"
                    data-testid="kiro-free-account-select"
                  />
                  <button
                    type="button"
                    class="btn btn-secondary w-full whitespace-nowrap sm:w-auto sm:flex-none"
                    data-testid="kiro-sync-model-list-free"
                    :disabled="syncingFree || !selectedFreeAccountId"
                    @click="syncModelList('free')"
                  >
                    {{ syncingFree ? t('common.loading') : t('admin.settings.kiro.fetchModelList') }}
                  </button>
                </div>
              </div>

              <div class="space-y-3 rounded-lg border border-gray-200 p-4 dark:border-dark-700">
                <div>
                  <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
                    {{ t('admin.settings.kiro.paidModelList') }}
                  </label>
                  <textarea
                    v-model="paidModelListText"
                    rows="8"
                    class="input font-mono text-sm"
                    data-testid="kiro-paid-model-list"
                    data-lpignore="true"
                    data-1p-ignore="true"
                    :placeholder="t('admin.settings.kiro.modelListPlaceholder')"
                  ></textarea>
                  <p class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">
                    {{ t('admin.settings.kiro.modelListTip') }}
                  </p>
                </div>
                <div class="flex flex-col gap-3 sm:flex-row">
                  <Select
                    v-model="selectedPaidAccountId"
                    :options="paidAccountOptions"
                    :searchable="true"
                    :placeholder="t('admin.settings.kiro.selectPaidAccount')"
                    :dropdown-match-trigger="true"
                    class="min-w-0 flex-1 text-sm"
                    data-testid="kiro-paid-account-select"
                  />
                  <button
                    type="button"
                    class="btn btn-secondary w-full whitespace-nowrap sm:w-auto sm:flex-none"
                    data-testid="kiro-sync-model-list-paid"
                    :disabled="syncingPaid || !selectedPaidAccountId"
                    @click="syncModelList('paid')"
                  >
                    {{ syncingPaid ? t('common.loading') : t('admin.settings.kiro.fetchModelList') }}
                  </button>
                </div>
              </div>
            </div>

            <div
              class="space-y-4 rounded-lg border border-gray-200 p-4 dark:border-dark-700"
              data-testid="kiro-context-windows-section"
            >
              <div>
                <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
                  {{ t('admin.settings.kiro.modelContextWindows') }}
                </label>
                <p class="mb-3 text-xs text-gray-500 dark:text-gray-400">
                  {{ t('admin.settings.kiro.modelContextWindowsTip') }}
                </p>
                <div v-if="contextWindowRows.length > 0" class="space-y-2">
                  <div
                    v-for="row in contextWindowRows"
                    :key="row.model"
                    class="grid gap-3 rounded-md border border-gray-100 p-3 dark:border-dark-700 sm:grid-cols-[minmax(0,1fr)_220px]"
                  >
                    <div
                      class="flex min-h-10 items-center truncate font-mono text-sm text-gray-700 dark:text-gray-200"
                      :data-testid="`kiro-context-window-model-${row.model}`"
                      :data-model-id="row.model"
                      :title="row.model"
                    >
                      {{ row.model }}
                    </div>
                    <input
                      v-model.number="form.model_context_windows[row.model]"
                      type="number"
                      min="1"
                      step="1"
                      class="input font-mono text-sm"
                      :data-testid="`kiro-context-window-input-${row.model}`"
                      :data-model-id="row.model"
                    />
                  </div>
                </div>
                <p v-else class="text-xs text-gray-500 dark:text-gray-400">
                  {{ t('admin.settings.kiro.modelContextWindowsEmpty') }}
                </p>
              </div>
            </div>
          </div>
        </div>
      </section>

      <section
        v-show="activeKiroSection === 'rateLimit'"
        id="kiro-section-panel-rate-limit"
        data-testid="kiro-section-rate-limit"
        role="tabpanel"
        aria-labelledby="kiro-section-tab-rate-limit"
        class="space-y-6"
      >
        <div class="card">
          <div class="border-b border-gray-100 px-6 py-4 dark:border-dark-700">
            <h2 class="text-lg font-semibold text-gray-900 dark:text-white">
              {{ t('admin.settings.kiro.rateLimitTitle') }}
            </h2>
            <p class="mt-1 text-sm text-gray-500 dark:text-gray-400">
              {{ t('admin.settings.kiro.rateLimitDescription') }}
            </p>
          </div>

          <div class="space-y-5 p-6">
            <div class="grid gap-4 md:grid-cols-3">
              <div>
                <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
                  {{ t('admin.settings.kiro.accountRequestIntervalSeconds') }}
                </label>
                <input
                  v-model.number="form.account_request_interval_seconds"
                  type="number"
                  min="0"
                  step="1"
                  class="input font-mono text-sm"
                  data-testid="kiro-account-request-interval-seconds"
                />
                <p class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">
                  {{ t('admin.settings.kiro.accountRequestIntervalSecondsTip') }}
                </p>
              </div>

              <div>
                <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
                  {{ t('admin.settings.kiro.accountQueueTimeoutSeconds') }}
                </label>
                <input
                  v-model.number="form.account_queue_timeout_seconds"
                  type="number"
                  min="1"
                  step="1"
                  class="input font-mono text-sm"
                  data-testid="kiro-account-queue-timeout-seconds"
                />
                <p class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">
                  {{ t('admin.settings.kiro.accountQueueTimeoutSecondsTip') }}
                </p>
              </div>

              <div>
                <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
                  {{ t('admin.settings.kiro.accountQueueMaxSize') }}
                </label>
                <input
                  v-model.number="form.account_queue_max_size"
                  type="number"
                  min="0"
                  step="1"
                  class="input font-mono text-sm"
                  data-testid="kiro-account-queue-max-size"
                />
                <p class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">
                  {{ t('admin.settings.kiro.accountQueueMaxSizeTip') }}
                </p>
              </div>
            </div>

            <p
              class="rounded-lg border border-amber-200 bg-amber-50 px-4 py-3 text-xs leading-5 text-amber-700 dark:border-amber-500/30 dark:bg-amber-500/10 dark:text-amber-200"
              data-testid="kiro-rate-limit-hint"
            >
              {{ t('admin.settings.kiro.accountQueue429Hint') }}
            </p>
          </div>
        </div>
      </section>
    </template>
  </div>
</template>

<script setup lang="ts">
import { computed, nextTick, onMounted, reactive, ref } from 'vue'
import type { ComponentPublicInstance } from 'vue'
import { useI18n } from 'vue-i18n'
import { adminAPI } from '@/api'
import type { KiroSettings } from '@/api/admin/settings'
import type { Account } from '@/types'
import { extractApiErrorMessage } from '@/utils/apiError'
import { useAppStore } from '@/stores'
import Select from '@/components/common/Select.vue'
import Toggle from '@/components/common/Toggle.vue'

const { t } = useI18n()
const appStore = useAppStore()

const loading = ref(true)
const saving = ref(false)
const syncingFree = ref(false)
const syncingPaid = ref(false)
const freeModelListText = ref('')
const paidModelListText = ref('')
const kiroAccounts = ref<Account[]>([])
const selectedFreeAccountId = ref(0)
const selectedPaidAccountId = ref(0)

const kiroSectionDefinitions = [
  {
    key: 'general',
    testId: 'general',
    labelKey: 'admin.settings.kiro.sectionTabs.general',
  },
  {
    key: 'modelList',
    testId: 'model-list',
    labelKey: 'admin.settings.kiro.sectionTabs.modelList',
  },
  {
    key: 'rateLimit',
    testId: 'rate-limit',
    labelKey: 'admin.settings.kiro.sectionTabs.rateLimit',
  },
] as const

type KiroSectionKey = (typeof kiroSectionDefinitions)[number]['key']

const activeKiroSection = ref<KiroSectionKey>('general')
const kiroSectionTabs = computed(() =>
  kiroSectionDefinitions.map((section) => ({
    ...section,
    label: t(section.labelKey),
    tabId: `kiro-section-tab-${section.testId}`,
    panelId: `kiro-section-panel-${section.testId}`,
  })),
)
const kiroSectionTabRefs: Partial<Record<KiroSectionKey, HTMLButtonElement | null>> = {}

const form = reactive<KiroSettings>({
  credit_usd_rate: 0.04,
  default_region: '',
  default_profile_arn: '',
  free_model_ids: [],
  paid_model_ids: [],
  default_context_window: 200000,
  account_request_interval_seconds: 0,
  account_queue_timeout_seconds: 30,
  account_queue_max_size: 100,
  model_context_windows: {},
  keep_history_images_enabled: false,
  many_image_downscale_enabled: false,
})

const freeAccounts = computed(() => kiroAccounts.value.filter(account => getAccountTier(account) === 'free'))
const paidAccounts = computed(() => kiroAccounts.value.filter(account => getAccountTier(account) === 'paid'))
const freeAccountOptions = computed(() => accountSelectOptions(freeAccounts.value, t('admin.settings.kiro.selectFreeAccount')))
const paidAccountOptions = computed(() => accountSelectOptions(paidAccounts.value, t('admin.settings.kiro.selectPaidAccount')))
const contextWindowRows = computed(() => parseModelList(paidModelListText.value).map(model => ({ model })))

function setKiroSectionTabRef(
  sectionKey: KiroSectionKey,
  element: Element | ComponentPublicInstance | null,
) {
  kiroSectionTabRefs[sectionKey] =
    element instanceof HTMLButtonElement ? element : null
}

function focusKiroSectionTab(sectionKey: KiroSectionKey) {
  void nextTick(() => {
    kiroSectionTabRefs[sectionKey]?.focus()
  })
}

function activateKiroSection(
  sectionKey: KiroSectionKey,
  options: { focus?: boolean } = {},
) {
  activeKiroSection.value = sectionKey
  if (options.focus) {
    focusKiroSectionTab(sectionKey)
  }
}

function onKiroSectionTabKeydown(
  event: KeyboardEvent,
  sectionKey: KiroSectionKey,
) {
  const currentIndex = kiroSectionDefinitions.findIndex(
    (section) => section.key === sectionKey,
  )
  if (currentIndex === -1) {
    return
  }

  let targetIndex = currentIndex

  switch (event.key) {
    case 'ArrowRight':
      targetIndex = (currentIndex + 1) % kiroSectionDefinitions.length
      break
    case 'ArrowLeft':
      targetIndex =
        (currentIndex - 1 + kiroSectionDefinitions.length) %
        kiroSectionDefinitions.length
      break
    case 'Home':
      targetIndex = 0
      break
    case 'End':
      targetIndex = kiroSectionDefinitions.length - 1
      break
    default:
      return
  }

  event.preventDefault()
  activateKiroSection(kiroSectionDefinitions[targetIndex].key, { focus: true })
}

function updateModelListText() {
  freeModelListText.value = form.free_model_ids.join('\n')
  paidModelListText.value = form.paid_model_ids.join('\n')
}

function parseContextWindowsForPaidModels(paidModelIds: string[]): Record<string, number> | null {
  const result: Record<string, number> = {}
  for (const model of paidModelIds) {
    const window = Number(form.model_context_windows[model])
    if (!Number.isInteger(window) || window <= 0) {
      return null
    }
    result[model] = window
  }
  return result
}

function parseModelList(source: string): string[] {
  const seen = new Set<string>()
  const result: string[] = []

  for (const item of source.split(/[\n,]+/)) {
    const model = item.trim()
    if (!model || seen.has(model)) continue
    seen.add(model)
    result.push(model)
  }

  return result
}

function getAccountTier(account: Account): 'free' | 'paid' {
  const subscriptionTitle = String(account.extra?.kiro_subscription_title ?? '').toLowerCase()
  const planType = String(account.credentials?.plan_type ?? '').toLowerCase()
  const tierText = `${subscriptionTitle} ${planType}`

  return tierText.includes('paid') || tierText.includes('pro') || tierText.includes('premium')
    ? 'paid'
    : 'free'
}

function formatAccountLabel(account: Account): string {
  const subscriptionTitle = String(account.extra?.kiro_subscription_title ?? '').trim()
  const planType = String(account.credentials?.plan_type ?? '').trim()
  const tier = subscriptionTitle || planType

  return tier ? `${account.name} (${tier})` : account.name
}

function accountSelectOptions(accounts: Account[], placeholder: string) {
  return [
    { value: 0, label: placeholder, disabled: true },
    ...accounts.map(account => ({
      value: account.id,
      label: formatAccountLabel(account),
    })),
  ]
}

async function loadKiroAccounts() {
  try {
    const response = await adminAPI.accounts.list(1, 200, { platform: 'kiro' })
    kiroAccounts.value = response.items
    selectedFreeAccountId.value = freeAccounts.value[0]?.id ?? 0
    selectedPaidAccountId.value = paidAccounts.value[0]?.id ?? 0
  } catch (_error: unknown) {
    kiroAccounts.value = []
  }
}

async function loadKiroSettings() {
  loading.value = true
  try {
    const [settings] = await Promise.all([
      adminAPI.settings.getKiroSettings(),
      loadKiroAccounts(),
    ])
    Object.assign(form, settings)
    updateModelListText()
  } catch (_error: unknown) {
    // Silent fail - settings will use defaults
  } finally {
    loading.value = false
  }
}

async function saveKiroSettings() {
  const freeModelIds = parseModelList(freeModelListText.value)
  const paidModelIds = parseModelList(paidModelListText.value)
  const modelContextWindows = parseContextWindowsForPaidModels(paidModelIds)

  if (freeModelIds.length === 0 || paidModelIds.length === 0) {
    appStore.showError(t('admin.settings.kiro.modelListEmpty'))
    return
  }

  if (modelContextWindows === null) {
    appStore.showError(t('admin.settings.kiro.modelContextWindowsInvalid'))
    return
  }

  saving.value = true
  try {
    const updated = await adminAPI.settings.updateKiroSettings({
      credit_usd_rate: form.credit_usd_rate,
      default_region: form.default_region,
      default_profile_arn: form.default_profile_arn,
      free_model_ids: freeModelIds,
      paid_model_ids: paidModelIds,
      default_context_window: form.default_context_window,
      account_request_interval_seconds: form.account_request_interval_seconds,
      account_queue_timeout_seconds: form.account_queue_timeout_seconds,
      account_queue_max_size: form.account_queue_max_size,
      model_context_windows: modelContextWindows,
      keep_history_images_enabled: form.keep_history_images_enabled,
      many_image_downscale_enabled: form.many_image_downscale_enabled,
    })
    Object.assign(form, updated)
    updateModelListText()
    appStore.showSuccess(t('admin.settings.kiro.saved'))
  } catch (error: unknown) {
    appStore.showError(
      extractApiErrorMessage(error, t('admin.settings.kiro.saveFailed')),
    )
  } finally {
    saving.value = false
  }
}

async function syncModelList(tier: 'free' | 'paid') {
  const accountId = tier === 'free' ? selectedFreeAccountId.value : selectedPaidAccountId.value
  if (!accountId) return

  if (tier === 'free') {
    syncingFree.value = true
  } else {
    syncingPaid.value = true
  }

  try {
    const updated = await adminAPI.settings.syncKiroModelList({ tier, account_id: accountId })
    Object.assign(form, updated)
    updateModelListText()
    appStore.showSuccess(t('admin.settings.kiro.syncSuccess'))
  } catch (error: unknown) {
    appStore.showError(
      extractApiErrorMessage(error, t('admin.settings.kiro.syncFailed')),
    )
  } finally {
    if (tier === 'free') {
      syncingFree.value = false
    } else {
      syncingPaid.value = false
    }
  }
}

defineExpose({
  saveKiroSettings,
})

onMounted(() => {
  loadKiroSettings()
})
</script>
