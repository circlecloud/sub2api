import type { OpenAIExcelToolProtocol, OpenAIExcelToolTransport } from '@/api/admin/settings'

export interface ExcelToolTransportRow {
  id: number
  models: string[]
  protocol: OpenAIExcelToolProtocol
}

let rowID = 0
export function createExcelToolTransportRow(protocol: OpenAIExcelToolProtocol, models: string[] = []): ExcelToolTransportRow {
  return { id: ++rowID, models: [...models], protocol }
}

export function excelToolTransportRows(models: OpenAIExcelToolTransport['models']): ExcelToolTransportRow[] {
  const rows = new Map<OpenAIExcelToolProtocol, ExcelToolTransportRow>()
  for (const [model, protocol] of Object.entries(models)) {
    let row = rows.get(protocol)
    if (!row) {
      row = createExcelToolTransportRow(protocol)
      rows.set(protocol, row)
    }
    row.models.push(model)
  }
  return [...rows.values()]
}

export function excelToolTransportModelEntries(rows: ExcelToolTransportRow[]): [string, OpenAIExcelToolProtocol][] {
  return rows.flatMap(row => row.models.map(model => [model, row.protocol] as [string, OpenAIExcelToolProtocol]))
}

export function excelToolTransportRowsError(rows: ExcelToolTransportRow[]): { key: string; row: number } | null {
  const seen = new Set<string>()
  for (const [index, row] of rows.entries()) {
    if (!row.models.length) return { key: 'toolTransportInvalidModel', row: index + 1 }
    for (const model of row.models) {
      if (!model || /^\p{White_Space}|\p{White_Space}$/u.test(model) || /\p{Cc}/u.test(model)) {
        return { key: 'toolTransportInvalidModel', row: index + 1 }
      }
      if (seen.has(model)) return { key: 'toolTransportDuplicateModel', row: index + 1 }
      seen.add(model)
    }
    if (!['raw', 'json', 'json_raw'].includes(row.protocol)) return { key: 'toolTransportInvalidProtocol', row: index + 1 }
  }
  return null
}

export function excelToolTransportModelsFromRows(rows: ExcelToolTransportRow[]): OpenAIExcelToolTransport['models'] {
  const error = excelToolTransportRowsError(rows)
  if (error) throw new Error(error.key)
  return Object.fromEntries(excelToolTransportModelEntries(rows))
}
