import { isOpenAISiwcShadow } from './openaiSiwc'

export interface AccountEditIdentity {
  id: number
  platform: string
  type: string
  parent_account_id?: number | null
  upstream_protocol?: string
  quota_dimension?: string
}

export interface AccountEditCapabilities {
  identity_complete: boolean
  all_excel: boolean
  has_excel: boolean
  has_other_shadow: boolean
  can_edit_proxy: boolean
  can_edit_excel_fast_billing: boolean
  can_edit_temp_unschedulable: boolean
  can_edit_compact: boolean
  can_edit_long_context: boolean
  min_concurrency: number
}

export function isExcelAccount(account?: AccountEditIdentity | null): boolean {
  return !!account && Number.isInteger(account.parent_account_id) && (account.parent_account_id ?? 0) > 0 &&
    account.platform === 'openai' && account.type === 'oauth' && account.upstream_protocol === 'excel' &&
    (!account.quota_dimension || account.quota_dimension === 'global')
}

// Omitted parent IDs are legitimate for ordinary accounts. A declared child needs protocol metadata.
export function isAccountIdentityReliable(account?: AccountEditIdentity | null): boolean {
  if (!account?.platform || !account.type) return false
  if (account.upstream_protocol === 'siwc') return isOpenAISiwcShadow(account)
  if (account.parent_account_id == null) return account.upstream_protocol !== 'excel' && account.quota_dimension !== 'spark'
  return Number.isInteger(account.parent_account_id) && account.parent_account_id > 0 &&
    (account.upstream_protocol === 'default' || account.upstream_protocol === 'excel') &&
    (!account.quota_dimension || ['global', 'spark'].includes(account.quota_dimension))
}

export function getAccountEditCapabilities(accounts: Array<AccountEditIdentity | undefined>): AccountEditCapabilities {
  const complete = accounts.length > 0 && accounts.every(isAccountIdentityReliable)
  const allExcel = complete && accounts.every(isExcelAccount)
  const hasExcel = accounts.some(isExcelAccount)
  const otherShadow = accounts.some(a => a?.parent_account_id != null && !isExcelAccount(a))
  const openAI = complete && accounts.every(a => a?.platform === 'openai' && ['oauth', 'setup-token', 'apikey'].includes(a.type))
  return {
    identity_complete: complete, all_excel: allExcel, has_excel: hasExcel, has_other_shadow: otherShadow,
    can_edit_proxy: complete && !accounts.some(a => a?.parent_account_id != null && !isExcelAccount(a) && !isOpenAISiwcShadow(a)),
    can_edit_excel_fast_billing: allExcel,
    can_edit_temp_unschedulable: complete && !otherShadow,
    can_edit_compact: openAI && !accounts.some(a => a?.parent_account_id != null && (a.upstream_protocol === 'excel' || a.upstream_protocol === 'siwc')),
    can_edit_long_context: openAI && accounts.some(a => a?.parent_account_id == null) &&
      accounts.every(a => a?.parent_account_id == null || (a.type === 'oauth' && a.upstream_protocol === 'default')),
    min_concurrency: allExcel ? 0 : 1
  }
}
