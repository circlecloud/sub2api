import { mount } from '@vue/test-utils'
import { describe, expect, it, vi } from 'vitest'

import AccountBulkOperationOptionsModal from '../AccountBulkOperationOptionsModal.vue'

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
  template: '<section v-if="show" data-test="base-dialog" :data-title="title" :data-width="width"><slot /><slot name="footer" /></section>'
}

function mountModal(props: Record<string, unknown> = {}) {
  return mount(AccountBulkOperationOptionsModal, {
    props: {
      show: true,
      title: '批量操作选项',
      scopeLabel: '已选中的 3 个账号',
      actionLabel: '刷新用量',
      targetCount: 3,
      ...props
    },
    global: {
      stubs: {
        BaseDialog: BaseDialogStub
      }
    }
  })
}

describe('AccountBulkOperationOptionsModal', () => {
  it('shows action and scope copy with the default concurrency when opened', () => {
    const wrapper = mountModal()

    expect(wrapper.get('[data-test="base-dialog"]').attributes()).toMatchObject({
      'data-title': '批量操作选项',
      'data-width': 'normal'
    })
    expect(wrapper.text()).toContain('刷新用量')
    expect(wrapper.text()).toContain('已选中的 3 个账号')
    const input = wrapper.get('[data-test="bulk-operation-concurrency-input"]').element as HTMLInputElement
    expect(input.value).toBe('5')
    expect(input.max).toBe('50')
    expect(wrapper.text()).toContain('max=50')
  })

  it('clamps the confirmed concurrency to max when input exceeds max', async () => {
    const wrapper = mountModal({ defaultConcurrency: 2, maxConcurrency: 4 })

    await wrapper.get('[data-test="bulk-operation-concurrency-input"]').setValue('99')
    await wrapper.get('[data-test="bulk-operation-start"]').trigger('click')

    expect(wrapper.emitted('confirm')).toEqual([[4]])
  })

  it('emits close only when the close button is clicked', async () => {
    const wrapper = mountModal()

    await wrapper.get('[data-test="bulk-operation-cancel"]').trigger('click')

    expect(wrapper.emitted('close')).toEqual([[]])
    expect(wrapper.emitted('confirm')).toBeUndefined()
  })
})
