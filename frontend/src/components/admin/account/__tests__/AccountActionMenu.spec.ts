import { enableAutoUnmount, mount } from '@vue/test-utils'
import { afterEach, describe, expect, it, vi } from 'vitest'

import AccountActionMenu from '../AccountActionMenu.vue'

enableAutoUnmount(afterEach)
afterEach(() => vi.useRealTimers())

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string) => key
    })
  }
})

vi.mock('@/components/icons', () => ({
  Icon: {
    name: 'Icon',
    props: ['name', 'size'],
    template: '<span data-test="icon" />'
  }
}))

const mountMenu = (account: Record<string, unknown>) => mount(AccountActionMenu, {
  props: {
    show: true,
    anchorRect: new DOMRect(10, 10, 20, 20),
    account: {
      id: 42,
      name: 'Account',
      platform: 'openai',
      type: 'web',
      ...((account.credentials as Record<string, unknown> | undefined)?.oauth_flow === 'siwc' ? { openai_siwc_eligibility: { version: 1, eligible: (account.credentials as Record<string, unknown>).siwc_authorization_status === 'authorized' } } : {}),
      ...account
    } as any
  },
  global: {
    stubs: {
      teleport: true
    }
  },
  attachTo: document.body
})

const siwcShadow = { type: 'oauth', parent_account_id: 12, upstream_protocol: 'siwc', quota_dimension: 'global' }

describe('admin/account/AccountActionMenu', () => {
  it.each(['oauth', 'web'])('offers SIWC creation for an eligible %s parent without a shadow', async type => {
    const wrapper = mountMenu({ type })
    const action = wrapper.get('[data-testid="siwc-shadow-action"]')
    expect(action.text()).toBe('admin.accounts.siwc.createShadow')
    await action.trigger('click')
    expect(wrapper.emitted('create-siwc-shadow')).toEqual([[wrapper.props('account')]])
  })

  it.each([{ siwc_shadow_id: 53 }, { siwc_authorization_manageable: false }])('hides SIWC creation for parent projection %j', projection => {
    const wrapper = mountMenu({ type: 'oauth', ...projection })
    expect(wrapper.find('[data-testid="siwc-shadow-action"]').exists()).toBe(false)
    expect(wrapper.text()).toContain('admin.accounts.reAuthorize')
  })

  it('exposes authorization and parent usage actions on the SIWC shadow', async () => {
    const wrapper = mountMenu({ ...siwcShadow, credentials: { oauth_flow: 'siwc' } })
    for (const key of ['admin.accounts.testConnection', 'admin.scheduledTests.schedule']) {
      const button = wrapper.findAll('button').find(button => button.text().includes(key))!
      expect(button.attributes()).toHaveProperty('disabled')
    }
    for (const key of ['admin.accounts.setPrivacy', 'admin.accounts.createSparkShadow', 'admin.accounts.createExcelShadow', 'admin.accounts.duplicateAccount']) expect(wrapper.text()).not.toContain(key)
    expect(wrapper.find('[data-testid="siwc-shadow-action"]').exists()).toBe(false)
    const reauthorize = wrapper.findAll('button').find(button => button.text() === 'admin.accounts.reAuthorize')!
    await reauthorize.trigger('click')
    expect(wrapper.emitted('reauth')).toEqual([[wrapper.props('account')]])
    expect(wrapper.text()).toContain('admin.accounts.siwc.revoke')
    expect(wrapper.text()).toContain('admin.accounts.refreshToken')
    expect(wrapper.text()).toContain('admin.accounts.refreshUsageWindow')
  })

  it.each([{ type: 'oauth' }, { ...siwcShadow, parent_account_id: undefined }])('blocks authorization actions without a verified parent relationship: %j', shape => {
    const wrapper = mountMenu({ ...shape, credentials: { oauth_flow: 'siwc' } })
    for (const key of ['admin.accounts.reAuthorize', 'admin.accounts.refreshToken', 'admin.accounts.siwc.revoke']) {
      expect(wrapper.text()).not.toContain(key)
    }
    expect(wrapper.find('[data-testid="siwc-shadow-action"]').exists()).toBe(false)
  })

  it('honors separate SIWC authorization and quota refresh permissions', () => {
    const restricted = mountMenu({ ...siwcShadow, siwc_authorization_manageable: false, siwc_usage_refreshable: true })
    expect(restricted.text()).not.toContain('admin.accounts.reAuthorize')
    expect(restricted.text()).not.toContain('admin.accounts.siwc.revoke')
    expect(restricted.text()).not.toContain('admin.accounts.refreshToken')
    expect(restricted.text()).toContain('admin.accounts.refreshUsageWindow')

    const cachedOnly = mountMenu({ ...siwcShadow, siwc_usage_readable: true, siwc_usage_refreshable: false })
    expect(cachedOnly.text()).toContain('admin.accounts.reAuthorize')
    expect(cachedOnly.text()).not.toContain('admin.accounts.refreshUsageWindow')
  })

  it.each(['authorized', 'pending', 'scope_insufficient', 'revoked', 'unknown'])('gates SIWC test and scheduled test by %s authorization', async status => {
    const wrapper = mountMenu({ ...siwcShadow, schedulable: false, credentials: { oauth_flow: 'siwc', siwc_authorization_status: status } })
    for (const [label, event] of [['admin.accounts.testConnection', 'test'], ['admin.scheduledTests.schedule', 'schedule']]) {
      const button = wrapper.findAll('button').find(item => item.text().includes(label!))!
      expect(button.attributes('disabled') !== undefined).toBe(status !== 'authorized')
      if (status === 'authorized') {
        await button.trigger('click')
        expect(wrapper.emitted(event!)).toHaveLength(1)
        expect((wrapper.emitted(event!)![0]![0] as any).schedulable).toBe(false)
      } else {
        expect(button.attributes('title')).toBe(`admin.accounts.siwc.status.${status}`)
      }
    }
    expect(wrapper.text()).not.toContain('admin.accounts.setPrivacy')
    expect(wrapper.text()).toContain('admin.accounts.refreshUsageWindow')
  })

  it.each([undefined, { version: 2, eligible: true }, { version: 1, eligible: false, reason: 'OPENAI_SIWC_REGISTRATION_INVALID' }])('keeps authorized SIWC inference closed for projection %j', eligibility => {
    const wrapper = mountMenu({ ...siwcShadow, credentials: { oauth_flow: 'siwc', siwc_authorization_status: 'authorized' }, openai_siwc_eligibility: eligibility })
    for (const label of ['admin.accounts.testConnection', 'admin.scheduledTests.schedule']) {
      expect(wrapper.findAll('button').find(button => button.text().includes(label))!.attributes()).toHaveProperty('disabled')
    }
  })

  const modelLimit = { rate_limited_at: '2026-01-01T00:00:00Z', rate_limit_reset_at: '2099-01-01T00:00:00Z' }

  it.each([null, '2000-01-01T00:00:00Z'])('Excel 自身冷却为空或到期时不提供恢复项：%s', (rate_limit_reset_at) => {
    const wrapper = mountMenu({ type: 'oauth', parent_account_id: 1, upstream_protocol: 'excel', quota_dimension: 'global', rate_limit_reset_at })
    expect(wrapper.text()).not.toContain('admin.accounts.recoverState')
    wrapper.unmount()
  })

  it.each([
    { type: 'web', extra: { model_rate_limits: { 'web-model': modelLimit } } },
    { type: 'web', rate_limit_reset_at: modelLimit.rate_limit_reset_at },
    { type: 'web', status: 'error' },
    { type: 'oauth', parent_account_id: 1, upstream_protocol: 'excel', quota_dimension: 'global',
      rate_limit_reset_at: modelLimit.rate_limit_reset_at },
    { type: 'oauth', parent_account_id: 1, upstream_protocol: 'excel', quota_dimension: 'global',
      temp_unschedulable_until: modelLimit.rate_limit_reset_at },
    { type: 'oauth', parent_account_id: 1, upstream_protocol: 'excel', quota_dimension: 'global',
      overload_until: modelLimit.rate_limit_reset_at },
  ])('自身限流、错误及 Excel 影子保留有效恢复操作：%j', async (account) => {
    const wrapper = mountMenu(account)
    const button = wrapper.findAll('button').find(button => button.text().includes('admin.accounts.recoverState'))
    expect(button).toBeTruthy()
    await button!.trigger('click')
    expect(wrapper.emitted('recover-state')?.[0]?.[0]).toMatchObject(account)
    expect(wrapper.emitted('close')).toHaveLength(1)
    wrapper.unmount()
  })

  const intelligenceModel = (patch: Record<string, unknown> = {}) => ({
    model: 'upstream', request_model: 'alias', blocked: true,
    cooldown_until: modelLimit.rate_limit_reset_at, cooldown_reason: 'intelligence_degraded',
     history: [], ...patch,
  })
  const intelligenceStatus = (patch: Record<string, unknown> = {}) => ({
    engine: 'lm-detector', enabled: true, applicable: true, history_count: 5, models: [intelligenceModel(patch)],
  })

  it('有效降智模型冷却复用账号级恢复状态事件', async () => {
    const account = { status: 'active', extra: { allow_overages: true }, intelligence_status: intelligenceStatus() }
    const wrapper = mountMenu(account)
    const button = wrapper.findAll('button').find(button => button.text().includes('admin.accounts.recoverState'))
    expect(button).toBeTruthy()
    await button!.trigger('click')
    expect(wrapper.emitted('recover-state')).toEqual([[wrapper.props('account')]])
    expect(wrapper.emitted('recover-state')?.[0]?.[0]).toMatchObject(account)
    expect(wrapper.emitted('close')).toHaveLength(1)
  })

  it.each([
    { blocked: false },
    { cooldown_until: '2000-01-01T00:00:00Z' },
    { cooldown_until: 'invalid-date' },
    { cooldown_until: undefined },
    { cooldown_reason: undefined },
  ])('历史不匹配或降智冷却无效时不提供恢复项：%j', (patch) => {
    const wrapper = mountMenu({
      status: 'active', intelligence_status: intelligenceStatus({ ...patch, history: [{ engine: 'lm-detector', round_id: 'round', checked_at: '2026-01-01', request_model: 'alias', upstream_model: 'upstream', execution: { status: 'completed', completed_samples: 3, total_samples: 3, requests: 3 }, analysis: { status: 'scored', calibrated: true, valid_samples: 3, probability: null }, comparison: { status: 'mismatch' }, policy: { applied: false }, source: {} }] }),
      extra: { model_rate_limits: {
        'openai:intelligence:internal-scope-hash': { ...modelLimit, reason: 'intelligence_degraded' },
        'openai:intelligence:legacy-scope': { ...modelLimit, reason: 'openai:intelligence:openai:intelligence:result:v2:legacy' },
      } },
    })
    expect(wrapper.text()).not.toContain('admin.accounts.recoverState')
  })

  it('降智冷却到期后移除恢复入口，普通冷却仍可恢复', async () => {
    vi.useFakeTimers({ toFake: ['Date', 'setInterval', 'clearInterval'] })
    vi.setSystemTime(new Date('2026-11-01T00:00:00Z'))
    const account = { status: 'active', intelligence_status: intelligenceStatus({ cooldown_until: '2026-11-01T00:00:02Z' }) }
    const wrapper = mountMenu(account)
    expect(wrapper.text()).toContain('admin.accounts.recoverState')
    await vi.advanceTimersByTimeAsync(2000)
    expect(wrapper.text()).not.toContain('admin.accounts.recoverState')
    await wrapper.setProps({ account: { ...wrapper.props('account')!, extra: { model_rate_limits: { ordinary: modelLimit } } } })
    expect(wrapper.text()).toContain('admin.accounts.recoverState')
  })

  it('emits privacy setting for OpenAI Web accounts', async () => {
    const type = 'web'
    const wrapper = mountMenu({ platform: 'openai', type })
    const button = wrapper.findAll('button').find(button => button.text().includes('admin.accounts.setPrivacy'))

    expect(button).toBeTruthy()
    await button!.trigger('click')
    expect(wrapper.emitted('set-privacy')?.[0]?.[0]).toMatchObject({ id: 42, type })
    expect(wrapper.emitted('close')).toHaveLength(1)
    wrapper.unmount()
  })

  it.each([
    { platform: 'openai', type: 'oauth' },
    { platform: 'antigravity', type: 'oauth' }
  ])('shows privacy setting for $platform OAuth accounts', (account) => {
    const wrapper = mountMenu(account)
    expect(wrapper.text()).toContain('admin.accounts.setPrivacy')
    wrapper.unmount()
  })

  it.each([
    { platform: 'openai', type: 'apikey' },
    { platform: 'antigravity', type: 'web' },
    { platform: 'openai', type: 'oauth', parent_account_id: 1 },
    { platform: 'openai', type: 'web', parent_account_id: 1 }
  ])('hides privacy setting for unsupported or shadow accounts: %j', (account) => {
    const wrapper = mountMenu(account)
    expect(wrapper.text()).not.toContain('admin.accounts.setPrivacy')
    wrapper.unmount()
  })

  it('shows re-authorization action for OpenAI Login accounts', () => {
    const wrapper = mountMenu({ platform: 'openai', type: 'web' })

    expect(wrapper.text()).toContain('admin.accounts.reAuthorize')
  })

  it('hides re-authorization action for Kiro API Key accounts', () => {
    const wrapper = mountMenu({ platform: 'kiro', type: 'apikey' })

    expect(wrapper.text()).not.toContain('admin.accounts.reAuthorize')
  })

  it('shows re-authorization action for Kiro OAuth accounts', () => {
    const wrapper = mountMenu({ platform: 'kiro', type: 'oauth' })

    expect(wrapper.text()).toContain('admin.accounts.reAuthorize')
  })

  it('shows usage refresh action for OpenAI Login accounts', () => {
    const wrapper = mountMenu({ platform: 'openai', type: 'web' })

    expect(wrapper.text()).toContain('admin.accounts.refreshUsageWindow')
  })

  it('shows usage refresh action for Kiro OAuth accounts', () => {
    const wrapper = mountMenu({ platform: 'kiro', type: 'oauth' })

    expect(wrapper.text()).toContain('admin.accounts.refreshUsageWindow')
  })

  it('shows usage refresh action for Kiro API Key accounts', () => {
    const wrapper = mountMenu({ platform: 'kiro', type: 'apikey' })

    expect(wrapper.text()).toContain('admin.accounts.refreshUsageWindow')
  })

  it('emits usage refresh for OpenAI Login accounts', async () => {
    const wrapper = mountMenu({ platform: 'openai', type: 'web' })
    const refreshButton = wrapper.findAll('button').find(button => button.text().includes('admin.accounts.refreshUsageWindow'))

    expect(refreshButton).toBeTruthy()
    await refreshButton!.trigger('click')

    expect(wrapper.emitted('refresh-usage-window')?.[0]?.[0]).toMatchObject({ id: 42, type: 'web' })
  })

  it('emits reauth for OpenAI Login accounts', async () => {
    const wrapper = mountMenu({ platform: 'openai', type: 'web' })
    const reauthButton = wrapper.findAll('button').find(button => button.text().includes('admin.accounts.reAuthorize'))

    expect(reauthButton).toBeTruthy()
    await reauthButton!.trigger('click')

    expect(wrapper.emitted('reauth')?.[0]?.[0]).toMatchObject({ id: 42, type: 'web' })
  })
})
