<template>
  <div class="space-y-4">
    <div v-if="showProxy">
      <div class="mb-1 flex items-center gap-2">
        <label class="input-label mb-0">{{ t('admin.accounts.proxy') }}</label>
        <ProxyAdBanner />
      </div>
      <ProxySelector v-model="proxyIdModel" :proxies="proxies" />

      <div v-if="selectedProxy?.protocol === 'pool'" class="mt-3 rounded-lg border border-gray-200 p-3 dark:border-dark-600">
        <template v-if="proxyPoolInherited">
          <p class="text-sm text-gray-600 dark:text-gray-300">{{ t('admin.accounts.proxyPool.inherited') }}</p>
        </template>
        <template v-else>
          <div class="grid grid-cols-1 gap-3 sm:grid-cols-2">
            <div>
              <label class="input-label">{{ t('admin.accounts.proxyPool.count') }}</label>
              <input v-model.number="proxyPoolCount" type="number" min="0" max="256" class="input" @input="normalizeProxyPoolCount" />
            </div>
            <div>
              <label class="input-label">{{ t('admin.accounts.proxyPool.concurrency') }}</label>
              <input v-model.number="proxyPoolConcurrency" type="number" min="0" max="256" class="input" @input="normalizeProxyPoolConcurrency" />
              <p class="input-hint">{{ t('admin.accounts.proxyPool.concurrencyHint') }}</p>
            </div>
          </div>
          <div class="mt-2 flex flex-wrap items-center gap-3 text-xs text-gray-500 dark:text-gray-400">
            <span>{{ t('admin.accounts.proxyPool.effectiveConcurrency', { value: effectiveProxyPoolConcurrency }) }}</span>
            <span v-if="proxyPoolAssignmentSummary" data-testid="proxy-pool-assignment-summary">
              {{ t('admin.accounts.proxyPool.assigned', { assigned: proxyPoolAssignmentSummary.assignedCount, desired: proxyPoolCount }) }}
            </span>
            <span v-if="proxyPoolAssignmentSummary?.assignment.status === 'degraded'" data-testid="proxy-pool-assignment-status" class="text-amber-600 dark:text-amber-400">
              {{ t('admin.accounts.proxyPool.degraded') }}
            </span>
          </div>
          <p class="mt-2 text-xs text-gray-500 dark:text-gray-400">{{ t('admin.accounts.proxyPool.balanceHint') }}</p>
        </template>
      </div>
    </div>

    <slot name="after-proxy" />

    <div class="grid grid-cols-2 gap-4 lg:grid-cols-4">
      <div>
        <label class="input-label">{{ t('admin.accounts.concurrency') }}</label>
        <input
          v-model.number="concurrencyModel"
          type="number"
          min="0"
          class="input"
          @input="normalizeConcurrency"
        />
      </div>
      <div>
        <label class="input-label">{{ t('admin.accounts.loadFactor') }}</label>
        <input
          v-model.number="loadFactorModel"
          type="number"
          min="1"
          class="input"
          :placeholder="String(concurrencyModel || 1)"
          @input="normalizeLoadFactor"
        />
        <p class="input-hint">{{ t('admin.accounts.loadFactorHint') }}</p>
      </div>
      <div>
        <label class="input-label">{{ t('admin.accounts.priority') }}</label>
        <input
          v-model.number="priorityModel"
          type="number"
          min="1"
          class="input"
          @input="normalizePriority"
        />
        <p class="input-hint">{{ t('admin.accounts.priorityHint') }}</p>
      </div>
      <div>
        <label class="input-label">{{ t('admin.accounts.billingRateMultiplier') }}</label>
        <input
          v-model.number="rateMultiplierModel"
          type="number"
          min="0"
          step="0.001"
          class="input"
          @input="normalizeRateMultiplier"
        />
        <p class="input-hint">{{ t('admin.accounts.billingRateMultiplierHint') }}</p>
      </div>
    </div>

    <div :class="{ 'border-t border-gray-200 pt-4 dark:border-dark-600': separateExpiry }">
      <label class="input-label">{{ t('admin.accounts.expiresAt') }}</label>
      <input v-model="expiresAtInput" type="datetime-local" class="input" />
      <slot name="expiry-actions" />
      <p class="input-hint">
        <slot name="expiry-hint">{{ t('admin.accounts.expiresAtHint') }}</slot>
      </p>
    </div>

    <div v-if="showAutoPauseOnExpired">
      <div class="flex items-center justify-between">
        <div>
          <label class="input-label mb-0">{{ t('admin.accounts.autoPauseOnExpired') }}</label>
          <p class="mt-1 text-xs text-gray-500 dark:text-gray-400">
            {{ t('admin.accounts.autoPauseOnExpiredDesc') }}
          </p>
        </div>
        <button
          type="button"
          @click="autoPauseOnExpiredModel = !autoPauseOnExpiredModel"
          :class="[
            'relative inline-flex h-6 w-11 flex-shrink-0 cursor-pointer rounded-full border-2 border-transparent transition-colors duration-200 ease-in-out focus:outline-none focus:ring-2 focus:ring-primary-500 focus:ring-offset-2',
            autoPauseOnExpiredModel ? 'bg-primary-600' : 'bg-gray-200 dark:bg-dark-600'
          ]"
        >
          <span
            :class="[
              'pointer-events-none inline-block h-5 w-5 transform rounded-full bg-white shadow ring-0 transition duration-200 ease-in-out',
              autoPauseOnExpiredModel ? 'translate-x-5' : 'translate-x-0'
            ]"
          />
        </button>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import ProxySelector from '@/components/common/ProxySelector.vue'
import ProxyAdBanner from '@/components/common/ProxyAdBanner.vue'
import {
  calculateEffectiveProxyPoolConcurrency,
  getAssignedProxyPoolCount,
  normalizeProxyPoolConfigValue
} from '@/components/account/proxyPoolConcurrency'
import type { AccountProxyPoolAssignment, AccountProxyPoolConfig, Proxy } from '@/types'
import { formatDateTimeLocalInput, parseDateTimeLocalInput } from '@/utils/format'

interface Props {
  proxies: Proxy[]
  proxyId: number | null
  proxyPoolConfig: AccountProxyPoolConfig | null
  proxyPoolAssignment?: AccountProxyPoolAssignment | null
  proxyPoolInherited?: boolean
  concurrency: number
  loadFactor: number | null
  priority: number
  rateMultiplier: number
  expiresAt: number | null
  autoPauseOnExpired: boolean
  showProxy?: boolean
  separateExpiry?: boolean
  showAutoPauseOnExpired?: boolean
}

const props = withDefaults(defineProps<Props>(), {
  showProxy: true,
  separateExpiry: false,
  showAutoPauseOnExpired: true,
  proxyPoolAssignment: null,
  proxyPoolInherited: false
})
const emit = defineEmits<{
  'update:proxyId': [value: number | null]
  'update:proxyPoolConfig': [value: AccountProxyPoolConfig | null]
  'update:concurrency': [value: number]
  'update:loadFactor': [value: number | null]
  'update:priority': [value: number]
  'update:rateMultiplier': [value: number]
  'update:expiresAt': [value: number | null]
  'update:autoPauseOnExpired': [value: boolean]
}>()

const { t } = useI18n()

const proxyIdModel = computed({
  get: () => props.proxyId,
  set: (value: number | null) => emit('update:proxyId', value)
})

const selectedProxy = computed(() => props.proxies.find(proxy => proxy.id === props.proxyId) ?? null)

const proxyPoolConfigModel = computed({
  get: () => props.proxyPoolConfig,
  set: (value: AccountProxyPoolConfig | null) => emit('update:proxyPoolConfig', value)
})

const proxyPoolCount = computed({
  get: () => proxyPoolConfigModel.value?.count ?? 1,
  set: (value: number) => {
    proxyPoolConfigModel.value = {
      count: value,
      concurrency: proxyPoolConfigModel.value?.concurrency ?? 0
    }
  }
})

const proxyPoolConcurrency = computed({
  get: () => proxyPoolConfigModel.value?.concurrency ?? 0,
  set: (value: number) => {
    proxyPoolConfigModel.value = {
      count: proxyPoolConfigModel.value?.count ?? 1,
      concurrency: value
    }
  }
})

const proxyPoolAssignmentSummary = computed(() => {
  const assignment = props.proxyPoolAssignment
  const assignedCount = getAssignedProxyPoolCount(assignment)
  if (!assignment || assignedCount === null) return null
  return { assignment, assignedCount }
})

const effectiveProxyPoolConcurrency = computed(() => {
  const config = proxyPoolConfigModel.value
  if (!config) return concurrencyModel.value
  return calculateEffectiveProxyPoolConcurrency({
    accountConcurrency: concurrencyModel.value,
    perIPConcurrency: config.concurrency,
    targetCount: config.count,
    assignment: proxyPoolAssignmentSummary.value?.assignment
  })
})

const disableProxyPoolConfig = () => {
  proxyPoolConfigModel.value = null
}

const normalizeNonNegativeFinite = (value: number): number => {
  const normalized = Number(value)
  return Number.isFinite(normalized) ? Math.max(0, normalized) : 0
}

const normalizeProxyPoolCount = (event: Event) => {
  proxyPoolCount.value = normalizeProxyPoolConfigValue(Number((event.target as HTMLInputElement).value))
}

const normalizeProxyPoolConcurrency = (event: Event) => {
  proxyPoolConcurrency.value = normalizeProxyPoolConfigValue(Number((event.target as HTMLInputElement).value))
}

watch(
  () => selectedProxy.value?.protocol,
  protocol => {
    if (protocol !== 'pool' && proxyPoolConfigModel.value && !props.proxyPoolInherited) {
      disableProxyPoolConfig()
    }
  },
  { immediate: true }
)

const concurrencyModel = computed({
  get: () => props.concurrency,
  set: (value: number) => emit('update:concurrency', value)
})

const loadFactorModel = computed({
  get: () => props.loadFactor,
  set: (value: number | null) => emit('update:loadFactor', value)
})

const priorityModel = computed({
  get: () => props.priority,
  set: (value: number) => emit('update:priority', value)
})

const rateMultiplierModel = computed({
  get: () => props.rateMultiplier,
  set: (value: number) => emit('update:rateMultiplier', value)
})

const autoPauseOnExpiredModel = computed({
  get: () => props.autoPauseOnExpired,
  set: (value: boolean) => emit('update:autoPauseOnExpired', value)
})

const expiresAtInput = computed({
  get: () => formatDateTimeLocalInput(props.expiresAt),
  set: (value: string) => emit('update:expiresAt', parseDateTimeLocalInput(value))
})

const normalizeConcurrency = () => {
  concurrencyModel.value = normalizeNonNegativeFinite(concurrencyModel.value)
}

const normalizeLoadFactor = () => {
  const value = Number(loadFactorModel.value)
  loadFactorModel.value = Number.isFinite(value) && value >= 1 ? value : null
}

const normalizePriority = () => {
  priorityModel.value = Math.max(1, Number(priorityModel.value) || 1)
}

const normalizeRateMultiplier = () => {
  const value = Number(rateMultiplierModel.value)
  rateMultiplierModel.value = Number.isFinite(value) ? Math.max(0, value) : 0
}
</script>
