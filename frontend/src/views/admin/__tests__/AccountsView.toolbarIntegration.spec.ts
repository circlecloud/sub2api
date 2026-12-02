import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { DOMWrapper, flushPromises, mount } from '@vue/test-utils'
import { createPinia } from 'pinia'
import { createI18n } from 'vue-i18n'
import { useAppStore } from '@/stores/app'
import enAccounts from '@/i18n/locales/en/admin/accounts'
import AccountsView from '../AccountsView.vue'
import AccountTableActions from '@/components/admin/account/AccountTableActions.vue'
import AccountTableFilters from '@/components/admin/account/AccountTableFilters.vue'
import CreateAccountModal from '@/components/account/CreateAccountModal.vue'
import AccountBulkReauthOptionsModal from '@/components/admin/account/AccountBulkReauthOptionsModal.vue'
import AccountBulkOperationDetailsModal from '@/components/admin/account/AccountBulkOperationDetailsModal.vue'
import AccountBulkOperationProgressList from '@/components/admin/account/AccountBulkOperationProgressList.vue'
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
  API_BASE_URL: '/api/v1',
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

const {
  parentAuthorizationRequired, parentIdentityMismatch, parentVerificationUnavailable, parentChanged
} = enAccounts.accounts.siwc

async function mountPage() {
  wrapper = mount(AccountsView, {
    attachTo: document.body,
    global: {
      plugins: [createPinia(), createI18n({
        legacy: false, locale: 'en', missingWarn: false, fallbackWarn: false,
        messages: { en: { admin: { accounts: { siwc: {
          parentAuthorizationRequired, parentIdentityMismatch, parentVerificationUnavailable, parentChanged
        } } } } }
      })],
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

const siwcParent = { ...account, id: 17, name: 'Codex parent', platform: 'openai', type: 'oauth' }
const siwcParentDetailPath = `/admin/accounts/${siwcParent.id}`
const prepareSiwcParentConfig = { params: { prepare_siwc_parent: 1 } }
const savedParentLogin = { email: 'parent@example.invalid', has_password: true, has_totp_secret: false }
function mockSIWCParentWorkspace(email = savedParentLogin.email) {
  const fallbackGet = get.getMockImplementation()!
  get.mockImplementation((url: string, ...args: unknown[]) => url === siwcParentDetailPath
    ? Promise.resolve({ data: {
      ...siwcParent,
      credentials: { chatgpt_account_id: 'parent-workspace' },
      siwc_parent_login: { ...savedParentLogin, email }
    } })
    : fallbackGet(url, ...args))
}
const savedSIWC = (id = 42) => ({
  ...account, id, name: `Saved SIWC ${id}`, platform: 'openai', type: 'oauth',
  parent_account_id: siwcParent.id, upstream_protocol: 'siwc', quota_dimension: 'global',
  credentials: { oauth_flow: 'siwc', client_id: `fixture-client-${id}`, siwc_authorization_status: 'pending' },
  openai_siwc_eligibility: { version: 1, eligible: false }
}) as unknown as Account
const pageState = (page: ReturnType<typeof mount>) => (page.vm as any).$.setupState
async function startSavedSIWC(page: ReturnType<typeof mount>) {
  await clickText('common.more')
  expect(body().find('[data-testid="siwc-shadow-action"]').exists()).toBe(false)
  await clickText('admin.accounts.reAuthorize')
  const reauth = page.getComponent(ReAuthAccountModal)
  expect(reauth.props('account')).toMatchObject({ id: listedAccount.id, parent_account_id: siwcParent.id })
  expect(reauth.props('managedSIWC')).toBe(true)
  const panel = reauth.getComponent(OpenAISiwcAuthorizationPanel)
  expect(panel.props('managed')).toBe(true)
  await body().get('[data-testid="siwc-email"]').setValue('saved@example.invalid')
  await click('[data-testid="siwc-login-start"]')
  expect(runLoginStream).toHaveBeenCalledWith(expect.objectContaining({
    path: `/admin/openai/login/accounts/${listedAccount.id}/reauthorize-oauth/stream`,
    payload: { oauth_flow: 'siwc', account_id: listedAccount.id, email: 'saved@example.invalid' }
  }))
  expect(reauth.props('show')).toBe(false)
  return page.findAllComponents(OpenAILoginFlowLogModal).find(modal => modal.props('managed'))!
}

async function openNewSIWC(page: ReturnType<typeof mount>) {
  expect(get).not.toHaveBeenCalledWith(siwcParentDetailPath, prepareSiwcParentConfig)
  await clickText('common.more')
  expect(body().get('[data-testid="siwc-shadow-action"]').text()).toBe('admin.accounts.siwc.createShadow')
  expect(get).not.toHaveBeenCalledWith(siwcParentDetailPath, prepareSiwcParentConfig)
  await click('[data-testid="siwc-shadow-action"]')
  expect(get.mock.calls.filter(([url]) => url === siwcParentDetailPath)).toEqual([[siwcParentDetailPath, prepareSiwcParentConfig]])
  return page.getComponent(OpenAISiwcAuthorizationPanel)
}

describe('AccountsView hosted SIWC authorization', () => {
  it('uses the saved parent workspace during hosted SIWC reauthorization', async () => {
    listedAccount = savedSIWC()
    mockSIWCParentWorkspace('saved@example.invalid')
    const page = await mountPage()
    await startSavedSIWC(page)

    const stream = runLoginStream.mock.calls[0][0] as RunOpenAILoginFlowStreamOptions
    await stream.onWorkspaceRequired?.('workspace-session', [{ id: 'parent-workspace' }], {
      session_id: 'workspace-session', challenge_id: 'workspace-challenge'
    })

    expect(post).toHaveBeenCalledWith('/admin/openai/login/sessions/workspace-session/select-workspace', {
      workspace_id: 'parent-workspace', challenge_id: 'workspace-challenge'
    }, { signal: stream.signal })
  })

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

  it.each([
    { name: 'saved password and seed', method: 'password_totp', hasPassword: true, hasSeed: true },
    { name: 'saved password and manual TOTP', method: 'password_totp', hasPassword: true, hasSeed: false },
    { name: 'saved password and entered seed', method: 'password_totp', hasPassword: true, hasSeed: false, enteredSeed: 'GEZDGNBVGY3TQOJQ' },
    { name: 'entered password and manual TOTP', method: 'password_totp', hasPassword: false, hasSeed: false },
    { name: 'email OTP switched from saved password', method: 'email_otp', hasPassword: true, hasSeed: true },
    { name: 'default email OTP on a legacy Web parent', method: 'email_otp', hasPassword: false, hasSeed: false, parentType: 'web' }
  ])('creates a first SIWC account with $name', async ({ method, hasPassword, hasSeed, enteredSeed, parentType = 'oauth' }) => {
    const parentEmail = savedParentLogin.email
    const parentLogin = { email: parentEmail, has_password: hasPassword, has_totp_secret: hasSeed }
    listedAccount = { ...siwcParent, type: parentType }
    const fallbackGet = get.getMockImplementation()!
    get.mockImplementation((url: string, ...args: unknown[]) => url === siwcParentDetailPath
      ? Promise.resolve({ data: {
        ...listedAccount, siwc_parent_login: parentLogin,
        credentials: { authorized_email: 'raw@example.invalid', email: 'raw@example.invalid' },
        credentials_status: { has_password: true, has_totp_secret: true, has_refresh_token: true }
      } })
      : fallbackGet(url, ...args))
    const result = savedSIWC(91)
    result.credentials!.siwc_authorization_status = 'authorized'
    result.openai_siwc_eligibility!.eligible = true
    runLoginStream.mockResolvedValueOnce({ account: result })
    const page = await mountPage()
    const panel = await openNewSIWC(page)
    const options = panel.props('createShadow')
    expect(options).toEqual({ parent_account_id: siwcParent.id })
    expect(panel.props('account')).toBeUndefined()
    expect(panel.props('parentLogin')).toEqual(parentLogin)
    expect((body().get('input[value="password_totp"]').element as HTMLInputElement).checked).toBe(hasPassword)
    const loginOptions: Record<string, unknown> = { login_method: method }
    if (method === 'password_totp') {
      await body().get('input[value="password_totp"]').setValue(true)
      expect((body().get('[data-testid="openai-password-email"]').element as HTMLInputElement).value).toBe(parentEmail)
      const password = body().get<HTMLInputElement>('[data-testid="openai-password-input"]')
      expect(password.element.value).toBe('')
      const totpMode = hasSeed ? 'auto' : 'manual'
      expect(body().get<HTMLSelectElement>('[data-testid="openai-totp-mode"]').element.value).toBe(totpMode)
      expect(body().find('[data-testid="openai-totp-secret"]').exists()).toBe(hasSeed)
      if (hasSeed) expect(body().get<HTMLInputElement>('[data-testid="openai-totp-secret"]').element.value).toBe('')
      loginOptions.totp_mode = totpMode
      if (enteredSeed) {
        await body().get('[data-testid="openai-totp-mode"]').setValue('auto')
        await body().get('[data-testid="openai-totp-secret"]').setValue(enteredSeed)
        loginOptions.totp_mode = 'auto'
        loginOptions.totp_secret = enteredSeed
      }
      if (!hasPassword) {
        expect(body().get('[data-testid="siwc-login-start"]').attributes()).toHaveProperty('disabled')
        await password.setValue('fixture-password')
        loginOptions.password = { password: 'fixture-password' }
      }
    } else {
      await body().get('input[value="email_otp_oauth"]').setValue(true)
      expect((body().get('[data-testid="siwc-email"]').element as HTMLInputElement).value).toBe(parentEmail)
    }
    expect(body().get('[data-testid="siwc-login-start"]').attributes()).not.toHaveProperty('disabled')
    await click('[data-testid="siwc-login-start"]')
    expect(runLoginStream).toHaveBeenCalledOnce()
    const stream = runLoginStream.mock.calls[0][0] as RunOpenAILoginFlowStreamOptions
    expect(stream.path).toBe('/admin/openai/login/create-oauth/stream')
    expect(stream.payload).toEqual({ oauth_flow: 'siwc', create_shadow: options, email: parentEmail, ...loginOptions })
    expect(panel.emitted('created')).toHaveLength(1)
    expect(pageState(page).siwcShadowTarget).toBeNull()
    expect(post.mock.calls.some(([url]) => url === '/admin/accounts')).toBe(false)
  })

  it('continues first-time SIWC credentials, manual TOTP and automatic workspace selection through the real stream parser', async () => {
    const parentEmail = savedParentLogin.email
    listedAccount = { ...siwcParent }
    mockSIWCParentWorkspace()
    const actualStream = await vi.importActual<typeof import('@/composables/useOpenAILoginFlowStream')>('@/composables/useOpenAILoginFlowStream')
    runLoginStream.mockImplementationOnce(actualStream.runOpenAILoginFlowStream)
    let response!: ReadableStreamDefaultController<Uint8Array>
    const fetchStream = vi.spyOn(globalThis, 'fetch').mockResolvedValueOnce(new Response(new ReadableStream<Uint8Array>({
      start(controller) { response = controller }
    })))
    const send = (event: string, data: Record<string, unknown>) => {
      response.enqueue(new TextEncoder().encode(`event: ${event}\ndata: ${JSON.stringify(data)}\n\n`))
    }
    send('log', {
      type: 'phase', phase: 'credentials_required', session_id: 'fixture-credentials', challenge_id: 'challenge-password', required_fields: ['password']
    })

    const page = await mountPage()
    const panel = await openNewSIWC(page)
    await click('[data-testid="siwc-login-start"]')
    expect(fetchStream).toHaveBeenCalledWith('/api/v1/admin/openai/login/create-oauth/stream', expect.objectContaining({ method: 'POST' }))
    expect(JSON.parse(fetchStream.mock.calls[0][1]!.body as string)).toEqual({
      oauth_flow: 'siwc', create_shadow: { parent_account_id: siwcParent.id }, login_method: 'password_totp', email: parentEmail, totp_mode: 'manual'
    })
    const challenge = body().get('[data-testid="openai-credentials-required"]')
    expect(challenge.get<HTMLInputElement>('[data-testid="openai-password-email"]').element.value).toBe(parentEmail)
    const password = challenge.get<HTMLInputElement>('[data-testid="openai-password-input"]')
    expect(password.attributes('placeholder')).toBe('')
    expect(challenge.get('button').attributes()).toHaveProperty('disabled')
    await password.setValue('fixture-fallback-password')
    await challenge.get('button').trigger('click')
    await flushPromises()
    expect(post).toHaveBeenCalledWith('/admin/openai/login/sessions/fixture-credentials/submit-credentials', {
      email: parentEmail, password: { password: 'fixture-fallback-password' }, totp_mode: 'manual', challenge_id: 'challenge-password'
    }, { signal: expect.any(AbortSignal) })

    send('log', { type: 'phase', phase: 'totp_required', session_id: 'fixture-totp', challenge_id: 'challenge-totp', verification_type: 'totp' })
    await flushPromises()
    expect(body().find('[data-testid="openai-credentials-required"]').exists()).toBe(false)
    await body().get('input[autocomplete="one-time-code"]').setValue('123456')
    await click('[data-testid="openai-login-otp-submit"]')
    expect(post).toHaveBeenCalledWith('/admin/openai/login/sessions/fixture-totp/submit-otp', {
      code: '123456', challenge_id: 'challenge-totp', verification_type: 'totp'
    }, { signal: expect.any(AbortSignal) })

    send('log', {
      type: 'phase', phase: 'workspace_required', session_id: 'fixture-workspace', challenge_id: 'challenge-workspace',
      workspaces: [{ id: 'parent-workspace' }]
    })
    await flushPromises()
    expect(post).toHaveBeenCalledWith('/admin/openai/login/sessions/fixture-workspace/select-workspace', {
      workspace_id: 'parent-workspace', challenge_id: 'challenge-workspace'
    }, { signal: expect.any(AbortSignal) })

    const result = savedSIWC(91)
    result.credentials!.siwc_authorization_status = 'authorized'
    result.openai_siwc_eligibility!.eligible = true
    send('result', { type: 'result', account: result })
    send('done', { type: 'done' })
    response.close()
    await flushPromises()
    expect(panel.emitted('created')).toHaveLength(1)
    expect(pageState(page).siwcShadowTarget).toBeNull()
  })

  it.each([
    {},
    { credentials: { authorized_email: 'unverified@example.invalid', email: 'unverified@example.invalid' }, credentials_status: { has_password: true, has_totp_secret: true } }
  ])('requires a verified SIWC parent login projection even if raw credentials are present: %j', async detail => {
    listedAccount = siwcParent
    const fallbackGet = get.getMockImplementation()!
    get.mockImplementation((url: string, ...args: unknown[]) => url === `/admin/accounts/${siwcParent.id}`
      ? Promise.resolve({ data: { ...siwcParent, ...detail } })
      : fallbackGet(url, ...args))
    const page = await mountPage()
    await clickText('common.more')
    await click('[data-testid="siwc-shadow-action"]')
    expect(useAppStore().toasts).toContainEqual(expect.objectContaining({ type: 'error', message: parentAuthorizationRequired }))
    expect(page.findComponent(OpenAISiwcAuthorizationPanel).exists()).toBe(false)
    expect(runLoginStream).not.toHaveBeenCalled()
  })

  it.each([
    [{ status: 400, reason: 'SIWC_SHADOW_PARENT_IDENTITY_REQUIRED' }, 'The current credentials could not verify the parent account email. Try refreshing the parent account credentials first.'],
    [{ status: 400, reason: 'SIWC_SHADOW_PARENT_IDENTITY_MISMATCH' }, 'The parent account identity does not match. Check the account.'],
    [{ status: 503, reason: 'OPENAI_SIWC_PARENT_VERIFICATION_UNAVAILABLE' }, 'Parent account verification is temporarily unavailable. Try again later.'],
    [{ status: 409, reason: 'OPENAI_SIWC_PARENT_CHANGED' }, 'The parent account changed. Refresh the account list and try again.'],
    [{ status: 0, code: 'ERR_NETWORK' }, 'Parent account verification is temporarily unavailable. Try again later.'],
    [{ status: 403, reason: 'FORBIDDEN', message: 'Account access denied' }, 'Account access denied']
  ] as const)('shows the preparation failure without opening the SIWC panel: %j', async (failure, message) => {
    listedAccount = siwcParent
    const fallbackGet = get.getMockImplementation()!
    get.mockImplementation((url: string, ...args: unknown[]) => url === siwcParentDetailPath
      ? Promise.reject({ message: 'Verification failed', ...failure })
      : fallbackGet(url, ...args))
    const page = await mountPage()
    await clickText('common.more')
    await click('[data-testid="siwc-shadow-action"]')

    expect(get).toHaveBeenCalledWith(siwcParentDetailPath, prepareSiwcParentConfig)
    expect(useAppStore().toasts).toContainEqual(expect.objectContaining({ type: 'error', message }))
    expect(page.findComponent(OpenAISiwcAuthorizationPanel).exists()).toBe(false)
    expect(runLoginStream).not.toHaveBeenCalled()
  })

  it('keeps the newest SIWC parent selection when an earlier detail request finishes late', async () => {
    listedAccount = siwcParent
    const fallbackGet = get.getMockImplementation()!
    let finishEarlier!: (value: unknown) => void
    const second = { ...siwcParent, id: 18, siwc_parent_login: { email: 'second@example.invalid', has_password: false, has_totp_secret: false } }
    get.mockImplementation((url: string, ...args: unknown[]) => {
      if (url === `/admin/accounts/${siwcParent.id}`) return new Promise(resolve => { finishEarlier = resolve })
      if (url === `/admin/accounts/${second.id}`) return Promise.resolve({ data: second })
      return fallbackGet(url, ...args)
    })
    const page = await mountPage()
    await clickText('common.more')
    await click('[data-testid="siwc-shadow-action"]')
    expect(page.findComponent(OpenAISiwcAuthorizationPanel).exists()).toBe(false)
    await pageState(page).handleCreateSIWCShadow(second)
    await flushPromises()
    finishEarlier({ data: { ...siwcParent, siwc_parent_login: savedParentLogin } })
    await flushPromises()
    expect(page.getComponent(OpenAISiwcAuthorizationPanel).props('createShadow')).toEqual({ parent_account_id: second.id })
    expect((body().get('[data-testid="siwc-email"]').element as HTMLInputElement).value).toBe('second@example.invalid')
  })

  it.each(['list', 'detail'])('hides SIWC creation when the existing child is discovered in parent %s', async source => {
    const child = savedSIWC(91)
    const parent = { ...siwcParent, siwc_shadow_id: child.id }
    listedAccount = source === 'list' ? parent : siwcParent
    const fallbackGet = get.getMockImplementation()!
    get.mockImplementation((url: string, ...args: unknown[]) => url === siwcParentDetailPath
      ? Promise.resolve({ data: parent })
      : fallbackGet(url, ...args))
    const page = await mountPage()
    await clickText('common.more')
    if (source === 'detail') {
      await click('[data-testid="siwc-shadow-action"]')
      await clickText('common.more')
    } else {
      await pageState(page).handleCreateSIWCShadow(parent)
    }
    expect(body().find('[data-testid="siwc-shadow-action"]').exists()).toBe(false)
    expect(get.mock.calls.filter(([url]) => url === siwcParentDetailPath)).toEqual(
      source === 'list' ? [] : [[siwcParentDetailPath, prepareSiwcParentConfig]]
    )
    expect(get).not.toHaveBeenCalledWith(`/admin/accounts/${child.id}`)
    expect(page.getComponent(ReAuthAccountModal).props('show')).toBe(false)
    expect(pageState(page).siwcShadowTarget).toBeNull()
    expect(runLoginStream).not.toHaveBeenCalled()
  })

  it.each(['parent', 'child'])('keeps SIWC authorization unavailable on a restricted %s', async target => {
    const restricted = { ...(target === 'parent' ? siwcParent : savedSIWC()), siwc_authorization_manageable: false }
    listedAccount = restricted
    const page = await mountPage()
    await clickText('common.more')
    expect(body().find('[data-testid="siwc-shadow-action"]').exists()).toBe(false)

    if (target === 'parent') await pageState(page).handleCreateSIWCShadow(restricted)
    else {
      expect(body().get('.action-menu-content').text()).not.toContain('admin.accounts.reAuthorize')
      await pageState(page).handleReAuth(restricted)
    }
    await flushPromises()
    expect(get).not.toHaveBeenCalledWith(siwcParentDetailPath, prepareSiwcParentConfig)
    expect(page.getComponent(ReAuthAccountModal).props('show')).toBe(false)
    expect(pageState(page).siwcShadowTarget).toBeNull()
    expect(runLoginStream).not.toHaveBeenCalled()
  })

  it.each(['close', 'cancel', 'disconnect'])('isolates a first SIWC stream after %s', async action => {
    let rejectRun!: (error: Error) => void
    if (action === 'disconnect') runLoginStream.mockImplementationOnce(() => new Promise((_, reject) => { rejectRun = reject }))
    listedAccount = siwcParent
    const fallbackGet = get.getMockImplementation()!
    get.mockImplementation((url: string, ...args: unknown[]) => url === `/admin/accounts/${siwcParent.id}`
      ? Promise.resolve({ data: { ...siwcParent, siwc_parent_login: savedParentLogin } })
      : fallbackGet(url, ...args))
    const page = await mountPage()
    const panel = await openNewSIWC(page)
    await body().get('input[value="email_otp_oauth"]').setValue(true)
    await click('[data-testid="siwc-login-start"]')
    const stream = runLoginStream.mock.calls[0][0] as RunOpenAILoginFlowStreamOptions
    stream.onOTPRequired?.('new-session', { session_id: 'new-session', challenge_id: 'new-fixture' })
    await flushPromises()
    if (action === 'close') {
      pageState(page).closeSIWCShadowDialog()
      await flushPromises()
      expect(stream.signal?.aborted).toBe(true)
      expect(post).toHaveBeenCalledWith('/admin/openai/login/sessions/new-session/cancel', {})
    } else {
      if (action === 'cancel') {
        await click('[data-testid="openai-login-cancel-task"]')
        expect(stream.signal?.aborted).toBe(true)
        expect(post).toHaveBeenCalledWith('/admin/openai/login/sessions/new-session/cancel', {})
      } else {
        rejectRun(Object.assign(new Error('Connection dropped'), { reason: 'OPENAI_LOGIN_CONNECTION_INTERRUPTED' }))
        await flushPromises()
      }
      expect(body().find('[data-testid="openai-login-flow-start"]').exists()).toBe(false)
      expect(panel.getComponent(OpenAILoginFlowLogModal).props('payload')).toBeNull()
      await clickText('admin.accounts.openaiLogin.flowLog.close')
      expect(body().get('[data-testid="siwc-authorization-panel"]').text()).toContain('admin.accounts.siwc.createOutcomeUnknown')
      expect(body().find('[data-testid="siwc-login-start"]').exists()).toBe(false)
    }
    expect(runLoginStream).toHaveBeenCalledOnce()
    expect(panel.emitted('created')).toBeUndefined()
    expect(post.mock.calls.some(([url]) => url === '/admin/accounts')).toBe(false)
    expect(get).not.toHaveBeenCalledWith('/admin/accounts/0')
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
