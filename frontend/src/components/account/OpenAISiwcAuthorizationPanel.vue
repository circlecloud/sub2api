<template>
  <div class="space-y-4" data-testid="siwc-authorization-panel">
    <div v-if="errorMessage" role="alert" class="rounded-lg border border-red-200 bg-red-50 px-4 py-3 text-sm text-red-700 dark:border-red-800 dark:bg-red-900/20 dark:text-red-300">{{ errorMessage }}</div>
    <OAuthAuthorizationFlow
      v-if="!creationOutcomeUnknown && !missingRegistration"
      ref="flow"
      add-method="oauth"
      platform="openai"
      oauth-flow="siwc"
      :method-label="t('admin.accounts.oauth.authMethod')"
      :auth-url="authUrl"
      :session-id="sessionId"
      :loading="loading || loginRunning"
      :method-selection-disabled="loginRunning || creationPending"
      :show-help="false"
      :show-proxy-warning="false"
      :show-cookie-option="false"
      :show-email-otp-oauth-option="true"
      :show-refresh-token-option="true"
      :refresh-token-submit-disabled="!effectiveClientId"
      :initial-input-method="initialMethod"
      @update:input-method="method = $event"
      @generate-url="generateUrl"
      @exchange-code="exchangeCallback"
      @validate-refresh-token="importRefreshToken"
    >
      <template #refresh-token-config>
        <div class="mb-4 space-y-3">
          <div>
            <label :for="`${fieldId}-client`" class="input-label">{{ t('admin.accounts.siwc.clientId') }}</label>
            <input :id="`${fieldId}-client`" v-model="clientId" :readonly="!isNew" class="input font-mono" data-testid="siwc-client-id" autocomplete="off" :title="isNew ? undefined : t('admin.accounts.siwc.clientIdLocked')" />
          </div>
        </div>
      </template>
      <template #email-otp-oauth>
        <div class="space-y-4">
          <OpenAILoginCredentialFields v-if="method === 'password_totp'" v-model="loginCredentials" :presence="loginCredentialStatus" :existing="!isNew" :disabled="loginRunning" />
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
    <OpenAILoginFlowLogModal
      v-if="!hosted"
      :show="showLogin"
      :mode="isNew ? 'create-oauth' : 'reauthorize-oauth'"
      :payload="loginPayload"
      :account-id="account?.id"
      :siwc-parent-workspace="isNew ? parentWorkspace : undefined"
      :siwc-parent-account-id="canManageSIWCAuthorization(account) ? account?.parent_account_id ?? undefined : undefined"
      :credentials-status="loginCredentialStatus"
      :retry-disabled="isNew"
      :format-run-error="isNew ? newLoginError : undefined"
      :validate-account="isNew ? validateNewAccount : undefined"
      @close="closeLogin"
      @completed="loginCompleted"
      @settled="loginSettled"
    />
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, ref, shallowRef, useId, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { adminAPI } from '@/api/admin'
import { listProviders, listMailboxes } from '@/api/admin/mailServices'
import type { MailProvider, Mailbox } from '@/api/admin/mailServices'
import type { Account, OpenAISiwcCreateShadowOptions, OpenAISiwcParentLogin, Proxy } from '@/types'
import { encodeOpenAILoginCredentials, type OpenAILoginCredentials } from '@/composables/useOpenAILogin'
import type { AuthInputMethod } from '@/composables/useAccountOAuth'
import { extractApiErrorCode, extractApiErrorMessage } from '@/utils/apiError'
import { isLoginMailboxEligible, matchLoginMailbox, requiresMailboxCredentials } from '@/utils/mailServices'
import { canManageSIWCAuthorization, isOpenAISiwcShadow, siwcAuthorizationStatus, siwcInferenceHintKey, canUseAccountInference, siwcParentErrorKey, type OpenAISiwcParentWorkspace } from '@/utils/openaiSiwc'
import OAuthAuthorizationFlow from './OAuthAuthorizationFlow.vue'
import OpenAILoginCredentialFields from './OpenAILoginCredentialFields.vue'
import OpenAILoginEmailCombobox from './OpenAILoginEmailCombobox.vue'
import OpenAILoginFlowLogModal from '@/components/admin/account/OpenAILoginFlowLogModal.vue'
import ProxySelector from '@/components/common/ProxySelector.vue'

const props = withDefaults(defineProps<{
  account?: Account
  createShadow?: OpenAISiwcCreateShadowOptions
  parentLogin?: OpenAISiwcParentLogin
  parentWorkspace?: OpenAISiwcParentWorkspace
  proxies?: Proxy[]
  managed?: boolean
  managedActive?: boolean
  managedRunning?: boolean
  managedAccountId?: number | null
}>(), { proxies: () => [], managed: false, managedActive: false, managedRunning: false, managedAccountId: null })
const emit = defineEmits<{
  created: [account: Account, options: OpenAISiwcCreateShadowOptions]
  'creation-interrupted': []
  authorized: [account: Account]
  updated: [account: Account]
  'start-login': [request: { account: Account; payload: Record<string, unknown> }]
  'view-login': []
}>()
const { t } = useI18n()
const fieldId = `siwc-${useId()}`
const isNew = computed(() => !!props.createShadow && !props.account)
const initialMethod = computed<AuthInputMethod>(() => isNew.value && props.parentLogin?.has_password ? 'password_totp' : 'email_otp_oauth')
const flow = ref<{ authCode: string; reset: (options?: { preserveInputMethod?: boolean }) => void } | null>(null)
const method = ref<AuthInputMethod>(initialMethod.value)
const accountState = ref(props.account)
const authUrl = ref('')
const sessionId = ref('')
const loading = ref(false)
const creationRequest = shallowRef<AbortController>()
const creationPending = computed(() => !!creationRequest.value)
const creationOutcomeUnknown = ref(false)
const error = ref('')
const oauthProxyId = ref<number | null>(null)
const newClientId = ref('')
const email = ref(isNew.value ? props.parentLogin?.email || '' : '')
const loginCredentials = ref<OpenAILoginCredentials>(initialLoginCredentials())
const showLogin = ref(false)
const loginPayload = ref<Record<string, unknown> | null>(null)
const hosted = computed(() => props.managed && !!props.account)
const hasManagedLogin = computed(() => hosted.value && props.managedActive && props.managedAccountId === props.account?.id)
const loginRunning = computed(() => showLogin.value || hosted.value && props.managedRunning)
const providers = ref<MailProvider[]>([])
const mailboxes = ref<Mailbox[]>([])
const providerId = ref<number | null>(null)
const mailboxId = ref<number | null>(null)
const loadingMail = ref(false)
let generation = 0
let mailGeneration = 0
let clearCallbackOnNextLink = false
const registeredClientId = computed(() => typeof accountState.value?.credentials?.client_id === 'string' ? accountState.value.credentials.client_id : '')
const clientId = computed({
  get: () => isNew.value ? newClientId.value : registeredClientId.value,
  set: value => { if (isNew.value) newClientId.value = value }
})
const effectiveClientId = computed(() => isNew.value ? newClientId.value.trim() : registeredClientId.value)
const missingRegistration = computed(() => isOpenAISiwcShadow(accountState.value) && !registeredClientId.value)
const errorMessage = computed(() => {
  if (creationOutcomeUnknown.value) return t('admin.accounts.siwc.createOutcomeUnknown')
  return error.value || (missingRegistration.value ? t('admin.accounts.siwc.eligibility.registrationInvalid') : '')
})
const selectedProvider = computed(() => providers.value.find(provider => provider.id === providerId.value))
const matchedMailbox = computed(() => matchLoginMailbox(mailboxes.value, email.value))
const selectedEmail = computed(() => requiresMailboxCredentials(selectedProvider.value?.type) ? matchedMailbox.value?.email || '' : email.value.trim())
const loginCredentialStatus = computed(() => {
  if (!isNew.value) return props.account?.credentials_status
  const parent = props.parentLogin
  if (!parent?.email || loginCredentials.value.email?.trim().toLowerCase() !== parent.email.toLowerCase()) return undefined
  return { has_password: parent.has_password, has_totp_secret: parent.has_totp_secret }
})
const canStartLogin = computed(() => method.value === 'password_totp'
  ? (!isNew.value || !!loginCredentials.value.email?.trim() && !!(loginCredentials.value.password || loginCredentialStatus.value?.has_password))
  : !!selectedEmail.value)

function initialLoginCredentials(): OpenAILoginCredentials {
  if (!isNew.value) return {}
  return {
    email: props.parentLogin?.email,
    totp_mode: props.parentLogin?.has_totp_secret ? 'auto' : 'manual'
  }
}

watch(method, value => {
  if (creationRequest.value) {
    creationRequest.value.abort()
    markCreationOutcomeUnknown()
  }
  clearAuthorizationAttempt()
  closeLogin()
  if (value !== 'email_otp_oauth' && value !== 'password_totp') oauthProxyId.value = null
}, { flush: 'sync' })
watch(() => props.account, (account) => {
  const previous = accountState.value
  accountState.value = account
  const sameAccount = !!account && !!previous && account.id === previous.id && isOpenAISiwcShadow(account) === isOpenAISiwcShadow(previous)
  if (sameAccount &&
    account.parent_account_id === previous.parent_account_id &&
    account.credentials?.client_id === previous.credentials?.client_id &&
    account.proxy_id === previous.proxy_id &&
    siwcAuthorizationStatus(account) === siwcAuthorizationStatus(previous) &&
    JSON.stringify(account.openai_siwc_eligibility) === JSON.stringify(previous.openai_siwc_eligibility)) return
  const callback = sameAccount ? flow.value?.authCode || '' : ''
  generation++
  loading.value = false
  authUrl.value = ''
  sessionId.value = ''
  error.value = ''
  oauthProxyId.value = null
  if (!sameAccount) {
    newClientId.value = ''
    email.value = isNew.value ? props.parentLogin?.email || '' : ''
    clearCallbackOnNextLink = false
  }
  loginCredentials.value = initialLoginCredentials()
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
onBeforeUnmount(() => {
  generation++
  mailGeneration++
  const pendingCreation = creationRequest.value
  if (pendingCreation && !pendingCreation.signal.aborted) pendingCreation.abort()
  if (pendingCreation || (isNew.value && showLogin.value && loginPayload.value)) emit('creation-interrupted')
  loginPayload.value = null
  loginCredentials.value = {}
})

async function request<T>(operation: (signal?: AbortSignal) => Promise<T>, { displayError = true, createsAccount = false } = {}): Promise<{ ok: true; value: T } | { ok: false; error: unknown } | null> {
  if (loading.value || loginRunning.value || creationOutcomeUnknown.value ||
    (!isNew.value && (!isOpenAISiwcShadow(accountState.value) || missingRegistration.value))) return null
  const current = generation
  const controller = createsAccount && isNew.value ? new AbortController() : undefined
  creationRequest.value = controller
  loading.value = true
  error.value = ''
  try {
    const result = await operation(controller?.signal)
    return current === generation ? { ok: true, value: result } : null
  } catch (err) {
    if (current !== generation) return null
    if (displayError) {
      const reason = extractApiErrorCode(err)
      error.value = authorizationError(reason) || extractApiErrorMessage(err, t('admin.accounts.oauth.authFailed'))
    }
    return { ok: false, error: err }
  } finally {
    if (creationRequest.value === controller) creationRequest.value = undefined
    if (current === generation) loading.value = false
  }
}

function validateNewAccount(account: Account | undefined): string | undefined {
  if (account && Number.isInteger(account.id) && account.id > 0 &&
    account.parent_account_id === props.createShadow?.parent_account_id && isOpenAISiwcShadow(account)) {
    if (canUseAccountInference(account)) return undefined
    if (siwcAuthorizationStatus(account) === 'scope_insufficient') return t('admin.accounts.siwc.scopeInsufficient')
  }
  return markCreationOutcomeUnknown()
}

function acceptAccount(account: Account) {
  if (isNew.value && props.createShadow) {
    const validationError = validateNewAccount(account)
    clearAuthorizationAttempt()
    loginCredentials.value = initialLoginCredentials()
    if (validationError) error.value = validationError
    else emit('created', account, props.createShadow)
    return true
  }
  if (!props.account || account?.id !== props.account.id || !isOpenAISiwcShadow(account) ||
    account.parent_account_id !== props.account.parent_account_id || missingRegistration.value || account.credentials?.client_id !== registeredClientId.value) {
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
  clearCallbackOnNextLink = false
  if (flow.value) flow.value.authCode = ''
}

function updateOAuthProxyId(value: number | null) {
  if (loading.value || loginRunning.value || value === oauthProxyId.value) return
  oauthProxyId.value = value
  clearAuthorizationAttempt()
}

async function generateUrl() {
  const target = props.account?.id ?? props.createShadow
  if (target === undefined) return
  const current = generation
  const result = await request(() => adminAPI.accounts.generateOpenAISiwcAuthUrl(target))
  if (!result?.ok || current !== generation) return
  if (clearCallbackOnNextLink && flow.value) flow.value.authCode = ''
  clearCallbackOnNextLink = false
  authUrl.value = result.value.auth_url
  sessionId.value = result.value.session_id
}

function callbackErrorKey(reason: string | undefined, status: number | undefined): string {
  switch (reason) {
    case 'OPENAI_SIWC_ACCOUNT_CHANGED':
    case 'OPENAI_SIWC_ACCOUNT_MISMATCH':
      return 'accountChanged'
    case 'OPENAI_SIWC_EXCHANGE_UNAVAILABLE':
      return 'upstreamUnavailable'
    case 'OPENAI_SIWC_OAUTH_ERROR':
      if (status === 400) return 'exchangeRejected'
      if (status === 502) return 'upstreamUnavailable'
      break
    case 'OPENAI_SIWC_INVALID_TOKEN_RESPONSE':
    case 'OPENAI_SIWC_INVALID_IDENTITY':
    case 'OPENAI_SIWC_IDENTITY_MISMATCH':
    case 'OPENAI_SIWC_MANUAL_AUTH_REQUIRED':
      return 'authorizationUnverified'
    case 'OPENAI_SIWC_ACCOUNT_READ_FAILED':
    case 'OPENAI_SIWC_REFRESH_LOCK_UNAVAILABLE':
    case 'OPENAI_SIWC_REFRESH_LEASE_INVALID':
    case 'OPENAI_SIWC_AUTHORIZATION_LOCK_TIMEOUT':
    case 'OPENAI_SIWC_NOT_CONFIGURED':
      return 'temporarilyUnavailable'
    case 'OPENAI_SIWC_CREDENTIAL_SAVE_FAILED':
      return 'saveUnconfirmed'
    case 'OPENAI_SIWC_CREDENTIAL_READBACK_FAILED':
      if (status === 503) return 'credentialsReadbackFailed'
      break
    case 'OPENAI_SIWC_CACHE_INVALIDATION_FAILED':
      if (status === 503) return 'credentialsCacheInvalidationFailed'
      break
  }
  return 'outcomeUnknown'
}

function markCreationOutcomeUnknown() {
  creationOutcomeUnknown.value = true
  return t('admin.accounts.siwc.createOutcomeUnknown')
}

function authorizationError(reason: string | undefined): string | undefined {
  const parentErrorKey = siwcParentErrorKey(reason)
  if (parentErrorKey) return t(parentErrorKey)
  switch (reason) {
    case 'OPENAI_SIWC_MANUAL_AUTH_REQUIRED':
      return t('admin.accounts.siwc.manualAuthRequired')
    case 'OPENAI_SIWC_SHADOW_ALREADY_EXISTS':
      return t('admin.accounts.siwc.shadowAlreadyExists')
  }
}

function newCreationError(reason: string | undefined, status: number | undefined) {
  if (!status || status === 408 || status === 504) return markCreationOutcomeUnknown()
  if (reason === 'OPENAI_SIWC_SCOPE_INSUFFICIENT') return t('admin.accounts.siwc.scopeInsufficient')
  const message = authorizationError(reason)
  if (message) return message
  const key = callbackErrorKey(reason, status)
  if (['exchangeRejected', 'upstreamUnavailable', 'authorizationUnverified', 'temporarilyUnavailable'].includes(key)) {
    return t(`admin.accounts.siwc.callbackErrors.${key}`)
  }
  if (reason === 'OPENAI_SIWC_INVALID_SESSION') return markCreationOutcomeUnknown()
  if (status >= 400 && status < 500) {
    return t('admin.accounts.oauth.authFailed')
  }
  return markCreationOutcomeUnknown()
}

function newLoginError(err: unknown) {
  const reason = extractApiErrorCode(err)
  const event = (err as { event?: { status?: number } } | undefined)?.event
  if (event && reason?.startsWith('OPENAI_LOGIN_') && reason !== 'OPENAI_LOGIN_CONNECTION_INTERRUPTED') {
    return t('admin.accounts.openaiLogin.flowLog.error')
  }
  return newCreationError(reason, event?.status)
}

async function reloadAccount(accountId: number, current: number) {
  loading.value = true
  try {
    const account = await adminAPI.accounts.getById(accountId)
    if (current === generation && account?.id === accountId && isOpenAISiwcShadow(account)) {
      accountState.value = account
      emit('updated', account)
    }
  } catch { /* Keep the original authorization diagnosis. */ }
  finally { if (current === generation) loading.value = false }
}

async function exchangeCallback(callbackUrl: string) {
  const callback = callbackUrl.trim()
  if (loading.value || !sessionId.value || !callback) return
  const current = generation
  const accountId = props.account?.id
  const originalSession = sessionId.value
  const result = await request(signal => adminAPI.accounts.exchangeOpenAISiwcCode(
    accountId, originalSession, callback, signal
  ), { displayError: false, createsAccount: true })
  if (!result || current !== generation || sessionId.value !== originalSession) return
  if (result.ok && acceptAccount(result.value)) return
  const failure = result.ok ? null : result.error as { status?: number; response?: { status?: number } } | null
  const status = failure?.status ?? failure?.response?.status
  const reason = result.ok ? undefined : extractApiErrorCode(result.error)
  if (status === 400 && reason === 'OPENAI_SIWC_INVALID_CALLBACK') {
    error.value = t('admin.accounts.siwc.callbackErrors.invalidCallback')
    return
  }
  clearCallbackOnNextLink = true
  authUrl.value = ''
  sessionId.value = ''
  if (status === 400 && reason === 'OPENAI_SIWC_INVALID_SESSION') {
    error.value = t('admin.accounts.siwc.callbackErrors.invalidSession')
    return
  }
  if (accountId === undefined) {
    error.value = newCreationError(reason, status)
    return
  }
  const key = callbackErrorKey(reason, status)
  error.value = t(`admin.accounts.siwc.callbackErrors.${key}`)
  // The authorization credentials may already be stored when the callback returns an error.
  await reloadAccount(accountId, current)
}

async function importRefreshToken(refreshToken: string) {
  if (!effectiveClientId.value) return
  if (/[\r\n]/.test(refreshToken.trim())) { error.value = t('admin.accounts.siwc.singleRefreshToken'); return }
  const target = getAccountTarget()
  if (!target) return
  const current = generation
  const result = await request(signal => adminAPI.accounts.importOpenAISiwcRefreshToken({
    oauth_flow: 'siwc', ...target, refresh_token: refreshToken.trim(), client_id: effectiveClientId.value
  }, signal), { displayError: !isNew.value, createsAccount: true })
  if (!result || current !== generation) return
  if (result.ok) acceptAccount(result.value)
  else if (isNew.value) {
    const failure = result.error as { status?: number; response?: { status?: number } } | null
    error.value = newCreationError(extractApiErrorCode(result.error), failure?.status ?? failure?.response?.status)
  }
}

function getAccountTarget() {
  if (props.account) return isOpenAISiwcShadow(props.account) && registeredClientId.value ? { account_id: props.account.id } : undefined
  if (props.createShadow) return { create_shadow: props.createShadow }
}

function startLogin() {
  if (hasManagedLogin.value) { emit('view-login'); return }
  if (!canStartLogin.value || loginRunning.value || loading.value || creationOutcomeUnknown.value) return
  const target = getAccountTarget()
  if (!target) return
  const password = method.value === 'password_totp'
  const credentials = loginCredentials.value
  const selectedMailboxId = matchedMailbox.value?.id || mailboxId.value
  loginPayload.value = {
    oauth_flow: 'siwc', ...target,
    ...(oauthProxyId.value ? { oauth_proxy_id: oauthProxyId.value } : {}),
    ...(password ? encodeOpenAILoginCredentials(isNew.value && credentials.totp_mode === 'manual'
      ? { ...credentials, totp_secret: undefined }
      : credentials) : {
      ...(isNew.value ? { login_method: 'email_otp' } : {}),
      email: selectedEmail.value,
      ...(providerId.value ? { mail_provider_id: providerId.value } : {}),
      ...(selectedMailboxId ? { mailbox_id: selectedMailboxId } : {})
    })
  }
  if (hosted.value && props.account) {
    emit('start-login', { account: props.account, payload: loginPayload.value })
    loginPayload.value = null
    loginCredentials.value = {}
  } else showLogin.value = true
}
function closeLogin() { showLogin.value = false; loginPayload.value = null }
function loginCompleted(account: Account) { if (!showLogin.value) return; closeLogin(); acceptAccount(account) }
function loginSettled(status: string) {
  if (!isNew.value || !showLogin.value) return
  loginPayload.value = null
  loginCredentials.value = initialLoginCredentials()
  if (status === 'canceled') markCreationOutcomeUnknown()
}
</script>
