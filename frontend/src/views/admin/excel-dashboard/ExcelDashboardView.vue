<template>
  <main class="min-h-screen w-full min-w-0 bg-gray-50 p-4 dark:bg-dark-950 md:p-6 lg:p-8">
    <TablePageLayout class="excel-dashboard-table" :style="tableStyle">
      <template #actions>
        <DashboardLivePanel
          :columns="columns"
          @select="openDetail($event, 'live')"
          @departed="refreshAfterArchive"
          @forbidden="closeForbiddenLiveDetail"
        />
      </template>

      <template #filters>
        <div class="card flex flex-wrap items-center justify-between gap-x-4 gap-y-2 p-3" data-testid="excel-dashboard-history-controls">
          <div class="flex min-w-0 flex-wrap items-center gap-x-3 gap-y-2">
            <h2 :id="historyTitleId" class="text-sm font-semibold text-gray-900 dark:text-gray-100">{{ t('admin.excelDashboard.historyTitle') }}</h2>
            <div role="group" :aria-labelledby="historyTitleId" class="inline-flex flex-wrap gap-0.5 rounded-lg bg-gray-100 p-0.5 dark:bg-dark-900">
              <button
                v-for="item in views"
                :key="item"
                type="button"
                :aria-pressed="view === item"
                class="rounded-md px-2.5 py-1.5 text-xs font-medium transition-colors sm:text-sm"
                :class="view === item
                  ? 'bg-white text-gray-900 shadow-sm dark:bg-dark-700 dark:text-white'
                  : 'text-gray-600 hover:text-gray-900 dark:text-gray-400 dark:hover:text-white'"
                @click="changeView(item)"
              >{{ t(`admin.excelDashboard.views.${item}`) }}</button>
            </div>
          </div>
          <form class="flex w-full min-w-0 flex-wrap items-center gap-2 lg:w-auto lg:flex-1 lg:justify-end" @submit.prevent="search">
            <div class="min-w-0 flex-[1_0_6.5rem] lg:flex-[0_1_15rem]">
              <label :for="searchId" class="sr-only">{{ t('admin.excelDashboard.requestId') }}</label>
              <input :id="searchId" v-model="searchInput" type="search" class="input min-w-0 py-1.5 font-mono text-sm" :placeholder="t('admin.excelDashboard.requestId')" autocomplete="off" />
            </div>
            <button type="submit" class="btn btn-primary btn-sm">{{ t('common.search') }}</button>
            <button type="button" class="btn btn-secondary btn-sm px-2 sm:px-3" :title="t('common.refresh')" @click="refresh">
              <Icon name="refresh" size="sm" class="sm:mr-1.5" aria-hidden="true" /><span class="sr-only sm:not-sr-only">{{ t('common.refresh') }}</span>
            </button>
            <div ref="columnDropdownRef" class="relative" @keydown.esc.prevent.stop="closeColumnDropdown(true)">
              <button
                ref="columnButtonRef"
                type="button"
                class="btn btn-secondary btn-sm px-2 sm:px-3"
                data-testid="excel-dashboard-column-settings"
                :title="t('admin.users.columnSettings')"
                aria-haspopup="menu"
                :aria-expanded="showColumnDropdown"
                :aria-controls="columnMenuId"
                @click="toggleColumnDropdown"
                @keydown.down.prevent="openColumnDropdown()"
                @keydown.up.prevent="openColumnDropdown(true)"
              >
                <svg class="h-4 w-4 sm:mr-1.5" fill="none" stroke="currentColor" viewBox="0 0 24 24" stroke-width="1.5" aria-hidden="true">
                  <path stroke-linecap="round" stroke-linejoin="round" d="M9 4.5v15m6-15v15m-10.875 0h15.75c.621 0 1.125-.504 1.125-1.125V5.625c0-.621-.504-1.125-1.125-1.125H4.125C3.504 4.5 3 5.004 3 5.625v12.75c0 .621.504 1.125 1.125 1.125z" />
                </svg><span class="sr-only sm:not-sr-only">{{ t('admin.users.columnSettings') }}</span>
              </button>
              <Teleport to="body">
                <div
                  v-if="showColumnDropdown"
                  :id="columnMenuId"
                  ref="columnMenuRef"
                  role="menu"
                  :aria-label="t('admin.users.columnSettings')"
                  :style="columnMenuStyle"
                  class="fixed z-50 w-56 max-w-[calc(100vw-1rem)] overflow-y-auto overscroll-contain rounded-lg border border-gray-200 bg-white py-1 shadow-lg dark:border-dark-600 dark:bg-dark-800"
                  @keydown="navigateColumns"
                  @keydown.esc.prevent.stop="closeColumnDropdown(true)"
                >
                  <button
                    v-for="column in toggleableColumns"
                    :key="column.key"
                    type="button"
                    role="menuitemcheckbox"
                    :aria-checked="!hiddenColumns.has(column.key)"
                    :data-testid="`excel-dashboard-column-toggle-${column.key}`"
                    class="flex w-full items-center justify-between gap-3 px-4 py-2 text-left text-sm text-gray-700 hover:bg-gray-100 focus-visible:bg-gray-100 dark:text-gray-300 dark:hover:bg-dark-700 dark:focus-visible:bg-dark-700"
                    @click="toggleColumn(column.key)"
                  >
                    <span class="min-w-0 break-words">{{ column.label }}</span>
                    <Icon v-if="!hiddenColumns.has(column.key)" name="check" size="sm" class="shrink-0 text-primary-500" />
                  </button>
                </div>
              </Teleport>
            </div>
          </form>
        </div>
      </template>

      <template #table>
        <DataTable
          class="excel-history"
          :columns="columns"
          :data="rows"
          :loading="listLoading"
          row-key="id"
          clickable-rows
          @row-click="openDetail($event.id, 'history')"
        >
          <template v-for="column in columns" :key="column.key" #[`cell-${column.key}`]="{ row }">
            <RequestTableCell
              :row="row"
              :column="column.key"
              @select="openDetail($event, 'history')"
              @copy="copyToClipboard"
            />
          </template>
          <template #empty>
            <p v-if="listError" role="alert" class="whitespace-pre-wrap text-center text-sm text-red-700 dark:text-red-300">{{ listError }}</p>
            <p v-else class="text-center text-sm text-gray-500 dark:text-gray-400">{{ t('admin.excelDashboard.noRequests') }}</p>
          </template>
        </DataTable>
      </template>

      <template #pagination>
        <Pagination
          v-if="total > 0"
          :total="total"
          :page="page"
          :page-size="pageSize"
          :page-size-options="[20, 50, 100]"
          @update:page="page = $event"
          @update:page-size="changePageSize"
        />
      </template>
    </TablePageLayout>

    <BaseDialog :show="activeDetail !== null" :title="`${t('admin.excelDashboard.title')} / ${t('admin.excelDashboard.detail.title')}`" width="full" @close="activeDetail = null">
      <LiveRequestDetail
        v-if="activeDetail?.source === 'live'"
        :key="activeDetail.id"
        :connection="liveDetailConnection"
        :snapshot="liveDetail"
        @retry="liveDetailRefresh++"
      />
      <p v-else-if="detailError" role="alert" class="whitespace-pre-wrap p-4 text-sm text-red-700 dark:text-red-300">{{ detailError }}</p>
      <p v-else-if="!detail" role="status" class="py-8 text-center text-sm text-gray-500 dark:text-gray-400">{{ t('common.loading') }}</p>
      <RequestDetailPanel v-else :key="detail.id" :detail="detail" />
    </BaseDialog>
  </main>
</template>

<script setup lang="ts">
import { computed, nextTick, onMounted, onUnmounted, reactive, ref, shallowRef, useId, watch, type CSSProperties } from 'vue'
import { useI18n } from 'vue-i18n'
import { useClipboard } from '@/composables/useClipboard'
import TablePageLayout from '@/components/layout/TablePageLayout.vue'
import DataTable from '@/components/common/DataTable.vue'
import Pagination from '@/components/common/Pagination.vue'
import BaseDialog from '@/components/common/BaseDialog.vue'
import Icon from '@/components/icons/Icon.vue'
import RequestDetailPanel from './RequestDetailPanel.vue'
import DashboardLivePanel from './DashboardLivePanel.vue'
import LiveRequestDetail from './LiveRequestDetail.vue'
import RequestTableCell from './RequestTableCell.vue'
import { requestColumns, type RequestColumn } from './columns'
import { getRequest, listRequests, requestErrorMessage, type RequestDetail, type RequestSummary, type RequestView } from './api'
import { watchLiveRequest, type LiveConnection, type LiveRequestSnapshot } from './live'

type DetailSource = 'history' | 'live'

const { locale, t } = useI18n()
const searchId = useId()
const historyTitleId = useId()
const views: RequestView[] = ['all', 'errors']
const view = ref<RequestView>('all')
const searchInput = ref('')
const requestId = ref('')
const page = ref(1)
const pageSize = ref(20)
const historyQuery = computed(() => ({
  view: view.value,
  page: page.value,
  page_size: pageSize.value,
  request_id: requestId.value || undefined
}))
const refreshCount = ref(0)
const archiveRefreshCount = ref(0)
const rows = shallowRef<RequestSummary[]>([])
const total = ref(0)
const listLoading = ref(false)
const historyRequestPending = ref(false)
const listError = ref('')
const activeDetail = shallowRef<{ id: string; source: DetailSource } | null>(null)
const detail = shallowRef<RequestDetail | null>(null)
const detailError = ref('')
const liveDetail = shallowRef<LiveRequestSnapshot | null>(null)
const liveDetailConnection = ref<LiveConnection | 'ended'>('connecting')
const liveDetailRefresh = ref(0)
const historyRefreshPending = ref(false)
const recentArchiveIds = new Set<string>()
const maxRecentArchiveIds = 200
const archiveRefreshIntervalMs = 1000
let historyRefreshTimer: number | undefined

const { copyToClipboard } = useClipboard()
const columnMenuId = useId()
const columnDropdownRef = ref<HTMLElement | null>(null)
const columnButtonRef = ref<HTMLButtonElement | null>(null)
const columnMenuRef = ref<HTMLElement | null>(null)
const columnMenuStyle = ref<CSSProperties>({ visibility: 'hidden' })
const showColumnDropdown = ref(false)
const hiddenColumnsKey = 'excel-dashboard-hidden-columns'
const allColumns = computed<RequestColumn[]>(() => requestColumns.map(({ key, message, minWidth, class: widthClass }) => ({
  key,
  label: t(`admin.excelDashboard.columns.${message}`),
  minWidth,
  class: widthClass
})))
const toggleableColumns = computed(() => allColumns.value.filter((column) => column.key !== 'request_id'))
const hiddenColumns = reactive<Set<string>>(restoreHiddenColumns())
const columns = computed(() => allColumns.value.filter((column) => column.key === 'request_id' || !hiddenColumns.has(column.key)))
const tableStyle = computed(() => ({
  '--excel-table-min-width': `${columns.value.reduce((total, column) => total + column.minWidth, 0)}rem`
}))

function restoreHiddenColumns(): Set<string> {
  try {
    const stored = localStorage.getItem(hiddenColumnsKey)
    if (stored !== null) {
      const parsed: unknown = JSON.parse(stored)
      if (Array.isArray(parsed) && parsed.every((key) => typeof key === 'string')) {
        const allowed = new Set<string>(toggleableColumns.value.map((column) => column.key))
        const cleaned = new Set<string>(parsed.filter((key) => allowed.has(key)))
        try {
          localStorage.setItem(hiddenColumnsKey, JSON.stringify([...cleaned]))
        } catch {
          // Reading saved preferences does not require write access.
        }
        return cleaned
      }
    }
  } catch {
    // Storage access is optional; the default columns remain available.
  }
  return new Set(requestColumns.flatMap((column) => 'hidden' in column ? [column.key] : []))
}

function toggleColumn(key: string) {
  if (!toggleableColumns.value.some((column) => column.key === key)) return
  if (hiddenColumns.has(key)) hiddenColumns.delete(key)
  else hiddenColumns.add(key)
  try {
    localStorage.setItem(hiddenColumnsKey, JSON.stringify([...hiddenColumns]))
  } catch {
    // Keep the current selection when storage cannot persist it.
  }
}

let columnResizeObserver: ResizeObserver | undefined
let columnViewport: VisualViewport | null = null
let columnPositionFrame: number | undefined

function cancelColumnPositionFrame() {
  if (columnPositionFrame === undefined) return
  window.cancelAnimationFrame(columnPositionFrame)
  columnPositionFrame = undefined
}

function closeColumnDropdown(restoreFocus = false) {
  if (columnMenuRef.value) columnResizeObserver?.unobserve(columnMenuRef.value)
  cancelColumnPositionFrame()
  showColumnDropdown.value = false
  if (restoreFocus) columnButtonRef.value?.focus()
}

function positionColumnDropdown() {
  const menu = columnMenuRef.value
  const trigger = columnButtonRef.value
  if (!showColumnDropdown.value || !menu || !trigger) return
  const viewport = window.visualViewport
  const padding = 8
  const gap = 4
  const viewportLeft = (viewport?.offsetLeft ?? 0) + padding
  const viewportTop = (viewport?.offsetTop ?? 0) + padding
  const availableWidth = Math.max(0, (viewport?.width ?? window.innerWidth) - padding * 2)
  const viewportBottom = viewportTop + Math.max(0, (viewport?.height ?? window.innerHeight) - padding * 2)
  const fontSize = Number.parseFloat(getComputedStyle(document.documentElement).fontSize) || 16
  const width = Math.min(14 * fontSize, availableWidth)
  const rect = trigger.getBoundingClientRect()
  const belowTop = Math.min(Math.max(rect.bottom + gap, viewportTop), viewportBottom)
  const aboveBottom = Math.min(Math.max(rect.top - gap, viewportTop), viewportBottom)
  const belowSpace = viewportBottom - belowTop
  const aboveSpace = aboveBottom - viewportTop
  const preferredHeight = Math.min(menu.scrollHeight, 20 * fontSize)
  const above = belowSpace < preferredHeight && aboveSpace > belowSpace
  columnMenuStyle.value = {
    width: `${width}px`,
    maxWidth: `${availableWidth}px`,
    maxHeight: `${Math.min(20 * fontSize, above ? aboveSpace : belowSpace)}px`,
    left: `${Math.min(Math.max(rect.right - width, viewportLeft), viewportLeft + availableWidth - width)}px`,
    top: `${above ? aboveBottom : belowTop}px`,
    transform: above ? 'translateY(-100%)' : undefined
  }
}

async function showColumns() {
  columnMenuStyle.value = { visibility: 'hidden' }
  showColumnDropdown.value = true
  await nextTick()
  positionColumnDropdown()
  if (columnMenuRef.value) columnResizeObserver?.observe(columnMenuRef.value)
}

function toggleColumnDropdown(event: MouseEvent) {
  if (showColumnDropdown.value) closeColumnDropdown()
  else if (event.detail === 0) void openColumnDropdown()
  else void showColumns()
}

async function openColumnDropdown(last = false) {
  await showColumns()
  const buttons = columnMenuRef.value?.querySelectorAll<HTMLButtonElement>('[role="menuitemcheckbox"]')
  buttons?.[last ? buttons.length - 1 : 0]?.focus({ preventScroll: true })
  buttons?.[last ? buttons.length - 1 : 0]?.scrollIntoView?.({ block: 'nearest' })
}

function navigateColumns(event: KeyboardEvent) {
  const buttons = [...(columnMenuRef.value?.querySelectorAll<HTMLButtonElement>('[role="menuitemcheckbox"]') ?? [])]
  const index = buttons.indexOf(document.activeElement as HTMLButtonElement)
  let next: number
  switch (event.key) {
    case 'ArrowDown': next = (index + 1) % buttons.length; break
    case 'ArrowUp': next = (index - 1 + buttons.length) % buttons.length; break
    case 'Home': next = 0; break
    case 'End': next = buttons.length - 1; break
    default: return
  }
  event.preventDefault()
  buttons[next]?.focus({ preventScroll: true })
  buttons[next]?.scrollIntoView?.({ block: 'nearest' })
}

function closeColumnsOutside(event: Event) {
  if (event.target instanceof Node && !columnDropdownRef.value?.contains(event.target) && !columnMenuRef.value?.contains(event.target)) closeColumnDropdown()
}

onMounted(() => {
  document.addEventListener('click', closeColumnsOutside)
  document.addEventListener('focusin', closeColumnsOutside)
  window.addEventListener('resize', positionColumnDropdown)
  window.addEventListener('scroll', positionColumnDropdown, true)
  columnViewport = window.visualViewport
  columnViewport?.addEventListener('resize', positionColumnDropdown)
  columnViewport?.addEventListener('scroll', positionColumnDropdown)
  columnResizeObserver = new ResizeObserver(() => {
    if (!showColumnDropdown.value || columnPositionFrame !== undefined) return
    columnPositionFrame = window.requestAnimationFrame(() => {
      columnPositionFrame = undefined
      positionColumnDropdown()
    })
  })
  columnResizeObserver.observe(document.documentElement)
  if (columnButtonRef.value) columnResizeObserver.observe(columnButtonRef.value)
})
onUnmounted(() => {
  document.removeEventListener('click', closeColumnsOutside)
  document.removeEventListener('focusin', closeColumnsOutside)
  window.removeEventListener('resize', positionColumnDropdown)
  window.removeEventListener('scroll', positionColumnDropdown, true)
  columnViewport?.removeEventListener('resize', positionColumnDropdown)
  columnViewport?.removeEventListener('scroll', positionColumnDropdown)
  columnResizeObserver?.disconnect()
  cancelColumnPositionFrame()
  window.clearTimeout(historyRefreshTimer)
})

function openDetail(id: string, source: DetailSource) {
  if (activeDetail.value?.id === id && activeDetail.value.source === source) return
  activeDetail.value = { id, source }
}

function closeForbiddenLiveDetail() {
  if (activeDetail.value?.source === 'live') activeDetail.value = null
}

function refresh() {
  refreshCount.value++
}

function refreshAfterArchive(ids: string[]) {
  let hasNewArchive = false
  for (const id of ids) {
    if (recentArchiveIds.has(id)) continue
    recentArchiveIds.add(id)
    hasNewArchive = true
    if (recentArchiveIds.size > maxRecentArchiveIds) {
      const oldest = recentArchiveIds.values().next().value
      if (oldest !== undefined) recentArchiveIds.delete(oldest)
    }
  }
  if (!hasNewArchive || historyRefreshPending.value || historyRefreshTimer !== undefined) return
  historyRefreshTimer = window.setTimeout(() => {
    historyRefreshTimer = undefined
    historyRefreshPending.value = true
  }, archiveRefreshIntervalMs)
}

function search() {
  requestId.value = searchInput.value.trim()
  page.value = 1
  refresh()
}

function changeView(next: RequestView) {
  if (next === view.value) return
  view.value = next
  page.value = 1
}

function changePageSize(size: number) {
  pageSize.value = size
  page.value = 1
}

watch([historyQuery, refreshCount, archiveRefreshCount], async ([query, manualRefresh], [previousQuery, previousManualRefresh], onCleanup) => {
  const background = query === previousQuery && manualRefresh === previousManualRefresh
  const controller = new AbortController()
  const { signal } = controller
  onCleanup(() => controller.abort())
  historyRequestPending.value = true
  if (!background) {
    listLoading.value = true
    listError.value = ''
  }
  try {
    const result = await listRequests(query, signal)
    if (signal.aborted) return
    rows.value = result.items ?? []
    total.value = result.total
    listError.value = ''
    const lastPage = Math.max(1, result.total_pages)
    if (!background && query.page > lastPage) page.value = lastPage
  } catch (cause) {
    if (signal.aborted || background) return
    rows.value = []
    total.value = 0
    listError.value = requestErrorMessage(cause) || t('admin.excelDashboard.listFailed')
  } finally {
    if (!signal.aborted) {
      listLoading.value = false
      historyRequestPending.value = false
    }
  }
}, { immediate: true })

watch([historyRefreshPending, historyRequestPending], ([pending, requesting]) => {
  if (!pending || requesting) return
  historyRefreshPending.value = false
  archiveRefreshCount.value++
})

watch([activeDetail, liveDetailRefresh], async ([selection], _previous, onCleanup) => {
  detail.value = null
  detailError.value = ''
  liveDetail.value = null
  liveDetailConnection.value = 'connecting'
  if (selection === null) return
  const controller = new AbortController()
  const { signal } = controller
  onCleanup(() => controller.abort())
  const { id, source } = selection
  if (source === 'live') {
    void watchLiveRequest(id, {
      signal,
      locale: locale.value,
      onConnection(state) {
        if (signal.aborted) return
        if (state === 'forbidden' || state === 'unavailable') liveDetail.value = null
        liveDetailConnection.value = state
      },
      onSnapshot(snapshot) {
        if (!signal.aborted) liveDetail.value = snapshot
      },
      onEnd(saved) {
        if (signal.aborted) return
        if (saved) {
          openDetail(id, 'history')
          refreshAfterArchive([id])
        } else {
          liveDetailConnection.value = 'ended'
        }
      }
    })
    return
  }
  try {
    const result = await getRequest(id, signal)
    if (!signal.aborted) detail.value = result
  } catch (cause) {
    if (!signal.aborted) detailError.value = requestErrorMessage(cause) || t('admin.excelDashboard.detailFailed')
  }
}, { flush: 'sync' })
</script>

<style scoped>
.excel-dashboard-table.table-page-layout {
  height: auto;
  min-height: 0;
  gap: 0.75rem;
}

.excel-dashboard-table :deep(.layout-section-scrollable) {
  min-width: 0;
}

.excel-dashboard-table :deep(.excel-history.table-wrapper) {
  min-height: 0;
  overflow: auto;
}

.excel-dashboard-table :deep(.excel-history > .p-12) {
  padding: 1rem;
}

/* Use the same column widths and insets in both scroll containers. */
.excel-dashboard-table.table-page-layout :deep(.excel-history.table-wrapper > table),
.excel-dashboard-table :deep(.live-scroll > table) {
  width: 100%;
  min-width: var(--excel-table-min-width);
  table-layout: fixed;
}

.excel-dashboard-table :deep(.excel-history th),
.excel-dashboard-table :deep(.excel-history td) {
  padding-block: 0.625rem;
}

.excel-dashboard-table :deep(.excel-history th),
.excel-dashboard-table :deep(.excel-history td),
.excel-dashboard-table :deep(.live-scroll th),
.excel-dashboard-table :deep(.live-scroll td) {
  padding-inline: 0.375rem;
}

.excel-dashboard-table :deep(.excel-history th),
.excel-dashboard-table :deep(.live-scroll th) {
  font-size: 0.75rem;
  line-height: 1rem;
  letter-spacing: normal;
  text-transform: none;
  overflow-wrap: anywhere;
}

.excel-dashboard-table :deep([data-field='path'] .request-path),
.excel-dashboard-table :deep([data-field='error_summary'] .request-error-brief) {
  white-space: normal;
  overflow-wrap: anywhere;
}

.excel-dashboard-table :deep([data-field='error_summary']) {
  display: block;
}

.excel-dashboard-table :deep([data-field='error_summary'] > div) {
  margin-top: 0.25rem;
  text-align: left;
}

.excel-dashboard-table :deep([data-field='request_id']) {
  flex-wrap: wrap;
}

.excel-dashboard-table :deep([data-field='request_id'] > div) {
  max-width: 100%;
}

.excel-dashboard-table :deep(.excel-history .cursor-pointer:hover) {
  @apply bg-gray-50 dark:bg-dark-800;
}

@media (max-width: 1023px) {
  .excel-dashboard-table > :deep(.layout-section-fixed:first-child) {
    position: sticky;
    top: 0;
    z-index: 20;
  }
}

@media (768px <= width < 1024px) {
  .excel-dashboard-table :deep(.excel-history.table-wrapper) {
    margin-inline: 1px;
  }
}

@media (min-width: 1024px) {
  .excel-dashboard-table.table-page-layout {
    height: calc(100vh - 4rem);
    height: calc(100dvh - 4rem);
  }

  .excel-dashboard-table :deep(.layout-section-scrollable) {
    flex: 0 1 auto;
  }

  .excel-dashboard-table :deep(.table-scroll-container) {
    height: auto;
    max-height: 100%;
  }
}
</style>
