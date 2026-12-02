import { describe, expect, it, vi } from 'vitest'
import { DOMWrapper, mount } from '@vue/test-utils'
import AccountActionMenu from '../AccountActionMenu.vue'
import AccountBulkActionsBar from '../AccountBulkActionsBar.vue'
import Icon from '@/components/icons/Icon.vue'
import type { Account } from '@/types'
import { OPENAI_WEB_PLATFORM_CLIENT_ID, OPENAI_WEB_EXCEL_CLIENT_ID, OPENAI_WEB_CHATGPT_CLIENT_ID } from '@/composables/useOpenAIOAuth'

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string) => key,
    }),
  }
})

function makeAccount(overrides: Partial<Account>): Account {
  return {
    id: 1,
    name: 'test-account',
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

const anchorRect = new DOMRect(100, 100, 24, 24)

// AccountActionMenu uses <Teleport to="body">; content is rendered in document.body, not in wrapper.
const getBodyText = () => document.body.textContent ?? ''
const getBodyButtons = () => Array.from(document.body.querySelectorAll('button'))

describe('AccountActionMenu — spark shadow 按钮可见性', () => {
  it.each([
    ['web', { client_id: OPENAI_WEB_PLATFORM_CLIENT_ID, refresh_token: 'rt' }, true],
    ['web', { client_id: OPENAI_WEB_EXCEL_CLIENT_ID, refresh_token: 'rt' }, true],
    ['web', { session: { client_id: OPENAI_WEB_EXCEL_CLIENT_ID, refresh_token: 'rt' } }, true],
    ['web', { client_id: OPENAI_WEB_CHATGPT_CLIENT_ID, refresh_token: 'rt' }, false],
    ['web', { client_id: OPENAI_WEB_PLATFORM_CLIENT_ID }, false],
    ['web', { client_id: OPENAI_WEB_EXCEL_CLIENT_ID, refresh_token: ' ' }, false],
    ['web', { client_id: 'unknown', refresh_token: 'rt' }, false],
    ['web', { refresh_token: 'rt' }, true],
    ['web', { client_id: 123, session: { client_id: OPENAI_WEB_EXCEL_CLIENT_ID, refresh_token: 'rt' } }, true],
    ['web', { client_id: OPENAI_WEB_CHATGPT_CLIENT_ID, session: { client_id: OPENAI_WEB_EXCEL_CLIENT_ID, refresh_token: 'rt' } }, false],
    ['oauth', {}, true],
    ['setup-token', {}, true]
  ] as const)('token refresh eligibility: %s %j => %s', (type, credentials, expected) => {
    const wrapper = mount(AccountActionMenu, {
      props: { show: true, account: makeAccount({ type, credentials, parent_account_id: null }), anchorRect },
      attachTo: document.body
    })
    expect(getBodyText().includes('admin.accounts.refreshToken')).toBe(expected)
    wrapper.unmount()
  })

  it.each([
    ['spark', 'createSparkShadow', 'text-amber-600'],
    ['excel', 'createExcelShadow', 'text-emerald-600'],
  ])('单个与批量 %s 创建入口使用一致的图标和颜色', async (kind, label, color) => {
    const menu = mount(AccountActionMenu, {
      props: { show: true, account: makeAccount({ parent_account_id: null }), anchorRect },
      attachTo: document.body,
    })
    const bar = mount(AccountBulkActionsBar, { props: { selectedIds: [1] } })
    try {
      await bar.get('[data-test="selected-bulk-operations-menu"]').trigger('click')
      const singleButton = new DOMWrapper(getBodyButtons().find(button => button.textContent?.includes(`admin.accounts.${label}`))!)
      const bulkButton = bar.get(`[data-test="bulk-create-${kind}-shadow"]`)
      for (const button of [singleButton, bulkButton]) {
        expect(button.classes()).toContain(color)
        expect(button.find('svg path').exists()).toBe(true)
      }
      expect(bulkButton.findComponent(Icon).props()).toMatchObject({ name: 'sparkles', size: 'sm' })
      expect(singleButton.get('svg').html()).toBe(bulkButton.get('svg').html())
    } finally {
      menu.unmount()
      bar.unmount()
    }
  })

  it('OpenAI OAuth 母账号显示Excel创建入口并发出事件和关闭菜单', async () => {
    const account = makeAccount({ parent_account_id: null })
    const wrapper = mount(AccountActionMenu, {
      props: { show: true, account, anchorRect },
      attachTo: document.body,
    })
    const button = getBodyButtons().find(b => b.textContent?.includes('admin.accounts.createExcelShadow'))
    expect(button).toBeDefined()
    button!.click()
    await wrapper.vm.$nextTick()
    expect(wrapper.emitted('create-excel-shadow')).toEqual([[account]])
    expect(wrapper.emitted('close')).toHaveLength(1)
    expect(wrapper.emitted('create-spark-shadow')).toBeUndefined()
    wrapper.unmount()
  })

  it.each([
    { parent_account_id: 42, quota_dimension: 'spark', upstream_protocol: 'default' },
    { parent_account_id: 42, quota_dimension: 'global', upstream_protocol: 'excel' },
    { platform: 'antigravity', type: 'oauth' },
    { platform: 'openai', type: 'apikey' },
    { platform: 'openai', type: 'setup-token' },
  ] satisfies Partial<Account>[])('影子与非OpenAI OAuth母账号隐藏Excel创建入口：%j', (overrides) => {
    const wrapper = mount(AccountActionMenu, {
      props: { show: true, account: makeAccount(overrides), anchorRect },
      attachTo: document.body,
    })
    expect(getBodyText()).not.toContain('admin.accounts.createExcelShadow')
    expect(getBodyText()).not.toContain('admin.accounts.createSparkShadow')
    wrapper.unmount()
  })

  it('Web父账号支持Excel创建，保留Spark限制', () => {
    const type = 'web'
    const account = makeAccount({ type, parent_account_id: null })
    const wrapper = mount(AccountActionMenu, { props: { show: true, account, anchorRect }, attachTo: document.body })
    expect(getBodyText()).toContain('admin.accounts.createExcelShadow')
    expect(getBodyText()).not.toContain('admin.accounts.createSparkShadow')
    wrapper.unmount()
  })

  it('Excel影子以自身身份开放凭据操作', async () => {
    const account = makeAccount({ parent_account_id: 42, quota_dimension: 'global', upstream_protocol: 'excel' })
    const wrapper = mount(AccountActionMenu, {
      props: { show: true, account, anchorRect },
      attachTo: document.body,
    })
    expect(getBodyText()).not.toContain('admin.accounts.excelSharedResourceHint')
    for (const action of ['reAuthorize', 'refreshToken']) {
      const button = getBodyButtons().find(b => b.textContent?.includes(`admin.accounts.${action}`))!
      expect(button).toBeDefined()
      button.click()
    }
    await wrapper.vm.$nextTick()
    expect(wrapper.emitted('reauth')).toEqual([[account]])
    expect(wrapper.emitted('refresh-token')).toEqual([[account]])
    for (const action of ['duplicateAccount', 'setPrivacy']) {
      expect(getBodyText()).not.toContain(`admin.accounts.${action}`)
    }
    wrapper.unmount()
  })

  it('普通账号显示「复制账号」按钮', () => {
    const account = makeAccount({ platform: 'anthropic', type: 'apikey', parent_account_id: null })
    const wrapper = mount(AccountActionMenu, {
      props: { show: true, account, anchorRect },
      attachTo: document.body,
    })
    expect(getBodyText()).toContain('admin.accounts.duplicateAccount')
    wrapper.unmount()
  })

  it('影子账号隐藏「复制账号」按钮', () => {
    const account = makeAccount({ platform: 'openai', type: 'oauth', parent_account_id: 42 })
    const wrapper = mount(AccountActionMenu, {
      props: { show: true, account, anchorRect },
      attachTo: document.body,
    })
    expect(getBodyText()).not.toContain('admin.accounts.duplicateAccount')
    wrapper.unmount()
  })

  it.each(['oauth', 'setup-token'] as const)('%s 账号隐藏「复制账号」按钮，避免共享可轮换令牌', (type) => {
    const account = makeAccount({ platform: 'openai', type, parent_account_id: null })
    const wrapper = mount(AccountActionMenu, {
      props: { show: true, account, anchorRect },
      attachTo: document.body,
    })
    expect(getBodyText()).not.toContain('admin.accounts.duplicateAccount')
    wrapper.unmount()
  })

  it('点击「复制账号」触发 duplicate 事件并携带 account', async () => {
    const account = makeAccount({ platform: 'anthropic', type: 'apikey', parent_account_id: null })
    const wrapper = mount(AccountActionMenu, {
      props: { show: true, account, anchorRect },
      attachTo: document.body,
    })

    const duplicateBtn = getBodyButtons().find(b => b.textContent?.includes('admin.accounts.duplicateAccount'))
    expect(duplicateBtn).toBeDefined()

    duplicateBtn!.click()
    await wrapper.vm.$nextTick()

    const emitted = wrapper.emitted('duplicate')
    expect(emitted).toBeTruthy()
    expect(emitted![0][0]).toMatchObject({ id: account.id, name: account.name })
    wrapper.unmount()
  })

  it('OpenAI OAuth 母账号（无 parent_account_id）显示「创建 spark 影子」按钮', () => {
    const account = makeAccount({ platform: 'openai', type: 'oauth', parent_account_id: null })
    const wrapper = mount(AccountActionMenu, {
      props: { show: true, account, anchorRect },
      attachTo: document.body,
    })
    expect(getBodyText()).toContain('admin.accounts.createSparkShadow')
    wrapper.unmount()
  })

  it('影子账号（parent_account_id 非 null）隐藏「创建 spark 影子」按钮', () => {
    const account = makeAccount({ platform: 'openai', type: 'oauth', parent_account_id: 42 })
    const wrapper = mount(AccountActionMenu, {
      props: { show: true, account, anchorRect },
      attachTo: document.body,
    })
    expect(getBodyText()).not.toContain('admin.accounts.createSparkShadow')
    wrapper.unmount()
  })

  it('非 OpenAI 账号隐藏「创建 spark 影子」按钮', () => {
    const account = makeAccount({ platform: 'antigravity', type: 'oauth', parent_account_id: null })
    const wrapper = mount(AccountActionMenu, {
      props: { show: true, account, anchorRect },
      attachTo: document.body,
    })
    expect(getBodyText()).not.toContain('admin.accounts.createSparkShadow')
    wrapper.unmount()
  })

  it('影子账号隐藏凭据/隐私类操作(重授权/刷新token/隐私)— 外审 G4', () => {
    const account = makeAccount({ platform: 'openai', type: 'oauth', parent_account_id: 42 })
    const wrapper = mount(AccountActionMenu, {
      props: { show: true, account, anchorRect },
      attachTo: document.body,
    })
    const body = getBodyText()
    expect(body).not.toContain('admin.accounts.reAuthorize')
    expect(body).not.toContain('admin.accounts.refreshToken')
    expect(body).not.toContain('admin.accounts.setPrivacy')
    wrapper.unmount()
  })

  it('普通 OpenAI OAuth 母账号仍显示凭据/隐私类操作', () => {
    const account = makeAccount({ platform: 'openai', type: 'oauth', parent_account_id: null })
    const wrapper = mount(AccountActionMenu, {
      props: { show: true, account, anchorRect },
      attachTo: document.body,
    })
    const body = getBodyText()
    expect(body).toContain('admin.accounts.reAuthorize')
    expect(body).toContain('admin.accounts.setPrivacy')
    wrapper.unmount()
  })

  it('点击按钮触发 create-spark-shadow 事件并携带 account', async () => {
    const account = makeAccount({ platform: 'openai', type: 'oauth', parent_account_id: null })
    const wrapper = mount(AccountActionMenu, {
      props: { show: true, account, anchorRect },
      attachTo: document.body,
    })

    // Content is teleported to body — find button by text there
    const sparkBtn = getBodyButtons().find(b => b.textContent?.includes('admin.accounts.createSparkShadow'))
    expect(sparkBtn).toBeDefined()

    sparkBtn!.click()
    await wrapper.vm.$nextTick()

    const emitted = wrapper.emitted('create-spark-shadow')
    expect(emitted).toBeTruthy()
    expect(emitted![0][0]).toMatchObject({ id: account.id, platform: 'openai' })

    wrapper.unmount()
  })
})
