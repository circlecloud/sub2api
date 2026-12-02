import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { describe, expect, it } from 'vitest'
import { listPlatformIds } from '@/constants/platformCatalog'
import { CONCRETE_PLATFORM_OPTIONS } from '@/constants/platforms'

describe('Composite channel platform options', () => {
  it('derives pricing and model mapping platforms from the shared concrete catalog', () => {
    const source = readFileSync(resolve('src/views/admin/ChannelsView.vue'), 'utf8')
    // 平台列表来自平台清单（后端 domain/platforms.go），组合分组覆盖全部具体平台。
    expect(source).toMatch(/const platformOrder = computed<GroupPlatform\[\]>\(\(\) => listPlatformIds\(\)\)/)
    expect(source).toContain('const compositePlatforms = platformOrder')
    expect(CONCRETE_PLATFORM_OPTIONS.map(option => option.value)).toEqual(listPlatformIds())

    expect(listPlatformIds()).toEqual(
      expect.arrayContaining(['kiro', 'grok', 'kimi', 'zhipu', 'deepseek', 'minimax', 'opencode_go', 'command_code', 'cline'])
    )
  })
})
