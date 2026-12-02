import { mount } from '@vue/test-utils'
import { describe, expect, it, vi } from 'vitest'
import AccountBulkLoginCredentialForm from '../AccountBulkLoginCredentialForm.vue'
import type { Mailbox } from '@/api/admin/mailServices'

vi.mock('@/api/client', () => ({ apiClient: { post: vi.fn() } }))
vi.mock('vue-i18n', () => ({
  useI18n: () => ({ t: (key: string, params?: Record<string, unknown>) => params ? `${key}:${JSON.stringify(params)}` : key })
}))

const line = 'one@example.com----  Demo----Password  ----JBSWY3DPEHPK3PXP'

const mountForm = (modelValue = '', concurrency: number | string = 5) => mount(AccountBulkLoginCredentialForm, {
  props: { modelValue, concurrency }
})

describe('AccountBulkLoginCredentialForm', () => {
  it('uses the shared parser and exposes only safe preview content before submission', () => {
    const wrapper = mountForm(`\n${line}`, 99)
    expect(wrapper.vm.valid).toBe(true)
    expect(wrapper.vm.count).toBe(1)
    const preview = wrapper.get('[data-test="bulk-create-preview"]')
    expect(preview.text()).toContain('one@example.com')
    expect(preview.text()).not.toContain('Demo')
    expect(preview.text()).not.toContain('JBSWY3DPEHPK3PXP')
    expect(wrapper.emitted('update:modelValue')).toBeUndefined()
    expect(wrapper.vm.getSubmission()).toEqual({
      rows: [{ line: 2, email: 'one@example.com', password: '  Demo----Password  ', totp_secret: 'JBSWY3DPEHPK3PXP', totp_mode: 'auto' }],
      concurrency: 50
    })
    expect(wrapper.emitted('update:concurrency')).toEqual([[50]])
  })

  it.each(['', 'invalid', `${line}\nONE@example.com----OtherPassword----SECRET`])('rejects an empty or invalid batch without exposing credentials', (text) => {
    const wrapper = mountForm(text)
    expect(wrapper.vm.valid).toBe(false)
    expect(wrapper.vm.getSubmission()).toBeNull()
    expect(wrapper.text()).not.toContain('OtherPassword')
  })

  it.each([[0, 1], [1, 1], [50, 50], [99, 50], ['invalid', 5], ['6.9', 6]])('accepts email-only rows and normalizes batch concurrency %s to %s', (concurrency, expected) => {
    const wrapper = mount(AccountBulkLoginCredentialForm, {
      props: { modelValue: ' \n first@example.com \nsecond@example.com', concurrency: concurrency!, loginMethod: 'email_otp' }
    })
    expect(wrapper.vm.getSubmission()).toEqual({
      rows: [{ line: 2, email: 'first@example.com' }, { line: 3, email: 'second@example.com' }], concurrency: expected
    })
    expect(wrapper.text()).toContain('admin.accounts.openaiLogin.batchCreate.emailInputLabel')
    expect(wrapper.text()).toContain('admin.accounts.openaiLogin.batchCreate.emailConcurrencyHint')
  })

  it.each(['', 'invalid', 'one@example.com\nONE@example.com', line])('blocks invalid email batches with safe errors: %s', (modelValue) => {
    const wrapper = mount(AccountBulkLoginCredentialForm, { props: { modelValue, concurrency: 5, loginMethod: 'email_otp' } })
    expect(wrapper.vm.valid).toBe(false)
    expect(wrapper.vm.getSubmission()).toBeNull()
    expect(wrapper.text()).not.toContain('Demo')
    expect(wrapper.text()).not.toContain('JBSWY3DPEHPK3PXP')
  })

  it.each(['outlook', 'imap'])('matches eligible %s mailboxes and recalculates IDs after provider changes', async (providerType) => {
    const mailbox: Mailbox = { id: 10, provider_id: 1, email: 'first@example.com', mailbox: 'first', status: 'active', credentials_configured: true, created_at: '', updated_at: '' }
    const wrapper = mount(AccountBulkLoginCredentialForm, { props: {
      modelValue: 'FIRST@example.com', concurrency: 5, loginMethod: 'email_otp', providerType, mailboxes: [mailbox]
    } })
    expect(wrapper.vm.getSubmission()?.rows).toEqual([{ line: 1, email: 'FIRST@example.com', mailbox_id: 10 }])
    await wrapper.setProps({ loadingMail: true, mailboxes: [] })
    expect(wrapper.vm.getSubmission()).toBeNull()
    expect(wrapper.find('[data-test="bulk-create-input-error"]').exists()).toBe(false)
    await wrapper.setProps({ loadingMail: false, providerType: providerType === 'imap' ? 'outlook' : 'imap', mailboxes: [{ ...mailbox, id: 20, provider_id: 2 }] })
    expect(wrapper.vm.getSubmission()?.rows).toEqual([{ line: 1, email: 'FIRST@example.com', mailbox_id: 20 }])
    for (const changed of [{ credentials_configured: false }, { status: 'disabled' as const }, { bound_account_id: 99 }]) {
      await wrapper.setProps({ mailboxes: [{ ...mailbox, ...changed }] })
      expect(wrapper.vm.getSubmission()).toBeNull()
      expect(wrapper.get('[data-test="bulk-create-input-error"]').text()).toContain('batchCreate.errors.mailbox')
    }
    await wrapper.setProps({ providerType: 'inbucket', mailboxes: [] })
    expect(wrapper.vm.getSubmission()?.rows).toEqual([{ line: 1, email: 'FIRST@example.com' }])
  })

  it('leaves credential verification to login and normalizes scheduling independently', () => {
    const wrapper = mountForm('one@example.com----DemoPassword----backend-checks-this', 0)
    expect(wrapper.vm.valid).toBe(true)
    expect(wrapper.vm.getSubmission()).toMatchObject({ concurrency: 1 })
    expect(wrapper.get('[data-test="bulk-reauth-concurrency-input"]').attributes('max')).toBe('50')
  })
})
