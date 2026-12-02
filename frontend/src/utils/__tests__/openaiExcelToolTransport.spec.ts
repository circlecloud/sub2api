import { describe, expect, it } from 'vitest'
import { createExcelToolTransportRow, excelToolTransportModelsFromRows, excelToolTransportRows, excelToolTransportRowsError } from '../openaiExcelToolTransport'

describe('Excel tool transport model rows', () => {
  it('groups loaded models by protocol and flattens exact IDs without changing the API contract', () => {
    const models = { 'GPT-Custom': 'json', other: 'raw', 'gpt-custom': 'json', ['__proto__']: 'json_raw' } as const
    const rows = excelToolTransportRows(models)
    expect(rows.map(({ models, protocol }) => ({ models, protocol }))).toEqual([
      { models: ['GPT-Custom', 'gpt-custom'], protocol: 'json' },
      { models: ['other'], protocol: 'raw' },
      { models: ['__proto__'], protocol: 'json_raw' },
    ])
    expect(new Set(rows.map(row => row.id)).size).toBe(3)
    expect(excelToolTransportModelsFromRows(rows)).toEqual(models)
    rows[0]!.models.push('new-model')
    expect(models).not.toHaveProperty('new-model')
  })

  it('rejects duplicates within or across rows without silently overwriting a protocol', () => {
    for (const rows of [
      [createExcelToolTransportRow('raw', ['model', 'model'])],
      [createExcelToolTransportRow('raw', ['model']), createExcelToolTransportRow('json', ['model'])],
    ]) {
      expect(excelToolTransportRowsError(rows)?.key).toBe('toolTransportDuplicateModel')
      expect(() => excelToolTransportModelsFromRows(rows)).toThrow('toolTransportDuplicateModel')
    }
    expect(excelToolTransportModelsFromRows([createExcelToolTransportRow('raw', ['Model', 'model'])])).toEqual({ Model: 'raw', model: 'raw' })
  })

  it.each([[], [''], [' leading'], ['trailing '], ['\u00a0model'], ['model\u00a0'], ['control\u0001id']].map(models => ({ models })))('validates empty rows and exact model names: %j', ({ models }) => {
    expect(excelToolTransportRowsError([createExcelToolTransportRow('json', models)])).toEqual({ key: 'toolTransportInvalidModel', row: 1 })
  })

  it('keeps row IDs stable while deleting rows, changing protocols and clearing overrides', () => {
    const rows = excelToolTransportRows({ first: 'raw', second: 'json', third: 'json' })
    const remaining = rows[1]!
    rows.splice(0, 1)
    remaining.protocol = 'json_raw'
    expect(rows[0]?.id).toBe(remaining.id)
    expect(excelToolTransportModelsFromRows(rows)).toEqual({ second: 'json_raw', third: 'json_raw' })
    expect(excelToolTransportModelsFromRows([])).toEqual({})
  })
})
