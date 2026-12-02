import { beforeEach, describe, expect, expectTypeOf, it, vi } from 'vitest'
import type { TempUnschedulableRule } from '@/types'

const { get, put, post } = vi.hoisted(() => ({ get: vi.fn(), put: vi.fn(), post: vi.fn() }))
vi.mock('@/api/client', () => ({ apiClient: { get, put, post } }))
import { getSettings, updateSettings, getOpenAISettings, updateOpenAISettings, getOpenAIExcelModelListAccounts, syncOpenAIExcelModelList } from '@/api/admin/settings'

