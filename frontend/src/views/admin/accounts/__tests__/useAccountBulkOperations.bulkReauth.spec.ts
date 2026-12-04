import { defineComponent, nextTick, ref, watch } from 'vue'
import { flushPromises, mount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'

import { useAccountBulkOperations } from '../useAccountBulkOperations'
import type { Account } from '@/types'
import type { OpenAIWorkspaceOption, RunOpenAILoginFlowStreamOptions } from '@/composables/useOpenAILoginFlowStream'
import type { OpenAILoginCreateSettings, OpenAILoginCredentialRow, OpenAILoginEmailRow } from '@/composables/useOpenAILogin'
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
      getBatchUsage: vi.fn(),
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
  upstream_protocol: 'default',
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

  it.each(['spark', 'excel'] as const)('rejects %s shadow creation for a malformed SIWC account', async kind => {
    const harness = mountHarness([makeAccount({ type: 'oauth', parent_account_id: null, credentials: { oauth_flow: 'siwc' } })])
    expect(harness.bulk.openShadowCreationSelected(kind)).toBe(true)
    await harness.bulk.confirmShadowCreation()
    expect(adminAPI.accounts.createSparkShadow).not.toHaveBeenCalled()
    expect(adminAPI.accounts.createExcelShadow).not.toHaveBeenCalled()
    expect(getByIdMock).not.toHaveBeenCalled()
    expect(harness.bulk.progressItems.value[0]).toMatchObject({ total: 1, success: 0, skipped: 1, failed: 0 })
    harness.wrapper.unmount()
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

const makeEmailRow = (line = 1, mailboxId?: number): OpenAILoginEmailRow => ({
  line,
  email: `new-${line}@example.com`,
  ...(mailboxId === undefined ? {} : { mailbox_id: mailboxId })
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

  it.each([true, false])('updates Codex batch detail before the account stream settles (success=%s)', async (success) => {
    const harness = mountHarness([])
    const account = makeAccount({ id: 501, type: 'oauth' })
    let stream!: RunOpenAILoginFlowStreamOptions
    let finish!: () => void
    runOpenAILoginFlowStreamMock.mockImplementation((options: RunOpenAILoginFlowStreamOptions) => {
      stream = options
      return new Promise((resolve, reject) => {
        finish = () => success ? resolve({ account }) : reject(streamFailure('OPENAI_LOGIN_TO_OAUTH_UPDATE_FAILED'))
      })
    })
    expect(harness.bulk.startBulkCreate(makeCreateSettings({ mode: 'create-oauth' }), [makeCredentialRow()], 1)).toBe(true)
    const phase = (value: string) => stream.onEvent?.({ type: 'phase', phase: value, metadata: { oauth_flow: 'codex' } })
    phase('exchange_code')
    expect(harness.bulk.progressItems.value[0]).toMatchObject({
      status: 'running', processed: 0, success: 0,
      logs: [{ currentStep: 'admin.accounts.openaiLogin.flowLog.codexProgress.exchange_code' }]
    })
    phase('persist_account')
    expect(harness.bulk.progressItems.value[0].logs?.[0].currentStep).toBe('admin.accounts.openaiLogin.flowLog.codexProgress.persist_account')
    expect(harness.bulk.bulkReauthFlowStates.value[0].logs.map(event => event.phase)).toEqual(['exchange_code', 'persist_account'])
    if (success) phase('success')
    finish()
    await flushPromises()
    expect(harness.bulk.progressItems.value[0]).toMatchObject({ processed: 1, success: success ? 1 : 0 })
    expect(harness.bulk.bulkReauthFlowStates.value[0].logs.some(event => event.phase === 'success')).toBe(success)
    harness.wrapper.unmount()
  })

  it.each(['create-login', 'create-oauth'] as const)('starts inline %s and accepts an existing account ID without opening options', async (mode) => {
    const existingAccount = makeAccount({ id: 500, type: mode === 'create-oauth' ? 'oauth' : 'web' })
    const harness = mountHarness([existingAccount], [])
    const settings = makeCreateSettings({ mode, mail_provider_id: 7 })
    const rows = [makeCredentialRow()]
    const visibility: boolean[] = []
    const stop = watch(harness.bulk.showBulkReauthOptions, value => visibility.push(value), { flush: 'sync' })
    runOpenAILoginFlowStreamMock.mockResolvedValue({ account: existingAccount })

    expect(harness.bulk.startBulkCreate(settings, rows, 1)).toBe(true)
    expect(harness.bulk.startBulkCreate(settings, rows, 1)).toBe(false)
    expect(harness.bulk.showBulkReauthOptions.value).toBe(false)
    expect(visibility).not.toContain(true)
    expect(runOpenAILoginFlowStreamMock.mock.calls[0][0]).toMatchObject({
      path: mode === 'create-oauth' ? '/admin/openai/login/create-oauth/stream' : '/admin/openai/login/create/stream',
      payload: { concurrency: 8, priority: 3, group_ids: [4, 5], oauth_proxy_id: 12, mail_provider_id: 7, login_method: 'password_totp' }
    })
    await flushPromises()
    expect(harness.bulk.progressItems.value[0]).toMatchObject({ id: 'bulk-create', success: 1, failed: 0, unknown: 0, processed: 1 })
    expect(harness.bulk.bulkReauthFlowStates.value[0]).toMatchObject({ status: 'success', accountId: existingAccount.id })
    expect(harness.bulk.progressItems.value[0].logs).toEqual([expect.objectContaining({
      status: 'success', accountId: existingAccount.id, message: 'admin.accounts.openaiLogin.batchCreate.logSuccess'
    })])
    expect(harness.updated).toEqual([existingAccount])
    expect(harness.reload).toHaveBeenCalledTimes(1)
    expect(rows[0].password).toBe(' private-1 + / ')
    expect(visibility).not.toContain(true)
    stop()
    harness.wrapper.unmount()
  })

  it.each([undefined, ' Shared email account '])('creates Web email rows with isolated mailbox and configuration snapshots: %j', async (name) => {
    const harness = mountHarness([])
    const extra = { openai_image_size_tiers: ['1K', '2K'] }
    const settings = makeCreateSettings({ name, mail_provider_id: 7, extra })
    const rows: OpenAILoginEmailRow[] = [
      { ...makeCredentialRow(2), mailbox_id: 102 },
      makeEmailRow(4, 104),
      makeEmailRow(6)
    ]
    const finish: Array<() => void> = []
    runOpenAILoginFlowStreamMock.mockImplementation((options: RunOpenAILoginFlowStreamOptions) => new Promise((resolve) => {
      const id = 500 + finish.length
      finish.push(() => resolve({ account: makeAccount({ id, name: String(options.payload?.email) }) }))
    }))

    expect(harness.bulk.startBulkCreate(settings, rows, 1, 'email_otp')).toBe(true)
    expect(runOpenAILoginFlowStreamMock).toHaveBeenCalledTimes(1)
    extra.openai_image_size_tiers.push('4K')
    settings.group_ids.push(99)
    settings.client_id = 'changed-client'
    settings.mail_provider_id = 99
    settings.proxy_id = 99
    settings.oauth_proxy_id = 99
    settings.name = 'Changed account name'
    rows[1].email = 'changed@example.com'
    rows[1].mailbox_id = 999
    for (let index = 0; index < rows.length; index++) {
      const options = runOpenAILoginFlowStreamMock.mock.calls[index][0] as RunOpenAILoginFlowStreamOptions
      const email = `new-${[2, 4, 6][index]}@example.com`
      expect(options.path).toBe('/admin/openai/login/create/stream')
      expect(options.payload).toEqual({
        email,
        name: name?.trim() || email,
        ...(index < 2 ? { mailbox_id: [102, 104][index] } : {}),
        extra: { openai_image_size_tiers: ['1K', '2K'] },
        mail_provider_id: 7,
        client_id: 'web-client',
        proxy_id: 11,
        oauth_proxy_id: 12,
        concurrency: 8,
        priority: 3,
        group_ids: [4, 5]
      })
      expect(harness.bulk.bulkReauthFlowStates.value[index].accountName).toBe(name?.trim() || email)
      finish[index]()
      await flushPromises()
    }
    expect(runOpenAILoginFlowStreamMock).toHaveBeenCalledTimes(3)
    expect(apiPostMock).not.toHaveBeenCalled()
    expect(getByIdMock).not.toHaveBeenCalled()
    expect(harness.bulk.progressItems.value[0]).toMatchObject({ total: 3, success: 3, failed: 0, unknown: 0 })
    expect(harness.updated.map(account => account.id)).toEqual([500, 501, 502])
    harness.wrapper.unmount()
  })

  it('validates email rows and optional mailbox IDs while keeping password creation credential-bound', () => {
    const harness = mountHarness([])
    const settings = makeCreateSettings()
    const invalidRows: OpenAILoginEmailRow[][] = [
      [],
      [{ ...makeEmailRow(), line: 0 }],
      [{ ...makeEmailRow(), line: 1.5 }],
      [{ ...makeEmailRow(), email: 'invalid' }],
      [{ ...makeEmailRow(), email: 'invalid,@example.com' }],
      [makeEmailRow(), { ...makeEmailRow(2), email: 'NEW-1@EXAMPLE.COM' }],
      ...[0, -1, 1.5, Number.NaN, Number.MAX_SAFE_INTEGER + 1].map(mailboxId => [makeEmailRow(1, mailboxId)])
    ]
    for (const rows of invalidRows) expect(harness.bulk.startBulkCreate(settings, rows, 1, 'email_otp')).toBe(false)
    expect(harness.bulk.startBulkCreate(settings, [makeEmailRow()], 1)).toBe(false)
    expect(harness.bulk.startBulkCreate(makeCreateSettings({ mode: 'create-oauth' }), [makeEmailRow()], 1, 'email_otp')).toBe(false)
    expect(harness.bulk.bulkReauthTarget.value).toBeNull()
    expect(harness.bulk.showBulkReauthOptions.value).toBe(false)
    expect(runOpenAILoginFlowStreamMock).not.toHaveBeenCalled()
    harness.wrapper.unmount()
  })

  it('binds manual email OTP and workspace challenges to their tasks while releasing waiting slots', async () => {
    const harness = mountHarness([])
    runOpenAILoginFlowStreamMock.mockImplementation(async (options: RunOpenAILoginFlowStreamOptions) => {
      const email = options.payload?.email
      if (email === 'new-1@example.com') {
        await options.onOTPRequired?.('email-session', { session_id: 'email-session', challenge_id: 'email-challenge', verification_type: 'email_otp' })
      } else if (email === 'new-2@example.com') {
        await options.onWorkspaceRequired?.('workspace-session', [{ id: 'personal' }, { id: 'team' }], { session_id: 'workspace-session', challenge_id: 'workspace-challenge' })
      }
      return { account: makeAccount({ id: email === 'new-1@example.com' ? 601 : email === 'new-2@example.com' ? 602 : 603 }) }
    })
    expect(harness.bulk.startBulkCreate(makeCreateSettings(), [makeEmailRow(1), makeEmailRow(2), makeEmailRow(3)], 1, 'email_otp')).toBe(true)
    await flushPromises()
    expect(runOpenAILoginFlowStreamMock).toHaveBeenCalledTimes(3)
    expect(harness.bulk.progressItems.value[0]).toMatchObject({ success: 1, needsAction: 2, processed: 1 })
    const [otpTask, workspaceTask] = harness.bulk.bulkReauthFlowStates.value
    expect(otpTask).toMatchObject({ status: 'needs_action', otpSessionId: 'email-session', otpChallenge: { challenge_id: 'email-challenge', verification_type: 'email_otp' } })
    expect(workspaceTask).toMatchObject({ status: 'needs_action', workspaceSessionId: 'workspace-session', workspaceChallenge: { challenge_id: 'workspace-challenge' } })
    await harness.bulk.submitBulkReauthOTP(workspaceTask.taskKey!, '123456')
    expect(apiPostMock).not.toHaveBeenCalled()
    await harness.bulk.submitBulkReauthOTP(otpTask.taskKey!, '123456')
    expect(apiPostMock).toHaveBeenCalledWith('/admin/openai/login/sessions/email-session/submit-otp', { code: '123456', challenge_id: 'email-challenge', verification_type: 'email_otp' }, { signal: expect.any(AbortSignal) })
    await harness.bulk.submitBulkReauthWorkspace(workspaceTask.taskKey!, 'team')
    expect(apiPostMock).toHaveBeenCalledWith('/admin/openai/login/sessions/workspace-session/select-workspace', { workspace_id: 'team', challenge_id: 'workspace-challenge' }, { signal: expect.any(AbortSignal) })
    await flushPromises()
    expect(harness.bulk.progressItems.value[0]).toMatchObject({ success: 3, needsAction: 0, failed: 0, unknown: 0 })
    expect(harness.bulk.bulkReauthorizing.value).toBe(false)
    expect(runOpenAILoginFlowStreamMock).toHaveBeenCalledTimes(3)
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
    'INVALID_REQUEST',
    'OPENAI_LOGIN_INVALID_TOTP_SECRET',
    'OPENAI_LOGIN_IDENTITY_CONFLICT',
    'OPENAI_LOGIN_PROXY_NOT_FOUND',
    'OPENAI_LOGIN_MAILBOX_EMAIL_MISMATCH',
    'OPENAI_LOGIN_INTERACTION_EXPIRED',
    'OPENAI_LOGIN_PASSWORD_REJECTED',
    'OPENAI_LOGIN_TOTP_REJECTED',
    'OPENAI_LOGIN_TO_OAUTH_AUTHORIZATION_FAILED',
    'OPENAI_LOGIN_TO_OAUTH_TOKEN_EXCHANGE_FAILED'
  ])('keeps pre-persistence %s failures visible and retryable for both create paths', async (reason) => {
    for (const mode of ['create-login', 'create-oauth'] as const) {
      const harness = mountHarness([])
      const row = makeCredentialRow()
      const message = `${reason}: login rejected ${encodeURIComponent(row.password)} ${row.totp_secret} JBSWY3DPEHPK3PXP`
      runOpenAILoginFlowStreamMock.mockReset().mockRejectedValue(streamFailure(reason, message))
      harness.bulk.openBulkCreateOptions(makeCreateSettings({ mode }))
      expect(harness.bulk.confirmBulkReauthOptions(createOptions([row]))).toBe(true)
      await flushPromises()
      expect(runOpenAILoginFlowStreamMock).toHaveBeenCalledWith(expect.objectContaining({
        path: mode === 'create-oauth' ? '/admin/openai/login/create-oauth/stream' : '/admin/openai/login/create/stream'
      }))
      expect(harness.bulk.progressItems.value[0]).toMatchObject({ status: 'error', failed: 1, unknown: 0, processed: 1 })
      expect(harness.bulk.progressItems.value[0].logs).toEqual([expect.objectContaining({
        status: 'error', message: `${reason}: login rejected [REDACTED] [REDACTED] [REDACTED]`
      })])
      expect(harness.bulk.bulkReauthFlowStates.value[0].status).toBe('error')
      expect(harness.bulk.bulkOperationRetryState.value).toMatchObject({ operationId: 'bulk-create', count: 1, canRetry: true, needsCredentials: true })
      const visible = JSON.stringify([harness.bulk.progressItems.value, harness.bulk.bulkReauthFlowStates.value])
      for (const secret of [row.password, encodeURIComponent(row.password), row.totp_secret, 'JBSWY3DPEHPK3PXP']) expect(visible).not.toContain(secret)
      expect(harness.reload).not.toHaveBeenCalled()
      harness.wrapper.unmount()
    }
  })

  it.each([
    ['pre-persistence validation', streamFailure('OPENAI_LOGIN_INVALID_EMAIL'), 'error', 1, 0],
    ['generic server failure', streamFailure('INTERNAL_SERVER_ERROR'), 'unknown', 0, 1],
    ['post-create group configuration failure', streamFailure('OPENAI_LOGIN_GROUP_REPO_NOT_CONFIGURED'), 'unknown', 0, 1],
    ['post-create group validation failure', streamFailure('GROUP_NOT_FOUND'), 'unknown', 0, 1],
    ['generic OAuth update failure', streamFailure('OPENAI_LOGIN_TO_OAUTH_UPDATE_FAILED'), 'unknown', 0, 1],
    ['credential persistence failure', streamFailure('OPENAI_LOGIN_CREDENTIAL_SAVE_FAILED'), 'unknown', 0, 1],
    ['connection interruption after result', streamFailure('OPENAI_LOGIN_CONNECTION_INTERRUPTED'), 'unknown', 0, 1],
    ['server cancellation', streamFailure('OPENAI_LOGIN_CANCELLED'), 'unknown', 0, 1],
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
    if (['unstructured failure', 'untrusted reason', 'mismatched terminal reason', 'nonterminal event'].includes(label)) {
      expect(harness.bulk.progressItems.value[0].logs?.[0].message).toBe('admin.accounts.openaiLogin.batchCreate.streamIncomplete')
    } else {
      expect(harness.bulk.progressItems.value[0].logs?.[0].message).toContain(failure.message)
    }
    if (unknown) {
      expect(harness.bulk.progressItems.value[0].logs?.[0].message).toContain('admin.accounts.openaiLogin.batchCreate.streamIncomplete')
      expect(harness.bulk.bulkOperationRetryState.value).toMatchObject({ count: 1, canRetry: true, needsCredentials: true })
    }
    expect(runOpenAILoginFlowStreamMock).toHaveBeenCalledTimes(1)
    expect(harness.reload).toHaveBeenCalledTimes(unknown ? 1 : 0)
  })

  it.each([
    ['create-login', 'INTERNAL_SERVER_ERROR'],
    ['create-oauth', 'INTERNAL_SERVER_ERROR'],
    ['create-login', 'OPENAI_LOGIN_GROUP_REPO_NOT_CONFIGURED'],
    ['create-oauth', 'OPENAI_LOGIN_GROUP_REPO_NOT_CONFIGURED'],
    ['create-login', 'OPENAI_LOGIN_TO_OAUTH_UPDATE_FAILED'],
    ['create-oauth', 'OPENAI_LOGIN_TO_OAUTH_UPDATE_FAILED']
  ] as const)('retains redacted %s server errors for user-initiated retry: %s', async (mode, reason) => {
    const harness = mountHarness([])
    const row = makeCredentialRow()
    runOpenAILoginFlowStreamMock.mockRejectedValue(streamFailure(reason, `Server result uncertain: ${reason}; ${encodeURIComponent(row.password)} ${row.totp_secret} JBSWY3DPEHPK3PXP`))
    harness.bulk.openBulkCreateOptions(makeCreateSettings({ mode }))
    expect(harness.bulk.confirmBulkReauthOptions(createOptions([row]))).toBe(true)
    await flushPromises()
    expect(harness.bulk.progressItems.value[0]).toMatchObject({ status: 'unknown', unknown: 1, failed: 0, processed: 1 })
    expect(harness.bulk.progressItems.value[0].logs).toEqual([expect.objectContaining({
      status: 'unknown', message: `Server result uncertain: ${reason}; [REDACTED] [REDACTED] [REDACTED]\nadmin.accounts.openaiLogin.batchCreate.streamIncomplete`
    })])
    expect(harness.bulk.bulkReauthFlowStates.value[0].status).toBe('unknown')
    const visible = JSON.stringify([harness.bulk.progressItems.value, harness.bulk.bulkReauthFlowStates.value, harness.bulk.bulkOperationRetryState.value])
    for (const secret of [row.password, encodeURIComponent(row.password), row.totp_secret, 'JBSWY3DPEHPK3PXP']) expect(visible).not.toContain(secret)
    expect(harness.bulk.bulkOperationRetryState.value).toMatchObject({ count: 1, canRetry: true, needsCredentials: true })
    expect(runOpenAILoginFlowStreamMock).toHaveBeenCalledTimes(1)
    harness.wrapper.unmount()
  })

  it('uses a safe unknown fallback for untrusted credential-bearing response text', async () => {
    const response = [
      JSON.stringify({ access_token: 'unsubmitted-access-token', refresh_token: 'unsubmitted-refresh-token' }),
      'Upstream response Authorization: Bearer unsubmitted-bearer',
      'Upstream response Set-Cookie: session=unsubmitted-cookie',
      'Upstream response access_token=unsubmitted-text-token'
    ].join('\n')
    for (const mode of ['create-login', 'create-oauth'] as const) {
      const harness = mountHarness([])
      runOpenAILoginFlowStreamMock.mockReset().mockRejectedValue(new Error(response))
      harness.bulk.openBulkCreateOptions(makeCreateSettings({ mode }))
      expect(harness.bulk.confirmBulkReauthOptions(createOptions())).toBe(true)
      await flushPromises()
      expect(harness.bulk.progressItems.value[0]).toMatchObject({ status: 'unknown', unknown: 1, failed: 0 })
      expect(harness.bulk.progressItems.value[0].logs?.[0].message).toBe('admin.accounts.openaiLogin.batchCreate.streamIncomplete')
      expect(harness.bulk.bulkReauthFlowStates.value[0].status).toBe('unknown')
      expect(JSON.stringify([harness.bulk.progressItems.value, harness.bulk.bulkReauthFlowStates.value])).not.toContain('unsubmitted-')
      expect(harness.bulk.bulkOperationRetryState.value).toMatchObject({ count: 1, canRetry: true, needsCredentials: true })
      expect(runOpenAILoginFlowStreamMock).toHaveBeenCalledTimes(1)
      harness.wrapper.unmount()
    }
  })

  it.each(['create-login', 'create-oauth'] as const)('redacts trusted %s terminal JSON before adding the unknown hint', async (mode) => {
    const harness = mountHarness([])
    const response = { message: 'Upstream login refused', access_token: 'unsubmitted-access-token', refresh_token: 'unsubmitted-refresh-token', nested: { cookie: 'unsubmitted-cookie', password: 'unsubmitted-password', client_secret: 'unsubmitted-client-secret', api_key: 'unsubmitted-api-key' } }
    const failure = streamFailure('INTERNAL_SERVER_ERROR', JSON.stringify(response))
    failure.message = 'Authorization: Bearer unsubmitted-error-token'
    runOpenAILoginFlowStreamMock.mockRejectedValue(failure)
    harness.bulk.openBulkCreateOptions(makeCreateSettings({ mode }))
    expect(harness.bulk.confirmBulkReauthOptions(createOptions())).toBe(true)
    await flushPromises()
    const [message, hint] = harness.bulk.progressItems.value[0].logs![0].message.split('\n')
    expect(JSON.parse(message)).toEqual({ message: 'Upstream login refused', access_token: '[REDACTED]', refresh_token: '[REDACTED]', nested: { cookie: '[REDACTED]', password: '[REDACTED]', client_secret: '[REDACTED]', api_key: '[REDACTED]' } })
    expect(hint).toBe('admin.accounts.openaiLogin.batchCreate.streamIncomplete')
    const task = harness.bulk.bulkReauthFlowStates.value[0]
    for (const secret of [response.access_token, response.refresh_token, ...Object.values(response.nested), 'unsubmitted-error-token']) {
      expect(JSON.stringify(task)).not.toContain(secret)
      expect(JSON.stringify(harness.bulk.progressItems.value[0].logs)).not.toContain(secret)
    }
    expect(harness.bulk.bulkOperationRetryState.value).toMatchObject({ count: 1, canRetry: true, needsCredentials: true })
    expect(runOpenAILoginFlowStreamMock).toHaveBeenCalledTimes(1)
    harness.wrapper.unmount()
  })

  it.each([
    'Authorization: Bearer unsubmitted-bearer',
    'Set-Cookie: session=unsubmitted-cookie',
    'access_token=unsubmitted-token',
    'Upstream response: {"access_token":"unsubmitted-token","refresh_token":"unsubmitted-refresh"}'
  ])('uses a safe fallback for credential-bearing terminal text: %s', async (message) => {
    const harness = mountHarness([])
    runOpenAILoginFlowStreamMock.mockRejectedValue(streamFailure('INTERNAL_SERVER_ERROR', message))
    harness.bulk.openBulkCreateOptions(makeCreateSettings())
    expect(harness.bulk.confirmBulkReauthOptions(createOptions())).toBe(true)
    await flushPromises()
    expect(harness.bulk.progressItems.value[0].logs?.[0].message).toBe('admin.accounts.openaiLogin.batchCreate.streamIncomplete')
    expect(JSON.stringify(harness.bulk.bulkReauthFlowStates.value)).not.toContain('unsubmitted-')
    expect(JSON.stringify(harness.bulk.progressItems.value[0].logs)).not.toContain('unsubmitted-')
    expect(harness.bulk.bulkOperationRetryState.value).toMatchObject({ count: 1, canRetry: true, needsCredentials: true })
    expect(runOpenAILoginFlowStreamMock).toHaveBeenCalledTimes(1)
    harness.wrapper.unmount()
  })

  it.each([
    'resolve proxy: password=unsubmitted-password',
    'resolve proxy: passwd="unsubmitted-password"',
    'resolve proxy: client_secret=unsubmitted-client-secret',
    'resolve proxy: api_key=unsubmitted-api-key',
    'resolve proxy: API key: unsubmitted-api-key',
    'resolve proxy: security_summary=unsubmitted-security-summary',
    'resolve proxy: totp=unsubmitted-totp',
    'resolve proxy: https://unsubmitted-user:unsubmitted-password@proxy.example:8080',
    'resolve proxy: socks5://unsubmitted-user:unsubmitted-password@proxy.example:1080',
    'resolve proxy: https://unsubmitted-user:unsubmitted-password%2Fwith%20space@proxy.example:8080'
  ])('keeps proxy error logs safe before the terminal failure: %s', async (message) => {
    for (const mode of ['create-login', 'create-oauth'] as const) {
      const harness = mountHarness([])
      const reason = mode === 'create-oauth' ? 'OPENAI_LOGIN_TO_OAUTH_PROXY_NOT_FOUND' : 'OPENAI_LOGIN_PROXY_NOT_FOUND'
      const phase = mode === 'create-oauth' ? 'error' : 'start_login'
      const metadata = { flow: mode === 'create-oauth' ? 'oauth_create' : 'create' }
      runOpenAILoginFlowStreamMock.mockReset().mockImplementation(async (options: RunOpenAILoginFlowStreamOptions) => {
        options.onEvent?.({ type: 'error', level: 'error', phase, metadata, message: `error: code=400 reason="${reason}" message="${message}" metadata=map[]` })
        throw streamFailure(reason, message)
      })
      harness.bulk.openBulkCreateOptions(makeCreateSettings({ mode }))
      expect(harness.bulk.confirmBulkReauthOptions(createOptions())).toBe(true)
      expect(harness.bulk.progressItems.value[0]).toMatchObject({ status: 'running', failed: 0, unknown: 0 })
      expect(harness.bulk.bulkReauthFlowStates.value[0]).toMatchObject({
        status: 'running', logs: [{ type: 'error', level: 'error', phase, metadata, message: 'admin.accounts.openaiLogin.flowLog.error' }]
      })
      expect(JSON.stringify([harness.bulk.progressItems.value, harness.bulk.bulkReauthFlowStates.value])).not.toContain('unsubmitted-')
      await flushPromises()
      expect(harness.bulk.progressItems.value[0]).toMatchObject({ status: 'error', failed: 1, unknown: 0 })
      expect(harness.bulk.progressItems.value[0].logs?.[0].message).toBe('admin.accounts.openaiLogin.batchCreate.failed')
      expect(JSON.stringify([harness.bulk.progressItems.value, harness.bulk.bulkReauthFlowStates.value])).not.toContain('unsubmitted-')
      expect(harness.bulk.bulkOperationRetryState.value).toMatchObject({ count: 1, canRetry: true })
      harness.wrapper.unmount()
    }
  })

  it.each(['proxy not found', 'resolve proxy: connection refused'])('retains an ordinary proxy failure reason: %s', async (message) => {
    for (const mode of ['create-login', 'create-oauth'] as const) {
      const harness = mountHarness([])
      const reason = mode === 'create-oauth' ? 'OPENAI_LOGIN_TO_OAUTH_PROXY_NOT_FOUND' : 'OPENAI_LOGIN_PROXY_NOT_FOUND'
      const event = {
        type: 'error' as const, level: 'error', phase: 'start_login', reason, message,
        metadata: { flow: mode === 'create-oauth' ? 'oauth_create' : 'create' },
        session_id: 'logged-session', challenge_id: 'logged-challenge', verification_type: 'totp' as const,
        required_fields: ['password', 'totp_secret'] as Array<'password' | 'totp_secret'>,
        credentials_status: { password: true, totp_secret: false }
      }
      runOpenAILoginFlowStreamMock.mockReset().mockImplementation(async (options: RunOpenAILoginFlowStreamOptions) => {
        options.onEvent?.(event)
        throw streamFailure(reason, message)
      })
      harness.bulk.openBulkCreateOptions(makeCreateSettings({ mode }))
      expect(harness.bulk.confirmBulkReauthOptions(createOptions())).toBe(true)
      expect(harness.bulk.bulkReauthFlowStates.value[0]).toMatchObject({ status: 'running', logs: [event] })
      expect(harness.bulk.progressItems.value[0]).toMatchObject({ status: 'running', failed: 0 })
      await flushPromises()
      expect(harness.bulk.progressItems.value[0].logs?.[0]).toMatchObject({ status: 'error', message })
      expect(harness.bulk.bulkReauthFlowStates.value[0].logs).toEqual([event])
      expect(harness.bulk.bulkOperationRetryState.value).toMatchObject({ count: 1, canRetry: true })
      harness.wrapper.unmount()
    }
  })

  it.each(['credentials', 'otp', 'workspace'] as const)('settles an expired %s interaction as a retryable create failure', async (kind) => {
    for (const mode of ['create-login', 'create-oauth'] as const) {
      const harness = mountHarness([])
      const challenge = { session_id: 'expired-create-input', challenge_id: 'expired-challenge' }
      runOpenAILoginFlowStreamMock.mockReset().mockImplementation(async (options: RunOpenAILoginFlowStreamOptions) => {
        if (kind === 'credentials') void options.onCredentialsRequired?.(challenge)
        else if (kind === 'otp') void options.onOTPRequired?.(challenge.session_id, challenge)
        else void options.onWorkspaceRequired?.(challenge.session_id, [{ id: 'personal' }], challenge)
        throw streamFailure('OPENAI_LOGIN_INTERACTION_EXPIRED', 'login input expired; restart authorization')
      })
      harness.bulk.openBulkCreateOptions(makeCreateSettings({ mode }))
      expect(harness.bulk.confirmBulkReauthOptions(createOptions())).toBe(true)
      await flushPromises()
      expect(harness.bulk.progressItems.value[0]).toMatchObject({ status: 'error', failed: 1, unknown: 0, needsAction: 0, processed: 1 })
      expect(harness.bulk.progressItems.value[0].logs?.[0]).toMatchObject({ status: 'error', message: 'login input expired; restart authorization' })
      expect(harness.bulk.bulkReauthFlowStates.value[0]).toMatchObject({ status: 'error', credentialsResolver: undefined, otpResolver: undefined, workspaceResolver: undefined })
      expect(harness.bulk.bulkOperationRetryState.value).toMatchObject({ count: 1, canRetry: true, needsCredentials: true })
      harness.wrapper.unmount()
    }
  })

  it.each([
    ['create-login', 'OPENAI_LOGIN_PASSWORD_REJECTED'],
    ['create-oauth', 'OPENAI_LOGIN_PASSWORD_REJECTED'],
    ['create-login', 'OPENAI_LOGIN_INTERACTION_EXPIRED'],
    ['create-oauth', 'OPENAI_LOGIN_INTERACTION_EXPIRED']
  ] as const)('keeps a canceled %s request unknown when %s races with cancellation', async (mode, reason) => {
    const harness = mountHarness([])
    runOpenAILoginFlowStreamMock.mockRejectedValue(streamFailure(reason, 'Login failed'))
    harness.bulk.openBulkCreateOptions(makeCreateSettings({ mode }))
    expect(harness.bulk.confirmBulkReauthOptions(createOptions())).toBe(true)
    harness.bulk.cancelBulkReauthAccount(harness.bulk.bulkReauthFlowStates.value[0].taskKey!)
    await flushPromises()
    expect(harness.bulk.progressItems.value[0]).toMatchObject({ status: 'unknown', unknown: 1, failed: 0 })
    expect(harness.bulk.progressItems.value[0].logs?.[0].message).toBe('admin.accounts.openaiLogin.batchCreate.cancelledUnknown')
    expect(harness.bulk.bulkOperationRetryState.value).toMatchObject({ count: 1, canRetry: true, needsCredentials: true })
    expect(runOpenAILoginFlowStreamMock).toHaveBeenCalledTimes(1)
    harness.wrapper.unmount()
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
    expect(harness.bulk.bulkReauthAuthorizationState.value).toBeNull()
    expect(harness.bulk.bulkReauthFlowStates.value[0].status).toBe('needs_action')
    expect(apiPostMock).not.toHaveBeenCalled()
    harness.bulk.cancelBulkReauthAccount(firstKey)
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
    expect(harness.bulk.bulkOperationRetryState.value).toMatchObject({ count: 0, canRetry: false })
    expect(harness.bulk.retryBulkOperation('bulk-create')).toBe(false)
    harness.wrapper.unmount()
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
    harness.bulk.openBulkCreateOptions(makeCreateSettings({ mode }))
    harness.bulk.confirmBulkReauthOptions(createOptions([makeCredentialRow(1), makeCredentialRow(2)]))
    const oldKey = harness.bulk.bulkReauthFlowStates.value[0].taskKey
    harness.bulk.cancelBulkReauth()
    await flushPromises()
    expect(harness.bulk.progressItems.value[0]).toMatchObject({ success: 0, unknown: 1, skipped: 1, failed: 0, processed: 2 })
    expect(harness.bulk.bulkOperationRetryState.value).toMatchObject({ count: 1, canRetry: true, needsCredentials: true })
    expect(runOpenAILoginFlowStreamMock).toHaveBeenCalledTimes(1)
    expect(harness.bulk.retryBulkOperation('bulk-create')).toBe(true)
    expect(harness.bulk.retryBulkOperation('bulk-create')).toBe(false)
    expect(harness.bulk.bulkReauthFlowStates.value[0].taskKey).not.toBe(oldKey)
    expect(runOpenAILoginFlowStreamMock).toHaveBeenCalledTimes(2)
    const retryStream = runOpenAILoginFlowStreamMock.mock.calls[1][0] as RunOpenAILoginFlowStreamOptions
    expect(retryStream.path).toBe(mode === 'create-oauth' ? '/admin/openai/login/create-oauth/stream' : '/admin/openai/login/create/stream')
    expect(retryStream.payload).toMatchObject({ email: 'new-1@example.com' })
    expect(retryStream.payload).not.toHaveProperty('password')
    expect(retryStream.payload).not.toHaveProperty('totp_secret')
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

describe('useAccountBulkOperations create workspace reuse', () => {
  const organization = (id = 'org-a'): OpenAIWorkspaceOption => ({ id, kind: 'organization', name: 'Same team name' })
  const personal = (id: string): OpenAIWorkspaceOption => ({ id, kind: 'personal' })
  const selectedCalls = () => apiPostMock.mock.calls.filter(([path]) => path.endsWith('/select-workspace'))

  const startWorkspaceBatch = (candidates: OpenAIWorkspaceOption[][], delayed: number[] = [], mode: OpenAILoginCreateSettings['mode'] = 'create-login') => {
    const streams = new Map<number, RunOpenAILoginFlowStreamOptions>()
    const arrivals = new Map<number, () => void>()
    const gates = new Map(delayed.map((index) => [index, new Promise<void>((resolve) => { arrivals.set(index, resolve) })]))
    runOpenAILoginFlowStreamMock.mockImplementation(async (options: RunOpenAILoginFlowStreamOptions) => {
      const index = Number(String(options.payload?.email).match(/new-(\d+)/)?.[1]) - 1
      streams.set(index, options)
      await gates.get(index)
      await options.onWorkspaceRequired?.(`session-${index}`, candidates[index]!, { session_id: `session-${index}`, challenge_id: `challenge-${index}` })
      return { account: makeAccount({ id: 1000 + index }) }
    })
    const harness = mountHarness([])
    const rows = candidates.map((_, index) => ({ ...makeCredentialRow(index + 1), totp_secret: index % 2 ? 'GEZD GNBV GY3T QOJQ' : 'jbsw y3dp ehpk 3pxp' }))
    harness.bulk.openBulkCreateOptions(makeCreateSettings({ mode }))
    expect(harness.bulk.confirmBulkReauthOptions({ ...createOptions(rows), concurrency: 5 })).toBe(true)
    const key = (index: number) => harness.bulk.bulkReauthFlowStates.value[index]!.taskKey!
    return { ...harness, streams, arrivals, rows, key }
  }

  beforeEach(() => {
    runOpenAILoginFlowStreamMock.mockReset()
    apiPostMock.mockReset().mockResolvedValue({})
    showErrorMock.mockReset()
  })

  it('keeps each workspace manual until reuse is explicitly checked', async () => {
    const batch = startWorkspaceBatch([[organization()], [organization()], [organization()]])
    await flushPromises()
    await batch.bulk.submitBulkReauthWorkspace(batch.key(0), 'org-a')
    await flushPromises()
    expect(selectedCalls()).toHaveLength(1)
    expect(batch.bulk.progressItems.value[0]).toMatchObject({ processed: 1, success: 1, needsAction: 2 })
    await batch.bulk.submitBulkReauthWorkspace(batch.key(1), 'org-a')
    await batch.bulk.submitBulkReauthWorkspace(batch.key(2), 'org-a')
    await flushPromises()
    expect(selectedCalls()).toHaveLength(3)
    expect(batch.bulk.progressItems.value[0]).toMatchObject({ total: 3, processed: 3, success: 3, failed: 0, needsAction: 0 })
    batch.wrapper.unmount()
  })

  it.each(['create-login', 'create-oauth'] as const)('reuses an accepted organization choice for waiting and later %s rows while keeping authentication per account', async (mode) => {
    const batch = startWorkspaceBatch([[organization()], [personal('person-2'), organization()], [organization(), personal('person-3')]], [2], mode)
    await flushPromises()
    expect(batch.bulk.progressItems.value[0]).toMatchObject({ success: 0, needsAction: 2 })
    for (const [index, stream] of batch.streams) {
      expect(stream.path).toBe(mode === 'create-login' ? '/admin/openai/login/create/stream' : '/admin/openai/login/create-oauth/stream')
      expect(stream.payload).toMatchObject({ email: batch.rows[index]!.email, password: { password: batch.rows[index]!.password }, totp_secret: index % 2 ? 'GEZDGNBVGY3TQOJQ' : 'JBSWY3DPEHPK3PXP' })
      stream.onEvent?.({ type: 'log', message: `password=${batch.rows[index]!.password} totp_secret=${stream.payload!.totp_secret}` })
    }
    const visible = JSON.stringify([batch.bulk.bulkReauthFlowStates.value, batch.bulk.progressItems.value])
    for (const row of batch.rows) expect(visible).not.toContain(row.password)
    expect(visible).not.toContain('JBSWY3DPEHPK3PXP')
    expect(visible).not.toContain('GEZDGNBVGY3TQOJQ')
    batch.bulk.openBulkReauthAuthorization(batch.key(0))
    batch.bulk.closeBulkReauthAuthorization()
    expect(batch.streams.get(0)!.signal?.aborted).toBe(false)
    expect(batch.bulk.bulkReauthorizing.value).toBe(true)
    batch.bulk.openBulkReauthAuthorization(batch.key(0))
    await batch.bulk.submitBulkReauthWorkspace(batch.key(0), 'org-a', true)
    await flushPromises()
    expect(selectedCalls()).toHaveLength(2)
    batch.arrivals.get(2)!()
    await flushPromises()
    expect(selectedCalls().map(([path, body]) => [path, body])).toEqual([0, 1, 2].map((index) => [`/admin/openai/login/sessions/session-${index}/select-workspace`, { workspace_id: 'org-a', challenge_id: `challenge-${index}` }]))
    for (const [index, stream] of batch.streams) expect(stream.payload).toMatchObject({ password: { password: batch.rows[index]!.password }, totp_secret: index % 2 ? 'GEZDGNBVGY3TQOJQ' : 'JBSWY3DPEHPK3PXP' })
    expect(batch.bulk.progressItems.value[0]).toMatchObject({ total: 3, processed: 3, success: 3, failed: 0, unknown: 0, needsAction: 0 })
    expect(batch.updated.map((account) => account.id)).toEqual([1000, 1001, 1002])
    batch.wrapper.unmount()
  })

  it('uses each account own unique personal ID instead of copying the first ID', async () => {
    const batch = startWorkspaceBatch([[personal('personal-1'), organization()], [organization(), personal('personal-2')], [personal('personal-3')]], [2])
    await flushPromises()
    await batch.bulk.submitBulkReauthWorkspace(batch.key(0), 'personal-1', true)
    await flushPromises()
    batch.arrivals.get(2)!()
    await flushPromises()
    expect(selectedCalls().map(([, body]) => body.workspace_id)).toEqual(['personal-1', 'personal-2', 'personal-3'])
    expect(batch.bulk.progressItems.value[0]).toMatchObject({ success: 3, needsAction: 0 })
    batch.wrapper.unmount()
  })

  it.each([
    ['same name with a different ID', [organization('org-b')]],
    ['missing target', [personal('personal-2')]],
    ['missing kind', [{ id: 'org-a', name: 'Same team name' }]],
    ['null kind', [{ id: 'org-a', kind: null }]],
    ['unknown team kind', [{ id: 'org-a', kind: 'team' }]],
    ['unknown kind', [{ id: 'org-a', kind: 'future-kind' }]],
    ['duplicate target', [organization(), organization()]],
    ['duplicate unrelated candidate', [organization(), organization('org-b'), organization('org-b')]],
    ['multiple personal candidates', [organization(), personal('personal-1'), personal('personal-2')]],
    ['unclassified unrelated candidate', [organization(), { id: 'legacy' }]],
    ['blank candidate ID', [organization(), { id: ' ', kind: 'organization' }]],
    ['different ID case', [organization('ORG-A')]],
    ['different ID whitespace', [organization(' org-a ')]]
  ] as Array<[string, OpenAIWorkspaceOption[]]>)('keeps %s for manual handling and continues other matching accounts', async (_, candidates) => {
    const batch = startWorkspaceBatch([[organization()], candidates, [organization()]])
    await flushPromises()
    await batch.bulk.submitBulkReauthWorkspace(batch.key(0), 'org-a', true)
    await flushPromises()
    expect(selectedCalls().map(([path]) => path)).toEqual(['/admin/openai/login/sessions/session-0/select-workspace', '/admin/openai/login/sessions/session-2/select-workspace'])
    expect(batch.bulk.bulkReauthFlowStates.value[1]).toMatchObject({ status: 'needs_action', workspaceSubmitting: false })
    expect(batch.bulk.progressItems.value[0]).toMatchObject({ processed: 2, success: 2, needsAction: 1 })
    batch.bulk.cancelBulkReauth()
    await flushPromises()
    expect(batch.bulk.progressItems.value[0]).toMatchObject({ success: 2, unknown: 1, needsAction: 0 })
    batch.wrapper.unmount()
  })

  it.each([
    [organization('org-a')],
    [{ id: 'personal-2' }],
    [{ id: 'personal-2', kind: 'unknown' }],
    [personal('personal-2'), personal('personal-3')],
    [personal('personal-2'), personal('personal-2')]
  ].map((candidates) => [candidates]))('keeps absent or ambiguous personal choices manual: %j', async (candidates) => {
    const batch = startWorkspaceBatch([[personal('personal-1')], candidates])
    await flushPromises()
    await batch.bulk.submitBulkReauthWorkspace(batch.key(0), 'personal-1', true)
    await flushPromises()
    expect(selectedCalls()).toHaveLength(1)
    expect(batch.bulk.progressItems.value[0]).toMatchObject({ processed: 1, needsAction: 1 })
    batch.wrapper.unmount()
    await flushPromises()
  })

  it('does not create a preference after the first submission fails or an ordinary retry succeeds', async () => {
    const batch = startWorkspaceBatch([[organization()], [organization()]])
    await flushPromises()
    apiPostMock.mockRejectedValueOnce(new Error('Selection rejected'))
    await batch.bulk.submitBulkReauthWorkspace(batch.key(0), 'org-a', true)
    await flushPromises()
    expect(selectedCalls()).toHaveLength(1)
    expect(batch.bulk.bulkReauthFlowStates.value[0]).toMatchObject({ status: 'needs_action', workspaceError: 'Selection rejected', workspaceSubmitting: false })
    await batch.bulk.submitBulkReauthWorkspace(batch.key(0), 'org-a')
    await flushPromises()
    expect(selectedCalls()).toHaveLength(2)
    expect(batch.bulk.bulkReauthFlowStates.value[1].status).toBe('needs_action')
    await batch.bulk.submitBulkReauthWorkspace(batch.key(1), 'org-a')
    await flushPromises()
    expect(batch.bulk.progressItems.value[0]).toMatchObject({ success: 2, needsAction: 0 })
    batch.wrapper.unmount()
  })

  it('tries failed automatic selections once, deduplicates events and allows manual retry', async () => {
    const batch = startWorkspaceBatch([[organization()], [organization()], [organization()]])
    await flushPromises()
    apiPostMock.mockResolvedValueOnce({}).mockRejectedValueOnce(new Error('Temporary selection error'))
    await batch.bulk.submitBulkReauthWorkspace(batch.key(0), 'org-a', true)
    await flushPromises()
    expect(selectedCalls()).toHaveLength(3)
    const state = batch.bulk.bulkReauthFlowStates.value[1]
    expect(state).toMatchObject({ status: 'needs_action', workspaceError: 'Temporary selection error', workspaceSubmitting: false })
    const stream = batch.streams.get(1)!
    stream.onWorkspaceRequired?.('session-1', [organization()], { session_id: 'session-1', challenge_id: 'challenge-1' })
    stream.onWorkspaceRequired?.('session-1', [organization()], { session_id: 'session-1', challenge_id: 'challenge-1' })
    await flushPromises()
    expect(selectedCalls()).toHaveLength(3)
    expect(batch.bulk.progressItems.value[0]).toMatchObject({ processed: 2, success: 2, needsAction: 1 })
    await batch.bulk.submitBulkReauthWorkspace(batch.key(1), 'org-a')
    await flushPromises()
    expect(selectedCalls()).toHaveLength(4)
    expect(batch.bulk.progressItems.value[0]).toMatchObject({ processed: 3, success: 3, needsAction: 0 })
    batch.wrapper.unmount()
  })

  it('changes preference only after another explicit reuse confirmation and only for unsubmitted rows', async () => {
    const batch = startWorkspaceBatch([[organization()], [organization('org-b')], [organization(), organization('org-b')], [organization('org-b')], [organization(), organization('org-b')]], [2, 3, 4])
    await flushPromises()
    await batch.bulk.submitBulkReauthWorkspace(batch.key(0), 'org-a', true)
    await batch.bulk.submitBulkReauthWorkspace(batch.key(1), 'org-b')
    batch.arrivals.get(2)!()
    await flushPromises()
    expect(selectedCalls().map(([, body]) => body.workspace_id)).toEqual(['org-a', 'org-b', 'org-a'])
    batch.arrivals.get(3)!()
    await flushPromises()
    expect(selectedCalls()).toHaveLength(3)
    await batch.bulk.submitBulkReauthWorkspace(batch.key(3), 'org-b', true)
    batch.arrivals.get(4)!()
    await flushPromises()
    expect(selectedCalls().map(([, body]) => body.workspace_id)).toEqual(['org-a', 'org-b', 'org-a', 'org-b', 'org-b'])
    expect(batch.bulk.progressItems.value[0]).toMatchObject({ processed: 5, success: 5, needsAction: 0 })
    batch.wrapper.unmount()
  })

  it.each([
    [{ id: 'org-a' }],
    [{ id: 'org-a', kind: 'team' }],
    [organization(), organization()],
    [personal('personal-a'), personal('personal-b')]
  ].map((candidates) => [candidates]))('does not establish reuse from an ambiguous manual source: %j', async (candidates) => {
    const selectedId = candidates[0]!.id
    const batch = startWorkspaceBatch([candidates, [organization(selectedId)]])
    await flushPromises()
    await batch.bulk.submitBulkReauthWorkspace(batch.key(0), selectedId, true)
    await flushPromises()
    expect(selectedCalls()).toHaveLength(1)
    expect(batch.bulk.progressItems.value[0]).toMatchObject({ success: 1, needsAction: 1 })
    batch.wrapper.unmount()
    await flushPromises()
  })

  it('leaves expired automatic candidates for manual handling while continuing valid challenges', async () => {
    const batch = startWorkspaceBatch([[organization()], [organization()], [organization()]])
    await flushPromises()
    batch.bulk.bulkReauthFlowStates.value[1]!.workspaceChallenge!.expires_at = new Date(Date.now() - 1000).toISOString()
    await batch.bulk.submitBulkReauthWorkspace(batch.key(0), 'org-a', true)
    await flushPromises()
    expect(selectedCalls().map(([path]) => path)).toEqual(['/admin/openai/login/sessions/session-0/select-workspace', '/admin/openai/login/sessions/session-2/select-workspace'])
    expect(batch.bulk.progressItems.value[0]).toMatchObject({ success: 2, needsAction: 1 })
    batch.wrapper.unmount()
    await flushPromises()
  })

  it('selects 100 accounts with one explicit confirmation and serial automatic requests', async () => {
    let active = 0
    let maximum = 0
    apiPostMock.mockImplementation(async () => {
      active++
      maximum = Math.max(maximum, active)
      await new Promise<void>((resolve) => queueMicrotask(resolve))
      active--
      return {}
    })
    const batch = startWorkspaceBatch(Array.from({ length: 100 }, () => [organization(), personal('personal-local')]))
    await flushPromises()
    expect(batch.bulk.progressItems.value[0]).toMatchObject({ total: 100, processed: 0, needsAction: 100 })
    await batch.bulk.submitBulkReauthWorkspace(batch.key(0), 'org-a', true)
    await flushPromises()
    expect(selectedCalls()).toHaveLength(100)
    expect(new Set(selectedCalls().map(([path]) => path)).size).toBe(100)
    expect(new Set(selectedCalls().map(([, body]) => body.challenge_id)).size).toBe(100)
    expect(selectedCalls().every(([, body]) => body.workspace_id === 'org-a')).toBe(true)
    expect(maximum).toBe(1)
    expect(batch.bulk.progressItems.value[0]).toMatchObject({ total: 100, processed: 100, success: 100, failed: 0, unknown: 0, skipped: 0, needsAction: 0, status: 'success' })
    expect(batch.updated).toHaveLength(100)
    expect(batch.reload).toHaveBeenCalledTimes(1)
    batch.wrapper.unmount()
  })

  it('isolates late submission responses from a replacement challenge and never establishes their preference', async () => {
    const streams: RunOpenAILoginFlowStreamOptions[] = []
    runOpenAILoginFlowStreamMock.mockImplementation((options: RunOpenAILoginFlowStreamOptions) => {
      streams.push(options)
      options.onWorkspaceRequired?.(`session-${streams.length}`, [organization()], { session_id: `session-${streams.length}`, challenge_id: 'original' })
      return new Promise(() => {})
    })
    const harness = mountHarness([])
    harness.bulk.openBulkCreateOptions(makeCreateSettings())
    harness.bulk.confirmBulkReauthOptions(createOptions([makeCredentialRow(1), makeCredentialRow(2)]))
    await flushPromises()
    const firstKey = harness.bulk.bulkReauthFlowStates.value[0].taskKey!
    let finish!: () => void
    apiPostMock.mockImplementationOnce(() => new Promise((resolve) => { finish = () => resolve({}) }))
    const submitting = harness.bulk.submitBulkReauthWorkspace(firstKey, 'org-a', true)
    streams[0]!.onWorkspaceRequired?.('session-1', [organization('org-b')], { session_id: 'session-1', challenge_id: 'replacement' })
    await flushPromises()
    finish()
    await submitting
    await flushPromises()
    expect(harness.bulk.bulkReauthFlowStates.value[0]).toMatchObject({ status: 'needs_action', workspaceChallenge: { challenge_id: 'replacement' }, workspaceSubmitting: false })
    expect(harness.bulk.bulkReauthFlowStates.value[1].status).toBe('needs_action')
    expect(selectedCalls()).toHaveLength(1)
    harness.wrapper.unmount()
    await flushPromises()
  })

  it('keeps a replacement challenge intact when an old automatic response arrives', async () => {
    const streams: RunOpenAILoginFlowStreamOptions[] = []
    runOpenAILoginFlowStreamMock.mockImplementation((options: RunOpenAILoginFlowStreamOptions) => {
      streams.push(options)
      options.onWorkspaceRequired?.(`session-${streams.length}`, [organization()], { session_id: `session-${streams.length}`, challenge_id: 'original' })
      return new Promise(() => {})
    })
    const harness = mountHarness([])
    harness.bulk.openBulkCreateOptions(makeCreateSettings())
    harness.bulk.confirmBulkReauthOptions(createOptions([makeCredentialRow(1), makeCredentialRow(2), makeCredentialRow(3)]))
    await flushPromises()
    let finish!: () => void
    apiPostMock.mockResolvedValueOnce({}).mockImplementationOnce(() => new Promise((resolve) => { finish = () => resolve({}) }))
    await harness.bulk.submitBulkReauthWorkspace(harness.bulk.bulkReauthFlowStates.value[0].taskKey!, 'org-a', true)
    await flushPromises()
    expect(selectedCalls()).toHaveLength(2)
    streams[1]!.onWorkspaceRequired?.('session-2', [organization('org-b')], { session_id: 'session-2', challenge_id: 'replacement' })
    const resolver = harness.bulk.bulkReauthFlowStates.value[1]!.workspaceResolver
    finish()
    await flushPromises()
    expect(harness.bulk.bulkReauthFlowStates.value[1]).toMatchObject({ status: 'needs_action', workspaceResolver: resolver, workspaceChallenge: { challenge_id: 'replacement' }, workspaceSubmitting: false })
    expect(selectedCalls()).toHaveLength(3)
    expect(selectedCalls().at(-1)?.[0]).toBe('/admin/openai/login/sessions/session-3/select-workspace')
    expect(harness.bulk.progressItems.value[0].needsAction).toBe(1)
    harness.wrapper.unmount()
    await flushPromises()
  })

  it('deduplicates an in-flight challenge without releasing its wait or sending another selection', async () => {
    let finish!: () => void
    const batch = startWorkspaceBatch([[organization()], [organization()]])
    await flushPromises()
    apiPostMock.mockResolvedValueOnce({}).mockImplementationOnce(() => new Promise((resolve) => { finish = () => resolve({}) }))
    await batch.bulk.submitBulkReauthWorkspace(batch.key(0), 'org-a', true)
    const pending = batch.bulk.bulkReauthFlowStates.value[1].workspaceResolver
    batch.streams.get(1)!.onWorkspaceRequired?.('session-1', [organization()], { session_id: 'session-1', challenge_id: 'challenge-1' })
    await flushPromises()
    expect(batch.bulk.bulkReauthFlowStates.value[1]).toMatchObject({ status: 'needs_action', workspaceSubmitting: true, workspaceResolver: pending })
    expect(selectedCalls()).toHaveLength(2)
    expect(batch.bulk.progressItems.value[0]).toMatchObject({ success: 1, needsAction: 1 })
    finish()
    await flushPromises()
    expect(batch.bulk.progressItems.value[0]).toMatchObject({ success: 2, needsAction: 0 })
    batch.wrapper.unmount()
  })

  it.each([true, false])('handles SSE completion before the HTTP selection response without losing or inventing an accepted choice: %s', async (accepted) => {
    const finishes: Array<() => void> = []
    runOpenAILoginFlowStreamMock.mockImplementation((options: RunOpenAILoginFlowStreamOptions) => {
      const index = finishes.length
      options.onWorkspaceRequired?.(`independent-${index}`, [organization()], { session_id: `independent-${index}`, challenge_id: `challenge-${index}` })
      return new Promise((resolve) => { finishes.push(() => resolve({ account: makeAccount({ id: 600 + index }) })) })
    })
    const harness = mountHarness([])
    harness.bulk.openBulkCreateOptions(makeCreateSettings())
    harness.bulk.confirmBulkReauthOptions(createOptions([makeCredentialRow(1), makeCredentialRow(2)]))
    await flushPromises()
    const firstKey = harness.bulk.bulkReauthFlowStates.value[0].taskKey!
    let finishSelection!: () => void
    apiPostMock.mockImplementationOnce(() => new Promise((resolve, reject) => {
      finishSelection = () => accepted ? resolve({}) : reject(new Error('Late selection failure'))
    }))
    const selecting = harness.bulk.submitBulkReauthWorkspace(firstKey, 'org-a', true)
    finishes[0]!()
    await flushPromises()
    expect(harness.bulk.bulkReauthFlowStates.value[0]).toMatchObject({ status: 'success', workspaceSessionId: undefined, workspaceResolver: undefined })
    expect(harness.bulk.progressItems.value[0]).toMatchObject({ success: 1, processed: 1, needsAction: 1 })
    expect(selectedCalls()).toHaveLength(1)
    finishSelection()
    await selecting
    await flushPromises()
    if (!accepted) {
      expect(selectedCalls()).toHaveLength(1)
      expect(harness.bulk.bulkReauthFlowStates.value[0]).toMatchObject({ status: 'success', workspaceError: undefined })
      expect(harness.bulk.bulkReauthFlowStates.value[1].status).toBe('needs_action')
      await harness.bulk.submitBulkReauthWorkspace(harness.bulk.bulkReauthFlowStates.value[1].taskKey!, 'org-a')
    }
    expect(selectedCalls().map(([path]) => path)).toEqual(['/admin/openai/login/sessions/independent-0/select-workspace', '/admin/openai/login/sessions/independent-1/select-workspace'])
    expect(harness.bulk.bulkReauthFlowStates.value[1].status).toBe('running')
    finishes[1]!()
    await flushPromises()
    expect(harness.bulk.progressItems.value[0]).toMatchObject({ processed: 2, success: 2, needsAction: 0 })
    harness.wrapper.unmount()
  })

  it('starts a new batch queue immediately while an old automatic HTTP response is pending', async () => {
    const finishes: Array<() => void> = []
    runOpenAILoginFlowStreamMock.mockImplementation((options: RunOpenAILoginFlowStreamOptions) => {
      const index = finishes.length
      options.onWorkspaceRequired?.(`queue-${index}`, [organization()], { session_id: `queue-${index}`, challenge_id: `challenge-${index}` })
      return new Promise((resolve) => { finishes.push(() => resolve({ account: makeAccount({ id: 700 + index }) })) })
    })
    let finishOldAutomatic!: () => void
    let finishNewAutomatic!: () => void
    apiPostMock.mockResolvedValueOnce({})
      .mockImplementationOnce(() => new Promise((resolve) => { finishOldAutomatic = () => resolve({}) }))
      .mockResolvedValueOnce({})
      .mockImplementationOnce(() => new Promise((resolve) => { finishNewAutomatic = () => resolve({}) }))
    const harness = mountHarness([])
    harness.bulk.openBulkCreateOptions(makeCreateSettings())
    harness.bulk.confirmBulkReauthOptions(createOptions([makeCredentialRow(1), makeCredentialRow(2)]))
    await flushPromises()
    await harness.bulk.submitBulkReauthWorkspace(harness.bulk.bulkReauthFlowStates.value[0].taskKey!, 'org-a', true)
    expect(selectedCalls()).toHaveLength(2)
    finishes[0]!()
    finishes[1]!()
    await flushPromises()
    expect(harness.bulk.progressItems.value[0]).toMatchObject({ total: 2, success: 2, needsAction: 0 })
    expect(harness.bulk.startBulkCreate(makeCreateSettings(), [makeCredentialRow(1), makeCredentialRow(2), makeCredentialRow(3)], 3)).toBe(true)
    await flushPromises()
    await harness.bulk.submitBulkReauthWorkspace(harness.bulk.bulkReauthFlowStates.value[0].taskKey!, 'org-a', true)
    await flushPromises()
    expect(selectedCalls()).toHaveLength(4)
    expect(selectedCalls()[3]?.[0]).toBe('/admin/openai/login/sessions/queue-3/select-workspace')
    expect(harness.bulk.bulkReauthFlowStates.value[1]).toMatchObject({ workspaceSubmitting: true, status: 'needs_action' })
    finishOldAutomatic()
    await flushPromises()
    expect(selectedCalls()).toHaveLength(4)
    expect(harness.bulk.bulkReauthFlowStates.value[1]).toMatchObject({ workspaceSubmitting: true, status: 'needs_action' })
    finishNewAutomatic()
    await flushPromises()
    expect(selectedCalls()).toHaveLength(5)
    expect(selectedCalls()[4]?.[0]).toBe('/admin/openai/login/sessions/queue-4/select-workspace')
    finishes[2]!()
    finishes[3]!()
    finishes[4]!()
    await flushPromises()
    expect(harness.bulk.progressItems.value[0]).toMatchObject({ total: 3, processed: 3, success: 3, failed: 0, unknown: 0, needsAction: 0 })
    harness.wrapper.unmount()
  })

  it('clears preferences on completion and starts a fresh batch with manual selection', async () => {
    const batch = startWorkspaceBatch([[organization()], [organization()]])
    await flushPromises()
    await batch.bulk.submitBulkReauthWorkspace(batch.key(0), 'org-a', true)
    await flushPromises()
    expect(selectedCalls()).toHaveLength(2)
    expect(batch.bulk.startBulkCreate(makeCreateSettings(), [makeCredentialRow(1), makeCredentialRow(2)], 2)).toBe(true)
    await flushPromises()
    expect(selectedCalls()).toHaveLength(2)
    expect(batch.bulk.progressItems.value[0]).toMatchObject({ processed: 0, needsAction: 2 })
    batch.wrapper.unmount()
    await flushPromises()
  })

  it.each(['cancel', 'dispose'] as const)('rejects late preference responses after %s and keeps a new batch isolated', async (cleanup) => {
    const batch = startWorkspaceBatch([[organization()], [organization()]])
    await flushPromises()
    const oldStreams = [...batch.streams.values()]
    let finish!: () => void
    apiPostMock.mockImplementationOnce(() => new Promise((resolve) => { finish = () => resolve({}) }))
    const pending = batch.bulk.submitBulkReauthWorkspace(batch.key(0), 'org-a', true)
    if (cleanup === 'cancel') batch.bulk.cancelBulkReauth()
    else batch.wrapper.unmount()
    await flushPromises()
    expect(batch.bulk.progressItems.value[0]).toMatchObject({ success: 0, unknown: 2, needsAction: 0 })
    if (cleanup === 'cancel') {
      expect(batch.bulk.startBulkCreate(makeCreateSettings(), [makeCredentialRow(1), makeCredentialRow(2)], 2)).toBe(true)
      await flushPromises()
    }
    finish()
    await pending
    for (const stream of oldStreams) stream.onWorkspaceRequired?.('late-session', [organization()], { session_id: 'late-session', challenge_id: 'late' })
    await flushPromises()
    expect(selectedCalls()).toHaveLength(1)
    if (cleanup === 'cancel') {
      expect(batch.bulk.progressItems.value[0]).toMatchObject({ processed: 0, needsAction: 2 })
      expect(batch.bulk.bulkReauthFlowStates.value.every((state) => state.status === 'needs_action' && state.workspaceChallenge?.challenge_id.startsWith('challenge-'))).toBe(true)
      batch.wrapper.unmount()
      await flushPromises()
    }
  })

  it('starts a failed retry without inheriting the completed batch preference', async () => {
    let retry = false
    runOpenAILoginFlowStreamMock.mockImplementation(async (options: RunOpenAILoginFlowStreamOptions) => {
      const second = options.payload?.email === 'new-2@example.com'
      await options.onWorkspaceRequired?.(second ? 'second' : 'first', [organization()], { session_id: second ? 'second' : 'first', challenge_id: retry ? 'retry' : 'original' })
      if (second && !retry) throw streamFailure('OPENAI_LOGIN_PASSWORD_REJECTED')
      return { account: makeAccount({ id: second ? 402 : 401 }) }
    })
    const harness = mountHarness([])
    harness.bulk.openBulkCreateOptions(makeCreateSettings())
    harness.bulk.confirmBulkReauthOptions(createOptions([makeCredentialRow(1), makeCredentialRow(2)]))
    await flushPromises()
    await harness.bulk.submitBulkReauthWorkspace(harness.bulk.bulkReauthFlowStates.value[0].taskKey!, 'org-a', true)
    await flushPromises()
    expect(harness.bulk.progressItems.value[0]).toMatchObject({ success: 1, failed: 1, needsAction: 0 })
    retry = true
    expect(harness.bulk.retryBulkOperation('bulk-create')).toBe(true)
    await flushPromises()
    expect(selectedCalls()).toHaveLength(2)
    expect(harness.bulk.progressItems.value[0]).toMatchObject({ total: 1, processed: 0, needsAction: 1 })
    await harness.bulk.submitBulkReauthWorkspace(harness.bulk.bulkReauthFlowStates.value[0].taskKey!, 'org-a')
    await flushPromises()
    expect(harness.bulk.progressItems.value[0]).toMatchObject({ total: 1, processed: 1, success: 1, needsAction: 0 })
    harness.wrapper.unmount()
  })

  it('keeps existing accounts on their own saved workspace IDs after a create batch', async () => {
    const accounts = [
      makeAccount({ id: 71, credentials: { email: 'one@example.com', chatgpt_account_id: 'saved-one' } }),
      makeAccount({ id: 72, credentials: { email: 'two@example.com', chatgpt_account_id: 'saved-two' } })
    ]
    let creating = true
    runOpenAILoginFlowStreamMock.mockImplementation(async (options: RunOpenAILoginFlowStreamOptions) => {
      const id = creating ? 0 : options.path.includes('/71/') ? 71 : 72
      await options.onWorkspaceRequired?.(`session-${id}`, [organization(), organization(`saved-${id === 71 ? 'one' : 'two'}`)], { session_id: `session-${id}`, challenge_id: 'workspace' })
      return { account: makeAccount({ id: id || 100 }) }
    })
    const harness = mountHarness(accounts)
    harness.bulk.openBulkCreateOptions(makeCreateSettings())
    harness.bulk.confirmBulkReauthOptions(createOptions())
    await flushPromises()
    await harness.bulk.submitBulkReauthWorkspace(harness.bulk.bulkReauthFlowStates.value[0].taskKey!, 'org-a', true)
    await flushPromises()
    creating = false
    harness.bulk.openBulkReauthSelected()
    harness.bulk.confirmBulkReauthOptions({ mailProviderId: 7, oauthProxyId: null, concurrency: 2 })
    await flushPromises()
    expect(selectedCalls().map(([, body]) => body.workspace_id)).toEqual(['org-a', 'saved-one', 'saved-two'])
    expect(harness.bulk.progressItems.value[0]).toMatchObject({ total: 2, processed: 2, success: 2, needsAction: 0 })
    harness.wrapper.unmount()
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
    if (operationId === 'refresh-usage-window') await flushPromises()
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

  it.each(['refresh-token', 'refresh-usage-window', 'set-privacy', 'bulk-reauth'] as const)('keeps unknown %s rows out of retry', async (operationId) => {
    const harness = mountHarness([makeAccount()])
    const failure = new Error('Temporary operation failure')
    vi.mocked(adminAPI.accounts.refreshCredentials).mockRejectedValue(failure)
    vi.mocked(adminAPI.accounts.getUsage).mockRejectedValue(failure)
    vi.mocked(adminAPI.accounts.setPrivacy).mockRejectedValue(failure)
    runOpenAILoginFlowStreamMock.mockRejectedValue(failure)
    if (operationId === 'bulk-reauth') {
      expect(harness.bulk.confirmBulkReauthOptions({ loginMethod: 'password_totp', concurrency: 1 })).toBe(true)
    } else {
      if (operationId === 'refresh-token') await harness.bulk.refreshTokensSelected()
      else if (operationId === 'refresh-usage-window') harness.bulk.refreshUsageSelected()
      else harness.bulk.setPrivacySelected()
      await harness.bulk.confirmOperationOptions(1)
    }
    await flushPromises()
    expect(harness.bulk.bulkOperationRetryState.value).toMatchObject({ count: 1, canRetry: true })
    harness.bulk.progressItems.value[0].logs![0].status = 'unknown'
    expect(harness.bulk.bulkOperationRetryState.value).toMatchObject({ count: 0, canRetry: false })
    expect(harness.bulk.retryBulkOperation(operationId)).toBe(false)
    harness.wrapper.unmount()
  })

  it.each(['dismiss', 'dismiss-all', 'scope', 'foreign-progress'] as const)('invalidates the retry context on %s', async (cleanup) => {
    const harness = mountHarness([makeAccount()])
    vi.mocked(adminAPI.accounts.setPrivacy).mockRejectedValue(new Error('Temporary failure'))
    harness.bulk.setPrivacySelected()
    await harness.bulk.confirmOperationOptions(1)
    expect(harness.bulk.bulkOperationRetryState.value.canRetry).toBe(true)
    if (cleanup === 'dismiss') harness.bulk.dismissProgressItem(harness.bulk.progressItems.value[0])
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
    const extra = { openai_image_size_tiers: [] as string[] }
    const settings = makeCreateSettings({ name: ' Email retry account ', mail_provider_id: 7, extra })
    const rows = [makeEmailRow(1, 101), makeEmailRow(2, 102), makeEmailRow(3, 103)]
    runOpenAILoginFlowStreamMock.mockImplementation(async (options: RunOpenAILoginFlowStreamOptions) => {
      if (options.payload?.email === 'new-2@example.com') throw streamFailure('OPENAI_LOGIN_MAILBOX_EMAIL_MISMATCH')
      if (options.payload?.email === 'new-3@example.com') throw streamFailure('OPENAI_LOGIN_CONNECTION_INTERRUPTED')
      return { account: makeAccount({ id: 801 }) }
    })
    expect(harness.bulk.startBulkCreate(settings, rows, 1, 'email_otp')).toBe(true)
    await flushPromises()
    expect(harness.bulk.progressItems.value[0]).toMatchObject({ total: 3, success: 1, failed: 1, unknown: 1 })
    expect(harness.bulk.progressItems.value[0].logs?.map(log => log.status)).toEqual(['success', 'error', 'unknown'])
    expect(harness.bulk.progressItems.value[0].logs?.[2].message).toContain('admin.accounts.openaiLogin.batchCreate.streamIncomplete')
    expect(harness.bulk.bulkOperationRetryState.value).toEqual({ operationId: 'bulk-create', count: 2, canRetry: true, needsCredentials: false, retrying: false })
    await flushPromises()
    expect(runOpenAILoginFlowStreamMock).toHaveBeenCalledTimes(3)
    expect(harness.reload).toHaveBeenCalledTimes(1)

    extra.openai_image_size_tiers.push('4K')
    settings.name = 'Changed name'
    settings.mail_provider_id = 99
    settings.client_id = 'changed-client'
    settings.proxy_id = 99
    settings.oauth_proxy_id = 99
    settings.group_ids.push(99)
    rows[1].email = 'changed@example.com'
    rows[1].mailbox_id = 999
    const oldKeys = harness.bulk.bulkReauthFlowStates.value.map(state => state.taskKey)
    runOpenAILoginFlowStreamMock.mockClear().mockImplementation(async (options: RunOpenAILoginFlowStreamOptions) => {
      if (options.payload?.email === 'new-2@example.com') {
        await options.onOTPRequired?.('email-retry-session', { session_id: 'email-retry-session', challenge_id: 'email-retry-challenge', verification_type: 'email_otp' })
      }
      return { account: makeAccount({ id: options.payload?.email === 'new-2@example.com' ? 802 : 803 }) }
    })
    expect(harness.bulk.retryBulkOperation('bulk-create')).toBe(true)
    expect(harness.bulk.retryBulkOperation('bulk-create')).toBe(false)
    await flushPromises()
    expect(runOpenAILoginFlowStreamMock).toHaveBeenCalledTimes(2)
    expect(runOpenAILoginFlowStreamMock.mock.calls.map(([options]) => options.payload.email)).toEqual(['new-2@example.com', 'new-3@example.com'])
    for (const [index, [options]] of runOpenAILoginFlowStreamMock.mock.calls.entries()) {
      expect(options.path).toBe('/admin/openai/login/create/stream')
      expect(options.payload).toEqual({
        email: `new-${index + 2}@example.com`,
        mailbox_id: index + 102,
        name: 'Email retry account',
        extra: { openai_image_size_tiers: [] },
        mail_provider_id: 7,
        client_id: 'web-client',
        proxy_id: 11,
        oauth_proxy_id: 12,
        concurrency: 8,
        priority: 3,
        group_ids: [4, 5]
      })
    }
    const states = harness.bulk.bulkReauthFlowStates.value
    expect(states.every(state => !oldKeys.includes(state.taskKey))).toBe(true)
    expect(states.map(state => state.needsActionReason)).not.toContain('credentials_required')
    expect(states[0]).toMatchObject({ status: 'needs_action', needsActionReason: 'otp_required' })
    expect(harness.bulk.progressItems.value[0]).toMatchObject({ total: 2, success: 1, needsAction: 1 })
    await harness.bulk.submitBulkReauthOTP(states[0].taskKey!, '123456')
    await flushPromises()
    expect(apiPostMock).toHaveBeenCalledWith('/admin/openai/login/sessions/email-retry-session/submit-otp', { code: '123456', challenge_id: 'email-retry-challenge', verification_type: 'email_otp' }, { signal: expect.any(AbortSignal) })
    expect(harness.bulk.progressItems.value[0]).toMatchObject({ total: 2, success: 2, failed: 0, unknown: 0, needsAction: 0 })
    expect(harness.bulk.bulkOperationRetryState.value).toMatchObject({ count: 0, canRetry: false, needsCredentials: false, retrying: false })
    harness.wrapper.unmount()
  })

  it('keeps an interrupted email stream unknown until an explicit retry', async () => {
    const harness = mountHarness([])
    runOpenAILoginFlowStreamMock.mockRejectedValueOnce(new Error('Network disconnected'))
    expect(harness.bulk.startBulkCreate(makeCreateSettings(), [makeEmailRow()], 1, 'email_otp')).toBe(true)
    await flushPromises()
    expect(harness.bulk.progressItems.value[0]).toMatchObject({ status: 'unknown', failed: 0, unknown: 1 })
    expect(harness.bulk.bulkOperationRetryState.value).toMatchObject({ count: 1, canRetry: true, needsCredentials: false })
    await flushPromises()
    expect(runOpenAILoginFlowStreamMock).toHaveBeenCalledTimes(1)
    runOpenAILoginFlowStreamMock.mockResolvedValueOnce({ account: makeAccount({ id: 804 }) })
    expect(harness.bulk.retryBulkOperation('bulk-create')).toBe(true)
    await flushPromises()
    expect(runOpenAILoginFlowStreamMock).toHaveBeenCalledTimes(2)
    expect(runOpenAILoginFlowStreamMock.mock.calls[1][0].payload).not.toHaveProperty('mailbox_id')
    expect(runOpenAILoginFlowStreamMock.mock.calls[1][0].payload).not.toHaveProperty('login_method')
    expect(harness.bulk.progressItems.value[0]).toMatchObject({ status: 'success', success: 1, failed: 0, unknown: 0 })
    harness.wrapper.unmount()
  })

  it.each(['create-login', 'create-oauth'] as const)('requires explicit retry for an unknown-only %s batch and requests fresh credentials', async (mode) => {
    const external = ref(false)
    const harness = mountHarness([], [], external)
    runOpenAILoginFlowStreamMock.mockRejectedValueOnce(streamFailure('OPENAI_LOGIN_CONNECTION_INTERRUPTED'))
    harness.bulk.openBulkCreateOptions(makeCreateSettings({ mode }))
    expect(harness.bulk.confirmBulkReauthOptions(createOptions())).toBe(true)
    await flushPromises()
    const oldKey = harness.bulk.bulkReauthFlowStates.value[0].taskKey
    expect(harness.bulk.bulkOperationRetryState.value).toEqual({ operationId: 'bulk-create', count: 1, canRetry: true, needsCredentials: true, retrying: false })
    await flushPromises()
    expect(runOpenAILoginFlowStreamMock).toHaveBeenCalledTimes(1)
    external.value = true
    expect(harness.bulk.retryBulkOperation('bulk-create')).toBe(false)
    external.value = false
    harness.bulk.batchTestingAccounts.value = true
    expect(harness.bulk.retryBulkOperation('bulk-create')).toBe(false)
    harness.bulk.batchTestingAccounts.value = false
    runOpenAILoginFlowStreamMock.mockImplementation(async (options: RunOpenAILoginFlowStreamOptions) => {
      await options.onCredentialsRequired?.({ session_id: 'retry-unknown-only', challenge_id: 'retry-unknown-input', required_fields: ['password', 'totp_secret'] })
      return { account: makeAccount({ id: 900 }) }
    })
    expect(harness.bulk.retryBulkOperation('bulk-create')).toBe(true)
    expect(harness.bulk.retryBulkOperation('bulk-create')).toBe(false)
    await flushPromises()
    expect(runOpenAILoginFlowStreamMock).toHaveBeenCalledTimes(2)
    const retryStream = runOpenAILoginFlowStreamMock.mock.calls[1][0] as RunOpenAILoginFlowStreamOptions
    expect(retryStream.path).toBe(mode === 'create-oauth' ? '/admin/openai/login/create-oauth/stream' : '/admin/openai/login/create/stream')
    expect(retryStream.payload).toMatchObject({ email: 'new-1@example.com', login_method: 'password_totp' })
    expect(retryStream.payload).not.toHaveProperty('password')
    expect(retryStream.payload).not.toHaveProperty('totp_secret')
    const taskKey = harness.bulk.bulkReauthFlowStates.value[0].taskKey!
    expect(taskKey).not.toBe(oldKey)
    expect(harness.bulk.bulkReauthFlowStates.value[0].status).toBe('needs_action')
    expect(harness.bulk.bulkOperationRetryState.value).toMatchObject({ canRetry: false, retrying: true })
    expect(harness.bulk.retryBulkOperation('bulk-create')).toBe(false)
    harness.wrapper.unmount()
    await flushPromises()
    expect(retryStream.signal?.aborted).toBe(true)
    expect(apiPostMock).toHaveBeenCalledWith('/admin/openai/login/sessions/retry-unknown-only/cancel', {})
    expect(harness.bulk.bulkOperationRetryState.value).toMatchObject({ count: 0, canRetry: false })
    expect(harness.bulk.retryBulkOperation('bulk-create')).toBe(false)
    expect(runOpenAILoginFlowStreamMock).toHaveBeenCalledTimes(2)
  })

  it.each([
    ['create-login', ''],
    ['create-oauth', ' NEW-1@EXAMPLE.COM ']
  ] as const)('retries %s failed and unknown rows with fresh credentials and locked email: %j', async (mode, submittedEmail) => {
    const harness = mountHarness([])
    const reason = 'OPENAI_LOGIN_INVALID_TOTP_SECRET'
    const rows = [makeCredentialRow(1), makeCredentialRow(2), makeCredentialRow(3), makeCredentialRow(4)]
    const oldPassword = rows[0].password
    const oldTotp = rows[0].totp_secret
    runOpenAILoginFlowStreamMock.mockImplementation(async (options: RunOpenAILoginFlowStreamOptions) => {
      if (options.payload?.email === rows[0].email) throw streamFailure(reason, `Login failed: ${reason}; ${oldPassword} ${oldTotp}`)
      if (options.payload?.email === rows[2].email) throw streamFailure('OPENAI_LOGIN_CONNECTION_INTERRUPTED')
      return { account: makeAccount({ id: 802 }) }
    })
    harness.bulk.openBulkCreateOptions(makeCreateSettings({ mode, name: 'Retry Account' }))
    expect(harness.bulk.confirmBulkReauthOptions(createOptions(rows))).toBe(true)
    harness.bulk.cancelBulkReauthAccount(harness.bulk.bulkReauthFlowStates.value[3].taskKey!)
    await flushPromises()
    expect(harness.bulk.progressItems.value[0]).toMatchObject({ failed: 1, success: 1, unknown: 1, skipped: 1 })
    expect(harness.bulk.progressItems.value[0].logs?.[0]).toMatchObject({ status: 'error', message: `Login failed: ${reason}; [REDACTED] [REDACTED]` })
    expect(harness.bulk.bulkOperationRetryState.value).toEqual({ operationId: 'bulk-create', count: 2, canRetry: true, needsCredentials: true, retrying: false })
    expect(runOpenAILoginFlowStreamMock).toHaveBeenCalledTimes(3)
    const oldTaskKeys = harness.bulk.bulkReauthFlowStates.value.map((state) => state.taskKey)
    expect(JSON.stringify(harness.bulk.progressItems.value)).not.toContain(oldPassword)
    rows[0].password = 'changed source password'
    rows[0].totp_secret = 'changed source TOTP'
    runOpenAILoginFlowStreamMock.mockClear().mockImplementation(async (options: RunOpenAILoginFlowStreamOptions) => {
      const failed = options.payload?.email === 'new-1@example.com'
      await options.onCredentialsRequired?.({ session_id: failed ? 'retry-create' : 'retry-unknown-create', challenge_id: 'retry-credentials', required_fields: ['password', 'totp_secret'] })
      return { account: makeAccount({ id: failed ? 803 : 804 }) }
    })
    expect(harness.bulk.retryBulkOperation('bulk-create')).toBe(true)
    expect(harness.bulk.retryBulkOperation('bulk-create')).toBe(false)
    await flushPromises()
    expect(runOpenAILoginFlowStreamMock).toHaveBeenCalledTimes(2)
    expect(runOpenAILoginFlowStreamMock.mock.calls.map(([options]) => options.payload.email)).toEqual(['new-1@example.com', 'new-3@example.com'])
    expect(harness.bulk.progressItems.value[0]).toMatchObject({ total: 2, needsAction: 2 })
    for (const [options] of runOpenAILoginFlowStreamMock.mock.calls) {
      expect(options.payload).not.toHaveProperty('password')
      expect(options.payload).not.toHaveProperty('totp_secret')
    }
    const stream = runOpenAILoginFlowStreamMock.mock.calls[0][0] as RunOpenAILoginFlowStreamOptions
    expect(stream.path).toBe(mode === 'create-oauth' ? '/admin/openai/login/create-oauth/stream' : '/admin/openai/login/create/stream')
    expect(stream.payload).toMatchObject({ email: 'new-1@example.com', name: 'Retry Account', login_method: 'password_totp', totp_mode: 'auto', mail_provider_id: 7, oauth_proxy_id: 9, proxy_id: 11, concurrency: 8, priority: 3, group_ids: [4, 5] })
    expect(stream.payload).not.toHaveProperty('password')
    expect(stream.payload).not.toHaveProperty('totp_secret')
    expect(stream.payload).not.toHaveProperty('mailbox_id')
    const serialized = JSON.stringify([stream.payload, harness.bulk.progressItems.value, harness.bulk.bulkReauthFlowStates.value])
    for (const secret of [oldPassword, oldTotp, rows[0].password, rows[0].totp_secret]) expect(serialized).not.toContain(secret)
    const taskKey = harness.bulk.bulkReauthFlowStates.value[0].taskKey!
    expect(harness.bulk.bulkReauthFlowStates.value.every((state) => !oldTaskKeys.includes(state.taskKey))).toBe(true)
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
    expect(harness.bulk.bulkReauthorizing.value).toBe(true)
    expect(harness.bulk.retryBulkOperation('bulk-create')).toBe(false)
    const unknownTaskKey = harness.bulk.bulkReauthFlowStates.value[1].taskKey!
    await harness.bulk.submitBulkReauthCredentials(unknownTaskKey, { email: '', password: 'new unknown retry password', totp_secret: 'KRUGS4ZANFZSAYJA' })
    await flushPromises()
    expect(apiPostMock).toHaveBeenLastCalledWith('/admin/openai/login/sessions/retry-unknown-create/submit-credentials', expect.objectContaining({
      email: 'new-3@example.com', password: { password: 'new unknown retry password' }, challenge_id: 'retry-credentials'
    }), { signal: expect.any(AbortSignal) })
    expect(runOpenAILoginFlowStreamMock).toHaveBeenCalledTimes(2)
    expect(harness.bulk.progressItems.value[0]).toMatchObject({ total: 2, success: 2, failed: 0, unknown: 0 })
    expect(harness.bulk.bulkOperationRetryState.value).toMatchObject({ count: 0, canRetry: false, retrying: false })
    harness.wrapper.unmount()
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

  it.each(['authorized', 'scope_insufficient'])('binds SIWC batch reauthorization to its account and reports %s accurately', async status => {
    const account = makeAccount({ type: 'oauth', parent_account_id: 17, upstream_protocol: 'siwc', quota_dimension: 'global', credentials: { oauth_flow: 'siwc', email: 'login@example.com', client_id: 'own-registration' } })
    const result = { ...account, credentials: { ...account.credentials, siwc_authorization_status: status }, openai_siwc_eligibility: { version: 1, eligible: status === 'authorized' } }
    runOpenAILoginFlowStreamMock.mockResolvedValue({ account: result })
    const harness = mountHarness([account])
    harness.bulk.openBulkReauthSelected()
    expect(harness.bulk.confirmBulkReauthOptions({ mailProviderId: 7, oauthProxyId: 9, concurrency: 1 })).toBe(true)
    await flushPromises()
    expect(runOpenAILoginFlowStreamMock.mock.calls[0][0]).toMatchObject({ path: '/admin/openai/login/accounts/1/reauthorize-oauth/stream', payload: { oauth_flow: 'siwc', account_id: 1, email: 'login@example.com' } })
    expect(runOpenAILoginFlowStreamMock.mock.calls[0][0].payload).not.toHaveProperty('oauth_proxy_id')
    expect(runOpenAILoginFlowStreamMock.mock.calls[0][0].payload).not.toHaveProperty('client_id')
    expect(harness.bulk.progressItems.value[0]).toMatchObject({ success: status === 'authorized' ? 1 : 0, failed: status === 'authorized' ? 0 : 1 })
    expect(harness.updated).toContainEqual(result)
    harness.wrapper.unmount()
  })

  it.each(['selected', 'filtered'])('uses the selected child for SIWC reauthorization in the %s scope', async scope => {
    const parent = makeAccount({ id: 17, type: 'oauth', siwc_shadow_id: 1, credentials: { email: 'parent@example.com' } })
    const child = makeAccount({ type: 'oauth', parent_account_id: parent.id, upstream_protocol: 'siwc', quota_dimension: 'global', credentials: { oauth_flow: 'siwc', email: 'child@example.com' } })
    const restricted = makeAccount({ ...child, id: 2, siwc_authorization_manageable: false })
    const rows = [parent, child, restricted]
    const authorized = { ...child, credentials: { ...child.credentials, siwc_authorization_status: 'authorized' }, openai_siwc_eligibility: { version: 1, eligible: true } }
    const harness = mountHarness(scope === 'selected' ? rows : [], rows.map(row => row.id))
    runOpenAILoginFlowStreamMock.mockResolvedValueOnce({ account: parent }).mockResolvedValueOnce({ account: authorized })
    if (scope === 'selected') harness.bulk.openBulkReauthSelected()
    else {
      resolveBulkUpdateTargetsMock.mockResolvedValue({ total: rows.length, items: rows })
      getByIdMock.mockImplementation(async id => rows.find(row => row.id === id))
      await harness.bulk.openBulkReauthFiltered()
    }
    expect(harness.bulk.confirmBulkReauthOptions({ mailProviderId: 7, concurrency: 1 })).toBe(true)
    await flushPromises()

    expect(runOpenAILoginFlowStreamMock.mock.calls.map(([options]) => ({ path: options.path, payload: options.payload }))).toEqual([
      { path: '/admin/openai/login/accounts/17/reauthorize-oauth/stream', payload: { email: 'parent@example.com', mail_provider_id: 7 } },
      { path: '/admin/openai/login/accounts/1/reauthorize-oauth/stream', payload: { oauth_flow: 'siwc', account_id: 1, email: 'child@example.com', mail_provider_id: 7 } }
    ])
    expect(harness.bulk.progressItems.value[0]).toMatchObject({ success: 2, skipped: 1, failed: 0 })
    expect(harness.updated).toEqual([parent, authorized])
    harness.wrapper.unmount()
  })

  it.each([
    { scope: 'selected', includeParent: false },
    { scope: 'selected', includeParent: true },
    { scope: 'filtered', includeParent: false },
    { scope: 'filtered', includeParent: true }
  ])('skips inherited credentials in the $scope scope (parent selected: $includeParent)', async ({ scope, includeParent }) => {
    const parent = makeAccount({ id: 17, type: 'oauth', credentials: { email: 'parent@example.test' } })
    const excel = makeAccount({ id: 10, type: 'oauth', parent_account_id: parent.id, upstream_protocol: 'excel' })
    const spark = makeAccount({ id: 11, type: 'oauth', parent_account_id: parent.id, upstream_protocol: undefined, quota_dimension: 'spark' })
    const targets = includeParent ? [excel, spark, parent] : [excel, spark]
    const rows = [parent, excel, spark]
    const harness = mountHarness(scope === 'selected' ? rows : [], targets.map(({ id }) => id))
    runOpenAILoginFlowStreamMock.mockResolvedValue({ account: parent })
    if (scope === 'selected') harness.bulk.openBulkReauthSelected()
    else {
      resolveBulkUpdateTargetsMock.mockResolvedValue({ total: targets.length, items: targets })
      getByIdMock.mockImplementation(async (id) => rows.find((row) => row.id === id))
      await harness.bulk.openBulkReauthFiltered()
    }
    expect(harness.bulk.confirmBulkReauthOptions({ loginMethod: 'password_totp', mailProviderId: null, oauthProxyId: null, concurrency: 1 })).toBe(true)
    await flushPromises()

    expect(runOpenAILoginFlowStreamMock.mock.calls.map(([options]) => options.path)).toEqual(
      includeParent ? ['/admin/openai/login/accounts/17/reauthorize-oauth/stream'] : []
    )
    if (!includeParent) expect(getByIdMock).not.toHaveBeenCalledWith(parent.id)
    expect(harness.bulk.progressItems.value[0]).toMatchObject({ success: Number(includeParent), skipped: 2, failed: 0 })
    expect(harness.updated).toEqual(includeParent ? [parent] : [])
    harness.wrapper.unmount()
  })

  it.each([
    { problem: 'missing account', result: {} },
    { problem: 'null account', result: { account: null } },
    { problem: 'different ID', result: { account: makeAccount({ id: 2, type: 'oauth' }) } },
    { problem: 'different platform', result: { account: makeAccount({ platform: 'anthropic', type: 'oauth' }) } },
    { problem: 'different type', result: { account: makeAccount({ type: 'web' }) } },
    { problem: 'missing protocol', result: { account: makeAccount({ type: 'oauth', upstream_protocol: undefined }) } },
    { problem: 'different protocol', result: { account: makeAccount({ type: 'oauth', upstream_protocol: 'excel' }) } },
    { problem: 'different parent', result: { account: makeAccount({ type: 'oauth', parent_account_id: 17 }) } }
  ])('rejects OAuth completion with $problem before syncing the row', async ({ result }) => {
    const account = makeAccount({ type: 'oauth' })
    const harness = mountHarness([account, makeAccount({ id: 2, type: 'oauth' })], [account.id])
    runOpenAILoginFlowStreamMock.mockResolvedValueOnce(result)
    harness.bulk.openBulkReauthSelected()
    expect(harness.bulk.confirmBulkReauthOptions({ mailProviderId: 5, oauthProxyId: null, concurrency: 1 })).toBe(true)
    await flushPromises()

    expect(harness.bulk.progressItems.value[0]).toMatchObject({ success: 0, failed: 1, logs: [{ accountId: account.id, status: 'error' }] })
    expect(harness.updated).toEqual([])
    expect(harness.reload).not.toHaveBeenCalled()
    expect(harness.bulk.bulkOperationRetryState.value).toMatchObject({ count: 1, canRetry: true })
    harness.wrapper.unmount()
  })

  it('rejects a failed Web stream even when it supplies the requested account', async () => {
    const account = makeAccount()
    const harness = mountHarness([account])
    runOpenAILoginFlowStreamMock.mockImplementationOnce(async (options: RunOpenAILoginFlowStreamOptions) => {
      options.onEvent?.({ type: 'done', ok: false })
      return { account }
    })
    expect(harness.bulk.confirmBulkReauthOptions({ mailProviderId: 5, oauthProxyId: null, concurrency: 1 })).toBe(true)
    await flushPromises()

    expect(harness.bulk.progressItems.value[0]).toMatchObject({ success: 0, failed: 1 })
    expect(harness.updated).toEqual([])
    harness.wrapper.unmount()
  })

  it.each(['oauth', 'web'] as const)('credits a confirmed %s reauthorization when the account remains disabled', async (type) => {
    const account = makeAccount({ type, upstream_protocol: undefined, status: 'inactive', schedulable: false })
    const updated = { ...account, upstream_protocol: 'default', updated_at: '2026-01-01T00:00:00Z' }
    const harness = mountHarness([account])
    runOpenAILoginFlowStreamMock.mockResolvedValueOnce({ account: updated })
    expect(harness.bulk.confirmBulkReauthOptions({ mailProviderId: 5, oauthProxyId: null, concurrency: 1 })).toBe(true)
    await flushPromises()

    expect(harness.bulk.progressItems.value[0]).toMatchObject({ success: 1, failed: 0 })
    expect(harness.updated).toEqual([updated])
    harness.wrapper.unmount()
  })

  it('revalidates the failed target on retry and skips it when it inherits credentials', async () => {
    const targetId = 11
    const parent = makeAccount({ id: 17, type: 'oauth' })
    const target = makeAccount({ id: targetId, type: 'oauth' })
    const harness = mountHarness([parent], [targetId])
    const shadow = { ...target, parent_account_id: parent.id, upstream_protocol: 'excel' }
    getByIdMock.mockResolvedValueOnce(target).mockResolvedValueOnce(shadow)
    runOpenAILoginFlowStreamMock.mockResolvedValueOnce({ account: parent })
    expect(harness.bulk.confirmBulkReauthOptions({ mailProviderId: 5, oauthProxyId: null, concurrency: 1 })).toBe(true)
    await flushPromises()
    expect(harness.bulk.progressItems.value[0]).toMatchObject({ success: 0, failed: 1 })
    expect(harness.bulk.retryBulkOperation('bulk-reauth')).toBe(true)
    await flushPromises()

    expect(getByIdMock.mock.calls).toEqual([[targetId, expect.any(AbortSignal)], [targetId, expect.any(AbortSignal)]])
    expect(runOpenAILoginFlowStreamMock).toHaveBeenCalledTimes(1)
    expect(harness.bulk.progressItems.value[0]).toMatchObject({ success: 0, skipped: 1, failed: 0 })
    expect(harness.updated).toEqual([])
    expect(harness.bulk.bulkOperationRetryState.value).toMatchObject({ count: 0, canRetry: false })
    harness.wrapper.unmount()
  })

  it('rejects an unsafe numeric target ID before loading or authorizing it', async () => {
    const id = Number.MAX_SAFE_INTEGER + 1
    const harness = mountHarness([], [id])
    expect(harness.bulk.confirmBulkReauthOptions({ mailProviderId: null, oauthProxyId: null, concurrency: 1 })).toBe(true)
    await flushPromises()

    expect(getByIdMock).not.toHaveBeenCalled()
    expect(runOpenAILoginFlowStreamMock).not.toHaveBeenCalled()
    expect(harness.bulk.progressItems.value[0]).toMatchObject({ success: 0, failed: 1 })
    harness.wrapper.unmount()
  })

  it('does not start SIWC reauthorization when the fetched account ID differs from the selected ID', async () => {
    const child = makeAccount({ id: 2, type: 'oauth', parent_account_id: 17, upstream_protocol: 'siwc', quota_dimension: 'global' })
    getByIdMock.mockResolvedValue(child)
    const harness = mountHarness([], [1])
    expect(harness.bulk.confirmBulkReauthOptions({ mailProviderId: 7, concurrency: 1 })).toBe(true)
    await flushPromises()
    expect(getByIdMock).toHaveBeenCalledWith(1, expect.any(AbortSignal))
    expect(runOpenAILoginFlowStreamMock).not.toHaveBeenCalled()
    expect(harness.bulk.progressItems.value[0]).toMatchObject({ success: 0, failed: 1 })
    expect(harness.updated).toEqual([])
    harness.wrapper.unmount()
  })

  it('rejects SIWC batch completion with a different parent ID', async () => {
    const child = makeAccount({ type: 'oauth', parent_account_id: 17, upstream_protocol: 'siwc', quota_dimension: 'global' })
    runOpenAILoginFlowStreamMock.mockResolvedValue({ account: { ...child, parent_account_id: 23 } })
    const harness = mountHarness([child])
    expect(harness.bulk.confirmBulkReauthOptions({ mailProviderId: 7, concurrency: 1 })).toBe(true)
    await flushPromises()
    expect(runOpenAILoginFlowStreamMock).toHaveBeenCalledOnce()
    expect(harness.bulk.progressItems.value[0]).toMatchObject({ success: 0, failed: 1 })
    expect(harness.updated).toEqual([])
    harness.wrapper.unmount()
  })

  it.each([
    [undefined, 'unavailable'],
    [{ version: 2, eligible: true }, 'unavailable'],
    [{ version: 1, eligible: false, reason: 'OPENAI_SIWC_SCOPE_INSUFFICIENT' }, 'scopeInsufficient'],
    [{ version: 1, eligible: false, reason: 'OPENAI_SIWC_REGISTRATION_INVALID' }, 'registrationInvalid'],
    [{ version: 1, eligible: false, reason: 'OPENAI_SIWC_IDENTITY_UNVERIFIED' }, 'identityUnverified']
  ] as const)('preserves the SIWC result but reports failed batch reauthorization for eligibility %j', async (eligibility, reason) => {
    const account = makeAccount({ type: 'oauth', parent_account_id: 17, upstream_protocol: 'siwc', quota_dimension: 'global', credentials: { oauth_flow: 'siwc', email: 'login@example.com', client_id: 'own-registration' } })
    const result = { ...account, credentials: { ...account.credentials, siwc_authorization_status: 'authorized' }, openai_siwc_eligibility: eligibility }
    runOpenAILoginFlowStreamMock.mockResolvedValue({ account: result })
    const harness = mountHarness([account])
    harness.bulk.openBulkReauthSelected()
    expect(harness.bulk.confirmBulkReauthOptions({ mailProviderId: 7, concurrency: 1 })).toBe(true)
    await flushPromises()
    expect(harness.bulk.progressItems.value[0]).toMatchObject({ success: 0, failed: 1 })
    expect(harness.updated).toContainEqual(result)
    const expectedReason = reason === 'scopeInsufficient' ? 'admin.accounts.siwc.scopeInsufficient' : `admin.accounts.siwc.eligibility.${reason}`
    expect(harness.bulk.progressItems.value[0].logs.some(log => log.message.includes(expectedReason))).toBe(true)
    harness.wrapper.unmount()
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

  it('refreshes a parent, Excel and SIWC shadows in one request and retains per-row failures', async () => {
    const parent = makeAccount({ id: 100, type: 'web' })
    const excel = makeAccount({ id: 7, type: 'oauth', parent_account_id: 100, upstream_protocol: 'excel' })
    const siwc = makeAccount({ id: 8, type: 'oauth', parent_account_id: 100, upstream_protocol: 'siwc', quota_dimension: 'global' })
    const denied = makeAccount({ ...siwc, id: 9, parent_account_id: 101, siwc_usage_refreshable: false })
    const failedExcel = makeAccount({ ...excel, id: 10 })
    const anthropic = makeAccount({ id: 11, platform: 'anthropic', type: 'oauth' })
    const accounts = [parent, excel, siwc, denied, failedExcel, anthropic]
    const harness = mountHarness(accounts.filter(account => account !== siwc), accounts.map(account => account.id))
    getByIdMock.mockImplementation(async id => accounts.find(account => account.id === id))
    const usage = {} as Awaited<ReturnType<typeof adminAPI.accounts.getUsage>>
    const batch = vi.mocked(adminAPI.accounts.getBatchUsage).mockReset().mockResolvedValue({
      usage: { [parent.id]: usage, [excel.id]: usage, [siwc.id]: usage },
      errors: { [failedExcel.id]: 'Refresh permission denied' }
    })
    const single = vi.mocked(adminAPI.accounts.getUsage).mockReset().mockResolvedValue(usage)

    await harness.bulk.refreshUsageSelected()
    await harness.bulk.confirmOperationOptions(1)

    expect(batch.mock.calls).toEqual([[[parent.id, excel.id, siwc.id, failedExcel.id], true]])
    expect(single.mock.calls).toEqual([[anthropic.id, 'active', { force: true }]])
    expect(harness.bulk.progressItems.value[0]).toMatchObject({ total: 6, processed: 6, success: 4, failed: 2 })
    const errors = harness.bulk.progressItems.value[0].logs.filter(log => log.status === 'error')
    expect(errors).toEqual(expect.arrayContaining([
      expect.objectContaining({ accountId: denied.id, message: 'admin.accounts.usageWindow.quotaRefreshFailedUnknown' }),
      expect.objectContaining({ accountId: failedExcel.id, message: 'Refresh permission denied' })
    ]))
    expect(harness.updated).toEqual(expect.arrayContaining([parent, excel, siwc, anthropic]))
    expect(harness.reload).toHaveBeenCalledOnce()
    expect(harness.clearSelection).not.toHaveBeenCalled()
    harness.wrapper.unmount()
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
    runOpenAILoginFlowStreamMock.mockResolvedValueOnce({ account: webAccount })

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
    expect(signal?.aborted).toBe(false)
    expect(harness.bulk.bulkReauthFlowStates.value[0].credentialsChallenge?.challenge_id).toBe('challenge-33')
    harness.bulk.cancelBulkReauthAccount(33)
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
