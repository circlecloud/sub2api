import type { LMDetectorModel, LMDetectorResult } from '@/types'
import { intelligenceEngine } from './intelligenceEngine'
import { intelligenceHistory } from './intelligenceHistory'

export function lmDetectorConfidence(result?: LMDetectorResult, probability = result?.analysis.probability, locale = 'en') {
  return result ? intelligenceEngine('lm-detector').confidence(result, probability, locale) : '—'
}
export function lmDetectorConclusion(result?: LMDetectorResult): string {
  return result ? intelligenceEngine('lm-detector').view(result, 'en').conclusion : 'pending'
}
export function lmDetectorHistory(models: LMDetectorModel[], count = 5) {
  return intelligenceHistory(models.flatMap(model => model.history), count).map(entry => entry.item)
}
