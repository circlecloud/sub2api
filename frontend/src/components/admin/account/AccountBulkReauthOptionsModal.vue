<template>
  <BaseDialog
    :show="show"
    :title="t(isCreate ? 'admin.accounts.openaiLogin.batchCreate.title' : loginMethod === 'password_totp' ? 'admin.accounts.openaiLogin.passwordTotp.bulkTitle' : 'admin.accounts.bulkReauth.title')"
    width="normal"
    @close="handleClose"
  >
    <div class="space-y-4">
      <div class="rounded-xl border border-primary-200 bg-primary-50 px-4 py-3 text-primary-800 dark:border-primary-700/40 dark:bg-primary-900/20 dark:text-primary-200">
        <p class="text-sm font-medium" data-test="bulk-reauth-description">
          {{ t(isCreate ? 'admin.accounts.openaiLogin.batchCreate.description' : loginMethod === 'password_totp' ? 'admin.accounts.openaiLogin.passwordTotp.bulkDescription' : 'admin.accounts.bulkReauth.description', { scope: scopeLabel, count: targetCount }) }}
        </p>
        <dl class="mt-3 grid grid-cols-1 gap-2 text-sm sm:grid-cols-2">
          <div class="rounded-lg bg-white/70 px-3 py-2 dark:bg-dark-800/40">
            <dt class="text-xs text-primary-600 dark:text-primary-300">
              {{ t('admin.accounts.bulkActions.operationOptionsTargetLabel') }}
            </dt>
            <dd class="mt-0.5 font-medium text-primary-900 dark:text-primary-100" data-test="bulk-reauth-scope-label">
              {{ scopeLabel }}
            </dd>
          </div>
          <div class="rounded-lg bg-white/70 px-3 py-2 dark:bg-dark-800/40">
            <dt class="text-xs text-primary-600 dark:text-primary-300">
              {{ t('admin.accounts.bulkActions.operationOptionsActionLabel') }}
            </dt>
            <dd class="mt-0.5 font-medium text-primary-900 dark:text-primary-100" data-test="bulk-reauth-action-label">
              {{ t(isCreate ? createSettings?.mode === 'create-oauth' ? 'admin.accounts.openaiLogin.batchCreate.oauthOperation' : 'admin.accounts.openaiLogin.batchCreate.webOperation' : 'admin.accounts.bulkReauth.action') }}
            </dd>
          </div>
        </dl>
      </div>

      <template v-if="isCreate">
        <p v-if="createSettings" class="text-sm text-gray-600 dark:text-gray-300" data-test="bulk-create-settings-summary">
          {{ t('admin.accounts.openaiLogin.batchCreate.settingsSummary', { concurrency: createSettings.concurrency, priority: createSettings.priority, groups: createSettings.group_ids.length }) }}
        </p>
        <AccountBulkLoginCredentialForm
          ref="credentialForm"
          v-model="credentialText"
          v-model:concurrency="concurrency"
          :default-concurrency="resolvedDefaultConcurrency"
          :max-concurrency="resolvedMaxConcurrency"
        />
        <p class="text-sm text-gray-700 dark:text-gray-300" data-test="bulk-create-login-method">
          {{ t('admin.accounts.openaiLogin.passwordTotp.method') }}
        </p>
      </template>

      <div v-else class="space-y-1.5">
        <select v-model="loginMethod" class="input w-full" data-test="bulk-reauth-login-method">
          <option value="email_otp">{{ t('admin.accounts.openaiLogin.emailOtp') }}</option>
          <option value="password_totp">{{ t('admin.accounts.openaiLogin.passwordTotp.method') }}</option>
        </select>
      </div>
      <div v-if="loginMethod === 'email_otp'" class="space-y-1.5">
        <label class="text-sm font-medium text-gray-700 dark:text-gray-300" for="bulk-reauth-mail-provider-select">
          {{ t('admin.accounts.bulkReauth.mailProvider') }}
        </label>
        <select
          id="bulk-reauth-mail-provider-select"
          v-model.number="mailProviderId"
          data-test="bulk-reauth-mail-provider-select"
          class="input w-full"
          :disabled="loadingProviders"
        >
          <option :value="null">{{ t('admin.accounts.bulkReauth.mailProviderPlaceholder') }}</option>
          <option v-for="provider in enabledProviders" :key="provider.id" :value="provider.id">
            {{ provider.name }}
          </option>
        </select>
        <p v-if="providerError" class="text-sm text-red-600 dark:text-red-400" data-test="bulk-reauth-provider-error">
          {{ providerError }}
        </p>
      </div>

      <div class="space-y-1.5">
        <label class="text-sm font-medium text-gray-700 dark:text-gray-300">
          {{ t('admin.accounts.bulkReauth.loginProxy') }}
        </label>
        <ProxySelector
          v-model="oauthProxyId"
          :proxies="proxies"
          :null-label="t('admin.accounts.bulkReauth.useAccountProxy')"
          data-test="bulk-reauth-proxy-selector"
        />
      </div>

      <div v-if="!isCreate" class="space-y-1.5">
        <label class="text-sm font-medium text-gray-700 dark:text-gray-300" for="bulk-reauth-concurrency-input">
          {{ t('admin.accounts.bulkReauth.concurrency') }}
        </label>
        <input
          id="bulk-reauth-concurrency-input"
          v-model.number="concurrency"
          data-test="bulk-reauth-concurrency-input"
          type="number"
          min="1"
          :max="resolvedMaxConcurrency"
          class="input w-full"
          @blur="clampConcurrencyInput"
        />
        <div class="text-xs text-gray-500 dark:text-gray-400">
          {{ t('admin.accounts.bulkActions.operationOptionsConcurrencyHint', { default: resolvedDefaultConcurrency, max: resolvedMaxConcurrency }) }}
        </div>
      </div>

      <div class="rounded-xl border border-amber-200 bg-amber-50 px-4 py-3 text-xs text-amber-800 dark:border-amber-700/40 dark:bg-amber-900/20 dark:text-amber-200" data-test="bulk-reauth-human-action-hint">
        {{ t('admin.accounts.bulkReauth.humanActionHint') }}
      </div>
    </div>

    <template #footer>
      <div class="flex justify-end gap-3">
        <button
          type="button"
          data-test="bulk-reauth-cancel"
          class="rounded-lg bg-gray-100 px-4 py-2 text-sm font-medium text-gray-700 transition-colors hover:bg-gray-200 dark:bg-dark-600 dark:text-gray-300 dark:hover:bg-dark-500"
          @click="handleClose"
        >
          {{ t('common.cancel') }}
        </button>
        <button
          type="button"
          data-test="bulk-reauth-start"
          class="rounded-lg bg-primary-500 px-4 py-2 text-sm font-medium text-white transition-colors hover:bg-primary-600 disabled:cursor-not-allowed disabled:opacity-60"
          :disabled="isCreate ? !credentialForm?.valid : loginMethod === 'email_otp' && (!mailProviderId || loadingProviders)"
          @click="handleConfirm"
        >
          {{ isCreate ? t('admin.accounts.openaiLogin.batchCreate.start', { count: credentialForm?.count ?? 0 }) : t('admin.accounts.bulkReauth.confirm') }}
        </button>
      </div>
    </template>
  </BaseDialog>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import BaseDialog from '@/components/common/BaseDialog.vue'
import ProxySelector from '@/components/common/ProxySelector.vue'
import { listProviders, type MailProvider } from '@/api/admin/mailServices'
import type { Proxy } from '@/types'
import type { OpenAILoginCreateSettings, OpenAILoginMethod } from '@/composables/useOpenAILogin'
import AccountBulkLoginCredentialForm from './AccountBulkLoginCredentialForm.vue'
import type { AccountBulkReauthConfirmOptions } from '@/views/admin/accounts/useAccountBulkOperations'

const DEFAULT_CONCURRENCY = 5
const DEFAULT_MAX_CONCURRENCY = 50

const props = withDefaults(defineProps<{
  show: boolean
  scopeLabel: string
  targetCount: number
  proxies: Proxy[]
  mode?: 'reauth' | 'create'
  createSettings?: OpenAILoginCreateSettings
  defaultConcurrency?: number
  maxConcurrency?: number
}>(), {
  defaultConcurrency: DEFAULT_CONCURRENCY,
  maxConcurrency: DEFAULT_MAX_CONCURRENCY
})

const emit = defineEmits<{
  close: []
  confirm: [payload: AccountBulkReauthConfirmOptions]
}>()

const { t } = useI18n()
const providers = ref<MailProvider[]>([])
const loadingProviders = ref(false)
const providerError = ref('')
const mailProviderId = ref<number | null>(null)
const loginMethod = ref<OpenAILoginMethod>('email_otp')
const oauthProxyId = ref<number | null>(null)
const concurrency = ref<number | string>(DEFAULT_CONCURRENCY)
const credentialText = ref('')
const isCreate = computed(() => props.mode === 'create')
const credentialForm = ref<InstanceType<typeof AccountBulkLoginCredentialForm> | null>(null)

const enabledProviders = computed(() => providers.value.filter((provider) => provider.enabled !== false))

const normalizeMaxConcurrency = (value: number | undefined) => {
  const numeric = Number(value)
  if (!Number.isFinite(numeric)) return DEFAULT_MAX_CONCURRENCY
  return Math.max(1, Math.trunc(numeric))
}

const resolvedMaxConcurrency = computed(() => normalizeMaxConcurrency(props.maxConcurrency))

const normalizeConcurrency = (value: number | string | undefined, fallback: number) => {
  const numeric = Number(value)
  const candidate = Number.isFinite(numeric) ? Math.trunc(numeric) : fallback
  return Math.max(1, Math.min(resolvedMaxConcurrency.value, candidate))
}

const resolvedDefaultConcurrency = computed(() => {
  return normalizeConcurrency(props.defaultConcurrency, DEFAULT_CONCURRENCY)
})

const clampConcurrencyInput = () => {
  concurrency.value = normalizeConcurrency(concurrency.value, resolvedDefaultConcurrency.value)
}

const selectDefaultProvider = () => {
  const enabled = enabledProviders.value
  const defaultProvider = enabled.find((provider) => provider.is_default) ?? enabled[0]
  mailProviderId.value = defaultProvider?.id ?? null
}

async function loadProviders() {
  loadingProviders.value = true
  providerError.value = ''
  try {
    providers.value = await listProviders()
    selectDefaultProvider()
  } catch (error: any) {
    providers.value = []
    mailProviderId.value = null
    providerError.value = error?.response?.data?.message || error?.response?.data?.detail || error?.message || t('admin.accounts.bulkReauth.loadProvidersFailed')
  } finally {
    loadingProviders.value = false
  }
}

const handleClose = () => {
  credentialText.value = ''
  emit('close')
}

const handleConfirm = () => {
  const submission = isCreate.value ? credentialForm.value?.getSubmission() : null
  if (isCreate.value && !submission) return
  if (!isCreate.value && loginMethod.value === 'email_otp' && !mailProviderId.value) return
  clampConcurrencyInput()
  emit('confirm', {
    ...(submission ? { mode: 'create' as const, rows: submission.rows } : {}),
    ...(loginMethod.value === 'password_totp' ? { loginMethod: loginMethod.value } : {}),
    mailProviderId: isCreate.value ? props.createSettings?.mail_provider_id ?? null : loginMethod.value === 'password_totp' ? null : mailProviderId.value,
    oauthProxyId: oauthProxyId.value,
    concurrency: Number(concurrency.value)
  })
}

watch(
  () => [props.show, props.mode] as const,
  ([visible]) => {
    credentialText.value = ''
    if (!visible) return
    loginMethod.value = isCreate.value ? 'password_totp' : 'email_otp'
    concurrency.value = resolvedDefaultConcurrency.value
    oauthProxyId.value = isCreate.value ? props.createSettings?.oauth_proxy_id ?? null : null
    if (!isCreate.value) void loadProviders()
  },
  { immediate: true }
)
</script>
