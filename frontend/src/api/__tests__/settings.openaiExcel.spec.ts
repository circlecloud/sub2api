import { beforeEach, describe, expect, expectTypeOf, it, vi } from 'vitest'
import type { OpenAIExcelToolFilter, OpenAIExcelJSONRawFields, OpenAIExcelToolTransport, OpenAISettings, SystemSettings, UpdateOpenAISettingsRequest, UpdateSettingsRequest } from '@/api/admin/settings'
import { defaultExcelJSONRawFields } from '@/utils/openaiExcelJSONRawFields'
import type { TempUnschedulableRule } from '@/types'

const { get, put, post } = vi.hoisted(() => ({ get: vi.fn(), put: vi.fn(), post: vi.fn() }))
vi.mock('@/api/client', () => ({ apiClient: { get, put, post } }))
import {
  getSettings, updateSettings, getOpenAISettings, updateOpenAISettings,
  getOpenAIExcelModelListAccounts, syncOpenAIExcelModelList,
  getOpenAISiwcModelListAccounts, syncOpenAISiwcModelList,
} from '@/api/admin/settings'

describe('Excel automatic retry settings API contract', () => {
  beforeEach(() => { get.mockReset(); put.mockReset(); post.mockReset() })

  it('shares the complete tool filter object and nullable replacements across both APIs', () => {
    type Filter = { mode: 'whitelist' | 'blacklist' | 'off'; names: string[] }
    expectTypeOf<OpenAIExcelToolFilter>().toEqualTypeOf<Filter>()
    expectTypeOf<OpenAISettings['openai_excel_tool_filter']>().toEqualTypeOf<Filter>()
    expectTypeOf<SystemSettings['openai_excel_tool_filter']>().toEqualTypeOf<Filter>()
    expectTypeOf<UpdateOpenAISettingsRequest['openai_excel_tool_filter']>().toEqualTypeOf<Filter | null | undefined>()
    expectTypeOf<UpdateSettingsRequest['openai_excel_tool_filter']>().toEqualTypeOf<Filter | null | undefined>()
  })

  it.each(['whitelist', 'blacklist', 'off'] as const)('round-trips complete %s tool filter replacements and explicit resets across both APIs', async mode => {
    for (const [read, update, endpoint] of [
      [getOpenAISettings, updateOpenAISettings, '/admin/settings/openai'],
      [getSettings, updateSettings, '/admin/settings'],
    ] as const) {
      const settings = { openai_excel_tool_filter: { mode, names: ['private.compute', 'Private.compute', '执行'] } }
      get.mockResolvedValueOnce({ data: settings })
      expect(await read()).toMatchObject(settings)
      put.mockResolvedValueOnce({ data: settings })
      expect(await update(settings)).toMatchObject(settings)
      expect(put).toHaveBeenLastCalledWith(endpoint, settings)
      const defaults = { openai_excel_tool_filter: { mode: 'whitelist', names: [] } }
      put.mockResolvedValueOnce({ data: defaults })
      expect(await update({ openai_excel_tool_filter: null })).toMatchObject(defaults)
      expect(put).toHaveBeenLastCalledWith(endpoint, { openai_excel_tool_filter: null })
    }
  })

  it('preserves the protocol object and nullable update types across both settings contracts', () => {
    type Transport = { default: 'raw' | 'json' | 'json_raw'; models: Record<string, 'raw' | 'json' | 'json_raw'> }
    expectTypeOf<OpenAIExcelToolTransport>().toEqualTypeOf<Transport>()
    expectTypeOf<OpenAISettings['openai_excel_tool_transport']>().toEqualTypeOf<Transport>()
    expectTypeOf<SystemSettings['openai_excel_tool_transport']>().toEqualTypeOf<Transport>()
    expectTypeOf<UpdateOpenAISettingsRequest['openai_excel_tool_transport']>().toEqualTypeOf<Transport | null | undefined>()
    expectTypeOf<UpdateSettingsRequest['openai_excel_tool_transport']>().toEqualTypeOf<Transport | null | undefined>()
  })

  it('round-trips a complete tool protocol replacement across both settings APIs', async () => {
    const transport: OpenAIExcelToolTransport = { default: 'json_raw', models: { 'GPT-Custom-Suffix': 'raw', 'gpt-custom-suffix': 'json', 'Exact-Upstream-ID': 'json_raw' } }
    const settings = { openai_excel_tool_transport: transport }
    for (const [read, update, endpoint] of [
      [getOpenAISettings, updateOpenAISettings, '/admin/settings/openai'],
      [getSettings, updateSettings, '/admin/settings'],
    ] as const) {
      get.mockResolvedValueOnce({ data: settings })
      expect(await read()).toMatchObject(settings)
      put.mockResolvedValueOnce({ data: settings })
      expect(await update(settings)).toMatchObject(settings)
      expect(put).toHaveBeenLastCalledWith(endpoint, settings)
    }
  })

  it('shares JSON RAW field groups and nullable replacement types across both APIs', () => {
    type Groups = { code: string[]; references: string[]; extended_summary: string[] }
    type Fields = Groups & { methods: Record<string, Groups> }
    expectTypeOf<OpenAIExcelJSONRawFields>().toEqualTypeOf<Fields>()
    expectTypeOf<OpenAISettings['openai_excel_json_raw_fields']>().toEqualTypeOf<Fields>()
    expectTypeOf<SystemSettings['openai_excel_json_raw_fields']>().toEqualTypeOf<Fields>()
    expectTypeOf<UpdateOpenAISettingsRequest['openai_excel_json_raw_fields']>().toEqualTypeOf<Fields | null | undefined>()
    expectTypeOf<UpdateSettingsRequest['openai_excel_json_raw_fields']>().toEqualTypeOf<Fields | null | undefined>()
  })

  it('round-trips complete JSON RAW fields, explicit empty groups and independent null resets', async () => {
    const fields: OpenAIExcelJSONRawFields = {
      code: ['Code', 'code'], references: [], extended_summary: ['meta/path'],
      methods: { 'Excel.Run': { code: [], references: ['ExactRef'], extended_summary: [] } },
    }
    for (const [read, update, endpoint] of [
      [getOpenAISettings, updateOpenAISettings, '/admin/settings/openai'],
      [getSettings, updateSettings, '/admin/settings'],
    ] as const) {
      const settings = { openai_excel_json_raw_fields: fields }
      get.mockResolvedValueOnce({ data: settings })
      expect(await read()).toMatchObject(settings)
      put.mockResolvedValueOnce({ data: settings })
      expect(await update(settings)).toMatchObject(settings)
      expect(put).toHaveBeenLastCalledWith(endpoint, settings)
      const defaults = { openai_excel_json_raw_fields: defaultExcelJSONRawFields() }
      put.mockResolvedValueOnce({ data: defaults })
      expect(await update({ openai_excel_json_raw_fields: null })).toMatchObject(defaults)
      expect(put).toHaveBeenLastCalledWith(endpoint, { openai_excel_json_raw_fields: null })
    }
  })

  it('preserves an explicit null protocol reset across both settings APIs', async () => {
    for (const [update, endpoint] of [
      [updateOpenAISettings, '/admin/settings/openai'],
      [updateSettings, '/admin/settings'],
    ] as const) {
      const defaults = { openai_excel_tool_transport: { default: 'raw', models: {} } }
      put.mockResolvedValueOnce({ data: defaults })
      expect(await update({ openai_excel_tool_transport: null })).toMatchObject(defaults)
      expect(put).toHaveBeenLastCalledWith(endpoint, { openai_excel_tool_transport: null })
    }
  })

  it('excludes remote passthrough fields from both settings contracts', () => {
    type SettingsKeys = keyof OpenAISettings | keyof SystemSettings | keyof UpdateOpenAISettingsRequest | keyof UpdateSettingsRequest
    expectTypeOf<Extract<SettingsKeys, `openai_excel_passthrough_${'url' | 'text_enabled' | 'image_enabled'}`>>().toBeNever()
  })

  it.each([true, false])('round-trips protocol repair across both settings APIs with enabled=%s', async enabled => {
    const settings = { openai_excel_protocol_repair_enabled: enabled }
    for (const [read, update, endpoint] of [
      [getOpenAISettings, updateOpenAISettings, '/admin/settings/openai'],
      [getSettings, updateSettings, '/admin/settings'],
    ] as const) {
      get.mockResolvedValueOnce({ data: settings })
      expect(await read()).toMatchObject(settings)
      put.mockResolvedValueOnce({ data: settings })
      expect(await update(settings)).toMatchObject(settings)
      expect(put).toHaveBeenLastCalledWith(endpoint, settings)
    }
  })

  it('keeps omitted Excel policy fields out of requests and responses', async () => {
    for (const [read, update, endpoint] of [
      [getOpenAISettings, updateOpenAISettings, '/admin/settings/openai'],
      [getSettings, updateSettings, '/admin/settings'],
    ] as const) {
      get.mockResolvedValueOnce({ data: {} })
      const readResult = await read()
      put.mockResolvedValueOnce({ data: {} })
      const updateResult = await update({})
      for (const key of [
        'openai_excel_protocol_repair_enabled',
        'openai_excel_tool_transport',
        'openai_excel_json_raw_fields',
        'openai_excel_tool_filter',
        'openai_excel_temp_unschedulable_rules',
      ]) {
        expect(readResult).not.toHaveProperty(key)
        expect(updateResult).not.toHaveProperty(key)
      }
      expect(put).toHaveBeenLastCalledWith(endpoint, {})
    }
  })

  it('preserves protocol repair boolean types across both settings contracts', () => {
    expectTypeOf<OpenAISettings['openai_excel_protocol_repair_enabled']>().toEqualTypeOf<boolean>()
    expectTypeOf<SystemSettings['openai_excel_protocol_repair_enabled']>().toEqualTypeOf<boolean>()
    expectTypeOf<UpdateOpenAISettingsRequest['openai_excel_protocol_repair_enabled']>().toEqualTypeOf<boolean | undefined>()
    expectTypeOf<UpdateSettingsRequest['openai_excel_protocol_repair_enabled']>().toEqualTypeOf<boolean | undefined>()
  })

  it('shares the existing temporary rule type across both settings contracts', () => {
    expectTypeOf<OpenAISettings['openai_excel_temp_unschedulable_rules']>().toEqualTypeOf<TempUnschedulableRule[]>()
    expectTypeOf<SystemSettings['openai_excel_temp_unschedulable_rules']>().toEqualTypeOf<TempUnschedulableRule[]>()
    expectTypeOf<UpdateOpenAISettingsRequest['openai_excel_temp_unschedulable_rules']>().toEqualTypeOf<TempUnschedulableRule[] | undefined>()
    expectTypeOf<UpdateSettingsRequest['openai_excel_temp_unschedulable_rules']>().toEqualTypeOf<TempUnschedulableRule[] | undefined>()
  })

  it.each([
    { rules: [{ error_code: 429, keywords: ['quota'], duration_minutes: 12, description: 'model cooldown', scope: 'model' }, { error_code: 503, keywords: [], duration_minutes: 8, description: 'shadow cooldown', scope: 'account' }] },
    { rules: [] },
  ] satisfies Array<{ rules: TempUnschedulableRule[] }>)('round-trips global temporary rules and explicit clearing: %j', async ({ rules }) => {
    const settings = { openai_excel_temp_unschedulable_rules: rules }
    for (const [read, update, endpoint] of [
      [getOpenAISettings, updateOpenAISettings, '/admin/settings/openai'],
      [getSettings, updateSettings, '/admin/settings'],
    ] as const) {
      get.mockResolvedValueOnce({ data: settings })
      expect(await read()).toMatchObject(settings)
      put.mockResolvedValueOnce({ data: settings })
      expect(await update(settings)).toMatchObject(settings)
      expect(put).toHaveBeenLastCalledWith(endpoint, settings)
    }
  })

  it.each([
    ['excel', getOpenAIExcelModelListAccounts, syncOpenAIExcelModelList],
    ['siwc', getOpenAISiwcModelListAccounts, syncOpenAISiwcModelList],
  ] as const)('uses independent %s discovery endpoints and a narrow sync result', async (kind, listAccounts, syncModels) => {
    const account = { id: 42, name: 'Candidate account', type: 'oauth', plan_type: 'free', status: 'active' }
    const accountsQuery = { tier: 'free', q: 'account' } as const
    get.mockResolvedValue({ data: [account] })
    expect(await listAccounts(accountsQuery)).toEqual([account])
    expect(get).toHaveBeenCalledWith(`/admin/settings/openai/${kind}/model-lists/accounts`, { params: accountsQuery })
    const result = { tier: 'free', models: ['future-model'] }
    post.mockResolvedValue({ data: result })
    expect(await syncModels({ tier: 'free', account_id: 42 })).toEqual(result)
    expect(post).toHaveBeenCalledWith(`/admin/settings/openai/${kind}/model-lists/sync`, { tier: 'free', account_id: 42 })
    expect(put).not.toHaveBeenCalled()
  })

  it('exposes only the new retry fields in settings types', () => {
    type RetryFields = Pick<OpenAISettings, 'openai_excel_retry_intervals' | 'openai_excel_retry_status_codes' | 'openai_excel_retry_sse_error_codes'>
    expectTypeOf<RetryFields>().toEqualTypeOf<{ openai_excel_retry_intervals: number[]; openai_excel_retry_status_codes: number[]; openai_excel_retry_sse_error_codes: string[] }>()
    expectTypeOf<Pick<SystemSettings, keyof RetryFields>>().toEqualTypeOf<RetryFields>()
    expectTypeOf<Pick<UpdateOpenAISettingsRequest, keyof RetryFields>>().toEqualTypeOf<Partial<RetryFields>>()
    expectTypeOf<Extract<keyof OpenAISettings | keyof SystemSettings | keyof UpdateOpenAISettingsRequest, 'openai_excel_rate_limit_retry_intervals'>>().toBeNever()
  })

  it.each([
    { openai_excel_retry_intervals: [1, 3, 1], openai_excel_retry_status_codes: [429, 503], openai_excel_retry_sse_error_codes: ['rate_limit_exceeded', 'Custom_Code'] },
    { openai_excel_retry_intervals: [], openai_excel_retry_status_codes: [], openai_excel_retry_sse_error_codes: [] },
  ])('round-trips explicit retry lists %j', async settings => {
    get.mockResolvedValueOnce({ data: settings })
    expect(await getOpenAISettings()).toMatchObject(settings)
    put.mockResolvedValueOnce({ data: settings })
    expect(await updateOpenAISettings(settings)).toMatchObject(settings)
    expect(put).toHaveBeenCalledWith('/admin/settings/openai', settings)
    expect(put.mock.calls[0]?.[1]).not.toHaveProperty('openai_excel_rate_limit_retry_intervals')
  })

  it('does not introduce omitted retry fields in partial updates', async () => {
    put.mockResolvedValueOnce({ data: {} })
    const result = await updateOpenAISettings({ openai_excel_retry_status_codes: [] })
    expect(put).toHaveBeenCalledWith('/admin/settings/openai', { openai_excel_retry_status_codes: [] })
    expect(result).not.toHaveProperty('openai_excel_retry_intervals')
    expect(result).not.toHaveProperty('openai_excel_retry_status_codes')
    expect(result).not.toHaveProperty('openai_excel_retry_sse_error_codes')
  })

  it('does not migrate legacy response intervals into the new policy', async () => {
    get.mockResolvedValueOnce({ data: { openai_excel_rate_limit_retry_intervals: [1, 3, 5] } })
    const result = await getOpenAISettings()
    expect(result).not.toHaveProperty('openai_excel_retry_intervals')
    expect(result).not.toHaveProperty('openai_excel_retry_status_codes')
    expect(result).not.toHaveProperty('openai_excel_retry_sse_error_codes')
  })
})
