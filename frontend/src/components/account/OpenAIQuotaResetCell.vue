<template>
  <div v-if="visible" class="space-y-1" data-testid="openai-quota-reset-cell">
    <!--
      Unified action row. Parents that already render their own "local query"
      affordance (e.g. AccountUsageCell's active-sampling refresh) pass it in
      via the #pre-actions slot so the user sees a single row of related
      buttons rather than two near-duplicate "查询" rows.

      The 5h / 7d window bars are deliberately NOT rendered here — the local
      active-sampling display (UsageProgressBar in AccountUsageCell) already
      owns that real estate. This cell queries Codex points and reset credits,
      and lets the operator consume a reset credit if needed.
    -->
    <div class="flex flex-wrap items-center gap-1.5">
      <slot name="pre-actions" />

      <button
        v-if="canQuery !== false"
        type="button"
        class="inline-flex items-center gap-0.5 rounded px-1.5 py-0.5 text-[10px] font-medium text-blue-600 transition-colors hover:bg-blue-50 disabled:cursor-not-allowed disabled:opacity-50 dark:text-blue-400 dark:hover:bg-blue-900/30"
        :disabled="loading || resetting || savingCredits"
        data-testid="quota-query"
        :title="countButtonTitle"
        @click="handleQuery()"
      >
        <svg
          class="h-2.5 w-2.5"
          :class="{ 'animate-spin': loading }"
          fill="none"
          stroke="currentColor"
          viewBox="0 0 24 24"
        >
          <path
            stroke-linecap="round"
            stroke-linejoin="round"
            stroke-width="2"
            d="M4 4v5h.582m15.356 2A8.001 8.001 0 004.582 9m0 0H9m11 11v-5h-.581m0 0a8.003 8.003 0 01-15.357-2m15.357 2H15"
          />
        </svg>
        {{ t('admin.accounts.openaiQuotaReset.count') }}<span v-if="hasResetCount"> {{ availableResetCount }}</span>
      </button>
      <span v-else-if="source && hasResetCount" class="text-[10px] text-gray-500 dark:text-gray-400">
        {{ t('admin.accounts.openaiQuotaReset.count') }} {{ availableResetCount }}
      </span>

      <button
        v-if="!readOnly && source?.can_reset_quota !== false"
        type="button"
        class="inline-flex items-center gap-0.5 rounded px-1.5 py-0.5 text-[10px] font-medium text-orange-600 transition-colors hover:bg-orange-50 disabled:cursor-not-allowed disabled:opacity-50 dark:text-orange-400 dark:hover:bg-orange-900/30"
        :disabled="resetting || loading || savingCredits || !canReset"
        data-testid="quota-reset"
        :title="resetButtonTitle"
        @click="openResetConfirm"
      >
        <svg
          class="h-2.5 w-2.5"
          :class="{ 'animate-spin': resetting }"
          fill="none"
          stroke="currentColor"
          viewBox="0 0 24 24"
        >
          <path
            stroke-linecap="round"
            stroke-linejoin="round"
            stroke-width="2"
            d="M20 12a8 8 0 11-2.343-5.657L20 8m0 0V4m0 4h-4"
          />
        </svg>
        {{ t('admin.accounts.openaiQuotaReset.reset') }}
      </button>

      <button
        v-if="!readOnly && source?.can_set_credits !== false && supportsOpenAICredits(account) && creditsLabel !== null"
        type="button"
        data-testid="openai-credits-toggle"
        class="inline-flex cursor-pointer items-center gap-0.5 rounded px-1.5 py-0.5 text-[10px] font-medium text-emerald-700 transition-colors enabled:hover:bg-emerald-50 enabled:active:bg-emerald-100 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-emerald-500 disabled:cursor-not-allowed disabled:opacity-50 dark:text-emerald-300 dark:enabled:hover:bg-emerald-900/30 dark:enabled:active:bg-emerald-900/50"
        :disabled="savingCredits || loading || resetting"
        :aria-pressed="allowCredits"
        :aria-busy="savingCredits"
        :title="t(allowCredits ? 'admin.accounts.openaiCredits.disableHint' : 'admin.accounts.openaiCredits.enableHint')"
        @click="toggleCredits"
      >
        <Icon
          :name="allowCredits ? 'check' : 'ban'"
          :class="{ 'text-red-600 dark:text-red-400': !allowCredits }"
          size="xs"
          aria-hidden="true"
        />
        {{ t('admin.accounts.openaiCredits.points') }} {{ creditsLabel }}
      </button>

      <span v-if="(readOnly || source?.can_set_credits === false) && creditsLabel !== null && (readOnly || supportsOpenAICredits(account))" class="text-[10px] font-medium text-emerald-700 dark:text-emerald-300">
        {{ t('admin.accounts.openaiCredits.points') }} {{ creditsLabel }}
      </span>
      <OpenAIReferralCell
        v-if="!readOnly && source?.can_read_referral !== false"
        :account="account"
        :shadow-id="shadowId"
        :can-send-invite="source?.can_send_referral"
        :can-query-referral="source?.can_query_referral"
        :can-query-quota="canQuery"
        @resources-updated="emit('resources-updated', account.id, false)"
      />
    </div>

    <div
      v-if="autoResetState"
      class="flex flex-wrap items-center gap-1 text-[10px]"
      data-testid="auto-reset-credit-state"
    >
      <span
        class="inline-flex items-center rounded px-1.5 py-0.5 font-medium"
        :class="autoResetStateClass"
      >
        {{ autoResetStateLabel }}
        <span v-if="autoResetState.trigger_window" class="ml-1 tabular-nums">
          {{ autoResetState.trigger_window }}
        </span>
      </span>
      <span v-if="autoResetState.checked_at" class="text-gray-500 dark:text-gray-400">
        {{ formatResetCreditExpiry(autoResetState.checked_at, 'short') }}
      </span>
      <span
        v-if="autoResetState.error_code"
        class="max-w-full truncate text-red-600 dark:text-red-400"
        :title="autoResetState.error_code"
      >
        {{ autoResetState.error_code }}
      </span>
    </div>

    <div v-if="primaryResetCreditExpiry" class="space-y-1">
      <div class="flex flex-wrap items-center gap-1">
        <span
          class="inline-flex max-w-full items-center rounded bg-gray-100 px-1.5 py-0.5 text-[10px] leading-4 text-gray-600 tabular-nums dark:bg-dark-800 dark:text-gray-300"
          :title="t('admin.accounts.openaiQuotaReset.expiresAtFull', { time: formatResetCreditExpiry(primaryResetCreditExpiry, 'full') })"
        >
          {{ t('admin.accounts.openaiQuotaReset.expiresAt', { time: formatResetCreditExpiry(primaryResetCreditExpiry, 'short') }) }}
        </span>
        <button
          v-if="hiddenResetCreditCount > 0"
          type="button"
          data-testid="reset-credit-expiry-toggle"
          class="inline-flex items-center rounded-full bg-gray-100 px-1.5 py-0.5 text-[10px] font-medium leading-4 text-gray-600 transition-colors hover:bg-gray-200 dark:bg-dark-800 dark:text-gray-300 dark:hover:bg-dark-700"
          :aria-expanded="showResetCreditDetails"
          :aria-label="resetCreditDetailsToggleLabel"
          :title="resetCreditDetailsTitle"
          @click="toggleResetCreditDetails"
        >
          +{{ hiddenResetCreditCount }}
        </button>
      </div>

      <div
        v-if="showResetCreditDetails && resetCreditExpirations.length > 1"
        data-testid="reset-credit-expiry-details"
        class="inline-grid max-w-full gap-0.5 rounded border border-gray-200 bg-white px-1.5 py-1 text-[10px] leading-4 text-gray-600 shadow-sm dark:border-dark-700 dark:bg-dark-900 dark:text-gray-300"
      >
        <span class="sr-only">{{ t('admin.accounts.openaiQuotaReset.expirationDetails') }}</span>
        <span
          v-for="(expiresAt, index) in resetCreditExpirations"
          :key="`${expiresAt}-${index}`"
          class="flex min-w-0 items-center gap-1 tabular-nums"
          :title="t('admin.accounts.openaiQuotaReset.expiresAtFull', { time: formatResetCreditExpiry(expiresAt, 'full') })"
        >
          <span class="h-1 w-1 shrink-0 rounded-full bg-gray-400 dark:bg-dark-500" />
          <span class="truncate">{{ formatResetCreditExpiry(expiresAt, 'short') }}</span>
        </span>
      </div>
    </div>

    <!-- Error / success feedback -->
    <div
      v-if="error"
      class="text-[10px] text-red-600 dark:text-red-400"
      :title="error"
    >
      {{ truncatedError }}
    </div>
    <div
      v-else-if="resetWarning"
      class="text-[10px] text-amber-600 dark:text-amber-400"
    >
      {{ resetWarning }}
    </div>
    <div
      v-else-if="resetMessage"
      class="text-[10px] text-emerald-600 dark:text-emerald-400"
    >
      {{ resetMessage }}
    </div>

    <ConfirmDialog
      :show="showResetConfirm"
      :title="source ? `${t('admin.accounts.openaiQuotaReset.confirmTitle')} · ${account.name}` : t('admin.accounts.openaiQuotaReset.confirmTitle')"
      :message="t('admin.accounts.openaiQuotaReset.confirmMessage', { count: availableResetCount })"
      :confirm-text="t('admin.accounts.openaiQuotaReset.reset')"
      :cancel-text="t('common.cancel')"
      danger
      @confirm="confirmReset"
      @cancel="showResetConfirm = false"
    />
  </div>
</template>

<script setup lang="ts">
import { ref, computed, watch, onBeforeUnmount } from 'vue'
import { useI18n } from 'vue-i18n'
import type { Account, OpenAICreditsSnapshot, OpenAIUsageSource } from '@/types'
import { isOpenAIWebAccount, readOpenAIOAuthResourceSnapshot, supportsOpenAICredits, type OpenAIUsageResourceAccount } from '@/utils/openaiWebAccount'
import {
  refreshOpenAIQuota,
  resetOpenAIQuota,
  setOpenAIAllowCredits,
  type OpenAIQuotaUsage,
  type OpenAIQuotaResetResult
} from '@/api/admin/accounts'
import ConfirmDialog from '@/components/common/ConfirmDialog.vue'
import Icon from '@/components/icons/Icon.vue'
import OpenAIReferralCell from '@/components/account/OpenAIReferralCell.vue'

const props = withDefaults(defineProps<{
  account: OpenAIUsageResourceAccount
  usageCreditsSnapshot?: OpenAICreditsSnapshot | null
  readOnly?: boolean
  canQuery?: boolean
  source?: OpenAIUsageSource
  shadowId?: number
  resetCountStale?: boolean
}>(), { canQuery: true })

const emit = defineEmits<{
  'account-updated': [account: Account]
  'resources-updated': [parentID: number, refreshUsage: boolean]
  'reset-count-stale': [parentID: number, stale: boolean]
}>()

let generation = 0
let hasLiveResult = false
onBeforeUnmount(() => { ++generation })

const { t } = useI18n()

// Match the quota/referral service's OAuth and Web credential support.
const visible = computed(() => props.account.platform === 'openai' && (props.account.type === 'oauth' || isOpenAIWebAccount(props.account)))

const loading = ref(false)
const resetting = ref(false)
const error = ref<string | null>(null)
const data = ref<OpenAIQuotaUsage | null>(null)
const cachedData = ref<OpenAIQuotaUsage | null>(null)
const resetMessage = ref<string | null>(null)
const resetWarning = ref<string | null>(null)
const showResetConfirm = ref(false)
const showResetCreditDetails = ref(false)

type AutoResetCreditState = NonNullable<NonNullable<Account['extra']>['codex_auto_reset_credit_state']>
const validAutoResetStatuses = new Set(['checking', 'available', 'resetting', 'success', 'no_credit', 'failed'])
const autoResetState = computed<AutoResetCreditState | null>(() => {
  if (props.readOnly || props.account.extra?.auto_reset_credit_enabled !== true) return null
  const state = props.account.extra?.codex_auto_reset_credit_state
  if (!state || typeof state !== 'object' || !validAutoResetStatuses.has(String(state.status))) return null
  return state
})
const autoResetStateLabel = computed(() => {
  if (!autoResetState.value?.status) return ''
  const keyByStatus: Record<string, string> = {
    checking: 'checking',
    available: 'available',
    resetting: 'resetting',
    success: 'success',
    no_credit: 'noCredit',
    failed: 'failed'
  }
  return t(`admin.accounts.openaiQuotaReset.autoStatus.${keyByStatus[autoResetState.value.status]}`)
})
const autoResetStateClass = computed(() => {
  switch (autoResetState.value?.status) {
    case 'available':
      return 'bg-blue-50 text-blue-700 dark:bg-blue-900/30 dark:text-blue-300'
    case 'success':
      return 'bg-emerald-50 text-emerald-700 dark:bg-emerald-900/30 dark:text-emerald-300'
    case 'no_credit':
    case 'failed':
      return 'bg-red-50 text-red-700 dark:bg-red-900/30 dark:text-red-300'
    case 'resetting':
      return 'bg-orange-50 text-orange-700 dark:bg-orange-900/30 dark:text-orange-300'
    default:
      return 'bg-gray-100 text-gray-600 dark:bg-dark-800 dark:text-gray-300'
  }
})

// Rehydrate the card from the persisted snapshot. Credits that already expired
// are dropped and the count is clamped to what remains: the snapshot has no
// freshness signal, so an unfiltered read would offer to consume credits that no
// longer exist. A snapshot claiming credits with no usable expiration left is
// treated as absent, which keeps the reset button gated on a live query.
const readCachedResetCredits = (account: OpenAIUsageResourceAccount): OpenAIQuotaUsage | null => {
  if (props.readOnly || props.resetCountStale) return null
  const cached = readOpenAIOAuthResourceSnapshot(account, 'codex_reset_credit_snapshot')
  if (!cached || typeof cached !== 'object' || Array.isArray(cached)) return null

  const { available_count: count, credits: rawCredits } = cached as {
    available_count?: unknown
    credits?: unknown
  }
  if (typeof count !== 'number' || !Number.isFinite(count)) return null

  const now = Date.now()
  const credits: { expires_at?: string }[] = []
  if (Array.isArray(rawCredits)) {
    for (const credit of rawCredits) {
      if (!credit || typeof credit !== 'object') continue
      const expiresAt = (credit as { expires_at?: unknown }).expires_at
      if (typeof expiresAt !== 'string' || expiresAt.trim() === '') continue
      const expiryTime = new Date(expiresAt).getTime()
      // Unparsable timestamps are kept: they are already rendered verbatim and
      // dropping them would silently understate the available count.
      if (!Number.isNaN(expiryTime) && expiryTime <= now) continue
      credits.push({ expires_at: expiresAt })
    }
  }
  const availableCount = Math.min(Math.max(count, 0), credits.length)
  // A snapshot that claimed credits but has none left is no longer informative;
  // report "unknown" so the operator re-queries instead of trusting it.
  if (count > 0 && availableCount <= 0) return null
  return {
    fetched_at: 0,
    rate_limit_reset_credits: {
      available_count: availableCount,
      credits
    }
  }
}

cachedData.value = readCachedResetCredits(props.account)
data.value = cachedData.value
watch(() => props.resetCountStale, (stale) => {
  if (!stale) return
  ++generation
  loading.value = false
  resetting.value = false
  cachedData.value = null
  if (data.value) data.value = { ...data.value, rate_limit_reset_credits: undefined }
  showResetConfirm.value = false
})
watch(() => JSON.stringify(readOpenAIOAuthResourceSnapshot(props.account, 'codex_reset_credit_snapshot')), () => {
  if ((!props.source && !props.account.siwc_shadow_id) || loading.value || resetting.value) return
  cachedData.value = readCachedResetCredits(props.account)
  data.value = cachedData.value
  if (!data.value) showResetConfirm.value = false
})

const savingCredits = ref(false)
const allowCredits = ref(props.account.extra?.openai_allow_credits === true)
let creditsGeneration = 0
onBeforeUnmount(() => { ++creditsGeneration })
watch(() => props.account.extra?.openai_allow_credits, value => {
  allowCredits.value = value === true
})

// Keep credits independent from reset-credit details: a WHAM observation does
// not refresh the separate reset-credit endpoint. Retain the newest observation
// even when an older request or account-list response arrives later.
const creditsObservationOrder = (snapshot: OpenAICreditsSnapshot): bigint => {
  const nanos = snapshot.observed_at_unix_nano
  if (typeof nanos === 'string' && /^[1-9]\d{0,19}$/.test(nanos)) return BigInt(nanos)
  // Legacy snapshots retain their original seconds precision.
  return BigInt(Math.trunc(snapshot.fetched_at)) * 1_000_000_000n
}
const latestCredits = ref<OpenAICreditsSnapshot | null>(null)
const accountCreditsSnapshot = computed(() => props.readOnly ? undefined : readOpenAIOAuthResourceSnapshot(props.account, 'codex_credits_snapshot'))
let previousAccountUsageSnapshot: OpenAICreditsSnapshot | null | undefined
watch(
  () => [props.account.id, accountCreditsSnapshot.value, props.usageCreditsSnapshot, data.value] as const,
  ([id, cached, usage, live], previous) => {
    if (previous && id !== previous[0]) {
      latestCredits.value = null
      previousAccountUsageSnapshot = previous[2]
    }
    if (props.account.platform !== 'openai' || props.account.type !== 'oauth') return
    const currentUsage = usage === previousAccountUsageSnapshot ? null : usage
    for (const snapshot of [cached, currentUsage, hasLiveResult ? live : null]) {
      if (!snapshot || !Number.isFinite(snapshot.fetched_at) || snapshot.fetched_at <= 0) continue
      if (!latestCredits.value || creditsObservationOrder(snapshot) > creditsObservationOrder(latestCredits.value)) {
        latestCredits.value = { fetched_at: snapshot.fetched_at, observed_at_unix_nano: snapshot.observed_at_unix_nano, credits: snapshot.credits ?? null }
      }
    }
  },
  { immediate: true }
)

const creditsLabel = computed(() => {
  const credits = props.account.platform === 'openai' && props.account.type === 'oauth' && latestCredits.value
    ? latestCredits.value.credits
    : data.value?.credits ?? accountCreditsSnapshot.value?.credits
  if (!credits) return null
  if (credits.unlimited === true) return t('admin.accounts.openaiCredits.unlimited')
  const raw = credits.balance
  if (raw != null && String(raw).trim() !== '') {
    if (typeof raw !== 'string' && typeof raw !== 'number') return null
    if (!/^[+-]?(?:\d+(?:\.\d*)?|\.\d+)(?:e[+-]?\d+)?$/i.test(String(raw).trim())) return null
    const balance = Number(raw)
    return Number.isFinite(balance) && balance > 0 ? String(Math.trunc(balance)) : null
  }
  return credits.has_credits === true ? t('admin.accounts.openaiCredits.available') : null
})

const shadowArgs = (): [] | [number] => props.shadowId === undefined ? [] : [props.shadowId]

const toggleCredits = async () => {
  if (props.readOnly || props.source?.can_set_credits === false || savingCredits.value || loading.value || resetting.value || !supportsOpenAICredits(props.account)) return
  const accountID = props.account.id
  const request = ++creditsGeneration
  const current = () => request === creditsGeneration && props.account.id === accountID
  savingCredits.value = true
  error.value = null
  try {
    if (props.shadowId !== undefined) {
      const result = await setOpenAIAllowCredits(accountID, !allowCredits.value, props.shadowId)
      if (!current()) return
      allowCredits.value = result.allow_credits
      emit('resources-updated', accountID, false)
    } else {
      const account = await setOpenAIAllowCredits(accountID, !allowCredits.value)
      if (!current()) return
      allowCredits.value = account.extra?.openai_allow_credits === true
      emit('account-updated', account)
    }
  } catch (e) {
    if (current()) error.value = extractErrorMessage(e)
  } finally {
    if (current()) savingCredits.value = false
  }
}

const isShadow = computed(() => props.account.parent_account_id != null)
const isExcelShadow = computed(() => isShadow.value && props.account.upstream_protocol === 'excel')
const isRestrictedShadow = computed(() => isShadow.value && !isExcelShadow.value)

const hasResetCount = computed(() => data.value?.rate_limit_reset_credits != null || (isShadow.value && data.value != null))
const availableResetCount = computed(() => data.value?.rate_limit_reset_credits?.available_count ?? 0)
// Prefer the live payload and fall back to the persisted snapshot only when the
// live state is unknown, so the count and the expirations never come from two
// different generations of the same data.
const resetCreditExpirations = computed(() =>
  ((data.value ?? cachedData.value)?.rate_limit_reset_credits?.credits ?? [])
    .map((credit) => credit.expires_at?.trim() ?? '')
    .filter((expiresAt) => expiresAt.length > 0)
    .sort(compareResetCreditExpiry)
)
const primaryResetCreditExpiry = computed(() => resetCreditExpirations.value[0] ?? '')
const hiddenResetCreditCount = computed(() => Math.max(resetCreditExpirations.value.length - 1, 0))
const canReset = computed(() => !props.readOnly && props.source?.can_reset_quota !== false && availableResetCount.value > 0 && !isRestrictedShadow.value)

const resetCreditDetailsTitle = computed(() =>
  resetCreditExpirations.value
    .map((expiresAt) => formatResetCreditExpiry(expiresAt, 'full'))
    .join('\n')
)

const resetCreditDetailsToggleLabel = computed(() => {
  if (showResetCreditDetails.value) {
    return t('admin.accounts.openaiQuotaReset.collapseExpirations')
  }
  return t('admin.accounts.openaiQuotaReset.expandExpirations', { count: hiddenResetCreditCount.value })
})

const resetButtonTitle = computed(() => {
  if (isRestrictedShadow.value) return t('admin.accounts.openaiQuotaReset.resetTooltipShadow')
  if (!data.value) return t('admin.accounts.openaiQuotaReset.resetTooltipNeedQuery')
  if (!canReset.value) return t('admin.accounts.openaiQuotaReset.resetTooltipNoCredits')
  return t('admin.accounts.openaiQuotaReset.resetTooltipReady')
})

// "次数" button doubles as the upstream-query trigger and the count display.
// Tooltip differs between "click to load" (no data yet) and "click to refresh".
const countButtonTitle = computed(() => {
  if (!data.value) return t('admin.accounts.openaiQuotaReset.countTooltipLoad')
  return t('admin.accounts.openaiQuotaReset.countTooltipRefresh')
})

const truncatedError = computed(() => {
  if (!error.value) return ''
  return error.value.length > 80 ? `${error.value.slice(0, 80)}…` : error.value
})

const getResetCreditExpiryTime = (value: string): number => {
  const time = new Date(value).getTime()
  return Number.isNaN(time) ? Number.POSITIVE_INFINITY : time
}

const compareResetCreditExpiry = (a: string, b: string): number => {
  const diff = getResetCreditExpiryTime(a) - getResetCreditExpiryTime(b)
  if (diff !== 0) return diff
  return a.localeCompare(b)
}

const formatResetCreditExpiry = (value: string, style: 'short' | 'full'): string => {
  const date = new Date(value)
  if (Number.isNaN(date.getTime())) return value

  const options: Intl.DateTimeFormatOptions = {
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit'
  }
  if (style === 'full') {
    options.year = 'numeric'
  }

  return new Intl.DateTimeFormat(undefined, options).format(date)
}

const extractErrorMessage = (e: unknown): string => {
  // The project's axios response interceptor (api/client.ts) flattens server
  // errors into { status, code, message, reason, ... } and re-rejects them, so
  // the message lives at the top level rather than under .response.data. Fall
  // back to the raw axios shape for the cancellation/network branches that
  // bypass the flattening, and finally to the generic i18n string.
  const err = e as {
    message?: string
    reason?: string
    response?: { data?: { message?: string; error?: string } }
  }
  return (
    err?.message ||
    err?.reason ||
    err?.response?.data?.message ||
    err?.response?.data?.error ||
    t('common.error')
  )
}

const toggleResetCreditDetails = () => {
  if (hiddenResetCreditCount.value <= 0) return
  showResetCreditDetails.value = !showResetCreditDetails.value
}

const handleQuery = async () => {
  if (!props.canQuery || loading.value || resetting.value || savingCredits.value) return
  const accountID = props.account.id
  const request = ++generation
  const current = () => request === generation && props.account.id === accountID
  loading.value = true
  error.value = null
  resetMessage.value = null
  resetWarning.value = null
  showResetCreditDetails.value = false
  try {
    const result = await refreshOpenAIQuota(accountID, ...shadowArgs())
    if (!current()) return
    hasLiveResult = true
    // The upstream read succeeded even when the snapshot write was rejected, so
    // the live count is always adopted. Only the persisted view is left alone,
    // which keeps the displayed expirations consistent with what is stored.
    data.value = result
    if (result.cache_persisted) {
      cachedData.value = result
      if (result.rate_limit_reset_credits) emit('reset-count-stale', accountID, false)
    } else {
      resetWarning.value = t('admin.accounts.openaiQuotaReset.refreshCachePersistFailed')
    }
    if (result.cache_persisted || result.credits_cache_persisted) emit('resources-updated', accountID, false)
  } catch (e) {
    if (!current()) return
    error.value = extractErrorMessage(e)
  } finally {
    if (current()) loading.value = false
  }
}

const openResetConfirm = () => {
  if (resetting.value || loading.value || savingCredits.value) return
  if (!canReset.value) {
    error.value = t('admin.accounts.openaiQuotaReset.noCreditsAvailable')
    return
  }
  showResetConfirm.value = true
}

const confirmReset = async () => {
  showResetConfirm.value = false
  if (resetting.value || loading.value || savingCredits.value) return
  if (!canReset.value) {
    error.value = t('admin.accounts.openaiQuotaReset.noCreditsAvailable')
    return
  }
  resetting.value = true
  const accountID = props.account.id
  const request = ++generation
  const current = () => request === generation && props.account.id === accountID
  error.value = null
  resetMessage.value = null
  resetWarning.value = null
  try {
    const result: OpenAIQuotaResetResult = await resetOpenAIQuota(accountID, ...shadowArgs())
    if (!current()) return
    hasLiveResult = true
    showResetCreditDetails.value = false
    if (result.cache_refreshed && result.quota) {
      data.value = result.quota
      cachedData.value = result.quota
    } else {
      // A credit was consumed but the post-reset count could not be read back.
      // Whatever we still hold is one generation stale, so report the count as
      // unknown instead of letting a second consumption start from stale data.
      data.value = null
    }
    emit('reset-count-stale', accountID, !result.cache_refreshed || !result.quota?.rate_limit_reset_credits)
    if (result.account) emit('account-updated', result.account)
    else emit('resources-updated', accountID, true)

    if (result.warning_code === 'reset_credit_cache_refresh_failed') {
      resetWarning.value = t('admin.accounts.openaiQuotaReset.resetCacheRefreshFailed')
    } else if (result.warning_code === 'account_state_recovery_failed') {
      resetWarning.value = t('admin.accounts.openaiQuotaReset.resetAccountRecoveryFailed')
    } else if (result.warning_code === 'account_state_refresh_failed') {
      resetWarning.value = t('admin.accounts.openaiQuotaReset.resetAccountRefreshFailed')
    } else {
      resetMessage.value = t('admin.accounts.openaiQuotaReset.resetSuccess', {
        windows: result.windows_reset
      })
    }
  } catch (e) {
    if (!current()) return
    error.value = extractErrorMessage(e)
  } finally {
    if (current()) resetting.value = false
  }
}

watch(
  () => props.account.id,
  () => {
    ++generation
    ++creditsGeneration
    savingCredits.value = false
    allowCredits.value = props.account.extra?.openai_allow_credits === true
    hasLiveResult = false
    // Account row may be reused across paginated lists; reset local state.
    cachedData.value = readCachedResetCredits(props.account)
    data.value = cachedData.value
    error.value = null
    resetMessage.value = null
    resetWarning.value = null
    loading.value = false
    resetting.value = false
    showResetConfirm.value = false
    showResetCreditDetails.value = false
  },
  { flush: 'sync' }
)

watch(() => readOpenAIOAuthResourceSnapshot(props.account, 'codex_reset_credit_snapshot'), () => {
  if (hasLiveResult || loading.value || resetting.value) return
  cachedData.value = readCachedResetCredits(props.account)
  data.value = cachedData.value
})

watch(
  resetCreditExpirations,
  () => {
    if (hiddenResetCreditCount.value <= 0) {
      showResetCreditDetails.value = false
    }
  }
)
</script>
