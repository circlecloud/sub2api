import type { AccountPlatform, GroupPlatform } from '@/types'

export function compatibleGroupPlatformsForAccount(
  platform?: AccountPlatform | GroupPlatform | '' | null,
  mixedScheduling?: boolean
): GroupPlatform[] | null {
  if (!platform) {
    return null
  }

  if (platform === 'kiro') {
    return ['kiro', 'composite']
  }

  if (platform === 'antigravity' && mixedScheduling) {
    return ['antigravity', 'anthropic', 'gemini', 'composite']
  }

  if (platform === 'composite') {
    return ['composite']
  }

  return [platform, 'composite']
}
