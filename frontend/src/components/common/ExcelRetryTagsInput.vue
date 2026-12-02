<template>
  <div class="rounded-lg border border-gray-300 bg-white p-2 dark:border-dark-500 dark:bg-dark-700">
    <div class="flex flex-wrap items-center gap-2">
      <span v-for="(value, index) in values" :key="index" class="inline-flex items-center gap-1 rounded bg-gray-100 px-2 py-1 text-xs font-mono text-gray-700 dark:bg-dark-600 dark:text-gray-200">
        <span data-testid="retry-tag-value">{{ value }}</span>
        <button type="button" class="rounded-full px-1 hover:bg-gray-200 dark:hover:bg-dark-500" :aria-label="`${removeAriaLabel} ${value}`" data-testid="retry-tag-remove" @click="removeAt(index)">×</button>
      </span>
      <input ref="input" v-model="draft" type="text" :inputmode="kind === 'sse' ? 'text' : 'numeric'" class="min-w-[140px] flex-1 bg-transparent px-2 py-1 text-sm font-mono text-gray-900 outline-none dark:text-white" :placeholder="placeholder" :aria-label="inputAriaLabel" :aria-invalid="Boolean(error)" data-testid="retry-tags-input" @keydown="handleKeydown" @blur="commitDraft" @paste="handlePaste" />
    </div>
    <p v-if="error" role="alert" class="mt-2 text-xs text-red-600 dark:text-red-400">{{ error }}</p>
  </div>
</template>

<script lang="ts">
export type ExcelRetryTagKind = 'intervals' | 'status' | 'sse'

// Validate every item before deduplication; invalid configuration must never disappear.
/* eslint-disable no-redeclare -- TypeScript overload signatures share the implementation name. */
export function normalizeExcelRetryTags(value: unknown, kind: 'sse'): string[]
export function normalizeExcelRetryTags(value: unknown, kind: 'intervals' | 'status'): number[]
export function normalizeExcelRetryTags(value: unknown, kind: ExcelRetryTagKind): (string | number)[]
export function normalizeExcelRetryTags(value: unknown, kind: ExcelRetryTagKind): (string | number)[] {
  /* eslint-enable no-redeclare */
  const key = kind === 'intervals' ? 'invalidRetryIntervals' : kind === 'status' ? 'invalidRetryStatusCodes' : 'invalidRetrySseErrorCodes'
  const invalid = () => { throw new Error(key) }
  if (!Array.isArray(value)) return invalid()
  const normalized = value.map(item => {
    if (kind === 'sse') {
      if (typeof item !== 'string') return invalid()
      const code = item.trim()
      if ([...code].length < 1 || [...code].length > 128) return invalid()
      return code
    }
    if (typeof item !== 'number' || !Number.isInteger(item) || item < (kind === 'intervals' ? 1 : 400) || item > (kind === 'intervals' ? 300 : 599)) return invalid()
    return item
  })
  const result = kind === 'intervals' ? normalized : [...new Set(normalized)]
  if (result.length > (kind === 'intervals' ? 10 : 20)) return invalid()
  return result
}
</script>

<script setup lang="ts" generic="T extends string | number">
import { computed, ref, watchEffect } from 'vue'

const props = defineProps<{
  modelValue: T[]
  kind: ExcelRetryTagKind
  errorMessage: string
  placeholder?: string
  inputAriaLabel: string
  removeAriaLabel: string
}>()
const emit = defineEmits<{ 'update:modelValue': [value: T[]] }>()
const input = ref<HTMLInputElement | null>(null)
const draft = ref('')
const values = computed(() => Array.isArray(props.modelValue) ? props.modelValue : [])

function candidate(): (string | number)[] {
  if (draft.value === '') return normalizeExcelRetryTags(props.modelValue, props.kind)
  // SSE codes retain internal whitespace and case. Only comma/newline delimit codes.
  const parts = draft.value.trim().split(props.kind === 'sse' ? /[,，\n]/ : /[,，\s]+/)
  const additions = props.kind === 'sse' ? parts : parts.map(item => /^\d+$/.test(item) ? Number(item) : NaN)
  if (!Array.isArray(props.modelValue)) throw new Error(props.errorMessage)
  return normalizeExcelRetryTags([...props.modelValue, ...additions], props.kind)
}
const error = computed(() => {
  try { candidate(); return '' } catch { return props.errorMessage }
})
watchEffect(() => { input.value?.setCustomValidity(error.value) })

function commitDraft(): boolean {
  if (error.value) return false
  if (draft.value !== '') {
    emit('update:modelValue', candidate() as T[])
    draft.value = ''
  }
  return true
}
function validate() {
  if (!commitDraft()) throw new Error(props.errorMessage)
}
function removeAt(index: number) {
  emit('update:modelValue', values.value.filter((_, i) => i !== index))
}
function handlePaste(event: ClipboardEvent) {
  const text = event.clipboardData?.getData('text')
  if (!text) return
  event.preventDefault()
  const start = input.value?.selectionStart ?? draft.value.length
  const end = input.value?.selectionEnd ?? start
  draft.value = draft.value.slice(0, start) + text + draft.value.slice(end)
  commitDraft()
}
function handleKeydown(event: KeyboardEvent) {
  if (event.isComposing || !['Enter', 'Tab', ',', '，'].includes(event.key)) return
  if (event.key !== 'Tab') event.preventDefault()
  commitDraft()
}
defineExpose({ validate })
</script>
