import { beforeEach, describe, expect, it, vi } from 'vitest'
import { effectScope, ref } from 'vue'

vi.mock('@/api/admin/accounts', () => ({
  getAntigravityDefaultModelMapping: vi.fn(),
  getKiroDefaultModelMapping: vi.fn()
}))

import { getAntigravityDefaultModelMapping, getKiroDefaultModelMapping } from '@/api/admin/accounts'
import {
  buildModelMappingObject,
  fetchKiroDefaultMappings,
  getDefaultModelSelection,
  getModelsByPlatform,
  getPresetMappingsByPlatform,
  getModelCatalogPresets,
  getAllModelOptions,
  splitModelMappingObject,
  useAntigravityModelDraft
} from '../useModelWhitelist'
import { BUILTIN_PLATFORM_CATALOG, resetPlatformCatalog, setPlatformCatalog } from '@/constants/platformCatalog'

const importFreshModelWhitelist = async () => {
  vi.resetModules()
  return await import('../useModelWhitelist')
}

describe('useModelWhitelist', () => {
  beforeEach(() => {
    vi.mocked(getAntigravityDefaultModelMapping).mockReset()
    vi.mocked(getKiroDefaultModelMapping).mockReset()
  })

  it('Kimi Coding Plan model options include exact K3.1 IDs', () => {
    for (const platform of ['kimi', 'moonshot']) {
      const models = getModelsByPlatform(platform)
      expect(models).toContain('k3.1-pro')
      expect(models).toContain('k3.1-pro-highspeed')
      expect(models).not.toContain('k3.1')
    }
  })

  it('uses concrete configured Antigravity IDs without changing other providers or requesting mappings', () => {
    const directory = ['custom-ag-model', 'gemini-3-flash']
    expect(getModelsByPlatform('antigravity', directory)).toEqual(directory)
    expect(getDefaultModelSelection('antigravity', { antigravityModelIDs: directory })).toEqual(directory)
    expect(getPresetMappingsByPlatform('antigravity', directory)).toEqual([
      expect.objectContaining({ from: 'custom-ag-model', to: 'custom-ag-model' }),
      expect.objectContaining({ from: 'gemini-3-flash', to: 'gemini-3-flash' })
    ])
    expect(getModelsByPlatform('gemini', directory)).toEqual(getModelsByPlatform('gemini'))
    expect(getAllModelOptions(directory).map(option => option.value)).toContain('custom-ag-model')
    expect(getAllModelOptions([]).map(option => option.value)).toContain('gemini-3-flash')
    expect(getAllModelOptions([]).map(option => option.value)).not.toContain('gemini-4-argon-high')
    expect(getModelsByPlatform('antigravity', [])).toEqual([])
    expect(getAntigravityDefaultModelMapping).not.toHaveBeenCalled()
    expect(getKiroDefaultModelMapping).not.toHaveBeenCalled()
  })

  it('resolves only selected Antigravity aliases and keeps explicit targets through both modes', async () => {
    vi.mocked(getAntigravityDefaultModelMapping).mockResolvedValue({ alias: 'default-target', hidden: 'hidden-target' })
    const scope = effectScope()
    const draft = scope.run(() => useAntigravityModelDraft(() => 'account:1'))!
    draft.reset({ custom: 'custom', explicit: 'user-target' })
    await draft.updateModels(['custom', 'alias', 'explicit'], 'selection')
    expect(draft.serialize()).toEqual({ custom: 'custom', alias: 'default-target', explicit: 'user-target' })
    draft.mode.value = 'mapping'
    draft.mode.value = 'whitelist'
    expect(draft.serialize()).not.toHaveProperty('hidden')
    const saved = draft.serialize()!
    draft.reset(saved)
    expect(draft.allowedModels.value).toEqual(expect.arrayContaining(['custom', 'alias', 'explicit']))
    const alias = draft.mappings.value.find(mapping => mapping.from === 'alias')!
    alias.from = 'renamed-alias'
    expect(draft.allowedModels.value).toContain('renamed-alias')
    expect(draft.allowedModels.value).not.toContain('alias')
    expect(draft.serialize()).toEqual({ custom: 'custom', 'renamed-alias': 'default-target', explicit: 'user-target' })
    draft.removeMapping(draft.mappings.value.indexOf(alias))
    expect(draft.serialize()).toEqual({ custom: 'custom', explicit: 'user-target' })
    await draft.updateModels(['custom', 'alias', 'explicit'], 'selection')
    await draft.updateModels(['custom', 'explicit'], 'selection')
    expect(draft.serialize()).toEqual({ custom: 'custom', explicit: 'user-target' })
    await draft.updateModels(['custom', 'explicit', 'upstream-new'], 'upstream')
    expect(draft.serialize()).toEqual({ custom: 'custom', explicit: 'user-target', 'upstream-new': 'upstream-new' })
    draft.clear()
    expect(draft.serialize()).toBeNull()
    scope.stop()
  })

  it('preserves the Antigravity draft on alias failures and ignores delayed results after clear, edits or source changes', async () => {
    const context = ref('account:1')
    const scope = effectScope()
    const draft = scope.run(() => useAntigravityModelDraft(() => context.value))!
    draft.reset(undefined, ['legacy'])
    expect(draft.serialize()).toEqual({ legacy: 'legacy' })
    vi.mocked(getAntigravityDefaultModelMapping).mockRejectedValueOnce(new Error('mapping unavailable'))
    await expect(draft.updateModels(['legacy', 'alias'], 'selection')).rejects.toThrow('mapping unavailable')
    expect(draft.serialize()).toEqual({ legacy: 'legacy' })
    for (const action of ['clear', 'edit', 'source'] as const) {
      let resolve!: (mapping: Record<string, string>) => void
      vi.mocked(getAntigravityDefaultModelMapping).mockReturnValueOnce(new Promise(done => { resolve = done }))
      const pending = draft.updateModels(['alias'], 'selection')
      if (action === 'clear') draft.clear()
      if (action === 'edit') draft.mappings.value.push({ from: 'manual', to: 'manual-target' })
      if (action === 'source') context.value = 'account:2'
      resolve({ alias: 'default-target' })
      await pending
      expect(draft.serialize() ?? {}).not.toHaveProperty('alias')
    }
    expect(draft.serialize()).toEqual({ manual: 'manual-target' })
    scope.stop()
  })

  it('model discovery candidates leave wildcard and hidden stored mapping entries intact', () => {
    const mappings = [
      { from: 'custom-*', to: 'upstream-model' },
      { from: 'hidden-model', to: 'hidden-target' }
    ]
    expect(getPresetMappingsByPlatform('antigravity', ['custom-new-model'])).toHaveLength(1)
    expect(buildModelMappingObject('mapping', [], mappings)).toEqual({
      'custom-*': 'upstream-model',
      'hidden-model': 'hidden-target'
    })
  })

  it('平台清单中没有内置模型列表的多协议供应商不预填白名单', () => {
    setPlatformCatalog({
      ...BUILTIN_PLATFORM_CATALOG,
      platforms: [
        ...BUILTIN_PLATFORM_CATALOG.platforms,
        {
          id: 'acme_router',
          display_name: 'Acme Router',
          gateway: 'openai',
          cn_provider: false,
          multi_protocol: {
            default_mode: 'standard',
            routing: 'by_model',
            modes: [{ mode: 'standard', base_urls: { chat_completions: 'https://api.acme-router.example/v1' } }]
          }
        }
      ]
    })
    try {
      expect(getModelsByPlatform('acme_router')).toEqual([])
      expect(getModelsByPlatform('kimi').length).toBeGreaterThan(0)
      // Bedrock 保持 Anthropic 模型兼容；真正未知的平台在独立用例中验证。
      expect(getModelsByPlatform('bedrock')).toEqual(getModelsByPlatform('anthropic'))
    } finally {
      resetPlatformCatalog()
    }
  })

  it('openai 模型列表包含 GPT-5.4 官方快照', () => {
    const models = getModelsByPlatform('openai')

    expect(models).toContain('gpt-5.4')
    expect(models).toContain('gpt-5.4-mini')
    expect(models).toContain('gpt-5.4-2026-03-05')
    expect(models).toContain('codex-auto-review')
    expect(models).toContain('gpt-5.6')
    expect(models).toContain('gpt-6')
    expect(models).toContain('gpt-6-astra')
    expect(models).toContain('gpt-6.2-sol')
    expect(models).toContain('gpt-6.2-astra')
    expect(models).toContain('gpt-6.1-sol')
    expect(models).toContain('gpt-6.1-terra')
    expect(models).toContain('gpt-6-sol')
    expect(models).toContain('gpt-6-luna')
    expect(models).toContain('gpt-image-2.6-flare')
    expect(models).toContain('gpt-image-2.6-sunburst')
  })

  it('openai 预设映射包含 GPT-6 别名和 Astra', () => {
    expect(getPresetMappingsByPlatform('openai')).toEqual(expect.arrayContaining([
      expect.objectContaining({ label: 'GPT-6.2 Sol', from: 'gpt-6.2-sol', to: 'gpt-6.2-sol' }),
      expect.objectContaining({ label: 'GPT-6.2 Astra', from: 'gpt-6.2-astra', to: 'gpt-6.2-astra' }),
      expect.objectContaining({ label: 'GPT-6.1 Sol', from: 'gpt-6.1-sol', to: 'gpt-6.1-sol' }),
      expect.objectContaining({ label: 'GPT-6.1 Terra', from: 'gpt-6.1-terra', to: 'gpt-6.1-terra' }),
      expect.objectContaining({ label: 'GPT-6', from: 'gpt-6', to: 'gpt-6' }),
      expect.objectContaining({ label: 'GPT-6 Astra', from: 'gpt-6-astra', to: 'gpt-6-astra' }),
      expect.objectContaining({ label: 'GPT-6 Sol', from: 'gpt-6-sol', to: 'gpt-6-sol' }),
      expect.objectContaining({ label: 'GPT-6 Luna', from: 'gpt-6-luna', to: 'gpt-6-luna' })
    ]))
  })

  it('合并后模型目录与预设各保留一份目标项', () => {
    expect(getModelsByPlatform('claude').filter((model) => model === 'claude-opus-5-5')).toHaveLength(1)
    for (const platform of ['anthropic', 'claude']) {
      expect(getPresetMappingsByPlatform(platform).filter((preset) => preset.from === 'claude-opus-5-5')).toHaveLength(1)
    }
    for (const model of ['gpt-6-sol', 'gpt-6-luna']) {
      expect(getPresetMappingsByPlatform('openai').filter((preset) => preset.from === model)).toHaveLength(1)
    }
  })

  it('openai 模型列表不再暴露已下线的 ChatGPT 登录 Codex 模型', () => {
    const models = getModelsByPlatform('openai')

    expect(models).not.toContain('gpt-5')
    expect(models).not.toContain('gpt-5.1')
    expect(models).not.toContain('gpt-5.1-codex')
    expect(models).not.toContain('gpt-5.1-codex-max')
    expect(models).not.toContain('gpt-5.1-codex-mini')
    expect(models).not.toContain('gpt-5.2-codex')
  })

  it.each(['oauth', 'web'])('OpenAI %s 的候选由后端目录提供', (accountType) => {
    expect(getDefaultModelSelection('openai', { accountType })).toEqual([])
  })

  it('目录预设保留外部图片别名并使用 identity mapping', () => {
    expect(getModelCatalogPresets([' image-alias ', 'gpt-image-2', '', 'image-alias'])
      .map(({ from, to }) => ({ from, to }))).toEqual([
      { from: 'image-alias', to: 'image-alias' },
      { from: 'gpt-image-2', to: 'gpt-image-2' }
    ])
    expect(getModelCatalogPresets([])).toEqual([])
  })

  it('openai apikey 默认模型仍然使用当前完整模型目录', () => {
    const models = getDefaultModelSelection('openai', { accountType: 'apikey' })

    expect(models).toContain('gpt-5.5')
    expect(models).toContain('gpt-5.4-nano')
    expect(models).toContain('gpt-image-2')
  })

  it('kiro 模型列表包含当前 Kiro 上游模型 ID', () => {
    const models = getModelsByPlatform('kiro')

    expect(models.some((model) => /20\d{6}/.test(model))).toBe(false)
    expect(models).toEqual([
      'auto',
      'claude-opus-4.7',
      'claude-opus-4.6',
      'claude-sonnet-4.6',
      'claude-opus-4.5',
      'claude-sonnet-4.5',
      'claude-sonnet-4',
      'claude-haiku-4.5',
      'deepseek-3.2',
      'minimax-m2.5',
      'minimax-m2.1',
      'glm-5',
      'qwen3-coder-next'
    ])
  })

  it('kiro 预设映射会把请求模型映射到当前 Kiro 模型 ID', () => {
    const presets = getPresetMappingsByPlatform('kiro')

    expect(presets.some((preset) => /20\d{6}/.test(preset.from) || /20\d{6}/.test(preset.to))).toBe(false)
    expect(presets).toEqual(expect.arrayContaining([
      expect.objectContaining({ label: 'Auto', from: 'auto', to: 'auto' }),
      expect.objectContaining({ label: 'Opus 4.7', from: 'claude-opus-4.7', to: 'claude-opus-4.7' }),
      expect.objectContaining({ label: 'Sonnet 4.6', from: 'claude-sonnet-4.6', to: 'claude-sonnet-4.6' }),
      expect.objectContaining({ label: 'Opus 4.5', from: 'claude-opus-4.5', to: 'claude-opus-4.5' }),
      expect.objectContaining({ label: 'Sonnet 4', from: 'claude-sonnet-4', to: 'claude-sonnet-4' }),
      expect.objectContaining({ label: 'DeepSeek 3.2', from: 'deepseek-3.2', to: 'deepseek-3.2' }),
      expect.objectContaining({ label: 'MiniMax M2.5', from: 'minimax-m2.5', to: 'minimax-m2.5' }),
      expect.objectContaining({ label: 'GLM 5', from: 'glm-5', to: 'glm-5' }),
      expect.objectContaining({ label: 'MiniMax M2.1', from: 'minimax-m2.1', to: 'minimax-m2.1' }),
      expect.objectContaining({ label: 'Qwen3 Coder Next', from: 'qwen3-coder-next', to: 'qwen3-coder-next' })
    ]))
  })

  it('kiro 默认映射从后端接口拉取', async () => {
    vi.mocked(getKiroDefaultModelMapping).mockResolvedValueOnce({
      'claude-sonnet-4.6': 'claude-sonnet-4.6'
    })

    await expect(fetchKiroDefaultMappings()).resolves.toEqual([
      { from: 'claude-sonnet-4.6', to: 'claude-sonnet-4.6' }
    ])
    expect(getKiroDefaultModelMapping).toHaveBeenCalledTimes(1)
  })

  it('kiro 默认映射失败时返回空数组，下一次调用会重新请求', async () => {
    const { fetchKiroDefaultMappings: fetchFreshKiroDefaultMappings } = await importFreshModelWhitelist()
    vi.mocked(getKiroDefaultModelMapping)
      .mockRejectedValueOnce(new Error('temporary failure'))
      .mockResolvedValueOnce({
        'claude-sonnet-4.6': 'claude-sonnet-4.6'
      })

    await expect(fetchFreshKiroDefaultMappings()).resolves.toEqual([])
    await expect(fetchFreshKiroDefaultMappings()).resolves.toEqual([
      { from: 'claude-sonnet-4.6', to: 'claude-sonnet-4.6' }
    ])
    expect(getKiroDefaultModelMapping).toHaveBeenCalledTimes(2)
  })

  it('kiro 默认映射每次调用都请求接口，返回后台订阅目录的最新结果', async () => {
    const { fetchKiroDefaultMappings: fetchFreshKiroDefaultMappings } = await importFreshModelWhitelist()
    vi.mocked(getKiroDefaultModelMapping)
      .mockResolvedValueOnce({
        'claude-sonnet-4.6': 'claude-sonnet-4.6'
      })
      .mockResolvedValueOnce({
        'claude-sonnet-4.6': 'claude-sonnet-4.6',
        'claude-opus-4.7': 'claude-opus-4.7'
      })

    const first = await fetchFreshKiroDefaultMappings()
    expect(first).toEqual([
      { from: 'claude-sonnet-4.6', to: 'claude-sonnet-4.6' }
    ])
    first.push({ from: 'polluted', to: 'polluted' })

    await expect(fetchFreshKiroDefaultMappings()).resolves.toEqual([
      { from: 'claude-sonnet-4.6', to: 'claude-sonnet-4.6' },
      { from: 'claude-opus-4.7', to: 'claude-opus-4.7' }
    ])
    expect(getKiroDefaultModelMapping).toHaveBeenCalledTimes(2)
  })

  it('antigravity 默认映射失败后会重试且缓存返回拷贝', async () => {
    const { fetchAntigravityDefaultMappings: fetchFreshAntigravityDefaultMappings } = await importFreshModelWhitelist()
    vi.mocked(getAntigravityDefaultModelMapping)
      .mockRejectedValueOnce(new Error('temporary failure'))
      .mockResolvedValueOnce({
        'claude-*': 'claude-sonnet-4-5'
      })

    await expect(fetchFreshAntigravityDefaultMappings()).resolves.toEqual([])
    const successful = await fetchFreshAntigravityDefaultMappings()
    successful.push({ from: 'polluted', to: 'polluted' })

    await expect(fetchFreshAntigravityDefaultMappings()).resolves.toEqual([
      { from: 'claude-*', to: 'claude-sonnet-4-5' }
    ])
    expect(getAntigravityDefaultModelMapping).toHaveBeenCalledTimes(2)
  })

  it('unknown platform does not fall back to Claude models or Anthropic presets', () => {
    expect(getModelsByPlatform('custom-upstream')).toEqual([])
    expect(getDefaultModelSelection('custom-upstream')).toEqual([])
    expect(getPresetMappingsByPlatform('custom-upstream')).toEqual([])
  })

  it('antigravity 模型列表包含图片模型兼容项', () => {
    const models = getModelsByPlatform('antigravity')

    expect(models).toContain('gemini-2.5-flash-image')
    expect(models).toContain('gemini-3.1-flash-image')
    expect(models).toContain('gemini-3-pro-image')
  })

  it('Claude 模型列表包含新发布的 Claude 模型', () => {
    expect(getModelsByPlatform('claude')).toContain('claude-fable-5-1')
    expect(getModelsByPlatform('antigravity')).toContain('claude-fable-5-1')
    expect(getModelsByPlatform('claude')).toContain('claude-fable-5')
    expect(getModelsByPlatform('antigravity')).toContain('claude-fable-5')
    expect(getModelsByPlatform('claude')).toContain('claude-opus-5-5')
    expect(getModelsByPlatform('antigravity')).not.toContain('claude-opus-5-5')
    expect(getModelsByPlatform('claude')).toContain('claude-sonnet-5-5')
    expect(getModelsByPlatform('antigravity')).not.toContain('claude-sonnet-5-5')
    expect(getModelsByPlatform('claude')).toContain('claude-opus-4-8')
    expect(getModelsByPlatform('antigravity')).toContain('claude-opus-4-8')
  })

  it.each([
    ['claude-fable-5-2', 'Fable 5.2'],
    ['claude-mythos-5-2', 'Mythos 5.2']
  ])('preserves %s in Anthropic whitelists and presets without inventing provider mappings', (model, label) => {
    for (const platform of ['claude', 'anthropic']) {
      const models = getModelsByPlatform(platform)
      expect(models).toContain(model)
      expect(buildModelMappingObject('whitelist', models, [])?.[model]).toBe(model)
      expect(getPresetMappingsByPlatform(platform)).toEqual(expect.arrayContaining([
        expect.objectContaining({ label, from: model, to: model })
      ]))
    }
    expect(getPresetMappingsByPlatform('bedrock')).toEqual(expect.arrayContaining([
      expect.objectContaining({ label, from: model, to: `anthropic.${model}` })
    ]))
    expect(getModelsByPlatform('antigravity')).not.toContain(model)
    expect(getPresetMappingsByPlatform('antigravity').some(mapping => mapping.from === model)).toBe(false)
  })

  it('Claude Sonnet 5.5 预设使用各平台的官方模型 ID', () => {
    expect(getPresetMappingsByPlatform('claude')).toEqual(expect.arrayContaining([
      expect.objectContaining({ label: 'Sonnet 5.5', from: 'claude-sonnet-5-5', to: 'claude-sonnet-5-5' })
    ]))
    expect(getPresetMappingsByPlatform('bedrock')).toEqual(expect.arrayContaining([
      expect.objectContaining({ label: 'Sonnet 5.5', from: 'claude-sonnet-5-5', to: 'global.anthropic.claude-sonnet-5-5' })
    ]))
  })

  it('Claude 默认白名单保存后允许 Haiku 5.5，预设使用同一模型 ID', () => {
    const models: string[] = getModelsByPlatform('anthropic')
    const mapping: Record<string, string> | null = buildModelMappingObject('whitelist', models, [])

    expect(mapping?.['claude-haiku-5-5']).toBe('claude-haiku-5-5')
    expect(getPresetMappingsByPlatform('anthropic')).toEqual(expect.arrayContaining([
      expect.objectContaining({ label: 'Haiku 5.5', from: 'claude-haiku-5-5', to: 'claude-haiku-5-5' })
    ]))
  })

  it.each(['anthropic', 'claude'])('%s 预设包含 Opus 5.5，保持平台边界', (platform) => {
    expect(getPresetMappingsByPlatform(platform)).toContainEqual(expect.objectContaining({
      label: 'Opus 5.5', from: 'claude-opus-5-5', to: 'claude-opus-5-5'
    }))
    expect(getPresetMappingsByPlatform('antigravity')).toContainEqual(expect.objectContaining({
      from: 'claude-opus-5-5', to: 'claude-opus-5-5-high'
    }))
    expect(getPresetMappingsByPlatform('antigravity').some((preset) =>
      preset.to === 'claude-opus-5-5'
    )).toBe(false)
    for (const model of ['gpt-6-sol', 'gpt-6-luna']) {
      expect(getDefaultModelSelection('openai', { accountType: 'apikey' })).toContain(model)
      expect(getDefaultModelSelection('openai', { accountType: 'oauth' })).not.toContain(model)
      expect(getModelsByPlatform('antigravity')).not.toContain(model)
    }
  })

  it('xAI 模型列表包含 Grok 4.5 官方模型和别名', () => {
    const models = getModelsByPlatform('grok')

    expect(models).toContain('grok-4.6')
    expect(models).toContain('grok-4.6-latest')
    expect(models).toContain('grok-4.5')
    expect(models).toContain('grok-4.5-latest')
    expect(models).toContain('grok-build-latest')
    expect(models).toContain('grok-imagine-image-2.0')
    expect(models).toContain('grok-imagine-video-1.5')
  })

  it('combined 模式支持 Grok 4.5 官方别名映射', () => {
    const mapping = buildModelMappingObject(
      'combined',
      ['grok-4.5'],
      [
        { from: 'grok-latest', to: 'grok-4.5' },
        { from: 'grok-4.5-latest', to: 'grok-4.5' },
        { from: 'grok-build-latest', to: 'grok-4.5' }
      ]
    )

    expect(mapping).toEqual({
      'grok-4.5': 'grok-4.5',
      'grok-latest': 'grok-4.5',
      'grok-4.5-latest': 'grok-4.5',
      'grok-build-latest': 'grok-4.5'
    })
  })

  it('grok 模型列表包含 Composer 默认项和兼容别名', () => {
    const models = getModelsByPlatform('grok')

    expect(models).toContain('grok-composer-2.5-fast')
    expect(models).not.toContain('grok-composer')
    expect(models).toContain('composer-2.5')
  })

  it('gemini 模型列表包含原生生图模型', () => {
    const models = getModelsByPlatform('gemini')

    expect(models).toContain('gemini-3.1-flash-image')
    expect(models).toContain('gemini-3-pro-image')
    expect(models.indexOf('gemini-3.1-flash-image')).toBeLessThan(models.indexOf('gemini-3-flash'))
    expect(models.indexOf('gemini-3-pro-image')).toBeLessThan(models.indexOf('gemini-3.5-flash'))
  })

  it('gemini 模型列表不含已停用的 2.x 模型与 Antigravity 档位别名', () => {
    const models = getModelsByPlatform('gemini')

    for (const model of ['gemini-2.0-flash', 'gemini-2.5-flash', 'gemini-2.5-pro', 'gemini-2.5-flash-image', 'gemini-3-pro-preview']) {
      expect(models).not.toContain(model)
    }
    for (const model of ['gemini-3.1-pro', 'gemini-3.1-pro-high', 'gemini-3.1-pro-low']) {
      expect(models).not.toContain(model)
    }
    expect(models).toContain('gemini-3.8-flash')
  })

  it('antigravity 模型列表会把新的 Gemini 图片模型排在前面', () => {
    const models = getModelsByPlatform('antigravity')

    expect(models.indexOf('gemini-3.1-flash-image')).toBeLessThan(models.indexOf('gemini-2.5-flash'))
    expect(models.indexOf('gemini-2.5-flash-image')).toBeLessThan(models.indexOf('gemini-2.5-flash-lite'))
  })

  it('antigravity 模型列表包含 Gemini 3.1 Pro 通用别名', () => {
    const models = getModelsByPlatform('antigravity')

    expect(models).toContain('gemini-3.1-pro')
  })

  it('Gemini 4 Carbon exposes the official API model without invented aliases', () => {
    const models = getModelsByPlatform('gemini')
    expect(models).toContain('gemini-4-carbon')
    expect(models).not.toContain('gemini-4-carbon-preview')
    expect(getModelsByPlatform('antigravity')).toContain('gemini-4-carbon')
    expect(getPresetMappingsByPlatform('antigravity')).toEqual(expect.arrayContaining([
      expect.objectContaining({ from: 'gemini-4-carbon', to: 'gemini-4-carbon' })
    ]))
    expect(buildModelMappingObject('whitelist', ['gemini-4-carbon'], [])).toEqual({
      'gemini-4-carbon': 'gemini-4-carbon'
    })
  })

  it('Gemini 4 Argon 在 gemini 与 antigravity 平台使用对应真实模型 ID 与预设映射', () => {
    expect(getModelsByPlatform('gemini')).toContain('gemini-4-argon')
    const agModels = getModelsByPlatform('antigravity')
    expect(agModels).not.toContain('gemini-4-argon')
    expect(agModels).toContain('gemini-4-argon-high')
    expect(agModels).toContain('gemini-4-argon-medium')
    expect(agModels).toContain('gemini-4-argon-low')
    expect(getPresetMappingsByPlatform('antigravity')).toEqual(expect.arrayContaining([
      expect.objectContaining({ from: 'gemini-4-argon', to: 'gemini-4-argon-high' }),
      expect.objectContaining({ from: 'gemini-4-argon-high', to: 'gemini-4-argon-high' }),
      expect.objectContaining({ from: 'gemini-4-argon-medium', to: 'gemini-4-argon-medium' }),
      expect.objectContaining({ from: 'gemini-4-argon-low', to: 'gemini-4-argon-low' })
    ]))
  })

  it('whitelist 模式会忽略通配符条目', () => {
    const mapping = buildModelMappingObject('whitelist', ['claude-*', 'gemini-3.1-flash-image'], [])
    expect(mapping).toEqual({
      'gemini-3.1-flash-image': 'gemini-3.1-flash-image'
    })
  })

  it('whitelist 模式会保留 GPT-5.4 官方快照的精确映射', () => {
    const mapping = buildModelMappingObject('whitelist', ['gpt-5.4-2026-03-05'], [])

    expect(mapping).toEqual({
      'gpt-5.4-2026-03-05': 'gpt-5.4-2026-03-05'
    })
  })

  it('whitelist keeps GPT-5.4 mini exact mappings', () => {
    const mapping = buildModelMappingObject('whitelist', ['gpt-5.4-mini'], [])

    expect(mapping).toEqual({
      'gpt-5.4-mini': 'gpt-5.4-mini'
    })
  })

  it('combined 模式会同时保留白名单身份映射和模型映射', () => {
    const mapping = buildModelMappingObject(
      'combined',
      ['gpt-5.4', 'claude-*'],
      [
        { from: 'gpt-latest', to: 'gpt-5.4' },
        { from: 'gpt-5.4', to: 'gpt-5.4-mini' }
      ]
    )

    expect(mapping).toEqual({
      'gpt-5.4': 'gpt-5.4-mini',
      'gpt-latest': 'gpt-5.4'
    })
  })

  it('combined mode retains a mapping when a whitelist entry has the same source', () => {
    expect(buildModelMappingObject('combined', ['gpt-latest'], [{ from: 'gpt-latest', to: 'deepseek-chat' }])).toEqual({
      'gpt-latest': 'deepseek-chat'
    })
  })

  it('split mapping keeps only identity entries in the whitelist after reopening', () => {
    expect(splitModelMappingObject({ 'gpt-latest': 'deepseek-chat', 'gpt-5.4': 'gpt-5.4' })).toEqual({
      allowedModels: ['gpt-5.4'],
      modelMappings: [{ from: 'gpt-latest', to: 'deepseek-chat' }]
    })
  })

  it('splitModelMappingObject 会把身份映射还原成白名单，其余保留为映射', () => {
    const parsed = splitModelMappingObject({
      'gpt-5.4': 'gpt-5.4',
      'gpt-latest': 'gpt-5.4',
      ' ': 'gpt-empty',
      broken: 123
    })

    expect(parsed).toEqual({
      allowedModels: ['gpt-5.4'],
      modelMappings: [{ from: 'gpt-latest', to: 'gpt-5.4' }]
    })
  })
})
