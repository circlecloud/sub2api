/**
 * Centralized API error message extraction
 *
 * The API client interceptor rejects with a plain object: { status, code, message, error }
 * This utility extracts the user-facing message from any error shape.
 */

interface ApiErrorPayload {
  detail?: string
  message?: string
  error?: string
  code?: number | string
  reason?: string
  metadata?: Record<string, unknown>
}

interface ApiErrorLike extends ApiErrorPayload {
  status?: number
  response?: {
    data?: ApiErrorPayload
  }
}

/**
 * Extract the error code from an API error object.
 *
 * Prefers the string `reason` (e.g. "PAYMENT_PROVIDER_MISCONFIGURED") over the
 * numeric HTTP `code`, because reason is granular enough to drive i18n lookup
 * while HTTP code is not.
 */
function extractLegacyDebugReason(err: unknown): string | undefined {
  if (typeof err !== 'string') return undefined
  const match = err.match(/\breason="([^"]+)"/)
  return match?.[1]
}

function isLegacyDebugErrorString(message: string): boolean {
  return /^error:\s+code=\S+\s+reason="[^"]+".*\bmetadata=map\[\]/.test(message)
}

function fallbackUnlessLegacyDebugString(message: string, fallback: string): string {
  return isLegacyDebugErrorString(message) ? fallback : message
}

function getApiErrorPayload(err: unknown): ApiErrorPayload | undefined {
  if (!err || typeof err !== 'object') return undefined
  const e = err as ApiErrorLike
  return e.response?.data ?? e
}

/**
 * Extract the error reason from an API error object or legacy debug string.
 */
function extractApiErrorReason(err: unknown): string | undefined {
  const payload = getApiErrorPayload(err)
  const reason = payload?.reason ?? extractLegacyDebugReason(err)
  return reason != null ? String(reason) : undefined
}

export function extractApiErrorCode(err: unknown): string | undefined {
  const reason = extractApiErrorReason(err)
  if (reason) return reason
  const payload = getApiErrorPayload(err)
  const code = payload?.code
  return code != null ? String(code) : undefined
}

/**
 * Extract metadata (interpolation params) from an API error object.
 * Backend errors carry `metadata` with template variables that fill i18n placeholders.
 */
export function extractApiErrorMetadata(err: unknown): Record<string, unknown> | undefined {
  return getApiErrorPayload(err)?.metadata
}

type TranslateFn = (key: string, params?: Record<string, unknown>) => string
type TranslateWithExistsFn = TranslateFn & { te?: (key: string) => boolean }

/**
 * Translate a value via i18n if a matching key exists, otherwise return the original.
 * Example: "certSerial" → t('admin.settings.payment.field_certSerial') → "证书序列号".
 */
function tryTranslate(t: TranslateFn, key: string, fallback: string): string {
  const translated = t(key)
  if (translated === key) return fallback
  const te = (t as TranslateWithExistsFn).te
  if (te && !te(key)) return fallback
  return translated
}

/**
 * Replace raw config field names in metadata (e.g. "certSerial") with their
 * localized UI labels (e.g. "证书序列号"), using the provider-config field i18n namespace.
 * Handles both single `key` and `/`-joined `keys` patterns used by wxpay errors.
 */
function localizeMetadata(metadata: Record<string, unknown>, t: TranslateFn): Record<string, unknown> {
  const out: Record<string, unknown> = { ...metadata }
  if (typeof out.key === 'string') {
    out.key = tryTranslate(t, `admin.settings.payment.field_${out.key}`, out.key)
  }
  if (typeof out.keys === 'string') {
    out.keys = out.keys
      .split('/')
      .map(k => tryTranslate(t, `admin.settings.payment.field_${k}`, k))
      .join(' / ')
  }
  return out
}

/**
 * Extract a localized error message from an API error by looking up
 * `<namespace>.<REASON>` in i18n and substituting metadata as placeholders.
 *
 * Config-field names in metadata (`key` / `keys`) are automatically translated
 * to their UI labels before substitution, so error messages read like
 * "缺少必填项：证书序列号" instead of "缺少必填项：certSerial".
 *
 * @param err      - The caught error
 * @param t        - Vue i18n translate function
 * @param namespace- i18n key prefix, e.g. "payment.errors"
 * @param fallback - Fallback key or plain string if no localized mapping exists
 */
export function extractI18nErrorMessage(
  err: unknown,
  t: TranslateFn,
  namespace: string,
  fallback: string,
): string {
  const code = extractApiErrorCode(err)
  if (code) {
    const key = `${namespace}.${code}`
    const rawMetadata = extractApiErrorMetadata(err) ?? {}
    const metadata = localizeMetadata(rawMetadata, t)
    const translated = t(key, metadata)
    // Vue i18n returns the key itself when missing; detect that and fall back.
    if (translated !== key) return translated
    // If the framework exposes `te`, use it to double-check.
    const te = (t as TranslateWithExistsFn).te
    if (te && te(key)) return translated
  }
  return fallbackUnlessLegacyDebugString(extractApiErrorMessage(err, fallback), fallback)
}

/**
 * Extract a localized displayable error message from common API business errors.
 * Explicit i18nMap mappings are preserved as highest priority for existing callers.
 */
export function extractLocalizedApiErrorMessage(
  err: unknown,
  fallback = 'Unknown error',
  i18nMap?: Record<string, string>,
): string {
  if (!err) return fallback

  if (i18nMap) {
    const code = extractApiErrorCode(err)
    if (code && i18nMap[code]) return i18nMap[code]
  }

  return fallbackUnlessLegacyDebugString(extractApiErrorMessage(err, fallback), fallback)
}

/** Extract a short usage-query error without exposing raw upstream responses. */
export function extractUsageErrorMessage(err: unknown, fallback: string): string {
  const message = extractApiErrorMessage(err, fallback)
  // Usage endpoints may fail through an upstream proxy. Never render raw bodies,
  // debug dumps or credentials, even in a tooltip.
  if (typeof message !== 'string' || !message.trim() || message.length > 500 ||
    /[<>]|[\r\n]|(?:bearer\s|sk-[\w-]+|(?:token|cookie|authorization|password|secret)\s*[:=])/i.test(message) ||
    /^[\[{]/.test(message.trim()) || isLegacyDebugErrorString(message)) return fallback
  return message
}

/**
 * Extract a displayable error message from an API error.
 *
 * @param err - The caught error (unknown type)
 * @param fallback - Fallback message if none can be extracted (use t('common.error') or similar)
 * @param i18nMap - Optional map of error codes to i18n translated strings
 */
export function extractApiErrorMessage(
  err: unknown,
  fallback = 'Unknown error',
  i18nMap?: Record<string, string>,
): string {
  if (!err) return fallback

  // Try i18n mapping by error code first
  if (i18nMap) {
    const code = extractApiErrorCode(err)
    if (code && i18nMap[code]) return i18nMap[code]
  }

  // Plain object from API client interceptor or legacy axios error shape
  if (typeof err === 'object' && err !== null) {
    const e = err as ApiErrorLike
    const responseData = e.response?.data
    if (responseData?.detail) return responseData.detail
    if (responseData?.error) return responseData.error
    if (responseData?.message) return responseData.message
    if (e.error) return e.error
    if (e.message) return e.message
  }

  // Standard Error
  if (err instanceof Error) return err.message

  // Last resort
  const str = String(err)
  return str === '[object Object]' ? fallback : str
}
