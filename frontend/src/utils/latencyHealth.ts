import type { UsageLog } from '@/types'
import { resolveUsageRequestType, type UsageRequestTypeLike } from './usageRequestType'

/**
 * 请求延迟健康度分档（用于用量明细"延迟"列的纵向健康扫视）。
 *
 * 首 Token（TTFT）：10s 内正常，10-30s 偏慢，30-60s 缓慢，60s 及以上严重。
 * 总耗时：流式请求整体时长天然更长，阈值放宽为 1min / 3min / 5min。
 */
export type LatencySeverity = 'good' | 'warn' | 'slow' | 'critical'

export const FIRST_TOKEN_THRESHOLDS_MS = {
  warn: 10_000,
  slow: 30_000,
  critical: 60_000,
} as const

export const DURATION_THRESHOLDS_MS = {
  warn: 60_000,
  slow: 180_000,
  critical: 300_000,
} as const

interface Thresholds {
  warn: number
  slow: number
  critical: number
}

const classify = (ms: number, thresholds: Thresholds): LatencySeverity => {
  if (ms >= thresholds.critical) return 'critical'
  if (ms >= thresholds.slow) return 'slow'
  if (ms >= thresholds.warn) return 'warn'
  return 'good'
}

export const firstTokenSeverity = (ms: number): LatencySeverity =>
  classify(ms, FIRST_TOKEN_THRESHOLDS_MS)

export const durationSeverity = (ms: number): LatencySeverity =>
  classify(ms, DURATION_THRESHOLDS_MS)

/** 首延迟优先使用首 Token；仅同步请求可用首字节补位，并保留计时来源。 */
export const getUsageFirstLatency = (row: UsageRequestTypeLike & {
  first_token_ms?: number | string | null
  first_byte_ms?: number | string | null
}): { ms: number | null; source: 'first_token' | 'first_byte' | null } => {
  const normalize = (ms: number | string | null | undefined): number | null => {
    if (typeof ms !== 'number' && (typeof ms !== 'string' || ms.trim() === '')) return null
    const value = Number(ms)
    return Number.isFinite(value) && value >= 0 ? value : null
  }
  const firstToken = normalize(row.first_token_ms)
  if (firstToken != null) return { ms: firstToken, source: 'first_token' }
  if (resolveUsageRequestType(row) === 'sync') {
    const firstByte = normalize(row.first_byte_ms)
    if (firstByte != null) return { ms: firstByte, source: 'first_byte' }
  }
  return { ms: null, source: null }
}

/** 秒输出按未舍入的真实速率分档，与总耗时独立。 */
export const outputTpsSeverity = (tps: number | null | undefined): LatencySeverity | null => {
  if (tps == null || !Number.isFinite(tps) || tps < 0) return null
  if (tps < 8) return 'critical'
  if (tps < 15) return 'warn'
  return 'good'
}

export const LATENCY_TEXT_CLASSES: Record<LatencySeverity, string> = {
  good: 'text-emerald-600 dark:text-emerald-400',
  warn: 'text-amber-600 dark:text-amber-400',
  slow: 'text-orange-600 dark:text-orange-400',
  critical: 'text-red-600 dark:text-red-400',
}

/** 无首字数据时的纯色色条（仅按总耗时档着色）。 */
export const LATENCY_BAR_CLASSES: Record<LatencySeverity, string> = {
  good: 'bg-emerald-500',
  warn: 'bg-amber-400',
  slow: 'bg-orange-500',
  critical: 'bg-red-500',
}

/** 渐变色条上端（首字档）；与 LATENCY_BAR_TO_CLASSES 组合成上下渐变，避免两段硬切割裂感。 */
export const LATENCY_BAR_FROM_CLASSES: Record<LatencySeverity, string> = {
  good: 'from-emerald-500',
  warn: 'from-amber-400',
  slow: 'from-orange-500',
  critical: 'from-red-500',
}

/** 渐变色条下端（总耗时档）。 */
export const LATENCY_BAR_TO_CLASSES: Record<LatencySeverity, string> = {
  good: 'to-emerald-500',
  warn: 'to-amber-400',
  slow: 'to-orange-500',
  critical: 'to-red-500',
}

// 接受数值或非空数字字符串；负值、空串及非数字均视为缺失。
const normalizeTimingMs = (ms: number | string | null | undefined): number | null => {
  if (typeof ms !== 'number' && (typeof ms !== 'string' || ms.trim() === '')) return null
  const value = Number(ms)
  return Number.isFinite(value) && value >= 0 ? value : null
}

const normalizeOutputTokens = (tokens: number | string | null | undefined): number | null => {
  if (tokens == null || (typeof tokens === 'string' && tokens.trim() === '')) return null
  const value = Number(tokens)
  return Number.isFinite(value) && value > 0 ? value : null
}

/**
 * 输出时长 = 总耗时 − 首输出。首输出优先使用首 Token；仅首 Token 未记录时用首字节 + 首事件补位。
 * 首 Token 已记录但无效、补位字段不全或首输出晚于总耗时时返回 null。
 */
export const getUsageOutputDuration = (row: Pick<UsageLog,
  'duration_ms' | 'first_token_ms' | 'first_byte_ms' | 'stream_first_event_ms'
>): number | null => {
  const total = normalizeTimingMs(row.duration_ms)
  if (total == null) return null
  let firstOutput = normalizeTimingMs(row.first_token_ms)
  if (row.first_token_ms == null) {
    const firstByte = normalizeTimingMs(row.first_byte_ms)
    const firstEvent = normalizeTimingMs(row.stream_first_event_ms)
    if (firstByte == null || firstEvent == null) return null
    // 首事件是 B→T 间隔，历史记录的首输出 R→T 需要加上首字节 R→B。
    firstOutput = firstByte + firstEvent
  }
  if (firstOutput == null || !Number.isFinite(firstOutput) || firstOutput > total) return null
  return total - firstOutput
}

/**
 * 秒输出 = 输出 Token ÷ 输出时长（总耗时减首输出），与请求耗时详情的输出速率同源。
 * 输出 Token 可能包含推理或图片 Token；输出时长不可得或为 0 时不计算。
 */
export const getUsageOutputRate = (row: Pick<UsageLog,
  'output_tokens' | 'duration_ms' | 'first_token_ms' | 'first_byte_ms' | 'stream_first_event_ms' | 'request_type'
>): number | null => {
  if (row.request_type && !['sync', 'stream', 'ws_v2', 'cyber'].includes(row.request_type)) return null
  const outputTokens = normalizeOutputTokens(row.output_tokens)
  const outputDuration = getUsageOutputDuration(row)
  if (outputTokens == null || outputDuration == null || outputDuration <= 0) return null
  const rate = outputTokens / (outputDuration / 1000)
  return Number.isFinite(rate) && rate > 0 ? rate : null
}

export const formatUsageOutputRate = (row: Parameters<typeof getUsageOutputRate>[0]): string => {
  const rate = getUsageOutputRate(row)
  return rate == null ? '—' : `${rate.toFixed(1)} t/s`
}
