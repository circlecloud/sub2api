<template>
  <div
    class="rounded-lg border border-[#b07fff] bg-[#211d25] p-4 text-[#ffffff] shadow-[0_0_0_1px_rgba(176,127,255,0.15)]"
    data-testid="kiro-oauth-panel"
  >
    <div class="mb-4">
      <h4 class="font-semibold text-[#ffffff]">
        {{ t('admin.accounts.oauth.kiro.title') }}
      </h4>
    </div>

    <div class="mb-4 rounded-lg border border-[#b07fff] bg-[#16191f]/70 p-3" data-testid="kiro-oauth-method-selector">
      <label class="mb-2 block text-sm font-medium text-[#c1bec6]">
        {{ t('admin.accounts.oauth.kiro.authMethod') }}
      </label>
      <div class="grid gap-2 sm:grid-cols-3">
        <label :class="methodOptionClass('device')" data-testid="kiro-auth-method-device-label">
          <input
            v-model="authMethod"
            type="radio"
            value="device"
            class="accent-[#9f63ff] focus:ring-[#9f63ff]"
            data-testid="kiro-auth-method-device"
          />
          <span class="text-sm font-medium">
            {{ t('admin.accounts.oauth.kiro.deviceAuthMethod') }}
          </span>
        </label>
        <label :class="methodOptionClass('iam_sso')">
          <input
            v-model="authMethod"
            type="radio"
            value="iam_sso"
            class="accent-[#9f63ff] focus:ring-[#9f63ff]"
            data-testid="kiro-auth-method-iam-sso"
          />
          <span class="text-sm font-medium">
            {{ t('admin.accounts.oauth.kiro.iamSSOAuth') }}
          </span>
        </label>
        <label :class="methodOptionClass('refresh_token')">
          <input
            v-model="authMethod"
            type="radio"
            value="refresh_token"
            class="accent-[#9f63ff] focus:ring-[#9f63ff]"
            data-testid="kiro-auth-method-refresh-token"
          />
          <span class="text-sm font-medium">
            {{ t('admin.accounts.oauth.kiro.refreshTokenAuth') }}
          </span>
        </label>
      </div>
    </div>

    <div v-if="authMethod === 'device'" class="space-y-4">
      <p class="text-sm text-[#c1bec6]">
        {{ t('admin.accounts.oauth.kiro.deviceFlowDesc') }}
      </p>
      <div>
        <label class="input-label">{{ t('admin.accounts.oauth.kiro.region') }}</label>
        <input
          v-model="region"
          type="text"
          class="input w-full font-mono text-sm"
          :placeholder="t('admin.accounts.oauth.kiro.regionPlaceholder')"
        />
      </div>

      <button
        type="button"
        class="btn w-full border-[#b07fff] bg-[#b07fff] text-white hover:bg-[#9f63ff] focus:ring-[#9f63ff]"
        :disabled="loading || autoPolling"
        data-testid="kiro-device-auth-start"
        @click="handleStart"
      >
        <svg v-if="loading" class="-ml-1 mr-2 h-4 w-4 animate-spin" fill="none" viewBox="0 0 24 24">
          <circle class="opacity-25" cx="12" cy="12" r="10" stroke="currentColor" stroke-width="4" />
          <path
            class="opacity-75"
            fill="currentColor"
            d="M4 12a8 8 0 018-8V0C5.373 0 0 5.373 0 12h4zm2 5.291A7.962 7.962 0 014 12H0c0 3.042 1.135 5.824 3 7.938l3-2.647z"
          />
        </svg>
        {{ loading ? t('admin.accounts.oauth.kiro.starting') : t('admin.accounts.oauth.kiro.startDeviceAuth') }}
      </button>

      <div v-if="session" class="space-y-3 rounded-lg border border-[#b07fff]/60 bg-[#16191f]/80 p-4">
        <div>
          <label class="input-label">{{ t('admin.accounts.oauth.kiro.verificationUrl') }}</label>
          <div class="flex gap-2">
            <input
              :value="session.verification_uri_complete || session.verification_uri"
              readonly
              type="text"
              class="input flex-1 bg-gray-50 font-mono text-xs dark:bg-gray-700"
            />
            <a
              :href="session.verification_uri_complete || session.verification_uri"
              target="_blank"
              rel="noopener noreferrer"
              class="btn btn-secondary"
            >
              {{ t('admin.accounts.oauth.kiro.open') }}
            </a>
          </div>
        </div>

        <div>
          <label class="input-label">{{ t('admin.accounts.oauth.kiro.userCode') }}</label>
          <div class="rounded-lg bg-[#352f3d] px-4 py-3 text-center font-mono text-2xl font-semibold tracking-widest text-[#ffffff]">
            {{ session.user_code }}
          </div>
        </div>

        <div class="flex items-center justify-between gap-3 text-sm text-[#c1bec6]">
          <span>{{ t('admin.accounts.oauth.kiro.pollStatus') }}: {{ statusLabel }}</span>
          <button
            v-if="autoPolling && !isCompleted"
            type="button"
            class="btn btn-secondary text-sm"
            data-testid="kiro-cancel-polling"
            @click="handleCancelPolling"
          >
            {{ t('common.cancel') }}
          </button>
        </div>

        <p v-if="pollResult?.error" class="text-sm text-red-600 dark:text-red-400">
          {{ pollResult.error }}
        </p>
        <p v-if="isCompleted" class="text-sm text-green-600 dark:text-green-400">
          {{ t('admin.accounts.oauth.kiro.authorized') }}
        </p>
      </div>
    </div>

    <div v-else-if="authMethod === 'iam_sso'" class="space-y-4 rounded-lg border border-[#b07fff]/60 bg-[#16191f]/80 p-4">
      <p class="text-sm text-[#c1bec6]">
        {{ t('admin.accounts.oauth.kiro.iamSSODesc') }}
      </p>
      <div>
        <label class="input-label">{{ t('admin.accounts.oauth.kiro.region') }}</label>
        <input v-model="region" type="text" class="input w-full font-mono text-sm" placeholder="region" />
      </div>
      <div>
        <label class="input-label">{{ t('admin.accounts.oauth.kiro.startURL') }}</label>
        <input
          v-model="iamSSOStartURL"
          type="text"
          class="input w-full font-mono text-sm"
          placeholder="https://view.awsapps.com/start"
          data-testid="kiro-iam-sso-start-url-input"
        />
      </div>
      <button
        type="button"
        class="btn w-full border-[#b07fff] bg-[#b07fff] text-white hover:bg-[#9f63ff] focus:ring-[#9f63ff]"
        :disabled="loading"
        data-testid="kiro-iam-sso-start"
        @click="handleIAMSSOStart"
      >
        {{ loading ? t('admin.accounts.oauth.kiro.starting') : t('admin.accounts.oauth.kiro.startIAMSSO') }}
      </button>
      <div v-if="iamSSOSession" class="space-y-3 rounded-lg border border-[#b07fff]/50 bg-[#352f3d]/70 p-3">
        <a
          :href="iamSSOSession.authorize_url"
          target="_blank"
          rel="noopener noreferrer"
          class="btn btn-secondary w-full"
          data-testid="kiro-iam-sso-authorize-url"
        >
          {{ t('admin.accounts.oauth.kiro.open') }}
        </a>
        <div>
          <label class="input-label">{{ t('admin.accounts.oauth.kiro.callbackURL') }}</label>
          <textarea
            v-model="iamSSOCallbackURL"
            rows="3"
            class="input w-full resize-y font-mono text-sm"
            placeholder="http://127.0.0.1/oauth/callback?code=...&state=..."
            data-testid="kiro-iam-sso-callback-input"
          ></textarea>
        </div>
        <button
          type="button"
          class="btn w-full border-[#b07fff] bg-[#b07fff] text-white hover:bg-[#9f63ff] focus:ring-[#9f63ff]"
          :disabled="loading || !iamSSOCallbackURL.trim()"
          data-testid="kiro-iam-sso-complete"
          @click="handleIAMSSOComplete"
        >
          {{ loading ? t('admin.accounts.oauth.kiro.importing') : t('admin.accounts.oauth.kiro.completeIAMSSO') }}
        </button>
      </div>
    </div>

    <div v-else class="space-y-4 rounded-lg border border-[#b07fff]/60 bg-[#16191f]/80 p-4">
      <p class="text-sm text-[#c1bec6]">
        {{ t('admin.accounts.oauth.kiro.socialRefreshTokenDesc') }}
      </p>
      <KiroTokenImportPanel
        v-model:credentials="credentialsProxy"
        :proxy-id="props.proxyId"
        embedded
        @imported="handleTokenImported"
      />
    </div>

    <div v-if="error" class="mt-3 rounded-lg border border-red-200 bg-red-50 p-3 dark:border-red-700 dark:bg-red-900/30">
      <p class="text-sm text-red-600 dark:text-red-400">{{ error }}</p>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useKiroOAuth } from '@/composables/useKiroOAuth'
import KiroTokenImportPanel from '@/components/account/KiroTokenImportPanel.vue'

const props = defineProps<{
  credentials: Record<string, unknown>
  proxyId?: number | null
}>()

const emit = defineEmits<{
  'update:credentials': [value: Record<string, unknown>]
  authorized: [value: Record<string, unknown>]
}>()

const { t } = useI18n()
const {
  session,
  iamSSOSession,
  pollResult,
  loading,
  error,
  startDeviceAuth,
  pollDeviceAuth,
  startIAMSSOLogin,
  completeIAMSSOLogin
} = useKiroOAuth()
type KiroOAuthMethod = 'device' | 'iam_sso' | 'refresh_token'

const authMethod = ref<KiroOAuthMethod>('device')
const region = ref(typeof props.credentials.region === 'string' ? props.credentials.region : 'us-east-1')
const iamSSOStartURL = ref('https://view.awsapps.com/start')
const iamSSOCallbackURL = ref('')
const autoPolling = ref(false)
let pollTimer: number | null = null

const methodOptionClass = (method: KiroOAuthMethod) => [
  'flex cursor-pointer items-center gap-2 rounded-lg border px-3 py-2 transition-colors',
  authMethod.value === method
    ? 'border-[#9f63ff] bg-[#352f3d] text-[#ffffff] shadow-[0_0_0_1px_rgba(176,127,255,0.3)]'
    : 'border-[#b07fff]/30 bg-[#211d25]/40 text-[#c1bec6] hover:border-[#9f63ff]/70 hover:bg-[#352f3d]/70'
]

const terminalPollStatuses = new Set(['completed', 'access_denied', 'expired', 'error'])
const isCompleted = computed(() => pollResult.value?.status === 'completed')
const statusLabel = computed(() => pollResult.value?.status || t('admin.accounts.oauth.kiro.waiting'))

const stopPolling = () => {
  if (pollTimer !== null) {
    window.clearTimeout(pollTimer)
    pollTimer = null
  }
}

const credentialsProxy = computed({
  get: () => props.credentials,
  set: (value: Record<string, unknown>) => emit('update:credentials', value)
})

const mergeCredentials = (nextCredentials: Record<string, unknown>) => {
  const credentials = { ...props.credentials, ...nextCredentials }
  emit('update:credentials', credentials)
  emit('authorized', credentials)
}

const handleTokenImported = (credentials: Record<string, unknown>) => {
  mergeCredentials(credentials)
}

const schedulePoll = () => {
  stopPolling()
  if (!autoPolling.value) return
  const intervalSeconds = pollResult.value?.interval || session.value?.interval || 5
  pollTimer = window.setTimeout(async () => {
    if (!autoPolling.value) return
    const result = await pollDeviceAuth()
    if (result?.credentials) {
      mergeCredentials(result.credentials)
    }
    if (result && !terminalPollStatuses.has(result.status) && autoPolling.value) {
      schedulePoll()
      return
    }
    autoPolling.value = false
  }, Math.max(1, intervalSeconds) * 1000)
}

const handleStart = async () => {
  autoPolling.value = false
  stopPolling()
  const ok = await startDeviceAuth(region.value, props.proxyId)
  if (ok) {
    autoPolling.value = true
    schedulePoll()
  }
}

const handleIAMSSOStart = async () => {
  autoPolling.value = false
  stopPolling()
  const payload: { region?: string; start_url?: string; proxy_id?: number } = {}
  if (region.value.trim()) payload.region = region.value.trim()
  if (iamSSOStartURL.value.trim()) payload.start_url = iamSSOStartURL.value.trim()
  if (props.proxyId && props.proxyId > 0) payload.proxy_id = props.proxyId
  await startIAMSSOLogin(payload)
}

const handleIAMSSOComplete = async () => {
  const callbackURL = iamSSOCallbackURL.value.trim()
  const sessionID = iamSSOSession.value?.session_id
  if (!callbackURL || !sessionID) return
  const result = await completeIAMSSOLogin({ session_id: sessionID, callback_url: callbackURL })
  if (result?.credentials) {
    mergeCredentials(result.credentials)
  }
}

const handleCancelPolling = () => {
  autoPolling.value = false
  stopPolling()
}

watch(authMethod, () => {
  autoPolling.value = false
  stopPolling()
})

onBeforeUnmount(() => {
  autoPolling.value = false
  stopPolling()
})
</script>
