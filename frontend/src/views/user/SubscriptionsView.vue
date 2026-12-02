<template>
  <AppLayout>
    <div class="space-y-6">
      <div class="flex justify-end">
        <button
          class="rounded-lg bg-primary-600 px-4 py-2 text-sm font-semibold text-white transition-colors hover:bg-primary-700 dark:bg-primary-500 dark:hover:bg-primary-600"
          @click="router.push({ path: '/purchase', query: { tab: 'subscription' } })"
        >
          {{ t('userSubscriptions.buyMoreSubscriptions') }}
        </button>
      </div>

      <!-- Loading State -->
      <div v-if="loading" class="flex justify-center py-12">
        <div
          class="h-8 w-8 animate-spin rounded-full border-2 border-primary-500 border-t-transparent"
        ></div>
      </div>

      <!-- Empty State -->
      <div v-else-if="subscriptions.length === 0" class="card p-12 text-center">
        <div
          class="mx-auto mb-4 flex h-16 w-16 items-center justify-center rounded-full bg-gray-100 dark:bg-dark-700"
        >
          <Icon name="creditCard" size="xl" class="text-gray-400" />
        </div>
        <h3 class="mb-2 text-lg font-semibold text-gray-900 dark:text-white">
          {{ t('userSubscriptions.noActiveSubscriptions') }}
        </h3>
        <p class="text-gray-500 dark:text-dark-400">
          {{ t('userSubscriptions.noActiveSubscriptionsDesc') }}
        </p>
      </div>

      <!-- Subscriptions Grid -->
      <div v-else class="grid gap-6 lg:grid-cols-2">
        <div
          v-for="subscription in subscriptions"
          :key="subscription.id"
          class="overflow-hidden rounded-2xl border bg-white dark:bg-dark-800"
          :class="platformBorderClass(subscription.group?.platform || '')"
        >
          <!-- Header -->
          <div
            class="flex items-center justify-between border-b border-gray-100 p-4 dark:border-dark-700"
          >
            <div class="flex items-center gap-3">
              <div :class="['h-1.5 w-1.5 shrink-0 rounded-full', platformAccentDotClass(subscription.group?.platform || '')]" />
              <div>
                <div class="flex items-center gap-2">
                  <h3 class="font-semibold text-gray-900 dark:text-white">
                    {{ subscription.group?.name || `Group #${subscription.group_id}` }}
                  </h3>
                  <span :class="['rounded-md border px-2 py-0.5 text-[11px] font-medium', platformBadgeClass(subscription.group?.platform || '')]">
                    {{ platformLabel(subscription.group?.platform || '') }}
                  </span>
                </div>
                <p v-if="subscription.group?.description" class="mt-0.5 text-xs text-gray-500 dark:text-dark-400">
                  {{ subscription.group.description }}
                </p>
                <div class="mt-1 flex flex-wrap gap-x-3 gap-y-1 text-[11px] text-gray-400 dark:text-gray-500">
                  <span>{{ t('payment.planCard.rate') }}: ×{{ subscription.group?.rate_multiplier ?? 1 }}</span>
                  <span v-if="subscriptionHasPeakRate(subscription)" class="text-amber-700 dark:text-amber-300">
                    {{ t('payment.planCard.peakRate') }}: {{ subscriptionPeakRateLabel(subscription) }}
                  </span>
                </div>
              </div>
            </div>
            <div class="flex items-center gap-2">
              <span
                :class="[
                  'rounded-full px-2 py-0.5 text-xs font-medium',
                  subscription.status === 'active'
                    ? 'bg-emerald-100 text-emerald-700 dark:bg-emerald-900/40 dark:text-emerald-300'
                    : subscription.status === 'expired'
                      ? 'bg-gray-100 text-gray-600 dark:bg-dark-700 dark:text-gray-400'
                      : 'bg-red-100 text-red-700 dark:bg-red-900/40 dark:text-red-300'
                ]"
              >
                {{ t(`userSubscriptions.status.${subscription.status}`) }}
              </span>
              <HelpTooltip
                v-if="subscription.status === 'active' && (subscription.group?.daily_limit_usd || subscription.group?.weekly_limit_usd || subscription.group?.monthly_limit_usd) && !isAnyResetThresholdReached(subscription)"
                :content="t('userSubscriptions.resetQuotaDisabledTip')"
                width-class="w-auto whitespace-nowrap"
              >
                <template #trigger>
                  <button
                    disabled
                    class="cursor-not-allowed rounded-lg bg-gray-300 px-3 py-1.5 text-xs font-semibold text-gray-500 dark:bg-dark-600 dark:text-dark-400"
                  >
                    {{ t('userSubscriptions.resetQuota') }}
                  </button>
                </template>
              </HelpTooltip>
              <button
                v-else-if="subscription.status === 'active' && (subscription.group?.daily_limit_usd || subscription.group?.weekly_limit_usd || subscription.group?.monthly_limit_usd)"
                class="rounded-lg bg-amber-500 px-3 py-1.5 text-xs font-semibold text-white transition-colors hover:bg-amber-600 dark:bg-amber-600 dark:hover:bg-amber-700"
                @click="openResetModal(subscription)"
              >
                {{ t('userSubscriptions.resetQuota') }}
              </button>
              <button
                v-if="subscription.status === 'active' || subscription.status === 'expired'"
                :class="['rounded-lg px-3 py-1.5 text-xs font-semibold text-white transition-colors', platformButtonClass(subscription.group?.platform || '')]"
                @click="router.push({ path: '/purchase', query: { tab: 'subscription', group: String(subscription.group_id) } })"
              >
                {{ t('payment.renewNow') }}
              </button>
            </div>
          </div>

          <div class="space-y-2 px-4 pt-4" data-testid="subscription-usable-groups">
            <p class="text-xs text-gray-500 dark:text-dark-400">{{ t('payment.planCard.usableGroups') }}</p>
            <div class="flex flex-wrap gap-1">
              <GroupBadge v-for="group in subscriptionUsableGroups(subscription)" :key="group.id" :name="group.status === 'unavailable' ? `${group.name} · ${t('payment.planCard.groupUnavailable')}` : group.name" :platform="group.platform" :show-rate="false" :truncate="false" />
            </div>
            <p v-if="(subscription.usable_group_ids ?? subscription.group?.extra?.subscription?.usable_group_ids)?.length" class="text-xs text-gray-400 dark:text-dark-500">{{ t('payment.planCard.sharedQuota') }}</p>
          </div>

          <!-- Usage Progress -->
          <div class="space-y-4 p-4">
            <!-- Expiration Info -->
            <div v-if="subscription.expires_at" class="flex items-center justify-between text-sm">
              <span class="text-gray-500 dark:text-dark-400">{{
                t('userSubscriptions.expires')
              }}</span>
              <span :class="getExpirationClass(subscription.expires_at)">
                {{ formatExpirationDate(subscription.expires_at) }}
              </span>
            </div>
            <div v-else class="flex items-center justify-between text-sm">
              <span class="text-gray-500 dark:text-dark-400">{{
                t('userSubscriptions.expires')
              }}</span>
              <span class="text-gray-700 dark:text-gray-300">{{
                t('userSubscriptions.noExpiration')
              }}</span>
            </div>

            <!-- Daily Usage -->
            <div v-if="subscription.group?.daily_limit_usd" class="space-y-2">
              <div class="flex items-center justify-between">
                <span class="text-sm font-medium text-gray-700 dark:text-gray-300">
                  {{ t('userSubscriptions.daily') }}
                </span>
                <span class="text-sm text-gray-500 dark:text-dark-400">
                  ${{ (subscription.daily_usage_usd || 0).toFixed(2) }} / ${{
                    subscription.group.daily_limit_usd.toFixed(2)
                  }}
                </span>
              </div>
              <div class="relative h-2 overflow-hidden rounded-full bg-gray-200 dark:bg-dark-600">
                <div
                  class="absolute inset-y-0 left-0 rounded-full transition-all duration-300"
                  :class="
                    getProgressBarClass(
                      subscription.daily_usage_usd,
                      subscription.group.daily_limit_usd
                    )
                  "
                  :style="{
                    width: getProgressWidth(
                      subscription.daily_usage_usd,
                      subscription.group.daily_limit_usd
                    )
                  }"
                ></div>
              </div>
              <p
                v-if="subscription.daily_window_start"
                class="text-xs text-gray-500 dark:text-dark-400"
              >
                {{ formatDailyUsageWindow(subscription) }}
              </p>
            </div>

            <!-- Weekly Usage -->
            <div v-if="subscription.group?.weekly_limit_usd" class="space-y-2">
              <div class="flex items-center justify-between">
                <span class="text-sm font-medium text-gray-700 dark:text-gray-300">
                  {{ t('userSubscriptions.weekly') }}
                </span>
                <span class="text-sm text-gray-500 dark:text-dark-400">
                  ${{ (subscription.weekly_usage_usd || 0).toFixed(2) }} / ${{
                    subscription.group.weekly_limit_usd.toFixed(2)
                  }}
                </span>
              </div>
              <div class="relative h-2 overflow-hidden rounded-full bg-gray-200 dark:bg-dark-600">
                <div
                  class="absolute inset-y-0 left-0 rounded-full transition-all duration-300"
                  :class="
                    getProgressBarClass(
                      subscription.weekly_usage_usd,
                      subscription.group.weekly_limit_usd
                    )
                  "
                  :style="{
                    width: getProgressWidth(
                      subscription.weekly_usage_usd,
                      subscription.group.weekly_limit_usd
                    )
                  }"
                ></div>
              </div>
              <p
                v-if="subscription.weekly_window_start"
                class="text-xs text-gray-500 dark:text-dark-400"
              >
                {{
                  t('userSubscriptions.resetIn', {
                    time: formatResetTime(subscription, 'weekly')
                  })
                }}
              </p>
            </div>

            <!-- Monthly Usage -->
            <div v-if="subscription.group?.monthly_limit_usd" class="space-y-2">
              <div class="flex items-center justify-between">
                <span class="text-sm font-medium text-gray-700 dark:text-gray-300">
                  {{ t('userSubscriptions.monthly') }}
                </span>
                <span class="text-sm text-gray-500 dark:text-dark-400">
                  ${{ (subscription.monthly_usage_usd || 0).toFixed(2) }} / ${{
                    subscription.group.monthly_limit_usd.toFixed(2)
                  }}
                </span>
              </div>
              <div class="relative h-2 overflow-hidden rounded-full bg-gray-200 dark:bg-dark-600">
                <div
                  class="absolute inset-y-0 left-0 rounded-full transition-all duration-300"
                  :class="
                    getProgressBarClass(
                      subscription.monthly_usage_usd,
                      subscription.group.monthly_limit_usd
                    )
                  "
                  :style="{
                    width: getProgressWidth(
                      subscription.monthly_usage_usd,
                      subscription.group.monthly_limit_usd
                    )
                  }"
                ></div>
              </div>
              <p
                v-if="subscription.monthly_window_start"
                class="text-xs text-gray-500 dark:text-dark-400"
              >
                {{
                  t('userSubscriptions.resetIn', {
                    time: formatResetTime(subscription, 'monthly')
                  })
                }}
              </p>
            </div>

            <!-- No limits configured - Unlimited badge -->
            <div
              v-if="
                !subscription.group?.daily_limit_usd &&
                !subscription.group?.weekly_limit_usd &&
                !subscription.group?.monthly_limit_usd
              "
              class="flex items-center justify-center rounded-xl bg-gradient-to-r from-emerald-50 to-teal-50 py-6 dark:from-emerald-900/20 dark:to-teal-900/20"
            >
              <div class="flex items-center gap-3">
                <span class="text-4xl text-emerald-600 dark:text-emerald-400">∞</span>
                <div>
                  <p class="text-sm font-medium text-emerald-700 dark:text-emerald-300">
                    {{ t('userSubscriptions.unlimited') }}
                  </p>
                  <p class="text-xs text-emerald-600/70 dark:text-emerald-400/70">
                    {{ t('userSubscriptions.unlimitedDesc') }}
                  </p>
                </div>
              </div>
            </div>
          </div>
        </div>
      </div>
    </div>

    <!-- Reset Quota Modal -->
    <Teleport to="body">
      <div
        v-if="resetModalVisible"
        class="fixed inset-0 z-50 flex items-center justify-center p-4"
        @click.self="resetModalVisible = false"
      >
        <!-- Backdrop -->
        <div class="absolute inset-0 bg-black/50 backdrop-blur-sm" @click="resetModalVisible = false"></div>

        <!-- Modal Content -->
        <div class="relative w-full max-w-md rounded-2xl bg-white p-6 shadow-xl dark:bg-dark-800">
          <!-- Header -->
          <div class="mb-4">
            <h3 class="text-lg font-semibold text-gray-900 dark:text-white">
              {{ t('userSubscriptions.resetQuotaTitle') }}
            </h3>
            <p class="mt-1 text-sm text-gray-500 dark:text-dark-400">
              {{ t('userSubscriptions.resetQuotaDesc') }}
            </p>
          </div>

          <!-- Loading -->
          <div v-if="resetOptionsLoading" class="flex justify-center py-8">
            <div class="h-6 w-6 animate-spin rounded-full border-2 border-primary-500 border-t-transparent"></div>
          </div>

          <!-- No Options -->
          <div v-else-if="!resetOptions || resetOptions.options.length === 0" class="py-8 text-center">
            <p class="text-sm text-gray-500 dark:text-dark-400">
              {{ t('userSubscriptions.resetQuotaNoOptions') }}
            </p>
          </div>

          <!-- Options List -->
          <div v-else class="space-y-3">
            <!-- Remaining days info -->
            <div class="mb-3 rounded-lg bg-gray-50 px-3 py-2 dark:bg-dark-700">
              <span class="text-xs text-gray-500 dark:text-dark-400">
                {{ formatRemainingDuration(resetOptions.expires_at) }}
              </span>
            </div>

            <!-- Plan options -->
            <div
              v-for="option in resetOptions.options"
              :key="option.plan_id"
              class="rounded-lg border p-3 transition-colors"
              :class="
                option.available
                  ? 'cursor-pointer border-gray-200 hover:border-primary-300 hover:bg-primary-50 dark:border-dark-600 dark:hover:border-primary-600 dark:hover:bg-primary-900/20'
                  : 'cursor-not-allowed border-gray-100 opacity-50 dark:border-dark-700'
              "
              @click="option.available && confirmReset(option)"
            >
              <div class="flex items-center justify-between">
                <div>
                  <div class="flex items-center gap-2">
                    <p class="text-sm font-medium text-gray-900 dark:text-white">
                      {{ option.plan_name }}
                    </p>
                    <span
                      v-if="option.warning === 'WASTEFUL_RESET'"
                      class="rounded-full bg-amber-100 px-2 py-0.5 text-[10px] font-semibold text-amber-700 dark:bg-amber-900/40 dark:text-amber-300"
                    >
                      {{ t('userSubscriptions.resetQuotaWastefulBadge') }}
                    </span>
                  </div>
                  <p class="mt-0.5 text-xs text-gray-500 dark:text-dark-400">
                    {{ t('userSubscriptions.resetQuotaCost', { days: option.cost_days }) }}
                  </p>
                </div>
                <div class="flex flex-wrap gap-1">
                  <span
                    v-for="reset in option.resets"
                    :key="reset"
                    class="rounded-full bg-blue-100 px-2 py-0.5 text-[10px] font-medium text-blue-700 dark:bg-blue-900/40 dark:text-blue-300"
                  >
                    {{ t(`userSubscriptions.reset${reset.charAt(0).toUpperCase() + reset.slice(1)}`) }}
                  </span>
                </div>
              </div>
              <p v-if="!option.available" class="mt-1 text-xs text-red-500 dark:text-red-400">
                {{ t('userSubscriptions.resetQuotaInsufficientDays', { days: resetOptionRequiredRemainingDays(option) }) }}
              </p>
            </div>
          </div>

          <!-- Close button -->
          <div class="mt-4 flex justify-end">
            <button
              class="rounded-lg px-4 py-2 text-sm font-medium text-gray-700 transition-colors hover:bg-gray-100 dark:text-gray-300 dark:hover:bg-dark-700"
              @click="resetModalVisible = false"
            >
              {{ t('common.cancel') }}
            </button>
          </div>
        </div>
      </div>
    </Teleport>

    <!-- Confirm Dialog -->
    <Teleport to="body">
      <div
        v-if="confirmDialogVisible"
        class="fixed inset-0 z-[60] flex items-center justify-center p-4"
        @click.self="confirmDialogVisible = false"
      >
        <!-- Backdrop -->
        <div class="absolute inset-0 bg-black/50 backdrop-blur-sm" @click="confirmDialogVisible = false"></div>

        <!-- Dialog Content -->
        <div class="relative w-full max-w-sm rounded-2xl bg-white p-6 shadow-xl dark:bg-dark-800">
          <h4 class="mb-2 text-base font-semibold text-gray-900 dark:text-white">
            {{ t('userSubscriptions.resetQuotaConfirm') }}
          </h4>
          <p class="mb-4 text-sm text-gray-600 dark:text-gray-300">
            {{ t('userSubscriptions.resetQuotaConfirmMsg', {
              days: selectedResetOption?.cost_days,
              resets: selectedResetOption?.resets.map(resetDimensionLabel).join(', ')
            }) }}
          </p>
          <div
            v-if="wastefulResetDimensions.length > 0"
            class="mb-4 rounded-lg border border-amber-200 bg-amber-50 px-3 py-2 text-sm text-amber-800 dark:border-amber-800/50 dark:bg-amber-900/20 dark:text-amber-200"
          >
            {{ t('userSubscriptions.resetQuotaWastefulWarning', { dimensions: wastefulResetDimensions.join('、') }) }}
          </div>
          <div class="flex justify-end gap-2">
            <button
              class="rounded-lg px-4 py-2 text-sm font-medium text-gray-700 transition-colors hover:bg-gray-100 dark:text-gray-300 dark:hover:bg-dark-700"
              :disabled="resetExecuting"
              @click="confirmDialogVisible = false"
            >
              {{ t('common.cancel') }}
            </button>
            <button
              class="rounded-lg bg-amber-500 px-4 py-2 text-sm font-semibold text-white transition-colors hover:bg-amber-600 disabled:opacity-50 dark:bg-amber-600 dark:hover:bg-amber-700"
              :disabled="resetExecuting"
              @click="executeReset"
            >
              <span v-if="resetExecuting" class="flex items-center gap-1">
                <span class="h-3 w-3 animate-spin rounded-full border border-white border-t-transparent"></span>
              </span>
              <span v-else>{{ t('userSubscriptions.resetQuotaConfirm') }}</span>
            </button>
          </div>
        </div>
      </div>
    </Teleport>
  </AppLayout>
</template>

<script setup lang="ts">
import { computed, ref, onMounted } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRouter } from 'vue-router'
import { useAppStore } from '@/stores/app'
import subscriptionsAPI from '@/api/subscriptions'
import { getResetOptions, resetQuota } from '@/api/subscriptions'
import type { ResetOption, ResetOptionsResponse } from '@/api/subscriptions'
import type { UserSubscription, SubscriptionUsableGroup } from '@/types'
import GroupBadge from '@/components/common/GroupBadge.vue'
import AppLayout from '@/components/layout/AppLayout.vue'
import Icon from '@/components/icons/Icon.vue'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import { formatDateTimeToMinute } from '@/utils/format'
import { hasPeakRate, formatPeakRateWindow, serverTimezoneLabel } from '@/utils/peak-rate'
import { platformBorderClass, platformBadgeClass, platformButtonClass, platformLabel } from '@/utils/platformColors'
import {
  getExpirationDateRelation,
  getRemainingDurationParts,
  getSubscriptionResetTime,
  isOneTimeDailyQuota,
  type RemainingDurationParts,
  type SubscriptionResetPeriod
} from '@/utils/subscriptionQuota'
import { getSubscriptionRemainingParts } from '@/utils/subscriptionTime'

function platformAccentDotClass(p: string): string {
  switch (p) {
    case 'anthropic': return 'bg-orange-500'
    case 'openai': return 'bg-emerald-500'
    case 'antigravity': return 'bg-purple-500'
    case 'kiro': return 'bg-purple-500'
    case 'gemini': return 'bg-blue-500'
    default: return 'bg-gray-400'
  }
}

const { t } = useI18n()
const router = useRouter()
const appStore = useAppStore()

function subscriptionUsableGroups(subscription: UserSubscription): SubscriptionUsableGroup[] {
  const ids = subscription.usable_group_ids ?? subscription.group?.extra?.subscription?.usable_group_ids ?? []
  if (ids.length === 0) return [{
    id: subscription.group_id,
    name: subscription.group?.name || t('payment.groupFallback', { id: subscription.group_id }),
    platform: subscription.group?.platform || '',
    status: subscription.group?.status || 'active',
  }]
  return ids.map(id => {
    const group = subscription.usable_groups?.find(group => group.id === id)
    return group ? { ...group, name: group.name || t('payment.groupFallback', { id }) } : { id, name: t('payment.groupFallback', { id }), platform: '', status: 'unavailable' }
  })
}

const subscriptions = ref<UserSubscription[]>([])
const loading = ref(true)

function subscriptionHasPeakRate(subscription: UserSubscription): boolean {
  return hasPeakRate(subscription.group)
}

function subscriptionPeakRateLabel(subscription: UserSubscription): string {
  return formatPeakRateWindow(subscription.group, serverTimezoneLabel(appStore.cachedPublicSettings?.server_utc_offset))
}

// Reset quota state
const resetModalVisible = ref(false)
const resetOptionsLoading = ref(false)
const resetOptions = ref<ResetOptionsResponse | null>(null)
const confirmDialogVisible = ref(false)
const selectedResetOption = ref<ResetOption | null>(null)
const resetExecuting = ref(false)
const currentResetGroupId = ref<number | null>(null)

function resetDimensionLabel(reset: string): string {
  return t(`userSubscriptions.reset${reset.charAt(0).toUpperCase() + reset.slice(1)}`)
}

const wastefulResetDimensions = computed(() => {
  if (selectedResetOption.value?.warning !== 'WASTEFUL_RESET') return []
  const reachedLimits = new Set(resetOptions.value?.reached_limits ?? [])
  return selectedResetOption.value.resets
    .filter((reset) => !reachedLimits.has(reset))
    .map(resetDimensionLabel)
})

async function loadSubscriptions() {
  try {
    loading.value = true
    subscriptions.value = await subscriptionsAPI.getMySubscriptions()
  } catch (error) {
    console.error('Failed to load subscriptions:', error)
    appStore.showError(t('userSubscriptions.failedToLoad'))
  } finally {
    loading.value = false
  }
}

async function openResetModal(subscription: UserSubscription) {
  currentResetGroupId.value = subscription.group_id
  resetModalVisible.value = true
  resetOptionsLoading.value = true
  resetOptions.value = null

  try {
    resetOptions.value = await getResetOptions(subscription.group_id)
  } catch (error) {
    console.error('Failed to load reset options:', error)
    appStore.showError(t('userSubscriptions.resetQuotaFailed'))
    resetModalVisible.value = false
  } finally {
    resetOptionsLoading.value = false
  }
}

function resetOptionAllowsDateCompensation(option: ResetOption): boolean {
  return option.resets.some(reset => reset === 'weekly' || reset === 'monthly')
}

function resetOptionRequiredRemainingDays(option: ResetOption): number {
  if (typeof option.required_remaining_days === 'number') return option.required_remaining_days
  return resetOptionAllowsDateCompensation(option) ? option.cost_days : option.cost_days + 1
}

function confirmReset(option: ResetOption) {
  selectedResetOption.value = option
  confirmDialogVisible.value = true
}

async function executeReset() {
  if (!selectedResetOption.value || !currentResetGroupId.value) return

  resetExecuting.value = true
  try {
    const result = await resetQuota(currentResetGroupId.value, selectedResetOption.value.plan_id)
    if (result.previous_expires_at && result.new_expires_at) {
      appStore.showSuccess(
        t('userSubscriptions.resetQuotaSuccessWithDates', {
          days: result.days_consumed,
          from: formatDateTimeToMinute(result.previous_expires_at),
          to: formatDateTimeToMinute(result.new_expires_at)
        })
      )
    } else {
      appStore.showSuccess(
        t('userSubscriptions.resetQuotaSuccess', { days: result.days_consumed })
      )
    }
    confirmDialogVisible.value = false
    resetModalVisible.value = false
    // Reload subscriptions to reflect updated usage
    await loadSubscriptions()
  } catch (error) {
    console.error('Failed to reset quota:', error)
    appStore.showError(t('userSubscriptions.resetQuotaFailed'))
  } finally {
    resetExecuting.value = false
  }
}

function getProgressWidth(used: number | undefined, limit: number | null | undefined): string {
  if (!limit || limit === 0) return '0%'
  const percentage = Math.min(((used || 0) / limit) * 100, 100)
  return `${percentage}%`
}

const QUOTA_RESET_USAGE_THRESHOLD = 0.95

function isResetThresholdReached(used: number | undefined, limit: number | null | undefined): boolean {
  return Boolean(limit && limit > 0 && (used || 0) >= limit * QUOTA_RESET_USAGE_THRESHOLD)
}

function isAnyResetThresholdReached(subscription: UserSubscription): boolean {
  const g = subscription.group
  if (!g) return false
  if (isResetThresholdReached(subscription.daily_usage_usd, g.daily_limit_usd)) return true
  if (isResetThresholdReached(subscription.weekly_usage_usd, g.weekly_limit_usd)) return true
  if (isResetThresholdReached(subscription.monthly_usage_usd, g.monthly_limit_usd)) return true
  return false
}

function getProgressBarClass(used: number | undefined, limit: number | null | undefined): string {
  if (!limit || limit === 0) return 'bg-gray-400'
  const percentage = ((used || 0) / limit) * 100
  if (percentage >= 90) return 'bg-red-500'
  if (percentage >= 70) return 'bg-orange-500'
  return 'bg-green-500'
}

function formatRemainingDuration(expiresAt: string): string {
  const duration = getSubscriptionRemainingParts(expiresAt)
  if (!duration) return t('userSubscriptions.status.expired')

  if (duration.totalMinutes <= 24 * 60) {
    if (duration.totalHours <= 0) {
      return t('userSubscriptions.remainingMinutes', { minutes: duration.minutes })
    }
    return t('userSubscriptions.remainingHoursMinutes', {
      hours: duration.totalHours,
      minutes: duration.minutes,
    })
  }

  return t('userSubscriptions.remainingDuration', {
    days: duration.days,
    hours: duration.hours,
  })
}

function formatExpirationDate(expiresAt: string): string {
  const now = new Date()
  const expires = new Date(expiresAt)
  const diff = expires.getTime() - now.getTime()
  const days = Math.ceil(diff / (1000 * 60 * 60 * 24))
  const relation = getExpirationDateRelation(expires, now)

  if (relation === null) return ''

  if (relation === 'expired') {
    return t('userSubscriptions.status.expired')
  }

  const dateStr = formatDateTimeToMinute(expires)

  if (relation === 'today') {
    return `${dateStr} (${t('common.today')})`
  }
  if (relation === 'tomorrow') {
    return `${dateStr} (${t('common.tomorrow')})`
  }

  return t('userSubscriptions.daysRemaining', { days }) + ` (${dateStr})`
}

function getExpirationClass(expiresAt: string): string {
  const now = new Date()
  const expires = new Date(expiresAt)
  const diff = expires.getTime() - now.getTime()
  const days = Math.ceil(diff / (1000 * 60 * 60 * 24))

  if (diff <= 0) return 'text-red-600 dark:text-red-400 font-medium'
  if (days <= 3) return 'text-red-600 dark:text-red-400'
  if (days <= 7) return 'text-orange-600 dark:text-orange-400'
  return 'text-gray-700 dark:text-gray-300'
}

function formatDurationParts(parts: RemainingDurationParts): string {
  if (parts.days > 0) {
    return `${parts.days}d ${parts.hours}h`
  }

  if (parts.hours > 0) {
    return `${parts.hours}h ${parts.minutes}m`
  }

  return `${parts.minutes}m`
}

function formatDailyUsageWindow(subscription: UserSubscription): string {
  if (isOneTimeDailyQuota(subscription) && subscription.expires_at) {
    const parts = getRemainingDurationParts(subscription.expires_at)
    if (!parts) return t('userSubscriptions.windowNotActive')
    return t('userSubscriptions.quotaEndsIn', { time: formatDurationParts(parts) })
  }

  return t('userSubscriptions.resetIn', {
    time: formatResetTime(subscription, 'daily')
  })
}

function formatResetTime(
  subscription: UserSubscription,
  period: SubscriptionResetPeriod
): string {
  const resetTime = getSubscriptionResetTime(subscription, period)
  if (!resetTime) return t('userSubscriptions.windowNotActive')

  const parts = getRemainingDurationParts(resetTime)
  return parts ? formatDurationParts(parts) : t('userSubscriptions.windowNotActive')
}

onMounted(() => {
  loadSubscriptions()
})
</script>
