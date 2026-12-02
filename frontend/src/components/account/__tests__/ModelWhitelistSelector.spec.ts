import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import {
  BUILTIN_PLATFORM_CATALOG,
  resetPlatformCatalog,
  setPlatformCatalog
} from '@/constants/platformCatalog'
import { createPinia, setActivePinia } from 'pinia'
import { defineComponent } from 'vue'

beforeEach(() => setActivePinia(createPinia()))
import ModelWhitelistSelector from '../ModelWhitelistSelector.vue'
import { useGoogleSettingsStore } from '@/stores/googleSettings'
import { getGoogleSettings, updateGoogleSettings } from '@/api/admin/settings'

vi.mock('@/api/admin/settings', () => ({
  getGoogleSettings: vi.fn(),
  updateGoogleSettings: vi.fn()
}))

const {
  copyToClipboard,
  showError,
  showSuccess,
  showInfo,
  showWarning,
  syncUpstreamModels,
  syncUpstreamModelsPreview
} = vi.hoisted(() => ({
  copyToClipboard: vi.fn().mockResolvedValue(true),
  showError: vi.fn(),
  showSuccess: vi.fn(),
  showInfo: vi.fn(),
  showWarning: vi.fn(),
  syncUpstreamModels: vi.fn(),
  syncUpstreamModelsPreview: vi.fn()
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({
    showError,
    showSuccess,
    showInfo,
    showWarning
  })
}))

vi.mock('@/api/admin/accounts', () => ({
  accountsAPI: {
    syncUpstreamModels,
    syncUpstreamModelsPreview
  }
}))

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string, params?: Record<string, unknown>) => {
        if (key === 'common.copy') return '复制'
        if (key === 'admin.accounts.modelMappingConflict') {
          return `Model mapping conflict: ${params?.from} → ${params?.to}`
        }
        if (key === 'admin.accounts.syncUpstreamModelsError') {
          return `${key}: ${params?.message}`
        }
        if (key === 'admin.accounts.modelCount') {
          return `${key}:${params?.count ?? ''}`
        }
        return key
      }
    })
  }
})

vi.mock('@/composables/useClipboard', () => ({
  useClipboard: () => ({
    copyToClipboard
  })
}))

const IconStub = defineComponent({
  name: 'Icon',
  template: '<span />'
})

const ModelIconStub = defineComponent({
  name: 'ModelIcon',
  template: '<span />'
})

function deferred<T>() {
  let resolve!: (value: T) => void
  let reject!: (reason?: unknown) => void
  const promise = new Promise<T>((done, fail) => {
    resolve = done
    reject = fail
  })
  return { promise, resolve, reject }
}

function mountSelector(props: Record<string, unknown> = {}) {
  return mount(ModelWhitelistSelector, {
    props: {
      modelValue: [],
      platform: 'openai',
      ...props,
    },
    global: {
      stubs: {
        Icon: IconStub,
        ModelIcon: ModelIconStub
      }
    }
  })
}

function syncButton(wrapper: ReturnType<typeof mountSelector>) {
  return wrapper.get('[data-testid="sync-upstream-models"]')
}

function findModelRow(wrapper: ReturnType<typeof mountSelector>, modelId: string) {
  const row = wrapper
    .findAll('[data-testid="model-option"]')
    .find(candidate => candidate.text().includes(modelId))

  if (!row) {
    throw new Error(`Model row not found: ${modelId}`)
  }

  return row
}

describe('ModelWhitelistSelector', () => {
  it('loads related candidates on click and routes AG selection through optional callbacks in both modes', async () => {
    const updateModels = vi.fn().mockResolvedValue(true)
    const loadRelatedModels = vi.fn().mockResolvedValue(['fresh-model', 'saved'])
    const wrapper = mountSelector({ platform: 'antigravity', modelValue: ['saved'], showSelection: false,
      loadRelatedModels, updateModels, clearAllTooltip: 'inherit site catalog' })
    expect(loadRelatedModels).not.toHaveBeenCalled()
    expect(wrapper.find('div.cursor-pointer').exists()).toBe(false)
    await wrapper.get('[data-testid="fill-related-models"]').trigger('click')
    await flushPromises()
    expect(updateModels).toHaveBeenCalledWith(['saved', 'fresh-model'], 'related')
    const pending = deferred<string[]>()
    loadRelatedModels.mockReturnValueOnce(pending.promise)
    await wrapper.get('[data-testid="fill-related-models"]').trigger('click')
    expect(wrapper.vm.isPending).toBe(true)
    await wrapper.get('[data-testid="clear-all-models"]').trigger('click')
    expect(wrapper.vm.isPending).toBe(false)
    pending.resolve(['late-model'])
    await flushPromises()
    expect(updateModels).toHaveBeenCalledTimes(1)
    expect(wrapper.emitted('clear-all')).toEqual([[]])
    expect(wrapper.get('[data-testid="clear-all-models"]').attributes('title')).toBe('inherit site catalog')
    wrapper.unmount()
  })

  it('offers configured custom IDs and retained selections without loading administrator settings', async () => {
    useGoogleSettingsStore().settings = {
      antigravity_model_ids: ['custom-ag-model'], antigravity_hidden_quota_windows: []
    }
    const wrapper = mountSelector({ platform: 'antigravity', modelValue: ['saved-hidden-model'] })
    await wrapper.get('div.cursor-pointer').trigger('click')
    expect(wrapper.findAll('[data-testid="model-option"]').map(row => row.text())).toEqual([
      'custom-ag-model', 'saved-hidden-model'
    ])
    await findModelRow(wrapper, 'custom-ag-model').get('[data-testid="select-model"]').trigger('click')
    expect(wrapper.emitted('update:modelValue')).toEqual([[['saved-hidden-model', 'custom-ag-model']]])
    expect(getGoogleSettings).not.toHaveBeenCalled()
    expect(updateGoogleSettings).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it.each([{ platforms: ['antigravity', 'gemini'] }, { platforms: [] }])('merges candidate sources before deduplicating shared IDs for $platforms', async ({ platforms }) => {
    useGoogleSettingsStore().settings = {
      antigravity_model_ids: ['custom-ag-model'], antigravity_hidden_quota_windows: []
    }
    const wrapper = mountSelector({ platform: undefined, platforms })
    await wrapper.get('div.cursor-pointer').trigger('click')
    const ids = wrapper.findAll('[data-testid="model-option"]').map(row => row.text())
    expect(ids).toContain('custom-ag-model')
    expect(ids).toContain('gemini-3-flash')
    expect(ids.filter(id => id === 'gemini-3-flash')).toHaveLength(1)
    expect(ids).not.toContain('gemini-4-argon-high')
    expect(getGoogleSettings).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('refreshes candidates after a successful save without rewriting selection or wildcard mappings', async () => {
    const settings = useGoogleSettingsStore()
    settings.settings = { antigravity_model_ids: ['old-ag'], antigravity_hidden_quota_windows: [] }
    const mappings = [{ from: 'custom-*', to: 'upstream-model' }, { from: 'hidden', to: 'hidden-target' }]
    const wrapper = mountSelector({ platform: 'antigravity', modelValue: ['old-ag', 'saved-hidden'], modelMappings: mappings })
    await wrapper.get('div.cursor-pointer').trigger('click')
    vi.mocked(updateGoogleSettings).mockResolvedValueOnce({
      antigravity_model_ids: ['custom-new'], antigravity_hidden_quota_windows: []
    })
    await settings.save({ antigravity_model_ids: ['custom-new'] })
    await flushPromises()
    expect(wrapper.findAll('[data-testid="model-option"]').map(row => row.text())).toEqual([
      'custom-new', 'old-ag', 'saved-hidden'
    ])
    expect(wrapper.emitted('update:modelValue')).toBeUndefined()
    expect(wrapper.props('modelMappings')).toEqual(mappings)
    wrapper.unmount()
  })

  it('retains the last catalog and selected options when a refresh fails', async () => {
    const settings = useGoogleSettingsStore()
    settings.settings = { antigravity_model_ids: ['last-known'], antigravity_hidden_quota_windows: [] }
    vi.mocked(getGoogleSettings).mockRejectedValueOnce(new Error('unavailable'))
    const wrapper = mountSelector({ platform: 'antigravity', modelValue: ['saved-hidden'] })
    await expect(settings.load({ force: true })).rejects.toThrow('unavailable')
    await wrapper.get('div.cursor-pointer').trigger('click')
    expect(wrapper.findAll('[data-testid="model-option"]').map(row => row.text())).toEqual(['last-known', 'saved-hidden'])
    expect(wrapper.emitted('update:modelValue')).toBeUndefined()
    wrapper.unmount()
  })

  it('uses an explicit user-visible group catalog without exposing administrator-only candidates or requesting settings', async () => {
    useGoogleSettingsStore().settings = { antigravity_model_ids: ['admin-directory-model'], antigravity_hidden_quota_windows: [] }
    const wrapper = mountSelector({ platform: undefined, availableModels: ['visible-group-model'], modelValue: ['saved-custom'] })
    await wrapper.get('div.cursor-pointer').trigger('click')
    expect(wrapper.findAll('[data-testid="model-option"]').map(row => row.text())).toEqual(['visible-group-model', 'saved-custom'])
    expect(getGoogleSettings).not.toHaveBeenCalled()
    expect(updateGoogleSettings).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('retains the current directory and selected options when a settings save fails', async () => {
    const settings = useGoogleSettingsStore()
    settings.settings = { antigravity_model_ids: ['last-known'], antigravity_hidden_quota_windows: [] }
    vi.mocked(updateGoogleSettings).mockRejectedValueOnce(new Error('save failed'))
    const wrapper = mountSelector({ platform: 'antigravity', modelValue: ['saved-custom'] })
    await expect(settings.save({ antigravity_model_ids: ['draft-model'] })).rejects.toThrow('save failed')
    await wrapper.get('div.cursor-pointer').trigger('click')
    expect(wrapper.findAll('[data-testid="model-option"]').map(row => row.text())).toEqual(['last-known', 'saved-custom'])
    expect(wrapper.emitted('update:modelValue')).toBeUndefined()
    wrapper.unmount()
  })

  it('retains selections as options even when an explicit candidate catalog is empty', async () => {
    const wrapper = mountSelector({ modelValue: ['saved-custom'], availableModels: [] })
    await wrapper.get('div.cursor-pointer').trigger('click')
    expect(findModelRow(wrapper, 'saved-custom').exists()).toBe(true)
    expect(getGoogleSettings).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('keeps Antigravity upstream synchronization independent of the display directory', async () => {
    useGoogleSettingsStore().settings = { antigravity_model_ids: ['visible'], antigravity_hidden_quota_windows: [] }
    syncUpstreamModels.mockResolvedValueOnce({ models: ['upstream-hidden'] })
    const wrapper = mountSelector({ platform: 'antigravity', accountId: 42, modelValue: ['saved-hidden'] })
    await wrapper.vm.syncUpstreamModels()
    expect(wrapper.emitted('update:modelValue')).toEqual([[['saved-hidden', 'upstream-hidden']]])
    wrapper.unmount()
  })

  it('syncs an explicit account catalog with metadata while retaining selected models', async () => {
    const catalog = { models: ['future-model'], metadata: { 'future-model': { id: 'future-model', display_name: 'Future', supported_reasoning_levels: ['high'] } } }
    syncUpstreamModels.mockResolvedValue(catalog)
    const wrapper = mountSelector({ accountId: 42, accountType: 'oauth', modelValue: ['manual'], availableModels: [] })
    await wrapper.findAll('button').find(button => button.text() === 'admin.accounts.syncUpstreamModels')!.trigger('click')
    await flushPromises()
    expect(syncUpstreamModels).toHaveBeenCalledWith(42)
    expect(wrapper.emitted('upstream-catalog')).toEqual([[catalog]])
    expect(wrapper.emitted('update:modelValue')).toEqual([[['manual', 'future-model']]])
    wrapper.unmount()
  })

  it.each(['empty', 'failure', 'switch', 'unmount'])('preserves selection on %s during explicit sync', async mode => {
    let resolve!: (value: unknown) => void
    let reject!: (reason: Error) => void
    syncUpstreamModels.mockReturnValue(new Promise((done, fail) => { resolve = done; reject = fail }))
    const wrapper = mountSelector({ accountId: 42, accountType: 'oauth', modelValue: ['manual'], availableModels: [] })
    await wrapper.findAll('button').find(button => button.text() === 'admin.accounts.syncUpstreamModels')!.trigger('click')
    if (mode === 'switch') await wrapper.setProps({ accountId: 43 })
    if (mode === 'unmount') wrapper.unmount()
    if (mode === 'failure') reject(new Error('denied'))
    else resolve({ models: mode === 'empty' ? [] : ['late'] })
    await flushPromises()
    expect(wrapper.emitted('update:modelValue')).toBeUndefined()
    if (mode === 'empty') expect(showInfo).toHaveBeenCalledWith('admin.accounts.syncUpstreamModelsEmpty')
    if (mode === 'failure') expect(showError).toHaveBeenCalled()
    if (mode === 'switch' || mode === 'unmount') expect(wrapper.emitted('upstream-catalog')).toBeUndefined()
    if (mode !== 'unmount') wrapper.unmount()
  })
  beforeEach(() => {
    vi.mocked(getGoogleSettings).mockReset()
    vi.mocked(updateGoogleSettings).mockReset()
    copyToClipboard.mockClear()
    showError.mockReset()
    showSuccess.mockReset()
    showInfo.mockReset()
    showWarning.mockReset()
    syncUpstreamModels.mockReset()
    syncUpstreamModelsPreview.mockReset()
  })

  afterEach(() => {
    resetPlatformCatalog()
  })

  it.each(['anthropic', 'openai', 'gemini', 'antigravity', 'grok', 'kimi', 'zhipu', 'deepseek', 'minimax', 'opencode_go', 'command_code', 'cline'])(
    'supports upstream sync for %s saved accounts and creation previews',
    (platform) => {
      const wrappers = [
        mountSelector({ platform, accountId: 46 }),
        mountSelector({ platform, syncCredentials: { platform, type: 'apikey', api_key: 'test-key' } })
      ]
      for (const wrapper of wrappers) {
        expect(wrapper.findAll('button').some(button => button.text() === 'admin.accounts.syncUpstreamModels')).toBe(true)
        wrapper.unmount()
      }
    }
  )

  it.each(['typesafe', 'unregistered'])(
    'hides upstream sync for unsupported %s saved accounts and creation previews',
    (platform) => {
      const wrappers = [
        mountSelector({ platform, accountId: 46 }),
        mountSelector({ platform, syncCredentials: { platform, type: 'apikey', api_key: 'test-key' } })
      ]
      for (const wrapper of wrappers) {
        expect(wrapper.findAll('button').some(button => button.text() === 'admin.accounts.syncUpstreamModels')).toBe(false)
        wrapper.unmount()
      }
      expect(syncUpstreamModels).not.toHaveBeenCalled()
      expect(syncUpstreamModelsPreview).not.toHaveBeenCalled()
    }
  )

  it('requires a supported request builder for newly registered platforms', async () => {
    const wrapper = mountSelector({ platform: 'acme_router', accountId: 46 })
    const platforms = [
      ...BUILTIN_PLATFORM_CATALOG.platforms,
      { id: 'acme_router', display_name: 'Acme Router', gateway: 'openai' as const, cn_provider: false }
    ]
    setPlatformCatalog({ ...BUILTIN_PLATFORM_CATALOG, platforms })
    await flushPromises()
    expect(wrapper.findAll('button').some(button => button.text() === 'admin.accounts.syncUpstreamModels')).toBe(false)

    setPlatformCatalog({
      ...BUILTIN_PLATFORM_CATALOG,
      platforms: platforms.map(spec => spec.id === 'acme_router'
        ? { ...spec, multi_protocol: { default_mode: 'default', routing: 'by_inbound', modes: [] } }
        : spec)
    })
    await flushPromises()
    expect(wrapper.findAll('button').some(button => button.text() === 'admin.accounts.syncUpstreamModels')).toBe(true)
    wrapper.unmount()
  })

  it.each(['claude-*', '*', 'gpt-*-mini'])(
    'rejects wildcard whitelist entry %s without clearing the input', async (model) => {
      const wrapper = mountSelector({ modelValue: ['gpt-5'] })
      const input = wrapper.get('input[placeholder="admin.accounts.enterCustomModelName"]')
      await input.setValue(model)
      await wrapper.findAll('button').find(button => button.text() === 'admin.accounts.addModel')!.trigger('click')

      expect(wrapper.emitted('update:modelValue')).toBeUndefined()
      expect(showInfo).toHaveBeenCalledWith('admin.accounts.modelWildcardNotSupported')
      expect((input.element as HTMLInputElement).value).toBe(model)
    }
  )

  it('rejects wildcard entries submitted with Enter and accepts a corrected exact model', async () => {
    const wrapper = mountSelector()
    const input = wrapper.get('input[placeholder="admin.accounts.enterCustomModelName"]')
    await input.setValue(' claude-* ')
    await input.trigger('keydown.enter')
    expect(wrapper.emitted('update:modelValue')).toBeUndefined()
    expect(showInfo).toHaveBeenCalledWith('admin.accounts.modelWildcardNotSupported')

    await input.setValue(' claude-sonnet-4-5 ')
    await input.trigger('keydown.enter')
    expect(wrapper.emitted('update:modelValue')).toEqual([[['claude-sonnet-4-5']]])
    expect((input.element as HTMLInputElement).value).toBe('')
  })

  it('rejects a custom whitelist model that is already mapped to a different target', async () => {
    const wrapper = mountSelector({ modelMappings: [{ from: 'gpt-latest', to: 'deepseek-chat' }] })
    await wrapper.get('input[placeholder="admin.accounts.enterCustomModelName"]').setValue(' gpt-latest ')
    await wrapper.findAll('button').find(button => button.text() === 'admin.accounts.addModel')!.trigger('click')

    expect(wrapper.emitted('update:modelValue')).toBeUndefined()
    expect(showInfo).toHaveBeenCalledWith(expect.stringContaining('gpt-latest → deepseek-chat'))
  })

  it('keeps the existing duplicate identity warning before checking mappings', async () => {
    const wrapper = mountSelector({ modelValue: ['gpt-latest'], modelMappings: [{ from: 'gpt-latest', to: 'deepseek-chat' }] })
    await wrapper.get('input[placeholder="admin.accounts.enterCustomModelName"]').setValue('gpt-latest')
    await wrapper.findAll('button').find(button => button.text() === 'admin.accounts.addModel')!.trigger('click')
    expect(showInfo).toHaveBeenCalledWith('admin.accounts.modelExists')
    expect(wrapper.emitted('update:modelValue')).toBeUndefined()
  })

  it('allows matching identity mapping as a whitelist model', async () => {
    const wrapper = mountSelector({ modelMappings: [{ from: 'gpt-latest', to: 'gpt-latest' }] })
    await wrapper.get('input[placeholder="admin.accounts.enterCustomModelName"]').setValue('gpt-latest')
    await wrapper.findAll('button').find(button => button.text() === 'admin.accounts.addModel')!.trigger('click')
    expect(wrapper.emitted('update:modelValue')).toEqual([[['gpt-latest']]])
  })

  it('still allows custom models without a mapping prop', async () => {
    const wrapper = mountSelector()
    await wrapper.get('input[placeholder="admin.accounts.enterCustomModelName"]').setValue('custom-model')
    await wrapper.findAll('button').find(button => button.text() === 'admin.accounts.addModel')!.trigger('click')
    expect(wrapper.emitted('update:modelValue')).toEqual([[['custom-model']]])
  })

  it('copies a model ID without selecting the model', async () => {
    const wrapper = mountSelector()
    await wrapper.get('div.cursor-pointer').trigger('click')

    const row = findModelRow(wrapper, 'gpt-5.6-sol')

    const copyButton = row.get('[data-testid="copy-model-id"]')
    expect(copyButton.attributes('aria-label')).toBe('复制 gpt-5.6-sol')

    await copyButton.trigger('click')
    await flushPromises()

    expect(copyToClipboard).toHaveBeenCalledWith('gpt-5.6-sol')
    expect(wrapper.emitted('update:modelValue')).toBeUndefined()
  })

  it('keeps the existing model selection behavior', async () => {
    const wrapper = mountSelector()
    await wrapper.get('div.cursor-pointer').trigger('click')

    const row = findModelRow(wrapper, 'gpt-5.6-sol')
    await row.get('[data-testid="select-model"]').trigger('click')

    expect(wrapper.emitted('update:modelValue')).toEqual([[['gpt-5.6-sol']]])
    expect(copyToClipboard).not.toHaveBeenCalled()
  })

  it('warns when model IDs sync but capability metadata is incomplete', async () => {
    syncUpstreamModels.mockResolvedValue({
      models: ['x-preview-f-free'],
      warnings: [
        {
          code: 'upstream_model_metadata_incomplete',
          message: 'Model IDs were synced, but capability metadata could not be updated.'
        }
      ]
    })
    const wrapper = mountSelector({ accountId: 46 })

    const syncButton = wrapper
      .findAll('button')
      .find(button => button.text() === 'admin.accounts.syncUpstreamModels')
    expect(syncButton).toBeDefined()
    await syncButton!.trigger('click')
    await flushPromises()

    expect(wrapper.emitted('update:modelValue')).toEqual([[['x-preview-f-free']]])
    expect(showWarning).toHaveBeenCalledWith('admin.accounts.syncUpstreamModelsMetadataIncomplete')
    expect(showSuccess).not.toHaveBeenCalled()
  })

  it('shows the backend message when upstream sync is rejected', async () => {
    syncUpstreamModels.mockRejectedValue({
      status: 400,
      code: 'BAD_REQUEST',
      message: 'Vertex API key accounts do not support upstream model listing'
    })
    const wrapper = mountSelector({ platform: 'gemini', accountId: 174 })

    const syncButton = wrapper
      .findAll('button')
      .find(button => button.text() === 'admin.accounts.syncUpstreamModels')
    expect(syncButton).toBeDefined()
    await syncButton!.trigger('click')
    await flushPromises()

    expect(showError).toHaveBeenCalledWith(
      'admin.accounts.syncUpstreamModelsError: Vertex API key accounts do not support upstream model listing'
    )
  })

  it('shows success and a partial warning when some capabilities were saved', async () => {
    syncUpstreamModels.mockResolvedValue({
      models: ['gpt-6-astra', 'gpt-image-2'],
      warnings: [
        {
          code: 'upstream_model_metadata_partial',
          message: 'Some model capabilities were saved; remaining models are still incomplete.'
        }
      ]
    })
    const wrapper = mount(ModelWhitelistSelector, {
      props: {
        modelValue: [],
        platform: 'openai',
        accountId: 46
      },
      global: {
        stubs: {
          ModelIcon: true
        }
      }
    })

    const syncButton = wrapper
      .findAll('button')
      .find(button => button.text() === 'admin.accounts.syncUpstreamModels')
    expect(syncButton).toBeDefined()
    await syncButton!.trigger('click')
    await flushPromises()

    expect(wrapper.emitted('update:modelValue')).toEqual([[['gpt-6-astra', 'gpt-image-2']]])
    expect(showSuccess).toHaveBeenCalledWith('admin.accounts.syncUpstreamModelsSuccess')
    expect(showWarning).toHaveBeenCalledWith('admin.accounts.syncUpstreamModelsMetadataPartial')
  })

  it('reports a successful preview so account creation can persist metadata', async () => {
    syncUpstreamModelsPreview.mockResolvedValue({
      models: ['x-preview-f-free'],
      metadata: {
        'x-preview-f-free': {
          id: 'x-preview-f-free',
          reasoning: true,
          supported_reasoning_levels: ['low', 'high', 'max'],
        },
      },
    })
    const wrapper = mountSelector({
      syncCredentials: {
        platform: 'openai',
        type: 'apikey',
        base_url: 'https://opencode.ai/zen/v1',
        api_key: 'test-key',
      },
    })
    const syncButton = wrapper
      .findAll('button')
      .find(button => button.text() === 'admin.accounts.syncUpstreamModels')

    expect(syncButton).toBeDefined()
    await syncButton?.trigger('click')
    await flushPromises()

    expect(syncUpstreamModelsPreview).toHaveBeenCalledOnce()
    expect(wrapper.emitted('upstream-synced')).toEqual([[]])
    expect(wrapper.emitted('update:modelValue')).toEqual([[['x-preview-f-free']]])
  })

  it('does not append configured fallback IDs', async () => {
    syncUpstreamModels.mockResolvedValue({
      models: ['composer-2.5'],
      discovery_source: 'configured_fallback',
      warnings: [{ code: 'grok_model_catalog_configured_fallback', message: 'fallback' }]
    })
    const wrapper = mountSelector({ platform: 'grok', accountId: 46, modelValue: ['grok-4.7'] })
    const button = wrapper.findAll('button').find(b => b.text() === 'admin.accounts.syncUpstreamModels')!
    await button.trigger('click')
    await flushPromises()
    expect(wrapper.emitted('update:modelValue')).toBeUndefined()
    expect(showWarning).toHaveBeenCalledWith('admin.accounts.grokModelDiagnostics.configuredFallback')
    expect(showSuccess).not.toHaveBeenCalled()
    expect(wrapper.emitted('upstream-sync-finished')).toHaveLength(1)
  })

  it('still appends a real catalog when capability metadata is incomplete', async () => {
    syncUpstreamModels.mockResolvedValue({
      models: ['grok-4.7'],
      discovery_source: 'upstream',
      warnings: [{ code: 'upstream_model_metadata_incomplete', message: 'incomplete' }]
    })
    const wrapper = mountSelector({ platform: 'grok', accountId: 46, modelValue: ['grok-4'] })
    const button = wrapper.findAll('button').find(b => b.text() === 'admin.accounts.syncUpstreamModels')!
    await button.trigger('click')
    await flushPromises()
    expect(wrapper.emitted('update:modelValue')).toEqual([[['grok-4', 'grok-4.7']]])
    expect(showWarning).toHaveBeenCalledWith('admin.accounts.syncUpstreamModelsMetadataIncomplete')
    expect(showSuccess).not.toHaveBeenCalled()
    expect(wrapper.emitted('upstream-sync-finished')).toHaveLength(1)
    expect(wrapper.emitted('upstream-synced')).toBeUndefined()
  })

  it('keeps appending models when a non-grok sync omits discovery fields', async () => {
    syncUpstreamModels.mockResolvedValue({ models: ['gpt-6'] })
    const wrapper = mountSelector({ platform: 'openai', accountId: 46, modelValue: [] })
    const button = wrapper.findAll('button').find(b => b.text() === 'admin.accounts.syncUpstreamModels')!
    await button.trigger('click')
    await flushPromises()
    expect(wrapper.emitted('update:modelValue')).toEqual([[['gpt-6']]])
    expect(showSuccess).toHaveBeenCalledWith('admin.accounts.syncUpstreamModelsSuccess')
    expect(wrapper.emitted('upstream-sync-finished')).toHaveLength(1)
    expect(wrapper.emitted('upstream-synced')).toBeUndefined()
  })

  it('keeps creation preview on the original upstream-synced event only', async () => {
    syncUpstreamModelsPreview.mockResolvedValue({
      models: ['grok-4.7'],
      discovery_source: 'upstream'
    })
    const wrapper = mountSelector({
      syncCredentials: {
        platform: 'grok',
        type: 'apikey',
        base_url: 'https://api.x.ai/v1',
        api_key: 'xai-test'
      }
    })
    const button = wrapper.findAll('button').find(b => b.text() === 'admin.accounts.syncUpstreamModels')!
    await button.trigger('click')
    await flushPromises()
    expect(syncUpstreamModels).not.toHaveBeenCalled()
    expect(wrapper.emitted('upstream-synced')).toEqual([[]])
    expect(wrapper.emitted('upstream-sync-finished')).toBeUndefined()
    expect(wrapper.emitted('update:modelValue')).toEqual([[['grok-4.7']]])
  })

  it('does not mark a creation preview synced when the catalog is only a configured fallback', async () => {
    syncUpstreamModelsPreview.mockResolvedValue({
      models: ['composer-2.5'],
      discovery_source: 'configured_fallback',
      warnings: [{ code: 'grok_model_catalog_configured_fallback', message: 'fallback' }]
    })
    const wrapper = mountSelector({
      syncCredentials: {
        platform: 'grok',
        type: 'apikey',
        api_key: 'xai-test'
      }
    })
    const button = wrapper.findAll('button').find(b => b.text() === 'admin.accounts.syncUpstreamModels')!
    await button.trigger('click')
    await flushPromises()
    expect(wrapper.emitted('update:modelValue')).toBeUndefined()
    expect(wrapper.emitted('upstream-synced')).toBeUndefined()
    expect(wrapper.emitted('upstream-sync-finished')).toBeUndefined()
    expect(showWarning).toHaveBeenCalledWith('admin.accounts.grokModelDiagnostics.configuredFallback')
    expect(showSuccess).not.toHaveBeenCalled()
  })

  it('emits completion when a saved account sync fails so the last attempt can refresh', async () => {
    syncUpstreamModels.mockRejectedValue({
      status: 502,
      message: 'upstream unavailable'
    })
    const wrapper = mountSelector({ platform: 'grok', accountId: 46, modelValue: ['grok-4.7'] })
    const button = wrapper.findAll('button').find(b => b.text() === 'admin.accounts.syncUpstreamModels')!
    await button.trigger('click')
    await flushPromises()
    expect(wrapper.emitted('update:modelValue')).toBeUndefined()
    expect(showError).toHaveBeenCalled()
    expect(showSuccess).not.toHaveBeenCalled()
    expect(wrapper.emitted('upstream-sync-finished')).toHaveLength(1)
  })

  it('shows the upstream sync button for OpenCode Go create-account credentials', () => {
    const wrapper = mountSelector({
      platform: 'opencode_go',
      syncCredentials: {
        platform: 'opencode_go',
        type: 'apikey',
        base_url: 'https://opencode.ai/zen/go/v1',
        api_key: 'sk-test',
      },
    })
    const syncButton = wrapper
      .findAll('button')
      .find(button => button.text() === 'admin.accounts.syncUpstreamModels')

    expect(syncButton).toBeDefined()
    expect(syncButton?.exists()).toBe(true)
  })

  it('can hide only the built-in trigger while retaining its public sync action', async () => {
    syncUpstreamModels.mockResolvedValue({ models: ['grok-4.7'], discovery_source: 'upstream' })
    const wrapper = mountSelector({ platform: 'grok', accountId: 46, showSyncButton: false })
    expect(wrapper.find('[data-testid="sync-upstream-models"]').exists()).toBe(false)
    await wrapper.vm.syncUpstreamModels()
    await flushPromises()
    expect(syncUpstreamModels).toHaveBeenCalledTimes(1)
    expect(syncUpstreamModels).toHaveBeenCalledWith(46)
    expect(wrapper.emitted('update:modelValue')).toEqual([[['grok-4.7']]])
    expect(wrapper.emitted('upstream-sync-finished')).toEqual([[]])
    wrapper.unmount()
  })

  it('keeps the public busy flag on the newer sync when an older account sync settles', async () => {
    const first = deferred<any>()
    const second = deferred<any>()
    syncUpstreamModels.mockImplementation((id: number) => (id === 1 ? first.promise : second.promise))
    const wrapper = mountSelector({ platform: 'grok', accountId: 1, modelValue: ['a-local'], showSyncButton: false })

    const firstSync = wrapper.vm.syncUpstreamModels()
    expect(wrapper.vm.isSyncingUpstream).toBe(true)

    await wrapper.setProps({ accountId: 2, modelValue: ['b-local'] })
    expect(wrapper.vm.isSyncingUpstream).toBe(false)
    const secondSync = wrapper.vm.syncUpstreamModels()
    expect(wrapper.vm.isSyncingUpstream).toBe(true)

    first.resolve({ models: ['a-private-catalog'], discovery_source: 'upstream' })
    await firstSync
    await flushPromises()
    expect(wrapper.vm.isSyncingUpstream).toBe(true)
    expect(wrapper.emitted('update:modelValue')).toBeUndefined()
    expect(wrapper.emitted('upstream-sync-finished')).toBeUndefined()
    expect(showSuccess).not.toHaveBeenCalled()
    expect(showWarning).not.toHaveBeenCalled()
    expect(showError).not.toHaveBeenCalled()

    second.resolve({ models: ['b-catalog'], discovery_source: 'upstream' })
    await secondSync
    await flushPromises()
    expect(wrapper.vm.isSyncingUpstream).toBe(false)
    expect(wrapper.emitted('update:modelValue')).toEqual([[['b-local', 'b-catalog']]])
    expect(wrapper.emitted('upstream-sync-finished')).toEqual([[]])
    expect(showSuccess).toHaveBeenCalledTimes(1)
    wrapper.unmount()
  })

  it('still withholds configured fallback ids when the built-in trigger is hidden', async () => {
    syncUpstreamModels.mockResolvedValue({
      models: ['composer-2.5'],
      discovery_source: 'configured_fallback',
      warnings: [{ code: 'grok_model_catalog_configured_fallback', message: 'fallback' }]
    })
    const wrapper = mountSelector({ platform: 'grok', accountId: 46, modelValue: ['grok-4.7'], showSyncButton: false })
    await wrapper.vm.syncUpstreamModels()
    await flushPromises()
    expect(wrapper.find('[data-testid="sync-upstream-models"]').exists()).toBe(false)
    expect(wrapper.emitted('update:modelValue')).toBeUndefined()
    expect(showWarning).toHaveBeenCalledWith('admin.accounts.grokModelDiagnostics.configuredFallback')
    expect(showSuccess).not.toHaveBeenCalled()
    expect(wrapper.emitted('upstream-sync-finished')).toEqual([[]])
    wrapper.unmount()
  })

  it('does not apply an older account sync to the current draft or clear its loading', async () => {
    const first = deferred<any>()
    const second = deferred<any>()
    syncUpstreamModels.mockImplementation((id: number) => (id === 1 ? first.promise : second.promise))
    const wrapper = mountSelector({ platform: 'grok', accountId: 1, modelValue: ['a-local'] })
    await syncButton(wrapper).trigger('click')
    expect((syncButton(wrapper).element as HTMLButtonElement).disabled).toBe(true)

    await wrapper.setProps({ accountId: 2, modelValue: ['b-local'] })
    expect((syncButton(wrapper).element as HTMLButtonElement).disabled).toBe(false)
    await syncButton(wrapper).trigger('click')
    expect(syncUpstreamModels).toHaveBeenNthCalledWith(1, 1)
    expect(syncUpstreamModels).toHaveBeenNthCalledWith(2, 2)
    expect((syncButton(wrapper).element as HTMLButtonElement).disabled).toBe(true)

    first.resolve({ models: ['a-private-catalog'], discovery_source: 'upstream' })
    await flushPromises()
    expect(wrapper.emitted('update:modelValue')).toBeUndefined()
    expect(showSuccess).not.toHaveBeenCalled()
    expect(showWarning).not.toHaveBeenCalled()
    expect(showError).not.toHaveBeenCalled()
    expect(wrapper.emitted('upstream-sync-finished')).toBeUndefined()
    expect((syncButton(wrapper).element as HTMLButtonElement).disabled).toBe(true)

    second.resolve({ models: ['b-catalog'], discovery_source: 'upstream' })
    await flushPromises()
    expect(wrapper.emitted('update:modelValue')).toEqual([[['b-local', 'b-catalog']]])
    expect(showSuccess).toHaveBeenCalledTimes(1)
    expect(wrapper.emitted('upstream-sync-finished')).toHaveLength(1)
    expect((syncButton(wrapper).element as HTMLButtonElement).disabled).toBe(false)
  })

  it('does not toast or finish an older account sync that fails during a newer sync', async () => {
    const first = deferred<any>()
    const second = deferred<any>()
    syncUpstreamModels.mockImplementation((id: number) => (id === 1 ? first.promise : second.promise))
    const wrapper = mountSelector({ platform: 'grok', accountId: 1, modelValue: ['a-local'] })
    await syncButton(wrapper).trigger('click')
    await wrapper.setProps({ accountId: 2, modelValue: ['b-local'] })
    await syncButton(wrapper).trigger('click')

    first.reject({ message: 'old account failure' })
    await flushPromises()
    expect(showError).not.toHaveBeenCalled()
    expect(showSuccess).not.toHaveBeenCalled()
    expect(wrapper.emitted('update:modelValue')).toBeUndefined()
    expect(wrapper.emitted('upstream-sync-finished')).toBeUndefined()
    expect((syncButton(wrapper).element as HTMLButtonElement).disabled).toBe(true)

    second.reject({ message: 'current failure' })
    await flushPromises()
    expect(showError).toHaveBeenCalledTimes(1)
    expect(wrapper.emitted('upstream-sync-finished')).toHaveLength(1)
    expect(wrapper.emitted('update:modelValue')).toBeUndefined()
    expect((syncButton(wrapper).element as HTMLButtonElement).disabled).toBe(false)
  })

  it('does not toast when a saved sync fails after the selector is destroyed', async () => {
    const pending = deferred<any>()
    syncUpstreamModels.mockReturnValue(pending.promise)
    const wrapper = mountSelector({ platform: 'grok', accountId: 46, modelValue: ['grok-4.7'] })
    await syncButton(wrapper).trigger('click')
    wrapper.unmount()
    pending.reject({ message: 'old account failure' })
    await flushPromises()
    expect(showError).not.toHaveBeenCalled()
    expect(showSuccess).not.toHaveBeenCalled()
    expect(showWarning).not.toHaveBeenCalled()
  })

  it('显式 availableModels 会覆盖平台默认模型列表', async () => {
    const wrapper = mountSelector({
      modelValue: ['gpt-5.4'],
      availableModels: ['gpt-5.4', 'gpt-5.4-mini', 'gpt-5.3-codex', 'gpt-5.2']
    })

    await wrapper.get('div.cursor-pointer').trigger('click')

    const text = wrapper.text()
    expect(text).toContain('gpt-5.4-mini')
    expect(text).toContain('gpt-5.3-codex')
    expect(text).toContain('gpt-5.2')
    expect(text).not.toContain('gpt-4o')
    expect(text).not.toContain('gpt-5.4-nano')
  })

  it('模型搜索框和自定义输入框按 Enter 不触发表单默认提交', async () => {
    const wrapper = mountSelector()

    await wrapper.get('div.cursor-pointer').trigger('click')

    const searchInput = wrapper.get('input[placeholder="admin.accounts.searchModels"]')
    const searchEnter = new KeyboardEvent('keydown', {
      key: 'Enter',
      bubbles: true,
      cancelable: true
    })
    searchInput.element.dispatchEvent(searchEnter)
    expect(searchEnter.defaultPrevented).toBe(true)

    const customInput = wrapper.get('input[placeholder="admin.accounts.enterCustomModelName"]')
    const customEnter = new KeyboardEvent('keydown', {
      key: 'Enter',
      bubbles: true,
      cancelable: true
    })
    customInput.element.dispatchEvent(customEnter)
    expect(customEnter.defaultPrevented).toBe(true)
  })

  it('显式 availableModels 不会阻止手动填入自定义模型名', async () => {
    const wrapper = mountSelector({
      modelValue: ['gpt-upstream-a'],
      availableModels: ['gpt-upstream-a']
    })

    const customInput = wrapper.get('input[placeholder="admin.accounts.enterCustomModelName"]')
    await customInput.setValue('custom-model-from-user')
    const addButton = wrapper.findAll('button').find(button => button.text().includes('admin.accounts.addModel'))
    expect(addButton).toBeTruthy()
    await addButton!.trigger('click')

    expect(wrapper.emitted('update:modelValue')?.[0]?.[0]).toEqual([
      'gpt-upstream-a',
      'custom-model-from-user'
    ])
  })

  it('显式 availableModels 下填入相关模型使用显式列表', async () => {
    const wrapper = mountSelector({
      accountType: 'oauth',
      modelValue: ['existing-model'],
      availableModels: [' paid-model-a ', '', 'paid-model-b', 'paid-model-a']
    })

    const fillRelatedButton = wrapper
      .findAll('button')
      .find((button) => button.text().includes('admin.accounts.fillRelatedModels'))
    expect(fillRelatedButton).toBeTruthy()

    await fillRelatedButton!.trigger('click')

    expect(wrapper.emitted('update:modelValue')?.[0]?.[0]).toEqual([
      'existing-model',
      'paid-model-a',
      'paid-model-b'
    ])
  })

  it.each(['oauth', 'web'])('OpenAI %s 未取得后端目录时保留已有模型和手动输入', async (accountType) => {
    const wrapper = mountSelector({ accountType, modelValue: ['existing-model'] })
    await wrapper.find('div.cursor-pointer').trigger('click')
    expect(wrapper.text()).not.toContain('gpt-5.5')

    const fillRelatedButton = wrapper
      .findAll('button')
      .find((button) => button.text().includes('admin.accounts.fillRelatedModels'))
    expect(fillRelatedButton).toBeTruthy()

    await fillRelatedButton!.trigger('click')

    expect(wrapper.emitted('update:modelValue')?.[0]?.[0]).toEqual(['existing-model'])
    await wrapper.get('input[placeholder="admin.accounts.enterCustomModelName"]').setValue('manual-model')
    await wrapper.findAll('button').find(button => button.text().includes('admin.accounts.addModel'))!.trigger('click')
    expect(wrapper.emitted('update:modelValue')?.[1]?.[0]).toEqual(['existing-model', 'manual-model'])
  })

  it('父级目录获取与隐藏内置同步入口兼容并保留外部加载状态', async () => {
    const wrapper = mountSelector({
      accountType: 'web',
      accountId: 46,
      availableModels: [],
      showSyncButton: false,
      showUpstreamModelsButton: true,
      upstreamModelsLoading: true
    })
    const button = syncButton(wrapper)
    expect(button.text()).toBe('admin.accounts.fetchingUpstreamModels')
    expect((button.element as HTMLButtonElement).disabled).toBe(true)

    await wrapper.setProps({ upstreamModelsLoading: false })
    expect(button.text()).toBe('admin.accounts.fetchUpstreamModels')
    expect((button.element as HTMLButtonElement).disabled).toBe(false)
    await button.trigger('click')

    expect(wrapper.emitted('fetch-upstream-models')).toEqual([[]])
    expect(syncUpstreamModels).not.toHaveBeenCalled()
    expect(syncUpstreamModelsPreview).not.toHaveBeenCalled()
    expect(wrapper.emitted('upstream-sync-finished')).toBeUndefined()
    expect(wrapper.emitted('update:modelValue')).toBeUndefined()
    wrapper.unmount()
  })
})
