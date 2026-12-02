<template>
  <BaseDialog
    :show="show"
    :title="t(state?.mode === 'create' ? 'admin.accounts.openaiLogin.batchCreate.authorizationTitle' : 'admin.accounts.bulkReauth.authorizationTitle')"
    width="wide"
    @close="emit('close')"
  >
    <OpenAILoginFlowPanel
      v-if="show && state"
      :status="panelStatus"
      :status-label="statusLabel"
      :status-icon="statusIcon"
      :status-icon-class="statusIconClass"
      :current-message="currentMessage"
      error-message=""
      :key="taskKey"
      :logs="state.logs"
      :credentials-challenge="state.credentialsChallenge"
      :credentials-submitting="state.credentialsSubmitting"
      :credentials-error="state.credentialsError"
      :existing-account="state.mode !== 'create'"
      :verification-type="state.otpChallenge?.verification_type"
      :interaction-key="state.otpChallenge?.challenge_id"
      @submit-credentials="submitCredentials"
      :show-o-t-p-input="Boolean(state.otpSessionId)"
      :otp-submitting="Boolean(state.otpSubmitting)"
      :otp-error="state.otpError ?? ''"
      :show-workspace-input="Boolean(state.workspaceSessionId && state.workspaces?.length)"
      :workspace-options="state.workspaces ?? []"
      :selected-workspace-id="selectedWorkspaceId"
      :workspace-submitting="Boolean(state.workspaceSubmitting)"
      :workspace-error="state.workspaceError ?? ''"
      @submit-otp="submitOTP"
      @update:selected-workspace-id="selectedWorkspaceId = $event"
      @submit-workspace="submitWorkspace"
    >
      <template v-if="canReuseWorkspace" #workspace-actions>
        <label class="flex cursor-pointer items-center gap-2 text-sm text-gray-900 dark:text-white">
          <input v-model="reuseWorkspaceForBatch" type="checkbox" :disabled="state.workspaceSubmitting" data-testid="openai-login-workspace-reuse" />
          {{ t('admin.accounts.openaiLogin.workspace.reuseForBatch') }}
        </label>
      </template>
    </OpenAILoginFlowPanel>
    <template v-if="state && ['queued', 'running', 'needs_action'].includes(state.status)" #footer>
      <div class="flex justify-end">
        <button type="button" class="btn btn-secondary" data-testid="openai-login-cancel-task" @click="cancelTask">
          {{ t('admin.accounts.openaiLogin.flowLog.cancel') }}
        </button>
      </div>
    </template>
  </BaseDialog>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import BaseDialog from '@/components/common/BaseDialog.vue'
import OpenAILoginFlowPanel from '@/components/admin/account/OpenAILoginFlowPanel.vue'
import type { OpenAILoginCredentials } from '@/composables/useOpenAILogin'
import { codexOAuthProgressKey } from '@/utils/openaiLoginFlowProgress'
import { resolveOpenAIWorkspaceSelection } from '@/utils/openaiWorkspace'
import type { AccountBulkLoginTaskKey, AccountBulkReauthFlowState } from '@/views/admin/accounts/useAccountBulkOperations'

const props = defineProps<{
  show: boolean
  state: AccountBulkReauthFlowState | null
}>()

const emit = defineEmits<{
  close: []
  cancel: [taskKey: AccountBulkLoginTaskKey]
  'submit-credentials': [taskKey: AccountBulkLoginTaskKey, credentials: OpenAILoginCredentials]
  'submit-otp': [taskKey: AccountBulkLoginTaskKey, code: string]
  'submit-workspace': [taskKey: AccountBulkLoginTaskKey, workspaceId: string, reuseForBatch?: boolean]
}>()

const { t } = useI18n()
const selectedWorkspaceId = ref('')
const reuseWorkspaceForBatch = ref(false)
const taskKey = computed(() => props.state?.taskKey ?? props.state?.accountId)
const canReuseWorkspace = computed(() => props.state?.mode === 'create'
  && !!resolveOpenAIWorkspaceSelection(props.state.workspaces ?? [], selectedWorkspaceId.value))
watch(canReuseWorkspace, (canReuse) => { if (!canReuse) reuseWorkspaceForBatch.value = false })

const statusLabel = computed(() => {
  const status = props.state?.status
  if (status === 'running') return t(props.state?.mode === 'create' ? 'admin.accounts.openaiLogin.batchCreate.running' : 'admin.accounts.bulkReauth.running')
  if (status === 'success') return t('admin.accounts.bulkActions.detailsSuccess')
  if (status === 'error') return t('admin.accounts.bulkActions.detailsError')
  if (status === 'unknown') return t('admin.accounts.openaiLogin.batchCreate.unknown')
  if (status === 'skipped') return t('admin.accounts.bulkReauth.skipped')
  if (status === 'needs_action') return t('admin.accounts.bulkReauth.needsAction')
  return ''
})

const currentMessage = computed(() => {
  if (!props.state) return ''
  const latestEvent = props.state.logs[props.state.logs.length - 1]
  const progressKey = props.state.status === 'running' && latestEvent ? codexOAuthProgressKey(latestEvent) : undefined
  const message = progressKey ? t(progressKey) : props.state.status === 'needs_action'
    ? t('admin.accounts.bulkReauth.needsActionHint')
    : props.state.status === 'unknown'
      ? t('admin.accounts.openaiLogin.batchCreate.unknownHint')
      : statusLabel.value
  return props.state.accountName ? `${props.state.accountName} · ${message}` : message
})

const panelStatus = computed(() => {
  const status = props.state?.status
  if (status === 'error') return 'failed'
  if (status === 'success') return 'success'
  if (status === 'skipped' || status === 'unknown') return 'canceled'
  return 'running'
})

const statusIcon = computed(() => {
  const status = props.state?.status
  if (status === 'success') return 'checkCircle'
  if (status === 'error') return 'xCircle'
  if (status === 'skipped') return 'x'
  if (status === 'needs_action' || status === 'unknown') return 'key'
  return 'refresh'
})

const statusIconClass = computed(() => {
  const status = props.state?.status
  if (status === 'running') return 'animate-spin text-blue-500'
  if (status === 'success') return 'text-green-500'
  if (status === 'error') return 'text-red-500'
  if (status === 'skipped') return 'text-gray-500'
  if (status === 'needs_action' || status === 'unknown') return 'text-amber-500'
  return 'text-gray-500'
})

watch(
  () => [props.show, taskKey.value, props.state?.workspaceSessionId, props.state?.workspaceChallenge?.challenge_id, props.state?.defaultWorkspaceId] as const,
  ([visible]) => {
    reuseWorkspaceForBatch.value = false
    selectedWorkspaceId.value = visible && props.state
      ? props.state.defaultWorkspaceId || props.state.workspaces?.[0]?.id || ''
      : ''
  },
  { immediate: true }
)

const cancelTask = () => {
  if (taskKey.value != null) emit('cancel', taskKey.value)
}

const submitCredentials = (credentials: OpenAILoginCredentials) => {
  if (taskKey.value == null) return
  emit('submit-credentials', taskKey.value, credentials)
}

const submitOTP = (code: string) => {
  const trimmed = code.trim()
  if (taskKey.value == null || !trimmed) return
  emit('submit-otp', taskKey.value, trimmed)
}

const submitWorkspace = () => {
  if (taskKey.value == null || !selectedWorkspaceId.value) return
  if (canReuseWorkspace.value && reuseWorkspaceForBatch.value) {
    emit('submit-workspace', taskKey.value, selectedWorkspaceId.value, true)
  } else {
    emit('submit-workspace', taskKey.value, selectedWorkspaceId.value)
  }
}
</script>
