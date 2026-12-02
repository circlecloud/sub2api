<template>
  <component
    :is="expandableHistory.length ? 'button' : 'div'"
    :type="expandableHistory.length ? 'button' : undefined"
    v-if="currentEstimate || latestHistory"
    :data-testid="currentEstimate ? currentTestId : 'prediction-history-latest'"
    :data-source="currentEstimate?.kind"
    :title="currentEstimate ? predictionTitle(currentEstimate.kind) : latestHistory ? historyTitle(latestHistory) : undefined"
    :aria-expanded="expandableHistory.length ? historyExpanded : undefined"
    :aria-controls="expandableHistory.length ? historyId : undefined"
    @click="expandableHistory.length && (historyExpanded = !historyExpanded)"
    class="flex flex-nowrap items-center gap-1.5 rounded whitespace-nowrap text-left text-[9px] text-gray-500 dark:text-gray-400"
    :class="{ '!gap-1 w-max': sourceLabel }"
  >
    <span
      v-if="sourceLabel"
      data-testid="usage-stats-source"
      :title="sourceLabel"
      :class="[tagClass, 'w-[44px] truncate text-center']"
    >{{ sourceLabel }}</span>
    <span v-if="currentEstimate" :class="tagsClass" data-testid="prediction-tags">
      <span v-for="tag in predictionTags(currentEstimate)" :key="tag.key" :class="tagClass" :title="tag.title">{{ tag.text }}</span>
    </span>
    <template v-else-if="latestHistory">
      <span v-if="latestHistory.snapshot" :class="tagsClass" data-testid="prediction-tags">
        <span v-for="tag in predictionTags(latestHistory.snapshot)" :key="tag.key" :class="tagClass">{{ tag.text }}</span>
      </span>
      <span v-else>{{ historyStatsLabel(latestHistory) }}</span>
      <time
        data-testid="prediction-history-status"
        class="shrink-0 rounded px-1.5 py-0.5 tabular-nums"
        :class="latestHistory.max_used_percent >= 100 ? 'bg-emerald-50 text-emerald-600 dark:bg-emerald-900/30 dark:text-emerald-400' : 'bg-gray-100 text-gray-500 dark:bg-gray-800 dark:text-gray-400'"
        :datetime="latestHistory.ended_at"
      >{{ resetTime(latestHistory.ended_at) }}</time>
    </template>
    <span v-if="expandableHistory.length" aria-hidden="true">{{ historyExpanded ? '▾' : '▸' }}</span>
  </component>
  <div
    v-if="historyExpanded && expandableHistory.length"
    :id="historyId"
    :data-testid="historyTestId"
    :aria-label="t('admin.accounts.usageWindow.predictionHistory')"
    role="region"
    tabindex="0"
    class="max-h-[calc(3lh+1.25rem)] w-max min-w-full snap-y snap-mandatory space-y-1 overflow-y-auto text-[9px] text-gray-500 dark:text-gray-400 focus:outline-none focus-visible:outline focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-primary-500"
  >
    <div v-for="entry in expandableHistory" :key="entry.cycle_id" data-testid="prediction-history-entry" :title="historyTitle(entry)" class="flex snap-start snap-always flex-nowrap items-center gap-1.5 whitespace-nowrap">
      <div v-if="entry.snapshot" :class="tagsClass" data-testid="prediction-tags">
        <span v-for="tag in predictionTags(entry.snapshot)" :key="tag.key" :class="tagClass">{{ tag.text }}</span>
      </div>
      <span v-else>{{ historyStatsLabel(entry) }}</span>
      <time
        data-testid="prediction-history-status"
        class="shrink-0 rounded px-1.5 py-0.5 tabular-nums"
        :class="entry.max_used_percent >= 100 ? 'bg-emerald-50 text-emerald-600 dark:bg-emerald-900/30 dark:text-emerald-400' : 'bg-gray-100 text-gray-500 dark:bg-gray-800 dark:text-gray-400'"
        :datetime="entry.ended_at"
      >{{ resetTime(entry.ended_at) }}</time>
    </div>
  </div>
  <slot v-if="!currentEstimate && !latestHistory" name="empty" />
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import type { QuotaPredictionReset, QuotaPredictionSnapshot, UsageProgress, WindowStats } from '@/types'
import { formatCompactNumber } from '@/utils/format'

const props = withDefaults(defineProps<{
  progress?: Pick<UsageProgress, 'utilization' | 'resets_at' | 'window_minutes' | 'utilization_sampled_at' | 'window_stats' | 'prediction'> | null
  fallbackWindowMinutes: number
  usageUpdatedAt?: string | null
  enabled?: boolean
  estimateEnabled?: boolean
  /** Bucket history may retain an older actual after a failed statistics refresh. */
  respectHistoryStatsStale?: boolean
  /** A finite age requires an explicit, real utilization/reset sample. */
  sampleMaxAgeMs?: number
  resetKey: unknown
  historyId: string
  currentTestId?: string
  historyTestId?: string
  sourceLabel?: string
}>(), {
  enabled: true,
  estimateEnabled: true,
  respectHistoryStatsStale: false,
  currentTestId: 'seven-day-prediction',
  historyTestId: 'seven-day-prediction-history'
})

const { t } = useI18n()
const now = ref(Date.now())
const historyExpanded = ref(false)
watch(() => props.resetKey, () => { historyExpanded.value = false }, { flush: 'sync' })

const isPredictionNumber = (value: unknown): value is number => (
  typeof value === 'number' && Number.isFinite(value) && value >= 0
)
type CapacityEstimate = Partial<WindowStats> & { kind: QuotaPredictionSnapshot['kind'] }

const estimateMetric = (value: unknown, percent: number, count = false): number | undefined => {
  if (!isPredictionNumber(value)) return undefined
  const estimate = value / percent * 100
  return Number.isFinite(estimate) && (!count || estimate <= Number.MAX_SAFE_INTEGER) ? estimate : undefined
}
const predictionTitle = (kind: QuotaPredictionSnapshot['kind']) => t(
  kind === 'actual' ? 'admin.accounts.usageWindow.predictionActual' : 'admin.accounts.usageWindow.predictionEstimate'
)
const tagsClass = 'flex shrink-0 items-center gap-1.5 tabular-nums'
const tagClass = 'shrink-0 rounded bg-gray-100 px-1.5 py-0.5 dark:bg-gray-800'
const formatRequests = (requests: number): string => {
  if (requests < 1_000) return Math.round(requests).toString()
  // 千次请求保留一位小数并截断，避免高估预测额度。
  if (requests < 1_000_000) return `${(Math.trunc(requests / 100) / 10).toFixed(1)}k`
  return formatCompactNumber(requests, { allowBillions: false })
}
const predictionTags = (snapshot: CapacityEstimate) => [
  ...(isPredictionNumber(snapshot.requests)
    ? [{ key: 'requests', text: `${formatRequests(snapshot.requests)} req`, title: undefined }] : []),
  ...(isPredictionNumber(snapshot.tokens)
    ? [{ key: 'tokens', text: formatCompactNumber(snapshot.tokens), title: undefined }] : []),
  ...(isPredictionNumber(snapshot.cost)
    ? [{ key: 'account', text: `A $${snapshot.cost.toFixed(2)}`, title: `${predictionTitle(snapshot.kind)} ${t('admin.accounts.usageWindow.predictionAccountCost')}` }] : []),
  ...(isPredictionNumber(snapshot.user_cost)
    ? [{ key: 'user', text: `U $${snapshot.user_cost.toFixed(2)}`, title: `${predictionTitle(snapshot.kind)} ${t('admin.accounts.usageWindow.predictionUserCost')}` }]
    : [])
]

const currentEstimate = computed(() => {
  if (!props.enabled || !props.estimateEnabled) return null
  const progress = props.progress
  const minutes = progress?.window_minutes === undefined ? props.fallbackWindowMinutes : progress.window_minutes
  if (!progress?.window_stats || !Number.isSafeInteger(minutes) || minutes <= 0 ||
    !Number.isSafeInteger(minutes * 60000) || !isPredictionNumber(progress.utilization) || progress.utilization <= 0) return null
  const end = Date.parse(progress.resets_at ?? '')
  const start = end - minutes * 60000
  const at = Math.max(now.value, Date.now())
  const updated = Date.parse(props.usageUpdatedAt ?? '')
  if (!Number.isFinite(end) || start > at || at >= end ||
    (Number.isFinite(updated) && (updated < start || updated >= end))) return null

  if (props.sampleMaxAgeMs !== undefined) {
    const sampled = Date.parse(progress.utilization_sampled_at ?? '')
    if (!Number.isFinite(sampled) || sampled < start || sampled >= end || sampled > at || at - sampled > props.sampleMaxAgeMs) return null
  }

  // Capacity is estimated directly from cumulative statistics in this window.
  const stats = progress.window_stats
  const snapshot: CapacityEstimate = {
    kind: 'estimate',
    requests: estimateMetric(stats.requests, progress.utilization, true),
    tokens: estimateMetric(stats.tokens, progress.utilization, true),
    cost: estimateMetric(stats.cost, progress.utilization),
    user_cost: estimateMetric(stats.user_cost, progress.utilization)
  }
  return predictionTags(snapshot).length ? snapshot : null
})

const validHistorySnapshot = (entry: QuotaPredictionReset) => {
  const snapshot = entry.snapshot
  return !entry.stats_unavailable && (!props.respectHistoryStatsStale || !entry.stats_stale) &&
    !!snapshot && snapshot.kind === 'actual' &&
    isPredictionNumber(snapshot.used_percent) &&
    isPredictionNumber(snapshot.requests) && snapshot.requests <= Number.MAX_SAFE_INTEGER &&
    isPredictionNumber(snapshot.tokens) && snapshot.tokens <= Number.MAX_SAFE_INTEGER &&
    isPredictionNumber(snapshot.cost)
}
const history = computed(() => {
  if (!props.enabled) return []
  const entries = props.progress?.prediction?.recent_resets
  if (!Array.isArray(entries)) return []
  return entries.filter(entry => {
    const start = Date.parse(entry.cycle_start)
    const ended = Date.parse(entry.ended_at)
    const reset = Date.parse(entry.reset_at)
    return !!entry.cycle_id && Number.isFinite(start) && Number.isFinite(ended) &&
      Number.isFinite(reset) && start < ended && start < reset && ended <= reset
  }).sort((a, b) => Date.parse(b.ended_at) - Date.parse(a.ended_at)).slice(0, 10)
    .map(entry => ({ ...entry, snapshot: validHistorySnapshot(entry) ? entry.snapshot : null }))
})
const historyStatsLabel = (entry: QuotaPredictionReset) => t(
  props.respectHistoryStatsStale && entry.stats_stale && !entry.stats_unavailable
    ? 'admin.accounts.usageWindow.predictionStatsStale' : 'admin.accounts.usageWindow.predictionStatsUnavailable'
)
const latestHistory = computed(() => history.value[0])
const expandableHistory = computed(() => currentEstimate.value ? history.value : history.value.slice(1))
const historyTitle = (entry: QuotaPredictionReset) => {
  const reasons = { natural: 'predictionEndNatural', external: 'predictionEndExternal', manual: 'predictionEndManual' } as const
  return [
    `${t('admin.accounts.usageWindow.predictionCycleStart')}: ${new Date(entry.cycle_start).toLocaleString()}`,
    `${t('admin.accounts.usageWindow.predictionCycleEnd')}: ${new Date(entry.ended_at).toLocaleString()}`,
    `${t('admin.accounts.usageWindow.predictionCycleType')}: ${t(`admin.accounts.usageWindow.${reasons[entry.end_reason]}`)}`
  ].join('\n')
}
const resetTime = (time: string) => {
  const date = new Date(time)
  return `${String(date.getMonth() + 1).padStart(2, '0')}/${String(date.getDate()).padStart(2, '0')}`
}

const MAX_TIMEOUT_MS = 2 ** 31 - 1
let expiryTimer: ReturnType<typeof setTimeout> | null = null
const clearExpiry = () => {
  if (expiryTimer !== null) clearTimeout(expiryTimer)
  expiryTimer = null
}
// Absolute deadlines use safe chunks: monthly windows exceed setTimeout's limit.
const scheduleExpiry = (deadline: number) => {
  now.value = Date.now()
  const remaining = deadline - now.value
  if (remaining <= 0) return
  expiryTimer = setTimeout(() => {
    expiryTimer = null
    scheduleExpiry(deadline)
  }, Math.min(remaining, MAX_TIMEOUT_MS))
}
watch(
  [() => props.progress, () => props.progress?.resets_at, () => props.progress?.utilization_sampled_at,
    () => props.enabled, () => props.estimateEnabled, () => props.resetKey],
  () => {
    clearExpiry()
    now.value = Date.now()
    if (!props.enabled || !props.estimateEnabled) return
    let deadline = Date.parse(props.progress?.resets_at ?? '')
    if (props.sampleMaxAgeMs !== undefined) {
      const sampled = Date.parse(props.progress?.utilization_sampled_at ?? '')
      // The sample is valid through the five-minute boundary, as on the server.
      deadline = Math.min(deadline, sampled + props.sampleMaxAgeMs + 1)
    }
    if (Number.isFinite(deadline)) scheduleExpiry(deadline)
  },
  { immediate: true }
)
onBeforeUnmount(clearExpiry)
</script>
