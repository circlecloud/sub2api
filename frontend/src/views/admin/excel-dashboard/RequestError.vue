<template>
  <details
    class="rounded-lg border p-3"
    :class="isBusinessError
      ? 'border-red-200 bg-red-50/50 dark:border-red-900/70 dark:bg-red-950/20'
      : 'border-gray-200 bg-gray-50 dark:border-dark-600 dark:bg-dark-900'"
  >
    <summary
      class="cursor-pointer break-words text-sm font-medium"
      :class="isBusinessError ? 'text-red-900 dark:text-red-200' : 'text-gray-900 dark:text-gray-100'"
    >
      <span>{{ t(isBusinessError ? 'admin.excelDashboard.errorNumber' : 'admin.excelDashboard.diagnosticNumber', { number }) }}</span>
      <span v-if="error.stage" class="ml-2 font-mono">{{ error.stage }}</span>
      <span v-if="error.path" class="ml-2 font-mono">{{ error.path }}</span>
      <span v-if="error.message" class="ml-2 font-normal">{{ error.message.slice(0, 180) }}{{ error.message.length > 180 ? '…' : '' }}</span>
    </summary>
    <EvidenceFields
      class="mt-3"
      :fields="[
        ['message', error.message], ['tool_name', error.tool_name], ['call_id', error.call_id], ['path', error.path], ['offset', error.offset],
        ['input', error.input], ['expected', error.expected], ['actual', error.actual], ['schema', error.schema]
      ]"
    />
    <div v-if="error.chain?.length" class="mt-3 text-sm">
      <h5 class="text-gray-600 dark:text-gray-400">{{ t('admin.excelDashboard.fields.chain') }}</h5>
      <ol class="mt-1 list-decimal space-y-1 pl-6">
        <li v-for="(cause, index) in error.chain" :key="index">
          <pre class="max-h-64 overflow-auto whitespace-pre-wrap break-all rounded-lg bg-white p-2 font-mono text-xs leading-5 text-gray-900 dark:bg-dark-800 dark:text-gray-100">{{ cause }}</pre>
        </li>
      </ol>
    </div>
  </details>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import type { ErrorEvidence } from './api'
import EvidenceFields from './EvidenceFields.vue'

const props = defineProps<{ error: ErrorEvidence; number: number }>()
const { t } = useI18n()
const isBusinessError = computed(() => props.error.category === 'upstream' || props.error.category === 'response_parse')
</script>
