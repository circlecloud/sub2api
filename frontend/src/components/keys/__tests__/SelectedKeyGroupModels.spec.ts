import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import type { Group } from '@/types'
import type { GroupModels } from '@/api/groups'
import ModelIcon from '@/components/common/ModelIcon.vue'
import PlatformIcon from '@/components/common/PlatformIcon.vue'
import SelectedKeyGroupModels from '../SelectedKeyGroupModels.vue'

const { getModels } = vi.hoisted(() => ({ getModels: vi.fn() }))
vi.mock('@/api', () => ({ userGroupsAPI: { getModels } }))
vi.mock('vue-i18n', () => ({
  useI18n: () => ({ t: (key: string, params?: Record<string, unknown>) => `${key}${params ? `:${Object.values(params).join(',')}` : ''}` })
}))

const group = (id: number, overrides: Partial<Group> = {}) => ({
  id, name: `Group ${id}`, platform: 'anthropic', status: 'active', subscription_type: 'standard', ...overrides
}) as Group
const groups = [group(1), group(2, { platform: 'openai' })]
const row = (id: number, data = groups.find((item) => item.id === id)) => ({ id, group: data })
type PreviewProps = InstanceType<typeof SelectedKeyGroupModels>['$props']
const mountPreview = (props: Partial<PreviewProps> = {}) => mount(SelectedKeyGroupModels, {
  props: { selectedGroups: [], availableGroups: groups, contextKey: 'first', ...props },
  global: { stubs: { ModelIcon: true, PlatformIcon: true } }
})
const cards = (wrapper: VueWrapper) => wrapper.findAll('[data-testid="key-group-model-card"]')
const tags = (wrapper: VueWrapper) => wrapper.findAll('[data-testid="key-group-model-tag"]').map((tag) => tag.text())
const deferred = <T>() => {
  let resolve!: (value: T) => void
  let reject!: (reason: unknown) => void
  const promise = new Promise<T>((res, rej) => { resolve = res; reject = rej })
  return { promise, resolve, reject }
}

