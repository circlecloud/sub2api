import { mount } from '@vue/test-utils'
import { describe, expect, it, vi } from 'vitest'

import AccountBulkReauthAuthorizationModal from '../AccountBulkReauthAuthorizationModal.vue'
import OpenAILoginFlowPanel from '../OpenAILoginFlowPanel.vue'
import type { AccountBulkReauthFlowState } from '@/views/admin/accounts/useAccountBulkOperations'

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string, params?: Record<string, string | number>) => params ? `${key}:${JSON.stringify(params)}` : key
    })
  }
})

vi.mock('@/composables/useClipboard', () => ({
  useClipboard: () => ({
    copyToClipboard: vi.fn()
  })
}))

vi.mock('@/components/icons/Icon.vue', () => ({
  default: {
    props: ['name'],
    template: '<span data-test="icon" :data-name="name" />'
  }
}))

const BaseDialogStub = {
  props: ['show', 'title', 'width'],
  emits: ['close'],
  template: '<section v-if="show" data-test="base-dialog" :data-title="title" :data-width="width"><button data-test="base-dialog-close" @click="$emit(\'close\')">x</button><slot /><slot name="footer" /></section>'
}

const makeState = (overrides: Partial<AccountBulkReauthFlowState> = {}): AccountBulkReauthFlowState => ({
  accountId: 7,
  accountName: 'Example Team',
  status: 'needs_action',
  logs: [
    { type: 'phase', phase: 'workspace_required', message: 'choose workspace' }
  ],
  workspaceSessionId: 'sess-workspace',
  workspaces: [
    { id: 'ws-personal', name: 'Personal' },
    { id: 'ws-team', name: 'Team' }
  ],
  defaultWorkspaceId: 'ws-team',
  ...overrides
})

const mountModal = (state = makeState()) => mount(AccountBulkReauthAuthorizationModal, {
  props: {
    show: true,
    state
  },
  global: {
    stubs: {
      BaseDialog: BaseDialogStub
    }
  }
})

describe('AccountBulkReauthAuthorizationModal', () => {
  it('shows the latest Codex phase in the running authorization detail', async () => {
    const state = makeState({ status: 'running', logs: [] })
    const wrapper = mountModal(state)
    await wrapper.setProps({ state: {
      ...state,
      logs: [{ type: 'phase', phase: 'set_privacy', metadata: { oauth_flow: 'codex' } }]
    } })
    const label = 'admin.accounts.openaiLogin.flowLog.codexProgress.set_privacy'
    expect(wrapper.getComponent(OpenAILoginFlowPanel).props('currentMessage')).toBe(`Example Team · ${label}`)
    expect(wrapper.get('[data-testid="openai-login-flow-log-item"]').text()).toContain(label)
    wrapper.unmount()
  })

  it('offers an unchecked batch choice beside confirmation only for classified create workspaces', async () => {
    const state = makeState({
      mode: 'create', taskKey: 'create:batch:1',
      workspaceChallenge: { session_id: 'sess-workspace', challenge_id: 'first' },
      workspaces: [{ id: 'ws-personal', kind: 'personal' }, { id: 'ws-team', kind: 'organization' }]
    })
    const wrapper = mountModal(state)
    const checkbox = () => wrapper.get('[data-testid="openai-login-workspace-reuse"]')
    expect((checkbox().element as HTMLInputElement).checked).toBe(false)
    expect(checkbox().element.closest('label')?.textContent).toContain('admin.accounts.openaiLogin.workspace.reuseForBatch')
    expect(checkbox().element.closest('label')?.parentElement).toBe(wrapper.get('[data-testid="openai-login-workspace-submit"]').element.parentElement)
    await wrapper.get('[data-testid="openai-login-workspace-submit"]').trigger('click')
    expect(wrapper.emitted('submit-workspace')).toEqual([['create:batch:1', 'ws-team']])
    await checkbox().setValue(true)
    await wrapper.get('[data-testid="openai-login-workspace-submit"]').trigger('click')
    expect(wrapper.emitted('submit-workspace')?.[1]).toEqual(['create:batch:1', 'ws-team', true])
    await wrapper.setProps({ state: { ...state, workspaceSubmitting: true } })
    expect(checkbox().attributes('disabled')).toBeDefined()
    await wrapper.setProps({ state: { ...state, workspaceChallenge: { session_id: 'sess-workspace', challenge_id: 'next' } } })
    expect((checkbox().element as HTMLInputElement).checked).toBe(false)
    await checkbox().setValue(true)
    await wrapper.setProps({ state: { ...state, taskKey: 'create:batch:2' } })
    expect((checkbox().element as HTMLInputElement).checked).toBe(false)
    await checkbox().setValue(true)
    await wrapper.setProps({ show: false })
    await wrapper.setProps({ show: true })
    expect((checkbox().element as HTMLInputElement).checked).toBe(false)
    await wrapper.setProps({ state: { ...state, mode: 'reauth' } })
    expect(wrapper.find('[data-testid="openai-login-workspace-reuse"]').exists()).toBe(false)
    await wrapper.get('[data-testid="openai-login-workspace-submit"]').trigger('click')
    expect(wrapper.emitted('submit-workspace')?.at(-1)).toEqual(['create:batch:1', 'ws-team'])
  })

  it.each([
    [{ id: 'ws-team' }],
    [{ id: 'ws-team', kind: null }],
    [{ id: 'ws-team', kind: 'team' }],
    [{ id: 'ws-team', kind: 'unknown' }],
    [{ id: 'ws-team', kind: 'organization' }, { id: 'ws-team', kind: 'organization' }],
    [{ id: 'ws-team', kind: 'organization' }, { id: 'personal-a', kind: 'personal' }, { id: 'personal-b', kind: 'personal' }],
    [{ id: 'ws-team', kind: 'organization' }, { id: '', kind: 'organization' }],
    [{ id: 'ws-team', kind: 'organization' }, { id: 'unclassified' }]
  ].map((workspaces) => [workspaces]))('keeps ambiguous create candidates on manual selection: %j', (workspaces) => {
    const wrapper = mountModal(makeState({ mode: 'create', taskKey: 'create:1', workspaces }))
    expect(wrapper.find('[data-testid="openai-login-workspace-reuse"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="openai-login-workspace-submit"]').exists()).toBe(true)
  })

  it('keeps close separate from explicit task cancellation and hides cancellation for finished tasks', async () => {
    const state = makeState({ mode: 'create', taskKey: 'create:cancel:1' })
    const wrapper = mountModal(state)
    await wrapper.get('[data-test="base-dialog-close"]').trigger('click')
    expect(wrapper.emitted('close')).toEqual([[]])
    expect(wrapper.emitted('cancel')).toBeUndefined()
    await wrapper.get('[data-testid="openai-login-cancel-task"]').trigger('click')
    expect(wrapper.emitted('cancel')).toEqual([['create:cancel:1']])
    for (const status of ['success', 'error', 'unknown', 'skipped'] as const) {
      await wrapper.setProps({ state: { ...state, status } })
      expect(wrapper.find('[data-testid="openai-login-cancel-task"]').exists()).toBe(false)
    }
  })

  it('shows logs and defaults workspace selection to the provided workspace id', async () => {
    const wrapper = mountModal()

    expect(wrapper.get('[data-test="base-dialog"]').attributes('data-width')).toBe('wide')
    expect(wrapper.getComponent(OpenAILoginFlowPanel).props('existingAccount')).toBe(true)
    expect(wrapper.text()).toContain('Example Team')
    expect(wrapper.text()).toContain('choose workspace')
    const selected = wrapper.get('input[type="radio"]:checked').element as HTMLInputElement
    expect(selected.value).toBe('ws-team')

    await wrapper.get('[data-testid="openai-login-workspace-submit"]').trigger('click')
    expect(wrapper.emitted('submit-workspace')).toEqual([[7, 'ws-team']])
  })

  it('shows read-only status details without manual action hint for running accounts', () => {
    const wrapper = mountModal(makeState({
      status: 'running',
      workspaceSessionId: undefined,
      workspaces: undefined,
      defaultWorkspaceId: undefined,
      logs: [{ type: 'request', phase: 'authorize', method: 'GET', url: 'https://auth.openai.com/authorize?client_id=secret#fragment' }]
    }))

    expect(wrapper.text()).toContain('admin.accounts.bulkReauth.running')
    expect(wrapper.text()).not.toContain('admin.accounts.bulkReauth.needsActionHint')
    expect(wrapper.text()).toContain('authorize')
    expect(wrapper.text()).toContain('https://auth.openai.com/authorize?client_id=secret#fragment')
  })

  it('submits manual OTP input', async () => {
    const wrapper = mountModal(makeState({
      workspaceSessionId: undefined,
      workspaces: undefined,
      defaultWorkspaceId: undefined,
      otpSessionId: 'sess-otp',
      logs: [{ type: 'phase', phase: 'otp_required', message: 'otp required' }]
    }))

    await wrapper.get('input[placeholder="admin.accounts.openaiLogin.manualOtp.placeholder"]').setValue('123456')
    await wrapper.get('[data-testid="openai-login-otp-submit"]').trigger('click')

    expect(wrapper.emitted('submit-otp')).toEqual([[7, '123456']])
  })

  it('routes all creation actions by task key without requiring an account ID', async () => {
    const wrapper = mountModal(makeState({
      mode: 'create', taskKey: 'create:1:2', accountId: undefined,
      accountName: 'new@example.com', otpSessionId: 'sess-otp',
      credentialsChallenge: { session_id: 'sess-credentials' }
    }))

    expect(wrapper.get('[data-test="base-dialog"]').attributes('data-title')).toBe('admin.accounts.openaiLogin.batchCreate.authorizationTitle')
    expect(wrapper.getComponent(OpenAILoginFlowPanel).props('existingAccount')).toBe(false)
    expect(wrapper.text()).toContain('admin.accounts.openaiLogin.passwordTotp.saveNew')
    expect(wrapper.text()).not.toContain('admin.accounts.openaiLogin.passwordTotp.saveExisting')
    const credentials = { email: 'new@example.com', password: 'DemoPassword', totp_mode: 'manual' as const }
    wrapper.getComponent(OpenAILoginFlowPanel).vm.$emit('submit-credentials', credentials)
    await wrapper.get('input[placeholder="admin.accounts.openaiLogin.manualOtp.placeholder"]').setValue(' 123456 ')
    await wrapper.get('[data-testid="openai-login-otp-submit"]').trigger('click')
    await wrapper.get('[data-testid="openai-login-workspace-submit"]').trigger('click')
    expect(wrapper.emitted('submit-credentials')).toEqual([['create:1:2', credentials]])
    expect(wrapper.emitted('submit-otp')).toEqual([['create:1:2', '123456']])
    expect(wrapper.emitted('submit-workspace')).toEqual([['create:1:2', 'ws-team']])

    await wrapper.setProps({ state: { ...wrapper.props('state')!, accountId: 88 } })
    wrapper.getComponent(OpenAILoginFlowPanel).vm.$emit('submit-credentials', credentials)
    expect(wrapper.emitted('submit-credentials')?.[1]).toEqual(['create:1:2', credentials])
  })

  it('isolates credential, OTP and workspace inputs when switching creation tasks', async () => {
    const state = makeState({
      mode: 'create', taskKey: 'create:3:1', accountId: undefined,
      otpSessionId: 'same-session', credentialsChallenge: { session_id: 'same-session' }
    })
    const wrapper = mountModal(state)
    const panel = wrapper.getComponent(OpenAILoginFlowPanel).vm
    await wrapper.get('[data-testid="openai-password-email"]').setValue('one@example.com')
    await wrapper.get('[data-testid="openai-password-input"]').setValue('DemoPassword')
    await wrapper.get('[data-testid="openai-totp-secret"]').setValue('JBSWY3DPEHPK3PXP')
    await wrapper.get('input[placeholder="admin.accounts.openaiLogin.manualOtp.placeholder"]').setValue('123456')
    await wrapper.get('input[type="radio"][value="ws-personal"]').setValue()

    await wrapper.setProps({ state: { ...state, taskKey: 'create:3:2', accountName: 'two@example.com' } })
    expect(wrapper.getComponent(OpenAILoginFlowPanel).vm).not.toBe(panel)
    for (const selector of ['[data-testid="openai-password-email"]', '[data-testid="openai-password-input"]', '[data-testid="openai-totp-secret"]', 'input[placeholder="admin.accounts.openaiLogin.manualOtp.placeholder"]']) {
      expect((wrapper.get(selector).element as HTMLInputElement).value).toBe('')
    }
    expect((wrapper.get('input[type="radio"]:checked').element as HTMLInputElement).value).toBe('ws-team')
    await wrapper.get('[data-testid="openai-login-workspace-submit"]').trigger('click')
    expect(wrapper.emitted('submit-workspace')).toEqual([['create:3:2', 'ws-team']])
  })

  it('shows unconfirmed results with a review status rather than success or failure', async () => {
    const wrapper = mountModal(makeState({
      mode: 'create', taskKey: 'create:4:1', accountId: undefined,
      status: 'unknown', logs: [], workspaceSessionId: undefined, workspaces: undefined
    }))
    const panel = wrapper.getComponent(OpenAILoginFlowPanel)
    expect(panel.props('status')).toBe('canceled')
    expect(panel.props('statusLabel')).toBe('admin.accounts.openaiLogin.batchCreate.unknown')
    expect(panel.props('currentMessage')).toContain('admin.accounts.openaiLogin.batchCreate.unknownHint')
    expect(panel.props('statusIconClass')).toBe('text-amber-500')
    await wrapper.get('[data-test="base-dialog-close"]').trigger('click')
    expect(wrapper.emitted('close')).toEqual([[]])
  })

  it('shows submission state and errors for manual fallback actions', () => {
    const wrapper = mountModal(makeState({
      otpSessionId: 'sess-otp',
      otpSubmitting: true,
      otpError: 'OTP failed',
      workspaceSubmitting: true,
      workspaceError: 'Workspace failed'
    }))

    expect(wrapper.get('[data-testid="openai-login-otp-submit"]').attributes('disabled')).toBeDefined()
    expect(wrapper.get('[data-testid="openai-login-workspace-submit"]').attributes('disabled')).toBeDefined()
    expect(wrapper.text()).toContain('OTP failed')
    expect(wrapper.text()).toContain('Workspace failed')
  })
})
