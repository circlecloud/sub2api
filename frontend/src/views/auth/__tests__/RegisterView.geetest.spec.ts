import { flushPromises, mount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { defineComponent } from 'vue'

import RegisterView from '@/views/auth/RegisterView.vue'

const {
  pushMock,
  showSuccessMock,
  showErrorMock,
  registerMock,
  getPublicSettingsMock,
  validatePromoCodeMock,
  validateInvitationCodeMock,
  isWeChatWebOAuthEnabledMock,
  showCaptchaMock,
  resetCaptchaMock,
  routeState,
} = vi.hoisted(() => ({
  pushMock: vi.fn(),
  showSuccessMock: vi.fn(),
  showErrorMock: vi.fn(),
  registerMock: vi.fn(),
  getPublicSettingsMock: vi.fn(),
  validatePromoCodeMock: vi.fn(),
  validateInvitationCodeMock: vi.fn(),
  isWeChatWebOAuthEnabledMock: vi.fn(),
  showCaptchaMock: vi.fn(),
  resetCaptchaMock: vi.fn(),
  routeState: {
    query: {} as Record<string, string | undefined>,
  },
}))

vi.mock('vue-router', () => ({
  useRouter: () => ({
    push: (...args: any[]) => pushMock(...args),
  }),
  useRoute: () => routeState,
}))

vi.mock('vue-i18n', () => ({
  createI18n: () => ({
    global: {
      t: (key: string) => key,
    },
  }),
  useI18n: () => ({
    t: (key: string) => key,
    locale: { value: 'en' },
  }),
}))

vi.mock('@/stores', () => ({
  useAuthStore: () => ({
    register: (...args: any[]) => registerMock(...args),
  }),
  useAppStore: () => ({
    showSuccess: (...args: any[]) => showSuccessMock(...args),
    showError: (...args: any[]) => showErrorMock(...args),
  }),
}))

vi.mock('@/api/auth', () => ({
  getPublicSettings: (...args: any[]) => getPublicSettingsMock(...args),
  validatePromoCode: (...args: any[]) => validatePromoCodeMock(...args),
  validateInvitationCode: (...args: any[]) => validateInvitationCodeMock(...args),
  isWeChatWebOAuthEnabled: (...args: any[]) => isWeChatWebOAuthEnabledMock(...args),
}))

function createPublicSettings(overrides: Record<string, unknown> = {}) {
  return {
    registration_enabled: true,
    email_verify_enabled: false,
    promo_code_enabled: false,
    invitation_code_enabled: false,
    turnstile_enabled: false,
    turnstile_site_key: '',
    geetest_enabled: false,
    geetest_captcha_id: '',
    geetest_popup_on_submit: false,
    site_name: 'Sub2API',
    linuxdo_oauth_enabled: false,
    wechat_oauth_enabled: false,
    oidc_oauth_enabled: false,
    oidc_oauth_provider_name: 'OIDC',
    registration_email_suffix_whitelist: [],
    ...overrides,
  }
}

const CaptchaChallengeStub = defineComponent({
  name: 'CaptchaChallenge',
  template: '<div data-testid="captcha-widget" />',
  methods: {
    reset() {
      resetCaptchaMock()
    },
    verifyAction() {
      showCaptchaMock()
      return null
    },
  },
})

async function mountRegister(settings: Record<string, unknown>) {
  getPublicSettingsMock.mockResolvedValue(createPublicSettings(settings))

  const wrapper = mount(RegisterView, {
    global: {
      stubs: {
        AuthLayout: { template: '<div><slot /><slot name="footer" /></div>' },
        CaptchaChallenge: CaptchaChallengeStub,
        Icon: true,
        LinuxDoOAuthSection: true,
        OidcOAuthSection: true,
        WechatOAuthSection: true,
        'router-link': { template: '<a><slot /></a>' },
        transition: false,
      },
    },
  })

  await flushPromises()
  return wrapper
}

async function fillValidRegistrationForm(wrapper: ReturnType<typeof mount>) {
  await wrapper.get('#email').setValue('user@example.com')
  await wrapper.get('#password').setValue('secret-123')
  await wrapper.get('#confirmPassword').setValue('secret-123')
}

describe('RegisterView GeeTest popup-on-submit', () => {
  beforeEach(() => {
    pushMock.mockReset()
    showSuccessMock.mockReset()
    showErrorMock.mockReset()
    registerMock.mockReset()
    getPublicSettingsMock.mockReset()
    validatePromoCodeMock.mockReset()
    validateInvitationCodeMock.mockReset()
    isWeChatWebOAuthEnabledMock.mockReset()
    showCaptchaMock.mockReset()
    resetCaptchaMock.mockReset()
    routeState.query = {}

    registerMock.mockResolvedValue({})
    isWeChatWebOAuthEnabledMock.mockReturnValue(false)
    showCaptchaMock.mockReturnValue(true)
  })

  it('requests GeeTest popup captcha on first valid submit without requiring a token up front', async () => {
    const wrapper = await mountRegister({
      geetest_enabled: true,
      geetest_captcha_id: 'captcha-id',
      geetest_popup_on_submit: true,
    })

    await fillValidRegistrationForm(wrapper)
    await wrapper.get('form').trigger('submit.prevent')
    await flushPromises()

    expect(showErrorMock).not.toHaveBeenCalledWith('auth.completeVerification')
    expect(registerMock).not.toHaveBeenCalled()
    expect(showCaptchaMock).toHaveBeenCalledTimes(1)
  })

  it('still requires a captcha token before registering when GeeTest popup-on-submit is disabled', async () => {
    const wrapper = await mountRegister({
      geetest_enabled: true,
      geetest_captcha_id: 'captcha-id',
      geetest_popup_on_submit: false,
    })

    await fillValidRegistrationForm(wrapper)
    await wrapper.get('form').trigger('submit.prevent')
    await flushPromises()

    expect(showErrorMock).toHaveBeenCalledWith('auth.completeVerification')
    expect(registerMock).not.toHaveBeenCalled()
    expect(showCaptchaMock).not.toHaveBeenCalled()
  })
})
