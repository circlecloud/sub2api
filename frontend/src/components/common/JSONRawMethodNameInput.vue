<template>
  <div>
    <textarea :id="inputId" :value="displayDraft" rows="1" autocomplete="off" :spellcheck="false" class="input resize-y font-mono text-sm" :aria-invalid="Boolean(error)" :aria-describedby="`${inputId}-error`" :data-testid="testId" @input="updateDraft(($event.target as HTMLTextAreaElement).value)" @compositionstart="composing = true" @compositionend="finishComposition" />
    <p :id="`${inputId}-error`" v-show="error" role="alert" class="mt-1 text-xs text-red-600 dark:text-red-400" data-testid="json-raw-method-name-error">{{ error }}</p>
  </div>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { preserveExcelJSONRawLineEndings } from '@/utils/openaiExcelJSONRawFields'

const props = defineProps<{ modelValue: string; inputId: string; testId: string; errorMessage?: string }>()
const emit = defineEmits<{ 'update:modelValue': [value: string] }>()
const { t } = useI18n()
const draft = ref(props.modelValue)
const displayDraft = computed(() => draft.value.replace(/\r\n?/g, '\n'))
const composing = ref(false)
const error = computed(() => props.errorMessage || '')
function resetDraft() {
  // The draft retains exact names independently of the textarea's LF-only display.
  draft.value = props.modelValue
  composing.value = false
}
watch(() => props.modelValue, value => {
  if (draft.value !== value) resetDraft()
}, { flush: 'sync' })
function updateDraft(value: string) {
  draft.value = preserveExcelJSONRawLineEndings(draft.value, value)
  if (!composing.value) emit('update:modelValue', draft.value)
}
function finishComposition(event: CompositionEvent) {
  composing.value = false
  updateDraft((event.target as HTMLTextAreaElement).value)
}
function validate() {
  if (composing.value) throw new Error(t('admin.settings.openaiExcel.jsonRawPendingField'))
  if (error.value) throw new Error(error.value)
}
defineExpose({ validate, getDraft: () => JSON.stringify([draft.value, composing.value]), resetDraft })
</script>
