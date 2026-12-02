
import AccountActionMenu from '../AccountActionMenu.vue'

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

describe('admin/account/AccountActionMenu', () => {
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
