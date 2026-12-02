import { beforeEach, describe, expect, it, vi } from 'vitest'
import { defineComponent } from 'vue'
import { flushPromises, mount } from '@vue/test-utils'

const { runStreamMock, apiGetMock, apiPostMock } = vi.hoisted(() => ({
  runStreamMock: vi.fn(),
  apiGetMock: vi.fn(),
  apiPostMock: vi.fn()
}))

vi.mock('@/composables/useOpenAILoginFlowStream', () => ({
  runOpenAILoginFlowStream: runStreamMock
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({
    showError: vi.fn(),
    showSuccess: vi.fn()
  })
}))

vi.mock('@/api/client', () => ({
  apiClient: {
    get: apiGetMock,
    post: apiPostMock
  }
}))

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string, params?: Record<string, unknown>) => params ? `${key}:${JSON.stringify(params)}` : key
    })
  }
})

import OpenAILoginFlowLogModal from '../OpenAILoginFlowLogModal.vue'
import { OPENAI_WEB_EXCEL_CLIENT_ID } from '@/composables/useOpenAIOAuth'
import type { OpenAIWorkspaceOption, RunOpenAILoginFlowStreamOptions } from '@/composables/useOpenAILoginFlowStream'

const BaseDialogStub = defineComponent({
  name: 'BaseDialog',
  props: {
    show: { type: Boolean, default: false },
    title: { type: String, default: '' },
    keepMounted: { type: Boolean, default: false }
  },
  emits: ['close'],
  template: '<div v-if="show || keepMounted" v-show="show"><h2>{{ title }}</h2><button data-testid="dialog-close" @click="$emit(\'close\')">x</button><slot /><slot name="footer" /></div>'
})

function mountModal(props: Record<string, unknown> = {}) {
  return mount(OpenAILoginFlowLogModal, {
    props: {
      show: true,
      mode: 'create-login',
      payload: { email: 'login@example.com' },
      accountId: null,
      ...props
    },
    global: {
      stubs: {
        BaseDialog: BaseDialogStub,
        Icon: true
      }
    }
  })
}

const siwcParent = { id: 'parent-id', email: 'parent@example.invalid' }
const workspaceSubmit = '[data-testid="openai-login-workspace-submit"]'
const workspaceSession = 'workspace-session'
const workspacePath = `/admin/openai/login/sessions/${workspaceSession}/select-workspace`

async function mountSIWCWorkspaceFlow(props: Record<string, unknown> = {}) {
  runStreamMock.mockImplementation(() => new Promise(() => {}))
  const wrapper = mountModal({
    mode: 'create-oauth',
    payload: { oauth_flow: 'siwc', email: siwcParent.email },
    siwcParentWorkspace: siwcParent,
    ...props
  })
  await flushPromises()
  const stream = runStreamMock.mock.calls[0][0] as RunOpenAILoginFlowStreamOptions
  const requestWorkspace = (options: OpenAIWorkspaceOption[], challengeId = 'workspace-challenge') =>
    stream.onWorkspaceRequired?.(workspaceSession, options, { session_id: workspaceSession, challenge_id: challengeId })
  return { wrapper, stream, requestWorkspace }
}

describe('OpenAILoginFlowLogModal', () => {
  beforeEach(() => {
    runStreamMock.mockReset()
    apiGetMock.mockReset()
    apiPostMock.mockReset()
    apiPostMock.mockResolvedValue({ data: { ok: true } })
  })

  it('keeps a hosted OTP challenge, input and logs on collapse and finishes while hidden', async () => {
    let callbacks!: RunOpenAILoginFlowStreamOptions
    let finish!: (value: unknown) => void
    runStreamMock.mockImplementation(options => { callbacks = options; return new Promise(resolve => { finish = resolve }) })
    const wrapper = mountModal({ managed: true, runKey: 7, mode: 'reauthorize-oauth', accountId: 41 })
    await flushPromises()
    callbacks.onEvent?.({ type: 'request', method: 'POST', url: 'https://fixture.invalid/login', message: 'fixture log' })
    callbacks.onOTPRequired?.('session-fixture', { session_id: 'session-fixture', challenge_id: 'challenge-fixture' })
    await flushPromises()
    const input = wrapper.get('input[autocomplete="one-time-code"]')
    await input.setValue('654321')
    await wrapper.setProps({ show: false })
    expect(callbacks.signal?.aborted).toBe(false)
    await wrapper.setProps({ show: true })
    expect(wrapper.get('input[autocomplete="one-time-code"]').element).toBe(input.element)
    expect((input.element as HTMLInputElement).value).toBe('654321')
    expect(wrapper.findAll('[data-testid="openai-login-flow-log-item"]')).toHaveLength(1)
    expect(runStreamMock).toHaveBeenCalledTimes(1)
    await wrapper.setProps({ show: false })
    finish({ account: { id: 41 } })
    await flushPromises()
    expect(wrapper.emitted('completed')?.[0]).toEqual([{ id: 41 }, 7])
    expect(wrapper.emitted('settled')?.[0]).toEqual(['success', 7])
    wrapper.unmount()
  })

  it('preserves unsent hosted credentials and workspace selection on collapse and clears them at the terminal state', async () => {
    let callbacks!: RunOpenAILoginFlowStreamOptions
    let finish!: (value: unknown) => void
    runStreamMock.mockImplementation(options => { callbacks = options; return new Promise(resolve => { finish = resolve }) })
    const wrapper = mountModal({ managed: true, runKey: 9, mode: 'reauthorize-oauth', accountId: 41 })
    await flushPromises()
    callbacks.onCredentialsRequired?.({ session_id: 'credentials-fixture', challenge_id: 'credentials-challenge' })
    await flushPromises()
    await wrapper.get('[data-testid="openai-password-email"]').setValue('fixture@example.invalid')
    await wrapper.get('[data-testid="openai-password-input"]').setValue('fixture-password')
    await wrapper.get('[data-testid="openai-totp-secret"]').setValue('fixture-totp')
    const password = wrapper.get('[data-testid="openai-password-input"]').element
    await wrapper.setProps({ show: false })
    await wrapper.setProps({ show: true })
    expect(wrapper.get('[data-testid="openai-password-input"]').element).toBe(password)
    expect(password).toHaveProperty('value', 'fixture-password')
    expect(wrapper.get('[data-testid="openai-totp-secret"]').element).toHaveProperty('value', 'fixture-totp')
    callbacks.onWorkspaceRequired?.('workspace-fixture', [{ id: 'first', name: 'First' }, { id: 'second', name: 'Second' }], { session_id: 'workspace-fixture', challenge_id: 'workspace-challenge' })
    await flushPromises()
    await wrapper.get('input[type="radio"][value="second"]').setValue(true)
    await wrapper.setProps({ show: false })
    await wrapper.setProps({ show: true })
    expect(wrapper.get('input[type="radio"][value="second"]').element).toHaveProperty('checked', true)
    expect(runStreamMock).toHaveBeenCalledTimes(1)
    finish({ account: { id: 41 } })
    await flushPromises()
    callbacks.onOTPRequired?.('late-session', { session_id: 'late-session', challenge_id: 'late-challenge' })
    await flushPromises()
    expect(wrapper.find('input[autocomplete="one-time-code"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="openai-password-input"]').exists()).toBe(false)
    expect(wrapper.find('input[type="radio"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it('cancels a hosted run once and ignores its late result', async () => {
    let callbacks!: RunOpenAILoginFlowStreamOptions
    let finish!: (value: unknown) => void
    runStreamMock.mockImplementation(options => { callbacks = options; return new Promise(resolve => { finish = resolve }) })
    const wrapper = mountModal({ managed: true, runKey: 8, mode: 'reauthorize-oauth', accountId: 41, payload: { login_method: 'password_totp', password: { password: 'fixture-password' } } })
    await flushPromises()
    callbacks.onOTPRequired?.('cancel-session', { session_id: 'cancel-session', challenge_id: 'challenge-fixture' })
    await flushPromises()
    await wrapper.get('[data-testid="openai-login-cancel-task"]').trigger('click')
    expect(callbacks.signal?.aborted).toBe(true)
    await wrapper.setProps({ payload: null, show: false })
    await wrapper.setProps({ show: true })
    expect(wrapper.get('h2').text()).toBe('admin.accounts.openaiLogin.passwordTotp.titleReauthorizeOAuth')
    finish({ account: { id: 41 } })
    callbacks.onEvent?.({ type: 'request', method: 'GET', url: 'https://fixture.invalid/late' })
    await flushPromises()
    expect(wrapper.emitted('completed')).toBeUndefined()
    expect(wrapper.emitted('settled')).toEqual([['canceled', 8]])
    expect(apiPostMock.mock.calls.filter(([url]) => String(url).includes('cancel'))).toHaveLength(1)
    expect(runStreamMock).toHaveBeenCalledTimes(1)
    wrapper.unmount()
  })

  it.each([
    ['create-oauth', 'titleCreateOAuth'],
    ['reauthorize-oauth', 'titleReauthorizeOAuth']
  ])('uses the selected login method in the %s progress title', async (mode, titleKey) => {
    const wrapper = mountModal({ mode, autoStart: false, payload: { login_method: 'email_otp' } })
    expect(wrapper.get('h2').text()).toBe(`admin.accounts.openaiLogin.flowLog.${titleKey}`)
    await wrapper.setProps({ payload: { login_method: 'password_totp' } })
    expect(wrapper.get('h2').text()).toBe(`admin.accounts.openaiLogin.passwordTotp.${titleKey}`)
    await wrapper.setProps({ payload: { login_method: 'email_otp' } })
    expect(wrapper.get('h2').text()).toBe(`admin.accounts.openaiLogin.flowLog.${titleKey}`)
  })

  it('shows only the empty state and not the log container before logs exist', () => {
    const wrapper = mountModal()

    expect(wrapper.text()).toContain('admin.accounts.openaiLogin.flowLog.noLogs')
    expect(wrapper.find('[data-testid="openai-login-flow-logs"]').exists()).toBe(false)
  })

  it('starts automatically with the create path when the modal opens', async () => {
    runStreamMock.mockResolvedValue({ account: { id: 1, name: 'Created' } })
    mountModal()
    await flushPromises()

    expect(runStreamMock).toHaveBeenCalledWith(expect.objectContaining({
      path: '/admin/openai/login/create/stream',
      payload: { email: 'login@example.com' }
    }))
  })


  it('forwards the Excel client and mailbox selection to the create-login stream', async () => {
    runStreamMock.mockResolvedValue({ account: { id: 8, name: 'Excel OAuth' } })
    const payload = {
      email: 'excel@example.com',
      name: 'Excel OAuth',
      client_id: OPENAI_WEB_EXCEL_CLIENT_ID,
      mail_provider_id: 1,
      mailbox_id: 10,
      proxy_id: 7
    }
    mountModal({ mode: 'create-login', payload })
    await flushPromises()

    expect(runStreamMock).toHaveBeenCalledTimes(1)
    expect(runStreamMock).toHaveBeenCalledWith(expect.objectContaining({
      path: '/admin/openai/login/create/stream',
      payload
    }))
  })

  it('starts create OAuth and reauthorize OAuth modes with their stream paths', async () => {
    runStreamMock.mockResolvedValue({ account: { id: 9, name: 'OAuth' } })

    const createWrapper = mountModal({ mode: 'create-oauth', payload: { email: 'oauth@example.com' } })
    await flushPromises()

    expect(runStreamMock).toHaveBeenLastCalledWith(expect.objectContaining({
      path: '/admin/openai/login/create-oauth/stream',
      payload: { email: 'oauth@example.com' }
    }))
    expect(createWrapper.text()).toContain('admin.accounts.openaiLogin.flowLog.titleCreateOAuth')

    const reauthWrapper = mountModal({ mode: 'reauthorize-oauth', accountId: 42, payload: { email: 'oauth@example.com' } })
    await flushPromises()

    expect(runStreamMock).toHaveBeenLastCalledWith(expect.objectContaining({
      path: '/admin/openai/login/accounts/42/reauthorize-oauth/stream',
      payload: { email: 'oauth@example.com' }
    }))
    expect(reauthWrapper.text()).toContain('admin.accounts.openaiLogin.flowLog.titleReauthorizeOAuth')
  })

  it('uses shared workspace names for single authorization and submits the original ID', async () => {
    let callbacks!: RunOpenAILoginFlowStreamOptions
    runStreamMock.mockImplementation((options) => {
      callbacks = options
      return new Promise(() => {})
    })
    const wrapper = mountModal()
    await flushPromises()
    callbacks.onWorkspaceRequired?.('single-workspace', [
      { id: ' personal-id ', kind: 'personal', name: null, profile_picture_alt_text: '  Techno Hochberg  ' },
      { id: 'personal-fallback', kind: 'personal', name: ' ', profile_picture_alt_text: null },
      { id: 'org-a', kind: 'organization', name: 'Organization' }
    ], { session_id: 'single-workspace', challenge_id: 'single-challenge' })
    await flushPromises()
    expect(wrapper.findAll('label > span.flex-1').map((node) => node.text())).toEqual([
      'Techno Hochberg (admin.accounts.openaiLogin.workspace.personalAccount)',
      'admin.accounts.openaiLogin.workspace.personalAccount',
      'Organization'
    ])
    expect(wrapper.find('[data-testid="openai-login-workspace-reuse"]').exists()).toBe(false)
    await wrapper.get('[data-testid="openai-login-workspace-submit"]').trigger('click')
    await flushPromises()
    expect(apiPostMock).toHaveBeenCalledWith('/admin/openai/login/sessions/single-workspace/select-workspace', { workspace_id: ' personal-id ', challenge_id: 'single-challenge' }, { signal: expect.any(AbortSignal) })
    wrapper.unmount()
  })

  it('waits for a challenge and submits the unique parent workspace once despite replays', async () => {
    const { wrapper, stream, requestWorkspace } = await mountSIWCWorkspaceFlow()
    const workspaces = [{ id: 'other-id', email: siwcParent.email }, { id: siwcParent.id, email: ' PARENT@example.invalid ' }]
    await stream.onWorkspaceRequired?.(workspaceSession, workspaces)
    expect(wrapper.get(workspaceSubmit).attributes()).not.toHaveProperty('disabled')
    expect(apiPostMock).not.toHaveBeenCalled()

    let finishSelection!: () => void
    apiPostMock.mockImplementationOnce(() => new Promise<void>(resolve => { finishSelection = resolve }))
    const selection = requestWorkspace(workspaces)
    await flushPromises()
    await requestWorkspace(workspaces)
    await stream.onWorkspaceRequired?.(workspaceSession, workspaces)

    expect(apiPostMock.mock.calls).toEqual([[workspacePath, {
      workspace_id: siwcParent.id, challenge_id: 'workspace-challenge'
    }, { signal: stream.signal }]])
    expect(wrapper.find(workspaceSubmit).exists()).toBe(false)
    finishSelection()
    await selection
    wrapper.unmount()
  })

  it.each([
    { reason: 'ambiguous workspace IDs', options: [{ id: siwcParent.id }, { id: ` ${siwcParent.id} ` }] },
    { reason: 'a conflicting workspace email', options: [{ id: siwcParent.id, email: 'other@example.invalid' }] },
    { reason: 'a conflicting login email', options: [{ id: siwcParent.id }], email: 'other@example.invalid' }
  ])('offers manual selection for $reason', async ({ options, email = siwcParent.email }) => {
    const { wrapper, requestWorkspace } = await mountSIWCWorkspaceFlow({ payload: { oauth_flow: 'siwc', email } })
    await requestWorkspace(options)

    expect(wrapper.get(workspaceSubmit).attributes()).not.toHaveProperty('disabled')
    expect(apiPostMock).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('allows manual retry after an automatic selection fails while an older submission is pending', async () => {
    let rejectOlder!: (reason: Error) => void
    let finishRetry!: () => void
    apiPostMock
      .mockImplementationOnce(() => new Promise((_resolve, reject) => { rejectOlder = reject }))
      .mockRejectedValueOnce(new Error('Workspace selection failed'))
      .mockImplementationOnce(() => new Promise<void>(resolve => { finishRetry = resolve }))
    const { wrapper, stream, requestWorkspace } = await mountSIWCWorkspaceFlow()
    const workspaces = [{ id: 'other-id' }, { id: siwcParent.id }]
    const older = requestWorkspace(workspaces, 'old-challenge')
    await flushPromises()
    await requestWorkspace(workspaces, 'current-challenge')
    expect(wrapper.text()).toContain('Workspace selection failed')

    await wrapper.get('input[value="parent-id"]').setValue(true)
    await wrapper.get(workspaceSubmit).trigger('click')
    rejectOlder(new Error('Previous challenge failed'))
    await older
    expect(wrapper.get(workspaceSubmit).attributes()).toHaveProperty('disabled')
    expect(wrapper.text()).not.toContain('Previous challenge failed')
    expect(apiPostMock).toHaveBeenLastCalledWith(workspacePath, {
      workspace_id: siwcParent.id, challenge_id: 'current-challenge'
    }, { signal: stream.signal })

    finishRetry()
    await flushPromises()
    expect(wrapper.find(workspaceSubmit).exists()).toBe(false)
    wrapper.unmount()
  })

  it('ignores workspace requests when the stream ends during a parent lookup', async () => {
    let resolveParent!: (value: unknown) => void
    apiGetMock.mockImplementationOnce(() => new Promise(resolve => { resolveParent = resolve }))
    const { wrapper, stream, requestWorkspace } = await mountSIWCWorkspaceFlow({
      mode: 'reauthorize-oauth', accountId: 41, siwcParentAccountId: 17, siwcParentWorkspace: undefined
    })
    const workspaces = [{ id: siwcParent.id }]
    const pending = requestWorkspace(workspaces)
    stream.onTerminal?.()
    resolveParent({ data: {
      id: 17, platform: 'openai', type: 'oauth', credentials: { chatgpt_account_id: siwcParent.id },
      siwc_parent_login: { email: siwcParent.email }
    } })
    await pending
    await requestWorkspace(workspaces, 'late-challenge')

    expect(apiPostMock).not.toHaveBeenCalled()
    expect(wrapper.find(workspaceSubmit).exists()).toBe(false)
    wrapper.unmount()
  })

  it.each([true, false])('shows Codex phases immediately while the stream is still pending (success=%s)', async (success) => {
    let callbacks!: RunOpenAILoginFlowStreamOptions
    let finish!: () => void
    runStreamMock.mockImplementation(options => {
      callbacks = options
      return new Promise((resolve, reject) => {
        finish = () => success ? resolve({ account: { id: 42 } }) : reject(new Error('Fixture failure'))
      })
    })
    const wrapper = mountModal({ mode: 'reauthorize-oauth', accountId: 42, managed: true })
    await flushPromises()
    const phase = (value: string) => callbacks.onEvent?.({ type: 'phase', phase: value, metadata: { oauth_flow: 'codex' } })
    phase('exchange_code')
    await flushPromises()
    expect(wrapper.get('[data-testid="openai-login-flow-log-item"]').text()).toContain('codexProgress.exchange_code')
    phase('verify_identity')
    await flushPromises()
    expect(wrapper.findAll('[data-testid="openai-login-flow-log-item"]').map(item => item.text())).toEqual([
      expect.stringContaining('codexProgress.verify_identity'),
      expect.stringContaining('codexProgress.exchange_code')
    ])
    expect(wrapper.emitted('settled')).toBeUndefined()
    if (success) phase('success')
    finish()
    await flushPromises()
    expect(wrapper.emitted('settled')?.[0]?.[0]).toBe(success ? 'success' : 'failed')
    expect(wrapper.text().includes('codexProgress.success')).toBe(success)
    wrapper.unmount()
  })

  it('keeps Excel phase logs attached to the next HTTP request', async () => {
    let callbacks!: RunOpenAILoginFlowStreamOptions
    runStreamMock.mockImplementation(options => {
      callbacks = options
      return new Promise(() => {})
    })
    const wrapper = mountModal({ mode: 'convert-to-oauth', accountId: 42, payload: { client_id: OPENAI_WEB_EXCEL_CLIENT_ID } })
    await flushPromises()
    callbacks.onEvent?.({ type: 'phase', phase: 'exchange_code', message: 'exchange openai oauth authorization code' })
    await flushPromises()
    expect(wrapper.find('[data-testid="openai-login-flow-log-item"]').exists()).toBe(false)
    callbacks.onEvent?.({ type: 'request', phase: 'http', method: 'POST', url: 'https://fixture.invalid/token' })
    await flushPromises()
    const log = wrapper.get('[data-testid="openai-login-flow-log-item"]').text()
    expect(log).toContain('exchange_code')
    expect(log).not.toContain('codexProgress')
    wrapper.unmount()
  })

  it('does not render standalone phase logs and merges the phase into the next request', async () => {
    runStreamMock.mockImplementation(async ({ onEvent }) => {
      onEvent({ type: 'phase', at: '2026-05-04T00:00:00Z', level: 'info', phase: 'otp', message: 'waiting code' })
      onEvent({
        type: 'request',
        at: '2026-05-04T00:00:01Z',
        phase: 'http',
        method: 'POST',
        url: 'https://auth.openai.com/api/accounts/email-otp/validate',
        message: 'POST https://auth.openai.com/api/accounts/email-otp/validate',
        request: { json: { code: '123456' } }
      })
      return { account: { id: 2, name: 'OAuth' } }
    })
    const wrapper = mountModal({ mode: 'convert-to-oauth', accountId: 42, payload: { proxy_id: 7 } })

    await flushPromises()

    expect(runStreamMock).toHaveBeenCalledWith(expect.objectContaining({
      path: '/admin/openai/login/accounts/42/convert-to-oauth/stream',
      payload: { proxy_id: 7 }
    }))
    const logItems = wrapper.findAll('[data-testid="openai-login-flow-log-item"]')
    expect(logItems).toHaveLength(1)
    expect(logItems[0].text()).toContain('otp')
    expect(logItems[0].text()).toContain('POST /api/accounts/email-otp/validate')
    expect(wrapper.text()).not.toContain('waiting code')
    expect(wrapper.emitted('completed')?.[0]?.[0]).toEqual({ id: 2, name: 'OAuth' })
  })

  it('renders newest request log events first', async () => {
    runStreamMock.mockImplementation(async ({ onEvent }) => {
      onEvent({ type: 'request', at: '2026-05-04T00:00:00Z', level: 'info', phase: 'first', method: 'GET', url: 'https://auth.openai.com/first', request: {} })
      onEvent({ type: 'request', at: '2026-05-04T00:00:01Z', level: 'info', phase: 'second', method: 'GET', url: 'https://auth.openai.com/second', request: {} })
      return { account: { id: 3, name: 'Created' } }
    })
    const wrapper = mountModal()

    await flushPromises()

    const text = wrapper.text()
    expect(text.indexOf('/second')).toBeLessThan(text.indexOf('/first'))
  })

  it('shows failed state after an error event rejection', async () => {
    runStreamMock.mockImplementation(async ({ onEvent }) => {
      onEvent({ type: 'error', at: '2026-05-04T00:00:00Z', level: 'error', phase: 'oauth', message: 'convert failed' })
      throw Object.assign(new Error('convert failed'), { reason: 'CONVERT_FAILED' })
    })
    const wrapper = mountModal({ mode: 'convert-to-oauth', accountId: 42, payload: {} })

    await flushPromises()

    expect(wrapper.text()).toContain('admin.accounts.openaiLogin.flowLog.failed')
    expect(wrapper.text()).toContain('convert failed')
  })

  it('groups matching HTTP request and response events into one log item', async () => {
    runStreamMock.mockImplementation(async ({ onEvent }) => {
      onEvent({
        type: 'request',
        at: '2026-05-04T00:00:00Z',
        phase: 'http',
        method: 'GET',
        url: 'https://auth.openai.com/api/accounts/email-otp/send?state=abc&client_id=xyz',
        message: 'GET https://auth.openai.com/api/accounts/email-otp/send?state=abc&client_id=xyz',
        request: { headers: { Accept: 'application/json' } }
      })
      onEvent({
        type: 'response',
        at: '2026-05-04T00:00:01Z',
        phase: 'http',
        method: 'GET',
        url: 'https://auth.openai.com/api/accounts/email-otp/send?state=abc&client_id=xyz',
        status: 400,
        message: 'GET https://auth.openai.com/api/accounts/email-otp/send?state=abc&client_id=xyz -> 400',
        response: { status: 400, json: { error: { message: 'invalid email' } } }
      })
      return { account: { id: 4, name: 'Created' } }
    })
    const wrapper = mountModal()

    await flushPromises()

    const logItems = wrapper.findAll('[data-testid="openai-login-flow-log-item"]')
    expect(logItems).toHaveLength(1)
    expect(logItems[0].html()).toContain('GET /api/accounts/email-otp/send -&gt; 400')
    expect(logItems[0].html()).toContain('https://auth.openai.com/api/accounts/email-otp/send?state=abc&amp;client_id=xyz')
    expect(logItems[0].html()).not.toContain('GET https://auth.openai.com/api/accounts/email-otp/send?state=abc&amp;client_id=xyz -&gt; 400')
    expect(logItems[0].findAll('summary').map((node) => node.text())).toEqual([
      'admin.accounts.openaiLogin.flowLog.request',
      'admin.accounts.openaiLogin.flowLog.response'
    ])
  })

  it('submits per-session credentials, then a typed TOTP challenge, and cancels on close', async () => {
    let callbacks!: RunOpenAILoginFlowStreamOptions
    runStreamMock.mockImplementation((options) => {
      callbacks = options
      options.onCredentialsRequired({ session_id: 'session-password', challenge_id: 'credentials-1', required_fields: ['password'] })
      return new Promise(() => {})
    })
    const wrapper = mountModal({ mode: 'reauthorize-oauth', accountId: 42, credentialsStatus: { has_totp_secret: true }, payload: { login_method: 'password_totp', totp_mode: 'manual' } })
    await flushPromises()
    expect((wrapper.get('[data-testid="openai-totp-mode"]').element as HTMLSelectElement).value).toBe('manual')
    await wrapper.get('[data-testid="openai-password-input"]').setValue(' password ')
    await wrapper.get('[data-testid="openai-credentials-required"] button').trigger('click')
    await flushPromises()
    expect(apiPostMock).toHaveBeenCalledWith('/admin/openai/login/sessions/session-password/submit-credentials', expect.objectContaining({ password: { password: ' password ' }, challenge_id: 'credentials-1', totp_mode: 'manual' }), { signal: expect.any(AbortSignal) })
    expect(wrapper.find('[data-testid="openai-password-input"]').exists()).toBe(false)
    callbacks.onOTPRequired?.('session-password', { session_id: 'session-password', challenge_id: 'totp-1', verification_type: 'totp' })
    await flushPromises()
    expect(wrapper.text()).toContain('passwordTotp.totpTitle')
    await wrapper.get('input[autocomplete="one-time-code"]').setValue('123456')
    await wrapper.get('[data-testid="openai-login-otp-submit"]').trigger('click')
    await flushPromises()
    expect(apiPostMock).toHaveBeenCalledWith('/admin/openai/login/sessions/session-password/submit-otp', { code: '123456', challenge_id: 'totp-1', verification_type: 'totp' }, { signal: expect.any(AbortSignal) })
    await wrapper.get('[data-testid="dialog-close"]').trigger('click')
    expect(apiPostMock).toHaveBeenCalledWith('/admin/openai/login/sessions/session-password/cancel', {})
    expect(callbacks.signal?.aborted).toBe(true)
  })

  it.each(['otp', 'credentials', 'workspace'])('clears stale %s input after a connection interruption and allows a fresh run', async (kind) => {
    let fail!: (error: Error) => void
    runStreamMock.mockImplementation((options: RunOpenAILoginFlowStreamOptions) => {
      const challenge = { session_id: 'session', challenge_id: 'challenge' }
      options.onEvent?.({ type: 'request', method: 'GET', url: 'https://auth.openai.com/start' })
      if (kind === 'otp') options.onOTPRequired?.('session', challenge)
      if (kind === 'credentials') options.onCredentialsRequired?.({ ...challenge, required_fields: ['password'] })
      if (kind === 'workspace') options.onWorkspaceRequired?.('session', [{ id: 'workspace' }], challenge)
      return new Promise((_resolve, reject) => { fail = reject })
    })
    const wrapper = mountModal()
    await flushPromises()
    const panel = wrapper.findComponent({ name: 'OpenAILoginFlowPanel' })
    expect(panel.props(kind === 'otp' ? 'showOTPInput' : kind === 'workspace' ? 'showWorkspaceInput' : 'credentialsChallenge')).toBeTruthy()
    fail(new Error('登录连接已中断，请重新发起登录。'))
    await flushPromises()
    expect(wrapper.text()).toContain('登录连接已中断，请重新发起登录。')
    expect(wrapper.text()).toContain('/start')
    expect(panel.props('showOTPInput')).toBe(false)
    expect(panel.props('showWorkspaceInput')).toBe(false)
    expect(panel.props('credentialsChallenge')).toBeNull()
    panel.vm.$emit('submit-otp', '123456')
    await flushPromises()
    expect(apiPostMock).not.toHaveBeenCalled()
    runStreamMock.mockResolvedValue({ account: { id: 1 } })
    await wrapper.get('[data-testid="openai-login-flow-start"]').trigger('click')
    await flushPromises()
    expect(runStreamMock).toHaveBeenCalledTimes(2)
    wrapper.unmount()
  })

  it('submits manually entered OTP after otp_required', async () => {
    runStreamMock.mockImplementation(async ({ onOTPRequired }) => {
      onOTPRequired('sess-1')
      return new Promise(() => {})
    })
    const wrapper = mountModal()

    await flushPromises()
    await wrapper.get('input[placeholder="admin.accounts.openaiLogin.manualOtp.placeholder"]').setValue('654321')
    const submitButton = wrapper.findAll('button').find((button) => button.text().includes('admin.accounts.openaiLogin.manualOtp.submit'))
    expect(submitButton).toBeTruthy()
    await submitButton!.trigger('click')
    await flushPromises()

    expect(apiPostMock).toHaveBeenCalledWith('/admin/openai/login/sessions/sess-1/submit-otp', { code: '654321' }, { signal: expect.any(AbortSignal) })
  })

  it('shows manual OTP input when the stream emits an otp_required phase event', async () => {
    runStreamMock.mockImplementation(async ({ onEvent, onOTPRequired }) => {
      const event = {
        type: 'phase',
        phase: 'otp_required',
        message: 'waiting for manual OTP input',
        metadata: { session_id: 'sess-stream', mailbox: 'login' }
      }
      onOTPRequired('sess-stream')
      onEvent(event)
      return new Promise(() => {})
    })
    const wrapper = mountModal()

    await flushPromises()

    expect(wrapper.find('input[placeholder="admin.accounts.openaiLogin.manualOtp.placeholder"]').exists()).toBe(true)
    await wrapper.get('input[placeholder="admin.accounts.openaiLogin.manualOtp.placeholder"]').setValue('112233')
    const submitButton = wrapper.findAll('button').find((button) => button.text().includes('admin.accounts.openaiLogin.manualOtp.submit'))
    await submitButton!.trigger('click')
    await flushPromises()

    expect(apiPostMock).toHaveBeenCalledWith('/admin/openai/login/sessions/sess-stream/submit-otp', { code: '112233' }, { signal: expect.any(AbortSignal) })
  })

  it('does not show manual OTP input while automatic mailbox polling is only waiting for OTP', async () => {
    runStreamMock.mockImplementation(async ({ onEvent }) => {
      onEvent({
        type: 'phase',
        phase: 'email_otp_wait',
        message: 'wait for openai oauth email otp',
        metadata: { mailbox: 'login', attempt: '1' }
      })
      return { account: { id: 55, name: 'Created' } }
    })
    const wrapper = mountModal()

    await flushPromises()

    expect(wrapper.find('input[placeholder="admin.accounts.openaiLogin.manualOtp.placeholder"]').exists()).toBe(false)
  })

  it('keeps the log list visible when manual OTP input is shown', async () => {
    runStreamMock.mockImplementation(async ({ onEvent, onOTPRequired }) => {
      onEvent({
        type: 'request',
        phase: 'email_otp_wait',
        method: 'GET',
        url: 'https://auth.openai.com/api/accounts/email-otp/send',
        request: {}
      })
      onOTPRequired('sess-stream')
      onEvent({
        type: 'phase',
        phase: 'otp_required',
        message: 'waiting for manual OTP input',
        metadata: { session_id: 'sess-stream', mailbox: 'login' }
      })
      return new Promise(() => {})
    })
    const wrapper = mountModal()

    await flushPromises()

    expect(wrapper.find('input[placeholder="admin.accounts.openaiLogin.manualOtp.placeholder"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="openai-login-flow-logs"]').exists()).toBe(true)
    expect(wrapper.text()).toContain('/api/accounts/email-otp/send')
  })

  it('hides manual OTP input when automatic OTP fetch reaches validation', async () => {
    runStreamMock.mockImplementation(async ({ onOTPRequired, onEvent }) => {
      onOTPRequired('sess-auto')
      onEvent({
        type: 'request',
        phase: 'http',
        method: 'POST',
        url: 'https://auth.openai.com/api/accounts/email-otp/validate',
        request: { json: { code: '123456' } }
      })
      return { account: { id: 6, name: 'Created' } }
    })
    const wrapper = mountModal({ mode: 'create-oauth', payload: { email: 'oauth@example.com' } })

    await flushPromises()

    expect(wrapper.find('input[placeholder="admin.accounts.openaiLogin.manualOtp.placeholder"]').exists()).toBe(false)
    expect(wrapper.text()).toContain('admin.accounts.openaiLogin.flowLog.success')
  })

  it('shows workspace choices and submits selected workspace', async () => {
    runStreamMock.mockImplementation(async ({ onWorkspaceRequired }) => {
      onWorkspaceRequired('sess-1', [
        { id: 'ws-personal', name: 'Personal' },
        { id: 'ws-team', name: 'Team' }
      ])
      return new Promise(() => {})
    })
    const wrapper = mountModal({ mode: 'create-oauth', payload: { email: 'oauth@example.com' } })

    await flushPromises()

    expect(wrapper.text()).toContain('Personal')
    expect(wrapper.text()).toContain('Team')
    const radio = wrapper.get('input[value="ws-team"]')
    await radio.setValue(true)
    await wrapper.get('[data-testid="openai-login-workspace-submit"]').trigger('click')
    await flushPromises()

    expect(apiPostMock).toHaveBeenCalledWith('/admin/openai/login/sessions/sess-1/select-workspace', { workspace_id: 'ws-team' }, { signal: expect.any(AbortSignal) })
    expect(wrapper.text()).not.toContain('Personal')
  })

  it('surfaces upstream_message metadata when the stream error message is generic', async () => {
    runStreamMock.mockRejectedValue(Object.assign(new Error('failed to complete openai email login'), {
      reason: 'OPENAI_LOGIN_EMAIL_OTP_VALIDATE_FAILED',
      metadata: {
        upstream_status: '400',
        upstream_message: 'Phone number is not supported in this region'
      }
    }))
    const wrapper = mountModal()

    await flushPromises()

    expect(wrapper.text()).toContain('Phone number is not supported in this region')
    expect(wrapper.text()).not.toContain('failed to complete openai email login')
  })
})
