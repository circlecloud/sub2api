import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import OpenAIQuotaResetCell from '../OpenAIQuotaResetCell.vue'
import ConfirmDialog from '@/components/common/ConfirmDialog.vue'
import type { Account } from '@/types'
import { refreshOpenAIQuota, resetOpenAIQuota, setOpenAIAllowCredits } from '@/api/admin/accounts'

vi.mock('@/api/admin/accounts', () => ({
  refreshOpenAIQuota: vi.fn(),
  resetOpenAIQuota: vi.fn(),
  setOpenAIAllowCredits: vi.fn(),
  refreshOpenAIReferrals: vi.fn(),
  sendOpenAIReferralInvite: vi.fn(),
}))

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  const { default: zhAccounts } = await import('@/i18n/locales/zh/admin/accounts')
  const creditTitles: Record<string, string> = {
    'admin.accounts.openaiCredits.enableHint': zhAccounts.accounts.openaiCredits.enableHint,
    'admin.accounts.openaiCredits.disableHint': zhAccounts.accounts.openaiCredits.disableHint,
  }
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string, params?: Record<string, unknown>) =>
        params?.time ? `${key}:${params.time}` : params?.count ? `${key}:${params.count}` : key,
    }),
  }
})

// 缓存水合会丢弃已过期的重置卡，因此缓存类用例必须使用未来时间。
const FUTURE_EXPIRY_EARLY = '2099-07-03T04:05:06Z'
const FUTURE_EXPIRY_LATE = '2099-07-05T04:05:06Z'
const PAST_EXPIRY = '2020-07-03T04:05:06Z'

function makeAccount(overrides: Partial<Account>): Account {
  return {
    id: 1,
    name: 'acc',
    platform: 'openai',
    type: 'oauth',
    proxy_id: null,
    concurrency: 3,
    priority: 50,
    status: 'active',
    error_message: null,
    last_used_at: null,
    expires_at: null,
    auto_pause_on_expired: false,
    created_at: '2026-01-01T00:00:00Z',
    updated_at: '2026-01-01T00:00:00Z',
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

// 第二个按钮(橙色)是 reset 按钮::disabled="resetting||loading||!canReset" :title="resetButtonTitle"
const resetButton = (wrapper: ReturnType<typeof mount>) =>
  wrapper.findAll('button')[1]

beforeEach(() => {
  vi.mocked(refreshOpenAIQuota).mockReset()
  vi.mocked(resetOpenAIQuota).mockReset()
  vi.mocked(setOpenAIAllowCredits).mockReset()
})

describe('OpenAIQuotaResetCell credit usage', () => {
  const withCredits = (balance: string | null = '123.9', overrides: Partial<Account> = {}) => makeAccount({
    extra: { codex_credits_snapshot: { credits: { balance, has_credits: true, unlimited: false }, fetched_at: 1 } },
    ...overrides
  })
  const selector = '[data-testid="openai-credits-toggle"]'

  it.each([
    { name: 'decimal precision', credits: balance, expected: balance.balance },
    { name: 'zero', credits: { has_credits: false, unlimited: false, balance: '0' }, expected: '0' },
    { name: 'unlimited takes precedence', credits: { has_credits: false, unlimited: true, balance: null }, expected: 'admin.accounts.openaiQuotaReset.pointsUnlimited' },
    { name: 'hidden balance', credits: { has_credits: true, unlimited: false, balance: null }, expected: 'admin.accounts.openaiQuotaReset.pointsAvailable' },
    { name: 'invalid balance', credits: { has_credits: true, unlimited: false, balance: 'NaN' }, expected: 'admin.accounts.openaiQuotaReset.pointsAvailable' },
    { name: 'absent credits', credits: undefined, expected: '—' },
    { name: 'null credits', credits: null, expected: '—' },
  ])('queries and displays $name independently of reset cards', async ({ credits, expected }) => {
    vi.mocked(refreshOpenAIQuota).mockResolvedValue({
      credits, fetched_at: 1770000000, cache_persisted: false, credits_cache_persisted: true,
    })
    const wrapper = mount(OpenAIQuotaResetCell, { props: { account: makeAccount({}) } })
    expect(points(wrapper).text()).toContain('—')
    await points(wrapper).trigger('click')
    await flushPromises()
    await wrapper.setProps({ usageCreditsSnapshot: { fetched_at: 3, credits: credits('80') } })
    expect(wrapper.get(selector).text()).toContain('80')
    expect(wrapper.get('[data-testid="quota-query"]').text()).toContain('2')
    expect(wrapper.text()).toContain('expiresAt')
    await wrapper.setProps({ account: withCredits('70', { extra: { codex_credits_snapshot: { fetched_at: 4, credits: credits('70') } } }) })
    expect(wrapper.get(selector).text()).toContain('70')
    await wrapper.setProps({ usageCreditsSnapshot: { fetched_at: 2, credits: credits('100') } })
    expect(wrapper.get(selector).text()).toContain('70')
    await wrapper.setProps({ usageCreditsSnapshot: undefined })
    expect(wrapper.get(selector).text()).toContain('70')
    expect(refreshOpenAIQuota).toHaveBeenCalledTimes(1)
    await wrapper.setProps({ account: withCredits('25', { id: 2 }), usageCreditsSnapshot: undefined })
    expect(wrapper.get(selector).text()).toContain('25')
    wrapper.unmount()
  })

  it.each(['usage', 'menu'] as const)('orders same-second observations from %s after a live query', async source => {
    const credits = (balance: string) => ({ balance, has_credits: true, unlimited: false })
    const snapshot = (nanos: string, balance?: string | null) => ({ fetched_at: 2, observed_at_unix_nano: nanos, credits: balance == null ? balance : credits(balance) })
    const wrapper = mount(OpenAIQuotaResetCell, { props: { account: withCredits('100') } })
    vi.mocked(refreshOpenAIQuota).mockResolvedValue({ ...snapshot('2000000001', '100'), cache_persisted: true, rate_limit_reset_credits: { available_count: 2 } })
    await wrapper.get('[data-testid="quota-query"]').trigger('click')
    await flushPromises()
    const apply = async (value: ReturnType<typeof snapshot>) => {
      if (source === 'usage') await wrapper.setProps({ usageCreditsSnapshot: value })
      else await wrapper.setProps({ account: withCredits('100', { extra: { codex_credits_snapshot: { ...value, credits: value.credits ?? null } } }) })
    }
    await apply(snapshot('2000000002', '80'))
    expect(wrapper.get(selector).text()).toContain('80')
    for (const [nanos, balance] of [['2000000003', '0'], ['2000000005', null], ['2000000007', undefined]] as const) {
      await apply(snapshot((BigInt(nanos) - 1n).toString(), '80'))
      expect(wrapper.get(selector).text()).toContain('80')
      await apply(snapshot(nanos, balance))
      expect(wrapper.find(selector).exists()).toBe(false)
      await apply(snapshot('2000000002', '80'))
      expect(wrapper.find(selector).exists()).toBe(false)
    }
    expect(wrapper.get('[data-testid="quota-query"]').text()).toContain('2')
    expect(refreshOpenAIQuota).toHaveBeenCalledTimes(1)
    wrapper.unmount()
  })

  it('keeps a newer usage observation when an older quota response completes or fails', async () => {
    const credits = (balance: string) => ({ balance, has_credits: true, unlimited: false })
    let resolve!: (value: Awaited<ReturnType<typeof refreshOpenAIQuota>>) => void
    vi.mocked(refreshOpenAIQuota).mockImplementationOnce(() => new Promise(done => { resolve = done }))
    const wrapper = mount(OpenAIQuotaResetCell, { props: { account: withCredits('100') } })
    await wrapper.get('[data-testid="quota-query"]').trigger('click')
    await wrapper.setProps({ usageCreditsSnapshot: { fetched_at: 3, observed_at_unix_nano: '2000000002', credits: credits('80') } })
    resolve({ fetched_at: 4, observed_at_unix_nano: '2000000001', credits: credits('100'), cache_persisted: true })
    await flushPromises()
    expect(wrapper.get(selector).text()).toContain('80')
    vi.mocked(refreshOpenAIQuota).mockRejectedValueOnce(new Error('offline'))
    await wrapper.get('[data-testid="quota-query"]').trigger('click')
    await flushPromises()
    expect(wrapper.get(selector).text()).toContain('80')
    await wrapper.setProps({ account: withCredits('25', { id: 2 }) })
    expect(wrapper.get(selector).text()).toContain('25')
    wrapper.unmount()
  })

  it.each([null, undefined, { balance: '0', has_credits: false, unlimited: false }])('accepts an observed empty credits value %j without falling back', async credits => {
    const wrapper = mount(OpenAIQuotaResetCell, { props: { account: withCredits('100') } })
    await wrapper.setProps({ usageCreditsSnapshot: { fetched_at: 3, credits } })
    expect(wrapper.find(selector).exists()).toBe(false)
    await wrapper.setProps({ usageCreditsSnapshot: { fetched_at: 2, credits: { balance: '80', has_credits: true, unlimited: false } } })
    expect(wrapper.find(selector).exists()).toBe(false)
    expect(refreshOpenAIQuota).not.toHaveBeenCalled()
    expect(resetButton(wrapper).attributes('disabled')).toBeDefined()
    wrapper.unmount()
  })

  it.each([['123.9', '123'], ['0.9', '0'], ['0', null], ['-1', null], ['invalid', null], ['Infinity', null], [null, 'admin.accounts.openaiCredits.available']])('renders raw balance %s as %s without fetching', (balance, label) => {
    const wrapper = mount(OpenAIQuotaResetCell, { props: { account: withCredits(balance) } })
    expect(wrapper.find(selector).exists()).toBe(label !== null)
    if (label !== null) expect(wrapper.get(selector).text()).toBe(`admin.accounts.openaiCredits.points ${label}`)
    expect(refreshOpenAIQuota).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it.each([{ type: 'web' }, { type: 'apikey' }, { parent_account_id: 3 }, { upstream_protocol: 'excel' }, { quota_dimension: 'spark' }] as Partial<Account>[])('hides unsupported identity %j', identity => {
    const wrapper = mount(OpenAIQuotaResetCell, { props: { account: withCredits('10', identity) } })
    expect(wrapper.find(selector).exists()).toBe(false)
    wrapper.unmount()
  })

  it.each([undefined, false, true])('renders green credits with state icons, interaction styles and a native title (%s)', enabled => {
    const account = withCredits('62500')
    account.extra!.openai_allow_credits = enabled
    const wrapper = mount(OpenAIQuotaResetCell, { props: { account } })
    const toggle = wrapper.get(selector)
    expect(toggle.element.tagName).toBe('BUTTON')
    expect(toggle.attributes('type')).toBe('button')
    expect(toggle.attributes('aria-pressed')).toBe(String(enabled === true))
    expect(toggle.attributes('title')).toBe(enabled
      ? '状态: 开启 套餐额度用完后 会消耗点数 点击关闭'
      : '状态: 关闭 套餐额度用完后 不会消耗点数 点击开启')
    expect(toggle.attributes('aria-describedby')).toBeUndefined()
    expect(toggle.classes()).toEqual(expect.arrayContaining([
      'text-emerald-700', 'dark:text-emerald-300', 'rounded', 'cursor-pointer',
      'enabled:hover:bg-emerald-50', 'dark:enabled:hover:bg-emerald-900/30',
      'enabled:active:bg-emerald-100', 'dark:enabled:active:bg-emerald-900/50',
      'focus-visible:outline-none', 'focus-visible:ring-2', 'focus-visible:ring-emerald-500',
      'disabled:cursor-not-allowed', 'disabled:opacity-50'
    ]))
    expect(toggle.classes().some(name => /^(dark:)?bg-/.test(name))).toBe(false)
    expect(toggle.text()).toBe('admin.accounts.openaiCredits.points 62500')
    const icon = toggle.findComponent(Icon)
    expect(icon.props('name')).toBe(enabled ? 'check' : 'ban')
    expect(icon.classes().includes('text-red-600')).toBe(!enabled)
    expect(icon.classes().includes('dark:text-red-400')).toBe(!enabled)
    expect(toggle.classes()).not.toContain('text-red-600')
    expect(toggle.classes()).not.toContain('dark:text-red-400')
    expect(icon.attributes('aria-hidden')).toBe('true')
    expect(toggle.element.firstElementChild).toBe(icon.element)
    wrapper.unmount()
  })

  it('provides matching English credit state hints', () => {
    expect(enAccounts.accounts.openaiCredits.enableHint).toBe('Status: Off. Credits will not be consumed after the plan quota is exhausted. Click to enable.')
    expect(enAccounts.accounts.openaiCredits.disableHint).toBe('Status: On. Credits will be consumed after the plan quota is exhausted. Click to disable.')
  })

  it('preserves its native title on hover and keyboard focus without toggling credits', async () => {
    const wrapper = mount(OpenAIQuotaResetCell, { props: { account: withCredits() } })
    const toggle = wrapper.get(selector)
    await toggle.trigger('mouseenter')
    await toggle.trigger('mouseleave')
    await toggle.trigger('focusin')
    await toggle.trigger('focusout')
    expect(toggle.attributes('title')).toBe('状态: 关闭 套餐额度用完后 不会消耗点数 点击开启')
    expect(toggle.attributes('aria-pressed')).toBe('false')
    expect(setOpenAIAllowCredits).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('disables an enabled policy and updates its icon and title after saving', async () => {
    const account = withCredits()
    account.extra!.openai_allow_credits = true
    const saved = { ...account, extra: { ...account.extra, openai_allow_credits: false } }
    vi.mocked(setOpenAIAllowCredits).mockResolvedValue(saved)
    const wrapper = mount(OpenAIQuotaResetCell, { props: { account } })
    await wrapper.get(selector).trigger('click')
    await flushPromises()
    expect(setOpenAIAllowCredits).toHaveBeenCalledWith(1, false)
    const toggle = wrapper.get(selector)
    expect(toggle.attributes('aria-pressed')).toBe('false')
    expect(toggle.findComponent(Icon).props('name')).toBe('ban')
    expect(toggle.attributes('title')).toBe('状态: 关闭 套餐额度用完后 不会消耗点数 点击开启')
    expect(wrapper.emitted('account-updated')?.[0]).toEqual([saved])
    wrapper.unmount()
  })

  it('blocks credit toggles while querying quota', async () => {
    let resolve!: (value: Awaited<ReturnType<typeof refreshOpenAIQuota>>) => void
    vi.mocked(refreshOpenAIQuota).mockReturnValue(new Promise(done => { resolve = done }))
    const wrapper = mount(OpenAIQuotaResetCell, { props: { account: withCredits() } })
    await wrapper.get('[data-testid="quota-query"]').trigger('click')
    expect(wrapper.get(selector).attributes('disabled')).toBeDefined()
    await wrapper.get(selector).trigger('click')
    expect(setOpenAIAllowCredits).not.toHaveBeenCalled()
    resolve({ credits: { balance: '123.9', has_credits: true, unlimited: false } })
    await flushPromises()
    expect(points(wrapper).text()).toContain('—')
    expect(wrapper.text()).not.toContain(balance.balance)
    wrapper.unmount()
  })

  it('shows unlimited and treats only explicit true as enabled', async () => {
    const account = withCredits()
    account.extra!.codex_credits_snapshot!.credits!.unlimited = true
    const wrapper = mount(OpenAIQuotaResetCell, { props: { account } })
    expect(wrapper.get(selector).text()).toContain('admin.accounts.openaiCredits.unlimited')
    expect(wrapper.get(selector).attributes('aria-pressed')).toBe('false')
    await wrapper.setProps({ account: { ...account, extra: { ...account.extra, openai_allow_credits: true } } })
    expect(wrapper.get(selector).attributes('aria-pressed')).toBe('true')
    wrapper.unmount()
  })

  it('saves once, updates only on success, and emits the returned account', async () => {
    let resolve!: (account: Account) => void
    vi.mocked(setOpenAIAllowCredits).mockReturnValue(new Promise(done => { resolve = done }))
    const account = withCredits()
    const wrapper = mount(OpenAIQuotaResetCell, { props: { account } })
    await wrapper.get(selector).trigger('click')
    await wrapper.get(selector).trigger('click')
    expect(setOpenAIAllowCredits).toHaveBeenCalledTimes(1)
    expect(setOpenAIAllowCredits).toHaveBeenCalledWith(1, true)
    expect(wrapper.get(selector).attributes('aria-pressed')).toBe('false')
    expect(wrapper.get(selector).attributes('disabled')).toBeDefined()
    const saved = { ...account, extra: { ...account.extra, openai_allow_credits: true } }
    resolve(saved)
    await flushPromises()
    expect(wrapper.get(selector).attributes('aria-pressed')).toBe('true')
    expect(wrapper.get(selector).classes()).toContain('text-emerald-700')
    expect(wrapper.get(selector).findComponent(Icon).props('name')).toBe('check')
    expect(wrapper.get(selector).attributes('title')).toBe('状态: 开启 套餐额度用完后 会消耗点数 点击关闭')
    expect(wrapper.emitted('account-updated')?.[0]).toEqual([saved])
    vi.mocked(setOpenAIAllowCredits).mockRejectedValue(new Error('save failed'))
    await wrapper.get(selector).trigger('click')
    await flushPromises()
    expect(setOpenAIAllowCredits).toHaveBeenLastCalledWith(1, false)
    expect(wrapper.get(selector).attributes('aria-pressed')).toBe('true')
    expect(wrapper.text()).toContain('save failed')
    wrapper.unmount()
  })

  it('ignores a save response after changing accounts', async () => {
    let resolve!: (account: Account) => void
    vi.mocked(setOpenAIAllowCredits).mockReturnValue(new Promise(done => { resolve = done }))
    const wrapper = mount(OpenAIQuotaResetCell, { props: { account: withCredits() } })
    await wrapper.get(selector).trigger('click')
    await wrapper.setProps({ account: withCredits('8', { id: 2 }) })
    resolve(withCredits('123.9', { extra: { openai_allow_credits: true } }))
    await flushPromises()
    expect(wrapper.get(selector).attributes('aria-pressed')).toBe('false')
    expect(wrapper.get(selector).attributes('disabled')).toBeUndefined()
    expect(wrapper.emitted('account-updated')).toBeUndefined()
    wrapper.unmount()
  })

  it('ignores a failed save after switching accounts and after unmount', async () => {
    let reject!: (error: Error) => void
    vi.mocked(setOpenAIAllowCredits).mockImplementation(() => new Promise((_resolve, fail) => { reject = fail }))
    const wrapper = mount(OpenAIQuotaResetCell, { props: { account: withCredits() } })
    await wrapper.get(selector).trigger('click')
    await wrapper.setProps({ account: withCredits('5', { id: 2 }) })
    reject(new Error('old account error'))
    await flushPromises()
    expect(wrapper.text()).not.toContain('old account error')
    await wrapper.get(selector).trigger('click')
    wrapper.unmount()
    reject(new Error('unmounted error'))
    await flushPromises()
    expect(wrapper.emitted('account-updated')).toBeUndefined()
  })

  it('hides credits when neither a number nor availability is known', () => {
    const account = withCredits(null)
    account.extra!.codex_credits_snapshot!.credits!.has_credits = false
    const wrapper = mount(OpenAIQuotaResetCell, { props: { account } })
    expect(wrapper.find(selector).exists()).toBe(false)
    expect(refreshOpenAIQuota).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('does not apply a pending response to another account row', async () => {
    let resolve!: (value: OpenAIQuotaRefreshResult) => void
    vi.mocked(refreshOpenAIQuota).mockReturnValue(new Promise((done) => { resolve = done }))
    const wrapper = mount(OpenAIQuotaResetCell, { props: { account: makeAccount({}) } })
    await points(wrapper).trigger('click')
    expect(points(wrapper).attributes('disabled')).toBeDefined()
    await wrapper.setProps({ account: makeAccount({ id: 2 }) })
    resolve({ credits: balance, fetched_at: 1770000000, cache_persisted: true, credits_cache_persisted: true })
    await flushPromises()
    expect(points(wrapper).text()).toContain('—')
    expect(points(wrapper).attributes('disabled')).toBeUndefined()
    wrapper.unmount()
  })
})

describe('OpenAIQuotaResetCell — 外审 F6:影子禁用重置', () => {
  it.each([
    { type: 'web' },
    { type: 'oauth' },
    { type: 'oauth', parent_account_id: 100, upstream_protocol: 'excel' }
  ] as const)('$type hydrates canonical snapshots across updates and remounts', async (identity) => {
    const key = 'codex_reset_credit_snapshot'
    const other = 'openai_oauth_codex_reset_credit_snapshot'
    const make = (count: number, expiresAt: string) => makeAccount({ ...identity, extra: {
      [key]: { available_count: count, credits: Array.from({ length: count }, () => ({ expires_at: expiresAt })) },
      [other]: { available_count: 9, credits: Array.from({ length: 9 }, () => ({ expires_at: FUTURE_EXPIRY_EARLY })) }
    } })
    const initial = make(1, FUTURE_EXPIRY_EARLY)
    const original = JSON.stringify(initial)
    const wrapper = mount(OpenAIQuotaResetCell, { props: { account: initial } })
    expect(wrapper.get('[data-testid="quota-query"]').text()).toBe('admin.accounts.openaiQuotaReset.count1')
    const expiry = wrapper.get('[title^="admin.accounts.openaiQuotaReset.expiresAtFull"]').attributes('title')
    const updated = make(2, FUTURE_EXPIRY_LATE)
    await wrapper.setProps({ account: updated })
    expect(wrapper.get('[data-testid="quota-query"]').text()).toBe('admin.accounts.openaiQuotaReset.count2')
    const updatedExpiry = wrapper.get('[title^="admin.accounts.openaiQuotaReset.expiresAtFull"]').attributes('title')
    expect(updatedExpiry).not.toBe(expiry)
    expect(JSON.stringify(initial)).toBe(original)
    wrapper.unmount()
    const reloaded = mount(OpenAIQuotaResetCell, { props: { account: updated } })
    expect(reloaded.get('[data-testid="quota-query"]').text()).toBe('admin.accounts.openaiQuotaReset.count2')
    expect(reloaded.get('[title^="admin.accounts.openaiQuotaReset.expiresAtFull"]').attributes('title')).toBe(updatedExpiry)
    expect(refreshOpenAIQuota).not.toHaveBeenCalled()
    reloaded.unmount()
  })

  it.each(['web', 'oauth'] as const)('%s treats historical-only reset credits as unknown', (type) => {
    const wrapper = mount(OpenAIQuotaResetCell, { props: { account: makeAccount({ type, extra: {
      openai_oauth_codex_reset_credit_snapshot: { available_count: 1, credits: [{ expires_at: FUTURE_EXPIRY_EARLY }] }
    } }) } })
    expect(wrapper.get('[data-testid="quota-query"]').text()).toBe('admin.accounts.openaiQuotaReset.count')
    expect(wrapper.get('[data-testid="quota-reset"]').attributes('disabled')).toBeDefined()
    wrapper.unmount()
  })

  it('Web shares reset credits and requires confirmation', async () => {
    const type = 'web'
    const account = makeAccount({ id: 8, type, extra: { codex_reset_credit_snapshot: { available_count: 1, credits: [{ expires_at: FUTURE_EXPIRY_EARLY }] } } })
    const wrapper = mount(OpenAIQuotaResetCell, { props: { account } })
    expect(wrapper.find('[data-testid="referral-open"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="quota-query"]').text()).toContain('1')
    expect(refreshOpenAIQuota).not.toHaveBeenCalled()
    vi.mocked(resetOpenAIQuota).mockResolvedValue({ success: true, account } as Awaited<ReturnType<typeof resetOpenAIQuota>>)
    await wrapper.get('[data-testid="quota-reset"]').trigger('click')
    expect(resetOpenAIQuota).not.toHaveBeenCalled()
    const dialog = wrapper.getComponent(ConfirmDialog)
    expect(dialog.props('show')).toBe(true)
    dialog.vm.$emit('confirm')
    await flushPromises()
    expect(resetOpenAIQuota).toHaveBeenCalledWith(8)
    expect(wrapper.emitted('account-updated')?.[0]).toEqual([account])
    wrapper.unmount()
  })
  it('影子账号(parent_account_id 非空)的 reset 按钮被禁用且提示在母账号重置', () => {
    const account = makeAccount({ parent_account_id: 100 })
    const wrapper = mount(OpenAIQuotaResetCell, { props: { account } })

    const btn = resetButton(wrapper)
    expect(btn.attributes('disabled')).toBeDefined()
    expect(btn.attributes('title')).toBe('admin.accounts.openaiQuotaReset.resetTooltipShadow')
    wrapper.unmount()
  })

  it('successful Excel reset without an account DTO preserves the recovery warning', async () => {
    const account = makeAccount({ id: 98501, parent_account_id: 98500, upstream_protocol: 'excel', extra: { codex_reset_credit_snapshot: { available_count: 1, credits: [{ expires_at: FUTURE_EXPIRY_LATE }] } } })
    vi.mocked(resetOpenAIQuota).mockResolvedValue({ code: 'success', windows_reset: 1, cache_refreshed: false, account_state_recovered: false, warning_code: 'account_state_refresh_failed' } as Awaited<ReturnType<typeof resetOpenAIQuota>>)
    const wrapper = mount(OpenAIQuotaResetCell, { props: { account } })
    await wrapper.get('[data-testid="quota-reset"]').trigger('click')
    wrapper.getComponent(ConfirmDialog).vm.$emit('confirm')
    await flushPromises()
    expect(resetOpenAIQuota).toHaveBeenCalledWith(account.id)
    expect(wrapper.text()).toContain('admin.accounts.openaiQuotaReset.resetAccountRefreshFailed')
    expect(wrapper.emitted('account-updated')).toBeUndefined()
    wrapper.unmount()
  })

  it('Excel影子重置保留操作确认和影子ID', async () => {
    const account = makeAccount({ id: 7, parent_account_id: 100, upstream_protocol: 'excel', extra: {
      codex_reset_credit_snapshot: { available_count: 1, credits: [{ expires_at: FUTURE_EXPIRY_EARLY }] }
    } })
    vi.mocked(resetOpenAIQuota).mockResolvedValue({ success: true, account } as Awaited<ReturnType<typeof resetOpenAIQuota>>)
    const wrapper = mount(OpenAIQuotaResetCell, { props: { account } })
    expect(resetButton(wrapper).attributes('disabled')).toBeUndefined()
    await resetButton(wrapper).trigger('click')
    expect(resetOpenAIQuota).not.toHaveBeenCalled()
    const dialog = wrapper.findComponent(ConfirmDialog)
    expect(dialog.props('message')).toBe('admin.accounts.openaiQuotaReset.confirmMessage:1')
    dialog.vm.$emit('confirm')
    await flushPromises()
    expect(resetOpenAIQuota).toHaveBeenCalledWith(7)
    wrapper.unmount()
  })

  it('普通账号(无 parent_account_id)未查询时禁用原因是「需先查询」而非影子提示', () => {
    const account = makeAccount({ parent_account_id: null })
    const wrapper = mount(OpenAIQuotaResetCell, { props: { account } })

    const btn = resetButton(wrapper)
    // 未加载数据时本就 disabled(无次数),但提示语必须是 needQuery,不得是 shadow 提示。
    expect(btn.attributes('title')).toBe('admin.accounts.openaiQuotaReset.resetTooltipNeedQuery')
    wrapper.unmount()
  })

  it('从账号 extra 缓存恢复重置卡次数和到期时间', () => {
    const account = makeAccount({
      parent_account_id: null,
      extra: {
        codex_reset_credit_snapshot: {
          available_count: 2,
          credits: [
            { expires_at: FUTURE_EXPIRY_LATE },
            { expires_at: FUTURE_EXPIRY_EARLY },
          ],
        },
      },
    })
    const wrapper = mount(OpenAIQuotaResetCell, { props: { account } })

    expect(refreshOpenAIQuota).not.toHaveBeenCalled()
    expect(wrapper.text()).toContain('admin.accounts.openaiQuotaReset.count')
    expect(wrapper.text()).toContain('admin.accounts.openaiQuotaReset.expiresAt:')
    expect(wrapper.text()).toContain('+1')
    expect(resetButton(wrapper).attributes('disabled')).toBeUndefined()
    wrapper.unmount()
  })

  it('缓存中的重置卡全部过期时视为未知,不点亮重置入口', () => {
    const account = makeAccount({
      parent_account_id: null,
      extra: {
        codex_reset_credit_snapshot: {
          available_count: 1,
          credits: [{ expires_at: PAST_EXPIRY }],
        },
      },
    })
    const wrapper = mount(OpenAIQuotaResetCell, { props: { account } })

    expect(wrapper.text()).not.toContain('admin.accounts.openaiQuotaReset.expiresAt:')
    const btn = resetButton(wrapper)
    expect(btn.attributes('disabled')).toBeDefined()
    expect(btn.attributes('title')).toBe('admin.accounts.openaiQuotaReset.resetTooltipNeedQuery')
    wrapper.unmount()
  })

  it('缓存次数向未过期的明细数量收敛', () => {
    const account = makeAccount({
      parent_account_id: null,
      extra: {
        codex_reset_credit_snapshot: {
          available_count: 3,
          credits: [
            { expires_at: PAST_EXPIRY },
            { expires_at: FUTURE_EXPIRY_EARLY },
          ],
        },
      },
    })
    const wrapper = mount(OpenAIQuotaResetCell, { props: { account } })

    expect(wrapper.text()).toContain('admin.accounts.openaiQuotaReset.count1')
    expect(wrapper.text()).not.toContain('+1')
    expect(resetButton(wrapper).attributes('disabled')).toBeUndefined()
    wrapper.unmount()
  })

  it('查询后默认折叠为最早到期时间,点击 +N 展开完整列表', async () => {
    vi.mocked(refreshOpenAIQuota).mockResolvedValue({
      rate_limit_reset_credits: {
        available_count: 3,
        credits: [
          { expires_at: '2026-07-05T04:05:06Z' },
          { expires_at: '2026-07-03T04:05:06Z' },
          { expires_at: 'not-a-date' },
        ],
      },
      fetched_at: 1770000000,
      cache_persisted: true,
    })

    const account = makeAccount({ parent_account_id: null })
    const wrapper = mount(OpenAIQuotaResetCell, { props: { account } })

    await wrapper.findAll('button')[0].trigger('click')
    await flushPromises()

    expect(refreshOpenAIQuota).toHaveBeenCalledWith(1)
    expect(wrapper.text()).toContain('admin.accounts.openaiQuotaReset.expiresAt:')
    expect(wrapper.text()).toContain('+2')
    expect(wrapper.text()).not.toContain('not-a-date')

    const toggle = wrapper.find('[data-testid="reset-credit-expiry-toggle"]')
    expect(toggle.exists()).toBe(true)
    expect(toggle.attributes('aria-expanded')).toBe('false')
    await toggle.trigger('click')

    expect(toggle.attributes('aria-expanded')).toBe('true')
    expect(wrapper.find('[data-testid="reset-credit-expiry-details"]').exists()).toBe(true)
    expect(wrapper.text()).toContain('not-a-date')
    expect(wrapper.text()).not.toContain('undefined')
    wrapper.unmount()
  })

  it('只有一张重置卡时不显示展开按钮', async () => {
    vi.mocked(refreshOpenAIQuota).mockResolvedValue({
      rate_limit_reset_credits: {
        available_count: 1,
        credits: [
          { expires_at: '2026-07-03T04:05:06Z' },
        ],
      },
      fetched_at: 1770000000,
      cache_persisted: true,
    })

    const account = makeAccount({ parent_account_id: null })
    const wrapper = mount(OpenAIQuotaResetCell, { props: { account } })

    await wrapper.findAll('button')[0].trigger('click')
    await flushPromises()

    expect(wrapper.find('[data-testid="reset-credit-expiry-toggle"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="reset-credit-expiry-details"]').exists()).toBe(false)
    expect(wrapper.text()).toContain('admin.accounts.openaiQuotaReset.expiresAt:')
    wrapper.unmount()
  })

  // 快照写库被拒绝(上游未返回到期明细)不得吞掉这次成功的上游读取,
  // 否则次数永远显示不出来、重置入口被永久禁用。
  it('快照持久化失败时仍显示实时次数并给出警告', async () => {
    vi.mocked(refreshOpenAIQuota).mockResolvedValue({
      rate_limit_reset_credits: { available_count: 2 },
      fetched_at: 1770000000,
      cache_persisted: false,
    })

    const account = makeAccount({ parent_account_id: null })
    const wrapper = mount(OpenAIQuotaResetCell, { props: { account } })

    await wrapper.findAll('button')[0].trigger('click')
    await flushPromises()

    expect(wrapper.text()).toContain('admin.accounts.openaiQuotaReset.count2')
    expect(wrapper.text()).toContain('admin.accounts.openaiQuotaReset.refreshCachePersistFailed')
    expect(resetButton(wrapper).attributes('disabled')).toBeUndefined()
    wrapper.unmount()
  })

  it('重置成功后直接使用响应中的最新缓存并回传恢复后的账号', async () => {
    const recoveredAccount = makeAccount({
      parent_account_id: null,
      status: 'active',
      error_message: null,
    })
    vi.mocked(resetOpenAIQuota).mockResolvedValue({
      code: 'success',
      windows_reset: 1,
      cache_refreshed: true,
      account_state_recovered: true,
      quota: {
        credits: { has_credits: true, unlimited: false, balance: '999.25' },
        rate_limit_reset_credits: {
          available_count: 0,
          credits: [],
        },
        fetched_at: 1770000000,
      },
      account: recoveredAccount,
    })
    const account = makeAccount({
      parent_account_id: null,
      extra: {
        codex_reset_credit_snapshot: {
          available_count: 1,
          credits: [{ expires_at: FUTURE_EXPIRY_EARLY }],
        },
      },
    })
    const wrapper = mount(OpenAIQuotaResetCell, { props: { account } })

    await resetButton(wrapper).trigger('click')
    wrapper.findComponent(ConfirmDialog).vm.$emit('confirm')
    await flushPromises()

    expect(resetOpenAIQuota).toHaveBeenCalledWith(1)
    expect(refreshOpenAIQuota).not.toHaveBeenCalled()
    expect(wrapper.text()).not.toContain('admin.accounts.openaiQuotaReset.expiresAt:')
    expect(wrapper.text()).toContain('admin.accounts.openaiQuotaReset.resetSuccess')
    expect(wrapper.emitted('account-updated')).toEqual([[recoveredAccount]])
    wrapper.unmount()
  })

  // 缓存回读失败不影响「账号状态已恢复」这一主目标:恢复后的账号行必须照常回传,
  // 否则列表会继续显示已经不存在的限流状态。
  it('缓存刷新失败时仍回传恢复后的账号并把次数标为未知', async () => {
    const recoveredAccount = makeAccount({
      parent_account_id: null,
      status: 'active',
      rate_limit_reset_at: null,
    })
    vi.mocked(resetOpenAIQuota).mockResolvedValue({
      code: 'success',
      windows_reset: 1,
      cache_refreshed: false,
      account_state_recovered: true,
      warning_code: 'reset_credit_cache_refresh_failed',
      account: recoveredAccount,
    })
    const account = makeAccount({
      parent_account_id: null,
      extra: {
        codex_reset_credit_snapshot: {
          available_count: 1,
          credits: [{ expires_at: FUTURE_EXPIRY_EARLY }],
        },
      },
    })
    const wrapper = mount(OpenAIQuotaResetCell, { props: { account } })

    await resetButton(wrapper).trigger('click')
    wrapper.findComponent(ConfirmDialog).vm.$emit('confirm')
    await flushPromises()

    expect(refreshOpenAIQuota).not.toHaveBeenCalled()
    // 次数未知(隐藏)但仍展示已持久化的到期明细,重置入口保持禁用直到重新查询。
    expect(wrapper.text()).not.toContain('admin.accounts.openaiQuotaReset.count1')
    expect(wrapper.text()).toContain('admin.accounts.openaiQuotaReset.expiresAt:')
    expect(wrapper.text()).toContain('admin.accounts.openaiQuotaReset.resetCacheRefreshFailed')
    expect(resetButton(wrapper).attributes('disabled')).toBeDefined()
    expect(wrapper.emitted('account-updated')).toEqual([[recoveredAccount]])
    wrapper.unmount()
  })

  it('账号状态恢复失败时停止后续步骤并提示手动恢复', async () => {
    vi.mocked(resetOpenAIQuota).mockResolvedValue({
      code: 'success',
      windows_reset: 1,
      cache_refreshed: false,
      account_state_recovered: false,
      warning_code: 'account_state_recovery_failed',
    })
    const account = makeAccount({
      parent_account_id: null,
      extra: {
        codex_reset_credit_snapshot: {
          available_count: 1,
          credits: [{ expires_at: FUTURE_EXPIRY_EARLY }],
        },
      },
    })
    const wrapper = mount(OpenAIQuotaResetCell, { props: { account } })

    await resetButton(wrapper).trigger('click')
    wrapper.findComponent(ConfirmDialog).vm.$emit('confirm')
    await flushPromises()

    expect(refreshOpenAIQuota).not.toHaveBeenCalled()
    expect(wrapper.text()).toContain('admin.accounts.openaiQuotaReset.resetAccountRecoveryFailed')
    expect(resetButton(wrapper).attributes('disabled')).toBeDefined()
    expect(wrapper.emitted('account-updated')).toBeUndefined()
    wrapper.unmount()
  })
})

describe('OpenAIQuotaResetCell live queries and lifecycle', () => {
  const cached = (count: number) => makeAccount({ extra: { codex_reset_credit_snapshot: {
    available_count: count, credits: Array.from({ length: count }, () => ({ expires_at: FUTURE_EXPIRY_EARLY }))
  } } })
  const countText = (wrapper: ReturnType<typeof mount>) => wrapper.findAll('button')[0].text()

  it('rehydrates same-id snapshots and clears removed cache without an upstream query', async () => {
    const wrapper = mount(OpenAIQuotaResetCell, { props: { account: cached(2) } })
    await wrapper.setProps({ account: cached(1) })
    expect(countText(wrapper)).toContain('count1')
    await wrapper.setProps({ account: makeAccount({ extra: {} }) })
    expect(countText(wrapper)).not.toMatch(/count\d/)
    expect(refreshOpenAIQuota).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it.each([true, false])('preserves successful live query against stale props when cache_persisted=%s', async cache_persisted => {
    const live = { fetched_at: 1770000000, cache_persisted, rate_limit_reset_credits: { available_count: 3 } }
    vi.mocked(refreshOpenAIQuota).mockResolvedValue(live)
    const wrapper = mount(OpenAIQuotaResetCell, { props: { account: cached(1) } })
    await wrapper.findAll('button')[0].trigger('click')
    await flushPromises()
    expect(wrapper.emitted('account-updated')).toBeUndefined()
    await wrapper.setProps({ account: cached(2) })
    expect(countText(wrapper)).toContain('count3')
    if (!cache_persisted) expect(wrapper.text()).toContain('admin.accounts.openaiQuotaReset.refreshCachePersistFailed')
    wrapper.unmount()
  })

  it.each(['resolve', 'reject'])('fences late query %s across A to B to A', async outcome => {
    let resolve!: (value: Awaited<ReturnType<typeof refreshOpenAIQuota>>) => void
    let reject!: (reason: Error) => void
    vi.mocked(refreshOpenAIQuota).mockImplementationOnce(() => new Promise((yes, no) => { resolve = yes; reject = no }))
    const wrapper = mount(OpenAIQuotaResetCell, { props: { account: cached(1) } })
    await wrapper.findAll('button')[0].trigger('click')
    await wrapper.setProps({ account: { ...cached(2), id: 2 } })
    await wrapper.setProps({ account: cached(0) })
    vi.mocked(refreshOpenAIQuota).mockResolvedValue({ fetched_at: 2, cache_persisted: false, rate_limit_reset_credits: { available_count: 4 } })
    await wrapper.findAll('button')[0].trigger('click')
    await flushPromises()
    if (outcome === 'resolve') resolve({ fetched_at: 1, cache_persisted: true, rate_limit_reset_credits: { available_count: 9 } })
    else reject(new Error('obsolete query'))
    await flushPromises()
    expect(countText(wrapper)).toContain('count4')
    expect(wrapper.text()).not.toContain('obsolete query')
    wrapper.unmount()
  })

  it.each(['account', 'unmount'])('fences an in-flight reset after %s changes', async change => {
    let finish!: (value: Awaited<ReturnType<typeof resetOpenAIQuota>>) => void
    vi.mocked(resetOpenAIQuota).mockImplementationOnce(() => new Promise(resolve => { finish = resolve }))
    const wrapper = mount(OpenAIQuotaResetCell, { props: { account: cached(1) } })
    await resetButton(wrapper).trigger('click')
    wrapper.getComponent(ConfirmDialog).vm.$emit('confirm')
    if (change === 'account') {
      await wrapper.setProps({ account: { ...cached(2), id: 2 } })
      await wrapper.setProps({ account: cached(1) })
    } else wrapper.unmount()
    finish({ code: 'success', windows_reset: 1, cache_refreshed: true, account_state_recovered: true, account: cached(0) })
    await flushPromises()
    expect(wrapper.emitted('account-updated')).toBeUndefined()
    if (change !== 'unmount') { expect(countText(wrapper)).toContain('count1'); wrapper.unmount() }
  })
})

describe('OpenAIQuotaResetCell 自动用卡运行态', () => {
  it.each([
    ['checking', 'checking'],
    ['available', 'available'],
    ['resetting', 'resetting'],
    ['success', 'success'],
    ['no_credit', 'noCredit'],
    ['failed', 'failed'],
  ] as const)('展示 %s 状态且不需要暴露卡标识', (status, labelKey) => {
    const account = makeAccount({
      extra: {
        auto_reset_credit_enabled: true,
        codex_auto_reset_credit_state: {
          status,
          trigger_window: '5h',
          available_count: 1,
          checked_at: '2099-07-03T04:05:06Z',
          error_code: status === 'failed' ? 'RESET_FAILED' : undefined,
        },
      },
    })
    const wrapper = mount(OpenAIQuotaResetCell, { props: { account } })
    const state = wrapper.get('[data-testid="auto-reset-credit-state"]')
    expect(state.text()).toContain(`admin.accounts.openaiQuotaReset.autoStatus.${labelKey}`)
    expect(state.text()).toContain('5h')
    expect(state.text()).not.toContain('credit_id')
    wrapper.unmount()
  })

  it('开关关闭时不显示历史运行态', () => {
    const account = makeAccount({
      extra: {
        auto_reset_credit_enabled: false,
        codex_auto_reset_credit_state: { status: 'success', available_count: 1 },
      },
    })
    const wrapper = mount(OpenAIQuotaResetCell, { props: { account } })
    expect(wrapper.find('[data-testid="auto-reset-credit-state"]').exists()).toBe(false)
    wrapper.unmount()
  })
})
