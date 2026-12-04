<template>
  <component
    :is="hasEvidence ? 'details' : 'div'"
    class="min-w-0 rounded-lg border p-3"
    :class="isBusinessError
      ? 'border-red-200 bg-red-50/50 dark:border-red-900/70 dark:bg-red-950/20'
      : 'border-gray-200 bg-gray-50 dark:border-dark-600 dark:bg-dark-900'"
  >
    <component
      :is="hasEvidence ? 'summary' : 'header'"
      class="text-sm font-medium [overflow-wrap:anywhere]"
      :class="[isBusinessError ? 'text-red-900 dark:text-red-200' : 'text-gray-900 dark:text-gray-100', { 'cursor-pointer': hasEvidence }]"
    >
      <span>{{ t(isBusinessError ? 'admin.excelDashboard.errorNumber' : 'admin.excelDashboard.diagnosticNumber', { number }) }}</span>
      <code v-if="error.stage" class="ml-2">{{ error.stage }}</code>
      <code v-if="error.path" class="ml-2">{{ error.path }}</code>
      <template v-if="error.message">
        {{ '\n' }}<span class="mt-1 block whitespace-pre-wrap font-normal">{{ error.message }}</span>
      </template>
    </component>
    <EvidenceFields v-if="fields.length" class="mt-3" :fields="fields" />
    <div v-if="causes.length" class="mt-3 text-sm">
      <h5 class="text-gray-600 dark:text-gray-400">{{ t('admin.excelDashboard.fields.chain') }}</h5>
      <ol class="mt-1 list-decimal space-y-1 pl-6">
        <li v-for="(cause, index) in causes" :key="index">
          <pre class="max-h-64 overflow-auto whitespace-pre-wrap break-all rounded-lg bg-white p-2 font-mono text-xs leading-5 text-gray-900 dark:bg-dark-800 dark:text-gray-100">{{ cause }}</pre>
        </li>
      </ol>
    </div>
  </component>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import type { ErrorEvidence, JSONValue } from './api'
import EvidenceFields from './EvidenceFields.vue'

const props = defineProps<{ error: ErrorEvidence; number: number }>()
const { t } = useI18n()
const isBusinessError = computed(() => props.error.category === 'upstream' || props.error.category === 'response_parse')
const fields = computed(() => {
  const { error } = props
  const evidence: [string, JSONValue | undefined][] = [
    ['tool_name', error.tool_name], ['call_id', error.call_id], ['path', error.path], ['offset', error.offset],
    ['input', error.input], ['expected', error.expected], ['actual', error.actual], ['schema', error.schema]
  ]
  return evidence.filter(([, value]) => value !== undefined)
})
const causes = computed(() => props.error.chain?.filter((cause) => cause !== props.error.message) ?? [])
const hasEvidence = computed(() => fields.value.length > 0 || causes.value.length > 0)
</script>
