<template>
  <div
    v-if="showEmptyStats || (windowStats && (windowStats.requests > 0 || windowStats.tokens > 0))"
    class="mb-0.5 flex items-center"
    :class="{ 'shrink-0 gap-1': sourceLabel }"
  >
    <span
      v-if="sourceLabel"
      data-testid="usage-stats-source"
      :title="sourceLabel"
      :class="[tagClass, 'w-[44px] shrink-0 truncate text-center text-[9px] text-gray-500 dark:text-gray-400']"
    >{{ sourceLabel }}</span>
    <div class="flex items-center gap-1.5 text-[9px] text-gray-500 dark:text-gray-400" :class="{ 'shrink-0 whitespace-nowrap': sourceLabel }">
      <span :class="tagClass">
        {{ formatRequests }} req
      </span>
      <span :class="tagClass">
        {{ formatTokens }}
      </span>
      <span :class="tagClass" :title="t('usage.accountBilled')">
        A ${{ formatAccountCost }}
      </span>
      <span
        v-if="showEmptyStats || windowStats?.user_cost != null"
        :class="tagClass"
        :title="t('usage.userBilled')"
      >
        U ${{ formatUserCost }}
      </span>
    </div>
  </div>
  <slot v-else name="empty" />
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import type { WindowStats } from '@/types'
import { formatCompactNumber } from '@/utils/format'

const props = withDefaults(defineProps<{
  windowStats?: WindowStats | null
  showEmptyStats?: boolean
  sourceLabel?: string
}>(), { showEmptyStats: false })
const { t } = useI18n()
const tagClass = 'rounded bg-gray-100 px-1.5 py-0.5 dark:bg-gray-800'

const formatRequests = computed(() => {
  if (!props.windowStats) return props.showEmptyStats ? '0' : ''
  return formatCompactNumber(props.windowStats.requests, { allowBillions: false })
})
const formatTokens = computed(() => {
  if (!props.windowStats) return props.showEmptyStats ? '0' : ''
  return formatCompactNumber(props.windowStats.tokens)
})
const formatAccountCost = computed(() => {
  if (!props.windowStats) return '0.00'
  return props.windowStats.cost.toFixed(2)
})
const formatUserCost = computed(() => {
  if (!props.windowStats || props.windowStats.user_cost == null) return '0.00'
  return props.windowStats.user_cost.toFixed(2)
})
</script>
