import { flushPromises, mount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { defineComponent, h } from 'vue'
import SettingsImageUpscale from '../SettingsImageUpscale.vue'
import type { AdminGroup } from '@/types'

const { getSettings, updateSettings, checkHealth, showError, showSuccess } = vi.hoisted(() => ({
  getSettings: vi.fn(), updateSettings: vi.fn(), checkHealth: vi.fn(), showError: vi.fn(), showSuccess: vi.fn(),
}))
vi.mock('@/api', () => ({ adminAPI: { settings: {
  getImageUpscaleSettings: getSettings, updateImageUpscaleSettings: updateSettings, checkImageUpscaleHealth: checkHealth,
} } }))
vi.mock('@/stores', () => ({ useAppStore: () => ({ showError, showSuccess }) }))
vi.mock('vue-i18n', async () => ({ ...await vi.importActual<typeof import('vue-i18n')>('vue-i18n'), useI18n: () => ({ t: (key: string) => key }) }))

const settings = { service_url: 'http://192.168.1.21:8091', api_key_configured: true, enabled_group_ids: [1], timeout_seconds: 390 }
const GroupSelectorStub = defineComponent({
  name: 'GroupSelector',
  props: ['modelValue', 'groups', 'label'],
  emits: ['update:modelValue'],
  setup(_, { emit }) { return () => h('button', { type: 'button', 'data-testid': 'select-groups', onClick: () => emit('update:modelValue', [1, 2]) }, 'groups') },
})
function mountView() {
  return mount(SettingsImageUpscale, {
    props: { groups: [{ id: 1, name: 'First' }, { id: 2, name: 'Second' }] as AdminGroup[] },
    global: { stubs: { GroupSelector: GroupSelectorStub } },
  })
}

beforeEach(() => {
  vi.resetAllMocks()
  getSettings.mockResolvedValue({ ...settings, enabled_group_ids: [1], api_key: 'must-not-echo' })
  updateSettings.mockImplementation(async (payload) => ({ ...settings, ...payload, api_key_configured: true }))
  checkHealth.mockImplementation(async (check) => ({ check, ok: check === 'healthz', status_code: check === 'healthz' ? 200 : 503, body: { ready: check === 'healthz' } }))
})

describe('image upscale settings', () => {
  it('loads configured state without exposing secrets and saves selected groups with a blank key', async () => {
    const wrapper = mountView()
    await flushPromises()
    expect(wrapper.get<HTMLInputElement>('[data-testid="image-upscale-key"]').element.value).toBe('')
    expect(wrapper.text()).toContain('admin.settings.imageUpscale.keyConfigured')
    expect(wrapper.html()).not.toContain('must-not-echo')
    await wrapper.get('[data-testid="select-groups"]').trigger('click')
    await wrapper.vm.saveSettings()
    expect(updateSettings).toHaveBeenCalledWith({ service_url: settings.service_url, api_key: '', enabled_group_ids: [1, 2], timeout_seconds: 390 })
    expect(updateSettings.mock.calls[0]![0]).not.toHaveProperty('api_key_configured')
    expect(showSuccess).toHaveBeenCalled()
  })

  it('clears the password after saving a new key and retains an empty group list', async () => {
    const wrapper = mountView()
    await flushPromises()
    await wrapper.get('[data-testid="image-upscale-key"]').setValue('new-client-key')
    wrapper.getComponent(GroupSelectorStub).vm.$emit('update:modelValue', [])
    await wrapper.vm.saveSettings()
    expect(updateSettings).toHaveBeenCalledWith(expect.objectContaining({ api_key: 'new-client-key', enabled_group_ids: [] }))
    expect(wrapper.get<HTMLInputElement>('[data-testid="image-upscale-key"]').element.value).toBe('')
  })

  it.each([0, 1, 9, 1201, 10.5, ''])('rejects invalid total budget %s', async (timeout) => {
    const wrapper = mountView()
    await flushPromises()
    await wrapper.get('[data-testid="image-upscale-timeout"]').setValue(timeout)
    await wrapper.vm.saveSettings()
    expect(updateSettings).not.toHaveBeenCalled()
    expect(showError).toHaveBeenCalledWith('admin.settings.imageUpscale.invalidTimeout')
  })

  it.each([10, 390, 391, 1200])('saves a valid total budget %s', async (timeout) => {
    const wrapper = mountView()
    await flushPromises()
    const input = wrapper.get('[data-testid="image-upscale-timeout"]')
    expect(input.attributes('min')).toBe('10')
    expect(input.attributes('max')).toBe('1200')
    expect(input.attributes('step')).toBe('1')
    await input.setValue(timeout)
    await wrapper.vm.saveSettings()
    expect(updateSettings).toHaveBeenCalledWith(expect.objectContaining({ timeout_seconds: timeout }))
    expect(showSuccess).toHaveBeenCalledOnce()
  })

  it('verifies a changed URL using the retained key through the admin save endpoint', async () => {
    const wrapper = mountView()
    await flushPromises()
    await wrapper.get('[data-testid="image-upscale-url"]').setValue('https://upscale.example.test')
    await wrapper.vm.saveSettings()
    expect(updateSettings).toHaveBeenCalledWith(expect.objectContaining({ service_url: 'https://upscale.example.test', api_key: '' }))
    expect(checkHealth).not.toHaveBeenCalled()
    expect(wrapper.text()).toContain('admin.settings.imageUpscale.keyVerificationHint')
  })

  it('retains edits and configured state on verification failure', async () => {
    const message = 'Client API key verification failed'
    updateSettings.mockRejectedValueOnce({ status: 400, reason: 'IMAGE_UPSCALE_AUTH_FAILED', message, metadata: { upstream_status: 401 } })
    const wrapper = mountView()
    await flushPromises()
    await wrapper.get('[data-testid="image-upscale-url"]').setValue('https://new.example.test')
    await wrapper.get('[data-testid="image-upscale-key"]').setValue('candidate-key')
    await wrapper.get('[data-testid="image-upscale-timeout"]').setValue(1200)
    await wrapper.get('[data-testid="select-groups"]').trigger('click')
    await wrapper.vm.saveSettings()
    expect(showError).toHaveBeenCalledWith(message)
    expect(showSuccess).not.toHaveBeenCalled()
    expect(wrapper.get<HTMLInputElement>('[data-testid="image-upscale-url"]').element.value).toBe('https://new.example.test')
    expect(wrapper.get<HTMLInputElement>('[data-testid="image-upscale-key"]').element.value).toBe('candidate-key')
    expect(wrapper.get<HTMLInputElement>('[data-testid="image-upscale-timeout"]').element.value).toBe('1200')
    expect(wrapper.getComponent(GroupSelectorStub).props('modelValue')).toEqual([1, 2])
    expect(wrapper.get('[data-testid="image-upscale-key-status"]').text()).toBe('admin.settings.imageUpscale.keyConfigured')
    expect(wrapper.get('fieldset').attributes('disabled')).toBeUndefined()
    expect(checkHealth).not.toHaveBeenCalled()
  })

  it('does not mark a new key configured when verification fails', async () => {
    getSettings.mockResolvedValueOnce({ ...settings, api_key_configured: false })
    updateSettings.mockRejectedValueOnce({ response: { data: { message: 'Key rejected' } } })
    const wrapper = mountView()
    await flushPromises()
    await wrapper.get('[data-testid="image-upscale-key"]').setValue('candidate-key')
    await wrapper.vm.saveSettings()
    expect(showError).toHaveBeenCalledWith('Key rejected')
    expect(showSuccess).not.toHaveBeenCalled()
    expect(wrapper.get('[data-testid="image-upscale-key-status"]').text()).toBe('admin.settings.imageUpscale.keyNotConfigured')
    expect(wrapper.get<HTMLInputElement>('[data-testid="image-upscale-key"]').element.value).toBe('candidate-key')
  })

  it('keeps the form locked and prevents duplicate saves until backend verification completes', async () => {
    getSettings.mockResolvedValueOnce({ ...settings, api_key_configured: false })
    let complete!: (value: typeof settings) => void
    updateSettings.mockReturnValueOnce(new Promise<typeof settings>((resolve) => { complete = resolve }))
    const wrapper = mountView()
    await flushPromises()
    await wrapper.get('[data-testid="image-upscale-key"]').setValue('candidate-key')
    const pending = wrapper.vm.saveSettings()
    await flushPromises()
    expect(wrapper.get('fieldset').attributes('disabled')).toBeDefined()
    expect(wrapper.get('[data-testid="image-upscale-saving"]').text()).toBe('admin.settings.imageUpscale.saving')
    expect(wrapper.get('[data-testid="image-upscale-key-status"]').text()).toBe('admin.settings.imageUpscale.keyNotConfigured')
    expect(wrapper.get<HTMLInputElement>('[data-testid="image-upscale-key"]').element.value).toBe('candidate-key')
    expect(showSuccess).not.toHaveBeenCalled()
    await wrapper.vm.saveSettings()
    expect(updateSettings).toHaveBeenCalledOnce()
    complete({ ...settings, timeout_seconds: 1200 })
    await pending
    await flushPromises()
    expect(showSuccess).toHaveBeenCalledOnce()
    expect(showError).not.toHaveBeenCalled()
    expect(wrapper.get('fieldset').attributes('disabled')).toBeUndefined()
    expect(wrapper.find('[data-testid="image-upscale-saving"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="image-upscale-key-status"]').text()).toBe('admin.settings.imageUpscale.keyConfigured')
    expect(wrapper.get<HTMLInputElement>('[data-testid="image-upscale-key"]').element.value).toBe('')
    expect(wrapper.get<HTMLInputElement>('[data-testid="image-upscale-timeout"]').element.value).toBe('1200')
  })

  it.each(['ftp://example.com', 'http://user:secret@example.com', 'http://example.com?key=secret'])('rejects invalid service URL %s', async (url) => {
    const wrapper = mountView()
    await flushPromises()
    await wrapper.get('[data-testid="image-upscale-url"]').setValue(url)
    await wrapper.vm.saveSettings()
    expect(updateSettings).not.toHaveBeenCalled()
    expect(showError).toHaveBeenCalledWith('admin.settings.imageUpscale.invalidUrl')
  })

  it('checks saved liveness and readiness separately without sending unsaved credentials', async () => {
    const wrapper = mountView()
    await flushPromises()
    await wrapper.get('[data-testid="image-upscale-key"]').setValue('unsaved')
    await wrapper.get('[data-testid="image-upscale-healthz"]').trigger('click')
    await flushPromises()
    expect(checkHealth).toHaveBeenLastCalledWith('healthz')
    expect(wrapper.get('[data-testid="image-upscale-health-result"]').text()).toContain('HTTP 200')
    await wrapper.get('[data-testid="image-upscale-readyz"]').trigger('click')
    await flushPromises()
    expect(checkHealth).toHaveBeenLastCalledWith('readyz')
    expect(wrapper.get('[data-testid="image-upscale-health-result"]').text()).toContain('admin.settings.imageUpscale.unhealthy')
    expect(wrapper.get('[data-testid="image-upscale-health-result"]').text()).toContain('HTTP 503')
    expect(updateSettings).not.toHaveBeenCalled()
  })

  it('shows unreachable health errors', async () => {
    checkHealth.mockRejectedValueOnce(new Error('unreachable'))
    const wrapper = mountView()
    await flushPromises()
    await wrapper.get('[data-testid="image-upscale-healthz"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('[role="alert"]').text()).toBeTruthy()
    expect(wrapper.find('[data-testid="image-upscale-health-result"]').exists()).toBe(false)
  })

  it('prevents saving a failed load and retries without overwriting persisted settings', async () => {
    getSettings.mockRejectedValueOnce(new Error('offline'))
    const wrapper = mountView()
    await flushPromises()
    await wrapper.vm.saveSettings()
    expect(updateSettings).not.toHaveBeenCalled()
    expect(wrapper.find('[data-testid="image-upscale-url"]').exists()).toBe(false)
    await wrapper.get('[role="alert"] button').trigger('click')
    await flushPromises()
    expect(wrapper.get<HTMLInputElement>('[data-testid="image-upscale-url"]').element.value).toBe(settings.service_url)
  })

  it('leaves an unconfigured URL empty with the deployment address as a suggestion', async () => {
    getSettings.mockResolvedValueOnce({ ...settings, service_url: '', api_key_configured: false })
    const wrapper = mountView()
    await flushPromises()
    const input = wrapper.get<HTMLInputElement>('[data-testid="image-upscale-url"]')
    expect(input.element.value).toBe('')
    expect(input.attributes('placeholder')).toBe('http://192.168.1.21:8091')
    expect(wrapper.text()).toContain('admin.settings.imageUpscale.keyNotConfigured')
  })
})
