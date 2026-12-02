<template>
  <section class="space-y-5" :aria-label="t('admin.excelDashboard.detail.diagnostics')">
    <p v-if="!groups.length" class="rounded-xl border border-gray-200 bg-white p-5 text-sm text-gray-500 dark:border-[#2b394b] dark:bg-[#172334] dark:text-[#a2b1c5]">{{ t('admin.excelDashboard.detail.noDiagnostics') }}</p>
    <div v-for="group in groups" :key="group.attempt" class="space-y-3">
      <h4 class="text-sm font-semibold text-gray-900 dark:text-white">
        {{ group.attempt === 0 ? t('admin.excelDashboard.beforeUpstream') : formatUpstreamRequestLabel(group.attempt, group.kind, t) }}
      </h4>
      <div v-if="group.configurations.length" class="space-y-2">
        <details v-for="(tool, index) in group.configurations" :key="index" class="rounded-xl border border-gray-200 bg-white p-4 dark:border-[#2b394b] dark:bg-[#172334]">
          <summary class="cursor-pointer break-words text-sm font-medium text-gray-900 dark:text-gray-100">
            {{ t('admin.excelDashboard.configuration') }}<span v-if="tool.protocol" class="ml-2 font-mono">{{ tool.protocol }}</span>
          </summary>
          <EvidenceFields class="mt-3" :fields="toolFields(tool)" />
        </details>
      </div>
      <div v-if="group.calls.length" class="space-y-2">
        <details v-for="(call, index) in group.calls" :key="index" open data-testid="excel-diagnostic-call" class="space-y-4 rounded-xl border border-gray-200 bg-white p-4 dark:border-[#2b394b] dark:bg-[#172334] sm:p-5">
          <summary class="flex cursor-pointer flex-wrap items-center gap-x-3 gap-y-1 break-words text-sm font-medium text-gray-900 dark:text-[#eaf0f7]">
            <span>{{ t('admin.excelDashboard.detail.toolParsing') }}</span>
            <span class="font-mono text-emerald-700 dark:text-[#6ae0c0]">{{ call.tool.name || t('admin.excelDashboard.unnamedTool') }}</span>
            <span v-if="call.tool.call_id" class="min-w-0 break-all font-mono text-xs text-gray-500 dark:text-[#8394ac] sm:ml-auto">{{ call.tool.call_id }}</span>
          </summary>
          <div class="grid min-w-0 gap-4 lg:grid-cols-2" data-testid="excel-diagnostic-payloads">
            <div v-if="payloads(call, 'raw').length" class="min-w-0">
              <EvidenceFields v-for="(value, valueIndex) in payloads(call, 'raw')" :key="valueIndex" :fields="[['raw', value]]" class="diagnostic-code" />
            </div>
            <div v-if="payloads(call, 'arguments').length" class="min-w-0">
              <EvidenceFields v-for="(value, valueIndex) in payloads(call, 'arguments')" :key="valueIndex" :fields="[['arguments', value]]" class="diagnostic-code" />
            </div>
          </div>
          <EvidenceFields v-for="(snapshot, snapshotIndex) in call.snapshots" :key="snapshotIndex" :fields="toolFields(snapshot).filter(([key]) => !['raw', 'arguments', 'schema'].includes(key))" />
          <details v-if="payloads(call, 'schema').length" class="rounded-lg border border-gray-200 p-3 dark:border-[#2b394b]">
            <summary class="cursor-pointer text-sm font-medium text-gray-700 dark:text-[#c7d2e0]">{{ t('admin.excelDashboard.fields.schema') }}</summary>
            <EvidenceFields v-for="(value, valueIndex) in payloads(call, 'schema')" :key="valueIndex" :fields="[['schema', value]]" class="diagnostic-code mt-3" />
          </details>
          <RequestError v-for="item in call.errors" :key="item.number" :error="item.error" :number="item.number" />
        </details>
      </div>
      <div v-if="group.errors.length" class="space-y-2">
        <h5 class="text-sm font-medium text-gray-600 dark:text-gray-400">{{ t('admin.excelDashboard.errors') }}</h5>
        <RequestError v-for="item in group.errors" :key="item.number" :error="item.error" :number="item.number" />
      </div>
    </div>
    <p v-if="groups.length && !detail.errors?.length" class="flex items-center gap-2 rounded-xl border border-gray-200 bg-white p-4 text-sm text-gray-600 dark:border-[#2b394b] dark:bg-[#172334] dark:text-[#c7d2e0]">
      <span aria-hidden="true" class="h-2 w-2 rounded-full bg-emerald-400"></span>{{ t('admin.excelDashboard.detail.noParseErrors') }}
    </p>
  </section>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import type { ErrorEvidence, JSONValue, RequestDetail, ToolEvidence } from './api'
import EvidenceFields from './EvidenceFields.vue'
import RequestError from './RequestError.vue'
import { formatUpstreamRequestLabel } from './messages'

const props = defineProps<{ detail: RequestDetail }>()
const { t } = useI18n()

interface RecordedError { number: number; error: ErrorEvidence }
interface RecordedCall { tool: ToolEvidence; snapshots: ToolEvidence[]; errors: RecordedError[] }
interface AttemptDiagnostics {
  attempt: number
  kind?: string
  configurations: ToolEvidence[]
  calls: RecordedCall[]
  errors: RecordedError[]
}

const groups = computed(() => {
  const result = new Map<number, AttemptDiagnostics>()
  function forAttempt(attempt: number) {
    let group = result.get(attempt)
    if (!group) {
      group = { attempt, kind: props.detail.attempts?.find((item) => item.number === attempt)?.kind, configurations: [], calls: [], errors: [] }
      result.set(attempt, group)
    }
    return group
  }
  for (const tool of props.detail.tools ?? []) {
    const group = forAttempt(tool.attempt)
    if (tool.call_id || tool.name || tool.raw !== undefined || tool.arguments !== undefined || tool.schema !== undefined) {
      const call = tool.call_id?.trim() && group.calls.find((item) => item.tool.call_id === tool.call_id && item.tool.name === tool.name)
      if (call) {
        const serialized = JSON.stringify(tool)
        if (!call.snapshots.some((snapshot) => JSON.stringify(snapshot) === serialized)) call.snapshots.push(tool)
      } else {
        group.calls.push({ tool, snapshots: [tool], errors: [] })
      }
    } else {
      group.configurations.push(tool)
    }
  }
  for (const [index, error] of (props.detail.errors ?? []).entries()) {
    const group = forAttempt(error.attempt)
    const candidates = error.call_id?.trim() ? group.calls.filter(({ tool }) => tool.call_id === error.call_id) : []
    const named = error.tool_name ? candidates.filter(({ tool }) => tool.name === error.tool_name) : []
    const call = named.length === 1 ? named[0]
      : candidates.length === 1 && (!error.tool_name || !candidates[0].tool.name || error.tool_name === 'run_officejs') ? candidates[0]
        : undefined
    const errors = call ? call.errors : group.errors
    errors.push({ number: index + 1, error })
  }
  return [...result.values()].sort((left, right) => left.attempt - right.attempt)
})

function payloads(call: RecordedCall, key: 'raw' | 'arguments' | 'schema'): JSONValue[] {
  const seen = new Set<string>()
  return call.snapshots.flatMap((snapshot) => {
    const value = snapshot[key]
    if (value === undefined) return []
    const serialized = JSON.stringify(value)
    if (seen.has(serialized)) return []
    seen.add(serialized)
    return [value]
  })
}

function toolFields(tool: ToolEvidence): [string, JSONValue | undefined][] {
  return [
    ['protocol', tool.protocol], ['tool_choice', tool.tool_choice],
    ['parallel', tool.parallel === undefined ? undefined : t(tool.parallel ? 'admin.excelDashboard.yes' : 'admin.excelDashboard.no')],
    ['prompt', tool.prompt], ['catalog', tool.catalog], ['bindings', tool.bindings],
    ['schema', tool.schema], ['raw', tool.raw], ['arguments', tool.arguments]
  ]
}
</script>

<style scoped>
.diagnostic-code {
  display: block;
}
.diagnostic-code :deep(dt) {
  margin-bottom: 0.5rem;
  font-size: 0.75rem;
}
.diagnostic-code :deep(dd) {
  @apply overflow-hidden border border-gray-200 dark:border-[#2b394b] dark:bg-[#111c2a];
}
.diagnostic-code :deep(pre) {
  @apply leading-6 dark:text-[#c7d2e0];
}
</style>
