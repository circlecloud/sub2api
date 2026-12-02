import { apiClient } from '@/api/client'
import type { Account } from '@/types'

export type MailProviderType = 'inbucket' | 'outlook' | 'imap' | string
export type MailboxStatus = 'active' | 'disabled'

export interface MailProviderConfig {
  base_url?: string
  host?: string
  port?: number
  mailbox_strategy?: 'local_part' | string
  timeout_seconds?: number
  poll_interval_seconds?: number
  max_wait_seconds?: number
  delete_after_fetch?: boolean
  [key: string]: unknown
}

export interface MailProvider {
  id: number
  name: string
  type: MailProviderType
  enabled: boolean
  is_default: boolean
  config: MailProviderConfig
  created_at: string
  updated_at: string
}

export interface MailboxBoundAccount {
  id: number
  name: string
  platform: Account['platform'] | string
  type: Account['type'] | string
}

export interface Mailbox {
  id: number
  provider_id: number
  email: string
  mailbox: string
  status: MailboxStatus
  credentials_configured: boolean
  oauth_client_id?: string
  imap_username?: string
  notes?: string | null
  bound_account_id?: number | null
  bound_account?: MailboxBoundAccount | null
  last_seen_at?: string | null
  metadata?: Record<string, unknown>
  created_at: string
  updated_at: string
}

export interface MailMessageSummary {
  id: string
  from: string
  to?: string[]
  subject: string
  date?: string | null
  size?: number
  seen?: boolean
  raw?: Record<string, unknown>
}

export interface MailMessage extends MailMessageSummary {
  text?: string
  html?: string
  raw_message?: Record<string, unknown>
}

export interface UpsertMailProviderRequest {
  name: string
  type: MailProviderType
  enabled?: boolean
  is_default?: boolean
  config: MailProviderConfig
}

export interface MailboxCredentials {
  client_id?: string
  refresh_token?: string
  username?: string
  password?: string
}

export interface UpsertMailboxRequest {
  email: string
  mailbox?: string
  status?: MailboxStatus
  notes?: string | null
  metadata?: Record<string, unknown>
  credentials?: MailboxCredentials
}

export interface ImportMailboxesRequest {
  emails?: string[]
  text?: string
  items?: UpsertMailboxRequest[]
}

export interface MailboxImportResult {
  created: number
  skipped: number
  updated?: number
  mailboxes: Mailbox[]
  errors?: Array<{ email?: string; mailbox?: string; error: string }>
}

export async function listProviders(): Promise<MailProvider[]> {
  const { data } = await apiClient.get<MailProvider[]>('/admin/mail-services/providers')
  return data
}

export async function createProvider(payload: UpsertMailProviderRequest): Promise<MailProvider> {
  const { data } = await apiClient.post<MailProvider>('/admin/mail-services/providers', payload)
  return data
}

export async function getProvider(id: number): Promise<MailProvider> {
  const { data } = await apiClient.get<MailProvider>(`/admin/mail-services/providers/${id}`)
  return data
}

export async function updateProvider(id: number, payload: Partial<UpsertMailProviderRequest>): Promise<MailProvider> {
  const { data } = await apiClient.put<MailProvider>(`/admin/mail-services/providers/${id}`, payload)
  return data
}

export async function deleteProvider(id: number): Promise<{ message: string }> {
  const { data } = await apiClient.delete<{ message: string }>(`/admin/mail-services/providers/${id}`)
  return data
}

export async function testProvider(id: number): Promise<{ success: boolean; message?: string }> {
  const { data } = await apiClient.post<{ success: boolean; message?: string }>(`/admin/mail-services/providers/${id}/test`)
  return data
}

export async function setDefaultProvider(id: number): Promise<MailProvider> {
  const { data } = await apiClient.post<MailProvider>(`/admin/mail-services/providers/${id}/set-default`)
  return data
}

export async function listMailboxes(providerId: number): Promise<Mailbox[]> {
  const { data } = await apiClient.get<Mailbox[]>(`/admin/mail-services/providers/${providerId}/mailboxes`)
  return data
}

export async function createMailbox(providerId: number, payload: UpsertMailboxRequest): Promise<Mailbox> {
  const { data } = await apiClient.post<Mailbox>(`/admin/mail-services/providers/${providerId}/mailboxes`, payload)
  return data
}

export async function importMailboxes(providerId: number, payload: ImportMailboxesRequest): Promise<MailboxImportResult> {
  const { data } = await apiClient.post<MailboxImportResult>(`/admin/mail-services/providers/${providerId}/mailboxes/import`, payload)
  return data
}

export async function updateMailbox(providerId: number, mailboxId: number, payload: Partial<UpsertMailboxRequest>): Promise<Mailbox> {
  const { data } = await apiClient.put<Mailbox>(`/admin/mail-services/providers/${providerId}/mailboxes/${mailboxId}`, payload)
  return data
}

export async function testMailbox(providerId: number, mailboxId: number): Promise<{ success: boolean; message?: string }> {
  const { data } = await apiClient.post<{ success: boolean; message?: string }>(`/admin/mail-services/providers/${providerId}/mailboxes/${mailboxId}/test`)
  return data
}

export async function deleteMailbox(providerId: number, mailboxId: number): Promise<{ message: string }> {
  const { data } = await apiClient.delete<{ message: string }>(`/admin/mail-services/providers/${providerId}/mailboxes/${mailboxId}`)
  return data
}

export async function listMessages(providerId: number, mailboxId: number): Promise<MailMessageSummary[]> {
  const { data } = await apiClient.get<MailMessageSummary[]>(`/admin/mail-services/providers/${providerId}/mailboxes/${mailboxId}/messages`)
  return data
}

export async function getMessage(providerId: number, mailboxId: number, messageId: string): Promise<MailMessage> {
  const { data } = await apiClient.get<MailMessage>(`/admin/mail-services/providers/${providerId}/mailboxes/${mailboxId}/messages/${encodeURIComponent(messageId)}`)
  return data
}

export const mailServicesAPI = {
  listProviders,
  createProvider,
  getProvider,
  updateProvider,
  deleteProvider,
  testProvider,
  setDefaultProvider,
  listMailboxes,
  createMailbox,
  importMailboxes,
  updateMailbox,
  testMailbox,
  deleteMailbox,
  listMessages,
  getMessage
}

export default mailServicesAPI
