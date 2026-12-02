<template>
  <section class="card min-w-0 overflow-hidden" :aria-labelledby="titleId" data-testid="excel-dashboard-live-panel">
    <header class="flex flex-wrap items-center justify-between gap-x-4 gap-y-1 px-3 py-2.5 sm:px-4">
      <div class="flex min-w-0 flex-wrap items-center gap-x-2.5 gap-y-1">
        <h2 :id="titleId" class="text-sm font-semibold text-gray-900 dark:text-gray-100">{{ t('admin.excelDashboard.views.live') }}</h2>
        <p v-if="list" class="text-xs tabular-nums text-gray-600 dark:text-gray-300" data-testid="excel-dashboard-live-count">
          {{ list.items.length < list.total
            ? t('admin.excelDashboard.live.range', { shown: list.items.length, total: list.total })
            : t('admin.excelDashboard.live.count', { total: list.total }) }}
        </p>
      </div>
      <div class="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1">
        <p
          :role="connection === 'forbidden' || connection === 'failed' ? 'alert' : 'status'"
          class="flex items-center gap-1.5 text-xs"
          :class="connection === 'connected' ? 'text-green-700 dark:text-green-300' : 'text-gray-600 dark:text-gray-300'"
        >
          <span v-if="connection === 'connected'" class="h-1.5 w-1.5 shrink-0 rounded-full bg-current" aria-hidden="true"></span>
          {{ t(`admin.excelDashboard.live.${connection}`) }}
        </p>
        <button v-if="connection === 'failed'" type="button" class="btn btn-secondary btn-sm" @click="retry++">
          {{ t('admin.excelDashboard.live.retry') }}
        </button>
      </div>
    </header>

    <div v-if="list?.items.length" class="live-scroll table-wrapper border-t border-gray-200 dark:border-dark-700" tabindex="0" role="group" :aria-labelledby="titleId" data-testid="excel-dashboard-live-scroll">
      <table class="text-left text-xs">
        <thead class="sticky top-0 z-10 bg-gray-50 text-gray-600 dark:bg-dark-800 dark:text-gray-300">
          <tr>
            <th
              v-for="column in columns"
              :key="column.key"
              :data-column-key="column.key"
              scope="col"
              class="py-1.5 font-medium"
              :class="column.class"
            >{{ column.label }}</th>
          </tr>
        </thead>
        <tbody class="divide-y divide-gray-100 dark:divide-dark-700">
          <tr
            v-for="row in list.items"
            :key="row.id"
            :data-row-id="row.id"
            class="cursor-pointer text-gray-700 hover:bg-gray-50 dark:text-gray-200 dark:hover:bg-dark-800"
            @click="select(row.id)"
          >
            <td v-for="column in columns" :key="column.key" class="py-1.5">
              <RequestTableCell
                :row="row"
                :column="column.key"
                :now="column.key === 'duration' ? now : undefined"
                @select="select"
                @copy="copyToClipboard"
              />
            </td>
          </tr>
        </tbody>
      </table>
    </div>
    <p v-else-if="connection === 'connected'" class="px-3 pb-2.5 text-xs text-gray-600 dark:text-gray-300 sm:px-4">
      {{ t('admin.excelDashboard.live.empty') }}
    </p>
  </section>
</template>

<script setup lang="ts">
import { ref, shallowRef, useId, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useClipboard } from '@/composables/useClipboard'
import RequestTableCell from './RequestTableCell.vue'
import type { RequestColumn } from './columns'
import { watchLiveRequests, type LiveConnection, type LiveRequestsSnapshot } from './live'

defineProps<{ columns: RequestColumn[] }>()
const emit = defineEmits<{ select: [id: string]; departed: [ids: string[]]; forbidden: [] }>()
const { locale, t } = useI18n()
const { copyToClipboard } = useClipboard()
const titleId = useId()
const list = shallowRef<LiveRequestsSnapshot | null>(null)
const connection = ref<LiveConnection>('connecting')
const retry = ref(0)
const now = ref(Date.now())

function select(id: string) {
  if (list.value?.items.some((row) => row.id === id)) emit('select', id)
}

watch(retry, (_value, _previous, onCleanup) => {
  list.value = null
  connection.value = 'connecting'
  const controller = new AbortController()
  const { signal } = controller
  onCleanup(() => controller.abort())
  void watchLiveRequests({
    signal,
    locale: locale.value,
    onConnection(state) {
      if (signal.aborted) return
      if (state === 'forbidden' || state === 'unavailable') list.value = null
      if (state === 'forbidden') emit('forbidden')
      connection.value = state === 'unavailable' ? 'failed' : state
    },
    onSnapshot(snapshot) {
      if (signal.aborted) return
      const previous = list.value
      list.value = snapshot
      // The first frame after connecting establishes a new baseline. A capped list can omit active rows.
      if (connection.value !== 'connected' || !previous || snapshot.items.length < snapshot.total) return
      const activeIds = new Set(snapshot.items.map((row) => row.id))
      const departed = previous.items.filter((row) => !activeIds.has(row.id)).map((row) => row.id)
      if (departed.length) emit('departed', departed)
    }
  })
}, { immediate: true })

watch(() => connection.value === 'connected' && Boolean(list.value?.items.length), (ticking, _previous, onCleanup) => {
  if (!ticking) return
  now.value = Date.now()
  const timer = window.setInterval(() => { now.value = Date.now() }, 1000)
  onCleanup(() => window.clearInterval(timer))
})
</script>

<style scoped>
.live-scroll {
  max-height: min(8rem, 25dvh);
  overflow-y: auto;
  overflow-x: auto;
  overscroll-behavior: contain;
}

.live-scroll :deep(time) {
  font-size: 0.75rem;
  line-height: 1rem;
}

@media (min-width: 768px) {
  .live-scroll {
    scrollbar-gutter: stable;
  }
}

@media (min-width: 1024px) {
  .live-scroll {
    max-height: min(12rem, 25dvh);
  }
}
</style>
