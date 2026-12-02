<template>
  <div>
    <div class="flex flex-col gap-0.5">
    <!-- 账号总并发独立首行 -->
    <div data-testid="account-concurrency-row" class="flex items-center justify-center gap-0.5">
      <CapacityBadge :color-class="concurrencyClass" :current="currentConcurrency" :max="account.concurrency">
        <svg class="h-2.5 w-2.5" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="2">
          <path stroke-linecap="round" stroke-linejoin="round" d="M3.75 6A2.25 2.25 0 016 3.75h2.25A2.25 2.25 0 0110.5 6v2.25a2.25 2.25 0 01-2.25 2.25H6a2.25 2.25 0 01-2.25-2.25V6zM3.75 15.75A2.25 2.25 0 016 13.5h2.25a2.25 2.25 0 012.25 2.25V18a2.25 2.25 0 01-2.25 2.25H6A2.25 2.25 0 013.75 18v-2.25zM13.5 6a2.25 2.25 0 012.25-2.25H18A2.25 2.25 0 0120.25 6v2.25A2.25 2.25 0 0118 10.5h-2.25a2.25 2.25 0 01-2.25-2.25V6zM13.5 15.75a2.25 2.25 0 012.25-2.25H18a2.25 2.25 0 012.25 2.25V18A2.25 2.25 0 0118 20.25h-2.25A2.25 2.25 0 0113.5 18v-2.25z" />
        </svg>
      </CapacityBadge>
      <button type="button" data-testid="capacity-refresh" class="inline-flex h-4 w-4 shrink-0 items-center justify-center rounded p-0 text-gray-500 hover:text-primary-600 disabled:opacity-50" :title="t('admin.accounts.refreshCapacity')" :aria-label="t('admin.accounts.refreshCapacity')" :disabled="capacityRefreshing" :aria-busy="capacityRefreshing" @click.stop="refreshCapacity">
        <Icon name="refresh" size="xs" :class="{ 'animate-spin': capacityRefreshing }" />
      </button>
    </div>

    <div
      v-if="proxyConcurrencySlots.length > 0"
      data-testid="proxy-concurrency-slots"
      :class="proxySlotContainerClass"
      :style="proxySlotContainerStyle"
    >
      <HelpTooltip
        v-for="slot in proxyConcurrencySlots"
        :key="slot.member_id"
        :content="memberTooltip(slot)"
        trigger-class="inline-flex items-center align-middle"
      >
        <template #trigger>
          <CapacityBadge
            :color-class="slotConcurrencyClass(slot)"
            :current="slot.current_concurrency"
            :max="slot.max_concurrency === 0 ? '∞' : slot.max_concurrency"
          >
            <Icon name="mapPin" size="xs" />
          </CapacityBadge>
        </template>
      </HelpTooltip>
    </div>

    <AccountIntelligenceStatus v-if="showIntelligence" :account-id="account.id" :status="account.intelligence_status" :snapshot-scope="snapshotScope" @terminal="(id, updated, scope, previous) => emit('intelligence-terminal', id, updated, scope, previous)" @terminal-pending="(id, scope, previous) => emit('intelligence-terminal-pending', id, scope, previous)" @open-test="(requestModel, round, upstream, initialSnapshot) => initialSnapshot ? emit('test-intelligence', account, requestModel, round, upstream, initialSnapshot) : emit('test-intelligence', account, requestModel, round, upstream)" @refresh="emit('refresh-intelligence', $event)" />


    <!-- 会话数量限制 -->

    <CapacityBadge v-if="showSessionLimit" :color-class="sessionLimitClass" :tooltip="sessionLimitTooltip" :current="activeSessions" :max="account.max_sessions!">
      <svg class="h-2.5 w-2.5" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="2">
        <path stroke-linecap="round" stroke-linejoin="round" d="M15 19.128a9.38 9.38 0 002.625.372 9.337 9.337 0 004.121-.952 4.125 4.125 0 00-7.533-2.493M15 19.128v-.003c0-1.113-.285-2.16-.786-3.07M15 19.128v.106A12.318 12.318 0 018.624 21c-2.331 0-4.512-.645-6.374-1.766l-.001-.109a6.375 6.375 0 0111.964-3.07M12 6.375a3.375 3.375 0 11-6.75 0 3.375 3.375 0 016.75 0zm8.25 2.25a2.625 2.625 0 11-5.25 0 2.625 2.625 0 015.25 0z" />
      </svg>
    </CapacityBadge>

    <!-- RPM 限制 -->
    <CapacityBadge v-if="showRpmLimit" :color-class="rpmClass" :tooltip="rpmTooltip" :current="currentRPM" :max="account.base_rpm!" :suffix="rpmStrategyTag">
      <svg class="h-2.5 w-2.5" fill="none" viewBox="0 0 24 24" stroke-width="1.5" stroke="currentColor">
        <path stroke-linecap="round" stroke-linejoin="round" d="M12 6v6h4.5m4.5 0a9 9 0 1 1-18 0 9 9 0 0 1 18 0Z" />
      </svg>
    </CapacityBadge>

    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { useAppStore } from '@/stores/app'
import { getById, getCapacity, type AccountCapacitySnapshot } from '@/api/admin/accounts'
import { useI18n } from 'vue-i18n'
import type { Account, IntelligenceResult, IntelligenceTaskSnapshot, ProxyPoolConcurrencySlot } from '@/types'
import CapacityBadge from '@/components/account/CapacityBadge.vue'
import AccountIntelligenceStatus from '@/components/account/AccountIntelligenceStatus.vue'
import { hasVisibleIntelligenceStatus } from '@/utils/intelligenceHistory'
import { isIntelligenceEligible } from '@/utils/openaiIntelligenceDetection'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import Icon from '@/components/icons/Icon.vue'

const props = defineProps<{
  account: Account
  snapshotScope?: number
}>()
const emit = defineEmits<{
  'test-intelligence': [account: Account, requestModel: string, round?: IntelligenceResult, upstream?: string, initialSnapshot?: IntelligenceTaskSnapshot]
  'refresh-intelligence': [accountId: number]
  'intelligence-terminal': [accountId: number, account: Account | undefined, scope: number | undefined, previous: Account['intelligence_status']]
  'intelligence-terminal-pending': [accountId: number, scope: number | undefined, previous: Account['intelligence_status']]
  'merge-capacity': [accountId: number, snapshot: AccountCapacitySnapshot, scope: number | undefined]
  'merge-intelligence': [accountId: number, status: Account['intelligence_status'], scope: number | undefined, previous: Account['intelligence_status']]
}>()
// Capacity visibility follows the row identity; Excel's shared Web credentials
// do not turn its OAuth shadow row into a Web account.
const showIntelligence = computed(() => isIntelligenceEligible(props.account))
const appStore = useAppStore()
let generation = 0
const capacityRefreshing = ref(false)
let capacityController: AbortController | undefined
async function refreshCapacity() {
  if (capacityRefreshing.value) return
  capacityRefreshing.value = true
  capacityController?.abort()
  const controller = new AbortController()
  capacityController = controller
  const request = generation
  const accountId = props.account.id
  const scope = props.snapshotScope
  const proxyVersion = JSON.stringify([props.account.proxy_id, props.account.proxy_pool_config])
  const current = () => request === generation && !controller.signal.aborted && props.account.id === accountId && props.snapshotScope === scope &&
    JSON.stringify([props.account.proxy_id, props.account.proxy_pool_config]) === proxyVersion
  // Refresh the independent data sources owned by the capacity column.
  // Each result is committed separately so one failure never erases another
  // source's last successful estimate.
  const runtime = Promise.resolve(getCapacity(accountId, controller.signal))
    .then(snapshot => {
      if (current()) emit('merge-capacity', accountId, snapshot, scope)
    })
    .catch(error => {
      if (current()) console.error('Failed to refresh account capacity:', error)
    })
  const previous = props.account.intelligence_status
  const intelligence = showIntelligence.value && hasVisibleIntelligenceStatus(previous)
    ? getById(accountId, controller.signal)
      .then(account => {
        if (current() && props.account.intelligence_status === previous) {
          emit('merge-intelligence', accountId, account.intelligence_status, scope, previous)
        }
      })
      .catch(() => {
        if (current()) appStore.showError(t('admin.accounts.intelligence.refreshFailed'))
      })
    : Promise.resolve()
  try {
    await Promise.allSettled([runtime, intelligence])
  } finally {
    if (current()) {
      capacityRefreshing.value = false
      capacityController = undefined
    }
  }
}
function disposeCapacity() {
  capacityController?.abort()
  capacityController = undefined
  ++generation
  capacityRefreshing.value = false
}
onBeforeUnmount(disposeCapacity)
watch([() => props.account.id, () => props.snapshotScope, () => props.account.proxy_id,
  () => JSON.stringify(props.account.proxy_pool_config)], disposeCapacity, { flush: 'sync' })
const { t } = useI18n()

// ====== 并发 ======
const currentConcurrency = computed(() => props.account.current_concurrency || 0)
const proxyConcurrencySlots = computed(() => props.account.proxy_pool_assignment?.proxy_concurrency_slots ?? [])
const proxySlotGridColumns = computed(() => {
  const count = proxyConcurrencySlots.value.length
  if (count <= 5) return 1
  if (count <= 10) return 2
  return 5
})

const proxySlotGridRows = computed(() => Math.ceil(proxyConcurrencySlots.value.length / proxySlotGridColumns.value))
const proxySlotContainerClass = computed(() => [
  'mt-0.5 grid gap-0.5',
  proxySlotGridRows.value > 5 ? 'max-h-40 overflow-y-auto pr-1' : ''
])
const proxySlotContainerStyle = computed(() => ({
  // Keep each badge's intrinsic width when the table sizes this column.
  gridTemplateColumns: `repeat(${proxySlotGridColumns.value}, max-content)`,
  // Small pools fill down each column; larger pools retain their five-column row flow.
  gridTemplateRows: proxyConcurrencySlots.value.length <= 10 ? `repeat(${proxySlotGridRows.value}, max-content)` : undefined,
  gridAutoFlow: proxyConcurrencySlots.value.length <= 10 ? 'column' as const : 'row' as const,
  justifyContent: 'center'
}))

const memberTooltip = (slot: ProxyPoolConcurrencySlot) => t('admin.accounts.proxyPool.memberTooltip', {
  id: slot.member_id,
  address: slot.address || '—',
  protocol: slot.protocol || '—',
  country: [slot.country, slot.region].filter(Boolean).join(' / ') || '—',
  latency: typeof slot.latency_ms === 'number' && Number.isFinite(slot.latency_ms) ? `${slot.latency_ms} ms` : '—',
  health: slot.health_status || 'unknown'
})

const slotConcurrencyClass = (slot: ProxyPoolConcurrencySlot) => {
  const current = slot.current_concurrency
  const max = slot.max_concurrency
  if (!Number.isFinite(current) || !Number.isFinite(max) || current <= 0 || max < 0) {
    return 'bg-gray-100 text-gray-600 dark:bg-gray-800 dark:text-gray-400'
  }
  if (max > 0 && current >= max) return 'bg-red-100 text-red-700 dark:bg-red-900/30 dark:text-red-400'
  return 'bg-yellow-100 text-yellow-700 dark:bg-yellow-900/30 dark:text-yellow-400'
}

const concurrencyClass = computed(() => {
  const current = currentConcurrency.value
  const max = props.account.concurrency
  if (max > 0 && current >= max) return 'bg-red-100 text-red-700 dark:bg-red-900/30 dark:text-red-400'
  if (current > 0) return 'bg-yellow-100 text-yellow-700 dark:bg-yellow-900/30 dark:text-yellow-400'
  return 'bg-gray-100 text-gray-600 dark:bg-gray-800 dark:text-gray-400'
})

// ====== 窗口费用 ======
const isAnthropicOAuthOrSetupToken = computed(() =>
  props.account.platform === 'anthropic' &&
  (props.account.type === 'oauth' || props.account.type === 'setup-token')
)

// ====== 会话限制 ======
const showSessionLimit = computed(() =>
  isAnthropicOAuthOrSetupToken.value &&
  props.account.max_sessions != null &&
  props.account.max_sessions > 0
)

const activeSessions = computed(() => props.account.active_sessions ?? 0)

const sessionLimitClass = computed(() => {
  if (!showSessionLimit.value) return ''
  const current = activeSessions.value
  const max = props.account.max_sessions || 0
  if (current >= max) return 'bg-red-100 text-red-700 dark:bg-red-900/30 dark:text-red-400'
  if (current >= max * 0.8) return 'bg-yellow-100 text-yellow-700 dark:bg-yellow-900/30 dark:text-yellow-400'
  return 'bg-emerald-100 text-emerald-700 dark:bg-emerald-900/30 dark:text-emerald-400'
})

const sessionLimitTooltip = computed(() => {
  if (!showSessionLimit.value) return ''
  const current = activeSessions.value
  const max = props.account.max_sessions || 0
  const idle = props.account.session_idle_timeout_minutes || 5
  if (current >= max) return t('admin.accounts.capacity.sessions.full', { idle })
  return t('admin.accounts.capacity.sessions.normal', { idle })
})

// ====== RPM ======
const showRpmLimit = computed(() =>
  isAnthropicOAuthOrSetupToken.value &&
  props.account.base_rpm != null &&
  props.account.base_rpm > 0
)

const currentRPM = computed(() => props.account.current_rpm ?? 0)
const rpmStrategy = computed(() => props.account.rpm_strategy || 'tiered')
const rpmStrategyTag = computed(() => rpmStrategy.value === 'sticky_exempt' ? '[S]' : '[T]')

const rpmBuffer = computed(() => {
  const base = props.account.base_rpm || 0
  return props.account.rpm_sticky_buffer ?? (base > 0 ? Math.max(1, Math.floor(base / 5)) : 0)
})

const rpmClass = computed(() => {
  if (!showRpmLimit.value) return ''
  const current = currentRPM.value
  const base = props.account.base_rpm ?? 0
  const buffer = rpmBuffer.value
  if (rpmStrategy.value === 'tiered') {
    if (current >= base + buffer) return 'bg-red-100 text-red-700 dark:bg-red-900/30 dark:text-red-400'
    if (current >= base) return 'bg-orange-100 text-orange-700 dark:bg-orange-900/30 dark:text-orange-400'
  } else {
    if (current >= base) return 'bg-orange-100 text-orange-700 dark:bg-orange-900/30 dark:text-orange-400'
  }
  if (current >= base * 0.8) return 'bg-yellow-100 text-yellow-700 dark:bg-yellow-900/30 dark:text-yellow-400'
  return 'bg-emerald-100 text-emerald-700 dark:bg-emerald-900/30 dark:text-emerald-400'
})

const rpmTooltip = computed(() => {
  if (!showRpmLimit.value) return ''
  const current = currentRPM.value
  const base = props.account.base_rpm ?? 0
  const buffer = rpmBuffer.value
  if (rpmStrategy.value === 'tiered') {
    if (current >= base + buffer) return t('admin.accounts.capacity.rpm.tieredBlocked', { buffer })
    if (current >= base) return t('admin.accounts.capacity.rpm.tieredStickyOnly', { buffer })
    if (current >= base * 0.8) return t('admin.accounts.capacity.rpm.tieredWarning')
    return t('admin.accounts.capacity.rpm.tieredNormal')
  } else {
    if (current >= base) return t('admin.accounts.capacity.rpm.stickyExemptOver')
    if (current >= base * 0.8) return t('admin.accounts.capacity.rpm.stickyExemptWarning')
    return t('admin.accounts.capacity.rpm.stickyExemptNormal')
  }
})

</script>
