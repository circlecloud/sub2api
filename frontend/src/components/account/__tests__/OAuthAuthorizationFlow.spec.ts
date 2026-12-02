import { mount } from '@vue/test-utils'
import { describe, expect, it, vi } from 'vitest'

import OAuthAuthorizationFlow from '../OAuthAuthorizationFlow.vue'

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string) => key
    })
  }
})

vi.mock('@/composables/useClipboard', () => ({
  useClipboard: () => ({
    copied: { value: false },
    copyToClipboard: vi.fn()
  })
}))

describe('OAuthAuthorizationFlow', () => {
  it.each(['openai', 'grok'] as const)('preserves the local callback notice for %s authorization', (platform) => {
    const wrapper = mount(OAuthAuthorizationFlow, {
      props: {
        addMethod: 'oauth',
        platform,
        showCookieOption: false,
        initialInputMethod: 'manual'
      },
      global: { stubs: { Icon: true } }
    })

    expect(wrapper.get('div.border-amber-300').text()).toBe(`admin.accounts.oauth.${platform}.importantNotice`)
  })

  it.each(['?', '#'])('extracts Excel callback code and state from %s parameters', async (separator) => {
    const wrapper = mount(OAuthAuthorizationFlow, {
      props: {
        addMethod: 'oauth',
        platform: 'openai',
        showManualOption: true,
        showCookieOption: false,
        initialInputMethod: 'manual',
        authUrl: 'https://auth.openai.com/api/accounts/authorize?state=bps.test.PC',
        sessionId: 'excel-session'
      },
      global: { stubs: { Icon: true } }
    })
    await wrapper.get('textarea').setValue(
      `https://bps.openai.com/basispoints/extension/360590d7-f8f9-4d88-bf75-0edfe0a4b9f3/auth/callback${separator}code=excel%2Bcode&state=bps.test.PC`
    )
    expect((wrapper.vm as unknown as { authCode: string }).authCode).toBe('excel+code')
    expect((wrapper.vm as unknown as { oauthState: string }).oauthState).toBe('bps.test.PC')
  })

  it('offers a distinct OpenAI password method through the shared login slot', async () => {
    const wrapper = mount(OAuthAuthorizationFlow, {
      props: { addMethod: 'oauth', platform: 'openai', showEmailOtpOauthOption: true },
      slots: { 'email-otp-oauth': '<div data-testid="login-fields" />' },
      global: { stubs: { Icon: true } }
    })
    await wrapper.get('input[value="password_totp"]').setValue(true)
    expect(wrapper.find('[data-testid="login-fields"]').exists()).toBe(true)
    expect(wrapper.emitted('update:inputMethod')?.at(-1)).toEqual(['password_totp'])
    expect(wrapper.find('input[value="email_password"]').exists()).toBe(false)
  })

  it('renders OpenAI Web-compatible accounts with multiple authorization options', () => {
    const wrapper = mount(OAuthAuthorizationFlow, {
      props: {
        addMethod: 'oauth',
        platform: 'openai',
        mode: 'default',
        showManualOption: true,
        showCookieOption: false,
        showRefreshTokenOption: true,
        showMobileRefreshTokenOption: true,
        showCodexSessionImportOption: true,
        showAgentIdentityOption: true,
        showCodexPatOption: true,
        showEmailOtpOauthOption: true,
        emailOtpOauthAuthLabel: 'OpenAI Web'
      },
      slots: {
        'email-otp-oauth': '<div data-testid="email-otp-slot">web email otp form</div>'
      },
      global: {
        stubs: {
          Icon: true
        }
      }
    })

    expect(wrapper.find('[data-testid="openai-web-oauth-authorize"]').exists()).toBe(false)
    expect(wrapper.text()).toContain('OpenAI Web')
    expect(wrapper.find('input[value="email_otp_oauth"]').exists()).toBe(true)
    expect(wrapper.find('input[value="manual"]').exists()).toBe(true)
    expect(wrapper.find('input[value="refresh_token"]').exists()).toBe(true)
    expect(wrapper.find('input[value="mobile_refresh_token"]').exists()).toBe(true)
    expect(wrapper.find('input[value="codex_session"]').exists()).toBe(true)
    expect(wrapper.find('input[value="agent_identity"]').exists()).toBe(true)
    expect(wrapper.find('input[value="codex_pat"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="email-otp-slot"]').exists()).toBe(true)
    expect(wrapper.emitted('update:inputMethod')?.[0]).toEqual(['email_otp_oauth'])
  })

  it('prioritizes OpenAI email OTP OAuth before manual auth and shows it by default', () => {
    const wrapper = mount(OAuthAuthorizationFlow, {
      props: {
        addMethod: 'oauth',
        platform: 'openai',
        showManualOption: true,
        showCookieOption: false,
        showEmailOtpOauthOption: true,
        emailOtpOauthAuthLabel: '邮箱验证码授权'
      },
      slots: {
        'email-otp-oauth': '<div data-testid="email-otp-slot">email otp form</div>'
      },
      global: {
        stubs: {
          Icon: true
        }
      }
    })

    const html = wrapper.html()
    expect(html.indexOf('value="email_otp_oauth"')).toBeLessThan(html.indexOf('value="manual"'))
    expect(wrapper.get('[data-testid="email-otp-slot"]').text()).toBe('email otp form')
    expect(wrapper.emitted('update:inputMethod')?.[0]).toEqual(['email_otp_oauth'])
  })

  it('honors initial manual input when email OTP and manual authorization are both available', () => {
    const wrapper = mount(OAuthAuthorizationFlow, {
      props: {
        addMethod: 'oauth',
        platform: 'openai',
        showManualOption: true,
        showCookieOption: false,
        showEmailOtpOauthOption: true,
        emailOtpOauthAuthLabel: '邮箱验证码授权',
        initialInputMethod: 'manual'
      },
      slots: {
        'manual-oauth': '<div data-testid="manual-slot">manual auth form</div>',
        'email-otp-oauth': '<div data-testid="email-otp-slot">email otp form</div>'
      },
      global: {
        stubs: {
          Icon: true
        }
      }
    })

    expect((wrapper.get('input[value="manual"]').element as HTMLInputElement).checked).toBe(true)
    expect((wrapper.get('input[value="email_otp_oauth"]').element as HTMLInputElement).checked).toBe(false)
    expect(wrapper.get('[data-testid="manual-slot"]').text()).toBe('manual auth form')
    expect(wrapper.find('[data-testid="email-otp-slot"]').exists()).toBe(false)
    expect(wrapper.emitted('update:inputMethod')?.[0]).toEqual(['manual'])
  })

  it('renders the manual OAuth slot after the instructions and before step 1', () => {
    const wrapper = mount(OAuthAuthorizationFlow, {
      props: {
        addMethod: 'oauth',
        platform: 'openai',
        showManualOption: true,
        showCookieOption: false,
        initialInputMethod: 'manual'
      },
      slots: {
        'manual-oauth': '<div data-testid="manual-step-zero">OAuth Client step 0</div>'
      },
      global: {
        stubs: {
          Icon: true
        }
      }
    })

    const stepZero = wrapper.get('[data-testid="manual-step-zero"]')
    expect(stepZero.element.previousElementSibling?.textContent).toContain(
      'admin.accounts.oauth.openai.followSteps'
    )
    expect(stepZero.element.nextElementSibling?.textContent).toContain('1')
    expect(stepZero.element.nextElementSibling?.textContent).toContain(
      'admin.accounts.oauth.openai.step1GenerateUrl'
    )
  })

  it.each([
    ['mobile_refresh_token', 'showMobileRefreshTokenOption'],
    ['agent_identity', 'showAgentIdentityOption'],
    ['codex_pat', 'showCodexPatOption']
  ] as const)('normalizes hidden %s input to manual authorization', async (inputMethod, optionProp) => {
    const wrapper = mount(OAuthAuthorizationFlow, {
      props: {
        addMethod: 'oauth',
        platform: 'openai',
        showManualOption: true,
        showCookieOption: false,
        initialInputMethod: inputMethod,
        [optionProp]: true
      },
      global: {
        stubs: {
          Icon: true
        }
      }
    })

    expect((wrapper.get(`input[value="${inputMethod}"]`).element as HTMLInputElement).checked).toBe(true)
    await wrapper.setProps({ [optionProp]: false })

    expect((wrapper.vm as unknown as { inputMethod: string }).inputMethod).toBe('manual')
    expect(wrapper.find(`input[value="${inputMethod}"]`).exists()).toBe(false)
    const updates = wrapper.emitted('update:inputMethod') || []
    expect(updates[updates.length - 1]).toEqual(['manual'])
  })
})
