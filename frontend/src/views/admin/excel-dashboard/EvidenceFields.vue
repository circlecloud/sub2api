<template>
  <dl class="grid grid-cols-1 gap-x-3 gap-y-1 text-sm sm:grid-cols-[max-content_minmax(0,1fr)]">
    <template v-for="[key, value] in fields" :key="key">
      <template v-if="value !== undefined">
        <dt class="py-1 text-gray-600 dark:text-gray-400">{{ t(`admin.excelDashboard.fields.${key}`) }}</dt>
        <dd class="min-w-0 rounded-lg bg-white dark:bg-dark-800">
          <pre class="max-h-64 overflow-auto whitespace-pre-wrap break-all p-2 font-mono text-xs leading-5 text-gray-900 dark:text-gray-100">{{ typeof value === 'string' ? value : JSON.stringify(value, null, 2) }}</pre>
        </dd>
      </template>
    </template>
  </dl>
</template>

<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import type { JSONValue } from './api'

defineProps<{ fields: [string, JSONValue | undefined][] }>()
const { t } = useI18n()
</script>
