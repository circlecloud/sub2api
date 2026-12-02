import { mount } from '@vue/test-utils'
import { describe, expect, it, vi } from 'vitest'

import AccountBulkOperationProgressList from '../AccountBulkOperationProgressList.vue'

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string, params?: Record<string, string | number>) => params?.count ? `${key}:${params.count}` : key
    })
  }
})

describe('AccountBulkOperationProgressList', () => {
  it('does not render a framed outer wrapper around progress items', () => {
    const wrapper = mount(AccountBulkOperationProgressList, {
      props: {
        items: [{
          id: 'set-privacy',
          label: '设置隐私模式',
          status: 'running',
          processed: 1,
          total: 2,
          success: 1,
          failed: 0
        }]
      }
    })

    expect(wrapper.classes()).toEqual(expect.arrayContaining(['space-y-3']))
    expect(wrapper.classes()).not.toContain('mb-4')
    expect(wrapper.classes()).not.toEqual(expect.arrayContaining([
      'rounded-xl',
      'border',
      'border-gray-200',
      'bg-white',
      'p-4',
      'shadow-sm',
      'dark:border-gray-700',
      'dark:bg-gray-800'
    ]))
  })

  it.each(['refresh-usage-window', 'bulk-reauth'])('does not repeat completed counts for %s after a result message is shown', (id) => {
    const wrapper = mount(AccountBulkOperationProgressList, {
      props: {
        items: [{
          id,
          label: '刷新用量窗口',
          status: 'success',
          processed: 2,
          total: 2,
          success: 2,
          failed: 0,
          unknown: 0,
          message: '已成功刷新 2 个账号的用量窗口'
        }]
      }
    })

    expect(wrapper.text()).toContain('已成功刷新 2 个账号的用量窗口')
    expect(wrapper.text()).not.toContain('admin.accounts.bulkActions.progressSuccess:2')
    expect(wrapper.text()).not.toContain('admin.accounts.bulkActions.progressFailed')
    expect(wrapper.find('[data-test="bulk-operation-progress-unknown"]').exists()).toBe(false)
  })

  it('shows skipped and needs-action counts with yellow styling', () => {
    const wrapper = mount(AccountBulkOperationProgressList, {
      props: {
        items: [{
          id: 'bulk-reauth',
          label: '批量重新授权',
          status: 'needs_action',
          processed: 2,
          total: 3,
          success: 1,
          failed: 0,
          skipped: 1,
          needsAction: 1
        }]
      }
    })

    expect(wrapper.get('[data-test="bulk-operation-progress-item"]').classes()).toEqual(expect.arrayContaining(['border-amber-200']))
    expect(wrapper.text()).toContain('admin.accounts.bulkActions.progressSuccess:1')
    expect(wrapper.text()).toContain('admin.accounts.bulkActions.progressSkipped:1')
    expect(wrapper.text()).toContain('admin.accounts.bulkReauth.progressNeedsAction:1')
  })

  it('shows an independent needs-review count alongside the batch result message', () => {
    const wrapper = mount(AccountBulkOperationProgressList, {
      props: {
        items: [{
          id: 'bulk-create',
          label: 'Bulk create OpenAI accounts',
          status: 'unknown',
          processed: 3,
          total: 3,
          success: 1,
          failed: 1,
          unknown: 1,
          message: 'Creation results require review'
        }]
      }
    })

    const item = wrapper.get('[data-test="bulk-operation-progress-item"]')
    expect(item.classes()).toContain('border-amber-200')
    expect(item.classes()).not.toContain('border-emerald-200')
    expect(item.classes()).not.toContain('border-red-200')
    expect(wrapper.text()).toContain('Creation results require review')
    expect(wrapper.text()).toContain('admin.accounts.bulkActions.progressSuccess:1')
    expect(wrapper.text()).toContain('admin.accounts.bulkActions.progressFailed:1')
    expect(wrapper.get('[data-test="bulk-operation-progress-unknown"]').text()).toBe('admin.accounts.openaiLogin.batchCreate.progressUnknown:1')
  })

  it('shows a details button for progress items', () => {
    const wrapper = mount(AccountBulkOperationProgressList, {
      props: {
        items: [{
          id: 'refresh-token',
          label: '刷新令牌',
          status: 'running',
          processed: 0,
          total: 1,
          success: 0,
          failed: 0
        }]
      }
    })

    const button = wrapper.get('[data-test="bulk-operation-view-details"]')
    expect(button.text()).toContain('admin.accounts.bulkActions.viewDetails')
  })

  it('emits dismiss when the close button is clicked', async () => {
    const item = {
      id: 'refresh-token',
      label: '刷新令牌',
      status: 'success' as const,
      processed: 1,
      total: 1,
      success: 1,
      failed: 0
    }
    const wrapper = mount(AccountBulkOperationProgressList, {
      props: {
        items: [item]
      }
    })

    await wrapper.get('[data-test="bulk-operation-dismiss"]').trigger('click')

    expect(wrapper.emitted('dismiss')).toEqual([[expect.objectContaining({ id: 'refresh-token' })]])
  })

  it('emits view-details with the progress item including logs', async () => {
    const item = {
      id: 'refresh-token',
      label: '刷新令牌',
      status: 'error' as const,
      processed: 2,
      total: 2,
      success: 1,
      failed: 1,
      message: '部分成功',
      logs: [
        { accountId: 20, status: 'error' as const, message: 'refresh failed' }
      ]
    }
    const wrapper = mount(AccountBulkOperationProgressList, {
      props: {
        items: [item]
      }
    })

    await wrapper.get('[data-test="bulk-operation-view-details"]').trigger('click')

    expect(wrapper.emitted('view-details')).toEqual([[expect.objectContaining({
      id: 'refresh-token',
      logs: item.logs
    })]])
  })
})
