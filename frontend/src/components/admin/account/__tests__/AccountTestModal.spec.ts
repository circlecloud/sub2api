import { DOMWrapper, flushPromises, mount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import AccountTestModal from '../AccountTestModal.vue'
import BaseDialog from '@/components/common/BaseDialog.vue'
import Select from '@/components/common/Select.vue'
import { VueDraggable } from 'vue-draggable-plus'
import { createPinia, setActivePinia } from 'pinia'
import { useGoogleSettingsStore } from '@/stores/googleSettings'

vi.mock('@/components/auth/TotpStepUpDialog.vue', () => ({
  default: { template: '<div data-testid="step-up-dialog" />' }
}))

const { getAvailableModels, copyToClipboard } = vi.hoisted(() => ({
  getAvailableModels: vi.fn(),
  copyToClipboard: vi.fn()
}))

vi.mock('@/api/admin', () => ({
  adminAPI: {
    accounts: {
      getAvailableModels
    }
  }
}))

vi.mock('@/composables/useClipboard', () => ({
  useClipboard: () => ({
    copyToClipboard
  })
}))

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  const messages: Record<string, string> = {
    'admin.accounts.imagePromptDefault': 'Generate a cute orange cat astronaut sticker on a clean pastel background.',
    'admin.accounts.testModelAuditRequestedModel': 'Requested model',
    'admin.accounts.testModelAuditUpstreamModel': 'Sent upstream',
    'admin.accounts.testModelAuditResponseModel': 'Response model',
    'admin.accounts.testModelAuditPlaceholder': '—',
    'admin.accounts.testUpstreamStatus': 'Upstream HTTP status: {status}',
    'admin.accounts.testAdminStatus': 'Admin API HTTP status: {status}',
    'admin.accounts.testErrorBodyLimit': 'Response body reached the read limit ({limit} bytes)'
  }
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string, params?: Record<string, string | number>) => {
        if (key === 'admin.accounts.imageReceived' && params?.count) {
          return `received-${params.count}`
        }
        if (key === 'admin.accounts.imagePreviewAlt' && params?.index) {
          return `test-image-${params.index}`
        }
        return (messages[key] || key).replace(/\{(\w+)\}/g, (match, name) => String(params?.[name] ?? match))
      }
    })
  }
})

function createStreamResponse(lines: string[], readError?: Error) {
  const encoder = new TextEncoder()
  const chunks = lines.map((line) => encoder.encode(line))
  let index = 0

  return {
    ok: true,
    body: {
      getReader: () => ({
        read: vi.fn().mockImplementation(async () => {
          if (index < chunks.length) {
            return { done: false, value: chunks[index++] }
          }
          if (readError) throw readError
          return { done: true, value: undefined }
        })
      })
    }
  } as Response
}

function mountModal(account: Record<string, unknown> = {
  id: 42,
  name: 'Gemini Image Test',
  platform: 'gemini',
  type: 'apikey',
  status: 'active'
}, realSelect = false, realDialog = false) {
  return mount(AccountTestModal, {
    ...(realDialog ? { attachTo: document.body } : {}),
    props: {
      show: false,
      account
    } as any,
    global: {
      stubs: {
        BaseDialog: realDialog ? false : { template: '<div><slot /><slot name="footer" /></div>' },
        ...(realDialog ? { teleport: true } : {}),
        Select: realSelect ? false : {
          props: ['modelValue', 'options'],
          emits: ['update:modelValue'],
          template: '<select class="select-stub" :value="modelValue" @change="$emit(\'update:modelValue\', $event.target.value)"><option v-for="option in options" :key="option.value ?? option.id" :value="option.value ?? option.id" :disabled="option.disabled">{{ option.label ?? option.display_name }}</option></select>'
        },
        TextArea: {
          props: ['modelValue'],
          emits: ['update:modelValue'],
          template: '<textarea class="textarea-stub" :value="modelValue" @input="$emit(\'update:modelValue\', $event.target.value)" />'
        },
        TotpStepUpDialog: true,
        Icon: true
      }
    }
  })
}

describe('AccountTestModal', () => {
  it.each([
    ['pending', { version: 1, eligible: false }],
    ['scope_insufficient', { version: 1, eligible: false }],
    ['revoked', { version: 1, eligible: false }],
    ['unknown', { version: 1, eligible: false }],
    ['authorized', undefined],
    ['authorized', { version: 2, eligible: true }],
    ['authorized', { version: 1, eligible: false, reason: 'OPENAI_SIWC_SCOPE_INSUFFICIENT' }],
    ['authorized', { version: 1, eligible: false, reason: 'OPENAI_SIWC_IDENTITY_UNVERIFIED' }],
    ['authorized', { version: 1, eligible: false, reason: 'OPENAI_SIWC_REGISTRATION_INVALID' }]
  ] as const)('blocks SIWC %s when inference eligibility is %j', async (status, eligibility) => {
    const wrapper = mountModal({ id: 41, name: 'SIWC', platform: 'openai', type: 'oauth', parent_account_id: 17, upstream_protocol: 'siwc', quota_dimension: 'global', credentials: { oauth_flow: 'siwc', siwc_authorization_status: status }, openai_siwc_eligibility: eligibility })
    await wrapper.setProps({ show: true })
    await flushPromises()
    expect(wrapper.get('[role="status"]').text()).toContain('admin.accounts.siwc.')
    expect(getAvailableModels).not.toHaveBeenCalled()
    ;(wrapper.vm as any).selectedModelId = 'synthetic-model'
    await (wrapper.vm as any).startTest()
    expect(global.fetch).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('uses ordered SIWC display names, submits slug/default, and keeps multimodal input separate from generation', async () => {
    getAvailableModels.mockResolvedValue([{ id: 'slug-z', display_name: 'Display Z' }, { id: 'gpt-image-synthetic', display_name: 'Display A', capabilities: { image_generation: true } }])
    global.fetch = vi.fn().mockResolvedValue(createStreamResponse(['data: {"type":"content","text":"OK"}\n', 'data: {"type":"test_complete","success":true}\n']))
    const wrapper = mountModal({ id: 41, name: 'SIWC', platform: 'openai', type: 'oauth', parent_account_id: 17, upstream_protocol: 'siwc', quota_dimension: 'global', schedulable: false, credentials: { oauth_flow: 'siwc', siwc_authorization_status: 'authorized' }, openai_siwc_eligibility: { version: 1, eligible: true } })
    await wrapper.setProps({ show: true })
    await flushPromises()
    const state = wrapper.vm as any
    expect(state.availableModels.map((model: any) => [model.id, model.display_name])).toEqual([['slug-z', 'Display Z'], ['gpt-image-synthetic', 'Display A']])
    expect(state.selectedModelId).toBe('slug-z')
    expect(wrapper.find('[data-testid="openai-test-mode"]').exists()).toBe(false)
    state.selectedModelId = 'gpt-image-synthetic'
    state.testMode = 'compact'
    await flushPromises()
    expect(wrapper.find('[data-testid="openai-image-api-mode"]').exists()).toBe(false)
    expect(state.supportsOpenAIImageTest).toBe(false)
    expect(state.supportsImageUpload).toBe(true)
    state.testPrompt = 'SIWC text input'
    await state.onImageFileChange({ target: { files: [new File(['png'], 'input.png', { type: 'image/png' }), new File(['notes'], 'input.txt', { type: 'text/plain' })], value: '' } })
    await flushPromises()
    await state.startTest()
    const payload = JSON.parse((global.fetch as any).mock.calls[0][1].body)
    expect(payload).toMatchObject({ model_id: 'gpt-image-synthetic', mode: 'default', prompt: 'SIWC text input' })
    expect(payload).toHaveProperty('image_data_url')
    expect(payload.text_files).toHaveLength(1)
    expect(payload).not.toHaveProperty('image_size')
    expect(wrapper.props('account')?.schedulable).toBe(false)
    wrapper.unmount()
  })

  beforeEach(() => {
    setActivePinia(createPinia())
    getAvailableModels.mockReset()
    getAvailableModels.mockResolvedValue([
      { id: 'gemini-2.0-flash', display_name: 'Gemini 2.0 Flash' },
      geminiImageModel('gemini-2.5-flash-image'),
      geminiImageModel('gemini-3.1-flash-image', ['512', '1K', '2K', '4K'], [...geminiRatios, '1:4', '4:1', '1:8', '8:1'])
    ])
    copyToClipboard.mockReset()
    Object.defineProperty(globalThis, 'localStorage', {
      value: {
        getItem: vi.fn((key: string) => (key === 'auth_token' ? 'test-token' : null)),
        setItem: vi.fn(),
        removeItem: vi.fn(),
        clear: vi.fn()
      },
      configurable: true
    })
    // Each submission consumes its own response stream, including retries.
    global.fetch = vi.fn().mockImplementation(() =>
      createStreamResponse([
        'data: {"type":"test_start","model":"gemini-2.5-flash-image"}\n',
        'data: {"type":"image","image_url":"data:image/png;base64,QUJD","mime_type":"image/png"}\n',
        'data: {"type":"test_complete","success":true}\n'
      ])
    ) as any
  })

  afterEach(() => {
    vi.restoreAllMocks()
  })

  it('keeps long account names wrapping beside fixed-size icon and status', () => {
    const accountName = `${'long-account-name'.repeat(8)}@example.test`
    const wrapper = mountModal({ id: 42, name: accountName, platform: 'openai', type: 'oauth', status: 'active' })
    const name = wrapper.get('div.font-semibold')
    const details = new DOMWrapper(name.element.parentElement!)
    const identity = new DOMWrapper(details.element.parentElement!)
    const card = new DOMWrapper(identity.element.parentElement!)

    expect(name.text()).toBe(accountName)
    expect(name.classes()).toContain('[overflow-wrap:anywhere]')
    expect(details.classes()).toEqual(expect.arrayContaining(['min-w-0', 'flex-1']))
    expect(identity.classes()).toEqual(expect.arrayContaining(['min-w-0', 'flex-1', 'gap-3']))
    expect(identity.get('.h-10').classes()).toContain('shrink-0')
    expect(card.classes()).toContain('gap-3')
    expect(card.get('span.rounded-full').classes()).toContain('shrink-0')
    wrapper.unmount()
  })

  describe('terminal actions', () => {
    it.each(['idle', 'connecting', 'success'])('hides both actions without output while %s', async status => {
      const wrapper = mountModal()
      ;(wrapper.vm as any).status = status
      await flushPromises()

      expect(wrapper.find('[data-testid="test-terminal-actions"]').exists()).toBe(false)
      expect(wrapper.find('[data-testid="test-raw-response"]').exists()).toBe(false)
      expect(wrapper.find('button[title="admin.accounts.copyOutput"]').exists()).toBe(false)
      wrapper.unmount()
    })

    it.each(['output', 'protocol', 'error'])('shows copy without raw details for %s alone', async source => {
      const wrapper = mountModal()
      const state = wrapper.vm as any
      if (source === 'output') state.outputLines = [{ text: 'synthetic output', class: 'text-gray-300' }]
      if (source === 'protocol') state.imageRequestProtocol = 'synthetic protocol'
      if (source === 'error') state.status = 'error'
      await flushPromises()

      const terminal = wrapper.get('[data-testid="test-terminal"]')
      expect(terminal.find('button[title="admin.accounts.copyOutput"]').exists()).toBe(true)
      expect(terminal.find('[data-testid="test-raw-response"]').exists()).toBe(false)
      wrapper.unmount()
    })

    it('floats both actions inside the terminal while preserving the full scrolling output', async () => {
      const body = 'synthetic upstream response'
      vi.mocked(fetch).mockResolvedValue(createStreamResponse([
        'data: {"type":"content","text":"synthetic first line"}\n',
        `data: ${JSON.stringify({ type: 'error', error: 'synthetic failure', upstream_status_code: 502, error_response_body: body })}\n`
      ]))
      const wrapper = mountModal()
      await wrapper.setProps({ show: true })
      await flushPromises()
      await submitTest(wrapper)

      const terminal = wrapper.get('[data-testid="test-terminal"]')
      const actions = terminal.get('[data-testid="test-terminal-actions"]')
      const output = terminal.get('[data-testid="test-terminal-output"]')
      const raw = actions.get('[data-testid="test-raw-response"]')
      const copy = actions.get('button[title="admin.accounts.copyOutput"]')
      expect(actions.element.parentElement).toBe(terminal.element)
      expect(output.element.parentElement).toBe(terminal.element)
      expect(actions.element.nextElementSibling).toBe(output.element)
      expect(terminal.classes()).toContain('relative')
      expect(actions.classes()).toEqual(expect.arrayContaining(['absolute', 'right-2', 'top-2']))
      expect(output.classes()).toEqual(expect.arrayContaining(['max-h-[240px]', 'min-h-[120px]', 'overflow-y-auto', 'p-4']))
      expect(output.find('button').exists()).toBe(false)
      expect(raw.attributes('type')).toBe('button')
      expect(raw.attributes('aria-label')).toBe('admin.accounts.rawResponse')
      expect(copy.attributes('type')).toBe('button')
      expect(copy.attributes('aria-label')).toBe('admin.accounts.copyOutput')
      expect(output.text()).toContain('synthetic first line')

      Object.defineProperty(output.element, 'scrollHeight', { configurable: true, value: 500 })
      await (wrapper.vm as any).scrollToBottom()
      expect(output.element.scrollTop).toBe(500)
      expect(terminal.element.scrollTop).toBe(0)
      await raw.trigger('click')
      expect(wrapper.get('[data-testid="test-raw-response-dialog"]').text()).toContain(body)
      await copy.trigger('click')
      expect(copyToClipboard).toHaveBeenCalledWith(expect.stringContaining('synthetic first line'), 'admin.accounts.outputCopied')
      expect(copyToClipboard).toHaveBeenCalledWith(expect.stringContaining(body), 'admin.accounts.outputCopied')
      wrapper.unmount()
    })
  })

  it('closes only the raw response on Escape, restores focus and clears it with the parent', async () => {
    vi.mocked(fetch).mockResolvedValue(createStreamResponse([
      'data: {"type":"error","upstream_status_code":502,"error_response_body":"raw body"}\n'
    ]))
    const wrapper = mountModal(undefined, false, true)
    try {
      await wrapper.setProps({ show: true })
      await flushPromises()
      await submitTest(wrapper)
      const trigger = wrapper.get('[data-testid="test-raw-response"]')
      ;(trigger.element as HTMLButtonElement).focus()
      await trigger.trigger('click')
      await flushPromises()
      expect(wrapper.findAll('[role="dialog"]')).toHaveLength(2)
      document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
      await flushPromises()
      expect(wrapper.find('[data-testid="test-raw-response-dialog"]').exists()).toBe(false)
      expect(wrapper.findAll('[role="dialog"]')).toHaveLength(1)
      expect(wrapper.emitted('close')).toBeUndefined()
      expect(document.activeElement).toBe(trigger.element)
      await trigger.trigger('click')
      wrapper.findComponent(BaseDialog).vm.$emit('close')
      await flushPromises()
      expect(wrapper.find('[data-testid="test-raw-response-dialog"]').exists()).toBe(false)
      expect(wrapper.find('[data-testid="test-raw-response"]').exists()).toBe(false)
      expect(wrapper.emitted('close')).toHaveLength(1)
    } finally {
      wrapper.unmount()
    }
  })

  describe('upstream error details', () => {
    const detail = 'HTTP 403: upstream permission denied (code: model_not_allowed)'

    async function runErrorEvents(events: Record<string, unknown>[], readError?: Error) {
      vi.mocked(fetch).mockResolvedValue(createStreamResponse(
        events.map(event => `data: ${JSON.stringify(event)}\n\n`),
        readError
      ))
      const wrapper = mountModal()
      await wrapper.setProps({ show: true })
      await flushPromises()
      await submitTest(wrapper)
      await flushPromises()
      return wrapper
    }

    it.each([200, 403, 502])('renders and copies the full literal error body with upstream HTTP %i', async status => {
      const body = `  <html><script>alert(1)</script>not JSON\n${'long-upstream-body-'.repeat(120)}\nEND  `
      const wrapper = await runErrorEvents([
        { type: 'content', text: 'partial stream' },
        { type: 'error', error: detail, upstream_status_code: status, upstream_response_received: true, error_response_body: body },
        { type: 'test_complete', success: false }
      ])
      expect(wrapper.find('[data-testid="test-error-body"]').exists()).toBe(false)
      const rawButton = wrapper.get('[data-testid="test-raw-response"]')
      expect(rawButton.text()).toBe('admin.accounts.rawResponse')
      expect(rawButton.attributes('aria-label')).toBe('admin.accounts.rawResponse')
      await rawButton.trigger('click')
      expect(wrapper.get('[data-testid="test-upstream-status"]').text()).toBe(`Upstream HTTP status: ${status}`)
      expect(wrapper.findAll('[data-testid="test-error-body"]')).toHaveLength(1)
      expect(wrapper.get('[data-testid="test-terminal"]').text()).not.toContain(body.trim())
      const rendered = wrapper.get('[data-testid="test-error-body"]')
      expect(rendered.element.textContent).toBe(body)
      expect(rendered.find('script').exists()).toBe(false)
      expect(rendered.classes()).toContain('overflow-auto')
      expect(wrapper.text()).toContain('partial stream')
      await wrapper.get('button[title="admin.accounts.copyOutput"]').trigger('click')
      expect(copyToClipboard).toHaveBeenCalledWith(expect.stringContaining(body), 'admin.accounts.outputCopied')
      const copied = copyToClipboard.mock.calls[0][0]
      expect(copied).toContain(`Upstream HTTP status: ${status}`)
      expect(copied).toContain(detail)
      wrapper.unmount()
    })

    it('keeps legacy events free of invented status and body details', async () => {
      const wrapper = await runErrorEvents([{ type: 'error', error: detail }])
      expect(wrapper.find('[data-testid="test-upstream-status"]').exists()).toBe(false)
      expect(wrapper.find('[data-testid="test-error-body-section"]').exists()).toBe(false)
      expect(wrapper.find('[data-testid="test-raw-response"]').exists()).toBe(false)
      wrapper.unmount()
    })

    it('distinguishes transport failures from empty HTTP response bodies', async () => {
      const wrapper = await runErrorEvents([{ type: 'error', error: 'connection failed', upstream_response_received: false }])
      await wrapper.get('[data-testid="test-raw-response"]').trigger('click')
      expect(wrapper.get('[data-testid="test-upstream-status"]').text()).toBe('admin.accounts.testNoUpstreamResponse')
      expect(wrapper.find('[data-testid="test-error-body-section"]').exists()).toBe(false)
      wrapper.unmount()
      const empty = await runErrorEvents([{ type: 'error', upstream_status_code: 500, upstream_response_received: true, error_response_body: '' }])
      await empty.get('[data-testid="test-raw-response"]').trigger('click')
      expect(empty.get('[data-testid="test-upstream-status"]').text()).toBe('Upstream HTTP status: 500')
      expect(empty.get('[data-testid="test-error-body-empty"]').text()).toBe('admin.accounts.testErrorBodyEmpty')
      await empty.get('button[title="admin.accounts.copyOutput"]').trigger('click')
      expect(copyToClipboard).toHaveBeenLastCalledWith(expect.stringContaining('admin.accounts.testErrorBodyEmpty'), 'admin.accounts.outputCopied')
      empty.unmount()
    })

    it('displays and copies the upstream read limit in bytes', async () => {
      const wrapper = await runErrorEvents([{ type: 'error', error_response_body: 'captured', error_response_body_truncated: true, error_response_body_limit: 2097152 }])
      await wrapper.get('[data-testid="test-raw-response"]').trigger('click')
      expect(wrapper.get('[data-testid="test-error-body-limit"]').text()).toContain('2097152 bytes')
      await wrapper.get('button[title="admin.accounts.copyOutput"]').trigger('click')
      expect(copyToClipboard).toHaveBeenCalledWith(expect.stringContaining('2097152 bytes'), 'admin.accounts.outputCopied')
      wrapper.unmount()
    })

    it.each([undefined, 0])('marks interrupted bodies as incomplete without claiming a read limit of %s', async limit => {
      const wrapper = await runErrorEvents([{ type: 'error', error_response_body: 'partial', error_response_body_truncated: true, error_response_body_limit: limit }])
      await wrapper.get('[data-testid="test-raw-response"]').trigger('click')
      expect(wrapper.get('[data-testid="test-error-body-limit"]').text()).toBe('admin.accounts.testErrorBodyTruncated')
      await wrapper.get('button[title="admin.accounts.copyOutput"]').trigger('click')
      expect(copyToClipboard).toHaveBeenCalledWith(expect.stringContaining('admin.accounts.testErrorBodyTruncated'), 'admin.accounts.outputCopied')
      wrapper.unmount()
    })

    it.each(['retry', 'reopen', 'account'])('clears the open raw response and diagnostics on %s', async action => {
      const wrapper = await runErrorEvents([{ type: 'error', upstream_status_code: 502, error_response_body: 'old body', error_response_body_truncated: true, error_response_body_limit: 100 }])
      await wrapper.get('[data-testid="test-raw-response"]').trigger('click')
      expect(wrapper.get('[data-testid="test-raw-response-dialog"]').text()).toContain('old body')
      if (action === 'reopen') {
        await wrapper.setProps({ show: false })
        await wrapper.setProps({ show: true })
      } else if (action === 'account') {
        await wrapper.setProps({ account: { ...wrapper.props('account'), id: 43 } as any })
      } else {
        vi.mocked(fetch).mockResolvedValue(createStreamResponse(['data: {"type":"test_complete","success":true}\n']))
        await submitTest(wrapper)
      }
      await flushPromises()
      expect(wrapper.find('[data-testid="test-raw-response-dialog"]').exists()).toBe(false)
      expect(wrapper.find('[data-testid="test-raw-response"]').exists()).toBe(false)
      expect(wrapper.find('[data-testid="test-upstream-status"]').exists()).toBe(false)
      expect(wrapper.find('[data-testid="test-error-body-section"]').exists()).toBe(false)
      expect(wrapper.find('[data-testid="test-error-body-limit"]').exists()).toBe(false)
      expect(wrapper.text()).not.toContain('old body')
      wrapper.unmount()
    })

    it.each(['upstream_http_error', 'test_failed', 'unknown_code'])(
      'prefers HTTP status and upstream message over machine code %s', async code => {
        const wrapper = await runErrorEvents([{ type: 'error', code, error: `  ${detail}  ` }])
        expect(wrapper.get('[data-testid="test-error"]').text()).toBe(detail)
        wrapper.unmount()
      }
    )

    it.each([undefined, '', ' \n\t '])(
      'uses generic fallback when error detail is %j', async error => {
        const wrapper = await runErrorEvents([{ type: 'error', code: 'test_failed', error }])
        expect(wrapper.get('[data-testid="test-error"]').text()).toBe('common.unknownError')
        wrapper.unmount()
      }
    )

    it.each([undefined, '', ' \n\t '])(
      'uses generic fallback for unknown code when error detail is %j', async error => {
        const wrapper = await runErrorEvents([{ type: 'error', code: 'unknown_code', error }])
        expect(wrapper.get('[data-testid="test-error"]').text()).toBe(
          'common.unknownError'
        )
        wrapper.unmount()
      }
    )

    it.each([undefined, '', ' \n\t '])(
      'preserves upstream detail after failed completion with error %j', async error => {
        const wrapper = await runErrorEvents([
          { type: 'error', code: 'test_failed', error: detail },
          { type: 'test_complete', success: false, error }
        ])
        expect(wrapper.get('[data-testid="test-error"]').text()).toBe(detail)
        wrapper.unmount()
      }
    )

    it.each([undefined, '', ' \n\t '])(
      'uses failure fallback for standalone failed completion with error %j', async error => {
        const wrapper = await runErrorEvents([{ type: 'test_complete', success: false, error }])
        expect(wrapper.get('[data-testid="test-error"]').text()).toBe('admin.accounts.testFailed')
        wrapper.unmount()
      }
    )

    it('shows upstream detail from a standalone failed completion', async () => {
      const wrapper = await runErrorEvents([{ type: 'test_complete', success: false, error: detail }])
      expect(wrapper.get('[data-testid="test-error"]').text()).toBe(detail)
      wrapper.unmount()
    })

    it.each(['reader disconnected', ' \n\t '])(
      'preserves upstream detail when stream reading subsequently rejects with %j', async message => {
        const wrapper = await runErrorEvents(
          [{ type: 'error', code: 'test_failed', error: detail }], new Error(message)
        )
        expect(wrapper.get('[data-testid="test-error"]').text()).toBe(detail)
        wrapper.unmount()
      }
    )

    it('uses a generic fallback for a blank stream exception without prior detail', async () => {
      const wrapper = await runErrorEvents([], new Error(' \n\t '))
      expect(wrapper.get('[data-testid="test-error"]').text()).toBe('common.unknownError')
      wrapper.unmount()
    })

    it('renders multiline upstream detail as wrapping plain text', async () => {
      const message = `${detail}\n<img src=x onerror=alert(1)> ${'upstream-message-'.repeat(80)}`
      const wrapper = await runErrorEvents([{ type: 'error', code: 'test_failed', error: message }])
      const error = wrapper.get('[data-testid="test-error"]')
      expect(error.element.textContent).toBe(message)
      expect(error.find('img').exists()).toBe(false)
      expect(error.classes()).toEqual(expect.arrayContaining([
        'min-w-0', 'whitespace-pre-wrap', 'break-words', '[overflow-wrap:anywhere]'
      ]))
      wrapper.unmount()
    })
  })

  async function runCollageTest(lines: string[], readError?: Error) {
    getAvailableModels.mockResolvedValue([{ id: 'gpt-image-2', display_name: 'Image' }])
    vi.mocked(fetch).mockResolvedValue(createStreamResponse(lines, readError))
    const wrapper = mountModal({ id: 1, platform: 'openai', type: 'apikey', upstream_protocol: 'excel' }, false, true)
    await wrapper.setProps({ show: true })
    await flushPromises()
    await submitTest(wrapper)
    await flushPromises()
    return wrapper
  }

  const collage = 'data:image/png;base64,Q09MTEFHRQ=='
  const collageFrame = `data: ${JSON.stringify({ type: 'reference_collage', image_url: collage })}\n`
  const completeFrame = 'data: {"type":"test_complete","success":true}\n'

  it('previews the uploaded reference collage separately from logs and generated images', async () => {
    const result = 'data:image/png;base64,UkVTVUxU'
    const wrapper = await runCollageTest([
      collageFrame,
      'data: {"type":"test_start","model":"gpt-image-2"}\n',
      `data: ${JSON.stringify({ type: 'image', image_url: result })}\n`,
      completeFrame
    ])
    const preview = wrapper.get('[data-testid="reference-collage"]')
    expect(preview.get('img').attributes('src')).toBe(collage)
    expect(wrapper.get('[data-testid="generated-images"] img').attributes('src')).toBe(result)
    expect(wrapper.findAll('[data-testid="generated-images"] img')).toHaveLength(1)
    expect(preview.element.compareDocumentPosition(wrapper.get('[data-testid="generated-images"]').element) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    await preview.get('[data-testid="inline-image-stage"]').trigger('click')
    expect(wrapper.get('img[alt="admin.accounts.imageLightboxAlt"]').attributes('src')).toBe(collage)
    await wrapper.get('button[title="admin.accounts.copyOutput"]').trigger('click')
    expect(copyToClipboard.mock.calls[0][0]).not.toContain(collage)
    expect(copyToClipboard.mock.calls[0][0]).not.toContain('reference_collage')
    wrapper.unmount()
  })

  it('shows collage metadata and opens only explicitly paired result images', async () => {
    const events = [
      { type: 'image', image_url: 'https://example.test/original.png', mime_type: 'image/png', byte_size: 102400, image_role: 'original', image_pair_id: 'a' },
      { type: 'image', image_url: 'https://example.test/unrelated.png', mime_type: 'image/png' },
      { type: 'image', image_url: 'https://example.test/upscaled.png', mime_type: 'image/png', byte_size: 2778726, image_role: 'upscaled', image_pair_id: 'a' }
    ]
    const wrapper = await runCollageTest([collageFrame, ...events.map(event => `data: ${JSON.stringify(event)}\n`), completeFrame])
    const collageImage = wrapper.get('[data-testid="reference-collage"] img')
    Object.defineProperties(collageImage.element, { naturalWidth: { value: 2048 }, naturalHeight: { value: 1024 } })
    await collageImage.trigger('load')
    expect(wrapper.get('[data-testid="reference-collage"]').text()).toContain('image/png')
    expect(wrapper.get('[data-testid="reference-collage"]').text()).toContain('2048x1024')
    expect(wrapper.get('[data-testid="reference-collage"]').text()).toContain('7 B')
    expect(wrapper.get('[data-testid="generated-images"]').text()).toContain('100 KB')
    expect(wrapper.get('[data-testid="generated-images"]').text()).toContain('2.65 MB')
    expect(wrapper.get('[data-testid="generated-images"]').text()).toContain('admin.accounts.imageSizeUnknown')
    await wrapper.findAll('[data-testid="generated-images"] img')[2].trigger('click')
    expect(wrapper.findAll('[data-testid="image-viewer"] img').map(image => image.attributes('src'))).toEqual([events[0].image_url, events[2].image_url])
    await wrapper.get('[data-testid="image-viewer-close"]').trigger('click')
    await wrapper.findAll('[data-testid="generated-images"] img')[1].trigger('click')
    expect(wrapper.findAll('[data-testid="image-viewer"] img')).toHaveLength(1)
    wrapper.unmount()
  })

  it('keeps inline pair views shared and independent from collage, other pairs, metadata and fullscreen', async () => {
    const events = [
      { type: 'image', image_url: 'original-a.png', image_role: 'original', image_pair_id: 'a' },
      { type: 'image', image_url: 'upscaled-a.png', image_role: 'upscaled', image_pair_id: 'a' },
      { type: 'image', image_url: 'original-b.png', image_role: 'original', image_pair_id: 'b' },
      { type: 'image', image_url: 'upscaled-b.png', image_role: 'upscaled', image_pair_id: 'b' },
      { type: 'image', image_url: 'standalone.png' }
    ]
    const wrapper = await runCollageTest([collageFrame, ...events.map(event => `data: ${JSON.stringify(event)}\n`), completeFrame])
    try {
      const stages = wrapper.findAll('[data-testid="generated-images"] [data-testid="inline-image-stage"]')
      const images = () => wrapper.findAll('[data-testid="generated-images"] img')
      for (const stage of stages) {
        vi.spyOn(stage.element, 'getBoundingClientRect').mockReturnValue({ width: 400, height: 400, left: 0, top: 0 } as DOMRect)
      }
      stages[0].element.dispatchEvent(new WheelEvent('wheel', { deltaY: -200, clientX: 200, clientY: 200 }))
      await wrapper.vm.$nextTick()
      expect(images()[0].attributes('style')).toBe(images()[1].attributes('style'))
      expect(images()[2].attributes('style')).toContain('scale(1)')
      expect(images()[3].attributes('style')).toContain('scale(1)')
      expect(images()[4].attributes('style')).toContain('scale(1)')
      expect(wrapper.get('[data-testid="reference-collage"] img').attributes('style')).toContain('scale(1)')
      const metadata = images()[0].element.parentElement!.parentElement!.nextElementSibling as HTMLElement
      expect(metadata.style.transform).toBe('')
      const metadataWheel = new WheelEvent('wheel', { deltaY: 100, cancelable: true, bubbles: true })
      metadata.dispatchEvent(metadataWheel)
      expect(metadataWheel.defaultPrevented).toBe(false)
      await stages[4].trigger('pointerdown', { button: 0, pointerId: 1, clientX: 200, clientY: 200 })
      await stages[4].trigger('pointermove', { pointerId: 1, clientX: 240, clientY: 220 })
      await stages[4].trigger('pointerup', { pointerId: 1, clientX: 240, clientY: 220 })
      await stages[4].trigger('click')
      expect(images()[4].attributes('style')).toContain('translate(10%, 5%)')
      expect(wrapper.find('[data-testid="image-viewer"]').exists()).toBe(false)
      await stages[0].trigger('click')
      expect(wrapper.findAll('[data-testid="image-viewer"] img')).toHaveLength(2)
      await wrapper.get('[data-testid="image-viewer-close"]').trigger('click')
      expect(images()[0].attributes('style')).not.toContain('scale(1)')
      const collageStage = wrapper.get('[data-testid="reference-collage"] [data-testid="inline-image-stage"]')
      await collageStage.trigger('wheel', { deltaY: -200 })
      expect(wrapper.get('[data-testid="reference-collage"] img').attributes('style')).not.toContain('scale(1)')
    } finally { wrapper.unmount() }
  })

  it('retains inline zoom when a paired upscale arrives later and resets reused pair IDs on retry', async () => {
    getAvailableModels.mockResolvedValue([{ id: 'gpt-image-2', display_name: 'Image' }])
    let deliver!: (value: { done: false; value: Uint8Array }) => void
    const encode = (events: unknown[]) => new TextEncoder().encode(events.map(event => `data: ${JSON.stringify(event)}\n`).join(''))
    const original = { type: 'image', image_url: 'original.png', image_role: 'original', image_pair_id: 'a' }
    const upscaled = { type: 'image', image_url: 'upscaled.png', image_role: 'upscaled', image_pair_id: 'a' }
    const read = vi.fn()
      .mockResolvedValueOnce({ done: false, value: encode([original]) })
      .mockImplementationOnce(() => new Promise(resolve => { deliver = resolve }))
      .mockResolvedValue({ done: true })
    vi.mocked(fetch).mockResolvedValueOnce({ ok: true, body: { getReader: () => ({ read }) } } as unknown as Response)
    const wrapper = mountModal({ id: 1, platform: 'openai', type: 'apikey', upstream_protocol: 'excel' }, false, true)
    try {
      await wrapper.setProps({ show: true })
      await flushPromises()
      await submitTest(wrapper)
      const images = () => wrapper.findAll('[data-testid="generated-images"] img')
      await wrapper.get('[data-testid="inline-image-stage"]').trigger('wheel', { deltaY: -200 })
      const zoomed = images()[0].attributes('style')
      deliver({ done: false, value: encode([upscaled, { type: 'test_complete', success: true }]) })
      await flushPromises()
      expect(images()).toHaveLength(2)
      expect(images().map(image => image.attributes('style'))).toEqual([zoomed, zoomed])
      vi.mocked(fetch).mockResolvedValue(createStreamResponse([`data: ${JSON.stringify(original)}\n`, completeFrame]))
      await submitTest(wrapper)
      await flushPromises()
      expect(images()[0].attributes('style')).toContain('translate(0%, 0%) scale(1)')
      await wrapper.setProps({ show: false })
      expect(wrapper.find('[data-testid="inline-image-stage"]').exists()).toBe(false)
    } finally { wrapper.unmount() }
  })

  it('assembles a 25 MiB encoded reference collage across SSE chunks without truncation', async () => {
    const largeCollage = `data:image/png;base64,${'A'.repeat(Math.ceil(25 * 1024 * 1024 / 3) * 4)}`
    const frame = `data: ${JSON.stringify({ type: 'reference_collage', image_url: largeCollage })}\r\n\r\n`
    const chunks = []
    for (let offset = 0; offset < frame.length; offset += 65536) chunks.push(frame.slice(offset, offset + 65536))
    chunks.push(completeFrame.trimEnd())
    const wrapper = await runCollageTest(chunks)
    expect(wrapper.get('[data-testid="reference-collage"] img').attributes('src')).toBe(largeCollage)
    expect(wrapper.find('[data-testid="test-error"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it.each(['retry', 'close', 'model', 'account'])('clears the reference collage and its lightbox on %s', async action => {
    const wrapper = await runCollageTest([collageFrame, completeFrame])
    await wrapper.get('[data-testid="reference-collage"] [data-testid="inline-image-stage"]').trigger('click')
    if (action === 'retry') {
      vi.mocked(fetch).mockResolvedValue(createStreamResponse([completeFrame]))
      await submitTest(wrapper)
    }
    if (action === 'close') await wrapper.findAll('button').find(button => button.text() === 'common.close')!.trigger('click')
    if (action === 'model') await wrapper.findAllComponents(Select)[0].vm.$emit('update:modelValue', 'gpt-image-2.5')
    if (action === 'account') await wrapper.setProps({ account: { id: 2, platform: 'openai', type: 'apikey', upstream_protocol: 'excel' } as any })
    await flushPromises()
    expect(wrapper.find('[data-testid="reference-collage"]').exists()).toBe(false)
    expect(wrapper.find('img[alt="admin.accounts.imageLightboxAlt"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it.each([
    { ending: ['data: {"type":"error","error":"failed"}\n', completeFrame] },
    { ending: ['data: {"type":"test_complete","success":false}\n'] },
    { ending: [] }
  ])('clears the reference collage on a failed or incomplete stream: %j', async ({ ending }) => {
    const wrapper = await runCollageTest([collageFrame, ...ending])
    expect(wrapper.find('[data-testid="reference-collage"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="test-error"]').exists()).toBe(true)
    wrapper.unmount()
  })

  it('ignores late collage image load and error events after clearing', async () => {
    const wrapper = await runCollageTest([collageFrame, completeFrame])
    const oldImage = wrapper.get('[data-testid="reference-collage"] img')
    Object.defineProperties(oldImage.element, { naturalWidth: { value: 120 }, naturalHeight: { value: 80 } })
    const errorHandler = vi.fn()
    wrapper.vm.$.appContext.config.errorHandler = errorHandler
    await wrapper.setProps({ show: false })
    await oldImage.trigger('load')
    await oldImage.trigger('error')
    expect(errorHandler).not.toHaveBeenCalled()
    expect(wrapper.find('[data-testid="reference-collage"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it.each([collage, 'data:image/png;base64,TkVX'])('keeps replacement collage metadata isolated from old DOM events: %s', async nextURL => {
    const wrapper = await runCollageTest([collageFrame, completeFrame])
    const oldImage = wrapper.get('[data-testid="reference-collage"] img')
    Object.defineProperties(oldImage.element, { naturalWidth: { value: 120 }, naturalHeight: { value: 80 } })
    const errorHandler = vi.fn()
    wrapper.vm.$.appContext.config.errorHandler = errorHandler
    vi.mocked(fetch).mockResolvedValue(createStreamResponse([
      `data: ${JSON.stringify({ type: 'reference_collage', image_url: nextURL })}\n`, completeFrame
    ]))
    await submitTest(wrapper)
    await flushPromises()
    const nextImage = wrapper.get('[data-testid="reference-collage"] img')
    expect(nextImage.element).not.toBe(oldImage.element)
    Object.defineProperties(nextImage.element, { naturalWidth: { value: 2048 }, naturalHeight: { value: 1024 } })
    await nextImage.trigger('load')
    await oldImage.trigger('load')
    expect(wrapper.get('[data-testid="reference-collage"] [data-testid="image-natural-size"]').text()).toContain('2048x1024')
    await oldImage.trigger('error')
    expect(wrapper.get('[data-testid="reference-collage"] [data-testid="image-natural-size"]').text()).toContain('2048x1024')
    expect(errorHandler).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('clears the reference collage when the stream reader fails', async () => {
    const wrapper = await runCollageTest([collageFrame], new Error('connection lost'))
    expect(wrapper.find('[data-testid="reference-collage"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="test-error"]').text()).toContain('connection lost')
    wrapper.unmount()
  })

  it('keeps the current model collage when an earlier model stream delivers late events', async () => {
    let resolveRead!: (value: { done: boolean; value: Uint8Array }) => void
    const cancel = vi.fn()
    getAvailableModels.mockResolvedValue([
      { id: 'gpt-image-2', display_name: 'Image' },
      { id: 'gpt-image-2.5', display_name: 'Image 2.5' }
    ])
    vi.mocked(fetch).mockResolvedValueOnce({
      ok: true,
      body: { getReader: () => ({
        read: vi.fn(() => new Promise(resolve => { resolveRead = resolve })), cancel
      }) }
    } as unknown as Response)
    const wrapper = mountModal({ id: 1, platform: 'openai', type: 'apikey', upstream_protocol: 'excel' })
    await wrapper.setProps({ show: true })
    await flushPromises()
    await submitTest(wrapper)
    wrapper.findAllComponents(Select).find(select => select.attributes('value-key') === 'id')!.vm.$emit('update:modelValue', 'gpt-image-2.5')
    await flushPromises()
    const current = 'data:image/png;base64,Q1VSUkVOVA=='
    vi.mocked(fetch).mockResolvedValueOnce(createStreamResponse([
      `data: ${JSON.stringify({ type: 'reference_collage', image_url: current })}\n`,
      'data: {"type":"test_start","model":"gpt-image-2.5"}\n',
      completeFrame
    ]))
    await submitTest(wrapper)
    await flushPromises()
    resolveRead({ done: false, value: new TextEncoder().encode(collageFrame + 'data: {"type":"error","error":"old failure"}\n') })
    await flushPromises()
    expect(cancel).toHaveBeenCalledOnce()
    expect(wrapper.get('[data-testid="reference-collage"] img').attributes('src')).toBe(current)
    expect(wrapper.find('[data-testid="test-error"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it('does not show an empty reference collage for streams without a collage', async () => {
    const wrapper = await runCollageTest([completeFrame])
    expect(wrapper.find('[data-testid="reference-collage"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it('retains Excel image previews and progress alongside HTTP 200 terminal error diagnostics', async () => {
    getAvailableModels.mockResolvedValue([{ id: 'gpt-image-2', display_name: 'Image' }])
    const image = 'data:image/png;base64,QUJD'
    const body = 'event: error\ndata: {"error":"generation failed"}\n'
    vi.mocked(fetch).mockResolvedValue(createStreamResponse([
      { type: 'test_start', model: 'gpt-image-2' },
      { type: 'status', text: '上游协议: /basispoints/api/images/generations' },
      { type: 'content', text: '等待生成结果… 耗时: 5ms' },
      { type: 'image', image_url: image },
      { type: 'error', error: 'generation failed', upstream_status_code: 200, upstream_response_received: true, error_response_body: body }
    ].map(event => `data: ${JSON.stringify(event)}\n`)))
    const wrapper = mountModal({ id: 1, platform: 'openai', type: 'apikey', upstream_protocol: 'excel' }, false, true)
    await wrapper.setProps({ show: true })
    await flushPromises()
    await submitTest(wrapper)
    await wrapper.get('[data-testid="test-raw-response"]').trigger('click')
    expect(wrapper.get('[data-testid="test-upstream-status"]').text()).toBe('Upstream HTTP status: 200')
    expect(wrapper.get('[data-testid="test-error-body"]').element.textContent).toBe(body)
    expect(wrapper.text()).toContain('等待生成结果… 耗时: 5ms')
    await wrapper.get('[data-testid="generated-images"] img').trigger('click')
    expect(wrapper.get('img[alt="admin.accounts.imageLightboxAlt"]').attributes('src')).toBe(image)
    await wrapper.get('button[title="admin.accounts.copyOutput"]').trigger('click')
    expect(copyToClipboard.mock.calls[0][0]).toContain(body)
    expect(copyToClipboard.mock.calls[0][0]).toContain('上游协议: /basispoints/api/images/generations')
    wrapper.unmount()
  })

  it.each([401, 500])('labels non-SSE HTTP %i as an admin API failure and retains its body', async status => {
    const body = `<html>admin error</html>\n${'detail'.repeat(300)}`
    vi.mocked(fetch).mockResolvedValue(new Response(body, { status }))
    const wrapper = mountModal()
    await wrapper.setProps({ show: true })
    await flushPromises()
    await submitTest(wrapper)
    await flushPromises()
    await wrapper.get('[data-testid="test-raw-response"]').trigger('click')
    expect(wrapper.get('[data-testid="test-upstream-status"]').text()).toBe(`Admin API HTTP status: ${status}`)
    expect(wrapper.get('[data-testid="test-error-body"]').element.textContent).toBe(body)
    expect(wrapper.get('[data-testid="test-error-body-section"]').text()).toContain('admin.accounts.testAdminErrorBody')
    expect(wrapper.get('[data-testid="test-error-body"]').find('html').exists()).toBe(false)
    await wrapper.get('button[title="admin.accounts.copyOutput"]').trigger('click')
    expect(copyToClipboard).toHaveBeenCalledWith(expect.stringContaining(body), 'admin.accounts.outputCopied')
    wrapper.unmount()
  })

  it.each([
    ['sent', 'sent-2026-01-01', true, 'usage.modelVariant'],
    ['sent', 'other', true, 'usage.modelMismatch'],
    ['sent', 'sent', false, ''],
    ['sent', '', true, ''],
    ['sent', 'other', null, '']
  ])('audits sent %s and response %s with mismatch %s', async (sent, response, mismatch, warning) => {
    vi.mocked(fetch).mockResolvedValue(createStreamResponse([
      `data: ${JSON.stringify({ type: 'test_complete', success: true, requested_model: 'alias', upstream_model: sent, upstream_response_model: response, upstream_model_mismatch: mismatch })}\n`
    ]))
    const wrapper = mountModal()
    await wrapper.setProps({ show: true })
    await flushPromises()
    await submitTest(wrapper)
    await flushPromises()
    expect(wrapper.find('[data-testid="test-model-warning"]').exists()).toBe(!!warning)
    if (warning) expect(wrapper.get('[data-testid="test-model-warning"]').text()).toBe(warning)
    const audit = wrapper.get('[data-testid="test-model-audit"]')
    expect(audit.findAll('span')).toHaveLength(5)
    expect(audit.text()).toContain(`Requested model: alias → Sent upstream: sent → Response model: ${response || '—'}`)
    await wrapper.get('select').setValue('gemini-2.0-flash')
    expect(wrapper.find('[data-testid="test-model-audit"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it('shows placeholders for missing model audit fields', async () => {
    vi.mocked(fetch).mockResolvedValue(createStreamResponse([
      'data: {"type":"test_complete","success":true,"requested_model":"alias"}\n'
    ]))
    const wrapper = mountModal()
    await wrapper.setProps({ show: true })
    await flushPromises()
    await submitTest(wrapper)
    await flushPromises()
    expect(wrapper.get('[data-testid="test-model-audit"]').text()).toContain('Requested model: alias → Sent upstream: — → Response model: —')
    wrapper.unmount()
  })

  it('ignores stale test results after account changes', async () => {
    let resolveOld!: (value: Response) => void
    vi.mocked(fetch).mockImplementationOnce(() => new Promise(resolve => { resolveOld = resolve }))
    const wrapper = mountModal()
    await wrapper.setProps({ show: true })
    await flushPromises()
    await submitTest(wrapper)
    await wrapper.setProps({ account: { id: 99, platform: 'gemini', type: 'apikey', name: 'New', status: 'active' } as any })
    await flushPromises()
    resolveOld(createStreamResponse(['data: {"type":"test_complete","upstream_model":"sent","upstream_response_model":"old","upstream_model_mismatch":true}\n']))
    await flushPromises()
    expect(wrapper.find('[data-testid="test-model-warning"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it('uses the terminal audit and clears observations on retry', async () => {
    vi.mocked(fetch).mockResolvedValueOnce(createStreamResponse([
      'data: {"type":"content","upstream_model":"sent","upstream_response_model":"early","upstream_model_mismatch":true}\n',
      'data: {"type":"test_complete","success":true,"upstream_model":"sent","upstream_response_model":"sent","upstream_model_mismatch":false}\n'
    ]))
    const wrapper = mountModal()
    await wrapper.setProps({ show: true })
    await flushPromises()
    await submitTest(wrapper)
    await flushPromises()
    expect(wrapper.find('[data-testid="test-model-warning"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="test-model-audit"]').text()).not.toContain('early')
    vi.mocked(fetch).mockResolvedValueOnce(createStreamResponse(['data: {"type":"test_complete","success":true}\n']))
    await submitTest(wrapper)
    await flushPromises()
    expect(wrapper.find('[data-testid="test-model-audit"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it('refreshes account overrides and confirmed catalogs while preserving an available model selection', async () => {
    const account = { id: 42, name: 'AG', platform: 'antigravity', type: 'oauth', status: 'active', credentials: { model_mapping: { old: 'old' } } }
    getAvailableModels.mockResolvedValue([{ id: 'old', display_name: 'Old' }])
    const wrapper = mountModal(account)
    await wrapper.setProps({ show: true })
    await flushPromises()
    getAvailableModels.mockResolvedValue([{ id: 'old', display_name: 'Old' }, { id: 'hydrogen', display_name: 'Hydrogen' }])
    await wrapper.setProps({ account: { ...account, credentials: { model_mapping: { old: 'old', hydrogen: 'hydrogen' } } } as any })
    await flushPromises()
    expect(wrapper.get('select').text()).toContain('Hydrogen')
    expect((wrapper.vm as any).selectedModelId).toBe('old')
    const calls = getAvailableModels.mock.calls.length
    useGoogleSettingsStore().catalogRevision++
    await flushPromises()
    expect(getAvailableModels).toHaveBeenCalledTimes(calls + 1)
    await wrapper.setProps({ show: false })
    await wrapper.setProps({ show: true })
    await flushPromises()
    expect(getAvailableModels).toHaveBeenCalledTimes(calls + 2)
    expect((wrapper.vm as any).selectedModelId).toBe('old')
    wrapper.unmount()
  })

  it.each([
    ['subscription status', 'idle'],
    ['subscription status', 'connecting'],
    ['catalog revision', 'connecting']
  ])('refreshes inherited models after %s changes while %s', async (change, mode) => {
    const account = { id: 42, name: 'AG', platform: 'antigravity', type: 'oauth', status: 'active', credentials: { plan_type: 'free' }, extra: { subscription_status: 'normal' } }
    getAvailableModels.mockResolvedValue([{ id: 'common', display_name: 'Common' }, { id: 'free-only', display_name: 'Free only' }])
    const wrapper = mountModal(account)
    await wrapper.setProps({ show: true })
    await flushPromises()
    let finish!: (response: Response) => void
    if (mode === 'connecting') {
      vi.mocked(fetch).mockImplementationOnce(() => new Promise(resolve => { finish = resolve }))
      await submitTest(wrapper)
    }
    const calls = getAvailableModels.mock.calls.length
    getAvailableModels.mockResolvedValue([{ id: 'common', display_name: 'Common' }, { id: 'shared-only', display_name: 'Shared only' }])
    if (change === 'subscription status') {
      await wrapper.setProps({ account: { ...account, extra: { subscription_status: 'abnormal' } } as any })
    } else {
      useGoogleSettingsStore().catalogRevision++
    }
    await flushPromises()
    if (mode === 'connecting') {
      expect(getAvailableModels).toHaveBeenCalledTimes(calls)
      expect((wrapper.vm as any).status).toBe('connecting')
      finish(createStreamResponse(['data: {"type":"content","text":"ok"}\n', 'data: {"type":"test_complete","success":true}\n']))
      await flushPromises()
    }
    expect(getAvailableModels).toHaveBeenCalledTimes(calls + 1)
    expect(wrapper.get('select').text()).toContain('Shared only')
    expect(wrapper.get('select').text()).not.toContain('Free only')
    expect((wrapper.vm as any).selectedModelId).toBe('common')
    wrapper.unmount()
  })

  it('keeps the current account model list when an older request resolves late', async () => {
    let resolveOld!: (value: unknown[]) => void
    getAvailableModels.mockImplementationOnce(() => new Promise(resolve => { resolveOld = resolve }))
    const wrapper = mountModal()
    await wrapper.setProps({ show: true })
    await wrapper.setProps({ account: { id: 99, platform: 'gemini', type: 'apikey', name: 'New' } as any })
    await flushPromises()
    resolveOld([{ id: 'stale-model', display_name: 'Stale' }])
    await flushPromises()
    expect(wrapper.get('select').text()).not.toContain('Stale')
    wrapper.unmount()
  })

  const imageDataURL = 'data:image/png;base64,QUJD'
  const upscaleModels = ['auto', 'realesr-general-x4v3', 'RealESRGAN_x2plus', 'RealESRGAN_x4plus', 'RealESRNet_x4plus']
  const mockImageReader = () => vi.spyOn(FileReader.prototype, 'readAsDataURL').mockImplementation(function (this: FileReader) {
    Object.defineProperty(this, 'result', { value: imageDataURL, configurable: true })
    this.onload?.(new ProgressEvent('load') as ProgressEvent<FileReader>)
  })
  const uploadImage = async (wrapper: ReturnType<typeof mountModal>, file = new File(['ABC'], 'reference.png', { type: 'image/png' })) => {
    const input = wrapper.get('input[type="file"][accept^="image/"]')
    Object.defineProperty(input.element, 'files', { value: [file], configurable: true })
    await input.trigger('change')
    await flushPromises()
  }
  const submitTest = async (wrapper: ReturnType<typeof mountModal>) => {
    const button = wrapper.findAll('button').find((item) => /admin\.accounts\.(startTest|retry)/.test(item.text()))
    expect(button, 'start or retry button must be available').toBeDefined()
    expect(button!.attributes('disabled')).toBeUndefined()
    const previousCalls = vi.mocked(global.fetch).mock.calls.length
    await button!.trigger('click')
    await flushPromises()
    expect(global.fetch).toHaveBeenCalledTimes(previousCalls + 1)
    return JSON.parse(vi.mocked(global.fetch).mock.calls.at(-1)![1]!.body as string)
  }

  const uploadMixedAttachments = async (wrapper: ReturnType<typeof mountModal>) => {
    vi.spyOn(FileReader.prototype, 'readAsDataURL').mockImplementation(function (this: FileReader, file: Blob) {
      Object.defineProperty(this, 'result', { value: `data:${file.type};base64,${btoa((file as File).name)}`, configurable: true })
      this.onload?.(new ProgressEvent('load') as ProgressEvent<FileReader>)
    })
    const input = wrapper.get('input[type="file"][accept^="image/"]')
    Object.defineProperty(input.element, 'files', {
      configurable: true,
      value: [
        new File(['first'], 'first.png', { type: 'image/png' }),
        new File(['notes'], 'notes.txt', { type: 'text/plain' }),
        new File(['second'], 'second.png', { type: 'image/png' }),
        new File(['instructions'], 'instructions.md', { type: 'text/markdown' })
      ]
    })
    await input.trigger('change')
    await flushPromises()
  }
  const attachmentNames = (wrapper: ReturnType<typeof mountModal>) => wrapper.findAll('[data-testid="test-attachment"]').map(item => item.attributes('title'))

  it.each([
    { platform: 'openai', type: 'apikey', model: 'gpt-5' },
    { platform: 'openai', type: 'oauth', model: 'gpt-5' },
    { platform: 'openai', type: 'oauth', upstream_protocol: 'excel', parent_account_id: 9, model: 'gpt-5' },
    { platform: 'anthropic', type: 'apikey', model: 'claude-sonnet-4-6' },
    { platform: 'gemini', type: 'apikey', model: 'gemini-2.0-flash' },
    { platform: 'gemini', type: 'oauth', model: 'gemini-2.0-flash' },
    { platform: 'gemini', type: 'service_account', model: 'gemini-2.0-flash' },
    { platform: 'antigravity', type: 'apikey', model: 'gemini-2.0-flash' },
    { platform: 'antigravity', type: 'oauth', model: 'gemini-2.0-flash' },
    { platform: 'kiro', type: 'oauth', model: 'claude-sonnet-4-6' },
    { platform: 'grok', type: 'oauth', model: 'grok' },
    { platform: 'minimax', type: 'apikey', model: 'MiniMax-M2' }
  ])('$platform $type 普通文本显示消息和附件，并原样提交多行消息', async ({ model, ...account }) => {
    getAvailableModels.mockResolvedValue([{ id: model, display_name: model }])
    const wrapper = mountModal({ id: 1, ...account })
    await wrapper.setProps({ show: true })
    await flushPromises()
    const textarea = wrapper.get('textarea')
    expect(textarea.attributes('label')).toBe('admin.accounts.testMessageLabel')
    expect(textarea.attributes('hint')).toBe('admin.accounts.testMessageHint')
    expect(textarea.attributes('placeholder')).toBe('admin.accounts.testMessagePlaceholder')
    expect(textarea.attributes('rows')).toBe('3')
    expect((textarea.element as HTMLTextAreaElement).value).toBe('')
    expect(wrapper.get('input[type="file"]').attributes('multiple')).toBeDefined()
    expect(wrapper.text()).toContain('admin.accounts.attachments.visionHint')
    const prompt = '  第一行\n  second line\t\n最后一行  \n '
    await textarea.setValue(prompt)
    const request = await submitTest(wrapper)
    expect(request).toMatchObject({ model_id: model, prompt })
    expect(request).not.toHaveProperty('text_files')
    expect(request).not.toHaveProperty('image_data_url')
    expect(fetch).toHaveBeenLastCalledWith(expect.stringContaining('/admin/accounts/1/test'), expect.objectContaining({ method: 'POST' }))
    wrapper.unmount()
  })

  it.each(['', ' \n\t  '])('普通文本空白消息 %j 沿用服务端默认', async prompt => {
    getAvailableModels.mockResolvedValue([{ id: 'gpt-5', display_name: 'GPT' }])
    const wrapper = mountModal({ id: 1, platform: 'openai', type: 'apikey' })
    await wrapper.setProps({ show: true })
    await flushPromises()
    await wrapper.get('textarea').setValue(prompt)
    expect(await submitTest(wrapper)).toMatchObject({ model_id: 'gpt-5', prompt: '' })
    expect((wrapper.get('textarea').element as HTMLTextAreaElement).value).toBe(prompt)
    wrapper.unmount()
  })

  it.each(['openai', 'anthropic', 'gemini'])('%s 普通文本将混合附件正文与原消息发送到实际 SSE 请求，并支持移除和清空', async platform => {
    const model = platform === 'gemini' ? 'gemini-2.0-flash' : platform === 'anthropic' ? 'claude-sonnet-4-6' : 'gpt-5'
    getAvailableModels.mockResolvedValue([{ id: model, display_name: model }])
    const wrapper = mountModal({ id: 1, platform, type: 'apikey' })
    await wrapper.setProps({ show: true })
    await flushPromises()
    const prompt = '  请结合图片和文件回答。\n保留这行。  '
    const textBody = '\n中文说明 𠮷\n  indented text\n'
    const textDataURL = `data:text/markdown;base64,${btoa(String.fromCharCode(...new TextEncoder().encode(textBody)))}`
    vi.spyOn(FileReader.prototype, 'readAsDataURL').mockImplementation(function (this: FileReader, file: Blob) {
      Object.defineProperty(this, 'result', { value: (file as File).name === '说明.md' ? textDataURL : `data:${file.type};base64,${btoa((file as File).name)}`, configurable: true })
      this.onload?.(new ProgressEvent('load') as ProgressEvent<FileReader>)
    })
    await wrapper.get('textarea').setValue(prompt)
    const input = wrapper.get('input[type="file"]')
    Object.defineProperty(input.element, 'files', { configurable: true, value: [
      new File(['first'], 'first.png', { type: 'image/png' }),
      new File([textBody], '说明.md', { type: 'text/markdown' }),
      new File(['second'], 'second.jpg', { type: 'image/jpeg' })
    ] })
    await input.trigger('change')
    await flushPromises()
    expect(wrapper.get('[data-testid="text-attachment-filename"]').text()).toBe('说明.md')
    const textCard = wrapper.findAll('[data-testid="test-attachment"]')[1]!
    expect(textCard.attributes('title')).toBe('说明.md')
    expect(textCard.attributes('aria-label')).toContain('说明.md')
    const draggable = wrapper.getComponent(VueDraggable)
    draggable.vm.$emit('update:modelValue', [...draggable.props('modelValue')!].reverse())
    await flushPromises()
    expect(attachmentNames(wrapper)).toEqual(['second.jpg', '说明.md', 'first.png'])
    const request = await submitTest(wrapper)
    expect(request).toMatchObject({
      model_id: model, prompt,
      image_data_urls: [`data:image/jpeg;base64,${btoa('second.jpg')}`, `data:image/png;base64,${btoa('first.png')}`],
      text_files: [{ filename: '说明.md', file_data: textDataURL }]
    })
    expect(request).not.toHaveProperty('image_data_url')
    const sentText = Uint8Array.from(atob(request.text_files[0].file_data.split(',')[1]), char => char.charCodeAt(0))
    expect(new TextDecoder('utf-8', { fatal: true }).decode(sentText)).toBe(textBody)
    await wrapper.get('[data-testid="remove-attachment"]').trigger('click')
    const singleImage = await submitTest(wrapper)
    expect(singleImage.image_data_url).toBe(`data:image/png;base64,${btoa('first.png')}`)
    expect(singleImage).not.toHaveProperty('image_data_urls')
    expect(singleImage.text_files).toEqual(request.text_files)
    await wrapper.get('[data-testid="clear-image-upload"]').trigger('click')
    const cleared = await submitTest(wrapper)
    expect(cleared.prompt).toBe(prompt)
    for (const field of ['image_data_url', 'image_data_urls', 'text_files']) expect(cleared).not.toHaveProperty(field)
    wrapper.unmount()
  })

  it.each([
    { platform: 'gemini', type: 'apikey', model: 'alias', mapping: { alias: 'gemini-2.5-flash-image' }, image: true },
    { platform: 'gemini', type: 'service_account', model: 'alias', mapping: { alias: 'models/gemini-3-pro-image' }, image: true },
    { platform: 'gemini', type: 'oauth', model: 'alias', mapping: { alias: 'gemini-2.5-flash-image' }, image: false },
    { platform: 'gemini', type: 'apikey', model: 'alias-custom', mapping: { 'alias-*': 'gemini-2.5-flash-image' }, image: false },
    { platform: 'gemini', type: 'apikey', model: 'gemini-2.5-flash-image', mapping: { 'gemini-2.5-flash-image': 'gemini-2.0-flash' }, image: false },
    { platform: 'antigravity', type: 'oauth', model: 'alias-custom', mapping: { 'alias-*': 'gemini-2.5-flash-image' }, image: true },
    { platform: 'antigravity', type: 'upstream', model: 'alias', mapping: { alias: 'gemini-3.1-flash-image' }, image: true },
    { platform: 'antigravity', type: 'apikey', model: 'gemini-alias', mapping: { 'gemini-alias': 'gemini-2.5-flash-image' }, image: true },
    { platform: 'antigravity', type: 'apikey', model: 'alias', mapping: { alias: 'gemini-2.5-flash-image' }, image: true }
  ])('$platform $type $model 按真实测试路由和映射确定文本或生图输入语义', async ({ platform, type, model, mapping, image }) => {
    mockImageReader()
    getAvailableModels.mockResolvedValue([{ id: model, display_name: model }])
    const wrapper = mountModal({ id: 1, platform, type, credentials: { model_mapping: mapping } })
    await wrapper.setProps({ show: true })
    await flushPromises()
    expect(wrapper.get('textarea').attributes('label')).toBe(image ? 'admin.accounts.imagePromptLabel' : 'admin.accounts.testMessageLabel')
    const prompt = '  mapped message\nsecond line  '
    await wrapper.get('textarea').setValue(prompt)
    await uploadImage(wrapper)
    expect(await submitTest(wrapper)).toMatchObject({ model_id: model, prompt: image ? prompt.trim() : prompt, image_data_url: imageDataURL })
    wrapper.unmount()
  })

  const geminiRatios = ['1:1', '2:3', '3:2', '3:4', '4:3', '4:5', '5:4', '9:16', '16:9', '21:9']
  const geminiImageModel = (id: string, imageSizes: string[] = [], aspectRatios = geminiRatios, modelID = id) => ({
    id, display_name: id,
    gemini_image_capabilities: { model_id: modelID, aspect_ratios: aspectRatios, image_sizes: imageSizes }
  })
  const selectValues = (wrapper: ReturnType<typeof mountModal>, testId: string) => wrapper.get(`[data-testid="${testId}"]`).findAll('option').map(option => option.attributes('value'))
  const expectNoOpenAIImageParameters = (request: Record<string, unknown>) => {
    for (const field of ['mode', 'image_size', 'quality', 'output_format', 'image_upscale', 'frame_count', 'svg']) expect(request).not.toHaveProperty(field)
  }

  it.each([
    { model: 'gemini-2.5-flash-image', ratios: geminiRatios, sizes: [] },
    { model: 'models/GEMINI-3-PRO-IMAGE-PREVIEW', ratios: geminiRatios, sizes: ['1K', '2K', '4K'] },
    { model: 'gemini-3.1-flash-image-vip', ratios: [...geminiRatios, '1:4', '4:1', '1:8', '8:1'], sizes: ['512', '1K', '2K', '4K'] }
  ])('Gemini $model 按服务端能力提供比例与分辨率，默认省略分辨率', async ({ model, ratios, sizes }) => {
    getAvailableModels.mockResolvedValue([geminiImageModel(model, sizes, ratios)])
    const wrapper = mountModal()
    await wrapper.setProps({ show: true })
    await flushPromises()
    expect(selectValues(wrapper, 'gemini-aspect-ratio-select')).toEqual(ratios)
    expect(wrapper.get('[data-testid="gemini-aspect-ratio-select"]').element).toHaveProperty('value', '1:1')
    expect(wrapper.get('[data-testid="gemini-image-parameters"] .grid').classes()).toEqual(expect.arrayContaining(['grid-cols-1', 'sm:grid-cols-2']))
    if (sizes.length) {
      expect(selectValues(wrapper, 'gemini-image-size-select')).toEqual(['', ...sizes])
      expect(wrapper.get('[data-testid="gemini-image-size-select"]').element).toHaveProperty('value', '')
    } else expect(wrapper.find('[data-testid="gemini-image-size-select"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="image-size-field"]').exists()).toBe(false)
    const request = await submitTest(wrapper)
    expect(request).toMatchObject({ model_id: model, gemini_aspect_ratio: '1:1' })
    expect(request).not.toHaveProperty('gemini_image_size')
    expectNoOpenAIImageParameters(request)
    wrapper.unmount()
  })

  it.each(['gemini-3.1-flash-lite-image', 'models/GEMINI-3.1-FLASH-LITE-IMAGE-PREVIEW'])('Gemini %s 保留默认生图测试和附件策略', async model => {
    getAvailableModels.mockResolvedValue([geminiImageModel(model, [], [])])
    const wrapper = mountModal()
    await wrapper.setProps({ show: true })
    await flushPromises()
    expect(wrapper.get('textarea').attributes('label')).toBe('admin.accounts.imagePromptLabel')
    expect(wrapper.find('[data-testid="gemini-image-parameters"]').exists()).toBe(false)
    const request = await submitTest(wrapper)
    expect(request).not.toHaveProperty('gemini_aspect_ratio')
    expect(request).not.toHaveProperty('gemini_image_size')
    expectNoOpenAIImageParameters(request)
    wrapper.unmount()
  })

  it.each([
    { platform: 'gemini', type: 'apikey', model: 'image-alias', mapping: { 'image-alias': 'gemini-3-pro-image-preview' }, enabled: true },
    { platform: 'gemini', type: 'service_account', model: 'image-alias', mapping: { 'image-alias': 'models/GEMINI-3-PRO-IMAGE' }, enabled: true },
    { platform: 'gemini', type: 'oauth', model: 'gemini-3-pro-image', mapping: { 'gemini-3-pro-image': 'gemini-2.0-flash' }, enabled: true },
    { platform: 'gemini', type: 'oauth', model: 'image-alias', mapping: { 'image-alias': 'gemini-3-pro-image' }, enabled: false },
    { platform: 'gemini', type: 'apikey', model: 'image-alias', mapping: { 'image-*': 'gemini-3-pro-image' }, enabled: false },
    { platform: 'gemini', type: 'apikey', model: 'gemini-3-pro-image', mapping: { 'gemini-3-pro-image': 'gemini-2.0-flash' }, enabled: false },
    { platform: 'antigravity', type: 'apikey', model: 'image-alias', mapping: { 'image-alias': 'gemini-3-pro-image' }, enabled: true },
    { platform: 'antigravity', type: 'oauth', model: 'models/image-alias', mapping: { 'image-*': 'gemini-3-pro-image' }, enabled: true },
    { platform: 'antigravity', type: 'upstream', model: 'image-alias', mapping: { 'image-*': 'gemini-3-pro-image' }, enabled: true },
    { platform: 'antigravity', type: 'oauth', model: 'image-alias', mapping: { 'image-alias': 'GEMINI-3-PRO-IMAGE' }, enabled: true },
    { platform: 'antigravity', type: 'apikey', model: 'image-alias', mapping: { 'image-alias': 'GEMINI-3-PRO-IMAGE' }, enabled: false },
    { platform: 'antigravity', type: 'apikey', model: 'image-alias', mapping: { 'image-alias': 'models/gemini-3-pro-image' }, enabled: false },
    { platform: 'antigravity', type: 'oauth', model: 'image-alias', mapping: { 'image-alias': 'models/gemini-3-pro-image' }, enabled: false },
    { platform: 'antigravity', type: 'upstream', model: 'image-alias', mapping: { 'image-alias': 'models/gemini-3-pro-image' }, enabled: false },
    { platform: 'antigravity', type: 'oauth', model: 'unknown-alias', mapping: { other: 'gemini-3-pro-image' }, enabled: false }
  ])('$platform $type $model 按服务端映射能力决定 Gemini 参数并保留原始请求模型', async ({ platform, type, model, mapping, enabled }) => {
    getAvailableModels.mockResolvedValue([enabled ? geminiImageModel(model, ['1K', '2K', '4K'], geminiRatios, 'gemini-3-pro-image') : { id: model, display_name: model }])
    const wrapper = mountModal({ id: 1, platform, type, credentials: { model_mapping: mapping } })
    await wrapper.setProps({ show: true })
    await flushPromises()
    expect(wrapper.find('[data-testid="gemini-image-parameters"]').exists()).toBe(enabled)
    if (enabled) {
      await wrapper.get('[data-testid="gemini-aspect-ratio-select"]').setValue('16:9')
      await wrapper.get('[data-testid="gemini-image-size-select"]').setValue('2K')
    }
    const request = await submitTest(wrapper)
    expect(request.model_id).toBe(model)
    if (enabled) expect(request).toMatchObject({ gemini_aspect_ratio: '16:9', gemini_image_size: '2K' })
    else {
      expect(request).not.toHaveProperty('gemini_aspect_ratio')
      expect(request).not.toHaveProperty('gemini_image_size')
    }
    expectNoOpenAIImageParameters(request)
    wrapper.unmount()
  })

  it.each(['gemini-3-pro-image', 'unconfirmed-image-alias'])('Gemini %s 缺少服务端能力时保留测试并隐藏新参数', async model => {
    getAvailableModels.mockResolvedValue([{ id: model, display_name: model }])
    const wrapper = mountModal({ id: 1, platform: 'gemini', type: 'apikey', credentials: { model_mapping: { [model]: 'gemini-3-pro-image' } } })
    await wrapper.setProps({ show: true })
    await flushPromises()
    expect(wrapper.find('[data-testid="gemini-image-parameters"]').exists()).toBe(false)
    const request = await submitTest(wrapper)
    expect(request.model_id).toBe(model)
    expect(request).not.toHaveProperty('gemini_aspect_ratio')
    expect(request).not.toHaveProperty('gemini_image_size')
    wrapper.unmount()
  })

  it.each([
    { type: 'apikey', model: 'gemini-3-pro-image', mapping: undefined, effective: 'gemini-3.1-flash-image', ratios: [...geminiRatios, '1:4', '4:1', '1:8', '8:1'], sizes: ['512', '1K', '2K', '4K'], ratio: '1:4', size: '512' },
    { type: 'oauth', model: 'gemini-3-pro-image', mapping: { 'gemini-3-pro-image': 'gemini-3-pro-image', 'gemini-3-pro-image-high': 'gemini-2.5-flash-image' }, effective: 'gemini-2.5-flash-image', ratios: geminiRatios, sizes: [], ratio: '16:9', size: '' },
    { type: 'upstream', model: 'gemini-2.5-flash-image', mapping: { 'gemini-2.5-flash-image': 'gemini-2.5-flash-image', 'gemini-2.5-flash-image-high': 'gemini-3-pro-image' }, effective: 'gemini-3-pro-image', ratios: geminiRatios, sizes: ['1K', '2K', '4K'], ratio: '16:9', size: '2K' }
  ])('Antigravity $type 使用服务端继承或思考变体 $effective 的能力', async ({ type, model, mapping, effective, ratios, sizes, ratio, size }) => {
    getAvailableModels.mockResolvedValue([geminiImageModel(model, sizes, ratios, effective)])
    const wrapper = mountModal({ id: 1, platform: 'antigravity', type, credentials: { model_mapping: mapping } })
    await wrapper.setProps({ show: true })
    await flushPromises()
    expect(selectValues(wrapper, 'gemini-aspect-ratio-select')).toEqual(ratios)
    await wrapper.get('[data-testid="gemini-aspect-ratio-select"]').setValue(ratio)
    if (sizes.length) {
      expect(selectValues(wrapper, 'gemini-image-size-select')).toEqual(['', ...sizes])
      await wrapper.get('[data-testid="gemini-image-size-select"]').setValue(size)
    } else expect(wrapper.find('[data-testid="gemini-image-size-select"]').exists()).toBe(false)
    const request = await submitTest(wrapper)
    expect(request).toMatchObject({ model_id: model, gemini_aspect_ratio: ratio })
    if (size) expect(request.gemini_image_size).toBe(size)
    else expect(request).not.toHaveProperty('gemini_image_size')
    expectNoOpenAIImageParameters(request)
    wrapper.unmount()
  })

  it('刷新同一模型的能力数组时回退失效值并保留合法值，缺失元数据时省略新参数', async () => {
    const model = 'gemini-3-pro-image'
    getAvailableModels.mockResolvedValue([geminiImageModel(model, ['1K', '2K', '4K'])])
    const wrapper = mountModal({ id: 1, platform: 'antigravity', type: 'oauth' })
    await wrapper.setProps({ show: true })
    await flushPromises()
    await wrapper.get('[data-testid="gemini-aspect-ratio-select"]').setValue('21:9')
    await wrapper.get('[data-testid="gemini-image-size-select"]').setValue('4K')
    let finish!: (models: unknown[]) => void
    getAvailableModels.mockImplementationOnce(() => new Promise(resolve => { finish = resolve }))
    const googleSettings = useGoogleSettingsStore()
    googleSettings.catalogRevision++
    await flushPromises()
    expect(wrapper.get('[data-testid="gemini-aspect-ratio-select"]').attributes('disabled')).toBeDefined()
    expect(wrapper.get('[data-testid="gemini-image-size-select"]').attributes('disabled')).toBeDefined()
    const start = wrapper.findAll('button').find(item => item.text().includes('admin.accounts.startTest'))!
    expect(start.attributes('disabled')).toBeDefined()
    await start.trigger('click')
    expect(fetch).not.toHaveBeenCalled()
    finish([geminiImageModel(model, ['1K', '2K'], ['1:1', '16:9'])])
    await flushPromises()
    const reset = await submitTest(wrapper)
    expect(reset.gemini_aspect_ratio).toBe('1:1')
    expect(reset).not.toHaveProperty('gemini_image_size')
    expect(selectValues(wrapper, 'gemini-aspect-ratio-select')).toEqual(['1:1', '16:9'])
    expect(selectValues(wrapper, 'gemini-image-size-select')).toEqual(['', '1K', '2K'])
    await wrapper.get('[data-testid="gemini-aspect-ratio-select"]').setValue('16:9')
    await wrapper.get('[data-testid="gemini-image-size-select"]').setValue('2K')
    googleSettings.catalogRevision++
    await flushPromises()
    expect(await submitTest(wrapper)).toMatchObject({ gemini_aspect_ratio: '16:9', gemini_image_size: '2K' })
    getAvailableModels.mockResolvedValue([{ id: model, display_name: model }])
    googleSettings.catalogRevision++
    await flushPromises()
    expect(wrapper.find('[data-testid="gemini-image-parameters"]').exists()).toBe(false)
    const fallback = await submitTest(wrapper)
    expect(fallback).not.toHaveProperty('gemini_aspect_ratio')
    expect(fallback).not.toHaveProperty('gemini_image_size')
    wrapper.unmount()
  })

  it('Gemini 映射后的模型能力过滤比例和 512 分辨率，选择默认时省略字段', async () => {
    getAvailableModels.mockResolvedValueOnce([geminiImageModel('gemini-2.5-flash-image', ['512', '1K', '2K', '4K'], [...geminiRatios, '1:4', '4:1', '1:8', '8:1'], 'gemini-3.1-flash-image-preview')])
      .mockResolvedValue([geminiImageModel('gemini-2.5-flash-image')])
    const wrapper = mountModal({ id: 1, platform: 'gemini', type: 'apikey', credentials: { model_mapping: { 'gemini-2.5-flash-image': 'gemini-3.1-flash-image-preview' } } })
    await wrapper.setProps({ show: true })
    await flushPromises()
    const size = wrapper.get('[data-testid="gemini-image-size-select"]')
    expect(size.find('option[value="512"]').text()).toBe('512px')
    await wrapper.get('[data-testid="gemini-aspect-ratio-select"]').setValue('1:8')
    await size.setValue('512')
    expect(await submitTest(wrapper)).toMatchObject({ gemini_aspect_ratio: '1:8', gemini_image_size: '512' })
    await size.setValue('')
    const request = await submitTest(wrapper)
    expect(request.gemini_aspect_ratio).toBe('1:8')
    expect(request).not.toHaveProperty('gemini_image_size')
    await size.setValue('4K')
    await wrapper.setProps({ account: { id: 1, platform: 'gemini', type: 'apikey', credentials: { model_mapping: { 'gemini-2.5-flash-image': 'gemini-2.5-flash-image' } } } as any })
    await flushPromises()
    expect(selectValues(wrapper, 'gemini-aspect-ratio-select')).toEqual(geminiRatios)
    expect(wrapper.find('[data-testid="gemini-image-size-select"]').exists()).toBe(false)
    const remapped = await submitTest(wrapper)
    expect(remapped.gemini_aspect_ratio).toBe('1:1')
    expect(remapped).not.toHaveProperty('gemini_image_size')
    wrapper.unmount()
  })

  it('Gemini 模型切换保留合法参数并回退不支持的参数，同时保留提示词与附件', async () => {
    mockImageReader()
    getAvailableModels.mockResolvedValue([
      geminiImageModel('gemini-3.1-flash-image', ['512', '1K', '2K', '4K'], [...geminiRatios, '1:4', '4:1', '1:8', '8:1']),
      geminiImageModel('gemini-3-pro-image', ['1K', '2K', '4K']),
      geminiImageModel('gemini-2.5-flash-image'),
      { id: 'gemini-2.0-flash', display_name: 'Text' },
      geminiImageModel('gemini-3.1-flash-lite-image', [], [])
    ])
    const wrapper = mountModal()
    await wrapper.setProps({ show: true })
    await flushPromises()
    const prompt = '  keep this prompt\nsecond line  '
    await wrapper.get('textarea').setValue(prompt)
    await uploadImage(wrapper)
    await wrapper.get('[data-testid="gemini-aspect-ratio-select"]').setValue('16:9')
    await wrapper.get('[data-testid="gemini-image-size-select"]').setValue('2K')
    await wrapper.get('select').setValue('gemini-3-pro-image')
    expect(await submitTest(wrapper)).toMatchObject({ gemini_aspect_ratio: '16:9', gemini_image_size: '2K', prompt: prompt.trim(), image_data_url: imageDataURL })
    await wrapper.get('select').setValue('gemini-3.1-flash-image')
    await wrapper.get('[data-testid="gemini-aspect-ratio-select"]').setValue('1:4')
    await wrapper.get('[data-testid="gemini-image-size-select"]').setValue('512')
    await wrapper.get('select').setValue('gemini-3-pro-image')
    const reset = await submitTest(wrapper)
    expect(reset.gemini_aspect_ratio).toBe('1:1')
    expect(reset).not.toHaveProperty('gemini_image_size')
    await wrapper.get('[data-testid="gemini-aspect-ratio-select"]').setValue('16:9')
    await wrapper.get('[data-testid="gemini-image-size-select"]').setValue('4K')
    await wrapper.get('select').setValue('gemini-2.5-flash-image')
    expect(wrapper.find('[data-testid="gemini-image-size-select"]').exists()).toBe(false)
    const flash = await submitTest(wrapper)
    expect(flash.gemini_aspect_ratio).toBe('16:9')
    expect(flash).not.toHaveProperty('gemini_image_size')
    for (const model of ['gemini-2.0-flash', 'gemini-3.1-flash-lite-image']) {
      await wrapper.get('select').setValue(model)
      expect(wrapper.find('[data-testid="gemini-image-parameters"]').exists()).toBe(false)
      const request = await submitTest(wrapper)
      expect(request).not.toHaveProperty('gemini_aspect_ratio')
      expect(request).not.toHaveProperty('gemini_image_size')
      expect(request.image_data_url).toBe(imageDataURL)
    }
    await wrapper.get('select').setValue('gemini-3-pro-image')
    expect(wrapper.get('textarea').element).toHaveProperty('value', prompt)
    expect(await submitTest(wrapper)).toMatchObject({ gemini_aspect_ratio: '1:1', prompt: prompt.trim(), image_data_url: imageDataURL })
    wrapper.unmount()
  })

  it('切换到 OpenAI 生图时仅发送 OpenAI 参数', async () => {
    getAvailableModels.mockResolvedValueOnce([geminiImageModel('gemini-3-pro-image', ['1K', '2K', '4K'])]).mockResolvedValue([{ id: 'gpt-image-2', display_name: 'GPT' }])
    const wrapper = mountModal()
    await wrapper.setProps({ show: true })
    await flushPromises()
    await wrapper.get('[data-testid="gemini-aspect-ratio-select"]').setValue('16:9')
    await wrapper.get('[data-testid="gemini-image-size-select"]').setValue('2K')
    await wrapper.setProps({ account: { id: 2, platform: 'openai', type: 'apikey' } as any })
    await flushPromises()
    expect(wrapper.find('[data-testid="gemini-image-parameters"]').exists()).toBe(false)
    const request = await submitTest(wrapper)
    expect(request).toMatchObject({ image_size: 'auto', quality: 'auto', output_format: 'png' })
    expect(request).not.toHaveProperty('gemini_aspect_ratio')
    expect(request).not.toHaveProperty('gemini_image_size')
    wrapper.unmount()
  })

  it.each(['gemini', 'antigravity'].flatMap(platform => ['account', 'reopen', 'close', 'platform'].map(action => ({ platform, action }))))('$platform 在 $action 时保留提示词与附件并初始化 Gemini 参数', async ({ platform, action }) => {
    getAvailableModels.mockResolvedValue([geminiImageModel('gemini-3-pro-image', ['1K', '2K', '4K'])])
    const account = { id: 1, platform, type: 'apikey', credentials: { model_mapping: { 'gemini-3-pro-image': 'gemini-3-pro-image' } } }
    const wrapper = mountModal(account)
    await wrapper.setProps({ show: true })
    await flushPromises()
    const prompt = '  keep this draft\nsecond line  '
    await wrapper.get('textarea').setValue(prompt)
    await uploadMixedAttachments(wrapper)
    const names = attachmentNames(wrapper)
    await wrapper.get('[data-testid="gemini-aspect-ratio-select"]').setValue('16:9')
    await wrapper.get('[data-testid="gemini-image-size-select"]').setValue('2K')
    const first = await submitTest(wrapper)
    expect(first).toMatchObject({ gemini_aspect_ratio: '16:9', gemini_image_size: '2K', prompt: prompt.trim() })
    expect(attachmentNames(wrapper)).toEqual(names)
    expect(wrapper.get('textarea').element).toHaveProperty('value', prompt)
    if (action === 'account' || action === 'platform') {
      const nextPlatform = action === 'platform' ? platform === 'gemini' ? 'antigravity' : 'gemini' : platform
      await wrapper.setProps({ account: { ...account, id: 2, platform: nextPlatform } as any })
    } else if (action === 'close') {
      wrapper.findComponent(BaseDialog).vm.$emit('close')
      await wrapper.setProps({ show: false, account: null })
      await wrapper.setProps({ show: true, account: { ...account } as any })
    } else {
      await wrapper.setProps({ show: false })
      await wrapper.setProps({ show: true })
    }
    await flushPromises()
    expect(wrapper.get('textarea').element).toHaveProperty('value', prompt)
    expect(attachmentNames(wrapper)).toEqual(names)
    const request = await submitTest(wrapper)
    expect(request).toMatchObject({ gemini_aspect_ratio: '1:1', prompt: prompt.trim(), image_data_urls: first.image_data_urls, text_files: first.text_files })
    expect(request).not.toHaveProperty('gemini_image_size')
    expect(wrapper.get('textarea').element).toHaveProperty('value', prompt)
    expect(attachmentNames(wrapper)).toEqual(names)
    wrapper.unmount()
  })

  it.each(['gemini', 'antigravity'])('%s 与 OpenAI 之间切换仍隔离平台草稿', async platform => {
    const geminiModel = geminiImageModel('gemini-3-pro-image', ['1K', '2K', '4K'])
    getAvailableModels.mockResolvedValueOnce([geminiModel]).mockResolvedValueOnce([{ id: 'gpt-image-2', display_name: 'GPT' }]).mockResolvedValue([geminiModel])
    mockImageReader()
    const account = { id: 1, platform, type: 'apikey' }
    const wrapper = mountModal(account)
    await wrapper.setProps({ show: true })
    await flushPromises()
    await wrapper.get('textarea').setValue('Gemini draft')
    await uploadImage(wrapper)
    await wrapper.setProps({ account: { id: 2, platform: 'openai', type: 'apikey' } as any })
    await flushPromises()
    expect(wrapper.get('textarea').element).not.toHaveProperty('value', 'Gemini draft')
    expect(attachmentNames(wrapper)).toEqual([])
    await wrapper.get('textarea').setValue('OpenAI draft')
    await uploadImage(wrapper)
    await wrapper.setProps({ account: { ...account } as any })
    await flushPromises()
    expect(wrapper.get('textarea').element).not.toHaveProperty('value', 'OpenAI draft')
    expect(attachmentNames(wrapper)).toEqual([])
    expect(await submitTest(wrapper)).not.toHaveProperty('image_data_url')
    wrapper.unmount()
  })

  it('Gemini 参数使用带可访问标签的共享 Select，开始测试保留选择并在测试中禁用', async () => {
    getAvailableModels.mockResolvedValue([geminiImageModel('gemini-3-pro-image', ['1K', '2K', '4K'])])
    const wrapper = mountModal(undefined, true)
    await wrapper.setProps({ show: true })
    await flushPromises()
    const parameter = (id: string) => wrapper.findAllComponents(Select).find(select => select.attributes('data-testid') === id)!
    const ratio = parameter('gemini-aspect-ratio-select')
    const size = parameter('gemini-image-size-select')
    expect(ratio.get('button').attributes('aria-label')).toBe('admin.accounts.geminiImageAspectRatio')
    expect(size.get('button').attributes('aria-label')).toBe('admin.accounts.geminiImageResolution')
    expect(wrapper.get('label[for="account-test-gemini-aspect-ratio"]').exists()).toBe(true)
    expect(wrapper.get('label[for="account-test-gemini-image-size"]').exists()).toBe(true)
    ratio.vm.$emit('update:modelValue', '16:9')
    size.vm.$emit('update:modelValue', '2K')
    await flushPromises()
    let finish!: (response: Response) => void
    vi.mocked(fetch).mockImplementationOnce(() => new Promise(resolve => { finish = resolve }))
    expect(await submitTest(wrapper)).toMatchObject({ gemini_aspect_ratio: '16:9', gemini_image_size: '2K' })
    for (const select of [ratio, size]) {
      expect(select.props('disabled')).toBe(true)
      expect(select.get('button').attributes('disabled')).toBeDefined()
    }
    expect(ratio.props('modelValue')).toBe('16:9')
    expect(size.props('modelValue')).toBe('2K')
    finish(createStreamResponse(['data: {"type":"test_complete","success":true}\n']))
    await flushPromises()
    expect(ratio.props('disabled')).toBe(false)
    expect(size.props('disabled')).toBe(false)
    expect(await submitTest(wrapper)).toMatchObject({ gemini_aspect_ratio: '16:9', gemini_image_size: '2K' })
    wrapper.unmount()
  })

  it.each([
    { id: 'gemini-aspect-ratio-select', value: 'invalid-ratio' },
    { id: 'gemini-image-size-select', value: '512' }
  ])('Gemini $id 非法值阻止提交且不影响文本测试', async ({ id, value }) => {
    getAvailableModels.mockResolvedValue([geminiImageModel('gemini-3-pro-image', ['1K', '2K', '4K']), { id: 'gemini-2.0-flash', display_name: 'Text' }])
    const wrapper = mountModal()
    await wrapper.setProps({ show: true })
    await flushPromises()
    await wrapper.get('select').setValue('gemini-3-pro-image')
    wrapper.findAllComponents(Select).find(select => select.attributes('data-testid') === id)!.vm.$emit('update:modelValue', value)
    await flushPromises()
    expect(wrapper.get('#account-test-gemini-parameters-error').text()).toBe('admin.accounts.geminiImageParametersInvalid')
    const button = wrapper.findAll('button').find(item => item.text().includes('admin.accounts.startTest'))!
    expect(button.attributes('disabled')).toBeDefined()
    await button.trigger('click')
    expect(fetch).not.toHaveBeenCalled()
    await wrapper.get('select').setValue('gemini-2.0-flash')
    const request = await submitTest(wrapper)
    expect(request).not.toHaveProperty('gemini_aspect_ratio')
    expect(request).not.toHaveProperty('gemini_image_size')
    wrapper.unmount()
  })

  it.each([
    { platform: 'openai', type: 'apikey', model: 'gpt-5' },
    { platform: 'gemini', type: 'apikey', model: 'gemini-2.0-flash' },
    { platform: 'grok', type: 'oauth', model: 'grok' },
    { platform: 'gemini', type: 'apikey', model: 'gemini-2.5-flash-image', image: true },
    { platform: 'antigravity', type: 'oauth', model: 'art-alias', mapping: { 'art-*': 'gemini-3.1-flash-image' }, image: true }
  ])('$platform $model 保留空文件和纯空白文件，并独立提交原始正文', async ({ platform, type, model, mapping, image }) => {
    getAvailableModels.mockResolvedValue([{ id: model, display_name: model }])
    vi.spyOn(FileReader.prototype, 'readAsDataURL').mockImplementation(function (this: FileReader, file: Blob) {
      Object.defineProperty(this, 'result', { value: `data:text/plain;base64,${(file as File).name === 'empty.txt' ? '' : btoa(' \n\t  ')}`, configurable: true })
      this.onload?.(new ProgressEvent('load') as ProgressEvent<FileReader>)
    })
    const wrapper = mountModal({ id: 1, platform, type, credentials: { model_mapping: mapping } })
    await wrapper.setProps({ show: true })
    await flushPromises()
    const prompt = image ? '画一张贴纸' : ''
    if (image) {
      const textarea = wrapper.get('textarea')
      expect(textarea.attributes('label')).toBe('admin.accounts.imagePromptLabel')
      await textarea.setValue(prompt)
    }
    const input = wrapper.get('input[type="file"]')
    Object.defineProperty(input.element, 'files', { configurable: true, value: [
      new File([''], 'empty.txt', { type: 'text/plain' }),
      new File([' \n\t  '], 'whitespace.txt', { type: 'text/plain' })
    ] })
    await input.trigger('change')
    await flushPromises()
    expect(wrapper.findAll('[data-testid="text-attachment-filename"]').map(item => item.text())).toEqual(['empty.txt', 'whitespace.txt'])
    expect(fetch).not.toHaveBeenCalled()
    expect(await submitTest(wrapper)).toMatchObject({ model_id: model, prompt, text_files: [
      { filename: 'empty.txt', file_data: 'data:text/plain;base64,' },
      { filename: 'whitespace.txt', file_data: `data:text/plain;base64,${btoa(' \n\t  ')}` }
    ] })
    wrapper.unmount()
  })

  it.each(['image', 'image_responses', 'grok-image', 'grok-video'])('%s 媒体模式继续过滤空文本附件', async mode => {
    const platform = mode.startsWith('grok') ? 'grok' : 'openai'
    const model = platform === 'grok' ? mode === 'grok-video' ? 'grok-imagine-video' : 'grok-imagine' : 'gpt-image-2'
    getAvailableModels.mockResolvedValue([{ id: model, display_name: model }])
    vi.spyOn(FileReader.prototype, 'readAsDataURL').mockImplementation(function (this: FileReader) {
      Object.defineProperty(this, 'result', { value: `data:text/plain;base64,${btoa(' \n')}`, configurable: true })
      this.onload?.(new ProgressEvent('load') as ProgressEvent<FileReader>)
    })
    const wrapper = mountModal({ id: 1, platform, type: platform === 'grok' ? 'oauth' : 'apikey' })
    await wrapper.setProps({ show: true })
    await flushPromises()
    if (platform === 'grok') await wrapper.get('select').setValue(mode === 'grok-video' ? 'video' : 'image')
    if (platform === 'openai') await wrapper.get('[data-testid="openai-image-api-mode"] select').setValue(mode)
    const input = wrapper.get('input[type="file"]')
    Object.defineProperty(input.element, 'files', { configurable: true, value: [new File([' \n'], 'blank.txt', { type: 'text/plain' })] })
    await input.trigger('change')
    await flushPromises()
    expect(attachmentNames(wrapper)).toEqual([])
    expect(await submitTest(wrapper)).not.toHaveProperty('text_files')
    wrapper.unmount()
  })

  it.each(['text', 'image', 'video'])('Grok %s 沿用单图限制，并同时保留 UTF-8 文本附件', async mode => {
    mockImageReader()
    getAvailableModels.mockResolvedValue(['grok', 'grok-imagine', 'grok-imagine-video'].map(id => ({ id, display_name: id })))
    const wrapper = mountModal({ id: 1, platform: 'grok', type: 'oauth' })
    await wrapper.setProps({ show: true })
    await flushPromises()
    await wrapper.get('select').setValue(mode)
    const prompt = '  Grok\nmessage  '
    await wrapper.get('textarea').setValue(prompt)
    await uploadImage(wrapper)
    await uploadImage(wrapper, new File(['ABC'], 'notes.txt', { type: 'text/plain' }))
    await uploadImage(wrapper, new File(['DEF'], 'second.png', { type: 'image/png' }))
    expect(attachmentNames(wrapper)).toEqual(['reference.png', 'notes.txt'])
    expect(wrapper.text()).toContain('admin.accounts.attachments.singleImage')
    expect(wrapper.get('[data-testid="text-attachment-filename"]').text()).toBe('notes.txt')
    expect(await submitTest(wrapper)).toMatchObject({
      mode, prompt: mode === 'text' ? prompt : prompt.trim(), image_data_url: imageDataURL,
      text_files: [{ filename: 'notes.txt', file_data: 'data:text/plain;base64,QUJD' }]
    })
    wrapper.unmount()
  })

  it.each([
    ['image', 'Generate a cute orange cat astronaut sticker on a clean pastel background.', true],
    ['video', 'admin.accounts.videoPromptDefault', true],
    ['search', 'admin.accounts.grok.searchQueryDefault', false],
    ['tts', 'admin.accounts.grok.ttsTextDefault', false],
    ['stt', '', false],
    ['realtime', '', false]
  ] as const)('Grok %s 保留模式默认输入，附件按当前能力发送并在切回文本时恢复', async (mode, defaultPrompt, acceptsAttachments) => {
    mockImageReader()
    getAvailableModels.mockResolvedValue(['grok', 'grok-imagine', 'grok-imagine-video'].map(id => ({ id, display_name: id })))
    const wrapper = mountModal({ id: 1, platform: 'grok', type: 'oauth' })
    await wrapper.setProps({ show: true })
    await flushPromises()
    await uploadImage(wrapper)
    await uploadImage(wrapper, new File(['ABC'], 'notes.txt', { type: 'text/plain' }))
    await wrapper.get('select').setValue(mode)
    expect(wrapper.find('input[type="file"][accept^="image/"]').exists()).toBe(acceptsAttachments)
    expect(wrapper.find('input[type="file"][accept^="audio/"]').exists()).toBe(mode === 'stt')
    const request = await submitTest(wrapper)
    expect(request).toMatchObject({ mode, prompt: defaultPrompt })
    if (acceptsAttachments) expect(request).toHaveProperty('image_data_url', imageDataURL)
    else {
      expect(request.model_id).toBe('')
      for (const field of ['image_data_url', 'image_data_urls', 'text_files']) expect(request).not.toHaveProperty(field)
    }
    await wrapper.get('select').setValue('text')
    expect((wrapper.get('textarea').element as HTMLTextAreaElement).value).toBe('')
    expect(attachmentNames(wrapper)).toEqual(['reference.png', 'notes.txt'])
    expect(await submitTest(wrapper)).toMatchObject({ mode: 'text', prompt: '', image_data_url: imageDataURL, text_files: [{ filename: 'notes.txt', file_data: 'data:text/plain;base64,QUJD' }] })
    wrapper.unmount()
  })

  it.each(['clear', 'account', 'close', 'reopen', 'unmount'])('普通文本 %s 隔离迟到的文件读取，并按会话规则清理消息', async action => {
    const readers: FileReader[] = []
    vi.spyOn(FileReader.prototype, 'readAsDataURL').mockImplementation(function (this: FileReader) { readers.push(this) })
    getAvailableModels.mockResolvedValue([{ id: 'gpt-5', display_name: 'GPT' }])
    const account = { id: 1, platform: 'openai', type: 'apikey' }
    const wrapper = mountModal(account)
    await wrapper.setProps({ show: true })
    await flushPromises()
    const prompt = '  private message\nsecond line  '
    await wrapper.get('textarea').setValue(prompt)
    const input = wrapper.get('input[type="file"]')
    Object.defineProperty(input.element, 'files', { configurable: true, value: [new File(['private'], 'private.txt', { type: 'text/plain' })] })
    await input.trigger('change')
    await flushPromises()
    const button = wrapper.findAll('button').find(item => item.text().includes('admin.accounts.startTest'))!
    expect(button.attributes('disabled')).toBeDefined()
    await button.trigger('click')
    expect(fetch).not.toHaveBeenCalled()
    if (action === 'clear') await wrapper.get('[data-testid="clear-image-upload"]').trigger('click')
    if (action === 'account') await wrapper.setProps({ account: { ...account, id: 2 } as any })
    if (action === 'close') wrapper.findComponent(BaseDialog).vm.$emit('close')
    if (action === 'reopen') {
      await wrapper.setProps({ show: false })
      await wrapper.setProps({ show: true })
    }
    if (action === 'unmount') wrapper.unmount()
    Object.defineProperty(readers[0], 'result', { value: 'data:text/plain;base64,cHJpdmF0ZQ==' })
    readers[0].onload?.(new ProgressEvent('load') as ProgressEvent<FileReader>)
    await flushPromises()
    if (action === 'unmount') return
    expect(attachmentNames(wrapper)).toEqual([])
    expect((wrapper.get('textarea').element as HTMLTextAreaElement).value).toBe(action === 'clear' ? prompt : '')
    const request = await submitTest(wrapper)
    expect(request.prompt).toBe(action === 'clear' ? prompt : '')
    expect(request).not.toHaveProperty('text_files')
    wrapper.unmount()
  })

  it('TypeSafe 保留原生测试语义，不显示或发送普通消息和附件', async () => {
    getAvailableModels.mockResolvedValue([{ id: 'jev-latest', display_name: 'Jev' }])
    const wrapper = mountModal({ id: 1, platform: 'typesafe', type: 'apikey' })
    await wrapper.setProps({ show: true })
    await flushPromises()
    expect(wrapper.find('textarea').exists()).toBe(false)
    expect(wrapper.find('input[type="file"]').exists()).toBe(false)
    // Even stale ordinary drafts must not enter the native state parameter.
    ;(wrapper.vm as any).testPrompt = 'ordinary message'
    ;(wrapper.vm as any).attachments = [{ filename: 'private.txt', kind: 'text', size: 1, dataURL: 'data:text/plain;base64,QQ==' }]
    expect(await submitTest(wrapper)).toEqual({ model_id: 'jev-latest', prompt: '' })
    wrapper.unmount()
  })

  it.each(['image', 'image_responses'])('%s 拖动混合附件后按显示顺序提交完整图片与文本，并保留已有结果', async mode => {
    getAvailableModels.mockResolvedValue([{ id: 'gpt-image-2', display_name: 'gpt-image-2' }])
    const wrapper = mountModal({ id: 1, platform: 'openai', type: 'apikey' })
    await wrapper.setProps({ show: true })
    await flushPromises()
    await wrapper.get('[data-testid="openai-image-api-mode"] select').setValue(mode)
    await uploadMixedAttachments(wrapper)
    const draggable = wrapper.getComponent(VueDraggable)
    expect(draggable.props('filter')).toBe('.attachment-remove')
    expect(draggable.props('preventOnFilter')).toBe(false)
    vi.mocked(fetch).mockImplementation(() => createStreamResponse([
      'data: {"type":"reference_collage","image_url":"data:image/png;base64,Q09MTEFHRQ=="}\n',
      'data: {"type":"image","image_url":"data:image/png;base64,QUJD"}\n',
      'data: {"type":"test_complete","success":true}\n'
    ]))
    await submitTest(wrapper)
    const collageSource = wrapper.get('[data-testid="reference-collage"] img').attributes('src')
    // VueDraggable emits the ordered objects; payload projection must keep their contents and kinds.
    draggable.vm.$emit('update:modelValue', [...draggable.props('modelValue')!].reverse())
    await flushPromises()
    expect(attachmentNames(wrapper)).toEqual(['instructions.md', 'second.png', 'notes.txt', 'first.png'])
    expect(wrapper.get('[data-testid="reference-collage"] img').attributes('src')).toBe(collageSource)
    expect(wrapper.get('[data-testid="generated-images"] img').attributes('src')).toBe(imageDataURL)
    expect(wrapper.findAll('[data-testid="text-attachment-filename"]').map(item => item.text())).toEqual(['instructions.md', 'notes.txt'])
    for (const item of wrapper.findAll('[data-testid="test-attachment"]')) {
      expect(item.attributes('aria-label')).toContain(item.attributes('title'))
    }
    const request = await submitTest(wrapper)
    expect(request).toMatchObject({
      mode,
      image_data_urls: ['second.png', 'first.png'].map(name => `data:image/png;base64,${btoa(name)}`),
      text_files: [
        { filename: 'instructions.md', file_data: `data:text/markdown;base64,${btoa('instructions.md')}` },
        { filename: 'notes.txt', file_data: `data:text/plain;base64,${btoa('notes.txt')}` }
      ]
    })
    expect(request).not.toHaveProperty('image_data_url')
    wrapper.unmount()
  })

  it('键盘可排序附件，右上角按钮准确移除重排后的文件并阻止冒泡', async () => {
    const wrapper = mountModal()
    await wrapper.setProps({ show: true })
    await flushPromises()
    await uploadMixedAttachments(wrapper)
    const first = wrapper.get('[data-testid="test-attachment"]')
    expect(first.attributes('aria-keyshortcuts')).toBe('Alt+ArrowLeft Alt+ArrowRight')
    await first.trigger('keydown', { key: 'ArrowLeft', altKey: true })
    expect(attachmentNames(wrapper)[0]).toBe('first.png')
    await first.trigger('keydown', { key: 'ArrowRight', altKey: true })
    expect(attachmentNames(wrapper)).toEqual(['notes.txt', 'first.png', 'second.png', 'instructions.md'])
    const remove = wrapper.get('[data-testid="remove-attachment"]')
    expect(remove.text()).toBe('')
    expect(remove.attributes('aria-label')).toContain('notes.txt')
    expect(remove.classes()).toContain('[@media(hover:hover)]:group-focus-within:opacity-100')
    expect(remove.classes()).toContain('opacity-100')
    const bubble = vi.fn()
    const list = wrapper.get('[data-testid="test-attachments"]').element
    for (const name of ['click', 'pointerdown', 'mousedown', 'touchstart']) list.addEventListener(name, bubble)
    await remove.trigger('pointerdown')
    await remove.trigger('mousedown')
    await remove.trigger('touchstart')
    await remove.trigger('click')
    expect(bubble).not.toHaveBeenCalled()
    expect(attachmentNames(wrapper)).toEqual(['first.png', 'second.png', 'instructions.md'])
    expect(await submitTest(wrapper)).toMatchObject({ text_files: [{ filename: 'instructions.md', file_data: `data:text/markdown;base64,${btoa('instructions.md')}` }] })
    wrapper.unmount()
  })

  it('SSE 连接期间禁用附件排序、移除与追加，并在完成后恢复', async () => {
    const wrapper = mountModal()
    await wrapper.setProps({ show: true })
    await flushPromises()
    await uploadMixedAttachments(wrapper)
    let finish!: (value: { done: boolean; value?: Uint8Array }) => void
    vi.mocked(fetch).mockResolvedValue({ ok: true, body: { getReader: () => ({ read: () => new Promise(resolve => { finish = resolve }) }) } } as Response)
    const request = await submitTest(wrapper)
    const names = attachmentNames(wrapper)
    const draggable = wrapper.getComponent(VueDraggable)
    expect(draggable.props('disabled')).toBe(true)
    expect(wrapper.get('[data-testid="remove-attachment"]').attributes('disabled')).toBeDefined()
    expect(wrapper.get('[data-testid="test-attachment"]').attributes('tabindex')).toBe('-1')
    draggable.vm.$emit('update:modelValue', [...draggable.props('modelValue')!].reverse())
    await wrapper.get('[data-testid="test-attachment"]').trigger('keydown', { key: 'ArrowRight', altKey: true })
    await wrapper.get('[data-testid="remove-attachment"]').trigger('click')
    await uploadImage(wrapper)
    expect(attachmentNames(wrapper)).toEqual(names)
    expect(request.image_data_urls).toEqual(['first.png', 'second.png'].map(name => `data:image/png;base64,${btoa(name)}`))
    finish({ done: true })
    await flushPromises()
    expect(draggable.props('disabled')).toBe(false)
    expect(wrapper.get('[data-testid="remove-attachment"]').attributes('disabled')).toBeUndefined()
    wrapper.unmount()
  })

  it.each([
    ['openai', 'firefly', 'imagen-4', 'imagen-3'],
    ['openai', 'apikey', 'gpt-image-2', 'gpt-image-1'],
    ['gemini', 'apikey', 'gemini-3.1-flash-image', 'gemini-2.5-flash-image']
  ])('%s %s 换模型保留草稿但清除旧测试输出', async (platform, type, first, second) => {
    mockImageReader()
    getAvailableModels.mockResolvedValue([first, second].map(id => ({ id, display_name: id })))
    const wrapper = mountModal({ id: 1, platform, type })
    await wrapper.setProps({ show: true })
    await flushPromises()
    await wrapper.get('textarea').setValue('my edited prompt')
    await uploadImage(wrapper)
    vi.mocked(fetch).mockResolvedValueOnce(createStreamResponse([
      'data: {"type":"content","text":"previous model output"}\n',
      'data: {"type":"image","image_url":"data:image/png;base64,T0xE"}\n',
      'data: {"type":"test_complete","success":true}\n'
    ]))
    await submitTest(wrapper)
    expect(wrapper.text()).toContain('previous model output')
    await wrapper.get('select').setValue(second)
    expect((wrapper.get('textarea').element as HTMLTextAreaElement).value).toBe('my edited prompt')
    expect(wrapper.text()).not.toContain('previous model output')
    expect(wrapper.find('img[src="data:image/png;base64,T0xE"]').exists()).toBe(false)
    expect(wrapper.get('img[alt="admin.accounts.grok.uploadPreviewAlt"]').attributes('src')).toBe(imageDataURL)
    expect(await submitTest(wrapper)).toMatchObject({ model_id: second, prompt: 'my edited prompt', image_data_url: imageDataURL })
    wrapper.unmount()
  })

  it.each(['openai', 'gemini'])('%s 文本和生图模型共用消息与附件草稿，并按当前模式发送', async (platform) => {
    mockImageReader()
    const image = platform === 'openai' ? 'gpt-image-2' : 'gemini-3.1-flash-image'
    const text = platform === 'openai' ? 'gpt-5' : 'gemini-2.0-flash'
    getAvailableModels.mockResolvedValue([image, text].map(id => ({ id, display_name: id })))
    const wrapper = mountModal({ id: 1, platform, type: 'oauth' })
    await wrapper.setProps({ show: true })
    await flushPromises()
    await wrapper.get('textarea').setValue('keep my draft')
    await uploadImage(wrapper)
    await wrapper.get('select').setValue(text)
    expect((wrapper.get('textarea').element as HTMLTextAreaElement).value).toBe('keep my draft')
    expect(wrapper.find('input[type="file"]').exists()).toBe(true)
    expect(await submitTest(wrapper)).toMatchObject({ model_id: text, prompt: 'keep my draft', image_data_url: imageDataURL })
    if (platform === 'openai') {
      await wrapper.findAll('select')[1].setValue('compact')
      expect(wrapper.find('textarea').exists()).toBe(false)
      expect(wrapper.find('input[type="file"]').exists()).toBe(false)
      const compactBody = await submitTest(wrapper)
      expect(compactBody).toMatchObject({ model_id: text, mode: 'compact', prompt: '' })
      expect(compactBody).not.toHaveProperty('image_data_url')
    }
    await wrapper.get('select').setValue(image)
    expect((wrapper.get('textarea').element as HTMLTextAreaElement).value).toBe('keep my draft')
    expect(await submitTest(wrapper)).toMatchObject({ prompt: 'keep my draft', image_data_url: imageDataURL })
    wrapper.unmount()
  })

  it('窄屏真实下拉保持分辨率在前、比例在后，点击选择回填输入', async () => {
    const width = window.innerWidth
    window.innerWidth = 375
    getAvailableModels.mockResolvedValue([{ id: 'gpt-image-2', display_name: 'gpt-image-2' }])
    const wrapper = mountModal({ id: 1, platform: 'openai', type: 'apikey' }, true)
    try {
      await wrapper.setProps({ show: true })
      await flushPromises()
      const input = wrapper.get('#account-test-image-size')
      expect(input.element.tagName).toBe('INPUT')
      expect(input.attributes('aria-describedby')).toBe('account-test-image-size-hint')
      const body = new DOMWrapper(document.body)
      for (const [control, option] of [['tier', 'admin.accounts.imageSizeTier2K'], ['ratio', '1:1']]) {
        await wrapper.get(`#account-test-image-size-${control}`).trigger('click')
        await flushPromises()
        const dropdown = body.get('[role="listbox"]:not(.select-dropdown-leave-active)')
        expect(dropdown.find('.select-search-input').exists()).toBe(false)
        expect(dropdown.findAll('[role="option"]')[0].text()).toBe('auto')
        await dropdown.findAll('[role="option"]').find(item => item.text() === option)!.trigger('click')
      }
      expect((input.element as HTMLInputElement).value).toBe('2048x2048')
      expect(await submitTest(wrapper)).toMatchObject({ image_size: '2048x2048', image_upscale: false })
      await input.setValue('1536x1024')
      expect(await submitTest(wrapper)).toMatchObject({ image_size: '1536x1024' })
    } finally {
      wrapper.unmount()
      window.innerWidth = width
    }
  })

  it.each(['image', 'image_responses'])('%s 可编辑尺寸和自动辅助选项保持独立，并向管理接口提交当前输入', async (mode) => {
    getAvailableModels.mockResolvedValue([{ id: 'gpt-image-2', display_name: 'gpt-image-2' }])
    const wrapper = mountModal({ id: 1, platform: 'openai', type: 'apikey' })
    await wrapper.setProps({ show: true })
    await flushPromises()
    await wrapper.get('[data-testid="openai-image-api-mode"] select').setValue(mode)
    expect(await submitTest(wrapper)).toMatchObject({ mode, image_size: 'auto', image_upscale: false })
    await wrapper.get('[data-testid="image-upscale-switch"]').trigger('click')
    for (const target of ['image-size', 'image-upscale-size']) {
      expect((wrapper.get(`[data-testid="${target}-input"]`).element as HTMLInputElement).value).toBe('auto')
      expect((wrapper.get(`[data-testid="${target}-tier-select"]`).element as HTMLSelectElement).value).toBe('auto')
      expect((wrapper.get(`[data-testid="${target}-ratio-select"]`).element as HTMLSelectElement).value).toBe('auto')
      const controls = wrapper.get(`[data-testid="${target}-input"]`).element.parentElement!
      expect(controls.querySelectorAll('select')[0]?.dataset.testid).toBe(`${target}-tier-select`)
      await wrapper.get(`[data-testid="${target}-ratio-select"]`).setValue('16:9')
      expect((wrapper.get(`[data-testid="${target}-input"]`).element as HTMLInputElement).value).toBe('auto')
      await wrapper.get(`[data-testid="${target}-ratio-select"]`).setValue('auto')
    }
    for (const tier of ['1K', '2K', '4K']) {
      await wrapper.get('[data-testid="image-size-tier-select"]').setValue(tier)
      await wrapper.get('[data-testid="image-upscale-size-tier-select"]').setValue(tier)
      expect(await submitTest(wrapper)).toMatchObject({ mode, image_size: tier.toLowerCase(), image_upscale_size: tier.toLowerCase() })
    }
    await wrapper.get('[data-testid="image-size-input"]').setValue('1536x1024')
    await flushPromises()
    expect((wrapper.get('[data-testid="image-size-tier-select"]').element as HTMLSelectElement).value).toBe('auto')
    expect(await submitTest(wrapper)).toMatchObject({ image_size: '1536x1024', image_upscale_size: '4k' })
    await wrapper.get('[data-testid="image-upscale-size-input"]').setValue('2048x2048')
    expect((wrapper.get('[data-testid="image-upscale-size-tier-select"]').element as HTMLSelectElement).value).toBe('2K')
    expect((wrapper.get('[data-testid="image-upscale-size-ratio-select"]').element as HTMLSelectElement).value).toBe('1:1')
    await wrapper.get('[data-testid="image-upscale-switch"]').trigger('click')
    await wrapper.get('[data-testid="image-size-tier-select"]').setValue('2K')
    expect(await submitTest(wrapper)).toMatchObject({ image_size: '2k', image_upscale: false })
    expect(await submitTest(wrapper)).not.toHaveProperty('image_upscale_size')
    await wrapper.get('[data-testid="image-upscale-switch"]').trigger('click')
    for (const target of ['image-size', 'image-upscale-size']) {
      await wrapper.get(`[data-testid="${target}-tier-select"]`).setValue('auto')
      await wrapper.get(`[data-testid="${target}-ratio-select"]`).setValue('16:9')
      expect((wrapper.get(`[data-testid="${target}-input"]`).element as HTMLInputElement).value).toBe('auto')
    }
    await wrapper.setProps({ show: false })
    await wrapper.setProps({ show: true })
    await flushPromises()
    await wrapper.get('[data-testid="image-upscale-switch"]').trigger('click')
    for (const target of ['image-size', 'image-upscale-size']) {
      for (const control of ['input', 'tier-select', 'ratio-select']) {
        expect((wrapper.get(`[data-testid="${target}-${control}"]`).element as HTMLInputElement).value).toBe('auto')
      }
    }
    expect(await submitTest(wrapper)).toMatchObject({ image_size: 'auto', image_upscale_size: 'auto' })
    wrapper.unmount()
  })

  it.each(['image', 'image_responses'])('%s 按精确比例档位表提交两处独立尺寸并重置', async (mode) => {
    const ratios = ['1:1', '2:3', '3:2', '3:4', '4:3', '4:5', '5:4', '9:16', '16:9', '21:9']
    const expected = {
      '1K': ['1280x1280', '848x1280', '1280x848', '960x1280', '1280x960', '1024x1280', '1280x1024', '720x1280', '1280x720', '1280x544'],
      '2K': ['2048x2048', '1360x2048', '2048x1360', '1536x2048', '2048x1536', '1632x2048', '2048x1632', '1152x2048', '2048x1152', '2048x864'],
      '4K': ['2880x2880', '2336x3520', '3520x2336', '2480x3312', '3312x2480', '2560x3216', '3216x2560', '2160x3840', '3840x2160', '3840x1632']
    }
    getAvailableModels.mockResolvedValue([{ id: 'gpt-image-2', display_name: 'gpt-image-2' }])
    const wrapper = mountModal({ id: 1, platform: 'openai', type: 'apikey' })
    await wrapper.setProps({ show: true })
    await flushPromises()
    await wrapper.get('[data-testid="openai-image-api-mode"] select').setValue(mode)
    expect(await submitTest(wrapper)).toMatchObject({ mode, image_size: 'auto', image_upscale: false })
    await wrapper.get('[data-testid="image-upscale-switch"]').trigger('click')
    for (const target of ['image-size', 'image-upscale-size']) {
      expect((wrapper.get(`[data-testid="${target}-tier-select"]`).element as HTMLSelectElement).value).toBe('auto')
      expect((wrapper.get(`[data-testid="${target}-ratio-select"]`).element as HTMLSelectElement).value).toBe('auto')
      expect(wrapper.get(`[data-testid="${target}-ratio-select"]`).findAll('option').map(option => option.attributes('value'))).toEqual(['auto', ...ratios])
      expect(wrapper.get(`[data-testid="${target}-tier-select"]`).findAll('option').map(option => option.attributes('value'))).toEqual(['auto', '1K', '2K', '4K'])
    }
    for (const [tier, sizes] of Object.entries(expected)) {
      await wrapper.get('[data-testid="image-size-tier-select"]').setValue(tier)
      await wrapper.get('[data-testid="image-upscale-size-tier-select"]').setValue(tier)
      for (let index = 0; index < ratios.length; index++) {
        await wrapper.get('[data-testid="image-size-ratio-select"]').setValue(ratios[index])
        await wrapper.get('[data-testid="image-upscale-size-ratio-select"]').setValue(ratios[9 - index])
        expect((wrapper.get('[data-testid="image-size-input"]').element as HTMLInputElement).value).toBe(sizes[index])
        expect((wrapper.get('[data-testid="image-upscale-size-input"]').element as HTMLInputElement).value).toBe(sizes[9 - index])
        expect(await submitTest(wrapper)).toMatchObject({ mode, image_size: sizes[index], image_upscale_size: sizes[9 - index] })
      }
    }
    await wrapper.get('[data-testid="image-size-input"]').setValue('3000x2000')
    await wrapper.get('[data-testid="image-upscale-size-input"]').setValue('2000*3000')
    expect(await submitTest(wrapper)).toMatchObject({ image_size: '3000x2000', image_upscale_size: '2000x3000' })
    await wrapper.get('[data-testid="image-size-input"]').setValue('auto')
    expect(await submitTest(wrapper)).toMatchObject({ image_size: 'auto', image_upscale_size: '2000x3000' })
    await wrapper.get('[data-testid="image-upscale-size-input"]').setValue('auto')
    expect(await submitTest(wrapper)).toMatchObject({ image_size: 'auto', image_upscale_size: 'auto' })
    let resolveRequest!: (response: Response) => void
    vi.mocked(fetch).mockImplementationOnce(() => new Promise(resolve => { resolveRequest = resolve }))
    await submitTest(wrapper)
    for (const target of ['image-size', 'image-upscale-size']) {
      for (const control of ['input', 'ratio-select', 'tier-select']) {
        expect(wrapper.get(`[data-testid="${target}-${control}"]`).attributes('disabled')).toBeDefined()
      }
    }
    resolveRequest(createStreamResponse(['data: {"type":"test_complete","success":true}\n']))
    await flushPromises()
    await wrapper.setProps({ show: false })
    await wrapper.setProps({ show: true })
    await flushPromises()
    expect(await submitTest(wrapper)).toMatchObject({ image_size: 'auto', image_upscale: false })
    await wrapper.get('[data-testid="image-upscale-switch"]').trigger('click')
    expect(await submitTest(wrapper)).toMatchObject({ image_upscale_size: 'auto' })
    for (const target of ['image-size', 'image-upscale-size']) {
      expect((wrapper.get(`[data-testid="${target}-input"]`).element as HTMLInputElement).value).toBe('auto')
    }
    wrapper.unmount()
  })

  it.each(['image', 'image_responses'])('%s 原图传输编码默认值、压缩零、格式组合与重开重置', async (mode) => {
    getAvailableModels.mockResolvedValue([{ id: 'gpt-image-2', display_name: 'gpt-image-2' }])
    const wrapper = mountModal({ id: 1, platform: 'openai', type: 'apikey' })
    await wrapper.setProps({ show: true })
    await flushPromises()
    await wrapper.get('[data-testid="openai-image-api-mode"] select').setValue(mode)
    await wrapper.get('[data-testid="image-upscale-switch"]').trigger('click')
    expect(wrapper.find('[data-testid="image-upscale-encoding-fields"]').exists()).toBe(false)
    const sizeRow = wrapper.get('[data-testid="image-upscale-size-tier-select"]').element.parentElement!.parentElement!
    expect(sizeRow.classList.contains('sm:grid-cols-3')).toBe(true)
    expect(sizeRow.classList.contains('grid-cols-1')).toBe(true)
    expect(sizeRow.querySelector('[data-testid="image-upscale-size-ratio-select"]')).not.toBeNull()
    expect(sizeRow.querySelector('[data-testid="image-upscale-quality-select"]')).not.toBeNull()
    expect(sizeRow.querySelector('[data-testid="image-upscale-original-switch"]')).toBeNull()
    expect(await submitTest(wrapper)).toMatchObject({ image_upscale_original: false })
    expect(await submitTest(wrapper)).not.toHaveProperty('image_upscale_output_format')
    await wrapper.get('[data-testid="image-upscale-original-switch"]').trigger('click')
    const encodingRow = wrapper.get('[data-testid="image-upscale-encoding-row"]')
    expect(encodingRow.classes()).toEqual(expect.arrayContaining(['grid-cols-1', 'sm:grid-cols-3']))
    expect(encodingRow.find('[data-testid="image-upscale-output-format-select"]').exists()).toBe(true)
    expect(encodingRow.find('[data-testid="image-upscale-output-compression-input"]').exists()).toBe(true)
    expect(encodingRow.find('[data-testid="image-upscale-background-select"]').exists()).toBe(true)
    expect(encodingRow.find('p').exists()).toBe(false)
    expect(await submitTest(wrapper)).toMatchObject({ image_upscale_original: true, image_upscale_output_format: 'webp', image_upscale_output_compression: 90, image_upscale_background: 'auto' })
    const compression = () => wrapper.get('[data-testid="image-upscale-output-compression-input"]')
    await compression().setValue(0)
    expect(await submitTest(wrapper)).toMatchObject({ image_upscale_output_compression: 0 })
    await wrapper.get('[data-testid="image-upscale-output-format-select"]').setValue('png')
    expect(compression().attributes('disabled')).toBeDefined()
    expect(await submitTest(wrapper)).not.toHaveProperty('image_upscale_output_compression')
    await wrapper.get('[data-testid="image-upscale-background-select"]').setValue('transparent')
    await wrapper.get('[data-testid="image-upscale-output-format-select"]').setValue('jpeg')
    const retry = () => wrapper.findAll('button').find(button => button.text().includes('admin.accounts.retry'))!
    expect(retry().attributes('disabled')).toBeDefined()
    await wrapper.get('[data-testid="image-upscale-background-select"]').setValue('opaque')
    for (const invalid of [-1, 101, 0.5, '']) {
      await compression().setValue(invalid)
      expect(retry().attributes('disabled')).toBeDefined()
    }
    await compression().setValue(100)
    expect(await submitTest(wrapper)).toMatchObject({ image_upscale_output_format: 'jpeg', image_upscale_output_compression: 100, image_upscale_background: 'opaque' })
    await wrapper.get('[data-testid="image-upscale-original-switch"]').trigger('click')
    const compatible = await submitTest(wrapper)
    for (const field of ['output_format', 'output_compression', 'background']) expect(compatible).not.toHaveProperty(`image_upscale_${field}`)
    await wrapper.get('[data-testid="image-upscale-switch"]').trigger('click')
    expect(await submitTest(wrapper)).not.toHaveProperty('image_upscale_original')
    await wrapper.setProps({ show: false })
    await wrapper.setProps({ show: true })
    await flushPromises()
    await wrapper.get('[data-testid="image-upscale-switch"]').trigger('click')
    expect(wrapper.get('[data-testid="image-upscale-original-switch"]').attributes('aria-checked')).toBe('false')
    await wrapper.get('[data-testid="image-upscale-original-switch"]').trigger('click')
    expect(await submitTest(wrapper)).toMatchObject({ image_upscale_output_format: 'webp', image_upscale_output_compression: 90, image_upscale_background: 'auto' })
    wrapper.unmount()
  })

  it.each(['image', 'image_responses'])('%s 普通与原图传输提交五个大小写精确的超分模型，且与生成参数独立', async (mode) => {
    getAvailableModels.mockResolvedValue([{ id: 'gpt-image-2.5-flare', display_name: 'gpt-image-2.5-flare' }])
    const wrapper = mountModal({ id: 1, platform: 'openai', type: 'apikey' })
    try {
      await wrapper.setProps({ show: true })
      await flushPromises()
      await wrapper.get('[data-testid="openai-image-api-mode"] select').setValue(mode)
      await wrapper.get('[data-testid="image-size-input"]').setValue('2048x2048')
      await wrapper.get('[data-testid="image-quality-select"]').setValue('max')
      await wrapper.get('[data-testid="image-output-format-select"]').setValue('webp')
      await wrapper.get('[data-testid="image-upscale-switch"]').trigger('click')
      await wrapper.get('[data-testid="image-upscale-size-input"]').setValue('1024*1536')
      await wrapper.get('[data-testid="image-upscale-quality-select"]').setValue('medium')
      const model = () => wrapper.get('[data-testid="image-upscale-model-select"]')
      expect(model().findAll('option').map(option => option.attributes('value'))).toEqual(upscaleModels)
      expect(model().findAll('option').map(option => option.text())).toEqual(['admin.accounts.imageUpscaleModelAuto', ...upscaleModels.slice(1)])
      expect(model().attributes('aria-label')).toBe('admin.accounts.imageUpscaleModel')
      expect(model().attributes('aria-describedby')).toBe('account-test-image-upscale-model-hint')
      expect(wrapper.get('label[for="account-test-image-upscale-model"]').text()).toBe('admin.accounts.imageUpscaleModel')
      expect(wrapper.get('#account-test-image-upscale-model-hint').text()).toBe('admin.accounts.imageUpscaleModelHint')
      expect(wrapper.get('[data-testid="image-upscale-fields"]').find('[data-testid="image-upscale-model-select"]').exists()).toBe(true)
      for (const original of [false, true]) {
        if (original) await wrapper.get('[data-testid="image-upscale-original-switch"]').trigger('click')
        expect(wrapper.find('[data-testid="image-upscale-encoding-fields"] [data-testid="image-upscale-model-select"]').exists()).toBe(false)
        for (const value of upscaleModels) {
          await model().setValue(value)
          const body = await submitTest(wrapper)
          expect(body).toMatchObject({
            mode, model_id: 'gpt-image-2.5-flare', image_size: '2048x2048', quality: 'max', output_format: 'webp',
            image_upscale: true, image_upscale_model: value, image_upscale_quality: 'medium', image_upscale_size: '1024x1536', image_upscale_original: original
          })
          if (original) expect(body).toMatchObject({ image_upscale_output_format: 'webp', image_upscale_output_compression: 90, image_upscale_background: 'auto' })
          else expect(body).not.toHaveProperty('image_upscale_output_format')
        }
      }
    } finally {
      wrapper.unmount()
    }
  })

  it('超分文字修复默认关闭，仅启用时发送 auto 并在连接中禁用', async () => {
    getAvailableModels.mockResolvedValue([{ id: 'gpt-image-2', display_name: 'gpt-image-2' }])
    const wrapper = mountModal({ id: 1, platform: 'openai', type: 'apikey' })
    try {
      await wrapper.setProps({ show: true })
      await flushPromises()
      const upscale = () => wrapper.get('[data-testid="image-upscale-switch"]')
      const textRestore = () => wrapper.get('[data-testid="image-upscale-text-restore-select"]')
      expect(wrapper.find('[data-testid="image-upscale-text-restore-select"]').exists()).toBe(false)
      expect(await submitTest(wrapper)).not.toHaveProperty('image_upscale_text_restore')
      await upscale().trigger('click')
      expect((textRestore().element as HTMLSelectElement).value).toBe('off')
      expect(textRestore().findAll('option').map(option => option.attributes('value'))).toEqual(['off', 'auto'])
      expect(await submitTest(wrapper)).not.toHaveProperty('image_upscale_text_restore')
      await textRestore().setValue('auto')
      let finish!: (response: Response) => void
      vi.mocked(fetch).mockImplementationOnce(() => new Promise(resolve => { finish = resolve }))
      expect(await submitTest(wrapper)).toMatchObject({ image_upscale: true, image_upscale_text_restore: 'auto' })
      expect(textRestore().attributes('disabled')).toBeDefined()
      finish(createStreamResponse(['data: {"type":"test_complete","success":true}\n']))
      await flushPromises()
      expect(textRestore().attributes('disabled')).toBeUndefined()
      await upscale().trigger('click')
      expect(wrapper.find('[data-testid="image-upscale-text-restore-select"]').exists()).toBe(false)
      const disabledBody = await submitTest(wrapper)
      expect(disabledBody.image_upscale).toBe(false)
      expect(disabledBody).not.toHaveProperty('image_upscale_text_restore')
    } finally {
      wrapper.unmount()
    }
  })

  it('超分文字修复在重开或更换账号后恢复关闭', async () => {
    getAvailableModels.mockResolvedValue([{ id: 'gpt-image-2', display_name: 'gpt-image-2' }])
    const account = { id: 1, platform: 'openai', type: 'apikey' }
    const wrapper = mountModal(account)
    try {
      await wrapper.setProps({ show: true })
      await flushPromises()
      const upscale = () => wrapper.get('[data-testid="image-upscale-switch"]')
      const textRestore = () => wrapper.get('[data-testid="image-upscale-text-restore-select"]')
      await upscale().trigger('click')
      await textRestore().setValue('auto')
      await wrapper.setProps({ show: false })
      await wrapper.setProps({ show: true })
      await flushPromises()
      expect(upscale().attributes('aria-checked')).toBe('false')
      await upscale().trigger('click')
      expect((textRestore().element as HTMLSelectElement).value).toBe('off')
      expect(await submitTest(wrapper)).not.toHaveProperty('image_upscale_text_restore')
      await textRestore().setValue('auto')
      await wrapper.setProps({ account: { ...account, id: 2 } as any })
      await flushPromises()
      expect(upscale().attributes('aria-checked')).toBe('false')
      await upscale().trigger('click')
      expect((textRestore().element as HTMLSelectElement).value).toBe('off')
      expect(await submitTest(wrapper)).not.toHaveProperty('image_upscale_text_restore')
    } finally {
      wrapper.unmount()
    }
  })

  it.each(['image', 'image_responses'])('%s 超分模型在同会话切换中保留，重开或更换账号恢复 auto', async (mode) => {
    getAvailableModels.mockResolvedValue(['gpt-image-2', 'gpt-5'].map(id => ({ id, display_name: id })))
    const account = { id: 1, platform: 'openai', type: 'apikey' }
    const wrapper = mountModal(account)
    try {
      await wrapper.setProps({ show: true })
      await flushPromises()
      await wrapper.get('[data-testid="openai-image-api-mode"] select').setValue(mode)
      const upscale = () => wrapper.get('[data-testid="image-upscale-switch"]')
      const model = () => wrapper.get('[data-testid="image-upscale-model-select"]')
      expect(upscale().attributes('aria-checked')).toBe('false')
      expect(wrapper.find('[data-testid="image-upscale-model-select"]').exists()).toBe(false)
      await upscale().trigger('click')
      expect((model().element as HTMLSelectElement).value).toBe('auto')
      expect(await submitTest(wrapper)).toMatchObject({ image_upscale_model: 'auto' })
      await model().setValue('RealESRNet_x4plus')
      for (const original of [true, false]) {
        await wrapper.get('[data-testid="image-upscale-original-switch"]').trigger('click')
        expect((model().element as HTMLSelectElement).value).toBe('RealESRNet_x4plus')
        expect(await submitTest(wrapper)).toMatchObject({ image_upscale_model: 'RealESRNet_x4plus', image_upscale_original: original })
      }
      await upscale().trigger('click')
      expect(wrapper.find('[data-testid="image-upscale-model-select"]').exists()).toBe(false)
      expect(await submitTest(wrapper)).not.toHaveProperty('image_upscale_model')
      await wrapper.get('[data-testid="openai-image-api-mode"] select').setValue(mode === 'image' ? 'image_responses' : 'image')
      expect(upscale().attributes('aria-checked')).toBe('false')
      expect(await submitTest(wrapper)).not.toHaveProperty('image_upscale_model')
      await upscale().trigger('click')
      expect((model().element as HTMLSelectElement).value).toBe('RealESRNet_x4plus')
      await wrapper.get('select').setValue('gpt-5')
      expect(wrapper.find('[data-testid="image-upscale-model-select"]').exists()).toBe(false)
      expect(await submitTest(wrapper)).not.toHaveProperty('image_upscale_model')
      await wrapper.get('select').setValue('gpt-image-2')
      expect((model().element as HTMLSelectElement).value).toBe('RealESRNet_x4plus')
      await wrapper.get('[data-testid="openai-image-api-mode"] select').setValue(mode)
      expect(await submitTest(wrapper)).toMatchObject({ mode, image_upscale_model: 'RealESRNet_x4plus' })
      await wrapper.setProps({ show: false })
      await wrapper.setProps({ show: true })
      await flushPromises()
      expect(upscale().attributes('aria-checked')).toBe('false')
      expect(await submitTest(wrapper)).not.toHaveProperty('image_upscale_model')
      await upscale().trigger('click')
      expect((model().element as HTMLSelectElement).value).toBe('auto')
      expect(await submitTest(wrapper)).toMatchObject({ image_upscale_model: 'auto' })
      await model().setValue('realesr-general-x4v3')
      await wrapper.setProps({ account: { ...account, id: 2 } as any })
      await flushPromises()
      expect(upscale().attributes('aria-checked')).toBe('false')
      expect(await submitTest(wrapper)).not.toHaveProperty('image_upscale_model')
      await upscale().trigger('click')
      expect((model().element as HTMLSelectElement).value).toBe('auto')
      expect(await submitTest(wrapper)).toMatchObject({ image_upscale_model: 'auto' })
    } finally {
      wrapper.unmount()
    }
  })

  it.each(['image', 'image_responses'])('%s 超分模型严格校验大小写与空白，仅启用图片超分时参与校验', async (mode) => {
    getAvailableModels.mockResolvedValue(['gpt-image-2', 'gpt-5'].map(id => ({ id, display_name: id })))
    const wrapper = mountModal({ id: 1, platform: 'openai', type: 'apikey' })
    try {
      await wrapper.setProps({ show: true })
      await flushPromises()
      await wrapper.get('[data-testid="openai-image-api-mode"] select').setValue(mode)
      await wrapper.get('[data-testid="image-upscale-switch"]').trigger('click')
      const model = () => wrapper.findAllComponents(Select).find(select => select.attributes('data-testid') === 'image-upscale-model-select')!
      for (const original of [false, true]) {
        if (original) await wrapper.get('[data-testid="image-upscale-original-switch"]').trigger('click')
        for (const invalid of ['', 'Auto', 'realesrgan_x2plus', 'realesrnet_x4plus', ' RealESRNet_x4plus', 'RealESRNet_x4plus ', 'unsupported']) {
          model().vm.$emit('update:modelValue', invalid)
          await flushPromises()
          const start = wrapper.findAll('button').find(button => /admin\.accounts\.(startTest|retry)/.test(button.text()))!
          expect(start.attributes('disabled')).toBeDefined()
          const calls = vi.mocked(fetch).mock.calls.length
          await start.trigger('click')
          expect(fetch).toHaveBeenCalledTimes(calls)
        }
      }
      await wrapper.get('[data-testid="image-upscale-switch"]').trigger('click')
      expect(await submitTest(wrapper)).not.toHaveProperty('image_upscale_model')
      await wrapper.get('[data-testid="image-upscale-switch"]').trigger('click')
      await wrapper.get('select').setValue('gpt-5')
      expect(await submitTest(wrapper)).not.toHaveProperty('image_upscale_model')
    } finally {
      wrapper.unmount()
    }
  })

  it('窄屏真实超分模型下拉匹配控件宽度、换行长选项并在连接时禁用', async () => {
    const width = window.innerWidth
    window.innerWidth = 320
    getAvailableModels.mockResolvedValue([{ id: 'gpt-image-2', display_name: 'gpt-image-2' }])
    const wrapper = mountModal({ id: 1, platform: 'openai', type: 'apikey' }, true)
    try {
      await wrapper.setProps({ show: true })
      await flushPromises()
      await wrapper.get('[data-testid="image-upscale-switch"]').trigger('click')
      const model = wrapper.findAllComponents(Select).find(select => select.attributes('data-testid') === 'image-upscale-model-select')!
      expect(model.props()).toMatchObject({ searchable: false, dropdownMatchTrigger: true, wrapOptionLabels: true, modelValue: 'auto' })
      expect(wrapper.get('[data-testid="image-upscale-model-field"]').classes()).toEqual(expect.arrayContaining(['min-w-0', 'max-w-full']))
      expect(model.classes()).toEqual(expect.arrayContaining(['min-w-0', 'max-w-full']))
      const trigger = model.get('button')
      expect(trigger.attributes('aria-label')).toBe('admin.accounts.imageUpscaleModel')
      expect(trigger.attributes('aria-describedby')).toBe('account-test-image-upscale-model-hint')
      vi.spyOn(trigger.element, 'getBoundingClientRect').mockReturnValue({ x: 16, y: 100, top: 100, left: 16, right: 176, bottom: 142, width: 160, height: 42, toJSON: () => ({}) })
      await trigger.trigger('click')
      await flushPromises()
      const dropdown = new DOMWrapper(document.body).get('[role="listbox"]:not(.select-dropdown-leave-active)')
      expect(dropdown.classes()).toContain('select-wrap-option-labels')
      expect(dropdown.find('.select-search-input').exists()).toBe(false)
      expect((dropdown.element as HTMLElement).style.width).toBe('160px')
      expect((dropdown.element as HTMLElement).style.maxWidth).toBe('160px')
      expect(dropdown.findAll('[role="option"]').map(option => option.text())).toEqual(['admin.accounts.imageUpscaleModelAuto', ...upscaleModels.slice(1)])
      await dropdown.findAll('[role="option"]').find(option => option.text() === 'realesr-general-x4v3')!.trigger('click')
      expect(trigger.get('.select-value').text()).toBe('realesr-general-x4v3')
      let finish!: (response: Response) => void
      vi.mocked(fetch).mockImplementationOnce(() => new Promise(resolve => { finish = resolve }))
      expect(await submitTest(wrapper)).toMatchObject({ image_upscale_model: 'realesr-general-x4v3' })
      expect(model.props('disabled')).toBe(true)
      expect(trigger.attributes('disabled')).toBeDefined()
      await trigger.trigger('click')
      expect(new DOMWrapper(document.body).find('[role="listbox"]:not(.select-dropdown-leave-active)').exists()).toBe(false)
      finish(createStreamResponse(['data: {"type":"test_complete","success":true}\n']))
      await flushPromises()
      expect(model.props('disabled')).toBe(false)
      expect(trigger.attributes('disabled')).toBeUndefined()
    } finally {
      wrapper.unmount()
      window.innerWidth = width
    }
  })

  it.each(['image', 'image_responses'])('%s 超分默认关闭、显式开关、文本模式隐藏及重开重置', async (mode) => {
    getAvailableModels.mockResolvedValue(['gpt-image-2', 'gpt-5'].map(id => ({ id, display_name: id })))
    const wrapper = mountModal({ id: 1, platform: 'openai', type: 'apikey' })
    await wrapper.setProps({ show: true })
    await flushPromises()
    await wrapper.get('[data-testid="openai-image-api-mode"] select').setValue(mode)
    const assertNoUpscaleParams = (body: Record<string, unknown>) => {
      expect(body).not.toHaveProperty('image_upscale_size')
      expect(body).not.toHaveProperty('image_upscale_quality')
      expect(body).not.toHaveProperty('image_upscale_model')
    }
    const initialBody = await submitTest(wrapper)
    expect(initialBody).toMatchObject({ mode, image_upscale: false })
    assertNoUpscaleParams(initialBody)
    const upscale = () => wrapper.get('[data-testid="image-upscale-switch"]')
    expect(upscale().attributes('role')).toBe('switch')
    expect(upscale().attributes('aria-checked')).toBe('false')
    expect(upscale().attributes('aria-describedby')).toBe('account-test-image-upscale-hint')
    expect(wrapper.find('[data-testid="image-upscale-fields"]').exists()).toBe(false)
    await upscale().trigger('click')
    expect(upscale().attributes('aria-checked')).toBe('true')
    expect(await submitTest(wrapper)).toMatchObject({ mode, image_upscale: true, image_upscale_size: 'auto', image_upscale_quality: 'auto', image_upscale_model: 'auto' })
    expect(wrapper.get('[data-testid="image-upscale-quality-select"]').findAll('option').map(option => option.attributes('value'))).toEqual(['auto', 'low', 'medium', 'high'])
    await wrapper.get('[data-testid="image-upscale-size-input"]').setValue(' 1024*1024 ')
    await wrapper.get('[data-testid="image-upscale-quality-select"]').setValue('high')
    expect(await submitTest(wrapper)).toMatchObject({ image_size: 'auto', quality: 'auto', image_upscale_size: '1024x1024', image_upscale_quality: 'high' })
    await upscale().trigger('click')
    expect(wrapper.find('[data-testid="image-upscale-fields"]').exists()).toBe(false)
    const disabledBody = await submitTest(wrapper)
    expect(disabledBody).toMatchObject({ mode, image_upscale: false })
    assertNoUpscaleParams(disabledBody)
    await upscale().trigger('click')
    await wrapper.get('select').setValue('gpt-5')
    expect(wrapper.find('[data-testid="image-upscale-switch"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="image-upscale-fields"]').exists()).toBe(false)
    const textBody = await submitTest(wrapper)
    expect(textBody).not.toHaveProperty('image_upscale')
    assertNoUpscaleParams(textBody)
    await wrapper.setProps({ show: false })
    await wrapper.setProps({ show: true })
    await flushPromises()
    expect(await submitTest(wrapper)).toMatchObject({ image_upscale: false })
    await upscale().trigger('click')
    const reopened = await submitTest(wrapper)
    expect(reopened).toMatchObject({ image_upscale_quality: 'auto', image_upscale_size: 'auto', image_upscale_model: 'auto' })
    expect((wrapper.get('[data-testid="image-upscale-size-input"]').element as HTMLInputElement).value).toBe('auto')
    wrapper.unmount()
  })

  it.each(['image', 'image_responses'])('%s 超分使用紧凑真实弹窗并以响应式双列正方形展示预览和最终图片', async (mode) => {
    getAvailableModels.mockResolvedValue(['gpt-image-2', 'gpt-5'].map(id => ({ id, display_name: id })))
    const wrapper = mountModal({ id: 1, platform: 'openai', type: 'apikey' }, false, true)
    try {
      await wrapper.setProps({ show: true })
      await flushPromises()
      await wrapper.get('[data-testid="openai-image-api-mode"] select').setValue(mode)
      const panel = () => wrapper.get('.modal-content')
      const assertNormal = () => {
        expect(panel().classes()).toContain('max-w-lg')
        expect((panel().element as HTMLElement).style.maxWidth).toBe('640px')
        expect(panel().classes()).not.toContain('xl:max-w-6xl')
      }
      assertNormal()
      await wrapper.get('[data-testid="image-upscale-switch"]').trigger('click')
      expect(panel().classes()).toEqual(['modal-content', 'w-full', 'sm:max-w-2xl', 'md:max-w-3xl', 'lg:max-w-4xl'])
      expect((panel().element as HTMLElement).style.maxWidth).toBe('')

      let deliverFinal!: (value: { done: false; value: Uint8Array }) => void
      const encode = (events: unknown[]) => new TextEncoder().encode(events.map(event => `data: ${JSON.stringify(event)}\n`).join(''))
      const urls = ['data:image/png;base64,QUJD', 'data:image/png;base64,REVG']
      const read = vi.fn()
        .mockResolvedValueOnce({ done: false, value: encode([{ type: 'image', image_url: urls[0], mime_type: 'image/png' }]) })
        .mockImplementationOnce(() => new Promise(resolve => { deliverFinal = resolve }))
        .mockResolvedValue({ done: true })
      vi.mocked(fetch).mockResolvedValueOnce({ ok: true, body: { getReader: () => ({ read }) } } as unknown as Response)
      await submitTest(wrapper)
      const grid = () => wrapper.get('[data-testid="generated-images"]')
      expect(grid().findAll('img')).toHaveLength(1)
      deliverFinal({ done: false, value: encode([
        { type: 'image', image_url: urls[1], mime_type: 'image/png' },
        { type: 'test_complete', success: true }
      ]) })
      await flushPromises()
      expect(grid().classes()).toEqual(['grid', 'grid-cols-1', 'gap-3', 'sm:grid-cols-2'])
      const images = grid().findAll('img')
      expect(images.map(image => image.attributes('src'))).toEqual(urls)
      for (const [index, image] of images.entries()) {
        expect(image.classes()).toEqual(expect.arrayContaining(['w-full', 'object-contain', 'h-full']))
        expect(Array.from(image.element.parentElement!.classList)).toEqual(expect.arrayContaining(['aspect-square', 'w-full']))
        expect(image.element.parentElement?.parentElement?.parentElement?.classList.contains('min-w-0')).toBe(true)
        expect(image.element.parentElement?.parentElement?.parentElement?.classList.contains('w-full')).toBe(true)
        Object.defineProperties(image.element, { naturalWidth: { value: 1024 * (index + 1) }, naturalHeight: { value: 1024 } })
        await image.trigger('load')
        await image.trigger('click')
        const lightbox = wrapper.get('img[alt="admin.accounts.imageLightboxAlt"]')
        expect(lightbox.attributes('src')).toBe(urls[index])
        await new DOMWrapper(lightbox.element.parentElement!).trigger('click')
      }
      expect(wrapper.findAll('[data-testid="image-natural-size"]').map(size => size.text())).toEqual(['· 1024x1024', '· 2048x1024'])
      await wrapper.get('[data-testid="image-upscale-switch"]').trigger('click')
      assertNormal()
      expect(grid().classes()).toEqual(['flex', 'flex-wrap', 'justify-center', 'gap-3'])
      expect(grid().findAll('img')).toHaveLength(2)
      for (const image of grid().findAll('img')) {
        expect(image.classes()).toEqual(expect.arrayContaining(['w-full', 'object-contain', 'max-h-[360px]']))
        expect(image.element.parentElement?.classList.contains('aspect-square')).toBe(false)
        expect(image.element.parentElement?.parentElement?.classList.contains('w-full')).toBe(false)
      }
      await wrapper.get('[data-testid="image-upscale-switch"]').trigger('click')
      await wrapper.get('select').setValue('gpt-5')
      assertNormal()
      expect(wrapper.find('[data-testid="generated-images"]').exists()).toBe(false)
      await wrapper.get('select').setValue('gpt-image-2')
      expect(panel().classes()).toContain('lg:max-w-4xl')
      await wrapper.setProps({ show: false })
      await wrapper.setProps({ show: true })
      await flushPromises()
      assertNormal()
      expect(wrapper.get('[data-testid="image-upscale-switch"]').attributes('aria-checked')).toBe('false')
      expect(wrapper.find('[data-testid="generated-images"]').exists()).toBe(false)
    } finally {
      wrapper.unmount()
    }
  })

  it.each(['image', 'image_responses'])('%s 超分参数独立提交附件、尺寸规范化与连接期间禁用', async (mode) => {
    mockImageReader()
    getAvailableModels.mockResolvedValue([{ id: 'gpt-image-2.5-flare', display_name: 'gpt-image-2.5-flare' }])
    const wrapper = mountModal({ id: 1, platform: 'openai', type: 'apikey' })
    await wrapper.setProps({ show: true })
    await flushPromises()
    await wrapper.get('[data-testid="openai-image-api-mode"] select').setValue(mode)
    await uploadImage(wrapper)
    await wrapper.get('[data-testid="image-size-input"]').setValue('2048x2048')
    await wrapper.get('[data-testid="image-quality-select"]').setValue('max')
    await wrapper.get('[data-testid="image-output-format-select"]').setValue('webp')
    await wrapper.get('[data-testid="image-upscale-switch"]').trigger('click')
    expect(wrapper.get('[data-testid="image-upscale-quality-select"]').findAll('option').map(option => option.attributes('value'))).toEqual(['auto', 'low', 'medium', 'high'])
    for (const size of ['1024x1024', '1024*1024', '1*4096', '4096x1']) {
      await wrapper.get('[data-testid="image-upscale-size-input"]').setValue(` ${size} `)
      for (const quality of ['auto', 'low', 'medium', 'high']) {
        await wrapper.get('[data-testid="image-upscale-quality-select"]').setValue(quality)
        expect(await submitTest(wrapper)).toMatchObject({ mode, image_size: '2048x2048', quality: 'max', output_format: 'webp', image_upscale: true, image_upscale_size: size.replace('*', 'x'), image_upscale_quality: quality, image_data_url: imageDataURL })
      }
    }
    let resolveRequest!: (response: Response) => void
    vi.mocked(fetch).mockImplementationOnce(() => new Promise(resolve => { resolveRequest = resolve }))
    await submitTest(wrapper)
    for (const testid of ['image-upscale-switch', 'image-upscale-size-input', 'image-upscale-size-tier-select', 'image-upscale-size-ratio-select', 'image-upscale-quality-select', 'image-upscale-model-select']) {
      expect(wrapper.get(`[data-testid="${testid}"]`).attributes('disabled')).toBeDefined()
    }
    await wrapper.get('[data-testid="image-upscale-switch"]').trigger('click')
    expect(wrapper.find('[data-testid="image-upscale-fields"]').exists()).toBe(true)
    resolveRequest(createStreamResponse(['data: {"type":"test_complete","success":true}\n']))
    await flushPromises()
    expect(wrapper.get('[data-testid="image-upscale-switch"]').attributes('disabled')).toBeUndefined()
    wrapper.unmount()
  })

  it.each(['image', 'image_responses'])('%s 超分隐藏参数不参与校验，尺寸边界与固定质量选项生效', async (mode) => {
    getAvailableModels.mockResolvedValue(['gpt-image-2', 'gpt-5'].map(id => ({ id, display_name: id })))
    const wrapper = mountModal({ id: 1, platform: 'openai', type: 'apikey' })
    await wrapper.setProps({ show: true })
    await flushPromises()
    await wrapper.get('[data-testid="openai-image-api-mode"] select').setValue(mode)
    await wrapper.get('[data-testid="image-upscale-switch"]').trigger('click')
    for (const size of ['', '0x1024', '1024x0', '4097x1024', '1024*4097', '1024**1024', '1.5x1024', 'large']) {
      await wrapper.get('[data-testid="image-upscale-size-input"]').setValue(size)
      expect(wrapper.get('[data-testid="image-upscale-size-input"]').attributes('aria-invalid')).toBe('true')
      const start = wrapper.findAll('button').find(button => /admin\.accounts\.(startTest|retry)/.test(button.text()))!
      expect(start.attributes('disabled')).toBeDefined()
      const calls = vi.mocked(fetch).mock.calls.length
      await start.trigger('click')
      expect(fetch).toHaveBeenCalledTimes(calls)
    }
    await wrapper.get('[data-testid="image-upscale-switch"]').trigger('click')
    expect(await submitTest(wrapper)).toMatchObject({ image_upscale: false })
    await wrapper.get('[data-testid="image-upscale-switch"]').trigger('click')
    await wrapper.get('[data-testid="image-upscale-size-input"]').setValue('auto')
    const quality = wrapper.findAllComponents(Select).find(select => select.attributes('data-testid') === 'image-upscale-quality-select')!
    quality.vm.$emit('update:modelValue', 'max')
    await flushPromises()
    expect(wrapper.findAll('button').find(button => /admin\.accounts\.(startTest|retry)/.test(button.text()))!.attributes('disabled')).toBeDefined()
    await wrapper.get('select').setValue('gpt-5')
    expect(await submitTest(wrapper)).not.toHaveProperty('image_upscale_quality')
    wrapper.unmount()
  })

  it.each(['image', 'image_responses'])('%s 图片质量与格式默认值、选项和会话重置', async (mode) => {
    getAvailableModels.mockResolvedValue(['gpt-image-2.5-flare', 'gpt-image-2', 'gpt-5'].map(id => ({ id, display_name: id })))
    const wrapper = mountModal({ id: 1, platform: 'openai', type: 'apikey' })
    await wrapper.setProps({ show: true })
    await flushPromises()
    await wrapper.get('[data-testid="openai-image-api-mode"] select').setValue(mode)
    const quality = () => wrapper.get('[data-testid="image-quality-select"]')
    const format = () => wrapper.get('[data-testid="image-output-format-select"]')
    expect(await submitTest(wrapper)).toMatchObject({ mode, quality: 'auto', output_format: 'png' })
    expect(quality().findAll('option').map(option => option.attributes('value'))).toEqual(['auto', 'low', 'medium', 'high', 'xhigh', 'max'])
    for (const value of ['low', 'medium', 'high', 'xhigh', 'max']) {
      await quality().setValue(value)
      for (const output of ['png', 'jpeg', 'webp']) {
        await format().setValue(output)
        expect(await submitTest(wrapper)).toMatchObject({ mode, quality: value, output_format: output })
      }
    }
    await wrapper.get('select').setValue('gpt-image-2')
    expect((quality().element as HTMLSelectElement).value).toBe('auto')
    expect(quality().findAll('option')).toHaveLength(4)
    await wrapper.get('select').setValue('gpt-5')
    expect(wrapper.find('[data-testid="image-quality-select"]').exists()).toBe(false)
    const textBody = await submitTest(wrapper)
    expect(textBody).not.toHaveProperty('quality')
    expect(textBody).not.toHaveProperty('output_format')
    await wrapper.setProps({ show: false })
    await wrapper.setProps({ show: true })
    await flushPromises()
    expect(await submitTest(wrapper)).toMatchObject({ quality: 'auto', output_format: 'png' })
    wrapper.unmount()
  })

  it('原生 Images 的 GIF 参数使用默认值与边界，且与超分、SVG 和静态格式隔离', async () => {
    getAvailableModels.mockResolvedValue([{ id: 'gpt-image-2', display_name: 'Image' }])
    const wrapper = mountModal({ id: 1, platform: 'openai', type: 'apikey' })
    await wrapper.setProps({ show: true })
    await flushPromises()
    const format = () => wrapper.get('[data-testid="image-output-format-select"]')
    expect(format().findAll('option').map(option => option.attributes('value'))).toEqual(['png', 'jpeg', 'webp', 'gif', 'svg'])
    await wrapper.get('[data-testid="image-upscale-switch"]').trigger('click')
    await wrapper.get('[data-testid="image-upscale-original-switch"]').trigger('click')
    expect(wrapper.get('[data-testid="image-upscale-output-format-select"]').findAll('option').map(option => option.attributes('value'))).toEqual(['png', 'jpeg', 'webp'])
    await format().setValue('gif')
    expect(wrapper.get('[data-testid="image-upscale-switch"]').attributes('disabled')).toBeDefined()
    expect(wrapper.find('[data-testid="image-upscale-fields"]').exists()).toBe(false)
    const initial = await submitTest(wrapper)
    expect(initial).toMatchObject({ mode: 'image', output_format: 'gif', frame_count: 9, frame_duration_ms: 200, image_upscale: false })
    for (const key of ['svg', 'image_upscale_size', 'image_upscale_original', 'image_upscale_output_compression', 'stream', 'partial_images', 'output_compression', 'n']) {
      expect(initial).not.toHaveProperty(key)
    }
    const count = wrapper.get('[data-testid="image-frame-count"]')
    const duration = wrapper.get('[data-testid="image-frame-duration"]')
    expect(count.attributes()).toMatchObject({ min: '2', max: '16', step: '1' })
    expect(duration.attributes()).toMatchObject({ min: '20', max: '2000', step: '10' })
    for (const [frames, ms] of [[2, 20], [16, 2000]]) {
      await count.setValue(frames)
      await duration.setValue(ms)
      expect(await submitTest(wrapper)).toMatchObject({ frame_count: frames, frame_duration_ms: ms })
    }
    await format().setValue('svg')
    expect(wrapper.find('[data-testid="image-gif-fields"]').exists()).toBe(false)
    const svg = await submitTest(wrapper)
    expect(svg).toMatchObject({ output_format: 'svg', image_upscale: false })
    expect(svg).not.toHaveProperty('frame_count')
    expect(svg).not.toHaveProperty('frame_duration_ms')
    await format().setValue('webp')
    const still = await submitTest(wrapper)
    expect(still).toMatchObject({ output_format: 'webp', image_upscale: false })
    expect(still).not.toHaveProperty('frame_count')
    expect(still).not.toHaveProperty('svg')
    expect(wrapper.get('[data-testid="image-upscale-switch"]').attributes('disabled')).toBeUndefined()
    wrapper.unmount()
  })

  it('GIF 非法帧参数给出简短错误并阻止发送，隐藏参数不阻塞其他格式', async () => {
    getAvailableModels.mockResolvedValue([{ id: 'gpt-image-2', display_name: 'Image' }])
    const wrapper = mountModal({ id: 1, platform: 'openai', type: 'apikey' })
    await wrapper.setProps({ show: true })
    await flushPromises()
    await wrapper.get('[data-testid="image-output-format-select"]').setValue('gif')
    const count = wrapper.get('[data-testid="image-frame-count"]')
    const duration = wrapper.get('[data-testid="image-frame-duration"]')
    for (const [frames, ms, field] of [[1, 200, 'Count'], [16.5, 200, 'Count'], ['', 200, 'Count'], [9, 15, 'Duration'], [9, 25, 'Duration'], [9, 2001, 'Duration']]) {
      await count.setValue(frames)
      await duration.setValue(ms)
      expect(wrapper.get('[data-testid="image-format-error"]').text()).toBe(`admin.accounts.imageFrame${field}Invalid`)
      const button = wrapper.findAll('button').find(item => item.text().includes('admin.accounts.startTest'))!
      expect(button.attributes('disabled')).toBeDefined()
      await button.trigger('click')
    }
    expect(fetch).not.toHaveBeenCalled()
    await wrapper.get('[data-testid="image-output-format-select"]').setValue('png')
    expect(wrapper.find('[data-testid="image-format-error"]').exists()).toBe(false)
    expect(await submitTest(wrapper)).not.toHaveProperty('frame_duration_ms')
    wrapper.unmount()
  })

  it('SVG 作者模型可选，默认推理省略且保留合法尺寸与质量', async () => {
    getAvailableModels.mockResolvedValue([{ id: 'gpt-image-2', display_name: 'Image' }])
    const wrapper = mountModal({ id: 1, platform: 'openai', type: 'apikey' })
    await wrapper.setProps({ show: true })
    await flushPromises()
    await wrapper.get('[data-testid="image-output-format-select"]').setValue('svg')
    await wrapper.get('[data-testid="image-size-input"]').setValue('1024x1536')
    await wrapper.get('[data-testid="image-quality-select"]').setValue('high')
    expect(wrapper.get('[data-testid="image-svg-model"]').element).toHaveProperty('value', '')
    expect(wrapper.get('[data-testid="image-svg-reasoning"]').attributes('disabled')).toBeDefined()
    const automatic = await submitTest(wrapper)
    expect(automatic).toMatchObject({ output_format: 'svg', image_size: '1024x1536', quality: 'high', image_upscale: false })
    expect(automatic).not.toHaveProperty('svg')
    expect(wrapper.get('[data-testid="image-svg-reasoning"]').findAll('option').map(option => option.attributes('value'))).toEqual(['', 'none', 'minimal', 'low', 'medium', 'high', 'xhigh', 'max'])
    await wrapper.get('[data-testid="image-svg-model"]').setValue('  permitted-author  ')
    expect(await submitTest(wrapper)).toHaveProperty('svg', { model: 'permitted-author' })
    await wrapper.get('[data-testid="image-svg-reasoning"]').setValue('none')
    expect(await submitTest(wrapper)).toHaveProperty('svg', { model: 'permitted-author', reasoning: { effort: 'none' } })
    await wrapper.get('[data-testid="image-svg-reasoning"]').setValue('max')
    expect(await submitTest(wrapper)).toHaveProperty('svg.reasoning.effort', 'max')
    await wrapper.get('[data-testid="image-output-format-select"]').setValue('gif')
    expect(await submitTest(wrapper)).not.toHaveProperty('svg')
    await wrapper.get('[data-testid="image-output-format-select"]').setValue('svg')
    await wrapper.get('[data-testid="image-svg-model"]').setValue('   ')
    expect(await submitTest(wrapper)).not.toHaveProperty('svg')
    await wrapper.setProps({ account: { id: 2, platform: 'openai', type: 'apikey' } as any })
    await flushPromises()
    await wrapper.get('[data-testid="image-output-format-select"]').setValue('gif')
    expect(await submitTest(wrapper)).toMatchObject({ frame_count: 9, frame_duration_ms: 200 })
    await wrapper.get('[data-testid="image-output-format-select"]').setValue('svg')
    expect(wrapper.get('[data-testid="image-svg-model"]').element).toHaveProperty('value', '')
    expect(wrapper.get('[data-testid="image-svg-reasoning"]').element).toHaveProperty('value', '')
    wrapper.unmount()
  })

  it.each(['image', 'image_responses'])('%s 原生 SVG 与参考图互斥，GIF 编辑仍提交原图与帧参数', async mode => {
    mockImageReader()
    getAvailableModels.mockResolvedValue([{ id: 'gpt-image-2', display_name: 'Image' }])
    const wrapper = mountModal({ id: 1, platform: 'openai', type: 'apikey' })
    await wrapper.setProps({ show: true })
    await flushPromises()
    await wrapper.get('[data-testid="openai-image-api-mode"] select').setValue(mode)
    await wrapper.get('[data-testid="image-output-format-select"]').setValue('svg')
    const file = wrapper.get('input[type="file"][accept^="image/"]')
    expect(file.attributes('disabled')).toBeDefined()
    await uploadImage(wrapper)
    expect(wrapper.find('[data-testid="test-attachment"]').exists()).toBe(false)
    await wrapper.get('[data-testid="image-output-format-select"]').setValue('gif')
    await uploadImage(wrapper)
    expect(wrapper.get('[data-testid="image-output-format-select"] option[value="svg"]').attributes('disabled')).toBeDefined()
    expect(await submitTest(wrapper)).toMatchObject({ output_format: 'gif', image_data_url: imageDataURL, frame_count: 9, frame_duration_ms: 200 })
    wrapper.findAllComponents(Select).find(select => select.attributes('data-testid') === 'image-output-format-select')!.vm.$emit('update:modelValue', 'svg')
    await flushPromises()
    expect(wrapper.get('[data-testid="image-format-error"]').text()).toBe('admin.accounts.imageSVGNoReference')
    const before = vi.mocked(fetch).mock.calls.length
    await wrapper.findAll('button').find(item => item.text().includes('admin.accounts.retry'))!.trigger('click')
    expect(fetch).toHaveBeenCalledTimes(before)
    await wrapper.get('[data-testid="clear-image-upload"]').trigger('click')
    const svg = await submitTest(wrapper)
    expect(svg).toHaveProperty('output_format', 'svg')
    expect(svg).not.toHaveProperty('image_data_url')
    wrapper.unmount()
  })

  it.each([
    { type: 'apikey', format: 'gif' }, { type: 'apikey', format: 'svg' },
    { type: 'oauth', format: 'gif' }, { type: 'oauth', format: 'svg' }
  ])('$type 的 $format 在 Images / Responses 往返时保留原生参数', async ({ type, format }) => {
    getAvailableModels.mockResolvedValue([{ id: 'gpt-image-2', display_name: 'Image' }])
    const wrapper = mountModal({ id: 1, platform: 'openai', type, credentials: { plan_type: 'plus' } })
    await wrapper.setProps({ show: true })
    await flushPromises()
    await wrapper.get('[data-testid="image-output-format-select"]').setValue(format)
    if (format === 'gif') {
      await wrapper.get('[data-testid="image-frame-count"]').setValue(7)
      await wrapper.get('[data-testid="image-frame-duration"]').setValue(150)
    } else {
      await wrapper.get('[data-testid="image-svg-model"]').setValue('permitted-author')
      await wrapper.get('[data-testid="image-svg-reasoning"]').setValue('high')
    }
    for (const mode of ['image', 'image_responses', 'image']) {
      await wrapper.get('[data-testid="openai-image-api-mode"] select').setValue(mode)
      const body = await submitTest(wrapper)
      expect(body).toMatchObject({ mode, output_format: format, image_upscale: false })
      if (format === 'gif') {
        expect(body).toMatchObject({ frame_count: 7, frame_duration_ms: 150 })
        expect(body).not.toHaveProperty('svg')
      } else {
        expect(body).toHaveProperty('svg', { model: 'permitted-author', reasoning: { effort: 'high' } })
        expect(body).not.toHaveProperty('frame_count')
      }
      expect(wrapper.find('[data-testid="image-format-notice"]').exists()).toBe(false)
    }
    wrapper.unmount()
  })

  it.each([
    { type: 'web', mode: 'image' }, { type: 'web', mode: 'image_responses' },
    { type: 'oauth', mode: 'image' }, { type: 'oauth', mode: 'image_responses' }
  ])('$type WebBackend $mode 的 GIF 保留字段省略与网页范围', async ({ type, mode }) => {
    getAvailableModels.mockResolvedValue([{ id: 'gpt-image-2', display_name: 'Image' }])
    const wrapper = mountModal({ id: 1, platform: 'openai', type, credentials: { plan_type: 'free' }, extra: { openai_oauth_web_backend_enabled: true } })
    await wrapper.setProps({ show: true })
    await flushPromises()
    await wrapper.get('[data-testid="openai-image-api-mode"] select').setValue(mode)
    await wrapper.get('[data-testid="image-output-format-select"]').setValue('gif')
    const count = wrapper.get('[data-testid="image-frame-count"]')
    const duration = wrapper.get('[data-testid="image-frame-duration"]')
    expect(count.attributes()).toMatchObject({ min: '2', max: '120', step: '1' })
    expect(duration.attributes()).toMatchObject({ min: '20', max: '10000', step: '1' })
    expect(count.element).toHaveProperty('value', '')
    expect(duration.element).toHaveProperty('value', '')
    const automatic = await submitTest(wrapper)
    expect(automatic).toMatchObject({ mode, output_format: 'gif', image_upscale: false })
    for (const key of ['frame_count', 'frame_duration_ms', 'svg', 'image_upscale_text_restore', 'mask', 'n']) expect(automatic).not.toHaveProperty(key)
    for (const [frames, ms] of [[2, 20], [120, 10000], [3, 25]]) {
      await count.setValue(frames)
      await duration.setValue(ms)
      expect(await submitTest(wrapper)).toMatchObject({ frame_count: frames, frame_duration_ms: ms })
    }
    await count.setValue('')
    expect(await submitTest(wrapper)).not.toHaveProperty('frame_count')
    await duration.setValue('')
    expect(await submitTest(wrapper)).not.toHaveProperty('frame_duration_ms')
    for (const [frames, ms, field] of [[121, 20, 'Count'], [1, 20, 'Count'], [2.5, 20, 'Count'], [2, 19, 'Duration'], [2, 10001, 'Duration'], [2, 20.5, 'Duration']]) {
      await count.setValue(frames)
      await duration.setValue(ms)
      expect(wrapper.get('[data-testid="image-format-error"]').text()).toBe(`admin.accounts.imageWebFrame${field}Invalid`)
      const retry = wrapper.findAll('button').find(button => button.text().includes('admin.accounts.retry'))!
      expect(retry.attributes('disabled')).toBeDefined()
    }
    await count.setValue(120)
    await duration.setValue(10000)
    await wrapper.get('[data-testid="openai-image-api-mode"] select').setValue(mode === 'image' ? 'image_responses' : 'image')
    expect(await submitTest(wrapper)).toMatchObject({ output_format: 'gif', frame_count: 120, frame_duration_ms: 10000 })
    await wrapper.get('[data-testid="image-output-format-select"]').setValue('png')
    const png = await submitTest(wrapper)
    expect(png).toHaveProperty('output_format', 'png')
    expect(png).not.toHaveProperty('frame_count')
    expect(png).not.toHaveProperty('frame_duration_ms')
    expect(wrapper.get('[data-testid="image-upscale-switch"]').attributes('disabled')).toBeUndefined()
    wrapper.unmount()
  })

  it.each([
    { type: 'web', mode: 'image' }, { type: 'web', mode: 'image_responses' },
    { type: 'oauth', mode: 'image' }, { type: 'oauth', mode: 'image_responses' }
  ])('$type 仅文本目录通过显式 SVG 入口运行 $mode 和 auto，切回常规请求恢复文本', async ({ type, mode }) => {
    getAvailableModels.mockResolvedValue([{ id: 'gpt-5', display_name: 'Text' }])
    const wrapper = mountModal({ id: 1, platform: 'openai', type, credentials: { plan_type: 'free' }, extra: { openai_oauth_web_backend_enabled: true } })
    await wrapper.setProps({ show: true })
    await flushPromises()
    const prompt = '  保留这条普通文本消息  '
    await wrapper.get('textarea').setValue(prompt)
    expect(wrapper.get('[data-testid="openai-test-mode"] select').element).toHaveProperty('value', 'default')
    expect(wrapper.get('[data-testid="openai-test-mode"] option[value="svg"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="openai-image-api-mode"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="image-output-format-select"]').exists()).toBe(false)
    expect(wrapper.find('select option[value="auto"]').exists()).toBe(false)
    const originalText = await submitTest(wrapper)
    expect(originalText).toMatchObject({ model_id: 'gpt-5', prompt })
    expect(originalText).not.toHaveProperty('output_format')
    expect(originalText).not.toHaveProperty('image_size')
    if (type === 'oauth') expect(originalText).toHaveProperty('mode', 'default')
    else expect(originalText).not.toHaveProperty('mode')
    await wrapper.get('[data-testid="openai-test-mode"] select').setValue('svg')
    expect(wrapper.get('[data-testid="image-output-format-select"]').element).toHaveProperty('value', 'svg')
    expect(wrapper.find('[data-testid="image-svg-fields"]').exists()).toBe(false)
    expect(wrapper.get('select').element).toHaveProperty('value', 'gpt-5')
    await wrapper.get('[data-testid="openai-image-api-mode"] select').setValue(mode)
    expect(await submitTest(wrapper)).toMatchObject({ model_id: 'gpt-5', mode, output_format: 'svg', prompt: prompt.trim() })
    await wrapper.get('select').setValue('auto')
    expect(await submitTest(wrapper)).toMatchObject({ model_id: 'auto', mode, output_format: 'svg' })
    await wrapper.get('[data-testid="openai-image-api-mode"] select').setValue(mode === 'image' ? 'image_responses' : 'image')
    expect(await submitTest(wrapper)).toMatchObject({ model_id: 'auto', output_format: 'svg' })
    await wrapper.get('[data-testid="openai-test-mode"] select').setValue('default')
    expect(wrapper.get('select').element).toHaveProperty('value', 'gpt-5')
    expect(wrapper.find('select option[value="auto"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="openai-image-api-mode"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="image-output-format-select"]').exists()).toBe(false)
    const text = await submitTest(wrapper)
    expect(text).toMatchObject({ model_id: 'gpt-5', prompt })
    for (const key of ['output_format', 'svg', 'frame_count', 'image_size', 'image_upscale']) expect(text).not.toHaveProperty(key)
    await wrapper.setProps({ show: false })
    await wrapper.setProps({ show: true })
    await flushPromises()
    expect(wrapper.get('[data-testid="openai-test-mode"] select').element).toHaveProperty('value', 'default')
    expect(wrapper.find('[data-testid="image-output-format-select"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it.each([
    { type: 'apikey' },
    { type: 'oauth', plan: 'plus', extra: { openai_oauth_web_backend_enabled: true } },
    { type: 'oauth', plan: 'free', extra: { openai_oauth_web_backend_enabled: false } },
    { type: 'oauth', plan: 'free', extra: { openai_oauth_web_backend_enabled: false, openai_oauth_images_backend_enabled: true } },
    { type: 'oauth', plan: 'plus', upstream_protocol: 'excel' },
    { type: 'web', upstream_protocol: 'excel' },
    { type: 'setup-token' },
    { type: 'firefly' }
  ])('非 WebBackend 路线不开放仅文本目录的 SVG 入口：%j', async ({ type, plan, extra, upstream_protocol }) => {
    getAvailableModels.mockResolvedValue([{ id: 'gpt-5', display_name: 'Text' }])
    const wrapper = mountModal({ id: 1, platform: 'openai', type, upstream_protocol, credentials: { plan_type: plan }, extra })
    await wrapper.setProps({ show: true })
    await flushPromises()
    expect(wrapper.find('[data-testid="openai-test-mode"] option[value="svg"]').exists()).toBe(false)
    expect(wrapper.get('select').find('option[value="auto"]').exists()).toBe(false)
    if (type !== 'firefly') {
      expect(wrapper.find('[data-testid="image-output-format-select"]').exists()).toBe(false)
      expect(await submitTest(wrapper)).not.toHaveProperty('output_format')
    } else {
      expect(wrapper.get('[data-testid="image-output-format-select"]').findAll('option').map(option => option.attributes('value'))).toEqual(['png', 'jpeg', 'webp'])
    }
    wrapper.unmount()
  })

  it('WebBackend 图片目录保持原有 PNG 入口，选择文本模型仍默认普通文本并可显式进入 SVG', async () => {
    getAvailableModels.mockResolvedValue(['gpt-image-2', 'gpt-5'].map(id => ({ id, display_name: id })))
    const wrapper = mountModal({ id: 1, platform: 'openai', type: 'web' })
    await wrapper.setProps({ show: true })
    await flushPromises()
    expect(wrapper.find('[data-testid="openai-test-mode"]').exists()).toBe(false)
    expect(await submitTest(wrapper)).toMatchObject({ model_id: 'gpt-image-2', mode: 'image', output_format: 'png' })
    await wrapper.get('select').setValue('gpt-5')
    expect(wrapper.get('[data-testid="openai-test-mode"] select').element).toHaveProperty('value', 'default')
    expect(wrapper.find('[data-testid="image-output-format-select"]').exists()).toBe(false)
    expect(await submitTest(wrapper)).not.toHaveProperty('output_format')
    await wrapper.get('[data-testid="openai-test-mode"] select').setValue('svg')
    expect(await submitTest(wrapper)).toMatchObject({ model_id: 'gpt-5', mode: 'image', output_format: 'svg' })
    await wrapper.get('[data-testid="openai-test-mode"] select').setValue('default')
    expect(await submitTest(wrapper)).not.toHaveProperty('output_format')
    await wrapper.get('select').setValue('gpt-image-2')
    expect(wrapper.find('[data-testid="openai-test-mode"]').exists()).toBe(false)
    expect(await submitTest(wrapper)).toMatchObject({ model_id: 'gpt-image-2', mode: 'image', output_format: 'png' })
    wrapper.unmount()
  })

  it.each(['image', 'image_responses'])('%s WebBackend SVG 使用显式文本模型或 auto 并保留图片测试和附件', async mode => {
    mockImageReader()
    getAvailableModels.mockResolvedValue([
      { id: 'gpt-image-2', display_name: 'Image' }, { id: 'gpt-5', display_name: 'Text' },
      { id: 'text-alias', display_name: 'Text alias' }, { id: 'image-alias', display_name: 'Image alias' },
      { id: 'custom-drawing', display_name: 'Drawing', type: 'image' },
      { id: 'vision-text', display_name: 'Vision text', modalities: ['text', 'image'] }
    ])
    const account = { id: 1, platform: 'openai', type: 'web', credentials: { model_mapping: { 'text-alias': 'gpt-5', 'image-alias': 'gpt-image-2' } } }
    const wrapper = mountModal(account)
    await wrapper.setProps({ show: true })
    await flushPromises()
    await wrapper.get('[data-testid="openai-image-api-mode"] select').setValue(mode)
    await wrapper.get('[data-testid="image-output-format-select"]').setValue('svg')
    expect(wrapper.get('select').element).toHaveProperty('value', 'gpt-image-2')
    expect(wrapper.get('[data-testid="image-format-error"]').text()).toBe('admin.accounts.imageSVGTextModelRequired')
    expect(wrapper.find('[data-testid="image-svg-fields"]').exists()).toBe(false)
    expect(wrapper.get('select option[value="gpt-image-2"]').attributes('disabled')).toBeDefined()
    expect(wrapper.get('select option[value="image-alias"]').attributes('disabled')).toBeDefined()
    expect(wrapper.get('select option[value="custom-drawing"]').attributes('disabled')).toBeDefined()
    expect(wrapper.get('select option[value="auto"]').attributes('disabled')).toBeUndefined()
    expect(wrapper.get('select option[value="vision-text"]').attributes('disabled')).toBeUndefined()
    await wrapper.get('select').setValue('vision-text')
    expect(await submitTest(wrapper)).toMatchObject({ model_id: 'vision-text', mode, output_format: 'svg' })
    await wrapper.get('select').setValue('text-alias')
    expect(wrapper.find('[data-testid="openai-image-api-mode"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="image-format-error"]').exists()).toBe(false)
    expect(wrapper.get('input[type="file"]').attributes('disabled')).toBeUndefined()
    await uploadImage(wrapper)
    const reader = vi.mocked(FileReader.prototype.readAsDataURL)
    reader.mockImplementationOnce(function (this: FileReader) {
      Object.defineProperty(this, 'result', { value: 'data:text/plain;base64,QUJD', configurable: true })
      this.onload?.(new ProgressEvent('load') as ProgressEvent<FileReader>)
    })
    await uploadImage(wrapper, new File(['ABC'], 'notes.txt', { type: 'text/plain' }))
    const body = await submitTest(wrapper)
    expect(body).toMatchObject({ model_id: 'text-alias', mode, output_format: 'svg', image_upscale: false, image_data_url: imageDataURL,
      text_files: [{ filename: 'notes.txt', file_data: 'data:text/plain;base64,QUJD' }] })
    for (const key of ['svg', 'frame_count', 'frame_duration_ms', 'mask', 'image_upscale_text_restore', 'n']) expect(body).not.toHaveProperty(key)
    await wrapper.get('[data-testid="openai-image-api-mode"] select').setValue(mode === 'image' ? 'image_responses' : 'image')
    expect(await submitTest(wrapper)).toMatchObject({ model_id: 'text-alias', output_format: 'svg' })
    await wrapper.get('select').setValue('auto')
    expect(await submitTest(wrapper)).toMatchObject({ model_id: 'auto', output_format: 'svg' })
    await wrapper.setProps({ account: { ...account, credentials: { model_mapping: { ...account.credentials.model_mapping, 'new-text': 'gpt-5' } } } as any })
    await flushPromises()
    expect(wrapper.get('select').element).toHaveProperty('value', 'auto')
    expect(await submitTest(wrapper)).toMatchObject({ model_id: 'auto', output_format: 'svg' })
    wrapper.unmount()
  })

  it.each(['image', 'image_responses'])('%s WebBackend GIF 接受已有图片和文本，SVG 文本路线继续保留附件', async mode => {
    mockImageReader()
    getAvailableModels.mockResolvedValue(['gpt-image-2', 'gpt-5'].map(id => ({ id, display_name: id })))
    const wrapper = mountModal({ id: 1, platform: 'openai', type: 'oauth', credentials: { plan_type: 'free' }, extra: { openai_oauth_web_backend_enabled: true } })
    await wrapper.setProps({ show: true })
    await flushPromises()
    await wrapper.get('[data-testid="openai-image-api-mode"] select').setValue(mode)
    await wrapper.get('[data-testid="image-output-format-select"]').setValue('gif')
    expect(wrapper.get('input[type="file"]').attributes('accept')).toContain('.txt')
    await uploadImage(wrapper)
    vi.mocked(FileReader.prototype.readAsDataURL).mockImplementationOnce(function (this: FileReader) {
      Object.defineProperty(this, 'result', { value: 'data:text/plain;base64,QUJD', configurable: true })
      this.onload?.(new ProgressEvent('load') as ProgressEvent<FileReader>)
    })
    await uploadImage(wrapper, new File(['ABC'], 'notes.txt', { type: 'text/plain' }))
    expect(await submitTest(wrapper)).toMatchObject({ mode, output_format: 'gif', image_data_url: imageDataURL, text_files: [{ filename: 'notes.txt', file_data: 'data:text/plain;base64,QUJD' }] })
    expect(wrapper.get('[data-testid="image-output-format-select"] option[value="svg"]').attributes('disabled')).toBeUndefined()
    await wrapper.get('[data-testid="image-output-format-select"]').setValue('svg')
    await wrapper.get('select').setValue('gpt-5')
    expect(await submitTest(wrapper)).toMatchObject({ mode, output_format: 'svg', image_data_url: imageDataURL })
    expect(wrapper.findAll('[data-testid="test-attachment"]')).toHaveLength(2)
    wrapper.unmount()
  })

  it('原生与 WebBackend 路线切换隔离帧默认值和 SVG 作者参数，并说明清理原因', async () => {
    getAvailableModels.mockResolvedValue(['gpt-image-2', 'gpt-5'].map(id => ({ id, display_name: id })))
    const paid = { id: 1, platform: 'openai', type: 'oauth', credentials: { plan_type: 'plus' }, extra: { openai_oauth_web_backend_enabled: true } }
    const free = { ...paid, credentials: { plan_type: 'free' } }
    const wrapper = mountModal(paid)
    await wrapper.setProps({ show: true })
    await flushPromises()
    await wrapper.get('[data-testid="image-output-format-select"]').setValue('gif')
    await wrapper.get('[data-testid="image-frame-count"]').setValue(6)
    await wrapper.get('[data-testid="image-frame-duration"]').setValue(120)
    await wrapper.setProps({ account: free as any })
    await flushPromises()
    expect(wrapper.get('[data-testid="image-frame-count"]').element).toHaveProperty('value', '')
    expect(await submitTest(wrapper)).not.toHaveProperty('frame_count')
    await wrapper.get('[data-testid="image-frame-count"]').setValue(120)
    await wrapper.get('[data-testid="image-frame-duration"]').setValue(10000)
    await wrapper.setProps({ account: paid as any })
    await flushPromises()
    expect(await submitTest(wrapper)).toMatchObject({ output_format: 'gif', frame_count: 6, frame_duration_ms: 120 })
    expect(wrapper.get('[data-testid="image-format-notice"]').text()).toBe('admin.accounts.imageFormatParametersChanged')
    await wrapper.get('[data-testid="image-output-format-select"]').setValue('svg')
    await wrapper.get('[data-testid="image-svg-model"]').setValue('native-author')
    await wrapper.get('[data-testid="image-svg-reasoning"]').setValue('max')
    await wrapper.setProps({ account: free as any })
    await flushPromises()
    expect(wrapper.find('[data-testid="image-svg-fields"]').exists()).toBe(false)
    await wrapper.get('select').setValue('gpt-5')
    expect(await submitTest(wrapper)).toMatchObject({ mode: 'image', model_id: 'gpt-5', output_format: 'svg' })
    expect(await submitTest(wrapper)).not.toHaveProperty('svg')
    await wrapper.get('select').setValue('gpt-image-2')
    await wrapper.setProps({ account: paid as any })
    await flushPromises()
    expect(wrapper.get('[data-testid="image-svg-model"]').element).toHaveProperty('value', '')
    expect(wrapper.get('[data-testid="image-svg-reasoning"]').element).toHaveProperty('value', '')
    wrapper.unmount()
  })

  it.each([
    { model: 'alias', mapping: { alias: 'gpt-image-2' }, enabled: true },
    { model: 'gpt-image-2', mapping: { 'gpt-image-2': 'custom-drawing' }, enabled: true },
    { model: 'custom-drawing', declared: true, enabled: false },
    { model: 'gpt-image-2', type: 'oauth', enabled: false },
    { model: 'gpt-image-2', type: 'firefly', enabled: false },
    { model: 'gpt-image-2', upstream_protocol: 'excel', enabled: false },
    { model: 'gpt-image-2', capabilities: ['seedream', 'images_generations'], enabled: false },
    { model: 'gpt-image-2', mapping: { 'gpt-image-2': 'gemini-3.1-flash-image' }, enabled: false },
    { model: 'seedream-4.0', enabled: false }
  ].flatMap(testCase => ['image', 'image_responses'].map(mode => ({ ...testCase, mode }))))('新格式遵循原生 Images 路由：$model $type $mode $upstream_protocol', async ({ model, mapping, declared, mode, type, upstream_protocol, capabilities, enabled }) => {
    getAvailableModels.mockResolvedValue([{ id: model, display_name: model, ...(declared ? { capabilities: { images_generations: true } } : {}) }])
    const wrapper = mountModal({ id: 1, platform: 'openai', type: type || 'apikey', upstream_protocol, credentials: { model_mapping: mapping, openai_capabilities: capabilities } })
    await wrapper.setProps({ show: true })
    await flushPromises()
    if (mode) await wrapper.get('[data-testid="openai-image-api-mode"] select').setValue(mode)
    expect(wrapper.get('[data-testid="image-output-format-select"]').findAll('option').map(option => option.attributes('value'))).toEqual(enabled ? ['png', 'jpeg', 'webp', 'gif', 'svg'] : ['png', 'jpeg', 'webp'])
    if (enabled) {
      await wrapper.get('[data-testid="image-output-format-select"]').setValue('gif')
      expect(await submitTest(wrapper)).toMatchObject({ model_id: model, mode: mode || 'image', output_format: 'gif', frame_count: 9, frame_duration_ms: 200, image_upscale: false })
    }
    wrapper.unmount()
  })

  it.each(['image', 'image_responses'])('%s 仅原生 Responses 能力的账号阻止 GIF/SVG，并保留 PNG 测试', async mode => {
    getAvailableModels.mockResolvedValue([{ id: 'gpt-image-2', display_name: 'Image' }])
    const wrapper = mountModal({ id: 1, platform: 'openai', type: 'apikey', credentials: { openai_capabilities: ['chat_completions'] }, extra: { openai_responses_mode: 'force_responses', openai_responses_supported: true } })
    await wrapper.setProps({ show: true })
    await flushPromises()
    await wrapper.get('[data-testid="openai-image-api-mode"] select').setValue(mode)
    const format = wrapper.findAllComponents(Select).find(select => select.attributes('data-testid') === 'image-output-format-select')!
    expect(format.props('options').map((option: { value: string }) => option.value)).toEqual(['png', 'jpeg', 'webp'])
    for (const value of ['gif', 'svg']) {
      format.vm.$emit('update:modelValue', value)
      await flushPromises()
      expect(wrapper.get('[data-testid="image-format-error"]').text()).toBe('admin.accounts.imageFormatRouteUnavailable')
      const start = wrapper.findAll('button').find(button => button.text().includes('admin.accounts.startTest'))!
      expect(start.attributes('disabled')).toBeDefined()
      await start.trigger('click')
    }
    expect(fetch).not.toHaveBeenCalled()
    format.vm.$emit('update:modelValue', 'png')
    await flushPromises()
    expect(await submitTest(wrapper)).toMatchObject({ mode, output_format: 'png' })
    wrapper.unmount()
  })

  it.each(['image', 'image_responses'])('%s 仅 Images edits 能力需要参考图才提供 GIF，并保留原生 SVG 编辑限制', async mode => {
    mockImageReader()
    getAvailableModels.mockResolvedValue([{ id: 'gpt-image-2', display_name: 'Image' }])
    const wrapper = mountModal({ id: 1, platform: 'openai', type: 'apikey', credentials: { openai_capabilities: ['images_edits'] } })
    await wrapper.setProps({ show: true })
    await flushPromises()
    await wrapper.get('[data-testid="openai-image-api-mode"] select').setValue(mode)
    expect(wrapper.get('[data-testid="image-output-format-select"]').findAll('option').map(option => option.attributes('value'))).toEqual(['png', 'jpeg', 'webp'])
    await uploadImage(wrapper)
    await wrapper.get('[data-testid="image-output-format-select"]').setValue('gif')
    expect(await submitTest(wrapper)).toMatchObject({ mode, output_format: 'gif', image_data_url: imageDataURL })
    expect(wrapper.get('[data-testid="image-output-format-select"] option[value="svg"]').attributes('disabled')).toBeDefined()
    await wrapper.get('[data-testid="clear-image-upload"]').trigger('click')
    expect(await submitTest(wrapper)).toHaveProperty('output_format', 'png')
    expect(wrapper.get('[data-testid="image-format-notice"]').text()).toBe('admin.accounts.imageFormatRouteChanged')
    wrapper.unmount()
  })

  it('付费 OAuth 原生 Images 复用已接入型号与映射，提交 GIF 和 SVG 参数', async () => {
    getAvailableModels.mockResolvedValue(['alias', 'gpt-image-2.5-flare-2026-09-08', 'gpt-image-2.6-sunburst', 'gpt-image-1', 'gpt-image-3', 'gpt-image-2.6-flare-2026-09-08'].map(id => ({ id, display_name: id })))
    const wrapper = mountModal({ id: 1, platform: 'openai', type: 'oauth', credentials: { plan_type: ' Plus ', model_mapping: { alias: 'gpt-image-1.5' } } })
    await wrapper.setProps({ show: true })
    await flushPromises()
    const formats = () => wrapper.get('[data-testid="image-output-format-select"]').findAll('option').map(option => option.attributes('value'))
    expect(formats()).toEqual(['png', 'jpeg', 'webp', 'gif', 'svg'])
    await wrapper.get('[data-testid="image-output-format-select"]').setValue('gif')
    expect(await submitTest(wrapper)).toMatchObject({ model_id: 'alias', mode: 'image', output_format: 'gif', frame_count: 9, frame_duration_ms: 200, image_upscale: false })
    for (const model of ['gpt-image-2.5-flare-2026-09-08', 'gpt-image-2.6-sunburst']) {
      await wrapper.get('select').setValue(model)
      expect(formats()).toContain('svg')
    }
    await wrapper.get('[data-testid="image-output-format-select"]').setValue('svg')
    await wrapper.get('[data-testid="image-svg-model"]').setValue('permitted-author')
    expect(await submitTest(wrapper)).toMatchObject({ mode: 'image', output_format: 'svg', svg: { model: 'permitted-author' }, image_upscale: false })
    await wrapper.get('[data-testid="openai-image-api-mode"] select').setValue('image_responses')
    expect(formats()).toEqual(['png', 'jpeg', 'webp', 'gif', 'svg'])
    expect(await submitTest(wrapper)).toMatchObject({ mode: 'image_responses', output_format: 'svg', svg: { model: 'permitted-author' } })
    await wrapper.get('[data-testid="openai-image-api-mode"] select').setValue('image')
    for (const model of ['gpt-image-1', 'gpt-image-3', 'gpt-image-2.6-flare-2026-09-08']) {
      await wrapper.get('select').setValue(model)
      expect(formats()).toEqual(['png', 'jpeg', 'webp'])
    }
    wrapper.unmount()
  })

  it('OAuth 已有文本附件时仅保留静态格式，移除后恢复 GIF 和 SVG', async () => {
    mockImageReader()
    getAvailableModels.mockResolvedValue([{ id: 'gpt-image-2', display_name: 'Image' }])
    const wrapper = mountModal({ id: 1, platform: 'openai', type: 'oauth', credentials: { plan_type: 'plus' } })
    await wrapper.setProps({ show: true })
    await flushPromises()
    await uploadImage(wrapper, new File(['ABC'], 'notes.txt', { type: 'text/plain' }))
    expect(wrapper.get('[data-testid="image-output-format-select"]').findAll('option').map(option => option.attributes('value'))).toEqual(['png', 'jpeg', 'webp'])
    expect(await submitTest(wrapper)).toMatchObject({ output_format: 'png', text_files: [{ filename: 'notes.txt', file_data: 'data:text/plain;base64,QUJD' }] })
    await wrapper.get('[data-testid="remove-attachment"]').trigger('click')
    expect(wrapper.get('[data-testid="image-output-format-select"]').findAll('option').map(option => option.attributes('value'))).toEqual(['png', 'jpeg', 'webp', 'gif', 'svg'])
    await wrapper.get('[data-testid="image-output-format-select"]').setValue('svg')
    expect(await submitTest(wrapper)).not.toHaveProperty('text_files')
    wrapper.unmount()
  })

  it('OAuth 先选 GIF 后添加文本时明确拒绝，保留帧参数并继续支持参考图', async () => {
    const reader = mockImageReader()
    getAvailableModels.mockResolvedValue([{ id: 'gpt-image-2', display_name: 'Image' }])
    const wrapper = mountModal({ id: 1, platform: 'openai', type: 'oauth', credentials: { plan_type: 'plus' } })
    await wrapper.setProps({ show: true })
    await flushPromises()
    await wrapper.get('[data-testid="image-output-format-select"]').setValue('gif')
    await wrapper.get('[data-testid="image-frame-count"]').setValue(4)
    await wrapper.get('[data-testid="image-frame-duration"]').setValue(40)
    expect(wrapper.get('input[type="file"][accept^="image/"]').attributes('accept')).not.toContain('.txt')
    await uploadImage(wrapper, new File(['ABC'], 'notes.txt', { type: 'text/plain' }))
    expect(reader).not.toHaveBeenCalled()
    expect(wrapper.text()).toContain('admin.accounts.imageOAuthNativeNoText')
    expect(wrapper.find('[data-testid="test-attachment"]').exists()).toBe(false)
    await uploadImage(wrapper)
    const body = await submitTest(wrapper)
    expect(body).toMatchObject({ output_format: 'gif', frame_count: 4, frame_duration_ms: 40, image_data_url: imageDataURL })
    expect(body).not.toHaveProperty('text_files')
    wrapper.unmount()
  })

  it('OAuth 文本读取期间禁用新格式，迟到读取与格式变更冲突时保留草稿并阻止发送', async () => {
    const pendingReaders: FileReader[] = []
    vi.spyOn(FileReader.prototype, 'readAsDataURL').mockImplementation(function (this: FileReader) { pendingReaders.push(this) })
    getAvailableModels.mockResolvedValue([{ id: 'gpt-image-2', display_name: 'Image' }])
    const wrapper = mountModal({ id: 1, platform: 'openai', type: 'oauth', credentials: { plan_type: 'plus' } })
    await wrapper.setProps({ show: true })
    await flushPromises()
    await uploadImage(wrapper, new File(['ABC'], 'notes.txt', { type: 'text/plain' }))
    expect(wrapper.get('[data-testid="image-output-format-select"]').attributes('disabled')).toBeDefined()
    expect(wrapper.get('[data-testid="image-output-format-select"] option[value="gif"]').attributes('disabled')).toBeDefined()
    expect(wrapper.get('[data-testid="image-output-format-select"] option[value="svg"]').attributes('disabled')).toBeDefined()
    wrapper.findAllComponents(Select).find(select => select.attributes('data-testid') === 'image-output-format-select')!.vm.$emit('update:modelValue', 'gif')
    await flushPromises()
    Object.defineProperty(pendingReaders[0]!, 'result', { value: 'data:text/plain;base64,QUJD', configurable: true })
    pendingReaders[0]!.onload?.(new ProgressEvent('load') as ProgressEvent<FileReader>)
    await flushPromises()
    expect(wrapper.get('[data-testid="text-attachment-filename"]').text()).toBe('notes.txt')
    expect(wrapper.get('[data-testid="image-format-error"]').text()).toBe('admin.accounts.imageOAuthNativeNoText')
    expect(wrapper.find('[data-testid="image-gif-fields"]').exists()).toBe(true)
    const start = wrapper.findAll('button').find(item => item.text().includes('admin.accounts.startTest'))!
    expect(start.attributes('disabled')).toBeDefined()
    await start.trigger('click')
    expect(fetch).not.toHaveBeenCalled()
    await wrapper.get('[data-testid="clear-image-upload"]').trigger('click')
    const body = await submitTest(wrapper)
    expect(body).toMatchObject({ output_format: 'gif', frame_count: 9, frame_duration_ms: 200 })
    expect(body).not.toHaveProperty('text_files')
    wrapper.unmount()
  })

  it('APIKey 的 GIF 保持文本附件路径和格式参数', async () => {
    mockImageReader()
    getAvailableModels.mockResolvedValue([{ id: 'gpt-image-2', display_name: 'Image' }])
    const wrapper = mountModal({ id: 1, platform: 'openai', type: 'apikey' })
    await wrapper.setProps({ show: true })
    await flushPromises()
    await wrapper.get('[data-testid="image-output-format-select"]').setValue('gif')
    await uploadImage(wrapper, new File(['ABC'], 'notes.txt', { type: 'text/plain' }))
    expect(wrapper.get('[data-testid="image-output-format-select"]').findAll('option').map(option => option.attributes('value'))).toContain('svg')
    expect(await submitTest(wrapper)).toMatchObject({ output_format: 'gif', frame_count: 9, frame_duration_ms: 200, text_files: [{ filename: 'notes.txt', file_data: 'data:text/plain;base64,QUJD' }] })
    wrapper.unmount()
  })

  it.each([
    { route: 'native', plan: 'team', type: 'oauth', enabled: true },
    { route: 'WebBackend', plan: 'plus', type: 'web', enabled: true },
    { route: 'unsupported', plan: 'business', type: 'oauth', enabled: false }
  ])('图片格式选项遵循 $route 账号路线', async ({ plan, type, enabled }) => {
    getAvailableModels.mockResolvedValue([{ id: 'gpt-image-2', display_name: 'Image' }])
    const wrapper = mountModal({ id: 1, platform: 'openai', type, credentials: { plan_type: plan } })
    await wrapper.setProps({ show: true })
    await flushPromises()
    expect(wrapper.get('[data-testid="image-output-format-select"]').findAll('option').map(option => option.attributes('value'))).toEqual(enabled ? ['png', 'jpeg', 'webp', 'gif', 'svg'] : ['png', 'jpeg', 'webp'])
    wrapper.unmount()
  })

  it('切换不支持的模型后回退并清除 SVG 参数', async () => {
    getAvailableModels.mockResolvedValue(['gpt-image-2', 'gemini-3.1-flash-image', 'gpt-5'].map(id => ({ id, display_name: id })))
    const wrapper = mountModal({ id: 1, platform: 'openai', type: 'apikey' })
    await wrapper.setProps({ show: true })
    await flushPromises()
    await wrapper.get('[data-testid="image-output-format-select"]').setValue('svg')
    await wrapper.get('[data-testid="image-svg-model"]').setValue('author')
    await wrapper.get('select').setValue('gemini-3.1-flash-image')
    const compatible = await submitTest(wrapper)
    expect(compatible).toHaveProperty('output_format', 'png')
    expect(compatible).not.toHaveProperty('svg')
    expect(wrapper.get('[data-testid="image-format-notice"]').text()).toBe('admin.accounts.imageFormatRouteChanged')
    await wrapper.get('select').setValue('gpt-5')
    const text = await submitTest(wrapper)
    expect(text).not.toHaveProperty('output_format')
    expect(text).not.toHaveProperty('svg')
    wrapper.unmount()
  })

  it.each([
    { format: 'gif', mode: 'image', mime: 'image/gif', bytes: 'R0lGODlhAQABAIEAAP8AAAAAAAAAAAAAACH/C05FVFNDQVBFMi4wAwEAAAAh+QQAFAAAACwAAAAAAQABAAAIBAABBAQAIfkEARQAAQAsAAAAAAEAAQCBAAD/AAAAAAAAAAAACAQAAQQEADs=' },
    { format: 'svg', mode: 'image_responses', mime: 'image/svg+xml', bytes: 'PHN2ZyB4bWxucz0iaHR0cDovL3d3dy53My5vcmcvMjAwMC9zdmciPjwvc3ZnPg==' }
  ])('$mode $format 响应沿用 img 预览和原始文件下载', async ({ format, mime, bytes, mode }) => {
    getAvailableModels.mockResolvedValue([{ id: 'gpt-image-2', display_name: 'Image' }])
    const url = `data:${mime};base64,${bytes}`
    vi.mocked(fetch).mockResolvedValueOnce(createStreamResponse([
      `data: ${JSON.stringify({ type: 'image', image_url: url, mime_type: mime })}\n`,
      'data: {"type":"test_complete","success":true}\n'
    ]))
    const wrapper = mountModal({ id: 1, platform: 'openai', type: 'apikey' })
    await wrapper.setProps({ show: true })
    await flushPromises()
    await wrapper.get('[data-testid="openai-image-api-mode"] select').setValue(mode)
    await wrapper.get('[data-testid="image-output-format-select"]').setValue(format)
    await submitTest(wrapper)
    const images = wrapper.get('[data-testid="generated-images"]')
    expect(images.get('img').attributes('src')).toBe(url)
    expect(images.text()).toContain(mime)
    expect(images.get('[data-testid="image-download"]').attributes()).toMatchObject({ href: url, download: `account-test-image-1.${format}`, type: mime })
    expect(images.find('svg, object, iframe, canvas').exists()).toBe(false)
    await images.get('[data-testid="inline-image-stage"]').trigger('keydown.enter')
    const viewer = document.body.querySelector('[data-testid="image-viewer"]')!
    expect(viewer.querySelector('img')!.getAttribute('src')).toBe(url)
    expect(viewer.querySelector('svg, object, iframe, canvas')).toBeNull()
    wrapper.unmount()
  })

  it.each(['load', 'error'])('外链 SVG 图片 %s 后仍只在 img 中预览，不提供可导航的下载链接', async (event) => {
    getAvailableModels.mockResolvedValue([{ id: 'gpt-image-2', display_name: 'Image' }])
    const url = 'https://images.example.test/result.svg'
    vi.mocked(fetch).mockResolvedValueOnce(createStreamResponse([
      `data: ${JSON.stringify({ type: 'image', image_url: url, mime_type: 'image/svg+xml' })}\n`,
      'data: {"type":"test_complete","success":true}\n'
    ]))
    const wrapper = mountModal({ id: 1, platform: 'openai', type: 'apikey' })
    await wrapper.setProps({ show: true })
    await flushPromises()
    await wrapper.get('[data-testid="image-output-format-select"]').setValue('svg')
    await submitTest(wrapper)
    const images = wrapper.get('[data-testid="generated-images"]')
    await images.get('img').trigger(event)
    expect(images.get('img').attributes('src')).toBe(url)
    expect(images.find('[data-testid="image-download"], a, svg, object, iframe').exists()).toBe(false)
    await images.get('[data-testid="inline-image-stage"]').trigger('keydown.enter')
    const viewer = document.body.querySelector('[data-testid="image-viewer"]')!
    expect(viewer.querySelector('img')!.getAttribute('src')).toBe(url)
    expect(viewer.querySelector('a, svg, object, iframe')).toBeNull()
    expect(fetch).toHaveBeenCalledTimes(1)
    wrapper.unmount()
  })

  it.each([
    { model: 'paint', mapping: { paint: 'gpt-image-2.5-sunburst' }, extended: true },
    { model: 'paint-special', mapping: { 'paint*': 'gpt-image-2', 'paint-*': 'gpt-image-2.5-flare-2026-09-08' }, extended: true },
    { model: 'gpt-image-2.5-flare', mapping: { 'gpt-image-2.5-flare': 'gpt-image-2' }, extended: false },
    { model: 'gpt-image-2.5-sunburst', mapping: {}, extended: false, upstream_protocol: 'excel' }
  ])('扩展质量依据映射与协议 $model $upstream_protocol', async ({ model, mapping, extended, upstream_protocol }) => {
    getAvailableModels.mockResolvedValue([{ id: model, display_name: model }])
    const wrapper = mountModal({ id: 1, platform: 'openai', type: 'apikey', upstream_protocol, credentials: { model_mapping: mapping } })
    await wrapper.setProps({ show: true })
    await flushPromises()
    expect(wrapper.get('[data-testid="image-quality-select"]').findAll('option')).toHaveLength(extended ? 6 : 4)
    wrapper.unmount()
  })

  it.each([['image-quality-select', 'ultra'], ['image-output-format-select', 'bmp']])('非法参数 %s 阻止图片测试而不影响文本测试', async (testid, value) => {
    getAvailableModels.mockResolvedValue(['gpt-image-2', 'gpt-5'].map(id => ({ id, display_name: id })))
    const wrapper = mountModal({ id: 1, platform: 'openai', type: 'apikey' })
    await wrapper.setProps({ show: true })
    await flushPromises()
    wrapper.findAllComponents(Select).find(select => select.attributes('data-testid') === testid)!.vm.$emit('update:modelValue', value)
    await flushPromises()
    const button = wrapper.findAll('button').find(item => item.text().includes('admin.accounts.startTest'))!
    expect(button.attributes('disabled')).toBeDefined()
    await button.trigger('click')
    expect(fetch).not.toHaveBeenCalled()
    await wrapper.get('select').setValue('gpt-5')
    expect(await submitTest(wrapper)).not.toHaveProperty('quality')
    wrapper.unmount()
  })

  it('切换账号重置质量与格式', async () => {
    getAvailableModels.mockResolvedValue([{ id: 'gpt-image-2.5-flare', display_name: 'image' }])
    const wrapper = mountModal({ id: 1, platform: 'openai', type: 'apikey' })
    await wrapper.setProps({ show: true })
    await flushPromises()
    await wrapper.get('[data-testid="image-quality-select"]').setValue('max')
    await wrapper.get('[data-testid="image-output-format-select"]').setValue('webp')
    await wrapper.setProps({ account: { id: 2, platform: 'openai', type: 'apikey' } as any })
    await flushPromises()
    expect(await submitTest(wrapper)).toMatchObject({ quality: 'auto', output_format: 'png' })
    wrapper.unmount()
  })

  it('每张图片按自然尺寸显示，重复地址独立记录且重试与加载失败清除尺寸', async () => {
    getAvailableModels.mockResolvedValue([{ id: 'gpt-image-2', display_name: 'gpt-image-2' }])
    const wrapper = mountModal({ id: 1, platform: 'openai', type: 'apikey' })
    await wrapper.setProps({ show: true })
    await flushPromises()
    const response = () => createStreamResponse([
      'data: {"type":"image","image_url":"data:image/png;base64,QUJD","mime_type":"image/png"}\n',
      'data: {"type":"image","image_url":"data:image/png;base64,QUJD","mime_type":"image/png"}\n',
      'data: {"type":"test_complete","success":true}\n'
    ])
    vi.mocked(fetch).mockResolvedValueOnce(response())
    await submitTest(wrapper)
    const images = wrapper.findAll('img[alt^="test-image-"]')
    expect(wrapper.find('[data-testid="image-natural-size"]').exists()).toBe(false)
    for (const [index, image] of images.entries()) {
      Object.defineProperties(image.element, { naturalWidth: { value: 1024 + index * 1024 }, naturalHeight: { value: 1024 } })
      await image.trigger('load')
    }
    expect(wrapper.findAll('[data-testid="image-natural-size"]').map(item => item.text())).toEqual(['· 1024x1024', '· 2048x1024'])
    await images[0].trigger('error')
    expect(wrapper.findAll('[data-testid="image-natural-size"]')).toHaveLength(1)
    vi.mocked(fetch).mockResolvedValueOnce(response())
    await submitTest(wrapper)
    expect(wrapper.find('[data-testid="image-natural-size"]').exists()).toBe(false)
    await images[1].trigger('load')
    expect(wrapper.find('[data-testid="image-natural-size"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it.each(['image', 'image_responses'])('%s 图片尺寸默认 auto，支持快捷选择与自填并随请求提交', async (mode) => {
    getAvailableModels.mockResolvedValue(['gpt-image-2', 'gpt-5'].map(id => ({ id, display_name: id })))
    const wrapper = mountModal({ id: 1, platform: 'openai', type: 'apikey', upstream_protocol: 'excel' })
    await wrapper.setProps({ show: true })
    await flushPromises()
    await wrapper.get('[data-testid="openai-image-api-mode"] select').setValue(mode)
    expect((wrapper.get('[data-testid="image-size-input"]').element as HTMLInputElement).value).toBe('auto')
    expect(await submitTest(wrapper)).toMatchObject({ mode, image_size: 'auto' })
    await wrapper.get('[data-testid="image-size-input"]').setValue('2048x2048')
    await wrapper.get('[data-testid="image-size-tier-select"]').setValue('4K')
    expect(await submitTest(wrapper)).toMatchObject({ mode, image_size: '2880x2880' })
    await wrapper.get('[data-testid="image-size-input"]').setValue(' 3000x2000 ')
    expect(await submitTest(wrapper)).toMatchObject({ mode, image_size: '3000x2000' })
    await wrapper.get('select').setValue('gpt-5')
    expect(wrapper.find('[data-testid="image-size-field"]').exists()).toBe(false)
    expect(await submitTest(wrapper)).not.toHaveProperty('image_size')
    await wrapper.get('select').setValue('gpt-image-2')
    expect((wrapper.get('[data-testid="image-size-input"]').element as HTMLInputElement).value).toBe(' 3000x2000 ')
    await wrapper.setProps({ show: false })
    await wrapper.setProps({ show: true })
    await flushPromises()
    expect((wrapper.get('[data-testid="image-size-input"]').element as HTMLInputElement).value).toBe('auto')
    expect((wrapper.get('[data-testid="image-size-input"]').element as HTMLInputElement).value).toBe('auto')
    wrapper.unmount()
  })

  it.each(['', 'large', '0x1024', '1024X1024', '-1x1024', '1024x1.5'])('图片尺寸 %j 显示校验并阻止提交，文本模式仍可测试', async (size) => {
    getAvailableModels.mockResolvedValue(['gpt-image-2', 'gpt-5'].map(id => ({ id, display_name: id })))
    const wrapper = mountModal({ id: 1, platform: 'openai', type: 'apikey' })
    await wrapper.setProps({ show: true })
    await flushPromises()
    await wrapper.get('[data-testid="image-size-input"]').setValue(size)
    expect(wrapper.get('[data-testid="image-size-input"]').attributes('aria-invalid')).toBe('true')
    const button = wrapper.findAll('button').find(item => item.text().includes('admin.accounts.startTest'))!
    expect(button.attributes('disabled')).toBeDefined()
    await button.trigger('click')
    expect(fetch).not.toHaveBeenCalled()
    await wrapper.get('select').setValue('gpt-5')
    expect(await submitTest(wrapper)).not.toHaveProperty('image_size')
    wrapper.unmount()
  })

  it.each(['custom prompt', '', '   '])('OpenAI 协议和模型切换保留用户编辑的提示词 %j', async (prompt) => {
    mockImageReader()
    getAvailableModels.mockResolvedValue(['gpt-image-2', 'gpt-5'].map(id => ({ id, display_name: id })))
    const wrapper = mountModal({ id: 1, platform: 'openai', type: 'apikey' })
    await wrapper.setProps({ show: true })
    await flushPromises()
    await wrapper.get('textarea').setValue(prompt)
    await uploadImage(wrapper)
    await wrapper.get('[data-testid="openai-image-api-mode"] select').setValue('image_responses')
    expect(await submitTest(wrapper)).toMatchObject({ mode: 'image_responses', prompt: prompt.trim(), image_data_url: imageDataURL })
    await wrapper.get('select').setValue('gpt-5')
    await wrapper.get('select').setValue('gpt-image-2')
    expect((wrapper.get('textarea').element as HTMLTextAreaElement).value).toBe(prompt)
    wrapper.unmount()
  })

  it.each(['', '   '])('模型切回不覆盖主动清空的提示词 %j', async (prompt) => {
    getAvailableModels.mockResolvedValue(['gpt-image-2', 'gpt-5'].map(id => ({ id, display_name: id })))
    const wrapper = mountModal({ id: 1, platform: 'openai', type: 'apikey' })
    await wrapper.setProps({ show: true })
    await flushPromises()
    await wrapper.get('textarea').setValue(prompt)
    await wrapper.get('select').setValue('gpt-5')
    await wrapper.get('select').setValue('gpt-image-2')
    expect((wrapper.get('textarea').element as HTMLTextAreaElement).value).toBe(prompt)
    wrapper.unmount()
  })

  it('Grok 模式切换不覆盖自定义输入提示词', async () => {
    getAvailableModels.mockResolvedValue(['grok', 'grok-imagine', 'grok-imagine-video'].map(id => ({ id, display_name: id })))
    const wrapper = mountModal({ id: 1, platform: 'grok', type: 'oauth' })
    await wrapper.setProps({ show: true })
    await flushPromises()
    await wrapper.get('select').setValue('image')
    await wrapper.get('textarea').setValue('custom input')
    await wrapper.get('select').setValue('video')
    expect((wrapper.get('textarea').element as HTMLTextAreaElement).value).toBe('custom input')
    wrapper.unmount()
  })

  it('Grok 切换图片模型、视频及文本模式保留编辑草稿并按模式发送', async () => {
    mockImageReader()
    getAvailableModels.mockResolvedValue(['grok', 'grok-imagine', 'grok-imagine-edit', 'grok-imagine-video'].map(id => ({ id, display_name: id })))
    const wrapper = mountModal({ id: 1, platform: 'grok', type: 'oauth' })
    await wrapper.setProps({ show: true })
    await flushPromises()
    await wrapper.get('select').setValue('image')
    await wrapper.get('textarea').setValue('my Grok draft')
    await uploadImage(wrapper)
    await wrapper.findAll('select')[1].setValue('grok-imagine-edit')
    expect(await submitTest(wrapper)).toMatchObject({ mode: 'image', model_id: 'grok-imagine-edit', prompt: 'my Grok draft', image_data_url: imageDataURL })
    await wrapper.get('select').setValue('video')
    expect(await submitTest(wrapper)).toMatchObject({ mode: 'video', prompt: 'my Grok draft', image_data_url: imageDataURL })
    await wrapper.get('select').setValue('text')
    expect(await submitTest(wrapper)).toMatchObject({ mode: 'text', prompt: 'my Grok draft', image_data_url: imageDataURL })
    await wrapper.get('select').setValue('image')
    expect((wrapper.get('textarea').element as HTMLTextAreaElement).value).toBe('my Grok draft')
    expect(await submitTest(wrapper)).toHaveProperty('image_data_url', imageDataURL)
    wrapper.unmount()
  })

  it.each(['account', 'close', 'reopen', 'same-account'])('%s 按弹窗会话隔离草稿', async (action) => {
    mockImageReader()
    getAvailableModels.mockResolvedValue([{ id: 'imagen-4', display_name: 'Imagen' }])
    const account = { id: 1, name: 'Firefly', platform: 'openai', type: 'firefly' }
    const wrapper = mountModal(account)
    await wrapper.setProps({ show: true })
    await flushPromises()
    await wrapper.get('textarea').setValue('private draft')
    await uploadImage(wrapper)
    if (action === 'account') await wrapper.setProps({ account: { ...account, id: 2 } as any })
    if (action === 'same-account') await wrapper.setProps({ account: { ...account, name: 'Renamed' } as any })
    if (action === 'close') wrapper.findComponent(BaseDialog).vm.$emit('close')
    if (action === 'reopen') {
      await wrapper.setProps({ show: false })
      expect((wrapper.get('textarea').element as HTMLTextAreaElement).value).not.toBe('private draft')
      await wrapper.setProps({ show: true })
    }
    await flushPromises()
    const retained = action === 'same-account'
    expect((wrapper.get('textarea').element as HTMLTextAreaElement).value === 'private draft').toBe(retained)
    expect(wrapper.find('img[alt="admin.accounts.grok.uploadPreviewAlt"]').exists()).toBe(retained)
    if (action !== 'close') {
      const body = await submitTest(wrapper)
      if (retained) expect(body).toHaveProperty('image_data_url', imageDataURL)
      else {
        expect(body).not.toHaveProperty('image_data_url')
        expect(body.prompt).toBe('Generate a cute orange cat astronaut sticker on a clean pastel background.')
      }
    }
    wrapper.unmount()
  })

  it.each([
    ['openai', 'apikey', 'gpt-image-2', 'image'],
    ['openai', 'apikey', 'gpt-image-2', 'image_responses'],
    ['openai', 'oauth', 'gpt-image-2', 'image_responses'],
    ['openai', 'setup-token', 'gpt-image-2', 'image_responses'],
    ['openai', 'firefly', 'imagen-4', 'image'],
    ['openai', 'firefly', 'imagen-4', 'image_responses'],
    ['gemini', 'apikey', 'gemini-2.5-flash-image', undefined],
    ['gemini', 'oauth', 'gemini-2.5-flash-image', undefined],
    ['gemini', 'service_account', 'gemini-2.5-flash-image', undefined],
    ['antigravity', 'apikey', 'gemini-2.5-flash-image', undefined],
    ['grok', 'oauth', 'grok-imagine', 'image'],
    ['grok', 'oauth', 'grok-imagine-video', 'video']
  ])('%s %s %s %s 上传并提交参考图', async (platform, type, model, mode) => {
    mockImageReader()
    getAvailableModels.mockResolvedValue([{ id: model, display_name: model }])
    const wrapper = mountModal({ id: 1, name: 'Image', platform, type, status: 'active' })
    await wrapper.setProps({ show: true })
    await flushPromises()
    if (platform === 'grok') await wrapper.get('select').setValue(mode)
    if (platform === 'openai') await wrapper.get('[data-testid="openai-image-api-mode"] select').setValue(mode)
    await uploadImage(wrapper)
    expect(wrapper.get('img[alt="admin.accounts.grok.uploadPreviewAlt"]').attributes('src')).toBe(imageDataURL)
    expect(await submitTest(wrapper)).toMatchObject({ model_id: model, image_data_url: imageDataURL, ...(mode ? { mode } : {}) })
    wrapper.unmount()
  })

  it.each(['doubao-seedream-4-0-250828', 'seedream-4.0'])('Seedream %s supports direct and mapped image tests', async (model) => {
    for (const mapping of [undefined, { 'image-alias': model }, { 'image-*': model }]) {
      const selected = mapping ? 'image-alias' : model
      getAvailableModels.mockResolvedValue([{ id: selected, display_name: selected }])
      const wrapper = mountModal({ id: 1, platform: 'openai', type: 'apikey', credentials: { model_mapping: mapping } })
      await wrapper.setProps({ show: true })
      await flushPromises()
      expect(wrapper.find('input[type="file"]').exists()).toBe(true)
      for (const mode of ['image', 'image_responses']) {
        await wrapper.get('[data-testid="openai-image-api-mode"] select').setValue(mode)
        expect(await submitTest(wrapper)).toMatchObject({ model_id: selected, mode })
      }
      wrapper.unmount()
    }
  })

  it.each([
    'gemini-2.5-flash-image', 'gemini-2.5-flash-image-preview',
    'gemini-3-pro-image', 'gemini-3-pro-image-preview',
    'gemini-3.1-flash-image', 'gemini-3.1-flash-image-preview', 'gemini-3.1-flash-image-vip'
  ])('OpenAI apikey 兼容 Gemini 图片模型 %s', async (model) => {
    mockImageReader()
    for (const mapped of [false, true]) {
      const selected = mapped ? 'image-alias' : model
      getAvailableModels.mockResolvedValue([{ id: selected, display_name: selected }])
      const wrapper = mountModal({ id: 1, platform: 'openai', type: 'apikey', credentials: { model_mapping: mapped ? { [selected]: model } : {} } })
      await wrapper.setProps({ show: true })
      await flushPromises()
      for (const mode of ['image', 'image_responses']) {
        await wrapper.get('[data-testid="openai-image-api-mode"] select').setValue(mode)
        await uploadImage(wrapper)
        expect(await submitTest(wrapper)).toMatchObject({ model_id: selected, mode, ...(mode === 'image' ? { image_data_url: imageDataURL } : { image_data_urls: [imageDataURL, imageDataURL] }) })
      }
      wrapper.unmount()
    }
  })

  it.each(['gemini-2.5-flash', 'gemini-3-pro-preview', 'gemini-3.1-flash', 'gemini-3.1-flash-image-text', 'gemini-3-pro-image-vip', 'gpt-image', 'doubao-seedance-1-0', 'doubao-pro-32k', 'seedream'])('普通模型 %s 保持文本测试', async (model) => {
    for (const mapped of [false, true]) {
      const selected = mapped ? 'text-alias' : model
      getAvailableModels.mockResolvedValue([{ id: selected, display_name: selected }])
      const wrapper = mountModal({ id: 1, platform: 'openai', type: 'apikey', credentials: { model_mapping: mapped ? { [selected]: model } : {} } })
      await wrapper.setProps({ show: true })
      await flushPromises()
      expect(wrapper.find('[data-testid="openai-image-api-mode"]').exists()).toBe(false)
      expect(wrapper.get('textarea').attributes('label')).toBe('admin.accounts.testMessageLabel')
      expect(wrapper.find('input[type="file"]').exists()).toBe(true)
      expect(await submitTest(wrapper)).not.toHaveProperty('mode')
      wrapper.unmount()
    }
  })

  it.each(['images_generations', 'images_edits'])('仅 %s 能力账号保留 Responses 客户端入口', async (capability) => {
    getAvailableModels.mockResolvedValue([{ id: 'gpt-image-2', display_name: 'GPT Image' }])
    const wrapper = mountModal({ id: 1, name: 'Images only', platform: 'openai', type: 'apikey', credentials: { openai_capabilities: [capability] } })
    await wrapper.setProps({ show: true })
    await flushPromises()
    await wrapper.get('[data-testid="openai-image-api-mode"] select').setValue('image_responses')
    expect(await submitTest(wrapper)).toMatchObject({ mode: 'image_responses' })
  })

  it.each([
    [{ images_generations: true }, true],
    [{ images_edits: true }, true],
    [{ responses: true }, false],
    [{ images_edits: false, responses: true }, false]
  ])('自定义模型按声明的图片能力显示入口：%j', async (capabilities, expected) => {
    getAvailableModels.mockResolvedValue([{ id: 'custom-model', display_name: 'Custom', capabilities }])
    const wrapper = mountModal({ id: 1, platform: 'openai', type: 'apikey' })
    await wrapper.setProps({ show: true })
    await flushPromises()
    expect(wrapper.find('[data-testid="openai-image-api-mode"]').exists()).toBe(expected)
    expect(wrapper.find('input[type="file"]').exists()).toBe(true)
    expect(wrapper.get('textarea').attributes('label')).toBe(expected ? 'admin.accounts.imagePromptLabel' : 'admin.accounts.testMessageLabel')
  })

  it.each([
    { platform: 'gemini', type: 'apikey', model: 'gemini-3.1-flash-image', effective: 'gemini-3.1-flash-image' },
    { platform: 'antigravity', type: 'oauth', model: 'inherited-image', effective: 'gemini-3.1-flash-image' },
    { platform: 'antigravity', type: 'upstream', model: 'models/custom-art', mapping: { 'custom-*': 'gemini-3.1-flash-image' } },
    { platform: 'antigravity', type: 'apikey', model: 'art', mapping: { art: 'gemini-3.1-flash-image' } }
  ])('$platform $type $model 生图按显示顺序提交混合附件，纯文本附件沿用服务端默认提示词', async ({ platform, type, model, effective, mapping }) => {
    getAvailableModels.mockResolvedValue([effective
      ? geminiImageModel(model, ['1K', '2K'], geminiRatios, effective)
      : { id: model, display_name: model }])
    const wrapper = mountModal({ id: 1, platform, type, credentials: { model_mapping: mapping } })
    await wrapper.setProps({ show: true })
    await flushPromises()
    const input = wrapper.get('input[type="file"]')
    expect(input.attributes('accept').split(',')).toEqual(expect.arrayContaining(['image/png', 'image/jpeg', '.md', '.txt']))
    expect(input.attributes('multiple')).toBeDefined()
    expect(wrapper.text()).toContain('admin.accounts.attachments.label')
    const textarea = wrapper.get('textarea')
    expect(textarea.attributes('label')).toBe('admin.accounts.imagePromptLabel')
    expect(textarea.element.value).toBe('')
    const prompt = '  画一张贴纸\n保留这个格式  '
    const body = '\n中文说明 𠮷\n  offset text\t\n'
    await textarea.setValue(prompt)
    Object.defineProperty(input.element, 'files', { configurable: true, value: [
      new File(['first'], 'first.png', { type: 'image/png' }),
      new File([body], '说明.md', { type: 'text/markdown' }),
      new File(['other notes'], 'notes.txt', { type: 'text/plain' })
    ] })
    await input.trigger('change')
    await vi.waitFor(() => expect(attachmentNames(wrapper)).toEqual(['first.png', '说明.md', 'notes.txt']))
    await uploadImage(wrapper, new File(['second'], 'second.jpg', { type: 'image/jpeg' }))
    await vi.waitFor(() => expect(attachmentNames(wrapper)).toHaveLength(4))
    const draggable = wrapper.getComponent(VueDraggable)
    draggable.vm.$emit('update:modelValue', [...draggable.props('modelValue')!].reverse())
    await flushPromises()
    expect(attachmentNames(wrapper)).toEqual(['second.jpg', 'notes.txt', '说明.md', 'first.png'])
    const textFiles = [
      { filename: 'notes.txt', file_data: `data:text/plain;base64,${btoa('other notes')}` },
      { filename: '说明.md', file_data: `data:text/markdown;base64,${btoa(String.fromCharCode(...new TextEncoder().encode(body)))}` }
    ]
    const firstImage = `data:image/png;base64,${btoa('first')}`
    const secondImage = `data:image/jpeg;base64,${btoa('second')}`
    if (effective) {
      await wrapper.get('[data-testid="gemini-aspect-ratio-select"]').setValue('16:9')
      await wrapper.get('[data-testid="gemini-image-size-select"]').setValue('2K')
    }
    const baseRequest = { model_id: model, ...(effective ? { gemini_aspect_ratio: '16:9', gemini_image_size: '2K' } : {}) }
    expect(await submitTest(wrapper)).toEqual({ ...baseRequest, prompt: prompt.trim(), image_data_urls: [secondImage, firstImage], text_files: textFiles })
    expect(textarea.element.value).toBe(prompt)
    await wrapper.get('[data-testid="remove-attachment"]').trigger('click')
    expect(await submitTest(wrapper)).toEqual({ ...baseRequest, prompt: prompt.trim(), image_data_url: firstImage, text_files: textFiles })
    await wrapper.findAll('[data-testid="remove-attachment"]')[2]!.trigger('click')
    await textarea.setValue(' \n\t ')
    expect(await submitTest(wrapper)).toEqual({ ...baseRequest, prompt: '', text_files: textFiles })
    expect(attachmentNames(wrapper)).toEqual(['notes.txt', '说明.md'])
    await wrapper.get('[data-testid="clear-image-upload"]').trigger('click')
    expect(attachmentNames(wrapper)).toEqual([])
    expect(await submitTest(wrapper)).toEqual({ ...baseRequest, prompt: '' })
    wrapper.unmount()
  })

  it('Antigravity OAuth 支持图片上传并显示文本和图片结果', async () => {
    vi.mocked(fetch).mockResolvedValue(createStreamResponse([
      'data: {"type":"test_start","model":"gemini-2.0-flash"}\n',
      'data: {"type":"content","text":"Antigravity 回复"}\n',
      `data: ${JSON.stringify({ type: 'image', image_url: imageDataURL })}\n`,
      completeFrame
    ]))
    const wrapper = mountModal({ id: 1, platform: 'antigravity', type: 'oauth' })
    await wrapper.setProps({ show: true })
    await flushPromises()
    expect(wrapper.find('input[type="file"]').exists()).toBe(true)
    await submitTest(wrapper)
    expect(wrapper.text()).toContain('Antigravity 回复')
    expect(wrapper.get('[data-testid="generated-images"] img').attributes('src')).toBe(imageDataURL)
    expect(wrapper.text()).toContain('admin.accounts.testCompleted')
    expect(wrapper.find('[data-testid="test-error"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it('Antigravity OAuth 将上游空结果显示为失败', async () => {
    const error = '上游未返回可展示的文本或图片（finishReason=MAX_TOKENS）'
    vi.mocked(fetch).mockResolvedValue(createStreamResponse([
      `data: ${JSON.stringify({ type: 'error', error })}\n`,
      'data: {"type":"test_complete","success":false}\n'
    ]))
    const wrapper = mountModal({ id: 1, platform: 'antigravity', type: 'oauth' })
    await wrapper.setProps({ show: true })
    await flushPromises()
    await submitTest(wrapper)
    expect(wrapper.get('[data-testid="test-error"]').text()).toBe(error)
    expect(wrapper.text()).not.toContain('admin.accounts.testCompleted')
    wrapper.unmount()
  })

  it('Gemini 拒绝超过 6 MiB 的追加图片并保留原图', async () => {
    mockImageReader()
    const wrapper = mountModal()
    await wrapper.setProps({ show: true })
    await flushPromises()
    await uploadImage(wrapper)
    const file = new File(['x'], 'large.png', { type: 'image/png' })
    Object.defineProperty(file, 'size', { value: 6 * 1024 * 1024 + 1 })
    await uploadImage(wrapper, file)
    expect(wrapper.text()).toContain('admin.accounts.imageUploadTooLarge')
    expect(await submitTest(wrapper)).toHaveProperty('image_data_url', imageDataURL)
  })

  it.each(['remove', 'oversize', 'invalid', 'read-error', 'text', 'account', 'reopen'])('%s 按草稿生命周期处理参考图', async (action) => {
    const reader = mockImageReader()
    getAvailableModels.mockResolvedValue([
      { id: 'gpt-image-2', display_name: 'Image' },
      { id: 'gpt-5', display_name: 'Text' }
    ])
    const wrapper = mountModal({ id: 1, name: 'Image', platform: 'openai', type: 'oauth' })
    await wrapper.setProps({ show: true })
    await flushPromises()
    await uploadImage(wrapper)
    if (action === 'remove') await wrapper.get('[data-testid="clear-image-upload"]').trigger('click')
    if (action === 'oversize') {
      const file = new File(['x'], 'large.png', { type: 'image/png' })
      Object.defineProperty(file, 'size', { value: 6 * 1024 * 1024 + 1 })
      await uploadImage(wrapper, file)
      expect(wrapper.text()).toContain('admin.accounts.imageUploadTooLarge')
    }
    if (action === 'invalid') await uploadImage(wrapper, new File(['x'], 'file.pdf', { type: 'application/pdf' }))
    if (action === 'read-error') {
      reader.mockImplementationOnce(function (this: FileReader) {
        this.onerror?.(new ProgressEvent('error') as ProgressEvent<FileReader>)
      })
      await uploadImage(wrapper)
    }
    if (action === 'text') {
      await wrapper.get('select').setValue('gpt-5')
      await wrapper.findAll('select')[1].setValue('compact')
      expect(wrapper.find('input[type="file"]').exists()).toBe(false)
    }
    if (action === 'account') {
      await wrapper.setProps({ account: { id: 2, name: 'Other', platform: 'openai', type: 'oauth' } as any })
      await flushPromises()
    }
    if (action === 'reopen') {
      await wrapper.setProps({ show: false })
      await wrapper.setProps({ show: true })
      await flushPromises()
    }
    const preserved = ['oversize', 'invalid', 'read-error'].includes(action)
    expect(wrapper.find('img[alt="admin.accounts.grok.uploadPreviewAlt"]').exists()).toBe(preserved)
    const payload = await submitTest(wrapper)
    if (preserved) expect(payload).toHaveProperty('image_data_url', imageDataURL)
    else expect(payload).not.toHaveProperty('image_data_url')
  })

  it.each([
    ['image', 'load'], ['image', 'error'], ['text', 'load'], ['text', 'error']
  ])('%s 模式图片读取期间阻止立即提交，%s 后恢复按钮', async (mode, outcome) => {
    const readers: FileReader[] = []
    vi.spyOn(FileReader.prototype, 'readAsDataURL').mockImplementation(function (this: FileReader) { readers.push(this) })
    const wrapper = mountModal()
    await wrapper.setProps({ show: true })
    await flushPromises()
    if (mode === 'text') await wrapper.get('select').setValue('gemini-2.0-flash')
    const button = wrapper.findAll('button').find((item) => item.text().includes('admin.accounts.startTest'))!
    const input = wrapper.get('input[type="file"][accept^="image/"]')
    Object.defineProperty(input.element, 'files', { value: [new File(['ABC'], 'reference.png', { type: 'image/png' })], configurable: true })
    // Dispatch synchronously before Vue updates disabled: startTest must also guard the read.
    input.element.dispatchEvent(new Event('change'))
    button.element.dispatchEvent(new MouseEvent('click'))
    await flushPromises()
    expect(global.fetch).not.toHaveBeenCalled()
    expect(button.attributes('disabled')).toBeDefined()
    expect(wrapper.text()).toContain('common.loading')
    await button.trigger('click')
    expect(global.fetch).not.toHaveBeenCalled()
    const pendingReader = readers[0]
    if (outcome === 'load') {
      Object.defineProperty(pendingReader, 'result', { value: imageDataURL })
      pendingReader.onload?.(new ProgressEvent('load') as ProgressEvent<FileReader>)
    } else {
      pendingReader.onerror?.(new ProgressEvent('error') as ProgressEvent<FileReader>)
    }
    await flushPromises()
    expect(button.attributes('disabled')).toBeUndefined()
    expect(wrapper.text()).not.toContain('common.loading')
    const body = await submitTest(wrapper)
    if (outcome === 'load') expect(body.image_data_url).toBe(imageDataURL)
    else expect(body).not.toHaveProperty('image_data_url')
    wrapper.unmount()
  })

  it.each(['load', 'error'])('清除待处理读取后旧 %s 不覆盖新读取状态', async (outcome) => {
    const readers: FileReader[] = []
    vi.spyOn(FileReader.prototype, 'readAsDataURL').mockImplementation(function (this: FileReader) { readers.push(this) })
    const wrapper = mountModal()
    await wrapper.setProps({ show: true })
    await flushPromises()
    const button = wrapper.findAll('button').find((item) => item.text().includes('admin.accounts.startTest'))!
    await uploadImage(wrapper)
    await wrapper.get('[data-testid="clear-image-upload"]').trigger('click')
    expect(button.attributes('disabled')).toBeUndefined()
    await uploadImage(wrapper, new File(['NEW'], 'new.png', { type: 'image/png' }))
    if (outcome === 'load') {
      Object.defineProperty(readers[0], 'result', { value: 'data:image/png;base64,T0xE' })
      readers[0].onload?.(new ProgressEvent('load') as ProgressEvent<FileReader>)
    } else {
      readers[0].onerror?.(new ProgressEvent('error') as ProgressEvent<FileReader>)
    }
    await flushPromises()
    expect(button.attributes('disabled')).toBeDefined()
    expect(wrapper.find('img[alt="admin.accounts.grok.uploadPreviewAlt"]').exists()).toBe(false)
    expect(wrapper.text()).not.toContain('admin.accounts.grok.fileReadFailed')
    Object.defineProperty(readers[1], 'result', { value: imageDataURL })
    readers[1].onload?.(new ProgressEvent('load') as ProgressEvent<FileReader>)
    await flushPromises()
    expect(button.attributes('disabled')).toBeUndefined()
    expect(await submitTest(wrapper)).toHaveProperty('image_data_url', imageDataURL)
    wrapper.unmount()
  })

  it('读取期间切到文本模型仍阻止提交，读取完成后两个模式都发送附件草稿', async () => {
    const pendingReaders: FileReader[] = []
    vi.spyOn(FileReader.prototype, 'readAsDataURL').mockImplementation(function (this: FileReader) { pendingReaders.push(this) })
    const wrapper = mountModal()
    await wrapper.setProps({ show: true })
    await flushPromises()
    await uploadImage(wrapper)
    await wrapper.get('select').setValue('gemini-2.0-flash')
    const button = wrapper.findAll('button').find(item => item.text().includes('admin.accounts.startTest'))!
    expect(button.attributes('disabled')).toBeDefined()
    await button.trigger('click')
    expect(fetch).not.toHaveBeenCalled()
    Object.defineProperty(pendingReaders[0], 'result', { value: imageDataURL })
    pendingReaders[0].onload?.(new ProgressEvent('load') as ProgressEvent<FileReader>)
    await flushPromises()
    expect(await submitTest(wrapper)).toHaveProperty('image_data_url', imageDataURL)
    await wrapper.get('select').setValue('gemini-2.5-flash-image')
    expect(wrapper.get('img[alt="admin.accounts.grok.uploadPreviewAlt"]').attributes('src')).toBe(imageDataURL)
    expect(await submitTest(wrapper)).toHaveProperty('image_data_url', imageDataURL)
    wrapper.unmount()
  })

  it.each(['account', 'close', 'reopen', 'unmount'])('Gemini %s 保留已完成附件并隔离迟到的图片读取', async (action) => {
    const readers: FileReader[] = []
    const reader = mockImageReader()
    const wrapper = mountModal()
    await wrapper.setProps({ show: true })
    await flushPromises()
    await uploadImage(wrapper)
    reader.mockImplementation(function (this: FileReader) { readers.push(this) })
    await uploadImage(wrapper, new File(['pending'], 'pending.png', { type: 'image/png' }))
    if (action === 'account') await wrapper.setProps({ account: { id: 99, platform: 'gemini', type: 'apikey' } as any })
    if (action === 'close') wrapper.findComponent(BaseDialog).vm.$emit('close')
    if (action === 'reopen') {
      await wrapper.setProps({ show: false })
      await wrapper.setProps({ show: true })
    }
    if (action === 'unmount') wrapper.unmount()
    await flushPromises()
    Object.defineProperty(readers[0], 'result', { value: 'data:image/png;base64,TkVX' })
    readers[0].onload?.(new ProgressEvent('load') as ProgressEvent<FileReader>)
    await flushPromises()
    if (action !== 'unmount') {
      expect(attachmentNames(wrapper)).toEqual(['reference.png'])
      expect(wrapper.get('img[alt="admin.accounts.grok.uploadPreviewAlt"]').attributes('src')).toBe(imageDataURL)
      const request = await submitTest(wrapper)
      expect(request).toHaveProperty('image_data_url', imageDataURL)
      expect(request).not.toHaveProperty('image_data_urls')
      wrapper.unmount()
    }
  })

  it.each(['account', 'reopen'])('%s 后待处理音频读取不能进入新会话请求', async (action) => {
    const readers: FileReader[] = []
    vi.spyOn(FileReader.prototype, 'readAsDataURL').mockImplementation(function (this: FileReader) { readers.push(this) })
    getAvailableModels.mockResolvedValue([{ id: 'grok', display_name: 'Grok' }])
    const account = { id: 1, platform: 'grok', type: 'oauth' }
    const wrapper = mountModal(account)
    await wrapper.setProps({ show: true })
    await flushPromises()
    await wrapper.get('select').setValue('stt')
    const input = wrapper.get('input[type="file"][accept^="audio/"]')
    Object.defineProperty(input.element, 'files', { value: [new File(['audio'], 'voice.wav', { type: 'audio/wav' })] })
    await input.trigger('change')
    if (action === 'account') await wrapper.setProps({ account: { ...account, id: 2 } as any })
    else {
      await wrapper.setProps({ show: false })
      await wrapper.setProps({ show: true })
    }
    await flushPromises()
    await wrapper.get('select').setValue('stt')
    Object.defineProperty(readers[0], 'result', { value: 'data:audio/wav;base64,T0xE' })
    readers[0].onload?.(new ProgressEvent('load') as ProgressEvent<FileReader>)
    await flushPromises()
    expect(await submitTest(wrapper)).not.toHaveProperty('audio_data_url')
    wrapper.unmount()
  })

  it('模型切换取消旧流并隔离迟到的文本和图片事件', async () => {
    let resolveRead!: (value: { done: boolean; value: Uint8Array }) => void
    const cancel = vi.fn()
    vi.mocked(fetch).mockResolvedValueOnce({
      ok: true,
      body: { getReader: () => ({
        read: vi.fn(() => new Promise(resolve => { resolveRead = resolve })),
        cancel
      }) }
    } as unknown as Response)
    const wrapper = mountModal()
    await wrapper.setProps({ show: true })
    await flushPromises()
    await wrapper.get('textarea').setValue('keep input')
    await submitTest(wrapper)
    const signal = vi.mocked(fetch).mock.calls.at(-1)![1]!.signal!
    // Programmatic selection also exercises invalidation while the UI is disabled.
    wrapper.findAllComponents(Select).find(select => select.attributes('value-key') === 'id')!.vm.$emit('update:modelValue', 'gemini-2.5-flash-image')
    await flushPromises()
    expect(signal.aborted).toBe(true)
    resolveRead({ done: false, value: new TextEncoder().encode(
      'data: {"type":"content","text":"stale output"}\ndata: {"type":"image","image_url":"data:image/png;base64,T0xE"}\n'
    ) })
    await flushPromises()
    expect(cancel).toHaveBeenCalledOnce()
    expect(wrapper.text()).not.toContain('stale output')
    expect(wrapper.find('img[src="data:image/png;base64,T0xE"]').exists()).toBe(false)
    expect((wrapper.get('textarea').element as HTMLTextAreaElement).value).toBe('keep input')
    expect(await submitTest(wrapper)).toMatchObject({ model_id: 'gemini-2.5-flash-image', prompt: 'keep input' })
    wrapper.unmount()
  })

  it.each(['openai', 'gemini'])('%s 接受恰好 6 MiB 并展示专属提示', async (platform) => {
    mockImageReader()
    getAvailableModels.mockResolvedValue([{ id: platform === 'openai' ? 'gpt-image-2' : 'gemini-2.5-flash-image', display_name: 'Image' }])
    const wrapper = mountModal({ id: 1, platform, type: 'apikey' })
    await wrapper.setProps({ show: true })
    await flushPromises()
    const file = new File(['x'], 'limit.png', { type: 'image/png' })
    Object.defineProperty(file, 'size', { value: 6 * 1024 * 1024 })
    await uploadImage(wrapper, file)
    expect(wrapper.text()).toContain('admin.accounts.imageUploadHint')
    expect(await submitTest(wrapper)).toHaveProperty('image_data_url', imageDataURL)
  })

  it('测试弹窗使用 640px 最大宽度，其他普通弹窗保持默认宽度', () => {
    const global = { stubs: { teleport: true, Icon: true } }
    const wrapper = mount(AccountTestModal, { props: { show: true, account: null }, global })
    const standard = mount(BaseDialog, { props: { show: true, title: 'Standard' }, global })
    try {
      expect((wrapper.get('.modal-content').element as HTMLElement).style.maxWidth).toBe('640px')
      expect(standard.get('.modal-content').classes()).toContain('max-w-lg')
      expect((standard.get('.modal-content').element as HTMLElement).style.maxWidth).toBe('')
    } finally {
      wrapper.unmount()
      standard.unmount()
    }
  })

  it.each(['text', 'image'])('%s 测试按事件顺序分隔路由、状态和连续流式文本', async (mode) => {
    getAvailableModels.mockResolvedValue([{ id: mode === 'image' ? 'gpt-image-2' : 'gpt-4o', display_name: 'Test' }])
    const encode = (event: unknown) => new TextEncoder().encode(`data: ${JSON.stringify(event)}\n`)
    const requestEndpoint = mode === 'image' ? '/v1/responses' : '/v1/chat/completions'
    const upstreamEndpoint = mode === 'image' ? '/backend-api/f/conversation' : '/v1/chat/completions'
    const events = [
      { type: 'test_start', model: mode === 'image' ? 'gpt-image-2' : 'gpt-4o' },
      { type: 'status', text: `请求协议: ${requestEndpoint}` },
      { type: 'status', text: `上游协议: ${upstreamEndpoint}` },
      { type: 'content', text: '准备' },
      { type: 'content', text: '生成图片' },
      { type: 'status', text: '生成图片中' },
      { type: 'status', text: '等待结果' },
      { type: 'content', text: '\nhello' },
      { type: 'content', text: ' world' }
    ]
    const read = vi.fn()
    for (const event of events) {
      read.mockResolvedValueOnce({ done: false, value: encode(event) })
    }
    let finish!: (value: { done: false; value: Uint8Array }) => void
    read.mockImplementationOnce(() => new Promise(resolve => { finish = resolve })).mockResolvedValue({ done: true })
    global.fetch = vi.fn().mockResolvedValue({ ok: true, body: { getReader: () => ({ read }) } })
    const wrapper = mountModal({ id: 1, platform: 'openai', type: 'apikey' })
    await wrapper.setProps({ show: true })
    await flushPromises()
    await submitTest(wrapper)
    const lines = () => wrapper.findAll('div.whitespace-pre-wrap').map(line => line.text())
    const expected = [
      `请求协议: ${requestEndpoint}`,
      `上游协议: ${upstreamEndpoint}`,
      '准备生成图片',
      '生成图片中',
      '等待结果'
    ]
    if (mode === 'image') {
      expect(wrapper.get('[data-testid="image-test-protocols"]').findAll('div').map(line => line.text())).toEqual(expected.slice(0, 2))
    }
    const progress = mode === 'image' ? expected.slice(2) : expected
    expect(lines().slice(-progress.length - 1)).toEqual([...progress, 'hello world_'])
    finish({ done: false, value: encode({ type: 'test_complete', success: true }) })
    await flushPromises()
    expect(lines().slice(-progress.length - 1)).toEqual([...progress, 'hello world'])
    expect(wrapper.find('[data-testid="streaming-content"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it.each([false, true])('阶段耗时续写所属行且协议固定相邻显示：%s', async (interleaved) => {
    getAvailableModels.mockResolvedValue([{ id: 'gpt-image-2', display_name: 'Image' }])
    const encode = (event: unknown) => new TextEncoder().encode(`data: ${JSON.stringify(event)}\n`)
    const events = [
      { type: 'test_start', model: 'gpt-image-2' },
      { type: 'status', text: '请求协议: /v1/responses' },
      { type: 'content', text: '正在构建生成请求…' },
      ...(interleaved ? [
        { type: 'status', text: '上游协议: /basispoints/api/images/generations' },
        { type: 'status', text: '独立路由日志' }
      ] : []),
      { type: 'content', text: ' 耗时: 4ms' },
      { type: 'content', text: '\n正在提交生成任务…' },
      { type: 'content', text: ' 耗时: 0ms' },
      { type: 'content', text: '\n正在等待生成结果…' }
    ]
    const read = vi.fn()
    for (const event of events) read.mockResolvedValueOnce({ done: false, value: encode(event) })
    let finish!: (value: { done: false; value: Uint8Array }) => void
    read.mockImplementationOnce(() => new Promise(resolve => { finish = resolve })).mockResolvedValue({ done: true })
    vi.mocked(fetch).mockResolvedValueOnce({ ok: true, body: { getReader: () => ({ read }) } } as unknown as Response)
    const wrapper = mountModal({ id: 1, platform: 'openai', type: 'apikey' })
    await wrapper.setProps({ show: true })
    await flushPromises()
    await submitTest(wrapper)
    const protocols = wrapper.get('[data-testid="image-test-protocols"]')
    expect(protocols.findAll('div').map(line => line.text())).toEqual([
      '请求协议: /v1/responses',
      ...(interleaved ? ['上游协议: /basispoints/api/images/generations'] : [])
    ])
    const lines = () => wrapper.findAll('div.whitespace-pre-wrap').map(line => line.text())
    const responseIndex = lines().indexOf('admin.accounts.response')
    expect(responseIndex).toBeGreaterThan(0)
    expect(lines().slice(responseIndex, responseIndex + (interleaved ? 3 : 2))).toEqual([
      'admin.accounts.response',
      '请求协议: /v1/responses',
      ...(interleaved ? ['上游协议: /basispoints/api/images/generations'] : [])
    ])
    expect(protocols.element.previousElementSibling?.textContent?.trim()).toBe('admin.accounts.response')
    expect(protocols.element.nextElementSibling?.textContent).toContain('正在构建生成请求… 耗时: 4ms')
    const stageText = '正在构建生成请求… 耗时: 4ms'
    const remaining = '正在提交生成任务… 耗时: 0ms\n正在等待生成结果…'
    const expected = interleaved
      ? [stageText, '独立路由日志', remaining]
      : [`${stageText}\n${remaining}`]
    expect(lines().slice(-expected.length)).toEqual([...expected.slice(0, -1), `${expected.at(-1)}_`])
    finish({ done: false, value: encode({ type: 'test_complete', success: true }) })
    await flushPromises()
    expect(lines().slice(-expected.length)).toEqual(expected)
    await wrapper.get('button[title="admin.accounts.copyOutput"]').trigger('click')
    expect(copyToClipboard).toHaveBeenLastCalledWith(lines().join('\n'), 'admin.accounts.outputCopied')
    wrapper.unmount()
  })

  it('上游协议异步到达后插入响应标题与已有进度之间', async () => {
    getAvailableModels.mockResolvedValue([{ id: 'gpt-image-2', display_name: 'Image' }])
    const encode = (events: unknown[]) => new TextEncoder().encode(events.map(event => `data: ${JSON.stringify(event)}\n`).join(''))
    let deliverUpstream!: (value: { done: false; value: Uint8Array }) => void
    const read = vi.fn()
      .mockResolvedValueOnce({ done: false, value: encode([
        { type: 'test_start', model: 'gpt-image-2' },
        { type: 'status', text: '请求协议: /v1/responses' },
        { type: 'content', text: '正在构建生成请求…' }
      ]) })
      .mockImplementationOnce(() => new Promise(resolve => { deliverUpstream = resolve }))
      .mockResolvedValue({ done: true })
    vi.mocked(fetch).mockResolvedValueOnce({ ok: true, body: { getReader: () => ({ read }) } } as unknown as Response)
    const wrapper = mountModal({ id: 1, platform: 'openai', type: 'apikey' })
    await wrapper.setProps({ show: true })
    await flushPromises()
    await submitTest(wrapper)
    const protocols = wrapper.get('[data-testid="image-test-protocols"]')
    expect(protocols.element.previousElementSibling?.textContent?.trim()).toBe('admin.accounts.response')
    expect(protocols.findAll('div').map(line => line.text())).toEqual(['请求协议: /v1/responses'])
    expect(protocols.element.nextElementSibling?.textContent).toContain('正在构建生成请求…')
    deliverUpstream({ done: false, value: encode([
      { type: 'status', text: '上游协议: /basispoints/api/images/generations' },
      { type: 'content', text: ' 耗时: 4ms' },
      { type: 'test_complete', success: true }
    ]) })
    await flushPromises()
    expect(protocols.element.previousElementSibling?.textContent?.trim()).toBe('admin.accounts.response')
    expect(protocols.findAll('div').map(line => line.text())).toEqual([
      '请求协议: /v1/responses', '上游协议: /basispoints/api/images/generations'
    ])
    expect(protocols.element.nextElementSibling?.textContent?.trim()).toBe('正在构建生成请求… 耗时: 4ms')
    await wrapper.get('button[title="admin.accounts.copyOutput"]').trigger('click')
    expect(copyToClipboard).toHaveBeenLastCalledWith(expect.stringContaining(
      'admin.accounts.response\n请求协议: /v1/responses\n上游协议: /basispoints/api/images/generations\n正在构建生成请求… 耗时: 4ms'
    ), 'admin.accounts.outputCopied')
    wrapper.unmount()
  })

  it('图片协议采用首个实际上游，重试与切换账号清空协议区', async () => {
    getAvailableModels.mockResolvedValue([{ id: 'gpt-image-2', display_name: 'Image' }])
    const wrapper = mountModal({ id: 1, platform: 'openai', type: 'apikey' })
    await wrapper.setProps({ show: true })
    await flushPromises()
    const events = [
      { type: 'test_start', model: 'gpt-image-2' },
      { type: 'status', text: '请求协议: /v1/responses' },
      { type: 'content', text: '正在构建生成请求…' },
      { type: 'status', text: '上游协议: /basispoints/api/images/generations' },
      { type: 'content', text: ' 耗时: 4ms\n正在提交生成任务…' },
      { type: 'status', text: '上游协议: /v1/images/generations' },
      { type: 'content', text: ' 耗时: 0ms' },
      { type: 'test_complete', success: false, error: 'retry' }
    ]
    vi.mocked(fetch).mockResolvedValueOnce(createStreamResponse(events.map(event => `data: ${JSON.stringify(event)}\n`)))
    await submitTest(wrapper)
    const protocols = () => wrapper.get('[data-testid="image-test-protocols"]').findAll('div').map(line => line.text())
    expect(protocols()).toEqual(['请求协议: /v1/responses', '上游协议: /basispoints/api/images/generations'])
    expect(wrapper.findAll('div.text-green-300').map(line => line.text())).toEqual([
      '正在构建生成请求… 耗时: 4ms\n正在提交生成任务… 耗时: 0ms'
    ])
    await wrapper.get('button[title="admin.accounts.copyOutput"]').trigger('click')
    expect(copyToClipboard).toHaveBeenLastCalledWith(expect.stringContaining(
      '请求协议: /v1/responses\n上游协议: /basispoints/api/images/generations'
    ), 'admin.accounts.outputCopied')
    vi.mocked(fetch).mockResolvedValueOnce(createStreamResponse([
      'data: {"type":"test_start","model":"gpt-image-2"}\n',
      'data: {"type":"status","text":"请求协议: /v1/images/edits"}\n',
      'data: {"type":"test_complete","success":false,"error":"before upstream"}\n'
    ]))
    await submitTest(wrapper)
    expect(protocols()).toEqual(['请求协议: /v1/images/edits'])
    expect(wrapper.text()).not.toContain('/basispoints/api/images/generations')
    expect(wrapper.text()).not.toContain('正在构建生成请求')
    await wrapper.setProps({ account: { id: 2, platform: 'openai', type: 'apikey' } as any })
    await flushPromises()
    expect(wrapper.find('[data-testid="image-test-protocols"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it('独立日志之间的真实正文增量保留半行、段落与缩进', async () => {
    const events = [
      { type: 'content', text: 'hello' },
      { type: 'status', text: '上游协议: /v1/responses' },
      { type: 'content', text: ' world' },
      { type: 'status', text: '等待结果' },
      { type: 'content', text: '!\n\nparagraph\n```\n  code\n```' },
      { type: 'test_complete', success: true }
    ]
    vi.mocked(fetch).mockResolvedValueOnce(createStreamResponse(events.map(event => `data: ${JSON.stringify(event)}\n`)))
    const wrapper = mountModal()
    await wrapper.setProps({ show: true })
    await flushPromises()
    await submitTest(wrapper)
    const lines = wrapper.findAll('div.whitespace-pre-wrap')
    expect(lines.slice(-4).map(line => line.text())).toEqual([
      'hello world!', '上游协议: /v1/responses', '等待结果', 'paragraph\n```\n  code\n```'
    ])
    expect(lines.at(-1)!.element.textContent).toContain('\nparagraph\n```\n  code\n```')
    wrapper.unmount()
  })

  it.each([false, true])('缺少完成事件的 EOF 归档正文并清除开放行：%s', async (interrupted) => {
    const events = [
      { type: 'content', text: '未结束阶段…' },
      ...(interrupted ? [{ type: 'status', text: '上游协议日志' }] : [])
    ]
    vi.mocked(fetch).mockResolvedValueOnce(createStreamResponse(events.map(event => `data: ${JSON.stringify(event)}\n`)))
    const wrapper = mountModal()
    await wrapper.setProps({ show: true })
    await flushPromises()
    await submitTest(wrapper)
    expect(wrapper.find('[data-testid="streaming-content"]').exists()).toBe(false)
    expect(wrapper.findAll('div.text-green-300').map(line => line.text())).toContain('未结束阶段…')
    expect((wrapper.vm as unknown as { interruptedContentIndex: number | null }).interruptedContentIndex).toBeNull()
    if (interrupted) expect(wrapper.text()).toContain('上游协议日志')
    wrapper.unmount()
  })

  it('失败重试清除被日志打断的半行归属', async () => {
    const wrapper = mountModal()
    await wrapper.setProps({ show: true })
    await flushPromises()
    vi.mocked(fetch).mockResolvedValueOnce(createStreamResponse([
      'data: {"type":"content","text":"旧阶段…"}\n',
      'data: {"type":"status","text":"旧协议日志"}\n'
    ]))
    await submitTest(wrapper)
    expect(wrapper.text()).toContain('旧阶段…')
    vi.mocked(fetch).mockResolvedValueOnce(createStreamResponse([
      'data: {"type":"content","text":"新阶段…"}\n',
      'data: {"type":"status","text":"新协议日志"}\n',
      'data: {"type":"content","text":" 耗时: 7ms"}\n',
      'data: {"type":"test_complete","success":true}\n'
    ]))
    await submitTest(wrapper)
    expect(wrapper.findAll('div.whitespace-pre-wrap').slice(-2).map(line => line.text())).toEqual([
      '新阶段… 耗时: 7ms', '新协议日志'
    ])
    expect(wrapper.text()).not.toContain('旧阶段')
    expect(wrapper.text()).not.toContain('旧协议')
    wrapper.unmount()
  })

  it('流式及完成态均保留进度单行分隔、原始段落和代码换行', async () => {
    const chunks = [
      '准备请求\n',
      '正在准备', '\n准备会话', ' 耗时: 12ms', '\n正在上传',
      '\n\nfirst\n\nsecond\n```\n  code\n\n  more\n```\n',
      'longword'.repeat(40)
    ]
    const text = chunks.join('')
    let finish: ((value: { done: false; value: Uint8Array }) => void) | undefined
    const encode = (event: unknown) => new TextEncoder().encode(`data: ${JSON.stringify(event)}\n`)
    const read = vi.fn().mockResolvedValueOnce({ done: false, value: encode({ type: 'status', text: 'Responses → images/edits' }) })
    for (const chunk of chunks) {
      read.mockResolvedValueOnce({ done: false, value: encode({ type: 'content', text: chunk }) })
    }
    read.mockImplementationOnce(() => new Promise((resolve) => { finish = resolve })).mockResolvedValue({ done: true })
    global.fetch = vi.fn().mockResolvedValue({ ok: true, body: { getReader: () => ({ read }) } })
    const wrapper = mountModal()
    await wrapper.setProps({ show: true })
    await flushPromises()
    await submitTest(wrapper)
    const streaming = wrapper.get('[data-testid="streaming-content"]')
    expect(streaming.element.textContent).toContain(text)
    expect(streaming.classes()).toEqual(expect.arrayContaining(['whitespace-pre-wrap', 'break-words', '[overflow-wrap:anywhere]']))
    finish!({ done: false, value: encode({ type: 'test_complete', success: true }) })
    await flushPromises()
    const completed = wrapper.findAll('div.text-green-300').find((item) => item.element.textContent?.trim() === text)!
    expect(completed.exists()).toBe(true)
    expect(completed.classes()).toEqual(expect.arrayContaining(['whitespace-pre-wrap', 'break-words', '[overflow-wrap:anywhere]']))
    expect(wrapper.text()).toContain('Responses → images/edits')
  })

  it('gemini 图片模型测试会携带提示词并渲染图片预览', async () => {
    const wrapper = mountModal()
    await wrapper.setProps({ show: true })
    await flushPromises()

    const promptInput = wrapper.find('textarea.textarea-stub')
    expect(promptInput.exists()).toBe(true)
    await promptInput.setValue('draw a tiny orange cat astronaut')

    const buttons = wrapper.findAll('button')
    const startButton = buttons.find((button) => button.text().includes('admin.accounts.startTest'))
    expect(startButton).toBeTruthy()

    await startButton!.trigger('click')
    await flushPromises()
    await flushPromises()

    expect(global.fetch).toHaveBeenCalledTimes(1)
    const [, request] = (global.fetch as any).mock.calls[0]
    expect(JSON.parse(request.body)).toEqual({
      model_id: 'gemini-3.1-flash-image',
      prompt: 'draw a tiny orange cat astronaut',
      gemini_aspect_ratio: '1:1'
    })

    const preview = wrapper.find('img[alt="test-image-1"]')
    expect(preview.exists()).toBe(true)
    expect(preview.attributes('src')).toBe('data:image/png;base64,QUJD')
  })

  it('grok 账号测试默认选择 Grok 模型', async () => {
    getAvailableModels.mockResolvedValue([
      { id: 'grok-4.3', display_name: 'Grok 4.3' },
      { id: 'grok-build-0.1', display_name: 'Grok Build 0.1' }
    ])
    global.fetch = vi.fn().mockResolvedValue(
      createStreamResponse([
        'data: {"type":"test_start","model":"grok-4.3"}\n',
        'data: {"type":"content","text":"ok"}\n',
        'data: {"type":"test_complete","success":true}\n'
      ])
    ) as any

    const wrapper = mountModal({
      id: 13,
      name: 'Grok Account',
      platform: 'grok',
      type: 'oauth',
      status: 'active'
    })
    await wrapper.setProps({ show: true })
    await flushPromises()

    const buttons = wrapper.findAll('button')
    const startButton = buttons.find((button) => button.text().includes('admin.accounts.startTest'))
    expect(startButton).toBeTruthy()

    await startButton!.trigger('click')
    await flushPromises()

    expect(global.fetch).toHaveBeenCalledTimes(1)
    const [, request] = (global.fetch as any).mock.calls[0]
    expect(JSON.parse(request.body)).toEqual({
      model_id: 'grok-4.3',
      prompt: '',
      mode: 'text'
    })
  })

  it('所有 OpenAI 生图账号都展示 Images API 与 Responses API 选择', async () => {
    const accounts = [
      { id: 81, name: 'OpenAI OAuth Image', platform: 'openai', type: 'oauth', status: 'active' },
      { id: 82, name: 'OpenAI API Key Image', platform: 'openai', type: 'apikey', status: 'active' },
      { id: 83, name: 'OpenAI FireFly Image', platform: 'openai', type: 'firefly', status: 'active' },
      {
        id: 84,
        name: 'OpenAI Backend Image',
        platform: 'openai',
        type: 'oauth',
        status: 'active',
        extra: { openai_oauth_web_backend_enabled: true }
      }
    ]

    for (const account of accounts) {
      getAvailableModels.mockResolvedValueOnce([
        {
          id: account.type === 'firefly' ? 'imagen-4' : 'gpt-image-2',
          display_name: account.type === 'firefly' ? 'Imagen 4' : 'GPT Image 2'
        }
      ])
      const wrapper = mountModal(account)
      await wrapper.setProps({ show: true })
      await flushPromises()

      const protocolSelect = wrapper.get('[data-testid="openai-image-api-mode"] select')
      expect(protocolSelect.text()).toContain('admin.accounts.openai.imageTestProtocolImages')
      expect(protocolSelect.text()).toContain('admin.accounts.openai.imageTestProtocolResponses')
      expect(wrapper.text()).not.toContain('admin.accounts.openai.testModeCompact')

      wrapper.unmount()
    }
  })

  it.each([
    ['exact', { 'custom-image-alias': 'gpt-image-2' }],
    ['wildcard', { 'custom-image-*': 'gpt-image-2' }]
  ])('OpenAI %s 模型映射到生图模型时展示协议选择并提交显式模式', async (_kind, modelMapping) => {
    getAvailableModels.mockResolvedValueOnce([
      { id: 'custom-image-alias', type: 'model', display_name: 'Custom Image Alias' }
    ])
    const wrapper = mountModal({
      id: 85,
      name: 'Mapped OpenAI Image',
      platform: 'openai',
      type: 'apikey',
      status: 'active',
      credentials: { model_mapping: modelMapping }
    })
    await wrapper.setProps({ show: true })
    await flushPromises()

    expect(wrapper.find('[data-testid="openai-image-api-mode"]').exists()).toBe(true)
    expect(wrapper.find('textarea.textarea-stub').exists()).toBe(true)

    await (wrapper.vm as any).startTest()
    await flushPromises()

    const [, request] = (global.fetch as any).mock.calls[0]
    expect(JSON.parse(request.body)).toEqual({
      model_id: 'custom-image-alias',
      prompt: 'Generate a cute orange cat astronaut sticker on a clean pastel background.',
      mode: 'image',
      image_size: 'auto',
      image_upscale: false,
      quality: 'auto',
      output_format: 'png'
    })
  })

  it('OpenAI 可用模型声明生图能力时展示协议选择', async () => {
    getAvailableModels.mockResolvedValueOnce([
      { id: 'vendor-art-model', type: 'image_generation', display_name: 'Vendor Art Model' }
    ])
    const wrapper = mountModal({
      id: 86,
      name: 'Capability OpenAI Image',
      platform: 'openai',
      type: 'apikey',
      status: 'active'
    })
    await wrapper.setProps({ show: true })
    await flushPromises()

    expect(wrapper.find('[data-testid="openai-image-api-mode"]').exists()).toBe(true)
    expect(wrapper.find('textarea.textarea-stub').exists()).toBe(true)
  })

  it.each([
    ['image', 'admin.accounts.openai.imageTestModeImages'],
    ['image_responses', 'admin.accounts.openai.imageTestModeResponses']
  ] as const)('OpenAI 生图协议 %s 提交显式 mode、模型和提示词', async (mode, summaryKey) => {
    getAvailableModels.mockResolvedValueOnce([
      { id: 'gpt-image-2', display_name: 'GPT Image 2' }
    ])
    const wrapper = mountModal({
      id: 88,
      name: 'OpenAI Image Test',
      platform: 'openai',
      type: 'apikey',
      status: 'active'
    })
    await wrapper.setProps({ show: true })
    await flushPromises()

    const promptInput = wrapper.get('textarea.textarea-stub')
    await promptInput.setValue('draw a routed orange cat')
    await wrapper.get('[data-testid="openai-image-api-mode"] select').setValue(mode)

    expect(wrapper.text()).toContain(summaryKey)
    await (wrapper.vm as any).startTest()
    await flushPromises()

    const [, request] = (global.fetch as any).mock.calls[0]
    expect(JSON.parse(request.body)).toEqual({
      model_id: 'gpt-image-2',
      prompt: 'draw a routed orange cat',
      mode,
      image_size: 'auto',
      image_upscale: false,
      quality: 'auto',
      output_format: 'png'
    })
    expect(wrapper.get('img[alt="test-image-1"]').attributes('src')).toBe('data:image/png;base64,QUJD')
  })

  it('Responses 生图 content SSE 持续展示文本并正常预览图片', async () => {
    getAvailableModels.mockResolvedValueOnce([
      { id: 'gpt-image-2', display_name: 'GPT Image 2' }
    ])
    global.fetch = vi.fn().mockResolvedValue(
      createStreamResponse([
        'data: {"type":"test_start","model":"gpt-image-2"}\n',
        'data: {"type":"content","text":"Reasoning: "}\n',
        'data: {"type":"content","text":"rendering 50%... "}\n',
        'data: {"type":"content","text":"finished"}\n',
        'data: {"type":"image","image_url":"data:image/png;base64,UkVTUE9OU0VT","mime_type":"image/png"}\n',
        'data: {"type":"test_complete","success":true}\n'
      ])
    ) as any

    const wrapper = mountModal({
      id: 89,
      name: 'OpenAI Responses Image Test',
      platform: 'openai',
      type: 'oauth',
      status: 'active'
    })
    await wrapper.setProps({ show: true })
    await flushPromises()
    await wrapper.get('[data-testid="openai-image-api-mode"] select').setValue('image_responses')
    await (wrapper.vm as any).startTest()
    await flushPromises()

    expect(wrapper.text()).toContain('Reasoning: rendering 50%... finished')
    const preview = wrapper.get('img[alt="test-image-1"]')
    expect(preview.attributes('src')).toBe('data:image/png;base64,UkVTUE9OU0VT')
    const [, request] = (global.fetch as any).mock.calls[0]
    expect(JSON.parse(request.body).mode).toBe('image_responses')
  })

  it('FireFly 账号选择非 gpt-image 模型时仍以 Images API 模式生图', async () => {
    getAvailableModels.mockResolvedValueOnce([
      { id: 'imagen-4', display_name: 'Imagen 4' },
      { id: 'flux-pro', display_name: 'Flux Pro' }
    ])
    const wrapper = mountModal({
      id: 88,
      name: 'FireFly Image Test',
      platform: 'openai',
      type: 'firefly',
      status: 'active'
    })
    await wrapper.setProps({ show: true })
    await flushPromises()

    expect((wrapper.vm as any).selectedModelId).toBe('imagen-4')
    const promptInput = wrapper.find('textarea.textarea-stub')
    expect(promptInput.exists()).toBe(true)
    await promptInput.setValue('draw a firefly imagen cat')

    const startButton = wrapper.findAll('button').find((button) => button.text().includes('admin.accounts.startTest'))
    expect(startButton).toBeTruthy()
    await startButton!.trigger('click')
    await flushPromises()
    await flushPromises()

    expect(global.fetch).toHaveBeenCalledTimes(1)
    const [, request] = (global.fetch as any).mock.calls[0]
    expect(JSON.parse(request.body)).toEqual({
      model_id: 'imagen-4',
      prompt: 'draw a firefly imagen cat',
      mode: 'image',
      image_size: 'auto',
      image_upscale: false,
      quality: 'auto',
      output_format: 'png'
    })
  })

  it('Kiro 测试页可以拉取上游模型列表', async () => {
    getAvailableModels
      .mockResolvedValueOnce([
        { id: 'claude-haiku-4-5', display_name: 'Claude Haiku 4.5' }
      ])
      .mockResolvedValueOnce([
        { id: 'claude-sonnet-4-6', display_name: 'Claude Sonnet 4.6' }
      ])
    const wrapper = mountModal()
    await wrapper.setProps({
      show: true,
      account: {
        id: 731,
        name: 'Kiro OAuth',
        platform: 'kiro',
        type: 'oauth',
        status: 'active'
      }
    })
    await flushPromises()

    expect(getAvailableModels).toHaveBeenNthCalledWith(1, 731)
    const refreshButton = wrapper.findAll('button').find((button) => button.text().includes('admin.accounts.refreshUpstreamModels'))
    expect(refreshButton).toBeTruthy()

    await refreshButton!.trigger('click')
    await flushPromises()

    expect(getAvailableModels).toHaveBeenNthCalledWith(2, 731, { refresh: true })
    expect((wrapper.vm as any).availableModels.map((model: { id: string }) => model.id)).toEqual(['claude-sonnet-4-6'])
    expect((wrapper.vm as any).selectedModelId).toBe('claude-sonnet-4-6')
  })

  it('OpenAI 账号测试支持 Compact 探测模式', async () => {
    getAvailableModels.mockResolvedValueOnce([
      { id: 'gpt-5.4', display_name: 'GPT-5.4' }
    ])
    global.fetch = vi.fn().mockResolvedValue(
      createStreamResponse([
        'data: {"type":"test_complete","success":true}\n'
      ])
    ) as any

    const wrapper = mountModal()
    await wrapper.setProps({
      show: true,
      account: {
        id: 729,
        name: 'OpenAI OAuth',
        platform: 'openai',
        type: 'oauth',
        status: 'active'
      }
    })
    await flushPromises()

    expect(wrapper.text()).toContain('admin.accounts.openai.testMode')
    const prompt = '  my message\nsecond line  '
    await wrapper.get('textarea').setValue(prompt)
    await uploadMixedAttachments(wrapper)
    const originalAttachments = attachmentNames(wrapper)
    ;(wrapper.vm as any).selectedModelId = 'gpt-5.4'
    await wrapper.findAll('select')[1].setValue('compact')
    expect(wrapper.find('textarea').exists()).toBe(false)
    expect(wrapper.find('input[type="file"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="compact-test-hint"]').text()).toBe('admin.accounts.openai.compactTestHint')
    await (wrapper.vm as any).startTest()
    await flushPromises()

    expect(global.fetch).toHaveBeenCalledTimes(1)
    const [, request] = (global.fetch as any).mock.calls[0]
    const compactRequest = JSON.parse(request.body)
    expect(compactRequest).toMatchObject({ model_id: 'gpt-5.4', prompt: '', mode: 'compact' })
    for (const field of ['image_data_url', 'image_data_urls', 'text_files']) expect(compactRequest).not.toHaveProperty(field)
    await wrapper.findAll('select')[1].setValue('default')
    expect(wrapper.find('[data-testid="compact-test-hint"]').exists()).toBe(false)
    expect((wrapper.get('textarea').element as HTMLTextAreaElement).value).toBe(prompt)
    expect(attachmentNames(wrapper)).toEqual(originalAttachments)
    expect(await submitTest(wrapper)).toMatchObject({ mode: 'default', prompt, image_data_urls: expect.any(Array), text_files: expect.any(Array) })
    wrapper.unmount()
  })

  it.each([
    { type: 'apikey', upstream_protocol: 'default' },
    { type: 'oauth', upstream_protocol: 'excel', parent_account_id: 42 }
  ])('OpenAI $type / $upstream_protocol 使用常规测试', async accountKind => {
    getAvailableModels.mockResolvedValueOnce([
      { id: 'gpt-5.4', display_name: 'GPT-5.4' }
    ])
    const wrapper = mountModal()
    await wrapper.setProps({
      show: true,
      account: {
        id: 730,
        name: 'OpenAI account',
        platform: 'openai',
        ...accountKind,
        status: 'active'
      }
    })
    await flushPromises()

    expect(wrapper.text()).not.toContain('admin.accounts.openai.testMode')
    ;(wrapper.vm as any).selectedModelId = 'gpt-5.4'
    ;(wrapper.vm as any).testMode = 'compact'
    await (wrapper.vm as any).startTest()
    await flushPromises()

    expect(global.fetch).toHaveBeenCalledTimes(1)
    const [, request] = (global.fetch as any).mock.calls[0]
    expect(JSON.parse(request.body)).toEqual({
      model_id: 'gpt-5.4',
      prompt: ''
    })
  })
})
