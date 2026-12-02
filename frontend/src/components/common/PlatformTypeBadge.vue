<template>
  <div class="inline-flex flex-col gap-0.5 text-xs font-medium">
    <!-- Row 1: Platform + Type -->
    <div
      data-testid="platform-auth-row"
      class="inline-flex items-center overflow-hidden rounded-md"
    >
      <span
        data-testid="platform-badge"
        :class="[
          'inline-flex items-center gap-1 px-2 py-1',
          platformClass,
          primaryBadgeRoundClass('platform')
        ]"
      >
        <PlatformIcon :platform="platform" size="xs" />
        <span>{{ platformLabel }}</span>
      </span>
      <span
        data-testid="type-badge"
        :class="[
          'inline-flex items-center gap-1 px-1.5 py-1',
          typeClass,
          primaryBadgeRoundClass('type')
        ]"
      >
        <!-- OAuth icon -->
        <svg
          v-if="type === 'oauth'"
          class="h-3 w-3"
          fill="none"
          viewBox="0 0 24 24"
          stroke="currentColor"
          stroke-width="2"
        >
          <path
            stroke-linecap="round"
            stroke-linejoin="round"
            d="M15 7a2 2 0 012 2m4 0a6 6 0 01-7.743 5.743L11 17H9v2H7v2H4a1 1 0 01-1-1v-2.586a1 1 0 01.293-.707l5.964-5.964A6 6 0 1121 9z"
          />
        </svg>
        <!-- Setup Token icon -->
        <Icon v-else-if="type === 'setup-token'" name="shield" size="xs" />
        <!-- OpenAI Web icon -->
        <Icon v-else-if="type === 'web'" name="browser" size="xs" />
        <!-- FireFly icon -->
        <AdobeExperienceCloudIcon v-else-if="type === 'firefly'" size="xs" />
        <!-- API Key icon -->
        <Icon v-else-if="type === 'service_account'" name="cloud" size="xs" />
        <Icon v-else name="key" size="xs" />
        <span>{{ typeLabel }}</span>
      </span>
      <span
        v-if="webClientBadge"
        data-testid="web-client-badge"
        :class="[
          'inline-flex items-center gap-1 px-1.5 py-1',
          typeClass,
          primaryBadgeRoundClass('client')
        ]"
      >
        <Icon :name="webClientBadge.icon" size="xs" aria-hidden="true" />
        <span>{{ webClientBadge.label }}</span>
      </span>
      <span
        v-if="protocolBadge"
        :data-testid="protocolBadge.testId"
        :class="[
          'inline-flex items-center gap-1 px-1.5 py-1 bg-emerald-100 text-emerald-700 dark:bg-emerald-900/30 dark:text-emerald-400',
          primaryBadgeRoundClass('protocol')
        ]"
      >
        <Icon :name="protocolBadge.icon" size="xs" aria-hidden="true" />
        <span>{{ protocolBadge.label }}</span>
      </span>
    </div>
    <!-- Row 2: Plan type + Account attributes -->
    <div
      v-if="secondaryBadgeKeys.length > 0"
      data-testid="account-attributes-row"
      class="inline-flex items-center overflow-hidden rounded-md"
    >
      <span
        v-if="planLabel"
        data-testid="plan-badge"
        :class="[
          'inline-flex items-center gap-1 px-1.5 py-1',
          planBadgeClass,
          secondaryBadgeRoundClass('plan')
        ]"
      >
        <GrokFreeIcon
          v-if="isGrokFreePlan"
          data-testid="grok-free-plan-icon"
        />
        <Icon
          v-else-if="planIconName"
          :name="planIconName"
          size="xs"
          data-testid="grok-plan-icon"
          aria-hidden="true"
        />
        <span>{{ planLabel }}</span>
      </span>
      <span
        v-if="kiroOverageBadge"
        data-testid="kiro-overage-badge"
        :class="[
          'inline-flex items-center gap-1 px-1.5 py-1',
          kiroOverageBadge.class,
          secondaryBadgeRoundClass('kiro-overage')
        ]"
        :title="kiroOverageBadge.title"
      >
        <span>{{ kiroOverageBadge.label }}</span>
      </span>
      <span
        v-if="privacyBadge"
        :class="[
          'inline-flex items-center gap-1 px-1.5 py-1',
          privacyBadge.class,
          secondaryBadgeRoundClass('privacy')
        ]"
        :title="privacyBadge.title"
      >
        <svg class="h-3 w-3" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="2">
          <path stroke-linecap="round" stroke-linejoin="round" :d="privacyBadge.icon" />
        </svg>
        <span>{{ privacyBadge.label }}</span>
      </span>
      <span
        v-if="type !== 'apikey' && compactState"
        :class="[
          'inline-flex items-center px-1.5 py-1',
          compactClass || compactAppearance?.className,
          secondaryBadgeRoundClass('compact')
        ]"
        :title="compactTitle || compactProbeTitle"
        aria-label="Compact"
      >
        Compact
      </span>
    </div>
    <!-- Row 3: Paid subscription expiration -->
    <div
      v-if="expiresLabel"
      data-testid="subscription-expiration-row"
      class="inline-flex items-center"
    >
      <span
        data-testid="subscription-expires-badge"
        class="inline-flex items-center gap-1 rounded-md bg-gray-100 px-1.5 py-1 text-gray-600 dark:bg-gray-800 dark:text-gray-300"
        :title="subscriptionExpiresAt"
      >
        {{ expiresLabel }}
      </span>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import type { AccountPlatform, AccountType } from '@/types'
import { OPENAI_COMPACT_BADGE_APPEARANCE, platformLabel as sharedPlatformLabel } from '@/utils/platformColors'
import { normalizePlanType, openAIPlanTypeLabel } from '@/utils/planType'
import { isOpenAIWebAccount } from '@/utils/openaiWebAccount'
import {
  OPENAI_WEB_PLATFORM_CLIENT_ID,
  OPENAI_WEB_CHATGPT_CLIENT_ID,
  OPENAI_WEB_EXCEL_CLIENT_ID
} from '@/composables/useOpenAIOAuth'
import { formatDateOnly, formatDateTime, formatDateTimeToMinute } from '@/utils/format'
import GrokFreeIcon from './GrokFreeIcon.vue'
import PlatformIcon from './PlatformIcon.vue'
import AdobeExperienceCloudIcon from './AdobeExperienceCloudIcon.vue'
import Icon from '@/components/icons/Icon.vue'

const { t } = useI18n()

interface Props {
  platform: AccountPlatform
  type: AccountType
  authMode?: string
  clientId?: string | null
  planType?: string
  privacyMode?: string
  subscriptionExpiresAt?: string
  kiroOverageStatus?: string | null
  compactState?: 'supported' | 'unsupported' | 'unknown' | null
  compactClass?: string
  compactTitle?: string
  compactCheckedAt?: string
  upstreamProtocol?: string | null
}

const props = defineProps<Props>()

const compactAppearance = computed(() => props.compactState ? OPENAI_COMPACT_BADGE_APPEARANCE[props.compactState] : null)
const compactProbeTitle = computed(() => {
  if (!compactAppearance.value) return ''
  const label = t(compactAppearance.value.labelKey)
  if (!props.compactCheckedAt) return label
  return `${label} | ${t('admin.accounts.openai.compactLastChecked')}: ${formatDateTime(props.compactCheckedAt)}`
})

const protocolBadge = computed(() => {
  switch (props.upstreamProtocol?.trim().toLowerCase()) {
    case 'excel':
      return { testId: 'excel-protocol-badge', icon: 'excel' as const, label: t('admin.accounts.excelShadow') }
    case 'siwc':
      return { testId: 'siwc-protocol-badge', icon: 'chat' as const, label: 'SIWC' }
    default:
      return null
  }
})

const webClientBadge = computed(() => {
  if (!isOpenAIWebAccount(props) || protocolBadge.value) return null
  const clientId = props.clientId?.trim() || OPENAI_WEB_PLATFORM_CLIENT_ID
  switch (clientId) {
    case OPENAI_WEB_PLATFORM_CLIENT_ID:
      return { label: 'Platform', icon: 'terminal' as const }
    case OPENAI_WEB_CHATGPT_CLIENT_ID:
      return { label: 'ChatGPT', icon: 'chat' as const }
    case OPENAI_WEB_EXCEL_CLIENT_ID:
      return { label: 'Excel', icon: 'excel' as const }
    default:
      return null
  }
})

type PrimaryBadgeKey = 'platform' | 'type' | 'client' | 'protocol'

const primaryBadgeKeys = computed<PrimaryBadgeKey[]>(() => {
  const keys: PrimaryBadgeKey[] = ['platform', 'type']
  if (webClientBadge.value) keys.push('client')
  if (protocolBadge.value) keys.push('protocol')
  return keys
})

const primaryBadgeRoundClass = (key: PrimaryBadgeKey) => {
  const keys = primaryBadgeKeys.value
  if (keys.length === 1) return 'rounded-md'
  if (keys[0] === key) return 'rounded-l-md'
  if (keys[keys.length - 1] === key) return 'rounded-r-md'
  return ''
}

const platformLabel = computed(() => sharedPlatformLabel(props.platform))

const normalizedAuthMode = computed(() =>
  (props.authMode || '').trim().toLowerCase().replace(/[\s_-]+/g, '')
)

const typeLabel = computed(() => {
  if (props.platform === 'openai' && props.type === 'oauth') {
    if (protocolBadge.value?.testId === 'siwc-protocol-badge') return 'OAuth'
    if (normalizedAuthMode.value === 'agentidentity') return 'Agent Identity'
    if (normalizedAuthMode.value === 'personalaccesstoken') return 'PAT'
  }
  switch (props.type) {
    case 'oauth':
      return 'OAuth'
    case 'setup-token':
      return 'Token'
    case 'apikey':
      return 'Key'
    case 'web':
      return 'Web'
    case 'firefly':
      return 'FireFly'
    case 'bedrock':
      return 'AWS'
    case 'service_account':
      return 'Agent Platform (Vertex)'
    default:
      return props.type
  }
})

const normalizedPlanType = computed(() => normalizePlanType(props.planType))

const planLabel = computed(() => {
  if (!normalizedPlanType.value) return ''
  // OpenAI 使用共享的本地套餐标签；其他平台沿用各自的通用标签。
  if (props.platform === 'openai') {
    const label = openAIPlanTypeLabel(props.planType)
    if (label) return label
  }
  const lower = props.planType?.toLowerCase() || ''
  if (props.platform === 'kiro') {
    if (lower.includes('power')) return 'Power'
    if (lower.includes('pro+')) return 'Pro+'
    if (lower.includes('pro')) return 'Pro'
    if (lower.includes('free')) return 'Free'
  }
  switch (normalizedPlanType.value) {
    case 'plus':
      return 'Plus'
    case 'team':
      return 'Team'
    case 'selfservebusinessprolite':
      return 'Team ProLite'
    case 'selfservebusinesspro':
      return 'Team Pro'
    case 'chatgptprolite':
    case 'prolite':
      return 'ProLite'
    case 'chatgptpro':
    case 'pro':
      return 'Pro'
    case 'k12':
      return 'K12'
    case 'free':
    case 'basic':
      return props.platform === 'grok' ? 'Grok Free' : 'Free'
    case 'supergrok':
      return 'SuperGrok'
    case 'supergroklite':
      return 'SuperGrok Lite'
    case 'supergrokplus':
      return 'SuperGrok Plus'
    case 'supergrokheavy':
      return 'SuperGrok Heavy'
    case 'heavy':
      return 'Heavy'
    case 'xbasic':
      return 'X Basic'
    case 'abnormal':
      return t('admin.accounts.subscriptionAbnormal')
    default:
      return props.planType
  }
})

const isGrokFreePlan = computed(() =>
  props.platform === 'grok' &&
  (normalizedPlanType.value === 'free' ||
    normalizedPlanType.value === 'basic' ||
    normalizedPlanType.value === 'xbasic')
)

const planIconName = computed<'bolt' | null>(() => {
  if (props.platform !== 'grok') return null
  // Paid Grok tiers (SuperGrok / Heavy) share the bolt mark; free uses GrokFreeIcon.
  if (
    normalizedPlanType.value === 'supergrok' ||
    normalizedPlanType.value === 'supergrokheavy' ||
    normalizedPlanType.value === 'heavy' ||
    normalizedPlanType.value.includes('heavy')
  ) {
    return 'bolt'
  }
  return null
})

const platformClass = computed(() => {
  if (props.platform === 'anthropic') {
    return 'bg-orange-100 text-orange-700 dark:bg-orange-900/30 dark:text-orange-400'
  }
  if (props.platform === 'openai') {
    return 'bg-emerald-100 text-emerald-700 dark:bg-emerald-900/30 dark:text-emerald-400'
  }
  if (props.platform === 'antigravity') {
    return 'bg-purple-100 text-purple-700 dark:bg-purple-900/30 dark:text-purple-400'
  }
  if (props.platform === 'grok') {
    return 'bg-zinc-100 text-zinc-700 dark:bg-zinc-800 dark:text-zinc-300'
  }
  if (props.platform === 'kimi') {
    return 'bg-pink-100 text-pink-700 dark:bg-pink-900/30 dark:text-pink-400'
  }
  if (props.platform === 'zhipu') {
    return 'bg-indigo-100 text-indigo-700 dark:bg-indigo-900/30 dark:text-indigo-400'
  }
  if (props.platform === 'deepseek') {
    return 'bg-teal-100 text-teal-700 dark:bg-teal-900/30 dark:text-teal-400'
  }
  if (props.platform === 'minimax') {
    return 'bg-rose-100 text-rose-700 dark:bg-rose-900/30 dark:text-rose-400'
  }
  if (props.platform === 'kiro') {
    return 'bg-purple-100 text-purple-700 dark:bg-purple-900/30 dark:text-purple-400'
  }
  if (props.platform === 'gemini') {
    return 'bg-blue-100 text-blue-700 dark:bg-blue-900/30 dark:text-blue-400'
  }
  return 'bg-gray-100 text-gray-700 dark:bg-gray-800 dark:text-gray-300'
})

const typeClass = computed(() => {
  if (props.platform === 'anthropic') {
    return 'bg-orange-100 text-orange-600 dark:bg-orange-900/30 dark:text-orange-400'
  }
  if (props.platform === 'openai') {
    return 'bg-emerald-100 text-emerald-600 dark:bg-emerald-900/30 dark:text-emerald-400'
  }
  if (props.platform === 'antigravity') {
    return 'bg-purple-100 text-purple-600 dark:bg-purple-900/30 dark:text-purple-400'
  }
  if (props.platform === 'grok') {
    return 'bg-zinc-100 text-zinc-600 dark:bg-zinc-800 dark:text-zinc-300'
  }
  if (props.platform === 'kimi') {
    return 'bg-pink-100 text-pink-600 dark:bg-pink-900/30 dark:text-pink-400'
  }
  if (props.platform === 'zhipu') {
    return 'bg-indigo-100 text-indigo-600 dark:bg-indigo-900/30 dark:text-indigo-400'
  }
  if (props.platform === 'deepseek') {
    return 'bg-teal-100 text-teal-600 dark:bg-teal-900/30 dark:text-teal-400'
  }
  if (props.platform === 'minimax') {
    return 'bg-rose-100 text-rose-600 dark:bg-rose-900/30 dark:text-rose-400'
  }
  if (props.platform === 'kiro') {
    return 'bg-purple-100 text-purple-600 dark:bg-purple-900/30 dark:text-purple-400'
  }
  if (props.platform === 'gemini') {
    return 'bg-blue-100 text-blue-600 dark:bg-blue-900/30 dark:text-blue-400'
  }
  return 'bg-gray-100 text-gray-600 dark:bg-gray-800 dark:text-gray-300'
})

const planBadgeClass = computed(() => {
  if (normalizedPlanType.value === 'abnormal') {
    return 'bg-red-100 text-red-600 dark:bg-red-900/30 dark:text-red-400'
  }
  // Free stays muted gray; paid Grok tiers get distinct colors.
  if (
    normalizedPlanType.value === 'free' ||
    normalizedPlanType.value === 'basic' ||
    normalizedPlanType.value === 'xbasic' ||
    (props.platform === 'openai' && normalizedPlanType.value === 'selfservebusinessusagebased')
  ) {
    return 'bg-gray-100 text-gray-600 dark:bg-gray-700 dark:text-gray-300'
  }
  if (props.platform === 'grok' && normalizedPlanType.value) {
    // Heavy / SuperGrok Heavy → purple
    if (normalizedPlanType.value.includes('heavy')) {
      return 'bg-purple-100 text-purple-600 dark:bg-purple-900/30 dark:text-purple-300'
    }
    // SuperGrok → cyan
    if (normalizedPlanType.value.includes('supergrok')) {
      return 'bg-cyan-100 text-cyan-700 dark:bg-cyan-900/30 dark:text-cyan-300'
    }
    // Any other non-free Grok plan (future tiers) → amber so it still stands out
    return 'bg-amber-100 text-amber-700 dark:bg-amber-900/30 dark:text-amber-300'
  }
  // OpenAI / other paid plan labels: keep readable distinction from free gray
  if (normalizedPlanType.value === 'plus') {
    return 'bg-sky-100 text-sky-700 dark:bg-sky-900/30 dark:text-sky-300'
  }
  if (
    normalizedPlanType.value === 'team' ||
    normalizedPlanType.value === 'selfservebusinessprolite' ||
    (props.platform === 'openai' && ['business', 'enterprise', 'ent26', 'enterprisecbpautomation', 'enterprisecbpusagebased', 'edu', 'eduplus', 'edupro'].includes(normalizedPlanType.value))
  ) {
    return 'bg-indigo-100 text-indigo-700 dark:bg-indigo-900/30 dark:text-indigo-300'
  }
  if (
    normalizedPlanType.value === 'pro' ||
    normalizedPlanType.value === 'chatgptpro' ||
    normalizedPlanType.value === 'prolite' ||
    normalizedPlanType.value === 'selfservebusinesspro' ||
    (props.platform === 'openai' && normalizedPlanType.value === 'promax')
  ) {
    return 'bg-violet-100 text-violet-700 dark:bg-violet-900/30 dark:text-violet-300'
  }
  return typeClass.value
})

const kiroOverageBadge = computed(() => {
  if (props.platform !== 'kiro' || !props.kiroOverageStatus) {
    return null
  }
  const status = props.kiroOverageStatus.trim().toUpperCase()
  if (status === 'ENABLED') {
    return {
      label: t('admin.accounts.kiro.overage'),
      title: t('admin.accounts.kiro.overageTitle'),
      class: 'bg-purple-100 text-purple-600 dark:bg-purple-900/30 dark:text-purple-400'
    }
  }
  if (status === 'DISABLED') {
    return {
      label: t('admin.accounts.kiro.overage'),
      title: t('admin.accounts.kiro.overageNotStartedTitle'),
      class: 'bg-gray-200 text-gray-600 dark:bg-gray-800 dark:text-gray-500'
    }
  }
  return {
    label: status,
    title: status,
    class: 'bg-gray-200 text-gray-600 dark:bg-gray-800 dark:text-gray-500'
  }
})

const buildValidLocalDate = (year: number, month: number, day: number): Date | null => {
  const localDate = new Date(0)
  localDate.setHours(12, 0, 0, 0)
  localDate.setFullYear(year, month - 1, day)
  if (
    localDate.getFullYear() !== year ||
    localDate.getMonth() !== month - 1 ||
    localDate.getDate() !== day
  ) {
    return null
  }
  return localDate
}

// Subscription expiration label (non-free only)
const expiresLabel = computed(() => {
  const raw = props.subscriptionExpiresAt?.trim()
  if (!raw || !normalizedPlanType.value) return ''
  if (
    normalizedPlanType.value === 'free' ||
    normalizedPlanType.value === 'basic' ||
    normalizedPlanType.value === 'xbasic'
  ) return ''

  const dateOnlyMatch = raw.match(/^(\d{4})-(\d{2})-(\d{2})$/)
  let formatted = ''
  if (dateOnlyMatch) {
    const localDate = buildValidLocalDate(
      Number(dateOnlyMatch[1]),
      Number(dateOnlyMatch[2]),
      Number(dateOnlyMatch[3])
    )
    if (!localDate) return ''
    formatted = formatDateOnly(localDate)
  } else {
    const dateTimeMatch = raw.match(
      /^(\d{4})-(\d{2})-(\d{2})[Tt](\d{2}):(\d{2})(?::(\d{2})(?:\.\d+)?)?(?:[Zz]|([+-])(\d{2}):(\d{2}))?$/
    )
    if (!dateTimeMatch) return ''
    if (!buildValidLocalDate(
      Number(dateTimeMatch[1]),
      Number(dateTimeMatch[2]),
      Number(dateTimeMatch[3])
    )) return ''

    const hour = Number(dateTimeMatch[4])
    const minute = Number(dateTimeMatch[5])
    const second = Number(dateTimeMatch[6] || 0)
    const offsetHour = Number(dateTimeMatch[8] || 0)
    const offsetMinute = Number(dateTimeMatch[9] || 0)
    if (
      hour > 23 ||
      minute > 59 ||
      second > 59 ||
      offsetHour > 23 ||
      offsetMinute > 59
    ) return ''

    formatted = formatDateTimeToMinute(raw)
  }

  return formatted ? `${t('admin.accounts.subscriptionExpires')} ${formatted}` : ''
})

// Privacy badge — OpenAI OAuth/Web and Antigravity OAuth privacy settings
const privacyBadge = computed(() => {
  if ((props.type !== 'oauth' && !isOpenAIWebAccount(props)) || !props.privacyMode) return null
  // 支持 OpenAI 和 Antigravity 平台
  if (props.platform !== 'openai' && props.platform !== 'antigravity') return null

  const shieldCheck = 'M9 12.75L11.25 15 15 9.75m-3-7.036A11.959 11.959 0 013.598 6 11.99 11.99 0 003 9.749c0 5.592 3.824 10.29 9 11.623 5.176-1.332 9-6.03 9-11.622 0-1.31-.21-2.571-.598-3.751h-.152c-3.196 0-6.1-1.248-8.25-3.285z'
  const shieldX = 'M12 9v3.75m0-10.036A11.959 11.959 0 013.598 6 11.99 11.99 0 003 9.749c0 5.592 3.824 10.29 9 11.623 5.176-1.332 9-6.03 9-11.622 0-1.31-.21-2.571-.598-3.751h-.152c-3.196 0-6.1-1.248-8.25-3.285zM12 18h.008v.008H12V18z'
  switch (props.privacyMode) {
    // OpenAI states
    case 'training_off':
      return { label: 'Private', icon: shieldCheck, title: t('admin.accounts.privacyTrainingOff'), class: 'bg-green-100 text-green-600 dark:bg-green-900/30 dark:text-green-400' }
    case 'training_set_cf_blocked':
      return { label: 'CF', icon: shieldX, title: t('admin.accounts.privacyCfBlocked'), class: 'bg-yellow-100 text-yellow-600 dark:bg-yellow-900/30 dark:text-yellow-400' }
    case 'training_set_failed':
      return { label: 'Fail', icon: shieldX, title: t('admin.accounts.privacyFailed'), class: 'bg-red-100 text-red-600 dark:bg-red-900/30 dark:text-red-400' }
    // Antigravity states
    case 'privacy_set':
      return { label: 'Private', icon: shieldCheck, title: t('admin.accounts.privacyAntigravitySet'), class: 'bg-green-100 text-green-600 dark:bg-green-900/30 dark:text-green-400' }
    case 'privacy_set_failed':
      return { label: 'Fail', icon: shieldX, title: t('admin.accounts.privacyAntigravityFailed'), class: 'bg-red-100 text-red-600 dark:bg-red-900/30 dark:text-red-400' }
    default:
      return null
  }
})

type SecondaryBadgeKey = 'plan' | 'kiro-overage' | 'privacy' | 'compact'

const secondaryBadgeKeys = computed<SecondaryBadgeKey[]>(() => {
  const keys: SecondaryBadgeKey[] = []
  if (planLabel.value) keys.push('plan')
  if (kiroOverageBadge.value) keys.push('kiro-overage')
  if (privacyBadge.value) keys.push('privacy')
  if (props.type !== 'apikey' && props.compactState) keys.push('compact')
  return keys
})

const secondaryBadgeRoundClass = (key: SecondaryBadgeKey) => {
  const keys = secondaryBadgeKeys.value
  if (keys.length === 1) return 'rounded-md'
  if (keys[0] === key) return 'rounded-l-md'
  if (keys[keys.length - 1] === key) return 'rounded-r-md'
  return ''
}
</script>
