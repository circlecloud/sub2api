<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { adminAPI } from '@/api'
import type {
  OpenAIStreamRectifierAdaptiveStatus,
  OpenAIStreamRectifierModelAdaptiveStatus,
  OpenAIStreamRectifierRequestMetrics,
} from '@/api/admin/settings'
import { formatDateTime } from '../utils/opsFormatters'

interface Props {
  refreshToken: number
}

const props = defineProps<Props>()
const { t } = useI18n()

const loading = ref(false)
const errorMessage = ref('')
const adaptiveStatus = ref<OpenAIStreamRectifierAdaptiveStatus | null>(null)
const adaptiveModelStatuses = ref<OpenAIStreamRectifierModelAdaptiveStatus[]>([])
const adaptiveGlobalStatus = ref<OpenAIStreamRectifierModelAdaptiveStatus | null>(null)
const adaptiveModelStatusFallback = ref(false)

function formatSecondsArray(values: number[] | undefined): string {
  return Array.isArray(values) && values.length > 0 ? values.join(', ') : t('common.none')
}

function formatMS(value: number | undefined): string {
  return Number.isFinite(Number(value)) ? `${Math.round(Number(value))}ms` : '-'
}

function formatRate(value: number | undefined): string {
  return Number.isFinite(Number(value)) ? `${(Number(value) * 100).toFixed(1)}%` : '-'
}

function formatRetrySuccessRate(request: OpenAIStreamRectifierRequestMetrics | undefined): string {
  const retryRate = Number(request?.retry_rate)
  if (!Number.isFinite(retryRate) || retryRate <= 0) return '-'
  return formatRate(request?.retry_success_rate)
}

function formatNumber(value: number | undefined): string {
  return Number.isFinite(Number(value)) ? String(Number(value)) : '-'
}

function normalizeStatusKey(value: string | undefined): string {
  return String(value ?? '')
    .trim()
    .replace(/_([a-z])/g, (_, letter: string) => letter.toUpperCase())
}

function translateAdaptiveStatusValue(
  scope: 'statusSources' | 'statusReasons',
  value: string | undefined,
): string {
  const normalizedKey = normalizeStatusKey(value)
  if (!normalizedKey) return '-'
  const translationKey = `admin.settings.openaiRectifier.${scope}.${normalizedKey}`
  const translated = t(translationKey)
  return translated === translationKey ? String(value) : translated
}

function formatAdaptiveUpdatedAt(value: string | undefined): string {
  if (!value) return '-'
  const normalized = value.trim().replace('T', ' ')
  const match = normalized.match(/^(\d{4})-(\d{2})-(\d{2}) (\d{2}):(\d{2}):(\d{2})/)
  if (match) return `${match[1]}-${match[2]}-${match[3]} ${match[4]}:${match[5]}:${match[6]}`
  return formatDateTime(value) || '-'
}

function modelStatusToAdaptiveStatus(status: OpenAIStreamRectifierModelAdaptiveStatus): OpenAIStreamRectifierAdaptiveStatus {
  return {
    model: status.model,
    upstream_model: status.upstream_model,
    enabled: status.enabled,
    applied: status.applied,
    source: status.source,
    reason: status.reason,
    updated_at: status.updated_at,
    response_header_enabled: status.response_header_enabled,
    first_token_enabled: status.first_token_enabled,
    static_response_header_timeouts: status.static_response_header_timeouts,
    static_first_token_timeouts: status.static_first_token_timeouts,
    suggested_response_header_timeouts: status.suggested_response_header_timeouts,
    suggested_first_token_timeouts: status.suggested_first_token_timeouts,
    effective_response_header_timeouts: status.effective_response_header_timeouts,
    effective_first_token_timeouts: status.effective_first_token_timeouts,
    response_header: status.response_header,
    first_token: status.first_token,
    request: status.request,
  }
}

function adaptiveStatusToModelStatus(status: OpenAIStreamRectifierAdaptiveStatus): OpenAIStreamRectifierModelAdaptiveStatus {
  const model = status.upstream_model || status.model || 'all'
  return {
    model,
    upstream_model: model,
    enabled: status.enabled,
    applied: status.applied,
    source: status.source,
    reason: status.reason,
    updated_at: status.updated_at,
    response_header_enabled: status.response_header_enabled,
    first_token_enabled: status.first_token_enabled,
    static_response_header_timeouts: status.static_response_header_timeouts,
    static_first_token_timeouts: status.static_first_token_timeouts,
    suggested_response_header_timeouts: status.suggested_response_header_timeouts,
    suggested_first_token_timeouts: status.suggested_first_token_timeouts,
    effective_response_header_timeouts: status.effective_response_header_timeouts,
    effective_first_token_timeouts: status.effective_first_token_timeouts,
    response_header: status.response_header,
    first_token: status.first_token,
    request: status.request,
  }
}

async function loadData() {
  loading.value = true
  errorMessage.value = ''
  adaptiveModelStatusFallback.value = false
  try {
    const list = await adminAPI.settings.getOpenAIStreamRectifierAdaptiveModelStatuses()
    adaptiveModelStatuses.value = list.items ?? []
    adaptiveGlobalStatus.value = list.global ?? null
    adaptiveStatus.value = list.global ? modelStatusToAdaptiveStatus(list.global) : null
  } catch (error: any) {
    try {
      const status = await adminAPI.settings.getOpenAIStreamRectifierAdaptiveStatus()
      adaptiveStatus.value = status
      adaptiveGlobalStatus.value = adaptiveStatusToModelStatus(status)
      adaptiveModelStatuses.value = []
      adaptiveModelStatusFallback.value = true
    } catch (fallbackError: any) {
      console.error('[OpsOpenAIStreamRectifierCard] Failed to load data', fallbackError)
      adaptiveStatus.value = null
      adaptiveGlobalStatus.value = null
      adaptiveModelStatuses.value = []
      errorMessage.value = fallbackError?.response?.data?.detail || fallbackError?.message || error?.message || t('admin.ops.openaiStreamRectifier.loadFailed')
    }
  } finally {
    loading.value = false
  }
}

const adaptiveStatusSummary = computed(() => {
  const status = adaptiveGlobalStatus.value ?? (adaptiveStatus.value ? adaptiveStatusToModelStatus(adaptiveStatus.value) : null)
  return [
    { label: t('admin.settings.openaiRectifier.source'), value: translateAdaptiveStatusValue('statusSources', status?.source) },
    { label: t('admin.settings.openaiRectifier.reason'), value: translateAdaptiveStatusValue('statusReasons', status?.reason) },
    { label: t('admin.settings.openaiRectifier.applied'), value: status?.applied ? t('common.yes') : t('common.no') },
    { label: t('admin.settings.openaiRectifier.updatedAt'), value: formatAdaptiveUpdatedAt(status?.updated_at) },
  ]
})

const adaptiveTimeoutRows = computed(() => [
  {
    key: 'static',
    label: t('admin.settings.openaiRectifier.staticTimeouts'),
    responseHeader: adaptiveStatus.value?.static_response_header_timeouts,
    firstToken: adaptiveStatus.value?.static_first_token_timeouts,
  },
  {
    key: 'suggested',
    label: t('admin.settings.openaiRectifier.suggestedTimeouts'),
    responseHeader: adaptiveStatus.value?.suggested_response_header_timeouts,
    firstToken: adaptiveStatus.value?.suggested_first_token_timeouts,
  },
  {
    key: 'effective',
    label: t('admin.settings.openaiRectifier.effectiveTimeouts'),
    responseHeader: adaptiveStatus.value?.effective_response_header_timeouts,
    firstToken: adaptiveStatus.value?.effective_first_token_timeouts,
  },
])

const adaptivePhaseMetrics = computed(() => [
  { key: 'response_header', label: t('admin.settings.openaiRectifier.responseHeaderMetrics'), enabled: adaptiveStatus.value?.response_header_enabled, data: adaptiveStatus.value?.response_header },
  { key: 'first_token', label: t('admin.settings.openaiRectifier.firstTokenMetrics'), enabled: adaptiveStatus.value?.first_token_enabled, data: adaptiveStatus.value?.first_token },
].map((metric) => ({
  ...metric,
  items: [
    { label: t('admin.settings.openaiRectifier.metrics.p50'), value: formatMS(metric.data?.p50_ms) },
    { label: t('admin.settings.openaiRectifier.metrics.p90'), value: formatMS(metric.data?.p90_ms) },
    { label: t('admin.settings.openaiRectifier.metrics.p95'), value: formatMS(metric.data?.p95_ms) },
    { label: t('admin.settings.openaiRectifier.metrics.sampleCount'), value: formatNumber(metric.data?.sample_count) },
    { label: t('admin.settings.openaiRectifier.metrics.avg'), value: formatMS(metric.data?.avg_ms) },
    { label: t('admin.settings.openaiRectifier.metrics.timeoutRate'), value: formatRate(metric.data?.timeout_rate) },
  ],
})))

const adaptiveRequestMetrics = computed(() => {
  const request = adaptiveStatus.value?.request
  return [
    { label: t('admin.settings.openaiRectifier.metrics.retryRate'), value: formatRate(request?.retry_rate) },
    { label: t('admin.settings.openaiRectifier.metrics.retrySuccessRate'), value: formatRetrySuccessRate(request) },
    { label: t('admin.settings.openaiRectifier.metrics.exhaustedRate'), value: formatRate(request?.exhausted_rate) },
    { label: t('admin.settings.openaiRectifier.metrics.upstreamErrorRate'), value: formatRate(request?.upstream_error_rate) },
  ]
})

function adaptiveModelStatusClass(status: OpenAIStreamRectifierModelAdaptiveStatus): string {
  if (!status.enabled) return 'bg-gray-100 text-gray-700 dark:bg-dark-700 dark:text-gray-300'
  if (status.source === 'frozen') return 'bg-red-100 text-red-700 dark:bg-red-900/30 dark:text-red-300'
  if (status.source === 'probation') return 'bg-yellow-100 text-yellow-700 dark:bg-yellow-900/30 dark:text-yellow-300'
  if (status.applied) return 'bg-emerald-100 text-emerald-700 dark:bg-emerald-900/30 dark:text-emerald-300'
  if (status.reason === 'low_retry_success' || status.reason === 'high_error_rate') return 'bg-red-100 text-red-700 dark:bg-red-900/30 dark:text-red-300'
  if (status.reason === 'high_exhausted_rate') return 'bg-amber-100 text-amber-700 dark:bg-amber-900/30 dark:text-amber-300'
  return 'bg-sky-100 text-sky-700 dark:bg-sky-900/30 dark:text-sky-300'
}

function adaptiveModelStatusLabel(status: OpenAIStreamRectifierModelAdaptiveStatus): string {
  return translateAdaptiveStatusValue('statusSources', status.source)
}

watch(
  () => props.refreshToken,
  () => {
    void loadData()
  },
  { immediate: true },
)
</script>

<template>
  <section
    v-if="errorMessage || (!loading && adaptiveGlobalStatus?.enabled !== false)"
    class="card p-4 md:p-5"
  >
    <div class="mb-4 flex flex-wrap items-center justify-between gap-3">
      <div>
        <h3 class="text-sm font-bold text-gray-900 dark:text-white">
          {{ t('admin.ops.openaiStreamRectifier.title') }}
        </h3>
        <p class="mt-1 text-xs text-gray-500 dark:text-gray-400">
          {{ t('admin.ops.openaiStreamRectifier.description') }}
        </p>
      </div>
      <button
        class="flex items-center gap-1 rounded-lg bg-gray-100 px-2 py-1 text-[11px] font-semibold text-gray-700 transition-colors hover:bg-gray-200 disabled:cursor-not-allowed disabled:opacity-50 dark:bg-dark-700 dark:text-gray-300 dark:hover:bg-dark-600"
        :disabled="loading"
        :title="t('common.refresh')"
        @click="loadData"
      >
        <svg class="h-3 w-3" :class="{ 'animate-spin': loading }" fill="none" viewBox="0 0 24 24" stroke="currentColor">
          <path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M4 4v5h.582m15.356 2A8.001 8.001 0 004.582 9m0 0H9m11 11v-5h-.581m0 0a8.003 8.003 0 01-15.357-2m15.357 2H15" />
        </svg>
        {{ t('common.refresh') }}
      </button>
    </div>

    <div v-if="errorMessage" class="rounded-lg bg-red-50 px-3 py-2 text-xs text-red-600 dark:bg-red-900/20 dark:text-red-400">
      {{ errorMessage }}
    </div>
    <div v-else-if="loading && !adaptiveStatus" class="py-8 text-center text-sm text-gray-500 dark:text-gray-400">
      {{ t('admin.ops.loadingText') }}
    </div>
    <div v-else class="space-y-4">
      <p v-if="adaptiveModelStatusFallback" class="rounded-lg bg-amber-50 px-3 py-2 text-xs text-amber-700 dark:bg-amber-900/20 dark:text-amber-300">
        {{ t('admin.ops.openaiStreamRectifier.modelStatusFallback') }}
      </p>

      <div>
        <h4 class="mb-2 text-xs font-semibold uppercase tracking-wide text-gray-500 dark:text-gray-400">
          {{ t('admin.settings.openaiRectifier.globalOverview') }}
        </h4>
        <div class="grid grid-cols-2 gap-3 text-xs md:grid-cols-4">
          <div v-for="item in adaptiveStatusSummary" :key="item.label" class="rounded-xl bg-gray-50 p-3 dark:bg-dark-900">
          <div class="text-[11px] font-medium text-gray-500 dark:text-gray-400">{{ item.label }}</div>
            <div class="mt-1 font-mono text-sm font-semibold text-gray-900 dark:text-white">{{ item.value }}</div>
          </div>
        </div>
      </div>

      <div class="overflow-hidden rounded-xl border border-gray-200 dark:border-dark-700">
        <div class="border-b border-gray-200 bg-gray-50 px-3 py-2 text-[11px] font-bold uppercase tracking-wider text-gray-500 dark:border-dark-700 dark:bg-dark-900 dark:text-gray-400">
          {{ t('admin.settings.openaiRectifier.multiModelStatusTitle') }}
        </div>
        <div v-if="adaptiveModelStatuses.length === 0" class="p-4 text-sm text-gray-500 dark:text-gray-400" data-testid="ops-openai-stream-rectifier-model-empty">
          {{ t('admin.ops.openaiStreamRectifier.noModelStatus') }}
        </div>
        <div v-else class="max-h-[360px] overflow-auto">
          <table class="min-w-full text-left text-xs md:text-sm" data-testid="ops-openai-stream-rectifier-model-table">
            <thead class="sticky top-0 z-10 bg-white dark:bg-dark-800">
              <tr class="border-b border-gray-200 text-gray-500 dark:border-dark-700 dark:text-gray-400">
                <th class="whitespace-nowrap px-3 py-2 font-semibold">{{ t('admin.settings.openaiRectifier.upstreamModel') }}</th>
                <th class="whitespace-nowrap px-3 py-2 font-semibold">{{ t('admin.settings.openaiRectifier.source') }}</th>
                <th class="whitespace-nowrap px-3 py-2 font-semibold">{{ t('admin.settings.openaiRectifier.reason') }}</th>
                <th class="whitespace-nowrap px-3 py-2 font-semibold">{{ t('admin.settings.openaiRectifier.phase') }}</th>
                <th class="whitespace-nowrap px-3 py-2 font-semibold">{{ t('admin.settings.openaiRectifier.metrics.sampleCount') }}</th>
                <th class="whitespace-nowrap px-3 py-2 font-semibold">{{ t('admin.settings.openaiRectifier.metrics.p95') }}</th>
                <th class="whitespace-nowrap px-3 py-2 font-semibold">{{ t('admin.settings.openaiRectifier.metrics.retryRate') }}</th>
                <th class="whitespace-nowrap px-3 py-2 font-semibold">{{ t('admin.settings.openaiRectifier.metrics.retrySuccessRate') }}</th>
                <th class="whitespace-nowrap px-3 py-2 font-semibold">{{ t('admin.settings.openaiRectifier.effectiveTimeouts') }}</th>
              </tr>
            </thead>
            <tbody>
              <template
                v-for="status in adaptiveModelStatuses"
                :key="status.upstream_model || status.model"
              >
                <tr
                  class="border-b border-gray-100 text-gray-700 dark:border-dark-800 dark:text-gray-200"
                  data-testid="ops-openai-stream-rectifier-model-row"
                >
                  <td rowspan="2" class="whitespace-nowrap px-3 py-2 align-middle font-mono text-gray-900 dark:text-white">{{ status.upstream_model || status.model }}</td>
                  <td rowspan="2" class="whitespace-nowrap px-3 py-2 align-middle">
                    <span :class="['rounded-full px-2 py-0.5 text-xs font-medium', adaptiveModelStatusClass(status)]">
                      {{ adaptiveModelStatusLabel(status) }}
                    </span>
                  </td>
                  <td rowspan="2" class="whitespace-nowrap px-3 py-2 align-middle text-gray-600 dark:text-gray-300">{{ translateAdaptiveStatusValue('statusReasons', status.reason) }}</td>
                  <td class="whitespace-nowrap px-3 py-2 font-medium text-gray-700 dark:text-gray-200">{{ t('admin.settings.openaiRectifier.responseHeaderShort') }}</td>
                  <td class="whitespace-nowrap px-3 py-2 font-mono">{{ formatNumber(status.response_header?.sample_count) }}</td>
                  <td class="whitespace-nowrap px-3 py-2 font-mono">{{ formatMS(status.response_header?.p95_ms) }}</td>
                  <td class="whitespace-nowrap px-3 py-2 font-mono">{{ formatRate(status.response_header?.retry_rate) }}</td>
                  <td class="whitespace-nowrap px-3 py-2 font-mono">{{ formatRate(status.response_header?.retry_success_rate) }}</td>
                  <td class="whitespace-nowrap px-3 py-2 font-mono text-xs">{{ formatSecondsArray(status.effective_response_header_timeouts) }}</td>
                </tr>
                <tr
                  class="border-b border-gray-100 text-gray-700 dark:border-dark-800 dark:text-gray-200"
                  data-testid="ops-openai-stream-rectifier-model-row"
                >
                  <td class="whitespace-nowrap px-3 py-2 font-medium text-gray-700 dark:text-gray-200">{{ t('admin.settings.openaiRectifier.firstTokenShort') }}</td>
                  <td class="whitespace-nowrap px-3 py-2 font-mono">{{ formatNumber(status.first_token?.sample_count) }}</td>
                  <td class="whitespace-nowrap px-3 py-2 font-mono">{{ formatMS(status.first_token?.p95_ms) }}</td>
                  <td class="whitespace-nowrap px-3 py-2 font-mono">{{ formatRate(status.first_token?.retry_rate) }}</td>
                  <td class="whitespace-nowrap px-3 py-2 font-mono">{{ formatRate(status.first_token?.retry_success_rate) }}</td>
                  <td class="whitespace-nowrap px-3 py-2 font-mono text-xs">{{ formatSecondsArray(status.effective_first_token_timeouts) }}</td>
                </tr>
              </template>
            </tbody>
          </table>
        </div>
      </div>

      <div class="grid grid-cols-1 gap-4 lg:grid-cols-3">
        <div
          v-for="row in adaptiveTimeoutRows"
          :key="row.key"
          class="rounded-xl border border-gray-100 bg-white p-3 dark:border-dark-700 dark:bg-dark-800"
        >
          <h4 class="text-xs font-semibold uppercase tracking-wide text-gray-500 dark:text-gray-400">{{ row.label }}</h4>
          <dl class="mt-2 space-y-2 text-sm">
            <div class="flex justify-between gap-3">
              <dt class="text-gray-500 dark:text-gray-400">{{ t('admin.settings.openaiRectifier.responseHeaderShort') }}</dt>
              <dd class="font-mono text-gray-900 dark:text-white">{{ formatSecondsArray(row.responseHeader) }}</dd>
            </div>
            <div class="flex justify-between gap-3">
              <dt class="text-gray-500 dark:text-gray-400">{{ t('admin.settings.openaiRectifier.firstTokenShort') }}</dt>
              <dd class="font-mono text-gray-900 dark:text-white">{{ formatSecondsArray(row.firstToken) }}</dd>
            </div>
          </dl>
        </div>
      </div>

      <div
        class="grid grid-cols-1 gap-4 lg:grid-cols-2"
        data-testid="ops-openai-stream-rectifier-phase-metrics-grid"
      >
        <div
          v-for="metric in adaptivePhaseMetrics"
          :key="metric.key"
          class="rounded-xl border border-gray-100 bg-white p-3 dark:border-dark-700 dark:bg-dark-800"
        >
          <div class="flex items-center justify-between gap-2">
            <h4 class="text-sm font-semibold text-gray-900 dark:text-white">{{ metric.label }}</h4>
            <span class="rounded-full bg-gray-100 px-2 py-0.5 text-[11px] font-medium text-gray-600 dark:bg-dark-700 dark:text-gray-300">
              {{ metric.enabled ? t('common.enabled') : t('common.disabled') }}
            </span>
          </div>
          <div class="mt-3 grid grid-cols-2 gap-2 text-xs sm:grid-cols-3">
            <div v-for="item in metric.items" :key="item.label">
              <div class="text-gray-500 dark:text-gray-400">{{ item.label }}</div>
              <div class="font-mono text-gray-900 dark:text-white">{{ item.value }}</div>
            </div>
          </div>
        </div>
      </div>

      <div class="rounded-xl border border-gray-100 bg-white p-3 dark:border-dark-700 dark:bg-dark-800">
        <h4 class="text-sm font-semibold text-gray-900 dark:text-white">{{ t('admin.settings.openaiRectifier.requestMetrics') }}</h4>
        <div class="mt-3 grid grid-cols-2 gap-2 text-xs md:grid-cols-4">
          <div v-for="item in adaptiveRequestMetrics" :key="item.label">
            <div class="text-gray-500 dark:text-gray-400">{{ item.label }}</div>
            <div class="font-mono text-gray-900 dark:text-white">{{ item.value }}</div>
          </div>
        </div>
      </div>

    </div>
  </section>
</template>
