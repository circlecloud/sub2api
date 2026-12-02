<template>
  <div class="space-y-4">
    <div class="rounded-lg border border-gray-200 bg-gray-50 p-4 dark:border-dark-600 dark:bg-dark-700">
      <div class="flex flex-wrap items-start justify-between gap-3">
        <div class="space-y-1">
          <div class="flex items-center gap-2">
            <Icon :name="statusIconName" size="sm" :class="statusIconClass" />
            <span class="text-sm font-semibold text-gray-900 dark:text-white">{{ statusLabel }}</span>
          </div>
          <p class="text-sm text-gray-600 dark:text-gray-300">
            {{ currentMessage || t('admin.accounts.openaiLogin.flowLog.currentPhase') }}
          </p>
        </div>
        <div class="text-right text-xs text-gray-500 dark:text-gray-400">
          <div>{{ t('admin.accounts.openaiLogin.flowLog.logCount', { count: logs.length }) }}</div>
          <div v-if="errorMessage" class="mt-1 text-red-600 dark:text-red-400">{{ errorMessage }}</div>
        </div>
      </div>
    </div>

    <div class="flex items-center justify-between gap-3">
      <h4 class="text-sm font-semibold text-gray-900 dark:text-white">
        {{ t('admin.accounts.openaiLogin.flowLog.logs') }}
      </h4>
      <button type="button" class="btn btn-secondary btn-sm" :disabled="logs.length === 0" @click="copyLogs">
        <Icon name="clipboard" size="sm" />
        {{ t('admin.accounts.openaiLogin.flowLog.copyLogs') }}
      </button>
    </div>

    <div v-if="logs.length === 0" class="rounded-lg border border-dashed border-gray-300 p-6 text-center text-sm text-gray-500 dark:border-dark-600 dark:text-gray-400">
      {{ t('admin.accounts.openaiLogin.flowLog.noLogs') }}
    </div>

    <div v-if="credentialsChallenge" class="rounded-lg border border-amber-200 p-4" data-testid="openai-credentials-required">
      <h4 class="mb-3 text-sm font-semibold">{{ t('admin.accounts.openaiLogin.passwordTotp.required') }}</h4>
      <OpenAILoginCredentialFields v-model="credentials" :presence="credentialsChallenge.credentials_status" :existing="existingAccount" :disabled="credentialsSubmitting" />
      <button type="button" class="btn btn-primary mt-3" :disabled="credentialsSubmitting || missingCredentials" @click="emit('submit-credentials', { ...credentials })">{{ t('admin.accounts.openaiLogin.passwordTotp.submit') }}</button>
      <p v-if="credentialsError" class="mt-2 text-sm text-red-600">{{ credentialsError }}</p>
    </div>

    <div v-if="showOTPInput" class="rounded-lg border border-amber-200 bg-amber-50 p-4 dark:border-amber-900/40 dark:bg-amber-900/10">
      <div class="mb-2 flex items-center gap-2">
        <Icon name="key" size="sm" class="text-amber-600 dark:text-amber-400" />
        <span class="text-sm font-semibold text-amber-800 dark:text-amber-200">{{ t(verificationType === 'totp' ? 'admin.accounts.openaiLogin.passwordTotp.totpTitle' : 'admin.accounts.openaiLogin.manualOtp.title') }}</span>
      </div>
      <p class="mb-3 text-sm text-amber-700 dark:text-amber-300">{{ t(verificationType === 'totp' ? 'admin.accounts.openaiLogin.passwordTotp.totpDescription' : 'admin.accounts.openaiLogin.manualOtp.description') }}</p>
      <div class="flex gap-2">
        <input
          v-model="otpCode"
          type="text"
          inputmode="numeric"
          autocomplete="one-time-code"
          class="input flex-1"
          :placeholder="t('admin.accounts.openaiLogin.manualOtp.placeholder')"
          :disabled="otpSubmitting"
          maxlength="10"
          @keyup.enter="submitOTPCode"
        />
        <button
          type="button"
          class="btn btn-primary"
          data-testid="openai-login-otp-submit"
          :disabled="!otpCode.trim() || otpSubmitting"
          @click="submitOTPCode"
        >
          {{ otpSubmitting ? t('admin.accounts.openaiLogin.manualOtp.submitting') : t('admin.accounts.openaiLogin.manualOtp.submit') }}
        </button>
      </div>
      <p v-if="otpError" class="mt-2 text-sm text-red-600 dark:text-red-400">{{ otpError }}</p>
    </div>

    <div v-if="showWorkspaceInput" class="rounded-lg border border-blue-200 bg-blue-50 p-4 dark:border-blue-900/40 dark:bg-blue-900/10">
      <div class="mb-2 flex items-center gap-2">
        <Icon name="users" size="sm" class="text-blue-600 dark:text-blue-400" />
        <span class="text-sm font-semibold text-blue-800 dark:text-blue-200">{{ t('admin.accounts.openaiLogin.workspace.title') }}</span>
      </div>
      <p class="mb-3 text-sm text-blue-700 dark:text-blue-300">{{ t('admin.accounts.openaiLogin.workspace.description') }}</p>
      <div class="space-y-2">
        <label
          v-for="(workspace, index) in workspaceOptions"
          :key="`${workspace.id}:${index}`"
          class="flex cursor-pointer items-center gap-2 rounded border border-blue-100 bg-white p-2 text-sm dark:border-blue-900/40 dark:bg-dark-800"
        >
          <input
            :checked="selectedWorkspaceId === workspace.id"
            type="radio"
            :value="workspace.id"
            :disabled="workspaceSubmitting"
            @change="emit('update:selectedWorkspaceId', workspace.id)"
          />
          <span class="flex-1 text-gray-900 dark:text-white">{{ workspaceLabel(workspace) }}</span>
          <span class="font-mono text-xs text-gray-500 dark:text-gray-400">{{ workspace.id }}</span>
        </label>
      </div>
      <div class="mt-3 flex flex-wrap items-center justify-end gap-3">
        <slot name="workspace-actions" />
        <button
          type="button"
          class="btn btn-primary btn-sm"
          data-testid="openai-login-workspace-submit"
          :disabled="!selectedWorkspaceId || workspaceSubmitting"
          @click="emit('submit-workspace')"
        >
          {{ workspaceSubmitting ? t('admin.accounts.openaiLogin.workspace.submitting') : t('admin.accounts.openaiLogin.workspace.submit') }}
        </button>
      </div>
      <p v-if="workspaceError" class="mt-2 text-sm text-red-600 dark:text-red-400">{{ workspaceError }}</p>
    </div>

    <div v-if="logs.length > 0" class="max-h-96 space-y-3 overflow-y-auto pr-1" data-testid="openai-login-flow-logs">
      <div
        v-for="(log, index) in logs"
        :key="index"
        class="rounded-lg border border-gray-200 bg-white p-3 text-sm dark:border-dark-600 dark:bg-dark-800"
        data-testid="openai-login-flow-log-item"
      >
        <div class="flex flex-wrap items-center gap-2 text-xs text-gray-500 dark:text-gray-400">
          <span v-if="log.at">{{ formatAt(log.at) }}</span>
          <span v-if="log.level" :class="levelClass(log.level)" class="rounded px-2 py-0.5 font-medium uppercase">{{ log.level }}</span>
          <span v-if="log.phase" class="rounded bg-blue-50 px-2 py-0.5 text-blue-700 dark:bg-blue-900/30 dark:text-blue-200">{{ log.phase }}</span>
          <span v-if="log.method" class="font-mono">{{ log.method }}</span>
          <span v-if="log.status !== undefined" class="font-mono">{{ t('admin.accounts.openaiLogin.flowLog.status') }}: {{ log.status }}</span>
        </div>
        <div class="mt-2 text-gray-900 dark:text-white">{{ displayLogMessage(log) }}</div>
        <div v-if="log.url" class="mt-1 break-all font-mono text-xs text-gray-500 dark:text-gray-400">{{ log.url }}</div>

        <div v-if="hasDetails(log)" class="mt-2 space-y-1">
          <details v-if="log.request !== undefined" class="text-xs">
            <summary class="cursor-pointer text-gray-600 dark:text-gray-300">{{ t('admin.accounts.openaiLogin.flowLog.request') }}</summary>
            <pre class="mt-1 overflow-auto rounded bg-gray-50 p-2 dark:bg-dark-700">{{ stringify(log.request) }}</pre>
          </details>
          <details v-if="log.response !== undefined" class="text-xs">
            <summary class="cursor-pointer text-gray-600 dark:text-gray-300">{{ t('admin.accounts.openaiLogin.flowLog.response') }}</summary>
            <pre class="mt-1 overflow-auto rounded bg-gray-50 p-2 dark:bg-dark-700">{{ stringify(log.response) }}</pre>
          </details>
          <details v-if="log.metadata !== undefined" class="text-xs">
            <summary class="cursor-pointer text-gray-600 dark:text-gray-300">{{ t('admin.accounts.openaiLogin.flowLog.metadata') }}</summary>
            <pre class="mt-1 overflow-auto rounded bg-gray-50 p-2 dark:bg-dark-700">{{ stringify(log.metadata) }}</pre>
          </details>
        </div>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import Icon from '@/components/icons/Icon.vue'
import OpenAILoginCredentialFields from '@/components/account/OpenAILoginCredentialFields.vue'
import type { OpenAILoginChallenge, OpenAILoginCredentials } from '@/composables/useOpenAILogin'
import { useClipboard } from '@/composables/useClipboard'
import type { OpenAILoginFlowLogEvent, OpenAIWorkspaceOption } from '@/composables/useOpenAILoginFlowStream'
import { codexOAuthProgressKey } from '@/utils/openaiLoginFlowProgress'

type FlowStatus = 'idle' | 'running' | 'success' | 'failed' | 'canceled'

const props = defineProps<{
  credentialsChallenge?: OpenAILoginChallenge | null
  credentialsEmail?: string
  credentialsSubmitting?: boolean
  credentialsError?: string
  existingAccount?: boolean
  totpMode?: 'auto' | 'manual'
  verificationType?: 'email_otp' | 'totp'
  interactionKey?: string
  status: FlowStatus
  statusLabel: string
  statusIcon: string
  statusIconClass: string
  currentMessage: string
  errorMessage: string
  logs: OpenAILoginFlowLogEvent[]
  showOTPInput: boolean
  otpSubmitting: boolean
  otpError: string
  showWorkspaceInput: boolean
  workspaceOptions: OpenAIWorkspaceOption[]
  selectedWorkspaceId: string
  workspaceSubmitting: boolean
  workspaceError: string
}>()

const emit = defineEmits<{
  'submit-credentials': [credentials: OpenAILoginCredentials]
  'submit-otp': [code: string]
  'update:selectedWorkspaceId': [workspaceId: string]
  'submit-workspace': []
}>()

const { t } = useI18n()
const { copyToClipboard } = useClipboard()
const otpCode = ref('')
const credentials = ref<OpenAILoginCredentials>({})
const missingCredentials = computed(() => props.credentialsEmail !== undefined &&
  props.credentialsChallenge?.required_fields?.some(field => field === 'password'
    ? !credentials.value.password
    : !credentials.value[field]?.trim()))
watch(() => [props.credentialsChallenge?.session_id, props.credentialsChallenge?.challenge_id, props.interactionKey], () => {
  credentials.value = { email: props.credentialsEmail, totp_mode: props.totpMode || 'auto' }
  otpCode.value = ''
}, { immediate: true })
watch(() => props.status, (status) => {
  if (status !== 'running') {
    credentials.value = { totp_mode: props.totpMode || 'auto' }
    otpCode.value = ''
  }
})
const statusIconName = computed(() => props.statusIcon as InstanceType<typeof Icon>['$props']['name'])

watch(
  () => props.showOTPInput,
  (visible) => {
    if (!visible) otpCode.value = ''
  }
)

function submitOTPCode() {
  const code = otpCode.value.trim()
  if (!code || props.otpSubmitting) return
  emit('submit-otp', code)
  otpCode.value = ''
}

function workspaceLabel(workspace: OpenAIWorkspaceOption) {
  const name = workspace.name?.trim() || workspace.profile_picture_alt_text?.trim()
  if (workspace.kind === 'personal') {
    const personalLabel = t('admin.accounts.openaiLogin.workspace.personalAccount')
    return name ? `${name} (${personalLabel})` : personalLabel
  }
  return name || workspace.display_name?.trim() || workspace.email?.trim() || workspace.id
}

function formatAt(value: string) {
  const date = new Date(value)
  return Number.isNaN(date.getTime()) ? value : date.toLocaleString()
}

function levelClass(level: string) {
  const normalized = level.toLowerCase()
  if (normalized === 'error') return 'bg-red-50 text-red-700 dark:bg-red-900/30 dark:text-red-200'
  if (normalized === 'warn' || normalized === 'warning') return 'bg-yellow-50 text-yellow-700 dark:bg-yellow-900/30 dark:text-yellow-200'
  return 'bg-gray-100 text-gray-700 dark:bg-dark-700 dark:text-gray-200'
}

function hasDetails(log: OpenAILoginFlowLogEvent) {
  return log.request !== undefined || log.response !== undefined || log.metadata !== undefined
}

function displayLogMessage(log: OpenAILoginFlowLogEvent) {
  const progressKey = codexOAuthProgressKey(log)
  if (progressKey) return t(progressKey)
  const method = typeof log.method === 'string' ? log.method.trim().toUpperCase() : ''
  const path = typeof log.url === 'string' ? extractURLPath(log.url) : ''
  if (method && path) {
    if (log.status !== undefined) return `${method} ${path} -> ${log.status}`
    return `${method} ${path}`
  }
  return log.message || '-'
}

function extractURLPath(rawUrl: string) {
  const value = rawUrl.trim()
  if (!value) return ''
  try {
    const parsed = new URL(value)
    return parsed.pathname || '/'
  } catch {
    const withoutHash = value.split('#')[0] || value
    const withoutQuery = withoutHash.split('?')[0] || withoutHash
    const matchedPath = withoutQuery.match(/^https?:\/\/[^/]+(\/.*)$/i)
    if (matchedPath?.[1]) return matchedPath[1]
    return withoutQuery
  }
}

function stringify(value: unknown) {
  try {
    return JSON.stringify(value, null, 2)
  } catch {
    return String(value)
  }
}

async function copyLogs() {
  const jsonl = props.logs.map((log) => JSON.stringify(log)).join('\n')
  await copyToClipboard(jsonl, t('admin.accounts.openaiLogin.flowLog.copySuccess'))
}
</script>
