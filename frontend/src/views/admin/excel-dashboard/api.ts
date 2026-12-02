import { apiClient } from '@/api/client'

const endpoint = '/admin/excel-dashboard'

export type RequestView = 'all' | 'errors'
export type RequestBodyKind = 'client_request' | 'upstream_request'
export type BodyKind = RequestBodyKind | 'upstream_response' | 'client_response'
export type BodyState = 'not_sent' | 'complete' | 'ended_after_terminal' | 'interrupted' | 'short_write' | 'unavailable'
export type CaptureState = 'normal' | 'diagnostic' | 'incomplete'
export type JSONValue = null | boolean | number | string | JSONValue[] | { [key: string]: JSONValue }

export interface RequestSummary {
  id: string
  request_id?: string
  method: string
  path: string
  account_id?: number
  account_name?: string
  attribution: 'excel' | 'pre_routing_failure'
  started_at: string
  finished_at: string
  status: number
  has_error: boolean
  error_count: number
  error_summary?: { source: 'local' | 'upstream'; message: string }[] | null
  attempt_count: number
  model?: string | null
  stream?: boolean | null
  upstream_status?: number | null
  client_request_size?: number | null
  upstream_request_size?: number | null
  upstream_response_size?: number | null
  client_response_size?: number | null
  capture_state?: CaptureState | null
  diagnostic_stages?: string[] | null
}

export interface BodyMetadata {
  state: BodyState
  size: number
  stored_size: number
  content_type?: string
  content_encoding?: string
  error?: string
}

export interface Attempt {
  number: number
  kind: string
  method?: string
  url?: string
  status?: number
  error?: string
  request: BodyMetadata
  response: BodyMetadata
}

export interface ToolEvidence {
  attempt: number
  name?: string
  call_id?: string
  protocol?: string
  tool_choice?: JSONValue
  parallel?: boolean
  catalog?: JSONValue
  bindings?: JSONValue
  prompt?: string
  raw?: JSONValue
  arguments?: JSONValue
  schema?: JSONValue
}

export interface ErrorEvidence {
  attempt: number
  category?: 'upstream' | 'response_parse'
  stage?: string
  message: string
  chain?: string[]
  input?: JSONValue
  tool_name?: string
  call_id?: string
  path?: string
  expected?: JSONValue
  actual?: JSONValue
  schema?: JSONValue
  offset?: number
}

export interface RequestDetail extends RequestSummary {
  client_request: BodyMetadata
  client_response: BodyMetadata
  attempts: Attempt[] | null
  tools: ToolEvidence[] | null
  errors: ErrorEvidence[] | null
}

interface ListQuery {
  view: RequestView
  page: number
  page_size: number
  request_id?: string
}

interface RequestPage {
  items: RequestSummary[] | null
  total: number
  page: number
  page_size: number
  total_pages: number
}

export interface BodyFile {
  bytes: ArrayBuffer
  filename: string
}

export interface BodyAttachment {
  id: string
  path: string
  filename: string
  media_type: string
  size: number
  status: 'ready' | 'invalid'
}

export interface RequestBodyDisplay {
  text: string
  attachments: BodyAttachment[]
}

export async function listRequests(params: ListQuery, signal: AbortSignal): Promise<RequestPage> {
  const { data } = await apiClient.get<RequestPage>(endpoint, { params, signal })
  return data
}

export async function getRequest(id: string, signal: AbortSignal): Promise<RequestDetail> {
  const { data } = await apiClient.get<RequestDetail>(`${endpoint}/${encodeURIComponent(id)}`, { signal })
  return data
}

function bodyPath(id: string, kind: BodyKind): string {
  return `${endpoint}/${encodeURIComponent(id)}/body/${kind}`
}

export async function getBodyDisplay(id: string, kind: RequestBodyKind, attempt: number | undefined, signal: AbortSignal): Promise<RequestBodyDisplay> {
  const { data } = await apiClient.get<RequestBodyDisplay>(`${bodyPath(id, kind)}/display`, { params: { attempt }, signal })
  if (typeof data?.text !== 'string' || !Array.isArray(data.attachments)) throw new Error('Invalid request body display')
  return data
}

export async function getBodyAttachment(id: string, kind: RequestBodyKind, attempt: number | undefined, attachmentId: string, signal: AbortSignal) {
  if (!attachmentId || attachmentId === '.' || attachmentId === '..') throw new Error('Invalid attachment ID')
  const { data, headers } = await apiClient.get<ArrayBuffer>(`${bodyPath(id, kind)}/attachments/${encodeURIComponent(attachmentId)}`, {
    params: { attempt },
    responseType: 'arraybuffer',
    signal
  })
  if (!(data instanceof ArrayBuffer)) throw new Error('Invalid request attachment response')
  const contentType = headers['content-type']
  return { bytes: data, mediaType: typeof contentType === 'string' ? contentType.split(';', 1)[0].trim().toLowerCase() : '' }
}

export async function getBody(id: string, kind: BodyKind, attempt: number | undefined, signal: AbortSignal): Promise<BodyFile> {
  const response = await apiClient.get<ArrayBuffer>(bodyPath(id, kind), {
    params: { attempt },
    responseType: 'arraybuffer',
    signal
  })
  const disposition = response.headers['content-disposition']
  const filename = typeof disposition === 'string'
    ? /(?:^|;\s*)filename="?([A-Za-z0-9][A-Za-z0-9._-]*)"?(?:;|$)/i.exec(disposition)?.[1]
    : undefined
  return { bytes: response.data, filename: filename ?? `${kind}${attempt === undefined ? '' : `-${attempt}`}.bin` }
}

export function requestErrorMessage(error: unknown): string {
  return typeof error === 'object' && error !== null && 'message' in error && typeof error.message === 'string'
    ? error.message
    : ''
}
