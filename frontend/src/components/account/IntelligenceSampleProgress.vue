<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import { intelligenceDiagnostic } from '@/utils/intelligencePresentation'
import type { IntelligenceTaskSnapshot } from '@/types'

type Sample = Partial<Omit<IntelligenceTaskSnapshot['samples'][number], 'status'>> & { index: number; status: string; target_count?: number }
const props = defineProps<{ samples: Sample[]; compact?: boolean }>()
const { t, te, locale } = useI18n()
const text = (key: string) => t(`admin.accounts.intelligence.${key}`)
const known = (value?: number | null): value is number => typeof value === 'number' && Number.isFinite(value) && value >= 0
const diagnostic = (reason?: string) => intelligenceDiagnostic(reason, text, key => te(`admin.accounts.intelligence.${key}`))
const taskLabel = (index: number) => {
  const digits = '零一二三四五六七八九'
  const label = locale.value.startsWith('zh') && Number.isInteger(index) && index > 0 && index < 100
    ? index < 10 ? digits[index] : `${index < 20 ? '' : digits[Math.floor(index / 10)]}十${index % 10 ? digits[index % 10] : ''}`
    : index
  return t('admin.accounts.intelligence.taskLabel', { index: label })
}
const rows = computed(() => [...props.samples].sort((a, b) => a.index - b.index).map(sample => {
  const received = known(sample.received_count) ? sample.received_count : undefined
  const expected = known(sample.expected_count) ? sample.expected_count : undefined
  const percent = received !== undefined && expected !== undefined && expected > 0 ? Math.min(100, Math.max(0, received / expected * 100)) : undefined
  const state = sample.status === 'failed' ? 'executionError' : sample.status === 'cancelled' ? 'progressCancelled' : sample.status === 'pending' ? 'queued' : sample.status
  const failed = ['failed', 'cancelled'].includes(sample.status)
  const reason = sample.reason || failed ? diagnostic(sample.reason) : undefined
  const label = `${taskLabel(sample.index)} · ${text(state)}${reason ? ` · ${reason}` : ''}`
  return { ...sample, received, expected, percent, state, failed, diagnostic: reason, label }
}))
</script>

<template>
  <div class="min-w-0 space-y-2" data-testid="intelligence-sample-progress">
    <component :is="compact ? 'div' : 'details'" v-for="sample in rows" :key="sample.index" class="min-w-0" :data-sample-index="sample.index" data-testid="intelligence-sample">
      <component :is="compact ? 'div' : 'summary'" class="flex min-w-0 items-center gap-2 text-xs" :class="!compact && 'cursor-pointer'" :title="sample.label" :aria-label="!compact ? sample.label : undefined">
        <span class="badge badge-gray shrink-0 whitespace-nowrap !px-1.5 !text-[10px] leading-4" data-testid="intelligence-sample-task">{{ taskLabel(sample.index) }}</span>
        <span role="progressbar" class="h-1.5 min-w-0 flex-1 overflow-hidden rounded-full bg-gray-200 dark:bg-gray-700" :aria-label="t('admin.accounts.intelligence.sampleProgress', { index: sample.index, received: sample.received ?? '—', expected: sample.expected ?? '—' })" :aria-valuenow="sample.percent" :aria-valuemin="0" :aria-valuemax="100" :aria-valuetext="`${sample.received ?? '—'}/${sample.expected ?? '—'} · ${text(sample.state)}`">
          <span class="block h-full bg-emerald-500 transition-[width] duration-200" :style="{ width: `${sample.percent ?? 0}%` }" data-testid="intelligence-sample-fill" />
        </span>
        <span class="shrink-0 whitespace-nowrap tabular-nums" :title="sample.expected === undefined ? text('sampleCountWaiting') : undefined" data-testid="intelligence-sample-count">{{ sample.received ?? '—' }}/{{ sample.expected ?? '—' }}</span>
        <HelpTooltip v-if="compact && sample.failed" :content="sample.diagnostic" trigger="both" trigger-class="inline-flex shrink-0" width-class="w-64" constrain-to-viewport interactive>
          <template #trigger="{ expanded, tooltipId, toggle }"><button type="button" class="inline-flex min-h-6 min-w-6 items-center justify-center rounded text-amber-700 focus-visible:outline focus-visible:outline-2 focus-visible:outline-primary-500 dark:text-amber-400" :id="`${tooltipId}-trigger`" :aria-label="sample.label" aria-haspopup="dialog" :aria-controls="tooltipId" :aria-describedby="expanded ? tooltipId : undefined" :aria-expanded="expanded" data-intelligence-sample-popover data-testid="intelligence-sample-marker" @click.stop="toggle"><span aria-hidden="true">{{ sample.status === 'failed' ? '!' : '×' }}</span></button></template>
        </HelpTooltip>
        <span v-else-if="sample.failed" class="shrink-0 text-amber-700 dark:text-amber-400" aria-hidden="true" data-testid="intelligence-sample-marker">{{ sample.status === 'failed' ? '!' : '×' }}</span>
        <span v-else-if="sample.status === 'completed'" class="shrink-0 text-emerald-600" :aria-label="text('completed')">✓</span>
        <span v-else class="sr-only">{{ text(sample.state) }}</span>
      </component>
      <div v-if="!compact" class="mt-2 space-y-2 rounded-lg border border-gray-200 p-3 dark:border-dark-600">
        <p class="text-xs">{{ t('admin.accounts.intelligence.sample', { index: sample.index }) }} · {{ text(sample.state) }}<span v-if="sample.status === 'completed' && sample.valid !== undefined || sample.status === 'failed' && sample.reason === 'invalid_sample'" class="ml-2" data-testid="intelligence-sample-validity">{{ text(sample.status === 'completed' && sample.valid && sample.reason !== 'invalid_sample' ? 'validSample' : 'invalidSample') }}</span></p>
        <details data-testid="intelligence-question"><summary class="cursor-pointer text-xs font-medium">{{ text('prompt') }}</summary><pre class="max-h-40 overflow-auto whitespace-pre-wrap break-words text-xs" data-testid="intelligence-prompt">{{ sample.prompt || '—' }}</pre></details>
        <details><summary class="cursor-pointer text-xs font-medium">{{ text('answer') }}</summary><pre class="max-h-48 overflow-auto whitespace-pre-wrap break-words text-xs" data-testid="intelligence-answer">{{ sample.answer || '—' }}</pre></details>
        <p v-if="sample.target_count != null" class="text-xs">{{ text('lmDetector.targetCount') }}: {{ sample.target_count }}</p>
        <p v-if="sample.completion" class="text-xs">{{ text('lmDetector.sampleCompletion') }}: {{ text(`lmDetector.completion.${sample.completion}`) }}</p>
        <p v-if="sample.diagnostic" class="text-xs text-amber-700 dark:text-amber-400" data-testid="intelligence-sample-reason">{{ text('reason') }}: {{ sample.diagnostic }}</p>
      </div>
    </component>
  </div>
</template>
