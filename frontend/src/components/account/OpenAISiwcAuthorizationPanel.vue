<template>
  <div class="space-y-4" data-testid="siwc-authorization-panel">
    <div v-if="error" role="alert" class="rounded-lg border border-red-200 bg-red-50 px-4 py-3 text-sm text-red-700 dark:border-red-800 dark:bg-red-900/20 dark:text-red-300">{{ error }}</div>
    <OAuthAuthorizationFlow
      ref="flow"
      add-method="oauth"
      platform="openai"
      oauth-flow="siwc"
      :method-label="t('admin.accounts.oauth.authMethod')"
      :auth-url="authUrl"
      :session-id="sessionId"
      :loading="loading || loginRunning"
      :method-selection-disabled="loginRunning"
      :show-help="false"
      :show-proxy-warning="false"
      :show-cookie-option="false"
      :show-email-otp-oauth-option="true"
      :show-refresh-token-option="true"
      :refresh-token-submit-disabled="!effectiveClientId"
      initial-input-method="email_otp_oauth"
      @update:input-method="method = $event"
      @generate-url="generateUrl"
      @exchange-code="exchangeCallback"
      @validate-refresh-token="importRefreshToken"
    >
      <template #refresh-token-config>
        <div class="mb-4 space-y-3">
          <div>
            <label :for="`${fieldId}-client`" class="input-label">{{ t('admin.accounts.siwc.clientId') }}</label>
            <input :id="`${fieldId}-client`" v-model="clientId" :readonly="!!registeredClientId" class="input font-mono" data-testid="siwc-client-id" autocomplete="off" :title="registeredClientId ? t('admin.accounts.siwc.clientIdLocked') : undefined" />
          </div>
        </div>
      </template>
      <template #email-otp-oauth>
        <div class="space-y-4">
          <OpenAILoginCredentialFields v-if="method === 'password_totp'" v-model="loginCredentials" :presence="account.credentials_status" :existing="!isNew" />
          <template v-else>
            <div>
              <label :for="`${fieldId}-provider`" class="input-label">{{ t('admin.accounts.openaiLogin.mailProvider') }}</label>
              <select :id="`${fieldId}-provider`" v-model.number="providerId" class="input" data-testid="siwc-mail-provider">
                <option :value="null">{{ t('admin.accounts.openaiLogin.manualOtp.selectLabel') }}</option>
                <option v-for="provider in providers" :key="provider.id" :value="provider.id">{{ provider.name }}</option>
              </select>
            </div>
            <div>
              <label :for="`${fieldId}-email`" class="input-label">{{ t('admin.accounts.openaiLogin.email') }}</label>
              <OpenAILoginEmailCombobox :input-id="`${fieldId}-email`" v-model="email" v-model:selected-mailbox-id="mailboxId" :mailboxes="mailboxes" :provider-type="selectedProvider?.type" :disabled="loadingMail" input-test-id="siwc-email" />
            </div>
          </template>
          <div>
            <label class="input-label">{{ method === 'password_totp' ? t('admin.accounts.bulkReauth.loginProxy') : t('admin.accounts.openaiLogin.oauthProxy') }}</label>
            <ProxySelector
              :model-value="oauthProxyId"
              :proxies="proxies"
              :null-label="t('admin.accounts.openaiLogin.useAccountProxy')"
              :disabled="loading || loginRunning"
              data-testid="siwc-oauth-proxy-selector"
              @update:model-value="updateOAuthProxyId"
            />
          </div>
          <button type="button" class="btn btn-primary w-full" data-testid="siwc-login-start" :disabled="!hasManagedLogin && (loading || loginRunning || loadingMail || !canStartLogin)" @click="startLogin">
            {{ t(hasManagedLogin ? 'admin.accounts.siwc.viewProgress' : 'admin.accounts.siwc.startAuthorization') }}
          </button>
        </div>
      </template>
    </OAuthAuthorizationFlow>
    <OpenAILoginFlowLogModal v-if="!hosted" :show="showLogin" :mode="isNew ? 'create-oauth' : 'reauthorize-oauth'" :payload="loginPayload" :account-id="account.id" :credentials-status="account.credentials_status" @close="closeLogin" @completed="loginCompleted" />
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { adminAPI } from '@/api/admin'
import { listProviders, listMailboxes } from '@/api/admin/mailServices'
import type { MailProvider, Mailbox } from '@/api/admin/mailServices'
import type { Account, Proxy } from '@/types'
import { encodeOpenAILoginCredentials, type OpenAILoginCredentials } from '@/composables/useOpenAILogin'
import type { AuthInputMethod } from '@/composables/useAccountOAuth'
import { extractApiErrorCode, extractApiErrorMessage } from '@/utils/apiError'
import { isLoginMailboxEligible, matchLoginMailbox, requiresMailboxCredentials } from '@/utils/mailServices'
import { isOpenAISiwcAccount, siwcAuthorizationStatus, siwcInferenceHintKey, canUseAccountInference } from '@/utils/openaiSiwc'
import OAuthAuthorizationFlow from './OAuthAuthorizationFlow.vue'
import OpenAILoginCredentialFields from './OpenAILoginCredentialFields.vue'
import OpenAILoginEmailCombobox from './OpenAILoginEmailCombobox.vue'
import OpenAILoginFlowLogModal from '@/components/admin/account/OpenAILoginFlowLogModal.vue'
import ProxySelector from '@/components/common/ProxySelector.vue'

const props = withDefaults(defineProps<{
  account: Account
  proxies?: Proxy[]
  isNew?: boolean
  managed?: boolean
  managedActive?: boolean
  managedRunning?: boolean
  managedAccountId?: number | null
}>(), { proxies: () => [], isNew: false, managed: false, managedActive: false, managedRunning: false, managedAccountId: null })
const emit = defineEmits<{
  authorized: [account: Account]
  updated: [account: Account]
  'start-login': [request: { account: Account; payload: Record<string, unknown> }]
  'view-login': []
}>()
const { t } = useI18n()
const fieldId = computed(() => `siwc-${props.account.id}`)
const flow = ref<{ authCode: string; reset: (options?: { preserveInputMethod?: boolean }) => void } | null>(null)
const method = ref<AuthInputMethod>('email_otp_oauth')
const accountState = ref(props.account)
const authUrl = ref('')
const sessionId = ref('')
const loading = ref(false)
const error = ref('')
const oauthProxyId = ref<number | null>(null)
const clientId = ref('')
const email = ref('')
const loginCredentials = ref<OpenAILoginCredentials>({})
const showLogin = ref(false)
const loginPayload = ref<Record<string, unknown> | null>(null)
const hosted = computed(() => props.managed && !props.isNew)
const hasManagedLogin = computed(() => hosted.value && props.managedActive && props.managedAccountId === props.account.id)
const loginRunning = computed(() => showLogin.value || hosted.value && props.managedRunning)
const providers = ref<MailProvider[]>([])
const mailboxes = ref<Mailbox[]>([])
const providerId = ref<number | null>(null)
const mailboxId = ref<number | null>(null)
const loadingMail = ref(false)
let generation = 0
let mailGeneration = 0
const registeredClientId = computed(() => typeof accountState.value.credentials?.client_id === 'string' ? accountState.value.credentials?.client_id : '')
const effectiveClientId = computed(() => registeredClientId.value || clientId.value.trim())
const selectedProvider = computed(() => providers.value.find(provider => provider.id === providerId.value))
const matchedMailbox = computed(() => matchLoginMailbox(mailboxes.value, email.value))
const selectedEmail = computed(() => requiresMailboxCredentials(selectedProvider.value?.type) ? matchedMailbox.value?.email || '' : email.value.trim())
const canStartLogin = computed(() => method.value === 'password_totp'
  ? (!props.isNew || !!loginCredentials.value.email?.trim() && !!loginCredentials.value.password)
  : !!selectedEmail.value)

watch(method, value => {
  clearAuthorizationAttempt()
  closeLogin()
  if (value !== 'email_otp_oauth' && value !== 'password_totp') oauthProxyId.value = null
})
watch(registeredClientId, value => { clientId.value = value }, { immediate: true })
watch(() => props.account, (account) => {
  const previous = accountState.value
  accountState.value = account
  if (account.id === previous.id && isOpenAISiwcAccount(account) === isOpenAISiwcAccount(previous) &&
    account.credentials?.client_id === previous.credentials?.client_id &&
    account.proxy_id === previous.proxy_id &&
    siwcAuthorizationStatus(account) === siwcAuthorizationStatus(previous) &&
    JSON.stringify(account.openai_siwc_eligibility) === JSON.stringify(previous.openai_siwc_eligibility)) return
  const sameAccount = account.id === previous.id && isOpenAISiwcAccount(account) === isOpenAISiwcAccount(previous)
  const callback = sameAccount ? flow.value?.authCode || '' : ''
  generation++
  loading.value = false
  authUrl.value = ''
  sessionId.value = ''
  error.value = ''
  oauthProxyId.value = null
  clientId.value = registeredClientId.value
  if (!sameAccount) email.value = ''
  loginCredentials.value = {}
  closeLogin()
  flow.value?.reset({ preserveInputMethod: sameAccount })
  if (flow.value) flow.value.authCode = callback
})
watch(providerId, async value => {
  const current = ++mailGeneration
  mailboxes.value = []
  mailboxId.value = null
  loadingMail.value = false
  if (!value) return
  loadingMail.value = true
  try {
    const result = await listMailboxes(value)
    if (current === mailGeneration) mailboxes.value = result.filter(mailbox => isLoginMailboxEligible(mailbox, selectedProvider.value?.type))
  } catch {
    if (current === mailGeneration) error.value = t('admin.accounts.openaiLogin.loadMailboxesFailed')
  } finally {
    if (current === mailGeneration) loadingMail.value = false
  }
})
watch(mailboxId, value => {
  const mailbox = mailboxes.value.find(item => item.id === value)
  if (mailbox) email.value = mailbox.email || mailbox.mailbox || ''
})
void listProviders().then(result => { providers.value = result.filter(provider => provider.enabled !== false) }).catch(() => {})
onBeforeUnmount(() => { generation++; mailGeneration++; loginPayload.value = null; loginCredentials.value = {} })

async function request<T>(operation: () => Promise<T>): Promise<{ ok: true; value: T } | { ok: false; error: unknown } | null> {
  if (loading.value || !isOpenAISiwcAccount(accountState.value)) return null
  const current = generation
  loading.value = true
  error.value = ''
  try {
    const result = await operation()
    return current === generation ? { ok: true, value: result } : null
  } catch (err) {
    if (current === generation) {
      const reason = extractApiErrorCode(err)
      error.value = reason === 'OPENAI_SIWC_MANUAL_AUTH_REQUIRED'
        ? t('admin.accounts.siwc.manualAuthRequired')
        : extractApiErrorMessage(err, t('admin.accounts.oauth.authFailed'))
    }
    return current === generation ? { ok: false, error: err } : null
  } finally {
    if (current === generation) loading.value = false
  }
}

function acceptAccount(account: Account) {
  if (account?.id !== props.account.id || !isOpenAISiwcAccount(account) ||
    registeredClientId.value && account.credentials?.client_id !== registeredClientId.value) {
    error.value = t('admin.accounts.oauth.authFailed')
    return false
  }
  accountState.value = account
  clearAuthorizationAttempt()
  loginCredentials.value = {}
  flow.value?.reset({ preserveInputMethod: true })
  emit('updated', account)
  if (canUseAccountInference(account)) emit('authorized', account)
  else error.value = t(siwcAuthorizationStatus(account) === 'scope_insufficient' ? 'admin.accounts.siwc.scopeInsufficient' : siwcInferenceHintKey(account))
  return true
}

function clearAuthorizationAttempt() {
  generation++
  loading.value = false
  authUrl.value = ''
  sessionId.value = ''
  error.value = ''
  if (flow.value) flow.value.authCode = ''
}

function updateOAuthProxyId(value: number | null) {
  if (loading.value || loginRunning.value || value === oauthProxyId.value) return
  oauthProxyId.value = value
  clearAuthorizationAttempt()
}

async function generateUrl() {
  const result = await request(() => adminAPI.accounts.generateOpenAISiwcAuthUrl(props.account.id))
  if (result?.ok) { authUrl.value = result.value.auth_url; sessionId.value = result.value.session_id }
}
async function exchangeCallback(callbackUrl: string) {
  if (loading.value || !sessionId.value || !callbackUrl.trim()) return
  const current = generation
  const accountId = props.account.id
  const originalSession = sessionId.value
  const result = await request(() => adminAPI.accounts.exchangeOpenAISiwcCode(accountId, originalSession, callbackUrl.trim()))
  if (!result || current !== generation) return
  if (result.ok && acceptAccount(result.value)) return
  const failure = !result.ok && result.error && typeof result.error === 'object'
    ? result.error as { status?: number; response?: { status?: number } }
    : undefined
  const status = failure?.status ?? failure?.response?.status
  const reason = result.ok ? undefined : extractApiErrorCode(result.error)
  const definitive = status === 400
  if (definitive && reason === 'OPENAI_SIWC_INVALID_CALLBACK') return
  const message = error.value
  // A consumed callback may have persisted registration or authorization before the response was lost.
  if (!definitive || reason !== 'OPENAI_SIWC_INVALID_SESSION') {
    loading.value = true
    try {
      const account = await adminAPI.accounts.getById(accountId)
      if (current !== generation) return
      if (account.id === accountId && isOpenAISiwcAccount(account)) {
        accountState.value = account
        emit('updated', account)
      }
    } catch { /* Keep the callback; a fresh one-time session is required regardless of read outcome. */ }
    finally { if (current === generation) loading.value = false }
  }
  if (current !== generation || sessionId.value !== originalSession) return
  authUrl.value = ''
  sessionId.value = ''
  error.value = `${message} ${t('admin.accounts.siwc.regenerateCallback')}`.trim()
}
async function importRefreshToken(refreshToken: string) {
  if (!effectiveClientId.value) return
  if (/[\r\n]/.test(refreshToken.trim())) { error.value = t('admin.accounts.siwc.singleRefreshToken'); return }
  const result = await request(() => adminAPI.accounts.importOpenAISiwcRefreshToken({ oauth_flow: 'siwc', account_id: props.account.id, refresh_token: refreshToken.trim(), client_id: effectiveClientId.value }))
  if (result?.ok) acceptAccount(result.value)
}
function startLogin() {
  if (hasManagedLogin.value) { emit('view-login'); return }
  if (!canStartLogin.value || loginRunning.value || loading.value) return
  const password = method.value === 'password_totp'
  loginPayload.value = {
    oauth_flow: 'siwc', account_id: props.account.id,
    ...(oauthProxyId.value ? { oauth_proxy_id: oauthProxyId.value } : {}),
    ...(password ? encodeOpenAILoginCredentials(loginCredentials.value) : { email: selectedEmail.value, ...(providerId.value ? { mail_provider_id: providerId.value } : {}), ...(matchedMailbox.value?.id || mailboxId.value ? { mailbox_id: matchedMailbox.value?.id || mailboxId.value } : {}) }),
    ...(props.isNew ? { name: props.account.name, concurrency: props.account.concurrency, priority: props.account.priority, group_ids: props.account.groups?.map(group => group.id) ?? [] } : {})
  }
  if (hosted.value) {
    emit('start-login', { account: props.account, payload: loginPayload.value })
    loginPayload.value = null
    loginCredentials.value = {}
  } else showLogin.value = true
}
function closeLogin() { showLogin.value = false; loginPayload.value = null }
function loginCompleted(account: Account) { if (!showLogin.value) return; closeLogin(); acceptAccount(account) }
</script>
