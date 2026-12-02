<template>
  <HelpTooltip width-class="w-80">
    <template #trigger>
      <span
        class="redeem-quota-tooltip-trigger inline-flex h-4 w-4 cursor-help items-center justify-center rounded-full text-gray-400 transition-colors hover:bg-primary-50 hover:text-primary-600 dark:text-gray-500 dark:hover:bg-primary-500/10 dark:hover:text-primary-300"
        :aria-label="t('redeem.quotaEventTooltip.ariaLabel')"
      >
        <Icon name="infoCircle" size="sm" :stroke-width="1.8" />
      </span>
    </template>

    <dl class="space-y-1.5 text-left text-xs">
      <template v-for="row in detailRows" :key="row.label">
        <div class="grid grid-cols-[5.5rem_minmax(0,1fr)] gap-2">
          <dt class="text-gray-400">{{ row.label }}</dt>
          <dd class="min-w-0 whitespace-normal break-words text-gray-100">{{ row.value }}</dd>
        </div>
      </template>
    </dl>
  </HelpTooltip>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import Icon from '@/components/icons/Icon.vue'
import {
  parseRedeemDurationAdjustmentNote,
  parseRedeemQuotaNote,
  type ParsedRedeemDurationAdjustmentNote,
  type ParsedRedeemQuotaNote,
  type RedeemResetDimension,
} from '@/utils/redeemNotes'

const props = defineProps<{
  type: 'quota_reset' | 'subscription_deduct' | 'system_concurrency' | 'subscription'
  notes?: string | null
  value?: number
  validityDays?: number
  groupName?: string | null
}>()

const { t } = useI18n()

interface DetailRow {
  label: string
  value: string
}

const parsedNote = computed(() => parseRedeemQuotaNote(props.notes))
const parsedDurationAdjustmentNote = computed(() => parseRedeemDurationAdjustmentNote(props.notes))

const resetLabels: Record<RedeemResetDimension, string> = {
  daily: 'redeem.quotaEventTooltip.daily',
  weekly: 'redeem.quotaEventTooltip.weekly',
  monthly: 'redeem.quotaEventTooltip.monthly',
}

function present(value: unknown): value is string | number {
  return value !== undefined && value !== null && value !== ''
}

function addRow(rows: DetailRow[], labelKey: string, value: unknown) {
  if (!present(value)) return
  rows.push({ label: t(labelKey), value: String(value) })
}

function appendUnit(value: string, unit: string) {
  return `${value}${unit.startsWith(' ') ? '' : ' '}${unit}`
}

function formatDays(days?: number) {
  if (typeof days !== 'number' || Number.isNaN(days)) return undefined
  return t('redeem.subscriptionDays', { days: Math.abs(days) })
}

function formatDuration(days?: number, signed = false) {
  if (typeof days !== 'number' || Number.isNaN(days)) return undefined
  const sign = signed && days > 0 ? '+' : days < 0 ? '-' : ''
  const totalHours = Math.round(Math.abs(days) * 24)
  const wholeDays = Math.floor(totalHours / 24)
  const hours = totalHours % 24
  if (wholeDays > 0 && hours > 0) {
    return `${appendUnit(`${sign}${wholeDays}`, t('redeem.days'))} ${appendUnit(String(hours), t('redeem.hours'))}`
  }
  if (wholeDays > 0) return appendUnit(`${sign}${wholeDays}`, t('redeem.days'))
  if (hours > 0) return appendUnit(`${sign}${hours}`, t('redeem.hours'))
  return appendUnit(`${sign}0`, t('redeem.hours'))
}

function formatSignedDays(days?: number) {
  return formatDuration(days, true)
}

function fallbackDurationDays() {
  if (typeof props.validityDays === 'number' && props.validityDays !== 0) return props.validityDays
  if (typeof props.value === 'number') return props.value
  return undefined
}

function fallbackValidityDays() {
  if (typeof props.validityDays === 'number' && props.validityDays !== 0) return Math.abs(props.validityDays)
  return undefined
}

function fallbackDeductDays() {
  return fallbackValidityDays() ?? (typeof props.value === 'number' ? Math.abs(props.value) : undefined)
}

function quotaResetDays(note: ParsedRedeemQuotaNote) {
  return note.consumed_days ?? fallbackValidityDays()
}

function subscriptionDeductDays(note: ParsedRedeemQuotaNote) {
  return note.deducted_days ?? fallbackDeductDays()
}

function formatResetDimensions(resets?: RedeemResetDimension[]) {
  if (!resets?.length) return undefined
  return resets.map((reset) => t(resetLabels[reset])).join(' / ')
}

function padDatePart(value: number) {
  return String(value).padStart(2, '0')
}

function formatDateTime(value?: string) {
  if (!value) return undefined
  const date = new Date(value)
  if (Number.isNaN(date.getTime())) return value
  if (date.getUTCFullYear() <= 1) return undefined
  return `${date.getUTCFullYear()}-${padDatePart(date.getUTCMonth() + 1)}-${padDatePart(date.getUTCDate())} ${padDatePart(date.getUTCHours())}:${padDatePart(date.getUTCMinutes())}`
}

function addExpiryRows(rows: DetailRow[], note: Pick<ParsedRedeemQuotaNote, 'previous_expires_at' | 'new_expires_at'>) {
  addRow(rows, 'redeem.quotaEventTooltip.previousExpiresAt', formatDateTime(note.previous_expires_at))
  addRow(rows, 'redeem.quotaEventTooltip.newExpiresAt', formatDateTime(note.new_expires_at))
}

function formatReason(reason?: string) {
  if (!reason) return undefined
  if (reason === 'quota_reset') return t('redeem.quotaEventTooltip.reasonQuotaReset')
  return reason
}

function resolveQuotaEventGroupName(note: ParsedRedeemQuotaNote) {
  return note.group_name || props.groupName || undefined
}

function buildQuotaResetRows(note: ParsedRedeemQuotaNote) {
  const rows: DetailRow[] = []
  addRow(rows, 'redeem.quotaEventTooltip.plan', note.plan_name)
  addRow(rows, 'redeem.quotaEventTooltip.group', resolveQuotaEventGroupName(note))
  addRow(rows, 'redeem.quotaEventTooltip.consumedDays', formatDays(quotaResetDays(note)))
  addRow(rows, 'redeem.quotaEventTooltip.resetDimension', formatResetDimensions(note.resets))
  addExpiryRows(rows, note)
  addRow(rows, 'redeem.quotaEventTooltip.occurredAt', formatDateTime(note.occurred_at))
  return rows
}

function buildSubscriptionDeductRows(note: ParsedRedeemQuotaNote) {
  const rows: DetailRow[] = []
  addRow(rows, 'redeem.quotaEventTooltip.reason', formatReason(note.reason))
  addRow(rows, 'redeem.quotaEventTooltip.plan', note.plan_name)
  addRow(rows, 'redeem.quotaEventTooltip.group', resolveQuotaEventGroupName(note))
  addRow(rows, 'redeem.quotaEventTooltip.deductedDays', formatDuration(subscriptionDeductDays(note)))
  addExpiryRows(rows, note)
  addRow(rows, 'redeem.quotaEventTooltip.relatedReset', formatResetDimensions(note.resets))
  addRow(rows, 'redeem.quotaEventTooltip.occurredAt', formatDateTime(note.occurred_at))
  return rows
}

function buildSubscriptionDurationRows() {
  const rows: DetailRow[] = []
  addRow(rows, 'redeem.quotaEventTooltip.group', props.groupName)
  addRow(rows, 'redeem.quotaEventTooltip.durationChange', formatSignedDays(fallbackDurationDays()))
  addRow(rows, 'redeem.quotaEventTooltip.notes', props.notes)
  return rows
}

function buildSubscriptionDurationAdjustmentRows(note: ParsedRedeemDurationAdjustmentNote) {
  const rows: DetailRow[] = []
  addRow(rows, 'redeem.quotaEventTooltip.group', props.groupName)
  addRow(rows, 'redeem.quotaEventTooltip.durationChange', formatSignedDays(note.adjusted_days ?? fallbackDurationDays()))
  addExpiryRows(rows, note)
  addRow(rows, 'redeem.quotaEventTooltip.occurredAt', formatDateTime(note.occurred_at))
  return rows
}

function buildSubscriptionCompensationRows(note: ParsedRedeemQuotaNote) {
  const rows: DetailRow[] = []
  addRow(rows, 'redeem.quotaEventTooltip.reason', formatReason(note.reason))
  addRow(rows, 'redeem.quotaEventTooltip.plan', note.plan_name)
  addRow(rows, 'redeem.quotaEventTooltip.group', resolveQuotaEventGroupName(note))
  addRow(rows, 'redeem.quotaEventTooltip.compensationDays', formatDuration(note.compensation_days))
  addExpiryRows(rows, note)
  addRow(rows, 'redeem.quotaEventTooltip.relatedReset', formatResetDimensions(note.resets))
  addRow(rows, 'redeem.quotaEventTooltip.occurredAt', formatDateTime(note.occurred_at))
  return rows
}

const detailRows = computed<DetailRow[]>(() => {
  const note = parsedNote.value
  if (note?.event === 'subscription_compensation') return buildSubscriptionCompensationRows(note)
  if (props.type === 'subscription' || props.type === 'subscription_deduct') {
    const durationAdjustmentNote = parsedDurationAdjustmentNote.value
    if (durationAdjustmentNote) return buildSubscriptionDurationAdjustmentRows(durationAdjustmentNote)
  }
  if (props.type === 'subscription') return buildSubscriptionDurationRows()

  if (!note) {
    return props.notes
      ? [{ label: t('redeem.quotaEventTooltip.notes'), value: props.notes }]
      : []
  }

  if (props.type === 'subscription_deduct') return buildSubscriptionDeductRows(note)
  return buildQuotaResetRows(note)
})
</script>
