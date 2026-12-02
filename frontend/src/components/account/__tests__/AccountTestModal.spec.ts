import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { defineComponent } from 'vue'
import AccountTestModal from '../AccountTestModal.vue'

const { getAvailableModelsMock } = vi.hoisted(() => ({
  getAvailableModelsMock: vi.fn()
}))

vi.mock('@/api/admin', () => ({
  adminAPI: {
    accounts: {
      getAvailableModels: getAvailableModelsMock
    }
  }
}))

vi.mock('@/composables/useClipboard', () => ({
  useClipboard: () => ({
    copyToClipboard: vi.fn()
  })
}))

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string) => key
    })
  }
})

const BaseDialogStub = defineComponent({
  name: 'BaseDialog',
  props: { show: { type: Boolean, default: false } },
  template: '<div v-if="show"><slot /><slot name="footer" /></div>'
})

const SelectStub = defineComponent({
  name: 'SelectStub',
  props: {
    modelValue: { type: [String, Number, Boolean, null], default: '' },
    options: { type: Array, default: () => [] },
    valueKey: { type: String, default: 'value' },
    labelKey: { type: String, default: 'label' }
  },
  emits: ['update:modelValue'],
  template: `
    <select
      v-bind="$attrs"
      :value="modelValue"
      @change="$emit('update:modelValue', $event.target.value)"
    >
      <option
        v-for="option in options"
        :key="option[valueKey]"
        :value="option[valueKey]"
      >
        {{ option[labelKey] }}
      </option>
    </select>
  `
})

const TextAreaStub = defineComponent({
  name: 'TextArea',
  props: {
    modelValue: { type: String, default: '' }
  },
  emits: ['update:modelValue'],
  template: `
    <textarea
      v-bind="$attrs"
      :value="modelValue"
      @input="$emit('update:modelValue', $event.target.value)"
    />
  `
})

function buildAccount() {
  return {
    id: 1,
    name: 'OpenAI OAuth',
    platform: 'openai',
    type: 'oauth',
    status: 'active',
    credentials: {},
    extra: {},
    concurrency: 1,
    priority: 1,
    proxy_id: null,
    auto_pause_on_expired: false
  } as any
}

describe('AccountTestModal', () => {
  const originalFetch = global.fetch

  beforeEach(() => {
    getAvailableModelsMock.mockReset()
    getAvailableModelsMock.mockResolvedValue([
      { id: 'gpt-5.4', display_name: 'GPT-5.4' }
    ])
    global.fetch = vi.fn().mockResolvedValue({
      ok: true,
      body: {
        getReader: () => ({
          read: vi.fn().mockResolvedValue({ done: true, value: undefined })
        })
      }
    } as any)
    localStorage.setItem('auth_token', 'test-token')
  })

  afterEach(() => {
    global.fetch = originalFetch
    localStorage.clear()
  })

  it.each(['pending', 'scope_insufficient', 'revoked', 'unknown', 'reauthorization_required'])('blocks SIWC %s tests without loading a catalog', async authorization => {
    const wrapper = mount(AccountTestModal, {
      props: { show: false, account: { ...buildAccount(), parent_account_id: 17, upstream_protocol: 'siwc', quota_dimension: 'global', openai_siwc_eligibility: { version: 1, eligible: false }, credentials: { oauth_flow: 'siwc', siwc_authorization_status: authorization, access_token: 'synthetic' } } },
      global: { stubs: { BaseDialog: BaseDialogStub, Select: SelectStub, TextArea: TextAreaStub, Icon: true } }
    })
    await wrapper.setProps({ show: true })
    await flushPromises()
    expect(wrapper.get('[role="status"]').text()).toBe(`admin.accounts.siwc.status.${authorization}`)
    expect(getAvailableModelsMock).not.toHaveBeenCalled()
    ;(wrapper.vm as any).selectedModelId = 'stale-model'
    await (wrapper.vm as any).startTest()
    expect(global.fetch).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('uses the ordered SIWC catalog and sends a slug with default test mode', async () => {
    getAvailableModelsMock.mockResolvedValue([{ id: 'slug-z', display_name: 'Display Z' }, { id: 'slug-a', display_name: 'Display A' }])
    const wrapper = mount(AccountTestModal, {
      props: { show: false, account: { ...buildAccount(), parent_account_id: 17, upstream_protocol: 'siwc', quota_dimension: 'global', schedulable: false, openai_siwc_eligibility: { version: 1, eligible: true }, credentials: { oauth_flow: 'siwc', siwc_authorization_status: 'authorized' } } },
      global: { stubs: { BaseDialog: BaseDialogStub, Select: SelectStub, TextArea: TextAreaStub, Icon: true } }
    })
    await wrapper.setProps({ show: true })
    await flushPromises()
    expect(wrapper.find('select').findAll('option').map(option => [option.attributes('value'), option.text()])).toEqual([['slug-z', 'Display Z'], ['slug-a', 'Display A']])
    expect((wrapper.vm as any).selectedModelId).toBe('slug-z')
    expect(wrapper.text()).not.toContain('admin.accounts.openai.testMode')
    ;(wrapper.vm as any).testMode = 'compact'
    await (wrapper.vm as any).startTest()
    expect(JSON.parse((global.fetch as any).mock.calls[0][1].body)).toEqual({ model_id: 'slug-z', prompt: '', mode: 'default' })
    expect((wrapper.vm as any).status).toBe('error')
    expect(wrapper.text()).toContain('admin.accounts.bulkTest.incompleteResponse')
    expect(wrapper.props('account').schedulable).toBe(false)
    wrapper.unmount()
  })

  it('does not expose image generation for an SIWC catalog entry', async () => {
    getAvailableModelsMock.mockResolvedValue([{ id: 'gpt-image-synthetic', display_name: 'Synthetic' }])
    const wrapper = mount(AccountTestModal, {
      props: { show: false, account: { ...buildAccount(), parent_account_id: 17, upstream_protocol: 'siwc', quota_dimension: 'global', openai_siwc_eligibility: { version: 1, eligible: true }, credentials: { oauth_flow: 'siwc', siwc_authorization_status: 'authorized' } } },
      global: { stubs: { BaseDialog: BaseDialogStub, Select: SelectStub, TextArea: TextAreaStub, Icon: true } }
    })
    await wrapper.setProps({ show: true })
    await flushPromises()
    expect(wrapper.find('textarea').exists()).toBe(false)
    expect((wrapper.vm as any).supportsImageTest).toBe(false)
    wrapper.unmount()
  })

  it.each(['doubao-seedream-4-0-250828', 'seedream-4.0'])('shows image prompt for %s and submits automatic image test', async (model) => {
    getAvailableModelsMock.mockResolvedValue([{ id: model, display_name: model }])
    const wrapper = mount(AccountTestModal, {
      props: { show: true, account: { ...buildAccount(), type: 'apikey' } },
      global: { stubs: { BaseDialog: BaseDialogStub, Select: SelectStub, TextArea: TextAreaStub, Icon: true } }
    })
    await flushPromises()
    ;(wrapper.vm as any).selectedModelId = model
    await flushPromises()
    expect(wrapper.find('textarea').exists()).toBe(true)
    ;(wrapper.vm as any).testPrompt = 'draw a cat'
    await (wrapper.vm as any).startTest()
    expect(JSON.parse((global.fetch as any).mock.calls[0][1].body)).toMatchObject({ model_id: model, prompt: 'draw a cat', mode: 'default' })
    wrapper.unmount()
  })

  it('appends mixed attachments, removes items, and submits compatible payloads', async () => {
    const wrapper = mount(AccountTestModal, {
      props: { show: true, account: { ...buildAccount(), type: 'apikey' } },
      global: { stubs: { BaseDialog: BaseDialogStub, Select: SelectStub, TextArea: TextAreaStub, Icon: true } }
    })
    const vm = wrapper.vm as any
    vm.selectedModelId = 'seedream-4.0'
    await flushPromises()
    vm.testPrompt = 'draw a cat'
    const upload = async (files: File[]) => {
      await vm.onImageFileChange({ target: { files, value: '' } })
      await flushPromises()
    }
    await upload([new File(['png'], 'first.png', { type: 'image/png' }), new File(['中文'], 'notes.md', { type: 'text/markdown' })])
    await upload([new File(['png'], 'second.png', { type: 'image/png' })])
    expect(wrapper.findAll('[data-testid="test-attachment"]')).toHaveLength(3)
    await vm.startTest()
    const payload = JSON.parse((global.fetch as any).mock.calls[0][1].body)
    expect(payload.image_data_urls).toHaveLength(2)
    expect(payload).not.toHaveProperty('image_data_url')
    expect(payload.text_files).toEqual([{ filename: 'notes.md', file_data: 'data:text/markdown;base64,5Lit5paH' }])
    vm.status = 'idle'
    await flushPromises()
    await wrapper.findAll('[data-testid="remove-attachment"]')[0]!.trigger('click')
    await vm.startTest()
    expect(JSON.parse((global.fetch as any).mock.calls[1][1].body)).toHaveProperty('image_data_url')
    await wrapper.setProps({ account: { ...buildAccount(), id: 2 } })
    expect(vm.attachments).toEqual([])
    wrapper.unmount()
  })

  it('posts compact mode for OpenAI compact probe', async () => {
    const wrapper = mount(AccountTestModal, {
      props: {
        show: true,
        account: buildAccount()
      },
      global: {
        stubs: {
          BaseDialog: BaseDialogStub,
          Select: SelectStub,
          TextArea: TextAreaStub,
          Icon: true
        }
      }
    })

    await flushPromises()
    ;(wrapper.vm as any).selectedModelId = 'gpt-5.4'
    ;(wrapper.vm as any).testMode = 'compact'
    await (wrapper.vm as any).startTest()
    await flushPromises()

    expect(global.fetch).toHaveBeenCalledTimes(1)
    const [, options] = (global.fetch as any).mock.calls[0]
    expect(JSON.parse(options.body)).toMatchObject({
      model_id: 'gpt-5.4',
      mode: 'compact'
    })
  })

  it('Excel shadow uses default mode even after a compact selection', async () => {
    const wrapper = mount(AccountTestModal, {
      props: { show: true, account: buildAccount() },
      global: { stubs: { BaseDialog: BaseDialogStub, Select: SelectStub, TextArea: TextAreaStub, Icon: true } }
    })
    await flushPromises()
    expect(wrapper.text()).toContain('admin.accounts.openai.testMode')
    ;(wrapper.vm as any).testMode = 'compact'
    await wrapper.setProps({ account: { ...buildAccount(), id: 2, parent_account_id: 1, upstream_protocol: 'excel' } })
    await flushPromises()
    expect(wrapper.text()).not.toContain('admin.accounts.openai.testMode')
    ;(wrapper.vm as any).selectedModelId = 'gpt-5.4'
    ;(wrapper.vm as any).testMode = 'compact'
    await (wrapper.vm as any).startTest()
    expect(JSON.parse((global.fetch as any).mock.calls[0][1].body).mode).toBe('default')
    wrapper.unmount()
  })

  it('renders Chat Completions path status from test SSE', async () => {
    const encoder = new TextEncoder()
    const chunks = [
      encoder.encode('data: {"type":"status","text":"已通过 /v1/chat/completions 验证"}\n\n'),
      encoder.encode('data: {"type":"test_complete","success":true}\n\n')
    ]
    global.fetch = vi.fn().mockResolvedValue({
      ok: true,
      body: {
        getReader: () => ({
          read: vi.fn().mockImplementation(() => Promise.resolve(
            chunks.length > 0
              ? { done: false, value: chunks.shift() }
              : { done: true, value: undefined }
          ))
        })
      }
    } as any)

    const wrapper = mount(AccountTestModal, {
      props: {
        show: true,
        account: buildAccount()
      },
      global: {
        stubs: {
          BaseDialog: BaseDialogStub,
          Select: SelectStub,
          TextArea: TextAreaStub,
          Icon: true
        }
      }
    })

    await flushPromises()
    ;(wrapper.vm as any).selectedModelId = 'gpt-5.4'
    await (wrapper.vm as any).startTest()
    await flushPromises()

    expect(wrapper.text()).toContain('已通过 /v1/chat/completions 验证')
  })
})
