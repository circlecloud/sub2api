<template>
  <div class="min-w-0 max-w-full break-words rounded-lg border border-gray-300 bg-white p-2 dark:border-dark-500 dark:bg-dark-700">
    <VueDraggable
      v-model="orderedValues"
      :animation="180"
      :disabled="disabled || modelValue.length < 2"
      draggable=".json-raw-tag"
      handle=".json-raw-tag-drag-handle"
      class="flex min-w-0 flex-wrap items-center gap-2"
    >
      <span v-for="(value, index) in modelValue" :key="value" class="json-raw-tag inline-flex min-w-0 max-w-full items-center gap-1 rounded bg-gray-100 px-2 py-1 text-xs font-mono text-gray-700 dark:bg-dark-600 dark:text-gray-200">
        <span class="json-raw-tag-drag-handle flex h-6 w-6 shrink-0 touch-none select-none items-center justify-center text-gray-400" :class="disabled || modelValue.length < 2 ? 'cursor-not-allowed' : 'cursor-grab active:cursor-grabbing'" :title="t('keys.dragGroup')" aria-hidden="true">
          <svg class="h-3 w-3" viewBox="0 0 20 20" fill="currentColor">
            <path d="M7 2a2 2 0 1 0 0 4 2 2 0 0 0 0-4zM13 2a2 2 0 1 0 0 4 2 2 0 0 0 0-4zM7 8a2 2 0 1 0 0 4 2 2 0 0 0 0-4zM13 8a2 2 0 1 0 0 4 2 2 0 0 0 0-4zM7 14a2 2 0 1 0 0 4 2 2 0 0 0 0-4zM13 14a2 2 0 1 0 0 4 2 2 0 0 0 0-4z" />
          </svg>
        </span>
        <span class="min-w-0 whitespace-pre-wrap break-all" data-testid="json-raw-tag-value">{{ excelJSONRawTagLabel(value) }}</span>
        <button type="button" class="shrink-0 rounded-full px-1 hover:bg-gray-200 dark:hover:bg-dark-500" :disabled="disabled" :aria-label="`${t('common.delete')} ${value}`" data-testid="json-raw-tag-remove" @click="removeAt(index)">×</button>
      </span>
      <input :id="inputId" ref="input" v-model="draft" type="text" autocomplete="off" :spellcheck="false" :disabled="disabled" class="min-w-0 max-w-full flex-1 basis-40 bg-transparent px-2 py-1 text-sm font-mono text-gray-900 outline-none dark:text-white" :placeholder="t('admin.settings.openaiExcel.jsonRawFieldPlaceholder')" :aria-label="inputAriaLabel" :aria-invalid="Boolean(error)" :aria-describedby="`${inputId}-error`" data-testid="json-raw-tags-input" @keydown="handleKeydown" @compositionstart="composing = true" @compositionend="composing = false" />
      <button type="button" class="btn btn-secondary px-2 py-1 text-xs" :disabled="disabled || draft === ''" data-testid="json-raw-tag-add" @click="commitDraft">{{ t('common.add') }}</button>
    </VueDraggable>
    <p :id="`${inputId}-error`" v-show="error" role="alert" class="mt-2 text-xs text-red-600 dark:text-red-400" data-testid="json-raw-tags-error">{{ error }}</p>
  </div>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { VueDraggable } from 'vue-draggable-plus'
import type { OpenAIExcelJSONRawFieldGroups } from '@/api/admin/settings'
import { cloneExcelJSONRawGroups, excelJSONRawTagLabel, validateExcelJSONRawGroups, type ExcelJSONRawFieldGroup } from '@/utils/openaiExcelJSONRawFields'

const props = defineProps<{
  modelValue: string[]
  groups: OpenAIExcelJSONRawFieldGroups
  group: ExcelJSONRawFieldGroup
  inputId: string
  inputAriaLabel: string
  disabled?: boolean
}>()
const emit = defineEmits<{ 'update:modelValue': [value: string[]] }>()
const { t } = useI18n()
const input = ref<HTMLInputElement | null>(null)
const draft = ref('')
const attempted = ref(false)
const composing = ref(false)
const orderedValues = computed({
  get: () => [...props.modelValue],
  set: (values: string[]) => {
    if (props.disabled || values.length !== props.modelValue.length || new Set(values).size !== values.length || values.some(value => !props.modelValue.includes(value))) return
    emit('update:modelValue', [...values])
  },
})

function candidate() {
  return validateExcelJSONRawGroups({
    ...cloneExcelJSONRawGroups(props.groups),
    [props.group]: draft.value === '' ? [...props.modelValue] : [...props.modelValue, draft.value],
  })
}
const error = computed(() => {
  try { candidate() } catch (error) { return t(`admin.settings.openaiExcel.${error instanceof Error ? error.message : 'jsonRawInvalidField'}`) }
  return attempted.value && (draft.value !== '' || composing.value) ? t('admin.settings.openaiExcel.jsonRawPendingField') : ''
})
watch(draft, () => { attempted.value = false })

function commitDraft() {
  if (props.disabled) return
  attempted.value = true
  if (draft.value === '' || composing.value) return
  try {
    const groups = candidate()
    emit('update:modelValue', groups[props.group])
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
  emit('update:modelValue', props.modelValue.filter((_, i) => i !== index))
}
function handleKeydown(event: KeyboardEvent) {
  if (props.disabled || event.isComposing || composing.value || event.keyCode === 229) return
  if (event.key === 'Enter' || event.key === 'Tab') {
    if (event.key === 'Enter') event.preventDefault()
    commitDraft()
  } else if (event.key === 'Backspace' && draft.value === '' && props.modelValue.length > 0) {
    event.preventDefault()
    removeAt(props.modelValue.length - 1)
  }
}
function resetDraft() { draft.value = ''; attempted.value = false; composing.value = false }
defineExpose({ validate, getDraft: () => draft.value !== '' || composing.value ? JSON.stringify([draft.value, composing.value]) : '', resetDraft })
</script>
