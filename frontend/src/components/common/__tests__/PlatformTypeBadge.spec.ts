import { beforeEach, describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import PlatformTypeBadge from '../PlatformTypeBadge.vue'
import { getOpenAIWebClientId } from '@/utils/openaiWebAccount'
import enAccounts from '@/i18n/locales/en/admin/accounts'
import zhAccounts from '@/i18n/locales/zh/admin/accounts'
import {
  OPENAI_WEB_PLATFORM_CLIENT_ID,
  OPENAI_WEB_CHATGPT_CLIENT_ID,
  OPENAI_WEB_EXCEL_CLIENT_ID
} from '@/composables/useOpenAIOAuth'

const badgeLocale = vi.hoisted(() => ({ value: 'zh' }))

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
  it('uses the Excel protocol segment for SIWC alongside OAuth', async () => {
    const wrapper = mount(PlatformTypeBadge, { props: { platform: 'openai', type: 'oauth', upstreamProtocol: 'excel' } })
    const excelClass = wrapper.get('[data-testid="excel-protocol-badge"]').classes()
    await wrapper.setProps({ upstreamProtocol: 'siwc' })
    expect(wrapper.get('[data-testid="type-badge"]').text()).toBe('OAuth')
    expect(wrapper.get('[data-testid="siwc-protocol-badge"]').text()).toBe('SIWC')
    expect(wrapper.get('[data-testid="siwc-protocol-badge"]').classes()).toEqual(excelClass)
    await wrapper.setProps({ upstreamProtocol: 'default' })
    expect(wrapper.find('[data-testid="siwc-protocol-badge"]').exists()).toBe(false)
    wrapper.unmount()
  })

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
      const row = wrapper.get('[data-testid="platform-auth-row"]')
      expect(Array.from(row.element.children).map(el => el.textContent?.trim())).toEqual(['OpenAI', 'Web', label])
      const badge = row.get('[data-testid="web-client-badge"]')
      expect(badge.get('[data-testid="icon"]').attributes('name')).toBe(icon)
      expect(badge.classes()).toEqual(expect.arrayContaining([
        'bg-emerald-100', 'text-emerald-600', 'dark:bg-emerald-900/30', 'dark:text-emerald-400'
      ]))
      expect(badge.classes().filter(cls => !cls.startsWith('rounded-'))).toEqual(
        row.get('[data-testid="type-badge"]').classes().filter(cls => !cls.startsWith('rounded-'))
      )
      expect(badge.get('[data-testid="icon"]').classes()).toEqual([])
      expect(badge.classes()).toContain('rounded-r-md')
      expect(row.get('[data-testid="type-badge"]').classes()).not.toContain('rounded-r-md')
      wrapper.unmount()
    })

    it.each([
      [{ session: { client_id: OPENAI_WEB_CHATGPT_CLIENT_ID } }, 'ChatGPT'],
      [{ session: { client_id: OPENAI_WEB_EXCEL_CLIENT_ID } }, 'Excel'],
      [{ client_id: ' ', session: { client_id: OPENAI_WEB_CHATGPT_CLIENT_ID } }, 'ChatGPT'],
      [{ client_id: OPENAI_WEB_PLATFORM_CLIENT_ID, session: { client_id: OPENAI_WEB_EXCEL_CLIENT_ID } }, 'Platform'],
      [{ client_id: OPENAI_WEB_CHATGPT_CLIENT_ID, session: { client_id: OPENAI_WEB_EXCEL_CLIENT_ID } }, 'ChatGPT'],
      [{ client_id: 'unknown-client', session: { client_id: OPENAI_WEB_EXCEL_CLIENT_ID } }, null],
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
      expect(wrapper.get('[data-testid="type-badge"]').classes()).toContain('rounded-r-md')
      wrapper.unmount()
    })

    it.each([undefined, OPENAI_WEB_PLATFORM_CLIENT_ID, OPENAI_WEB_CHATGPT_CLIENT_ID, OPENAI_WEB_EXCEL_CLIENT_ID])(
      'Excel shadow 客户端 %s 保持单一协议标签', (clientId) => {
        const wrapper = mount(PlatformTypeBadge, {
          props: { platform: 'openai', type, clientId, upstreamProtocol: 'excel' }
        })
        expect(wrapper.find('[data-testid="web-client-badge"]').exists()).toBe(false)
        expect(wrapper.findAll('[data-testid="excel-protocol-badge"]')).toHaveLength(1)
        expect(wrapper.get('[data-testid="excel-protocol-badge"]').text()).toBe('Excel')
        expect(wrapper.get('[data-testid="excel-protocol-badge"]').classes()).toContain('rounded-r-md')
        expect(wrapper.get('[data-testid="platform-auth-row"]').element.children).toHaveLength(3)
        wrapper.unmount()
      }
    )
  })

  it.each([
    ['openai', 'oauth'], ['openai', 'apikey'], ['openai', 'firefly'],
    ['anthropic', 'oauth'], ['antigravity', 'web']
  ] as const)('%s %s 不追加客户端标签', (platform, type) => {
    const wrapper = mount(PlatformTypeBadge, {
      props: { platform, type, clientId: OPENAI_WEB_EXCEL_CLIENT_ID }
    })
    expect(wrapper.find('[data-testid="web-client-badge"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="platform-auth-row"]').element.children).toHaveLength(2)
    expect(wrapper.get('[data-testid="type-badge"]').classes()).toContain('rounded-r-md')
    wrapper.unmount()
  })

  it('OpenAI Web 类型标签使用浏览器图标', () => {
    const type = 'web'
    const wrapper = mount(PlatformTypeBadge, { props: { platform: 'openai', type } })

    const typeBadge = wrapper.get('[data-testid="type-badge"]')
    expect(typeBadge.get('[data-testid="icon"]').attributes('name')).toBe('browser')
    expect(typeBadge.text()).toContain('Web')
    wrapper.unmount()
  })

  describe.each(['web', 'oauth'] as const)('OpenAI %s 账号属性', (type) => {
    it('将真实 Free 和 Private 按顺序放在第二行并复用颜色与外侧圆角', () => {
      const wrapper = mount(PlatformTypeBadge, {
        props: { platform: 'openai', type, planType: 'free', privacyMode: 'training_off' }
      })
      const primaryRow = wrapper.get('[data-testid="platform-auth-row"]')
      const attributesRow = wrapper.get('[data-testid="account-attributes-row"]')
      expect(wrapper.element.children[1]).toBe(attributesRow.element)
      expect(primaryRow.text()).not.toMatch(/Free|Private/)
      expect(Array.from(attributesRow.element.children).map(el => el.textContent?.trim())).toEqual(['Free', 'Private'])
      const plan = attributesRow.get('[data-testid="plan-badge"]')
      expect(plan.classes()).toEqual(expect.arrayContaining(['bg-gray-100', 'text-gray-600', 'rounded-l-md']))
      expect(plan.classes()).not.toContain('rounded-r-md')
      const privacy = attributesRow.get('[title="admin.accounts.privacyTrainingOff"]')
      expect(privacy.classes()).toEqual(expect.arrayContaining(['bg-green-100', 'text-green-600', 'rounded-r-md']))
      expect(privacy.classes()).not.toContain('rounded-l-md')
      wrapper.unmount()
    })

    it.each([undefined, '', 'unknown', 'training_on'])('隐私值 %s 不伪造 Private', (privacyMode) => {
      const wrapper = mount(PlatformTypeBadge, {
        props: { platform: 'openai', type, planType: 'free', privacyMode }
      })
      expect(wrapper.get('[data-testid="account-attributes-row"]').text()).toBe('Free')
      expect(wrapper.get('[data-testid="plan-badge"]').classes()).toContain('rounded-md')
      wrapper.unmount()
    })

    it.each([undefined, ''])('缺省套餐 %s 只显示真实隐私状态', (planType) => {
      const wrapper = mount(PlatformTypeBadge, {
        props: { platform: 'openai', type, planType, privacyMode: 'training_off' }
      })
      expect(wrapper.find('[data-testid="plan-badge"]').exists()).toBe(false)
      expect(wrapper.get('[data-testid="account-attributes-row"]').text()).toBe('Private')
      expect(wrapper.get('[title="admin.accounts.privacyTrainingOff"]').classes()).toContain('rounded-md')
      wrapper.unmount()
    })

    it('套餐和隐私均缺省时不显示第二行', () => {
      const wrapper = mount(PlatformTypeBadge, { props: { platform: 'openai', type } })
      expect(wrapper.find('[data-testid="account-attributes-row"]').exists()).toBe(false)
      wrapper.unmount()
    })

    it.each([
      ['training_set_cf_blocked', 'CF', 'bg-yellow-100'],
      ['training_set_failed', 'Fail', 'bg-red-100']
    ])('保持隐私状态 %s 的标签和颜色', (privacyMode, label, color) => {
      const wrapper = mount(PlatformTypeBadge, { props: { platform: 'openai', type, privacyMode } })
      const row = wrapper.get('[data-testid="account-attributes-row"]')
      expect(row.text()).toBe(label)
      expect(row.get('span[title]').classes()).toContain(color)
      wrapper.unmount()
    })
  })

  it.each([
    ['openai', 'apikey', 'training_off', ''],
    ['openai', 'firefly', 'training_off', ''],
    ['antigravity', 'oauth', 'privacy_set', 'Private'],
    ['antigravity', 'oauth', 'privacy_set_failed', 'Fail'],
    ['antigravity', 'web', 'privacy_set', ''],
    ['anthropic', 'oauth', 'training_off', '']
  ] as const)('%s %s 保持隐私标签范围和状态 %s', (platform, type, privacyMode, label) => {
    const wrapper = mount(PlatformTypeBadge, { props: { platform, type, privacyMode } })
    const row = wrapper.find('[data-testid="account-attributes-row"]')
    expect(row.exists()).toBe(Boolean(label))
    if (label) expect(row.text()).toBe(label)
    wrapper.unmount()
  })

  it('FireFly 类型徽标使用无背景 Adobe Experience Cloud 内部图标', () => {
    const wrapper = mount(PlatformTypeBadge, { props: { platform: 'openai', type: 'firefly' } })

    const typeBadge = wrapper.get('[data-testid="type-badge"]')
    const adobeIcon = typeBadge.get('[data-testid="adobe-experience-cloud-icon"]')
    expect(adobeIcon.exists()).toBe(true)
    expect(typeBadge.find('[data-testid="adobe-experience-cloud-background"]').exists()).toBe(false)
    expect(typeBadge.find('[data-testid="icon"]').exists()).toBe(false)
    expect(typeBadge.text()).toContain('FireFly')
  })

  it('Kiro 平台和类型徽标使用紫色系', () => {
    const wrapper = mount(PlatformTypeBadge, { props: { platform: 'kiro', type: 'oauth', planType: 'KIRO PRO' } })

    const platformBadge = wrapper.get('[data-testid="platform-badge"]')
    expect(platformBadge.classes()).toEqual(expect.arrayContaining(['bg-purple-100', 'text-purple-700']))
    expect(platformBadge.classes()).not.toEqual(expect.arrayContaining(['bg-cyan-100', 'text-cyan-700']))

    const typeBadge = wrapper.get('[data-testid="type-badge"]')
    expect(typeBadge.classes()).toEqual(expect.arrayContaining(['bg-purple-100', 'text-purple-600']))
    expect(typeBadge.classes()).not.toEqual(expect.arrayContaining(['bg-cyan-100', 'text-cyan-600']))
  })

  it('显示 Kiro 套餐标题中的 FREE / PRO / PRO+ / POWER', () => {
    const free = mount(PlatformTypeBadge, { props: { platform: 'kiro', type: 'oauth', planType: 'KIRO FREE' } })
    expect(free.text()).toContain('Free')

    const pro = mount(PlatformTypeBadge, { props: { platform: 'kiro', type: 'oauth', planType: 'KIRO PRO' } })
    expect(pro.text()).toContain('Pro')

    const proPlus = mount(PlatformTypeBadge, { props: { platform: 'kiro', type: 'oauth', planType: 'KIRO PRO+' } })
    expect(proPlus.text()).toContain('Pro+')

    const power = mount(PlatformTypeBadge, { props: { platform: 'kiro', type: 'oauth', planType: 'KIRO POWER' } })
    expect(power.text()).toContain('Power')
  })

  it('OpenAI ProLite 套餐显示为 ProLite', () => {
    const prolite = mount(PlatformTypeBadge, { props: { platform: 'openai', type: 'oauth', planType: 'prolite' } })
    expect(prolite.get('[data-testid="plan-badge"]').text()).toBe('ProLite')
    expect(prolite.text()).not.toContain('prolite')

    const chatgptProlite = mount(PlatformTypeBadge, { props: { platform: 'openai', type: 'oauth', planType: 'chatgptprolite' } })
    expect(chatgptProlite.get('[data-testid="plan-badge"]').text()).toBe('ProLite')
    expect(chatgptProlite.text()).not.toContain('chatgptprolite')
  })

  it.each([
    ['self_serve_business_prolite', 'Team ProLite', 'bg-indigo-100'],
    ['self_serve_business_pro', 'Team Pro', 'bg-violet-100']
  ])('OpenAI Business 套餐 %s 显示为独立的 %s Tag', (planType, label, badgeClass) => {
    const wrapper = mount(PlatformTypeBadge, {
      props: { platform: 'openai', type: 'oauth', planType }
    })

    const badge = wrapper.get('[data-testid="plan-badge"]')
    expect(badge.text()).toBe(label)
    expect(badge.text()).not.toContain(planType)
    expect(badge.classes()).toContain(badgeClass)
  })

  it('OpenAI OAuth K12 套餐显示为 K12', () => {
    const wrapper = mount(PlatformTypeBadge, {
      props: { platform: 'openai', type: 'oauth', planType: 'k12' }
    })

    expect(wrapper.text()).toContain('K12')
    expect(wrapper.text()).not.toContain('k12')
  })

  it('Kiro Key 账号即使没有套餐标题也展示 overage status 标签', () => {
    const wrapper = mount(PlatformTypeBadge, {
      props: {
        platform: 'kiro',
        type: 'apikey',
        kiroOverageStatus: 'ENABLED'
      }
    })

    expect(wrapper.get('[data-testid="kiro-overage-badge"]').exists()).toBe(true)
  })

  it('Kiro Free 套餐后根据 overage status 展示状态标签', () => {
    const overage = mount(PlatformTypeBadge, {
      props: {
        platform: 'kiro',
        type: 'oauth',
        planType: 'KIRO FREE',
        kiroOverageStatus: 'ENABLED'
      }
    })
    expect(overage.text()).toContain('Free')
    const overageBadge = overage.get('[data-testid="kiro-overage-badge"]')
    expect(overageBadge.classes()).toContain('rounded-r-md')
    expect(overageBadge.classes()).toContain('bg-purple-100')
    expect(overageBadge.classes()).toContain('text-purple-600')
    expect(overageBadge.classes()).not.toContain('bg-cyan-100')
    expect(overageBadge.classes()).not.toContain('bg-red-100')

    const normal = mount(PlatformTypeBadge, {
      props: {
        platform: 'kiro',
        type: 'oauth',
        planType: 'KIRO FREE',
        kiroOverageStatus: 'DISABLED'
      }
    })
    expect(normal.text()).toContain('Free')
    const normalBadge = normal.get('[data-testid="kiro-overage-badge"]')
    expect(normalBadge.classes()).toContain('rounded-r-md')
    expect(normalBadge.classes()).toContain('bg-gray-200')
    expect(normalBadge.classes()).toContain('text-gray-600')
    expect(normalBadge.classes()).not.toContain('bg-cyan-50')
    expect(normalBadge.classes()).not.toContain('text-cyan-700')
    expect(normalBadge.classes()).not.toContain('bg-green-100')
  })

  it('付费 OpenAI 套餐将完整订阅时间稳定显示在第三行并精确到分钟', () => {
    const subscriptionExpiresAt = '2030-02-03T04:05:06Z'
    const wrapper = mount(PlatformTypeBadge, {
      props: {
        platform: 'openai',
        type: 'oauth',
        planType: 'plus',
        subscriptionExpiresAt,
        privacyMode: 'training_off',
        compactState: 'supported'
      }
    })

    const primaryRow = wrapper.get('[data-testid="platform-auth-row"]')
    expect(primaryRow.get('[data-testid="platform-badge"]').text()).toBe('OpenAI')
    expect(primaryRow.get('[data-testid="type-badge"]').text()).toContain('OAuth')

    const attributesRow = wrapper.get('[data-testid="account-attributes-row"]')
    expect(attributesRow.get('[data-testid="plan-badge"]').text()).toBe('Plus')
    expect(attributesRow.text()).toContain('Private')
    expect(attributesRow.text()).toContain('Compact')
    expect(attributesRow.find('[data-testid="subscription-expires-badge"]').exists()).toBe(false)

    const expectedDateTime = new Intl.DateTimeFormat('en', {
      year: 'numeric',
      month: '2-digit',
      day: '2-digit',
      hour: '2-digit',
      minute: '2-digit',
      hour12: false
    }).format(new Date(subscriptionExpiresAt))
    const expirationRow = wrapper.get('[data-testid="subscription-expiration-row"]')
    const expiresBadge = expirationRow.get('[data-testid="subscription-expires-badge"]')
    expect(expiresBadge.text()).toBe(
      `admin.accounts.subscriptionExpires ${expectedDateTime}`
    )
    expect(expiresBadge.attributes('title')).toBe(subscriptionExpiresAt)
  })

  it('date-only 订阅时间保持本地日期语义且不附加虚构时分', () => {
    const wrapper = mount(PlatformTypeBadge, {
      props: {
        platform: 'openai',
        type: 'oauth',
        planType: 'plus',
        subscriptionExpiresAt: '2030-02-03'
      }
    })
    const localDate = new Date(0)
    localDate.setHours(12, 0, 0, 0)
    localDate.setFullYear(2030, 1, 3)
    const expectedDate = new Intl.DateTimeFormat('en', {
      year: 'numeric',
      month: '2-digit',
      day: '2-digit'
    }).format(localDate)

    const expiresBadge = wrapper.get('[data-testid="subscription-expires-badge"]')
    expect(expiresBadge.text()).toBe(
      `admin.accounts.subscriptionExpires ${expectedDate}`
    )
    expect(expiresBadge.text()).not.toMatch(/\d{1,2}:\d{2}/)
  })

  it.each([
    { planType: 'plus', subscriptionExpiresAt: '', label: '空值' },
    { planType: 'plus', subscriptionExpiresAt: 'not-a-date', label: '无效时间' },
    { planType: 'plus', subscriptionExpiresAt: '2030-02-30', label: '无效日期' },
    { planType: 'plus', subscriptionExpiresAt: '2030-02-30T04:05:06Z', label: '非法完整日期' },
    { planType: 'plus', subscriptionExpiresAt: '2030-02-03T24:05:06Z', label: '非法完整时刻' },
    { planType: 'free', subscriptionExpiresAt: '2030-02-03', label: 'free 套餐' },
    { planType: 'basic', subscriptionExpiresAt: '2030-02-03', label: 'basic 套餐' },
    { planType: '', subscriptionExpiresAt: '2030-02-03', label: '空套餐' }
  ])('$label 不显示订阅到期 Tag', ({ planType, subscriptionExpiresAt }) => {
    const wrapper = mount(PlatformTypeBadge, {
      props: {
        platform: 'openai',
        type: 'oauth',
        planType,
        subscriptionExpiresAt
      }
    })

    expect(wrapper.find('[data-testid="subscription-expiration-row"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="subscription-expires-badge"]').exists()).toBe(false)
  })

  it('OpenAI OAuth、PAT 与 Agent Identity 类型文案保持不变', async () => {
    const wrapper = mount(PlatformTypeBadge, {
      props: { platform: 'openai', type: 'oauth' }
    })
    expect(wrapper.get('[data-testid="type-badge"]').text()).toContain('OAuth')

    await wrapper.setProps({ authMode: 'personalAccessToken' })
    expect(wrapper.get('[data-testid="type-badge"]').text()).toContain('PAT')

    await wrapper.setProps({ authMode: 'agentIdentity' })
    expect(wrapper.get('[data-testid="type-badge"]').text()).toContain('Agent Identity')
  })

  it('第一行组合 Tag 仅保留外侧圆角', () => {
    const wrapper = mount(PlatformTypeBadge, {
      props: { platform: 'openai', type: 'oauth' }
    })

    const platformBadge = wrapper.get('[data-testid="platform-badge"]')
    expect(platformBadge.classes()).toContain('rounded-l-md')
    expect(platformBadge.classes()).not.toContain('rounded-r-md')

    const typeBadge = wrapper.get('[data-testid="type-badge"]')
    expect(typeBadge.classes()).toContain('rounded-r-md')
    expect(typeBadge.classes()).not.toContain('rounded-l-md')
  })

  it('Excel 协议在第一行 type 之后渲染徽标并接管末位圆角', () => {
    const wrapper = mount(PlatformTypeBadge, {
      props: { platform: 'openai', type: 'oauth', upstreamProtocol: 'excel' }
    })

    const primaryRow = wrapper.get('[data-testid="platform-auth-row"]')
    const order = primaryRow.findAll('span[data-testid]').map((el) => el.attributes('data-testid'))
    expect(order.filter((id) => id !== 'platform-icon' && id !== 'icon')).toEqual([
      'platform-badge',
      'type-badge',
      'excel-protocol-badge'
    ])

    const excelBadge = primaryRow.get('[data-testid="excel-protocol-badge"]')
    expect(excelBadge.text()).toBe('Excel')
    expect(excelBadge.classes()).toEqual(
      expect.arrayContaining(['bg-emerald-100', 'text-emerald-700', 'gap-1', 'px-1.5', 'py-1'])
    )
    expect(excelBadge.classes()).not.toContain('text-[10px]')
    expect(wrapper.classes()).toEqual(expect.arrayContaining(['text-xs', 'font-medium']))
    const icon = excelBadge.get('[data-testid="icon"]')
    expect(icon.attributes()).toMatchObject({ name: 'excel', size: 'xs', 'aria-hidden': 'true' })
    expect(excelBadge.element.firstElementChild).toBe(icon.element)
    expect(excelBadge.classes()).toContain('rounded-r-md')
    expect(excelBadge.classes()).not.toContain('rounded-l-md')

    const platformBadge = primaryRow.get('[data-testid="platform-badge"]')
    expect(platformBadge.classes()).toContain('rounded-l-md')
    expect(platformBadge.classes()).not.toContain('rounded-r-md')

    const typeBadge = primaryRow.get('[data-testid="type-badge"]')
    expect(typeBadge.classes()).not.toContain('rounded-l-md')
    expect(typeBadge.classes()).not.toContain('rounded-r-md')
    expect(typeBadge.classes()).not.toContain('rounded-md')
  })

  it.each([undefined, null, '', 'default'] as const)('协议为 %s 时第一行不渲染 Excel 徽标且 type 保持右圆角', (upstreamProtocol) => {
    const wrapper = mount(PlatformTypeBadge, {
      props: { platform: 'openai', type: 'oauth', upstreamProtocol }
    })

    expect(wrapper.find('[data-testid="excel-protocol-badge"]').exists()).toBe(false)
    expect(wrapper.text()).not.toContain('Excel')
    expect(wrapper.get('[data-testid="type-badge"]').classes()).toContain('rounded-r-md')
    expect(wrapper.get('[data-testid="platform-badge"]').classes()).toContain('rounded-l-md')
  })

  it('订阅到期第三行不参与第二行账号属性的组合圆角', () => {
    const withoutExpiration = mount(PlatformTypeBadge, {
      props: { platform: 'openai', type: 'oauth', planType: 'plus' }
    })
    const singlePlan = withoutExpiration.get('[data-testid="plan-badge"]')
    expect(singlePlan.classes()).toContain('rounded-md')
    expect(withoutExpiration.find('[data-testid="subscription-expiration-row"]').exists()).toBe(false)

    const withExpiration = mount(PlatformTypeBadge, {
      props: {
        platform: 'openai',
        type: 'oauth',
        planType: 'plus',
        subscriptionExpiresAt: '2030-02-03'
      }
    })
    const attributesRow = withExpiration.get('[data-testid="account-attributes-row"]')
    const combinedPlan = attributesRow.get('[data-testid="plan-badge"]')
    expect(combinedPlan.classes()).toContain('rounded-md')
    expect(combinedPlan.classes()).not.toContain('rounded-l-md')
    expect(combinedPlan.classes()).not.toContain('rounded-r-md')

    const expirationRow = withExpiration.get('[data-testid="subscription-expiration-row"]')
    const expiresBadge = expirationRow.get('[data-testid="subscription-expires-badge"]')
    expect(expiresBadge.classes()).toContain('rounded-md')
    expect(attributesRow.find('[data-testid="subscription-expires-badge"]').exists()).toBe(false)
  })

  it('第二行套餐、隐私与 Compact 组合只为首尾 Tag 添加圆角', () => {
    const wrapper = mount(PlatformTypeBadge, {
      props: {
        platform: 'openai',
        type: 'oauth',
        planType: 'plus',
        subscriptionExpiresAt: '2030-02-03',
        privacyMode: 'training_off',
        compactState: 'supported'
      }
    })

    const attributesRow = wrapper.get('[data-testid="account-attributes-row"]')
    const planBadge = attributesRow.get('[data-testid="plan-badge"]')
    expect(planBadge.classes()).toContain('rounded-l-md')
    expect(planBadge.classes()).not.toContain('rounded-r-md')

    const privacyBadge = attributesRow.get('[title="admin.accounts.privacyTrainingOff"]')
    expect(privacyBadge.classes()).not.toContain('rounded-md')
    expect(privacyBadge.classes()).not.toContain('rounded-l-md')
    expect(privacyBadge.classes()).not.toContain('rounded-r-md')

    const compactBadge = attributesRow.get('[aria-label="Compact"]')
    expect(compactBadge.classes()).toContain('rounded-r-md')
    expect(compactBadge.classes()).not.toContain('rounded-l-md')

    const expirationRow = wrapper.get('[data-testid="subscription-expiration-row"]')
    expect(expirationRow.get('[data-testid="subscription-expires-badge"]').classes()).toContain('rounded-md')
  })
})
