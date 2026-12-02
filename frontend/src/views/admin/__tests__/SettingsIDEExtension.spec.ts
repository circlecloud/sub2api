import { flushPromises, mount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'

import { adminAPI } from '@/api'
import Toggle from '@/components/common/Toggle.vue'
import SettingsIDEExtension from '../SettingsIDEExtension.vue'

const {
  getIDEExtensionSettings,
  updateIDEExtensionSettings,
  showSuccess,
  showError,
} = vi.hoisted(() => ({
  getIDEExtensionSettings: vi.fn(),
  updateIDEExtensionSettings: vi.fn(),
  showSuccess: vi.fn(),
  showError: vi.fn(),
}))

vi.mock('@/api', () => ({
  adminAPI: {
    settings: {
      getIDEExtensionSettings,
      updateIDEExtensionSettings,
    },
  },
}))

vi.mock('@/stores', () => ({
  useAppStore: () => ({ showSuccess, showError }),
}))

vi.mock('@/utils/apiError', () => ({
  extractApiErrorMessage: () => 'api error',
}))

vi.mock('vue-i18n', () => ({
  useI18n: () => ({ t: (key: string) => key }),
}))

describe('SettingsIDEExtension', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    vi.mocked(adminAPI.settings.getIDEExtensionSettings).mockResolvedValue({
      event_user_agent_keywords: ['NarraFork', 'MyIDE'],
    })
  })

  it('loads event user-agent keywords as tags and saves edits from tag input', async () => {
    vi.mocked(adminAPI.settings.updateIDEExtensionSettings).mockImplementation(async (payload) => payload)

    const wrapper = mount(SettingsIDEExtension)
    await flushPromises()

    expect(adminAPI.settings.getIDEExtensionSettings).toHaveBeenCalledTimes(1)
    expect(wrapper.findAll('button').some((button) => button.text() === 'common.save')).toBe(false)
    expect(wrapper.find('[data-testid="ide-extension-event-user-agent-keywords"]').exists()).toBe(false)
    expect(wrapper.findAll('[data-testid="ide-extension-event-user-agent-keyword-tag-value"]').map((node) => node.text())).toEqual([
      'NarraFork',
      'MyIDE',
    ])

    const input = wrapper.get<HTMLInputElement>('[data-testid="ide-extension-event-user-agent-keywords-input"]')
    await input.setValue('myIDE')
    await input.trigger('keydown', { key: 'Enter' })
    await input.setValue('CodeBuddy')
    await input.trigger('keydown', { key: 'Enter' })

    expect(wrapper.findAll('[data-testid="ide-extension-event-user-agent-keyword-tag-value"]').map((node) => node.text())).toEqual([
      'NarraFork',
      'MyIDE',
      'CodeBuddy',
    ])

    await (wrapper.vm as unknown as { saveIDEExtensionSettings: () => Promise<void> }).saveIDEExtensionSettings()
    await flushPromises()

    expect(adminAPI.settings.updateIDEExtensionSettings).toHaveBeenCalledWith({
      block_upstream_events: false,
      event_user_agent_keywords: ['NarraFork', 'MyIDE', 'CodeBuddy'],
    })
    expect(showSuccess).toHaveBeenCalledWith('admin.settings.ideExtension.saved')
  })

  it('places the existing Toggle with an accessible name and description below keyword configuration', async () => {
    const wrapper = mount(SettingsIDEExtension)
    await flushPromises()

    const toggle = wrapper.getComponent(Toggle)
    const control = toggle.get('[role="switch"]')
    expect(wrapper.find('input[type="checkbox"]').exists()).toBe(false)
    expect(control.attributes('aria-checked')).toBe('false')
    expect(wrapper.get(`#${control.attributes('aria-labelledby')}`).text()).toBe('admin.settings.ideExtension.blockUpstreamEvents')
    expect(wrapper.get(`#${control.attributes('aria-describedby')}`).text()).toBe('admin.settings.ideExtension.blockUpstreamEventsHint')

    const row = toggle.element.parentElement!
    expect(row.parentElement!.lastElementChild).toBe(row)
    expect(row.previousElementSibling!.querySelector('[data-testid="ide-extension-event-user-agent-keywords-input"]')).not.toBeNull()
  })

  it.each([false, true])('loads %s and saves the toggled upstream event setting, disabling it while saving', async (initialValue) => {
    vi.mocked(adminAPI.settings.getIDEExtensionSettings).mockResolvedValueOnce({
      event_user_agent_keywords: ['NarraFork'],
      block_upstream_events: initialValue,
    })
    let finishSave!: () => void
    vi.mocked(adminAPI.settings.updateIDEExtensionSettings).mockImplementationOnce((payload) => new Promise((resolve) => {
      finishSave = () => resolve(payload)
    }))
    const wrapper = mount(SettingsIDEExtension)
    await flushPromises()

    const control = wrapper.get<HTMLButtonElement>('[role="switch"]')
    expect(control.attributes('aria-checked')).toBe(String(initialValue))
    await control.trigger('click')
    expect(control.attributes('aria-checked')).toBe(String(!initialValue))

    const saving = (wrapper.vm as unknown as { saveIDEExtensionSettings: () => Promise<void> }).saveIDEExtensionSettings()
    await flushPromises()
    expect(control.element.disabled).toBe(true)
    await control.trigger('click')
    expect(control.attributes('aria-checked')).toBe(String(!initialValue))
    expect(adminAPI.settings.updateIDEExtensionSettings).toHaveBeenCalledWith({
      event_user_agent_keywords: ['NarraFork'],
      block_upstream_events: !initialValue,
    })

    finishSave()
    await saving
    await flushPromises()
    expect(control.element.disabled).toBe(false)
    expect(control.attributes('aria-checked')).toBe(String(!initialValue))
  })

  it('supports removing tags and pasting comma or newline separated keywords', async () => {
    vi.mocked(adminAPI.settings.updateIDEExtensionSettings).mockResolvedValue({
      event_user_agent_keywords: ['NarraFork', 'JetBrains'],
    })

    const wrapper = mount(SettingsIDEExtension)
    await flushPromises()

    await wrapper.findAll('[data-testid="ide-extension-event-user-agent-keyword-tag-remove"]')[1].trigger('click')

    const input = wrapper.get<HTMLInputElement>('[data-testid="ide-extension-event-user-agent-keywords-input"]')
    const pasteEvent = new Event('paste', { bubbles: true, cancelable: true })
    Object.defineProperty(pasteEvent, 'clipboardData', {
      value: {
        getData: () => 'JetBrains, Cursor\nNarraFork'
      }
    })
    input.element.dispatchEvent(pasteEvent)
    await flushPromises()

    await (wrapper.vm as unknown as { saveIDEExtensionSettings: () => Promise<void> }).saveIDEExtensionSettings()
    await flushPromises()

    expect(adminAPI.settings.updateIDEExtensionSettings).toHaveBeenCalledWith({
      block_upstream_events: false,
      event_user_agent_keywords: ['NarraFork', 'JetBrains', 'Cursor'],
    })
    expect(wrapper.findAll('[data-testid="ide-extension-event-user-agent-keyword-tag-value"]').map((node) => node.text())).toEqual([
      'NarraFork',
      'JetBrains',
    ])
  })

  it('shows an error when loading fails but keeps the settings editable', async () => {
    vi.mocked(adminAPI.settings.getIDEExtensionSettings).mockRejectedValueOnce(new Error('boom'))

    const wrapper = mount(SettingsIDEExtension)
    await flushPromises()

    expect(showError).toHaveBeenCalledWith('api error')
    expect(wrapper.get('[data-testid="ide-extension-event-user-agent-keywords-input"]').exists()).toBe(true)
  })
})
