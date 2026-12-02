<template>
  <div class="space-y-6">
    <div
      class="overflow-x-auto rounded-2xl border border-gray-100 bg-white/80 p-1 shadow-sm backdrop-blur-sm dark:border-dark-700/50 dark:bg-dark-800/80"
      data-testid="openai-section-tabs"
    >
      <nav
        class="inline-flex min-w-full gap-1 sm:flex"
        :aria-label="t('admin.settings.openaiSectionTabs.tabListLabel')"
        role="tablist"
      >
        <button
          v-for="section in openAISectionTabs"
          :id="section.tabId"
          :key="section.key"
          :ref="(element) => setOpenAISectionTabRef(section.key, element)"
          type="button"
          role="tab"
          :aria-controls="section.panelId"
          :aria-selected="activeOpenAISection === section.key"
          :tabindex="activeOpenAISection === section.key ? 0 : -1"
          :data-testid="section.tabId"
          :class="[
            'flex flex-1 items-center justify-center whitespace-nowrap rounded-xl px-3 py-2 text-sm font-medium transition-all duration-200',
            activeOpenAISection === section.key
              ? 'bg-primary-500/10 text-primary-600 shadow-sm dark:bg-primary-400/15 dark:text-primary-400'
              : 'text-gray-500 hover:bg-black/[0.03] hover:text-gray-700 dark:text-dark-400 dark:hover:bg-white/[0.04] dark:hover:text-gray-300',
          ]"
          @click="activateOpenAISection(section.key)"
          @keydown="onOpenAISectionTabKeydown($event, section.key)"
        >
          {{ section.label }}
        </button>
      </nav>
    </div>

    <section
      v-show="activeOpenAISection === 'modelList'"
      id="openai-section-panel-model-list"
      data-testid="openai-section-model-list"
      role="tabpanel"
      aria-labelledby="openai-section-tab-model-list"
      class="space-y-6"
    >
      <div class="card">
        <div class="border-b border-gray-100 px-6 py-4 dark:border-dark-700">
          <h2 class="text-lg font-semibold text-gray-900 dark:text-white">
            {{ t('admin.settings.openaiModelList.title') }}
          </h2>
          <p class="mt-1 text-sm text-gray-500 dark:text-gray-400">
            {{ t('admin.settings.openaiModelList.description') }}
          </p>
        </div>

        <div class="min-w-0 space-y-6 p-6">
          <div
            class="grid min-w-0 grid-cols-1 gap-6 lg:grid-cols-2"
            data-testid="openai-model-list-grid"
          >
            <div
              class="min-w-0 max-w-full space-y-3 rounded-lg border border-gray-200 p-4 dark:border-dark-700"
              data-testid="openai-free-model-card"
            >
              <div class="min-w-0">
                <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
                  {{ t('admin.settings.openaiModelList.freeModelList') }}
                </label>
                <textarea
                  v-model="freeModelListText"
                  rows="8"
                  class="input min-w-0 max-w-full font-mono text-sm"
                  data-testid="openai-free-model-list"
                  data-lpignore="true"
                  data-1p-ignore="true"
                  :placeholder="t('admin.settings.openaiModelList.modelListPlaceholder')"
                ></textarea>
                <p class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">
                  {{ t('admin.settings.openaiModelList.modelListTip') }}
                </p>
              </div>

              <div class="flex min-w-0 max-w-full flex-col gap-3 sm:flex-row">
                <Select
                  v-model="selectedFreeModelListAccountId"
                  :options="freeModelListAccountOptions"
                  :searchable="true"
                  :search-placeholder="t('admin.settings.openaiModelList.searchPlaceholder')"
                  :empty-text="freeModelListAccountEmptyText"
                  :placeholder="t('admin.settings.openaiModelList.selectFreeAccount')"
                  :dropdown-match-trigger="true"
                  class="w-full min-w-0 max-w-full flex-1 text-sm"
                  data-testid="openai-free-account-select"
                />
                <button
                  type="button"
                  class="btn btn-secondary min-w-0 w-full max-w-full whitespace-normal break-words sm:w-auto sm:flex-none sm:whitespace-nowrap"
                  data-testid="openai-free-sync-button"
                  :disabled="syncingFreeModelList || loadingFreeModelListAccounts || !selectedFreeModelListAccountId || freeModelListAccounts.length === 0"
                  @click="syncOpenAIModelList('free')"
                >
                  {{ syncingFreeModelList ? t('common.loading') : t('admin.settings.openaiModelList.fetchModelList') }}
                </button>
              </div>

              <p
                v-if="freeModelListAccounts.length === 0"
                class="text-xs text-gray-500 dark:text-gray-400"
                data-testid="openai-free-account-empty"
              >
                {{ freeModelListAccountEmptyText }}
              </p>
            </div>

            <div
              class="min-w-0 max-w-full space-y-3 rounded-lg border border-gray-200 p-4 dark:border-dark-700"
              data-testid="openai-paid-model-card"
            >
              <div class="min-w-0">
                <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
                  {{ t('admin.settings.openaiModelList.paidModelList') }}
                </label>
                <textarea
                  v-model="paidModelListText"
                  rows="8"
                  class="input min-w-0 max-w-full font-mono text-sm"
                  data-testid="openai-paid-model-list"
                  data-lpignore="true"
                  data-1p-ignore="true"
                  :placeholder="t('admin.settings.openaiModelList.modelListPlaceholder')"
                ></textarea>
                <p class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">
                  {{ t('admin.settings.openaiModelList.modelListTip') }}
                </p>
              </div>

              <div class="flex min-w-0 max-w-full flex-col gap-3 sm:flex-row">
                <Select
                  v-model="selectedPaidModelListAccountId"
                  :options="paidModelListAccountOptions"
                  :searchable="true"
                  :search-placeholder="t('admin.settings.openaiModelList.searchPlaceholder')"
                  :empty-text="paidModelListAccountEmptyText"
                  :placeholder="t('admin.settings.openaiModelList.selectPaidAccount')"
                  :dropdown-match-trigger="true"
                  class="w-full min-w-0 max-w-full flex-1 text-sm"
                  data-testid="openai-paid-account-select"
                />
                <button
                  type="button"
                  class="btn btn-secondary min-w-0 w-full max-w-full whitespace-normal break-words sm:w-auto sm:flex-none sm:whitespace-nowrap"
                  data-testid="openai-paid-sync-button"
                  :disabled="syncingPaidModelList || loadingPaidModelListAccounts || !selectedPaidModelListAccountId || paidModelListAccounts.length === 0"
                  @click="syncOpenAIModelList('paid')"
                >
                  {{ syncingPaidModelList ? t('common.loading') : t('admin.settings.openaiModelList.fetchModelList') }}
                </button>
              </div>

              <p
                v-if="paidModelListAccounts.length === 0"
                class="text-xs text-gray-500 dark:text-gray-400"
                data-testid="openai-paid-account-empty"
              >
                {{ paidModelListAccountEmptyText }}
              </p>
            </div>
          </div>
        </div>
      </div>
    </section>

    <section
      v-show="activeOpenAISection === 'requestProcessing'"
      id="openai-section-panel-request-processing"
      data-testid="openai-section-request-processing"
      role="tabpanel"
      aria-labelledby="openai-section-tab-request-processing"
      class="space-y-6"
    >
      <div class="card" data-testid="openai-section-usage-probe">
        <div class="border-b border-gray-100 px-6 py-4 dark:border-dark-700">
          <h2 class="text-lg font-semibold text-gray-900 dark:text-white">
            {{ t('admin.settings.openaiUsageProbe.title') }}
          </h2>
          <p class="mt-1 text-sm text-gray-500 dark:text-gray-400">
            {{ t('admin.settings.openaiUsageProbe.description') }}
          </p>
        </div>
        <div class="space-y-6 p-6">
          <div>
            <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
              {{ t('admin.settings.openaiUsageProbe.method') }}
            </label>
            <Select
              v-model="form.openai_usage_probe_method"
              :options="openAIUsageProbeMethodOptions"
              data-testid="openai-usage-probe-method"
              class="w-full"
            />
            <p class="mt-2 text-xs leading-5 text-gray-500 dark:text-gray-400">
              {{ t('admin.settings.openaiUsageProbe.methodHint') }}
            </p>
          </div>
        </div>
      </div>


    </section>



  </div>
</template>

<script setup lang="ts">
import {
  computed,
  nextTick,
  onMounted,
  ref,
  toRef,
  watch,
  type ComponentPublicInstance,
} from 'vue'
import { useI18n } from 'vue-i18n'
import { adminAPI } from '@/api'
import type {
  OpenAIModelListAccountCandidate,
  OpenAIModelListTier,
  SystemSettings,
} from '@/api/admin/settings'
import Select from '@/components/common/Select.vue'
import { extractApiErrorMessage } from '@/utils/apiError'
import { openAIPlanTypeLabel } from '@/utils/planType'
import { useAppStore } from '@/stores'

const props = defineProps<{
  form: Omit<SystemSettings, 'openai_oauth_scheduling_rate_multiplier'>
  responsesDeveloperPrefixModelOptions: string[]
  activeGroups: AdminGroup[]
}>()

const form = toRef(props, 'form')
const { t } = useI18n()
const appStore = useAppStore()

const freeModelListText = ref('')
const paidModelListText = ref('')
const freeModelListAccounts = ref<OpenAIModelListAccountCandidate[]>([])
const paidModelListAccounts = ref<OpenAIModelListAccountCandidate[]>([])
const selectedFreeModelListAccountId = ref(0)
const selectedPaidModelListAccountId = ref(0)
const loadingFreeModelListAccounts = ref(false)
const loadingPaidModelListAccounts = ref(false)
const syncingFreeModelList = ref(false)
const syncingPaidModelList = ref(false)
const modelListAccountRequestSeq: Record<OpenAIModelListTier, number> = {
  free: 0,
  paid: 0,
}

const openAISectionDefinitions = [
  {
    key: 'requestProcessing',
    testId: 'request-processing',
    labelKey: 'admin.settings.openaiSectionTabs.requestProcessing',
  },
  {
    key: 'modelList',
    testId: 'model-list',
    labelKey: 'admin.settings.openaiSectionTabs.modelList',
  },
] as const

type OpenAISectionKey = (typeof openAISectionDefinitions)[number]['key']

const activeOpenAISection = ref<OpenAISectionKey>('requestProcessing')





const openAISectionTabs = computed(() =>
  openAISectionDefinitions.map((section) => ({
    ...section,
    label: t(section.labelKey),
    tabId: `openai-section-tab-${section.testId}`,
    panelId: `openai-section-panel-${section.testId}`,
  })),
)
const openAISectionTabRefs: Partial<
  Record<OpenAISectionKey, HTMLButtonElement | null>
> = {}





function setOpenAISectionTabRef(
  sectionKey: OpenAISectionKey,
  element: Element | ComponentPublicInstance | null,
) {
  openAISectionTabRefs[sectionKey] =
    element instanceof HTMLButtonElement ? element : null
}

function focusOpenAISectionTab(sectionKey: OpenAISectionKey) {
  void nextTick(() => {
    openAISectionTabRefs[sectionKey]?.focus()
  })
}

function activateOpenAISection(
  sectionKey: OpenAISectionKey,
  options: { focus?: boolean } = {},
) {
  activeOpenAISection.value = sectionKey
  if (sectionKey === 'modelList') {
    void loadOpenAIModelListCandidates()
  }
  if (options.focus) {
    focusOpenAISectionTab(sectionKey)
  }
}

function onOpenAISectionTabKeydown(
  event: KeyboardEvent,
  sectionKey: OpenAISectionKey,
) {
  const currentIndex = openAISectionDefinitions.findIndex(
    (section) => section.key === sectionKey,
  )
  if (currentIndex === -1) {
    return
  }

  let targetIndex = currentIndex

  switch (event.key) {
    case 'ArrowRight':
      targetIndex = (currentIndex + 1) % openAISectionDefinitions.length
      break
    case 'ArrowLeft':
      targetIndex =
        (currentIndex - 1 + openAISectionDefinitions.length) %
        openAISectionDefinitions.length
      break
    case 'Home':
      targetIndex = 0
      break
    case 'End':
      targetIndex = openAISectionDefinitions.length - 1
      break
    default:
      return
  }

  event.preventDefault()
  activateOpenAISection(openAISectionDefinitions[targetIndex].key, {
    focus: true,
  })
}

const freeModelListAccountEmptyText = computed(() =>
  t('admin.settings.openaiModelList.noAvailableAccount'),
)
const paidModelListAccountEmptyText = computed(() =>
  t('admin.settings.openaiModelList.noAvailableAccount'),
)

function parseOpenAIModelList(source: string): string[] {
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

function updateOpenAIModelListText() {
  freeModelListText.value = (form.value.openai_free_model_ids ?? []).join('\n')
  paidModelListText.value = (form.value.openai_paid_model_ids ?? []).join('\n')
}

function validateOpenAIModelLists() {
  const freeModelIds = parseOpenAIModelList(freeModelListText.value)
  const paidModelIds = parseOpenAIModelList(paidModelListText.value)

  if (freeModelIds.length === 0 || paidModelIds.length === 0) {
    throw new Error(t('admin.settings.openaiModelList.modelListEmpty'))
  }

  form.value.openai_free_model_ids = freeModelIds
  form.value.openai_paid_model_ids = paidModelIds
  updateOpenAIModelListText()
}

function getModelListAccountsRef(tier: OpenAIModelListTier) {
  return tier === 'free' ? freeModelListAccounts : paidModelListAccounts
}

function getSelectedModelListAccountRef(tier: OpenAIModelListTier) {
  return tier === 'free'
    ? selectedFreeModelListAccountId
    : selectedPaidModelListAccountId
}

function setModelListAccountLoading(tier: OpenAIModelListTier, value: boolean) {
  if (tier === 'free') {
    loadingFreeModelListAccounts.value = value
  } else {
    loadingPaidModelListAccounts.value = value
  }
}

function setModelListSyncing(tier: OpenAIModelListTier, value: boolean) {
  if (tier === 'free') {
    syncingFreeModelList.value = value
  } else {
    syncingPaidModelList.value = value
  }
}

function formatOpenAIModelListAccount(account: OpenAIModelListAccountCandidate): string {
  const email = account.email ? ` <${account.email}>` : ''
  const planType = account.plan_type
    ? ` (${openAIPlanTypeLabel(account.plan_type) || account.plan_type})`
    : ''
  return `${account.name}${email}${planType}`
}

function openAIModelListAccountOptions(
  accounts: OpenAIModelListAccountCandidate[],
  placeholder: string,
) {
  return [
    { value: 0, label: placeholder, disabled: true },
    ...accounts.map((account) => ({
      value: account.id,
      label: formatOpenAIModelListAccount(account),
      description: account.email,
    })),
  ]
}

const freeModelListAccountOptions = computed(() =>
  openAIModelListAccountOptions(
    freeModelListAccounts.value,
    t('admin.settings.openaiModelList.selectFreeAccount'),
  ),
)
const paidModelListAccountOptions = computed(() =>
  openAIModelListAccountOptions(
    paidModelListAccounts.value,
    t('admin.settings.openaiModelList.selectPaidAccount'),
  ),
)

async function loadOpenAIModelListAccounts(tier: OpenAIModelListTier, q = '') {
  const requestSeq = ++modelListAccountRequestSeq[tier]
  setModelListAccountLoading(tier, true)
  try {
    const accounts = await adminAPI.settings.getOpenAIModelListAccounts({ tier, q })
    if (requestSeq !== modelListAccountRequestSeq[tier]) {
      return
    }

    const accountsRef = getModelListAccountsRef(tier)
    const selectedRef = getSelectedModelListAccountRef(tier)
    accountsRef.value = accounts
    if (!accounts.some((account) => account.id === selectedRef.value)) {
      selectedRef.value = accounts[0]?.id ?? 0
    }
  } catch (_error: unknown) {
    if (requestSeq !== modelListAccountRequestSeq[tier]) {
      return
    }

    getModelListAccountsRef(tier).value = []
    getSelectedModelListAccountRef(tier).value = 0
  } finally {
    if (requestSeq === modelListAccountRequestSeq[tier]) {
      setModelListAccountLoading(tier, false)
    }
  }
}

async function loadOpenAIModelListCandidates() {
  await Promise.all([
    loadOpenAIModelListAccounts('free'),
    loadOpenAIModelListAccounts('paid'),
  ])
}

async function syncOpenAIModelList(tier: OpenAIModelListTier) {
  const selectedAccountId = getSelectedModelListAccountRef(tier).value
  if (!selectedAccountId) return

  setModelListSyncing(tier, true)
  try {
    const updated = await adminAPI.settings.syncOpenAIModelList({
      tier,
      account_id: selectedAccountId,
    })
    Object.assign(form.value, updated)
    updateOpenAIModelListText()
    appStore.showSuccess(t('admin.settings.openaiModelList.syncSuccess'))
  } catch (error: unknown) {
    appStore.showError(
      extractApiErrorMessage(error, t('admin.settings.openaiModelList.syncFailed')),
    )
  } finally {
    setModelListSyncing(tier, false)
  }
}


defineExpose({
  validateOpenAIModelLists,
})

watch(
  () => [form.value.openai_free_model_ids, form.value.openai_paid_model_ids],
  updateOpenAIModelListText,
  { immediate: true },
)

onMounted(() => {
  void loadOpenAIModelListCandidates()
})






const openAIUsageProbeMethodOptions = computed(() => [
  { value: 'responses', label: t('admin.settings.openaiUsageProbe.optionResponses') },
  { value: 'wham', label: t('admin.settings.openaiUsageProbe.optionWham') },
])

</script>
