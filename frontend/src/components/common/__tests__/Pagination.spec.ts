import { afterEach, describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { defineComponent } from 'vue'

import Pagination from '@/components/common/Pagination.vue'

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string, params?: Record<string, unknown>) => params ? `${key}:${JSON.stringify(params)}` : key
    })
  }
})

const SelectStub = defineComponent({
  name: 'SelectStub',
  props: ['modelValue', 'options'],
  emits: ['update:modelValue'],
  template: `
    <div data-test="page-size-select">
      <button
        v-for="option in options"
        :key="option.value"
        type="button"
        :data-page-size="option.value"
        @click="$emit('update:modelValue', option.value)"
      >
        {{ option.label }}
      </button>
    </div>
  `
})

const mountPagination = (props: Partial<InstanceType<typeof Pagination>['$props']> = {}) => mount(Pagination, {
  attachTo: document.body,
  props: {
    total: 200,
    page: 1,
    pageSize: 25,
    ...props
  },
  global: {
    stubs: {
      Icon: true,
      Select: SelectStub
    }
  }
})

describe('Pagination', () => {
  afterEach(() => {
    document.body.innerHTML = ''
    localStorage.clear()
    vi.restoreAllMocks()
  })

  it('passes custom pageSizeOptions to the page-size select', () => {
    const wrapper = mountPagination({
      pageSize: 25,
      pageSizeOptions: [25, 75]
    })

    const select = wrapper.findComponent(SelectStub)
    expect(select.props('options')).toEqual([
      { value: 25, label: '25' },
      { value: 75, label: '75' }
    ])

    wrapper.unmount()
  })

  it('emits the selected custom page size without normalizing against global defaults', async () => {
    const wrapper = mountPagination({
      pageSize: 25,
      pageSizeOptions: [25, 75]
    })

    await wrapper.get('[data-page-size="75"]').trigger('click')

    expect(wrapper.emitted('update:pageSize')).toEqual([[75]])
    expect(localStorage.getItem('table-page-size')).toBe('75')

    wrapper.unmount()
  })

  it('persists scoped page-size changes without writing global or other page preferences', async () => {
    localStorage.setItem('table-page-size', '1000')
    localStorage.setItem('admin-usage-page-size', '50')
    const wrapper = mountPagination({
      page: 3,
      pageSize: 25,
      pageSizeOptions: [25, 75],
      pageSizeStorageKey: 'user-usage-page-size',
    })
    const setItem = vi.spyOn(Storage.prototype, 'setItem')

    await wrapper.get('[data-page-size="75"]').trigger('click')

    expect(wrapper.emitted('update:pageSize')).toEqual([[75]])
    expect(wrapper.emitted('update:page')).toBeUndefined()
    expect(setItem).toHaveBeenCalledOnce()
    expect(setItem).toHaveBeenCalledWith('user-usage-page-size', '75')
    expect(localStorage.getItem('user-usage-page-size')).toBe('75')
    expect(localStorage.getItem('admin-usage-page-size')).toBe('50')
    expect(localStorage.getItem('table-page-size')).toBe('1000')
    wrapper.unmount()
  })
})
