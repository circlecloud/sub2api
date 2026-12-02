import { mount } from '@vue/test-utils'
import { describe, expect, it, vi } from 'vitest'

import AccountBulkOperationDetailsModal from '../AccountBulkOperationDetailsModal.vue'
import enAccounts from '@/i18n/locales/en/admin/accounts'
import zhAccounts from '@/i18n/locales/zh/admin/accounts'

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string, params?: Record<string, string | number>) => {
        if (!params) return key
        return `${key}:${Object.entries(params).map(([name, value]) => `${name}=${value}`).join(',')}`
      }
    })
  }
})

const BaseDialogStub = {
  props: ['show', 'title', 'width'],
  emits: ['close'],
  template: `
    <section v-if="show" data-test="base-dialog" :data-title="title" :data-width="width">
      <button type="button" data-test="base-dialog-close" @click="$emit('close')">close</button>
      <slot />
      <footer data-test="base-dialog-footer"><slot name="footer" /></footer>
    </section>
  `
}

const makeItem = (overrides: Record<string, unknown> = {}) => ({
  id: 'refresh-token',
  label: '批量刷新令牌',
  status: 'error',
  processed: 2,
  total: 2,
  success: 1,
  failed: 1,
  message: '操作部分完成：1 成功，1 失败',
  logs: [
    { accountId: 10, status: 'success', message: '刷新成功' },
    { accountId: 20, status: 'error', message: 'refresh failed' }
  ],
  ...overrides
})

function mountModal(props: Record<string, unknown> = {}) {
  return mount(AccountBulkOperationDetailsModal, {
    props: {
      show: true,
      item: makeItem(),
      ...props
    },
    global: {
      stubs: {
        BaseDialog: BaseDialogStub
      }
    }
  })
}

describe('AccountBulkOperationDetailsModal', () => {
  it('shows account ID and error message for error logs', () => {
    const wrapper = mountModal()

    expect(wrapper.get('[data-test="base-dialog"]').attributes()).toMatchObject({
      'data-title': 'admin.accounts.bulkActions.detailsTitle',
      'data-width': 'wide'
    })
    expect(wrapper.text()).toContain('批量刷新令牌')
    expect(wrapper.text()).toContain('操作部分完成：1 成功，1 失败')
    const summary = wrapper.get('[data-test="bulk-operation-details-summary"]')
    expect(summary.text()).toContain('admin.accounts.bulkActions.detailsProcessed')
    expect(summary.text()).toContain('admin.accounts.bulkActions.detailsTotal')
    expect(summary.text()).toContain('admin.accounts.bulkActions.detailsSuccessCount')
    expect(summary.text()).toContain('admin.accounts.bulkActions.detailsFailedCount')
    expect(wrapper.text()).toContain('20')
    expect(wrapper.text()).toContain('refresh failed')
    expect(wrapper.get('[data-test="bulk-operation-log-error"]').classes()).toEqual(expect.arrayContaining(['text-red-600']))
  })

  it('places one disabled retry button in the bottom-right dialog footer by default', () => {
    const wrapper = mountModal()
    const footer = wrapper.get('[data-test="base-dialog-footer"]')
    const retry = footer.get('[data-test="bulk-operation-retry"]')
    expect(wrapper.get('[data-test="base-dialog"]').element.lastElementChild).toBe(footer.element)
    expect(footer.get('[data-test="bulk-operation-details-footer"]').classes()).toContain('justify-end')
    expect(footer.findAll('button')).toHaveLength(1)
    expect(wrapper.findAll('[data-test="bulk-operation-retry"]')).toHaveLength(1)
    expect(retry.classes()).toEqual(expect.arrayContaining(['btn', 'btn-primary']))
    expect(retry.attributes('type')).toBe('button')
    expect(retry.attributes('disabled')).toBeDefined()
    expect(retry.text()).toBe('admin.accounts.bulkActions.retryFailed:count=0')
  })

  it('emits retry without closing details when failed items are retryable', async () => {
    const wrapper = mountModal({ retryCount: 2, retryDisabled: false })
    const retry = wrapper.get('[data-test="bulk-operation-retry"]')
    expect(retry.text()).toBe('admin.accounts.bulkActions.retryFailed:count=2')
    expect(retry.attributes('disabled')).toBeUndefined()
    await retry.trigger('click')
    expect(wrapper.emitted('retry')).toEqual([[]])
    expect(wrapper.emitted('close')).toBeUndefined()
    expect(wrapper.emitted('open-auth')).toBeUndefined()
    expect(wrapper.get('[data-test="base-dialog"]').exists()).toBe(true)
  })

  it.each([
    { label: 'missing context', props: { retryCount: 1, retryDisabled: true } },
    { label: 'no failed items', props: { retryCount: 0, retryDisabled: false } },
    { label: 'retrying', props: { retryCount: 1, retryDisabled: false, retrying: true } },
    { label: 'running', props: { retryCount: 1, retryDisabled: false, item: makeItem({ status: 'running' }) } },
    { label: 'running creation with unknown results', props: { retryCount: 2, retryDisabled: false, item: makeItem({ id: 'bulk-create', status: 'running', unknown: 1 }) } },
    { label: 'awaiting interaction', props: { retryCount: 1, retryDisabled: false, item: makeItem({ status: 'needs_action' }) } },
    { label: 'unsupported shadow creation', props: { item: makeItem({ id: 'create-excel-shadow' }) } }
  ])('disables retry for $label', async ({ props }) => {
    const wrapper = mountModal(props)
    const retry = wrapper.get('[data-test="bulk-operation-retry"]')
    expect(retry.attributes('disabled')).toBeDefined()
    await retry.trigger('click')
    expect(wrapper.emitted('retry')).toBeUndefined()
    expect(wrapper.emitted('close')).toBeUndefined()
  })

  it('shows retry loading and the credential reminder for account creation', () => {
    const wrapper = mountModal({ item: makeItem({ id: 'bulk-create' }), retryCount: 1, retryDisabled: false, retrying: true, retryNeedsCredentials: true })
    const footer = wrapper.get('[data-test="base-dialog-footer"]')
    expect(footer.get('[data-test="bulk-operation-retry-credentials-hint"]').text()).toBe('admin.accounts.bulkActions.retryNeedsCredentials')
    expect(footer.get('[data-test="bulk-operation-retry"]').text()).toBe('admin.accounts.bulkActions.retrying')
    expect(footer.get('[data-test="bulk-operation-retry"]').attributes('aria-busy')).toBe('true')
    expect(footer.find('.animate-spin').exists()).toBe(true)
  })

  it('does not render a retry button without a details item', () => {
    const wrapper = mountModal({ item: null })
    expect(wrapper.find('[data-test="bulk-operation-retry"]').exists()).toBe(false)
  })

  it('shows an empty state when there are no logs', () => {
    const wrapper = mountModal({ item: makeItem({ logs: [] }) })

    expect(wrapper.text()).toContain('admin.accounts.bulkActions.detailsNoLogs')
    expect(wrapper.find('[data-test="bulk-operation-log-error"]').exists()).toBe(false)
    expect(wrapper.find('[data-test="bulk-operation-log-success"]').exists()).toBe(false)
  })

  it('shows yellow needs-action logs and emits open-auth', async () => {
    const wrapper = mountModal({
      item: makeItem({
        id: 'bulk-reauth',
        status: 'needs_action',
        needsAction: 1,
        logs: [
          { accountId: 30, accountName: 'Team Account', status: 'needs_action', actionAvailable: true, message: '需要管理员处理' }
        ]
      })
    })

    const log = wrapper.get('[data-test="bulk-operation-log-needs-action"]')
    expect(log.classes()).toEqual(expect.arrayContaining(['text-amber-700']))
    expect(wrapper.text()).toContain('admin.accounts.bulkReauth.needsActionHint')

    await wrapper.get('[data-test="bulk-operation-open-auth-30"]').trigger('click')
    expect(wrapper.emitted('open-auth')).toEqual([[30]])
  })

  it('uses creation task keys before and after an account ID is assigned', async () => {
    const wrapper = mountModal({
      item: makeItem({
        id: 'bulk-create',
        label: 'Bulk create OpenAI accounts',
        status: 'needs_action',
        processed: 1,
        success: 1,
        failed: 0,
        unknown: 0,
        needsAction: 1,
        logs: [
          { taskKey: 'create:1:1', mode: 'create', accountName: 'one@example.com', status: 'needs_action', actionAvailable: true, message: 'Verification required' },
          { taskKey: 'create:1:2', mode: 'create', accountId: 81, accountName: 'two@example.com', status: 'success', detailAvailable: true, message: 'Created' }
        ]
      })
    })

    expect(wrapper.text()).toContain('one@example.com')
    expect(wrapper.text()).not.toContain('undefined')
    expect(wrapper.get('[data-test="bulk-operation-details-close-hint"]').text()).toBe('admin.accounts.openaiLogin.batchCreate.closeDetailsHint')
    await wrapper.get('[data-test="bulk-operation-open-auth-create:1:1"]').trigger('click')
    await wrapper.get('[data-test="bulk-operation-open-auth-create:1:2"]').trigger('click')
    expect(wrapper.emitted('open-auth')).toEqual([['create:1:1'], ['create:1:2']])
  })

  it('offers explicit retry for unknown-only creation results alongside the review hint', async () => {
    const wrapper = mountModal({
      item: makeItem({
        id: 'bulk-create', status: 'unknown', processed: 1, total: 1, success: 0, failed: 0, unknown: 1,
        logs: [{ taskKey: 'create:2:1', mode: 'create', accountName: 'review@example.com', status: 'unknown', detailAvailable: true, message: 'Check the account list' }]
      }),
      retryCount: 1,
      retryDisabled: false,
      retryNeedsCredentials: true
    })

    expect(wrapper.get('[data-test="bulk-operation-details-unknown"]').text()).toContain('admin.accounts.openaiLogin.batchCreate.unknown')
    expect(wrapper.get('[data-test="bulk-operation-details-unknown"]').text()).toContain('1')
    expect(wrapper.get('[data-test="bulk-operation-details-summary"]').text()).toContain('admin.accounts.openaiLogin.batchCreate.unknownHint')
    const row = wrapper.get('[data-test="bulk-operation-log-unknown"]')
    expect(row.classes()).toContain('text-amber-700')
    expect(row.text()).toContain('admin.accounts.openaiLogin.batchCreate.unknown')
    expect(wrapper.find('[data-test="bulk-operation-log-success"]').exists()).toBe(false)
    expect(wrapper.find('[data-test="bulk-operation-log-error"]').exists()).toBe(false)
    const retry = wrapper.get('[data-test="bulk-operation-retry"]')
    expect(retry.text()).toBe('admin.accounts.bulkActions.retryFailedAndUnknown:count=1')
    expect(retry.attributes('disabled')).toBeUndefined()
    expect(wrapper.emitted('retry')).toBeUndefined()
    expect(wrapper.get('[data-test="bulk-operation-retry-credentials-hint"]').exists()).toBe(true)
    await retry.trigger('click')
    expect(wrapper.emitted('retry')).toEqual([[]])
    expect(wrapper.emitted('close')).toBeUndefined()

    await wrapper.setProps({ retryCount: 2 })
    expect(retry.text()).toBe('admin.accounts.bulkActions.retryFailedAndUnknown:count=2')
  })

  it.each([
    { locale: 'zh', messages: zhAccounts, label: '重试失败和待核查项（{count}）', risk: '请先核对账号列表，重试可能重复创建' },
    { locale: 'en', messages: enAccounts, label: 'Retry failed items and items needing review ({count})', risk: 'Check the account list first; retrying may create duplicate accounts' }
  ])('explains creation retry and duplicate risk in $locale', ({ messages, label, risk }) => {
    expect(messages.accounts.bulkActions.retryFailedAndUnknown).toBe(label)
    expect(messages.accounts.openaiLogin.batchCreate.unknownHint).toContain(risk)
  })

  it('shows running account rows while an operation is in progress', () => {
    const wrapper = mountModal({
      item: makeItem({
        status: 'running',
        processed: 0,
        total: 2,
        message: '重新授权中...',
        logs: [
          {
            accountId: 12,
            accountName: 'Running Account',
            status: 'running',
            detailAvailable: true,
            currentStep: 'authorize',
            requestUrl: 'auth.openai.com/authorize',
            message: '重新授权中...'
          }
        ]
      })
    })

    const log = wrapper.get('[data-test="bulk-operation-log-running"]')
    expect(log.classes()).toEqual(expect.arrayContaining(['text-primary-600']))
    expect(log.text()).toContain('Running Account')
    expect(log.text()).toContain('admin.accounts.bulkReauth.running')
    expect(log.text()).toContain('authorize')
    expect(log.text()).toContain('auth.openai.com/authorize')
    expect(log.text()).not.toContain('?client_id=secret')
    expect(log.text()).toContain('重新授权中...')
  })

  it('shows reauthorization rows needing action first and opens each row by account ID', async () => {
    const logs = [
      { accountId: 11, status: 'running', detailAvailable: true, message: 'running' },
      { accountId: 15, status: 'needs_action', actionAvailable: true, detailAvailable: true, message: 'first needs action' },
      { accountId: 12, status: 'success', detailAvailable: true, message: 'success' },
      { accountId: 13, status: 'error', detailAvailable: true, message: 'error' },
      { accountId: 16, status: 'needs_action', actionAvailable: true, detailAvailable: true, message: 'second needs action' },
      { accountId: 14, status: 'skipped', detailAvailable: true, message: 'skipped' }
    ]
    const wrapper = mountModal({ item: makeItem({ id: 'bulk-reauth', logs }) })
    const buttons = wrapper.get('[data-test="bulk-operation-details-logs"]').findAll('button')

    expect(buttons.map((button) => button.attributes('data-test'))).toEqual([
      'bulk-operation-open-auth-15',
      'bulk-operation-open-auth-16',
      'bulk-operation-open-auth-11',
      'bulk-operation-open-auth-12',
      'bulk-operation-open-auth-13',
      'bulk-operation-open-auth-14'
    ])
    expect(logs.map((log) => log.accountId)).toEqual([11, 15, 12, 13, 16, 14])

    for (const button of buttons) {
      await button.trigger('click')
    }

    expect(wrapper.emitted('open-auth')).toEqual([[15], [16], [11], [12], [13], [14]])
  })

  it('moves rows as their action status changes and keeps their identity and buttons', async () => {
    const queuedLog = { status: 'running', message: 'Waiting for a worker', detailAvailable: true }
    const creatingLog = { taskKey: 'create:1:1', status: 'running', message: 'Creating', detailAvailable: true }
    const needsActionLog = { taskKey: 'create:1:2', status: 'needs_action', message: 'Verification required', actionAvailable: true }
    const item = makeItem({ id: 'bulk-create', status: 'running', logs: [queuedLog, creatingLog, needsActionLog] })
    const wrapper = mountModal({ item })
    const rows = () => wrapper.get('[data-test="bulk-operation-details-logs"]').findAll('li')
    const [needsAction, queued, creating] = rows()

    expect(needsAction.get('button').attributes('data-test')).toBe('bulk-operation-open-auth-create:1:2')
    expect(queued.get('span').text()).toBe('admin.accounts.bulkActions.detailsAccount:id=1')
    expect(queued.find('button').exists()).toBe(false)
    expect(creating.get('button').attributes('data-test')).toBe('bulk-operation-open-auth-create:1:1')

    await wrapper.setProps({
      item: { ...item, logs: [queuedLog, { ...creatingLog, status: 'needs_action', actionAvailable: true }, needsActionLog] }
    })

    expect(rows()[0].element).toBe(creating.element)
    expect(rows()[1].element).toBe(needsAction.element)
    expect(rows()[2].element).toBe(queued.element)
    expect(rows()[0].get('button').text()).toBe('admin.accounts.bulkReauth.openAuthorization')
    await rows()[0].get('button').trigger('click')

    await wrapper.setProps({
      item: { ...item, logs: [queuedLog, { ...creatingLog, status: 'success', accountId: 81 }, needsActionLog] }
    })

    expect(rows()[0].element).toBe(needsAction.element)
    expect(rows()[1].element).toBe(queued.element)
    expect(rows()[2].element).toBe(creating.element)
    expect(rows()[2].get('button').text()).toBe('admin.accounts.bulkActions.viewDetails')
    await rows()[2].get('button').trigger('click')
    expect(wrapper.emitted('open-auth')).toEqual([['create:1:1'], ['create:1:1']])
  })

  it('updates summary and logs reactively while an operation is running', async () => {
    const wrapper = mountModal({
      item: makeItem({
        status: 'running',
        processed: 0,
        total: 3,
        success: 0,
        failed: 0,
        message: '运行中',
        logs: []
      })
    })

    expect(wrapper.text()).toContain('运行中')
    expect(wrapper.get('[data-test="bulk-operation-details-summary"]').text()).toContain('0')
    expect(wrapper.find('[data-test="bulk-operation-log-success"]').exists()).toBe(false)

    await wrapper.setProps({
      item: makeItem({
        status: 'running',
        processed: 1,
        total: 3,
        success: 1,
        failed: 0,
        message: '仍在运行',
        logs: [
          { accountId: 10, status: 'success', message: '刷新成功' }
        ]
      })
    })

    const summary = wrapper.get('[data-test="bulk-operation-details-summary"]')
    expect(summary.text()).toContain('1')
    expect(summary.text()).toContain('3')
    expect(wrapper.text()).toContain('仍在运行')
    expect(wrapper.text()).toContain('10')
    expect(wrapper.text()).toContain('刷新成功')
  })

  it('emits close when the dialog requests closing', async () => {
    const wrapper = mountModal()

    await wrapper.get('[data-test="base-dialog-close"]').trigger('click')

    expect(wrapper.emitted('close')).toEqual([[]])
  })
})
