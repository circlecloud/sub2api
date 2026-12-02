<template>
  <BaseDialog :show="show" :title="plan ? t('payment.admin.editPlan') : t('payment.admin.createPlan')" width="wide" @close="emit('close')">
    <form id="plan-form" @submit.prevent="handleSavePlan" class="space-y-4">
      <div class="grid grid-cols-2 gap-4">
        <div>
          <label class="input-label">{{ t('payment.admin.planName') }} <span class="text-red-500">*</span></label>
          <input v-model="planForm.name" type="text" class="input" required />
        </div>
        <div>
          <label class="input-label">{{ t('payment.admin.productName') }}</label>
          <input v-model="planForm.product_name" type="text" class="input" />
          <p class="mt-1 text-xs text-gray-500 dark:text-gray-400">{{ t('payment.admin.productNameHint') }}</p>
        </div>
      </div>

      <div>
        <label class="input-label">{{ t('payment.admin.group') }} <span class="text-red-500">*</span></label>
        <Select v-model="planForm.group_id" :options="groupOptions" :placeholder="t('payment.admin.selectGroup')" class="w-full">
          <template #selected="{ option }">
            <span v-if="option?.platform" :class="platformTextClass(String(option.platform))">{{ option.label }}</span>
            <span v-else>{{ option?.label || t('payment.admin.selectGroup') }}</span>
          </template>
          <template #option="{ option, selected }">
            <span class="flex-1 truncate text-left" :class="option.platform ? platformTextClass(String(option.platform)) : ''">{{ option.label }}</span>
            <Icon v-if="selected" name="check" size="sm" class="text-primary-500" :stroke-width="2" />
          </template>
        </Select>
      </div>

      <div v-if="planForm.group_id" data-testid="plan-usable-groups">
        <GroupSelector
          v-model="selectedAvailableGroupIds"
          :groups="usableGroupOptions"
          :virtual-groups="[]"
          :label="t('payment.planCard.usableGroups')"
        />
        <p class="mt-2 text-xs text-gray-500 dark:text-gray-400">{{ t('payment.admin.usableGroupsHint') }}</p>
        <p class="mt-1 text-xs text-gray-500 dark:text-gray-400">{{ t('admin.groups.usableGroups.platformHint') }}</p>
        <p v-if="planForm.usable_group_ids.length === 0" class="mt-1 text-xs text-gray-500 dark:text-gray-400">{{ t('payment.admin.usableGroupsEmpty') }}</p>
        <div v-if="unavailableGroupIds.length" class="mt-2 flex flex-wrap gap-2">
          <span v-for="id in unavailableGroupIds" :key="id" class="inline-flex items-center gap-1 rounded bg-amber-100 px-2 py-1 text-xs text-amber-800 dark:bg-amber-900/30 dark:text-amber-300">
            {{ unavailableGroupName(id) }} · {{ t('payment.planCard.groupUnavailable') }}
            <button type="button" :aria-label="t('common.remove')" @click="planForm.usable_group_ids = planForm.usable_group_ids.filter(value => value !== id)">
              <Icon name="x" size="sm" />
            </button>
          </span>
        </div>
      </div>

      <!-- Group Info Preview -->
      <div v-if="selectedGroupInfo" class="rounded-lg border border-gray-200 bg-gray-50 p-3 dark:border-dark-600 dark:bg-dark-800">
        <div class="mb-2 flex items-center gap-2">
          <GroupBadge :name="selectedGroupInfo.name" :platform="selectedGroupInfo.platform" :rate-multiplier="selectedGroupInfo.rate_multiplier" />
        </div>
        <div class="grid grid-cols-2 gap-2 text-xs">
          <div><span class="text-gray-500">{{ t('payment.admin.dailyLimit') }}:</span> <span class="ml-1 font-medium text-gray-700 dark:text-gray-300">{{ selectedGroupInfo.daily_limit_usd != null ? '$' + selectedGroupInfo.daily_limit_usd : t('payment.admin.unlimited') }}</span></div>
          <div><span class="text-gray-500">{{ t('payment.admin.weeklyLimit') }}:</span> <span class="ml-1 font-medium text-gray-700 dark:text-gray-300">{{ selectedGroupInfo.weekly_limit_usd != null ? '$' + selectedGroupInfo.weekly_limit_usd : t('payment.admin.unlimited') }}</span></div>
          <div><span class="text-gray-500">{{ t('payment.admin.monthlyLimit') }}:</span> <span class="ml-1 font-medium text-gray-700 dark:text-gray-300">{{ selectedGroupInfo.monthly_limit_usd != null ? '$' + selectedGroupInfo.monthly_limit_usd : t('payment.admin.unlimited') }}</span></div>
        </div>
      </div>

      <div><label class="input-label">{{ t('payment.admin.planDescription') }} <span class="text-red-500">*</span></label><textarea v-model="planForm.description" rows="2" class="input" required></textarea></div>
      <div class="grid grid-cols-2 gap-4">
        <div>
          <label class="input-label">{{ t('payment.admin.price') }} <span class="text-red-500">*</span></label>
          <input v-model.number="planForm.price" type="number" step="0.01" min="0.01" class="input" required />
          <p v-if="subscriptionCnyPreview" class="mt-1 text-xs font-medium text-primary-600 dark:text-primary-400">
            {{ t('payment.admin.subscriptionCnyPayPreview', { amount: subscriptionCnyPreview.amount }) }}
            <span v-if="subscriptionCnyPreview.feeRate > 0">
              {{ t('payment.admin.subscriptionCnyPayPreviewWithFee', { feeRate: subscriptionCnyPreview.feeRate, total: subscriptionCnyPreview.total }) }}
            </span>
          </p>
        </div>
        <div><label class="input-label">{{ t('payment.admin.originalPrice') }}</label><input v-model.number="planForm.original_price" type="number" step="0.01" min="0" class="input" /></div>
      </div>
      <div class="grid grid-cols-2 gap-4">
        <div><label class="input-label">{{ t('payment.admin.validity') }} <span class="text-red-500">*</span></label><input v-model.number="planForm.validity_days" type="number" min="1" class="input" required /></div>
        <div><label class="input-label">{{ t('payment.admin.validityUnit') }} <span class="text-red-500">*</span></label><Select v-model="planForm.validity_unit" :options="validityUnitOptions" /></div>
      </div>
      <div class="grid grid-cols-2 gap-4">
        <div><label class="input-label">{{ t('payment.admin.sortOrder') }}</label><input v-model.number="planForm.sort_order" type="number" min="0" class="input" /></div>
        <div>
          <label class="input-label">{{ t('payment.admin.currency') }}</label>
          <input v-model="planForm.currency" type="text" maxlength="3" class="input uppercase" :placeholder="t('payment.admin.currencyPlaceholder')" />
          <p class="mt-1 text-xs text-gray-500 dark:text-gray-400">{{ t('payment.admin.currencyHint') }}</p>
        </div>
      </div>
      <div>
        <label class="input-label">{{ t('payment.admin.features') }}</label>
        <textarea v-model="planFeaturesText" rows="3" class="input" :placeholder="t('payment.admin.featuresPlaceholder')"></textarea>
        <p class="mt-1 text-xs text-gray-500 dark:text-gray-400">{{ t('payment.admin.featuresHint') }}</p>
      </div>
      <div class="space-y-3 rounded-lg border border-gray-200 p-3 dark:border-dark-600">
        <div class="flex items-center gap-3">
          <label class="text-sm text-gray-700 dark:text-gray-300">{{ t('payment.admin.forSale') }}</label>
          <button
            type="button"
            :class="[
              'relative inline-flex h-6 w-11 flex-shrink-0 cursor-pointer rounded-full border-2 border-transparent transition-colors duration-200 ease-in-out focus:outline-none focus:ring-2 focus:ring-primary-500 focus:ring-offset-2',
              planForm.for_sale ? 'bg-primary-500' : 'bg-gray-300 dark:bg-dark-600'
            ]"
            @click="planForm.for_sale = !planForm.for_sale"
          >
            <span :class="[
              'pointer-events-none inline-block h-5 w-5 transform rounded-full bg-white shadow ring-0 transition duration-200 ease-in-out',
              planForm.for_sale ? 'translate-x-5' : 'translate-x-0'
            ]" />
          </button>
        </div>
        <div class="flex items-center gap-3">
          <label class="text-sm text-gray-700 dark:text-gray-300">{{ t('payment.admin.resetEnabledHint') }}</label>
          <button
            type="button"
            data-test="plan-reset-enabled-switch"
            role="switch"
            :aria-checked="planForm.reset_enabled ? 'true' : 'false'"
            :aria-label="t('payment.admin.resetEnabledHint')"
            :class="[
              'relative inline-flex h-6 w-11 flex-shrink-0 cursor-pointer rounded-full border-2 border-transparent transition-colors duration-200 ease-in-out focus:outline-none focus:ring-2 focus:ring-primary-500 focus:ring-offset-2',
              planForm.reset_enabled ? 'bg-primary-500' : 'bg-gray-300 dark:bg-dark-600'
            ]"
            @click="planForm.reset_enabled = !planForm.reset_enabled"
          >
            <span :class="[
              'pointer-events-none inline-block h-5 w-5 transform rounded-full bg-white shadow ring-0 transition duration-200 ease-in-out',
              planForm.reset_enabled ? 'translate-x-5' : 'translate-x-0'
            ]" />
          </button>
        </div>
        <p class="text-xs text-gray-500 dark:text-gray-400">{{ t('payment.admin.resetEnabledDesc') }}</p>
      </div>
    </form>
    <template #footer>
      <div class="flex justify-end gap-3">
        <button type="button" @click="emit('close')" class="btn btn-secondary">{{ t('common.cancel') }}</button>
        <button type="submit" form="plan-form" :disabled="saving" class="btn btn-primary">{{ saving ? t('common.saving') : t('common.save') }}</button>
      </div>
    </template>
  </BaseDialog>
</template>

<script setup lang="ts">
import { ref, reactive, computed, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useAppStore } from '@/stores/app'
import { useAuthStore } from '@/stores'
import { adminPaymentAPI } from '@/api/admin/payment'
import type { AdminPaymentConfig } from '@/api/admin/payment'
import { extractApiErrorMessage } from '@/utils/apiError'
import { formatPaymentAmount } from '@/components/payment/currency'
import type { SubscriptionPlan } from '@/types/payment'
import type { AdminGroup } from '@/types'
import BaseDialog from '@/components/common/BaseDialog.vue'
import Select from '@/components/common/Select.vue'
import Icon from '@/components/icons/Icon.vue'
import GroupBadge from '@/components/common/GroupBadge.vue'
import GroupSelector from '@/components/common/GroupSelector.vue'
import { platformTextClass } from '@/utils/platformColors'

const props = defineProps<{
  show: boolean
  plan: SubscriptionPlan | null
  groups: AdminGroup[]
  paymentConfig?: AdminPaymentConfig | null
}>()

const emit = defineEmits<{
  close: []
  saved: []
}>()

const { t } = useI18n()
const appStore = useAppStore()
const authStore = useAuthStore()

const saving = ref(false)
const planForm = reactive({
  name: '',
  product_name: '',
  group_id: null as number | null,
  usable_group_ids: [] as number[],
  description: '',
  price: 0,
  original_price: 0,
  currency: '',
  validity_days: 30,
  validity_unit: 'day',
  sort_order: 0,
  for_sale: true,
  reset_enabled: true,
})
const planFeaturesText = ref('')

const validityUnitOptions = computed(() => [
  { value: 'day', label: t('payment.admin.days') },
  { value: 'week', label: t('payment.admin.weeks') },
  { value: 'month', label: t('payment.admin.months') },
])

function normalizeValidityUnit(unit?: string | null): string {
  const normalized = (unit || '').trim().toLowerCase()
  if (!normalized) return 'day'
  if (normalized === 'days') return 'day'
  if (normalized === 'weeks') return 'week'
  if (normalized === 'months') return 'month'
  return normalized
}

const groupOptions = computed(() =>
  props.groups
    .filter(g => g.subscription_type === 'subscription')
    .map(g => ({
      value: g.id,
      label: `${g.name} — ${g.platform} (${g.rate_multiplier}x)`,
      platform: g.platform,
    })),
)

const selectedGroupInfo = computed(() => {
  if (!planForm.group_id) return null
  return props.groups.find(g => g.id === planForm.group_id) || null
})

const usableGroupOptions = computed(() => props.groups.filter(group =>
  selectedGroupInfo.value != null && (!authStore.isSimpleMode || group.platform !== 'composite') && (
    (selectedGroupInfo.value.id > 0 && group.id === selectedGroupInfo.value.id)
    || (group.subscription_type === 'standard' && group.status === 'active'
      && (selectedGroupInfo.value.platform === 'composite' || group.platform === selectedGroupInfo.value.platform))
  )
))
const unavailableGroupIds = computed(() => planForm.usable_group_ids.filter(id => !usableGroupOptions.value.some(group => group.id === id)))
const selectedAvailableGroupIds = computed({
  get: () => planForm.usable_group_ids.filter(id => usableGroupOptions.value.some(group => group.id === id)),
  set: (ids: number[]) => { planForm.usable_group_ids = [...new Set([...unavailableGroupIds.value, ...ids])] },
})
const loadedUsableGroupIds = ref<number[]>([])
const usableGroupsChanged = computed(() => planForm.usable_group_ids.length !== loadedUsableGroupIds.value.length || planForm.usable_group_ids.some(id => !loadedUsableGroupIds.value.includes(id)))

function unavailableGroupName(id: number): string {
  return props.groups.find(group => group.id === id)?.name
    || props.plan?.usable_groups?.find(group => group.id === id)?.name
    || t('payment.groupFallback', { id })
}

function loadUsableGroups() {
  const group = selectedGroupInfo.value
  const ids = group
    ? group.extra?.subscription?.usable_group_ids ?? []
    : props.plan?.group_id === planForm.group_id ? props.plan.usable_group_ids ?? [] : []
  loadedUsableGroupIds.value = [...ids]
  planForm.usable_group_ids = [...ids]
}

watch(() => planForm.group_id, loadUsableGroups, { flush: 'sync' })
watch(() => props.groups, () => {
  if (props.show && !usableGroupsChanged.value) loadUsableGroups()
})

function roundCnyAmount(value: number): number {
  return Math.round(value * 100) / 100
}

function ceilCnyAmount(value: number): number {
  return Math.ceil(value * 100) / 100
}

const subscriptionCnyPreview = computed(() => {
  const price = Number(planForm.price) || 0
  const rate = Number(props.paymentConfig?.subscription_usd_to_cny_rate) || 0
  if (price <= 0 || rate <= 0) return null

  const amount = roundCnyAmount(price * rate)
  const feeRate = Number(props.paymentConfig?.recharge_fee_rate) || 0
  const fee = feeRate > 0 ? ceilCnyAmount((amount * feeRate) / 100) : 0
  const total = feeRate > 0 ? roundCnyAmount(amount + fee) : amount

  return {
    amount: formatPaymentAmount(amount, 'CNY'),
    feeRate,
    total: formatPaymentAmount(total, 'CNY'),
  }
})

// Reset form when dialog opens
watch(() => props.show, (visible) => {
  if (!visible) return
  if (props.plan) {
    Object.assign(planForm, {
      name: props.plan.name,
      product_name: props.plan.product_name || '',
      group_id: props.plan.group_id,
      description: props.plan.description,
      price: props.plan.price,
      original_price: props.plan.original_price || 0,
      currency: props.plan.currency || '',
      validity_days: props.plan.validity_days,
      validity_unit: normalizeValidityUnit(props.plan.validity_unit),
      sort_order: props.plan.sort_order || 0,
      for_sale: props.plan.for_sale,
      reset_enabled: props.plan.reset_enabled ?? props.plan.for_sale,
    })
    planFeaturesText.value = (props.plan.features || []).join('\n')
  } else {
    Object.assign(planForm, {
      name: '',
      product_name: '',
      group_id: null,
      description: '',
      price: 0,
      original_price: 0,
      currency: '',
      validity_days: 30,
      validity_unit: 'day',
      sort_order: 0,
      for_sale: true,
      reset_enabled: true,
    })
    planFeaturesText.value = ''
  }
  loadUsableGroups()
}, { immediate: true })

/** Build request payload with snake_case keys matching backend JSON tags */
function buildPlanPayload() {
  const features = planFeaturesText.value.split('\n').map(f => f.trim()).filter(Boolean).join('\n')
  return {
    name: planForm.name,
    product_name: planForm.product_name.trim(),
    group_id: planForm.group_id,
    ...(!props.plan || usableGroupsChanged.value ? { usable_group_ids: [...planForm.usable_group_ids] } : {}),
    description: planForm.description,
    price: planForm.price,
    original_price: planForm.original_price || 0,
    currency: planForm.currency.trim().toUpperCase(),
    validity_days: planForm.validity_days,
    validity_unit: normalizeValidityUnit(planForm.validity_unit),
    sort_order: planForm.sort_order,
    for_sale: planForm.for_sale,
    reset_enabled: planForm.reset_enabled,
    features,
  }
}

async function handleSavePlan() {
  if (!planForm.group_id) {
    appStore.showError(t('payment.admin.groupRequired'))
    return
  }
  if (!planForm.price || planForm.price <= 0) {
    appStore.showError(t('payment.admin.priceRequired'))
    return
  }
  if (!planForm.validity_days || planForm.validity_days < 1) {
    appStore.showError(t('payment.admin.validityRequired'))
    return
  }
  saving.value = true
  try {
    const data = buildPlanPayload()
    if (props.plan) { await adminPaymentAPI.updatePlan(props.plan.id, data) }
    else { await adminPaymentAPI.createPlan(data) }
    appStore.showSuccess(t('common.saved'))
    emit('close')
    emit('saved')
  } catch (err: unknown) { appStore.showError(extractApiErrorMessage(err, t('common.error'))) }
  finally { saving.value = false }
}
</script>
