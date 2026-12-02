<template>
  <div class="space-y-1 text-xs" data-testid="firefly-adobe-usage">
    <div v-if="usage?.plan_cap" class="font-medium">{{ usage.plan_cap }}</div>
    <div class="flex flex-wrap gap-2">
      <span v-for="key in creditKeys" :key="key">{{ t(`admin.accounts.firefly.${key}`) }}: {{ number(usage?.[key]) }}</span>
    </div>
    <div v-if="usage?.used_percent != null" class="flex items-center gap-2">
      <div class="h-1.5 w-24 overflow-hidden rounded-full bg-gray-200 dark:bg-gray-700"><div class="h-full bg-amber-500" :style="{ width: `${Math.min(100, Math.max(0, usage.used_percent))}%` }" data-testid="firefly-progress" /></div>
      <span>{{ usage.used_percent }}%</span>
    </div>
    <div v-for="(pool, index) in usage?.credit_pools ?? []" :key="index" class="text-gray-500 dark:text-gray-400">
      {{ pool.name }} · <span v-for="key in creditKeys" :key="key" class="mr-2">{{ t(`admin.accounts.firefly.${key}`) }}: {{ number(pool[key]) }}</span>
    </div>
    <div>{{ t('admin.accounts.firefly.availableUntil') }}: {{ date(usage?.available_until) }}</div>
    <div>{{ t('admin.accounts.firefly.resetsAt') }}: {{ date(usage?.resets_at) }}</div>
    <div :title="date(usage?.updated_at)">{{ t('admin.accounts.firefly.updatedAt') }}: {{ relativeUpdated }}</div>
    <div v-if="usage?.attempted_at">{{ t('admin.accounts.firefly.attemptedAt') }}: {{ date(usage.attempted_at) }}</div>
    <div v-if="requestFailed" class="text-amber-600 dark:text-amber-400" data-testid="firefly-request-error">{{ t('admin.accounts.firefly.refreshFailed') }}</div>
    <div v-if="usage?.stale || (requestFailed && usage)" class="text-amber-600 dark:text-amber-400">{{ t('admin.accounts.firefly.stale') }}</div>
    <div v-if="usage?.needs_reauth" class="text-red-600 dark:text-red-400">{{ t('admin.accounts.firefly.needsReauth') }}</div>
    <div v-if="usage?.error || usage?.error_code" class="text-amber-600 dark:text-amber-400">{{ usage.error || usage.error_code }}</div>
    <button type="button" class="rounded px-1.5 py-0.5 text-xs text-blue-600 hover:bg-blue-50 disabled:opacity-50 dark:text-blue-400 dark:hover:bg-blue-900/30" :disabled="loading || !active" data-testid="firefly-refresh" @click="$emit('refresh')">{{ t('admin.accounts.usageWindow.activeQuery') }}</button>
  </div>
</template>
<script lang="ts">
import { ref } from 'vue'
const minuteNow = ref(Date.now())
let minuteTimer: ReturnType<typeof setInterval> | undefined
let subscribers = 0
</script>
<script setup lang="ts">
import { computed, onMounted, onUnmounted } from 'vue'
import { useI18n } from 'vue-i18n'
import type { FireFlyAdobeUsage } from '@/types'
const props = defineProps<{ usage?: FireFlyAdobeUsage | null; loading?: boolean; requestFailed?: boolean; active: boolean }>()
defineEmits<{ refresh: [] }>()
const { t, locale } = useI18n()
const creditKeys = ['total', 'used', 'available'] as const
const number = (value: number | null | undefined) => value == null ? t('admin.accounts.firefly.unknown') : value.toLocaleString(locale.value)
const date = (value: string | null | undefined) => value && Number.isFinite(Date.parse(value)) ? new Date(value).toLocaleString(locale.value) : t('admin.accounts.firefly.unknown')
const relativeUpdated = computed(() => {
  const value = props.usage?.updated_at
  if (!value || !Number.isFinite(Date.parse(value))) return t('admin.accounts.firefly.unknown')
  return t('admin.accounts.firefly.minutesAgo', { count: Math.max(0, Math.floor((minuteNow.value - Date.parse(value)) / 60000)) })
})
onMounted(() => {
  if (subscribers++ === 0) {
    minuteNow.value = Date.now()
    minuteTimer = setInterval(() => { minuteNow.value = Date.now() }, 60000)
  }
})
onUnmounted(() => {
  if (--subscribers === 0) { clearInterval(minuteTimer); minuteTimer = undefined }
})
</script>
