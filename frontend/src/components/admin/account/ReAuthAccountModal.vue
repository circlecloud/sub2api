<template>
  <BaseDialog
    :show="show"
    :title="t('admin.accounts.reAuthorizeAccount')"
    width="wide"
    @close="handleClose"
  >
    <div v-if="account" class="space-y-4">
      <!-- Account Info -->
      <div
        class="rounded-lg border border-gray-200 bg-gray-50 p-4 dark:border-dark-600 dark:bg-dark-700"
      >
        <div class="flex items-center gap-3">
          <div
            :class="[
              'flex h-10 w-10 items-center justify-center rounded-lg bg-gradient-to-br',
              isOpenAILike
                ? 'from-green-500 to-green-600'
                : isGemini
                  ? 'from-blue-500 to-blue-600'
                  : isAntigravity
                    ? 'from-purple-500 to-purple-600'
                    : isGrok
                      ? 'from-slate-600 to-cyan-600'
                      : isKiro
                        ? 'from-[#b07fff] to-[#9f63ff]'
                        : 'from-orange-500 to-orange-600'
            ]"
          >
            <Icon name="sparkles" size="md" class="text-white" />
          </div>
          <div>
            <span class="block font-semibold text-gray-900 dark:text-white">{{
              account.name
            }}</span>
            <span class="text-sm text-gray-500 dark:text-gray-400">
              {{
                isOpenAI
                  ? t('admin.accounts.openaiAccount')
                  : isGemini
                    ? t('admin.accounts.geminiAccount')
                    : isAntigravity
                      ? t('admin.accounts.antigravityAccount')
                      : isGrok
                        ? t('admin.accounts.grokAccount')
                        : isKiro
                          ? t('platforms.kiro')
                          : t('admin.accounts.claudeCodeAccount')
              }}
            </span>
          </div>
        </div>
      </div>

      <!-- Add Method Selection (Claude only) -->
      <fieldset v-if="isAnthropic" class="border-0 p-0">
        <legend class="input-label">{{ t('admin.accounts.oauth.authMethod') }}</legend>
        <div class="mt-2 flex gap-4">
          <label class="flex cursor-pointer items-center">
            <input
              v-model="addMethod"
              type="radio"
              value="oauth"
              class="mr-2 text-primary-600 focus:ring-primary-500"
            />
            <span class="text-sm text-gray-700 dark:text-gray-300">{{
              t('admin.accounts.types.oauth')
            }}</span>
          </label>
          <label class="flex cursor-pointer items-center">
            <input
              v-model="addMethod"
              type="radio"
              value="setup-token"
              class="mr-2 text-primary-600 focus:ring-primary-500"
            />
            <span class="text-sm text-gray-700 dark:text-gray-300">{{
              t('admin.accounts.setupTokenLongLived')
            }}</span>
          </label>
        </div>
      </fieldset>

      <!-- Gemini OAuth Type Display (read-only) -->
      <div v-if="isGemini" class="rounded-lg border border-gray-200 bg-gray-50 p-4 dark:border-dark-600 dark:bg-dark-700">
        <div class="mb-2 text-sm font-medium text-gray-700 dark:text-gray-300">
          {{ t('admin.accounts.oauth.gemini.oauthTypeLabel') }}
        </div>
        <div class="flex items-center gap-3">
          <div
            :class="[
              'flex h-8 w-8 shrink-0 items-center justify-center rounded-lg',
              geminiOAuthType === 'google_one'
                ? 'bg-purple-500 text-white'
                : geminiOAuthType === 'code_assist'
                  ? 'bg-blue-500 text-white'
                  : 'bg-amber-500 text-white'
            ]"
          >
            <Icon v-if="geminiOAuthType === 'google_one'" name="user" size="sm" />
            <Icon v-else-if="geminiOAuthType === 'code_assist'" name="cloud" size="sm" />
            <Icon v-else name="sparkles" size="sm" />
          </div>
          <div>
            <span class="block text-sm font-medium text-gray-900 dark:text-white">
              {{
                geminiOAuthType === 'google_one'
                  ? 'Google One'
                  : geminiOAuthType === 'code_assist'
                    ? t('admin.accounts.gemini.oauthType.builtInTitle')
                    : t('admin.accounts.gemini.oauthType.customTitle')
              }}
            </span>
            <span class="text-xs text-gray-500 dark:text-gray-400">
              {{
                geminiOAuthType === 'google_one'
                  ? t('admin.accounts.gemini.oauthType.googleOneDesc')
                  : geminiOAuthType === 'code_assist'
                    ? t('admin.accounts.gemini.oauthType.builtInDesc')
                    : t('admin.accounts.gemini.oauthType.customDesc')
              }}
            </span>
          </div>
        </div>
      </div>

      <OpenAISiwcAuthorizationPanel v-if="isSIWC" :account="account" :proxies="props.proxies" :managed="managedSIWC" :managed-active="siwcLoginActive" :managed-running="siwcLoginRunning" :managed-account-id="siwcLoginAccountId" @start-login="emit('start-siwc-login', $event)" @view-login="emit('view-siwc-login')" @updated="emit('updated', $event)" @authorized="handleSIWCAuthorized" />
      <!-- Kiro Auth -->
      <div v-else-if="isKiro" class="space-y-4">
        <fieldset class="rounded-lg border border-[#b07fff] bg-[#211d25] p-4 text-[#ffffff]" data-testid="reauth-kiro-method-selector">
          <legend class="px-1 text-sm font-medium text-[#c1bec6]">{{ t('admin.accounts.oauth.authMethod') }}</legend>
          <div class="mt-2 grid gap-2 sm:grid-cols-2">
            <label :class="kiroAuthMethodClass('oauth')" data-testid="reauth-kiro-oauth-method-label">
              <input
                v-model="kiroAuthMethod"
                type="radio"
                value="oauth"
                class="accent-[#9f63ff] focus:ring-[#9f63ff]"
                data-testid="reauth-kiro-oauth-method"
              />
              <span class="text-sm font-medium">{{ t('admin.accounts.oauth.kiro.oauthDeviceFlow') }}</span>
            </label>
            <label :class="kiroAuthMethodClass('import-token')">
              <input
                v-model="kiroAuthMethod"
                type="radio"
                value="import-token"
                class="accent-[#9f63ff] focus:ring-[#9f63ff]"
                data-testid="reauth-kiro-token-import-method"
              />
              <span class="text-sm font-medium">{{ t('admin.accounts.oauth.kiro.tokenImport') }}</span>
            </label>
          </div>
        </fieldset>

        <KiroOAuthPanel
          v-if="kiroAuthMethod === 'oauth'"
          v-model:credentials="kiroCredentials"
          :proxy-id="props.account?.proxy_id ?? null"
          @authorized="handleKiroAuthorized"
        />
        <KiroTokenImportPanel
          v-if="kiroAuthMethod === 'import-token'"
          v-model:credentials="kiroCredentials"
          :proxy-id="props.account?.proxy_id ?? null"
          @imported="handleKiroAuthorized"
        />
      </div>

      <OAuthAuthorizationFlow
        v-else
        :key="oauthFlowKey"
        ref="oauthFlowRef"
        :add-method="isAnthropic ? addMethod : 'oauth'"
        :auth-url="currentAuthUrl"
        :session-id="currentSessionId"
        :loading="currentLoading"
        :error="currentError"
        :show-help="isAnthropic"
        :show-proxy-warning="isAnthropic"
        :show-manual-option="true"
        :show-cookie-option="isAnthropic"
        :show-refresh-token-option="isOpenAIReauthWithOAuthMethods || isAntigravity || isGrok"
        :refresh-token-submit-disabled="isOpenAIWebCompatible && !openAIWebRTClientId"
        :show-mobile-refresh-token-option="isOpenAILike"
        :show-session-token-option="false"
        :show-access-token-option="false"
        :show-codex-session-import-option="isOpenAIReauthWithOAuthMethods"
        :show-agent-identity-option="isOpenAILike"
        :show-codex-pat-option="isOpenAILike"
        :show-sso-option="isGrok"
        :show-email-password-option="false"
        :show-email-otp-oauth-option="isOpenAI"
        :email-otp-oauth-auth-label="openAIEmailOtpAuthLabel"
        :initial-input-method="isGrok ? grokInitialInputMethod : oauthInputMethod"
        mode="default"
        :allow-multiple="false"
        :method-label="t('admin.accounts.inputMethod')"
        :platform="isOpenAI ? 'openai' : isGemini ? 'gemini' : isAntigravity ? 'antigravity' : isGrok ? 'grok' : 'anthropic'"
        :show-project-id="isGemini && geminiOAuthType === 'code_assist'"
        @generate-url="handleGenerateUrl"
        @exchange-code="handleExchangeCode"
        @cookie-auth="handleCookieAuth"
        @validate-refresh-token="handleValidateRefreshToken"
        @validate-mobile-refresh-token="handleOpenAIValidateMobileRefreshToken"
        @import-codex-session="handleOpenAIImportCodexSession"
        @import-codex-pat="handleOpenAIImportCodexPAT"
        @import-sso="handleGrokImportSSO"
        @update:input-method="handleOAuthInputMethodUpdate"
      >
        <template #refresh-token-config>
          <div v-if="isOpenAIWebCompatible" class="mb-4" data-testid="openai-web-rt-client-field">
            <label class="input-label">{{ t('admin.accounts.openaiLogin.oauthClient.label') }}</label>
            <select v-model="openAIWebRTClientId" class="input" data-testid="openai-web-rt-client-select">
              <option value="">{{ t('admin.accounts.openaiLogin.oauthClient.selectRequired') }}</option>
              <option v-for="option in openAIWebRTClientOptions" :key="option.value" :value="option.value">{{ option.label }}</option>
            </select>
            <p class="input-hint">{{ t('admin.accounts.openaiLogin.oauthClient.refreshHint') }}</p>
          </div>
        </template>
        <template #codex-session-config>
          <div v-if="isOpenAIWebCompatible" class="mb-4">
            <label class="input-label">{{ t('admin.accounts.openaiLogin.oauthClient.label') }}</label>
            <select v-model="openAIWebImportClientId" class="input" data-testid="openai-web-import-client-select">
              <option value="">{{ t('admin.accounts.openaiLogin.oauthClient.automatic') }}</option>
              <option v-for="option in openAIWebOAuthClientOptions" :key="option.value" :value="option.value">{{ option.label }}</option>
            </select>
            <p class="input-hint">{{ t('admin.accounts.openaiLogin.oauthClient.importHint') }}</p>
          </div>
        </template>
        <template #manual-oauth>
          <div
            v-if="isOpenAIWebCompatible"
            class="rounded-lg border border-blue-300 bg-white/80 p-4 dark:border-blue-600 dark:bg-gray-800/80"
            data-testid="reauth-openai-web-oauth-client-field"
          >
            <div class="flex items-start gap-3">
              <div
                class="flex h-6 w-6 flex-shrink-0 items-center justify-center rounded-full bg-blue-600 text-xs font-bold text-white"
              >
                0
              </div>
              <div class="flex-1">
                <label class="input-label">{{ t('admin.accounts.openaiLogin.oauthClient.label') }}</label>
                <select
                  :value="openAIWebOAuthClientId"
                  class="input"
                  data-testid="reauth-openai-web-oauth-client-select"
                  @change="handleOpenAIWebOAuthClientChange"
                >
                  <option v-for="option in openAIWebOAuthClientOptions" :key="option.value" :value="option.value">
                    {{ option.label }}
                  </option>
                </select>
                <p class="input-hint">{{ openAIWebOAuthClientHint }}</p>
              </div>
            </div>
          </div>
        </template>
        <template #email-otp-oauth>
          <div class="space-y-4 rounded-lg border border-emerald-200 bg-emerald-50/60 p-4 dark:border-emerald-900/40 dark:bg-emerald-900/10">
            <div v-if="isOpenAIWebCompatible" data-testid="reauth-openai-web-oauth-client-field">
              <label class="input-label">{{ t('admin.accounts.openaiLogin.oauthClient.label') }}</label>
              <select
                :value="openAIWebOAuthClientId"
                class="input"
                data-testid="reauth-openai-web-oauth-client-select"
                @change="handleOpenAIWebOAuthClientChange"
              >
                <option v-for="option in openAIWebOAuthClientOptions" :key="option.value" :value="option.value">
                  {{ option.label }}
                </option>
              </select>
              <p class="input-hint">{{ openAIWebOAuthClientHint }}</p>
            </div>
            <OpenAILoginCredentialFields v-if="oauthInputMethod === 'password_totp'" v-model="openAIPasswordCredentials" :presence="account?.credentials_status" existing />
            <div v-if="oauthInputMethod !== 'password_totp'">
              <label class="input-label">{{ t('admin.accounts.openaiLogin.mailProvider') }}</label>
              <select
                v-model.number="openAILoginProviderId"
                class="input"
                data-testid="reauth-openai-login-provider-select"
                :disabled="openAILoginLoadingMail || openAILoginProviders.length === 0"
              >
                <option :value="null">{{ t('admin.accounts.openaiLogin.manualOtp.selectLabel') }}</option>
                <option v-for="provider in openAILoginProviders" :key="provider.id" :value="provider.id">
                  {{ provider.name }}
                </option>
              </select>
            </div>
            <div v-if="oauthInputMethod !== 'password_totp'">
              <label class="input-label">{{ t('admin.accounts.openaiLogin.email') }}</label>
              <OpenAILoginEmailCombobox
                v-model="openAILoginEmailInput"
                v-model:selected-mailbox-id="openAILoginMailboxId"
                :mailboxes="openAILoginMailboxes"
                :provider-type="selectedOpenAILoginProvider?.type"
                :disabled="openAILoginLoadingMail"
                input-test-id="reauth-openai-login-email-input"
                option-test-id-prefix="reauth-openai-login-mailbox-option-"
                @open="ensureOpenAILoginMailboxesLoaded"
                @update:model-value="markOpenAILoginEmailManual"
              />
            </div>
            <div v-if="isOpenAIWebCompatible || isOpenAIOAuthEmailOTP">
              <label class="input-label">{{ oauthInputMethod === 'password_totp' ? t('admin.accounts.bulkReauth.loginProxy') : isOpenAIWebCompatible ? t('admin.accounts.openaiLogin.emailOtpProxy') : t('admin.accounts.openaiLogin.oauthProxy') }}</label>
              <ProxySelector
                :model-value="openAIEmailOtpProxyId"
                :proxies="props.proxies"
                :null-label="t('admin.accounts.openaiLogin.useAccountProxy')"
                data-testid="reauth-openai-oauth-proxy-selector"
                @update:model-value="handleOpenAIEmailOtpProxyUpdate"
              />
              <p class="input-hint">{{ oauthInputMethod === 'password_totp' ? t('admin.accounts.openaiLogin.passwordTotp.proxyHint') : isOpenAIWebCompatible ? t('admin.accounts.openaiLogin.emailOtpProxyHint') : t('admin.accounts.openaiLogin.oauthProxyHint') }}</p>
            </div>
            <div v-else>
              <label class="input-label">{{ t('admin.accounts.openaiLogin.mailbox') }}</label>
              <select
                v-model="openAILoginMailboxSelectValue"
                class="input"
                data-testid="reauth-openai-login-mailbox-select"
                :disabled="openAILoginLoadingMail || !openAILoginProviderId"
                @focus="ensureOpenAILoginMailboxesLoaded"
                @pointerdown="ensureOpenAILoginMailboxesLoaded"
              >
                <option value="">{{ t(openAILoginRequiresConfiguredMailbox ? 'admin.accounts.openaiLogin.selectMailbox' : 'admin.accounts.openaiLogin.customEmail') }}</option>
                <option v-for="mailbox in openAILoginMailboxes" :key="mailbox.id" :value="mailbox.id">
                  {{ mailbox.email || mailbox.mailbox }}
                </option>
              </select>
              <p class="input-hint">{{ t(openAILoginRequiresConfiguredMailbox ? 'admin.accounts.openaiLogin.configuredMailboxSearchHint' : 'admin.accounts.openaiLogin.reauthAutoHint') }}</p>
            </div>
            <button
              type="button"
              :disabled="showOpenAILoginReauthFlow || (oauthInputMethod !== 'password_totp' && openAILoginRequiresConfiguredMailbox && (openAILoginLoadingMail || !matchedOpenAILoginMailbox))"
              class="btn btn-primary w-full"
              data-testid="reauth-openai-submit"
              @click="isOpenAILogin ? handleOpenAILoginReauth() : handleOpenAIOAuthEmailOTPReauth()"
            >
              {{ t(oauthInputMethod === 'password_totp' ? 'admin.accounts.openaiLogin.passwordTotp.reauthButton' : 'admin.accounts.openaiLogin.reauthButton') }}
            </button>
          </div>
        </template>
      </OAuthAuthorizationFlow>

    </div>

    <template #footer>
      <div v-if="account" class="flex justify-between gap-3">
        <button type="button" class="btn btn-secondary" @click="handleClose">
          {{ t('common.cancel') }}
        </button>
        <div v-if="isOpenAIWeb" class="flex gap-2">
          <button
            type="button"
            :disabled="openaiLogin.loading.value || showOpenAILoginConvertFlow"
            class="btn btn-secondary"
            data-testid="reauth-openai-login-convert-oauth"
            @click="handleOpenAILoginConvertToOAuth"
          >
            {{ t('admin.accounts.openaiLogin.convertToOAuthButton') }}
          </button>
        </div>
        <button
          v-if="!isSIWC && isManualInputMethod"
          type="button"
          :disabled="!canExchangeCode"
          class="btn btn-primary"
          @click="handleExchangeCode"
        >
          <svg
            v-if="currentLoading"
            class="-ml-1 mr-2 h-4 w-4 animate-spin"
            fill="none"
            viewBox="0 0 24 24"
          >
            <circle
              class="opacity-25"
              cx="12"
              cy="12"
              r="10"
              stroke="currentColor"
              stroke-width="4"
            ></circle>
            <path
              class="opacity-75"
              fill="currentColor"
              d="M4 12a8 8 0 018-8V0C5.373 0 0 5.373 0 12h4zm2 5.291A7.962 7.962 0 014 12H0c0 3.042 1.135 5.824 3 7.938l3-2.647z"
            ></path>
          </svg>
          {{
            currentLoading
              ? t('admin.accounts.oauth.verifying')
              : t('admin.accounts.oauth.completeAuth')
          }}
        </button>
      </div>
    </template>
  </BaseDialog>

  <OpenAILoginFlowLogModal
    :show="showOpenAILoginConvertFlow"
    mode="convert-to-oauth"
    :payload="openAILoginConvertFlowPayload"
    :account-id="account?.id ?? null"
    @close="showOpenAILoginConvertFlow = false"
    @completed="handleOpenAILoginConvertCompleted"
  />

  <OpenAILoginFlowLogModal
    :show="showOpenAILoginReauthFlow"
    :mode="openAILoginReauthFlowMode"
    :payload="openAILoginReauthFlowPayload"
    :account-id="account?.id ?? null"
    :credentials-status="account?.credentials_status"
    @close="showOpenAILoginReauthFlow = false"
    @completed="handleOpenAILoginReauthCompleted"
  />
</template>

<script setup lang="ts">
import { ref, computed, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useAppStore } from '@/stores/app'
import { adminAPI } from '@/api/admin'
import {
  useAccountOAuth,
  type AddMethod,
  type AuthInputMethod
} from '@/composables/useAccountOAuth'
import {
  OPENAI_WEB_CHATGPT_CLIENT_ID,
  OPENAI_WEB_EXCEL_CLIENT_ID,
  OPENAI_WEB_PLATFORM_CLIENT_ID,
  useOpenAIOAuth,
  type OpenAITokenInfo
} from '@/composables/useOpenAIOAuth'
import { useOpenAILogin } from '@/composables/useOpenAILogin'
import { useGeminiOAuth } from '@/composables/useGeminiOAuth'
import { useAntigravityOAuth } from '@/composables/useAntigravityOAuth'
import { useGrokOAuth } from '@/composables/useGrokOAuth'
import {
  listProviders as listMailProviders,
  listMailboxes as listMailProviderMailboxes,
  type MailProvider,
  type Mailbox
} from '@/api/admin/mailServices'
import { isLoginMailboxEligible, matchLoginMailbox, requiresMailboxCredentials } from '@/utils/mailServices'
import type { Account, Proxy } from '@/types'
import BaseDialog from '@/components/common/BaseDialog.vue'
import Icon from '@/components/icons/Icon.vue'
import OAuthAuthorizationFlow from '@/components/account/OAuthAuthorizationFlow.vue'
import OpenAISiwcAuthorizationPanel from '@/components/account/OpenAISiwcAuthorizationPanel.vue'
import { isOpenAISiwcAccount } from '@/utils/openaiSiwc'
import KiroOAuthPanel from '@/components/account/KiroOAuthPanel.vue'
import KiroTokenImportPanel from '@/components/account/KiroTokenImportPanel.vue'
import OpenAILoginFlowLogModal from '@/components/admin/account/OpenAILoginFlowLogModal.vue'
import OpenAILoginEmailCombobox from '@/components/account/OpenAILoginEmailCombobox.vue'
import OpenAILoginCredentialFields from '@/components/account/OpenAILoginCredentialFields.vue'
import { encodeOpenAILoginCredentials, type OpenAILoginCredentials } from '@/composables/useOpenAILogin'
import ProxySelector from '@/components/common/ProxySelector.vue'
import { isOpenAIWebAccount } from '@/utils/openaiWebAccount'
import {
  readStoredOpenAIEmailOtpOAuthProxyId,
  writeStoredOpenAIEmailOtpOAuthProxyId
} from '@/utils/openAIEmailOtpOAuthProxyStorage'

// Type for exposed OAuthAuthorizationFlow component
// Note: defineExpose automatically unwraps refs, so we use the unwrapped types
interface OAuthFlowExposed {
  authCode: string
  oauthState: string
  projectId: string
  sessionKey: string
  inputMethod: AuthInputMethod
  reset: () => void
}

interface Props {
  show: boolean
  account: Account | null
  proxies?: Proxy[]
  managedSIWC?: boolean
  siwcLoginActive?: boolean
  siwcLoginRunning?: boolean
  siwcLoginAccountId?: number | null
}

const props = withDefaults(defineProps<Props>(), {
  proxies: () => [],
  managedSIWC: false,
  siwcLoginActive: false,
  siwcLoginRunning: false,
  siwcLoginAccountId: null
})
const emit = defineEmits<{
  close: []
  reauthorized: [account: Account]
  updated: [account: Account]
  'start-siwc-login': [request: { account: Account; payload: Record<string, unknown> }]
  'view-siwc-login': []
}>()

const appStore = useAppStore()
const { t } = useI18n()

// OAuth composables
const claudeOAuth = useAccountOAuth()
const openaiOAuth = useOpenAIOAuth()
const openaiLogin = useOpenAILogin()
const geminiOAuth = useGeminiOAuth()
const antigravityOAuth = useAntigravityOAuth()
const grokOAuth = useGrokOAuth()

// Refs
const oauthFlowRef = ref<OAuthFlowExposed | null>(null)

// State
const addMethod = ref<AddMethod>('oauth')
const geminiOAuthType = ref<'code_assist' | 'google_one' | 'ai_studio'>('code_assist')
const openAILoginProviders = ref<MailProvider[]>([])
const openAILoginMailboxes = ref<Mailbox[]>([])
const openAILoginMailboxesLoadedProviderId = ref<number | null>(null)
const openAILoginProviderId = ref<number | null>(null)
const openAILoginMailboxId = ref<number | null>(null)
const selectedOpenAILoginProvider = computed(() => openAILoginProviders.value.find(provider => provider.id === openAILoginProviderId.value))
const matchedOpenAILoginMailbox = computed(() => matchLoginMailbox(openAILoginMailboxes.value, openAILoginEmailInput.value))
const openAILoginRequiresConfiguredMailbox = computed(() => requiresMailboxCredentials(selectedOpenAILoginProvider.value?.type))
const openAILoginEmailInput = ref('')
const openAILoginProxyId = ref<number | null>(null)
const openAIOAuthLoginProxyId = ref<number | null>(null)
const openAILoginLoadingMail = ref(false)
const openAILoginMailRequestSeq = ref(0)
const openAILoginAutoFilledEmailInput = ref('')
type OpenAILoginEmailInputSource = 'empty' | 'account' | 'mailbox' | 'manual'
const openAILoginEmailInputSource = ref<OpenAILoginEmailInputSource>('empty')
const oauthInputMethod = ref<AuthInputMethod>('manual')
const openAIWebOAuthClientId = ref(OPENAI_WEB_PLATFORM_CLIENT_ID)
const openAIWebRTClientId = ref('')
const openAIWebImportClientId = ref('')
const showOpenAILoginConvertFlow = ref(false)
const openAILoginConvertFlowPayload = ref<Record<string, unknown> | null>(null)
const showOpenAILoginReauthFlow = ref(false)
const openAIPasswordCredentials = ref<OpenAILoginCredentials>({ totp_mode: 'auto' })
watch(showOpenAILoginReauthFlow, (show) => {
  if (!show) {
    openAIPasswordCredentials.value = { email: openAIPasswordCredentials.value.email, totp_mode: 'auto' }
    openAILoginReauthFlowPayload.value = null
  }
})
const openAILoginReauthFlowPayload = ref<Record<string, unknown> | null>(null)

// Kiro state
type KiroReAuthMethod = 'oauth' | 'import-token'
const kiroAuthMethod = ref<KiroReAuthMethod>('oauth')
const kiroCredentials = ref<Record<string, unknown>>({})
const kiroAuthorizing = ref(false)

// Computed - check platform
const isSIWC = computed(() => isOpenAISiwcAccount(props.account))
const handleSIWCAuthorized = (account: Account) => {
  appStore.showSuccess(t('admin.accounts.siwc.authorizationComplete'))
  emit('reauthorized', account)
  handleClose()
}
const isOpenAI = computed(() => props.account?.platform === 'openai')
const isOpenAIWeb = computed(() => props.account?.platform === 'openai' && props.account?.type === 'web')
const isOpenAILogin = computed(() => isOpenAIWebAccount(props.account))
const isOpenAILike = computed(() => isOpenAI.value && props.account?.type === 'oauth')
const isOpenAIWebCompatible = isOpenAIWeb
const isOpenAIReauthWithOAuthMethods = computed(() => isOpenAILike.value || isOpenAIWebCompatible.value)
const savedOpenAIClientId = computed(() => {
  const creds = (props.account?.credentials || {}) as Record<string, unknown>
  const session = creds.session && typeof creds.session === 'object' && !Array.isArray(creds.session)
    ? creds.session as Record<string, unknown>
    : {}
  const clientId = [creds.client_id, session.client_id].find(
    (value): value is string => typeof value === 'string' && [OPENAI_WEB_PLATFORM_CLIENT_ID, OPENAI_WEB_CHATGPT_CLIENT_ID, OPENAI_WEB_EXCEL_CLIENT_ID].includes(value.trim())
  )
  return clientId?.trim() || ''
})
const openAIWebOAuthClientOptions = computed(() => [
  { value: OPENAI_WEB_EXCEL_CLIENT_ID, label: t('admin.accounts.openaiLogin.oauthClient.excel') },
  { value: OPENAI_WEB_PLATFORM_CLIENT_ID, label: t('admin.accounts.openaiLogin.oauthClient.platform') },
  { value: OPENAI_WEB_CHATGPT_CLIENT_ID, label: t('admin.accounts.openaiLogin.oauthClient.chatgpt') }
])
const openAIWebOAuthClientHint = computed(() =>
  openAIWebOAuthClientId.value === OPENAI_WEB_EXCEL_CLIENT_ID
    ? t('admin.accounts.openaiLogin.oauthClient.excelHint')
    : openAIWebOAuthClientId.value === OPENAI_WEB_CHATGPT_CLIENT_ID
      ? t('admin.accounts.openaiLogin.oauthClient.chatgptHint')
      : t('admin.accounts.openaiLogin.oauthClient.platformHint')
)
const openAIWebRTClientOptions = computed(() =>
  openAIWebOAuthClientOptions.value.filter(option => option.value !== OPENAI_WEB_CHATGPT_CLIENT_ID)
)
const oauthAccountContextKey = computed(() => [
  props.account?.id ?? 'none',
  props.account?.platform ?? 'none',
  props.account?.type ?? 'none',
  isOpenAIWebCompatible.value ? 'web-compatible' : 'other'
].join(':'))
const oauthFlowKey = computed(() => (
  isOpenAIWebCompatible.value
    ? `openai-web:${oauthAccountContextKey.value}:${openAIWebOAuthClientId.value}`
    : `oauth:${oauthAccountContextKey.value}`
))
const isOpenAIOAuthEmailOTP = computed(() => isOpenAI.value && (oauthInputMethod.value === 'email_otp_oauth' || oauthInputMethod.value === 'password_totp'))
const openAIEmailOtpAuthLabel = computed(() =>
  isOpenAIWebCompatible.value ? t('admin.accounts.openaiLogin.emailOtp') : ''
)
const openAIEmailOtpProxyId = computed(() =>
  isOpenAILogin.value ? openAILoginProxyId.value : openAIOAuthLoginProxyId.value
)
const openAILoginReauthFlowMode = computed(() => isOpenAILike.value ? 'reauthorize-oauth' : 'reauthorize')
const isGemini = computed(() => props.account?.platform === 'gemini')
const isAnthropic = computed(() => props.account?.platform === 'anthropic')
const isAntigravity = computed(() => props.account?.platform === 'antigravity')
const antigravityRequestMode = computed(() =>
  isAntigravity.value && props.account?.type === 'oauth' && props.account.extra?.antigravity_request_mode === 'ide'
    ? 'ide' : 'default'
)
watch([() => isAntigravity.value ? props.account?.id : null, antigravityRequestMode], () => {
  antigravityOAuth.resetState()
  oauthFlowRef.value?.reset()
})
const isGrok = computed(() => props.account?.platform === 'grok')
const isKiro = computed(() => props.account?.platform === 'kiro')

const kiroAuthMethodClass = (method: KiroReAuthMethod) => [
  'flex cursor-pointer items-center gap-2 rounded-lg border px-3 py-2 transition-colors',
  kiroAuthMethod.value === method
    ? 'border-[#9f63ff] bg-[#352f3d] text-[#ffffff] shadow-[0_0_0_1px_rgba(176,127,255,0.3)]'
    : 'border-[#b07fff]/30 bg-[#211d25]/40 text-[#c1bec6] hover:border-[#9f63ff]/70 hover:bg-[#352f3d]/70'
]

/**
 * Grok reauth default tab (password auth is hidden):
 * - refresh_token when RT may still work
 * - SSO cookie otherwise
 */
const grokInitialInputMethod = computed<AuthInputMethod>(() => {
  if (!isGrok.value) return 'manual'
  const creds = (props.account?.credentials || {}) as Record<string, unknown>
  const hasRT =
    (typeof creds.refresh_token === 'string' && creds.refresh_token.trim() !== '') ||
    (typeof creds.has_refresh_token === 'boolean' && creds.has_refresh_token)
  if (hasRT) return 'refresh_token'
  return 'sso_cookie'
})

function toNullableNumber(value: unknown) {
  const num = Number(value)
  return Number.isFinite(num) && num > 0 ? num : null
}

function looksLikeEmail(value: string) {
  return /^[^\s@]+@[^\s@]+\.[^\s@]+$/.test(value.trim())
}

function extractAccountEmail(account: Account | null) {
  const creds = (account?.credentials || {}) as Record<string, unknown>
  const credentialEmail = typeof creds.email === 'string' ? creds.email.trim() : ''
  if (credentialEmail) return credentialEmail
  const accountName = account?.name?.trim() || ''
  return looksLikeEmail(accountName) ? accountName : ''
}

function extractOpenAIPasswordLoginEmail(account: Account | null) {
  const credentials = account?.credentials || {}
  const session = credentials.session as Record<string, unknown> | undefined
  // Login inputs may be newer than the last authorized identity.
  for (const value of [credentials.email, session?.email, credentials.authorized_email]) {
    if (typeof value === 'string' && value.trim()) return value.trim()
  }
  return extractAccountEmail(account)
}

function mailboxEmail(mailbox: Mailbox) {
  return mailbox.email || mailbox.mailbox || ''
}

function restoreStoredOpenAIEmailOtpProxySelection() {
  const storedProxyId = readStoredOpenAIEmailOtpOAuthProxyId()
  const restoredProxyId = storedProxyId && props.proxies.some((proxy) => proxy.id === storedProxyId)
    ? storedProxyId
    : null
  if (isOpenAILogin.value) {
    openAILoginProxyId.value = restoredProxyId
    return
  }
  openAIOAuthLoginProxyId.value = restoredProxyId
}

const OPENAI_MOBILE_RT_CLIENT_ID = 'app_LlGpXReQgckcGGUo2JrYvtJK'

// Computed - current OAuth state based on platform
const currentAuthUrl = computed(() => {
  if (isOpenAIReauthWithOAuthMethods.value) return openaiOAuth.authUrl.value
  if (isGemini.value) return geminiOAuth.authUrl.value
  if (isAntigravity.value) return antigravityOAuth.authUrl.value
  if (isGrok.value) return grokOAuth.authUrl.value
  return claudeOAuth.authUrl.value
})
const currentSessionId = computed(() => {
  if (isOpenAIReauthWithOAuthMethods.value) return openaiOAuth.sessionId.value
  if (isGemini.value) return geminiOAuth.sessionId.value
  if (isAntigravity.value) return antigravityOAuth.sessionId.value
  if (isGrok.value) return grokOAuth.sessionId.value
  return claudeOAuth.sessionId.value
})
const currentLoading = computed(() => {
  if (isOpenAIReauthWithOAuthMethods.value) return openaiOAuth.loading.value
  if (isOpenAILogin.value) return openaiLogin.loading.value
  if (isGemini.value) return geminiOAuth.loading.value
  if (isAntigravity.value) return antigravityOAuth.loading.value
  if (isGrok.value) return grokOAuth.loading.value
  return claudeOAuth.loading.value
})
const currentError = computed(() => {
  if (isOpenAIReauthWithOAuthMethods.value) return openaiOAuth.error.value
  if (isOpenAILogin.value) return openaiLogin.error.value
  if (isGemini.value) return geminiOAuth.error.value
  if (isAntigravity.value) return antigravityOAuth.error.value
  if (isGrok.value) return grokOAuth.error.value
  return claudeOAuth.error.value
})

// Computed — footer "complete auth" only for code-exchange flows, not SSO/password/RT.
const isManualInputMethod = computed(() => {
  if (isKiro.value) return false
  const method = oauthFlowRef.value?.inputMethod || oauthInputMethod.value
  return method === 'manual'
})

const canExchangeCode = computed(() => {
  const authCode = oauthFlowRef.value?.authCode || ''
  const sessionId = currentSessionId.value
  const loading = currentLoading.value
  return authCode.trim() && sessionId && !loading
})

const openAILoginMailboxSelectValue = computed({
  get: () => openAILoginMailboxId.value?.toString() ?? '',
  set: (value: string | number) => {
    const mailboxId = toNullableNumber(value)
    openAILoginMailboxId.value = mailboxId
    if (!mailboxId) return

    const selectedMailbox = openAILoginMailboxes.value.find((mailbox) => mailbox.id === mailboxId)
    const email = selectedMailbox ? mailboxEmail(selectedMailbox) : ''
    if (email) {
      openAILoginEmailInput.value = email
      openAILoginAutoFilledEmailInput.value = ''
      openAILoginEmailInputSource.value = 'mailbox'
    }
  }
})

function setOpenAIWebOAuthClient(clientId: string) {
  if (
    clientId === OPENAI_WEB_CHATGPT_CLIENT_ID &&
    (oauthInputMethod.value === 'refresh_token' || oauthInputMethod.value === 'mobile_refresh_token')
  ) {
    oauthInputMethod.value = 'manual'
  }
  if (clientId === openAIWebOAuthClientId.value) return

  openaiOAuth.resetState()
  openAIWebOAuthClientId.value = clientId
}

function handleOpenAIWebOAuthClientChange(event: Event) {
  setOpenAIWebOAuthClient((event.target as HTMLSelectElement).value)
}

function syncOpenAIWebOAuthClientFromAccount() {
  openAIWebRTClientId.value = [OPENAI_WEB_PLATFORM_CLIENT_ID, OPENAI_WEB_EXCEL_CLIENT_ID].includes(savedOpenAIClientId.value)
    ? savedOpenAIClientId.value : ''
  openAIWebImportClientId.value = ''
  setOpenAIWebOAuthClient(
    [OPENAI_WEB_CHATGPT_CLIENT_ID, OPENAI_WEB_EXCEL_CLIENT_ID].includes(savedOpenAIClientId.value)
      ? savedOpenAIClientId.value
      : OPENAI_WEB_PLATFORM_CLIENT_ID
  )
}

// Watchers
watch(
  oauthAccountContextKey,
  (newContextKey, oldContextKey) => {
    if (oldContextKey !== undefined && newContextKey !== oldContextKey) {
      openaiOAuth.resetState()
      showOpenAILoginReauthFlow.value = false
      openAILoginReauthFlowPayload.value = null
    }
    syncOpenAIWebOAuthClientFromAccount()
  },
  { immediate: true }
)

watch(
  () => props.show,
  (newVal) => {
    if (newVal && props.account) {
      // Initialize addMethod based on current account type (Claude only)
      if (
        isAnthropic.value &&
        (props.account.type === 'oauth' || props.account.type === 'setup-token')
      ) {
        addMethod.value = props.account.type as AddMethod
      }
      if (isOpenAIReauthWithOAuthMethods.value) {
        syncOpenAIWebOAuthClientFromAccount()
        const credentials = (props.account.credentials || {}) as Record<string, unknown>
        const credentialEmail = typeof credentials.email === 'string' ? credentials.email.trim() : ''
        const accountEmail = extractAccountEmail(props.account)
        openAILoginProviderId.value = toNullableNumber(credentials.mail_provider_id)
        openAILoginMailboxId.value = toNullableNumber(credentials.mailbox_id)
        openAILoginMailboxesLoadedProviderId.value = null
        openAILoginMailboxes.value = []
        openAILoginEmailInput.value = credentialEmail || accountEmail
        openAILoginAutoFilledEmailInput.value = openAILoginEmailInput.value && !credentialEmail ? openAILoginEmailInput.value : ''
        openAILoginEmailInputSource.value = openAILoginAutoFilledEmailInput.value ? 'account' : (openAILoginEmailInput.value ? 'manual' : 'empty')
        openAILoginProxyId.value = null
        openAIOAuthLoginProxyId.value = null
        oauthInputMethod.value = openAIWebOAuthClientId.value === OPENAI_WEB_EXCEL_CLIENT_ID
          ? 'manual'
          : 'email_otp_oauth'
        restoreStoredOpenAIEmailOtpProxySelection()
        void loadOpenAILoginProviders()
      }
      if (isGemini.value) {
        const creds = (props.account.credentials || {}) as Record<string, unknown>
        geminiOAuthType.value =
          creds.oauth_type === 'google_one'
            ? 'google_one'
            : creds.oauth_type === 'ai_studio'
              ? 'ai_studio'
              : 'code_assist'
      }
      if (isKiro.value) {
        kiroCredentials.value = { ...((props.account.credentials || {}) as Record<string, unknown>) }
        kiroAuthMethod.value = 'oauth'
      }
    } else {
      resetState()
    }
  },
  { immediate: true }
)

watch(
  [() => props.show, oauthAccountContextKey],
  ([show]) => {
    openAIPasswordCredentials.value = {
      email: show && isOpenAIReauthWithOAuthMethods.value
        ? extractOpenAIPasswordLoginEmail(props.account) || undefined
        : undefined,
      totp_mode: 'auto'
    }
  },
  { immediate: true }
)

function markOpenAILoginEmailManual() {
  openAILoginEmailInputSource.value = openAILoginEmailInput.value.trim() ? 'manual' : 'empty'
}

function restoreOpenAILoginEmailAfterMailboxProviderChange() {
  if (openAILoginEmailInputSource.value !== 'mailbox') return
  const accountName = props.account?.name?.trim() || ''
  if (looksLikeEmail(accountName)) {
    openAILoginEmailInput.value = accountName
    openAILoginAutoFilledEmailInput.value = accountName
    openAILoginEmailInputSource.value = 'account'
    return
  }
  openAILoginEmailInput.value = ''
  openAILoginAutoFilledEmailInput.value = ''
  openAILoginEmailInputSource.value = 'empty'
}

function applyAccountNameAsOpenAIEmail() {
  if (!isOpenAILoginMailContextActive()) return
  const accountName = props.account?.name?.trim() || ''
  if (!looksLikeEmail(accountName)) return
  const currentEmail = openAILoginEmailInput.value.trim()
  if (currentEmail && openAILoginEmailInputSource.value !== 'account') return
  openAILoginEmailInput.value = accountName
  openAILoginAutoFilledEmailInput.value = accountName
  openAILoginEmailInputSource.value = 'account'
  openAILoginMailboxId.value = null
}

watch([() => props.account?.name, () => props.show, oauthInputMethod], () => {
  applyAccountNameAsOpenAIEmail()
})

watch(openAILoginProviderId, async (providerId, oldProviderId) => {
  const oldProviderStillAvailable = openAILoginProviders.value.some((provider) => provider.id === oldProviderId)
  if (oldProviderId !== undefined && oldProviderId !== null && providerId !== oldProviderId && oldProviderStillAvailable) {
    openAILoginMailboxId.value = null
    restoreOpenAILoginEmailAfterMailboxProviderChange()
  }
  openAILoginMailboxes.value = []
  openAILoginMailboxesLoadedProviderId.value = null
})

watch(selectedOpenAILoginProvider, (provider) => {
  if (requiresMailboxCredentials(provider?.type)) ensureOpenAILoginMailboxesLoaded()
})

watch(openAILoginMailboxId, (mailboxId) => {
  const mailbox = openAILoginMailboxes.value.find((item) => item.id === mailboxId)
  if (!mailbox) return
  const email = mailboxEmail(mailbox)
  if (!email) return
  openAILoginEmailInput.value = email
  openAILoginAutoFilledEmailInput.value = ''
  openAILoginEmailInputSource.value = 'mailbox'
})

// Methods
function resetState() {
  addMethod.value = 'oauth'
  geminiOAuthType.value = 'code_assist'
  openAILoginProviders.value = []
  openAILoginMailboxes.value = []
  openAILoginMailboxesLoadedProviderId.value = null
  openAILoginProviderId.value = null
  openAILoginMailboxId.value = null
  openAILoginEmailInput.value = ''
  openAILoginAutoFilledEmailInput.value = ''
  openAILoginEmailInputSource.value = 'empty'
  openAILoginProxyId.value = null
  openAIOAuthLoginProxyId.value = null
  openAILoginMailRequestSeq.value++
  openAILoginLoadingMail.value = false
  oauthInputMethod.value = 'manual'
  openAIPasswordCredentials.value = { totp_mode: 'auto' }
  openAIWebOAuthClientId.value = OPENAI_WEB_PLATFORM_CLIENT_ID
  showOpenAILoginConvertFlow.value = false
  openAILoginConvertFlowPayload.value = null
  showOpenAILoginReauthFlow.value = false
  openAILoginReauthFlowPayload.value = null
  kiroAuthMethod.value = 'oauth'
  kiroCredentials.value = {}
  kiroAuthorizing.value = false
  claudeOAuth.resetState()
  openaiOAuth.resetState()
  openaiLogin.reset()
  geminiOAuth.resetState()
  antigravityOAuth.resetState()
  grokOAuth.resetState()
  oauthFlowRef.value?.reset()
}

const handleClose = () => {
  emit('close')
}

function isOpenAILoginMailContextActive() {
  return props.show && isOpenAI.value
}

async function loadOpenAILoginProviders() {
  const requestSeq = ++openAILoginMailRequestSeq.value
  openAILoginLoadingMail.value = true
  try {
    const providers = await listMailProviders()
    if (requestSeq !== openAILoginMailRequestSeq.value || !isOpenAILoginMailContextActive()) return
    openAILoginProviders.value = providers.filter((provider) => provider.enabled !== false)
    if (
      openAILoginProviderId.value &&
      !openAILoginProviders.value.some((provider) => provider.id === openAILoginProviderId.value)
    ) {
      openAILoginProviderId.value = null
      openAILoginMailboxId.value = null
      openAILoginMailboxes.value = []
      openAILoginMailboxesLoadedProviderId.value = null
    }
    if (!openAILoginProviderId.value && openAILoginProviders.value.length > 0) {
      openAILoginProviderId.value = openAILoginProviders.value[0].id
    }
  } catch (error: any) {
    if (requestSeq !== openAILoginMailRequestSeq.value || !isOpenAILoginMailContextActive()) return
    openAILoginProviders.value = []
    appStore.showError(error.response?.data?.message || error.response?.data?.detail || error.message || t('admin.accounts.openaiLogin.loadProvidersFailed'))
  } finally {
    if (requestSeq === openAILoginMailRequestSeq.value) {
      openAILoginLoadingMail.value = false
    }
  }
}

async function loadOpenAILoginMailboxes(providerId: number) {
  const requestSeq = ++openAILoginMailRequestSeq.value
  openAILoginLoadingMail.value = true
  try {
    const mailboxes = await listMailProviderMailboxes(providerId)
    if (requestSeq !== openAILoginMailRequestSeq.value || !isOpenAILoginMailContextActive() || openAILoginProviderId.value !== providerId) return
    const providerType = openAILoginProviders.value.find(provider => provider.id === providerId)?.type
    openAILoginMailboxes.value = mailboxes.filter(mailbox => isLoginMailboxEligible(mailbox, providerType, props.account?.id))
    openAILoginMailboxesLoadedProviderId.value = providerId
  } catch (error: any) {
    if (requestSeq !== openAILoginMailRequestSeq.value || !isOpenAILoginMailContextActive() || openAILoginProviderId.value !== providerId) return
    openAILoginMailboxes.value = []
    openAILoginMailboxesLoadedProviderId.value = null
    appStore.showError(error.response?.data?.message || error.response?.data?.detail || error.message || t('admin.accounts.openaiLogin.loadMailboxesFailed'))
  } finally {
    if (requestSeq === openAILoginMailRequestSeq.value) {
      openAILoginLoadingMail.value = false
    }
  }
}

function ensureOpenAILoginMailboxesLoaded() {
  const providerId = openAILoginProviderId.value
  if (!providerId || openAILoginMailboxesLoadedProviderId.value === providerId) return
  void loadOpenAILoginMailboxes(providerId)
}

const handleOAuthInputMethodUpdate = (method: AuthInputMethod) => {
  oauthInputMethod.value = method
}

const handleOpenAIEmailOtpProxyUpdate = (proxyId: number | null) => {
  writeStoredOpenAIEmailOtpOAuthProxyId(proxyId)
  if (isOpenAILogin.value) {
    openAILoginProxyId.value = proxyId
    return
  }
  openAIOAuthLoginProxyId.value = proxyId
}

function buildOpenAIReauthCredentials(
  tokenInfo: OpenAITokenInfo,
  options: { fallbackRefreshToken?: string; clientId?: string } = {}
) {
  const isWeb = isOpenAIWebCompatible.value
  // Web applies a credential patch. Shadow credentials contain row-local routing settings.
  const existingCredentials = isWeb || props.account?.parent_account_id != null ? {} : props.account?.credentials
  const freshCredentials = openaiOAuth.buildCredentials(tokenInfo)
  const credentials = isWeb
    ? Object.fromEntries(Object.entries(freshCredentials).filter(([, value]) =>
        value != null && (typeof value !== 'string' || value.trim().length > 0)
      ))
    : { ...existingCredentials, ...freshCredentials }
  const returnedRefreshToken = isWeb ? credentials.refresh_token : tokenInfo.refresh_token
  if (!returnedRefreshToken && options.fallbackRefreshToken) {
    credentials.refresh_token = options.fallbackRefreshToken
  }
  if (options.clientId) {
    credentials.client_id = options.clientId
  }
  return credentials
}

async function updateOpenAIOAuthAccount(credentials: Record<string, unknown>, extra?: Record<string, unknown>) {
  if (!props.account) return
  const updated = isOpenAIWebCompatible.value
    ? await updateOpenAIWebAccount(credentials, extra)
    : await adminAPI.accounts.applyOAuthCredentials(props.account.id, {
        type: 'oauth',
        credentials,
        extra
      })
  appStore.showSuccess(t('admin.accounts.reAuthorizedSuccess'))
  emit('reauthorized', updated)
  handleClose()
}

async function updateOpenAIWebAccount(credentials: Record<string, unknown>, extra?: Record<string, unknown>): Promise<Account> {
  if (!props.account) throw new Error('Account is required')
  return adminAPI.accounts.applyOAuthCredentials(props.account.id, {
    type: 'web',
    credentials,
    ...(extra ? { extra } : {})
  })
}

const handleOpenAILoginConvertToOAuth = () => {
  if (!props.account || !isOpenAIWeb.value) return
  openAILoginConvertFlowPayload.value = {
    proxy_id: props.account.proxy_id ?? null
  }
  showOpenAILoginConvertFlow.value = true
}

const handleOpenAILoginConvertCompleted = (account: Account) => {
  showOpenAILoginConvertFlow.value = false
  emit('reauthorized', account)
  handleClose()
}

const handleOpenAILoginReauth = () => {
  if (!props.account || !isOpenAILogin.value) return

  const passwordLogin = oauthInputMethod.value === 'password_totp'
  if (!passwordLogin && openAILoginRequiresConfiguredMailbox.value && !matchedOpenAILoginMailbox.value) {
    appStore.showError(t('admin.accounts.openaiLogin.configuredMailboxRequired'))
    return
  }
  const mailboxId = !passwordLogin && openAILoginRequiresConfiguredMailbox.value
    ? matchedOpenAILoginMailbox.value?.id : openAILoginMailboxId.value
  const email = passwordLogin ? openAIPasswordCredentials.value.email?.trim()
    : openAILoginRequiresConfiguredMailbox.value ? matchedOpenAILoginMailbox.value?.email : openAILoginEmailInput.value.trim()
  if (!email && !passwordLogin) {
    openaiLogin.error.value = t('admin.accounts.openaiLogin.emailRequired')
    appStore.showError(openaiLogin.error.value)
    return
  }

  openAILoginReauthFlowPayload.value = {
    ...(passwordLogin ? encodeOpenAILoginCredentials(openAIPasswordCredentials.value) : {}),
    email,
    ...(openAILoginProviderId.value ? { mail_provider_id: openAILoginProviderId.value } : {}),
    ...(mailboxId ? { mailbox_id: mailboxId } : {}),
    ...(openAILoginProxyId.value ? { oauth_proxy_id: openAILoginProxyId.value } : {}),
    ...(isOpenAIWebCompatible.value ? { client_id: openAIWebOAuthClientId.value } : {})
  }
  showOpenAILoginReauthFlow.value = true
}

const handleOpenAILoginReauthCompleted = (account: Account) => {
  showOpenAILoginReauthFlow.value = false
  appStore.showSuccess(t('admin.accounts.reAuthorizedSuccess'))
  emit('reauthorized', account)
  handleClose()
}

const handleOpenAIOAuthEmailOTPReauth = () => {
  if (!props.account || !isOpenAIOAuthEmailOTP.value) return

  const passwordLogin = oauthInputMethod.value === 'password_totp'
  if (!passwordLogin && openAILoginRequiresConfiguredMailbox.value && !matchedOpenAILoginMailbox.value) {
    appStore.showError(t('admin.accounts.openaiLogin.configuredMailboxRequired'))
    return
  }
  const mailboxId = !passwordLogin && openAILoginRequiresConfiguredMailbox.value
    ? matchedOpenAILoginMailbox.value?.id : openAILoginMailboxId.value
  const email = passwordLogin ? openAIPasswordCredentials.value.email?.trim()
    : openAILoginRequiresConfiguredMailbox.value ? matchedOpenAILoginMailbox.value?.email : openAILoginEmailInput.value.trim()
  if (!email && !passwordLogin) {
    openaiLogin.error.value = t('admin.accounts.openaiLogin.emailRequired')
    appStore.showError(openaiLogin.error.value)
    return
  }

  openAILoginReauthFlowPayload.value = {
    ...(passwordLogin ? encodeOpenAILoginCredentials(openAIPasswordCredentials.value) : {}),
    email,
    ...(openAILoginProviderId.value ? { mail_provider_id: openAILoginProviderId.value } : {}),
    ...(mailboxId ? { mailbox_id: mailboxId } : {}),
    ...(openAIOAuthLoginProxyId.value ? { oauth_proxy_id: openAIOAuthLoginProxyId.value } : {}),
    ...(isOpenAIWebCompatible.value ? { client_id: openAIWebOAuthClientId.value } : {})
  }
  showOpenAILoginReauthFlow.value = true
}

const handleKiroAuthorized = async (credentials: Record<string, unknown>) => {
  if (!props.account) return
  const mergedCredentials = { ...kiroCredentials.value, ...credentials }
  kiroCredentials.value = mergedCredentials
  kiroAuthorizing.value = true
  try {
    const updated = await adminAPI.accounts.update(props.account.id, {
      type: 'oauth',
      credentials: mergedCredentials
    })
    await adminAPI.accounts.clearError(props.account.id)
    appStore.showSuccess(t('admin.accounts.reAuthorizedSuccess'))
    emit('reauthorized', updated)
    handleClose()
  } catch (error: any) {
    appStore.showError(error.response?.data?.message || error.message || 'Failed to update account')
  } finally {
    kiroAuthorizing.value = false
  }
}

const handleGenerateUrl = async () => {
  if (!props.account) return

  if (isOpenAIWebCompatible.value) {
    await openaiOAuth.generateOpenAIWebAuthUrl({
      proxyId: props.account.proxy_id,
      clientId: openAIWebOAuthClientId.value
    })
  } else if (isOpenAILike.value) {
    await openaiOAuth.generateAuthUrl(props.account.proxy_id)
  } else if (isGemini.value) {
    const creds = (props.account.credentials || {}) as Record<string, unknown>
    const tierId = typeof creds.tier_id === 'string' ? creds.tier_id : undefined
    const projectId = geminiOAuthType.value === 'code_assist' ? oauthFlowRef.value?.projectId : undefined
    await geminiOAuth.generateAuthUrl(props.account.proxy_id, projectId, geminiOAuthType.value, tierId)
  } else if (isAntigravity.value) {
    await antigravityOAuth.generateAuthUrl(props.account.proxy_id, antigravityRequestMode.value)
  } else if (isGrok.value) {
    await grokOAuth.generateAuthUrl(props.account.proxy_id)
  } else {
    await claudeOAuth.generateAuthUrl(addMethod.value, props.account.proxy_id)
  }
}

const handleValidateRefreshToken = async (refreshTokenInput: string) => {
  if (!props.account) return
  if (isGrok.value) {
    await handleGrokValidateRefreshToken(refreshTokenInput)
    return
  }

  const refreshToken = refreshTokenInput
    .split('\n')
    .map((line) => line.trim())
    .filter(Boolean)[0]
  if (!refreshToken) return

  if (isOpenAIReauthWithOAuthMethods.value) {
    if (isOpenAIWebCompatible.value && ![OPENAI_WEB_PLATFORM_CLIENT_ID, OPENAI_WEB_EXCEL_CLIENT_ID].includes(openAIWebRTClientId.value)) return
    const clientId = isOpenAIWebCompatible.value ? openAIWebRTClientId.value : undefined
    const tokenInfo = await openaiOAuth.validateRefreshToken(refreshToken, props.account.proxy_id, clientId)
    if (!tokenInfo) return

    const credentials = buildOpenAIReauthCredentials(tokenInfo, {
      fallbackRefreshToken: refreshToken,
      clientId
    })
    const extra = openaiOAuth.buildExtraInfo(tokenInfo) as Record<string, unknown>

    try {
      await updateOpenAIOAuthAccount(credentials, extra)
    } catch (error: any) {
      openaiOAuth.error.value = error.response?.data?.detail || t('admin.accounts.oauth.authFailed')
      appStore.showError(openaiOAuth.error.value)
    }
    return
  }

  if (isAntigravity.value) {
    const tokenInfo = await antigravityOAuth.validateRefreshToken(refreshToken, props.account.proxy_id, antigravityRequestMode.value)
    if (!tokenInfo) return
    try {
      const updated = await adminAPI.accounts.applyOAuthCredentials(props.account.id, {
        type: 'oauth',
        credentials: antigravityOAuth.buildCredentials(tokenInfo, refreshToken)
      })
      appStore.showSuccess(t('admin.accounts.reAuthorizedSuccess'))
      emit('reauthorized', updated)
      handleClose()
    } catch (error: any) {
      antigravityOAuth.error.value = error.response?.data?.detail || t('admin.accounts.oauth.authFailed')
      appStore.showError(antigravityOAuth.error.value)
    }
    return
  }
}

const handleOpenAIValidateMobileRefreshToken = async (refreshTokenInput: string) => {
  if (!props.account || !isOpenAIReauthWithOAuthMethods.value) return
  const refreshToken = refreshTokenInput.trim()
  if (!refreshToken) return

  const tokenInfo = await openaiOAuth.validateRefreshToken(
    refreshToken,
    props.account.proxy_id,
    OPENAI_MOBILE_RT_CLIENT_ID
  )
  if (!tokenInfo) return

  const credentials = buildOpenAIReauthCredentials(tokenInfo, {
    fallbackRefreshToken: refreshToken,
    clientId: OPENAI_MOBILE_RT_CLIENT_ID
  })
  const extra = openaiOAuth.buildExtraInfo(tokenInfo) as Record<string, unknown>

  try {
    await updateOpenAIOAuthAccount(credentials, extra)
  } catch (error: any) {
    openaiOAuth.error.value = error.response?.data?.detail || t('admin.accounts.oauth.authFailed')
    appStore.showError(openaiOAuth.error.value)
  }
}

const handleOpenAIImportCodexSession = async (content: string) => {
  if (!props.account || !isOpenAI.value) return
  const trimmed = content.trim()
  if (!trimmed) {
    openaiOAuth.error.value = t('admin.accounts.oauth.openai.codexSessionEmpty')
    return
  }
  openaiOAuth.loading.value = true
  openaiOAuth.error.value = ''
  try {
    const result = await adminAPI.accounts.importCodexSession({
      account_id: props.account.id,
      content: trimmed,
      type: isOpenAIWebCompatible.value ? 'web' : 'oauth',
      ...(isOpenAIWebCompatible.value && openAIWebImportClientId.value ? { client_id: openAIWebImportClientId.value } : {}),
      name: props.account.name,
      proxy_id: props.account.proxy_id,
      update_existing: true
    })

    const warnings = (result.warnings || []).map((item) => `#${item.index}: ${item.message}`).join('\n')
    if (warnings) appStore.showWarning(warnings)
    if (result.failed === 0 && result.updated > 0) {
      const updatedAccount = { ...props.account, status: 'active', error_message: '' } as Account
      appStore.showSuccess(t('admin.accounts.reAuthorizedSuccess'))
      emit('reauthorized', updatedAccount)
      handleClose()
      return
    }

    const errors = (result.errors || []).map((item) => `#${item.index}: ${item.message}`).join('\n')
    openaiOAuth.error.value = errors || t('admin.accounts.oauth.openai.codexSessionImportFailed')
    appStore.showError(openaiOAuth.error.value)
  } catch (error: any) {
    openaiOAuth.error.value =
      error.response?.data?.detail ||
      error.response?.data?.message ||
      error.message ||
      t('admin.accounts.oauth.openai.codexSessionImportFailed')
    appStore.showError(openaiOAuth.error.value)
  } finally {
    openaiOAuth.loading.value = false
  }
}

const handleOpenAIImportCodexPAT = async (accessToken: string) => {
  if (!props.account || !isOpenAI.value) return
  const trimmed = accessToken.trim()
  if (!trimmed) {
    openaiOAuth.error.value = t('admin.accounts.oauth.openai.codexPatEmpty')
    return
  }

  openaiOAuth.loading.value = true
  openaiOAuth.error.value = ''
  try {
    const updated = await adminAPI.accounts.createOpenAICodexPAT({
      account_id: props.account.id,
      access_token: trimmed,
      proxy_id: props.account.proxy_id
    })
    appStore.showSuccess(t('admin.accounts.reAuthorizedSuccess'))
    emit('reauthorized', updated)
    handleClose()
  } catch (error: any) {
    openaiOAuth.error.value =
      error.response?.data?.detail ||
      error.response?.data?.message ||
      error.message ||
      t('admin.accounts.oauth.openai.codexPatImportFailed')
    appStore.showError(openaiOAuth.error.value)
  } finally {
    openaiOAuth.loading.value = false
  }
}

const handleExchangeCode = async () => {
  if (!props.account) return

  const authCode = oauthFlowRef.value?.authCode || ''
  if (!authCode.trim()) return

  if (isOpenAIReauthWithOAuthMethods.value) {
    // OpenAI OAuth flow
    const oauthClient = openaiOAuth
    const sessionId = oauthClient.sessionId.value
    if (!sessionId) return
    const stateToUse = (oauthFlowRef.value?.oauthState || oauthClient.oauthState.value || '').trim()
    if (!stateToUse) {
      oauthClient.error.value = t('admin.accounts.oauth.authFailed')
      appStore.showError(oauthClient.error.value)
      return
    }

    if (isOpenAIWebCompatible.value) {
      try {
        const updatedAccount = await oauthClient.exchangeOpenAIWebAuthCode(
          props.account.id,
          authCode.trim(),
          sessionId,
          stateToUse,
          props.account.proxy_id,
          openAIWebOAuthClientId.value
        )
        if (!updatedAccount) return

        appStore.showSuccess(t('admin.accounts.reAuthorizedSuccess'))
        emit('reauthorized', updatedAccount as Account)
        handleClose()
      } catch (error: any) {
        oauthClient.error.value = error.response?.data?.detail || t('admin.accounts.oauth.authFailed')
        appStore.showError(oauthClient.error.value)
      }
      return
    }

    const tokenInfo = await oauthClient.exchangeAuthCode(
      authCode.trim(),
      sessionId,
      stateToUse,
      props.account.proxy_id
    )
    if (!tokenInfo) return

    const credentials = buildOpenAIReauthCredentials(tokenInfo)
    const extra = oauthClient.buildExtraInfo(tokenInfo) as Record<string, unknown>

    try {
      await updateOpenAIOAuthAccount(credentials, extra)
    } catch (error: any) {
      oauthClient.error.value = error.response?.data?.detail || t('admin.accounts.oauth.authFailed')
      appStore.showError(oauthClient.error.value)
    }
  } else if (isGemini.value) {
    const sessionId = geminiOAuth.sessionId.value
    if (!sessionId) return

    const stateFromInput = oauthFlowRef.value?.oauthState || ''
    const stateToUse = stateFromInput || geminiOAuth.state.value
    if (!stateToUse) return

    const tokenInfo = await geminiOAuth.exchangeAuthCode({
      code: authCode.trim(),
      sessionId,
      state: stateToUse,
      proxyId: props.account.proxy_id,
      oauthType: geminiOAuthType.value,
      tierId: typeof (props.account.credentials as any)?.tier_id === 'string' ? ((props.account.credentials as any).tier_id as string) : undefined
    })
    if (!tokenInfo) return

    const credentials = geminiOAuth.buildCredentials(tokenInfo)

    try {
      await adminAPI.accounts.update(props.account.id, {
        type: 'oauth',
        credentials
      })
      const updatedAccount = await adminAPI.accounts.clearError(props.account.id)
      appStore.showSuccess(t('admin.accounts.reAuthorizedSuccess'))
      emit('reauthorized', updatedAccount)
      handleClose()
    } catch (error: any) {
      geminiOAuth.error.value = error.response?.data?.detail || t('admin.accounts.oauth.authFailed')
      appStore.showError(geminiOAuth.error.value)
    }
  } else if (isAntigravity.value) {
    // Antigravity OAuth flow
    const sessionId = antigravityOAuth.sessionId.value
    if (!sessionId) return

    const stateFromInput = oauthFlowRef.value?.oauthState || ''
    const stateToUse = stateFromInput || antigravityOAuth.state.value
    if (!stateToUse) return

    const tokenInfo = await antigravityOAuth.exchangeAuthCode({
      code: authCode.trim(),
      sessionId,
      state: stateToUse,
      proxyId: props.account.proxy_id
    })
    if (!tokenInfo) return

    const credentials = antigravityOAuth.buildCredentials(tokenInfo)

    try {
      await adminAPI.accounts.update(props.account.id, {
        type: 'oauth',
        credentials
      })
      const updatedAccount = await adminAPI.accounts.clearError(props.account.id)
      appStore.showSuccess(t('admin.accounts.reAuthorizedSuccess'))
      emit('reauthorized', updatedAccount)
      handleClose()
    } catch (error: any) {
      antigravityOAuth.error.value = error.response?.data?.detail || t('admin.accounts.oauth.authFailed')
      appStore.showError(antigravityOAuth.error.value)
    }
  } else if (isGrok.value) {
    const sessionId = grokOAuth.sessionId.value
    if (!sessionId) return

    const stateFromInput = oauthFlowRef.value?.oauthState || ''
    const stateToUse = stateFromInput || grokOAuth.state.value
    if (!stateToUse) return

    const tokenInfo = await grokOAuth.exchangeAuthCode({
      code: authCode.trim(),
      sessionId,
      state: stateToUse,
      proxyId: props.account.proxy_id
    })
    if (!tokenInfo) return

    const credentials = grokOAuth.buildCredentials(tokenInfo)
    const extra = grokOAuth.buildExtraInfo(tokenInfo)

    try {
      const updatedAccount = await adminAPI.accounts.applyOAuthCredentials(props.account.id, {
        type: 'oauth',
        credentials,
        extra
      })

      appStore.showSuccess(t('admin.accounts.reAuthorizedSuccess'))
      emit('reauthorized', updatedAccount)
      handleClose()
    } catch (error: any) {
      grokOAuth.error.value = error.response?.data?.detail || t('admin.accounts.oauth.authFailed')
      appStore.showError(grokOAuth.error.value)
    }
  } else {
    // Claude OAuth flow
    const sessionId = claudeOAuth.sessionId.value
    if (!sessionId) return

    claudeOAuth.loading.value = true
    claudeOAuth.error.value = ''

    try {
      const proxyConfig = props.account.proxy_id ? { proxy_id: props.account.proxy_id } : {}
      const endpoint =
        addMethod.value === 'oauth'
          ? '/admin/accounts/exchange-code'
          : '/admin/accounts/exchange-setup-token-code'

      const tokenInfo = await adminAPI.accounts.exchangeCode(endpoint, {
        session_id: sessionId,
        code: authCode.trim(),
        ...proxyConfig
      })

      const extra = claudeOAuth.buildExtraInfo(tokenInfo)

      const updatedAccount = await adminAPI.accounts.applyOAuthCredentials(props.account.id, {
        type: addMethod.value as 'oauth' | 'setup-token',
        credentials: tokenInfo as unknown as Record<string, unknown>,
        extra
      })

      appStore.showSuccess(t('admin.accounts.reAuthorizedSuccess'))
      emit('reauthorized', updatedAccount)
      handleClose()
    } catch (error: any) {
      claudeOAuth.error.value = error.response?.data?.detail || t('admin.accounts.oauth.authFailed')
      appStore.showError(claudeOAuth.error.value)
    } finally {
      claudeOAuth.loading.value = false
    }
  }
}

const handleCookieAuth = async (sessionKey: string) => {
  if (!props.account || isOpenAILike.value) return

  claudeOAuth.loading.value = true
  claudeOAuth.error.value = ''

  try {
    const proxyConfig = props.account.proxy_id ? { proxy_id: props.account.proxy_id } : {}
    const endpoint =
      addMethod.value === 'oauth'
        ? '/admin/accounts/cookie-auth'
        : '/admin/accounts/setup-token-cookie-auth'

    const tokenInfo = await adminAPI.accounts.exchangeCode(endpoint, {
      session_id: '',
      code: sessionKey.trim(),
      ...proxyConfig
    })

    const extra = claudeOAuth.buildExtraInfo(tokenInfo)

    const updatedAccount = await adminAPI.accounts.applyOAuthCredentials(props.account.id, {
      type: addMethod.value as 'oauth' | 'setup-token',
      credentials: tokenInfo as unknown as Record<string, unknown>,
      extra
    })

    appStore.showSuccess(t('admin.accounts.reAuthorizedSuccess'))
    emit('reauthorized', updatedAccount)
    handleClose()
  } catch (error: any) {
    claudeOAuth.error.value =
      error.response?.data?.detail || t('admin.accounts.oauth.cookieAuthFailed')
  } finally {
    claudeOAuth.loading.value = false
  }
}

/** Apply Grok Build OAuth tokens onto the existing account (never store password/SSO). */
const applyGrokReauthTokenInfo = async (tokenInfo: {
  access_token?: string
  refresh_token?: string
  email?: string
  [key: string]: unknown
}) => {
  if (!props.account) return
  const credentials = grokOAuth.buildCredentials(tokenInfo as any)
  const extra = grokOAuth.buildExtraInfo(tokenInfo as any)
  const updatedAccount = await adminAPI.accounts.applyOAuthCredentials(props.account.id, {
    type: 'oauth',
    credentials,
    extra
  })
  appStore.showSuccess(t('admin.accounts.reAuthorizedSuccess'))
  emit('reauthorized', updatedAccount)
  handleClose()
}

/** Re-auth with a single SSO cookie → Build OAuth (not batch create). */
const handleGrokImportSSO = async (ssoInput: string) => {
  if (!props.account || !isGrok.value) return
  const ssoToken = ssoInput
    .split('\n')
    .map((line) => line.trim())
    .filter(Boolean)[0]
  if (!ssoToken) return

  grokOAuth.loading.value = true
  grokOAuth.error.value = ''
  try {
    const tokenInfo = await grokOAuth.validateSSOToken(ssoToken, props.account.proxy_id)
    if (!tokenInfo) return
    await applyGrokReauthTokenInfo(tokenInfo)
  } catch (error: any) {
    grokOAuth.error.value =
      error.response?.data?.detail ||
      error.message ||
      t('admin.accounts.oauth.grok.failedToValidateSSO', 'Failed to validate Grok SSO')
    appStore.showError(grokOAuth.error.value)
  } finally {
    grokOAuth.loading.value = false
  }
}

/** Re-auth with a single refresh token. */
const handleGrokValidateRefreshToken = async (refreshTokenInput: string) => {
  if (!props.account || !isGrok.value) return
  const refreshToken = refreshTokenInput
    .split('\n')
    .map((line) => line.trim())
    .filter(Boolean)[0]
  if (!refreshToken) {
    grokOAuth.error.value = t('admin.accounts.oauth.grok.pleaseEnterRefreshToken')
    return
  }

  grokOAuth.loading.value = true
  grokOAuth.error.value = ''
  try {
    const tokenInfo = await grokOAuth.validateRefreshToken(refreshToken, props.account.proxy_id)
    if (!tokenInfo) return
    await applyGrokReauthTokenInfo(tokenInfo)
  } catch (error: any) {
    grokOAuth.error.value =
      error.response?.data?.detail ||
      error.message ||
      t('admin.accounts.oauth.grok.failedToValidateRT')
    appStore.showError(grokOAuth.error.value)
  } finally {
    grokOAuth.loading.value = false
  }
}
</script>
