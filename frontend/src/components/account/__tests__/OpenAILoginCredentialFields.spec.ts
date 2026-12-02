import { describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import OpenAILoginCredentialFields from '../OpenAILoginCredentialFields.vue'

vi.mock('@/api/client', () => ({ apiClient: { post: vi.fn() } }))
vi.mock('vue-i18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))

describe('OpenAILoginCredentialFields', () => {
  it('shows presence without recovering stored secrets', () => {
    const wrapper = mount(OpenAILoginCredentialFields, { props: {
      modelValue: {}, existing: true, presence: { has_password: true, has_totp_secret: true }
    } })
    for (const selector of ['openai-password-input', 'openai-totp-secret']) {
      const input = wrapper.get(`[data-testid="${selector}"]`)
      expect((input.element as HTMLInputElement).value).toBe('')
      expect(input.attributes('placeholder')).toContain('saved')
      expect(input.attributes('type')).toBe('password')
    }
    expect(wrapper.text()).toContain('saveExisting')
    expect(wrapper.find('input[type="checkbox"]').exists()).toBe(false)
  })

  it('preserves password whitespace and clears identity secrets when email changes', async () => {
    const wrapper = mount(OpenAILoginCredentialFields, { props: {
      modelValue: { email: 'first@example.com', password: 'old', totp_secret: 'OLD', totp_mode: 'auto' }
    } })
    await wrapper.get('[data-testid="openai-password-input"]').setValue('  password  ')
    expect(wrapper.emitted('update:modelValue')?.[0]?.[0]).toMatchObject({ password: '  password  ' })
    await wrapper.get('[data-testid="openai-password-email"]').setValue('second@example.com')
    expect(wrapper.emitted('update:modelValue')?.[1]?.[0]).toMatchObject({ email: 'second@example.com', password: '', totp_secret: '' })
  })

  it.each([',', '----'])('fills credentials from %s-separated input and clears the raw email DOM value', async (separator) => {
    const wrapper = mount(OpenAILoginCredentialFields, { props: { modelValue: { totp_mode: 'manual' } } })
    const input = wrapper.get('[data-testid="openai-password-email"]')
    await input.setValue(`person@example.com${separator}  pass${separator}word  ${separator}JBSWY3DPEHPK3PXP`)
    expect(wrapper.emitted('update:modelValue')).toEqual([[{
      email: 'person@example.com', password: `  pass${separator}word  `,
      totp_secret: 'JBSWY3DPEHPK3PXP', totp_mode: 'auto'
    }]])
    expect((input.element as HTMLInputElement).value).toBe('person@example.com')
  })

  it.each([',', '----'])('handles %s-separated paste without inserting secrets into the email field', async (separator) => {
    const wrapper = mount(OpenAILoginCredentialFields, { props: { modelValue: {} } })
    const input = wrapper.get('[data-testid="openai-password-email"]')
    const event = new Event('paste', { bubbles: true, cancelable: true })
    Object.defineProperty(event, 'clipboardData', { value: { getData: () => `person@example.com${separator}  password  ${separator}SECRET` } })
    input.element.dispatchEvent(event)
    expect(event.defaultPrevented).toBe(true)
    expect((input.element as HTMLInputElement).value).toBe('person@example.com')
    expect(wrapper.emitted('update:modelValue')?.[0]?.[0]).toMatchObject({ email: 'person@example.com', password: '  password  ', totp_secret: 'SECRET', totp_mode: 'auto' })
  })

  it('keeps ordinary email input unchanged and leaves native email paste alone', async () => {
    const wrapper = mount(OpenAILoginCredentialFields, { props: { modelValue: {} } })
    const input = wrapper.get('[data-testid="openai-password-email"]')
    await input.setValue('person@example.com')
    expect(wrapper.emitted('update:modelValue')?.[0]?.[0]).toEqual({ email: 'person@example.com', password: '', totp_secret: '' })
    const event = new Event('paste', { bubbles: true, cancelable: true })
    Object.defineProperty(event, 'clipboardData', { value: { getData: () => 'person@example.com' } })
    input.element.dispatchEvent(event)
    expect(event.defaultPrevented).toBe(false)
    expect(wrapper.emitted('update:modelValue')).toHaveLength(1)
  })

  it.each([
    'person@example.com----password----',
    'invalid-email----password----secret',
    'person@example.com----password----secret\r\nother@example.com----password----secret'
  ])('leaves incomplete or multiline credential paste to the input without emitting credentials', (value) => {
    const wrapper = mount(OpenAILoginCredentialFields, { props: { modelValue: {} } })
    const input = wrapper.get('[data-testid="openai-password-email"]')
    const event = new Event('paste', { bubbles: true, cancelable: true })
    Object.defineProperty(event, 'clipboardData', { value: { getData: () => value } })
    input.element.dispatchEvent(event)
    expect(event.defaultPrevented).toBe(false)
    expect(wrapper.emitted('update:modelValue')).toBeUndefined()
  })

  it('manual TOTP mode does not ask for a code before a challenge', () => {
    const wrapper = mount(OpenAILoginCredentialFields, { props: { modelValue: { totp_mode: 'manual' } } })
    expect(wrapper.find('[data-testid="openai-totp-secret"]').exists()).toBe(false)
    expect(wrapper.find('input[autocomplete="one-time-code"]').exists()).toBe(false)
    expect(wrapper.text()).toContain('saveNew')
  })
})
