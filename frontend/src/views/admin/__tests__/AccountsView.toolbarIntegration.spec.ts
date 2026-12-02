import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { DOMWrapper, flushPromises, mount } from '@vue/test-utils'
import { createPinia } from 'pinia'
import { createI18n } from 'vue-i18n'
import AccountsView from '../AccountsView.vue'
import AccountTableActions from '@/components/admin/account/AccountTableActions.vue'
import AccountTableFilters from '@/components/admin/account/AccountTableFilters.vue'
import CreateAccountModal from '@/components/account/CreateAccountModal.vue'
import AccountBulkReauthOptionsModal from '@/components/admin/account/AccountBulkReauthOptionsModal.vue'
import AccountBulkOperationDetailsModal from '@/components/admin/account/AccountBulkOperationDetailsModal.vue'
import AccountBulkOperationProgressList from '@/components/admin/account/AccountBulkOperationProgressList.vue'
import AccountBulkReauthAuthorizationModal from '@/components/admin/account/AccountBulkReauthAuthorizationModal.vue'
import type { OpenAILoginCreateSettings } from '@/composables/useOpenAILogin'
import type { RunOpenAILoginFlowStreamOptions } from '@/composables/useOpenAILoginFlowStream'
import { OPENAI_WEB_EXCEL_CLIENT_ID } from '@/composables/useOpenAIOAuth'

const { get, post, del, runLoginStream, bulkHarness } = vi.hoisted(() => ({
  get: vi.fn(), post: vi.fn(), del: vi.fn(), runLoginStream: vi.fn(),
  bulkHarness: { current: undefined as ReturnType<typeof import('@/views/admin/accounts/useAccountBulkOperations').useAccountBulkOperations> | undefined }
}))
vi.mock('@/api/client', () => ({
  apiClient: { get, post, put: vi.fn(), patch: vi.fn(), delete: del },
  default: { get, post },
  buildApiUrl: (path: string) => path
}))
vi.mock('@/i18n', () => ({ i18n: { global: { t: (key: string) => key } }, getLocale: () => 'en' }))
vi.mock('@/composables/useOnboardingTour', () => ({ useOnboardingTour: () => ({ replayTour: vi.fn() }) }))
vi.mock('@/composables/useOpenAILoginFlowStream', () => ({ runOpenAILoginFlowStream: runLoginStream }))
vi.mock('@/views/admin/accounts/useAccountBulkOperations', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/views/admin/accounts/useAccountBulkOperations')>()
  return {
    ...actual,
    useAccountBulkOperations: (...args: Parameters<typeof actual.useAccountBulkOperations>) => {
      const bulk = actual.useAccountBulkOperations(...args)
      vi.spyOn(bulk, 'retryBulkOperation')
      vi.spyOn(bulk, 'cancelBulkReauth')
      bulkHarness.current = bulk
      return bulk
    }
  }
})

// Keep the layout, toolbar, menus, dialogs and their document listeners real.
// Navigation chrome is unrelated to these interactions and requires a router.
const stubs = { AppHeader: true, AppSidebar: true, transition: true, 'transition-group': true }
let wrapper: ReturnType<typeof mount> | undefined
let consoleError: ReturnType<typeof vi.spyOn>
let consoleWarn: ReturnType<typeof vi.spyOn>
const account = {
  id: 42, name: 'toolbar fixture', platform: 'anthropic', type: 'apikey',
  status: 'active', schedulable: true, concurrency: 2, priority: 1,
  credentials: {}, extra: {}, group_ids: [], groups: []
}
let listedAccount = account
const createSettings: OpenAILoginCreateSettings = {
  mode: 'create-login', name: 'Preserved form name', proxy_id: null, oauth_proxy_id: null,
  concurrency: 7, priority: 2, group_ids: []
}
const batchCredentials = 'one@example.com----DemoPassword1----JBSWY3DPEHPK3PXP\ntwo@example.com----DemoPassword2----GEZDGNBVGY3TQOJQ'
const body = () => new DOMWrapper(document.body)
const click = async (selector: string) => {
  const button = body().get(selector).element as HTMLElement
  button.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true }))
  await flushPromises()
}
const clickText = async (text: string) => {
  const button = body().findAll('button').find(node => node.text() === text)
  expect(button, `button ${text}`).toBeDefined()
  ;(button!.element as HTMLElement).click()
  await flushPromises()
}

beforeEach(() => {
  listedAccount = account
  del.mockReset().mockResolvedValue({ data: {} })
  bulkHarness.current = undefined
  localStorage.clear()
  consoleError = vi.spyOn(console, 'error')
  consoleWarn = vi.spyOn(console, 'warn')
  runLoginStream.mockReset().mockImplementation((options: RunOpenAILoginFlowStreamOptions) => new Promise((_, reject) => {
    options.signal?.addEventListener('abort', () => reject(new DOMException('Canceled', 'AbortError')), { once: true })
  }))
  get.mockReset().mockImplementation(async (url: string) => {
    let data: unknown = {}
    if (url === '/admin/accounts') data = { items: [listedAccount], total: 1, page: 1, page_size: 20, pages: 1 }
    else if (url === `/admin/accounts/${listedAccount.id}`) data = listedAccount
    else if (url.includes('groups') || url.includes('/proxies') || url.includes('tls-fingerprint') || url.includes('/mail-services/providers')) data = []
    return { data, status: 200, headers: {} }
  })
  post.mockReset().mockImplementation(async (url: string) => ({
    data: url === '/admin/accounts/batch-delete/preview'
      ? { filters_hash: 'filters', preview_token: 'preview', confirmed_hash: 'confirmed', confirmed_count: 1,
          account_ids: [42], accounts: [account], matched_count: 1, summary: {}, expires_at: '2099-01-01T00:00:00Z' }
      : { stats: {}, usage: {}, errors: {} }
  }))
})
afterEach(() => {
  wrapper?.unmount()
  wrapper = undefined
  document.body.innerHTML = ''
  vi.useRealTimers()
  expect(consoleError).not.toHaveBeenCalled()
  expect(consoleWarn).not.toHaveBeenCalled()
  vi.restoreAllMocks()
})

async function mountPage() {
  wrapper = mount(AccountsView, {
    attachTo: document.body,
    global: {
      plugins: [createPinia(), createI18n({ legacy: false, locale: 'en', messages: {}, missingWarn: false, fallbackWarn: false })],
      stubs
    }
  })
  await flushPromises()
  return wrapper
}

async function openInlineCreateBatch(page: ReturnType<typeof mount>, settings = createSettings, loginMethod = 'password_totp') {
  await clickText('admin.accounts.createAccount')
  const platform = body().get('[data-tour="account-form-platform"]').findAll('button').find(button => button.text() === 'OpenAI')!
  await platform.trigger('click')
  await flushPromises()
  if (settings.mode === 'create-login') await click('[data-testid="openai-login-type-option"]')
  await body().get('[data-tour="account-form-name"]').setValue(settings.name ?? '')
  const create = page.getComponent(CreateAccountModal)
  const state = (create.vm as any).$.setupState
  state.form.concurrency = settings.concurrency
  state.form.priority = settings.priority
  await body().get('form#create-account-form').trigger('submit')
  await flushPromises()
  const tab = loginMethod === 'email_otp' ? 'email' : 'password'
  const radio = loginMethod === 'email_otp' ? 'email_otp_oauth' : 'password_totp'
  await body().get(`input[type="radio"][value="${radio}"]`).setValue()
  await flushPromises()
  expect(body().get(`[data-testid="openai-${tab}-mode-single"]`).attributes('aria-selected')).toBe('true')
  await click(`[data-testid="openai-${tab}-mode-batch"]`)
  expect(page.findComponent(AccountBulkReauthOptionsModal).exists()).toBe(false)
  expect(body().findAll('[role="dialog"][aria-modal="true"]')).toHaveLength(1)
  return create
}

async function startCreateBatch(page: ReturnType<typeof mount>, concurrency = 1, settings = createSettings) {
  await openInlineCreateBatch(page, settings)
  await body().get('[data-test="bulk-create-credentials"]').setValue(batchCredentials)
  await body().get('[data-test="bulk-reauth-concurrency-input"]').setValue(String(concurrency))
  await click('[data-testid="openai-email-otp-oauth-start"]')
  await flushPromises()
}

async function completeCreateBatchWithOneFailure(page: ReturnType<typeof mount>) {
  const reason = 'INVALID_REQUEST'
  runLoginStream.mockRejectedValueOnce(Object.assign(new Error('Invalid creation request'), {
    reason, event: { type: 'error', reason }
  })).mockResolvedValueOnce({ account: { ...account, id: 91, platform: 'openai', type: 'web' } })
  await startCreateBatch(page)
  const bulk = bulkHarness.current!
  expect(bulk.bulkOperationRetryState.value).toMatchObject({ operationId: 'bulk-create', count: 1, canRetry: true, needsCredentials: true, retrying: false })
  expect(runLoginStream).toHaveBeenCalledTimes(2)
  return bulk
}

describe('AccountsView real toolbar integration', () => {
  it('keeps flat filters and actions in the reverse-wrapping toolbar', async () => {
    const page = await mountPage()
    const filters = page.getComponent(AccountTableFilters).get('.grid')
    const actions = page.getComponent(AccountTableActions)
    const toolbar = filters.element.parentElement!

    // Assert the layout contract; jsdom does not calculate browser geometry.
    expect(filters.classes()).toEqual(expect.arrayContaining(['grid', 'min-w-0', 'w-full', 'grid-cols-2', 'gap-3', 'sm:flex', 'sm:w-auto', 'sm:flex-wrap', 'sm:items-center']))
    expect(filters.classes()).not.toContain('lg:flex-1')
    expect(toolbar.classList.contains('flex-wrap-reverse')).toBe(true)
    expect(filters.find('button[aria-controls]').exists()).toBe(false)
    expect(filters.element.children).toHaveLength(10)
    expect(Array.from(filters.element.children).every(element => new DOMWrapper(element).isVisible())).toBe(true)
    expect(Array.from(toolbar.children)).toEqual([filters.element, actions.element])
  })

  it('renders the page and opens the real create dialog from the real toolbar', async () => {
    const page = await mountPage()
    expect(page.getComponent(AccountTableActions).exists()).toBe(true)
    await clickText('admin.accounts.createAccount')
    expect(body().get('[role="dialog"][aria-modal="true"] .modal-title').text()).toBe('admin.accounts.createAccount')
    expect(body().get('[role="dialog"][aria-modal="true"]').findAll('input').length).toBeGreaterThan(0)
    expect(document.body.classList.contains('modal-open')).toBe(true)
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
    await flushPromises()
    expect(body().findAll('[role="dialog"][aria-modal="true"]').map(dialog => dialog.text())).toEqual([])
    expect(document.body.classList.contains('modal-open')).toBe(false)
    await clickText('admin.accounts.createAccount')
    await click('[aria-label="Close modal"]')
    expect(body().find('[role="dialog"][aria-modal="true"]').exists()).toBe(false)
  })

  it('preserves inline batch drafts when the queue rejects and resets them after the source dialog closes', async () => {
    const page = await mountPage()
    const create = await openInlineCreateBatch(page)
    await body().get('[data-test="bulk-create-credentials"]').setValue(batchCredentials)
    const state = (page.vm as any).$.setupState
    state.bulkDeletingAccounts = true
    await click('[data-testid="openai-email-otp-oauth-start"]')
    expect(create.props('show')).toBe(true)
    expect((body().get('[data-test="bulk-create-credentials"]').element as HTMLTextAreaElement).value).toBe(batchCredentials)
    expect(body().get('[data-testid="openai-password-mode-batch"]').attributes('aria-selected')).toBe('true')
    expect(page.findComponent(AccountBulkReauthOptionsModal).exists()).toBe(false)
    expect(runLoginStream).not.toHaveBeenCalled()
    state.bulkDeletingAccounts = false
    await click('[aria-label="Close modal"]')
    expect(create.props('show')).toBe(false)
    await openInlineCreateBatch(page)
    expect((body().get('[data-test="bulk-create-credentials"]').element as HTMLTextAreaElement).value).toBe('')
    expect(runLoginStream).not.toHaveBeenCalled()
  })

  it.each(['create-login', 'create-oauth'] as const)('keeps inline %s running with details hidden and reopens live progress', async (mode) => {
    let completeFirst!: (value: { account: typeof account }) => void
    runLoginStream.mockImplementationOnce(() => new Promise((resolve) => { completeFirst = resolve }))
    const page = await mountPage()
    await startCreateBatch(page, 1, { ...createSettings, mode })
    const bulk = bulkHarness.current!

    expect(page.getComponent(CreateAccountModal).props('show')).toBe(false)
    expect(body().find('[data-test="bulk-create-credentials"]').exists()).toBe(false)
    expect(runLoginStream).toHaveBeenCalledTimes(1)
    const stream = runLoginStream.mock.calls[0][0] as RunOpenAILoginFlowStreamOptions
    expect(stream.path).toBe(mode === 'create-oauth' ? '/admin/openai/login/create-oauth/stream' : '/admin/openai/login/create/stream')
    expect(stream.payload).toMatchObject({ concurrency: 7, priority: 2, group_ids: [] })
    expect(body().get('[data-test="bulk-operation-progress-item"]').text()).toContain('admin.accounts.openaiLogin.batchCreate.title')
    await click('[data-test="bulk-operation-view-details"]')
    const details = page.getComponent(AccountBulkOperationDetailsModal)
    expect(details.props('item')?.id).toBe('bulk-create')
    expect(details.props('item')?.logs?.[0]).toMatchObject({ mode: 'create', taskKey: expect.any(String), accountName: 'Preserved form name' })
    expect(body().text()).not.toContain('DemoPassword1')
    expect(body().text()).not.toContain('JBSWY3DPEHPK3PXP')
    await click('[aria-label="Close modal"]')
    expect(bulk.cancelBulkReauth).not.toHaveBeenCalled()
    expect(stream.signal?.aborted).toBe(false)
    expect(details.props('show')).toBe(false)
    expect(bulk.bulkReauthorizing.value).toBe(true)

    completeFirst({ account: { ...account, id: 91, platform: 'openai', type: mode === 'create-oauth' ? 'oauth' : 'web' } })
    await flushPromises()
    expect(runLoginStream).toHaveBeenCalledTimes(2)
    const nextStream = runLoginStream.mock.calls[1][0] as RunOpenAILoginFlowStreamOptions
    expect(nextStream.signal?.aborted).toBe(false)
    expect(details.props('show')).toBe(false)
    await click('[data-test="bulk-operation-view-details"]')
    expect(details.props('show')).toBe(true)
    expect(details.props('item')).toMatchObject({ id: 'bulk-create', status: 'running', processed: 1, total: 2, success: 1, unknown: 0, skipped: 0 })
    expect(bulk.cancelBulkReauth).not.toHaveBeenCalled()
  })

  it.each([
    { mode: 'create-login', method: 'email_otp', challenge: 'otp' },
    { mode: 'create-login', method: 'password_totp', challenge: 'credentials' },
    { mode: 'create-oauth', method: 'password_totp', challenge: 'workspace' }
  ] as const)('cancels $mode ($method) from its progress bar and starts a new batch while old streams are pending', async ({ mode, method, challenge }) => {
    let completeOld!: (result: { account: typeof account }) => void
    let rejectOld!: (error: Error) => void
    runLoginStream.mockImplementationOnce(() => new Promise(resolve => { completeOld = resolve }))
      .mockImplementationOnce(() => new Promise((_, reject) => { rejectOld = reject }))
    const page = await mountPage()
    await openInlineCreateBatch(page, { ...createSettings, mode }, method)
    const rows = method === 'email_otp'
      ? 'one@example.invalid\ntwo@example.invalid\nthree@example.invalid'
      : `${batchCredentials}\nthree@example.invalid----DemoPassword3----JBSWY3DPEHPK3PXP`
    await body().get('[data-test="bulk-create-credentials"]').setValue(rows)
    await body().get('[data-test="bulk-reauth-concurrency-input"]').setValue('1')
    await click('[data-testid="openai-email-otp-oauth-start"]')
    const bulk = bulkHarness.current!
    expect(runLoginStream).toHaveBeenCalledTimes(1)
    const first = runLoginStream.mock.calls[0][0] as RunOpenAILoginFlowStreamOptions
    expect(first.path).toBe(mode === 'create-oauth' ? '/admin/openai/login/create-oauth/stream' : '/admin/openai/login/create/stream')
    const interaction = { session_id: 'waiting-session', challenge_id: 'waiting-challenge' }
    const waiting = challenge === 'credentials' ? first.onCredentialsRequired?.({ ...interaction, required_fields: ['password'] })
      : challenge === 'workspace' ? first.onWorkspaceRequired?.(interaction.session_id, [{ id: 'fixture-workspace' }], interaction)
        : first.onOTPRequired?.(interaction.session_id, interaction)
    const resolved = vi.fn()
    void Promise.resolve(waiting).then(resolved)
    await flushPromises()
    expect(runLoginStream).toHaveBeenCalledTimes(2)
    const second = runLoginStream.mock.calls[1][0] as RunOpenAILoginFlowStreamOptions
    second.onEvent?.({ type: 'phase', session_id: 'running-session' })
    await click('[data-test="bulk-operation-view-details"]')
    const taskKey = bulk.bulkReauthFlowStates.value[0].taskKey
    await click(`[data-test="bulk-operation-open-auth-${taskKey}"]`)
    const authorization = page.getComponent(AccountBulkReauthAuthorizationModal)
    const details = page.getComponent(AccountBulkOperationDetailsModal)
    expect(authorization.props('show')).toBe(true)
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
    await flushPromises()
    expect(authorization.props('show')).toBe(false)
    expect(details.props('show')).toBe(true)
    await click('[aria-label="Close modal"]')
    expect(details.props('show')).toBe(false)
    expect(first.signal?.aborted).toBe(false)
    expect(second.signal?.aborted).toBe(false)
    expect(resolved).not.toHaveBeenCalled()

    const selector = '[data-test="bulk-operation-dismiss"]'
    const previousItem = bulk.visibleProgressItems.value[0]
    const dismiss = body().get(selector)
    expect(dismiss.attributes('aria-label')).toBe('admin.accounts.bulkReauth.cancelBatchAndClose')
    expect(dismiss.attributes('title')).toBe('admin.accounts.bulkReauth.cancelBatchAndClose')
    const toolbar = page.getComponent(AccountTableActions)
    expect(toolbar.props('disabled')).toBe(true)
    ;(dismiss.element as HTMLButtonElement).click()
    expect(bulk.isBulkOperationRunning.value).toBe(false)
    expect(first.signal?.aborted).toBe(true)
    expect(second.signal?.aborted).toBe(true)
    await flushPromises()
    expect(toolbar.props('disabled')).toBe(false)
    expect(body().find(selector).exists()).toBe(false)
    expect(runLoginStream).toHaveBeenCalledTimes(2)
    expect(resolved).toHaveBeenCalledTimes(1)
    expect(bulk.bulkReauthFlowStates.value.map(({ status }) => status)).toEqual(['unknown', 'unknown', 'skipped'])
    expect(post).toHaveBeenCalledWith('/admin/openai/login/sessions/waiting-session/cancel', {})
    expect(post).toHaveBeenCalledWith('/admin/openai/login/sessions/running-session/cancel', {})

    await startCreateBatch(page)
    expect(runLoginStream).toHaveBeenCalledTimes(3)
    const next = runLoginStream.mock.calls[2][0] as RunOpenAILoginFlowStreamOptions
    expect(toolbar.props('disabled')).toBe(true)
    page.getComponent(AccountBulkOperationProgressList).vm.$emit('dismiss', previousItem)
    first.onEvent?.({ type: 'phase', phase: 'late-old-event' })
    await first.onOTPRequired?.('late-old-session')
    completeOld({ account: { ...account, id: 91, platform: 'openai', type: 'web' } })
    rejectOld(new Error('Late old failure'))
    await flushPromises()
    expect(next.signal?.aborted).toBe(false)
    expect(toolbar.props('disabled')).toBe(true)
    expect(bulk.visibleProgressItems.value[0]).toMatchObject({ id: 'bulk-create', processed: 0, total: 2 })
    expect(bulk.bulkReauthFlowStates.value[0]).toMatchObject({ status: 'running', logs: [] })
    expect(runLoginStream).toHaveBeenCalledTimes(3)
  })

  it('can close completed Web Excel reauthorization and start another batch during its account list reload', async () => {
    const original = { ...account, platform: 'openai', type: 'web', status: 'error', schedulable: false,
      error_message: 'Token revoked (401): synthetic old credential',
      credentials: { email: 'one@example.invalid', client_id: OPENAI_WEB_EXCEL_CLIENT_ID } }
    listedAccount = original
    const updated = { ...original, upstream_protocol: 'default', status: 'active', schedulable: true, error_message: '' }
    let completeAuthorization!: (result: { account: typeof updated }) => void
    runLoginStream.mockImplementationOnce(() => new Promise(resolve => { completeAuthorization = resolve }))
    const page = await mountPage()
    await body().get('tbody input[type="checkbox"]').setValue(true)
    const startSelected = async () => {
      await click('[data-test="selected-bulk-operations-menu"]')
      await click('[data-test="bulk-reauth-selected"]')
      await body().get('[data-test="bulk-reauth-login-method"]').setValue('password_totp')
      await click('[data-test="bulk-reauth-start"]')
    }
    await startSelected()
    expect(runLoginStream).toHaveBeenCalledWith(expect.objectContaining({ path: '/admin/openai/login/accounts/42/reauthorize/stream' }))
    const first = runLoginStream.mock.calls[0][0] as RunOpenAILoginFlowStreamOptions
    first.onEvent?.({ type: 'phase', session_id: 'completed-session' })

    const loadAccountList = get.getMockImplementation()!
    let finishReload!: () => void
    const reloadPending = new Promise<void>(resolve => { finishReload = resolve })
    get.mockImplementation(async (url: string) => {
      if (url === '/admin/accounts') await reloadPending
      return loadAccountList(url)
    })
    try {
      completeAuthorization({ account: updated })
      await flushPromises()
      expect(page.getComponent({ name: 'DataTable' }).props('data')).toEqual([expect.objectContaining(updated)])
      expect(post).not.toHaveBeenCalledWith(expect.stringContaining('/recover-state'), expect.anything())
      listedAccount = updated
      const toolbar = page.getComponent(AccountTableActions)
      expect(toolbar.props('disabled')).toBe(true)
      expect(body().get('[data-test="bulk-operation-dismiss"]').attributes('aria-label')).toBe('common.close')
      expect(bulkHarness.current!.visibleProgressItems.value[0].status).toBe('success')
      await click('[data-test="bulk-operation-dismiss"]')
      expect(toolbar.props('disabled')).toBe(false)
      expect(first.signal?.aborted).toBe(false)
      expect(post).not.toHaveBeenCalledWith('/admin/openai/login/sessions/completed-session/cancel', {})
      await startSelected()
      expect(runLoginStream).toHaveBeenCalledTimes(2)
    } finally {
      finishReload()
      await flushPromises()
    }
    expect(page.getComponent(AccountTableActions).props('disabled')).toBe(true)
    expect(body().get('tbody input[type="checkbox"]').element).toHaveProperty('checked', true)
    expect(bulkHarness.current!.visibleProgressItems.value[0]).toMatchObject({ id: 'bulk-reauth', status: 'running', processed: 0 })
  })

  it('keeps bulk reauthorization running when details close and reopens its current progress', async () => {
    listedAccount = { ...account, platform: 'openai', type: 'oauth', credentials: { email: 'one@example.com' } }
    const page = await mountPage()
    await body().get('tbody input[type="checkbox"]').setValue(true)
    await click('[data-test="selected-bulk-operations-menu"]')
    await click('[data-test="bulk-reauth-selected"]')
    await body().get('[data-test="bulk-reauth-login-method"]').setValue('password_totp')
    await click('[data-test="bulk-reauth-start"]')
    const bulk = bulkHarness.current!
    expect(runLoginStream).toHaveBeenCalledTimes(1)
    const stream = runLoginStream.mock.calls[0][0] as RunOpenAILoginFlowStreamOptions
    expect(stream.path).toBe('/admin/openai/login/accounts/42/reauthorize-oauth/stream')
    await click('[data-test="bulk-operation-view-details"]')
    const details = page.getComponent(AccountBulkOperationDetailsModal)
    expect(details.props('item')).toMatchObject({ id: 'bulk-reauth', status: 'running' })
    await click('[aria-label="Close modal"]')
    expect(details.props('show')).toBe(false)
    expect(bulk.cancelBulkReauth).not.toHaveBeenCalled()
    expect(stream.signal?.aborted).toBe(false)
    expect(bulk.bulkReauthorizing.value).toBe(true)

    stream.onEvent?.({ type: 'phase', phase: 'requesting_authorization' })
    await flushPromises()
    await click('[data-test="bulk-operation-view-details"]')
    expect(details.props('show')).toBe(true)
    expect(details.props('item')).toMatchObject({ id: 'bulk-reauth', status: 'running', processed: 0, total: 1, skipped: 0 })
    expect(details.props('item')?.logs?.[0]).toMatchObject({ currentStep: 'requesting_authorization' })
    expect(bulk.cancelBulkReauth).not.toHaveBeenCalled()
  })

  it.each([
    { name: 'Web', selected: { ...account, platform: 'openai', type: 'web', credentials: { email: 'lookup@example.invalid' } }, route: 'reauthorize' },
    { name: 'Codex', selected: { ...account, platform: 'openai', type: 'oauth', credentials: { email: 'lookup@example.invalid' } }, route: 'reauthorize-oauth' },
    { name: 'SIWC', selected: savedSIWC(), route: 'reauthorize-oauth' }
  ])('cancels selected $name reauthorization from the progress bar', async ({ selected, route }) => {
    listedAccount = selected
    const page = await mountPage()
    await body().get('tbody input[type="checkbox"]').setValue(true)
    await click('[data-test="selected-bulk-operations-menu"]')
    await click('[data-test="bulk-reauth-selected"]')
    await body().get('[data-test="bulk-reauth-login-method"]').setValue('password_totp')
    await click('[data-test="bulk-reauth-start"]')
    expect(runLoginStream).toHaveBeenCalledTimes(1)
    const stream = runLoginStream.mock.calls[0][0] as RunOpenAILoginFlowStreamOptions
    expect(stream.path).toBe(`/admin/openai/login/accounts/42/${route}/stream`)
    stream.onEvent?.({ type: 'phase', session_id: 'reauth-session' })
    await click('[data-test="bulk-operation-view-details"]')
    await click('[aria-label="Close modal"]')
    expect(stream.signal?.aborted).toBe(false)
    await click('[data-test="bulk-operation-dismiss"]')
    expect(stream.signal?.aborted).toBe(true)
    expect(post).toHaveBeenCalledWith('/admin/openai/login/sessions/reauth-session/cancel', {})
    expect(page.getComponent(AccountTableActions).props('disabled')).toBe(false)
    expect(body().get('tbody input[type="checkbox"]').element).toHaveProperty('checked', true)
  })

  it('dismisses filtered reauthorization during account lookup and isolates its late cleanup from the same account in a new batch', async () => {
    const loaded = { ...account, id: 51, platform: 'openai', type: 'oauth', credentials: { email: 'lookup@example.invalid' } }
    let rejectLookup!: (error: Error) => void
    let lookupSignal: AbortSignal | undefined
    let lookups = 0
    const defaultGet = get.getMockImplementation()!
    get.mockImplementation((url: string, config?: { signal: AbortSignal }) => {
      if (url !== '/admin/accounts/51') return defaultGet(url, config)
      if (++lookups === 1) {
        lookupSignal = config?.signal
        return new Promise((_, reject) => { rejectLookup = reject })
      }
      return Promise.resolve({ data: loaded })
    })
    const defaultPost = post.getMockImplementation()!
    post.mockImplementation((url: string, ...args: unknown[]) => url === '/admin/accounts/bulk-update/resolve'
      ? Promise.resolve({ data: { items: [{ id: 51 }, { id: 42 }], total: 2 } }) : defaultPost(url, ...args))
    const page = await mountPage()
    const startFiltered = async () => {
      await click('[data-test="bulk-operations-menu"]')
      await click('[data-test="reauth-filtered"]')
      await body().get('[data-test="bulk-reauth-login-method"]').setValue('password_totp')
      await body().get('[data-test="bulk-reauth-concurrency-input"]').setValue('1')
      await click('[data-test="bulk-reauth-start"]')
    }
    await startFiltered()
    expect(lookups).toBe(1)
    expect(runLoginStream).not.toHaveBeenCalled()
    expect(bulkHarness.current!.bulkReauthFlowStates.value.map(({ status }) => status)).toEqual(['queued', 'queued'])
    await click('[data-test="bulk-operation-dismiss"]')
    expect(lookupSignal?.aborted).toBe(true)
    expect(page.getComponent(AccountTableActions).props('disabled')).toBe(false)

    await startFiltered()
    expect(lookups).toBe(2)
    expect(runLoginStream).toHaveBeenCalledTimes(1)
    const newStream = runLoginStream.mock.calls[0][0] as RunOpenAILoginFlowStreamOptions
    expect(newStream.path).toBe('/admin/openai/login/accounts/51/reauthorize-oauth/stream')
    rejectLookup(new Error('Late old account lookup rejection'))
    await flushPromises()
    expect(page.getComponent(AccountTableActions).props('disabled')).toBe(true)
    expect(bulkHarness.current!.visibleProgressItems.value[0]).toMatchObject({ id: 'bulk-reauth', processed: 0, total: 2 })
    const wait = newStream.onOTPRequired?.('new-session')
    await flushPromises()
    expect(bulkHarness.current!.bulkReauthFlowStates.value[0]).toMatchObject({ status: 'needs_action', otpSessionId: 'new-session' })
    await click('[data-test="bulk-operation-dismiss"]')
    await wait
    expect(newStream.signal?.aborted).toBe(true)
    expect(post).toHaveBeenCalledWith('/admin/openai/login/sessions/new-session/cancel', {})
    expect(runLoginStream).toHaveBeenCalledTimes(1)
  })

  it('refreshes confirmed creations after cancellation without waiting to unlock the page', async () => {
    const created = { ...account, id: 91, name: 'Created fixture', platform: 'openai', type: 'web' }
    runLoginStream.mockResolvedValueOnce({ account: created })
    const page = await mountPage()
    await startCreateBatch(page)
    expect(runLoginStream).toHaveBeenCalledTimes(2)
    const bulk = bulkHarness.current!
    expect(bulk.visibleProgressItems.value[0]).toMatchObject({ success: 1, processed: 1, total: 2 })
    const [first, second] = runLoginStream.mock.calls.map(([stream]) => stream as RunOpenAILoginFlowStreamOptions)
    const defaultGet = get.getMockImplementation()!
    let finishReload!: () => void
    const reloadPending = new Promise<void>(resolve => { finishReload = resolve })
    get.mockImplementation(async (url: string) => {
      if (url === '/admin/accounts') await reloadPending
      return defaultGet(url)
    })
    listedAccount = created
    try {
      await click('[data-test="bulk-operation-dismiss"]')
      expect(page.getComponent(AccountTableActions).props('disabled')).toBe(false)
      expect(page.getComponent({ name: 'DataTable' }).props('data')).toEqual([expect.objectContaining({ id: 42 })])
      expect(first.signal?.aborted).toBe(false)
      expect(second.signal?.aborted).toBe(true)
    } finally {
      finishReload()
      await flushPromises()
    }
    expect(page.getComponent({ name: 'DataTable' }).props('data')).toEqual([expect.objectContaining({ id: 91 })])
  })

  it('only closes a completed creation progress bar', async () => {
    const page = await mountPage()
    const bulk = await completeCreateBatchWithOneFailure(page)
    const dismiss = body().get('[data-test="bulk-operation-dismiss"]')
    expect(dismiss.attributes('aria-label')).toBe('common.close')
    expect(dismiss.attributes('title')).toBe('common.close')
    await click('[data-test="bulk-operation-dismiss"]')
    expect(bulk.visibleProgressItems.value).toEqual([])
    expect(bulk.progressItems.value[0]).toMatchObject({ status: 'error', processed: 2, success: 1, failed: 1 })
    expect(runLoginStream.mock.calls.every(([stream]) => !stream.signal.aborted)).toBe(true)
  })

  it('collapses a creation authorization and explicitly cancels only its selected task', async () => {
    const page = await mountPage()
    await startCreateBatch(page, 5)
    expect(runLoginStream).toHaveBeenCalledTimes(2)
    const first = runLoginStream.mock.calls[0][0] as RunOpenAILoginFlowStreamOptions
    const second = runLoginStream.mock.calls[1][0] as RunOpenAILoginFlowStreamOptions
    void first.onOTPRequired?.('first-session', { session_id: 'first-session', challenge_id: 'first-challenge' })
    await flushPromises()
    await click('[data-test="bulk-operation-view-details"]')
    const details = page.getComponent(AccountBulkOperationDetailsModal)
    const taskKey = details.props('item')!.logs!.find(log => log.status === 'needs_action')!.taskKey
    await click(`[data-test="bulk-operation-open-auth-${taskKey}"]`)
    const authorization = page.getComponent(AccountBulkReauthAuthorizationModal)
    expect(authorization.props('show')).toBe(true)
    expect(authorization.props('state')).toMatchObject({ mode: 'create', taskKey })
    authorization.vm.$emit('close')
    await flushPromises()
    expect(first.signal?.aborted).toBe(false)
    expect(second.signal?.aborted).toBe(false)
    expect(page.getComponent(AccountBulkReauthAuthorizationModal).props('show')).toBe(false)
    expect(page.getComponent(AccountBulkOperationDetailsModal).props('show')).toBe(true)
    await click(`[data-test="bulk-operation-open-auth-${taskKey}"]`)
    expect(runLoginStream).toHaveBeenCalledTimes(2)
    await click('[data-testid="openai-login-cancel-task"]')
    expect(first.signal?.aborted).toBe(true)
    expect(second.signal?.aborted).toBe(false)
    expect(post).toHaveBeenCalledWith('/admin/openai/login/sessions/first-session/cancel', {})
  })

  it('retries the current failed creation subset without closing details or canceling the batch', async () => {
    const page = await mountPage()
    const bulk = await completeCreateBatchWithOneFailure(page)
    await click('[data-test="bulk-operation-view-details"]')
    const details = page.getComponent(AccountBulkOperationDetailsModal)
    expect(details.props('retryCount')).toBe(1)
    expect(details.props('retryDisabled')).toBe(false)
    expect(body().get('[data-test="bulk-operation-retry-credentials-hint"]').text()).toBe('admin.accounts.bulkActions.retryNeedsCredentials')
    await click('[data-test="bulk-operation-retry"]')

    expect(bulk.retryBulkOperation).toHaveBeenCalledTimes(1)
    expect(bulk.retryBulkOperation).toHaveBeenCalledWith('bulk-create')
    expect(bulk.cancelBulkReauth).not.toHaveBeenCalled()
    expect(details.props('show')).toBe(true)
    expect(details.emitted('close')).toBeUndefined()
    expect(details.props('retrying')).toBe(true)
    expect(details.props('item')).toMatchObject({ id: 'bulk-create', total: 1 })
    expect(body().get('[data-test="bulk-operation-retry"]').attributes('disabled')).toBeDefined()
    details.vm.$emit('retry')
    await flushPromises()
    expect(bulk.retryBulkOperation).toHaveBeenCalledTimes(1)
    expect(runLoginStream).toHaveBeenCalledTimes(3)
    const retryStream = runLoginStream.mock.calls[2][0] as RunOpenAILoginFlowStreamOptions
    expect(retryStream.payload).toMatchObject({ email: 'one@example.com', login_method: 'password_totp' })
    expect(retryStream.payload).not.toHaveProperty('password')
    expect(retryStream.payload).not.toHaveProperty('totp_secret')
    void retryStream.onCredentialsRequired?.({ session_id: 'retry-credentials-session', challenge_id: 'retry-credentials', required_fields: ['email', 'password', 'totp_secret'] })
    await flushPromises()
    const pending = details.props('item')!.logs!.find(log => log.status === 'needs_action')!
    await click(`[data-test="bulk-operation-open-auth-${pending.taskKey}"]`)
    const authorization = page.getComponent(AccountBulkReauthAuthorizationModal)
    expect(authorization.props('show')).toBe(true)
    expect(authorization.props('state')).toMatchObject({ mode: 'create', credentialsChallenge: expect.any(Object) })
    expect((body().get('[data-testid="openai-password-input"]').element as HTMLInputElement).value).toBe('')
    expect((body().get('[data-testid="openai-totp-secret"]').element as HTMLInputElement).value).toBe('')
    expect(details.props('show')).toBe(true)
    expect(bulk.cancelBulkReauth).not.toHaveBeenCalled()
  })

  it.each(['refresh-token', 'create-excel-shadow'])('disables stale or unsupported details retry for %s', async (id) => {
    const page = await mountPage()
    const bulk = await completeCreateBatchWithOneFailure(page)
    ;(page.vm as any).$.setupState.bulkOperationDetailsItem = { ...bulk.progressItems.value[0], id, label: 'Previous operation' }
    await flushPromises()
    const details = page.getComponent(AccountBulkOperationDetailsModal)
    expect(details.props('retryCount')).toBe(0)
    expect(details.props('retryDisabled')).toBe(true)
    expect(details.props('retryNeedsCredentials')).toBe(false)
    expect(body().get('[data-test="bulk-operation-retry"]').attributes('disabled')).toBeDefined()
    await click('[data-test="bulk-operation-retry"]')
    details.vm.$emit('retry')
    await flushPromises()
    expect(bulk.retryBulkOperation).not.toHaveBeenCalled()
    expect(bulk.cancelBulkReauth).not.toHaveBeenCalled()
    expect(details.props('show')).toBe(true)
    expect(runLoginStream).toHaveBeenCalledTimes(2)
  })

  it('refreshes the list and persists auto-refresh and column choices through native clicks', async () => {
    const page = await mountPage()
    const initialLoads = get.mock.calls.filter(([url]) => url === '/admin/accounts').length
    ;(page.getComponent(AccountTableActions).get('button').element as HTMLButtonElement).click()
    await flushPromises()
    expect(get.mock.calls.filter(([url]) => url === '/admin/accounts')).toHaveLength(initialLoads + 1)

    await click('[data-test="account-auto-refresh-toggle"] svg')
    await click('[data-test="account-auto-refresh-enable"]')
    expect(JSON.parse(localStorage.getItem('account-auto-refresh')!)).toMatchObject({ enabled: true })
    // The document click listener must preserve an interaction inside the dropdown.
    expect(body().find('[data-test="account-auto-refresh-enable"]').exists()).toBe(true)
    await click('[data-test="account-auto-refresh-enable"]')
    expect(JSON.parse(localStorage.getItem('account-auto-refresh')!)).toMatchObject({ enabled: false })

    await click('[data-test="account-column-settings-toggle"] svg')
    expect(body().find('[data-test="account-auto-refresh-enable"]').exists()).toBe(false)
    const column = body().get('[data-test="account-column-settings-menu"] button')
    const selector = `[data-test="${column.attributes('data-test')}"]`
    const checked = column.find('svg').exists()
    await click(selector)
    expect(body().get(selector).find('svg').exists()).toBe(!checked)
    const columnKey = column.attributes('data-test').replace('account-column-toggle-', '')
    expect(JSON.parse(localStorage.getItem('account-hidden-columns')!).includes(columnKey)).toBe(checked)
    expect(body().find('[data-test="account-column-settings-menu"]').exists()).toBe(true)
    document.body.click()
    await flushPromises()
    expect(body().find('[data-test="account-column-settings-menu"]').exists()).toBe(false)
  })

  it('opens import, export and filtered batch dialogs and cancels without mutations', async () => {
    await mountPage()
    post.mockClear()
    await click('[data-test="account-data-import-action"] svg')
    expect(body().get('[role="dialog"][aria-modal="true"]').find('input[type="file"]').exists()).toBe(true)
    await click('[aria-label="Close modal"]')
    await click('[data-test="account-data-export-action"] svg')
    expect(body().get('[role="dialog"][aria-modal="true"]').text()).toContain('admin.accounts.dataExportConfirmMessage')
    await clickText('common.cancel')
    expect(body().find('[role="dialog"][aria-modal="true"]').exists()).toBe(false)

    await click('[data-test="bulk-operations-menu"] svg')
    expect(body().get('[data-test="account-bulk-operations-menu"]').findAll('button')).toHaveLength(7)
    await click('[data-test="delete-filtered"] svg')
    expect(body().find('[data-test="account-bulk-operations-menu"]').exists()).toBe(false)
    expect(body().find('[role="dialog"][aria-modal="true"]').exists()).toBe(true)
    await clickText('common.cancel')
    expect(body().find('[role="dialog"][aria-modal="true"]').exists()).toBe(false)
    expect(post).toHaveBeenCalledWith('/admin/accounts/batch-delete/preview', { filters: {} })
    expect(post).toHaveBeenCalledTimes(1)
  })

  it('keeps teleported tools clickable and closes menus on outside clicks', async () => {
    await mountPage()
    await click('[data-test="account-tools-toggle"] svg')
    const menu = body().get('[data-test="account-tools-menu"]')
    expect(menu.element.parentElement).toBe(document.body)
    expect(body().get('[data-test="account-tools-toggle"]').attributes('aria-expanded')).toBe('true')
    await click('[data-test="account-tools-menu"] button svg')
    expect(body().find('[data-test="account-tools-menu"]').exists()).toBe(false)
    expect(body().get('[role="dialog"][aria-modal="true"] .modal-title').text()).toBe('admin.accounts.syncFromCrsTitle')
    await click('[aria-label="Close modal"]')
    await click('[data-test="account-tools-toggle"]')
    document.body.click()
    await flushPromises()
    expect(body().find('[data-test="account-tools-menu"]').exists()).toBe(false)
    expect(body().get('[data-test="account-tools-toggle"]').attributes('aria-expanded')).toBe('false')
  })
})
