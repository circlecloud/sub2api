import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createPinia } from 'pinia'
import { createI18n } from 'vue-i18n'
import SettingsGoogleExtension from '../SettingsGoogleExtension.vue'
import { useGoogleSettingsStore } from '@/stores/googleSettings'
import zhSettings from '@/i18n/locales/zh/admin/settings'
import type { GoogleSettings } from '@/api/admin/settings'

const { getGoogleSettings, updateGoogleSettings, getGoogleModelListAccounts, syncGoogleModelList, fetchGoogleQuotaBuckets } = vi.hoisted(() => ({
  getGoogleSettings: vi.fn(), updateGoogleSettings: vi.fn(), getGoogleModelListAccounts: vi.fn(), syncGoogleModelList: vi.fn(), fetchGoogleQuotaBuckets: vi.fn(),
}))
vi.mock('@/api/admin/settings', async (importOriginal) => ({
  ...await importOriginal<typeof import('@/api/admin/settings')>(),
  getGoogleSettings, updateGoogleSettings, getGoogleModelListAccounts, syncGoogleModelList, fetchGoogleQuotaBuckets,
}))
const initial: GoogleSettings = {
  antigravity_model_ids: ['shared'], antigravity_free_model_ids: null, antigravity_paid_model_ids: ['paid'],
  antigravity_free_model_catalog: null, antigravity_paid_model_catalog: null, antigravity_quota_tag_prefixes: [], antigravity_quota_bucket_catalog: [],
  antigravity_hidden_quota_windows: [{ group_key: 'legacy', window: 'monthly' }, { group_key: 'gemini', window: 'weekly' }],
}
const account = (id: number) => ({ id, name: `AG ${id}`, email: '', plan_type: 'free', type: 'oauth', status: 'active' })
const bucket = (group_key: string, window: string, bucket_id = `${group_key}-${window}`) => ({ group_key, window, bucket_id, display_name: bucket_id, group_name: group_key, group_description: '', mappable: true })
const selectStub = {
  name: 'Select', props: ['modelValue', 'options'], emits: ['update:modelValue', 'search'],
  template: '<select :value="modelValue" @change="$emit(\'update:modelValue\', Number($event.target.value) || null)"><option value="">Select</option><option v-for="option in options" :key="option.value" :value="option.value">{{ option.label }}</option></select>',
}
const confirmStub = {
  name: 'ConfirmDialog', props: ['show', 'message'], emits: ['confirm', 'cancel'],
  template: '<div v-if="show" data-testid="overwrite-confirmation"><p>{{ message }}</p><button data-testid="confirm-overwrite" @click="$emit(\'confirm\')">Confirm</button></div>',
}
function mountView() {
  const pinia = createPinia()
  return { pinia, wrapper: mount(SettingsGoogleExtension, { global: {
    plugins: [pinia, createI18n({ legacy: false, locale: 'zh', messages: { zh: { admin: zhSettings, common: { save: '保存', loading: '加载中' } } } })],
    stubs: { Select: selectStub, ConfirmDialog: confirmStub },
  } }) }
}
beforeEach(() => {
  vi.resetAllMocks()
  getGoogleSettings.mockResolvedValue(initial)
  updateGoogleSettings.mockImplementation(async (patch) => ({ ...initial, ...patch }))
  getGoogleModelListAccounts.mockResolvedValue([account(1), account(2)])
})

describe('Google settings model lists and quota buckets', () => {
  it('syncs only the confirmed target list and keeps other model and quota drafts', async () => {
    const { wrapper, pinia } = mountView()
    await flushPromises()
    expect(wrapper.findAll('textarea')).toHaveLength(2)
    fetchGoogleQuotaBuckets.mockResolvedValueOnce({ buckets: [{ ...bucket('gemini', '5h'), group_name: 'Gemini Models', group_description: 'Draft quota description' }] })
    await wrapper.get('[data-testid="google-quota-account-select"]').setValue('1')
    await wrapper.get('[data-testid="google-quota-fetch"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="google-quota-prefix-gemini-weekly"]').setValue('G')
    await wrapper.get('[data-testid="google-free-model-ids"]').setValue('free-draft')
    await wrapper.get('[data-testid="google-paid-model-ids"]').setValue('paid-draft')
    await wrapper.get('[data-testid="google-quota-legacy-monthly"]').setValue(true)
    await wrapper.get('[data-testid="google-free-account-select"]').setValue('1')
    syncGoogleModelList.mockResolvedValueOnce({ ...initial, antigravity_free_model_ids: ['fetched'] })
    const revision = useGoogleSettingsStore(pinia).catalogRevision
    await wrapper.get('[data-testid="google-free-sync"]').trigger('click')
    expect(syncGoogleModelList).not.toHaveBeenCalled()
    await wrapper.get('[data-testid="confirm-overwrite"]').trigger('click')
    await flushPromises()
    expect(syncGoogleModelList).toHaveBeenCalledWith({ tier: 'free', account_id: 1 })
    expect(wrapper.get<HTMLTextAreaElement>('[data-testid="google-free-model-ids"]').element.value).toBe('fetched')
    expect(wrapper.get<HTMLTextAreaElement>('[data-testid="google-paid-model-ids"]').element.value).toBe('paid-draft')
    expect(wrapper.get<HTMLInputElement>('[data-testid="google-quota-legacy-monthly"]').element.checked).toBe(true)
    expect(wrapper.get<HTMLInputElement>('[data-testid="google-quota-prefix-gemini-weekly"]').element.value).toBe('G')
    expect(wrapper.get('[data-testid="google-quota-gemini-5h"]').element.closest('tr')?.textContent).toContain('Draft quota description')
    expect(wrapper.get<HTMLButtonElement>('[data-testid="google-quota-save"]').element.disabled).toBe(false)
    expect(useGoogleSettingsStore(pinia).catalogRevision).toBe(revision + 1)
    expect(updateGoogleSettings).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('preserves drafts on sync failure and keeps a late response from changing a newer account selection', async () => {
    const { wrapper } = mountView()
    await flushPromises()
    await wrapper.get('[data-testid="google-free-model-ids"]').setValue('draft')
    await wrapper.get('[data-testid="google-free-account-select"]').setValue('1')
    syncGoogleModelList.mockRejectedValueOnce(new Error('upstream failed'))
    await wrapper.get('[data-testid="google-free-sync"]').trigger('click')
    await wrapper.get('[data-testid="confirm-overwrite"]').trigger('click')
    await flushPromises()
    expect(wrapper.get<HTMLTextAreaElement>('[data-testid="google-free-model-ids"]').element.value).toBe('draft')
    expect(wrapper.find('[data-testid="google-settings-save-error"]').exists()).toBe(true)
    let finish!: (settings: GoogleSettings) => void
    syncGoogleModelList.mockImplementationOnce(() => new Promise(resolve => { finish = resolve }))
    await wrapper.get('[data-testid="google-free-sync"]').trigger('click')
    await wrapper.get('[data-testid="confirm-overwrite"]').trigger('click')
    await flushPromises()
    wrapper.getComponent('[data-testid="google-free-account-select"]').vm.$emit('update:modelValue', 2)
    await flushPromises()
    finish({ ...initial, antigravity_free_model_ids: ['old-account-result'] })
    await flushPromises()
    expect(wrapper.get<HTMLSelectElement>('[data-testid="google-free-account-select"]').element.value).toBe('2')
    expect(wrapper.get<HTMLTextAreaElement>('[data-testid="google-free-model-ids"]').element.value).toBe('draft')
    wrapper.unmount()
  })

  it('confirms a committed sync by reloading only its target draft', async () => {
    const { wrapper, pinia } = mountView()
    await flushPromises()
    await wrapper.get('[data-testid="google-free-model-ids"]').setValue('free-draft')
    await wrapper.get('[data-testid="google-paid-model-ids"]').setValue('paid-draft')
    await wrapper.get('[data-testid="google-quota-legacy-monthly"]').setValue(true)
    await wrapper.get('[data-testid="google-free-account-select"]').setValue('1')
    syncGoogleModelList.mockRejectedValueOnce({ code: 'GOOGLE_SETTINGS_COMMITTED_READ_FAILED' })
    await wrapper.get('[data-testid="google-free-sync"]').trigger('click')
    await wrapper.get('[data-testid="confirm-overwrite"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="google-settings-confirmation-required"]').exists()).toBe(true)
    expect(useGoogleSettingsStore(pinia).requiresConfirmation).toBe(true)
    getGoogleSettings.mockResolvedValueOnce({ ...initial, antigravity_free_model_ids: ['confirmed'] })
    await wrapper.get('[data-testid="google-settings-retry"]').trigger('click')
    await flushPromises()
    expect(wrapper.get<HTMLTextAreaElement>('[data-testid="google-free-model-ids"]').element.value).toBe('confirmed')
    expect(wrapper.get<HTMLTextAreaElement>('[data-testid="google-paid-model-ids"]').element.value).toBe('paid-draft')
    expect(wrapper.get<HTMLInputElement>('[data-testid="google-quota-legacy-monthly"]').element.checked).toBe(true)
    expect(useGoogleSettingsStore(pinia).requiresConfirmation).toBe(false)
    expect(syncGoogleModelList).toHaveBeenCalledTimes(1)
    wrapper.unmount()
  })

  it('fetches recommended models, saves a full-list source draft and retains the selection when reopened', async () => {
    const recommended = ['agent-model']
    const all = ['agent-model', 'image-model']
    const synced: GoogleSettings = { ...initial, antigravity_free_model_ids: recommended,
      antigravity_free_model_catalog: { recommended, all, source: 'recommended' } }
    let saved = synced
    syncGoogleModelList.mockResolvedValueOnce(synced)
    updateGoogleSettings.mockImplementation(async (patch) => {
      saved = patch.antigravity_free_model_source
        ? { ...saved, antigravity_free_model_ids: all, antigravity_free_model_catalog: { recommended, all, source: patch.antigravity_free_model_source } }
        : { ...saved, ...patch }
      return saved
    })
    const first = mountView()
    await flushPromises()
    expect(first.wrapper.get<HTMLButtonElement>('[data-testid="google-free-source-all"]').element.disabled).toBe(true)
    expect(first.wrapper.get('[data-testid="google-free-source-recommended"]').text()).toContain('—')
    await first.wrapper.get('[data-testid="google-free-account-select"]').setValue('1')
    await first.wrapper.get('[data-testid="google-free-sync"]').trigger('click')
    await flushPromises()
    expect(first.wrapper.get('[data-testid="google-free-source-recommended"]').attributes('aria-pressed')).toBe('true')
    expect(first.wrapper.get('[data-testid="google-free-source-all"]').text()).toContain('2')
    await first.wrapper.get('[data-testid="google-paid-model-ids"]').setValue('paid-draft')
    await first.wrapper.get('[data-testid="google-free-model-ids"]').setValue('manual-draft')
    await first.wrapper.get('[data-testid="google-free-source-all"]').trigger('click')
    expect(first.wrapper.find('[data-testid="overwrite-confirmation"]').exists()).toBe(true)
    await first.wrapper.get('[data-testid="confirm-overwrite"]').trigger('click')
    await flushPromises()
    expect(updateGoogleSettings).not.toHaveBeenCalled()
    expect(first.wrapper.get<HTMLTextAreaElement>('[data-testid="google-free-model-ids"]').element.value).toBe(all.join('\n'))
    await first.wrapper.get('[data-testid="google-free-save"]').trigger('click')
    await flushPromises()
    expect(updateGoogleSettings).toHaveBeenLastCalledWith({ antigravity_free_model_source: 'all' })
    expect(first.wrapper.get<HTMLTextAreaElement>('[data-testid="google-paid-model-ids"]').element.value).toBe('paid-draft')
    first.wrapper.unmount()
    getGoogleSettings.mockResolvedValueOnce(saved)
    const second = mountView()
    await flushPromises()
    expect(second.wrapper.get('[data-testid="google-free-source-all"]').attributes('aria-pressed')).toBe('true')
    expect(second.wrapper.get<HTMLTextAreaElement>('[data-testid="google-free-model-ids"]').element.value).toBe(all.join('\n'))
    await second.wrapper.get('[data-testid="google-free-account-select"]').setValue('1')
    syncGoogleModelList.mockResolvedValueOnce({ ...saved, antigravity_free_model_ids: [...all, 'new-model'],
      antigravity_free_model_catalog: { recommended: null, all: [...all, 'new-model'], source: 'all' }, model_sync_warnings: [{ code: 'recommended_unavailable' }] })
    await second.wrapper.get('[data-testid="google-free-sync"]').trigger('click')
    await flushPromises()
    expect(second.wrapper.get('[data-testid="google-free-source-all"]').attributes('aria-pressed')).toBe('true')
    expect(second.wrapper.get<HTMLButtonElement>('[data-testid="google-free-source-recommended"]').element.disabled).toBe(true)
    expect(second.wrapper.find('[data-testid="google-free-sync-warning"]').exists()).toBe(true)
    expect(second.wrapper.find('[data-testid="google-settings-save-error"]').exists()).toBe(false)
    second.wrapper.unmount()
  })

  it('saves explicit empty catalogs and restores inheritance without saving other drafts', async () => {
    const snapshot = { recommended: ['shared'], all: ['shared', 'image'], source: null }
    getGoogleSettings.mockResolvedValueOnce({ ...initial, antigravity_free_model_catalog: snapshot })
    updateGoogleSettings.mockImplementation(async (patch) => ({ ...initial, antigravity_free_model_catalog: snapshot, ...patch }))
    const { wrapper, pinia } = mountView()
    await flushPromises()
    await wrapper.get('[data-testid="google-free-model-ids"]').setValue('')
    await wrapper.get('[data-testid="google-paid-model-ids"]').setValue('paid-draft')
    await wrapper.get('[data-testid="google-free-save"]').trigger('click')
    await flushPromises()
    expect(updateGoogleSettings).toHaveBeenLastCalledWith({ antigravity_free_model_ids: [] })
    await wrapper.get('[data-testid="google-free-inherit"]').trigger('click')
    await flushPromises()
    expect(updateGoogleSettings).toHaveBeenLastCalledWith({ antigravity_free_model_ids: null })
    expect(useGoogleSettingsStore(pinia).settings?.antigravity_free_model_catalog).toEqual(snapshot)
    expect(wrapper.get<HTMLTextAreaElement>('[data-testid="google-paid-model-ids"]').element.value).toBe('paid-draft')
    wrapper.unmount()
  })

  it('saves a newly fetched five-bucket catalog with defaults and restores metadata and visibility after reopening', async () => {
    let persisted: GoogleSettings = { ...initial, antigravity_hidden_quota_windows: [] }
    getGoogleSettings.mockImplementation(async () => persisted)
    updateGoogleSettings.mockImplementation(async (patch) => { persisted = { ...persisted, ...patch }; return persisted })
    const description = 'Shared Gemini quota\n<b>Upstream description</b>'
    const buckets = [
      ...['5h', 'weekly'].map(window => ({ ...bucket('gemini', window), group_name: 'Gemini Models', group_description: description })),
      ...['5h', 'weekly'].map(window => ({ ...bucket('3p', window), group_name: 'Claude and GPT' })),
      { ...bucket('gemini-argon-wtu', 'weekly'), group_name: 'Gemini 4 Argon' },
    ]
    const catalog = buckets.map(({ group_key, window, group_name, group_description, bucket_id }) => ({ group_key, window, group_name, group_description, bucket_ids: [bucket_id] }))
    fetchGoogleQuotaBuckets.mockResolvedValue({ buckets })
    const first = mountView().wrapper
    await flushPromises()
    expect(first.find('[data-testid="google-quota-empty"]').exists()).toBe(true)
    expect(fetchGoogleQuotaBuckets).not.toHaveBeenCalled()
    expect(first.get<HTMLButtonElement>('[data-testid="google-quota-save"]').element.disabled).toBe(true)
    await first.get('[data-testid="google-quota-account-select"]').setValue('1')
    await first.get('[data-testid="google-quota-fetch"]').trigger('click')
    await flushPromises()
    expect(fetchGoogleQuotaBuckets).toHaveBeenCalledWith({ account_id: 1 })
    expect(first.findAll('[data-testid="google-quota-list"] tbody tr')).toHaveLength(5)
    expect(first.findAll<HTMLInputElement>('input[type="checkbox"]').every(input => input.element.checked)).toBe(true)
    expect(first.find('[data-testid="google-quota-gemini-argon-wtu-5h"]').exists()).toBe(false)
    const detail = first.get('[data-testid="google-quota-description"]')
    expect(detail.text()).toContain('<b>Upstream description</b>')
    expect(detail.find('b').exists()).toBe(false)
    expect(updateGoogleSettings).not.toHaveBeenCalled()
    await first.get('[data-testid="google-quota-save"]').trigger('click')
    await flushPromises()
    expect(updateGoogleSettings).toHaveBeenLastCalledWith({ antigravity_quota_bucket_catalog: catalog })
    expect(first.get<HTMLButtonElement>('[data-testid="google-quota-save"]').element.disabled).toBe(true)
    first.unmount()

    const reopened = mountView().wrapper
    await flushPromises()
    expect(reopened.findAll('[data-testid="google-quota-list"] tbody tr')).toHaveLength(5)
    expect(reopened.text()).toContain('Gemini Models')
    expect(reopened.text()).toContain('Claude and GPT')
    expect(reopened.text()).toContain('Gemini 4 Argon')
    expect(reopened.get('[data-testid="google-quota-description"]').text()).toContain('<b>Upstream description</b>')
    expect(reopened.get('[data-testid="google-quota-gemini-weekly"]').element.closest('tr')?.title).toBe('gemini-weekly')
    await reopened.get('[data-testid="google-quota-account-select"]').setValue('1')
    await reopened.get('[data-testid="google-quota-fetch"]').trigger('click')
    await flushPromises()
    expect(reopened.get<HTMLButtonElement>('[data-testid="google-quota-save"]').element.disabled).toBe(true)
    fetchGoogleQuotaBuckets.mockResolvedValueOnce({ buckets: buckets.map(row => ({ ...row, group_description: row.group_key === 'gemini' ? 'Updated quota description' : row.group_description })) })
    await reopened.get('[data-testid="google-quota-fetch"]').trigger('click')
    await flushPromises()
    expect(reopened.get<HTMLButtonElement>('[data-testid="google-quota-save"]').element.disabled).toBe(false)
    const prefix = reopened.get('[data-testid="google-quota-prefix-gemini-weekly"]')
    await prefix.setValue('a'.repeat(13))
    expect(reopened.get<HTMLButtonElement>('[data-testid="google-quota-save"]').element.disabled).toBe(true)
    await prefix.setValue(String.fromCodePoint(0x10400).repeat(12))
    expect(prefix.attributes('aria-invalid')).toBe('false')
    await prefix.setValue(' G ')
    expect(reopened.get('[data-testid="google-quota-preview-gemini-weekly"]').text()).toBe('G')
    await reopened.get('[data-testid="google-quota-gemini-argon-wtu-weekly"]').setValue(false)
    await reopened.get('[data-testid="google-quota-save"]').trigger('click')
    await flushPromises()
    expect(updateGoogleSettings).toHaveBeenLastCalledWith({
      antigravity_quota_bucket_catalog: catalog.map(row => ({ ...row, group_description: row.group_key === 'gemini' ? 'Updated quota description' : row.group_description })),
      antigravity_hidden_quota_windows: [{ group_key: 'gemini-argon-wtu', window: 'weekly' }],
      antigravity_quota_tag_prefixes: [{ group_key: 'gemini', window: 'weekly', tag_prefix: 'G' }],
    })
    reopened.unmount()

    const confirmed = mountView().wrapper
    await flushPromises()
    expect(confirmed.findAll('[data-testid="google-quota-list"] tbody tr')).toHaveLength(5)
    expect(confirmed.get('[data-testid="google-quota-description"]').text()).toBe('Updated quota description')
    expect(confirmed.get<HTMLInputElement>('[data-testid="google-quota-prefix-gemini-weekly"]').element.value).toBe('G')
    expect(confirmed.get<HTMLInputElement>('[data-testid="google-quota-gemini-argon-wtu-weekly"]').element.checked).toBe(false)
    fetchGoogleQuotaBuckets.mockResolvedValueOnce({ buckets: [bucket('gemini', 'weekly'), bucket('gemini', 'weekly'), bucket('gemini-argon-wtu', 'custom-14d'),
      { ...bucket('', '5h', 'unmapped-bucket'), mappable: false, warning: 'Unmapped' }] })
    await confirmed.get('[data-testid="google-quota-account-select"]').setValue('1')
    await confirmed.get('[data-testid="google-quota-fetch"]').trigger('click')
    await flushPromises()
    expect(confirmed.findAll('[data-testid="google-quota-gemini-weekly"]')).toHaveLength(1)
    expect(confirmed.get<HTMLInputElement>('[data-testid="google-quota-prefix-gemini-weekly"]').element.value).toBe('G')
    expect(confirmed.get<HTMLInputElement>('[data-testid="google-quota-gemini-argon-wtu-weekly"]').element.checked).toBe(false)
    expect(confirmed.text()).toContain('custom-14d')
    expect(confirmed.get('[data-testid="google-quota-unmappable"] input[type="checkbox"]').attributes('disabled')).toBeDefined()
    expect(confirmed.get('[data-testid="google-quota-unmappable"] input[type="text"]').attributes('disabled')).toBeDefined()
    confirmed.unmount()
  })

  it('keeps quota drafts on empty or failed fetches and ignores older account searches', async () => {
    getGoogleSettings.mockResolvedValueOnce({ ...initial, antigravity_quota_tag_prefixes: [{ group_key: 'prefix-only', window: 'monthly', tag_prefix: 'P' }] })
    const { wrapper } = mountView()
    await flushPromises()
    await wrapper.get('[data-testid="google-quota-account-select"]').setValue('1')
    await wrapper.get('[data-testid="google-quota-gemini-weekly"]').setValue(true)
    fetchGoogleQuotaBuckets.mockResolvedValueOnce({ buckets: [] }).mockRejectedValueOnce(new Error('failed'))
    await wrapper.get('[data-testid="google-quota-fetch"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="google-quota-fetch"]').trigger('click')
    await flushPromises()
    expect(wrapper.get<HTMLInputElement>('[data-testid="google-quota-gemini-weekly"]').element.checked).toBe(true)
    expect(wrapper.get<HTMLInputElement>('[data-testid="google-quota-prefix-prefix-only-monthly"]').element.value).toBe('P')
    expect(wrapper.find('[data-testid="google-quota-error"]').exists()).toBe(true)
    let finishOld!: (accounts: unknown[]) => void
    getGoogleModelListAccounts.mockImplementationOnce(() => new Promise(resolve => { finishOld = resolve })).mockResolvedValueOnce([account(3)])
    const select = wrapper.getComponent('[data-testid="google-free-account-select"]')
    select.vm.$emit('search', 'old')
    select.vm.$emit('search', 'new')
    await flushPromises()
    finishOld([account(9)])
    await flushPromises()
    expect(select.text()).toContain('AG 3')
    expect(select.text()).not.toContain('AG 9')
    expect(getGoogleModelListAccounts).toHaveBeenCalledWith({ q: '' })
    expect(getGoogleModelListAccounts).toHaveBeenCalledWith({ tier: 'free', q: '' })
    expect(getGoogleModelListAccounts).toHaveBeenCalledWith({ tier: 'paid', q: '' })
    wrapper.unmount()
  })
})
