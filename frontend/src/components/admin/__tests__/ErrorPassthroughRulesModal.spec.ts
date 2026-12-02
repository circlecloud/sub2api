import { flushPromises, mount } from '@vue/test-utils'
import { defineComponent } from 'vue'
import { describe, expect, it, vi } from 'vitest'

import ErrorPassthroughRulesModal from '../ErrorPassthroughRulesModal.vue'

const mockListRules = vi.fn()
const mockShowError = vi.fn()
const mockShowSuccess = vi.fn()

vi.mock('@/api/admin', () => ({
  adminAPI: {
    errorPassthrough: {
      list: (...args: any[]) => mockListRules(...args),
      create: vi.fn(),
      update: vi.fn(),
      delete: vi.fn(),
      toggleEnabled: vi.fn(),
    },
  },
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({
    showError: mockShowError,
    showSuccess: mockShowSuccess,
  }),
}))

vi.mock('vue-i18n', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-i18n')>()
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string) => key,
    }),
  }
})

const BaseDialogStub = defineComponent({
  name: 'BaseDialog',
  props: {
    show: {
      type: Boolean,
      default: false,
    },
  },
  template: '<div v-if="show" class="base-dialog"><slot /><slot name="footer" /></div>',
})

const ConfirmDialogStub = defineComponent({
  name: 'ConfirmDialog',
  props: ['show'],
  template: '<div v-if="show" class="confirm-dialog" />',
})

const IconStub = defineComponent({
  name: 'Icon',
  template: '<span class="icon-stub" />',
})

describe('ErrorPassthroughRulesModal', () => {
  it('创建规则表单包含完整 concrete 平台目录且无重复项', async () => {
    mockListRules.mockResolvedValueOnce([])

    const wrapper = mount(ErrorPassthroughRulesModal, {
      props: { show: true },
      global: {
        stubs: {
          BaseDialog: BaseDialogStub,
          ConfirmDialog: ConfirmDialogStub,
          Icon: IconStub,
        },
      },
    })

    await flushPromises()
    await wrapper.get('button.btn-primary').trigger('click')
    await flushPromises()

    const platformCheckboxes = wrapper.findAll('input[type="checkbox"][value]')
    expect(platformCheckboxes.map((checkbox) => checkbox.attributes('value'))).toEqual([
      'anthropic',
      'openai',
      'gemini',
      'kiro',
      'antigravity',
      'grok',
      'kimi',
      'zhipu',
      'deepseek',
      'minimax',
      'opencode_go',
      'typesafe',
      'command_code',
      'cline'
    ])
    expect(new Set(platformCheckboxes.map((checkbox) => checkbox.attributes('value'))).size).toBe(
      platformCheckboxes.length
    )
  })
})
