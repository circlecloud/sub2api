<template>
  <BaseDialog
    :show="show"
    :keep-mounted="managed"
    :title="titleForMode"
    width="wide"
    :close-on-click-outside="false"
    @close="handleClose"
  >
    <OpenAILoginFlowPanel
      :status="status"
      :status-label="statusLabel"
      :status-icon="statusIcon"
      :status-icon-class="statusIconClass"
      :current-message="currentMessage"
      :error-message="errorMessage"
      :logs="logs"
      :credentials-challenge="credentialsChallenge"
      :credentials-email="runCredentialsEmail"
      :credentials-submitting="credentialsSubmitting"
      :credentials-error="credentialsError"
      :existing-account="!!accountId"
      :totp-mode="runTotpMode"
      :verification-type="otpChallenge?.verification_type"
      :interaction-key="otpChallenge?.challenge_id"
      @submit-credentials="submitCredentials"
      :show-o-t-p-input="showOTPInput"
      :otp-submitting="otpSubmitting"
      :otp-error="otpError"
      :show-workspace-input="showWorkspaceInput"
      :workspace-options="workspaceOptions"
      :selected-workspace-id="selectedWorkspaceId"
      :workspace-submitting="workspaceSubmitting"
      :workspace-error="workspaceError"
      @submit-otp="submitOTPCode"
      @update:selected-workspace-id="selectedWorkspaceId = $event"
      @submit-workspace="submitWorkspaceSelection"
    />

    <template #footer>
      <div class="flex justify-end gap-3">
        <button v-if="status === 'idle'" type="button" class="btn btn-secondary" @click="handleClose">
          {{ t('admin.accounts.openaiLogin.flowLog.close') }}
        </button>
        <template v-else-if="status === 'running'">
          <button v-if="managed" type="button" class="btn btn-secondary" data-testid="openai-login-collapse" @click="handleClose">
            {{ t('admin.accounts.siwc.collapse') }}
          </button>
          <button type="button" class="btn btn-secondary" data-testid="openai-login-cancel-task" @click="cancelRun">
            {{ t('admin.accounts.openaiLogin.flowLog.cancel') }}
          </button>
        </template>
        <button v-else type="button" class="btn btn-secondary" @click="handleClose">
          {{ t('admin.accounts.openaiLogin.flowLog.close') }}
        </button>
        <button
          v-if="!retryDisabled && (status === 'failed' || status === 'canceled')"
          type="button"
          class="btn btn-primary"
          data-testid="openai-login-flow-start"
          :disabled="!managed && !canStart"
          @click="managed ? emit('retry') : startRun()"
        >
          {{ t('admin.accounts.openaiLogin.flowLog.start') }}
        </button>
      </div>
    </template>
  </BaseDialog>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { useOpenAILogin, type OpenAILoginChallenge, type OpenAILoginCredentials } from '@/composables/useOpenAILogin'
import { useI18n } from 'vue-i18n'
import { useAppStore } from '@/stores/app'
import { apiClient } from '@/api/client'
import BaseDialog from '@/components/common/BaseDialog.vue'
import OpenAILoginFlowPanel from '@/components/admin/account/OpenAILoginFlowPanel.vue'
import {
  runOpenAILoginFlowStream,
  type OpenAILoginFlowLogEvent,
  type OpenAIWorkspaceOption
} from '@/composables/useOpenAILoginFlowStream'
import type { Account } from '@/types'
import { codexOAuthProgressKey } from '@/utils/openaiLoginFlowProgress'

type Mode = 'create-login' | 'create-oauth' | 'convert-to-oauth' | 'reauthorize' | 'reauthorize-oauth'
type FlowStatus = 'idle' | 'running' | 'success' | 'failed' | 'canceled'

const props = defineProps<{
  show: boolean
  mode: Mode
  payload: Record<string, unknown> | null
  accountId?: number | null
  credentialsStatus?: Record<string, boolean>
  managed?: boolean
  runKey?: number
  retryDisabled?: boolean
  formatRunError?: (error: unknown) => string
  validateAccount?: (account: Account | undefined) => string | undefined
}>()

const emit = defineEmits<{
  close: []
  completed: [account: Account, runKey?: number]
  settled: [status: FlowStatus, runKey?: number]
  retry: []
}>()

const { t } = useI18n()
const appStore = useAppStore()
const login = useOpenAILogin()
const credentialsChallenge = ref<OpenAILoginChallenge | null>(null)
const credentialsSubmitting = ref(false)
const credentialsError = ref('')
const otpChallenge = ref<OpenAILoginChallenge | undefined>()
const activeSessionIds = new Set<string>()
let runGeneration = 0

function cancelSessions() {
  for (const sessionId of activeSessionIds) void login.cancelSession(sessionId).catch(() => {})
  activeSessionIds.clear()
}
onBeforeUnmount(() => {
  runGeneration++
  cancelSessions()
  abortController.value?.abort()
})

const status = ref<FlowStatus>('idle')
const logs = ref<OpenAILoginFlowLogEvent[]>([])
const currentMessage = ref('')
const errorMessage = ref('')
const pendingPhaseEvent = ref<OpenAILoginFlowLogEvent | null>(null)
const abortController = ref<AbortController | null>(null)

// OTP state
const showOTPInput = ref(false)
const otpCode = ref('')
const otpSessionId = ref('')
const otpSubmitting = ref(false)
const otpError = ref('')

// Workspace state
const showWorkspaceInput = ref(false)
const workspaceSessionId = ref('')
const workspaceChallenge = ref<OpenAILoginChallenge | undefined>()
const workspaceOptions = ref<OpenAIWorkspaceOption[]>([])
const selectedWorkspaceId = ref('')
const workspaceSubmitting = ref(false)
const workspaceError = ref('')

const canStart = computed(() => {
  if (props.mode === 'convert-to-oauth') return !!props.accountId
  if (props.mode === 'reauthorize' || props.mode === 'reauthorize-oauth') return !!props.accountId && !!props.payload
  return !!props.payload
})

// Keep only presentation metadata after the host clears the request's secrets.
const runLoginMethod = ref<unknown>()
const runTotpMode = ref<'auto' | 'manual'>('auto')
const runCredentialsEmail = ref<string>()
watch(() => props.payload, payload => {
  if (!payload) return
  runLoginMethod.value = payload.login_method
  runTotpMode.value = payload.totp_mode === 'manual' ? 'manual' : 'auto'
  runCredentialsEmail.value = props.mode === 'create-oauth' && payload.oauth_flow === 'siwc'
    ? (typeof payload.email === 'string' ? payload.email : '')
    : undefined
}, { immediate: true })
const titleForMode = computed(() => {
  if (runLoginMethod.value === 'password_totp') {
    if (props.mode === 'create-oauth') return t('admin.accounts.openaiLogin.passwordTotp.titleCreateOAuth')
    if (props.mode === 'reauthorize-oauth') return t('admin.accounts.openaiLogin.passwordTotp.titleReauthorizeOAuth')
  }
  if (props.mode === 'create-login') return t('admin.accounts.openaiLogin.flowLog.titleCreate')
  if (props.mode === 'create-oauth') return t('admin.accounts.openaiLogin.flowLog.titleCreateOAuth')
  if (props.mode === 'reauthorize') return t('admin.accounts.openaiLogin.flowLog.titleReauthorize')
  if (props.mode === 'reauthorize-oauth') return t('admin.accounts.openaiLogin.flowLog.titleReauthorizeOAuth')
  return t('admin.accounts.openaiLogin.flowLog.titleConvert')
})

const statusLabel = computed(() => t(`admin.accounts.openaiLogin.flowLog.${status.value}`))
const statusIcon = computed(() => {
  if (status.value === 'running') return 'refresh'
  if (status.value === 'success') return 'checkCircle'
  if (status.value === 'failed') return 'xCircle'
  if (status.value === 'canceled') return 'x'
  return 'play'
})
const statusIconClass = computed(() => {
  if (status.value === 'running') return 'animate-spin text-blue-500'
  if (status.value === 'success') return 'text-green-500'
  if (status.value === 'failed') return 'text-red-500'
  return 'text-gray-500'
})
watch(
  () => props.show,
  (show) => {
    if (!show && !props.managed) {
      runGeneration++
      cancelSessions()
      abortController.value?.abort()
      abortController.value = null
      resetState()
    }
  }
)

watch(
  [() => props.show, canStart],
  ([show, startable]) => {
    if (show && startable && status.value === 'idle') {
      void startRun()
    }
  },
  { immediate: true, flush: 'post' }
)

function resetState() {
  credentialsChallenge.value = null
  credentialsSubmitting.value = false
  credentialsError.value = ''
  otpChallenge.value = undefined
  status.value = 'idle'
  logs.value = []
  currentMessage.value = ''
  errorMessage.value = ''
  pendingPhaseEvent.value = null
  showOTPInput.value = false
  otpCode.value = ''
  otpSessionId.value = ''
  otpSubmitting.value = false
  otpError.value = ''
  showWorkspaceInput.value = false
  workspaceSessionId.value = ''
  workspaceChallenge.value = undefined
  workspaceOptions.value = []
  selectedWorkspaceId.value = ''
  workspaceSubmitting.value = false
  workspaceError.value = ''
}

function pathForMode() {
  if (props.mode === 'create-login') return '/admin/openai/login/create/stream'
  if (props.mode === 'create-oauth') return '/admin/openai/login/create-oauth/stream'
  if (props.mode === 'reauthorize') return `/admin/openai/login/accounts/${props.accountId}/reauthorize/stream`
  if (props.mode === 'reauthorize-oauth') return `/admin/openai/login/accounts/${props.accountId}/reauthorize-oauth/stream`
  return `/admin/openai/login/accounts/${props.accountId}/convert-to-oauth/stream`
}

function appendEvent(event: OpenAILoginFlowLogEvent) {
  const metadata = event.metadata as { session_id?: string } | undefined
  const sessionId = event.session_id || metadata?.session_id
  if (sessionId) activeSessionIds.add(sessionId)
  if (shouldHideOTPInputForEvent(event)) {
    hideOTPInput()
  }
  const progressKey = codexOAuthProgressKey(event)
  if (progressKey) {
    currentMessage.value = t(progressKey)
    pendingPhaseEvent.value = null
    logs.value.unshift(event)
    return
  }
  if (event.message) currentMessage.value = event.message

  if (!isHTTPFlowEvent(event)) {
    pendingPhaseEvent.value = event
    return
  }

  const logEvent = applyPendingPhaseEvent(event)
  if (!mergeHTTPFlowEvent(logEvent)) {
    logs.value.unshift(logEvent)
  }
}

function isHTTPFlowEvent(event: OpenAILoginFlowLogEvent) {
  return !!event.method || !!event.url || event.request !== undefined || event.response !== undefined || event.status !== undefined
}

function shouldHideOTPInputForEvent(event: OpenAILoginFlowLogEvent) {
  if (!showOTPInput.value) return false
  const url = typeof event.url === 'string' ? event.url.toLowerCase() : ''
  if (url.includes('/email-otp/validate')) return true

  const phase = typeof event.phase === 'string' ? event.phase.trim() : ''
  return ['exchange_code', 'workspace_required', 'success'].includes(phase)
}

function hideOTPInput() {
  showOTPInput.value = false
  otpCode.value = ''
  otpError.value = ''
  otpSubmitting.value = false
}

function applyPendingPhaseEvent(event: OpenAILoginFlowLogEvent) {
  const pending = pendingPhaseEvent.value
  pendingPhaseEvent.value = null
  if (!pending) return event

  const phase = typeof pending.phase === 'string' ? pending.phase.trim() : ''
  return {
    ...event,
    phase: phase && (!event.phase || event.phase === 'http') ? phase : event.phase,
    level: event.level || pending.level
  }
}

function mergeHTTPFlowEvent(event: OpenAILoginFlowLogEvent) {
  if (event.type !== 'response') return false
  const key = httpFlowLogKey(event)
  if (!key) return false

  const index = logs.value.findIndex((log) => log.type === 'request' && httpFlowLogKey(log) === key)
  if (index === -1) return false

  const existing = logs.value[index]
  logs.value[index] = {
    ...existing,
    ...event,
    phase: existing.phase || event.phase,
    request: existing.request,
    response: event.response,
    metadata: event.metadata ?? existing.metadata,
    at: event.at ?? existing.at
  }
  return true
}

function httpFlowLogKey(event: OpenAILoginFlowLogEvent) {
  const method = typeof event.method === 'string' ? event.method.trim().toUpperCase() : ''
  const url = typeof event.url === 'string' ? event.url.trim() : ''
  if (!method || !url) return ''
  return `${method} ${url}`
}

async function startRun() {
  if (!canStart.value || status.value === 'running' || (props.retryDisabled && status.value !== 'idle')) return

  const generation = ++runGeneration
  credentialsChallenge.value = null
  hideOTPInput()
  showWorkspaceInput.value = false
  logs.value = []
  pendingPhaseEvent.value = null
  currentMessage.value = t('admin.accounts.openaiLogin.flowLog.running')
  errorMessage.value = ''
  status.value = 'running'
  abortController.value = new AbortController()

  try {
    const result = await runOpenAILoginFlowStream<{ account: Account }>({
      path: pathForMode(),
      payload: props.payload ?? {},
      signal: abortController.value.signal,
      onEvent: (event) => { if (generation === runGeneration) appendEvent(event) },
      onOTPRequired: (sessionId, challenge) => { if (generation === runGeneration) handleOTPRequired(sessionId, challenge) },
      onCredentialsRequired: (challenge) => {
        if (generation !== runGeneration) return
        activeSessionIds.add(challenge.session_id)
        hideOTPInput()
        showWorkspaceInput.value = false
        const presence = challenge.credentials_status || props.credentialsStatus
        credentialsChallenge.value = {
          ...challenge,
          credentials_status: runCredentialsEmail.value === undefined ? presence : {
            ...presence,
            ...(challenge.required_fields?.includes('password') ? { has_password: false } : {}),
            ...(challenge.required_fields?.includes('totp_secret') ? { has_totp_secret: false } : {})
          }
        }
        credentialsError.value = ''
        credentialsSubmitting.value = false
      },
      onWorkspaceRequired: (sessionId, workspaces, challenge) => { if (generation === runGeneration) handleWorkspaceRequired(sessionId, workspaces, challenge) }
    })
    if (generation !== runGeneration) return
    const validationError = props.validateAccount?.(result.account) ??
      (!result.account && props.managed ? t('admin.accounts.oauth.authFailed') : undefined)
    status.value = validationError ? 'failed' : 'success'
    activeSessionIds.clear()
    errorMessage.value = validationError || ''
    currentMessage.value = validationError || t('admin.accounts.openaiLogin.flowLog.success')
    if (result.account) {
      if (props.managed) emit('completed', result.account, props.runKey)
      else emit('completed', result.account)
    }
    if (validationError) appStore.showError(validationError)
  } catch (error: any) {
    if (generation !== runGeneration) return
    if (error?.name === 'AbortError') {
      status.value = 'canceled'
      currentMessage.value = t('admin.accounts.openaiLogin.flowLog.canceled')
      return
    }
    status.value = 'failed'
    errorMessage.value = props.formatRunError?.(error) ?? flowErrorMessage(error)
    currentMessage.value = errorMessage.value
    appStore.showError(errorMessage.value)
  } finally {
    if (generation === runGeneration) {
      runGeneration++
      abortController.value = null
      if (props.managed) cancelSessions()
      else activeSessionIds.clear()
      credentialsChallenge.value = null
      credentialsSubmitting.value = false
      hideOTPInput()
      otpChallenge.value = undefined
      otpSessionId.value = ''
      showWorkspaceInput.value = false
      workspaceChallenge.value = undefined
      workspaceSessionId.value = ''
      workspaceSubmitting.value = false
      selectedWorkspaceId.value = ''
      workspaceOptions.value = []
      if (props.managed || props.retryDisabled) emit('settled', status.value, props.runKey)
    }
  }
}

function handleOTPRequired(sessionId: string, challenge?: OpenAILoginChallenge) {
  credentialsChallenge.value = null
  showWorkspaceInput.value = false
  activeSessionIds.add(sessionId)
  otpChallenge.value = challenge
  otpSessionId.value = sessionId
  showOTPInput.value = true
  otpCode.value = ''
  otpError.value = ''
  otpSubmitting.value = false
}

function handleWorkspaceRequired(sessionId: string, workspaces: OpenAIWorkspaceOption[], challenge?: OpenAILoginChallenge) {
  credentialsChallenge.value = null
  hideOTPInput()
  workspaceChallenge.value = challenge
  activeSessionIds.add(sessionId)
  workspaceSessionId.value = sessionId
  workspaceOptions.value = workspaces
  selectedWorkspaceId.value = workspaces[0]?.id || ''
  showWorkspaceInput.value = true
  workspaceSubmitting.value = false
  workspaceError.value = ''
}

async function submitWorkspaceSelection() {
  const workspaceId = selectedWorkspaceId.value
  if (!workspaceId.trim() || !workspaceSessionId.value) return

  const generation = runGeneration
  const challenge = workspaceChallenge.value
  workspaceSubmitting.value = true
  workspaceError.value = ''
  try {
    await apiClient.post(`/admin/openai/login/sessions/${workspaceSessionId.value}/select-workspace`, {
      workspace_id: workspaceId,
      ...(challenge?.challenge_id ? { challenge_id: challenge.challenge_id } : {})
    }, { signal: abortController.value?.signal })
    if (generation !== runGeneration || workspaceChallenge.value !== challenge) return
    showWorkspaceInput.value = false
    workspaceOptions.value = []
    selectedWorkspaceId.value = ''
  } catch (error: any) {
    if (generation === runGeneration && workspaceChallenge.value === challenge) workspaceError.value = flowErrorMessage(error)
  } finally {
    if (generation === runGeneration && workspaceChallenge.value === challenge) workspaceSubmitting.value = false
  }
}

async function submitOTPCode(code: string) {
  const trimmed = code.trim()
  if (!trimmed || !otpSessionId.value) return

  const generation = runGeneration
  const challenge = otpChallenge.value
  otpSubmitting.value = true
  otpError.value = ''
  try {
    await login.submitOTP(otpSessionId.value, trimmed, challenge, abortController.value?.signal)
    if (generation === runGeneration && otpChallenge.value === challenge) hideOTPInput()
  } catch (error: any) {
    if (generation === runGeneration && otpChallenge.value === challenge) otpError.value = flowErrorMessage(error)
  } finally {
    if (generation === runGeneration && otpChallenge.value === challenge) otpSubmitting.value = false
  }
}

async function submitCredentials(credentials: OpenAILoginCredentials) {
  const challenge = credentialsChallenge.value
  if (!challenge || credentialsSubmitting.value) return
  const generation = runGeneration
  credentialsSubmitting.value = true
  credentialsError.value = ''
  try {
    await login.submitCredentials(challenge, credentials, abortController.value?.signal)
    if (generation === runGeneration && credentialsChallenge.value === challenge) credentialsChallenge.value = null
  } catch (error: any) {
    if (generation === runGeneration && credentialsChallenge.value === challenge) credentialsError.value = flowErrorMessage(error)
  } finally {
    if (generation === runGeneration && (!credentialsChallenge.value || credentialsChallenge.value === challenge)) credentialsSubmitting.value = false
  }
}

function cancelRun() {
  if (status.value !== 'running') return
  runGeneration++
  cancelSessions()
  credentialsChallenge.value = null
  hideOTPInput()
  showWorkspaceInput.value = false
  abortController.value?.abort()
  abortController.value = null
  otpChallenge.value = undefined
  otpSessionId.value = ''
  workspaceChallenge.value = undefined
  workspaceSessionId.value = ''
  workspaceOptions.value = []
  selectedWorkspaceId.value = ''
  status.value = 'canceled'
  currentMessage.value = t('admin.accounts.openaiLogin.flowLog.canceled')
  if (props.managed || props.retryDisabled) emit('settled', 'canceled', props.runKey)
}

function handleClose() {
  if (status.value === 'running' && !props.managed) {
    cancelRun()
  }
  emit('close')
}

function flowErrorMessage(error: any) {
  const upstreamMessage = error?.metadata && typeof error.metadata === 'object' && !Array.isArray(error.metadata)
    ? (error.metadata as Record<string, unknown>).upstream_message
    : undefined
  if (typeof upstreamMessage === 'string' && upstreamMessage.trim()) {
    return upstreamMessage.trim()
  }
  return error?.message || t('admin.accounts.openaiLogin.flowLog.error')
}

</script>
