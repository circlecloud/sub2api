<template>
  <div class="distribution-card card min-w-0 p-4">
    <div class="distribution-header mb-4 grid items-center gap-2">
      <div class="contents">
        <h3 class="distribution-title whitespace-nowrap text-sm font-semibold text-gray-900 dark:text-white">
          {{ t('admin.dashboard.groupDistribution') }}
        </h3>
        <div
          v-if="showSourceToggle"
          class="distribution-toggle distribution-source inline-flex rounded-lg border border-gray-200 bg-gray-50 p-0.5 dark:border-dark-700 dark:bg-dark-800"
        >
          <button
            type="button"
            class="rounded-md px-2.5 py-1 text-xs font-medium transition-colors"
            :class="source === 'request'
              ? 'bg-white text-gray-900 shadow-sm dark:bg-dark-700 dark:text-white'
              : 'text-gray-500 hover:text-gray-700 dark:text-gray-400 dark:hover:text-gray-200'"
            :aria-pressed="source === 'request'"
            @click="emit('update:source', 'request')"
          >
            {{ t('admin.dashboard.requestGroup') }}
          </button>
          <button
            type="button"
            class="rounded-md px-2.5 py-1 text-xs font-medium transition-colors"
            :class="source === 'billing'
              ? 'bg-white text-gray-900 shadow-sm dark:bg-dark-700 dark:text-white'
              : 'text-gray-500 hover:text-gray-700 dark:text-gray-400 dark:hover:text-gray-200'"
            :aria-pressed="source === 'billing'"
            @click="emit('update:source', 'billing')"
          >
            {{ t('admin.dashboard.billingGroup') }}
          </button>
        </div>
      </div>
      <div
        v-if="showMetricToggle"
        class="distribution-toggle distribution-metric inline-flex rounded-lg border border-gray-200 bg-gray-50 p-0.5 dark:border-dark-700 dark:bg-dark-800"
      >
        <button
          type="button"
          class="rounded-md px-2.5 py-1 text-xs font-medium transition-colors"
          :class="metric === 'tokens'
            ? 'bg-white text-gray-900 shadow-sm dark:bg-dark-700 dark:text-white'
            : 'text-gray-500 hover:text-gray-700 dark:text-gray-400 dark:hover:text-gray-200'"
          @click="emit('update:metric', 'tokens')"
        >
          {{ t('admin.dashboard.metricTokens') }}
        </button>
        <button
          type="button"
          class="rounded-md px-2.5 py-1 text-xs font-medium transition-colors"
          :class="metric === 'requests'
            ? 'bg-white text-gray-900 shadow-sm dark:bg-dark-700 dark:text-white'
            : 'text-gray-500 hover:text-gray-700 dark:text-gray-400 dark:hover:text-gray-200'"
          @click="emit('update:metric', 'requests')"
        >
          {{ t('admin.dashboard.metricRequests') }}
        </button>
        <button
          type="button"
          class="rounded-md px-2.5 py-1 text-xs font-medium transition-colors"
          :class="metric === 'actual_cost'
            ? 'bg-white text-gray-900 shadow-sm dark:bg-dark-700 dark:text-white'
            : 'text-gray-500 hover:text-gray-700 dark:text-gray-400 dark:hover:text-gray-200'"
          @click="emit('update:metric', 'actual_cost')"
        >
          {{ t('admin.dashboard.metricActualCost') }}
        </button>
      </div>
    </div>
    <div v-if="loading" class="flex h-48 items-center justify-center">
      <LoadingSpinner />
    </div>
    <div v-else-if="displayGroupStats.length > 0 && chartData" class="flex flex-col items-center gap-4 sm:flex-row sm:gap-6">
      <div class="h-48 w-48 shrink-0">
        <Doughnut :data="chartData" :options="doughnutOptions" />
      </div>
      <div class="max-h-48 w-full min-w-0 flex-1 overflow-auto">
        <table class="distribution-table w-max table-auto border-collapse whitespace-nowrap text-xs [&>thead>tr>th]:min-w-16 [&>thead>tr>th:not(:first-child)]:pl-4 [&>tbody>tr>td:not(:first-child)]:pl-4">
          <thead>
            <tr class="text-gray-500 dark:text-gray-400">
              <th class="pb-2 text-left">{{ t('admin.dashboard.group') }}</th>
              <th class="pb-2 text-right">{{ t('admin.dashboard.requests') }}</th>
              <th class="pb-2 text-right">{{ t('admin.dashboard.tokens') }}</th>
              <th class="pb-2 text-right">{{ t('admin.dashboard.actual') }}</th>
              <th v-if="showAccountCost" class="pb-2 text-right">{{ t('admin.dashboard.accountCost') }}</th>
              <th class="pb-2 text-right">{{ t('admin.dashboard.standard') }}</th>
            </tr>
          </thead>
          <tbody>
            <template v-for="group in displayGroupStats" :key="group.group_id">
              <tr
                class="border-t border-gray-100 transition-colors dark:border-dark-700"
                :class="canExpandGroup(group.group_id) ? 'cursor-pointer hover:bg-gray-50 dark:hover:bg-dark-700/40' : ''"
                @click="canExpandGroup(group.group_id) && toggleBreakdown('group', group.group_id)"
              >
                <td
                  class="whitespace-nowrap py-1.5 font-medium"
                  :class="canExpandGroup(group.group_id) ? 'text-blue-600 hover:text-blue-800 dark:text-blue-400 dark:hover:text-blue-300' : 'text-gray-900 dark:text-white'"
                  :title="groupName(group)"
                >
                  <span class="inline-flex items-center gap-1">
                    <svg v-if="canExpandGroup(group.group_id) && expandedKey === `group-${group.group_id}`" class="h-3 w-3 shrink-0" fill="none" stroke="currentColor" viewBox="0 0 24 24"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M19 9l-7 7-7-7"/></svg>
                    <svg v-else-if="canExpandGroup(group.group_id)" class="h-3 w-3 shrink-0" fill="none" stroke="currentColor" viewBox="0 0 24 24"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M9 5l7 7-7 7"/></svg>
                    {{ groupName(group) }}
                  </span>
                </td>
                <td class="whitespace-nowrap py-1.5 text-right text-gray-600 dark:text-gray-400">
                  {{ formatNumber(group.requests) }}
                </td>
                <td class="whitespace-nowrap py-1.5 text-right text-gray-600 dark:text-gray-400">
                  {{ formatTokens(group.total_tokens) }}
                </td>
                <td class="whitespace-nowrap py-1.5 text-right text-green-600 dark:text-green-400">
                  ${{ formatGroupCost(group.actual_cost) }}
                </td>
                <td v-if="showAccountCost" class="whitespace-nowrap py-1.5 text-right text-orange-500 dark:text-orange-400">
                  ${{ formatGroupCost(group.account_cost) }}
                </td>
                <td class="whitespace-nowrap py-1.5 text-right text-gray-400 dark:text-gray-500">
                  ${{ formatGroupCost(group.cost) }}
                </td>
              </tr>
              <!-- User breakdown sub-rows -->
              <tr v-if="expandedKey === `group-${group.group_id}` && (breakdownMode === 'users' || breakdownLoading || apiKeyBreakdownTruncated || !sortedAPIKeyBreakdownItems.length)">
                <td :colspan="distributionColspan" class="p-0">
                  <UserBreakdownSubTable
                    v-if="breakdownMode === 'users'"
                    :items="breakdownItems"
                    :loading="breakdownLoading"
                    :show-account-cost="showAccountCost"
                  />
                  <div v-else class="api-key-breakdown bg-gray-50/50 dark:bg-dark-700/30">
                    <div v-if="breakdownLoading" class="flex items-center justify-center py-3">
                      <LoadingSpinner />
                    </div>
                    <template v-else>
                      <p v-if="apiKeyBreakdownTruncated" class="px-3 pt-2 text-xs text-amber-600 dark:text-amber-400">
                        {{ t('usage.apiKeyBreakdownTruncated') }}
                      </p>
                      <p v-if="!sortedAPIKeyBreakdownItems.length" class="py-2 text-center text-xs text-gray-400">{{ t('admin.dashboard.noDataAvailable') }}</p>
                    </template>
                  </div>
                </td>
              </tr>
              <!-- Share the parent table's columns so long names and values stay aligned. -->
              <template v-if="expandedKey === `group-${group.group_id}` && breakdownMode === 'api_keys' && !breakdownLoading">
                <tr v-for="item in sortedAPIKeyBreakdownItems" :key="item.api_key_id" class="api-key-breakdown-row border-t border-gray-100/50 bg-gray-50/50 dark:border-dark-700/50 dark:bg-dark-700/30">
                  <td class="whitespace-nowrap py-1 pl-6 text-gray-600 dark:text-gray-300" :title="item.api_key_name">{{ item.api_key_name }}</td>
                  <td class="py-1 text-right" :class="metricHighlightClass('requests')">{{ formatNumber(item.requests) }}</td>
                  <td class="py-1 text-right" :class="metricHighlightClass('tokens')">{{ formatTokens(item.total_tokens) }}</td>
                  <td class="py-1 text-right" :class="metricHighlightClass('actual_cost')">${{ formatCost(item.actual_cost) }}</td>
                  <td v-if="showAccountCost" class="py-1"></td>
                  <td class="py-1 text-right text-gray-400 dark:text-gray-500">${{ formatCost(item.cost) }}</td>
                </tr>
              </template>
            </template>
          </tbody>
        </table>
      </div>
    </div>
    <div
      v-else
      class="flex h-48 items-center justify-center text-sm text-gray-500 dark:text-gray-400"
    >
      {{ t('admin.dashboard.noDataAvailable') }}
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { Chart as ChartJS, ArcElement, Tooltip, Legend } from 'chart.js'
import { Doughnut } from 'vue-chartjs'
import LoadingSpinner from '@/components/common/LoadingSpinner.vue'
import UserBreakdownSubTable from './UserBreakdownSubTable.vue'
import type { GroupStat, UserBreakdownItem, UserUsageAPIKeyRow, UsageDashboardMetric, UsageGroupSource } from '@/types'
import { getUserBreakdown } from '@/api/admin/dashboard'
import { getSummaryAPIKeys } from '@/api/usage'

ChartJS.register(ArcElement, Tooltip, Legend)

const { t } = useI18n()

type DistributionMetric = UsageDashboardMetric
type BreakdownMode = 'users' | 'api_keys'

const props = withDefaults(defineProps<{
  groupStats: GroupStat[]
  loading?: boolean
  metric?: DistributionMetric
  source?: UsageGroupSource
  showSourceToggle?: boolean
  showMetricToggle?: boolean
  enableBreakdown?: boolean
  showAccountCost?: boolean
  compactZeroGroupCost?: boolean
  startDate?: string
  endDate?: string
  granularity?: 'day' | 'hour'
  filters?: Record<string, any>
  breakdownMode?: BreakdownMode
}>(), {
  loading: false,
  metric: 'tokens',
  source: 'request',
  showSourceToggle: false,
  showMetricToggle: false,
  enableBreakdown: true,
  showAccountCost: true,
  granularity: 'day',
  breakdownMode: 'users',
})

const emit = defineEmits<{
  'update:metric': [value: DistributionMetric]
  'update:source': [value: UsageGroupSource]
}>()

const expandedKey = ref<string | null>(null)
const breakdownItems = ref<UserBreakdownItem[]>([])
const apiKeyBreakdownItems = ref<UserUsageAPIKeyRow[]>([])
const apiKeyBreakdownTruncated = ref(false)
const breakdownLoading = ref(false)
let breakdownRequestSeq = 0
const showAccountCost = computed(() => props.showAccountCost)
const breakdownMode = computed(() => props.breakdownMode)
const sortedAPIKeyBreakdownItems = computed(() => [...apiKeyBreakdownItems.value].sort((a, b) => getMetricValue(b) - getMetricValue(a)))
const distributionColspan = computed(() => showAccountCost.value ? 6 : 5)

const canExpandGroup = (groupId: number) => props.enableBreakdown && groupId >= 0 && (props.showSourceToggle || props.breakdownMode === 'api_keys' || groupId > 0)
const groupName = (group: GroupStat) => group.group_name || (group.group_id === 0 ? t('admin.dashboard.noGroup') : `#${group.group_id}`)

const metricHighlightClass = (value: DistributionMetric) => props.metric === value
  ? 'font-semibold text-primary-600 dark:text-primary-400'
  : 'text-gray-600 dark:text-gray-400'

const resetBreakdown = () => {
  breakdownRequestSeq += 1
  expandedKey.value = null
  breakdownItems.value = []
  apiKeyBreakdownItems.value = []
  apiKeyBreakdownTruncated.value = false
  breakdownLoading.value = false
}

const toggleBreakdown = async (type: string, id: number | string) => {
  const key = `${type}-${id}`
  if (expandedKey.value === key) {
    resetBreakdown()
    return
  }

  const requestSeq = ++breakdownRequestSeq
  expandedKey.value = key
  breakdownLoading.value = true
  breakdownItems.value = []
  apiKeyBreakdownItems.value = []
  apiKeyBreakdownTruncated.value = false
  const groupParams = props.showSourceToggle
    ? { group_source: props.source, group_dimension_id: Number(id) }
    : { group_source: props.source, group_id: Number(id) }
  try {
    if (props.breakdownMode === 'api_keys') {
      const res = await getSummaryAPIKeys({
        ...props.filters,
        start_date: props.startDate,
        end_date: props.endDate,
        granularity: props.granularity,
        ...groupParams,
      })
      if (requestSeq !== breakdownRequestSeq || expandedKey.value !== key) return
      apiKeyBreakdownItems.value = res.items || []
      apiKeyBreakdownTruncated.value = res.truncated
    } else {
      const res = await getUserBreakdown({
        ...props.filters,
        start_date: props.startDate,
        end_date: props.endDate,
        ...groupParams,
      })
      if (requestSeq !== breakdownRequestSeq || expandedKey.value !== key) return
      breakdownItems.value = res.users || []
    }
  } catch {
    if (requestSeq !== breakdownRequestSeq || expandedKey.value !== key) return
    breakdownItems.value = []
    apiKeyBreakdownItems.value = []
  } finally {
    if (requestSeq === breakdownRequestSeq && expandedKey.value === key) {
      breakdownLoading.value = false
    }
  }
}

watch(
  () => [props.startDate, props.endDate, props.granularity, props.breakdownMode, props.source, JSON.stringify(props.filters || {})],
  resetBreakdown,
)

const chartColors = [
  '#3b82f6',
  '#10b981',
  '#f59e0b',
  '#ef4444',
  '#8b5cf6',
  '#ec4899',
  '#14b8a6',
  '#f97316',
  '#6366f1',
  '#84cc16'
]

const toFiniteNumber = (value: unknown): number => {
  return typeof value === 'number' && Number.isFinite(value) ? value : 0
}

const getMetricValue = (group: Pick<GroupStat, 'requests' | 'total_tokens' | 'actual_cost'>): number => {
  if (props.metric === 'actual_cost') return toFiniteNumber(group.actual_cost)
  if (props.metric === 'requests') return toFiniteNumber(group.requests)
  return toFiniteNumber(group.total_tokens)
}

const displayGroupStats = computed(() => {
  if (!props.groupStats?.length) return []

  return [...props.groupStats].sort((a, b) => getMetricValue(b) - getMetricValue(a))
})

const chartData = computed(() => {
  if (!props.groupStats?.length) return null

  return {
    labels: displayGroupStats.value.map(groupName),
    datasets: [
      {
        data: displayGroupStats.value.map((g) => getMetricValue(g)),
        backgroundColor: chartColors.slice(0, displayGroupStats.value.length),
        borderWidth: 0
      }
    ]
  }
})

const doughnutOptions = computed(() => ({
  responsive: true,
  maintainAspectRatio: false,
  plugins: {
    legend: {
      display: false
    },
    tooltip: {
      callbacks: {
        label: (context: any) => {
          const value = toFiniteNumber(context.raw)
          const total = context.dataset.data.reduce((a: number, b: unknown) => a + toFiniteNumber(b), 0)
          const percentage = total > 0 ? ((value / total) * 100).toFixed(1) : '0.0'
          const formattedValue = props.metric === 'actual_cost'
            ? `$${formatCost(value)}`
            : props.metric === 'requests'
              ? formatNumber(value)
              : formatTokens(value)
          return `${context.label}: ${formattedValue} (${percentage}%)`
        }
      }
    }
  }
}))

const formatTokens = (value: unknown): string => {
  const normalized = toFiniteNumber(value)
  if (normalized >= 1_000_000_000) {
    return `${(normalized / 1_000_000_000).toFixed(2)}B`
  } else if (normalized >= 1_000_000) {
    return `${(normalized / 1_000_000).toFixed(2)}M`
  } else if (normalized >= 1_000) {
    return `${(normalized / 1_000).toFixed(2)}K`
  }
  return normalized.toLocaleString()
}

const formatNumber = (value: unknown): string => {
  return toFiniteNumber(value).toLocaleString()
}

// Only the opted-in group summary rows use two decimals for zero cost.
const formatGroupCost = (value: unknown): string => {
  return props.compactZeroGroupCost && value === 0 ? '0.00' : formatCost(value)
}

const formatCost = (value: unknown): string => {
  const normalized = toFiniteNumber(value)
  if (normalized >= 1000) {
    return (normalized / 1000).toFixed(2) + 'K'
  } else if (normalized >= 1) {
    return normalized.toFixed(2)
  } else if (normalized >= 0.01) {
    return normalized.toFixed(3)
  }
  return normalized.toFixed(4)
}
</script>

<style scoped>
.distribution-card {
  container-type: inline-size;
}

.distribution-header {
  grid-template-columns: max-content minmax(0, 1fr);
}

.distribution-source {
  grid-column: 2;
  grid-row: 1;
  justify-self: end;
  flex-wrap: wrap;
  justify-content: flex-end;
}

.distribution-source > button {
  white-space: nowrap;
}

.distribution-metric {
  grid-column: 1 / -1;
  grid-row: 2;
  justify-self: end;
}

.distribution-toggle {
  min-width: 0;
  max-width: 100%;
}

.distribution-toggle > button {
  min-width: 24px;
  overflow-wrap: anywhere;
}

@container (max-width: 360px) {
  .distribution-toggle > button {
    padding-inline: 6px;
    font-size: 11px;
  }
}

@container (max-width: 280px) {
  .distribution-header {
    column-gap: 4px;
  }

  .distribution-toggle > button {
    padding-inline: 3px;
  }
}
</style>
