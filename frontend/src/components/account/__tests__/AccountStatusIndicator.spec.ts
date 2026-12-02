import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { h, nextTick } from 'vue'
import Icon from '@/components/icons/Icon.vue'
import { i18n, loadLocaleMessages } from '@/i18n'
import { formatDateTime, formatDateTimeToMinute } from '@/utils/format'
import { OPENAI_WEB_CHATGPT_CLIENT_ID, OPENAI_WEB_EXCEL_CLIENT_ID, OPENAI_WEB_PLATFORM_CLIENT_ID } from '@/composables/useOpenAIOAuth'

vi.hoisted(() => { vi.stubGlobal('__INTLIFY_JIT_COMPILATION__', true) })
const testOptions = vi.hoisted(() => ({ useRealI18n: false, useRealCountdown: false }))
const initialLocale = i18n.global.locale.value

beforeEach(() => { vi.stubGlobal('__INTLIFY_JIT_COMPILATION__', true) })
enableAutoUnmount((unmount) => {
  afterEach(async () => {
    // Keep translation globals available until mounted and locale work has settled.
    unmount()
    await nextTick()
    await flushPromises()
    i18n.global.locale.value = initialLocale
    await nextTick()
    await flushPromises()
    testOptions.useRealI18n = false
    testOptions.useRealCountdown = false
    vi.restoreAllMocks()
    vi.useRealTimers()
    vi.unstubAllGlobals()
  })
})

function tooltipFor(button: { attributes: (name: string) => string }) {
  return document.getElementById(button.attributes('aria-controls'))!
}

function tooltipLines(panel: HTMLElement) {
  return Array.from(panel.querySelectorAll('li'), line => line.textContent?.trim())
}

import AccountStatusIndicator from '../AccountStatusIndicator.vue'
import type { Account, IntelligenceModelStatus, IntelligenceStatus } from '@/types'

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => testOptions.useRealI18n ? actual.useI18n() : ({
      t: (key: string) => key
    })
  }
})

vi.mock('@/utils/format', async () => {
  const actual = await vi.importActual<typeof import('@/utils/format')>('@/utils/format')
  return {
    ...actual,
    formatCountdown: (targetDate: Parameters<typeof actual.formatCountdown>[0]) =>
      testOptions.useRealCountdown ? actual.formatCountdown(targetDate) : '1h'
  }
})

function makeAccount(overrides: Partial<Account>): Account {
  return {
    id: 1,
    name: 'account',
    platform: 'antigravity',
    type: 'oauth',
    proxy_id: null,
    concurrency: 1,
    priority: 1,
    status: 'active',
    error_message: null,
    last_used_at: null,
    expires_at: null,
    auto_pause_on_expired: true,
    created_at: '2026-03-15T00:00:00Z',
    updated_at: '2026-03-15T00:00:00Z',
    schedulable: true,
    rate_limited_at: null,
    rate_limit_reset_at: null,
    overload_until: null,
    temp_unschedulable_until: null,
    temp_unschedulable_reason: null,
    session_window_start: null,
    session_window_end: null,
    session_window_status: null,
    ...overrides,
  }
}

function makeExcelAccount(overrides: Partial<Account> = {}): Account {
  return makeAccount({
    platform: 'openai',
    type: 'oauth',
    parent_account_id: 2,
    upstream_protocol: 'excel',
    quota_dimension: 'global',
    parent_credential_status: { source_account_id: 2, resolved: true, needs_reauth: false },
    ...overrides,
  })
}

function makeExcelWebAccount(overrides: Partial<Account> = {}): Account {
  return makeAccount({
    platform: 'openai',
    type: 'web',
    parent_account_id: null,
    credentials: { client_id: OPENAI_WEB_EXCEL_CLIENT_ID },
    ...overrides,
  })
}

function intelligenceModel(overrides: Partial<IntelligenceModelStatus> = {}): IntelligenceModelStatus {
  return {
    request_model: 'request-alias', model: 'routed-model',
     blocked: true, cooldown_reason: 'intelligence_degraded',
    cooldown_until: '2099-01-01T00:00:00Z', history: [], ...overrides,
  }
}

function intelligenceStatus(models = [intelligenceModel()]): IntelligenceStatus {
  return { engine: 'lm-detector', enabled: true, applicable: true, history_count: 5, models }
}

describe('AccountStatusIndicator', () => {
  const future = '2099-01-01T00:00:00Z'
  const modelLimit = { rate_limited_at: '2026-01-01T00:00:00Z', rate_limit_reset_at: future }

  it.each(['pending', 'confirmed'])('shows lm-detector model suspension phase %s without credit fallback', async phase => {
    const reason = JSON.stringify({ source: 'lm-detector', phase, task_id: 'private-task', scope: 'model', model: 'route' })
    const wrapper = mount(AccountStatusIndicator, { props: { account: makeAccount({ extra: { allow_overages: true, model_rate_limits: { route: { ...modelLimit, reason } } } }) } })
    const button = wrapper.get('[data-model-status="route"]')
    const label = `admin.accounts.tempUnschedulable.${phase === 'confirmed' ? 'lmConfirmed' : 'lmPending'}`
    expect(button.findAll('span').map(span => span.text())).toEqual(['route', '1h'])
    expect(button.find('[data-request-mode]').exists()).toBe(false)
    await button.trigger('click')
    expect(tooltipFor(button).textContent).toContain(label)
    expect(tooltipFor(button).textContent).not.toContain('private-task')
  })
  const codexCreditsExtra = {
    openai_allow_credits: true,
    codex_5h_used_percent: 100,
    codex_5h_reset_at: future,
    codex_credits_snapshot: {
      credits: { has_credits: true, unlimited: false, balance: '10' },
      fetched_at: 1,
    },
  }

  it.each([
    { locale: 'zh', hasCredits: true, unlimited: false, used5h: 100, used7d: 50, status: '限流中', billing: '点数扣费中', resume: '1h 0m 自动恢复', hint: '订阅额度已耗尽，已允许使用 OpenAI 点数继续请求' },
    { locale: 'en', hasCredits: false, unlimited: true, used5h: 50, used7d: 100, status: 'Rate Limited', billing: 'Using credits', resume: 'Auto resumes in 2h 0m', hint: 'Subscription quota is exhausted. OpenAI credits are enabled for continued requests.' },
  ] as const)('$locale 主 Codex 免费额度耗尽后保留限流主状态并显示蓝色点数扣费标识', async ({ locale, hasCredits, unlimited, used5h, used7d, status, billing, resume, hint }) => {
    vi.useFakeTimers({ toFake: ['Date'] })
    vi.setSystemTime(new Date('2026-10-22T00:00:00Z'))
    await loadLocaleMessages(locale)
    i18n.global.locale.value = locale
    testOptions.useRealI18n = true
    testOptions.useRealCountdown = true
    const wrapper = mount(AccountStatusIndicator, {
      props: { account: makeAccount({
        platform: 'openai',
        extra: {
          ...codexCreditsExtra,
          codex_5h_used_percent: used5h,
          codex_5h_reset_at: '2026-10-22T01:00:00Z',
          codex_7d_used_percent: used7d,
          codex_7d_reset_at: '2026-10-22T02:00:00Z',
          codex_credits_snapshot: {
            credits: { has_credits: hasCredits, unlimited, balance: null },
            fetched_at: 1,
          },
        },
      }) },
      global: { plugins: [i18n] },
    })
    const badge = wrapper.get('.badge-warning')
    expect(badge.text()).toBe(status)
    expect(Array.from(badge.element.parentElement!.children).map(node => node.textContent?.trim())).toEqual([status, resume])
    const button = wrapper.get('button.bg-sky-100')
    expect(button.text()).toBe(billing)
    expect(button.getComponent(Icon).props()).toMatchObject({ name: 'creditCard', size: 'xs', strokeWidth: 2 })
    expect(button.classes()).toContain('text-sky-700')
    expect(button.classes()).toContain('dark:bg-sky-900/30')
    expect(button.classes()).toContain('dark:text-sky-400')
    expect(wrapper.text()).not.toContain('429')
    expect(wrapper.find('.bg-amber-100').exists()).toBe(false)
    await button.trigger('click')
    expect(tooltipFor(button).textContent?.trim()).toBe(hint)
  })

  it('Codex 两个免费窗口都耗尽时沿用最晚恢复时间', async () => {
    vi.useFakeTimers({ toFake: ['Date'] })
    vi.setSystemTime(new Date('2026-10-22T00:00:00Z'))
    await loadLocaleMessages('zh')
    i18n.global.locale.value = 'zh'
    testOptions.useRealI18n = true
    testOptions.useRealCountdown = true
    const wrapper = mount(AccountStatusIndicator, {
      props: { account: makeAccount({ platform: 'openai', extra: {
        ...codexCreditsExtra,
        codex_5h_reset_at: '2026-10-22T01:00:00Z',
        codex_7d_used_percent: 100,
        codex_7d_reset_at: '2026-10-22T02:00:00Z',
      } }) },
      global: { plugins: [i18n] },
    })
    expect(wrapper.get('.badge-warning').element.nextElementSibling?.textContent).toBe('2h 0m 自动恢复')
    expect(wrapper.get('button.bg-sky-100').text()).toBe('点数扣费中')
  })

  it.each([
    { openai_allow_credits: false },
    { codex_5h_used_percent: 99 },
  ])('Codex 点数开关关闭或免费额度未耗尽时保留正常状态：%j', (extra) => {
    const wrapper = mount(AccountStatusIndicator, {
      props: { account: makeAccount({ platform: 'openai', extra: { ...codexCreditsExtra, ...extra } }) },
    })
    expect(wrapper.get('.badge-success').text()).toBe('admin.accounts.status.active')
    expect(wrapper.find('button[aria-haspopup="dialog"]').exists()).toBe(false)
  })

  it('Codex 有真实账号级 429 时保留原有黄色警告标识', () => {
    const wrapper = mount(AccountStatusIndicator, {
      props: { account: makeAccount({ platform: 'openai', rate_limit_reset_at: future, extra: codexCreditsExtra }) },
    })
    expect(wrapper.get('.badge-warning').text()).toBe('admin.accounts.status.rateLimited')
    const button = wrapper.get('button.bg-amber-100')
    expect(button.text()).toBe('429')
    expect(button.getComponent(Icon).props('name')).toBe('exclamationTriangle')
    expect(tooltipFor(button).textContent).toContain('admin.accounts.status.rateLimitedUntil')
    expect(wrapper.find('.bg-sky-100').exists()).toBe(false)
  })

  it('Codex 点数标识随 props 中的点数开关更新', async () => {
    const account = makeAccount({ platform: 'openai', extra: codexCreditsExtra })
    const wrapper = mount(AccountStatusIndicator, { props: { account } })
    expect(wrapper.get('button.bg-sky-100').text()).toBe('admin.accounts.status.creditsBilling')
    await wrapper.setProps({ account: { ...account, extra: { ...codexCreditsExtra, openai_allow_credits: false } } })
    expect(wrapper.get('.badge-success').text()).toBe('admin.accounts.status.active')
    expect(wrapper.find('.bg-sky-100').exists()).toBe(false)
    await wrapper.setProps({ account })
    expect(wrapper.get('button.bg-sky-100').text()).toBe('admin.accounts.status.creditsBilling')
  })

  it('健康 Web 母账号保持正常状态', () => {
    const type = 'web'
    const wrapper = mount(AccountStatusIndicator, {
      props: { account: makeAccount({ platform: 'openai', type }) },
    })
    expect(wrapper.text()).not.toContain('admin.accounts.status.textModels')
    expect(wrapper.find('button[aria-haspopup="dialog"]').exists()).toBe(false)
    expect(wrapper.text()).not.toContain('admin.accounts.status.rateLimited')
  })

  it('Web 母账号混合 scope 只展示自身模型限流', () => {
    const type = 'web'
    const wrapper = mount(AccountStatusIndicator, {
      props: { account: makeAccount({ platform: 'openai', type, extra: { model_rate_limits: {
        'web-model': modelLimit,
        'openai:excel_text': modelLimit,
      } } }) },
    })
    expect(wrapper.text()).not.toContain('admin.accounts.status.textModels')
    expect(wrapper.html()).not.toContain('openai:excel_text')
    expect(wrapper.text()).toContain('web-model')
    expect(wrapper.findAll('button[aria-haspopup="dialog"]')).toHaveLength(1)
  })

  it.each([
    { locale: 'zh', status: '限流中', resume: '25d 14h 自动恢复', tooltipTemplate: '限流中，当前不参与调度，预计 {time} 自动恢复' },
    { locale: 'en', status: 'Rate Limited', resume: 'Auto resumes in 25d 14h', tooltipTemplate: 'Rate limited and removed from scheduling. Auto resumes at {time}' },
  ] as const)('$locale Excel 影子主限流使用自身截止时间展示两行状态和通用提示', async ({ locale, status, resume, tooltipTemplate }) => {
    vi.useFakeTimers({ toFake: ['Date'] })
    vi.setSystemTime(new Date('2026-10-22T00:00:00Z'))
    await loadLocaleMessages(locale)
    i18n.global.locale.value = locale
    testOptions.useRealI18n = true
    testOptions.useRealCountdown = true
    const resetAt = '2026-11-16T14:00:00Z'
    const account = makeExcelAccount({
      rate_limit_reset_at: resetAt,
      extra: { model_rate_limits: { 'own-model': modelLimit } },
    })
    const snapshot = structuredClone(account)
    const wrapper = mount(AccountStatusIndicator, { props: { account }, global: { plugins: [i18n] } })
    const badge = wrapper.get('.badge-warning')
    expect(badge.text()).toBe(status)
    expect(badge.element.parentElement?.classList.contains('flex-col')).toBe(true)
    expect(Array.from(badge.element.parentElement!.children).map(node => node.textContent?.trim())).toEqual([status, resume])
    expect(wrapper.text().match(/429/g)).toHaveLength(1)
    expect(wrapper.get('.bg-purple-100').text()).toContain('own-model')
    expect(wrapper.findAll('.bg-amber-100')).toHaveLength(1)
    const button = wrapper.get('button.bg-amber-100')
    const icon = button.getComponent(Icon)
    expect(icon.props()).toMatchObject({ name: 'exclamationTriangle', size: 'xs', strokeWidth: 2 })
    expect(button.element.firstChild).toBe(icon.element)
    expect(icon.element.nextSibling?.textContent?.trim()).toBe('429')
    expect(button.text()).toBe('429')
    expect(button.classes()).toContain('dark:bg-amber-900/30')
    expect(button.classes()).toContain('dark:text-amber-400')
    await button.trigger('click')
    expect(tooltipFor(button).textContent?.trim()).toBe(tooltipTemplate.replace('{time}', formatDateTime(resetAt)))
    expect(account.rate_limit_reset_at).toBe(resetAt)
    expect(account).toEqual(snapshot)
  })

  it('Excel 影子普通冷却恢复后展示自身临时停调，随后回到正常状态', async () => {
    const account = makeExcelAccount({
      rate_limit_reset_at: future,
      temp_unschedulable_until: future,
      temp_unschedulable_reason: 'shadow temporary pause',
      parent_credential_status: { source_account_id: 2, resolved: true, needs_reauth: true },
    })
    const snapshot = structuredClone(account)
    const wrapper = mount(AccountStatusIndicator, { props: { account } })
    expect(wrapper.get('.badge-warning').text()).toBe('admin.accounts.status.rateLimited')
    expect(wrapper.get('button.bg-amber-100').text()).toBe('429')
    expect(tooltipFor(wrapper.get('[data-testid="parent-credential-status"] button')).textContent).toContain('admin.accounts.status.parentCredentialNeedsReauth')
    await wrapper.setProps({ account: { ...account, rate_limit_reset_at: null } })
    expect(wrapper.get('button.badge-warning').text()).toBe('admin.accounts.status.tempUnschedulable')
    expect(wrapper.text()).toContain('admin.accounts.status.tempUnschedulableUntil')
    expect(wrapper.find('button.bg-amber-100').exists()).toBe(false)
    await wrapper.get('button.badge-warning').trigger('click')
    expect(wrapper.emitted('show-temp-unsched')?.[0]?.[0]).toBe(wrapper.props('account'))
    await wrapper.setProps({ account: { ...account, rate_limit_reset_at: null, temp_unschedulable_until: null } })
    expect(wrapper.get('.badge-success').text()).toBe('admin.accounts.status.active')
    expect(account).toEqual(snapshot)
  })

  it('Web 母账号自身 429 仍显示限流状态', () => {
    const wrapper = mount(AccountStatusIndicator, {
      props: { account: makeAccount({ platform: 'openai', type: 'web', rate_limit_reset_at: future }) },
    })
    expect(wrapper.text()).toContain('admin.accounts.status.rateLimited')
    expect(wrapper.text()).toContain('429')
    expect(wrapper.text()).not.toContain('admin.accounts.status.textModels')
  })

  it.each([
    ['web', { client_id: OPENAI_WEB_EXCEL_CLIENT_ID }],
    ['web', { session: { client_id: OPENAI_WEB_EXCEL_CLIENT_ID } }],
    ['web', { client_id: ' ', session: { client_id: ` ${OPENAI_WEB_EXCEL_CLIENT_ID} ` } }],
    ['web', { client_id: 123, session: { client_id: OPENAI_WEB_EXCEL_CLIENT_ID } }],
  ] as const)('%s Excel Web 母账号兼容顶层和嵌套客户端并紧凑展示自身 429：%j', (type, credentials) => {
    const wrapper = mount(AccountStatusIndicator, {
      props: { account: makeExcelWebAccount({
        type, credentials, rate_limit_reset_at: future,
      }) },
    })
    expect(wrapper.get('.badge-success').text()).toBe('admin.accounts.status.active')
    expect(wrapper.find('.badge-warning').exists()).toBe(false)
    const button = wrapper.get('button.bg-amber-100')
    const icon = button.getComponent(Icon)
    expect(button.element.firstChild).toBe(icon.element)
    expect(icon.element.nextSibling?.textContent?.trim()).toBe('admin.accounts.status.textModels 429')
    expect(icon.element.nextSibling?.nextSibling).toBe(button.get('.opacity-70').element)
    expect(button.text().replace(/\s+/g, ' ')).toBe('admin.accounts.status.textModels 429 1h')
    expect(tooltipFor(button).textContent).toContain('admin.accounts.status.modelRateLimitedUntil')
    expect(wrapper.text()).not.toContain('admin.accounts.status.rateLimitedAutoResume')
    expect(wrapper.findAll('button[aria-haspopup="dialog"]')).toHaveLength(1)
  })

  it.each([
    { credentials: undefined },
    { credentials: { client_id: OPENAI_WEB_PLATFORM_CLIENT_ID } },
    { credentials: { client_id: OPENAI_WEB_CHATGPT_CLIENT_ID, session: { client_id: OPENAI_WEB_EXCEL_CLIENT_ID } } },
    { credentials: { client_id: 'unknown-client', session: { client_id: OPENAI_WEB_EXCEL_CLIENT_ID } } },
    { credentials: { session: [{ client_id: OPENAI_WEB_EXCEL_CLIENT_ID }] } },
    { parent_account_id: 2 },
    { parent_account_id: 0 },
    { platform: 'anthropic' },
    { type: 'oauth' },
  ] as const)('其他客户端、平台及非母账号保留原有账号级主限流：%j', (overrides) => {
    const wrapper = mount(AccountStatusIndicator, {
      props: { account: makeExcelWebAccount({ ...overrides, rate_limit_reset_at: future }) },
    })
    expect(wrapper.get('.badge-warning').text()).toBe('admin.accounts.status.rateLimited')
    expect(wrapper.text()).toContain('admin.accounts.status.rateLimitedAutoResume')
    expect(wrapper.get('button.bg-amber-100').text()).toBe('429')
  })

  it.each([
    ['正常', {}, 'active'],
    ['错误', { status: 'error', error_message: 'Credential failure' }, 'error'],
    ['停用', { status: 'inactive' }, 'inactive'],
    ['暂停', { schedulable: false }, 'paused'],
    ['临时不可调度', { temp_unschedulable_until: future }, 'tempUnschedulable'],
    ['额度耗尽', { quota_limit: 10, quota_used: 10 }, 'quotaExceeded'],
    ['日额度耗尽', { quota_daily_limit: 10, quota_daily_used: 10 }, 'quotaExceeded'],
    ['周额度耗尽', { quota_weekly_limit: 10, quota_weekly_used: 10 }, 'quotaExceeded'],
    ['529', { overload_until: future }, 'overloaded'],
  ] as const)('Excel Web 母账号紧凑 429 与真实%s主状态共存', (_name, overrides, status) => {
    const wrapper = mount(AccountStatusIndicator, {
      props: { account: makeExcelWebAccount({
        ...overrides, rate_limit_reset_at: future,
      }) },
    })
    expect(wrapper.get('.badge').text()).toBe(`admin.accounts.status.${status}`)
    expect(wrapper.get('button.bg-amber-100').text().replace(/\s+/g, ' ')).toBe('admin.accounts.status.textModels 429 1h')
    expect(wrapper.text()).not.toContain('admin.accounts.status.rateLimitedAutoResume')
    if (status === 'overloaded') expect(wrapper.text()).toContain('529')
    if (status === 'error') {
      expect(tooltipFor(wrapper.get('[data-testid="account-credential-status"] button')).textContent).toContain('Credential failure')
    }
  })

  it.each(['zh', 'en'] as const)('%s Excel 母子行分别使用自身截止时间，母账号提示展示文本模型限流', async (locale) => {
    vi.useFakeTimers({ toFake: ['Date'] })
    vi.setSystemTime(new Date('2026-10-22T00:00:00Z'))
    await loadLocaleMessages(locale)
    i18n.global.locale.value = locale
    testOptions.useRealI18n = true
    testOptions.useRealCountdown = true
    const accountReset = '2026-10-22T01:00:00Z'
    const textReset = '2026-10-23T02:00:00Z'
    const motherAccount = makeExcelWebAccount({
      id: 2, rate_limit_reset_at: accountReset,
    })
    const shadowAccount = makeExcelAccount({ rate_limit_reset_at: textReset })
    const motherSnapshot = structuredClone(motherAccount)
    const shadowSnapshot = structuredClone(shadowAccount)
    const wrapper = mount({
      render: () => h('div', [
        h(AccountStatusIndicator, { account: motherAccount, 'data-testid': 'mother-status' }),
        h(AccountStatusIndicator, { account: shadowAccount, 'data-testid': 'shadow-status' }),
      ]),
    }, { global: { plugins: [i18n] } })
    const mother = wrapper.getComponent('[data-testid="mother-status"]')
    const shadow = wrapper.getComponent('[data-testid="shadow-status"]')
    expect(mother.get('.badge-success').text()).toBe(locale === 'zh' ? '正常' : 'Active')
    const motherButton = mother.get('button.bg-amber-100')
    expect(motherButton.text().replace(/\s+/g, ' ')).toBe(`${locale === 'zh' ? '文本模型' : 'Text models'} 429 1h 0m`)
    await motherButton.trigger('click')
    const motherTooltip = tooltipFor(motherButton)
    expect(motherButton.attributes('aria-expanded')).toBe('true')
    expect(motherTooltip.style.display).not.toBe('none')
    expect(motherTooltip.classList.contains('w-max')).toBe(true)
    expect(motherTooltip.classList.contains('w-56')).toBe(false)
    expect(motherTooltip.querySelector('.whitespace-nowrap.overflow-x-auto')?.textContent?.trim()).toBe(motherTooltip.textContent?.trim())
    expect(motherTooltip.textContent?.trim()).toBe(i18n.global.t('admin.accounts.status.modelRateLimitedUntil', {
      model: i18n.global.t('admin.accounts.status.textModels'), time: formatDateTime(accountReset),
    }))
    expect(motherTooltip.textContent).not.toContain(locale === 'zh' ? '不参与调度' : 'removed from scheduling')
    const shadowButton = shadow.get('button.bg-amber-100')
    expect(shadowButton.attributes('aria-controls')).not.toBe(motherButton.attributes('aria-controls'))
    expect(shadow.get('.badge-warning').element.nextElementSibling?.textContent).toBe(locale === 'zh' ? '1d 2h 自动恢复' : 'Auto resumes in 1d 2h')
    expect(shadowButton.text()).toBe('429')
    expect(tooltipFor(shadowButton).textContent?.trim()).toBe(i18n.global.t('admin.accounts.status.rateLimitedUntil', {
      time: formatDateTime(textReset),
    }))
    expect(motherAccount).toEqual(motherSnapshot)
    expect(shadowAccount).toEqual(shadowSnapshot)
  })

  it.each([undefined, null, '', 'not-a-date', '2000-01-01T00:00:00Z', '2026-10-22T00:00:00Z'])('Excel 母账号无有效自身 429 时保持正常状态：%s', (rate_limit_reset_at) => {
    vi.useFakeTimers({ toFake: ['Date'] })
    vi.setSystemTime(new Date('2026-10-22T00:00:00Z'))
    const wrapper = mount(AccountStatusIndicator, {
      props: { account: makeExcelWebAccount({ rate_limit_reset_at }) },
    })
    expect(wrapper.get('.badge-success').text()).toBe('admin.accounts.status.active')
    expect(wrapper.find('button[aria-haspopup="dialog"]').exists()).toBe(false)
  })

  it('Excel 母账号随 props 客户端、账号身份和 429 快照变化重新派生布局', async () => {
    const account = makeExcelWebAccount({ rate_limit_reset_at: future })
    const wrapper = mount(AccountStatusIndicator, { props: { account } })
    expect(wrapper.get('button.bg-amber-100').text().replace(/\s+/g, ' ')).toBe('admin.accounts.status.textModels 429 1h')
    await wrapper.setProps({ account: { ...account, credentials: { client_id: OPENAI_WEB_PLATFORM_CLIENT_ID } } })
    expect(wrapper.get('.badge-warning').text()).toBe('admin.accounts.status.rateLimited')
    expect(wrapper.get('button.bg-amber-100').text()).toBe('429')
    await wrapper.setProps({ account: { ...account, type: 'web', credentials: { session: { client_id: OPENAI_WEB_EXCEL_CLIENT_ID } } } })
    expect(wrapper.get('.badge-success').text()).toBe('admin.accounts.status.active')
    expect(wrapper.get('button.bg-amber-100').text().replace(/\s+/g, ' ')).toBe('admin.accounts.status.textModels 429 1h')
    await wrapper.setProps({ account: { ...account, parent_account_id: 3 } })
    expect(wrapper.get('.badge-warning').text()).toBe('admin.accounts.status.rateLimited')
    await wrapper.setProps({ account: { ...account, status: 'inactive' } })
    expect(wrapper.get('.badge-gray').text()).toBe('admin.accounts.status.inactive')
    expect(wrapper.get('button.bg-amber-100').text().replace(/\s+/g, ' ')).toBe('admin.accounts.status.textModels 429 1h')
    await wrapper.setProps({ account: { ...account, rate_limit_reset_at: null } })
    expect(wrapper.get('.badge-success').text()).toBe('admin.accounts.status.active')
    expect(wrapper.find('.bg-amber-100').exists()).toBe(false)
  })

  it.each([
    ['账号错误', { status: 'error', error_message: 'Full error details' }, 'Full error details'],
    ['429', { rate_limit_reset_at: future }, 'admin.accounts.status.rateLimitedUntil'],
    ['529', { overload_until: future }, 'admin.accounts.status.overloadedUntil'],
    ['Excel 影子普通限流', makeExcelAccount({ rate_limit_reset_at: future }), 'admin.accounts.status.rateLimitedUntil'],
    ['Excel 母账号紧凑 429', makeExcelWebAccount({ rate_limit_reset_at: future }), 'admin.accounts.status.modelRateLimitedUntil'],
    ['模型限流', { extra: { model_rate_limits: { model: modelLimit } } }, 'admin.accounts.status.modelRateLimitedUntil'],
    ['积分超量', { extra: { allow_overages: true, model_rate_limits: { model: modelLimit } } }, 'admin.accounts.status.modelCreditOveragesUntil'],
    ['积分耗尽', { extra: { model_rate_limits: { AICredits: modelLimit } } }, 'admin.accounts.status.creditsExhaustedUntil'],
  ] as const)('%s 入口支持触屏切换、键盘聚焦、Escape 与外部点击关闭', async (_name, overrides, content) => {
    const wrapper = mount(AccountStatusIndicator, {
      attachTo: document.body,
      props: { account: makeAccount(overrides as Partial<Account>) },
    })
    const button = wrapper.get<HTMLButtonElement>('button[aria-haspopup="dialog"]')
    const panel = tooltipFor(button)
    expect(button.element.tabIndex).toBe(0)
    expect(panel.getAttribute('aria-labelledby')).toBe(button.attributes('id'))
    expect(panel.style.display).toBe('none')

    await button.trigger('touchstart')
    await button.trigger('focusin')
    await button.trigger('mouseenter')
    expect(button.attributes('aria-expanded')).toBe('false')
    await button.trigger('click')
    expect(button.attributes('aria-expanded')).toBe('true')
    expect(panel.textContent).toContain(content)
    await button.trigger('click')
    expect(panel.style.display).toBe('none')

    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Tab', bubbles: true }))
    button.element.focus()
    await nextTick()
    expect(button.attributes('aria-expanded')).toBe('true')
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
    await nextTick()
    expect(panel.style.display).toBe('none')
    expect(document.activeElement).toBe(button.element)

    await button.trigger('click')
    panel.click()
    await nextTick()
    expect(button.attributes('aria-expanded')).toBe('true')
    document.body.click()
    await nextTick()
    expect(panel.style.display).toBe('none')
  })

  it.each([
    { left: 0, top: 2, expectedLeft: 160, expectedTop: 34 },
    { left: 300, top: 540, expectedLeft: 160, expectedTop: 8 },
  ])('移动视口边缘长错误完整换行并在可用高度内滚动：$left/$top', async ({ left, top, expectedLeft, expectedTop }) => {
    vi.stubGlobal('innerWidth', 320)
    vi.stubGlobal('innerHeight', 568)
    const message = `Upstream error\n${'x'.repeat(4000)}\nFinal diagnostic detail`
    const wrapper = mount(AccountStatusIndicator, {
      props: { account: makeAccount({ status: 'error', error_message: message }) },
    })
    const trigger = wrapper.get('[data-testid="account-credential-status"]')
    vi.spyOn(trigger.element, 'getBoundingClientRect').mockReturnValue({
      left, right: left + 20, top, bottom: top + 24, width: 20, height: 24, x: left, y: top, toJSON: () => ({}),
    })
    const button = trigger.get('button')
    const panel = tooltipFor(button)
    Object.defineProperties(panel, {
      offsetWidth: { configurable: true, value: 304 },
      offsetHeight: { configurable: true, value: 1200 },
      clientHeight: { configurable: true, value: 1198 },
      scrollHeight: { configurable: true, value: 1200 },
    })
    await button.trigger('click')
    await nextTick()
    expect(panel.style.left).toBe(`${expectedLeft}px`)
    expect(panel.style.top).toBe(`${expectedTop}px`)
    expect(Number.parseFloat(panel.style.top) + Number.parseFloat(panel.style.maxHeight)).toBeLessThanOrEqual(560)
    expect(panel.style.overflowY).toBe('auto')
    expect(panel.classList.contains('max-w-[calc(100vw-1rem)]')).toBe(true)
    expect(panel.querySelector('.whitespace-pre-wrap')?.textContent).toBe(message)
    expect(panel.querySelector('.whitespace-pre-wrap')?.classList.contains('[overflow-wrap:anywhere]')).toBe(true)
  })

  it.each(['excel', 'default'] as const)('展示 %s 母凭证认证异常并保留子路由状态', async (protocol) => {
    const account = makeAccount({
      platform: 'openai', upstream_protocol: protocol, parent_account_id: 100,
      parent_credential_status: { source_account_id: 100, resolved: true, needs_reauth: true }
    })
    const wrapper = mount(AccountStatusIndicator, { props: { account } })
    expect(wrapper.text()).toContain('admin.accounts.status.active')
    const indicator = wrapper.get('[data-testid="parent-credential-status"]')
    expect(indicator.find('.badge').exists()).toBe(false)
    expect(indicator.get('svg').classes()).toContain('text-red-500')
    expect(indicator.get('svg').classes()).toContain('cursor-help')
    const button = indicator.get('button')
    await button.trigger('click')
    expect(tooltipFor(button).textContent).toContain('admin.accounts.status.parentCredentialNeedsReauth')
    expect(button.attributes('aria-expanded')).toBe('true')
    expect(account.status).toBe('active')
  })

  it('SIWC 使用自身授权，母凭证状态缺省时仍显示本行真实状态', async () => {
    const account = makeAccount({ platform: 'openai', type: 'oauth', upstream_protocol: 'siwc', parent_account_id: 2, quota_dimension: 'global' })
    const wrapper = mount(AccountStatusIndicator, { props: { account } })
    expect(wrapper.find('[data-testid="parent-credential-status"]').exists()).toBe(false)
    expect(wrapper.get('.badge-success').text()).toBe('admin.accounts.status.active')

    await wrapper.setProps({ account: { ...account, status: 'error', error_message: 'SIWC authorization revoked' } })
    expect(wrapper.find('[data-testid="parent-credential-status"]').exists()).toBe(false)
    expect(tooltipFor(wrapper.get('[data-testid="account-credential-status"] button')).textContent).toContain('SIWC authorization revoked')
  })

  it('Excel 继承母错误时只展示诊断问号，恢复后移除错误', async () => {
    const account = makeAccount({
      platform: 'openai', upstream_protocol: 'excel', parent_account_id: 100,
      parent_credential_status: { source_account_id: 100, resolved: true, needs_reauth: true },
      status: 'error', error_message: 'OAuth 401: refresh_token_reused', error_from_parent: true
    })
    const wrapper = mount(AccountStatusIndicator, { props: { account } })
    expect(wrapper.find('[data-testid="parent-credential-status"]').exists()).toBe(false)
    expect(wrapper.findAll('button[aria-haspopup="dialog"]')).toHaveLength(1)
    const button = wrapper.get('[data-testid="account-credential-status"] button')
    await button.trigger('click')
    expect(tooltipFor(button).textContent).toContain(account.error_message)
    await wrapper.setProps({ account: { ...account, status: 'active', error_message: null, error_from_parent: undefined,
      parent_credential_status: { source_account_id: 100, resolved: true, needs_reauth: false } } })
    expect(wrapper.findAll('button[aria-haspopup="dialog"]')).toHaveLength(0)
    expect(wrapper.text()).toContain('admin.accounts.status.active')
  })

  it('母凭证与本行异常共用问号及交互提示，并保留限流状态', async () => {
    const wrapper = mount(AccountStatusIndicator, {
      props: {
        account: makeAccount({
          parent_account_id: 100,
          parent_credential_status: { source_account_id: 100, resolved: true, needs_reauth: true },
          status: 'error',
          error_message: 'Account authentication failed',
          rate_limit_reset_at: '2099-01-01T00:00:00Z'
        })
      }
    })
    const parentIndicator = wrapper.get('[data-testid="parent-credential-status"]')
    const accountIndicator = wrapper.get('[data-testid="account-credential-status"]')
    expect(parentIndicator.get('svg').html()).toBe(accountIndicator.get('svg').html())
    const button = accountIndicator.get('button')
    await button.trigger('click')
    expect(tooltipFor(button).textContent).toContain('Account authentication failed')
    expect(wrapper.get('.badge-warning').text()).toBe('admin.accounts.status.rateLimited')
    expect(wrapper.text()).toContain('429')
  })

  it('已解析但不可用的父凭据独立提示，并随凭据恢复更新', async () => {
    const state = { source_account_id: 2, resolved: true, needs_reauth: false, usable: false }
    const account = makeExcelAccount({ parent_credential_status: state })
    const wrapper = mount(AccountStatusIndicator, { props: { account } })
    const parentMessage = () => tooltipFor(wrapper.get('[data-testid="parent-credential-status"] button')).textContent
    expect(parentMessage()).toContain('admin.accounts.status.parentCredentialUnavailable')
    expect(wrapper.get('.badge-success').text()).toBe('admin.accounts.status.active')
    await wrapper.setProps({ account: { ...account, parent_credential_status: { ...state, needs_reauth: true } } })
    expect(parentMessage()).toContain('admin.accounts.status.parentCredentialNeedsReauth')
    await wrapper.setProps({ account: { ...account, parent_credential_status: { ...state, usable: true } } })
    expect(wrapper.find('[data-testid="parent-credential-status"]').exists()).toBe(false)
    expect(wrapper.get('.badge-success').text()).toBe('admin.accounts.status.active')
    expect(account.parent_credential_status).toEqual(state)
  })

  it('母凭证过期、刷新与不可用独立于运营到期及子旧凭证', async () => {
    const account = makeAccount({
      platform: 'openai', parent_account_id: 100, expires_at: '2099-01-01T00:00:00Z',
      credentials: { expires_at: '2099-01-01T00:00:00Z' },
      parent_credential_status: { source_account_id: 100, resolved: true, needs_reauth: false, expires_at: '2000-01-01T00:00:00Z' }
    })
    const wrapper = mount(AccountStatusIndicator, { props: { account } })
    expect(tooltipFor(wrapper.get('[data-testid="parent-credential-status"] button')).textContent).toContain('admin.accounts.status.parentCredentialExpired')
    await wrapper.setProps({ account: { ...account, parent_credential_status: { ...account.parent_credential_status!, expires_at: '2099-01-01T00:00:00Z' } } })
    expect(wrapper.find('[data-testid="parent-credential-status"]').exists()).toBe(false)
    await wrapper.setProps({ account: { ...account, parent_credential_status: { source_account_id: 100, resolved: false, needs_reauth: false } } })
    expect(tooltipFor(wrapper.get('[data-testid="parent-credential-status"] button')).textContent).toContain('admin.accounts.status.parentCredentialUnavailable')
    expect(wrapper.text()).toContain('admin.accounts.status.active')
  })

  it.each([
    ['普通账号', makeAccount({ temp_unschedulable_until: future, temp_unschedulable_reason: 'Upstream unavailable' })],
    ['Excel 临时停调影子', makeExcelAccount({ temp_unschedulable_until: future })],
    ['Excel 429 母账号', makeExcelWebAccount({ temp_unschedulable_until: future, rate_limit_reset_at: future })],
  ] as const)('%s 临时不可调度入口保留原账号详情操作', async (_name, account) => {
    const wrapper = mount(AccountStatusIndicator, { props: { account } })
    await wrapper.get('button.badge').trigger('click')
    expect(wrapper.emitted('show-temp-unsched')).toEqual([[account]])
    expect(wrapper.emitted('show-temp-unsched')?.[0]?.[0]).toBe(wrapper.props('account'))
  })

  it('普通账号沿用本行状态', () => {
    const wrapper = mount(AccountStatusIndicator, { props: { account: makeAccount({}) } })
    expect(wrapper.find('[data-testid="parent-credential-status"]').exists()).toBe(false)
  })

  it.each(['zh', 'en'] as const)('%s 按普通限流、普通请求降智、Compact 请求降智顺序显示三行', async (locale) => {
    vi.useFakeTimers({ toFake: ['Date'] })
    vi.setSystemTime(new Date('2026-11-01T00:00:00Z'))
    await loadLocaleMessages(locale)
    i18n.global.locale.value = locale
    testOptions.useRealI18n = true
    testOptions.useRealCountdown = true
    const conditionUntil = '2026-11-01T01:00:00Z'
    const standardUntil = '2026-11-01T02:00:00Z'
    const compactUntil = '2026-11-01T03:00:00Z'
    const rawScope = 'openai:intelligence:internal-scope-hash'
    const evidenceKey = 'private-evidence-key'
    const reason = JSON.stringify({ source: 'lm-detector', phase: 'confirmed', request_model: 'request-alias', sample_model: 'routed-model', task_id: 'private-task', error_message: 'private-diagnostic' })
    const account = makeAccount({
      intelligence_status: intelligenceStatus([
        intelligenceModel({ cooldown_until: compactUntil, require_compact: true }),
        intelligenceModel({ cooldown_until: standardUntil, evidence_key: evidenceKey }),
        intelligenceModel({ cooldown_until: conditionUntil, evidence_key: 'older-evidence' }),
      ]),
      extra: { model_rate_limits: {
        'routed-model': { ...modelLimit, rate_limit_reset_at: conditionUntil, reason },
        [rawScope]: { ...modelLimit, reason: 'intelligence_degraded' },
        'openai:intelligence:legacy-scope': { ...modelLimit, reason: 'openai:intelligence:openai:intelligence:result:v2:legacy' },
        'intelligence:engines:lm-detector:other-hash': modelLimit,
      } },
    })
    const original = structuredClone(account)
    const wrapper = mount(AccountStatusIndicator, { props: { account }, global: { plugins: [i18n] } })
    expect(wrapper.findAll('[data-model-status]')).toHaveLength(1)
    const model = wrapper.get('[data-model-status="request-alias"]')
    expect(model.findAll('span').map(span => span.text())).toEqual(['request-alias', '3h 0m'])
    expect(model.findAll('[data-request-mode]').map(icon => icon.attributes('data-request-mode'))).toEqual(['standard', 'compact'])
    expect(model.attributes('aria-label')).toContain(i18n.global.t('admin.accounts.intelligence.standardTarget'))
    expect(model.attributes('aria-label')).toContain(i18n.global.t('admin.accounts.intelligence.compactTarget'))
    await model.trigger('click')
    expect(model.attributes('aria-expanded')).toBe('true')
    const panel = tooltipFor(model)
    const route = 'request-alias → routed-model'
    const conditionTime = formatDateTimeToMinute(conditionUntil)
    const standardTime = formatDateTimeToMinute(standardUntil)
    const compactTime = formatDateTimeToMinute(compactUntil)
    expect(tooltipLines(panel)).toEqual(locale === 'zh' ? [
      `${route} 限流至 ${conditionTime}`,
      `普通请求 降智限制至 ${standardTime}`,
      `Compact 请求 降智限制至 ${compactTime}`,
    ] : [
      `${route} rate limited until ${conditionTime}`,
      `Standard request blocked until ${standardTime} (degradation)`,
      `Compact request blocked until ${compactTime} (degradation)`,
    ])
    for (const internal of [rawScope, evidenceKey, 'older-evidence', 'private-task', 'private-diagnostic', 'other-hash']) {
      expect(wrapper.html()).not.toContain(internal)
      expect(panel.textContent).not.toContain(internal)
    }
    expect(account).toEqual(original)
  })

  it('允许点数扣费时仍显示三类模型不支持原因，并保留降智截止时间', async () => {
    vi.useFakeTimers({ toFake: ['Date'] })
    vi.setSystemTime(new Date('2026-12-05T13:00:00Z'))
    await loadLocaleMessages('zh')
    i18n.global.locale.value = 'zh'
    testOptions.useRealI18n = true
    const unsupportedUntil = '2026-12-05T13:16:00Z'
    const standardUntil = '2026-12-05T13:23:00Z'
    const compactUntil = '2026-12-05T13:31:00Z'
    const models = [
      ['missing-model', 'upstream_404_model_not_found'],
      ['unavailable-model', 'upstream_401_model_not_found'],
      ['plan-gated-model', 'upstream_400_codex_plan_gated_model'],
    ] as const
    const [[model], ...otherModels] = models
    const modelRateLimits = Object.fromEntries(models.map(([name, reason]) => [
      name, { ...modelLimit, rate_limit_reset_at: unsupportedUntil, reason },
    ]))
    const account = makeAccount({
      platform: 'openai',
      extra: { allow_overages: true, model_rate_limits: modelRateLimits },
      intelligence_status: intelligenceStatus([
        intelligenceModel({ model, request_model: model, cooldown_until: standardUntil }),
        intelligenceModel({ model, request_model: model, cooldown_until: compactUntil, require_compact: true }),
      ]),
    })
    const wrapper = mount(AccountStatusIndicator, { props: { account }, global: { plugins: [i18n] } })
    const badge = wrapper.get(`[data-model-status="${model}"]`)
    await badge.trigger('click')
    const unsupportedTime = formatDateTimeToMinute(unsupportedUntil)
    expect(tooltipLines(tooltipFor(badge))).toEqual([
      `${model} 模型不支持，限制至 ${unsupportedTime}`,
      `普通请求 降智限制至 ${formatDateTimeToMinute(standardUntil)}`,
      `Compact 请求 降智限制至 ${formatDateTimeToMinute(compactUntil)}`,
    ])
    for (const [name] of otherModels) {
      const otherBadge = wrapper.get(`[data-model-status="${name}"]`)
      await otherBadge.trigger('click')
      expect(tooltipFor(otherBadge).textContent?.trim()).toBe(`${name} 模型不支持，限制至 ${unsupportedTime}`)
    }
  })

  it('同一请求模型列出不同上游与请求模式，更新时保留已打开的提示', async () => {
    await loadLocaleMessages('en')
    i18n.global.locale.value = 'en'
    testOptions.useRealI18n = true
    const models = [
      intelligenceModel({ model: 'route-a' }),
      intelligenceModel({ model: 'route-b' }),
      intelligenceModel({ model: 'route-a', require_compact: true }),
    ]
    const account = makeAccount({ intelligence_status: intelligenceStatus(models) })
    const wrapper = mount(AccountStatusIndicator, { props: { account }, global: { plugins: [i18n] } })
    const button = wrapper.get('[data-model-status="request-alias"]')
    expect(button.findAll('span').map(span => span.text())).toEqual(['request-alias', '1h'])
    await button.trigger('click')
    const panel = tooltipFor(button)
    const text = () => tooltipLines(panel).join(' ')
    const time = formatDateTimeToMinute(future)
    const standard = `Standard request blocked until ${time} (degradation)`
    const compact = `Compact request blocked until ${time} (degradation)`
    expect(text()).toContain(`request-alias → route-a ${standard} ${compact}`)
    expect(text()).toContain(`request-alias → route-b ${standard}`)

    await wrapper.setProps({ account: { ...account, intelligence_status: intelligenceStatus(models.slice(1)) } })
    expect(tooltipFor(wrapper.get('[data-model-status="request-alias"]'))).toBe(panel)
    expect(button.attributes('aria-expanded')).toBe('true')
    expect(text()).toContain(`request-alias → route-b ${standard}`)
    expect(text()).toContain(`request-alias → route-a ${compact}`)
  })

  it('以完整请求模型 ID 区分具有相同短标签的模型', () => {
    const wrapper = mount(AccountStatusIndicator, { props: { account: makeAccount({
      extra: { model_rate_limits: { 'claude-opus-5': modelLimit, COpus5: modelLimit } },
    }) } })
    const rows = wrapper.findAll('[data-model-status]')
    expect(rows.map(row => row.get('.truncate').text())).toEqual(['COpus5', 'COpus5'])
    expect(rows.map(row => row.attributes('data-model-status'))).toEqual(['claude-opus-5', 'COpus5'])
    expect(new Set(rows.map(row => row.attributes('aria-controls'))).size).toBe(2)
  })

  it('保留原受限上游，其他路由的检测样本不会把它归入样本请求模型', () => {
    const reason = JSON.stringify({ source: 'lm-detector', phase: 'pending', request_model: 'sample-alias', sample_model: 'other-route' })
    const wrapper = mount(AccountStatusIndicator, { props: { account: makeAccount({
      extra: { model_rate_limits: { 'paused-route': { ...modelLimit, reason } } },
      intelligence_status: intelligenceStatus([intelligenceModel({ request_model: 'sample-alias', model: 'other-route' })]),
    }) } })
    expect(wrapper.findAll('[data-model-status]').map(row => row.attributes('data-model-status'))).toEqual(['paused-route', 'sample-alias'])
  })

  it.each([
    { blocked: false },
    { cooldown_until: '2000-01-01T00:00:00Z' },
    { cooldown_until: 'invalid-date' },
    { cooldown_until: undefined },
    { cooldown_reason: undefined },
    { cooldown_reason: 'unsupported_model', paused_reason: 'unsupported_model' },
  ] satisfies Partial<IntelligenceModelStatus>[])('历史不匹配或无有效当前冷却时不展示降智条目：%j', (patch) => {
    const history: IntelligenceModelStatus['history'] = [{ engine: 'lm-detector', checked_at: '2026-01-01', request_model: 'request-alias', round_id: "round", upstream_model: "upstream", policy: { applied: false }, source: {}, execution: {  completed_samples: 3, total_samples: 3, requests: 3, status: 'completed' }, analysis: { status: "scored", calibrated: true, valid_samples: 3, probability: null }, comparison: { status: 'mismatch' } }]
    const wrapper = mount(AccountStatusIndicator, { props: { account: makeAccount({
      intelligence_status: intelligenceStatus([intelligenceModel({ ...patch, history })]),
      extra: { model_rate_limits: { 'openai:intelligence:stale-hash': { ...modelLimit, reason: 'intelligence_degraded' } } },
    }) } })
    expect(wrapper.findAll('[data-model-status]')).toHaveLength(0)
    expect(wrapper.text()).not.toContain('admin.accounts.intelligence.lmDetector.restrictedShort')
    expect(wrapper.html()).not.toContain('stale-hash')
  })

  it.each([false, true])('降智冷却独立于 allow_overages 与积分耗尽状态（积分耗尽=%s）', async (creditsExhausted) => {
    const wrapper = mount(AccountStatusIndicator, { props: { account: makeAccount({
      intelligence_status: intelligenceStatus(),
      extra: { allow_overages: true, model_rate_limits: {
        'request-alias': modelLimit, ...(creditsExhausted ? { AICredits: modelLimit } : {}),
        'redacted-cooldown-scope': { ...modelLimit, reason: 'intelligence_degraded' },
      } },
    }) } })
    expect(wrapper.findAll('[data-model-status]')).toHaveLength(1)
    const model = wrapper.get('[data-model-status="request-alias"]')
    expect(model.findAll('span').map(span => span.text())).toEqual(['request-alias', '1h'])
    expect(model.classes()).toContain('bg-purple-100')
    await model.trigger('click')
    expect(tooltipFor(model).textContent).toContain('admin.accounts.status.modelDegradedRequestUntil')
    expect(tooltipFor(model).textContent).toContain(creditsExhausted
      ? 'admin.accounts.status.modelRateLimitedUntil'
      : 'admin.accounts.status.modelCreditOveragesUntil')
    expect(wrapper.text().includes('admin.accounts.status.creditsExhausted')).toBe(creditsExhausted)
    expect(wrapper.get('[data-testid="model-status-list"]').text()).not.toContain('admin.accounts.status.creditsExhausted')
    expect(wrapper.html()).not.toContain('redacted-cooldown-scope')
  })

  it.each([false, true])('单一受限模式只出现对应图标（Compact=%s）', requireCompact => {
    const wrapper = mount(AccountStatusIndicator, { props: { account: makeAccount({
      intelligence_status: intelligenceStatus([intelligenceModel({ require_compact: requireCompact })]),
    }) } })
    const model = wrapper.get('[data-model-status="request-alias"]')
    expect(model.findAll('[data-request-mode]').map(icon => icon.attributes('data-request-mode'))).toEqual([requireCompact ? 'compact' : 'standard'])
    expect(model.attributes('aria-label')).toContain(`admin.accounts.intelligence.${requireCompact ? 'compactTarget' : 'standardTarget'}`)
  })

  it('每条原因到期后从提示和模式图标移除，最后一条到期后才移除模型行', async () => {
    vi.useFakeTimers({ toFake: ['Date', 'setInterval', 'clearInterval'] })
    vi.setSystemTime(new Date('2026-11-01T00:00:00Z'))
    const wrapper = mount(AccountStatusIndicator, { props: { account: makeAccount({
      intelligence_status: intelligenceStatus([
        intelligenceModel({ cooldown_until: '2026-11-01T00:00:01Z' }),
        intelligenceModel({ cooldown_until: '2026-11-01T00:00:02Z', require_compact: true }),
      ]),
      extra: { model_rate_limits: {
        'request-alias': { ...modelLimit, rate_limit_reset_at: '2026-11-01T00:00:03Z' },
        other: { ...modelLimit, rate_limit_reset_at: '2026-11-01T00:00:04Z' },
      } },
    }) } })
    const model = wrapper.get('[data-model-status="request-alias"]')
    await model.trigger('click')
    const panel = tooltipFor(model)
    const degradedLines = () => tooltipLines(panel).filter(line => line === 'admin.accounts.status.modelDegradedRequestUntil')
    expect(degradedLines()).toHaveLength(2)
    expect(model.findAll('[data-request-mode]')).toHaveLength(2)
    await vi.advanceTimersByTimeAsync(1000)
    expect(degradedLines()).toHaveLength(1)
    expect(model.findAll('[data-request-mode]').map(icon => icon.attributes('data-request-mode'))).toEqual(['compact'])
    await vi.advanceTimersByTimeAsync(1000)
    expect(model.find('[data-request-mode]').exists()).toBe(false)
    expect(tooltipFor(wrapper.get('[data-model-status="request-alias"]'))).toBe(panel)
    expect(model.attributes('aria-expanded')).toBe('true')
    expect(tooltipLines(panel)).toEqual(['admin.accounts.status.modelRateLimitedUntil'])
    await vi.advanceTimersByTimeAsync(1000)
    expect(wrapper.find('[data-model-status="request-alias"]').exists()).toBe(false)
    expect(wrapper.find('[data-model-status="other"]').exists()).toBe(true)
    await vi.advanceTimersByTimeAsync(1000)
    expect(wrapper.find('[data-testid="model-status-list"]').exists()).toBe(false)
  })

  it.each([1, 5, 10])('%s 个模型始终位于一列，在账号状态及账号级警告下方', count => {
    const wrapper = mount(AccountStatusIndicator, { props: { account: makeAccount({
      parent_account_id: 2,
      rate_limit_reset_at: future,
      overload_until: future,
      extra: { model_rate_limits: {
        AICredits: modelLimit,
        ...Object.fromEntries(Array.from({ length: count }, (_, index) => [`model-${index}`, modelLimit])),
      } },
    }) } })
    const [accountStatus, models] = Array.from(wrapper.element.children)
    expect(accountStatus?.textContent).toContain('admin.accounts.status.rateLimited')
    expect(accountStatus?.textContent).toContain('429')
    expect(accountStatus?.textContent).toContain('529')
    expect(accountStatus?.textContent).toContain('admin.accounts.status.creditsExhausted')
    expect(accountStatus?.querySelector('[data-testid="parent-credential-status"]')).not.toBeNull()
    expect(models?.getAttribute('data-testid')).toBe('model-status-list')
    expect(models?.classList.contains('flex-col')).toBe(true)
    expect(models?.children).toHaveLength(count)
    expect(models?.querySelectorAll('[data-model-status]')).toHaveLength(count)
  })

  it('Claude 5 系列模型限流时显示 Opus 和 Sonnet 的短别名', () => {
    const wrapper = mount(AccountStatusIndicator, {
      props: {
        account: makeAccount({
          extra: {
            model_rate_limits: {
              'claude-opus-5': {
                rate_limited_at: '2026-07-28T00:00:00Z',
                rate_limit_reset_at: '2099-07-28T00:00:00Z'
              },
              'claude-sonnet-5': {
                rate_limited_at: '2026-07-28T00:00:00Z',
                rate_limit_reset_at: '2099-07-28T00:00:00Z'
              },
              'claude-sonnet-5-5': {
                rate_limited_at: '2026-09-28T00:00:00Z',
                rate_limit_reset_at: '2099-09-28T00:00:00Z'
              }
            }
          }
        })
      },
      global: {
        stubs: {
          Icon: true
        }
      }
    })

    expect(wrapper.text()).toContain('COpus5')
    expect(wrapper.text()).toContain('CSon5')
    expect(wrapper.text()).toContain('CSon55')
    expect(wrapper.text()).not.toContain('claude-sonnet-5')
  })

  it.each([
    ['claude-fable-5-2', 'CFable52'],
    ['claude-mythos-5-2', 'CMythos52']
  ])('shows a short rate-limit badge for %s', (model, alias) => {
    const wrapper = mount(AccountStatusIndicator, {
      props: {
        account: makeAccount({
          platform: 'anthropic',
          extra: {
            model_rate_limits: {
              [model]: {
                rate_limited_at: '2026-11-10T00:00:00Z',
                rate_limit_reset_at: '2099-11-10T00:00:00Z'
              }
            }
          }
        })
      },
      global: { stubs: { Icon: true } }
    })
    expect(wrapper.text()).toContain(alias)
    expect(wrapper.text()).not.toContain(model)
  })

  it('Grok 账号额度限流时显示自动恢复时间而非临时不可调度', () => {
    const wrapper = mount(AccountStatusIndicator, {
      props: {
        account: makeAccount({
          id: 5,
          name: 'grok-free-1',
          platform: 'grok',
          rate_limited_at: '2026-07-11T12:00:00Z',
          rate_limit_reset_at: '2099-07-11T13:00:00Z',
          temp_unschedulable_until: '2099-07-11T12:30:00Z',
          temp_unschedulable_reason: 'legacy grok rate limited'
        })
      },
      global: {
        stubs: {
          Icon: true
        }
      }
    })

    expect(wrapper.find('.badge-warning').text()).toBe('admin.accounts.status.rateLimited')
    expect(wrapper.text()).toContain('admin.accounts.status.rateLimitedAutoResume')
    expect(wrapper.text()).not.toContain('admin.accounts.status.tempUnschedulable')
  })

  it('模型限流 + overages 启用 + 无 AICredits key → 显示 ⚡ (credits_active)', () => {
    const wrapper = mount(AccountStatusIndicator, {
      props: {
        account: makeAccount({
          id: 1,
          name: 'ag-1',
          extra: {
            allow_overages: true,
            model_rate_limits: {
              'claude-sonnet-4-5': {
                rate_limited_at: '2026-03-15T00:00:00Z',
                rate_limit_reset_at: '2099-03-15T00:00:00Z'
              }
            }
          }
        })
      },
      global: {
        stubs: {
          Icon: true
        }
      }
    })

    expect(wrapper.text()).toContain('⚡')
    expect(wrapper.text()).toContain('CSon45')
  })

  it('模型限流 + overages 未启用 → 普通限流样式（无 ⚡）', () => {
    const wrapper = mount(AccountStatusIndicator, {
      props: {
        account: makeAccount({
          id: 2,
          name: 'ag-2',
          extra: {
            model_rate_limits: {
              'claude-sonnet-4-5': {
                rate_limited_at: '2026-03-15T00:00:00Z',
                rate_limit_reset_at: '2099-03-15T00:00:00Z'
              }
            }
          }
        })
      },
      global: {
        stubs: {
          Icon: true
        }
      }
    })

    expect(wrapper.text()).toContain('CSon45')
    expect(wrapper.text()).not.toContain('⚡')
  })

  it('AICredits key 生效 → 显示积分已用尽 (credits_exhausted)', () => {
    const wrapper = mount(AccountStatusIndicator, {
      props: {
        account: makeAccount({
          id: 3,
          name: 'ag-3',
          extra: {
            allow_overages: true,
            model_rate_limits: {
              'AICredits': {
                rate_limited_at: '2026-03-15T00:00:00Z',
                rate_limit_reset_at: '2099-03-15T00:00:00Z'
              }
            }
          }
        })
      },
      global: {
        stubs: {
          Icon: true
        }
      }
    })

    expect(wrapper.text()).toContain('admin.accounts.status.creditsExhausted')
  })

  it('模型限流 + overages 启用 + AICredits key 生效 → 普通限流样式（积分耗尽，无 ⚡）', () => {
    const wrapper = mount(AccountStatusIndicator, {
      props: {
        account: makeAccount({
          id: 4,
          name: 'ag-4',
          extra: {
            allow_overages: true,
            model_rate_limits: {
              'claude-sonnet-4-5': {
                rate_limited_at: '2026-03-15T00:00:00Z',
                rate_limit_reset_at: '2099-03-15T00:00:00Z'
              },
              'AICredits': {
                rate_limited_at: '2026-03-15T00:00:00Z',
                rate_limit_reset_at: '2099-03-15T00:00:00Z'
              }
            }
          }
        })
      },
      global: {
        stubs: {
          Icon: true
        }
      }
    })

    // 模型限流 + 积分耗尽 → 不应显示 ⚡
    expect(wrapper.text()).toContain('CSon45')
    expect(wrapper.text()).not.toContain('⚡')
    // AICredits 积分耗尽状态应显示
    expect(wrapper.text()).toContain('admin.accounts.status.creditsExhausted')
  })
})
