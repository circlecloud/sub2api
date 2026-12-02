export interface ModelAudit {
  requested_model?: string
  upstream_model?: string
  upstream_response_model?: string
  upstream_model_mismatch?: boolean | null
}

const normalizeModelVariant = (model: string): string => model
  .trim()
  .toLowerCase()
  .replace(/-latest$/, '')
  .replace(/-\d{4}-\d{2}-\d{2}$/, '')
  .replace(/-\d{8}$/, '')

export const isLikelyModelVariant = (sent?: string | null, response?: string | null): boolean => {
  return !!sent?.trim() && !!response?.trim() && normalizeModelVariant(sent) === normalizeModelVariant(response)
}
