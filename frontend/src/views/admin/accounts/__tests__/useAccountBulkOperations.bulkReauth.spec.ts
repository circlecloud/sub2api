import { defineComponent, nextTick, ref, watch } from 'vue'
import { flushPromises, mount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'

import { useAccountBulkOperations } from '../useAccountBulkOperations'
import type { Account } from '@/types'
import { adminAPI } from '@/api/admin'

const {
  resolveBulkUpdateTargetsMock,
  getByIdMock,
  runOpenAILoginFlowStreamMock,
  apiPostMock,
  showErrorMock
} = vi.hoisted(() => ({
  resolveBulkUpdateTargetsMock: vi.fn(),
  getByIdMock: vi.fn(),
  runOpenAILoginFlowStreamMock: vi.fn(),
  apiPostMock: vi.fn(),
  showErrorMock: vi.fn()
}))

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string, params?: Record<string, string | number>) => params ? `${key}:${JSON.stringify(params)}` : key
    })
  }
})

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({
    showError: showErrorMock,
    showSuccess: vi.fn()
  })
}))

vi.mock('@/api/admin', () => ({
  adminAPI: {
    accounts: {
      resolveBulkUpdateTargets: resolveBulkUpdateTargetsMock,
      getById: getByIdMock,
      createSparkShadow: vi.fn(),
      createExcelShadow: vi.fn(),
      refreshCredentials: vi.fn(),
      getUsage: vi.fn(),
      setPrivacy: vi.fn(),
      bulkUpdate: vi.fn(),
      previewBulkUpdateTargets: vi.fn()
    }
  }
}))

vi.mock('@/api/client', () => ({
  apiClient: {
    post: apiPostMock
  }
}))

vi.mock('@/composables/useOpenAILoginFlowStream', () => ({
  runOpenAILoginFlowStream: runOpenAILoginFlowStreamMock
}))

const makeAccount = (overrides: Partial<Account> = {}): Account => ({
  id: 1,
  name: 'login@example.com',
  platform: 'openai',
  type: 'web',
  status: 'active',
  schedulable: true,
  proxy_id: null,
  credentials: { email: 'login@example.com', mail_provider_id: 5, mailbox_id: 50 },
  created_at: '',
  updated_at: '',
  ...overrides
} as Account)

const mountHarness = (
  accounts: Account[],
  selectedIds = accounts.map((account) => account.id),
  externalRunning = ref(false),
  onUpdated?: (account: Account) => void | Promise<void>
) => {
  const exposed: { bulk?: ReturnType<typeof useAccountBulkOperations>; clearSelection: ReturnType<typeof vi.fn>; reload: ReturnType<typeof vi.fn>; updated: Account[] } = {
    clearSelection: vi.fn(),
    reload: vi.fn(),
    updated: []
  }
  const Harness = defineComponent({
    setup() {
      const selected = ref(selectedIds)
      const bulk = useAccountBulkOperations({
        selectedIds: selected,
        selectedPlatforms: ref([]),
        selectedTypes: ref([]),
        buildFilters: () => ({ platform: 'openai' }),
        clearSelection: exposed.clearSelection,
        reload: exposed.reload,
        onBulkAccountUpdated: (account) => {
          exposed.updated.push(account)
          return onUpdated?.(account)
        },
        getLoadedAccount: (id) => accounts.find((account) => account.id === id),
        isExternalOperationRunning: () => externalRunning.value
      })
      exposed.bulk = bulk
      return bulk
    },
    template: '<div />'
  })
  const wrapper = mount(Harness)
  return { ...exposed, wrapper } as Required<typeof exposed> & { wrapper: typeof wrapper }
}

describe('useAccountBulkOperations shadow creation', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    vi.mocked(adminAPI.accounts.createSparkShadow).mockReset().mockResolvedValue(makeAccount({ id: 999 }))
    vi.mocked(adminAPI.accounts.createExcelShadow).mockReset().mockResolvedValue(makeAccount({ id: 998 }))
    getByIdMock.mockReset()
  })

  it.each(['spark', 'excel'] as const)('checks mixed eligibility without a Pro restriction: %s', async kind => {
    const accounts = [
      makeAccount({ id: 1, type: 'oauth', parent_account_id: null, credentials: { plan_type: 'free' } }),
      makeAccount({ id: 2, type: 'web', parent_account_id: null }),
      makeAccount({ id: 3, type: 'apikey', parent_account_id: null }),
      makeAccount({ id: 4, platform: 'anthropic', type: 'oauth', parent_account_id: null }),
      makeAccount({ id: 5, type: 'oauth', parent_account_id: 1, quota_dimension: 'spark' }),
      makeAccount({ id: 6, type: 'oauth', parent_account_id: 1, upstream_protocol: 'excel' })
    ]
    const harness = mountHarness(accounts)
    expect(harness.bulk.openShadowCreationSelected(kind)).toBe(true)
    expect(adminAPI.accounts.createSparkShadow).not.toHaveBeenCalled()
    await harness.bulk.confirmShadowCreation()
    expect(harness.bulk.progressItems.value[0]).toMatchObject({ total: 6, processed: 6, success: kind === 'spark' ? 1 : 2, failed: 0, skipped: kind === 'spark' ? 5 : 4 })
    expect(harness.reload).toHaveBeenCalledTimes(1)
    expect(harness.updated).toEqual([])
  })

  it.each(['spark', 'excel'] as const)('continues after failures and only skips explicit duplicate reasons: %s', async kind => {
    const accounts = [1, 2, 3, 4, 5, 6].map(id => makeAccount({ id, type: 'oauth', parent_account_id: null }))
    const create = vi.mocked(kind === 'spark' ? adminAPI.accounts.createSparkShadow : adminAPI.accounts.createExcelShadow)
    create.mockRejectedValueOnce({ response: { status: 409, data: { reason: `${kind.toUpperCase()}_SHADOW_ALREADY_EXISTS` } } })
      .mockRejectedValueOnce({ status: 409, reason: 'PARENT_CHANGED' })
      .mockRejectedValueOnce(new Error('network'))
      .mockRejectedValueOnce({ reason: `${kind.toUpperCase()}_SHADOW_ALREADY_EXISTS` })
      .mockRejectedValueOnce({ response: { status: 409, data: {} } })
    const harness = mountHarness(accounts)
    harness.bulk.openShadowCreationSelected(kind)
    await harness.bulk.confirmShadowCreation()
    expect(create).toHaveBeenCalledTimes(6)
    expect(harness.bulk.progressItems.value[0]).toMatchObject({ status: 'error', total: 6, processed: 6, success: 1, failed: 3, skipped: 2 })
    expect(harness.bulk.progressItems.value[0].logs).toHaveLength(6)
    expect(harness.reload).toHaveBeenCalledTimes(1)
  })

  it('freezes and deduplicates cross-page targets, fetches missing details and serializes confirmation', async () => {
    let finish!: (account: Account) => void
    vi.mocked(adminAPI.accounts.createExcelShadow).mockImplementationOnce(() => new Promise(resolve => { finish = resolve }))
    getByIdMock.mockImplementation(async id => makeAccount({ id, type: 'oauth', parent_account_id: null }))
    const selectedIds = [1, 2, 2, 3]
    const harness = mountHarness([makeAccount({ id: 1, type: 'oauth', parent_account_id: null })], selectedIds)
    harness.bulk.openShadowCreationSelected('excel')
    selectedIds.splice(0, selectedIds.length, 44)
    expect(harness.bulk.openShadowCreationSelected('spark')).toBe(false)
    const proxy = { proxy_id: 9, proxy_pool_config: { count: 0, concurrency: 256 } }
    const running = harness.bulk.confirmShadowCreation(proxy)
    proxy.proxy_pool_config.count = 99
    await harness.bulk.confirmShadowCreation()
    await harness.bulk.refreshUsageSelected()
    harness.bulk.openBulkEditSelected()
    await nextTick()
    expect(harness.bulk.showOperationOptions.value).toBe(false)
    expect(harness.bulk.showBulkEdit.value).toBe(false)
    expect(getByIdMock.mock.calls.map(call => call[0])).toEqual([2, 3])
    expect(adminAPI.accounts.createExcelShadow).toHaveBeenCalledTimes(3)
    for (const call of vi.mocked(adminAPI.accounts.createExcelShadow).mock.calls) {
      expect(call[1]).toEqual({ name: 'login@example.com (Excel)', proxy_id: 9, proxy_pool_config: { count: 0, concurrency: 256 } })
    }
    expect(harness.reload).not.toHaveBeenCalled()
    harness.bulk.cancelShadowCreation()
    expect(harness.bulk.shadowCreationTarget.value).not.toBeNull()
    finish(makeAccount({ id: 999 }))
    await running
    expect(harness.bulk.progressItems.value[0]).toMatchObject({ total: 3, success: 3, processed: 3 })
    expect(harness.reload).toHaveBeenCalledTimes(1)
    expect(harness.bulk.isBulkOperationRunning.value).toBe(false)
    expect(harness.updated).toEqual([])
  })

  it('records a missing-detail failure, continues other IDs and explicitly selects no proxy', async () => {
    getByIdMock.mockRejectedValueOnce(new Error('detail unavailable')).mockResolvedValueOnce(makeAccount({ id: 2, type: 'oauth' }))
    const harness = mountHarness([], [1, 2])
    harness.bulk.openShadowCreationSelected('excel')
    await harness.bulk.confirmShadowCreation()
    expect(adminAPI.accounts.createExcelShadow).toHaveBeenCalledTimes(1)
    expect(adminAPI.accounts.createExcelShadow).toHaveBeenCalledWith(2, { name: 'login@example.com (Excel)', proxy_id: 0 })
    expect(harness.bulk.progressItems.value[0]).toMatchObject({ processed: 2, success: 1, failed: 1 })
    expect(harness.reload).toHaveBeenCalledTimes(1)
  })

  it('cancels without creating or refreshing', async () => {
    const harness = mountHarness([], [1])
    harness.bulk.openShadowCreationSelected('spark')
    harness.bulk.cancelShadowCreation()
    await harness.bulk.confirmShadowCreation()
    expect(harness.reload).not.toHaveBeenCalled()
    expect(adminAPI.accounts.createSparkShadow).not.toHaveBeenCalled()
    expect(harness.bulk.isBulkOperationRunning.value).toBe(false)
  })
})

const makeCreateSettings = (overrides: Partial<OpenAILoginCreateSettings> = {}): OpenAILoginCreateSettings => ({
  mode: 'create-login',
  proxy_id: 11,
  oauth_proxy_id: 12,
  client_id: 'web-client',
  concurrency: 8,
  priority: 3,
  group_ids: [4, 5],
  ...overrides
})

const makeCredentialRow = (line = 1): OpenAILoginCredentialRow => ({
  line,
  email: `new-${line}@example.com`,
  password: ` private-${line} + / `,
  totp_secret: 'jbsw y3dp ehpk 3pxp',
  totp_mode: 'auto'
})

const createOptions = (rows = [makeCredentialRow()]) => ({
  mode: 'create' as const,
  rows,
  mailProviderId: 7,
  oauthProxyId: 9,
  concurrency: 1
})

const streamFailure = (reason: string, message = reason) => Object.assign(new Error(message), {
  reason,
  event: { type: 'error', reason, message }
})

describe('useAccountBulkOperations bulk create', () => {
  beforeEach(() => {
    getByIdMock.mockReset()
    runOpenAILoginFlowStreamMock.mockReset()
    apiPostMock.mockReset().mockResolvedValue({})
    showErrorMock.mockReset()
  })

  it.each(['create-login', 'create-oauth'] as const)('starts inline %s and accepts an existing account ID without opening options', async (mode) => {
    const existingAccount = makeAccount({ id: 500, type: mode === 'create-oauth' ? 'oauth' : 'web' })
    const harness = mountHarness([existingAccount], [])
    const settings = makeCreateSettings({ mode, mail_provider_id: 7 })
    const rows = [makeCredentialRow()]
    const visibility: boolean[] = []
    const stop = watch(harness.bulk.showBulkReauthOptions, value => visibility.push(value), { flush: 'sync' })

    expect(harness.bulk.startBulkCreate(settings, rows, 1)).toBe(true)
    expect(harness.bulk.startBulkCreate(settings, rows, 1)).toBe(false)
    expect(harness.bulk.showBulkReauthOptions.value).toBe(false)
    expect(visibility).not.toContain(true)
    expect(runOpenAILoginFlowStreamMock.mock.calls[0][0]).toMatchObject({
      path: mode === 'create-oauth' ? '/admin/openai/login/create-oauth/stream' : '/admin/openai/login/create/stream',
      payload: { concurrency: 8, priority: 3, group_ids: [4, 5], oauth_proxy_id: 12, mail_provider_id: 7, login_method: 'password_totp' }
    })
    await flushPromises()
    expect(rows[0].password).toBe(' private-1 + / ')
    expect(visibility).not.toContain(true)
    stop()
    harness.wrapper.unmount()
  })

  it('rejects invalid inline creation without changing the source rows or opening options', () => {
    const harness = mountHarness([])
    const settings = makeCreateSettings()
    const rows = [{ ...makeCredentialRow(), email: 'invalid' }]
    expect(harness.bulk.startBulkCreate(settings, [], 5)).toBe(false)
    expect(harness.bulk.startBulkCreate(settings, rows, 5)).toBe(false)
    expect(harness.bulk.bulkReauthTarget.value).toBeNull()
    expect(harness.bulk.showBulkReauthOptions.value).toBe(false)
    expect(rows[0]).toMatchObject({ email: 'invalid', password: ' private-1 + / ' })
    expect(runOpenAILoginFlowStreamMock).not.toHaveBeenCalled()
    harness.wrapper.unmount()
  })

  it.each(['create-login', 'create-oauth'] as const)('creates %s rows with stable task keys and independent account/scheduler concurrency', async (mode) => {
    const harness = mountHarness([])
    const settings = makeCreateSettings({ mode })
    const rows = [makeCredentialRow(2), makeCredentialRow(4)]
    const finish: Array<() => void> = []
    runOpenAILoginFlowStreamMock.mockImplementation((options: RunOpenAILoginFlowStreamOptions) => new Promise((resolve) => {
      const id = 200 + finish.length
      finish.push(() => resolve({ account: makeAccount({ id, name: String(options.payload?.email) }) }))
    }))
    harness.bulk.openBulkCreateOptions(settings)
    settings.group_ids.push(99)
    settings.concurrency = 99
    expect(harness.bulk.bulkReauthOptionsView.value).toMatchObject({ mode: 'create', createSettings: { concurrency: 8, group_ids: [4, 5] } })
    expect(harness.bulk.confirmBulkReauthOptions(createOptions(rows))).toBe(true)
    expect(harness.bulk.confirmBulkReauthOptions(createOptions(rows))).toBe(false)
    expect(runOpenAILoginFlowStreamMock).toHaveBeenCalledTimes(1)
    expect(getByIdMock).not.toHaveBeenCalled()
    const taskKeys = harness.bulk.bulkReauthFlowStates.value.map((state) => state.taskKey)
    expect(new Set(taskKeys).size).toBe(2)
    expect(taskKeys[0]).toMatch(/^bulk-create:\d+:2:/)
    expect(taskKeys[1]).toMatch(/^bulk-create:\d+:4:/)
    expect(harness.bulk.bulkReauthFlowStates.value.every((state) => state.accountId === undefined)).toBe(true)
    expect(runOpenAILoginFlowStreamMock.mock.calls[0][0]).toMatchObject({
      path: mode === 'create-oauth' ? '/admin/openai/login/create-oauth/stream' : '/admin/openai/login/create/stream',
      payload: {
        email: rows[0].email,
        name: rows[0].email,
        password: { password: rows[0].password },
        totp_secret: 'JBSWY3DPEHPK3PXP',
        login_method: 'password_totp',
        proxy_id: 11,
        oauth_proxy_id: 9,
        mail_provider_id: 7,
        concurrency: 8,
        priority: 3,
        group_ids: [4, 5]
      }
    })
    expect(runOpenAILoginFlowStreamMock.mock.calls[0][0].payload.mailbox_id).toBeUndefined()
    expect(runOpenAILoginFlowStreamMock.mock.calls[0][0].payload.client_id).toBe(mode === 'create-login' ? 'web-client' : undefined)
    finish[0]()
    await flushPromises()
    expect(runOpenAILoginFlowStreamMock).toHaveBeenCalledTimes(2)
    finish[1]()
    await flushPromises()
    expect(harness.bulk.progressItems.value[0]).toMatchObject({ id: 'bulk-create', success: 2, failed: 0, unknown: 0, processed: 2 })
    expect(harness.bulk.bulkReauthFlowStates.value.map((state) => state.taskKey)).toEqual(taskKeys)
    expect(harness.bulk.bulkReauthFlowStates.value.map((state) => state.accountId)).toEqual([200, 201])
    expect(harness.bulk.progressItems.value[0].logs?.map((log) => log.taskKey)).toEqual(taskKeys)
    expect(harness.reload).toHaveBeenCalledTimes(1)
    expect(harness.clearSelection).not.toHaveBeenCalled()
  })

  it('accepts only valid rows and preserves the create options snapshot until acceptance', () => {
    const harness = mountHarness([])
    harness.bulk.openBulkCreateOptions(makeCreateSettings())
    expect(harness.bulk.confirmBulkReauthOptions(createOptions([]))).toBe(false)
    expect(harness.bulk.confirmBulkReauthOptions(createOptions([makeCredentialRow(), makeCredentialRow()]))).toBe(false)
    expect(harness.bulk.confirmBulkReauthOptions(createOptions([{ ...makeCredentialRow(), email: 'invalid' }]))).toBe(false)
    expect(harness.bulk.showBulkReauthOptions.value).toBe(true)
    expect(runOpenAILoginFlowStreamMock).not.toHaveBeenCalled()
    harness.bulk.closeBulkReauthOptions()
    expect(harness.bulk.bulkReauthTarget.value).toBeNull()
  })

  it('releases an OTP waiting slot, keeps the batch pending, and retries only the challenge', async () => {
    const harness = mountHarness([])
    runOpenAILoginFlowStreamMock.mockImplementation(async (options: RunOpenAILoginFlowStreamOptions) => {
      const first = options.payload?.email === 'new-1@example.com'
      if (first) await options.onOTPRequired?.('session-first', { session_id: 'session-first', challenge_id: 'otp-first', verification_type: 'totp' })
      return { account: makeAccount({ id: first ? 301 : 302 }) }
    })
    harness.bulk.openBulkCreateOptions(makeCreateSettings())
    expect(harness.bulk.confirmBulkReauthOptions(createOptions([makeCredentialRow(1), makeCredentialRow(2)]))).toBe(true)
    await flushPromises()
    expect(runOpenAILoginFlowStreamMock).toHaveBeenCalledTimes(2)
    expect(harness.bulk.bulkReauthorizing.value).toBe(true)
    expect(harness.bulk.progressItems.value[0]).toMatchObject({ success: 1, needsAction: 1, processed: 1 })
    const taskKey = harness.bulk.bulkReauthFlowStates.value[0].taskKey!
    harness.bulk.openBulkReauthAuthorization(taskKey)
    expect(harness.bulk.bulkReauthAuthorizationState.value).toMatchObject({ taskKey, mode: 'create', accountId: undefined })
    apiPostMock.mockRejectedValueOnce(new Error('invalid code 654321')).mockResolvedValue({})
    await harness.bulk.submitBulkReauthOTP(taskKey, '654321')
    expect(harness.bulk.bulkReauthAuthorizationState.value?.otpError).not.toContain('654321')
    expect(harness.bulk.bulkReauthAuthorizationState.value?.status).toBe('needs_action')
    await harness.bulk.submitBulkReauthOTP(taskKey, '123456')
    await flushPromises()
    expect(runOpenAILoginFlowStreamMock).toHaveBeenCalledTimes(2)
    expect(harness.bulk.progressItems.value[0]).toMatchObject({ success: 2, needsAction: 0 })
    expect(apiPostMock).toHaveBeenNthCalledWith(2, '/admin/openai/login/sessions/session-first/submit-otp', { code: '123456', challenge_id: 'otp-first', verification_type: 'totp' }, { signal: expect.any(AbortSignal) })
    expect(harness.bulk.bulkReauthorizing.value).toBe(false)
  })

  it('uses creation workspace selection without matching an existing account', async () => {
    const harness = mountHarness([])
    runOpenAILoginFlowStreamMock.mockImplementation(async (options: RunOpenAILoginFlowStreamOptions) => {
      await options.onWorkspaceRequired?.('create-workspace', [{ id: 'personal', name: 'Personal' }, { id: 'team', name: 'Team' }], { session_id: 'create-workspace', challenge_id: 'workspace-choice' })
      return { account: makeAccount({ id: 401 }) }
    })
    harness.bulk.openBulkCreateOptions(makeCreateSettings({ name: 'Custom Team' }))
    harness.bulk.confirmBulkReauthOptions(createOptions())
    await flushPromises()
    const state = harness.bulk.bulkReauthFlowStates.value[0]
    expect(state).toMatchObject({ mode: 'create', accountId: undefined, defaultWorkspaceId: 'personal', status: 'needs_action' })
    expect(apiPostMock).not.toHaveBeenCalled()
    expect(runOpenAILoginFlowStreamMock.mock.calls[0][0].payload.name).toBe('Custom Team')
    await harness.bulk.submitBulkReauthWorkspace(state.taskKey!, 'team')
    await flushPromises()
    expect(apiPostMock).toHaveBeenCalledWith('/admin/openai/login/sessions/create-workspace/select-workspace', { workspace_id: 'team', challenge_id: 'workspace-choice' }, { signal: expect.any(AbortSignal) })
    expect(harness.bulk.progressItems.value[0].success).toBe(1)
  })

  it.each([
    ['pre-persistence validation', streamFailure('OPENAI_LOGIN_INVALID_EMAIL'), 'error', 1, 0],
    ['generic server failure', streamFailure('INTERNAL_SERVER_ERROR'), 'unknown', 0, 1],
    ['connection interruption after result', streamFailure('OPENAI_LOGIN_CONNECTION_INTERRUPTED'), 'unknown', 0, 1],
    ['unstructured failure', new Error('Request failed'), 'unknown', 0, 1],
    ['untrusted reason', Object.assign(new Error('invalid'), { reason: 'OPENAI_LOGIN_INVALID_EMAIL' }), 'unknown', 0, 1],
    ['mismatched terminal reason', Object.assign(streamFailure('OPENAI_LOGIN_PASSWORD_REJECTED'), { reason: 'OPENAI_LOGIN_TOTP_REJECTED' }), 'unknown', 0, 1],
    ['nonterminal event', Object.assign(new Error('login log failed'), { reason: 'OPENAI_LOGIN_PASSWORD_REJECTED', event: { type: 'log', reason: 'OPENAI_LOGIN_PASSWORD_REJECTED' } }), 'unknown', 0, 1],
    ['unrecognized reason suffix', streamFailure('OPENAI_LOGIN_PASSWORD_REJECTED_UNKNOWN'), 'unknown', 0, 1]
  ] as const)('classifies %s while leaving creation retry to the user', async (label, failure, status, failed, unknown) => {
    const harness = mountHarness([])
    runOpenAILoginFlowStreamMock.mockRejectedValue(failure)
    harness.bulk.openBulkCreateOptions(makeCreateSettings())
    expect(harness.bulk.confirmBulkReauthOptions(createOptions())).toBe(true)
    await flushPromises()
    expect(harness.bulk.progressItems.value[0]).toMatchObject({ success: 0, failed, unknown, processed: 1 })
    expect(harness.bulk.bulkReauthFlowStates.value[0].status).toBe(status)
    expect(runOpenAILoginFlowStreamMock).toHaveBeenCalledTimes(1)
    expect(harness.reload).toHaveBeenCalledTimes(unknown ? 1 : 0)
  })

  it.each([undefined, {}, { account: { id: 0 } }, { account: { id: -1 } }, { account: { id: '5' } }])('requires a real account ID in a completed create result: %j', async (result) => {
    const harness = mountHarness([])
    runOpenAILoginFlowStreamMock.mockResolvedValue(result)
    harness.bulk.openBulkCreateOptions(makeCreateSettings())
    harness.bulk.confirmBulkReauthOptions(createOptions())
    await flushPromises()
    expect(harness.bulk.progressItems.value[0]).toMatchObject({ success: 0, failed: 0, unknown: 1 })
    expect(harness.bulk.bulkReauthFlowStates.value[0].accountId).toBeUndefined()
    expect(harness.updated).toEqual([])
    expect(harness.reload).toHaveBeenCalledTimes(1)
  })

  it('cancels only one submitted row and lets other rows finish', async () => {
    const harness = mountHarness([])
    runOpenAILoginFlowStreamMock.mockImplementation(async (options: RunOpenAILoginFlowStreamOptions) => {
      if (options.payload?.email === 'new-1@example.com') await options.onCredentialsRequired?.({ session_id: 'cancel-first', challenge_id: 'first-challenge' })
      return { account: makeAccount({ id: 501 }) }
    })
    harness.bulk.openBulkCreateOptions(makeCreateSettings())
    harness.bulk.confirmBulkReauthOptions(createOptions([makeCredentialRow(1), makeCredentialRow(2)]))
    await flushPromises()
    const firstKey = harness.bulk.bulkReauthFlowStates.value[0].taskKey!
    harness.bulk.openBulkReauthAuthorization(firstKey)
    harness.bulk.closeBulkReauthAuthorization()
    await flushPromises()
    expect(harness.bulk.progressItems.value[0]).toMatchObject({ success: 1, unknown: 1, failed: 0, needsAction: 0 })
    expect(apiPostMock).toHaveBeenCalledWith('/admin/openai/login/sessions/cancel-first/cancel', {})
    expect(harness.bulk.bulkReauthFlowStates.value[0]).toMatchObject({ status: 'unknown', credentialsChallenge: undefined, credentialsResolver: undefined })
    expect(harness.bulk.bulkReauthFlowStates.value[1].status).toBe('success')
  })

  it('cancels a queued row before submitting its create request', async () => {
    const harness = mountHarness([])
    let complete!: () => void
    runOpenAILoginFlowStreamMock.mockImplementation(() => new Promise((resolve) => {
      complete = () => resolve({ account: makeAccount({ id: 550 }) })
    }))
    harness.bulk.openBulkCreateOptions(makeCreateSettings())
    harness.bulk.confirmBulkReauthOptions(createOptions([makeCredentialRow(1), makeCredentialRow(2)]))
    const queuedKey = harness.bulk.bulkReauthFlowStates.value[1].taskKey!
    harness.bulk.cancelBulkReauthAccount(queuedKey)
    expect(harness.bulk.bulkReauthFlowStates.value[1].status).toBe('skipped')
    complete()
    await flushPromises()
    expect(runOpenAILoginFlowStreamMock).toHaveBeenCalledTimes(1)
    expect(harness.bulk.progressItems.value[0]).toMatchObject({ success: 1, skipped: 1, unknown: 0, failed: 0 })
  })

  it.each(['create-login', 'create-oauth'] as const)('retries only submitted unknown %s rows after batch cancellation and isolates late callbacks', async (mode) => {
    const harness = mountHarness([])
    let oldStream!: RunOpenAILoginFlowStreamOptions
    let completeOld!: () => void
    runOpenAILoginFlowStreamMock.mockImplementationOnce((options: RunOpenAILoginFlowStreamOptions) => {
      oldStream = options
      options.onEvent?.({ type: 'phase', session_id: 'cancel-batch' })
      return new Promise((resolve) => { completeOld = () => resolve({ account: makeAccount({ id: 601 }) }) })
    }).mockResolvedValue({ account: makeAccount({ id: 602 }) })
    harness.bulk.confirmBulkReauthOptions(createOptions([makeCredentialRow(1), makeCredentialRow(2)]))
    const oldKey = harness.bulk.bulkReauthFlowStates.value[0].taskKey
    harness.bulk.cancelBulkReauth()
    await flushPromises()
    expect(harness.bulk.progressItems.value[0]).toMatchObject({ success: 0, unknown: 1, skipped: 1, failed: 0, processed: 2 })
    expect(runOpenAILoginFlowStreamMock).toHaveBeenCalledTimes(1)
    expect(harness.bulk.bulkReauthFlowStates.value[0].taskKey).not.toBe(oldKey)
    oldStream.onEvent?.({ type: 'phase', phase: 'late-event', message: 'late-event' })
    await oldStream.onOTPRequired?.('late-session')
    completeOld()
    await flushPromises()
    expect(harness.bulk.progressItems.value[0]).toMatchObject({ success: 1, unknown: 0, needsAction: 0 })
    expect(JSON.stringify(harness.bulk.bulkReauthFlowStates.value)).not.toContain('late-event')
    expect(harness.updated.map((account) => account.id)).toEqual([602])
    expect(apiPostMock).toHaveBeenCalledWith('/admin/openai/login/sessions/cancel-batch/cancel', {})
  })

  it('cancels sessions and clears all pending rows on scope disposal', async () => {
    const harness = mountHarness([])
    let signal: AbortSignal | undefined
    runOpenAILoginFlowStreamMock.mockImplementation(async (options: RunOpenAILoginFlowStreamOptions) => {
      signal = options.signal
      await options.onOTPRequired?.('dispose-session')
      return { account: makeAccount({ id: 701 }) }
    })
    harness.bulk.openBulkCreateOptions(makeCreateSettings())
    harness.bulk.confirmBulkReauthOptions(createOptions([makeCredentialRow(1), makeCredentialRow(2)]))
    harness.wrapper.unmount()
    await flushPromises()
    expect(signal?.aborted).toBe(true)
    expect(harness.bulk.bulkReauthorizing.value).toBe(false)
    expect(runOpenAILoginFlowStreamMock).toHaveBeenCalledTimes(1)
    expect(apiPostMock).toHaveBeenCalledWith('/admin/openai/login/sessions/dispose-session/cancel', {})
    expect(harness.bulk.progressItems.value[0]).toMatchObject({ unknown: 1, skipped: 1, needsAction: 0 })
    expect(harness.bulk.confirmBulkReauthOptions(createOptions())).toBe(false)
    expect(JSON.stringify(harness.bulk.bulkReauthFlowStates.value)).not.toContain('private-')
  })

  it('redacts nested and URL-encoded initial credentials plus submitted corrections from retained logs and summaries', async () => {
    const harness = mountHarness([])
    const row = makeCredentialRow()
    const correction = { email: 'corrected@example.com', password: ' replacement + / ', totp_secret: 'KRUGS4ZANFZSAYJA' }
    let stream!: RunOpenAILoginFlowStreamOptions
    runOpenAILoginFlowStreamMock.mockImplementation(async (options: RunOpenAILoginFlowStreamOptions) => {
      stream = options
      options.onEvent?.({
        type: 'request',
        url: `https://auth.example.com/${encodeURIComponent(row.password)}?password=${encodeURIComponent(row.password)}`,
        request: { nested: [row.password, encodeURIComponent(row.password)], body: JSON.stringify({ password: row.password }), totp_secret: row.totp_secret },
        metadata: { echo: encodeURIComponent(encodeURIComponent(correction.password)) }
      })
      await options.onCredentialsRequired?.({ session_id: 'redact-session', challenge_id: 'redact-challenge', required_fields: ['password', 'totp_secret'] })
      return { account: makeAccount({ id: 801 }) }
    })
    harness.bulk.openBulkCreateOptions(makeCreateSettings())
    harness.bulk.confirmBulkReauthOptions(createOptions([row]))
    await flushPromises()
    const taskKey = harness.bulk.bulkReauthFlowStates.value[0].taskKey!
    apiPostMock.mockRejectedValueOnce(new Error(`invalid ${encodeURIComponent(correction.password)} ${correction.totp_secret}`)).mockResolvedValue({})
    await harness.bulk.submitBulkReauthCredentials(taskKey, correction)
    stream.onEvent?.({ type: 'response', response: { deep: [correction.password, correction.email, encodeURIComponent(correction.totp_secret)] } })
    const visible = JSON.stringify([harness.bulk.bulkReauthFlowStates.value, harness.bulk.progressItems.value])
    for (const secret of [row.password, row.totp_secret, 'JBSWY3DPEHPK3PXP', correction.password, correction.totp_secret, correction.email]) {
      expect(visible).not.toContain(secret)
      expect(visible).not.toContain(encodeURIComponent(secret))
    }
    expect(visible).toContain('[REDACTED]')
    expect(harness.bulk.bulkReauthFlowStates.value[0].status).toBe('needs_action')
    await harness.bulk.submitBulkReauthCredentials(taskKey, correction)
    await flushPromises()
    expect(runOpenAILoginFlowStreamMock).toHaveBeenCalledTimes(1)
    expect(harness.bulk.progressItems.value[0]).toMatchObject({ success: 1, failed: 0, unknown: 0 })
  })
})

describe('useAccountBulkOperations failed subset retry', () => {
  beforeEach(() => {
    getByIdMock.mockReset().mockImplementation((id: number) => Promise.resolve(makeAccount({ id })))
    runOpenAILoginFlowStreamMock.mockReset()
    apiPostMock.mockReset().mockResolvedValue({})
    showErrorMock.mockReset()
    vi.mocked(adminAPI.accounts.refreshCredentials).mockReset()
    vi.mocked(adminAPI.accounts.getUsage).mockReset()
    vi.mocked(adminAPI.accounts.setPrivacy).mockReset()
  })

  it.each(['refresh-token', 'refresh-usage-window', 'set-privacy'] as const)('retries only the original failed IDs with the original concurrency: %s', async (operationId) => {
    const accounts = [1, 2, 3].map((id) => makeAccount({ id }))
    const selection = [1, 2, 3]
    const harness = mountHarness(accounts, selection)
    const request = vi.fn().mockImplementation(async (id: number) => {
      if (id !== 1) throw new Error('Temporary operation failure')
    })
    vi.mocked(adminAPI.accounts.refreshCredentials).mockImplementation(async (id) => {
      await request(id)
      return { account: makeAccount({ id }) } as Awaited<ReturnType<typeof adminAPI.accounts.refreshCredentials>>
    })
    vi.mocked(adminAPI.accounts.getUsage).mockImplementation(async (id) => {
      await request(id)
      return {} as Awaited<ReturnType<typeof adminAPI.accounts.getUsage>>
    })
    vi.mocked(adminAPI.accounts.setPrivacy).mockImplementation(async (id) => {
      await request(id)
      return makeAccount({ id })
    })
    if (operationId === 'refresh-token') await harness.bulk.refreshTokensSelected()
    else if (operationId === 'refresh-usage-window') harness.bulk.refreshUsageSelected()
    else harness.bulk.setPrivacySelected()
    await harness.bulk.confirmOperationOptions(2)
    expect(harness.bulk.bulkOperationRetryState.value).toEqual({ operationId, count: 2, canRetry: true, needsCredentials: false, retrying: false })
    expect(request).toHaveBeenCalledTimes(3)
    selection.splice(0, selection.length, 999)
    const finish: Array<() => void> = []
    request.mockClear().mockImplementation(() => new Promise<void>((resolve) => { finish.push(resolve) }))
    expect(harness.bulk.retryBulkOperation('wrong-operation')).toBe(false)
    expect(harness.bulk.retryBulkOperation(operationId)).toBe(true)
    expect(harness.bulk.retryBulkOperation(operationId)).toBe(false)
    expect(request.mock.calls.map(([id]) => id)).toEqual([2, 3])
    expect(finish).toHaveLength(2)
    expect(harness.bulk.progressItems.value[0]).toMatchObject({ id: operationId, total: 2, status: 'running' })
    expect(harness.bulk.bulkOperationRetryState.value).toMatchObject({ operationId, canRetry: false, retrying: true })
    finish.forEach((resolve) => resolve())
    await flushPromises()
    expect(request).toHaveBeenCalledTimes(2)
    expect(harness.bulk.progressItems.value[0]).toMatchObject({ success: 2, failed: 0, total: 2 })
    expect(harness.bulk.bulkOperationRetryState.value).toMatchObject({ count: 0, canRetry: false, retrying: false })
  })

  it.each([
    ['refresh-token', 'lookup'],
    ['refresh-token', 'notify'],
    ['refresh-usage-window', 'lookup'],
    ['refresh-usage-window', 'notify'],
    ['set-privacy', 'notify'],
    ['bulk-reauth', 'notify'],
    ['bulk-create', 'notify']
  ] as const)('keeps confirmed remote success out of retry when local synchronization fails: %s / %s', async (operationId, failure) => {
    const localError = new Error('Private local synchronization failure')
    const onUpdated = failure === 'notify' ? vi.fn().mockRejectedValue(localError) : undefined
    const harness = mountHarness([makeAccount()], [1], ref(false), onUpdated)
    if (failure === 'lookup') getByIdMock.mockRejectedValue(localError)
    vi.mocked(adminAPI.accounts.refreshCredentials).mockResolvedValue({
      account: makeAccount({ id: failure === 'lookup' ? 99 : 1 })
    } as Awaited<ReturnType<typeof adminAPI.accounts.refreshCredentials>>)
    vi.mocked(adminAPI.accounts.getUsage).mockResolvedValue({} as Awaited<ReturnType<typeof adminAPI.accounts.getUsage>>)
    vi.mocked(adminAPI.accounts.setPrivacy).mockResolvedValue(makeAccount())
    runOpenAILoginFlowStreamMock.mockResolvedValue({ account: makeAccount() })
    if (operationId === 'bulk-create') {
      harness.bulk.openBulkCreateOptions(makeCreateSettings())
      expect(harness.bulk.confirmBulkReauthOptions(createOptions())).toBe(true)
    } else if (operationId === 'bulk-reauth') {
      expect(harness.bulk.confirmBulkReauthOptions({ loginMethod: 'password_totp', mailProviderId: 7, oauthProxyId: 9, concurrency: 1 })).toBe(true)
    } else {
      if (operationId === 'refresh-token') await harness.bulk.refreshTokensSelected()
      else if (operationId === 'refresh-usage-window') harness.bulk.refreshUsageSelected()
      else harness.bulk.setPrivacySelected()
      await harness.bulk.confirmOperationOptions(1)
    }
    await flushPromises()
    expect(harness.bulk.progressItems.value[0]).toMatchObject({ id: operationId, status: 'success', success: 1, failed: 0, processed: 1 })
    expect(harness.bulk.progressItems.value[0].logs).toEqual([expect.objectContaining({ status: 'success' })])
    expect(harness.bulk.bulkOperationRetryState.value).toMatchObject({ operationId, count: 0, canRetry: false, needsCredentials: false, retrying: false })
    expect(harness.bulk.retryBulkOperation(operationId)).toBe(false)
    const remote = operationId === 'refresh-token' ? adminAPI.accounts.refreshCredentials
      : operationId === 'refresh-usage-window' ? adminAPI.accounts.getUsage
        : operationId === 'set-privacy' ? adminAPI.accounts.setPrivacy : runOpenAILoginFlowStreamMock
    expect(remote).toHaveBeenCalledTimes(1)
    expect(showErrorMock).toHaveBeenCalledWith('admin.accounts.bulkActions.syncAfterSuccessFailed')
    expect(JSON.stringify([showErrorMock.mock.calls, harness.bulk.progressItems.value])).not.toContain(localError.message)
    expect(harness.reload).toHaveBeenCalledTimes(1)
    if (failure === 'lookup') expect(getByIdMock).toHaveBeenCalledTimes(1)
    else expect(onUpdated).toHaveBeenCalledTimes(1)
  })

  it('refuses retry while another local or external operation is running', async () => {
    const external = ref(false)
    const harness = mountHarness([makeAccount()], [1], external)
    vi.mocked(adminAPI.accounts.setPrivacy).mockRejectedValueOnce(new Error('Temporary failure')).mockResolvedValue(makeAccount())
    harness.bulk.setPrivacySelected()
    await harness.bulk.confirmOperationOptions(1)
    external.value = true
    expect(harness.bulk.bulkOperationRetryState.value.canRetry).toBe(false)
    expect(harness.bulk.retryBulkOperation('set-privacy')).toBe(false)
    external.value = false
    harness.bulk.batchTestingAccounts.value = true
    expect(harness.bulk.retryBulkOperation('set-privacy')).toBe(false)
    harness.bulk.batchTestingAccounts.value = false
    expect(adminAPI.accounts.setPrivacy).toHaveBeenCalledTimes(1)
    expect(harness.bulk.retryBulkOperation('set-privacy')).toBe(true)
    await flushPromises()
    expect(adminAPI.accounts.setPrivacy).toHaveBeenCalledTimes(2)
  })

  it.each(['dismiss', 'dismiss-all', 'scope', 'foreign-progress'] as const)('invalidates the retry context on %s', async (cleanup) => {
    const harness = mountHarness([makeAccount()])
    vi.mocked(adminAPI.accounts.setPrivacy).mockRejectedValue(new Error('Temporary failure'))
    harness.bulk.setPrivacySelected()
    await harness.bulk.confirmOperationOptions(1)
    expect(harness.bulk.bulkOperationRetryState.value.canRetry).toBe(true)
    if (cleanup === 'dismiss') harness.bulk.dismissProgressItem('set-privacy')
    else if (cleanup === 'dismiss-all') harness.bulk.dismissAllProgressItems()
    else if (cleanup === 'scope') harness.wrapper.unmount()
    else harness.bulk.progressItems.value = [{ ...harness.bulk.progressItems.value[0] }]
    expect(harness.bulk.bulkOperationRetryState.value).toEqual({ operationId: null, count: 0, canRetry: false, needsCredentials: false, retrying: false })
    expect(harness.bulk.retryBulkOperation('set-privacy')).toBe(false)
    expect(adminAPI.accounts.setPrivacy).toHaveBeenCalledTimes(1)
  })

  it('binds retry context to the latest round even when its operation ID is unchanged', async () => {
    const selection = [1]
    const harness = mountHarness([makeAccount({ id: 1 }), makeAccount({ id: 2 })], selection)
    vi.mocked(adminAPI.accounts.setPrivacy).mockRejectedValue(new Error('Temporary failure'))
    harness.bulk.setPrivacySelected()
    await harness.bulk.confirmOperationOptions(1)
    selection.splice(0, 1, 2)
    harness.bulk.setPrivacySelected()
    await harness.bulk.confirmOperationOptions(1)
    vi.mocked(adminAPI.accounts.setPrivacy).mockClear().mockResolvedValue(makeAccount({ id: 2 }))
    expect(harness.bulk.retryBulkOperation('set-privacy')).toBe(true)
    await flushPromises()
    expect(adminAPI.accounts.setPrivacy).toHaveBeenCalledTimes(1)
    expect(adminAPI.accounts.setPrivacy).toHaveBeenCalledWith(2)
  })

  it('replaces earlier retry context for a shadow operation without making shadow errors retryable', async () => {
    const harness = mountHarness([makeAccount({ type: 'oauth', parent_account_id: null })])
    vi.mocked(adminAPI.accounts.setPrivacy).mockRejectedValue(new Error('Temporary failure'))
    harness.bulk.setPrivacySelected()
    await harness.bulk.confirmOperationOptions(1)
    vi.mocked(adminAPI.accounts.createSparkShadow).mockReset().mockRejectedValueOnce(new Error('Unknown shadow result'))
    expect(harness.bulk.openShadowCreationSelected('spark')).toBe(true)
    await harness.bulk.confirmShadowCreation()
    expect(adminAPI.accounts.createSparkShadow).toHaveBeenCalledTimes(1)
    expect(harness.bulk.progressItems.value[0]?.failed).toBe(1)
    expect(harness.bulk.bulkOperationRetryState.value).toMatchObject({ operationId: null, count: 0, canRetry: false })
    expect(harness.bulk.retryBulkOperation('set-privacy')).toBe(false)
    expect(harness.bulk.retryBulkOperation(harness.bulk.progressItems.value[0]!.id)).toBe(false)
  })

  it('keeps reauth user cancellations, skipped, successful, and pending rows out of the failed retry subset', async () => {
    const selection = [1, 2, 3, 4, 5]
    const accounts = selection.map((id) => makeAccount({ id, ...(id === 3 ? { platform: 'claude' as const } : {}) }))
    const harness = mountHarness(accounts, selection)
    runOpenAILoginFlowStreamMock.mockImplementation(async (options: RunOpenAILoginFlowStreamOptions) => {
      if (options.path.includes('/1/')) throw new Error('Temporary reauth failure')
      if (options.path.includes('/2/')) await options.onOTPRequired?.('cancel-reauth-2')
      if (options.path.includes('/5/')) await options.onCredentialsRequired?.({ session_id: 'pending-reauth-5' })
      return { account: makeAccount({ id: options.path.includes('/4/') ? 4 : 2 }) }
    })
    expect(harness.bulk.confirmBulkReauthOptions({ loginMethod: 'password_totp', mailProviderId: 7, oauthProxyId: 9, concurrency: 2 })).toBe(true)
    await flushPromises()
    expect(harness.bulk.bulkOperationRetryState.value).toMatchObject({ operationId: 'bulk-reauth', count: 1, canRetry: false, needsCredentials: false })
    expect(harness.bulk.retryBulkOperation('bulk-reauth')).toBe(false)
    harness.bulk.cancelBulkReauthAccount(2)
    harness.bulk.cancelBulkReauthAccount(5)
    await flushPromises()
    expect(harness.bulk.progressItems.value[0]).toMatchObject({ failed: 3, skipped: 1, success: 1, needsAction: 0 })
    expect(harness.bulk.bulkOperationRetryState.value).toMatchObject({ count: 1, canRetry: true, needsCredentials: false })
    selection.splice(0, selection.length, 999)
    runOpenAILoginFlowStreamMock.mockClear().mockResolvedValue({ account: makeAccount({ id: 1 }) })
    expect(harness.bulk.retryBulkOperation('bulk-reauth')).toBe(true)
    await flushPromises()
    expect(runOpenAILoginFlowStreamMock).toHaveBeenCalledTimes(1)
    expect(runOpenAILoginFlowStreamMock).toHaveBeenCalledWith(expect.objectContaining({
      path: '/admin/openai/login/accounts/1/reauthorize/stream',
      payload: { login_method: 'password_totp', email: 'login@example.com', totp_mode: 'auto', mail_provider_id: 7, oauth_proxy_id: 9 }
    }))
    expect(harness.bulk.bulkOperationRetryState.value).toMatchObject({ count: 0, canRetry: false, retrying: false })
  })

  it('retries only failed and unknown email rows with the frozen method, mailbox and account settings', async () => {
    const harness = mountHarness([])
    const oldPassword = rows[0].password
    const oldTotp = rows[0].totp_secret
    runOpenAILoginFlowStreamMock.mockImplementation(async (options: RunOpenAILoginFlowStreamOptions) => {
      if (options.payload?.email === rows[2].email) throw streamFailure('OPENAI_LOGIN_CONNECTION_INTERRUPTED')
      return { account: makeAccount({ id: 802 }) }
    })
    expect(harness.bulk.confirmBulkReauthOptions(createOptions(rows))).toBe(true)
    await flushPromises()
    expect(runOpenAILoginFlowStreamMock).toHaveBeenCalledTimes(3)
    expect(JSON.stringify(harness.bulk.progressItems.value)).not.toContain(oldPassword)
    rows[0].password = 'changed source password'
    rows[0].totp_secret = 'changed source TOTP'
    runOpenAILoginFlowStreamMock.mockClear().mockImplementation(async (options: RunOpenAILoginFlowStreamOptions) => {
    })
    expect(harness.bulk.retryBulkOperation('bulk-create')).toBe(true)
    expect(harness.bulk.retryBulkOperation('bulk-create')).toBe(false)
    await flushPromises()
    const stream = runOpenAILoginFlowStreamMock.mock.calls[0][0] as RunOpenAILoginFlowStreamOptions
    expect(stream.payload).toMatchObject({ email: 'new-1@example.com', name: 'Retry Account', login_method: 'password_totp', totp_mode: 'auto', mail_provider_id: 7, oauth_proxy_id: 9, proxy_id: 11, concurrency: 8, priority: 3, group_ids: [4, 5] })
    expect(stream.payload).not.toHaveProperty('password')
    expect(stream.payload).not.toHaveProperty('totp_secret')
    expect(stream.payload).not.toHaveProperty('mailbox_id')
    const serialized = JSON.stringify([stream.payload, harness.bulk.progressItems.value, harness.bulk.bulkReauthFlowStates.value])
    for (const secret of [oldPassword, oldTotp, rows[0].password, rows[0].totp_secret]) expect(serialized).not.toContain(secret)
    const taskKey = harness.bulk.bulkReauthFlowStates.value[0].taskKey!
    expect(harness.bulk.bulkReauthFlowStates.value[0].status).toBe('needs_action')
    expect(harness.bulk.bulkOperationRetryState.value).toMatchObject({ operationId: 'bulk-create', canRetry: false, needsCredentials: false, retrying: true })
    await harness.bulk.submitBulkReauthCredentials(taskKey, { email: 'new-2@example.com', password: 'should not submit' })
    expect(apiPostMock).not.toHaveBeenCalled()
    expect(harness.bulk.bulkReauthFlowStates.value[0].credentialsError).toBe('admin.accounts.bulkActions.retryEmailMismatch')
    const correction = { email: submittedEmail, password: ' new retry password / ', totp_secret: 'KRUGS4ZANFZSAYJA' }
    apiPostMock.mockRejectedValueOnce(new Error(`Invalid ${encodeURIComponent(correction.password)}`)).mockResolvedValue({})
    await harness.bulk.submitBulkReauthCredentials(taskKey, correction)
    expect(harness.bulk.bulkReauthFlowStates.value[0]).toMatchObject({ status: 'needs_action', credentialsSubmitting: false })
    expect(harness.bulk.bulkReauthFlowStates.value[0].credentialsError).not.toContain(correction.password)
    await harness.bulk.submitBulkReauthCredentials(taskKey, correction)
    await flushPromises()
    expect(apiPostMock).toHaveBeenLastCalledWith('/admin/openai/login/sessions/retry-create/submit-credentials', expect.objectContaining({
      email: 'new-1@example.com', password: { password: correction.password }, totp_secret: correction.totp_secret, challenge_id: 'retry-credentials'
    }), { signal: expect.any(AbortSignal) })
    expect(harness.bulk.bulkOperationRetryState.value).toMatchObject({ count: 0, canRetry: false, retrying: false })
  })
})

describe('useAccountBulkOperations bulk reauth', () => {
  beforeEach(() => {
    resolveBulkUpdateTargetsMock.mockReset()
    getByIdMock.mockReset()
    runOpenAILoginFlowStreamMock.mockReset()
    apiPostMock.mockReset()
    showErrorMock.mockReset()
    runOpenAILoginFlowStreamMock.mockResolvedValue({ account: makeAccount({ id: 1, name: 'Updated' }) })
  })

  it('deduplicates parent credentials while retaining a selected shadow ID and row identity', async () => {
    const parent = makeAccount({ id: 100, type: 'web' })
    const shadow = makeAccount({ id: 7, type: 'oauth', parent_account_id: 100, upstream_protocol: 'excel' })
    const harness = mountHarness([shadow, parent])
    vi.mocked(adminAPI.accounts.refreshCredentials).mockReset().mockResolvedValue({ account: parent } as Awaited<ReturnType<typeof adminAPI.accounts.refreshCredentials>>)
    getByIdMock.mockResolvedValue(shadow)
    await harness.bulk.refreshTokensSelected()
    await harness.bulk.confirmOperationOptions(2)
    expect(adminAPI.accounts.refreshCredentials).toHaveBeenCalledTimes(1)
    expect(adminAPI.accounts.refreshCredentials).toHaveBeenCalledWith(7, { timeout: 120000 })
    expect(harness.updated).toEqual([shadow])
  })

  it('refreshes Web and OAuth usage independently and deduplicates OAuth siblings', async () => {
    const parent = makeAccount({ id: 100, type: 'web' })
    const shadow = makeAccount({ id: 7, type: 'oauth', parent_account_id: 100, upstream_protocol: 'excel' })
    const sibling = { ...shadow, id: 8 }
    const harness = mountHarness([parent, shadow, sibling])
    vi.mocked(adminAPI.accounts.getUsage).mockReset().mockResolvedValue({} as Awaited<ReturnType<typeof adminAPI.accounts.getUsage>>)
    getByIdMock.mockImplementation(id => Promise.resolve(id === 100 ? parent : shadow))
    await harness.bulk.refreshUsageSelected()
    await harness.bulk.confirmOperationOptions(2)
    expect(adminAPI.accounts.getUsage).toHaveBeenCalledTimes(2)
    expect(adminAPI.accounts.getUsage).toHaveBeenCalledWith(100, 'active', { force: true })
    expect(adminAPI.accounts.getUsage).toHaveBeenCalledWith(7, 'active', { force: true })
    expect(harness.updated).toEqual(expect.arrayContaining([parent, shadow]))
  })

  it('reports unsupported token refresh as failure instead of success', async () => {
    const shadow = makeAccount({ id: 7, type: 'oauth', parent_account_id: 100, upstream_protocol: 'excel' })
    const harness = mountHarness([shadow])
    vi.mocked(adminAPI.accounts.refreshCredentials).mockReset().mockRejectedValue(new Error('Please reauthorize'))
    await harness.bulk.refreshTokensSelected()
    await harness.bulk.confirmOperationOptions(1)
    expect(harness.bulk.progressItems.value[0]).toMatchObject({ success: 0, failed: 1 })
    expect(harness.updated).toEqual([])
  })

  it('uses 50 as the max concurrency for standard bulk operation options', () => {
    const harness = mountHarness([makeAccount({ id: 1 })], [1])

    harness.bulk.refreshUsageSelected()

    expect(harness.bulk.showOperationOptions.value).toBe(true)
    expect(harness.bulk.operationOptionsView.value?.maxConcurrency).toBe(50)
  })

  it('opens selected options and reauthorizes only supported OpenAI accounts with their own email', async () => {
    const supported = makeAccount({ id: 1 })
    const noEmail = makeAccount({ id: 2, name: 'No Email', credentials: {} })
    const unsupported = makeAccount({ id: 3, platform: 'claude', type: 'oauth', credentials: { email: 'claude@example.com' } })
    const harness = mountHarness([supported, noEmail, unsupported])

    harness.bulk.openBulkReauthSelected()
    expect(harness.bulk.showBulkReauthOptions.value).toBe(true)
    expect(harness.bulk.bulkReauthOptionsView.value?.targetCount).toBe(3)
    expect(harness.bulk.bulkReauthOptionsView.value?.maxConcurrency).toBe(50)

    expect(harness.bulk.confirmBulkReauthOptions({ mailProviderId: 7, oauthProxyId: 9, concurrency: 2 })).toBe(true)
    await flushPromises()

    expect(runOpenAILoginFlowStreamMock).toHaveBeenCalledTimes(1)
    expect(runOpenAILoginFlowStreamMock).toHaveBeenCalledWith(expect.objectContaining({
      path: '/admin/openai/login/accounts/1/reauthorize/stream',
      payload: { email: 'login@example.com', mail_provider_id: 7, oauth_proxy_id: 9 }
    }))
    expect(harness.bulk.progressItems.value[0]).toEqual(expect.objectContaining({
      success: 1,
      skipped: 2,
      failed: 0
    }))
    expect(harness.updated).toHaveLength(1)
    expect(harness.reload).toHaveBeenCalledTimes(1)
    expect(harness.clearSelection).toHaveBeenCalledTimes(1)
  })

  it('reauthorizes canonical OpenAI Web accounts through the Web login stream', async () => {
    const webAccount = makeAccount({
      id: 4,
      type: 'web',
      credentials: {
        email: 'login@example.com',
        mail_provider_id: 5,
        mailbox_id: 50,
        client_id: 'app-chatgpt-web'
      }
    })
    const harness = mountHarness([webAccount])

    harness.bulk.openBulkReauthSelected()
    expect(harness.bulk.confirmBulkReauthOptions({ mailProviderId: 7, oauthProxyId: null, concurrency: 1 })).toBe(true)
    await flushPromises()

    expect(runOpenAILoginFlowStreamMock).toHaveBeenCalledWith(expect.objectContaining({
      path: '/admin/openai/login/accounts/4/reauthorize/stream',
      payload: { email: 'login@example.com', mail_provider_id: 7, client_id: 'app-chatgpt-web' }
    }))
    expect(harness.bulk.progressItems.value[0]).toEqual(expect.objectContaining({
      success: 1,
      skipped: 0,
      failed: 0
    }))
  })

  it('resolves filtered targets before opening options', async () => {
    resolveBulkUpdateTargetsMock.mockResolvedValue({
      total: 2,
      items: [
        { id: 10, platform: 'openai', type: 'oauth' },
        { id: 11, platform: 'openai', type: 'web' }
      ]
    })
    const harness = mountHarness([])

    await harness.bulk.openBulkReauthFiltered()

    expect(resolveBulkUpdateTargetsMock).toHaveBeenCalledWith({ platform: 'openai' })
    expect(harness.bulk.showBulkReauthOptions.value).toBe(true)
    expect(harness.bulk.bulkReauthOptionsView.value?.scope).toBe('filtered')
    expect(harness.bulk.bulkReauthOptionsView.value?.targetCount).toBe(2)
  })

  it('isolates credential challenges and releases a waiting slot for the next account', async () => {
    const first = makeAccount({ id: 31, credentials: {}, credentials_status: { has_password: false } })
    const second = makeAccount({ id: 32, credentials: { email: 'saved@example.com' }, credentials_status: { has_password: true } })
    runOpenAILoginFlowStreamMock.mockImplementation(async (options: RunOpenAILoginFlowStreamOptions) => {
      expect(options.payload).toMatchObject({ login_method: 'password_totp' })
      expect(options.payload?.password).toBeUndefined()
      expect(options.signal).toBeInstanceOf(AbortSignal)
      if (options.path.includes('/31/')) {
        await options.onCredentialsRequired?.({ session_id: 'session-31', challenge_id: 'credentials-31', required_fields: ['email', 'password'] })
        return { account: first }
      }
      return { account: second }
    })
    apiPostMock.mockResolvedValue({})
    const harness = mountHarness([first, second])
    const run = harness.bulk.confirmBulkReauthOptions({ loginMethod: 'password_totp', mailProviderId: null, oauthProxyId: null, concurrency: 1 })
    await new Promise((resolve) => setTimeout(resolve, 0))
    expect(runOpenAILoginFlowStreamMock).toHaveBeenCalledTimes(2)
    expect(harness.bulk.bulkReauthFlowStates.value.find((state) => state.accountId === 31)?.status).toBe('needs_action')
    expect(harness.bulk.bulkReauthFlowStates.value.find((state) => state.accountId === 32)?.status).toBe('success')
    await harness.bulk.submitBulkReauthCredentials(32, { password: 'wrong-account' })
    expect(apiPostMock).not.toHaveBeenCalled()
    await harness.bulk.submitBulkReauthCredentials(31, { email: 'first@example.com', password: ' private ' })
    await run
    await flushPromises()
    expect(apiPostMock).toHaveBeenCalledWith('/admin/openai/login/sessions/session-31/submit-credentials', expect.objectContaining({ challenge_id: 'credentials-31', email: 'first@example.com', password: { password: ' private ' } }), { signal: expect.any(AbortSignal) })
    expect(harness.bulk.progressItems.value[0]).toMatchObject({ success: 2, needsAction: 0 })
    expect(JSON.stringify(harness.bulk.bulkReauthFlowStates.value)).not.toContain('private')
  })

  it.each(['account', 'batch', 'scope'] as const)('keeps cancelled account loading skipped when getById later rejects: %s', async (cancellation) => {
    let rejectLookup!: (error: Error) => void
    getByIdMock
      .mockImplementationOnce(() => new Promise<Account>((_, reject) => { rejectLookup = reject }))
      .mockResolvedValue(makeAccount({ id: 92, name: 'Second Account' }))
    runOpenAILoginFlowStreamMock.mockResolvedValue({ account: makeAccount({ id: 92 }) })
    const harness = mountHarness([], [91, 92])
    expect(harness.bulk.confirmBulkReauthOptions({ loginMethod: 'password_totp', mailProviderId: null, oauthProxyId: null, concurrency: 1 })).toBe(true)
    expect(getByIdMock).toHaveBeenCalledTimes(1)
    expect(harness.bulk.bulkReauthFlowStates.value[0]).toMatchObject({ accountId: 91, status: 'queued' })
    if (cancellation === 'account') harness.bulk.cancelBulkReauthAccount(91)
    else if (cancellation === 'batch') harness.bulk.cancelBulkReauth()
    else harness.wrapper.unmount()
    expect(harness.bulk.bulkReauthFlowStates.value[0].status).toBe('skipped')
    rejectLookup(new Error('Late account lookup failure'))
    await flushPromises()
    const singleAccount = cancellation === 'account'
    expect(harness.bulk.progressItems.value[0]).toMatchObject({
      processed: 2, total: 2, failed: 0, unknown: 0,
      success: singleAccount ? 1 : 0,
      skipped: singleAccount ? 1 : 2
    })
    expect(harness.bulk.bulkReauthFlowStates.value.map((state) => state.status)).toEqual(['skipped', singleAccount ? 'success' : 'skipped'])
    expect(harness.bulk.progressItems.value[0].logs?.find((log) => log.accountId === 91)).toMatchObject({ status: 'skipped', message: 'admin.accounts.bulkReauth.skipped' })
    expect(JSON.stringify(harness.bulk.progressItems.value)).not.toContain('Late account lookup failure')
    expect(getByIdMock).toHaveBeenCalledTimes(singleAccount ? 2 : 1)
    expect(runOpenAILoginFlowStreamMock).toHaveBeenCalledTimes(singleAccount ? 1 : 0)
    expect(harness.bulk.bulkReauthorizing.value).toBe(false)
  })

  it('cancels only the selected account session and clears its pending challenge', async () => {
    const account = makeAccount({ id: 33, credentials: {} })
    let signal: AbortSignal | undefined
    runOpenAILoginFlowStreamMock.mockImplementation(async (options: RunOpenAILoginFlowStreamOptions) => {
      signal = options.signal
      await options.onCredentialsRequired?.({ session_id: 'session-33', challenge_id: 'challenge-33', required_fields: ['password'] })
      return { account }
    })
    apiPostMock.mockResolvedValue({})
    const harness = mountHarness([account])
    const run = harness.bulk.confirmBulkReauthOptions({ loginMethod: 'password_totp', mailProviderId: null, oauthProxyId: null, concurrency: 1 })
    await new Promise((resolve) => setTimeout(resolve, 0))
    harness.bulk.openBulkReauthAuthorization(33)
    harness.bulk.closeBulkReauthAuthorization()
    await run
    await flushPromises()
    expect(signal?.aborted).toBe(true)
    expect(apiPostMock).toHaveBeenCalledWith('/admin/openai/login/sessions/session-33/cancel', {})
    expect(harness.bulk.bulkReauthFlowStates.value[0].credentialsChallenge).toBeUndefined()
    expect(harness.bulk.progressItems.value[0].needsAction).toBe(0)
  })

  it.each([
    ['credentials', 'otp'], ['otp', 'otp'], ['workspace', 'workspace']
  ] as const)('preserves the next challenge when a %s response arrives after %s SSE', async (previousKind, nextKind) => {
    const account = makeAccount({ id: 81 })
    let stream!: RunOpenAILoginFlowStreamOptions
    let complete!: () => void
    runOpenAILoginFlowStreamMock.mockImplementation((options: RunOpenAILoginFlowStreamOptions) => {
      stream = options
      return new Promise((resolve) => { complete = () => resolve({ account }) })
    })
    const harness = mountHarness([account])
    const run = harness.bulk.confirmBulkReauthOptions({ loginMethod: 'password_totp', mailProviderId: null, oauthProxyId: null, concurrency: 1 })
    await flushPromises()
    const trigger = (kind: typeof previousKind | typeof nextKind, id: string) => {
      const challenge = { session_id: 'same-session', challenge_id: id, verification_type: 'totp' as const }
      if (kind === 'credentials') return stream.onCredentialsRequired?.(challenge)
      if (kind === 'otp') return stream.onOTPRequired?.('same-session', challenge)
      return stream.onWorkspaceRequired?.('same-session', [{ id: 'workspace', name: 'Team' }], challenge)
    }
    const oldWait = trigger(previousKind, 'first')
    let releaseHTTP!: () => void
    apiPostMock.mockImplementationOnce(() => new Promise((resolve) => { releaseHTTP = () => resolve({}) }))
    const submit = previousKind === 'credentials'
      ? harness.bulk.submitBulkReauthCredentials(81, { password: 'secret' })
      : previousKind === 'otp'
        ? harness.bulk.submitBulkReauthOTP(81, '123456')
        : harness.bulk.submitBulkReauthWorkspace(81, 'workspace')
    const nextWait = trigger(nextKind, 'second')
    await oldWait
    expect(harness.bulk.progressItems.value[0].needsAction).toBe(1)
    releaseHTTP()
    await submit
    const state = harness.bulk.bulkReauthFlowStates.value[0]
    expect(state.status).toBe('needs_action')
    expect(state.needsActionReason).toBe(`${nextKind}_required`)
    expect(nextKind === 'otp' ? state.otpChallenge?.challenge_id : state.workspaceChallenge?.challenge_id).toBe('second')
    expect(state.credentialsChallenge).toBeUndefined()
    complete()
    await run
    await flushPromises()
    await nextWait
    expect(harness.bulk.bulkReauthorizing.value).toBe(false)
    expect(harness.bulk.progressItems.value[0].needsAction).toBe(0)
    expect(harness.bulk.bulkReauthFlowStates.value[0].workspaceResolver).toBeUndefined()
  })

  it('exposes an automatic workspace submission failure for manual retry with its challenge', async () => {
    const account = makeAccount({ id: 82, credentials: { email: 'workspace@example.com', chatgpt_account_id: 'saved-workspace' } })
    runOpenAILoginFlowStreamMock.mockImplementation(async (options: RunOpenAILoginFlowStreamOptions) => {
      await options.onWorkspaceRequired?.('workspace-session', [{ id: 'saved-workspace' }], { session_id: 'workspace-session', challenge_id: 'workspace-challenge' })
      return { account }
    })
    apiPostMock.mockRejectedValueOnce(new Error('Temporary upstream error')).mockResolvedValue({})
    const harness = mountHarness([account])
    const run = harness.bulk.confirmBulkReauthOptions({ loginMethod: 'password_totp', mailProviderId: null, oauthProxyId: null, concurrency: 1 })
    await flushPromises()
    expect(harness.bulk.bulkReauthFlowStates.value[0]).toMatchObject({ status: 'needs_action', workspaceSubmitting: false, workspaceError: 'Temporary upstream error' })
    expect(apiPostMock).toHaveBeenCalledWith('/admin/openai/login/sessions/workspace-session/select-workspace', { workspace_id: 'saved-workspace', challenge_id: 'workspace-challenge' }, { signal: expect.any(AbortSignal) })
    await harness.bulk.submitBulkReauthWorkspace(82, 'saved-workspace')
    await run
    await flushPromises()
    expect(harness.bulk.progressItems.value[0].success).toBe(1)
  })

  it.each([
    ['credentials', 'Session expired'],
    ['credentials', '登录连接已中断，请重新发起登录。'],
    ['otp', '登录连接已中断，请重新发起登录。'],
    ['workspace', '登录连接已中断，请重新发起登录。']
  ])('releases pending %s interactions on stream failure: %s', async (kind, message) => {
    const account = makeAccount({ id: 83 })
    let waiting: void | Promise<void>
    runOpenAILoginFlowStreamMock.mockImplementation(async (options: RunOpenAILoginFlowStreamOptions) => {
      const challenge = { session_id: 'expired-session', challenge_id: 'expired-challenge' }
      if (kind === 'credentials') waiting = options.onCredentialsRequired?.(challenge)
      if (kind === 'otp') waiting = options.onOTPRequired?.(challenge.session_id, challenge)
      if (kind === 'workspace') waiting = options.onWorkspaceRequired?.(challenge.session_id, [{ id: 'workspace' }], challenge)
      throw new Error(message)
    })
    const harness = mountHarness([account])
    expect(harness.bulk.confirmBulkReauthOptions({ loginMethod: 'password_totp', mailProviderId: null, oauthProxyId: null, concurrency: 1 })).toBe(true)
    await flushPromises()
    await waiting!
    expect(harness.bulk.bulkReauthorizing.value).toBe(false)
    expect(harness.bulk.progressItems.value[0]).toMatchObject({ failed: 1, needsAction: 0 })
    expect(harness.bulk.bulkReauthFlowStates.value[0].credentialsResolver).toBeUndefined()
    expect(harness.bulk.bulkReauthFlowStates.value[0]).toMatchObject({
      status: 'error', credentialsChallenge: undefined, otpChallenge: undefined, workspaceChallenge: undefined,
      otpResolver: undefined, workspaceResolver: undefined
    })
    expect(harness.bulk.progressItems.value[0].logs).toEqual(expect.arrayContaining([
      expect.objectContaining({ accountId: 83, status: 'error', message, actionAvailable: false })
    ]))
  })

  it('auto-selects matching workspace from credentials chatgpt_account_id', async () => {
    const account = makeAccount({
      id: 9,
      name: 'Example Team',
      type: 'oauth',
      credentials: { email: 'team@example.com', chatgpt_account_id: 'workspace-saved' }
    })
    runOpenAILoginFlowStreamMock.mockImplementation(async (options) => {
      await options.onWorkspaceRequired('sess-workspace', [
        { id: 'ws-team', name: 'Team' },
        { id: 'workspace-saved', name: 'Personal' }
      ])
      return { account }
    })
    apiPostMock.mockResolvedValue({})
    const harness = mountHarness([account], [9])

    expect(harness.bulk.confirmBulkReauthOptions({ mailProviderId: 7, oauthProxyId: null, concurrency: 1 })).toBe(true)
    await flushPromises()

    expect(apiPostMock).toHaveBeenCalledWith('/admin/openai/login/sessions/sess-workspace/select-workspace', { workspace_id: 'workspace-saved' }, { signal: expect.any(AbortSignal) })
    expect(harness.bulk.progressItems.value[0]).toEqual(expect.objectContaining({
      success: 1,
      needsAction: 0
    }))
    expect(harness.bulk.bulkReauthFlowStates.value.find((state) => state.accountId === 9)?.needsActionReason).toBeUndefined()
  })

  it('shows running account status before bulk reauthorization finishes', async () => {
    const account = makeAccount({ id: 12, name: 'Running Account', type: 'oauth', credentials: { email: 'running@example.com' } })
    let releaseFlow!: () => void
    const flowBlocked = new Promise<void>((resolve) => {
      releaseFlow = resolve
    })
    runOpenAILoginFlowStreamMock.mockImplementation(async (options) => {
      options.onEvent({
        type: 'request',
        phase: 'authorize',
        method: 'GET',
        url: 'https://auth.openai.com/authorize?client_id=secret#fragment'
      })
      await flowBlocked
      return { account }
    })
    const harness = mountHarness([account], [12])

    const runPromise = harness.bulk.confirmBulkReauthOptions({ mailProviderId: 7, oauthProxyId: null, concurrency: 1 })
    await nextTick()
    await nextTick()

    expect(harness.bulk.progressItems.value[0]).toEqual(expect.objectContaining({
      status: 'running',
      message: 'admin.accounts.bulkReauth.running'
    }))
    expect(harness.bulk.progressItems.value[0].logs).toEqual([
      expect.objectContaining({
        accountId: 12,
        accountName: 'Running Account',
        status: 'running',
        message: 'admin.accounts.bulkReauth.running',
        detailAvailable: true,
        currentStep: 'authorize',
        requestUrl: 'auth.openai.com/authorize'
      })
    ])

    releaseFlow()
    await runPromise
    await flushPromises()
  })

  it('keeps manual OTP fallback actionable when submission fails and allows retry', async () => {
    const account = makeAccount({ id: 13, credentials: { email: 'otp@example.com' } })
    runOpenAILoginFlowStreamMock.mockImplementation(async (options) => {
      await options.onOTPRequired('sess-otp')
      return { account }
    })
    apiPostMock
      .mockRejectedValueOnce(new Error('invalid OTP'))
      .mockResolvedValueOnce({})
    const harness = mountHarness([account], [13])

    const runPromise = harness.bulk.confirmBulkReauthOptions({ mailProviderId: 7, oauthProxyId: null, concurrency: 1 })
    await nextTick()
    await nextTick()

    await harness.bulk.submitBulkReauthOTP(13, '111111')
    expect(harness.bulk.bulkReauthFlowStates.value.find((state) => state.accountId === 13)).toEqual(expect.objectContaining({
      status: 'needs_action',
      otpSubmitting: false,
      otpError: 'invalid OTP'
    }))

    await harness.bulk.submitBulkReauthOTP(13, '222222')
    await runPromise
    await flushPromises()

    expect(apiPostMock).toHaveBeenNthCalledWith(1, '/admin/openai/login/sessions/sess-otp/submit-otp', { code: '111111' }, { signal: expect.any(AbortSignal) })
    expect(apiPostMock).toHaveBeenNthCalledWith(2, '/admin/openai/login/sessions/sess-otp/submit-otp', { code: '222222' }, { signal: expect.any(AbortSignal) })
    expect(harness.bulk.progressItems.value[0].success).toBe(1)
  })

  it('marks workspace-required accounts as yellow needs action until the admin submits workspace', async () => {
    const account = makeAccount({ id: 8, name: 'Example Team', type: 'oauth', credentials: { email: 'team@example.com' } })
    let workspaceRequired!: (sessionId: string, workspaces: Array<{ id: string; name?: string }>) => Promise<void>
    runOpenAILoginFlowStreamMock.mockImplementation(async (options) => {
      workspaceRequired = options.onWorkspaceRequired
      await workspaceRequired('sess-workspace', [
        { id: 'ws-personal', name: 'Personal' },
        { id: 'ws-team', name: 'Team' }
      ])
      return { account: { ...account, name: 'Updated Team' } }
    })
    apiPostMock.mockResolvedValue({})
    const harness = mountHarness([account], [8])

    const runPromise = harness.bulk.confirmBulkReauthOptions({ mailProviderId: 7, oauthProxyId: null, concurrency: 1 })
    await nextTick()
    await nextTick()

    expect(harness.bulk.progressItems.value[0]).toEqual(expect.objectContaining({
      status: 'needs_action',
      needsAction: 1
    }))
    expect(harness.bulk.bulkReauthFlowStates.value.find((state) => state.accountId === 8)?.defaultWorkspaceId).toBe('ws-team')

    harness.bulk.openBulkReauthAuthorization(8)
    await harness.bulk.submitBulkReauthWorkspace(8, 'ws-team')
    await runPromise
    await flushPromises()

    expect(apiPostMock).toHaveBeenCalledWith('/admin/openai/login/sessions/sess-workspace/select-workspace', { workspace_id: 'ws-team' }, { signal: expect.any(AbortSignal) })
    const logs = harness.bulk.progressItems.value[0].logs ?? []
    expect(logs.filter((log) => log.accountId === 8)).toHaveLength(1)
    expect(logs.find((log) => log.accountId === 8)).toEqual(expect.objectContaining({
      status: 'success',
      actionAvailable: false
    }))
    expect(harness.bulk.progressItems.value[0].success).toBe(1)
  })
})
