import { computed, getCurrentScope, onScopeDispose, ref, toRaw, watch, type ComputedRef, type Ref } from 'vue'
import {
  buildOpenAILoginCreatePayload,
  useOpenAILogin,
  type OpenAILoginBatchRow,
  type OpenAILoginChallenge,
  type OpenAILoginCreateSettings,
  type OpenAILoginCredentials,
  type OpenAILoginMethod
} from '@/composables/useOpenAILogin'
import { useI18n } from 'vue-i18n'
import { adminAPI } from '@/api/admin'
import { apiClient } from '@/api/client'
import type { BulkAccountFilters, BulkAccountTargetRef } from '@/api/admin/accounts'
import { isAccountIdentityReliable, type AccountEditCapabilities } from '@/utils/accountEditCapabilities'
import {
  runOpenAILoginFlowStream,
  type OpenAILoginFlowLogEvent,
  type OpenAIWorkspaceOption
} from '@/composables/useOpenAILoginFlowStream'
import { extractApiErrorMessage } from '@/utils/apiError'
import { codexOAuthProgressKey } from '@/utils/openaiLoginFlowProgress'
import { isOpenAIWebAccount } from '@/utils/openaiWebAccount'
import { canManageSIWCAuthorization, canUseAccountInference, isOpenAISiwcAccount, isOpenAISiwcShadow, isUnboundSIWCAccount, siwcAuthorizationStatus, siwcInferenceHintKey } from '@/utils/openaiSiwc'
import { matchOpenAIWorkspaceSelection, resolveOpenAIWorkspaceSelection, type OpenAIWorkspaceSelection } from '@/utils/openaiWorkspace'
import { useAppStore } from '@/stores/app'
import type { Account, AccountPlatform, AccountType } from '@/types'

export type AccountBulkEditTarget =
  | {
      mode: 'selected'
      accountIds: number[]
      selectedPlatforms: AccountPlatform[]
      selectedTypes: AccountType[]
    }
  | {
      mode: 'filtered'
      filters: BulkAccountFilters
      previewCount: number
      capabilities?: AccountEditCapabilities
      selectedPlatforms: AccountPlatform[]
      selectedTypes: AccountType[]
    }

export type AccountBatchTestScope = 'selected' | 'filtered'
export type AccountBulkOperationOptionsKind = 'refreshTokens' | 'refreshUsage' | 'setPrivacy'
export type AccountBulkOperationOptionsScope = 'selected' | 'filtered'

export interface AccountBulkOperationOptionsTarget {
  kind: AccountBulkOperationOptionsKind
  accountIds: number[]
  scope: AccountBulkOperationOptionsScope
  scopeLabel: string
  targetCount: number
}

export interface AccountBulkOperationOptionsView {
  title: string
  scopeLabel: string
  actionLabel: string
  targetCount: number
  defaultConcurrency: number
  maxConcurrency: number
}

export type AccountBulkLoginTaskKey = number | string

export interface AccountBulkOperationLogItem {
  taskKey?: AccountBulkLoginTaskKey
  accountId?: number
  mode?: 'reauth' | 'create'
  status: 'running' | 'success' | 'error' | 'skipped' | 'needs_action' | 'unknown'
  message: string
  accountName?: string
  actionAvailable?: boolean
  detailAvailable?: boolean
  currentStep?: string
  requestUrl?: string
}

export interface AccountBulkOperationProgressItem {
  id: string
  label: string
  status: 'running' | 'success' | 'error' | 'needs_action' | 'unknown'
  processed?: number
  total?: number
  success?: number
  failed?: number
  unknown?: number
  skipped?: number
  needsAction?: number
  message?: string
  logs?: AccountBulkOperationLogItem[]
}

export interface AccountBulkReauthTarget {
  mode?: 'reauth' | 'create'
  createSettings?: OpenAILoginCreateSettings
  scope: 'selected' | 'filtered'
  accountIds: number[]
  scopeLabel: string
  targetCount: number
}

export interface AccountBulkReauthOptionsView extends AccountBulkReauthTarget {
  mode: 'reauth' | 'create'
  defaultConcurrency: number
  maxConcurrency: number
}

export interface AccountBulkReauthConfirmOptions {
  mode?: 'reauth' | 'create'
  rows?: OpenAILoginBatchRow[]
  loginMethod?: OpenAILoginMethod
  mailProviderId: number | null
  oauthProxyId: number | null
  concurrency: number
}

export interface AccountBulkReauthFlowState {
  taskKey?: AccountBulkLoginTaskKey
  accountId?: number
  mode?: 'reauth' | 'create'
  accountName: string
  logs: OpenAILoginFlowLogEvent[]
  status: 'queued' | 'running' | 'needs_action' | 'success' | 'error' | 'skipped' | 'unknown'
  needsActionReason?: 'otp_required' | 'credentials_required' | 'workspace_required' | 'unknown'
  workspaceChallenge?: OpenAILoginChallenge
  otpChallenge?: OpenAILoginChallenge
  credentialsChallenge?: OpenAILoginChallenge
  credentialsResolver?: () => void
  credentialsSubmitting?: boolean
  credentialsError?: string
  otpSessionId?: string
  workspaceSessionId?: string
  workspaces?: OpenAIWorkspaceOption[]
  defaultWorkspaceId?: string
  otpResolver?: () => void
  workspaceResolver?: () => void
  otpSubmitting?: boolean
  otpError?: string
  workspaceSubmitting?: boolean
  workspaceError?: string
}

export interface AccountBulkOperationRetryState {
  operationId: string | null
  count: number
  canRetry: boolean
  needsCredentials: boolean
  retrying: boolean
}

type BulkOperationRetryInput = {
  operationId: 'refresh-token' | 'refresh-usage-window' | 'set-privacy'
  kind: AccountBulkOperationOptionsKind
  concurrency: number
  accountIds: number[]
} | {
  operationId: 'bulk-reauth' | 'bulk-create'
  kind: 'login'
  concurrency: number
  target: AccountBulkReauthTarget
  loginOptions: Pick<AccountBulkReauthConfirmOptions, 'loginMethod' | 'mailProviderId' | 'oauthProxyId' | 'concurrency'>
  targets: Array<{ taskKey: AccountBulkLoginTaskKey; accountId?: number; email?: string; line?: number; mailboxId?: number }>
}

type BulkOperationRetryContext = BulkOperationRetryInput & {
  generation: number
  cancelledKeys: Set<AccountBulkLoginTaskKey>
  retrying: boolean
}

interface BulkLoginTask {
  taskKey: AccountBulkLoginTaskKey
  mode: 'reauth' | 'create'
  accountId?: number
  accountName: string
  account?: Account
  credentials?: OpenAILoginCredentials
  sourceLine?: number
  mailboxId?: number
  retryEmail?: string
  payload?: Record<string, unknown>
  cancelled?: boolean
  secrets: Set<string>
}

interface BulkWorkspaceInteraction {
  waiting: Promise<void>
  valid: boolean
  succeeded: boolean
}

interface BatchTestSummary {
  total: number
  success: number
  failed: number
}

type MaybeReadonlyRef<T> = Ref<T> | ComputedRef<T>

export type AccountShadowKind = 'spark' | 'excel'
export type AccountShadowMetadata = Pick<Account, 'id' | 'platform' | 'type'> &
  Partial<Pick<Account, 'name' | 'credentials' | 'parent_account_id' | 'upstream_protocol' | 'quota_dimension'>>

export interface UseAccountBulkOperationsOptions {
  selectedIds: MaybeReadonlyRef<number[]>
  selectedPlatforms: MaybeReadonlyRef<AccountPlatform[]>
  selectedTypes: MaybeReadonlyRef<AccountType[]>
  buildFilters: () => BulkAccountFilters
  clearSelection: () => void
  reload: () => Promise<void> | void
  onAccountUpdated?: (account: Account) => void
  onBulkAccountUpdated?: (account: Account) => void | Promise<void>
  onUsageRefreshed?: () => void
  getLoadedAccount?: (accountId: number) => Account | undefined
  getSelectedAccountMetadata?: (accountId: number) => AccountShadowMetadata | undefined
  onIdentityResolved?: (items: BulkAccountTargetRef[]) => void
  isExternalOperationRunning?: () => boolean
}

const DEFAULT_BULK_OPERATION_CONCURRENCY = 5
const MAX_BULK_OPERATION_CONCURRENCY = 50

const uniquePositiveIds = (ids: number[]) => {
  return [...new Set(ids.filter((id) => Number.isFinite(id) && id > 0))]
}

const clampBulkOperationConcurrency = (value: number, fallback = DEFAULT_BULK_OPERATION_CONCURRENCY) => {
  const numeric = Number(value)
  const candidate = Number.isFinite(numeric) ? Math.trunc(numeric) : fallback
  return Math.max(1, Math.min(MAX_BULK_OPERATION_CONCURRENCY, candidate))
}

export function useAccountBulkOperations(options: UseAccountBulkOperationsOptions) {
  const { t } = useI18n()
  const appStore = useAppStore()

  const showBulkEdit = ref(false)
  const bulkEditTarget = ref<AccountBulkEditTarget | null>(null)
  const showBatchTest = ref(false)
  const batchTestAccountIds = ref<number[]>([])
  const batchTestScope = ref<AccountBatchTestScope>('selected')
  const batchTestingAccounts = ref(false)
  const showOperationOptions = ref(false)
  const operationOptionsTarget = ref<AccountBulkOperationOptionsTarget | null>(null)
  const resolvingFilteredTargets = ref(false)
  const refreshingTokens = ref(false)
  const refreshingUsageWindows = ref(false)
  const settingPrivacy = ref(false)
  const updatingFilteredScheduling = ref(false)
  const login = useOpenAILogin()
  const bulkControllers = new Map<AccountBulkLoginTaskKey, AbortController>()
  const bulkSessions = new Map<AccountBulkLoginTaskKey, Set<string>>()
  const bulkLoginTasks = new Map<AccountBulkLoginTaskKey, BulkLoginTask>()
  let bulkCanceled = false
  let bulkLoginBatch = 0
  let bulkWorkspacePreference: { batch: number; revision: number; selection: OpenAIWorkspaceSelection } | null = null
  let bulkWorkspacePreferenceRevision = 0
  let bulkWorkspaceAutoRun: { batch: number } | null = null
  const bulkWorkspaceWaits = new Map<BulkLoginTask, Map<string, BulkWorkspaceInteraction>>()
  const bulkWorkspaceAutoAttempts = new Map<BulkLoginTask, Map<string, Set<number>>>()
  let scopeDisposed = false

  const resetBulkWorkspacePreference = () => {
    bulkWorkspacePreference = null
    bulkWorkspaceAutoRun = null
    bulkWorkspaceWaits.clear()
    bulkWorkspaceAutoAttempts.clear()
  }
  const bulkReauthorizing = ref(false)
  const showBulkReauthOptions = ref(false)
  const bulkReauthTarget = ref<AccountBulkReauthTarget | null>(null)
  const bulkReauthFlowStates = ref<AccountBulkReauthFlowState[]>([])
  const bulkReauthAuthorizationAccountId = ref<AccountBulkLoginTaskKey | null>(null)
  const progressItems = ref<AccountBulkOperationProgressItem[]>([])
  const dismissedProgressItemIds = ref(new Set<string>())
  const operationRetryContext = ref<BulkOperationRetryContext | null>(null)
  let progressGeneration = 0
  const progressGenerations = new WeakMap<AccountBulkOperationProgressItem, number>()
  watch(progressItems, (items) => {
    const context = operationRetryContext.value
    const item = items[0]
    if (context && (!item || item.id !== context.operationId || progressGenerations.get(toRaw(item)) !== context.generation)) {
      operationRetryContext.value = null
    }
  }, { flush: 'sync' })

  const shadowCreationTarget = ref<{ kind: AccountShadowKind; accounts: AccountShadowMetadata[] } | null>(null)
  const creatingShadows = ref(false)

  const isBulkOperationRunning = computed(
    () => !!shadowCreationTarget.value || creatingShadows.value || resolvingFilteredTargets.value || refreshingTokens.value || refreshingUsageWindows.value || settingPrivacy.value || updatingFilteredScheduling.value || batchTestingAccounts.value || bulkReauthorizing.value
  )

  const visibleProgressItems = computed(() =>
    progressItems.value.filter(item => !dismissedProgressItemIds.value.has(item.id))
  )

  const cancelableLoginProgressItem = computed(() => {
    const item = progressItems.value[0]
    if (!item || (item.id !== 'bulk-create' && item.id !== 'bulk-reauth') || !bulkReauthorizing.value) return null
    const states = bulkReauthFlowStates.value
    const pending = states.length === 0
      ? item.status === 'running' || item.status === 'needs_action'
      : states.some(({ status }) => status === 'queued' || status === 'running' || status === 'needs_action')
    return pending ? item : null
  })

  const getRetryableProgressLogs = (): AccountBulkOperationLogItem[] => {
    const context = operationRetryContext.value
    const item = progressItems.value[0]
    if (!context || !item || scopeDisposed || context.generation !== progressGeneration
      || progressGenerations.get(toRaw(item)) !== context.generation || item.id !== context.operationId
      || dismissedProgressItemIds.value.has(item.id)) return []
    const allowed = new Set<AccountBulkLoginTaskKey>(context.kind === 'login'
      ? context.targets.map((target) => target.taskKey)
      : context.accountIds)
    const seen = new Set<AccountBulkLoginTaskKey>()
    return (item.logs ?? []).filter((log) => {
      const key = log.taskKey ?? log.accountId
      const retryableUnknown = context.operationId === 'bulk-create' && log.status === 'unknown'
      if (log.status !== 'error' && !retryableUnknown) return false
      if (key === undefined || !allowed.has(key) || (context.cancelledKeys.has(key) && !retryableUnknown) || seen.has(key)) return false
      seen.add(key)
      return true
    })
  }

  const bulkOperationRetryState = computed<AccountBulkOperationRetryState>(() => {
    const context = operationRetryContext.value
    const item = progressItems.value[0]
    const valid = !!context && !!item && !scopeDisposed && context.generation === progressGeneration
      && progressGenerations.get(toRaw(item)) === context.generation && item.id === context.operationId
      && !dismissedProgressItemIds.value.has(item.id)
    const count = valid ? getRetryableProgressLogs().length : 0
    const retrying = valid && context?.retrying === true
    const canRetry = valid && count > 0 && !retrying && !isBulkOperationRunning.value && !options.isExternalOperationRunning?.()
    return {
      operationId: valid ? context!.operationId : null,
      count,
      canRetry,
      needsCredentials: canRetry && context?.kind === 'login' && context.operationId === 'bulk-create'
        && context.loginOptions.loginMethod !== 'email_otp',
      retrying
    }
  })

  const getRequestErrorMessage = (error: unknown, fallback: string) => extractApiErrorMessage(error, fallback)

  const reloadAfterBulkOperation = async () => {
    try {
      await options.reload()
    } catch (error) {
      console.error('Failed to reload accounts after bulk operation:', error)
      appStore.showError(t('admin.accounts.bulkActions.reloadFailed'))
    }
  }

  const notifyBulkAccountUpdated = async (account: Account) => {
    const handler = options.onBulkAccountUpdated ?? options.onAccountUpdated
    await handler?.(account)
  }

  const syncBulkAccountAfterSuccess = async (loadAccount: () => Account | Promise<Account>, isCurrent?: () => boolean) => {
    try {
      const account = await loadAccount()
      if (isCurrent?.() !== false) await notifyBulkAccountUpdated(account)
    } catch {
      // A local synchronization error must not turn confirmed remote success
      // into a retryable operation. The runner refreshes the list afterwards.
      if (!scopeDisposed && isCurrent?.() !== false) appStore.showError(t('admin.accounts.bulkActions.syncAfterSuccessFailed'))
    }
  }

  const getOperationActionLabel = (kind: AccountBulkOperationOptionsKind) => {
    switch (kind) {
      case 'refreshTokens':
        return t('admin.accounts.bulkActions.refreshToken')
      case 'refreshUsage':
        return t('admin.accounts.bulkActions.refreshUsageWindow')
      case 'setPrivacy':
        return t('admin.accounts.bulkActions.setPrivacy')
      default:
        return t('admin.accounts.bulkActions.menu')
    }
  }

  const operationOptionsView = computed<AccountBulkOperationOptionsView | null>(() => {
    const target = operationOptionsTarget.value
    if (!target) return null
    const actionLabel = getOperationActionLabel(target.kind)
    return {
      title: t('admin.accounts.bulkActions.operationOptionsTitle', { action: actionLabel }),
      scopeLabel: target.scopeLabel,
      actionLabel,
      targetCount: target.targetCount,
      defaultConcurrency: DEFAULT_BULK_OPERATION_CONCURRENCY,
      maxConcurrency: MAX_BULK_OPERATION_CONCURRENCY
    }
  })

  const bulkReauthOptionsView = computed<AccountBulkReauthOptionsView | null>(() => {
    const target = bulkReauthTarget.value
    if (!target) return null
    return {
      ...target,
      mode: target.mode ?? 'reauth',
      defaultConcurrency: DEFAULT_BULK_OPERATION_CONCURRENCY,
      maxConcurrency: MAX_BULK_OPERATION_CONCURRENCY
    }
  })

  const bulkReauthAuthorizationState = computed(() => {
    const accountId = bulkReauthAuthorizationAccountId.value
    if (!accountId) return null
    return bulkReauthFlowStates.value.find((state) => (state.taskKey ?? state.accountId) === accountId) ?? null
  })

  const replaceSingleProgress = (item: AccountBulkOperationProgressItem, generation?: number) => {
    if (generation !== undefined) progressGenerations.set(toRaw(item), generation)
    progressItems.value = [item]
  }

  const setSingleProgress = (item: AccountBulkOperationProgressItem, retry?: BulkOperationRetryInput, retrying = false) => {
    const generation = ++progressGeneration
    operationRetryContext.value = null
    dismissedProgressItemIds.value = new Set()
    replaceSingleProgress(item, generation)
    if (retry && !scopeDisposed) operationRetryContext.value = {
      ...retry, generation, cancelledKeys: new Set(), retrying
    }
    return generation
  }

  const finishRetryRound = (generation: number) => {
    if (operationRetryContext.value?.generation === generation) operationRetryContext.value.retrying = false
  }

  const dismissProgressItem = (item: AccountBulkOperationProgressItem): boolean => {
    const current = progressItems.value[0]
    const generation = progressGenerations.get(toRaw(item))
    if (!current || generation === undefined || generation !== progressGenerations.get(toRaw(current))) return false

    const { id } = current
    dismissedProgressItemIds.value = new Set([...dismissedProgressItemIds.value, id])
    if (operationRetryContext.value?.operationId === id) operationRetryContext.value = null
    if ((id === 'bulk-create' || id === 'bulk-reauth') && bulkReauthorizing.value) {
      if (cancelableLoginProgressItem.value === current) cancelBulkReauth()
      else {
        resetBulkWorkspacePreference()
        bulkReauthAuthorizationAccountId.value = null
      }
      // The runner starts its own refresh once it publishes the final summary.
      const needsReload = (current.status === 'running' || current.status === 'needs_action')
        && bulkReauthFlowStates.value.some(({ status }) => status === 'success' || status === 'unknown')
      // Retire the batch before releasing the page so late callbacks cannot touch the next operation.
      ++bulkLoginBatch
      bulkControllers.clear()
      bulkSessions.clear()
      bulkReauthorizing.value = false
      if (needsReload) void reloadAfterBulkOperation()
    }
    return true
  }

  const dismissAllProgressItems = () => {
    dismissedProgressItemIds.value = new Set(progressItems.value.map(item => item.id))
    operationRetryContext.value = null
  }

  const patchSingleProgress = (patch: Partial<AccountBulkOperationProgressItem>) => {
    const current = progressItems.value[0]
    if (!current) return
    replaceSingleProgress({ ...current, ...patch }, progressGenerations.get(toRaw(current)))
  }

  const appendProgressLog = (log: AccountBulkOperationLogItem) => {
    const current = progressItems.value[0]
    if (!current) return
    replaceSingleProgress({ ...current, logs: [...(current.logs ?? []), log] }, progressGenerations.get(toRaw(current)))
  }

  const upsertProgressLog = (log: AccountBulkOperationLogItem) => {
    const current = progressItems.value[0]
    if (!current) return
    const logs = [...(current.logs ?? [])]
    const index = logs.findIndex((item) => (item.taskKey ?? item.accountId) === (log.taskKey ?? log.accountId))
    if (index >= 0) {
      logs[index] = { ...logs[index], ...log }
    } else {
      logs.push(log)
    }
    replaceSingleProgress({ ...current, logs }, progressGenerations.get(toRaw(current)))
  }

  const updateBulkReauthFlowState = (taskKey: AccountBulkLoginTaskKey, patch: Partial<AccountBulkReauthFlowState>) => {
    const index = bulkReauthFlowStates.value.findIndex((state) => (state.taskKey ?? state.accountId) === taskKey)
    if (index === -1) return
    const next = [...bulkReauthFlowStates.value]
    next[index] = { ...next[index], ...patch }
    bulkReauthFlowStates.value = next
  }

  const formatRequestUrlForDisplay = (url: string): string => {
    try {
      const parsed = new URL(url)
      return `${parsed.host}${parsed.pathname}`
    } catch {
      return url.split(/[?#]/)[0]
    }
  }

  const bulkLoginSensitiveKeyPattern = /password|passwd|secret|api[_ -]?key|token|authorization|cookie|(?:^|_)(?:code|otp|totp)(?:$|_)|security.*(?:digest|summary)/i

  // Redact before retaining anything exposed by the details/copy UI. Values are
  // also matched after decoding, since upstream errors may echo URL-encoded input.
  const sanitizeBulkLoginValue = (task: BulkLoginTask, value: unknown): unknown => {
    if (typeof value === 'string') {
      let safe = value
      const redact = (text: string) => {
        for (const secret of [...task.secrets].sort((left, right) => right.length - left.length)) text = text.split(secret).join('[REDACTED]')
        return text
      }
      safe = redact(safe)
      for (let depth = 0; depth < 3; depth++) {
        try {
          const decoded = decodeURIComponent(safe.replace(/\+/g, ' '))
          if (decoded === safe) break
          safe = redact(decoded)
        } catch { break }
      }
      try {
        const parsed: unknown = JSON.parse(safe)
        if (parsed && typeof parsed === 'object') return JSON.stringify(sanitizeBulkLoginValue(task, parsed))
      } catch { /* Plain text is retained only after value redaction. */ }
      return safe
    }
    if (Array.isArray(value)) return value.map((item) => sanitizeBulkLoginValue(task, item))
    if (value && typeof value === 'object') {
      return Object.fromEntries(Object.entries(value).map(([key, entry]) => [
        String(sanitizeBulkLoginValue(task, key)),
        bulkLoginSensitiveKeyPattern.test(key) && typeof entry !== 'boolean'
          ? '[REDACTED]'
          : key === 'url' && typeof entry === 'string'
            ? formatRequestUrlForDisplay(String(sanitizeBulkLoginValue(task, entry)))
            : sanitizeBulkLoginValue(task, entry)
      ]))
    }
    if (typeof value === 'number' && task.secrets.has(String(value))) return '[REDACTED]'
    return value
  }

  const sanitizeBulkLoginErrorMessage = (task: BulkLoginTask, message: string, fallback: string, reason?: unknown): string => {
    const safeMessage = String(sanitizeBulkLoginValue(task, message))
    const hasSensitiveField = [...safeMessage.matchAll(/([\w.-]+(?:[ \t]+key)?)["']?\s*[:=]\s*(?!\s*["']?\[REDACTED\])(?=\S)/gi)]
      .some(([, key]) => key !== reason && bulkLoginSensitiveKeyPattern.test(key))
    const hasCredentialText = /\bbearer\s+\S+|\bcookie\s+\S+=|\b[a-z][a-z\d+.-]*:\/\/[^\r\n@]*@/i.test(safeMessage)
    return hasSensitiveField || hasCredentialText ? fallback : safeMessage || fallback
  }

  const sanitizeBulkLoginMessage = (taskKey: AccountBulkLoginTaskKey, message: string): string => {
    const task = bulkLoginTasks.get(taskKey)
    return task ? String(sanitizeBulkLoginValue(task, message)) : message
  }

  const bulkTotpSecretVariants = (secret?: string): string[] => {
    if (!secret) return []
    const compact = secret.replace(/\s/g, '')
    return [secret, compact, compact.toLowerCase(), compact.toUpperCase()]
  }

  const rememberBulkLoginSecrets = (taskKey: AccountBulkLoginTaskKey, values: Array<string | undefined>) => {
    const task = bulkLoginTasks.get(taskKey)
    if (!task) return
    for (const value of values) {
      if (!value) continue
      task.secrets.add(value)
      try {
        task.secrets.add(encodeURIComponent(value))
        task.secrets.add(encodeURIComponent(encodeURIComponent(value)))
      } catch { /* Keep literal redaction for malformed Unicode input. */ }
      task.secrets.add(JSON.stringify(value).slice(1, -1))
      if (value.trim()) task.secrets.add(value.trim())
    }
    const state = getBulkReauthFlowState(taskKey)
    if (state) updateBulkReauthFlowState(taskKey, {
      accountName: String(sanitizeBulkLoginValue(task, state.accountName)),
      logs: state.logs.map((event) => sanitizeBulkLoginValue(task, event) as OpenAILoginFlowLogEvent)
    })
    const current = progressItems.value[0]
    if (current?.logs) patchSingleProgress({
      logs: current.logs.map((log) => (log.taskKey ?? log.accountId) === taskKey
        ? {
            ...log,
            accountName: log.accountName === undefined ? undefined : String(sanitizeBulkLoginValue(task, log.accountName)),
            message: String(sanitizeBulkLoginValue(task, log.message)),
            currentStep: log.currentStep === undefined ? undefined : String(sanitizeBulkLoginValue(task, log.currentStep)),
            requestUrl: log.requestUrl === undefined ? undefined : String(sanitizeBulkLoginValue(task, log.requestUrl))
          }
        : log)
    })
  }

  const appendBulkReauthFlowLog = (taskKey: AccountBulkLoginTaskKey, event: OpenAILoginFlowLogEvent) => {
    const state = getBulkReauthFlowState(taskKey)
    const task = bulkLoginTasks.get(taskKey)
    if (!state || !task) return
    const safeEvent = sanitizeBulkLoginValue(task, event) as OpenAILoginFlowLogEvent
    if ((safeEvent.type === 'error' || safeEvent.level === 'error') && typeof safeEvent.message === 'string') {
      safeEvent.message = sanitizeBulkLoginErrorMessage(task, safeEvent.message, t('admin.accounts.openaiLogin.flowLog.error'), safeEvent.reason)
    }
    updateBulkReauthFlowState(taskKey, { logs: [...state.logs, safeEvent] })
    const progressKey = codexOAuthProgressKey(safeEvent)
    const currentStep = typeof safeEvent.phase === 'string' ? safeEvent.phase : safeEvent.type
    upsertProgressLog({
      taskKey,
      accountId: state.accountId,
      mode: state.mode,
      accountName: state.accountName,
      status: state.status === 'needs_action' ? 'needs_action' : 'running',
      message: t(task.mode === 'create' ? 'admin.accounts.openaiLogin.batchCreate.running' : 'admin.accounts.bulkReauth.running'),
      detailAvailable: true,
      actionAvailable: state.needsActionReason ? true : undefined,
      currentStep: progressKey ? t(progressKey) : currentStep,
      requestUrl: typeof safeEvent.url === 'string' ? formatRequestUrlForDisplay(safeEvent.url) : undefined
    })
  }

  const getBulkReauthFlowState = (taskKey: AccountBulkLoginTaskKey) => {
    return bulkReauthFlowStates.value.find((state) => (state.taskKey ?? state.accountId) === taskKey)
  }

  const runWithConcurrency = async <T>(
    items: T[],
    concurrency: number,
    runner: (item: T, index: number) => Promise<void>
  ) => {
    if (items.length === 0) return
    const workerCount = Math.min(clampBulkOperationConcurrency(concurrency), items.length)
    let nextIndex = 0

    const worker = async () => {
      while (nextIndex < items.length) {
        const currentIndex = nextIndex
        nextIndex += 1
        await runner(items[currentIndex], currentIndex)
      }
    }

    await Promise.all(Array.from({ length: workerCount }, () => worker()))
  }

  const openShadowCreationSelected = (kind: AccountShadowKind) => {
    if (isBulkOperationRunning.value || options.isExternalOperationRunning?.() ||
      showOperationOptions.value || showBulkReauthOptions.value || showBulkEdit.value || showBatchTest.value) return false
    const ids = uniquePositiveIds(options.selectedIds.value)
    if (ids.length === 0) return false
    // Snapshot every selected ID, including targets no longer on the loaded page.
    shadowCreationTarget.value = {
      kind,
      accounts: ids.map(id => {
        const account = options.getSelectedAccountMetadata?.(id) ?? options.getLoadedAccount?.(id)
        return { id, platform: account?.platform, type: account?.type, name: account?.name,
          credentials: account?.credentials ? { oauth_flow: account.credentials.oauth_flow } : undefined,
          parent_account_id: account?.parent_account_id, upstream_protocol: account?.upstream_protocol,
          quota_dimension: account?.quota_dimension } as AccountShadowMetadata
      })
    }
    return true
  }

  const cancelShadowCreation = () => {
    if (!creatingShadows.value) shadowCreationTarget.value = null
  }

  const confirmShadowCreation = async (proxy: { proxy_id?: number; proxy_pool_config?: { count: number; concurrency: number } } = {}) => {
    const target = shadowCreationTarget.value
    if (!target || creatingShadows.value || options.isExternalOperationRunning?.()) return
    creatingShadows.value = true
    const kind = target.kind
    const label = kind === 'spark' ? 'Spark' : 'Excel'
    const proxyPayload = { proxy_id: proxy.proxy_id ?? 0,
      ...(proxy.proxy_pool_config ? { proxy_pool_config: { ...proxy.proxy_pool_config } } : {}) }
    let success = 0
    let failed = 0
    let skipped = 0
    setSingleProgress({ id: `create-${kind}-shadows`, label: t(`admin.accounts.create${label}Shadow`),
      status: 'running', processed: 0, total: target.accounts.length, success, failed, skipped, logs: [] })
    try {
      await runWithConcurrency(target.accounts, DEFAULT_BULK_OPERATION_CONCURRENCY, async metadata => {
        const accountId = metadata.id
        let accountName = metadata.name
        try {
          // List/selection metadata may omit parent identity. Fetch authoritative details rather than dropping targets.
          const account = !metadata.platform || !metadata.type || !metadata.name || metadata.parent_account_id === undefined || metadata.platform === 'openai' && metadata.type === 'oauth' && !metadata.credentials
            ? await adminAPI.accounts.getById(accountId) : metadata
          accountName = account.name
          const eligible = account.platform === 'openai' && !isOpenAISiwcAccount(account) && !isUnboundSIWCAccount(account) && !account.parent_account_id &&
            account.upstream_protocol !== 'excel' && account.quota_dimension !== 'spark' &&
            (account.type === 'oauth' || (kind === 'excel' && isOpenAIWebAccount(account)))
          if (!eligible) {
            skipped += 1
            appendProgressLog({ accountId, accountName, status: 'skipped',
              message: t(`admin.accounts.bulkShadow.${kind}Ineligible`) })
            return
          }
          const name = `${account.name} (${label})`
          if (kind === 'spark') await adminAPI.accounts.createSparkShadow(accountId, { name })
          else await adminAPI.accounts.createExcelShadow(accountId, { name, ...proxyPayload })
          // A created child is not an update to the selected parent row.
          success += 1
          appendProgressLog({ accountId, accountName, status: 'success', message: t(`admin.accounts.create${label}ShadowSuccess`) })
        } catch (error) {
          const apiError = error as { reason?: string; code?: string; response?: { data?: { reason?: string; code?: string } } }
          const reason = apiError?.response?.data?.reason ?? apiError?.reason ?? apiError?.response?.data?.code ?? apiError?.code
          if (reason === `${kind.toUpperCase()}_SHADOW_ALREADY_EXISTS`) {
            skipped += 1
            appendProgressLog({ accountId, accountName, status: 'skipped', message: t('admin.accounts.bulkShadow.alreadyExists') })
          } else {
            failed += 1
            appendProgressLog({ accountId, accountName, status: 'error',
              message: getRequestErrorMessage(error, t(`admin.accounts.create${label}ShadowFailed`)) })
          }
        } finally {
          patchSingleProgress({ processed: success + failed + skipped, success, failed, skipped })
        }
      })
      patchSingleProgress({ status: failed > 0 ? 'error' : 'success',
        message: t('admin.accounts.bulkShadow.completed', { success, failed, skipped }) })
      await reloadAfterBulkOperation()
    } finally {
      creatingShadows.value = false
      shadowCreationTarget.value = null
    }
  }

  const openOperationOptions = (target: AccountBulkOperationOptionsTarget) => {
    if (showOperationOptions.value || operationOptionsTarget.value) return
    operationOptionsTarget.value = target
    showOperationOptions.value = true
  }

  const buildSelectedOperationTarget = (
    kind: AccountBulkOperationOptionsKind,
    accountIds: number[]
  ): AccountBulkOperationOptionsTarget => ({
    kind,
    accountIds,
    scope: 'selected',
    scopeLabel: t('admin.accounts.bulkActions.selectedScopeLabel', { count: accountIds.length }),
    targetCount: accountIds.length
  })

  const openBulkEditSelected = async () => {
    if (isBulkOperationRunning.value) return
    const accountIds = uniquePositiveIds(options.selectedIds.value)
    if (accountIds.length === 0) {
      appStore.showError(t('admin.accounts.bulkEdit.noSelection'))
      return
    }

    const missingIds = accountIds.filter(id => !isAccountIdentityReliable(options.getSelectedAccountMetadata?.(id)))
    if (missingIds.length) {
      resolvingFilteredTargets.value = true
      try {
        const result = await adminAPI.accounts.resolveBulkUpdateTargets({ account_ids: missingIds })
        options.onIdentityResolved?.(result.items.filter(item => missingIds.includes(item.id)))
      } catch (error) {
        appStore.showError(getRequestErrorMessage(error, t('admin.accounts.bulkEdit.identityUnavailable')))
      } finally {
        resolvingFilteredTargets.value = false
      }
      if (JSON.stringify(accountIds) !== JSON.stringify(uniquePositiveIds(options.selectedIds.value))) return
    }
    bulkEditTarget.value = {
      mode: 'selected',
      accountIds,
      selectedPlatforms: [...options.selectedPlatforms.value],
      selectedTypes: [...options.selectedTypes.value]
    }
    showBulkEdit.value = true
  }

  const openBulkEditFiltered = async () => {
    if (isBulkOperationRunning.value) return
    resolvingFilteredTargets.value = true
    try {
      const filters = options.buildFilters()
      const preview = await adminAPI.accounts.previewBulkUpdateTargets(filters)
      if (preview.count === 0) {
        appStore.showError(t('admin.accounts.bulkActions.noFilteredTargets'))
        return
      }
      bulkEditTarget.value = {
        mode: 'filtered',
        filters,
        previewCount: preview.count,
        capabilities: preview.capabilities,
        selectedPlatforms: preview.platforms as AccountPlatform[],
        selectedTypes: preview.types as AccountType[]
      }
      showBulkEdit.value = true
    } catch (error) {
      appStore.showError(getRequestErrorMessage(error, t('admin.accounts.bulkEdit.failed')))
    } finally {
      resolvingFilteredTargets.value = false
    }
  }

  const refreshBulkEditCapabilities = async () => {
    const target = bulkEditTarget.value
    if (!target) return
    resolvingFilteredTargets.value = true
    try {
      if (target.mode === 'filtered') {
        const preview = await adminAPI.accounts.previewBulkUpdateTargets(target.filters)
        if (bulkEditTarget.value !== target) return
        bulkEditTarget.value = { ...target, previewCount: preview.count, capabilities: preview.capabilities,
          selectedPlatforms: preview.platforms as AccountPlatform[], selectedTypes: preview.types as AccountType[] }
      } else {
        const result = await adminAPI.accounts.resolveBulkUpdateTargets({ account_ids: target.accountIds })
        if (bulkEditTarget.value !== target) return
        options.onIdentityResolved?.(result.items.filter(item => target.accountIds.includes(item.id)))
        bulkEditTarget.value = { ...target, selectedPlatforms: [...options.selectedPlatforms.value], selectedTypes: [...options.selectedTypes.value] }
      }
    } catch (error) {
      // A rejected update invalidates the old authorization; never keep stale capabilities.
      if (bulkEditTarget.value === target) {
        if (target.mode === 'filtered') bulkEditTarget.value = { ...target, capabilities: undefined }
        else showBulkEdit.value = false
      }
      appStore.showError(getRequestErrorMessage(error, t('admin.accounts.bulkEdit.identityUnavailable')))
    } finally {
      resolvingFilteredTargets.value = false
    }
  }

  const resolveFilteredTargetIds = async () => {
    resolvingFilteredTargets.value = true
    try {
      const filters = options.buildFilters()
      const resolution = await adminAPI.accounts.resolveBulkUpdateTargets(filters)
      const ids = uniquePositiveIds(resolution.items.map((item) => item.id))
      return {
        filters,
        ids,
        total: resolution.total
      }
    } finally {
      resolvingFilteredTargets.value = false
    }
  }

  const openBatchTestSelected = () => {
    const accountIds = uniquePositiveIds(options.selectedIds.value)
    if (accountIds.length === 0) {
      appStore.showError(t('admin.accounts.bulkEdit.noSelection'))
      return
    }
    batchTestAccountIds.value = accountIds
    batchTestScope.value = 'selected'
    showBatchTest.value = true
  }

  const openBatchTestFiltered = async () => {
    if (isBulkOperationRunning.value) return
    try {
      const { ids } = await resolveFilteredTargetIds()
      if (ids.length === 0) {
        appStore.showError(t('admin.accounts.bulkActions.noFilteredTargets'))
        return
      }
      batchTestAccountIds.value = ids
      batchTestScope.value = 'filtered'
      showBatchTest.value = true
    } catch (error) {
      appStore.showError(getRequestErrorMessage(error, t('admin.accounts.bulkTest.prepareFailed')))
    }
  }

  const closeBatchTest = () => {
    if (batchTestingAccounts.value) return
    showBatchTest.value = false
    batchTestAccountIds.value = []
  }

  const handleBatchTestRunningChange = (running: boolean) => {
    batchTestingAccounts.value = running
  }

  const handleBatchTestCompleted = (summary: BatchTestSummary) => {
    batchTestingAccounts.value = false
    if (summary.failed > 0) {
      appStore.showError(t('admin.accounts.bulkActions.partialSuccess', { success: summary.success, failed: summary.failed }))
      return
    }
    appStore.showSuccess(t('admin.accounts.bulkTest.completedStatus', { processed: summary.total, total: summary.total }))
    if (batchTestScope.value === 'selected') {
      options.clearSelection()
    }
  }

  const refreshTokensSelected = async () => {
    if (isBulkOperationRunning.value) return
    const accountIds = uniquePositiveIds(options.selectedIds.value)
    if (accountIds.length === 0) {
      appStore.showError(t('admin.accounts.bulkEdit.noSelection'))
      return
    }

    openOperationOptions(buildSelectedOperationTarget('refreshTokens', accountIds))
  }

  // Keep a selected row ID for authorization; the parent ID is only a deduplication key.
  const deduplicateTokenRefreshTargets = async (ids: number[]) => {
    const seen = new Set<number>()
    const targets: number[] = []
    for (const id of ids) {
      const account = options.getLoadedAccount?.(id) ?? await adminAPI.accounts.getById(id)
      const resource = account?.platform === 'openai' && account.upstream_protocol === 'excel' ? account.parent_account_id ?? id : id
      if (seen.has(resource)) continue
      seen.add(resource)
      targets.push(id)
    }
    return targets
  }

  const runTokenRefresh = async (accountIds: number[], concurrency: number, retrying = false) => {
    const total = accountIds.length
    let success = 0
    let failed = 0

    refreshingTokens.value = true
    const retryGeneration = setSingleProgress({
      id: 'refresh-token',
      label: t('admin.accounts.bulkActions.refreshToken'),
      status: 'running',
      processed: 0,
      total,
      success: 0,
      failed: 0,
      logs: []
    }, { operationId: 'refresh-token', kind: 'refreshTokens', accountIds: [...accountIds], concurrency }, retrying)

    try {
      await runWithConcurrency(accountIds, concurrency, async (accountId) => {
        try {
          const result = await adminAPI.accounts.refreshCredentials(accountId, { timeout: 120000 })
          await syncBulkAccountAfterSuccess(() => result.account.id === accountId ? result.account : adminAPI.accounts.getById(accountId))
          success += 1
          appendProgressLog({
            accountId,
            status: 'success',
            message: result.warning ? result.message : t('admin.accounts.bulkActions.logRefreshTokenSuccess')
          })
        } catch (error) {
          failed += 1
          appendProgressLog({
            accountId,
            status: 'error',
            message: getRequestErrorMessage(error, t('admin.accounts.bulkActions.refreshTokenFailed'))
          })
          console.error('Failed to refresh credentials:', error)
        } finally {
          patchSingleProgress({
            processed: success + failed,
            success,
            failed
          })
        }
      })

      patchSingleProgress({
        status: failed > 0 ? 'error' : 'success',
        processed: success + failed,
        total,
        success,
        failed,
        message: failed > 0
          ? t('admin.accounts.bulkActions.partialSuccess', { success, failed })
          : t('admin.accounts.bulkActions.refreshTokenSuccess', { count: success })
      })

      if (success > 0) {
        await reloadAfterBulkOperation()
      }
      if (failed === 0) {
        options.clearSelection()
      }
    } finally {
      refreshingTokens.value = false
      finishRetryRound(retryGeneration)
    }
  }

  const planUsageRefresh = async (accountIds: number[], concurrency: number) => {
    const accounts = new Map<number, Account>()
    const errors = new Map<number, unknown>()
    await runWithConcurrency(accountIds, concurrency, async id => {
      try {
        const account = options.getLoadedAccount?.(id) ?? await adminAPI.accounts.getById(id)
        if (account?.siwc_usage_refreshable === false) {
          throw new Error(t('admin.accounts.usageWindow.quotaRefreshFailedUnknown'))
        }
        if (account) accounts.set(id, account)
      } catch (error) {
        errors.set(id, error)
      }
    })

    const siwcParents = new Set<number>()
    for (const account of accounts.values()) {
      if (isOpenAISiwcAccount(account) && account.parent_account_id != null) siwcParents.add(account.parent_account_id)
    }

    const batches = new Map<number, number[]>()
    const seen = new Set<string>()
    const jobs: number[][] = []
    for (const id of accountIds) {
      if (errors.has(id)) {
        jobs.push([id])
        continue
      }
      const account = accounts.get(id)
      const shared = account?.platform === 'openai' &&
        (account.type === 'oauth' || account.type === 'web') &&
        (account.parent_account_id == null || account.upstream_protocol === 'excel' || account.upstream_protocol === 'siwc')
      const resource = shared ? account.parent_account_id ?? id : id
      if (shared && siwcParents.has(resource)) {
        // The server shares a single parent quota read within this request.
        const batch = batches.get(resource)
        if (batch) batch.push(id)
        else {
          const first = [id]
          batches.set(resource, first)
          jobs.push(first)
        }
      } else {
        const key = `${resource}:${isOpenAIWebAccount(account) ? 'web' : 'oauth'}`
        if (seen.has(key)) continue
        seen.add(key)
        jobs.push([id])
      }
    }
    return { jobs, errors }
  }

  const runUsageRefresh = async (accountIds: number[], concurrency: number, retrying = false) => {
    let total = accountIds.length
    let success = 0
    let failed = 0

    refreshingUsageWindows.value = true
    const retryGeneration = setSingleProgress({
      id: 'refresh-usage-window',
      label: t('admin.accounts.bulkActions.refreshingUsageWindowAction'),
      status: 'running',
      processed: 0,
      total,
      success: 0,
      failed: 0,
      logs: []
    }, { operationId: 'refresh-usage-window', kind: 'refreshUsage', accountIds: [...accountIds], concurrency }, retrying)

    try {
      const { jobs, errors } = await planUsageRefresh(accountIds, concurrency)
      total = jobs.reduce((count, ids) => count + ids.length, 0)
      patchSingleProgress({ total })
      await runWithConcurrency(jobs, concurrency, async ids => {
        const batchRequest = ids.length > 1 ? adminAPI.accounts.getBatchUsage(ids, true) : null
        for (const accountId of ids) {
          try {
            if (errors.has(accountId)) throw errors.get(accountId)
            const batch = await batchRequest
            const usage = batch
              ? batch.usage[accountId]
              : await adminAPI.accounts.getUsage(accountId, 'active', { force: true })
            const error = batch?.errors[accountId] || usage?.error
            if (error) throw new Error(error)
            if (batch && !usage) throw new Error(t('admin.accounts.bulkActions.refreshUsageLogFailed'))

            await syncBulkAccountAfterSuccess(() => adminAPI.accounts.getById(accountId))
            success += 1
            appendProgressLog({
              accountId,
              status: 'success',
              message: t('admin.accounts.bulkActions.logRefreshUsageWindowSuccess')
            })
          } catch (error) {
            failed += 1
            appendProgressLog({
              accountId,
              status: 'error',
              message: getRequestErrorMessage(error, t('admin.accounts.bulkActions.refreshUsageLogFailed'))
            })
            console.error('Failed to refresh usage window:', error)
          } finally {
            patchSingleProgress({ processed: success + failed, success, failed })
          }
        }
      })

      patchSingleProgress({
        status: failed > 0 ? 'error' : 'success',
        processed: success + failed,
        total,
        success,
        failed,
        message: failed > 0
          ? t('admin.accounts.bulkActions.partialSuccess', { success, failed })
          : t('admin.accounts.bulkActions.refreshUsageWindowSuccess', { count: success })
      })

      if (success > 0) {
        options.onUsageRefreshed?.()
        await reloadAfterBulkOperation()
      }

      if (failed === 0) {
        options.clearSelection()
      }
    } finally {
      refreshingUsageWindows.value = false
      finishRetryRound(retryGeneration)
    }
  }

  const refreshUsageSelected = async () => {
    if (isBulkOperationRunning.value) return
    const accountIds = uniquePositiveIds(options.selectedIds.value)
    if (accountIds.length === 0) {
      appStore.showError(t('admin.accounts.bulkEdit.noSelection'))
      return
    }

    openOperationOptions(buildSelectedOperationTarget('refreshUsage', accountIds))
  }

  const refreshUsageFiltered = async () => {
    if (isBulkOperationRunning.value) return
    try {
      const { ids, total } = await resolveFilteredTargetIds()
      if (ids.length === 0) {
        appStore.showError(t('admin.accounts.bulkActions.refreshUsageWindowNoMatches'))
        return
      }
      const targetCount = total || ids.length
      openOperationOptions({
        kind: 'refreshUsage',
        accountIds: ids,
        scope: 'filtered',
        scopeLabel: t('admin.accounts.bulkActions.filteredScopeLabel', { count: targetCount }),
        targetCount: ids.length
      })
    } catch (error) {
      appStore.showError(getRequestErrorMessage(error, t('admin.accounts.bulkActions.refreshUsageWindowPrepareFailed')))
    }
  }

  const runSetPrivacy = async (accountIds: number[], concurrency: number, retrying = false) => {
    const total = accountIds.length
    let success = 0
    let failed = 0

    settingPrivacy.value = true
    const retryGeneration = setSingleProgress({
      id: 'set-privacy',
      label: t('admin.accounts.bulkActions.setPrivacy'),
      status: 'running',
      processed: 0,
      total,
      success: 0,
      failed: 0,
      logs: []
    }, { operationId: 'set-privacy', kind: 'setPrivacy', accountIds: [...accountIds], concurrency }, retrying)

    try {
      await runWithConcurrency(accountIds, concurrency, async (accountId) => {
        try {
          if (isOpenAISiwcAccount(options.getLoadedAccount?.(accountId))) throw new Error(t('admin.accounts.siwc.privacyUnavailable'))
          const updated = await adminAPI.accounts.setPrivacy(accountId)
          await syncBulkAccountAfterSuccess(() => updated)
          success += 1
          appendProgressLog({
            accountId,
            status: 'success',
            message: t('admin.accounts.bulkActions.logSetPrivacySuccess')
          })
        } catch (error) {
          failed += 1
          appendProgressLog({
            accountId,
            status: 'error',
            message: getRequestErrorMessage(error, t('admin.accounts.bulkActions.setPrivacyFailed'))
          })
          console.error('Failed to set privacy:', error)
        } finally {
          patchSingleProgress({
            processed: success + failed,
            success,
            failed
          })
        }
      })

      patchSingleProgress({
        status: failed > 0 ? 'error' : 'success',
        processed: success + failed,
        total,
        success,
        failed,
        message: failed > 0
          ? t('admin.accounts.bulkActions.partialSuccess', { success, failed })
          : t('admin.accounts.bulkActions.setPrivacySuccess', { count: success })
      })

      if (success > 0) {
        await reloadAfterBulkOperation()
      }

      if (failed === 0) {
        options.clearSelection()
      }
    } finally {
      settingPrivacy.value = false
      finishRetryRound(retryGeneration)
    }
  }

  const setPrivacySelected = async () => {
    if (isBulkOperationRunning.value) return
    const accountIds = uniquePositiveIds(options.selectedIds.value)
    if (accountIds.length === 0) {
      appStore.showError(t('admin.accounts.bulkEdit.noSelection'))
      return
    }

    openOperationOptions(buildSelectedOperationTarget('setPrivacy', accountIds))
  }

  const openBulkReauthSelected = () => {
    if (isBulkOperationRunning.value) return
    const accountIds = uniquePositiveIds(options.selectedIds.value)
    if (accountIds.length === 0) {
      appStore.showError(t('admin.accounts.bulkEdit.noSelection'))
      return
    }
    bulkReauthTarget.value = {
      scope: 'selected',
      accountIds,
      scopeLabel: t('admin.accounts.bulkActions.selectedScopeLabel', { count: accountIds.length }),
      targetCount: accountIds.length
    }
    showBulkReauthOptions.value = true
  }

  const openBulkReauthFiltered = async () => {
    if (isBulkOperationRunning.value) return
    try {
      const { ids, total } = await resolveFilteredTargetIds()
      if (ids.length === 0) {
        appStore.showError(t('admin.accounts.bulkActions.noFilteredTargets'))
        return
      }
      const targetCount = total || ids.length
      bulkReauthTarget.value = {
        scope: 'filtered',
        accountIds: ids,
        scopeLabel: t('admin.accounts.bulkActions.filteredScopeLabel', { count: targetCount }),
        targetCount: ids.length
      }
      showBulkReauthOptions.value = true
    } catch (error) {
      appStore.showError(getRequestErrorMessage(error, t('admin.accounts.bulkReauth.prepareFailed')))
    }
  }

  const buildBulkCreateTarget = (settings: OpenAILoginCreateSettings): AccountBulkReauthTarget => ({
    mode: 'create',
    createSettings: {
      ...settings,
      ...(settings.extra ? { extra: JSON.parse(JSON.stringify(settings.extra)) as Record<string, unknown> } : {}),
      group_ids: [...settings.group_ids]
    },
    scope: 'selected',
    accountIds: [],
    scopeLabel: t('admin.accounts.openaiLogin.batchCreate.scope'),
    targetCount: 0
  })

  const openBulkCreateOptions = (settings: OpenAILoginCreateSettings) => {
    if (scopeDisposed || isBulkOperationRunning.value || options.isExternalOperationRunning?.()) return
    bulkReauthTarget.value = buildBulkCreateTarget(settings)
    showBulkReauthOptions.value = true
  }

  const closeBulkReauthOptions = () => {
    if (bulkReauthorizing.value) return
    showBulkReauthOptions.value = false
    bulkReauthTarget.value = null
  }

  const getAccountOwnEmail = (account: Account): string => {
    const credentials = (account.credentials || {}) as Record<string, unknown>
    const credentialEmail = typeof credentials.email === 'string' ? credentials.email.trim() : ''
    if (credentialEmail) return credentialEmail
    const name = account.name?.trim() || ''
    return /^[^\s@]+@[^\s@]+\.[^\s@]+$/.test(name) ? name : ''
  }

  const resolveBulkReauthPath = (account: Account): string | null => {
    if (account.platform !== 'openai' || isUnboundSIWCAccount(account) ||
      (account.parent_account_id != null && !canManageSIWCAuthorization(account))) return null
    if (isOpenAIWebAccount(account)) return `/admin/openai/login/accounts/${account.id}/reauthorize/stream`
    if (account.type === 'oauth') return `/admin/openai/login/accounts/${account.id}/reauthorize-oauth/stream`
    return null
  }

  const toPositiveNumber = (value: unknown): number | null => {
    const numeric = Number(value)
    return Number.isFinite(numeric) && numeric > 0 ? numeric : null
  }

  const buildBulkReauthPayload = (account: Account, mailProviderId: number | null, oauthProxyId: number | null, loginMethod?: OpenAILoginMethod) => {
    const credentials = (account.credentials || {}) as Record<string, unknown>
    const session = credentials.session && typeof credentials.session === 'object'
      ? credentials.session as Record<string, unknown>
      : null
    const directClientId = typeof credentials.client_id === 'string' ? credentials.client_id.trim() : ''
    const sessionClientId = typeof session?.client_id === 'string' ? session.client_id.trim() : ''
    const clientId = directClientId || sessionClientId
    const email = getAccountOwnEmail(account)
    const existingProviderId = toPositiveNumber(credentials.mail_provider_id)
    const existingMailboxId = toPositiveNumber(credentials.mailbox_id)
    return {
      ...(isOpenAISiwcAccount(account) ? { oauth_flow: 'siwc', account_id: account.id } : {}),
      ...(loginMethod === 'password_totp' ? { login_method: loginMethod, totp_mode: 'auto' } : {}),
      email,
      ...(mailProviderId ? { mail_provider_id: mailProviderId } : {}),
      ...(existingMailboxId && existingProviderId === mailProviderId ? { mailbox_id: existingMailboxId } : {}),
      ...(!isOpenAISiwcAccount(account) && oauthProxyId ? { oauth_proxy_id: oauthProxyId } : {}),
      ...(isOpenAIWebAccount(account) && clientId ? { client_id: clientId } : {})
    }
  }

  const workspaceLabel = (workspace: OpenAIWorkspaceOption): string => {
    return `${workspace.name ?? ''} ${workspace.display_name ?? ''}`.trim()
  }

  const normalizeWorkspaceMatchValue = (value: unknown): string => {
    return typeof value === 'string' ? value.trim().toLowerCase() : ''
  }

  const accountPrefersTeamWorkspace = (account: Account): boolean => {
    return (account.name ?? '').trim().endsWith('Team')
  }

  const resolveChatGPTWorkspaceId = (account: Account, workspaces: OpenAIWorkspaceOption[]): string => {
    const credentials = (account.credentials || {}) as Record<string, unknown>
    const chatGPTAccountID = normalizeWorkspaceMatchValue(credentials.chatgpt_account_id)
    if (!chatGPTAccountID) return ''
    const matched = workspaces.find((workspace) => {
      const id = normalizeWorkspaceMatchValue(workspace.id)
      const label = workspaceLabel(workspace).toLowerCase()
      return id === chatGPTAccountID || label === chatGPTAccountID
    })
    return matched?.id || ''
  }

  const resolveDefaultWorkspaceId = (account: Account, workspaces: OpenAIWorkspaceOption[]): string => {
    const matchedWorkspaceId = resolveChatGPTWorkspaceId(account, workspaces)
    if (matchedWorkspaceId) return matchedWorkspaceId
    if (isOpenAISiwcAccount(account)) return ''

    if (accountPrefersTeamWorkspace(account)) {
      const team = workspaces.find((workspace) => {
        const id = workspace.id.toLowerCase()
        const label = workspaceLabel(workspace).toLowerCase()
        return id.includes('team') || label.includes('team') || label.includes('团队')
      })
      if (team?.id) return team.id
    }

    const personal = workspaces.find((workspace) => {
      const id = workspace.id.toLowerCase()
      const label = workspaceLabel(workspace).toLowerCase()
      return id === 'ws-personal' || label.includes('personal') || label.includes('个人')
    })
    if (personal?.id) return personal.id

    const unnamed = workspaces.find((workspace) => !workspaceLabel(workspace))
    if (unnamed?.id) return unnamed.id

    return workspaces[0]?.id || ''
  }

  const ensureBulkReauthFlowState = (task: BulkLoginTask, status: AccountBulkReauthFlowState['status'] = 'queued') => {
    const existing = getBulkReauthFlowState(task.taskKey)
    if (existing) {
      updateBulkReauthFlowState(task.taskKey, { status, accountName: sanitizeBulkLoginMessage(task.taskKey, task.accountName) })
      return existing
    }
    bulkReauthFlowStates.value = [
      ...bulkReauthFlowStates.value,
      { taskKey: task.taskKey, mode: task.mode, accountId: task.accountId, accountName: sanitizeBulkLoginMessage(task.taskKey, task.accountName), logs: [], status }
    ]
    return bulkReauthFlowStates.value[bulkReauthFlowStates.value.length - 1]
  }

  const loadBulkReauthAccount = async (accountId: number, signal: AbortSignal): Promise<Account> => {
    const loaded = options.getLoadedAccount?.(accountId)
    if (loaded) return loaded
    return adminAPI.accounts.getById(accountId, signal)
  }

  const openBulkReauthAuthorization = (accountId: AccountBulkLoginTaskKey) => {
    bulkReauthAuthorizationAccountId.value = accountId
  }

  const settleBulkWorkspaceInteractions = (task: BulkLoginTask, succeeded: boolean) => {
    for (const interaction of bulkWorkspaceWaits.get(task)?.values() ?? []) {
      if (succeeded) interaction.succeeded = interaction.valid
      else interaction.valid = false
    }
  }

  const cancelBulkReauthAccount = (accountId: AccountBulkLoginTaskKey) => {
    const state = getBulkReauthFlowState(accountId)
    const controller = bulkControllers.get(accountId)
    const task = bulkLoginTasks.get(accountId)
    if (state && ['success', 'error', 'unknown', 'skipped'].includes(state.status)) return
    if (task) settleBulkWorkspaceInteractions(task, false)
    if (state?.status === 'queued' && task) {
      task.cancelled = true
      controller?.abort()
      if (operationRetryContext.value?.kind === 'login') operationRetryContext.value.cancelledKeys.add(accountId)
      task.accountName = state.accountName
      updateBulkReauthFlowState(accountId, { status: 'skipped' })
      upsertProgressLog({
        taskKey: accountId, accountId: state.accountId, mode: state.mode, accountName: state.accountName,
        status: 'skipped', actionAvailable: false, detailAvailable: true,
        message: t(state.mode === 'create' ? 'admin.accounts.openaiLogin.batchCreate.skipped' : 'admin.accounts.bulkReauth.skipped')
      })
      releaseBulkLoginCredentials(task)
      return
    }
    if (!controller || controller.signal.aborted) return
    if (operationRetryContext.value?.kind === 'login') operationRetryContext.value.cancelledKeys.add(accountId)
    controller.abort()
    for (const sessionId of bulkSessions.get(accountId) ?? []) void login.cancelSession(sessionId).catch(() => {})
    bulkSessions.delete(accountId)
    state?.otpResolver?.()
    state?.workspaceResolver?.()
    state?.credentialsResolver?.()
    resolveBulkReauthNeedsAction(accountId)
    // Submitted creates can have committed even when cancellation wins locally.
    updateBulkReauthFlowState(accountId, { status: state?.mode === 'create' ? 'unknown' : 'error' })
    if (task) {
      task.accountName = state?.accountName ?? ''
      releaseBulkLoginCredentials(task)
    }
  }

  const cancelBulkReauth = () => {
    bulkCanceled = true
    resetBulkWorkspacePreference()
    for (const accountId of new Set([...bulkControllers.keys(), ...bulkLoginTasks.keys()])) cancelBulkReauthAccount(accountId)
    bulkReauthAuthorizationAccountId.value = null
  }
  if (getCurrentScope()) onScopeDispose(() => {
    scopeDisposed = true
    cancelBulkReauth()
    operationRetryContext.value = null
    bulkReauthTarget.value = null
    for (const task of bulkLoginTasks.values()) {
      task.credentials = undefined
      task.payload = undefined
      task.secrets.clear()
    }
  })

  const closeBulkReauthAuthorization = () => {
    bulkReauthAuthorizationAccountId.value = null
  }

  const markBulkReauthNeedsAction = (
    task: BulkLoginTask,
    reason: AccountBulkReauthFlowState['needsActionReason'],
    patch: Partial<AccountBulkReauthFlowState>
  ) => {
    const previous = getBulkReauthFlowState(task.taskKey)
    settleBulkWorkspaceInteractions(task, false)
    const wasWaiting = previous?.status === 'needs_action'
    previous?.credentialsResolver?.()
    previous?.otpResolver?.()
    previous?.workspaceResolver?.()
    ensureBulkReauthFlowState(task, 'needs_action')
    updateBulkReauthFlowState(task.taskKey, {
      status: 'needs_action',
      needsActionReason: reason,
      credentialsChallenge: undefined, credentialsResolver: undefined, credentialsSubmitting: false, credentialsError: undefined,
      otpChallenge: undefined, otpSessionId: undefined, otpResolver: undefined, otpSubmitting: false, otpError: undefined,
      workspaceChallenge: undefined, workspaceSessionId: undefined, workspaceResolver: undefined, workspaceSubmitting: false, workspaceError: undefined,
      workspaces: undefined, defaultWorkspaceId: undefined,
      ...patch
    })
    patchSingleProgress({
      status: 'needs_action',
      needsAction: (progressItems.value[0]?.needsAction ?? 0) + (wasWaiting ? 0 : 1),
      message: t('admin.accounts.bulkReauth.needsActionHint')
    })
    upsertProgressLog({
      taskKey: task.taskKey,
      accountId: task.accountId,
      mode: task.mode,
      accountName: sanitizeBulkLoginMessage(task.taskKey, task.accountName),
      status: 'needs_action',
      actionAvailable: true,
      detailAvailable: true,
      message: reason === 'credentials_required'
        ? t('admin.accounts.openaiLogin.passwordTotp.required')
        : reason === 'workspace_required'
          ? t('admin.accounts.bulkReauth.workspaceRequired')
          : t('admin.accounts.bulkReauth.otpRequired')
    })
  }

  const rememberSession = (accountId: AccountBulkLoginTaskKey, sessionId: string) => {
    const sessions = bulkSessions.get(accountId) ?? new Set<string>()
    sessions.add(sessionId)
    bulkSessions.set(accountId, sessions)
  }

  const waitForUserCredentials = (task: BulkLoginTask, challenge: OpenAILoginChallenge) => {
    rememberSession(task.taskKey, challenge.session_id)
    markBulkReauthNeedsAction(task, 'credentials_required', {
      credentialsChallenge: { ...challenge, credentials_status: task.account?.credentials_status },
      credentialsSubmitting: false,
      credentialsError: undefined
    })
    return new Promise<void>((resolve) => updateBulkReauthFlowState(task.taskKey, { credentialsResolver: resolve }))
  }

  const waitForUserOTP = (task: BulkLoginTask, sessionId: string, challenge?: OpenAILoginChallenge) => {
    rememberSession(task.taskKey, sessionId)
    markBulkReauthNeedsAction(task, 'otp_required', {
      otpSessionId: sessionId,
      otpChallenge: challenge,
      otpSubmitting: false,
      otpError: undefined
    })
    return new Promise<void>((resolve) => {
      updateBulkReauthFlowState(task.taskKey, { otpResolver: resolve })
    })
  }

  const workspaceInteractionKey = (sessionId: string, challenge?: OpenAILoginChallenge) => JSON.stringify([sessionId, challenge?.challenge_id ?? ''])

  const waitForUserWorkspaceSelection = (task: BulkLoginTask, sessionId: string, workspaces: OpenAIWorkspaceOption[], challenge?: OpenAILoginChallenge) => {
    const interactionKey = workspaceInteractionKey(sessionId, challenge)
    const waits = bulkWorkspaceWaits.get(task) ?? new Map<string, BulkWorkspaceInteraction>()
    const existing = waits.get(interactionKey)
    if (existing) return existing.waiting
    rememberSession(task.taskKey, sessionId)
    markBulkReauthNeedsAction(task, 'workspace_required', {
      workspaceSessionId: sessionId,
      workspaceChallenge: challenge,
      workspaces,
      defaultWorkspaceId: task.account ? resolveDefaultWorkspaceId(task.account, workspaces) : (workspaces[0]?.id || '')
    })
    const waiting = new Promise<void>((resolve) => {
      updateBulkReauthFlowState(task.taskKey, { workspaceResolver: resolve })
    })
    waits.set(interactionKey, { waiting, valid: true, succeeded: false })
    bulkWorkspaceWaits.set(task, waits)
    const matchedWorkspaceId = task.account ? resolveChatGPTWorkspaceId(task.account, workspaces) : ''
    if (matchedWorkspaceId) void submitBulkReauthWorkspace(task.taskKey, matchedWorkspaceId)
    if (task.mode === 'create') void submitBulkWorkspaceSelections()
    return waiting
  }

  const resolveBulkReauthNeedsAction = (accountId: AccountBulkLoginTaskKey) => {
    const state = getBulkReauthFlowState(accountId)
    if (!state || state.status !== 'needs_action') return
    state.credentialsResolver?.()
    state.otpResolver?.()
    state.workspaceResolver?.()
    updateBulkReauthFlowState(accountId, {
      status: 'running',
      needsActionReason: undefined,
      otpSessionId: undefined,
      otpChallenge: undefined,
      credentialsChallenge: undefined,
      credentialsResolver: undefined,
      credentialsSubmitting: false,
      credentialsError: undefined,
      workspaceSessionId: undefined,
      workspaceChallenge: undefined,
      workspaces: undefined,
      defaultWorkspaceId: undefined,
      otpResolver: undefined,
      workspaceResolver: undefined,
      otpSubmitting: false,
      otpError: undefined,
      workspaceSubmitting: false,
      workspaceError: undefined
    })
    const current = progressItems.value[0]
    const resolvedLogs = (current?.logs ?? []).map((log) => (log.taskKey ?? log.accountId) === accountId && log.status === 'needs_action'
      ? { ...log, actionAvailable: false }
      : log)
    patchSingleProgress({
      status: 'running',
      needsAction: Math.max(0, (progressItems.value[0]?.needsAction ?? 0) - 1),
      message: undefined,
      logs: resolvedLogs
    })
  }

  const submitBulkReauthCredentials = async (accountId: AccountBulkLoginTaskKey, credentials: OpenAILoginCredentials) => {
    const state = getBulkReauthFlowState(accountId)
    const challenge = state?.credentialsChallenge
    const controller = bulkControllers.get(accountId)
    if (!state || !challenge || state.credentialsSubmitting || !controller || controller.signal.aborted) return
    const retryEmail = bulkLoginTasks.get(accountId)?.retryEmail
    if (retryEmail && credentials.email?.trim() && credentials.email.trim().toLowerCase() !== retryEmail.toLowerCase()) {
      updateBulkReauthFlowState(accountId, { credentialsError: t('admin.accounts.bulkActions.retryEmailMismatch') })
      return
    }
    const submission = retryEmail ? { ...credentials, email: retryEmail } : credentials
    const resolver = state.credentialsResolver
    const isCurrent = () => bulkControllers.get(accountId) === controller && !controller.signal.aborted && getBulkReauthFlowState(accountId)?.credentialsResolver === resolver
    rememberBulkLoginSecrets(accountId, [submission.email, submission.password, ...bulkTotpSecretVariants(submission.totp_secret)])
    updateBulkReauthFlowState(accountId, { credentialsSubmitting: true, credentialsError: undefined })
    try {
      await login.submitCredentials(challenge, submission, controller.signal)
      resolver?.()
      if (isCurrent()) resolveBulkReauthNeedsAction(accountId)
    } catch (error) {
      if (isCurrent()) updateBulkReauthFlowState(accountId, { credentialsError: sanitizeBulkLoginMessage(accountId, getRequestErrorMessage(error, t('admin.accounts.openaiLogin.flowLog.error'))) })
    } finally {
      if (isCurrent()) updateBulkReauthFlowState(accountId, { credentialsSubmitting: false })
    }
  }

  const submitBulkReauthOTP = async (accountId: AccountBulkLoginTaskKey, code: string) => {
    const state = getBulkReauthFlowState(accountId)
    const sessionId = state?.otpSessionId
    const controller = bulkControllers.get(accountId)
    if (!state || !sessionId || state.otpSubmitting || !controller || controller.signal.aborted) return
    const resolver = state.otpResolver
    const isCurrent = () => bulkControllers.get(accountId) === controller && !controller.signal.aborted && getBulkReauthFlowState(accountId)?.otpResolver === resolver
    rememberBulkLoginSecrets(accountId, [code])
    updateBulkReauthFlowState(accountId, { otpSubmitting: true, otpError: undefined })
    try {
      await login.submitOTP(sessionId, code, state.otpChallenge, controller.signal)
      resolver?.()
      if (isCurrent()) resolveBulkReauthNeedsAction(accountId)
    } catch (error) {
      if (isCurrent()) updateBulkReauthFlowState(accountId, {
        otpError: sanitizeBulkLoginMessage(accountId, getRequestErrorMessage(error, t('admin.accounts.bulkReauth.otpSubmitFailed')))
      })
    } finally {
      if (isCurrent()) updateBulkReauthFlowState(accountId, { otpSubmitting: false })
    }
  }

  const submitBulkReauthWorkspace = async (accountId: AccountBulkLoginTaskKey, workspaceId: string, reuseForBatch = false) => {
    const state = getBulkReauthFlowState(accountId)
    const sessionId = state?.workspaceSessionId
    const challengeId = state?.workspaceChallenge?.challenge_id
    const controller = bulkControllers.get(accountId)
    const task = bulkLoginTasks.get(accountId)
    const batch = bulkLoginBatch
    const resolver = state?.workspaceResolver
    if (!state || !sessionId || !resolver || !task || state.workspaceSubmitting || !controller) return
    const interaction = bulkWorkspaceWaits.get(task)?.get(workspaceInteractionKey(sessionId, state.workspaceChallenge))
    const isCurrent = () => {
      const current = getBulkReauthFlowState(accountId)
      if (scopeDisposed || bulkCanceled || batch !== bulkLoginBatch || task.cancelled || controller.signal.aborted || !bulkReauthorizing.value || !interaction?.valid) return false
      // SSE completion and the selection response arrive independently. A successful
      // terminal event keeps this submitted interaction valid for its HTTP result.
      if (interaction.succeeded) return current?.status === 'success'
      return bulkLoginTasks.get(accountId) === task && bulkControllers.get(accountId) === controller
        && current?.status === 'needs_action' && current.workspaceSessionId === sessionId
        && current.workspaceChallenge?.challenge_id === challengeId && current.workspaceResolver === resolver
    }
    if (!isCurrent()) return
    const selection = reuseForBatch && task.mode === 'create'
      ? resolveOpenAIWorkspaceSelection(state.workspaces ?? [], workspaceId)
      : null
    updateBulkReauthFlowState(accountId, { workspaceSubmitting: true, workspaceError: undefined })
    try {
      await apiClient.post(`/admin/openai/login/sessions/${sessionId}/select-workspace`, {
        workspace_id: workspaceId,
        ...(challengeId ? { challenge_id: challengeId } : {})
      }, { signal: controller.signal })
      if (!isCurrent()) return
      if (selection) bulkWorkspacePreference = { batch, revision: ++bulkWorkspacePreferenceRevision, selection }
      resolveBulkReauthNeedsAction(accountId)
    } catch (error) {
      if (isCurrent() && !interaction?.succeeded) updateBulkReauthFlowState(accountId, {
        workspaceError: sanitizeBulkLoginMessage(accountId, getRequestErrorMessage(error, t('admin.accounts.bulkReauth.workspaceSubmitFailed')))
      })
    } finally {
      if (isCurrent() && !interaction?.succeeded) updateBulkReauthFlowState(accountId, { workspaceSubmitting: false })
      if (batch === bulkLoginBatch) void submitBulkWorkspaceSelections()
    }
  }

  const submitBulkWorkspaceSelections = async () => {
    if (bulkWorkspaceAutoRun?.batch === bulkLoginBatch) return
    const run = { batch: bulkLoginBatch }
    bulkWorkspaceAutoRun = run
    try {
      while (bulkWorkspaceAutoRun === run && run.batch === bulkLoginBatch
        && !scopeDisposed && !bulkCanceled && bulkWorkspacePreference?.batch === run.batch) {
        const preference = bulkWorkspacePreference
        let next: { task: BulkLoginTask; workspaceId: string } | undefined
        for (const task of bulkLoginTasks.values()) {
          const state = getBulkReauthFlowState(task.taskKey)
          const controller = bulkControllers.get(task.taskKey)
          if (task.mode !== 'create' || task.cancelled || !controller || controller.signal.aborted
            || state?.status !== 'needs_action' || !state.workspaceSessionId || !state.workspaceResolver || state.workspaceSubmitting) continue
          const expiresAt = Date.parse(state.workspaceChallenge?.expires_at ?? '')
          if (Number.isFinite(expiresAt) && expiresAt <= Date.now()) continue
          const workspaceId = matchOpenAIWorkspaceSelection(state.workspaces ?? [], preference.selection)
          if (!workspaceId) continue
          const key = workspaceInteractionKey(state.workspaceSessionId, state.workspaceChallenge)
          const attempts = bulkWorkspaceAutoAttempts.get(task) ?? new Map<string, Set<number>>()
          const revisions = attempts.get(key) ?? new Set<number>()
          if (revisions.has(preference.revision)) continue
          revisions.add(preference.revision)
          attempts.set(key, revisions)
          bulkWorkspaceAutoAttempts.set(task, attempts)
          next = { task, workspaceId }
          break
        }
        if (!next) break
        await submitBulkReauthWorkspace(next.task.taskKey, next.workspaceId)
      }
    } finally {
      if (bulkWorkspaceAutoRun === run) bulkWorkspaceAutoRun = null
    }
  }

  const patchBulkReauthProgressCounts = (counts: { success: number; failed: number; unknown: number; skipped: number }) => {
    patchSingleProgress({
      processed: counts.success + counts.failed + counts.unknown + counts.skipped,
      success: counts.success,
      failed: counts.failed,
      unknown: counts.unknown,
      skipped: counts.skipped
    })
  }

  const releaseBulkLoginCredentials = (task: BulkLoginTask) => {
    task.credentials = undefined
    task.payload = undefined
    task.account = undefined
    task.secrets.clear()
    if (bulkLoginTasks.get(task.taskKey) === task) bulkLoginTasks.delete(task.taskKey)
    bulkWorkspaceWaits.delete(task)
    bulkWorkspaceAutoAttempts.delete(task)
  }

  const isDefiniteCreateFailure = (error: unknown): boolean => {
    const failure = error as { reason?: unknown; event?: { type?: unknown; reason?: unknown } } | null
    // Login/authorization failures and identity conflicts occur before persistence.
    // Keep exact reasons: generic repository/group/update errors may follow a
    // committed create or update.
    const reasons = new Set([
      'INVALID_REQUEST',
      'OPENAI_LOGIN_INVALID_METHOD',
      'OPENAI_LOGIN_INVALID_TOTP_MODE',
      'OPENAI_LOGIN_INVALID_EMAIL',
      'OPENAI_LOGIN_INVALID_TOTP_SECRET',
      'OPENAI_LOGIN_CREDENTIALS_REQUIRED',
      'OPENAI_LOGIN_EMAIL_REQUIRED',
      'OPENAI_LOGIN_PASSWORD_REQUIRED',
      'OPENAI_LOGIN_PASSWORD_UNAVAILABLE',
      'OPENAI_LOGIN_IDENTITY_CONFLICT',
      // Interaction waits and proxy/mail validation run before account persistence.
      'OPENAI_LOGIN_INTERACTION_EXPIRED',
      'OPENAI_LOGIN_PROXY_NOT_FOUND',
      'OPENAI_LOGIN_PROXY_REPO_NOT_CONFIGURED',
      'OPENAI_LOGIN_TO_OAUTH_PROXY_NOT_FOUND',
      'OPENAI_LOGIN_MAIL_REPO_NOT_CONFIGURED',
      'OPENAI_LOGIN_MAIL_FETCHER_NOT_CONFIGURED',
      'OPENAI_LOGIN_MAIL_PROVIDER_REQUIRED',
      'OPENAI_LOGIN_MAIL_PROVIDER_NOT_FOUND',
      'OPENAI_LOGIN_MAIL_PROVIDER_DISABLED',
      'OPENAI_LOGIN_MAILBOX_NOT_FOUND',
      'OPENAI_LOGIN_MAILBOX_PROVIDER_MISMATCH',
      'OPENAI_LOGIN_MAILBOX_DISABLED',
      'OPENAI_LOGIN_MAILBOX_EMAIL_MISMATCH',
      'OPENAI_LOGIN_MAILBOX_ALREADY_BOUND',
      'MAIL_CODE_CREDENTIALS_REQUIRED',
      // Password and TOTP verification (openai_password_totp / login_to_oauth_client).
      'OPENAI_LOGIN_PASSWORD_REJECTED',
      'OPENAI_LOGIN_RATE_LIMITED',
      'OPENAI_LOGIN_TOTP_REJECTED',
      'OPENAI_LOGIN_CHALLENGE_EXPIRED',
      'OPENAI_LOGIN_CHALLENGE_CONSUMED',
      'OPENAI_LOGIN_MFA_UNSUPPORTED',
      'OPENAI_LOGIN_MFA_CHALLENGE_MISSING',
      'OPENAI_LOGIN_MFA_INPUT_REQUIRED',
      'OPENAI_LOGIN_VERIFICATION_UNKNOWN',
      'OPENAI_LOGIN_REGISTRATION_UNSUPPORTED',
      'OPENAI_LOGIN_SESSION_MISSING',
      'OPENAI_LOGIN_FAILED',
      'OPENAI_LOGIN_UNSUPPORTED_PAGE',
      'OPENAI_LOGIN_CALLBACK_NOT_REACHED',
      // Web login startup, email OTP and session completion (openai_login_service/client).
      'OPENAI_LOGIN_START_FAILED',
      'OPENAI_LOGIN_COMPLETE_FAILED',
      'OPENAI_LOGIN_OTP_WAIT_FAILED',
      'OPENAI_LOGIN_OTP_NOT_FOUND',
      'OPENAI_LOGIN_CLIENT_INIT_FAILED',
      'OPENAI_LOGIN_BOOTSTRAP_FAILED',
      'OPENAI_LOGIN_AUTH_PREWARM_FAILED',
      'OPENAI_LOGIN_CSRF_FAILED',
      'OPENAI_LOGIN_CSRF_TOKEN_MISSING',
      'OPENAI_LOGIN_SIGNIN_FAILED',
      'OPENAI_LOGIN_AUTHORIZE_URL_MISSING',
      'OPENAI_LOGIN_AUTHORIZE_CONTINUE_FAILED',
      'OPENAI_LOGIN_FORCE_OTP_FAILED',
      'OPENAI_LOGIN_PASSWORD_CREATE_FAILED',
      'OPENAI_LOGIN_CHALLENGE_REQUIRED',
      'OPENAI_LOGIN_CODE_REQUIRED',
      'OPENAI_LOGIN_EMAIL_OTP_RESEND_FAILED',
      'OPENAI_LOGIN_EMAIL_OTP_VALIDATE_FAILED',
      'OPENAI_LOGIN_PROFILE_COMPLETE_FAILED',
      'OPENAI_LOGIN_SENTINEL_FAILED',
      'OPENAI_LOGIN_SENTINEL_TOKEN_MISSING',
      'OPENAI_LOGIN_SESSION_FETCH_FAILED',
      'OPENAI_LOGIN_ACCESS_TOKEN_MISSING',
      'OPENAI_LOGIN_CALLBACK_FAILED',
      'OPENAI_LOGIN_CALLBACK_REDIRECT_LIMIT',
      'OPENAI_LOGIN_OAUTH_IDENTITY_MISMATCH',
      // OAuth authorization and exchange (openai_login_to_oauth_service/client).
      'OPENAI_LOGIN_TO_OAUTH_AUTHORIZATION_FAILED',
      'OPENAI_LOGIN_TO_OAUTH_CALLBACK_NOT_REACHED',
      'OPENAI_LOGIN_TO_OAUTH_STATE_MISMATCH',
      'OPENAI_LOGIN_TO_OAUTH_TOKEN_EXCHANGE_FAILED',
      'OPENAI_LOGIN_TO_OAUTH_CLOUDFLARE_CHALLENGE',
      'OPENAI_LOGIN_TO_OAUTH_PHONE_VERIFICATION_REQUIRED',
      'OPENAI_LOGIN_TO_OAUTH_MFA_CHALLENGE_REQUIRED',
      'OPENAI_LOGIN_TO_OAUTH_OTP_MAILBOX_REQUIRED',
      'OPENAI_LOGIN_TO_OAUTH_OTP_FAILED',
      'OPENAI_LOGIN_TO_OAUTH_FORCE_OTP_FAILED',
      'OPENAI_LOGIN_TO_OAUTH_WORKSPACE_SELECTION_REQUIRED'
    ])
    return failure?.event?.type === 'error' && typeof failure.reason === 'string'
      && failure.event.reason === failure.reason && reasons.has(failure.reason)
  }

  const runBulkReauth = async (
    target: AccountBulkReauthTarget,
    optionsPayload: AccountBulkReauthConfirmOptions,
    tasks: BulkLoginTask[],
    retrying = false
  ) => {
    const batch = ++bulkLoginBatch
    const isCurrentBatch = () => bulkLoginBatch === batch
    resetBulkWorkspacePreference()
    const creating = target.mode === 'create'
    const total = tasks.length
    const runningMessage = t(creating ? 'admin.accounts.openaiLogin.batchCreate.running' : 'admin.accounts.bulkReauth.running')
    const skippedMessage = t(creating ? 'admin.accounts.openaiLogin.batchCreate.skipped' : 'admin.accounts.bulkReauth.skipped')
    const counts = { success: 0, failed: 0, unknown: 0, skipped: 0 }
    bulkReauthorizing.value = true
    bulkCanceled = false
    bulkControllers.clear()
    bulkSessions.clear()
    bulkLoginTasks.clear()
    const pendingFlows: Promise<void>[] = []
    bulkReauthFlowStates.value = []
    for (const task of tasks) {
      bulkLoginTasks.set(task.taskKey, task)
      rememberBulkLoginSecrets(task.taskKey, [task.credentials?.password, ...bulkTotpSecretVariants(task.credentials?.totp_secret)])
      ensureBulkReauthFlowState(task)
    }
    const taskLog = (task: BulkLoginTask, status: AccountBulkOperationLogItem['status'], message: string): AccountBulkOperationLogItem => ({
      taskKey: task.taskKey,
      accountId: task.accountId,
      mode: task.mode,
      accountName: sanitizeBulkLoginMessage(task.taskKey, task.accountName),
      status,
      message: sanitizeBulkLoginMessage(task.taskKey, message),
      actionAvailable: false,
      detailAvailable: true
    })
    const settings = target.createSettings
    const retryTarget: AccountBulkReauthTarget = {
      mode: target.mode,
      scope: target.scope,
      accountIds: [...target.accountIds],
      scopeLabel: target.scopeLabel,
      targetCount: target.targetCount,
      createSettings: settings ? {
        mode: settings.mode, name: settings.name, mail_provider_id: settings.mail_provider_id,
        proxy_id: settings.proxy_id, oauth_proxy_id: settings.oauth_proxy_id, client_id: settings.client_id,
        concurrency: settings.concurrency, priority: settings.priority, group_ids: [...settings.group_ids],
        ...(settings.extra ? { extra: JSON.parse(JSON.stringify(settings.extra)) as Record<string, unknown> } : {})
      } : undefined
    }
    const retryGeneration = setSingleProgress({
      id: creating ? 'bulk-create' : 'bulk-reauth',
      label: t(creating ? 'admin.accounts.openaiLogin.batchCreate.title' : 'admin.accounts.bulkReauth.action'),
      status: 'running',
      processed: 0,
      total,
      success: 0,
      failed: 0,
      unknown: 0,
      skipped: 0,
      needsAction: 0,
      message: runningMessage,
      logs: tasks.map((task) => taskLog(task, 'running', runningMessage))
    }, {
      operationId: creating ? 'bulk-create' : 'bulk-reauth',
      kind: 'login',
      concurrency: optionsPayload.concurrency,
      target: retryTarget,
      loginOptions: {
        concurrency: optionsPayload.concurrency,
        loginMethod: optionsPayload.loginMethod,
        mailProviderId: optionsPayload.mailProviderId,
        oauthProxyId: optionsPayload.oauthProxyId
      },
      targets: tasks.map((task) => ({
        taskKey: task.taskKey, accountId: task.accountId,
        email: task.mode === 'create' ? task.credentials?.email?.trim() : undefined,
        line: task.sourceLine,
        mailboxId: task.mailboxId
      }))
    }, retrying)

    const settledUnstartedTasks = new Set<AccountBulkLoginTaskKey>()
    const finishUnstarted = (task: BulkLoginTask, status: 'error' | 'skipped', message: string) => {
      if (!isCurrentBatch() || settledUnstartedTasks.has(task.taskKey)) return
      bulkControllers.delete(task.taskKey)
      settledUnstartedTasks.add(task.taskKey)
      if (status === 'error') counts.failed++
      else counts.skipped++
      updateBulkReauthFlowState(task.taskKey, { status })
      upsertProgressLog(taskLog(task, status, message))
      patchBulkReauthProgressCounts(counts)
      releaseBulkLoginCredentials(task)
    }

    try {
      await runWithConcurrency(tasks, optionsPayload.concurrency, async (task) => {
        if (!isCurrentBatch()) return
        if (bulkCanceled || scopeDisposed || task.cancelled) {
          finishUnstarted(task, 'skipped', skippedMessage)
          return
        }
        const controller = new AbortController()
        bulkControllers.set(task.taskKey, controller)
        let path: string | null
        try {
          if (task.mode === 'create') {
            const settings = target.createSettings!
            path = settings.mode === 'create-oauth' ? '/admin/openai/login/create-oauth/stream' : '/admin/openai/login/create/stream'
            task.payload = { ...buildOpenAILoginCreatePayload({
              ...settings,
              mail_provider_id: optionsPayload.mailProviderId,
              oauth_proxy_id: optionsPayload.oauthProxyId
            }, task.credentials!, { loginMethod: optionsPayload.loginMethod ?? 'password_totp', mailboxId: task.mailboxId }) }
          } else {
            const accountId = task.accountId
            if (accountId === undefined || !Number.isSafeInteger(accountId) || accountId <= 0) throw new Error(t('admin.accounts.oauth.authFailed'))
            const account = await loadBulkReauthAccount(accountId, controller.signal)
            if (!isCurrentBatch()) return
            if (bulkCanceled || scopeDisposed || task.cancelled) {
              finishUnstarted(task, 'skipped', skippedMessage)
              return
            }
            if (account.id !== accountId) throw new Error(t('admin.accounts.oauth.authFailed'))
            task.account = { ...account }
            task.accountName = account.name
            path = resolveBulkReauthPath(account)
            if (!path || (!getAccountOwnEmail(account) && optionsPayload.loginMethod !== 'password_totp')) {
              finishUnstarted(task, 'skipped', t(path ? 'admin.accounts.bulkReauth.skippedNoEmail' : 'admin.accounts.bulkReauth.skippedUnsupported'))
              return
            }
            const saved = account.credentials as Record<string, unknown> | undefined
            rememberBulkLoginSecrets(task.taskKey, [typeof saved?.password === 'string' ? saved.password : undefined, ...bulkTotpSecretVariants(typeof saved?.totp_secret === 'string' ? saved.totp_secret : undefined)])
            task.payload = buildBulkReauthPayload(account, optionsPayload.mailProviderId, optionsPayload.oauthProxyId, optionsPayload.loginMethod)
          }
        } catch (error) {
          if (!isCurrentBatch()) return
          if (bulkCanceled || scopeDisposed || task.cancelled) {
            finishUnstarted(task, 'skipped', skippedMessage)
          } else {
            finishUnstarted(task, 'error', getRequestErrorMessage(error, t('admin.accounts.bulkReauth.logFailed')))
          }
          return
        }

        ensureBulkReauthFlowState(task, 'running')
        upsertProgressLog(taskLog(task, 'running', runningMessage))
        let streamSettled = false
        let invalidAccountResult = false
        const isCurrent = () => !streamSettled && isCurrentBatch() && bulkControllers.get(task.taskKey) === controller && !controller.signal.aborted && !scopeDisposed
        let releaseSlot!: () => void
        const waitingForInput = new Promise<void>((resolve) => { releaseSlot = resolve })
        let abortFlow!: () => void
        const aborted = new Promise<never>((_, reject) => {
          abortFlow = () => reject(new DOMException('Authorization canceled', 'AbortError'))
          controller.signal.addEventListener('abort', abortFlow, { once: true })
        })
        const flow = (async () => {
          try {
            const result = await Promise.race([runOpenAILoginFlowStream<{ account: Account }>({
              path,
              payload: task.payload!,
              signal: controller.signal,
              onEvent: (event) => {
                if (!isCurrent()) return
                if (!creating && event.type === 'done' && event.ok !== true) throw new Error(t('admin.accounts.oauth.authFailed'))
                const metadata = event.metadata as { session_id?: string } | undefined
                if (event.session_id || metadata?.session_id) rememberSession(task.taskKey, event.session_id || metadata!.session_id!)
                appendBulkReauthFlowLog(task.taskKey, event)
              },
              onCredentialsRequired: (challenge) => {
                if (!isCurrent()) return
                releaseSlot()
                return waitForUserCredentials(task, challenge)
              },
              onOTPRequired: (sessionId, challenge) => {
                if (!isCurrent()) return
                releaseSlot()
                return waitForUserOTP(task, sessionId, challenge)
              },
              onWorkspaceRequired: (sessionId, workspaces, challenge) => {
                if (!isCurrent()) return
                releaseSlot()
                return waitForUserWorkspaceSelection(task, sessionId, workspaces, challenge)
              }
            }), aborted])
            if (!isCurrent()) throw new DOMException('Authorization canceled', 'AbortError')
            const updatedAccount = result?.account
            if (creating && (!updatedAccount || !Number.isSafeInteger(updatedAccount.id) || updatedAccount.id <= 0)) {
              invalidAccountResult = true
              throw new Error(t('admin.accounts.openaiLogin.batchCreate.invalidResult'))
            }
            if (!creating) {
              const original = task.account
              if (!original || !updatedAccount || updatedAccount.id !== task.accountId ||
                updatedAccount.platform !== original.platform || updatedAccount.type !== original.type ||
                updatedAccount.upstream_protocol !== (original.upstream_protocol ?? 'default') ||
                (updatedAccount.parent_account_id ?? null) !== (original.parent_account_id ?? null) ||
                isUnboundSIWCAccount(updatedAccount)) throw new Error(t('admin.accounts.oauth.authFailed'))
              if (isOpenAISiwcShadow(original) && !canUseAccountInference(updatedAccount)) {
                await syncBulkAccountAfterSuccess(() => updatedAccount, isCurrentBatch)
                throw new Error(t(siwcAuthorizationStatus(updatedAccount) === 'scope_insufficient' ? 'admin.accounts.siwc.scopeInsufficient' : siwcInferenceHintKey(updatedAccount)))
              }
            }
            streamSettled = true
            settleBulkWorkspaceInteractions(task, true)
            resolveBulkReauthNeedsAction(task.taskKey)
            if (creating) task.accountId = result.account.id
            counts.success++
            updateBulkReauthFlowState(task.taskKey, { status: 'success', accountId: task.accountId })
            upsertProgressLog(taskLog(task, 'success', t(creating ? 'admin.accounts.openaiLogin.batchCreate.logSuccess' : 'admin.accounts.bulkReauth.logSuccess')))
            releaseBulkLoginCredentials(task)
            if (updatedAccount) await syncBulkAccountAfterSuccess(() => updatedAccount, isCurrentBatch)
          } catch (error) {
            if (!isCurrentBatch()) return
            streamSettled = true
            settleBulkWorkspaceInteractions(task, false)
            resolveBulkReauthNeedsAction(task.taskKey)
            const unknown = creating && (controller.signal.aborted || !isDefiniteCreateFailure(error))
            const status = unknown ? 'unknown' : 'error'
            if (unknown) counts.unknown++
            else counts.failed++
            updateBulkReauthFlowState(task.taskKey, { status })
            const unknownHint = t(invalidAccountResult ? 'admin.accounts.openaiLogin.batchCreate.invalidResult' : 'admin.accounts.openaiLogin.batchCreate.streamIncomplete')
            const fallback = unknown ? unknownHint : t(creating ? 'admin.accounts.openaiLogin.batchCreate.failed' : 'admin.accounts.bulkReauth.logFailed')
            let errorMessage = creating ? fallback : getRequestErrorMessage(error, fallback)
            const failure = error as { reason?: unknown; event?: { type?: unknown; reason?: unknown; message?: unknown } } | null
            if (creating && failure?.event?.type === 'error' && typeof failure.reason === 'string'
              && failure.event.reason === failure.reason && typeof failure.event.message === 'string') {
              // Redact a trusted terminal message on its own so JSON credentials remain
              // parseable. Raw HTTP bodies/errors have no safe terminal contract.
              errorMessage = sanitizeBulkLoginErrorMessage(task, failure.event.message, fallback, failure.reason)
            }
            const message = controller.signal.aborted
              ? t(creating ? 'admin.accounts.openaiLogin.batchCreate.cancelledUnknown' : 'admin.accounts.openaiLogin.flowLog.canceled')
              : unknown && errorMessage !== unknownHint
                ? `${errorMessage}\n${unknownHint}`
                : errorMessage
            upsertProgressLog(taskLog(task, status, message))
          } finally {
            controller.signal.removeEventListener('abort', abortFlow)
            if (isCurrentBatch()) {
              resolveBulkReauthNeedsAction(task.taskKey)
              bulkControllers.delete(task.taskKey)
              if (creating && getBulkReauthFlowState(task.taskKey)?.status !== 'success') {
                for (const sessionId of bulkSessions.get(task.taskKey) ?? []) void login.cancelSession(sessionId).catch(() => {})
              }
              bulkSessions.delete(task.taskKey)
              updateBulkReauthFlowState(task.taskKey, { credentialsChallenge: undefined, otpSessionId: undefined, otpChallenge: undefined, workspaceSessionId: undefined, workspaceChallenge: undefined, credentialsResolver: undefined, otpResolver: undefined, workspaceResolver: undefined })
              patchBulkReauthProgressCounts(counts)
            }
            releaseBulkLoginCredentials(task)
          }
        })()
        pendingFlows.push(flow)
        await Promise.race([flow, waitingForInput])
      })
      await Promise.all(pendingFlows)
      if (!isCurrentBatch()) return

      const needsAction = progressItems.value[0]?.needsAction ?? 0
      patchSingleProgress({
        status: needsAction > 0 ? 'needs_action' : counts.unknown > 0 ? 'unknown' : (counts.failed > 0 ? 'error' : 'success'),
        processed: counts.success + counts.failed + counts.unknown + counts.skipped,
        total,
        success: counts.success,
        failed: counts.failed,
        unknown: counts.unknown,
        skipped: counts.skipped,
        needsAction,
        message: creating
          ? t('admin.accounts.openaiLogin.batchCreate.completed', { ...counts })
          : needsAction > 0
            ? t('admin.accounts.bulkReauth.needsActionHint')
            : (counts.failed > 0
                ? t('admin.accounts.bulkReauth.partial', { success: counts.success, failed: counts.failed, skipped: counts.skipped })
                : t('admin.accounts.bulkReauth.success', { count: counts.success, skipped: counts.skipped }))
      })
      if (!scopeDisposed && (counts.success > 0 || counts.unknown > 0)) await reloadAfterBulkOperation()
      if (isCurrentBatch() && !creating && target.scope === 'selected' && counts.failed === 0 && needsAction === 0) options.clearSelection()
    } catch (error) {
      if (isCurrentBatch()) throw error
    } finally {
      for (const task of tasks) releaseBulkLoginCredentials(task)
      if (isCurrentBatch()) {
        resetBulkWorkspacePreference()
        bulkReauthorizing.value = false
        finishRetryRound(retryGeneration)
      }
    }
  }

  const reportBulkLoginFailure = () => {
    if (scopeDisposed) return
    appStore.showError(t(progressItems.value[0]?.id === 'bulk-create'
      ? 'admin.accounts.openaiLogin.batchCreate.streamIncomplete'
      : 'admin.accounts.bulkReauth.logFailed'))
  }

  const confirmBulkReauthOptions = (payload: AccountBulkReauthConfirmOptions): boolean => {
    if (scopeDisposed || isBulkOperationRunning.value || options.isExternalOperationRunning?.()) return false
    const target = bulkReauthTarget.value ?? {
      scope: 'selected' as const,
      accountIds: uniquePositiveIds(options.selectedIds.value),
      scopeLabel: t('admin.accounts.bulkActions.selectedScopeLabel', { count: options.selectedIds.value.length }),
      targetCount: options.selectedIds.value.length
    }
    const creating = target.mode === 'create'
    const loginMethod = payload.loginMethod ?? (creating ? 'password_totp' : undefined)
    if (payload.mode && payload.mode !== (creating ? 'create' : 'reauth')) return false
    if (creating && (!target.createSettings || !payload.rows?.length)) return false
    if (creating && loginMethod === 'email_otp' && target.createSettings!.mode !== 'create-login') return false
    if (!creating && target.accountIds.length === 0) return false
    const seen = new Set<string>()
    if (creating && payload.rows!.some((row) => {
      const email = row.email.trim().toLowerCase()
      if (!Number.isInteger(row.line) || row.line < 1 || !/^[^\s@,]+@[^\s@,]+\.[^\s@,]+$/.test(email) || seen.has(email)) return true
      if (loginMethod === 'password_totp' && (!('password' in row) || !row.password || !row.totp_secret.trim())) return true
      if ('mailbox_id' in row && row.mailbox_id !== undefined && (!Number.isSafeInteger(row.mailbox_id) || row.mailbox_id <= 0)) return true
      seen.add(email)
      return false
    })) return false
    const tasks: BulkLoginTask[] = creating
      ? payload.rows!.map((row, index) => ({
          taskKey: `bulk-create:${bulkLoginBatch + 1}:${row.line}:${index}`,
          mode: 'create',
          accountName: target.createSettings!.name?.trim() || row.email.trim(),
          sourceLine: row.line,
          mailboxId: loginMethod === 'email_otp' && 'mailbox_id' in row ? row.mailbox_id : undefined,
          credentials: loginMethod === 'password_totp' && 'password' in row
            ? { email: row.email.trim(), password: row.password, totp_secret: row.totp_secret, totp_mode: row.totp_mode }
            : { email: row.email.trim() },
          secrets: new Set<string>()
        }))
      : target.accountIds.map((accountId) => ({ taskKey: accountId, mode: 'reauth', accountId, accountName: '', secrets: new Set<string>() }))
    showBulkReauthOptions.value = false
    bulkReauthTarget.value = null
    void runBulkReauth(target, {
      loginMethod,
      mailProviderId: payload.mailProviderId,
      oauthProxyId: payload.oauthProxyId,
      concurrency: clampBulkOperationConcurrency(payload.concurrency)
    }, tasks).catch(reportBulkLoginFailure)
    return true
  }

  const startBulkCreate = (
    settings: OpenAILoginCreateSettings,
    rows: OpenAILoginBatchRow[],
    concurrency = DEFAULT_BULK_OPERATION_CONCURRENCY,
    loginMethod: OpenAILoginMethod = 'password_totp'
  ): boolean => {
    if (scopeDisposed || isBulkOperationRunning.value || options.isExternalOperationRunning?.()) return false
    const previousTarget = bulkReauthTarget.value
    bulkReauthTarget.value = buildBulkCreateTarget(settings)
    const accepted = confirmBulkReauthOptions({
      mode: 'create',
      rows,
      loginMethod,
      mailProviderId: settings.mail_provider_id ?? null,
      oauthProxyId: settings.oauth_proxy_id ?? null,
      concurrency
    })
    if (!accepted) bulkReauthTarget.value = previousTarget
    return accepted
  }

  const reportBulkRetryFailure = () => {
    if (!scopeDisposed) appStore.showError(t('admin.accounts.bulkActions.retryError'))
  }

  const retryBulkOperation = (operationId: string): boolean => {
    const state = bulkOperationRetryState.value
    const context = operationRetryContext.value
    if (!context || !state.canRetry || state.operationId !== operationId) return false
    const keys = new Set(getRetryableProgressLogs().map((log) => log.taskKey ?? log.accountId))
    if (context.kind === 'login') {
      const targets = context.targets.filter((target) => keys.has(target.taskKey))
      const creating = context.operationId === 'bulk-create'
      if (!targets.length || (creating && (!context.target.createSettings || targets.some((target) => !target.email)))) return false
      const tasks: BulkLoginTask[] = targets.map((target, index) => creating
        ? {
            taskKey: `bulk-create:${bulkLoginBatch + 1}:${target.line ?? index + 1}:${index}`,
            mode: 'create',
            accountName: context.target.createSettings!.name?.trim() || target.email!,
            sourceLine: target.line,
            mailboxId: target.mailboxId,
            retryEmail: target.email!,
            credentials: context.loginOptions.loginMethod === 'email_otp'
              ? { email: target.email! }
              : { email: target.email!, totp_mode: 'auto' },
            secrets: new Set<string>()
          }
        : { taskKey: target.accountId!, accountId: target.accountId!, mode: 'reauth', accountName: '', secrets: new Set<string>() })
      void runBulkReauth({
        ...context.target,
        accountIds: creating ? [] : targets.map((target) => target.accountId!),
        targetCount: tasks.length
      }, {
        ...context.loginOptions,
        loginMethod: context.loginOptions.loginMethod ?? (creating ? 'password_totp' : undefined)
      }, tasks, true).catch(reportBulkRetryFailure)
    } else {
      const accountIds = context.accountIds.filter((id) => keys.has(id))
      if (!accountIds.length) return false
      switch (context.kind) {
        case 'refreshTokens':
          void runTokenRefresh(accountIds, context.concurrency, true).catch(reportBulkRetryFailure)
          break
        case 'refreshUsage':
          void runUsageRefresh(accountIds, context.concurrency, true).catch(reportBulkRetryFailure)
          break
        case 'setPrivacy':
          void runSetPrivacy(accountIds, context.concurrency, true).catch(reportBulkRetryFailure)
          break
      }
    }
    return true
  }

  const toggleSchedulingFiltered = async (schedulable: boolean) => {
    if (isBulkOperationRunning.value) return
    updatingFilteredScheduling.value = true
    try {
      const filters = options.buildFilters()
      const result = await adminAPI.accounts.bulkUpdate({ filters, schedulable })
      const success = Number.isFinite(result.success) ? result.success : 0
      const failed = Number.isFinite(result.failed) ? result.failed : 0

      if (success === 0 && failed === 0) {
        appStore.showError(t('admin.accounts.bulkSchedulableResultUnknown'))
        return
      }
      if (failed > 0) {
        appStore.showError(t('admin.accounts.bulkSchedulablePartial', { success, failed }))
      } else {
        appStore.showSuccess(t(schedulable ? 'admin.accounts.bulkSchedulableEnabled' : 'admin.accounts.bulkSchedulableDisabled', { count: success }))
      }
      if (success > 0) {
        await reloadAfterBulkOperation()
      }
    } catch (error) {
      appStore.showError(getRequestErrorMessage(error, t('admin.accounts.bulkSchedulableResultUnknown')))
    } finally {
      updatingFilteredScheduling.value = false
    }
  }

  const closeOperationOptions = () => {
    if (isBulkOperationRunning.value) return
    showOperationOptions.value = false
    operationOptionsTarget.value = null
  }

  const confirmOperationOptions = async (concurrency: number) => {
    if (isBulkOperationRunning.value) return
    const target = operationOptionsTarget.value
    if (!target) return

    const resolvedConcurrency = clampBulkOperationConcurrency(concurrency)
    showOperationOptions.value = false
    operationOptionsTarget.value = null

    if (target.kind === 'refreshTokens') {
      resolvingFilteredTargets.value = true
      try {
        target.accountIds = await deduplicateTokenRefreshTargets(target.accountIds)
      } catch (error) {
        appStore.showError(getRequestErrorMessage(error, t('admin.accounts.bulkActions.refreshUsageWindowPrepareFailed')))
        return
      } finally {
        resolvingFilteredTargets.value = false
      }
    }

    switch (target.kind) {
      case 'refreshTokens':
        await runTokenRefresh(target.accountIds, resolvedConcurrency)
        break
      case 'refreshUsage':
        await runUsageRefresh(target.accountIds, resolvedConcurrency)
        break
      case 'setPrivacy':
        await runSetPrivacy(target.accountIds, resolvedConcurrency)
        break
      default:
        break
    }
  }

  const handleBulkUpdated = async () => {
    showBulkEdit.value = false
    bulkEditTarget.value = null
    options.clearSelection()
    await reloadAfterBulkOperation()
  }

  return {
    shadowCreationTarget,
    creatingShadows,
    openShadowCreationSelected,
    cancelShadowCreation,
    confirmShadowCreation,
    showBulkEdit,
    bulkEditTarget,
    showBatchTest,
    batchTestAccountIds,
    batchTestScope,
    batchTestingAccounts,
    showOperationOptions,
    operationOptionsTarget,
    operationOptionsView,
    refreshingTokens,
    refreshingUsageWindows,
    settingPrivacy,
    updatingFilteredScheduling,
    bulkReauthorizing,
    resolvingFilteredTargets,
    isBulkOperationRunning,
    progressItems,
    visibleProgressItems,
    cancelableLoginProgressItem,
    bulkOperationRetryState,
    retryBulkOperation,
    dismissProgressItem,
    dismissAllProgressItems,
    showBulkReauthOptions,
    bulkReauthTarget,
    bulkReauthOptionsView,
    bulkReauthFlowStates,
    bulkReauthAuthorizationState,
    openBulkEditSelected,
    openBulkEditFiltered,
    refreshBulkEditCapabilities,
    openBatchTestSelected,
    openBatchTestFiltered,
    closeBatchTest,
    handleBatchTestRunningChange,
    handleBatchTestCompleted,
    closeOperationOptions,
    confirmOperationOptions,
    refreshTokensSelected,
    refreshUsageSelected,
    refreshUsageFiltered,
    openBulkReauthSelected,
    openBulkReauthFiltered,
    openBulkCreateOptions,
    startBulkCreate,
    closeBulkReauthOptions,
    confirmBulkReauthOptions,
    openBulkReauthAuthorization,
    closeBulkReauthAuthorization,
    submitBulkReauthOTP,
    submitBulkReauthWorkspace,
    submitBulkReauthCredentials,
    cancelBulkReauthAccount,
    cancelBulkReauth,
    toggleSchedulingFiltered,
    setPrivacySelected,
    handleBulkUpdated
  }
}
