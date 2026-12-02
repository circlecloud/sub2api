import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { defineComponent } from 'vue'
import type { Account, OpenAISiwcCreateShadowOptions, Proxy } from '@/types'
import zhAccounts from '@/i18n/locales/zh/admin/accounts'
import OpenAISiwcAuthorizationPanel from '../OpenAISiwcAuthorizationPanel.vue'
import OAuthAuthorizationFlow from '../OAuthAuthorizationFlow.vue'

const api = vi.hoisted(() => ({ generate: vi.fn(), exchange: vi.fn(), importRT: vi.fn(), getById: vi.fn(), providers: vi.fn(), mailboxes: vi.fn() }))
vi.mock('@/api/admin', () => ({ adminAPI: { accounts: { generateOpenAISiwcAuthUrl: api.generate, exchangeOpenAISiwcCode: api.exchange, importOpenAISiwcRefreshToken: api.importRT, getById: api.getById } } }))
vi.mock('@/api/admin/mailServices', () => ({ listProviders: api.providers, listMailboxes: api.mailboxes }))
vi.mock('vue-i18n', async importOriginal => {
  const { default: zhAccounts } = await import('@/i18n/locales/zh/admin/accounts')
  return {
    ...await importOriginal<typeof import('vue-i18n')>(),
    useI18n: () => ({ t: (key: string) => {
      if (key === 'admin.accounts.oauth.authMethod') return zhAccounts.accounts.oauth.authMethod
      const siwc = zhAccounts.accounts.siwc
      if (key === 'admin.accounts.siwc.parentAuthorizationRequired') return siwc.parentAuthorizationRequired
      if (key === 'admin.accounts.siwc.parentIdentityMismatch') return siwc.parentIdentityMismatch
      if (key === 'admin.accounts.siwc.parentVerificationUnavailable') return siwc.parentVerificationUnavailable
      if (key === 'admin.accounts.siwc.parentChanged') return siwc.parentChanged
      const prefix = 'admin.accounts.siwc.callbackErrors.'
      if (key.startsWith(prefix)) {
        const messages = zhAccounts.accounts.siwc.callbackErrors
        return messages[key.slice(prefix.length) as keyof typeof messages] ?? key
      }
      return key
    } })
  }
})
vi.mock('@/composables/useClipboard', () => ({ useClipboard: () => ({ copied: false, copyToClipboard: vi.fn() }) }))

enableAutoUnmount(afterEach)
const callbackErrors = zhAccounts.accounts.siwc.callbackErrors
const account = (credentials: Record<string, unknown> = {}): Account => ({ id: 41, name: 'SIWC account', platform: 'openai', type: 'oauth', parent_account_id: 21, upstream_protocol: 'siwc', quota_dimension: 'global', schedulable: false, concurrency: 10, priority: 1, proxy_id: 3, credentials: { oauth_flow: 'siwc', client_id: 'issued-test', ...credentials }, openai_siwc_eligibility: { version: 1, eligible: credentials.siwc_authorization_status === 'authorized' } }) as Account
const proxies = [
  { id: 3, name: 'Account proxy', protocol: 'http', host: 'account.invalid', port: 8080 },
  { id: 9, name: 'Authorization proxy', protocol: 'http', host: 'authorization.invalid', port: 8080 },
  { id: 10, name: 'Direct', protocol: 'direct', host: '', port: 0 }
] as Proxy[]
const createShadow: OpenAISiwcCreateShadowOptions = { parent_account_id: 21, proxy_id: 3, group_ids: [11] }
const mountPanel = (credentials: Record<string, unknown> = {}, isNew = false) => mount(OpenAISiwcAuthorizationPanel, {
  props: { ...(isNew ? { createShadow } : { account: account(credentials) }), proxies },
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
  api.importRT.mockImplementation(async payload => ({
    ...account({ client_id: 'issued-test', siwc_authorization_status: 'authorized' }),
    ...(payload.create_shadow ? { parent_account_id: payload.create_shadow.parent_account_id } : {})
  }))
})

describe('OpenAISiwcAuthorizationPanel', () => {
  it.each([false, true])('keeps a correctable callback on the same session for isNew=%s', async isNew => {
    api.exchange.mockRejectedValueOnce({ status: 400, code: 400, reason: 'OPENAI_SIWC_INVALID_CALLBACK', message: 'Invalid state' })
    const wrapper = mountPanel({}, isNew)
    await wrapper.get('input[value="manual"]').setValue(true)
    const flow = wrapper.findComponent(OAuthAuthorizationFlow)
    flow.vm.$emit('generate-url')
    await flushPromises()
    await flow.get('textarea').setValue('  incorrect callback  ')
    flow.vm.$emit('exchange-code', '  incorrect callback  ')
    await flushPromises()
    expect(api.getById).not.toHaveBeenCalled()
    expect(wrapper.get('[role="alert"]').text()).toBe(callbackErrors.invalidCallback)
    expect(flow.props('sessionId')).toBe('synthetic-session')
    expect(flow.props('authUrl')).toContain('state=synthetic')
    expect((flow.get('textarea').element as HTMLTextAreaElement).value).toBe('  incorrect callback  ')
    const corrected = 'http://127.0.0.1:1455/auth/callback?code=corrected&state=synthetic&client_id=issued-test'
    await flow.get('textarea').setValue(corrected)
    flow.vm.$emit('exchange-code', corrected)
    await flushPromises()
    expect(api.exchange).toHaveBeenLastCalledWith(isNew ? undefined : 41, 'synthetic-session', corrected, isNew ? expect.any(AbortSignal) : undefined)
    expect(api.generate).toHaveBeenCalledTimes(1)
    expect(wrapper.emitted(isNew ? 'created' : 'authorized')).toHaveLength(1)
  })

  it.each([
    { status: 400, reason: 'INVALID_SESSION', expected: 'invalidSession' },
    { status: 400, reason: 'ACCOUNT_CHANGED', expected: 'accountChanged' },
    { status: 400, reason: 'OAUTH_ERROR', expected: 'exchangeRejected' },
    { status: 502, reason: 'OAUTH_ERROR', expected: 'upstreamUnavailable' },
    { status: 502, reason: 'EXCHANGE_UNAVAILABLE', expected: 'upstreamUnavailable' },
    { status: 400, reason: 'INVALID_IDENTITY', expected: 'authorizationUnverified' },
    { status: 503, reason: 'ACCOUNT_READ_FAILED', expected: 'temporarilyUnavailable' },
    { status: 503, reason: 'AUTHORIZATION_LOCK_TIMEOUT', expected: 'temporarilyUnavailable' },
    { status: 503, reason: 'CREDENTIAL_SAVE_FAILED', persistedStatus: 'pending', expected: 'saveUnconfirmed' },
    { status: 503, reason: 'CREDENTIAL_READBACK_FAILED', persistedStatus: 'authorized', expected: 'credentialsReadbackFailed' },
    { status: 503, reason: 'CACHE_INVALIDATION_FAILED', persistedStatus: 'authorized', expected: 'credentialsCacheInvalidationFailed' },
    { status: 500, expected: 'outcomeUnknown' },
    { status: 0, expected: 'outcomeUnknown' },
    { status: 504, expected: 'outcomeUnknown' }
  ] as const)('shows $expected and blocks reuse of the submitted callback', async failure => {
    const reason = 'reason' in failure ? `OPENAI_SIWC_${failure.reason}` : undefined
    const persisted = account({ siwc_authorization_status: 'persistedStatus' in failure ? failure.persistedStatus : 'pending' })
    api.exchange.mockRejectedValueOnce({ status: failure.status, reason, message: 'internal error: private-callback-token' })
    api.getById.mockResolvedValue(persisted)
    const wrapper = mountPanel()
    await wrapper.get('input[value="manual"]').setValue(true)
    const flow = wrapper.findComponent(OAuthAuthorizationFlow)
    flow.vm.$emit('generate-url')
    await flushPromises()
    const raw = '  callback to correct  '
    await flow.get('textarea').setValue(raw)
    flow.vm.$emit('exchange-code', raw)
    await flushPromises()
    expect(wrapper.get('[role="alert"]').text()).toBe(callbackErrors[failure.expected])
    expect(flow.props('sessionId')).toBe('')
    expect(flow.props('authUrl')).toBe('')
    expect((flow.get('textarea').element as HTMLTextAreaElement).value).toBe(raw)
    flow.vm.$emit('exchange-code', raw)
    await flushPromises()
    expect(api.exchange).toHaveBeenCalledTimes(1)
    expect(wrapper.emitted('authorized')).toBeUndefined()
    if (reason === 'OPENAI_SIWC_INVALID_SESSION') {
      expect(api.getById).not.toHaveBeenCalled()
      expect(wrapper.emitted('updated')).toBeUndefined()
    } else {
      expect(api.getById).toHaveBeenCalledWith(41)
      expect(wrapper.emitted('updated')).toEqual([[persisted]])
    }
  })

  it('reads back the existing account after the callback response is lost', async () => {
    const persisted = account({ siwc_authorization_status: 'authorized' })
    api.exchange.mockRejectedValueOnce({ status: 0, code: 'ERR_NETWORK' })
    api.getById.mockResolvedValueOnce(persisted)
    const wrapper = mountPanel({ siwc_authorization_status: 'reauthorization_required' })
    await wrapper.get('input[value="manual"]').setValue(true)
    const flow = wrapper.findComponent(OAuthAuthorizationFlow)
    flow.vm.$emit('generate-url')
    await flushPromises()
    const raw = '  submitted callback  '
    await flow.get('textarea').setValue(raw)
    flow.vm.$emit('exchange-code', raw)
    await flushPromises()
    expect(api.getById).toHaveBeenCalledWith(41)
    expect(wrapper.emitted('updated')).toEqual([[persisted]])
    expect(wrapper.emitted('authorized')).toBeUndefined()
    expect(wrapper.get('[role="alert"]').text()).toBe(callbackErrors.outcomeUnknown)
    expect(flow.props('sessionId')).toBe('')
    expect(flow.props('authUrl')).toBe('')
    expect((flow.get('textarea').element as HTMLTextAreaElement).value).toBe(raw)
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
    expect(wrapper.get('[role="alert"]').text()).toBe(callbackErrors.outcomeUnknown)
    api.generate.mockResolvedValueOnce({ auth_url: 'https://fixture.invalid/new', session_id: 'fresh-session' })
    flow.vm.$emit('generate-url')
    await flushPromises()
    expect(flow.props('sessionId')).toBe('fresh-session')
    expect((flow.get('textarea').element as HTMLTextAreaElement).value).toBe('')
    expect(submit().attributes()).toHaveProperty('disabled')
    expect(wrapper.find('[role="alert"]').exists()).toBe(false)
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
    expect(wrapper.get('[role="alert"]').text()).toBe(callbackErrors.outcomeUnknown)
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
      expect(api.exchange).toHaveBeenCalledWith(41, 'synthetic-session', callback, undefined)
    } else if (method === 'refresh_token') {
      expect(wrapper.find('[data-testid="siwc-oauth-proxy-selector"]').exists()).toBe(false)
      flow.vm.$emit('validate-refresh-token', 'synthetic-refresh')
      await flushPromises()
      expect(api.importRT).toHaveBeenCalledWith({ oauth_flow: 'siwc', account_id: 41, refresh_token: 'synthetic-refresh', client_id: 'issued-test' }, undefined)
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

  it.each([true, false])('ignores a pending manual-link response after switching to automatic login with isNew=%s', async isNew => {
    let resolve!: (value: unknown) => void
    api.generate.mockImplementation(() => new Promise(done => { resolve = done }))
    const wrapper = mountPanel({}, isNew)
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
    expect(api.importRT).toHaveBeenLastCalledWith({ oauth_flow: 'siwc', account_id: 41, refresh_token: 'synthetic-refresh', client_id: 'issued-test' }, undefined)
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
    expect(api.exchange).toHaveBeenCalledWith(41, 'synthetic-session', callback, undefined)
    expect(wrapper.emitted('authorized')?.[0]?.[0]).toMatchObject({ id: 41, credentials: { siwc_authorization_status: 'authorized' } })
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
    expect(api.exchange).toHaveBeenCalledWith(41, 'kept-session', callback, undefined)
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

  it('shows the registration diagnosis when an existing account has no issued client ID', () => {
    const wrapper = mountPanel({ client_id: undefined })
    expect(wrapper.get('[role="alert"]').text()).toBe('admin.accounts.siwc.eligibility.registrationInvalid')
    expect(wrapper.findComponent(OAuthAuthorizationFlow).exists()).toBe(false)
  })

  it('locks the issued client ID and uses it for an existing account refresh token', async () => {
    const wrapper = mountPanel({ client_id: 'own-registration' })
    api.importRT.mockResolvedValueOnce(account({ client_id: 'own-registration', siwc_authorization_status: 'authorized' }))
    await wrapper.get('input[value="refresh_token"]').setValue(true)
    const clientField = wrapper.get('[data-testid="siwc-client-id"]')
    expect(clientField.attributes()).toHaveProperty('readonly')
    expect(clientField.element).toHaveProperty('value', 'own-registration')
    await clientField.setValue('other-registration')
    wrapper.getComponent(OAuthAuthorizationFlow).vm.$emit('validate-refresh-token', 'synthetic-refresh')
    await flushPromises()
    expect(api.importRT).toHaveBeenCalledWith({ oauth_flow: 'siwc', account_id: 41, refresh_token: 'synthetic-refresh', client_id: 'own-registration' }, undefined)
    expect(wrapper.emitted('authorized')).toHaveLength(1)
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
    expect(api.importRT).toHaveBeenCalledWith(expect.objectContaining({ refresh_token: 'synthetic-refresh', client_id: 'own-registration' }), undefined)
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
    expect(modal.props()).toMatchObject({ show: true, mode: 'reauthorize-oauth', accountId: 41 })
    expect(modal.props('payload')).toStrictEqual({ oauth_flow: 'siwc', account_id: 41, email: 'demo@example.invalid' })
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

  it('sends an automatic authorization proxy separately from the new account proxy', async () => {
    const wrapper = mountPanel({}, true)
    await wrapper.get('[data-testid="siwc-oauth-proxy-selector"]').setValue('9')
    await wrapper.get('[data-testid="siwc-email"]').setValue('new@example.invalid')
    await wrapper.get('[data-testid="siwc-login-start"]').trigger('click')
    const modal = wrapper.findComponent({ name: 'OpenAILoginFlowLogModal' })
    expect(modal.props('accountId')).toBeUndefined()
    expect(modal.props('mode')).toBe('create-oauth')
    expect(modal.props('payload')).toEqual({
      oauth_flow: 'siwc', create_shadow: createShadow, oauth_proxy_id: 9, login_method: 'email_otp', email: 'new@example.invalid'
    })
    expect(createShadow.proxy_id).toBe(3)
  })

  it('requires both RT and client ID for first authorization and creates from the returned account', async () => {
    const wrapper = mountPanel({}, true)
    await wrapper.get('input[value="refresh_token"]').setValue(true)
    const flow = wrapper.getComponent(OAuthAuthorizationFlow)
    const submit = flow.findAll('button').find(button => button.text().includes('admin.accounts.siwc.validateAndCreate'))!
    expect(submit.attributes()).toHaveProperty('disabled')
    await flow.get('textarea').setValue(' synthetic-refresh ')
    expect(submit.attributes()).toHaveProperty('disabled')
    await wrapper.get('[data-testid="siwc-client-id"]').setValue(' issued-test ')
    expect(submit.attributes()).not.toHaveProperty('disabled')
    await submit.trigger('click')
    await flushPromises()
    expect(api.importRT).toHaveBeenCalledOnce()
    expect(api.importRT).toHaveBeenCalledWith({
      oauth_flow: 'siwc', create_shadow: createShadow, refresh_token: 'synthetic-refresh', client_id: 'issued-test'
    }, expect.any(AbortSignal))
    expect(wrapper.emitted('created')).toEqual([[{
      ...account({ client_id: 'issued-test', siwc_authorization_status: 'authorized' }),
      parent_account_id: createShadow.parent_account_id
    }, createShadow]])
    expect(wrapper.emitted('updated')).toBeUndefined()
    expect(api.getById).not.toHaveBeenCalled()
  })

  it.each([21, 22])('publishes a manual authorization only for the selected parent: %d', async parentId => {
    api.exchange.mockResolvedValueOnce({
      ...account({ siwc_authorization_status: 'authorized' }), parent_account_id: parentId
    })
    const wrapper = mountPanel({}, true)
    await wrapper.get('input[value="manual"]').setValue(true)
    const flow = wrapper.getComponent(OAuthAuthorizationFlow)
    flow.vm.$emit('generate-url')
    await flushPromises()
    expect(api.generate).toHaveBeenCalledWith(createShadow)
    flow.vm.$emit('exchange-code', 'synthetic callback')
    await flushPromises()
    if (parentId === createShadow.parent_account_id) expect(wrapper.emitted('created')).toHaveLength(1)
    else expect(wrapper.emitted('created')).toBeUndefined()
  })

  it('creates a shadow account using a new link and callback after the first session is rejected', async () => {
    api.generate.mockResolvedValueOnce({ auth_url: 'https://fixture.invalid/authorize?state=old', session_id: 'old-session' })
    api.exchange.mockRejectedValueOnce({ status: 400, reason: 'OPENAI_SIWC_INVALID_SESSION' })
    const wrapper = mountPanel({}, true)
    await wrapper.get('input[value="manual"]').setValue(true)
    const flow = wrapper.getComponent(OAuthAuthorizationFlow)
    const form = flow.element
    const generate = () => flow.findAll('button').find(button => button.text() === 'admin.accounts.oauth.openai.generateAuthUrl')!
    const submit = () => flow.findAll('button').find(button => button.text() === 'admin.accounts.siwc.validateAndCreate')!
    await generate().trigger('click')
    await flushPromises()

    const oldCallback = 'http://127.0.0.1:1455/auth/callback?code=old&state=old'
    await flow.get('textarea').setValue(oldCallback)
    await submit().trigger('click')
    await flushPromises()
    expect(api.exchange).toHaveBeenNthCalledWith(1, undefined, 'old-session', oldCallback, expect.any(AbortSignal))
    expect(wrapper.get('[role="alert"]').text()).toBe('授权链接已过期或失效，请重新生成链接并完成授权。')
    expect(wrapper.getComponent(OAuthAuthorizationFlow).element).toBe(form)
    expect(wrapper.get<HTMLInputElement>('input[value="manual"]').element.checked).toBe(true)
    expect(flow.props('sessionId')).toBe('')
    expect(flow.props('authUrl')).toBe('')
    expect(submit().attributes()).toHaveProperty('disabled')
    await submit().trigger('click')
    expect(api.exchange).toHaveBeenCalledOnce()
    expect(wrapper.emitted('created')).toBeUndefined()

    const freshUrl = 'https://fixture.invalid/authorize?state=fresh'
    api.generate.mockResolvedValueOnce({ auth_url: freshUrl, session_id: 'fresh-session' })
    await generate().trigger('click')
    await flushPromises()
    expect(api.generate.mock.calls).toEqual([[createShadow], [createShadow]])
    expect(flow.props('sessionId')).toBe('fresh-session')
    expect(flow.props('authUrl')).toBe(freshUrl)
    expect(flow.get('textarea').element.value).toBe('')
    expect(submit().attributes()).toHaveProperty('disabled')
    expect(wrapper.find('[role="alert"]').exists()).toBe(false)

    const freshCallback = 'http://127.0.0.1:1455/auth/callback?code=fresh&state=fresh'
    await flow.get('textarea').setValue(freshCallback)
    await submit().trigger('click')
    await flushPromises()
    expect(api.exchange).toHaveBeenCalledTimes(2)
    expect(api.exchange).toHaveBeenNthCalledWith(2, undefined, 'fresh-session', freshCallback, expect.any(AbortSignal))
    expect(wrapper.emitted('created')).toEqual([[account({ siwc_authorization_status: 'authorized' }), createShadow]])
    expect(api.getById).not.toHaveBeenCalled()
  })

  it.each([
    [{ status: 0, code: 'ERR_NETWORK' }, 'admin.accounts.siwc.createOutcomeUnknown', false],
    [{ code: 'ECONNABORTED' }, 'admin.accounts.siwc.createOutcomeUnknown', false],
    [{ status: 504, reason: 'OPENAI_SIWC_INVALID_SESSION' }, 'admin.accounts.siwc.createOutcomeUnknown', false],
    [{ status: 400, reason: 'OPENAI_SIWC_SCOPE_INSUFFICIENT' }, 'admin.accounts.siwc.scopeInsufficient', true],
    [{ status: 502, reason: 'OPENAI_SIWC_EXCHANGE_UNAVAILABLE' }, callbackErrors.upstreamUnavailable, true],
    [{ status: 400, reason: 'SIWC_SHADOW_PARENT_IDENTITY_REQUIRED' }, '现有凭证无法验证母账号邮箱。请先尝试刷新母账号凭证。', true],
    [{ status: 400, reason: 'SIWC_SHADOW_PARENT_IDENTITY_MISMATCH' }, '母账号身份不匹配。请核对账号。', true],
    [{ status: 503, reason: 'OPENAI_SIWC_PARENT_VERIFICATION_UNAVAILABLE' }, '母账号身份验证暂不可用。请稍后重试。', true],
    [{ status: 409, reason: 'OPENAI_SIWC_PARENT_CHANGED' }, '母账号状态已变化。请刷新账号列表后重试。', true]
  ] as const)('reports a failed first callback without loading or publishing an account: %j', async (failure, message, canRetry) => {
    api.exchange.mockRejectedValueOnce(failure)
    const wrapper = mountPanel({}, true)
    await wrapper.get('input[value="manual"]').setValue(true)
    const flow = wrapper.getComponent(OAuthAuthorizationFlow)
    flow.vm.$emit('generate-url')
    await flushPromises()
    flow.vm.$emit('exchange-code', 'synthetic callback')
    await flushPromises()
    expect(api.exchange).toHaveBeenCalledOnce()
    expect(api.exchange).toHaveBeenCalledWith(undefined, 'synthetic-session', 'synthetic callback', expect.any(AbortSignal))
    expect(wrapper.get('[role="alert"]').text()).toBe(message)
    expect(wrapper.emitted('created')).toBeUndefined()
    expect(api.getById).not.toHaveBeenCalled()
    expect(wrapper.findComponent(OAuthAuthorizationFlow).exists()).toBe(canRetry)
    flow.vm.$emit('exchange-code', 'synthetic callback')
    await flushPromises()
    expect(api.exchange).toHaveBeenCalledOnce()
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
