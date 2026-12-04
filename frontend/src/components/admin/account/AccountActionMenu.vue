<template>
  <Teleport to="body">
    <div v-if="show && anchorRect">
      <!-- Backdrop: click anywhere outside to close -->
      <div class="fixed inset-0 z-[9998]" @click="emit('close')"></div>
      <div
        ref="menuRef"
        class="action-menu-content fixed z-[9999] w-52 overflow-y-auto overscroll-contain rounded-xl bg-white shadow-lg ring-1 ring-black/5 dark:bg-dark-800"
        :style="menuStyle"
        @click.stop
      >
        <div class="py-1">
          <template v-if="account">
            <button :disabled="!canUseAccountInference(account)" :title="isSIWC ? t(siwcInferenceHintKey(account)) : undefined" @click="$emit('test', account); $emit('close')" class="flex w-full items-center gap-2 px-4 py-2 text-sm hover:bg-gray-100 dark:hover:bg-dark-700">
              <Icon name="play" size="sm" class="text-green-500" :stroke-width="2" />
              {{ t('admin.accounts.testConnection') }}
            </button>
            <button @click="$emit('stats', account); $emit('close')" class="flex w-full items-center gap-2 px-4 py-2 text-sm hover:bg-gray-100 dark:hover:bg-dark-700">
              <Icon name="chart" size="sm" class="text-indigo-500" />
              {{ t('admin.accounts.viewStats') }}
            </button>
            <button :disabled="!canUseAccountInference(account)" :title="isSIWC ? t(siwcInferenceHintKey(account)) : undefined" @click="$emit('schedule', account); $emit('close')" class="flex w-full items-center gap-2 px-4 py-2 text-sm hover:bg-gray-100 dark:hover:bg-dark-700">
              <Icon name="clock" size="sm" class="text-orange-500" />
              {{ t('admin.scheduledTests.schedule') }}
            </button>
            <button v-if="canDuplicate" @click="$emit('duplicate', account); $emit('close')" class="flex w-full items-center gap-2 px-4 py-2 text-sm hover:bg-gray-100 dark:hover:bg-dark-700">
              <Icon name="copy" size="sm" class="text-sky-500" />
              {{ t('admin.accounts.duplicateAccount') }}
            </button>
            <button v-if="supportsReauth && (!isShadow || isExcelShadow || isSIWC)" @click="$emit('reauth', account); $emit('close')" class="flex w-full items-center gap-2 px-4 py-2 text-sm text-blue-600 hover:bg-gray-100 dark:hover:bg-dark-700">
              <Icon name="link" size="sm" />
              {{ t('admin.accounts.reAuthorize') }}
            </button>
            <button
              v-if="supportsTokenRefresh && (!isShadow || isExcelShadow || isSIWC)"
              @click="$emit('refresh-token', account)"
              :title="t('admin.accounts.refreshTokenHint')"
              :disabled="isRefreshTokenDisabled"
              class="flex w-full items-center gap-2 px-4 py-2 text-sm text-purple-600 hover:bg-gray-100 disabled:cursor-not-allowed disabled:opacity-60 dark:hover:bg-dark-700"
            >
              <Icon name="refresh" size="sm" :class="isRefreshingToken ? 'animate-spin' : ''" />
              {{ isRefreshingToken ? t('common.loading') : t('admin.accounts.refreshToken') }}
            </button>
            <button v-if="canManageSIWC" @click="$emit('revoke', account); $emit('close')" class="flex w-full items-center gap-2 px-4 py-2 text-sm text-red-600 hover:bg-gray-100 dark:hover:bg-dark-700">
              <Icon name="link" size="sm" />{{ t('admin.accounts.siwc.revoke') }}
            </button>
            <button
              v-if="supportsUsageRefresh"
              @click="$emit('refresh-usage-window', account)"
              :disabled="isRefreshUsageWindowDisabled"
              class="flex w-full items-center gap-2 px-4 py-2 text-sm text-sky-600 hover:bg-gray-100 disabled:cursor-not-allowed disabled:opacity-60 dark:hover:bg-dark-700"
            >
              <Icon name="refresh" size="sm" :class="isRefreshingUsageWindow ? 'animate-spin' : ''" />
              {{ isRefreshingUsageWindow ? t('common.loading') : t('admin.accounts.refreshUsageWindow') }}
            </button>
            <button v-if="isOpenAIOAuthParent" @click="$emit('create-spark-shadow', account); $emit('close')" class="flex w-full items-center gap-2 px-4 py-2 text-sm text-amber-600 hover:bg-gray-100 dark:hover:bg-dark-700">
              <Icon name="sparkles" size="sm" />
              {{ t('admin.accounts.createSparkShadow') }}
            </button>
            <button v-if="canCreateExcelShadow" @click="$emit('create-excel-shadow', account); $emit('close')" class="flex w-full items-center gap-2 px-4 py-2 text-sm text-emerald-600 hover:bg-gray-100 dark:hover:bg-dark-700">
              <Icon name="sparkles" size="sm" />
              {{ t('admin.accounts.createExcelShadow') }}
            </button>
            <button v-if="canCreateSIWCShadow(account)" type="button" data-testid="siwc-shadow-action" @click="emit('create-siwc-shadow', account); emit('close')" class="flex w-full items-center gap-2 px-4 py-2 text-sm text-blue-600 hover:bg-gray-100 dark:hover:bg-dark-700">
              <Icon name="link" size="sm" />
              {{ t('admin.accounts.siwc.createShadow') }}
            </button>
            <button v-if="supportsPrivacy" @click="$emit('set-privacy', account); $emit('close')" class="flex w-full items-center gap-2 px-4 py-2 text-sm text-emerald-600 hover:bg-gray-100 dark:hover:bg-dark-700">
              <Icon name="shield" size="sm" />
              {{ t('admin.accounts.setPrivacy') }}
            </button>
            <div v-if="hasRecoverableState" class="my-1 border-t border-gray-100 dark:border-dark-700"></div>
            <button v-if="hasRecoverableState" @click="$emit('recover-state', account); $emit('close')" class="flex w-full items-center gap-2 px-4 py-2 text-sm text-emerald-600 hover:bg-gray-100 dark:hover:bg-dark-700">
              <Icon name="sync" size="sm" />
              {{ t('admin.accounts.recoverState') }}
            </button>
            <button v-if="hasQuotaLimit" @click="$emit('reset-quota', account); $emit('close')" class="flex w-full items-center gap-2 px-4 py-2 text-sm text-teal-600 hover:bg-gray-100 dark:hover:bg-dark-700">
              <Icon name="refresh" size="sm" />
              {{ t('admin.accounts.resetQuota') }}
            </button>
          </template>
        </div>
      </div>
    </div>
  </Teleport>
</template>

<script setup lang="ts">
import { computed, ref, watch, onUnmounted } from 'vue'
import { useNow, useResizeObserver, useWindowSize } from '@vueuse/core'
import { useI18n } from 'vue-i18n'
import { Icon } from '@/components/icons'
import type { Account } from '@/types'
import { supportsAccountQuota } from '@/utils/accountQuota'
import { isOpenAIWebAccount, isWebOAuthClientRefreshSupported } from '@/utils/openaiWebAccount'
import { intelligenceModelCooldowns } from '@/utils/intelligencePresentation'
import { canCreateSIWCShadow, canManageSIWCAuthorization, canUseAccountInference, isOpenAISiwcAccount, isOpenAISiwcShadow, isUnboundSIWCAccount, siwcInferenceHintKey } from '@/utils/openaiSiwc'

const props = defineProps<{
  show: boolean
  account: Account | null
  anchorRect: DOMRect | null
  refreshingAccountId?: number | null
  refreshingUsageWindowAccountId?: number | null
  bulkRefreshingToken?: boolean
  bulkRefreshingUsageWindow?: boolean
  bulkOperationRunning?: boolean
}>()
const emit = defineEmits(['close', 'test', 'stats', 'schedule', 'duplicate', 'reauth', 'refresh-token', 'refresh-usage-window', 'recover-state', 'reset-quota', 'set-privacy', 'create-spark-shadow', 'create-excel-shadow', 'create-siwc-shadow', 'revoke'])
const { t } = useI18n()
const menuRef = ref<HTMLElement | null>(null)
const { width: viewportWidth, height: viewportHeight } = useWindowSize()
const viewportPadding = 8
const menuPosition = ref({ top: viewportPadding, left: viewportPadding })
const menuStyle = computed(() => ({
  top: `${menuPosition.value.top}px`,
  left: `${menuPosition.value.left}px`,
  maxWidth: `${Math.max(0, viewportWidth.value - viewportPadding * 2)}px`,
  maxHeight: `${Math.max(0, viewportHeight.value - viewportPadding * 2)}px`
}))

const updatePosition = () => {
  if (!menuRef.value || !props.anchorRect) return

  const { width, height } = menuRef.value.getBoundingClientRect()
  const anchor = props.anchorRect
  const gap = 4
  const maxTop = viewportHeight.value - height - viewportPadding
  const top = anchor.bottom + gap <= maxTop
    ? anchor.bottom + gap
    : anchor.top - height - gap
  const left = viewportWidth.value < 768
    ? anchor.left + anchor.width / 2 - width / 2
    : anchor.right - width

  menuPosition.value.top = Math.max(viewportPadding, Math.min(top, maxTop))
  menuPosition.value.left = Math.max(viewportPadding, Math.min(left, viewportWidth.value - width - viewportPadding))
}

// Measure after rendering; menu items and translated labels can change its size.
watch([menuRef, () => props.anchorRect, viewportWidth, viewportHeight], updatePosition, { flush: 'post' })
useResizeObserver(menuRef, updatePosition)

const isSIWC = computed(() => isOpenAISiwcAccount(props.account))
const canDuplicate = computed(() => {
  if (!props.account || props.account.parent_account_id != null || isUnboundSIWCAccount(props.account)) return false
  return ['apikey', 'upstream', 'bedrock', 'service_account'].includes(props.account.type)
})
const now = useNow({ interval: 1000 })
const isRateLimited = computed(() => {
  const currentTime = now.value.getTime()
  if (props.account?.rate_limit_reset_at && Date.parse(props.account.rate_limit_reset_at) > currentTime) {
    return true
  }
  return intelligenceModelCooldowns(props.account?.intelligence_status, currentTime).length > 0 ||
    Object.entries(props.account?.extra?.model_rate_limits ?? {}).some(([model, info]) =>
      !model.startsWith('openai:intelligence:') && info.reason !== 'intelligence_degraded' &&
      !info.reason?.startsWith('openai:intelligence:') && Date.parse(info.rate_limit_reset_at) > currentTime
    )
})
const isOverloaded = computed(() => props.account?.overload_until && new Date(props.account.overload_until) > new Date())
const isTempUnschedulable = computed(() => props.account?.temp_unschedulable_until && new Date(props.account.temp_unschedulable_until) > new Date())
const hasRecoverableState = computed(() => {
  return props.account?.status === 'error' || Boolean(isRateLimited.value) || Boolean(isOverloaded.value) || Boolean(isTempUnschedulable.value)
})
const isUnboundSIWC = computed(() => isUnboundSIWCAccount(props.account))
const canManageSIWC = computed(() => canManageSIWCAuthorization(props.account))
const supportsTokenRefresh = computed(() => {
  if (isSIWC.value) return canManageSIWC.value
  return !isUnboundSIWC.value && (props.account?.type === 'oauth' || props.account?.type === 'setup-token' || isWebOAuthClientRefreshSupported(props.account))
})
const supportsReauth = computed(() => !isUnboundSIWC.value && (supportsTokenRefresh.value || isOpenAIWebAccount(props.account)))
const isAntigravityOAuth = computed(() => props.account?.platform === 'antigravity' && props.account?.type === 'oauth')
const isOpenAIOAuth = computed(() => props.account?.platform === 'openai' && props.account?.type === 'oauth' && !isSIWC.value && !isUnboundSIWC.value)
const isShadow = computed(() => props.account?.parent_account_id != null)
const isExcelShadow = computed(() => isShadow.value && isOpenAIOAuth.value && props.account?.upstream_protocol === 'excel')
const canCreateExcelShadow = computed(() => !isUnboundSIWC.value && !isShadow.value && (isOpenAIOAuth.value || isOpenAIWebAccount(props.account)))
// A "parent" OpenAI OAuth account is one that is NOT itself a shadow (parent_account_id == null)
const isOpenAIOAuthParent = computed(() => isOpenAIOAuth.value && !isShadow.value)
const supportsPrivacy = computed(() => (isAntigravityOAuth.value || isOpenAIOAuth.value || isOpenAIWebAccount(props.account)) && !isShadow.value)
const supportsUsageRefresh = computed(() => {
  if (!props.account) return false
  if (isSIWC.value) return isOpenAISiwcShadow(props.account) && props.account.siwc_usage_refreshable !== false
  if (isUnboundSIWC.value) return false
  if (props.account.platform === 'anthropic') {
    return props.account.type === 'oauth' || props.account.type === 'setup-token'
  }
  if (props.account.platform === 'gemini') {
    return true
  }
  if (props.account.platform === 'antigravity') {
    return props.account.type === 'oauth'
  }
  if (props.account.platform === 'openai') {
    return props.account.type === 'oauth' || isOpenAIWebAccount(props.account)
  }
  if (props.account.platform === 'kiro') {
    return true
  }
  return false
})
const isRefreshingToken = computed(() => props.account != null && props.refreshingAccountId != null && props.account.id === props.refreshingAccountId)
const isRefreshTokenDisabled = computed(() => isRefreshingToken.value || props.bulkRefreshingToken === true || props.bulkOperationRunning === true)
const isRefreshingUsageWindow = computed(() => props.account != null && props.refreshingUsageWindowAccountId != null && props.account.id === props.refreshingUsageWindowAccountId)
const isRefreshUsageWindowDisabled = computed(() => isRefreshingUsageWindow.value || props.bulkRefreshingUsageWindow === true || props.bulkOperationRunning === true)
const hasQuotaLimit = computed(() => {
  return supportsAccountQuota(props.account?.type) && (
    (props.account?.quota_limit ?? 0) > 0 ||
    (props.account?.quota_daily_limit ?? 0) > 0 ||
    (props.account?.quota_weekly_limit ?? 0) > 0
  )
})

const handleKeydown = (event: KeyboardEvent) => {
  if (event.key === 'Escape') emit('close')
}

watch(
  () => props.show,
  (visible) => {
    if (visible) {
      window.addEventListener('keydown', handleKeydown)
    } else {
      window.removeEventListener('keydown', handleKeydown)
    }
  },
  { immediate: true }
)

onUnmounted(() => {
  window.removeEventListener('keydown', handleKeydown)
})
</script>
