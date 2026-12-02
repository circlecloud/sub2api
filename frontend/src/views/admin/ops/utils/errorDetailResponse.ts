import type { OpsErrorDetail, OpsUpstreamErrorEvent } from '@/api/admin/ops'

export function resolveUpstreamPayload(
  detail: Pick<OpsErrorDetail, 'upstream_error_detail' | 'upstream_errors' | 'upstream_error_message'> | null | undefined
): string {
  if (!detail) return ''

  const candidates = [
    detail.upstream_error_detail,
    detail.upstream_errors,
    detail.upstream_error_message
  ]

  for (const candidate of candidates) {
    const payload = String(candidate || '').trim()
    if (!payload) continue

    // Normalize common "empty but present" JSON placeholders.
    if (payload === '[]' || payload === '{}' || payload.toLowerCase() === 'null') {
      continue
    }

    return payload
  }

  return ''
}

export function resolvePrimaryResponseBody(
  detail: OpsErrorDetail | null,
  errorType?: 'request' | 'upstream'
): string {
  if (!detail) return ''

  const upstreamPayload = resolveUpstreamPayload(detail)
  const errorBody = String(detail.error_body || '').trim()

  if (errorType === 'upstream') {
    return upstreamPayload || errorBody
  }

  if (!errorBody) {
    return upstreamPayload
  }

  // For request detail modal, keep the exact client-visible body by default.
  // Upstream payload is shown separately in the correlated upstream section.
  return errorBody
}

export interface ReportedHeaderGroup {
  /** 稳定 key：账号 + 请求头内容 */
  key: string
  accountId: number | null
  accountName: string
  headers: Array<{ name: string; value: string }>
}

/**
 * 从错误记录的上游事件里提取"身份上报请求头"（账号请求头覆写变量实际发出的值）。
 * 同一账号、内容相同的多次尝试合并为一组；没有上报时返回空数组。
 */
export function extractReportedHeaderGroups(
  upstreamErrors: string | null | undefined
): ReportedHeaderGroup[] {
  const text = String(upstreamErrors || '').trim()
  if (!text) return []
  let events: unknown
  try {
    events = JSON.parse(text)
  } catch {
    return []
  }
  if (!Array.isArray(events)) return []

  const groups: ReportedHeaderGroup[] = []
  const seen = new Set<string>()
  for (const raw of events as Array<OpsUpstreamErrorEvent | null>) {
    const reported = raw?.reported_headers
    if (!raw || !reported || typeof reported !== 'object' || Array.isArray(reported)) continue
    const headers = Object.entries(reported)
      .filter(([name, value]) => !!name && typeof value === 'string' && value !== '')
      .map(([name, value]) => ({ name, value }))
      .sort((a, b) => a.name.localeCompare(b.name))
    if (!headers.length) continue
    const accountId = typeof raw.account_id === 'number' && raw.account_id > 0 ? raw.account_id : null
    const key = JSON.stringify([accountId, headers])
    if (seen.has(key)) continue
    seen.add(key)
    groups.push({ key, accountId, accountName: String(raw.account_name || '').trim(), headers })
  }
  return groups
}
