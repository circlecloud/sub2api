const compact = { width: 5.5, class: 'w-[5.5rem]' }
const standard = { width: 8, class: 'w-32' }
const wide = { width: 11, class: 'w-44' }
const extraWide = { width: 14, class: 'w-56' }

export const requestColumns = [
  { key: 'request_id', message: 'request', ...extraWide },
  { key: 'model', message: 'model', ...wide },
  { key: 'stream', message: 'stream', ...compact },
  { key: 'capture_state', message: 'captureState', ...standard },
  { key: 'status', message: 'status', ...standard },
  { key: 'upstream_status', message: 'upstreamStatus', ...standard },
  { key: 'duration', message: 'duration', ...compact },
  { key: 'client_request_size', message: 'clientRequestSize', ...wide, hidden: true },
  { key: 'upstream_request_size', message: 'upstreamRequestSize', ...wide, hidden: true },
  { key: 'upstream_response_size', message: 'upstreamResponseSize', ...wide, hidden: true },
  { key: 'client_response_size', message: 'clientResponseSize', ...wide, hidden: true },
  { key: 'diagnostic_stages', message: 'diagnosticStages', ...extraWide, hidden: true },
  { key: 'path', message: 'route', ...extraWide, hidden: true },
  { key: 'account_name', message: 'account', ...wide, hidden: true },
  { key: 'attempt_count', message: 'attempts', ...standard, hidden: true },
  { key: 'error_count', message: 'errors', ...standard, hidden: true },
  { key: 'error_summary', message: 'errorSummary', ...extraWide }
] as const

export interface RequestColumn {
  key: typeof requestColumns[number]['key']
  label: string
  class: string
  width: number
}
