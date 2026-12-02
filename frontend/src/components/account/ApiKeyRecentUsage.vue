<template>
  <div class="mb-0.5 overflow-x-auto text-[9px] text-gray-500 dark:text-gray-400" data-testid="apikey-recent-usage">
    <button
      type="button"
      data-testid="apikey-today-usage"
      class="flex items-center gap-1.5 whitespace-nowrap rounded hover:text-gray-700 focus:outline-none focus-visible:outline focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-primary-500 dark:hover:text-gray-200"
      :aria-expanded="expanded"
      :aria-controls="`apikey-recent-days-${accountId}`"
      @click.stop="toggle"
    >
      <template v-if="todayStatsLoading && !todayStats">
        <span class="sr-only">{{ t('common.loading') }}</span>
        <span class="h-3 w-10 animate-pulse rounded bg-gray-200 dark:bg-gray-700"></span>
        <span class="h-3 w-8 animate-pulse rounded bg-gray-200 dark:bg-gray-700"></span>
        <span class="h-3 w-12 animate-pulse rounded bg-gray-200 dark:bg-gray-700"></span>
      </template>
      <template v-else>
        <span class="rounded bg-gray-100 px-1.5 py-0.5 dark:bg-gray-800">{{ formatCompactNumber(todayStats?.requests ?? 0, { allowBillions: false }) }} req</span>
        <span class="rounded bg-gray-100 px-1.5 py-0.5 dark:bg-gray-800">{{ formatCompactNumber(todayStats?.tokens ?? 0) }}</span>
        <span class="rounded bg-gray-100 px-1.5 py-0.5 dark:bg-gray-800" :title="t('usage.accountBilled')">A ${{ (todayStats?.cost ?? 0).toFixed(2) }}</span>
        <span class="rounded bg-gray-100 px-1.5 py-0.5 dark:bg-gray-800" :title="t('usage.userBilled')">U ${{ (todayStats?.user_cost ?? 0).toFixed(2) }}</span>
      </template>
    </button>
    <div
      v-if="expanded"
      :id="`apikey-recent-days-${accountId}`"
      class="mt-1 grid max-h-[calc(3lh+1.25rem)] w-max min-w-full snap-y snap-mandatory gap-y-1 overflow-y-auto focus:outline-none focus-visible:outline focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-primary-500"
      :title="stats?.timezone"
      :aria-label="t('dashboard.recentUsage')"
      role="region"
      tabindex="0"
    >
      <div v-if="loading" role="status">{{ t('common.loading') }}</div>
      <div v-else-if="failed" role="alert">
        {{ t('admin.accounts.usageWindow.recentUsageLoadFailed') }}
        <button type="button" class="ml-1 text-blue-600 dark:text-blue-400" @click.stop="load">{{ t('admin.accounts.retry') }}</button>
      </div>
      <template v-else>
        <div v-for="row in rows" :key="row.date" class="flex snap-start snap-always items-center gap-1.5 whitespace-nowrap tabular-nums" data-testid="recent-usage-day">
          <span class="rounded bg-gray-100 px-1.5 py-0.5 dark:bg-gray-800">{{ formatCompactNumber(row.usage.requests, { allowBillions: false }) }} req</span>
          <span class="rounded bg-gray-100 px-1.5 py-0.5 dark:bg-gray-800">{{ formatCompactNumber(row.usage.tokens) }}</span>
          <span class="rounded bg-gray-100 px-1.5 py-0.5 dark:bg-gray-800" :title="t('usage.accountBilled')">A ${{ row.usage.actual_cost.toFixed(2) }}</span>
          <span class="rounded bg-gray-100 px-1.5 py-0.5 dark:bg-gray-800" :title="t('usage.userBilled')">U ${{ row.usage.user_cost.toFixed(2) }}</span>
          <time :datetime="row.date" class="shrink-0 rounded bg-gray-100 px-1.5 py-0.5 dark:bg-gray-800">{{ row.date.slice(5, 10).replace('-', '/') }}</time>
        </div>
      </template>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { adminAPI } from '@/api/admin'
import type { AccountUsageStatsResponse, WindowStats } from '@/types'
import { formatCompactNumber } from '@/utils/format'

const props = defineProps<{
  accountId: number
  refreshToken?: number
  todayStats?: WindowStats | null
  todayStatsLoading?: boolean
}>()
const { t } = useI18n()
const expanded = ref(false)
const loading = ref(false)
const failed = ref(false)
const stats = ref<AccountUsageStatsResponse | null>(null)
let generation = 0
const recentUsageDays = 10

const rows = computed(() => {
  if (!stats.value) return []
  const { start_date: start, end_date: end, history } = stats.value
  // Calendar arithmetic uses the server's date labels, independent of the browser timezone.
  if (start && end && /^\d{4}-\d{2}-\d{2}$/.test(start) && /^\d{4}-\d{2}-\d{2}$/.test(end)) {
    const dates: string[] = []
    // The inclusive end date is today in the server's reporting timezone.
    const date = new Date(`${end}T00:00:00Z`)
    date.setUTCDate(date.getUTCDate() - 1)
    for (let i = 0; i < recentUsageDays && Number.isFinite(date.getTime()); i++) {
      const label = date.toISOString().slice(0, 10)
      if (label < start) break
      dates.push(label)
      date.setUTCDate(date.getUTCDate() - 1)
    }
    return dates.map(date => ({
      date,
      usage: history.find(day => day.date === date) ?? { requests: 0, tokens: 0, actual_cost: 0, user_cost: 0 }
    }))
  }
  // Older servers may omit the range; use their timezone when available.
  const today = end && /^\d{4}-\d{2}-\d{2}$/.test(end) ? end : todayLabel(stats.value.timezone)
  return history.filter(day => day.date < today).sort((a, b) => b.date.localeCompare(a.date)).slice(0, recentUsageDays)
    .map(usage => ({ date: usage.date, usage }))
})

function todayLabel(timeZone?: string): string {
  const now = new Date()
  try {
    const parts = new Intl.DateTimeFormat('en-US', { timeZone, year: 'numeric', month: '2-digit', day: '2-digit' }).formatToParts(now)
    const part = (type: string) => parts.find(value => value.type === type)?.value
    return `${part('year')}-${part('month')}-${part('day')}`
  } catch {
    // Unrecognized legacy timezone: retain the browser's local calendar, not UTC.
    return `${now.getFullYear()}-${String(now.getMonth() + 1).padStart(2, '0')}-${String(now.getDate()).padStart(2, '0')}`
  }
}

async function load() {
  if (loading.value || stats.value) return
  const requestGeneration = generation
  loading.value = true
  failed.value = false
  try {
    const result = await adminAPI.accounts.getStats(props.accountId, recentUsageDays + 1)
    if (requestGeneration === generation) stats.value = result
  } catch {
    if (requestGeneration === generation) failed.value = true
  } finally {
    if (requestGeneration === generation) loading.value = false
  }
}

function toggle() {
  expanded.value = !expanded.value
  if (expanded.value) void load()
}

function invalidate() {
  generation++
  stats.value = null
  failed.value = false
  loading.value = false
}
watch(() => props.accountId, () => {
  invalidate()
  expanded.value = false
}, { flush: 'sync' })
watch(() => props.refreshToken, () => {
  invalidate()
  if (expanded.value) void load()
})
onBeforeUnmount(() => { generation++ })
</script>
