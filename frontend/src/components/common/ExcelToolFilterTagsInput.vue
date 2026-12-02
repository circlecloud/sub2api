<template>
  <div class="min-w-0 max-w-full rounded-lg border border-gray-300 bg-white p-2 dark:border-dark-500 dark:bg-dark-700" :class="{ 'opacity-50': disabled }">
    <div class="flex min-w-0 flex-wrap items-center gap-2">
      <span v-for="(value, index) in values" :key="index" class="inline-flex min-w-0 max-w-full items-center gap-1 rounded bg-gray-100 px-2 py-1 text-xs font-mono text-gray-700 dark:bg-dark-600 dark:text-gray-200">
        <span class="min-w-0 break-all" data-testid="tool-filter-tag-value">{{ value }}</span>
        <button type="button" class="shrink-0 rounded-full px-1 hover:bg-gray-200 dark:hover:bg-dark-500" :disabled="disabled" :aria-label="`${t('common.delete')} ${value}`" data-testid="tool-filter-tag-remove" @click="removeAt(index)">×</button>
      </span>
      <input :id="inputId" ref="input" v-model="draft" type="text" autocomplete="off" :spellcheck="false" :disabled="disabled" class="min-w-0 max-w-full flex-1 basis-40 bg-transparent px-2 py-1 text-sm font-mono text-gray-900 outline-none dark:text-white" :placeholder="t('admin.settings.openaiExcel.toolFilterNamesPlaceholder')" :aria-label="inputAriaLabel" :aria-invalid="Boolean(error)" :aria-describedby="`${inputId}-error`" data-testid="openai-excel-tool-filter-names" @keydown="handleKeydown" @paste="handlePaste" @compositionstart="composing = true" @compositionend="composing = false" />
      <button type="button" class="btn btn-secondary px-2 py-1 text-xs" :disabled="disabled || draft === ''" data-testid="tool-filter-tag-add" @click="commitDraft">{{ t('common.add') }}</button>
    </div>
    <p :id="`${inputId}-error`" v-show="error" role="alert" class="mt-2 text-xs text-red-600 dark:text-red-400" data-testid="openai-excel-tool-filter-error">{{ error }}</p>
  </div>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import type { OpenAIExcelToolFilter } from '@/api/admin/settings'
import { excelToolFilterFromDraft } from '@/utils/openaiExcelToolFilter'

const props = defineProps<{
  modelValue: string
  mode: OpenAIExcelToolFilter['mode']
  inputId: string
  inputAriaLabel: string
  disabled?: boolean
}>()
const emit = defineEmits<{ 'update:modelValue': [value: string] }>()
const { t } = useI18n()
const input = ref<HTMLInputElement | null>(null)
const draft = ref('')
const composing = ref(false)
const attempted = ref(false)
const values = computed(() => {
  try { return excelToolFilterFromDraft(props.mode, props.modelValue).names }
  catch { return props.modelValue.split(/\r\n?|\n/u).filter(name => name !== '') }
})
function candidate() {
  return excelToolFilterFromDraft(props.mode, `${props.modelValue}\n${draft.value.replace(/[,，]/gu, '\n')}`)
}
const error = computed(() => {
  try { candidate() }
  catch (error) { return t(`admin.settings.openaiExcel.${error instanceof Error ? error.message : 'toolFilterInvalidConfig'}`) }
  return attempted.value && (draft.value !== '' || composing.value) ? t('admin.settings.openaiExcel.toolFilterPendingName') : ''
})
watch(draft, () => { attempted.value = false })

function commitDraft() {
  if (props.disabled) return
  attempted.value = true
  if (draft.value === '' || composing.value) return
  try {
    const config = candidate()
    emit('update:modelValue', config.names.join('\n'))
    draft.value = ''
    attempted.value = false
  } catch { input.value?.focus() }
}
function validate() {
  attempted.value = true
  if (error.value) throw new Error(error.value)
}
function removeAt(index: number) {
  if (props.disabled) return
  emit('update:modelValue', values.value.filter((_, i) => i !== index).join('\n'))
}
function handleKeydown(event: KeyboardEvent) {
  if (props.disabled || event.isComposing || composing.value || event.keyCode === 229) return
  if (event.key === 'Enter' || event.key === 'Tab') {
    if (event.key === 'Enter') event.preventDefault()
    commitDraft()
  } else if (event.key === 'Backspace' && draft.value === '' && values.value.length > 0) {
    event.preventDefault()
    removeAt(values.value.length - 1)
  }
}
function handlePaste(event: ClipboardEvent) {
  if (props.disabled || composing.value) return
  const text = event.clipboardData?.getData('text')
  if (!text) return
  event.preventDefault()
  const start = input.value?.selectionStart ?? draft.value.length
  const end = input.value?.selectionEnd ?? start
  // Keep batch separators visible even when validation rejects the entire paste.
  draft.value = draft.value.slice(0, start) + text.replace(/\r\n?|\n/gu, ',') + draft.value.slice(end)
  commitDraft()
}
defineExpose({ validate, getDraft: () => draft.value !== '' || composing.value ? JSON.stringify([draft.value, composing.value]) : '' })
</script>
