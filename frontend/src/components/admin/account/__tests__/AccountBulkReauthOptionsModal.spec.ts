import { flushPromises, mount } from '@vue/test-utils'
import { describe, expect, it, vi, beforeEach } from 'vitest'

import AccountBulkReauthOptionsModal from '../AccountBulkReauthOptionsModal.vue'
import type { OpenAILoginCreateSettings } from '@/composables/useOpenAILogin'

const { listProvidersMock } = vi.hoisted(() => ({
  listProvidersMock: vi.fn()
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

vi.mock('@/api/admin/mailServices', () => ({
  default: {},
  listProviders: listProvidersMock
}))

vi.mock('@/components/common/ProxySelector.vue', () => ({
  default: {
    template: `
      <div data-test="bulk-reauth-proxy-selector" :data-model-value="modelValue ?? ''" :data-null-label="nullLabel">
        <button type="button" data-test="bulk-reauth-select-proxy" @click="$emit('update:modelValue', 9)">select proxy</button>
        <button type="button" data-test="bulk-reauth-clear-proxy" @click="$emit('update:modelValue', null)">clear proxy</button>
      </div>
    `,
    props: ['modelValue', 'proxies', 'nullLabel'],
    emits: ['update:modelValue']
  }
}))

const BaseDialogStub = {
  template: '<section v-if="show" data-test="base-dialog" :data-title="title"><slot /><footer><slot name="footer" /></footer></section>',
  props: ['show', 'title'],
  emits: ['close']
}

const ProxySelectorStub = {
  template: `
    <div data-test="bulk-reauth-proxy-selector" :data-model-value="modelValue ?? ''" :data-null-label="nullLabel">
      <button type="button" data-test="bulk-reauth-select-proxy" @click="$emit('update:modelValue', 9)">select proxy</button>
      <button type="button" data-test="bulk-reauth-clear-proxy" @click="$emit('update:modelValue', null)">clear proxy</button>
    </div>
  `,
  props: ['modelValue', 'proxies', 'nullLabel'],
  emits: ['update:modelValue']
}

const createSettings: OpenAILoginCreateSettings = {
  mode: 'create-login',
  name: 'Shared account name',
  mail_provider_id: 12,
  proxy_id: 4,
  oauth_proxy_id: 9,
  concurrency: 17,
  priority: 3,
  group_ids: [1, 2]
}
const credentialLine = 'one@example.com----  Demo----Password  ----JBSWY3DPEHPK3PXP'

const mountModal = (props: Record<string, unknown> = {}) => mount(AccountBulkReauthOptionsModal, {
  props: {
    show: true,
    scopeLabel: '筛选结果 3 个账号',
    targetCount: 3,
    proxies: [{ id: 9, name: 'Proxy 9', protocol: 'http', host: 'proxy.local', port: 8080, enabled: true }],
    defaultConcurrency: 5,
    maxConcurrency: 10,
    ...props
  },
  global: {
    stubs: {
      BaseDialog: BaseDialogStub,
      ProxySelector: ProxySelectorStub
    }
  }
})

describe('AccountBulkReauthOptionsModal', () => {
  beforeEach(() => {
    listProvidersMock.mockReset()
    listProvidersMock.mockResolvedValue([
      { id: 1, name: 'Provider A', enabled: true, is_default: false, type: 'inbucket', config: {}, created_at: '', updated_at: '' },
      { id: 2, name: 'Provider B', enabled: true, is_default: true, type: 'inbucket', config: {}, created_at: '', updated_at: '' },
      { id: 3, name: 'Disabled', enabled: false, is_default: false, type: 'inbucket', config: {}, created_at: '', updated_at: '' }
    ])
  })

  it('starts password reauthorization without a mail provider or shared account secrets', async () => {
    listProvidersMock.mockResolvedValue([])
    const wrapper = mountModal()
    await flushPromises()
    expect(wrapper.get('[data-test="base-dialog"]').attributes('data-title')).toBe('admin.accounts.bulkReauth.title')
    expect(wrapper.get('[data-test="bulk-reauth-description"]').text()).toContain('admin.accounts.bulkReauth.description:')
    await wrapper.get('[data-test="bulk-reauth-login-method"]').setValue('password_totp')
    expect(wrapper.get('[data-test="base-dialog"]').attributes('data-title')).toBe('admin.accounts.openaiLogin.passwordTotp.bulkTitle')
    expect(wrapper.get('[data-test="bulk-reauth-description"]').text()).toContain('admin.accounts.openaiLogin.passwordTotp.bulkDescription:')
    expect(wrapper.get('[data-test="bulk-reauth-start"]').text()).toBe('admin.accounts.bulkReauth.confirm')
    expect(wrapper.find('[data-test="bulk-reauth-mail-provider-select"]').exists()).toBe(false)
    expect(wrapper.find('input[type="password"]').exists()).toBe(false)
    await wrapper.get('[data-test="bulk-reauth-start"]').trigger('click')
    expect(wrapper.emitted('confirm')?.[0]?.[0]).toEqual({ loginMethod: 'password_totp', mailProviderId: null, oauthProxyId: null, concurrency: 5 })
  })

  it('uses 50 as the default max concurrency', async () => {
    const wrapper = mountModal({ maxConcurrency: undefined })
    await flushPromises()

    const input = wrapper.get('[data-test="bulk-reauth-concurrency-input"]').element as HTMLInputElement
    expect(input.max).toBe('50')
    expect(wrapper.text()).toContain('"max":50')
  })

  it('loads enabled mail providers and selects the default provider', async () => {
    const wrapper = mountModal()
    await flushPromises()

    expect(listProvidersMock).toHaveBeenCalledTimes(1)
    expect(wrapper.get('[data-test="bulk-reauth-description"]').text()).toContain('admin.accounts.bulkReauth.description')
    expect(wrapper.get('[data-test="bulk-reauth-scope-label"]').text()).toContain('筛选结果 3 个账号')
    const select = wrapper.get('[data-test="bulk-reauth-mail-provider-select"]').element as HTMLSelectElement
    expect(select.value).toBe('2')
    expect(wrapper.text()).toContain('Provider A')
    expect(wrapper.text()).toContain('Provider B')
    expect(wrapper.text()).not.toContain('Disabled')
    expect(wrapper.get('[data-test="bulk-reauth-human-action-hint"]').text()).toContain('admin.accounts.bulkReauth.humanActionHint')
  })

  it('emits the selected provider, proxy and concurrency when confirmed', async () => {
    const wrapper = mountModal()
    await flushPromises()

    await wrapper.get('[data-test="bulk-reauth-mail-provider-select"]').setValue('1')
    await wrapper.get('[data-test="bulk-reauth-select-proxy"]').trigger('click')
    await wrapper.get('[data-test="bulk-reauth-concurrency-input"]').setValue('8')
    await wrapper.get('[data-test="bulk-reauth-start"]').trigger('click')

    expect(wrapper.emitted('confirm')?.[0]).toEqual([{ mailProviderId: 1, oauthProxyId: 9, concurrency: 8 }])
  })

  it.each([
    ['create-login', 'webOperation'],
    ['create-oauth', 'oauthOperation']
  ] as const)('reuses create settings for %s with independent scheduling defaults', async (mode, operation) => {
    const wrapper = mountModal({ mode: 'create', targetCount: 0, createSettings: { ...createSettings, mode }, maxConcurrency: undefined })
    await flushPromises()

    expect(wrapper.get('[data-test="base-dialog"]').attributes('data-title')).toBe('admin.accounts.openaiLogin.batchCreate.title')
    expect(wrapper.get('[data-test="bulk-reauth-action-label"]').text()).toBe(`admin.accounts.openaiLogin.batchCreate.${operation}`)
    expect(wrapper.get('[data-test="bulk-create-settings-summary"]').text()).toContain('"concurrency":17,"priority":3,"groups":2')
    expect(wrapper.find('[data-test="bulk-reauth-login-method"]').exists()).toBe(false)
    expect(wrapper.find('[data-test="bulk-reauth-mail-provider-select"]').exists()).toBe(false)
    expect(wrapper.get('[data-test="bulk-create-login-method"]').text()).toBe('admin.accounts.openaiLogin.passwordTotp.method')
    expect(listProvidersMock).not.toHaveBeenCalled()
    expect(wrapper.get('[data-test="bulk-reauth-proxy-selector"]').attributes('data-model-value')).toBe('9')
    expect((wrapper.get('[data-test="bulk-reauth-concurrency-input"]').element as HTMLInputElement).value).toBe('5')
    expect(wrapper.get('[data-test="bulk-reauth-concurrency-input"]').attributes('max')).toBe('50')
    expect(wrapper.get('[data-test="bulk-reauth-start"]').attributes('disabled')).toBeDefined()
  })

  it('previews only line numbers and emails, and submits credentials only on confirm', async () => {
    const wrapper = mountModal({ mode: 'create', targetCount: 0, createSettings })
    await wrapper.get('[data-test="bulk-create-credentials"]').setValue(`\r\n${credentialLine}\r\ntwo@example.com----SecondPassword----GEZDGNBVGY3TQOJQ`)

    const preview = wrapper.get('[data-test="bulk-create-preview"]')
    expect(preview.findAll('[data-test="bulk-create-preview-row"]')).toHaveLength(2)
    expect(preview.text()).toContain('one@example.com')
    expect(preview.text()).toContain('two@example.com')
    expect(preview.text()).not.toContain('Demo')
    expect(preview.text()).not.toContain('SecondPassword')
    expect(preview.text()).not.toContain('JBSWY3DPEHPK3PXP')
    expect(preview.text()).not.toContain('GEZDGNBVGY3TQOJQ')
    expect(wrapper.emitted('confirm')).toBeUndefined()
    await wrapper.get('[data-test="bulk-reauth-clear-proxy"]').trigger('click')
    await wrapper.get('[data-test="bulk-reauth-concurrency-input"]').setValue('8')
    await wrapper.get('[data-test="bulk-reauth-start"]').trigger('click')

    expect(wrapper.emitted('confirm')).toEqual([[{
      mode: 'create', loginMethod: 'password_totp', mailProviderId: 12, oauthProxyId: null, concurrency: 8,
      rows: [
        { line: 2, email: 'one@example.com', password: '  Demo----Password  ', totp_secret: 'JBSWY3DPEHPK3PXP', totp_mode: 'auto' },
        { line: 3, email: 'two@example.com', password: 'SecondPassword', totp_secret: 'GEZDGNBVGY3TQOJQ', totp_mode: 'auto' }
      ]
    }]])
    expect(createSettings.concurrency).toBe(17)
    await wrapper.setProps({ show: false })
    await wrapper.setProps({ show: true })
    expect((wrapper.get('[data-test="bulk-create-credentials"]').element as HTMLTextAreaElement).value).toBe('')
    expect(wrapper.find('[data-test="bulk-create-preview"]').exists()).toBe(false)
  })

  it('reports original invalid line numbers without showing their credentials', async () => {
    const wrapper = mountModal({ mode: 'create', targetCount: 0, createSettings })
    await wrapper.get('[data-test="bulk-create-credentials"]').setValue(`${credentialLine}\n\nONE@example.com----DuplicatePassword----GEZDGNBVGY3TQOJQ\ninvalid----SecretValue----SECRET`)

    const errors = wrapper.findAll('[data-test="bulk-create-input-error"]')
    expect(errors).toHaveLength(2)
    expect(errors[0].text()).toContain('"line":3')
    expect(errors[0].text()).toContain('batchCreate.errors.duplicate')
    expect(errors[1].text()).toContain('"line":4')
    expect(errors[1].text()).toContain('batchCreate.errors.email')
    expect(wrapper.get('[data-test="bulk-create-preview"]').text()).not.toContain('DuplicatePassword')
    expect(wrapper.get('[data-test="bulk-create-preview"]').text()).not.toContain('SecretValue')
    expect(wrapper.get('[data-test="bulk-reauth-start"]').attributes('disabled')).toBeDefined()
    await wrapper.get('[data-test="bulk-reauth-start"]').trigger('click')
    expect(wrapper.emitted('confirm')).toBeUndefined()
  })

  it.each([[99, 50], [0, 1]])('clamps creation batch concurrency %s to %s', async (input, expected) => {
    const wrapper = mountModal({ mode: 'create', createSettings, maxConcurrency: undefined })
    await wrapper.get('[data-test="bulk-create-credentials"]').setValue(credentialLine)
    await wrapper.get('[data-test="bulk-reauth-concurrency-input"]').setValue(String(input))
    await wrapper.get('[data-test="bulk-reauth-start"]').trigger('click')
    expect(wrapper.emitted('confirm')?.[0]?.[0]).toMatchObject({ concurrency: expected })
  })

  it('clears creation input on cancellation and restores the reauthorization controls', async () => {
    const wrapper = mountModal({ mode: 'create', createSettings })
    await wrapper.get('[data-test="bulk-create-credentials"]').setValue(credentialLine)
    await wrapper.get('[data-test="bulk-reauth-cancel"]').trigger('click')
    expect(wrapper.emitted('close')).toEqual([[]])
    expect(wrapper.emitted('confirm')).toBeUndefined()
    expect((wrapper.get('[data-test="bulk-create-credentials"]').element as HTMLTextAreaElement).value).toBe('')
    await wrapper.setProps({ show: false })
    await wrapper.setProps({ show: true, mode: 'reauth', createSettings: undefined })
    await flushPromises()
    expect(wrapper.find('[data-test="bulk-create-credentials"]').exists()).toBe(false)
    expect(wrapper.get('[data-test="bulk-reauth-login-method"]').element).toBeInstanceOf(HTMLSelectElement)
    expect((wrapper.get('[data-test="bulk-reauth-mail-provider-select"]').element as HTMLSelectElement).value).toBe('2')
    expect(wrapper.get('[data-test="bulk-reauth-proxy-selector"]').attributes('data-model-value')).toBe('')
  })

  it('disables confirm when there is no enabled provider and emits close', async () => {
    listProvidersMock.mockResolvedValueOnce([])
    const wrapper = mountModal()
    await flushPromises()

    expect(wrapper.get('[data-test="bulk-reauth-start"]').attributes('disabled')).toBeDefined()
    await wrapper.get('[data-test="bulk-reauth-cancel"]').trigger('click')
    expect(wrapper.emitted('close')).toHaveLength(1)
  })
})
