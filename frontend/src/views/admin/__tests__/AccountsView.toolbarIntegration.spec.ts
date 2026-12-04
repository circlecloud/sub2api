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
import AccountBulkReauthAuthorizationModal from '@/components/admin/account/AccountBulkReauthAuthorizationModal.vue'
import ReAuthAccountModal from '@/components/admin/account/ReAuthAccountModal.vue'
import OpenAISiwcAuthorizationPanel from '@/components/account/OpenAISiwcAuthorizationPanel.vue'
import OpenAILoginFlowLogModal from '@/components/admin/account/OpenAILoginFlowLogModal.vue'
import type { Account } from '@/types'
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

async function openInlineCreateBatch(page: ReturnType<typeof mount>, settings = createSettings) {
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
  await body().get('input[type="radio"][value="password_totp"]').setValue()
  await flushPromises()
  expect(body().get('[data-testid="openai-password-mode-single"]').attributes('aria-selected')).toBe('true')
  await click('[data-testid="openai-password-mode-batch"]')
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

const savedSIWC = (id = 42) => ({
  ...account, id, name: `Saved SIWC ${id}`, platform: 'openai', type: 'oauth',
  credentials: { oauth_flow: 'siwc', client_id: `fixture-client-${id}`, siwc_authorization_status: 'pending' },
  openai_siwc_eligibility: { version: 1, eligible: false }
}) as unknown as Account
const pageState = (page: ReturnType<typeof mount>) => (page.vm as any).$.setupState
async function startSavedSIWC(page: ReturnType<typeof mount>, target = savedSIWC()) {
  await pageState(page).handleReAuth(target)
  await flushPromises()
  const reauth = page.getComponent(ReAuthAccountModal)
  expect(reauth.props('managedSIWC')).toBe(true)
  const panel = reauth.getComponent(OpenAISiwcAuthorizationPanel)
  expect(panel.props('managed')).toBe(true)
  await body().get('[data-testid="siwc-email"]').setValue('saved@example.invalid')
  await click('[data-testid="siwc-login-start"]')
  expect(reauth.props('show')).toBe(false)
  return page.findAllComponents(OpenAILoginFlowLogModal).find(modal => modal.props('managed'))!
}

describe('AccountsView hosted SIWC authorization', () => {
  it('retains one stream and unsent challenge across collapse, updates the original account while another dialog is open', async () => {
    listedAccount = savedSIWC()
    let finish!: (value: unknown) => void
    runLoginStream.mockImplementationOnce(() => new Promise(resolve => { finish = resolve }))
    const page = await mountPage()
    const modal = await startSavedSIWC(page)
    const stream = runLoginStream.mock.calls[0][0] as RunOpenAILoginFlowStreamOptions
    stream.onOTPRequired?.('hosted-session', { session_id: 'hosted-session', challenge_id: 'hosted-challenge' })
    stream.onEvent?.({ type: 'request', method: 'GET', url: 'https://fixture.invalid/hosted', message: 'hosted log' })
    await flushPromises()
    const otp = body().get('input[autocomplete="one-time-code"]')
    await otp.setValue('123456')
    await click('[data-testid="openai-login-collapse"]')
    expect(modal.props('show')).toBe(false)
    expect(stream.signal?.aborted).toBe(false)
    expect(body().get('input[autocomplete="one-time-code"]').element).toBe(otp.element)
    expect(body().get('[data-testid="siwc-view-progress"]').exists()).toBe(true)
    await click('[data-testid="siwc-view-progress"]')
    expect((body().get('input[autocomplete="one-time-code"]').element as HTMLInputElement).value).toBe('123456')
    expect(runLoginStream).toHaveBeenCalledTimes(1)
    await click('[data-testid="openai-login-collapse"]')
    await pageState(page).handleReAuth(savedSIWC(43))
    await flushPromises()
    const other = page.getComponent(ReAuthAccountModal)
    expect(other.props('account')).toMatchObject({ id: 43 })
    expect(other.getComponent(OpenAISiwcAuthorizationPanel).get('fieldset').attributes()).toHaveProperty('disabled')
    expect(body().get('[data-testid="siwc-login-start"]').attributes()).toHaveProperty('disabled')
    other.vm.$emit('start-siwc-login', { account: savedSIWC(43), payload: { account_id: 43, oauth_flow: 'siwc' } })
    await flushPromises()
    expect(runLoginStream).toHaveBeenCalledTimes(1)
    const result = { ...savedSIWC(), credentials: { ...savedSIWC().credentials, siwc_authorization_status: 'authorized' }, openai_siwc_eligibility: { version: 1, eligible: true } }
    finish({ account: result })
    await flushPromises()
    expect(pageState(page).accounts.find((item: Account) => item.id === 42)).toMatchObject(result)
    expect(other.props('show')).toBe(true)
    expect(other.props('account')).toMatchObject({ id: 43 })
    expect(modal.props('payload')).toBeNull()
    expect(pageState(page).siwcLogin).toMatchObject({ active: true, running: false, visible: false })
    await pageState(page).handleReAuth(savedSIWC())
    await flushPromises()
    expect(modal.props('show')).toBe(true)
    expect(runLoginStream).toHaveBeenCalledTimes(1)
  })

  it('cancels once, clears secrets, retries with a new payload and ignores the previous generation', async () => {
    listedAccount = savedSIWC()
    let finishOld!: (value: unknown) => void
    runLoginStream.mockImplementationOnce(() => new Promise(resolve => { finishOld = resolve }))
    const page = await mountPage()
    const oldModal = await startSavedSIWC(page)
    const oldKey = oldModal.props('runKey')
    const oldStream = runLoginStream.mock.calls[0][0] as RunOpenAILoginFlowStreamOptions
    oldStream.onOTPRequired?.('cancel-hosted', { session_id: 'cancel-hosted', challenge_id: 'cancel-fixture' })
    await flushPromises()
    await click('[data-testid="openai-login-cancel-task"]')
    expect(oldStream.signal?.aborted).toBe(true)
    expect(oldModal.props('payload')).toBeNull()
    await click('[data-testid="openai-login-flow-start"]')
    expect(page.getComponent(ReAuthAccountModal).props('show')).toBe(true)
    expect(runLoginStream).toHaveBeenCalledTimes(1)
    await body().get('[data-testid="siwc-email"]').setValue('retry@example.invalid')
    await click('[data-testid="siwc-login-start"]')
    expect(runLoginStream).toHaveBeenCalledTimes(2)
    expect(runLoginStream.mock.calls[1][0].payload).toMatchObject({ email: 'retry@example.invalid', account_id: 42 })
    expect(pageState(page).siwcLogin.runKey).not.toBe(oldKey)
    finishOld({ account: { ...savedSIWC(), name: 'late result' } })
    oldStream.onEvent?.({ type: 'request', method: 'POST', url: 'https://fixture.invalid/late' })
    await flushPromises()
    expect(pageState(page).accounts[0].name).toBe('Saved SIWC 42')
    expect(post.mock.calls.filter(([url]) => url === '/admin/openai/login/sessions/cancel-hosted/cancel')).toHaveLength(1)
  })

  it.each(['wrong-id', 'wrong-type', 'wrong-client', 'ineligible'] as const)('validates %s results without showing authorization success', async kind => {
    listedAccount = savedSIWC()
    let finish!: (value: unknown) => void
    runLoginStream.mockImplementationOnce(() => new Promise(resolve => { finish = resolve }))
    const page = await mountPage()
    const modal = await startSavedSIWC(page)
    finish({ account: { ...savedSIWC(),
      id: kind === 'wrong-id' ? 99 : 42, type: kind === 'wrong-type' ? 'web' : 'oauth',
      credentials: { ...savedSIWC().credentials, client_id: kind === 'wrong-client' ? 'foreign-client' : 'fixture-client-42', siwc_authorization_status: 'authorized' },
      openai_siwc_eligibility: { version: 1, eligible: kind !== 'ineligible' }
    } })
    await flushPromises()
    expect(body().text()).toContain('admin.accounts.openaiLogin.flowLog.failed')
    expect(modal.props('payload')).toBeNull()
    expect(pageState(page).accounts[0].credentials.siwc_authorization_status).toBe(kind === 'ineligible' ? 'authorized' : 'pending')
  })

  it('aborts and cancels the hosted session when the target is deleted', async () => {
    listedAccount = savedSIWC()
    const page = await mountPage()
    await startSavedSIWC(page)
    const stream = runLoginStream.mock.calls[0][0] as RunOpenAILoginFlowStreamOptions
    stream.onOTPRequired?.('delete-hosted', { session_id: 'delete-hosted', challenge_id: 'delete-fixture' })
    await flushPromises()
    pageState(page).handleDelete(savedSIWC())
    await pageState(page).confirmDelete()
    await flushPromises()
    expect(stream.signal?.aborted).toBe(true)
    expect(pageState(page).siwcLogin.active).toBe(false)
    expect(post).toHaveBeenCalledWith('/admin/openai/login/sessions/delete-hosted/cancel', {})
  })

  it('keeps a failed bulk deletion target running and clears it only after its confirmed success', async () => {
    vi.spyOn(window, 'confirm').mockReturnValue(true)
    listedAccount = savedSIWC()
    const page = await mountPage()
    await startSavedSIWC(page)
    const stream = runLoginStream.mock.calls[0][0] as RunOpenAILoginFlowStreamOptions
    const fallbackPost = post.getMockImplementation()!
    let failedIds = [42]
    post.mockImplementation((url: string, ...args: unknown[]) => url === '/admin/accounts/batch-delete'
      ? Promise.resolve({ data: { success: 1, failed: 1, failed_ids: failedIds } })
      : fallbackPost(url, ...args))
    pageState(page).setSelectedIds([42, 43])
    await pageState(page).handleBulkDelete()
    await flushPromises()
    expect(stream.signal?.aborted).toBe(false)
    expect(pageState(page).siwcLogin.active).toBe(true)
    failedIds = [43]
    pageState(page).setSelectedIds([42, 43])
    await pageState(page).handleBulkDelete()
    await flushPromises()
    expect(stream.signal?.aborted).toBe(true)
    expect(pageState(page).siwcLogin.active).toBe(false)
  })

  it('checks the original account after filtered deletion even when the current page no longer contains it', async () => {
    listedAccount = savedSIWC()
    const page = await mountPage()
    await startSavedSIWC(page)
    const stream = runLoginStream.mock.calls[0][0] as RunOpenAILoginFlowStreamOptions
    const fallbackPost = post.getMockImplementation()!
    const fallbackGet = get.getMockImplementation()!
    let deleted = false
    post.mockImplementation((url: string, ...args: unknown[]) => url === '/admin/accounts/batch-delete'
      ? Promise.resolve({ data: { deleted_count: 1 } }) : fallbackPost(url, ...args))
    get.mockImplementation((url: string, ...args: unknown[]) => url === '/admin/accounts/42'
      ? deleted ? Promise.reject({ status: 404 }) : Promise.resolve({ data: savedSIWC() })
      : fallbackGet(url, ...args))
    listedAccount = { ...account, id: 43 }
    await pageState(page).openBulkDeleteFiltered()
    await pageState(page).confirmBulkDeleteFiltered()
    await flushPromises()
    expect(get).toHaveBeenCalledWith('/admin/accounts/42')
    expect(stream.signal?.aborted).toBe(false)
    expect(pageState(page).accounts.map((item: Account) => item.id)).toEqual([43])
    deleted = true
    await pageState(page).openBulkDeleteFiltered()
    await pageState(page).confirmBulkDeleteFiltered()
    await flushPromises()
    expect(stream.signal?.aborted).toBe(true)
    expect(pageState(page).siwcLogin.active).toBe(false)
  })

  it('keeps draft authorization local and aborts, cancels and reclaims it when creation closes', async () => {
    const fallbackPost = post.getMockImplementation()!
    post.mockImplementation((url: string, ...args: unknown[]) => url === '/admin/accounts'
      ? Promise.resolve({ data: { ...savedSIWC(91), credentials: { oauth_flow: 'siwc' } } })
      : fallbackPost(url, ...args))
    const page = await mountPage()
    await clickText('admin.accounts.createAccount')
    await body().get('[data-tour="account-form-platform"]').findAll('button').find(button => button.text() === 'OpenAI')!.trigger('click')
    await flushPromises()
    await click('[data-testid="openai-siwc-type-option"]')
    await body().get('[data-tour="account-form-name"]').setValue('Fixture draft')
    await body().get('form#create-account-form').trigger('submit')
    await flushPromises()
    const create = page.getComponent(CreateAccountModal)
    const panel = create.getComponent(OpenAISiwcAuthorizationPanel)
    expect(panel.props()).toMatchObject({ isNew: true, managed: false })
    await body().get('[data-testid="siwc-email"]').setValue('draft@example.invalid')
    await click('[data-testid="siwc-login-start"]')
    const stream = runLoginStream.mock.calls[0][0] as RunOpenAILoginFlowStreamOptions
    stream.onOTPRequired?.('draft-session', { session_id: 'draft-session', challenge_id: 'draft-fixture' })
    await flushPromises()
    create.vm.$emit('close')
    await flushPromises()
    expect(stream.signal?.aborted).toBe(true)
    expect(post).toHaveBeenCalledWith('/admin/openai/login/sessions/draft-session/cancel', {})
    expect(post).toHaveBeenCalledWith('/admin/openai/accounts/91/cancel-siwc-draft', { siwc_draft_token: expect.any(String) })
    expect(pageState(page).siwcLogin.active).toBe(false)
  })

  it('cleans up the connection and session on page unmount', async () => {
    listedAccount = savedSIWC()
    const page = await mountPage()
    await startSavedSIWC(page)
    const stream = runLoginStream.mock.calls[0][0] as RunOpenAILoginFlowStreamOptions
    stream.onOTPRequired?.('unmount-hosted', { session_id: 'unmount-hosted', challenge_id: 'unmount-fixture' })
    await flushPromises()
    page.unmount()
    wrapper = undefined
    expect(stream.signal?.aborted).toBe(true)
    expect(post).toHaveBeenCalledWith('/admin/openai/login/sessions/unmount-hosted/cancel', {})
  })
})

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

  it('applies the Web Excel reauthorization result while the account list reloads', async () => {
    const original = { ...account, platform: 'openai', type: 'web', status: 'error', schedulable: false,
      error_message: 'Token revoked (401): synthetic old credential',
      credentials: { email: 'one@example.invalid', client_id: OPENAI_WEB_EXCEL_CLIENT_ID } }
    listedAccount = original
    const updated = { ...original, upstream_protocol: 'default', status: 'active', schedulable: true, error_message: '' }
    let completeAuthorization!: (result: { account: typeof updated }) => void
    runLoginStream.mockImplementationOnce(() => new Promise(resolve => { completeAuthorization = resolve }))
    const page = await mountPage()
    await body().get('tbody input[type="checkbox"]').setValue(true)
    await click('[data-test="selected-bulk-operations-menu"]')
    await click('[data-test="bulk-reauth-selected"]')
    await body().get('[data-test="bulk-reauth-login-method"]').setValue('password_totp')
    await click('[data-test="bulk-reauth-start"]')
    expect(runLoginStream).toHaveBeenCalledWith(expect.objectContaining({ path: '/admin/openai/login/accounts/42/reauthorize/stream' }))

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
    } finally {
      finishReload()
      await flushPromises()
    }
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
