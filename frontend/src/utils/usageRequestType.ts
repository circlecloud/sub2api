import type { UsageRequestType } from '@/types'

export interface UsageRequestTypeLike {
  request_type?: string | null
  stream?: boolean | null
  openai_ws_mode?: boolean | null
  image_count?: number | null
  upstream_endpoint?: string | null
}

const VALID_REQUEST_TYPES = new Set<UsageRequestType>(['unknown', 'sync', 'stream', 'ws_v2', 'cyber', 'live'])

export type UsageImageExecutionKind = 'api' | 'paid' | 'free'

export interface UsageRequestTypeBadgePart {
  label: string
  className: string
}

export interface UsageRequestTypeBadgeParts {
  primary: UsageRequestTypeBadgePart
  secondary: UsageRequestTypeBadgePart | null
}

export const isUsageRequestType = (value: unknown): value is UsageRequestType => {
  return typeof value === 'string' && VALID_REQUEST_TYPES.has(value as UsageRequestType)
}

export const resolveUsageRequestType = (value: UsageRequestTypeLike): UsageRequestType => {
  if (isUsageRequestType(value.request_type)) {
    return value.request_type
  }
  if (value.openai_ws_mode) {
    return 'ws_v2'
  }
  return value.stream ? 'stream' : 'sync'
}

export const resolveUsageImageExecutionKind = (value: Pick<UsageRequestTypeLike, 'image_count' | 'upstream_endpoint'>): UsageImageExecutionKind | null => {
  if ((value.image_count ?? 0) <= 0) {
    return null
  }
  const endpoint = (value.upstream_endpoint ?? '').toString().trim().toLowerCase()
  if (!endpoint) {
    return null
  }
  if (endpoint.startsWith('/v1/images/')) {
    return 'api'
  }
  if (endpoint.startsWith('/v1/responses')) {
    return 'paid'
  }
  if (endpoint.startsWith('/backend-api/')) {
    return 'free'
  }
  return null
}

const resolveUsageRequestTypePrimaryBadge = (
  value: UsageRequestTypeLike,
  t: (key: string) => string,
): UsageRequestTypeBadgePart => {
  const requestType = resolveUsageRequestType(value)
  if (requestType === 'cyber') {
    return {
      label: t('usage.cyber'),
      className: 'bg-red-100 text-red-800 dark:bg-red-900 dark:text-red-200',
    }
  }
  if (requestType === 'ws_v2') {
    return {
      label: t('usage.ws'),
      className: 'bg-violet-100 text-violet-800 dark:bg-violet-900 dark:text-violet-200',
    }
  }
  if (requestType === 'stream') {
    return {
      label: t('usage.stream'),
      className: 'bg-blue-100 text-blue-800 dark:bg-blue-900 dark:text-blue-200',
    }
  }
  if (requestType === 'sync') {
    return {
      label: t('usage.sync'),
      className: 'bg-gray-100 text-gray-800 dark:bg-gray-700 dark:text-gray-200',
    }
  }
  return {
    label: t('usage.unknown'),
    className: 'bg-amber-100 text-amber-800 dark:bg-amber-900 dark:text-amber-200',
  }
}

const resolveUsageImageExecutionSecondaryBadge = (
  value: UsageRequestTypeLike,
  t: (key: string) => string,
): UsageRequestTypeBadgePart | null => {
  const imageExecutionKind = resolveUsageImageExecutionKind(value)
  if (imageExecutionKind === 'paid') {
    return {
      label: t('usage.imageExecutionPaid'),
      className: 'bg-cyan-100 text-cyan-800 dark:bg-cyan-900 dark:text-cyan-200',
    }
  }
  if (imageExecutionKind === 'free') {
    return {
      label: t('usage.imageExecutionFree'),
      className: 'bg-green-100 text-green-800 dark:bg-green-900 dark:text-green-200',
    }
  }
  if (imageExecutionKind === 'api') {
    return {
      label: t('usage.imageExecutionApi'),
      className: 'bg-indigo-100 text-indigo-800 dark:bg-indigo-900 dark:text-indigo-200',
    }
  }
  return null
}

export const getUsageRequestTypeBadgeParts = (
  value: UsageRequestTypeLike,
  t: (key: string) => string,
): UsageRequestTypeBadgeParts => {
  return {
    primary: resolveUsageRequestTypePrimaryBadge(value, t),
    secondary: resolveUsageImageExecutionSecondaryBadge(value, t),
  }
}

export const formatUsageRequestTypeLabel = (value: UsageRequestTypeLike, t: (key: string) => string): string => {
  const badges = getUsageRequestTypeBadgeParts(value, t)
  return [badges.primary.label, badges.secondary?.label].filter(Boolean).join(' ')
}

export const requestTypeToLegacyStream = (requestType?: UsageRequestType | null): boolean | null | undefined => {
  // cyber 与 stream 正交（cyber 可发生在 stream 或非 stream 请求），不映射到 legacy stream 维度。
  if (!requestType || requestType === 'unknown' || requestType === 'cyber' || requestType === 'live') {
    return null
  }
  if (requestType === 'sync') {
    return false
  }
  return true
}
