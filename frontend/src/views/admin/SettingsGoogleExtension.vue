<template>
  <div class="grid items-start gap-6 lg:grid-cols-2" data-testid="google-settings">
    <div v-if="loading" class="card p-6 lg:col-span-2" role="status" data-testid="google-settings-loading">
      {{ t('common.loading') }}
    </div>
    <div v-else-if="loadError || requiresConfirmation" class="card flex flex-wrap items-center justify-between gap-4 p-6 lg:col-span-2" role="alert" data-testid="google-settings-load-error">
      <span v-if="requiresConfirmation" data-testid="google-settings-confirmation-required">{{ t('admin.settings.google.committedReadFailed') }}</span>
      <span v-else>{{ t('admin.settings.google.loadFailed') }}</span>
      <button type="button" class="btn btn-secondary" data-testid="google-settings-retry" @click="loadSettings">{{ t('admin.settings.google.retry') }}</button>
    </div>
    <template v-if="hasLoaded && !loading && (!loadError || requiresConfirmation)">
      <fieldset v-for="tier in modelTiers" :key="tier" :disabled="store.saving || requiresConfirmation" class="card min-w-0" :data-testid="`google-${tier}-model-settings`">
        <div class="flex items-center justify-between gap-3 border-b border-gray-100 px-6 py-4 dark:border-dark-700">
          <h2 class="text-lg font-semibold text-gray-900 dark:text-white">{{ t(`admin.settings.google.${tier}ModelsTitle`) }}</h2>
          <span v-if="models[tier].inherit" class="text-sm text-gray-500 dark:text-gray-400" :title="t('admin.settings.google.inheritTooltip')" tabindex="0">{{ t('admin.settings.google.inherited') }}</span>
        </div>
        <div class="space-y-4 p-6">
          <div class="flex min-w-0 flex-col gap-3 sm:flex-row">
            <Select
              v-model="sources[tier].selected"
              :options="accountOptions(tier)"
              :remote="true"
              :searchable="true"
              :loading="sources[tier].loading"
              :disabled="store.saving || requiresConfirmation"
              :aria-label="t('admin.settings.google.sourceAccount')"
              :placeholder="t('admin.settings.google.sourceAccount')"
              :search-placeholder="t('admin.settings.google.searchAccounts')"
              :empty-text="t('admin.settings.google.noAccounts')"
              :dropdown-match-trigger="true"
              class="min-w-0 flex-1"
              :data-testid="`google-${tier}-account-select`"
              @search="searchAccounts(tier, $event)"
            />
            <button type="button" class="btn btn-secondary shrink-0" :disabled="store.saving || sources[tier].loading || !sources[tier].selected || requiresConfirmation" :data-testid="`google-${tier}-sync`" @click="requestModelAction(tier, 'sync')">{{ t('admin.settings.google.fetchAndSave') }}</button>
          </div>
          <p v-if="sources[tier].error" role="alert" class="text-sm text-red-600 dark:text-red-400">{{ sources[tier].error }}</p>
          <div class="flex gap-2" role="group" :aria-label="t('admin.settings.google.modelSource')">
            <button v-for="modelSource in modelSources" :key="modelSource" type="button" :aria-pressed="models[tier].source === modelSource" :disabled="!canWrite || !sourceModels(tier, modelSource)?.length" :class="['flex min-w-0 flex-1 items-center justify-center gap-2 rounded-lg border px-3 py-2 text-sm disabled:opacity-50', models[tier].source === modelSource ? 'border-primary-500 bg-primary-50 text-primary-700 dark:bg-primary-500/10 dark:text-primary-300' : 'border-gray-200 text-gray-600 dark:border-dark-600 dark:text-gray-300']" :data-testid="`google-${tier}-source-${modelSource}`" @click="requestModelAction(tier, 'source', modelSource)">
              {{ t(`admin.settings.google.${modelSource}Models`) }}
              <span class="rounded bg-gray-100 px-1.5 text-xs tabular-nums dark:bg-dark-700">{{ sourceModels(tier, modelSource)?.length ?? '—' }}</span>
            </button>
          </div>
          <p v-if="modelWarnings[tier]" role="status" class="text-sm text-amber-700 dark:text-amber-400" :data-testid="`google-${tier}-sync-warning`">{{ modelWarnings[tier] }}</p>
          <div>
            <label :for="`google-${tier}-model-ids`" class="sr-only">{{ t(`admin.settings.google.${tier}ModelsTitle`) }}</label>
            <textarea
              :id="`google-${tier}-model-ids`"
              :value="models[tier].text"
              rows="10"
              class="input min-w-0 resize-y font-mono text-sm"
              :placeholder="t('admin.settings.google.modelsPlaceholder')"
              :aria-invalid="!!modelError(tier)"
              :aria-describedby="modelError(tier) ? `google-${tier}-model-error` : undefined"
              :data-testid="`google-${tier}-model-ids`"
              @input="editModels(tier, ($event.target as HTMLTextAreaElement).value)"
            ></textarea>
            <p v-if="modelError(tier)" :id="`google-${tier}-model-error`" role="alert" class="mt-2 text-sm text-red-600 dark:text-red-400">{{ modelError(tier) }}</p>
          </div>
          <div class="flex flex-wrap justify-end gap-3">
            <button type="button" class="btn btn-secondary" :disabled="models[tier].inherit && !modelDirty(tier)" :title="t('admin.settings.google.inheritTooltip')" :data-testid="`google-${tier}-inherit`" @click="requestModelAction(tier, 'inherit')">{{ t('admin.settings.google.restoreInheritance') }}</button>
            <button type="button" class="btn btn-primary" :disabled="!canWrite || !!modelError(tier) || !modelDirty(tier)" :data-testid="`google-${tier}-save`" @click="saveModels(tier)">{{ t('common.save') }}</button>
          </div>
        </div>
      </fieldset>
      <fieldset :disabled="store.saving || requiresConfirmation" class="card min-w-0 lg:col-span-2" data-testid="google-quota-settings">
        <div class="border-b border-gray-100 px-6 py-4 dark:border-dark-700">
          <h2 class="text-lg font-semibold text-gray-900 dark:text-white">{{ t('admin.settings.google.quotaTitle') }}</h2>
        </div>
        <div class="space-y-5 p-6">
          <div class="flex min-w-0 flex-col gap-3 sm:flex-row">
            <Select
              v-model="sources.quota.selected"
              :options="accountOptions('quota')"
              :remote="true"
              :searchable="true"
              :loading="sources.quota.loading"
              :disabled="store.saving || requiresConfirmation"
              :aria-label="t('admin.settings.google.quotaSourceAccount')"
              :placeholder="t('admin.settings.google.sourceAccount')"
              :search-placeholder="t('admin.settings.google.searchAccounts')"
              :empty-text="t('admin.settings.google.noAccounts')"
              :dropdown-match-trigger="true"
              class="min-w-0 flex-1"
              data-testid="google-quota-account-select"
              @search="searchAccounts('quota', $event)"
            />
            <button type="button" class="btn btn-secondary shrink-0" :disabled="quotaLoading || sources.quota.loading || !sources.quota.selected || requiresConfirmation" data-testid="google-quota-fetch" @click="fetchQuota">{{ quotaLoading ? t('common.loading') : t('admin.settings.google.fetchQuota') }}</button>
          </div>
          <p v-if="sources.quota.error || quotaError" role="alert" class="text-sm text-red-600 dark:text-red-400" data-testid="google-quota-error">{{ sources.quota.error || quotaError }}</p>
          <div v-if="rows.length || unmappableBuckets.length" class="overflow-x-auto">
            <table class="w-full min-w-[28rem] table-fixed text-left text-sm" data-testid="google-quota-list">
              <colgroup><col class="w-12" /><col /><col class="w-16 sm:w-20" /><col class="w-24 sm:w-36" /><col class="w-20 sm:w-28" /></colgroup>
              <thead class="text-xs text-gray-500 dark:text-gray-400">
                <tr>
                  <th scope="col" class="pb-3 pr-2 font-medium">{{ t('admin.settings.google.showQuota') }}</th>
                  <th scope="col" class="px-2 pb-3 font-medium">{{ t('admin.settings.google.quotaGroup') }}</th>
                  <th scope="col" class="px-2 pb-3 font-medium">{{ t('admin.settings.google.quotaPeriod') }}</th>
                  <th scope="col" class="px-2 pb-3 font-medium">{{ t('admin.settings.google.tagPrefix') }}</th>
                  <th scope="col" class="pl-2 pb-3 font-medium">{{ t('admin.settings.google.tagPreview') }}</th>
                </tr>
              </thead>
              <tbody class="divide-y divide-gray-100 dark:divide-dark-700">
                <tr v-for="row in rows" :key="rowKey(row)" class="text-gray-900 dark:text-white" :title="row.bucketIds.length ? row.bucketIds.join('\n') : t('admin.settings.google.savedQuotaWindow')">
                  <td class="py-3 pr-2">
                    <input v-model="row.visible" type="checkbox" class="h-4 w-4 rounded border-gray-300 text-primary-600 focus:ring-primary-500" :aria-label="t('admin.settings.google.showQuotaWindow', { group: row.group_key, window: row.window })" :data-testid="`google-quota-${row.group_key}-${row.window}`" />
                  </td>
                  <th scope="row" class="break-words px-2 py-3 text-left font-medium">
                    {{ row.groupName || row.group_key }}
                    <div v-if="row.groupDescription.trim()" class="mt-1 whitespace-pre-wrap break-words text-xs font-normal text-gray-500 dark:text-gray-400" data-testid="google-quota-description">{{ row.groupDescription }}</div>
                  </th>
                  <td class="break-words px-2 py-3">{{ windowLabel(row.window) }}</td>
                  <td class="px-2 py-3">
                    <input v-model="row.tagPrefix" type="text" class="input min-w-0 px-2 text-sm" :placeholder="defaultQuotaLabel(row)" :aria-label="t('admin.settings.google.tagPrefixFor', { group: row.groupName || row.group_key, window: row.window })" :aria-invalid="!!prefixError(row)" :aria-describedby="prefixError(row) ? 'google-quota-prefix-error' : undefined" :data-testid="`google-quota-prefix-${row.group_key}-${row.window}`" />
                  </td>
                  <td class="py-3 pl-2">
                    <span class="inline-block max-w-full truncate rounded bg-gray-100 px-1.5 py-0.5 text-xs text-gray-600 dark:bg-dark-700 dark:text-gray-300" :title="quotaLabel(row)" :aria-label="quotaLabel(row)" :data-testid="`google-quota-preview-${row.group_key}-${row.window}`">{{ quotaLabel(row) }}</span>
                  </td>
                </tr>
                <tr v-for="(bucket, index) in unmappableBuckets" :key="`${bucket.bucket_id}-${index}`" class="text-gray-500 dark:text-gray-400" :title="[bucket.bucket_id, bucket.warning || t('admin.settings.google.unmappableQuotaWindow')].join('\n')" data-testid="google-quota-unmappable">
                  <td class="py-3 pr-2"><input type="checkbox" disabled class="h-4 w-4 rounded border-gray-300" :aria-label="bucket.display_name || bucket.bucket_id" /></td>
                  <th scope="row" class="break-words px-2 py-3 text-left font-medium">
                    {{ bucket.group_name || bucket.display_name || bucket.bucket_id }}
                    <div v-if="bucket.group_description?.trim()" class="mt-1 whitespace-pre-wrap break-words text-xs font-normal text-gray-500 dark:text-gray-400">{{ bucket.group_description }}</div>
                  </th>
                  <td class="break-words px-2 py-3">{{ windowLabel(bucket.window) }}</td>
                  <td class="px-2 py-3"><input type="text" disabled class="input min-w-0 px-2 text-sm" :aria-label="t('admin.settings.google.tagPrefixFor', { group: bucket.group_name || bucket.bucket_id, window: bucket.window })" /></td>
                  <td class="py-3 pl-2">—</td>
                </tr>
              </tbody>
            </table>
          </div>
          <p v-else role="status" class="text-sm text-gray-500 dark:text-gray-400" data-testid="google-quota-empty">{{ t('admin.settings.google.quotaEmpty') }}</p>
          <p v-if="parsedPrefixes === null" id="google-quota-prefix-error" role="alert" class="text-sm text-red-600 dark:text-red-400">{{ t('admin.settings.google.invalidTagPrefix') }}</p>
          <div class="flex justify-end">
            <button type="button" class="btn btn-primary" :disabled="!canWrite || !quotaDirty || parsedPrefixes === null" data-testid="google-quota-save" @click="saveQuota">{{ t('common.save') }}</button>
          </div>
        </div>
      </fieldset>
      <p v-if="saveError" role="alert" class="text-sm text-red-600 dark:text-red-400 lg:col-span-2" data-testid="google-settings-save-error">{{ saveError }}</p>
    </template>
    <ConfirmDialog :show="!!pendingAction" :title="t('admin.settings.google.overwriteTitle')" :message="t(pendingAction?.kind === 'source' ? 'admin.settings.google.overwriteSourceDraft' : 'admin.settings.google.overwriteDraft')" :confirm-text="t(pendingAction?.kind === 'source' ? 'admin.settings.google.switchModelSource' : pendingAction?.kind === 'inherit' ? 'admin.settings.google.restoreInheritance' : 'admin.settings.google.fetchAndSave')" @confirm="confirmModelAction" @cancel="pendingAction = null" />
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import Select from '@/components/common/Select.vue'
import ConfirmDialog from '@/components/common/ConfirmDialog.vue'
import { fetchGoogleQuotaBuckets, formatAntigravityModelIdsText, getGoogleModelListAccounts, normalizeAntigravityQuotaTagPrefix, parseAntigravityModelIdsText } from '@/api/admin/settings'
import type { AntigravityHiddenQuotaWindow, AntigravityQuotaBucketCatalogEntry, AntigravityQuotaTagPrefix, GoogleModelCatalog, GoogleModelListAccount, GoogleModelListSource, GoogleModelListSyncResult, GoogleModelListTier, GoogleQuotaBucket, GoogleSettings, GoogleSettingsUpdate } from '@/api/admin/settings'
import { useGoogleSettingsStore } from '@/stores/googleSettings'

interface QuotaRow extends AntigravityHiddenQuotaWindow {
  visible: boolean
  bucketIds: string[]
  groupName: string
  groupDescription: string
  tagPrefix: string
}
interface AccountSource {
  selected: number | null
  accounts: GoogleModelListAccount[]
  loading: boolean
  error: string
  generation: number
  selectionRevision: number
}
type SourceKey = GoogleModelListTier | 'quota'
type ModelAction = { tier: GoogleModelListTier; kind: 'sync' | 'inherit' | 'source'; accountId: number | null; modelSource?: GoogleModelListSource }

const { t } = useI18n()
const store = useGoogleSettingsStore()
const modelTiers: GoogleModelListTier[] = ['free', 'paid']
const modelSources: GoogleModelListSource[] = ['recommended', 'all']
const models = reactive<Record<GoogleModelListTier, { text: string; inherit: boolean; source: GoogleModelListSource | null }>>({ free: { text: '', inherit: true, source: null }, paid: { text: '', inherit: true, source: null } })
const modelWarnings = reactive({ free: '', paid: '' })
const source = (): AccountSource => ({ selected: null, accounts: [], loading: false, error: '', generation: 0, selectionRevision: 0 })
const sources = reactive<Record<SourceKey, AccountSource>>({ free: source(), paid: source(), quota: source() })
const loading = ref(true)
const loadError = ref(false)
const confirmationPending = ref(false)
const requiresConfirmation = computed(() => confirmationPending.value || store.requiresConfirmation)
const hasLoaded = ref(false)
const saveError = ref('')
const rows = ref<QuotaRow[]>([])
const unmappableBuckets = ref<GoogleQuotaBucket[]>([])
const quotaError = ref('')
const quotaLoading = ref(false)
const pendingAction = ref<ModelAction | null>(null)
const baseline = ref<GoogleSettings | null>(null)
let disposed = false
let quotaGeneration = 0
let confirmationModels: Partial<Record<GoogleModelListTier, string>> = {}
let confirmationQuota: string | undefined
const modelField = (tier: GoogleModelListTier) => tier === 'free' ? 'antigravity_free_model_ids' : 'antigravity_paid_model_ids'
const catalogField = (tier: GoogleModelListTier) => tier === 'free' ? 'antigravity_free_model_catalog' : 'antigravity_paid_model_catalog'
const sourceField = (tier: GoogleModelListTier) => tier === 'free' ? 'antigravity_free_model_source' : 'antigravity_paid_model_source'
const sourceModels = (tier: GoogleModelListTier, modelSource: GoogleModelListSource) => baseline.value?.[catalogField(tier)]?.[modelSource] ?? null
const rowKey = (row: AntigravityHiddenQuotaWindow) => JSON.stringify([row.group_key, row.window])
const hiddenSnapshot = (hidden: AntigravityHiddenQuotaWindow[]) => JSON.stringify([...new Set(hidden.map(rowKey))].sort())
const hiddenDraft = () => rows.value.filter((row) => !row.visible).map(({ group_key, window }) => ({ group_key, window }))
const quotaCatalogDraft = computed<AntigravityQuotaBucketCatalogEntry[]>(() => rows.value.filter((row) => row.bucketIds.length > 0).map((row) => ({
  group_key: row.group_key, window: row.window, group_name: row.groupName.trim(), group_description: row.groupDescription,
  bucket_ids: [...new Set(row.bucketIds)],
})))
const quotaCatalogSnapshot = (catalog: AntigravityQuotaBucketCatalogEntry[]) => JSON.stringify(catalog.map((row) => [rowKey(row), row.group_name, row.group_description ?? '', [...new Set(row.bucket_ids)].sort()]).sort(([a], [b]) => String(a).localeCompare(String(b))))
const parsedPrefixes = computed<AntigravityQuotaTagPrefix[] | null>(() => {
  try {
    return rows.value.map((row) => ({ group_key: row.group_key, window: row.window, tag_prefix: normalizeAntigravityQuotaTagPrefix(row.tagPrefix) })).filter((row) => row.tag_prefix !== '')
  } catch { return null }
})
const prefixSnapshot = (prefixes: AntigravityQuotaTagPrefix[]) => JSON.stringify(prefixes.map((row) => [rowKey(row), row.tag_prefix]).sort(([a], [b]) => a!.localeCompare(b!)))
const quotaSnapshot = () => JSON.stringify([quotaCatalogSnapshot(quotaCatalogDraft.value), rows.value.map((row) => [rowKey(row), row.visible, row.tagPrefix]).sort(([a], [b]) => String(a).localeCompare(String(b)))])
const quotaDirty = computed(() => !!baseline.value && (
  quotaCatalogSnapshot(quotaCatalogDraft.value) !== quotaCatalogSnapshot(baseline.value.antigravity_quota_bucket_catalog) ||
  hiddenSnapshot(hiddenDraft()) !== hiddenSnapshot(baseline.value.antigravity_hidden_quota_windows) || parsedPrefixes.value === null ||
  prefixSnapshot(parsedPrefixes.value) !== prefixSnapshot(baseline.value.antigravity_quota_tag_prefixes)
))
const parsedModels = computed(() => Object.fromEntries(modelTiers.map((tier) => {
  try { return [tier, parseAntigravityModelIdsText(models[tier].text, true)] } catch { return [tier, null] }
})) as Record<GoogleModelListTier, string[] | null>)
const canWrite = computed(() => hasLoaded.value && !loading.value && !loadError.value && !requiresConfirmation.value && store.loadState === 'loaded' && !store.saving)
const canSave = computed(() => canWrite.value && parsedPrefixes.value !== null && modelTiers.every((tier) => models[tier].inherit || parsedModels.value[tier] !== null))
const modelError = (tier: GoogleModelListTier) => !models[tier].inherit && parsedModels.value[tier] === null ? t('admin.settings.google.invalidModels') : ''
const modelValue = (tier: GoogleModelListTier) => models[tier].inherit ? null : parsedModels.value[tier]
const modelDirty = (tier: GoogleModelListTier) => !!baseline.value && (JSON.stringify(modelValue(tier)) !== JSON.stringify(baseline.value[modelField(tier)] ?? null) || models[tier].source !== (baseline.value[catalogField(tier)]?.source ?? null))
const modelPatch = (tier: GoogleModelListTier): GoogleSettingsUpdate => models[tier].source
  ? { [sourceField(tier)]: models[tier].source }
  : { [modelField(tier)]: modelValue(tier) }

function defaultQuotaLabel(row: QuotaRow): string {
  if (row.group_key === 'gemini') return 'Gemini'
  if (row.group_key === '3p') return 'Claude'
  if (/^gemini-(?:4-)?argon(?:-|$)/.test(row.group_key)) return 'Argon'
  return row.groupName || row.group_key
}

function prefixError(row: QuotaRow): boolean {
  try { normalizeAntigravityQuotaTagPrefix(row.tagPrefix); return false } catch { return true }
}

function quotaLabel(row: QuotaRow): string {
  return row.tagPrefix.trim() || defaultQuotaLabel(row)
}

function windowLabel(window: string): string {
  if (window === 'weekly') return '7d'
  return window
}

function applyModel(settings: GoogleSettings, tier: GoogleModelListTier): void {
  const catalog = settings[modelField(tier)] ?? null
  models[tier].inherit = catalog === null
  models[tier].text = formatAntigravityModelIdsText(catalog ?? settings.antigravity_model_ids)
  models[tier].source = settings[catalogField(tier)]?.source ?? null
}

function copyCatalog(catalog: GoogleModelCatalog | null | undefined): GoogleModelCatalog | null {
  return catalog ? { recommended: catalog.recommended === null ? null : [...catalog.recommended], all: [...catalog.all], source: catalog.source } : null
}

function acceptSettings(settings: GoogleSettings, targets: GoogleModelListTier[] = [], applyQuota = false): void {
  baseline.value = {
    antigravity_model_ids: [...settings.antigravity_model_ids],
    antigravity_free_model_ids: settings.antigravity_free_model_ids == null ? null : [...settings.antigravity_free_model_ids],
    antigravity_paid_model_ids: settings.antigravity_paid_model_ids == null ? null : [...settings.antigravity_paid_model_ids],
    antigravity_free_model_catalog: copyCatalog(settings.antigravity_free_model_catalog),
    antigravity_paid_model_catalog: copyCatalog(settings.antigravity_paid_model_catalog),
    antigravity_hidden_quota_windows: settings.antigravity_hidden_quota_windows.map((row) => ({ ...row })),
    antigravity_quota_tag_prefixes: (settings.antigravity_quota_tag_prefixes ?? []).map((row) => ({ ...row })),
    antigravity_quota_bucket_catalog: (settings.antigravity_quota_bucket_catalog ?? []).map((row) => ({ ...row, group_description: row.group_description ?? '', bucket_ids: [...row.bucket_ids] })),
  }
  for (const tier of targets) applyModel(settings, tier)
  if (applyQuota) {
    const hidden = new Set(settings.antigravity_hidden_quota_windows.map(rowKey))
    const prefixes = new Map((settings.antigravity_quota_tag_prefixes ?? []).map((row) => [rowKey(row), row.tag_prefix]))
    const previous = new Map(rows.value.map((row) => [rowKey(row), row]))
    const next = new Map<string, QuotaRow>()
    for (const row of settings.antigravity_quota_bucket_catalog ?? []) {
      next.set(rowKey(row), { group_key: row.group_key, window: row.window, groupName: row.group_name, groupDescription: row.group_description ?? '',
        bucketIds: [...row.bucket_ids], visible: !hidden.has(rowKey(row)), tagPrefix: prefixes.get(rowKey(row)) ?? '' })
    }
    for (const row of [...settings.antigravity_hidden_quota_windows, ...(settings.antigravity_quota_tag_prefixes ?? [])]) {
      if (!next.has(rowKey(row))) next.set(rowKey(row), { group_key: row.group_key, window: row.window, visible: !hidden.has(rowKey(row)), bucketIds: [],
        groupName: previous.get(rowKey(row))?.groupName ?? '', groupDescription: previous.get(rowKey(row))?.groupDescription ?? '', tagPrefix: prefixes.get(rowKey(row)) ?? '' })
    }
    rows.value = [...next.values()]
  }
}

async function loadSettings(): Promise<void> {
  const hadLoaded = hasLoaded.value
  const dirtyModels = new Set(modelTiers.filter(modelDirty))
  const dirtyQuota = quotaDirty.value
  loading.value = true
  loadError.value = false
  saveError.value = ''
  try {
    await store.load({ force: true })
    const settings = await store.load()
    if (disposed) return
    const targets = modelTiers.filter((tier) => !hadLoaded || !dirtyModels.has(tier) || confirmationModels[tier] === JSON.stringify(models[tier]))
    acceptSettings(settings, targets, !hadLoaded || !dirtyQuota || confirmationQuota === quotaSnapshot())
    confirmationModels = {}
    confirmationQuota = undefined
    confirmationPending.value = false
    hasLoaded.value = true
  } catch {
    if (!disposed) loadError.value = true
  } finally {
    if (!disposed) loading.value = false
  }
}

function editModels(tier: GoogleModelListTier, text: string): void {
  models[tier].text = text
  models[tier].inherit = false
  models[tier].source = null
}

function accountOptions(key: SourceKey) {
  return sources[key].accounts.map((account) => ({ value: account.id, label: [account.name, account.email, account.plan_type].filter(Boolean).join(' · ') }))
}

async function searchAccounts(key: SourceKey, q = ''): Promise<void> {
  const state = sources[key]
  const generation = ++state.generation
  const selectionRevision = state.selectionRevision
  state.loading = true
  state.error = ''
  try {
    const accounts = await getGoogleModelListAccounts({ ...(key === 'quota' ? {} : { tier: key }), q })
    if (disposed || generation !== state.generation || selectionRevision !== state.selectionRevision) return
    // Retain the chosen option when a new remote query no longer includes it.
    const selected = state.accounts.find((account) => account.id === state.selected)
    state.accounts = selected && !accounts.some((account) => account.id === selected.id) ? [selected, ...accounts] : accounts
  } catch {
    if (!disposed && generation === state.generation && selectionRevision === state.selectionRevision) state.error = t('admin.settings.google.accountsFailed')
  } finally {
    if (!disposed && generation === state.generation) state.loading = false
  }
}

function requestModelAction(tier: GoogleModelListTier, kind: ModelAction['kind'], modelSource?: GoogleModelListSource): void {
  if (!hasLoaded.value || store.saving || requiresConfirmation.value) return
  const accountId = sources[tier].selected
  if (kind === 'sync' && (!accountId || sources[tier].loading)) return
  if (kind === 'source' && (!modelSource || !sourceModels(tier, modelSource)?.length || models[tier].source === modelSource)) return
  const action = { tier, kind, accountId, modelSource }
  if (modelDirty(tier)) pendingAction.value = action
  else void runModelAction(action)
}

function confirmModelAction(): void {
  const action = pendingAction.value
  pendingAction.value = null
  if (action) void runModelAction(action)
}

function captureSaveError(): void {
  confirmationPending.value = store.requiresConfirmation
  saveError.value = confirmationPending.value ? '' : t('admin.settings.google.saveFailed')
}

async function runModelAction(action: ModelAction): Promise<void> {
  const { tier, kind, accountId } = action
  if (disposed || store.saving || requiresConfirmation.value || (kind === 'sync' && sources[tier].selected !== accountId)) return
  if (kind === 'source') {
    const ids = action.modelSource && sourceModels(tier, action.modelSource)
    if (!ids?.length) return
    models[tier].text = formatAntigravityModelIdsText(ids)
    models[tier].inherit = false
    models[tier].source = action.modelSource ?? null
    return
  }
  const revision = sources[tier].selectionRevision
  const draft = JSON.stringify(models[tier])
  saveError.value = ''
  try {
    const synced = kind === 'sync' && accountId ? await store.syncModelList({ tier, account_id: accountId }) : null
    const updated = synced ?? await store.save({ [modelField(tier)]: null })
    if (disposed) return
    const applyTarget = revision === sources[tier].selectionRevision && draft === JSON.stringify(models[tier])
    acceptSettings(updated, applyTarget ? [tier] : [])
    if (applyTarget) modelWarnings[tier] = synced ? syncWarning(synced, tier) : ''
  } catch {
    if (!disposed) {
      if (store.requiresConfirmation && revision === sources[tier].selectionRevision) confirmationModels = { [tier]: draft }
      captureSaveError()
    }
  }
}

function syncWarning(result: GoogleModelListSyncResult, tier: GoogleModelListTier): string {
  return (result.model_sync_warnings ?? []).flatMap((warning) => {
    if (warning.code === 'recommended_unavailable') return [t(result[catalogField(tier)]?.source === 'all' ? 'admin.settings.google.recommendedUnavailableAll' : 'admin.settings.google.recommendedUnavailable')]
    if (warning.code === 'invalid_recommended_models') return [t('admin.settings.google.invalidRecommendedModels')]
    return []
  }).join(' ')
}

async function savePatch(patch: GoogleSettingsUpdate, targets: GoogleModelListTier[] = [], quota = false): Promise<boolean> {
  if (!canWrite.value || !Object.keys(patch).length) return false
  saveError.value = ''
  const submittedModels = new Map(targets.map((tier) => [tier, JSON.stringify(models[tier])]))
  const submittedQuota = quotaSnapshot()
  try {
    const updated = await store.save(patch)
    if (!disposed) {
      const appliedTargets = targets.filter((tier) => submittedModels.get(tier) === JSON.stringify(models[tier]))
      acceptSettings(updated, appliedTargets, quota && submittedQuota === quotaSnapshot())
      for (const tier of appliedTargets) modelWarnings[tier] = ''
    }
    return true
  } catch {
    if (!disposed) {
      if (store.requiresConfirmation) {
        confirmationModels = Object.fromEntries(submittedModels)
        confirmationQuota = quota ? submittedQuota : undefined
      }
      captureSaveError()
    }
    return false
  }
}

async function saveModels(tier: GoogleModelListTier): Promise<boolean> {
  if (!modelDirty(tier) || parsedModels.value[tier] === null) return false
  return savePatch(modelPatch(tier), [tier])
}

function quotaPatch(): GoogleSettingsUpdate {
  if (!baseline.value || parsedPrefixes.value === null) return {}
  const patch: GoogleSettingsUpdate = {}
  if (quotaCatalogSnapshot(quotaCatalogDraft.value) !== quotaCatalogSnapshot(baseline.value.antigravity_quota_bucket_catalog)) patch.antigravity_quota_bucket_catalog = quotaCatalogDraft.value
  if (hiddenSnapshot(hiddenDraft()) !== hiddenSnapshot(baseline.value.antigravity_hidden_quota_windows)) patch.antigravity_hidden_quota_windows = hiddenDraft()
  if (prefixSnapshot(parsedPrefixes.value) !== prefixSnapshot(baseline.value.antigravity_quota_tag_prefixes)) patch.antigravity_quota_tag_prefixes = parsedPrefixes.value
  return patch
}

async function saveQuota(): Promise<boolean> {
  return quotaDirty.value && parsedPrefixes.value !== null ? savePatch(quotaPatch(), [], true) : false
}

async function saveGoogleSettings(): Promise<boolean> {
  if (!canSave.value || !baseline.value) return false
  const patch: GoogleSettingsUpdate = {}
  const targets = modelTiers.filter(modelDirty)
  for (const tier of targets) Object.assign(patch, modelPatch(tier))
  if (quotaDirty.value) Object.assign(patch, quotaPatch())
  return savePatch(patch, targets, quotaDirty.value)
}

async function fetchQuota(): Promise<void> {
  const accountId = sources.quota.selected
  if (!accountId || quotaLoading.value || requiresConfirmation.value) return
  const generation = ++quotaGeneration
  const revision = sources.quota.selectionRevision
  quotaLoading.value = true
  quotaError.value = ''
  try {
    const { buckets } = await fetchGoogleQuotaBuckets({ account_id: accountId })
    if (disposed || generation !== quotaGeneration || revision !== sources.quota.selectionRevision) return
    if (!buckets.length) {
      quotaError.value = t('admin.settings.google.quotaEmpty')
      return
    }
    const previous = new Map(rows.value.map((row) => [rowKey(row), row]))
    const next = new Map<string, QuotaRow>()
    for (const bucket of buckets) {
      if (!bucket.mappable || !bucket.group_key || !bucket.window) continue
      const key = rowKey(bucket)
      let row = next.get(key)
      if (!row) {
        row = { group_key: bucket.group_key, window: bucket.window, visible: previous.get(key)?.visible ?? true, bucketIds: [...(previous.get(key)?.bucketIds ?? [])], groupName: bucket.group_name,
          groupDescription: bucket.group_description ?? '', tagPrefix: previous.get(key)?.tagPrefix ?? '' }
        next.set(key, row)
      }
      if (!row.bucketIds.includes(bucket.bucket_id)) row.bucketIds.push(bucket.bucket_id)
      if (!row.groupName) row.groupName = bucket.group_name
      if (!row.groupDescription) row.groupDescription = bucket.group_description ?? ''
    }
    for (const [key, row] of previous) {
      if (!next.has(key)) next.set(key, row)
    }
    rows.value = [...next.values()]
    unmappableBuckets.value = buckets.filter((bucket) => !bucket.mappable || !bucket.group_key || !bucket.window)
  } catch {
    if (!disposed && generation === quotaGeneration && revision === sources.quota.selectionRevision) quotaError.value = t('admin.settings.google.quotaFetchFailed')
  } finally {
    if (!disposed && generation === quotaGeneration) quotaLoading.value = false
  }
}

for (const key of ['free', 'paid', 'quota'] as const) {
  watch(() => sources[key].selected, () => {
    sources[key].selectionRevision += 1
    sources[key].error = ''
    if (key === 'quota') {
      quotaGeneration += 1
      quotaLoading.value = false
      quotaError.value = ''
    }
  }, { flush: 'sync' })
}
onMounted(() => {
  void loadSettings()
  for (const key of ['free', 'paid', 'quota'] as const) void searchAccounts(key)
})
onBeforeUnmount(() => { disposed = true })
defineExpose({ canSave, saveGoogleSettings })
</script>
