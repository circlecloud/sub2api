// Columns without an explicit width share the space left by the short columns.
const flexible = { minWidth: 10.125, class: '' }
const short = { minWidth: 4.75, class: 'w-[4.75rem]' }
const size = { minWidth: 5.375, class: 'w-[5.375rem]' }

export const requestColumns = [
  { key: 'request_id', message: 'request', ...flexible },
  { key: 'model', message: 'model', ...flexible },
  { key: 'stream', message: 'stream', minWidth: 3.5, class: 'w-14' },
  { key: 'capture_state', message: 'captureState', ...short },
  { key: 'status', message: 'status', minWidth: 5.25, class: 'w-[5.25rem]' },
  { key: 'upstream_status', message: 'upstreamStatus', ...short },
  { key: 'duration', message: 'duration', ...short },
  { key: 'client_request_size', message: 'clientRequestSize', ...size, hidden: true },
  { key: 'upstream_request_size', message: 'upstreamRequestSize', ...size, hidden: true },
  { key: 'upstream_response_size', message: 'upstreamResponseSize', ...size, hidden: true },
  { key: 'client_response_size', message: 'clientResponseSize', ...size, hidden: true },
  { key: 'diagnostic_stages', message: 'diagnosticStages', ...flexible, hidden: true },
  { key: 'path', message: 'route', ...flexible, hidden: true },
  { key: 'account_name', message: 'account', ...flexible, hidden: true },
  { key: 'attempt_count', message: 'attempts', ...short, hidden: true },
  { key: 'error_count', message: 'errors', ...short, hidden: true },
  { key: 'error_summary', message: 'errorSummary', ...flexible }
] as const

export interface RequestColumn {
  key: typeof requestColumns[number]['key']
  label: string
  class: string
  minWidth: number
}
