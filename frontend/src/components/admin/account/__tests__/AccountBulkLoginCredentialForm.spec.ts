import { mount } from '@vue/test-utils'
import { describe, expect, it, vi } from 'vitest'
import AccountBulkLoginCredentialForm from '../AccountBulkLoginCredentialForm.vue'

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

  it('leaves credential verification to login and normalizes scheduling independently', () => {
    const wrapper = mountForm('one@example.com----DemoPassword----backend-checks-this', 0)
    expect(wrapper.vm.valid).toBe(true)
    expect(wrapper.vm.getSubmission()).toMatchObject({ concurrency: 1 })
    expect(wrapper.get('[data-test="bulk-reauth-concurrency-input"]').attributes('max')).toBe('50')
  })
})
