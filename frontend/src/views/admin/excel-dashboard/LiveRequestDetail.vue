<template>
  <section class="min-w-0 space-y-4" :aria-busy="connection === 'connecting'">
    <header class="flex flex-wrap items-baseline gap-x-3 gap-y-1">
      <h2 class="text-base font-semibold text-gray-900 dark:text-white">{{ t('admin.excelDashboard.live.output') }}</h2>
      <code v-if="snapshot" class="text-xs text-gray-600 [overflow-wrap:anywhere] dark:text-gray-300">
        {{ snapshot.summary.request_id || snapshot.summary.id }}
      </code>
    </header>

    <div v-if="connection !== 'connected'" class="flex flex-wrap items-center gap-2">
      <p :role="connection === 'forbidden' || connection === 'failed' || connection === 'unavailable' ? 'alert' : 'status'" class="text-sm text-gray-600 dark:text-gray-300">
        {{ t(`admin.excelDashboard.live.${connection}`) }}
      </p>
      <button v-if="connection === 'failed'" type="button" class="btn btn-secondary btn-sm" @click="emit('retry')">
        {{ t('admin.excelDashboard.live.retry') }}
      </button>
    </div>
    <p v-if="snapshot?.truncated" role="status" class="text-sm text-amber-800 dark:text-amber-200">
      {{ t('admin.excelDashboard.live.truncated') }}
    </p>
    <p v-if="connection === 'connected' && !snapshot?.truncated && !items.length" role="status" class="text-sm text-gray-600 dark:text-gray-300">
      {{ t('admin.excelDashboard.live.waiting') }}
    </p>

    <article v-for="(item, index) in items" :key="index" class="min-w-0 space-y-2 rounded-lg border border-gray-200 bg-gray-50 p-4 dark:border-dark-600 dark:bg-dark-900">
      <header class="flex flex-wrap items-baseline gap-x-2 gap-y-1">
        <h3 class="font-semibold text-gray-900 dark:text-white">{{ t(`admin.excelDashboard.finalResponse.${item.kind}`) }}</h3>
        <code v-if="item.kind === 'tool' && item.name" class="text-sm text-teal-700 [overflow-wrap:anywhere] dark:text-teal-200">{{ item.name }}</code>
        <code v-if="item.kind === 'tool' && item.callId" class="text-xs text-gray-600 [overflow-wrap:anywhere] dark:text-gray-300">{{ item.callId }}</code>
      </header>
      <pre v-if="item.kind === 'tool' && item.arguments" class="max-h-64 overflow-auto whitespace-pre-wrap text-sm [overflow-wrap:anywhere]" tabindex="0">{{ item.arguments }}</pre>
      <p v-else-if="item.kind !== 'tool'" class="whitespace-pre-wrap text-sm leading-6 [overflow-wrap:anywhere]">{{ item.text }}</p>
    </article>
  </section>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { parseFinalResponse } from './finalResponse'
import type { LiveConnection, LiveRequestSnapshot } from './live'

const props = defineProps<{ connection: LiveConnection | 'ended'; snapshot: LiveRequestSnapshot | null }>()
const emit = defineEmits<{ retry: [] }>()
const { t } = useI18n()
const text = computed(() => props.snapshot?.text ?? '')
const contentType = computed(() => props.snapshot?.content_type)
const truncated = computed(() => props.snapshot?.truncated)
const items = computed(() => parseFinalResponse(text.value, contentType.value, { truncated: truncated.value }).items)
</script>
