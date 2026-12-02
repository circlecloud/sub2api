import { mount } from '@vue/test-utils'
import { describe, expect, it, vi } from 'vitest'

import OpenAILoginFlowPanel from '../OpenAILoginFlowPanel.vue'
import zhAccounts from '@/i18n/locales/zh/admin/accounts'
import enAccounts from '@/i18n/locales/en/admin/accounts'

const locale = vi.hoisted(() => ({ value: 'zh' }))

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string, params?: Record<string, string | number>) => key === 'admin.accounts.openaiLogin.workspace.personalAccount'
        ? (locale.value === 'zh' ? zhAccounts : enAccounts).accounts.openaiLogin.workspace.personalAccount
        : params ? `${key}:${JSON.stringify(params)}` : key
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

describe('OpenAILoginFlowPanel', () => {
  it.each([['zh', '个人账号'], ['en', 'Personal account']])('renders personal account labels and workspace names as text in %s and preserves IDs', async (language, personalLabel) => {
    locale.value = language
    const wrapper = mount(OpenAILoginFlowPanel, {
      props: {
        status: 'running', statusLabel: 'Running', statusIcon: 'refresh', statusIconClass: '',
        currentMessage: '', errorMessage: '', logs: [], showOTPInput: false, otpSubmitting: false, otpError: '',
        showWorkspaceInput: true, selectedWorkspaceId: ' id-with-spaces ', workspaceSubmitting: false, workspaceError: '',
        workspaceOptions: [
          { id: 'first', name: '  Team A  ', profile_picture_alt_text: 'Alternate', kind: 'personal' },
          { id: 'alternate', name: null, profile_picture_alt_text: '  Techno Hochberg  ', kind: 'personal' },
          { id: 'alternate-blank', name: ' \t ', profile_picture_alt_text: '  Alternate Name  ', kind: 'personal' },
          { id: 'personal', name: ' \t ', profile_picture_alt_text: null, kind: 'personal', display_name: 'Ignored', email: 'ignored@example.com' },
          { id: 'personal-null', name: null, profile_picture_alt_text: null, kind: 'personal' },
          { id: 'personal-blank', name: '', profile_picture_alt_text: ' \t ', kind: 'personal' },
          { id: 'personal-missing', kind: 'personal' },
          { id: 'organization', name: '  Organization  ', profile_picture_alt_text: 'Ignored', kind: 'organization' },
          { id: 'organization-alt', name: null, profile_picture_alt_text: '  Organization Alt  ', kind: 'organization' },
          { id: 'display', name: '', profile_picture_alt_text: '  ', kind: 'organization', display_name: '  Display Name  ', email: 'email@example.com' },
          { id: 'email', name: null, display_name: '  ', email: '  address@example.com  ' },
          { id: ' id-with-spaces ', name: ' ', profile_picture_alt_text: ' ', display_name: null, email: null },
          { id: 'missing' },
          { id: 'null', kind: null, name: null, profile_picture_alt_text: null, display_name: null, email: null },
          { id: 'markup', name: '<img src=x onerror=alert(1)>', kind: 'personal' },
          { id: 'alt-markup', profile_picture_alt_text: '<script>alert(1)</script>', kind: 'personal' }
        ]
      },
      slots: { 'workspace-actions': '<label data-test="workspace-action">Batch action</label>' }
    })
    const names = wrapper.findAll('label > span.flex-1').map((node) => node.text())
    expect(names).toEqual([
      `Team A (${personalLabel})`,
      `Techno Hochberg (${personalLabel})`,
      `Alternate Name (${personalLabel})`,
      personalLabel,
      personalLabel,
      personalLabel,
      personalLabel,
      'Organization',
      'Organization Alt',
      'Display Name',
      'address@example.com',
      'id-with-spaces',
      'missing',
      'null',
      `<img src=x onerror=alert(1)> (${personalLabel})`,
      `<script>alert(1)</script> (${personalLabel})`
    ])
    expect((wrapper.get('input[type="radio"]:checked').element as HTMLInputElement).value).toBe(' id-with-spaces ')
    expect(wrapper.find('img').exists()).toBe(false)
    expect(wrapper.find('script').exists()).toBe(false)
    expect(wrapper.get('[data-test="workspace-action"]').element.parentElement).toBe(wrapper.get('[data-testid="openai-login-workspace-submit"]').element.parentElement)
    await wrapper.get('input[value="markup"]').setValue(true)
    expect(wrapper.emitted('update:selectedWorkspaceId')).toEqual([['markup']])
  })

  it('renders controlled OTP, workspace, and flow logs', async () => {
    const wrapper = mount(OpenAILoginFlowPanel, {
      props: {
        status: 'running',
        statusLabel: 'Running',
        statusIcon: 'refresh',
        statusIconClass: 'animate-spin text-blue-500',
        currentMessage: 'Waiting for OTP',
        errorMessage: '',
        logs: [
          {
            type: 'request',
            phase: 'otp',
            method: 'GET',
            url: 'https://auth.openai.com/email-otp/send?client_id=secret',
            request: { email: 'user@example.com' }
          }
        ],
        showOTPInput: true,
        otpSubmitting: false,
        otpError: '',
        showWorkspaceInput: true,
        workspaceOptions: [
          { id: 'ws-personal', name: 'Personal' },
          { id: 'ws-team', name: 'Team' }
        ],
        selectedWorkspaceId: 'ws-team',
        workspaceSubmitting: false,
        workspaceError: ''
      }
    })

    expect(wrapper.text()).toContain('Running')
    expect(wrapper.text()).toContain('Waiting for OTP')
    expect(wrapper.find('input[placeholder="admin.accounts.openaiLogin.manualOtp.placeholder"]').exists()).toBe(true)
    expect(wrapper.text()).toContain('Personal')
    expect(wrapper.text()).toContain('Team')
    expect(wrapper.text()).toContain('GET /email-otp/send')
    expect(wrapper.text()).toContain('https://auth.openai.com/email-otp/send?client_id=secret')

    const otpInput = wrapper.find('input[placeholder="admin.accounts.openaiLogin.manualOtp.placeholder"]')
    await otpInput.setValue('123456')
    await wrapper.get('[data-testid="openai-login-otp-submit"]').trigger('click')
    expect(wrapper.emitted('submit-otp')).toEqual([['123456']])

    await wrapper.setProps({ showOTPInput: false })
    await wrapper.setProps({ showOTPInput: true })
    expect((wrapper.get('input[placeholder="admin.accounts.openaiLogin.manualOtp.placeholder"]').element as HTMLInputElement).value).toBe('')

    await wrapper.get('input[value="ws-personal"]').setValue(true)
    expect(wrapper.emitted('update:selectedWorkspaceId')).toEqual([['ws-personal']])
    await wrapper.get('[data-testid="openai-login-workspace-submit"]').trigger('click')
    expect(wrapper.emitted('submit-workspace')).toEqual([[]])
  })
})
