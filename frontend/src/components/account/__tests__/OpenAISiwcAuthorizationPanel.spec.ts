import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { defineComponent } from 'vue'
import type { Account, Proxy } from '@/types'
import OpenAISiwcAuthorizationPanel from '../OpenAISiwcAuthorizationPanel.vue'
import OAuthAuthorizationFlow from '../OAuthAuthorizationFlow.vue'

const api = vi.hoisted(() => ({ generate: vi.fn(), exchange: vi.fn(), importRT: vi.fn(), getById: vi.fn(), providers: vi.fn(), mailboxes: vi.fn() }))
vi.mock('@/api/admin', () => ({ adminAPI: { accounts: { generateOpenAISiwcAuthUrl: api.generate, exchangeOpenAISiwcCode: api.exchange, importOpenAISiwcRefreshToken: api.importRT, getById: api.getById } } }))
vi.mock('@/api/admin/mailServices', () => ({ listProviders: api.providers, listMailboxes: api.mailboxes }))
vi.mock('vue-i18n', async importOriginal => {
  const { default: zhAccounts } = await import('@/i18n/locales/zh/admin/accounts')
  return {
    ...await importOriginal<typeof import('vue-i18n')>(),
    useI18n: () => ({ t: (key: string) => key === 'admin.accounts.oauth.authMethod' ? zhAccounts.accounts.oauth.authMethod : key })
  }
})
vi.mock('@/composables/useClipboard', () => ({ useClipboard: () => ({ copied: false, copyToClipboard: vi.fn() }) }))

enableAutoUnmount(afterEach)
const account = (credentials: Record<string, unknown> = {}): Account => ({ id: 41, name: 'SIWC account', platform: 'openai', type: 'oauth', schedulable: false, concurrency: 10, priority: 1, proxy_id: 3, credentials: { oauth_flow: 'siwc', ...credentials }, openai_siwc_eligibility: { version: 1, eligible: credentials.siwc_authorization_status === 'authorized' } }) as Account
const proxies = [
  { id: 3, name: 'Account proxy', protocol: 'http', host: 'account.invalid', port: 8080 },
  { id: 9, name: 'Authorization proxy', protocol: 'http', host: 'authorization.invalid', port: 8080 },
  { id: 10, name: 'Direct', protocol: 'direct', host: '', port: 0 }
] as Proxy[]
const mountPanel = (credentials: Record<string, unknown> = {}, isNew = true) => mount(OpenAISiwcAuthorizationPanel, {
  props: { account: account(credentials), proxies, isNew },
  global: {
    stubs: {
      Icon: true,
      ProxySelector: defineComponent({
        name: 'ProxySelector',
        props: ['modelValue', 'proxies', 'nullLabel', 'disabled'],
        emits: ['update:modelValue'],
        template: '<select :value="modelValue ?? \'\'" :disabled="disabled" @change="$emit(\'update:modelValue\', $event.target.value === \'\' ? null : Number($event.target.value))"><option value="">{{ nullLabel }}</option><option v-for="proxy in proxies" :key="proxy.id" :value="proxy.id">{{ proxy.name }}</option></select>'
      }),
      OpenAILoginEmailCombobox: defineComponent({ props: ['modelValue'], emits: ['update:modelValue'], template: '<input data-testid="siwc-email" :value="modelValue" @input="$emit(\'update:modelValue\', $event.target.value)" />' }),
      OpenAILoginCredentialFields: defineComponent({ props: ['modelValue'], emits: ['update:modelValue'], template: '<button data-testid="fill-password" @click="$emit(\'update:modelValue\', { email: \'demo@example.invalid\', password: \'test-password\', totp_secret: \'test-secret\', totp_mode: \'manual\' })">fill</button>' }),
      OpenAILoginFlowLogModal: defineComponent({ name: 'OpenAILoginFlowLogModal', props: ['show', 'mode', 'payload', 'accountId', 'credentialsStatus'], emits: ['close', 'completed'], template: '<div />' })
    }
  }
})
beforeEach(() => {
  vi.clearAllMocks()
  api.getById.mockReset()
  api.providers.mockResolvedValue([])
  api.mailboxes.mockResolvedValue([])
  api.generate.mockResolvedValue({ auth_url: 'https://auth.openai.com/api/accounts/authorize?state=synthetic', session_id: 'synthetic-session', account_id: 41 })
  api.exchange.mockResolvedValue(account({ client_id: 'issued-test', siwc_authorization_status: 'authorized' }))
  api.importRT.mockResolvedValue(account({ client_id: 'issued-test', siwc_authorization_status: 'authorized' }))
})

describe('OpenAISiwcAuthorizationPanel', () => {
  it('keeps a correctable callback on the same session and retries without generating a link', async () => {
    api.exchange.mockRejectedValueOnce({ status: 400, code: 400, reason: 'OPENAI_SIWC_INVALID_CALLBACK', message: 'Invalid state' })
    const wrapper = mountPanel()
    await wrapper.get('input[value="manual"]').setValue(true)
    const flow = wrapper.findComponent(OAuthAuthorizationFlow)
    flow.vm.$emit('generate-url')
    await flushPromises()
    await flow.get('textarea').setValue('  incorrect callback  ')
    flow.vm.$emit('exchange-code', '  incorrect callback  ')
    await flushPromises()
    expect(api.getById).not.toHaveBeenCalled()
    expect(flow.props('sessionId')).toBe('synthetic-session')
    expect((flow.get('textarea').element as HTMLTextAreaElement).value).toBe('  incorrect callback  ')
    const corrected = 'http://127.0.0.1:1455/auth/callback?code=corrected&state=synthetic&client_id=issued-test'
    await flow.get('textarea').setValue(corrected)
    flow.vm.$emit('exchange-code', corrected)
    await flushPromises()
    expect(api.exchange).toHaveBeenLastCalledWith(41, 'synthetic-session', corrected)
    expect(api.generate).toHaveBeenCalledTimes(1)
    expect(wrapper.emitted('authorized')).toHaveLength(1)
  })

  it.each([
    { status: 400, reason: 'OPENAI_SIWC_INVALID_SESSION' },
    { status: 0, message: 'connection lost' },
    { status: 504, message: 'timeout' }
  ])('invalidates a consumed or uncertain callback link while retaining raw input: %j', async failure => {
    api.exchange.mockRejectedValueOnce(failure)
    api.getById.mockResolvedValue(account({ client_id: 'registered-after-consumption' }))
    const wrapper = mountPanel()
    await wrapper.get('input[value="manual"]').setValue(true)
    const flow = wrapper.findComponent(OAuthAuthorizationFlow)
    flow.vm.$emit('generate-url')
    await flushPromises()
    const raw = '  callback to correct  '
    await flow.get('textarea').setValue(raw)
    flow.vm.$emit('exchange-code', raw)
    await flushPromises()
    expect(flow.props('sessionId')).toBe('')
    expect(flow.props('authUrl')).toBe('')
    expect((flow.get('textarea').element as HTMLTextAreaElement).value).toBe(raw)
    if (failure.reason) expect(api.getById).not.toHaveBeenCalled()
    else expect(api.getById).toHaveBeenCalledWith(41)
  })

  it('syncs the latest persisted registration after an uncertain exchange without authorizing it', async () => {
    const persisted = account({ client_id: 'persisted-client-B', siwc_authorization_status: 'authorized' })
    api.exchange.mockRejectedValueOnce({ status: 502, code: 502, reason: 'OPENAI_SIWC_EXCHANGE_FAILED', message: 'Uncertain exchange' })
    api.getById.mockResolvedValueOnce(persisted)
    const wrapper = mountPanel({ client_id: 'original-client-A' })
    await wrapper.get('input[value="manual"]').setValue(true)
    const flow = wrapper.findComponent(OAuthAuthorizationFlow)
    flow.vm.$emit('generate-url')
    await flushPromises()
    const raw = '  callback submitted with original registration  '
    await flow.get('textarea').setValue(raw)
    flow.vm.$emit('exchange-code', raw)
    await flushPromises()
    expect(api.getById).toHaveBeenCalledWith(41)
    expect(wrapper.emitted('updated')).toEqual([[persisted]])
    expect(wrapper.emitted('authorized')).toBeUndefined()
    expect(wrapper.get('[role="alert"]').text()).toContain('Uncertain exchange')
    expect(wrapper.get('[role="alert"]').text()).toContain('admin.accounts.siwc.regenerateCallback')
    expect(flow.props('sessionId')).toBe('')
    expect(flow.props('authUrl')).toBe('')
    expect((flow.get('textarea').element as HTMLTextAreaElement).value).toBe(raw)
    await wrapper.get('input[value="refresh_token"]').setValue(true)
    expect(wrapper.get('[data-testid="siwc-client-id"]').element).toHaveProperty('value', 'persisted-client-B')
    expect(wrapper.get('[data-testid="siwc-client-id"]').attributes()).toHaveProperty('readonly')
  })

  it.each(['account', 'registration', 'type'] as const)('recovers an untrusted successful callback result with a mismatched %s and prevents replay', async mismatch => {
    const original = account({ client_id: 'original-client-A' })
    const untrusted = { ...account({ client_id: mismatch === 'registration' ? 'foreign-client' : 'original-client-A', siwc_authorization_status: 'authorized' }), id: mismatch === 'account' ? 99 : 41, type: mismatch === 'type' ? 'web' : 'oauth' } as Account
    const persisted = account({ client_id: 'persisted-client-B', siwc_authorization_status: 'pending' })
    api.exchange.mockResolvedValueOnce(untrusted)
    api.getById.mockResolvedValueOnce(persisted)
    const wrapper = mountPanel(original.credentials)
    await wrapper.get('input[value="manual"]').setValue(true)
    const flow = wrapper.findComponent(OAuthAuthorizationFlow)
    flow.vm.$emit('generate-url')
    await flushPromises()
    const raw = '  preserve callback after untrusted success  '
    await flow.get('textarea').setValue(raw)
    const submit = () => flow.findAll('button').find(button => button.text().includes('admin.accounts.siwc.validateAndCreate'))!
    await submit().trigger('click')
    await flushPromises()
    expect(api.getById).toHaveBeenCalledWith(41)
    expect(wrapper.emitted('updated')).toEqual([[persisted]])
    expect(wrapper.emitted('authorized')).toBeUndefined()
    expect(flow.props('sessionId')).toBe('')
    expect(flow.props('authUrl')).toBe('')
    expect((flow.get('textarea').element as HTMLTextAreaElement).value).toBe(raw)
    expect(submit().attributes()).toHaveProperty('disabled')
    await submit().trigger('click')
    flow.vm.$emit('exchange-code', raw)
    await flushPromises()
    expect(api.exchange).toHaveBeenCalledTimes(1)
    expect(wrapper.get('[role="alert"]').text()).toContain('admin.accounts.siwc.regenerateCallback')
  })

  it.each([
    { status: 0, code: 'ECONNABORTED', reason: 'OPENAI_SIWC_INVALID_CALLBACK', message: 'Network timeout' },
    { status: 503, code: 503, reason: 'OPENAI_SIWC_INVALID_CALLBACK', message: 'Uncertain upstream result' },
    { status: 0, code: 'ERR_NETWORK', reason: 'OPENAI_SIWC_INVALID_SESSION', message: 'Network failure' },
    { status: 504, code: 504, reason: 'OPENAI_SIWC_INVALID_SESSION', message: 'Upstream timeout' },
    { code: 400, reason: 'OPENAI_SIWC_INVALID_CALLBACK', message: 'Missing authoritative status' }
  ])('treats a session reason on an uncertain transport status as uncertain: %j', async failure => {
    const persisted = account({ client_id: 'persisted-client-B' })
    api.exchange.mockRejectedValueOnce(failure)
    api.getById.mockResolvedValueOnce(persisted)
    const wrapper = mountPanel({ client_id: 'original-client-A' })
    await wrapper.get('input[value="manual"]').setValue(true)
    const flow = wrapper.findComponent(OAuthAuthorizationFlow)
    flow.vm.$emit('generate-url')
    await flushPromises()
    const raw = '  uncertain callback input  '
    await flow.get('textarea').setValue(raw)
    flow.vm.$emit('exchange-code', raw)
    await flushPromises()
    expect(api.getById).toHaveBeenCalledWith(41)
    expect(wrapper.emitted('updated')).toEqual([[persisted]])
    expect(wrapper.emitted('authorized')).toBeUndefined()
    expect(flow.props('sessionId')).toBe('')
    expect(flow.props('authUrl')).toBe('')
    expect((flow.get('textarea').element as HTMLTextAreaElement).value).toBe(raw)
  })

  it('preserves raw input on registration changes and ignores a late uncertain reread after a new session starts', async () => {
    let reread!: (value: Account) => void
    api.exchange.mockRejectedValueOnce({ status: 502, reason: 'OPENAI_SIWC_EXCHANGE_FAILED' })
    api.getById.mockImplementationOnce(() => new Promise(resolve => { reread = resolve }))
    const wrapper = mountPanel({ client_id: 'original-client' })
    await wrapper.get('input[value="manual"]').setValue(true)
    const flow = wrapper.findComponent(OAuthAuthorizationFlow)
    flow.vm.$emit('generate-url')
    await flushPromises()
    await flow.get('textarea').setValue('  preserve raw callback  ')
    flow.vm.$emit('exchange-code', '  preserve raw callback  ')
    await flushPromises()
    expect(api.getById).toHaveBeenCalledWith(41)
    await wrapper.setProps({ account: account({ client_id: 'replacement-client' }) })
    expect((flow.get('textarea').element as HTMLTextAreaElement).value).toBe('  preserve raw callback  ')
    api.generate.mockResolvedValueOnce({ auth_url: 'https://fixture.invalid/new', session_id: 'replacement-session' })
    flow.vm.$emit('generate-url')
    await flushPromises()
    reread(account({ client_id: 'original-client', siwc_authorization_status: 'authorized' }))
    await flushPromises()
    expect(flow.props('sessionId')).toBe('replacement-session')
    expect(flow.props('authUrl')).toBe('https://fixture.invalid/new')
    expect(wrapper.emitted('updated')).toBeUndefined()
    expect(wrapper.emitted('authorized')).toBeUndefined()
  })

  it('isolates a late callback error from a different account and its fresh session', async () => {
    let reject!: (error: unknown) => void
    api.exchange.mockImplementationOnce(() => new Promise((_, fail) => { reject = fail }))
    const wrapper = mountPanel()
    await wrapper.get('input[value="manual"]').setValue(true)
    const flow = wrapper.findComponent(OAuthAuthorizationFlow)
    flow.vm.$emit('generate-url')
    await flushPromises()
    await flow.get('textarea').setValue('old callback')
    flow.vm.$emit('exchange-code', 'old callback')
    await flushPromises()
    await wrapper.setProps({ account: { ...account(), id: 42 } })
    await wrapper.get('input[value="manual"]').setValue(true)
    api.generate.mockResolvedValueOnce({ auth_url: 'https://fixture.invalid/42', session_id: 'account-42-session' })
    flow.vm.$emit('generate-url')
    await flushPromises()
    await flow.get('textarea').setValue('new account callback')
    reject({ status: 0, message: 'old interruption' })
    await flushPromises()
    expect(api.getById).not.toHaveBeenCalled()
    expect(flow.props('sessionId')).toBe('account-42-session')
    expect((flow.get('textarea').element as HTMLTextAreaElement).value).toBe('new account callback')
    expect(wrapper.find('[role="alert"]').exists()).toBe(false)
  })

  it('opts into hosted login only for an existing account and locks methods while running', async () => {
    const wrapper = mountPanel({}, false)
    await wrapper.setProps({ managed: true } as any)
    await wrapper.get('[data-testid="siwc-email"]').setValue('demo@example.invalid')
    await wrapper.get('[data-testid="siwc-login-start"]').trigger('click')
    expect(wrapper.emitted('start-login')?.[0]?.[0]).toMatchObject({ account: { id: 41 }, payload: { account_id: 41, oauth_flow: 'siwc' } })
    expect(wrapper.findComponent({ name: 'OpenAILoginFlowLogModal' }).exists()).toBe(false)
    await wrapper.setProps({ managedActive: true, managedRunning: true, managedAccountId: 41 } as any)
    expect(wrapper.findComponent(OAuthAuthorizationFlow).props('methodSelectionDisabled')).toBe(true)
    await wrapper.get('[data-testid="siwc-login-start"]').trigger('click')
    expect(wrapper.emitted('view-login')).toHaveLength(1)
    expect(wrapper.emitted('start-login')).toHaveLength(1)
  })

  it.each([undefined, 'pending', 'authorized', 'scope_insufficient', 'revoked', 'reauthorization_required', 'unknown'])('opens directly on the shared OAuth methods for status %s', status => {
    const wrapper = mountPanel({ siwc_authorization_status: status })
    expect(wrapper.element.firstElementChild).toBe(wrapper.findComponent(OAuthAuthorizationFlow).element)
    expect(wrapper.findAll('input[type="radio"]').map(input => input.attributes('value'))).toEqual(['email_otp_oauth', 'password_totp', 'manual', 'refresh_token'])
    expect(wrapper.find('[role="status"]').exists()).toBe(false)
    expect(wrapper.find('[role="alert"]').exists()).toBe(false)
    expect(wrapper.emitted('updated')).toBeUndefined()
    expect(wrapper.emitted('authorized')).toBeUndefined()
  })

  it('renders the authorization method label in Chinese', () => {
    const wrapper = mountPanel()
    expect(wrapper.findComponent(OAuthAuthorizationFlow).get('label').text()).toBe('授权方式')
  })

  it('places the shared automatic-login proxy after credentials and before the start button', async () => {
    const wrapper = mountPanel()
    const flow = wrapper.findComponent(OAuthAuthorizationFlow)
    const selector = flow.get('[data-testid="siwc-oauth-proxy-selector"]')
    expect(wrapper.findComponent({ name: 'ProxySelector' }).props()).toMatchObject({ modelValue: null, proxies, nullLabel: 'admin.accounts.openaiLogin.useAccountProxy', disabled: false })
    expect(selector.findAll('option').map(option => option.attributes('value'))).toEqual(['', '3', '9', '10'])
    expect(flow.get('[data-testid="siwc-email"]').element.compareDocumentPosition(selector.element) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    expect(selector.element.compareDocumentPosition(flow.get('[data-testid="siwc-login-start"]').element) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    await wrapper.get('input[value="password_totp"]').setValue(true)
    expect(flow.get('[data-testid="fill-password"]').element.compareDocumentPosition(flow.get('[data-testid="siwc-oauth-proxy-selector"]').element) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    for (const method of ['manual', 'refresh_token']) {
      await wrapper.get(`input[value="${method}"]`).setValue(true)
      expect(wrapper.find('[data-testid="siwc-oauth-proxy-selector"]').exists()).toBe(false)
    }
  })

  it.each((['email_otp_oauth', 'password_totp', 'manual', 'refresh_token'] as const).flatMap(method =>
    [null, 9, 10].map(proxyId => ({ method, proxyId }))
  ))('keeps automatic proxy $proxyId separate from the account proxy for $method', async ({ method, proxyId }) => {
    const wrapper = mountPanel({ client_id: 'issued-test' }, false)
    await wrapper.get('[data-testid="siwc-oauth-proxy-selector"]').setValue(proxyId === null ? '' : String(proxyId))
    await wrapper.get(`input[value="${method}"]`).setValue(true)
    const flow = wrapper.findComponent(OAuthAuthorizationFlow)

    if (method === 'manual') {
      flow.vm.$emit('generate-url')
      await flushPromises()
      expect(api.generate).toHaveBeenCalledWith(41)
      expect(wrapper.find('[data-testid="siwc-oauth-proxy-selector"]').exists()).toBe(false)
      const callback = 'http://127.0.0.1:1455/auth/callback?code=synthetic&state=synthetic&client_id=issued-test'
      flow.vm.$emit('exchange-code', callback)
      await flushPromises()
      expect(api.exchange).toHaveBeenCalledWith(41, 'synthetic-session', callback)
    } else if (method === 'refresh_token') {
      expect(wrapper.find('[data-testid="siwc-oauth-proxy-selector"]').exists()).toBe(false)
      flow.vm.$emit('validate-refresh-token', 'synthetic-refresh')
      await flushPromises()
      expect(api.importRT).toHaveBeenCalledWith({ oauth_flow: 'siwc', account_id: 41, refresh_token: 'synthetic-refresh', client_id: 'issued-test' })
    } else {
      if (method === 'password_totp') await wrapper.get('[data-testid="fill-password"]').trigger('click')
      else await wrapper.get('[data-testid="siwc-email"]').setValue('demo@example.invalid')
      await wrapper.get('[data-testid="siwc-login-start"]').trigger('click')
      const payload = wrapper.findComponent({ name: 'OpenAILoginFlowLogModal' }).props('payload')
      expect(payload).toMatchObject({ oauth_flow: 'siwc', account_id: 41, ...(method === 'password_totp' ? { login_method: 'password_totp' } : { email: 'demo@example.invalid' }) })
      if (proxyId === null) expect(payload).not.toHaveProperty('oauth_proxy_id')
      else expect(payload).toHaveProperty('oauth_proxy_id', proxyId)
      expect(payload).not.toHaveProperty('proxy_id')
    }
    expect(wrapper.props('account').proxy_id).toBe(3)
  })

  it('clears the generated session, link and callback when changing authorization methods', async () => {
    const wrapper = mountPanel()
    await wrapper.get('input[value="manual"]').setValue(true)
    const flow = wrapper.findComponent(OAuthAuthorizationFlow)
    flow.vm.$emit('generate-url')
    await flushPromises()
    const callback = 'http://127.0.0.1:1455/auth/callback?code=synthetic&state=synthetic&client_id=issued-test'
    await flow.get('textarea').setValue(callback)
    expect(flow.props('sessionId')).toBe('synthetic-session')

    await wrapper.get('input[value="email_otp_oauth"]').setValue(true)
    expect(flow.props('sessionId')).toBe('')
    expect(flow.props('authUrl')).toBe('')
    expect((flow.vm as unknown as { authCode: string }).authCode).toBe('')
    await wrapper.get('[data-testid="siwc-oauth-proxy-selector"]').setValue('9')
    await wrapper.get('input[value="manual"]').setValue(true)
    flow.vm.$emit('exchange-code', callback)
    await flushPromises()
    expect(api.exchange).not.toHaveBeenCalled()
    flow.vm.$emit('generate-url')
    await flushPromises()
    expect(api.generate).toHaveBeenLastCalledWith(41)
    await wrapper.get('input[value="refresh_token"]').setValue(true)
    expect(flow.props('sessionId')).toBe('')
    expect(flow.props('authUrl')).toBe('')
    await wrapper.get('input[value="email_otp_oauth"]').setValue(true)
    expect(wrapper.findComponent({ name: 'ProxySelector' }).props('modelValue')).toBeNull()
  })

  it('uses the account fallback after clearing an automatic-login proxy', async () => {
    const wrapper = mountPanel()
    await wrapper.get('[data-testid="siwc-oauth-proxy-selector"]').setValue('9')
    await wrapper.get('[data-testid="siwc-email"]').setValue('demo@example.invalid')
    await wrapper.get('[data-testid="siwc-login-start"]').trigger('click')
    const modal = wrapper.findComponent({ name: 'OpenAILoginFlowLogModal' })
    expect(modal.props('payload')).toHaveProperty('oauth_proxy_id', 9)
    modal.vm.$emit('close')
    await flushPromises()
    await wrapper.get('[data-testid="siwc-oauth-proxy-selector"]').setValue('')
    await wrapper.get('[data-testid="siwc-login-start"]').trigger('click')
    expect(modal.props('payload')).not.toHaveProperty('oauth_proxy_id')
    expect(modal.props('payload')).not.toHaveProperty('proxy_id')
  })

  it('ignores a pending manual-link response after switching to automatic login', async () => {
    let resolve!: (value: unknown) => void
    api.generate.mockImplementation(() => new Promise(done => { resolve = done }))
    const wrapper = mountPanel()
    await wrapper.get('input[value="manual"]').setValue(true)
    const flow = wrapper.findComponent(OAuthAuthorizationFlow)
    flow.vm.$emit('generate-url')
    await flushPromises()
    expect(flow.props('loading')).toBe(true)
    await wrapper.get('input[value="email_otp_oauth"]').setValue(true)
    expect(wrapper.findComponent({ name: 'ProxySelector' }).props('disabled')).toBe(false)
    await wrapper.get('[data-testid="siwc-oauth-proxy-selector"]').setValue('9')
    resolve({ auth_url: 'https://auth.openai.com/api/accounts/authorize?state=synthetic', session_id: 'synthetic-session' })
    await flushPromises()
    expect(flow.props('sessionId')).toBe('')
    expect(flow.props('authUrl')).toBe('')
    expect(wrapper.findComponent({ name: 'ProxySelector' }).props('modelValue')).toBe(9)
  })

  it('locks the proxy selection during automatic login and resets it for another account', async () => {
    const wrapper = mountPanel()
    const selector = wrapper.findComponent({ name: 'ProxySelector' })
    await wrapper.get('[data-testid="siwc-oauth-proxy-selector"]').setValue('9')
    await wrapper.get('[data-testid="siwc-email"]').setValue('demo@example.invalid')
    await wrapper.get('[data-testid="siwc-login-start"]').trigger('click')
    expect(selector.props('disabled')).toBe(true)
    selector.vm.$emit('update:modelValue', 10)
    await flushPromises()
    expect(selector.props('modelValue')).toBe(9)
    expect(wrapper.findComponent({ name: 'OpenAILoginFlowLogModal' }).props('payload')).toHaveProperty('oauth_proxy_id', 9)
    await wrapper.setProps({ account: { ...account(), id: 42, proxy_id: 7 } })
    expect(selector.props('modelValue')).toBeNull()
    expect(selector.props('disabled')).toBe(false)
    wrapper.findComponent(OAuthAuthorizationFlow).vm.$emit('generate-url')
    await flushPromises()
    expect(api.generate).toHaveBeenLastCalledWith(42)
  })

  it('inherits the latest account binding without sending a temporary proxy override', async () => {
    const wrapper = mountPanel({ client_id: 'issued-test' })
    await wrapper.get('input[value="manual"]').setValue(true)
    const flow = wrapper.findComponent(OAuthAuthorizationFlow)
    flow.vm.$emit('generate-url')
    await flushPromises()
    await wrapper.setProps({ account: { ...account({ client_id: 'issued-test' }), proxy_id: 7 } })
    expect(flow.props('sessionId')).toBe('')
    expect(wrapper.get('input[value="manual"]').element).toHaveProperty('checked', true)
    flow.vm.$emit('generate-url')
    await flushPromises()
    expect(api.generate).toHaveBeenLastCalledWith(41)
    flow.vm.$emit('validate-refresh-token', 'synthetic-refresh')
    await flushPromises()
    expect(api.importRT).toHaveBeenLastCalledWith({ oauth_flow: 'siwc', account_id: 41, refresh_token: 'synthetic-refresh', client_id: 'issued-test' })
  })

  it('retries manual authorization through the account proxy and clears errors on method change', async () => {
    api.generate.mockRejectedValueOnce({ message: 'Synthetic generation failure' })
    const wrapper = mountPanel()
    await wrapper.get('[data-testid="siwc-oauth-proxy-selector"]').setValue('10')
    await wrapper.get('input[value="manual"]').setValue(true)
    const flow = wrapper.findComponent(OAuthAuthorizationFlow)
    flow.vm.$emit('generate-url')
    await flushPromises()
    expect(wrapper.get('[role="alert"]').text()).toContain('Synthetic generation failure')
    expect(flow.props('authUrl')).toBe('')
    expect(wrapper.find('[data-testid="siwc-oauth-proxy-selector"]').exists()).toBe(false)
    flow.vm.$emit('generate-url')
    await flushPromises()
    expect(api.generate).toHaveBeenLastCalledWith(41)
    expect(flow.props('authUrl')).toContain('state=synthetic')
    expect(wrapper.find('[role="alert"]').exists()).toBe(false)
    api.generate.mockRejectedValueOnce({ message: 'Synthetic generation failure' })
    flow.vm.$emit('generate-url')
    await flushPromises()
    expect(wrapper.find('[role="alert"]').exists()).toBe(true)
    await wrapper.get('input[value="refresh_token"]').setValue(true)
    expect(wrapper.find('[role="alert"]').exists()).toBe(false)
  })

  it.each([true, false])('omits the empty local callback notice for manual authorization with isNew=%s', async isNew => {
    const wrapper = mountPanel({}, isNew)
    await wrapper.get('input[value="manual"]').setValue(true)
    const flow = wrapper.findComponent(OAuthAuthorizationFlow)
    expect(flow.text()).toContain('admin.accounts.oauth.openai.step2OpenUrl')
    expect(flow.find('div.border-amber-300').exists()).toBe(false)
  })

  it('releases mailbox loading when switching back to manual OTP before mailboxes arrive', async () => {
    let resolve!: (value: unknown) => void
    api.providers.mockResolvedValue([{ id: 5, name: 'Test mail', type: 'inbucket', enabled: true }])
    api.mailboxes.mockImplementation(() => new Promise(done => { resolve = done }))
    const wrapper = mountPanel()
    await flushPromises()
    await wrapper.get('[data-testid="siwc-email"]').setValue('demo@example.invalid')
    await wrapper.get('[data-testid="siwc-mail-provider"]').setValue('5')
    expect(wrapper.get('[data-testid="siwc-login-start"]').attributes()).toHaveProperty('disabled')
    await wrapper.get('[data-testid="siwc-mail-provider"]').setValue('')
    expect(wrapper.get('[data-testid="siwc-login-start"]').attributes()).not.toHaveProperty('disabled')
    resolve([])
    await flushPromises()
    expect(wrapper.get('[data-testid="siwc-login-start"]').attributes()).not.toHaveProperty('disabled')
    await wrapper.get('[data-testid="siwc-login-start"]').trigger('click')
    expect(wrapper.findComponent({ name: 'OpenAILoginFlowLogModal' }).props('payload')).not.toHaveProperty('mail_provider_id')
  })

  it('preserves the complete callback and updates the bound account', async () => {
    const wrapper = mountPanel()
    await wrapper.get('input[value="manual"]').setValue(true)
    const flow = wrapper.findComponent(OAuthAuthorizationFlow)
    flow.vm.$emit('generate-url')
    await flushPromises()
    expect(api.generate).toHaveBeenCalledWith(41)
    const callback = 'http://127.0.0.1:1455/auth/callback?code=synthetic%2Bcode&state=synthetic&iss=https%3A%2F%2Fauth.openai.com&client_id=issued-test'
    await flow.get('textarea').setValue(callback)
    expect((flow.vm as unknown as { authCode: string }).authCode).toBe(callback)
    const button = flow.findAll('button').find(item => item.text().includes('admin.accounts.siwc.validateAndCreate'))!
    await button.trigger('click')
    await flushPromises()
    expect(api.exchange).toHaveBeenCalledWith(41, 'synthetic-session', callback)
    expect(wrapper.emitted('authorized')?.[0]?.[0]).toMatchObject({ id: 41, credentials: { siwc_authorization_status: 'authorized' } })
  })

  it('reloads and locks the saved registration when exchange fails after the first callback', async () => {
    api.exchange.mockRejectedValue({ message: 'Synthetic exchange failure' })
    api.getById.mockResolvedValue(account({ client_id: 'saved-after-callback' }))
    const wrapper = mountPanel()
    const flow = wrapper.findComponent(OAuthAuthorizationFlow)
    flow.vm.$emit('generate-url')
    await flushPromises()
    flow.vm.$emit('exchange-code', 'http://127.0.0.1:1455/auth/callback?code=synthetic&state=synthetic&client_id=saved-after-callback')
    await flushPromises()
    expect(wrapper.get('[role="alert"]').text()).toContain('Synthetic exchange failure')
    await wrapper.get('input[value="refresh_token"]').setValue(true)
    expect(wrapper.get('[data-testid="siwc-client-id"]').attributes()).toHaveProperty('readonly')
    expect((wrapper.get('[data-testid="siwc-client-id"]').element as HTMLInputElement).value).toBe('saved-after-callback')
    expect(wrapper.find('[role="alert"]').exists()).toBe(false)
    expect(wrapper.emitted('authorized')).toBeUndefined()
  })

  it('preserves an authorization request and callback when the same account object is refreshed', async () => {
    let resolve!: (value: unknown) => void
    api.generate.mockImplementation(() => new Promise(done => { resolve = done }))
    const wrapper = mountPanel()
    await wrapper.get('input[value="manual"]').setValue(true)
    const flow = wrapper.findComponent(OAuthAuthorizationFlow)
    flow.vm.$emit('generate-url')
    await wrapper.setProps({ account: { ...account(), name: 'Updated name' } })
    expect(flow.props('loading')).toBe(true)
    resolve({ auth_url: 'https://auth.openai.com/api/accounts/authorize?state=synthetic', session_id: 'kept-session' })
    await flushPromises()
    expect(flow.props('loading')).toBe(false)
    expect(flow.props('sessionId')).toBe('kept-session')
    const callback = 'http://127.0.0.1:1455/auth/callback?code=synthetic&state=synthetic&client_id=issued-test'
    await flow.get('textarea').setValue(callback)
    await wrapper.setProps({ account: { ...account(), name: 'Another list refresh' } })
    expect((flow.vm as unknown as { authCode: string }).authCode).toBe(callback)
    flow.vm.$emit('exchange-code', callback)
    await flushPromises()
    expect(api.exchange).toHaveBeenCalledWith(41, 'kept-session', callback)
    expect(wrapper.emitted('authorized')).toHaveLength(1)
  })

  it('invalidates requests and releases loading when the bound account changes', async () => {
    let resolve!: (value: unknown) => void
    api.generate.mockImplementation(() => new Promise(done => { resolve = done }))
    const wrapper = mountPanel()
    const flow = wrapper.findComponent(OAuthAuthorizationFlow)
    flow.vm.$emit('generate-url')
    await wrapper.setProps({ account: { ...account(), id: 42 } })
    expect(flow.props('loading')).toBe(false)
    resolve({ auth_url: 'https://auth.openai.com/api/accounts/authorize?state=old', session_id: 'old-session' })
    await flushPromises()
    expect(flow.props('sessionId')).toBe('')
    expect(flow.props('authUrl')).toBe('')
    expect(wrapper.emitted('authorized')).toBeUndefined()
  })

  it.each(['client', 'revoked'])('ignores an old callback after the same account changes %s', async change => {
    let resolve!: (value: unknown) => void
    api.importRT.mockImplementation(() => new Promise(done => { resolve = done }))
    const wrapper = mountPanel({ client_id: 'original-registration' })
    const flow = wrapper.findComponent(OAuthAuthorizationFlow)
    flow.vm.$emit('validate-refresh-token', 'synthetic-refresh')
    await wrapper.setProps({ account: account({ client_id: change === 'client' ? 'new-registration' : 'original-registration', siwc_authorization_status: change === 'revoked' ? 'revoked' : 'pending' }) })
    resolve(account({ client_id: 'original-registration', siwc_authorization_status: 'authorized' }))
    await flushPromises()
    expect(wrapper.emitted('authorized')).toBeUndefined()
    expect(wrapper.emitted('updated')).toBeUndefined()
    expect(flow.props('loading')).toBe(false)
    wrapper.unmount()
  })

  it('rejects a registration mismatch on the same account', async () => {
    const wrapper = mountPanel({ client_id: 'own-registration' })
    wrapper.findComponent(OAuthAuthorizationFlow).vm.$emit('validate-refresh-token', 'synthetic-refresh')
    await flushPromises()
    expect(wrapper.emitted('authorized')).toBeUndefined()
    expect(wrapper.emitted('updated')).toBeUndefined()
    expect(wrapper.get('[role="alert"]').text()).toBe('admin.accounts.oauth.authFailed')
    wrapper.unmount()
  })

  it('requires a first issued client ID and locks an existing account registration', async () => {
    const wrapper = mountPanel()
    await wrapper.get('input[value="refresh_token"]').setValue(true)
    const flow = wrapper.findComponent(OAuthAuthorizationFlow)
    expect(flow.props('refreshTokenSubmitDisabled')).toBe(true)
    await wrapper.get('[data-testid="siwc-client-id"]').setValue('issued-test')
    expect(flow.props('refreshTokenSubmitDisabled')).toBe(false)
    await wrapper.setProps({ account: account({ client_id: 'own-registration' }) })
    await wrapper.get('input[value="refresh_token"]').setValue(true)
    expect(wrapper.get('[data-testid="siwc-client-id"]').attributes()).toHaveProperty('readonly')
    expect((wrapper.get('[data-testid="siwc-client-id"]').element as HTMLInputElement).value).toBe('own-registration')
    flow.vm.$emit('validate-refresh-token', 'synthetic-refresh')
    await flushPromises()
    expect(api.importRT).toHaveBeenCalledWith({ oauth_flow: 'siwc', account_id: 41, refresh_token: 'synthetic-refresh', client_id: 'own-registration' })
  })

  it('submits RT through the real component and keeps identity verification failures pending', async () => {
    const storage = vi.spyOn(Storage.prototype, 'setItem')
    api.importRT.mockRejectedValue({ reason: 'OPENAI_SIWC_MANUAL_AUTH_REQUIRED', message: 'Identity required' })
    const wrapper = mountPanel({ client_id: 'own-registration' })
    await wrapper.get('input[value="refresh_token"]').setValue(true)
    await wrapper.findComponent(OAuthAuthorizationFlow).get('textarea').setValue('synthetic-refresh')
    const submit = wrapper.findComponent(OAuthAuthorizationFlow).findAll('button').find(button => button.text().includes('admin.accounts.siwc.validateAndCreate'))!
    await submit.trigger('click')
    await flushPromises()
    expect(api.importRT).toHaveBeenCalledWith(expect.objectContaining({ refresh_token: 'synthetic-refresh', client_id: 'own-registration' }))
    expect(api.importRT.mock.calls[0][0]).not.toHaveProperty('id_token')
    expect(wrapper.text()).toContain('admin.accounts.siwc.manualAuthRequired')
    expect(wrapper.emitted('authorized')).toBeUndefined()
    expect(storage).not.toHaveBeenCalled()
    storage.mockRestore()
  })

  it.each((['manual', 'refresh_token'] as const).flatMap(method =>
    ['scope_insufficient', 'pending'].map(status => ({ method, status }))
  ))('retains the $status reason after $method completes and clears sensitive fields', async ({ method, status }) => {
    const result = account({ client_id: 'own-registration', siwc_authorization_status: status, metadata: { verified: true } })
    api.exchange.mockResolvedValue(result)
    api.importRT.mockResolvedValue(result)
    const wrapper = mountPanel({ client_id: 'own-registration' })
    await wrapper.get(`input[value="${method}"]`).setValue(true)
    const flow = wrapper.findComponent(OAuthAuthorizationFlow)
    if (method === 'manual') {
      flow.vm.$emit('generate-url')
      await flushPromises()
    }
    await flow.get('textarea').setValue(method === 'manual'
      ? 'http://127.0.0.1:1455/auth/callback?code=synthetic&state=synthetic&client_id=own-registration'
      : 'synthetic-refresh')
    await flow.findAll('button').find(button => button.text().includes('admin.accounts.siwc.validateAndCreate'))!.trigger('click')
    await flushPromises()
    expect(wrapper.emitted('authorized')).toBeUndefined()
    expect(wrapper.emitted('updated')).toEqual([[result]])
    expect(wrapper.find('[role="status"]').exists()).toBe(false)
    expect(wrapper.get(`[value="${method}"]`).element).toHaveProperty('checked', true)
    expect((flow.get('textarea').element as HTMLTextAreaElement).value).toBe('')
    expect(wrapper.get('[role="alert"]').text()).toBe(status === 'scope_insufficient'
      ? 'admin.accounts.siwc.scopeInsufficient'
      : 'admin.accounts.siwc.status.pending')
  })

  it.each([
    [undefined, 'unavailable'],
    [{ version: 2, eligible: true }, 'unavailable'],
    [{ version: 1, eligible: false, reason: 'OPENAI_SIWC_REGISTRATION_INVALID' }, 'registrationInvalid'],
    [{ version: 1, eligible: false, reason: 'OPENAI_SIWC_IDENTITY_UNVERIFIED' }, 'identityUnverified'],
    [{ version: 1, eligible: false, reason: 'OPENAI_SIWC_SCOPE_INSUFFICIENT' }, 'scopeInsufficient']
  ] as const)('synchronizes an authorized result with eligibility %j without completing authorization', async (eligibility, reason) => {
    const result = { ...account({ client_id: 'own-registration', siwc_authorization_status: 'authorized' }), openai_siwc_eligibility: eligibility }
    api.importRT.mockResolvedValue(result)
    const wrapper = mountPanel({ client_id: 'own-registration' })
    wrapper.findComponent(OAuthAuthorizationFlow).vm.$emit('validate-refresh-token', 'synthetic-refresh')
    await flushPromises()
    expect(wrapper.emitted('updated')).toEqual([[result]])
    expect(wrapper.emitted('authorized')).toBeUndefined()
    expect(wrapper.get('[role="alert"]').text()).toBe(reason === 'scopeInsufficient' ? 'admin.accounts.siwc.scopeInsufficient' : `admin.accounts.siwc.eligibility.${reason}`)
  })

  it('rejects a success response belonging to another account', async () => {
    api.importRT.mockResolvedValue({ ...account({ siwc_authorization_status: 'authorized' }), id: 99 })
    const wrapper = mountPanel({ client_id: 'own-registration' })
    wrapper.findComponent(OAuthAuthorizationFlow).vm.$emit('validate-refresh-token', 'synthetic-refresh')
    await flushPromises()
    expect(wrapper.emitted('authorized')).toBeUndefined()
    expect(wrapper.emitted('updated')).toBeUndefined()
  })

  it('binds email OTP login and retries to the same saved account', async () => {
    const wrapper = mountPanel()
    await wrapper.get('[data-testid="siwc-email"]').setValue('demo@example.invalid')
    await wrapper.get('[data-testid="siwc-login-start"]').trigger('click')
    const modal = wrapper.findComponent({ name: 'OpenAILoginFlowLogModal' })
    expect(modal.props()).toMatchObject({ show: true, mode: 'create-oauth', accountId: 41, payload: { oauth_flow: 'siwc', account_id: 41, email: 'demo@example.invalid' } })
    expect(modal.props('payload')).not.toHaveProperty('oauth_proxy_id')
    expect(wrapper.findComponent({ name: 'ProxySelector' }).props('modelValue')).toBeNull()
    await wrapper.setProps({ account: { ...account(), name: 'List refresh' } })
    expect(modal.props('show')).toBe(true)
    expect(modal.props('payload')).toMatchObject({ account_id: 41 })
    modal.vm.$emit('close')
    await flushPromises()
    await wrapper.get('[data-testid="siwc-login-start"]').trigger('click')
    expect(modal.props('payload')).toMatchObject({ oauth_flow: 'siwc', account_id: 41 })
    modal.vm.$emit('completed', account({ siwc_authorization_status: 'authorized' }))
    await flushPromises()
    expect(wrapper.emitted('authorized')).toHaveLength(1)
    expect(modal.props('payload')).toBeNull()
  })

  it('shows insufficient permissions from automatic login and retains the result on list refresh', async () => {
    const wrapper = mountPanel()
    await wrapper.get('[data-testid="siwc-email"]').setValue('demo@example.invalid')
    await wrapper.get('[data-testid="siwc-login-start"]').trigger('click')
    const modal = wrapper.findComponent({ name: 'OpenAILoginFlowLogModal' })
    const result = account({ siwc_authorization_status: 'scope_insufficient' })
    modal.vm.$emit('completed', result)
    await flushPromises()
    expect(wrapper.get('[role="alert"]').text()).toBe('admin.accounts.siwc.scopeInsufficient')
    expect(wrapper.emitted('authorized')).toBeUndefined()
    await wrapper.setProps({ account: { ...result, name: 'Refreshed account' } })
    expect(wrapper.get('[role="alert"]').text()).toBe('admin.accounts.siwc.scopeInsufficient')
  })

  it('binds password/TOTP reauthorization and clears secrets on completion', async () => {
    const wrapper = mountPanel({ client_id: 'own-registration' }, false)
    await wrapper.get('input[value="password_totp"]').setValue(true)
    await wrapper.get('[data-testid="fill-password"]').trigger('click')
    await wrapper.get('[data-testid="siwc-login-start"]').trigger('click')
    const modal = wrapper.findComponent({ name: 'OpenAILoginFlowLogModal' })
    expect(modal.props()).toMatchObject({ mode: 'reauthorize-oauth', accountId: 41, payload: { oauth_flow: 'siwc', account_id: 41, login_method: 'password_totp', password: { password: 'test-password' }, totp_mode: 'manual' } })
    expect(modal.props('payload')).not.toHaveProperty('client_id')
    modal.vm.$emit('completed', account({ client_id: 'own-registration', siwc_authorization_status: 'authorized' }))
    await flushPromises()
    expect(modal.props('payload')).toBeNull()
    expect(wrapper.emitted('authorized')).toHaveLength(1)
  })
})
