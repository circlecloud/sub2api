import { mount } from '@vue/test-utils'
import { describe, expect, it, vi } from 'vitest'

import AccountBulkDeletePreviewDialog from '../AccountBulkDeletePreviewDialog.vue'

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string, params?: Record<string, string | number>) => params?.count != null ? `${key}:${params.count}` : key
    })
  }
})

const BaseDialogStub = {
  props: ['show', 'title'],
  emits: ['close'],
  template: '<div v-if="show"><slot /><footer><slot name="footer" /></footer></div>'
}

const preview = {
  filters_hash: 'filters-hash',
  preview_token: 'token',
  confirmed_hash: 'confirmed-hash',
  confirmed_count: 7,
  account_ids: [1, 2, 3, 4, 5, 6, 7],
  accounts: [
    { id: 1, name: 'parent-1', platform: 'openai', type: 'oauth', is_shadow: false },
    { id: 2, name: 'parent-2', platform: 'openai', type: 'oauth', is_shadow: false },
    { id: 3, name: 'parent-3', platform: 'openai', type: 'oauth', is_shadow: false },
    { id: 4, name: 'parent-4', platform: 'openai', type: 'oauth', is_shadow: false },
    { id: 5, name: 'parent-5', platform: 'openai', type: 'oauth', is_shadow: false },
    { id: 6, name: 'shadow-1', platform: 'openai', type: 'oauth', parent_account_id: 1, is_shadow: true },
    { id: 7, name: 'shadow-2', platform: 'openai', type: 'oauth', parent_account_id: 2, is_shadow: true }
  ],
  matched_count: 7,
  summary: {
    direct_count: 5,
    shadow_count: 2,
    missing_count: 0,
    platforms: ['openai'],
    types: ['oauth']
  },
  expires_at: '2026-08-21T12:05:00Z'
}

describe('AccountBulkDeletePreviewDialog', () => {
  it('shows matched, parent and linked-shadow counts plus deletion impact summaries', () => {
    const wrapper = mount(AccountBulkDeletePreviewDialog, {
      props: { show: true, preview },
      global: { stubs: { BaseDialog: BaseDialogStub } }
    })

    expect(wrapper.get('[data-test="account-delete-filtered-preview"]').text()).toContain('admin.accounts.bulkActions.deleteFilteredMatched:7')
    expect(wrapper.get('[data-test="delete-filtered-parent-count"]').text()).toBe('5')
    expect(wrapper.get('[data-test="delete-filtered-shadow-count"]').text()).toBe('2')
    expect(wrapper.get('[data-test="delete-filtered-group-count"]').text()).toBe('admin.accounts.bulkActions.deleteFilteredGroupImpact')
    expect(wrapper.get('[data-test="delete-filtered-scheduled-count"]').text()).toBe('admin.accounts.bulkActions.deleteFilteredScheduledImpact')
    expect(wrapper.get('[data-test="delete-filtered-usage-count"]').text()).toBe('admin.accounts.bulkActions.deleteFilteredUsageImpact')
    expect(wrapper.get('[data-test="delete-filtered-monitor-count"]').text()).toBe('admin.accounts.bulkActions.deleteFilteredMonitorImpact')
    expect(wrapper.text()).toContain('admin.accounts.bulkActions.deleteFilteredUsageLogsRetained')
  })

  it('uses numeric resource summaries when preview provides them', () => {
    const wrapper = mount(AccountBulkDeletePreviewDialog, {
      props: {
        show: true,
        preview: {
          ...preview,
          summary: {
            ...preview.summary,
            group_count: 4,
            scheduled_count: 3,
            usage_count: 9,
            monitor_count: 2
          }
        }
      },
      global: { stubs: { BaseDialog: BaseDialogStub } }
    })

    expect(wrapper.get('[data-test="delete-filtered-group-count"]').text()).toBe('4')
    expect(wrapper.get('[data-test="delete-filtered-scheduled-count"]').text()).toBe('3')
    expect(wrapper.get('[data-test="delete-filtered-usage-count"]').text()).toBe('9')
    expect(wrapper.get('[data-test="delete-filtered-monitor-count"]').text()).toBe('2')
  })
})
