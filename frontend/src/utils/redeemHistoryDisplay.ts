import { parseRedeemDurationAdjustmentNote, parseRedeemQuotaNote } from './redeemNotes'

export type RedeemHistoryDetailsType = 'quota_reset' | 'subscription_deduct' | 'system_concurrency' | 'subscription'
export type RedeemHistoryDisplayMode = 'user-history' | 'admin-history' | 'admin-redeem-list'
export type RedeemHistoryTone = 'success' | 'danger' | 'warning' | 'primary' | 'info'
export type RedeemHistoryIconName = 'refresh' | 'clock' | 'badge' | 'dollar' | 'bolt' | 'mail' | 'infoCircle'

export interface RedeemHistoryDisplayGroup {
  id?: number
  name?: string | null
  daily_limit_usd?: number | null
  weekly_limit_usd?: number | null
  monthly_limit_usd?: number | null
}

export interface RedeemHistoryDisplayItem {
  id?: number
  code?: string
  type: string
  value: number
  status?: string
  notes?: string | null
  group_id?: number | null
  validity_days?: number | null
  group?: RedeemHistoryDisplayGroup | null
}

export interface RedeemHistoryTooltipDisplay {
  enabled: boolean
  type: RedeemHistoryDetailsType
  groupName: string | null
}

export interface RedeemHistoryDisplay {
  title: string
  typeLabel: string
  valueText: string
  subtitle: string
  rightLabel: string
  icon: RedeemHistoryIconName
  tone: RedeemHistoryTone
  badgeClass: string
  showRawNotes: boolean
  rawNotes: string
  tooltip: RedeemHistoryTooltipDisplay | null
  groupName: string | null
}

export interface RedeemHistoryDisplayOptions {
  mode?: RedeemHistoryDisplayMode
}

export interface RedeemHistoryTypeOptionsOptions {
  includeAll?: boolean
  includeAffiliateBalance?: boolean
  includeAdminAdjustments?: boolean
  includeSystemConcurrency?: boolean
  includeQuotaEvents?: boolean
  includeInvitation?: boolean
  labelScope?: 'admin-users' | 'admin-redeem'
}

export interface RedeemHistoryTypeOption {
  value: string
  label: string
  [key: string]: unknown
}

type TranslateFn = (key: string, params?: Record<string, unknown>) => string

type QuotaLimitDimension = 'daily' | 'weekly' | 'monthly'

const isBalanceType = (type: string) => type === 'balance' || type === 'admin_balance' || type === 'affiliate_balance'
const isConcurrencyType = (type: string) => type === 'concurrency' || type === 'admin_concurrency' || type === 'system_concurrency'
const isSubscriptionType = (type: string) => type === 'subscription'
const isQuotaResetType = (type: string) => type === 'quota_reset'
const isSubscriptionDeductType = (type: string) => type === 'subscription_deduct'
const isQuotaEventType = (type: string) => isQuotaResetType(type) || isSubscriptionDeductType(type)
const isAdminAdjustment = (type: string) => type === 'admin_balance' || type === 'admin_concurrency'
const isSystemAdjustment = (type: string) => type === 'system_concurrency'

const isPositiveFiniteNumber = (value: unknown): value is number => {
  return typeof value === 'number' && Number.isFinite(value) && value > 0
}

const appendUnit = (value: string, unit: string) => `${value}${unit.startsWith(' ') ? '' : ' '}${unit}`

export const formatRedeemHistoryDuration = (days: number, t: TranslateFn, signed = false) => {
  const sign = signed && days > 0 ? '+' : days < 0 ? '-' : ''
  const absDays = Math.abs(days)
  const totalHours = Math.round(absDays * 24)
  const wholeDays = Math.floor(totalHours / 24)
  const hours = totalHours % 24
  if (wholeDays > 0 && hours > 0) {
    return `${appendUnit(`${sign}${wholeDays}`, t('redeem.days'))} ${appendUnit(String(hours), t('redeem.hours'))}`
  }
  if (wholeDays > 0) return appendUnit(`${sign}${wholeDays}`, t('redeem.days'))
  if (hours > 0) return appendUnit(`${sign}${hours}`, t('redeem.hours'))
  return appendUnit(`${sign}0`, t('redeem.hours'))
}

const getQuotaEventNote = (item: RedeemHistoryDisplayItem) => parseRedeemQuotaNote(item.notes)
const getDurationAdjustmentNote = (item: RedeemHistoryDisplayItem) => parseRedeemDurationAdjustmentNote(item.notes)

const isSubscriptionConcurrencyAdjustment = (item: RedeemHistoryDisplayItem) => {
  return item.type === 'system_concurrency' && Boolean(item.notes?.includes('订阅'))
}

const isQuotaResetSubscriptionDeduction = (item: RedeemHistoryDisplayItem) => {
  const note = getQuotaEventNote(item)
  return isSubscriptionDeductType(item.type)
    && note?.event === 'subscription_deduct'
    && note.reason === 'quota_reset'
}

const isQuotaResetCompensation = (item: RedeemHistoryDisplayItem) => {
  const note = getQuotaEventNote(item)
  return isSubscriptionType(item.type)
    && note?.event === 'subscription_compensation'
    && note.reason === 'quota_reset'
}

const isAdminSubscriptionDurationAdjustment = (item: RedeemHistoryDisplayItem) => {
  const note = getDurationAdjustmentNote(item)
  return (isSubscriptionType(item.type) || isSubscriptionDeductType(item.type))
    && note?.event === 'admin_adjustment'
    && note.source === 'admin'
}

const isAdminQuotaReset = (item: RedeemHistoryDisplayItem) => {
  const note = getQuotaEventNote(item)
  return isQuotaResetType(item.type)
    && note?.event === 'quota_reset'
    && note.reason === 'admin_reset'
}

const getSubscriptionConcurrencyLabel = (item: RedeemHistoryDisplayItem, t: TranslateFn) => {
  if (item.group?.name) return `${t('redeem.subscriptionLabel')}: ${item.group.name}`

  const notes = item.notes?.trim()
  if (!notes) return null

  const normalized = notes.replace(/^\((.*)\)$/, '$1').trim()
  const modernMatch = normalized.match(/^(订阅|订阅到期|订阅撤销|订阅缩短)[:：]\s*(.+)$/)
  if (modernMatch?.[1] && modernMatch?.[2]) {
    return `${modernMatch[1]}: ${modernMatch[2].trim()}`
  }

  const dedicatedMatch = normalized.match(/^(.+?)专用订阅/)
  if (dedicatedMatch?.[1]) return `${t('redeem.subscriptionLabel')}: ${dedicatedMatch[1].trim()}`

  const legacyMatch = normalized.match(/^(.+?)\s+(订阅|订阅到期|订阅撤销|订阅缩短)$/)
  if (legacyMatch?.[1] && legacyMatch?.[2]) {
    return `${legacyMatch[2]}: ${legacyMatch[1].trim()}`
  }

  return normalized
}

const getSubscriptionConcurrencyGroupName = (item: RedeemHistoryDisplayItem, t: TranslateFn) => {
  const label = getSubscriptionConcurrencyLabel(item, t)
  const match = label?.match(/^(订阅|订阅到期|订阅撤销|订阅缩短)[:：]\s*(.+)$/)
  return match?.[2]?.trim() || null
}

const getQuotaEventGroupName = (item: RedeemHistoryDisplayItem) => {
  return getQuotaEventNote(item)?.group_name || item.group?.name || null
}

const getGroupName = (item: RedeemHistoryDisplayItem, t: TranslateFn) => {
  if (isSubscriptionConcurrencyAdjustment(item)) return getSubscriptionConcurrencyGroupName(item, t)
  if (isSubscriptionType(item.type)) return getQuotaEventNote(item)?.group_name || item.group?.name || null
  return getQuotaEventGroupName(item)
}

const getDetailsType = (item: RedeemHistoryDisplayItem): RedeemHistoryDetailsType => {
  if (isQuotaEventType(item.type) || isSubscriptionType(item.type)) return item.type as RedeemHistoryDetailsType
  return 'system_concurrency'
}

const hasDetailsTooltip = (item: RedeemHistoryDisplayItem, mode: RedeemHistoryDisplayMode) => {
  if (mode === 'admin-redeem-list' && item.status !== 'used' && !isQuotaEventType(item.type)) return false
  return isQuotaEventType(item.type) || isSubscriptionType(item.type) || isSubscriptionConcurrencyAdjustment(item)
}

const getQuotaResetLimitAmount = (item: RedeemHistoryDisplayItem, dimension: QuotaLimitDimension) => {
  const note = getQuotaEventNote(item)
  const limit = dimension === 'monthly'
    ? note?.group_monthly_limit_usd ?? item.group?.monthly_limit_usd
    : dimension === 'weekly'
      ? note?.group_weekly_limit_usd ?? item.group?.weekly_limit_usd
      : note?.group_daily_limit_usd ?? item.group?.daily_limit_usd

  return isPositiveFiniteNumber(limit) ? limit : null
}

const getQuotaResetPrimaryLimit = (item: RedeemHistoryDisplayItem) => {
  const resets = getQuotaEventNote(item)?.resets ?? []
  const candidates: QuotaLimitDimension[] = ['monthly', 'weekly', 'daily']

  for (const dimension of candidates) {
    if (!resets.includes(dimension)) continue
    const amount = getQuotaResetLimitAmount(item, dimension)
    if (amount) return amount
  }

  return getQuotaResetLimitAmount(item, 'daily') ?? 0
}

const getQuotaResetAmountUSD = (item: RedeemHistoryDisplayItem) => {
  if (isPositiveFiniteNumber(item.value)) return item.value

  const note = getQuotaEventNote(item)
  if (isPositiveFiniteNumber(note?.reset_quota_usd)) return note.reset_quota_usd

  return getQuotaResetPrimaryLimit(item)
}

const getSubscriptionDurationDays = (item: RedeemHistoryDisplayItem) => {
  if (typeof item.validity_days === 'number' && item.validity_days !== 0) return item.validity_days
  return item.value || 0
}

const getTitle = (item: RedeemHistoryDisplayItem, t: TranslateFn) => {
  switch (item.type) {
    case 'balance':
      return t('redeem.balanceAddedRedeem')
    case 'affiliate_balance':
      return t('redeem.balanceAddedAffiliate')
    case 'admin_balance':
      return item.value >= 0 ? t('redeem.balanceAddedAdmin') : t('redeem.balanceDeductedAdmin')
    case 'concurrency':
      return t('redeem.concurrencyAddedRedeem')
    case 'admin_concurrency':
      return item.value >= 0 ? t('redeem.concurrencyAddedAdmin') : t('redeem.concurrencyReducedAdmin')
    case 'system_concurrency':
      if (isSubscriptionConcurrencyAdjustment(item)) {
        return item.value >= 0 ? t('redeem.concurrencyAddedSubscription') : t('redeem.concurrencyReducedSubscription')
      }
      return t('redeem.systemAdjustment')
    case 'subscription':
      if (isQuotaResetCompensation(item)) return t('redeem.quotaResetCompensation')
      return getSubscriptionDurationDays(item) < 0 ? t('redeem.subscriptionDurationDeduction') : t('redeem.subscriptionDurationIncrease')
    case 'quota_reset':
      return t('redeem.quotaReset')
    case 'subscription_deduct':
      return t('redeem.subscriptionDurationDeduction')
    case 'invitation':
      return t('admin.redeem.invitation')
    default:
      return t('common.unknown')
  }
}

const getAdminRedeemListTypeLabel = (item: RedeemHistoryDisplayItem, t: TranslateFn) => {
  if (item.status === 'used') return getTitle(item, t)
  if (isQuotaResetCompensation(item)) return t('redeem.quotaResetCompensation')
  if (isAdminQuotaReset(item)) return t('redeem.adminQuotaReset')
  return t(`admin.redeem.types.${item.type}`)
}

const getRightLabel = (item: RedeemHistoryDisplayItem, t: TranslateFn) => {
  if (isAdminQuotaReset(item)) return t('redeem.adminQuotaReset')
  if (isQuotaResetType(item.type)) return t('redeem.quotaReset')
  if (isQuotaResetSubscriptionDeduction(item)) return t('redeem.quotaReset')
  if (isQuotaResetCompensation(item)) return t('redeem.quotaResetCompensation')
  if (isAdminSubscriptionDurationAdjustment(item)) return t('redeem.adminAdjustment')
  if (isSubscriptionDeductType(item.type)) return t('redeem.subscriptionDurationDeduction')
  if (isSystemAdjustment(item.type)) return t('redeem.systemAdjustment')
  if (isAdminAdjustment(item.type)) return t('redeem.adminAdjustment')
  return ''
}

const getSubtitle = (item: RedeemHistoryDisplayItem, t: TranslateFn) => {
  if (isSubscriptionConcurrencyAdjustment(item)) return getSubscriptionConcurrencyLabel(item, t) || ''

  const groupName = isSubscriptionType(item.type)
    ? getGroupName(item, t)
    : isQuotaEventType(item.type)
      ? getQuotaEventGroupName(item)
      : null

  return groupName ? `${t('redeem.group')}: ${groupName}` : ''
}

const formatValue = (item: RedeemHistoryDisplayItem, t: TranslateFn, mode: RedeemHistoryDisplayMode) => {
  if (isBalanceType(item.type)) {
    const sign = mode === 'admin-redeem-list' && item.type === 'balance' && item.status !== 'used'
      ? ''
      : item.value >= 0 ? '+' : ''
    return `${sign}$${item.value.toFixed(2)}`
  }
  if (isSubscriptionType(item.type)) {
    return formatRedeemHistoryDuration(getSubscriptionDurationDays(item), t, true)
  }
  if (isQuotaResetType(item.type)) {
    return `+$${getQuotaResetAmountUSD(item).toFixed(3)}`
  }
  if (isSubscriptionDeductType(item.type)) {
    return formatRedeemHistoryDuration(item.value, t, true)
  }
  if (isConcurrencyType(item.type)) {
    const sign = item.value >= 0 ? '+' : ''
    return `${sign}${item.value} ${t('redeem.requests')}`
  }
  if (item.type === 'invitation') return '-'
  return String(item.value)
}

const getIcon = (type: string): RedeemHistoryIconName => {
  if (isQuotaResetType(type)) return 'refresh'
  if (isSubscriptionDeductType(type)) return 'clock'
  if (isSubscriptionType(type)) return 'badge'
  if (isBalanceType(type)) return 'dollar'
  if (isConcurrencyType(type)) return 'bolt'
  if (type === 'invitation') return 'mail'
  return 'infoCircle'
}

const getTone = (item: RedeemHistoryDisplayItem): RedeemHistoryTone => {
  if (isBalanceType(item.type)) return item.value < 0 ? 'danger' : 'success'
  if (isSubscriptionType(item.type) || isSubscriptionDeductType(item.type)) return 'warning'
  if (isQuotaResetType(item.type)) return 'primary'
  if (isConcurrencyType(item.type)) return item.value < 0 ? 'warning' : 'primary'
  return 'info'
}

const getBadgeClass = (tone: RedeemHistoryTone) => {
  switch (tone) {
    case 'success':
      return 'badge-success'
    case 'danger':
      return 'badge-danger'
    case 'warning':
      return 'badge-warning'
    case 'primary':
      return 'badge-primary'
    default:
      return 'badge-primary'
  }
}

export const redeemTypeIcon = getIcon

export function getRedeemHistoryDisplay(
  item: RedeemHistoryDisplayItem,
  t: TranslateFn,
  options: RedeemHistoryDisplayOptions = {},
): RedeemHistoryDisplay {
  const mode = options.mode ?? 'user-history'
  const title = getTitle(item, t)
  const typeLabel = mode === 'admin-redeem-list' ? getAdminRedeemListTypeLabel(item, t) : title
  const groupName = getGroupName(item, t)
  const tooltipEnabled = hasDetailsTooltip(item, mode)
  const tone = getTone(item)

  return {
    title,
    typeLabel,
    valueText: formatValue(item, t, mode),
    subtitle: getSubtitle(item, t),
    rightLabel: getRightLabel(item, t),
    icon: getIcon(item.type),
    tone,
    badgeClass: getBadgeClass(tone),
    showRawNotes: Boolean(item.notes) && !tooltipEnabled,
    rawNotes: item.notes || '',
    tooltip: tooltipEnabled
      ? {
          enabled: true,
          type: getDetailsType(item),
          groupName,
        }
      : null,
    groupName,
  }
}

export function getRedeemHistoryTypeOptions(t: TranslateFn, options: RedeemHistoryTypeOptionsOptions = {}): RedeemHistoryTypeOption[] {
  const out: RedeemHistoryTypeOption[] = []
  const adminRedeem = options.labelScope === 'admin-redeem'
  const label = (usersKey: string, redeemKey: string) => t(adminRedeem ? redeemKey : usersKey)

  if (options.includeAll) out.push({ value: '', label: t(adminRedeem ? 'admin.redeem.allTypes' : 'admin.users.allTypes') })

  out.push({ value: 'balance', label: label('admin.users.typeBalance', 'admin.redeem.balance') })
  if (options.includeAffiliateBalance) out.push({ value: 'affiliate_balance', label: label('admin.users.typeAffiliateBalance', 'admin.redeem.types.affiliate_balance') })
  if (options.includeAdminAdjustments) out.push({ value: 'admin_balance', label: label('admin.users.typeAdminBalance', 'admin.redeem.types.admin_balance') })
  out.push({ value: 'concurrency', label: label('admin.users.typeConcurrency', 'admin.redeem.concurrency') })
  if (options.includeAdminAdjustments) out.push({ value: 'admin_concurrency', label: label('admin.users.typeAdminConcurrency', 'admin.redeem.types.admin_concurrency') })
  if (options.includeSystemConcurrency) out.push({ value: 'system_concurrency', label: t('admin.redeem.types.system_concurrency') })
  out.push({ value: 'subscription', label: label('admin.users.typeSubscription', 'admin.redeem.subscription') })
  if (options.includeInvitation) out.push({ value: 'invitation', label: t('admin.redeem.invitation') })
  if (options.includeQuotaEvents) {
    out.push({ value: 'quota_reset', label: label('admin.users.typeQuotaReset', 'admin.redeem.quotaReset') })
    out.push({ value: 'subscription_deduct', label: label('admin.users.typeSubscriptionDeduct', 'redeem.subscriptionDurationDeduction') })
  }

  return out
}
