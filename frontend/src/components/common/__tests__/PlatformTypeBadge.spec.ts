import { mount } from '@vue/test-utils'
import PlatformTypeBadge from '../PlatformTypeBadge.vue'
import { getOpenAIWebClientId } from '@/utils/openaiWebAccount'
import {
  OPENAI_WEB_PLATFORM_CLIENT_ID,
} from '@/composables/useOpenAIOAuth'

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string) => {
        const messages = badgeLocale.value === 'en' ? enAccounts.accounts : zhAccounts.accounts
        const labels: Record<string, string> = {
          'admin.accounts.openaiLogin.oauthClient.platform': messages.openaiLogin.oauthClient.platform,
          'admin.accounts.openaiLogin.oauthClient.chatgpt': messages.openaiLogin.oauthClient.chatgpt,
          'admin.accounts.openaiLogin.oauthClient.excel': messages.openaiLogin.oauthClient.excel,
          'admin.accounts.excelShadow': messages.excelShadow
        }
        return labels[key] ?? key
      }
    })
  }
})

vi.mock('../PlatformIcon.vue', () => ({
  default: { name: 'PlatformIcon', template: '<span data-testid="platform-icon" />' }
}))

vi.mock('@/components/icons/Icon.vue', () => ({
  default: { name: 'Icon', template: '<span data-testid="icon" />' }
}))

describe('PlatformTypeBadge', () => {
  beforeEach(() => {
    badgeLocale.value = 'zh'
  })

  it.each(['en', 'zh'])('在 %s 语言下显示客户端短名称并保留独立 Excel 协议标签', (locale) => {
    badgeLocale.value = locale
    for (const [clientId, label] of [
      [OPENAI_WEB_EXCEL_CLIENT_ID, 'Excel'],
      [OPENAI_WEB_PLATFORM_CLIENT_ID, 'Platform'],
      [OPENAI_WEB_CHATGPT_CLIENT_ID, 'ChatGPT']
    ]) {
      const wrapper = mount(PlatformTypeBadge, { props: { platform: 'openai', type: 'web', clientId } })
      expect(wrapper.get('[data-testid="web-client-badge"]').text()).toBe(label)
      expect(wrapper.find('[data-testid="excel-protocol-badge"]').exists()).toBe(false)
      wrapper.unmount()
    }
    const shadow = mount(PlatformTypeBadge, {
      props: { platform: 'openai', type: 'web', clientId: OPENAI_WEB_EXCEL_CLIENT_ID, upstreamProtocol: 'excel' }
    })
    expect(shadow.get('[data-testid="excel-protocol-badge"]').text()).toBe('Excel')
    expect(shadow.find('[data-testid="web-client-badge"]').exists()).toBe(false)
    shadow.unmount()
  })

  describe('OpenAI Web 客户端标签', () => {
    const type = 'web'
    it.each([
      [OPENAI_WEB_PLATFORM_CLIENT_ID, 'Platform', 'terminal'],
      [OPENAI_WEB_CHATGPT_CLIENT_ID, 'ChatGPT', 'chat'],
      [OPENAI_WEB_EXCEL_CLIENT_ID, 'Excel', 'excel']
    ])('按客户端 %s 追加短名称和图标', (clientId, label, icon) => {
      const wrapper = mount(PlatformTypeBadge, { props: { platform: 'openai', type, clientId } })
      expect(badge.get('[data-testid="icon"]').attributes('name')).toBe(icon)
      wrapper.unmount()
    })

    it.each([
      [{ session: { client_id: OPENAI_WEB_CHATGPT_CLIENT_ID } }, 'ChatGPT'],
      [{ client_id: ' ', session: { client_id: OPENAI_WEB_CHATGPT_CLIENT_ID } }, 'ChatGPT'],
      [{}, 'Platform']
    ] as const)('使用账号有效客户端 %j 展示 %s', (credentials, label) => {
      const wrapper = mount(PlatformTypeBadge, {
        props: { platform: 'openai', type, clientId: getOpenAIWebClientId(credentials) }
      })
      const badge = wrapper.find('[data-testid="web-client-badge"]')
      expect(badge.exists()).toBe(label !== null)
      if (label) expect(badge.text()).toBe(label)
      wrapper.unmount()
    })

    it.each([undefined, null, '', '   '])('缺省客户端 %s 使用 Platform', (clientId) => {
      const wrapper = mount(PlatformTypeBadge, { props: { platform: 'openai', type, clientId } })
      expect(wrapper.get('[data-testid="web-client-badge"]').text()).toBe('Platform')
      wrapper.unmount()
    })

    it('识别客户端 ID 两侧空白，未知 ID 不归类', async () => {
      const wrapper = mount(PlatformTypeBadge, {
        props: { platform: 'openai', type, clientId: ` ${OPENAI_WEB_CHATGPT_CLIENT_ID} ` }
      })
      expect(wrapper.get('[data-testid="web-client-badge"]').text()).toBe('ChatGPT')
      await wrapper.setProps({ clientId: 'unknown-client' })
      expect(wrapper.find('[data-testid="web-client-badge"]').exists()).toBe(false)
      wrapper.unmount()
    })
  })

  it.each([
    ['openai', 'oauth'], ['openai', 'apikey'], ['openai', 'firefly'],
    ['anthropic', 'oauth'], ['antigravity', 'web']
  ] as const)('%s %s 不追加客户端标签', (platform, type) => {
    const wrapper = mount(PlatformTypeBadge, {
    })
    expect(wrapper.find('[data-testid="web-client-badge"]').exists()).toBe(false)
    wrapper.unmount()
  })
})
