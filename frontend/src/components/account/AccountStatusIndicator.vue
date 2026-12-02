<template>
  <div class="flex items-center gap-2">
    <!-- Main Rate Limit Display - Two-line layout -->
    <div v-if="mainRateLimit" class="flex flex-col items-center gap-1">
      <span class="badge text-xs badge-warning">{{ t('admin.accounts.status.rateLimited') }}</span>
      <span class="text-[11px] text-gray-400 dark:text-gray-500">{{ rateLimitResumeText }}</span>
    </div>

    <!-- Overload Display (529) - Two-line layout -->
    <div v-else-if="isOverloaded" class="flex flex-col items-center gap-1">
      <span class="badge text-xs badge-danger">{{ t('admin.accounts.status.overloaded') }}</span>
      <span class="text-[11px] text-gray-400 dark:text-gray-500">{{ overloadCountdown }}</span>
    </div>

    <!-- Main Status Badge (shown when not rate limited/overloaded) -->
    <template v-else>
      <div v-if="isTempUnschedulable" class="flex flex-col items-center gap-1">
        <button
          type="button"
          :class="['badge text-xs', statusClass, 'cursor-pointer']"
          :title="t('admin.accounts.status.viewTempUnschedDetails')"
          @click="handleTempUnschedClick"
        >
          {{ statusText }}
        </button>
        <span class="max-w-[180px] text-center text-[11px] leading-4 text-gray-500 dark:text-gray-400">
          {{ tempUnschedRecoveryText }}
        </span>
      </div>
      <span v-else :class="['badge text-xs', statusClass]">
        {{ statusText }}
      </span>
    </template>

    <!-- Error Info Indicators -->
    <HelpTooltip
      v-for="indicator in errorIndicators"
      :key="indicator.source"
      trigger="both"
      interactive
      constrain-to-viewport
      trigger-class="inline-flex items-center"
      width-class="w-80"
      :data-testid="`${indicator.source}-credential-status`"
    >
      <template #trigger="{ expanded, tooltipId, toggle }">
        <button
          :id="`${tooltipId}-trigger`"
          type="button"
          :aria-label="t('admin.accounts.status.error')"
          :aria-expanded="expanded"
          :aria-controls="tooltipId"
          aria-haspopup="dialog"
          @click.stop="toggle"
        >
          <svg
            class="h-4 w-4 cursor-help text-red-500 transition-colors hover:text-red-600 dark:text-red-400 dark:hover:text-red-300"
            fill="none"
            viewBox="0 0 24 24"
            stroke="currentColor"
            stroke-width="2"
          >
            <path
              stroke-linecap="round"
              stroke-linejoin="round"
              d="M9.879 7.519c1.171-1.025 3.071-1.025 4.242 0 1.172 1.025 1.172 2.687 0 3.712-.203.179-.43.326-.67.442-.745.361-1.45.999-1.45 1.827v.75M21 12a9 9 0 11-18 0 9 9 0 0118 0zm-9 5.25h.008v.008H12v-.008z"
            />
          </svg>
        </button>
      </template>
      <div class="whitespace-pre-wrap [overflow-wrap:anywhere]">{{ indicator.message }}</div>
    </HelpTooltip>

    <!-- Main or compact account-level rate limit indicator -->
    <HelpTooltip
      v-if="mainRateLimit || isCompactAccountRateLimited"
      trigger="both"
      interactive
      constrain-to-viewport
      trigger-class="inline-flex items-center"
      :width-class="isCompactAccountRateLimited ? 'w-max' : 'w-56'"
    >
      <template #trigger="{ expanded, tooltipId, toggle }">
        <button
          :id="`${tooltipId}-trigger`"
          type="button"
          :aria-expanded="expanded"
          :aria-controls="tooltipId"
          aria-haspopup="dialog"
          :class="[
            'inline-flex items-center gap-1 rounded px-1.5 py-0.5 text-xs font-medium',
            mainRateLimit?.source === 'credits_billing'
              ? 'bg-sky-100 text-sky-700 dark:bg-sky-900/30 dark:text-sky-400'
              : 'bg-amber-100 text-amber-700 dark:bg-amber-900/30 dark:text-amber-400'
          ]"
          @click.stop="toggle"
        >
          <Icon :name="mainRateLimit?.source === 'credits_billing' ? 'creditCard' : 'exclamationTriangle'" size="xs" :stroke-width="2" />
          {{ mainRateLimit?.source === 'credits_billing' ? t('admin.accounts.status.creditsBilling') : isCompactAccountRateLimited ? `${t('admin.accounts.status.textModels')} 429` : '429' }}
          <span v-if="isCompactAccountRateLimited" class="text-[10px] opacity-70">{{ formatCountdown(account.rate_limit_reset_at) }}</span>
        </button>
      </template>
      <div :class="isCompactAccountRateLimited ? 'overflow-x-auto whitespace-nowrap' : undefined">{{ rateLimitTooltip }}</div>
    </HelpTooltip>

    <!-- Model Status Indicators -->
    <div
      v-if="activeModelStatuses.length > 0"
      :class="[
        activeModelStatuses.length <= 4
          ? 'flex flex-col gap-1'
          : activeModelStatuses.length <= 8
            ? 'columns-2 gap-x-2'
            : 'columns-3 gap-x-2'
      ]"
    >
      <HelpTooltip
        v-for="item in activeModelStatuses"
        :key="item.key"
        trigger="both"
        interactive
        constrain-to-viewport
        trigger-class="mb-1 break-inside-avoid"
        width-class="w-80"
      >
        <template #trigger="{ expanded, tooltipId, toggle }">
          <button
            :id="`${tooltipId}-trigger`"
            type="button"
            :aria-expanded="expanded"
            :aria-controls="tooltipId"
            aria-haspopup="dialog"
            class="inline-flex text-left"
            :data-model-status="item.kind"
            @click.stop="toggle"
          >
            <!-- 积分已用尽 -->
            <span
              v-if="item.kind === 'credits_exhausted'"
              class="inline-flex items-center gap-1 rounded bg-red-100 px-1.5 py-0.5 text-xs font-medium text-red-700 dark:bg-red-900/30 dark:text-red-400"
            >
              <Icon name="exclamationTriangle" size="xs" :stroke-width="2" />
              {{ t('admin.accounts.status.creditsExhausted') }}
              <span class="text-[10px] opacity-70">{{ formatCountdown(item.reset_at) }}</span>
            </span>
            <!-- 正在走积分（模型限流但积分可用）-->
            <span
              v-else-if="item.kind === 'credits_active'"
              class="inline-flex items-center gap-1 rounded bg-amber-100 px-1.5 py-0.5 text-xs font-medium text-amber-700 dark:bg-amber-900/30 dark:text-amber-400"
            >
              <span>⚡</span>
              {{ formatScopeName(item.model) }}
              <span class="text-[10px] opacity-70">{{ formatCountdown(item.reset_at) }}</span>
            </span>
            <!-- Model cooldown -->
            <span
              v-else
              class="inline-flex items-center gap-1 rounded bg-purple-100 px-1.5 py-0.5 text-xs font-medium text-purple-700 dark:bg-purple-900/30 dark:text-purple-400"
            >
              <Icon name="exclamationTriangle" size="xs" :stroke-width="2" />
              {{ formatScopeName(item.model) }}
              <span v-if="item.lmPhase">{{ t(`admin.accounts.tempUnschedulable.${item.lmPhase === 'confirmed' ? 'lmConfirmed' : 'lmPending'}`) }}</span>
              <span v-if="item.kind === 'intelligence_degraded'">{{ t(findIntelligenceEngine(account.intelligence_status?.engine)?.restrictionLabel || 'admin.accounts.intelligence.degradedRestricted') }}</span>
              <span class="text-[10px] opacity-70">{{ formatCountdown(item.reset_at) }}</span>
            </span>
          </button>
        </template>
        <div class="[overflow-wrap:anywhere]">
          <p v-if="item.lmPhase">{{ t(`admin.accounts.tempUnschedulable.${item.lmPhase === 'confirmed' ? 'lmConfirmed' : 'lmPending'}`) }}</p>
          {{
            item.kind === 'intelligence_degraded'
              ? t(findIntelligenceEngine(account.intelligence_status?.engine)?.restrictionUntilLabel || 'admin.accounts.intelligence.degradedRestricted', { model: formatScopeName(item.model), time: formatDateTimeToMinute(item.reset_at) })
              : item.kind === 'credits_exhausted'
                ? t('admin.accounts.status.creditsExhaustedUntil', { time: formatDateTimeToMinute(item.reset_at) })
                : item.kind === 'credits_active'
                  ? t('admin.accounts.status.modelCreditOveragesUntil', { model: formatScopeName(item.model), time: formatDateTimeToMinute(item.reset_at) })
                  : t('admin.accounts.status.modelRateLimitedUntil', { model: formatScopeName(item.model), time: formatDateTimeToMinute(item.reset_at) })
          }}
        </div>
      </HelpTooltip>
    </div>

    <!-- Overload Indicator (529) -->
    <HelpTooltip
      v-if="isOverloaded"
      trigger="both"
      interactive
      constrain-to-viewport
      trigger-class="inline-flex items-center"
      width-class="w-56"
    >
      <template #trigger="{ expanded, tooltipId, toggle }">
        <button
          :id="`${tooltipId}-trigger`"
          type="button"
          :aria-expanded="expanded"
          :aria-controls="tooltipId"
          aria-haspopup="dialog"
          class="inline-flex items-center gap-1 rounded bg-red-100 px-1.5 py-0.5 text-xs font-medium text-red-700 dark:bg-red-900/30 dark:text-red-400"
          @click.stop="toggle"
        >
          <Icon name="exclamationTriangle" size="xs" :stroke-width="2" />
          529
        </button>
      </template>
      {{ t('admin.accounts.status.overloadedUntil', { time: formatTime(account.overload_until) }) }}
    </HelpTooltip>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useNow } from '@vueuse/core'
import { useI18n } from 'vue-i18n'
import Icon from '@/components/icons/Icon.vue'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import type { Account } from '@/types'
import { OPENAI_WEB_EXCEL_CLIENT_ID } from '@/composables/useOpenAIOAuth'
import { getOpenAIWebClientId, isOpenAIWebAccount, readOpenAIOAuthResourceSnapshot, supportsOpenAICredits } from '@/utils/openaiWebAccount'
import { formatCountdown, formatDateTime, formatDateTimeToMinute, formatCountdownWithSuffix, formatTime } from '@/utils/format'
import { intelligenceModelCooldowns } from '@/utils/intelligencePresentation'
import { findIntelligenceEngine } from '@/utils/intelligenceEngine'

const { t } = useI18n()
const now = useNow({ interval: 1000 })

const props = defineProps<{
  account: Account
}>()

const emit = defineEmits<{
  (e: 'show-temp-unsched', account: Account): void
}>()

// Credential ownership is independent of this row's routing status.
const parentCredentialWarning = computed(() => {
  if (props.account.parent_account_id == null) return ''
  const state = props.account.parent_credential_status
  if (!state?.resolved) return t('admin.accounts.status.parentCredentialUnavailable')
  if (state.needs_reauth) return t('admin.accounts.status.parentCredentialNeedsReauth')
  if (state.usable === false) return t('admin.accounts.status.parentCredentialUnavailable')
  if (state.expires_at && new Date(state.expires_at).getTime() <= Date.now()) {
    return t('admin.accounts.status.parentCredentialExpired')
  }
  return ''
})

const errorIndicators = computed(() => {
  const indicators: { source: 'parent' | 'account'; message: string }[] = []
  const showsParentError = props.account.error_from_parent && hasError.value && props.account.error_message
  if (parentCredentialWarning.value && !showsParentError) {
    indicators.push({ source: 'parent', message: parentCredentialWarning.value })
  }
  if (hasError.value && props.account.error_message) {
    indicators.push({ source: 'account', message: props.account.error_message })
  }
  return indicators
})

// Computed: is rate limited (429)
const isRateLimited = computed(() => {
  if (!props.account.rate_limit_reset_at) return false
  return new Date(props.account.rate_limit_reset_at) > new Date()
})

const isCompactAccountRateLimited = computed(() =>
  isRateLimited.value &&
  props.account.parent_account_id == null &&
  isOpenAIWebAccount(props.account) &&
  getOpenAIWebClientId(props.account.credentials) === OPENAI_WEB_EXCEL_CLIENT_ID
)

const codexCreditsRateLimitResetAt = computed(() => {
  if (!supportsOpenAICredits(props.account) || props.account.extra?.openai_allow_credits !== true) return null
  const credits = readOpenAIOAuthResourceSnapshot(props.account, 'codex_credits_snapshot')?.credits
  if (!credits?.has_credits && !credits?.unlimited) return null

  const extra = props.account.extra
  const windows = [
    { usedPercent: extra.codex_5h_used_percent, resetAt: extra.codex_5h_reset_at },
    { usedPercent: extra.codex_7d_used_percent, resetAt: extra.codex_7d_reset_at }
  ]
  let resetAt: string | null = null
  let latestReset = Date.now()
  for (const window of windows) {
    if (typeof window.usedPercent === 'number' && window.usedPercent >= 100 && window.resetAt) {
      const resetTime = new Date(window.resetAt).getTime()
      if (resetTime > latestReset) {
        resetAt = window.resetAt
        latestReset = resetTime
      }
    }
  }
  return resetAt
})

type MainRateLimit = { source: 'account' | 'credits_billing'; resetAt: string }

// Only a normal base status can be replaced by a resource's free-quota limit.
const mainRateLimit = computed<MainRateLimit | null>(() => {
  if (isRateLimited.value && !isCompactAccountRateLimited.value) {
    return { source: 'account', resetAt: props.account.rate_limit_reset_at! }
  }
  const resourceResetAt = codexCreditsRateLimitResetAt.value
  if (
    resourceResetAt &&
    !isRateLimited.value &&
    !isOverloaded.value &&
    !isTempUnschedulable.value &&
    props.account.status === 'active' &&
    props.account.schedulable &&
    !isQuotaExceeded.value
  ) {
    return { source: 'credits_billing', resetAt: resourceResetAt }
  }
  return null
})

const rateLimitTooltip = computed(() => mainRateLimit.value?.source === 'credits_billing'
  ? t('admin.accounts.status.creditsBillingHint')
  : isCompactAccountRateLimited.value
    ? t('admin.accounts.status.modelRateLimitedUntil', {
      model: t('admin.accounts.status.textModels'),
      time: formatDateTime(props.account.rate_limit_reset_at)
    })
    : t('admin.accounts.status.rateLimitedUntil', { time: formatDateTime(mainRateLimit.value?.resetAt ?? props.account.rate_limit_reset_at) })
)

type AccountModelStatusItem = {
  key: string
  kind: 'rate_limit' | 'credits_exhausted' | 'credits_active' | 'intelligence_degraded'
  model: string
  reset_at: string
  lmPhase?: 'pending' | 'confirmed'
}

function conditionPhase(reason?: string): 'pending' | 'confirmed' | undefined {
  if (!reason?.startsWith('{')) return
  try {
    const state = JSON.parse(reason) as { source?: string; phase?: string }
    if (state?.source === 'lm-detector' && (state.phase === 'pending' || state.phase === 'confirmed')) return state.phase
  } catch { /* Other rate-limit reasons retain their existing presentation. */ }
}

const activeModelStatuses = computed<AccountModelStatusItem[]>(() => {
  const extra = props.account.extra as Record<string, unknown> | undefined
  const modelLimits = props.account.extra?.model_rate_limits ?? {}
  const currentTime = now.value.getTime()
  const items: AccountModelStatusItem[] = []

  // Internal cooldown scopes are represented by their readable intelligence projection.
  const visibleModelLimits = Object.entries(modelLimits).filter(([model, info]) =>
    !model.startsWith('openai:intelligence:') && info.reason !== 'intelligence_degraded' &&
    !info.reason?.startsWith('openai:intelligence:') && Date.parse(info.rate_limit_reset_at) > currentTime
  )
  const hasActiveAICredits = visibleModelLimits.some(([model]) => model === 'AICredits')
  const allowOverages = !!(extra?.allow_overages)

  for (const [model, info] of visibleModelLimits) {
    const lmPhase = conditionPhase(info.reason)
    const kind = model === 'AICredits' ? 'credits_exhausted'
      : !lmPhase && allowOverages && !hasActiveAICredits ? 'credits_active' : 'rate_limit'
    items.push({ key: model, kind, model, reset_at: info.rate_limit_reset_at, ...(lmPhase ? { lmPhase } : {}) })
  }

  for (const model of intelligenceModelCooldowns(props.account.intelligence_status, currentTime)) {
    const requestModel = model.request_model || model.model
    const route = requestModel === model.model ? requestModel : `${requestModel} → ${model.model}`
    items.push({
      key: JSON.stringify(['intelligence_degraded', requestModel, model.model, !!model.require_compact]),
      kind: 'intelligence_degraded',
      model: model.require_compact ? `${route} · ${t('admin.accounts.intelligence.compactTarget')}` : route,
      reset_at: model.cooldown_until
    })
  }

  return items
})

const formatScopeName = (scope: string): string => {
  const aliases: Record<string, string> = {
    // Claude 系列
    'claude-fable-5-2': 'CFable52',
    'claude-mythos-5-2': 'CMythos52',
    'claude-fable-5-1': 'CFable51',
    'claude-fable-5': 'CFable5',
    'claude-opus-4-6': 'COpus46',
    'claude-opus-4-6-thinking': 'COpus46T',
    'claude-opus-4-7': 'COpus47',
    'claude-opus-4-8': 'COpus48',
    'claude-opus-5-5': 'COpus55',
    'claude-opus-5': 'COpus5',
    'claude-sonnet-4-6': 'CSon46',
    'claude-sonnet-4-5': 'CSon45',
    'claude-sonnet-4-5-thinking': 'CSon45T',
    'claude-sonnet-5-5': 'CSon55',
    'claude-sonnet-5': 'CSon5',
    // Gemini 2.5 系列
    'gemini-2.5-flash': 'G25F',
    'gemini-2.5-flash-lite': 'G25FL',
    'gemini-2.5-flash-thinking': 'G25FT',
    'gemini-2.5-pro': 'G25P',
    'gemini-2.5-flash-image': 'G25I',
    // Gemini 3.5 系列
    'gemini-3.5-flash': 'G35F',
    // Gemini 3 系列
    'gemini-3-flash': 'G3F',
    'gemini-3.1-pro-high': 'G3PH',
    'gemini-3.1-pro-low': 'G3PL',
    'gemini-3-pro-image': 'G3PI',
    'gemini-3.1-flash-image': 'G31FI',
    // 其他
    'gpt-oss-120b-medium': 'GPT120',
    'tab_flash_lite_preview': 'TabFL',
    // 旧版 scope 别名（兼容）
    claude: 'Claude',
    claude_sonnet: 'CSon',
    claude_opus: 'COpus',
    claude_haiku: 'CHaiku',
    gemini_text: 'Gemini',
    gemini_image: 'GImg',
    gemini_flash: 'GFlash',
    gemini_pro: 'GPro',
  }
  return aliases[scope] || scope
}

// Computed: is overloaded (529)
const isOverloaded = computed(() => {
  if (!props.account.overload_until) return false
  return new Date(props.account.overload_until) > new Date()
})

// Computed: is temp unschedulable
const isTempUnschedulable = computed(() => {
  if (!props.account.temp_unschedulable_until) return false
  return new Date(props.account.temp_unschedulable_until) > new Date()
})

// Computed: has error status
const hasError = computed(() => {
  return props.account.status === 'error'
})

const isQuotaExceeded = computed(() => {
  const exceeded = (used?: number | null, limit?: number | null) =>
    typeof limit === 'number' && limit > 0 && typeof used === 'number' && used >= limit
  return (
    exceeded(props.account.quota_used, props.account.quota_limit) ||
    exceeded(props.account.quota_daily_used, props.account.quota_daily_limit) ||
    exceeded(props.account.quota_weekly_used, props.account.quota_weekly_limit)
  )
})

// Computed: countdown text for rate limit (429)
const rateLimitCountdown = computed(() => {
  return formatCountdown(mainRateLimit.value?.resetAt)
})

const rateLimitResumeText = computed(() => {
  if (!rateLimitCountdown.value) return ''
  return t('admin.accounts.status.rateLimitedAutoResume', { time: rateLimitCountdown.value })
})

// Computed: countdown text for overload (529)
const overloadCountdown = computed(() => {
  return formatCountdownWithSuffix(props.account.overload_until)
})

const tempUnschedRecoveryText = computed(() => {
  if (!isTempUnschedulable.value || !props.account.temp_unschedulable_until) return ''
  return t('admin.accounts.status.tempUnschedulableUntil', {
    time: formatDateTime(props.account.temp_unschedulable_until)
  })
})

// Computed: status badge class
const statusClass = computed(() => {
  if (hasError.value) {
    return 'badge-danger'
  }
  if (isTempUnschedulable.value) {
    return 'badge-warning'
  }
  if (props.account.status !== 'active') {
    return props.account.status === 'error' ? 'badge-danger' : 'badge-gray'
  }
  if (isQuotaExceeded.value) {
    return 'badge-warning'
  }
  if (!props.account.schedulable) {
    return 'badge-gray'
  }
  return 'badge-success'
})

// Computed: status text
const statusText = computed(() => {
  if (hasError.value) {
    return t('admin.accounts.status.error')
  }
  if (isTempUnschedulable.value) {
    return t('admin.accounts.status.tempUnschedulable')
  }
  if (props.account.status !== 'active') {
    return t(`admin.accounts.status.${props.account.status}`)
  }
  if (isQuotaExceeded.value) {
    return t('admin.accounts.status.quotaExceeded')
  }
  if (!props.account.schedulable) {
    return t('admin.accounts.status.paused')
  }
  return t(`admin.accounts.status.${props.account.status}`)
})

const handleTempUnschedClick = () => {
  if (!isTempUnschedulable.value) return
  emit('show-temp-unsched', props.account)
}
</script>
