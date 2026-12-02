<template>
  <AppLayout>
    <div
      data-testid="proxy-pool-observability-page"
      class="flex h-auto flex-col overflow-visible md:h-[calc(100vh-4rem-3rem)] md:min-h-0 lg:h-[calc(100vh-4rem-4rem)]"
    >
      <div
        v-if="!isValidProxyId"
        class="rounded-xl border border-red-200 bg-red-50 p-4 text-sm text-red-700 dark:border-red-800 dark:bg-red-900/20 dark:text-red-300"
      >
        {{ t('admin.proxies.poolObservability.invalidPoolId') }}
      </div>

      <template v-else>
        <div data-testid="proxy-pool-fixed-shell" class="flex flex-1 flex-col gap-2 overflow-visible md:min-h-0">
        <div
          v-if="error"
          class="shrink-0 rounded-xl border border-red-200 bg-red-50 p-4 text-sm text-red-700 dark:border-red-800 dark:bg-red-900/20 dark:text-red-300"
        >
          <div class="font-medium">{{ t('admin.proxies.poolObservability.loadFailed') }}</div>
          <div class="mt-1 break-words">{{ error }}</div>
        </div>

        <div v-if="snapshotLoading && !snapshot" class="shrink-0 rounded-xl border border-gray-200 p-6 text-center text-sm text-gray-500 dark:border-dark-700 dark:text-dark-400">
          {{ t('admin.proxies.poolObservability.loading') }}
        </div>

        <section
          data-testid="proxy-pool-compact-overview"
          class="shrink-0 rounded-xl border border-gray-200/80 bg-white/75 p-2 shadow-sm dark:border-dark-700 dark:bg-dark-900/50"
        >
          <div class="mb-2 flex flex-col gap-1.5 lg:flex-row lg:items-center lg:justify-between">
            <div class="flex min-w-0 flex-wrap items-center gap-x-3 gap-y-1 text-sm">
              <button
                type="button"
                data-testid="proxy-pool-back-link"
                class="shrink-0 font-medium text-primary-600 hover:text-primary-700 dark:text-primary-400 dark:hover:text-primary-300"
                @click="goBack"
              >
                {{ t('admin.proxies.poolObservability.backToProxies') }}
              </button>
              <span class="hidden h-4 w-px bg-gray-200 dark:bg-dark-600 sm:inline-block" aria-hidden="true"></span>
              <span class="min-w-0 truncate text-gray-600 dark:text-dark-300">
                <span class="font-medium text-gray-800 dark:text-dark-100">{{ t('admin.proxies.poolObservability.pool') }}:</span>
                <span class="ml-1">{{ poolLabel }}</span>
              </span>
              <span data-testid="proxy-pool-generated-at" class="text-xs text-gray-500 dark:text-dark-400">
                {{ t('admin.proxies.poolObservability.generatedAt') }}: {{ formatDateTimeOrDash(snapshot?.generated_at) }}
              </span>
            </div>
            <div class="flex shrink-0 flex-wrap items-center gap-2">
              <button
                type="button"
                data-testid="pool-observability-refresh"
                class="btn btn-secondary btn-sm"
                :disabled="refreshing"
                @click="refreshAll"
              >
                {{ t('common.refresh') }}
              </button>
              <AutoRefreshButton
                :enabled="autoRefresh.enabled.value"
                :interval-seconds="autoRefresh.intervalSeconds.value"
                :countdown="autoRefresh.countdown.value"
                :intervals="autoRefresh.intervals"
                @update:enabled="autoRefresh.setEnabled"
                @update:interval="autoRefresh.setInterval"
              />
            </div>
          </div>

          <div class="grid gap-1.5 lg:grid-cols-[minmax(0,1fr)_minmax(280px,360px)]">
            <div class="grid grid-cols-2 gap-1.5 sm:grid-cols-4 xl:grid-cols-7">
              <div
                v-for="item in summaryCards"
                :key="item.key"
                data-testid="pool-summary-card"
                class="rounded-lg border border-gray-200 bg-gray-50/80 px-2.5 py-1.5 dark:border-dark-700 dark:bg-dark-800/70"
              >
                <div class="truncate text-xs text-gray-500 dark:text-dark-400">{{ item.label }}</div>
                <div class="mt-0.5 text-base font-semibold leading-tight text-gray-900 dark:text-white">{{ item.value }}</div>
              </div>
            </div>
            <div data-testid="proxy-pool-warm-pool" class="rounded-lg border border-primary-100 bg-primary-50/50 px-2.5 py-1.5 text-xs dark:border-primary-900/60 dark:bg-primary-950/20">
              <div class="flex items-center justify-between gap-2">
                <span class="font-medium text-gray-800 dark:text-dark-100">{{ t('admin.proxies.poolObservability.warmPool.title') }}</span>
                <span v-if="!warmPool?.enabled" class="text-gray-500 dark:text-dark-400">{{ t('admin.proxies.poolObservability.warmPool.disabled') }}</span>
              </div>
              <div v-if="warmPool?.enabled" class="mt-2 grid grid-cols-2 gap-x-3 gap-y-1 text-gray-600 dark:text-dark-300">
                <span>{{ t('admin.proxies.poolObservability.warmPool.ready') }}: <b class="font-mono text-gray-900 dark:text-white">{{ warmPool.ready_count ?? 0 }}</b></span>
                <span>{{ t('admin.proxies.poolObservability.warmPool.probing') }}: <b class="font-mono text-gray-900 dark:text-white">{{ warmPool.probing_count ?? 0 }}</b></span>
                <span>{{ t('admin.proxies.poolObservability.warmPool.quarantined') }}: <b class="font-mono text-gray-900 dark:text-white">{{ warmPool.quarantined_count ?? 0 }}</b></span>
                <span>{{ t('admin.proxies.poolObservability.warmPool.failures') }}: <b class="font-mono text-gray-900 dark:text-white">{{ warmPool.probe_failure_count ?? 0 }}</b></span>
                <span>{{ t('admin.proxies.poolObservability.warmPool.size') }}: <b class="font-mono text-gray-900 dark:text-white">{{ warmPool.candidate_size ?? 0 }}/{{ warmPool.refill_below ?? 0 }}</b></span>
                <span>{{ t('admin.proxies.poolObservability.warmPool.probe') }}: <b class="font-mono text-gray-900 dark:text-white">{{ warmPool.probe_timeout_seconds ?? 0 }}s / {{ warmPool.probe_concurrency ?? 0 }}</b></span>
              </div>
            </div>
          </div>
        </section>

        <section data-testid="proxy-pool-members-panel" class="flex flex-1 flex-col gap-2 overflow-visible md:min-h-0">
          <div class="shrink-0 rounded-2xl border border-gray-200 bg-white p-2 shadow-sm dark:border-dark-700 dark:bg-dark-900 sm:p-3">
            <div data-testid="proxy-pool-members-filters" class="flex flex-col gap-2 sm:flex-row sm:flex-wrap sm:items-center sm:justify-end">
              <div class="w-full sm:w-36">
                <Select
                  v-model="memberQuery.status"
                  :options="statusOptions"
                  :searchable="false"
                  dropdown-match-trigger
                  @change="handleMemberStatusChange"
                />
              </div>
              <input
                v-model="memberSearchInput"
                type="search"
                class="input w-full text-sm sm:w-64 md:w-72"
                :placeholder="t('admin.proxies.poolObservability.members.searchPlaceholder')"
              />
              <button type="button" class="btn btn-secondary btn-sm shrink-0" data-testid="pool-members-reset" @click="resetMemberFilters">
                {{ t('common.reset') }}
              </button>
              <button type="button" class="btn btn-secondary btn-sm shrink-0" data-testid="proxy-pool-open-logs" @click="openLogsDialog">
                {{ t('admin.proxies.poolObservability.logs.title') }}
              </button>
            </div>
          </div>

          <div data-testid="proxy-pool-table-region" class="flex flex-1 flex-col overflow-hidden rounded-xl border border-gray-200 bg-white dark:border-dark-700 dark:bg-dark-900 md:min-h-0">
              <div v-if="membersError" class="p-6 text-sm text-red-600 dark:text-red-400">
                {{ membersError }}
              </div>
              <DataTable
                v-else
                ref="memberTableRef"
                data-testid="pool-members-data-table"
                :columns="memberColumns"
                :data="members"
                :loading="membersLoading"
                row-key="member_id"
                server-side-sort
                clearable-sort
                :default-sorts="POOL_MEMBER_DEFAULT_SORTS"
                @sort="handleMemberSort"
                @sort-state-change="handleMemberSortStateChange"
                :estimate-row-height="72"
                :overscan="5"
              >
                <template #cell-member_id="{ row }">
                  <div class="min-w-0 space-y-1">
                    <div class="flex min-w-0 items-center gap-2">
                      <span class="truncate font-medium text-gray-900 dark:text-white">{{ memberTitle(row) }}</span>
                      <span class="shrink-0 rounded-md bg-gray-100 px-1.5 py-0.5 text-xs text-gray-500 dark:bg-dark-700 dark:text-dark-300">#{{ row.member_id }}</span>
                    </div>
                  </div>
                </template>
                <template #cell-location="{ row }">
                  <div class="min-w-0 text-sm text-gray-700 dark:text-dark-200">
                    <div v-if="memberLocationLabel(row) !== '-'" class="flex min-w-0 items-center gap-1.5">
                      <img
                        v-if="row.country_code"
                        :src="flagUrl(row.country_code)"
                        :alt="row.country_code"
                        class="h-3 w-4 shrink-0 rounded-sm object-cover"
                        loading="lazy"
                      />
                      <span class="truncate">{{ memberLocationLabel(row) }}</span>
                    </div>
                    <div v-else>-</div>
                    <div v-if="row.exit_ip" class="mt-0.5 truncate font-mono text-xs text-gray-500 dark:text-dark-400">
                      {{ row.exit_ip }}
                    </div>
                  </div>
                </template>
                <template #cell-latency_ms="{ row }">
                  <div class="flex flex-col gap-1">
                    <div class="flex items-center gap-1">
                      <HelpTooltip
                        v-if="memberLatencyFailed(row) && memberLatencyError(row)"
                        trigger="click"
                        width-class="w-80"
                        trigger-class="inline-flex items-center gap-1"
                      >
                        <template #trigger>
                          <span class="badge badge-danger cursor-pointer">
                            {{ t('admin.proxies.latencyFailed') }}
                          </span>
                          <Icon name="exclamationCircle" size="sm" class="cursor-pointer text-red-500" />
                        </template>
                        <div class="space-y-2">
                          <div class="select-text whitespace-pre-wrap break-words">{{ memberLatencyError(row) }}</div>
                          <button
                            type="button"
                            class="rounded border border-white/20 px-2 py-1 font-medium text-white transition-colors hover:bg-white/10"
                            :aria-label="t('common.copy')"
                            @click.stop="copyMemberLatencyError(row)"
                          >
                            {{ t('common.copy') }}
                          </button>
                        </div>
                      </HelpTooltip>
                      <span v-else-if="memberLatencyFailed(row)" class="badge badge-danger">
                        {{ t('admin.proxies.latencyFailed') }}
                      </span>
                      <span
                        v-else-if="typeof row.latency_ms === 'number'"
                        :class="['badge', row.latency_ms < 200 ? 'badge-success' : 'badge-warning']"
                      >
                        {{ row.latency_ms }}ms
                      </span>
                      <span v-else class="text-sm text-gray-400">-</span>
                      <HelpTooltip
                        v-if="!memberLatencyFailed(row) && memberLatencyError(row)"
                        :content="memberLatencyError(row)"
                        trigger-class="inline-flex items-center"
                      >
                        <template #trigger>
                          <Icon name="exclamationCircle" size="sm" class="text-red-500" />
                        </template>
                      </HelpTooltip>
                    </div>
                    <div
                      v-if="typeof row.quality_checked === 'number'"
                      class="flex items-center gap-1 text-xs text-gray-500 dark:text-gray-400"
                    >
                      <span>{{ t('admin.proxies.qualityInline', { grade: row.quality_grade || '-', score: row.quality_score ?? '-' }) }}</span>
                      <span class="badge" :class="qualityOverallClass(row.quality_status)">
                        {{ qualityOverallLabel(row.quality_status) }}
                      </span>
                    </div>
                  </div>
                </template>
                <template #cell-display_status="{ row }">
                  <span :class="statusBadgeClass(memberDisplayStatus(row))">{{ row.status_label || statusLabel(memberDisplayStatus(row)) }}</span>
                  <div class="mt-1 text-xs text-gray-500 dark:text-dark-400">
                    {{ t('admin.proxies.poolObservability.members.configurationLine', {
                      enabled: row.enabled ? t('admin.proxies.poolObservability.members.enabled') : t('admin.proxies.poolObservability.members.disabled'),
                      status: row.member_status || '-'
                    }) }}
                  </div>
                  <div v-if="row.display_status_reason" class="mt-0.5 text-xs text-gray-500 dark:text-dark-400">
                    {{ displayStatusReasonLabel(row.display_status_reason) }}
                  </div>
                </template>
                <template #cell-current_state="{ row }">
                  <span class="text-sm text-gray-700 dark:text-dark-200">{{ currentStateLabel(row) }}</span>
                </template>
                <template #cell-last_selected_at="{ row }">
                  <span class="text-xs text-gray-600 dark:text-dark-300">{{ formatDateTimeOrDash(row.last_selected_at) }}</span>
                </template>
                <template #cell-actions="{ row }">
                  <div class="flex items-center gap-1">
                    <button
                      type="button"
                      :data-testid="`proxy-pool-member-test-${row.member_id}`"
                      :disabled="testingMemberIds.has(row.member_id)"
                      class="flex flex-col items-center gap-0.5 rounded-lg p-1.5 text-gray-500 transition-colors hover:bg-emerald-50 hover:text-emerald-600 disabled:cursor-not-allowed disabled:opacity-50 dark:hover:bg-emerald-900/20 dark:hover:text-emerald-400"
                      @click="handleMemberTest(row)"
                    >
                      <Icon v-if="testingMemberIds.has(row.member_id)" name="refresh" size="sm" class="animate-spin" />
                      <Icon v-else name="checkCircle" size="sm" />
                      <span class="text-xs">{{ t('admin.proxies.testConnection') }}</span>
                    </button>
                    <button
                      type="button"
                      :data-testid="`proxy-pool-member-quality-${row.member_id}`"
                      :disabled="qualityCheckingMemberIds.has(row.member_id)"
                      class="flex flex-col items-center gap-0.5 rounded-lg p-1.5 text-gray-500 transition-colors hover:bg-blue-50 hover:text-blue-600 disabled:cursor-not-allowed disabled:opacity-50 dark:hover:bg-blue-900/20 dark:hover:text-blue-400"
                      @click="handleMemberQualityCheck(row)"
                    >
                      <Icon v-if="qualityCheckingMemberIds.has(row.member_id)" name="refresh" size="sm" class="animate-spin" />
                      <Icon v-else name="shield" size="sm" />
                      <span class="text-xs">{{ t('admin.proxies.qualityCheck') }}</span>
                    </button>
                    <button
                      type="button"
                      :data-testid="`proxy-pool-member-detail-${row.member_id}`"
                      :disabled="memberDetailLoading && selectedMember?.member_id === row.member_id"
                      class="flex flex-col items-center gap-0.5 rounded-lg p-1.5 text-gray-500 transition-colors hover:bg-gray-100 hover:text-primary-600 disabled:cursor-not-allowed disabled:opacity-50 dark:hover:bg-dark-700 dark:hover:text-primary-400"
                      @click="openMemberDetail(row)"
                    >
                      <Icon v-if="memberDetailLoading && selectedMember?.member_id === row.member_id" name="refresh" size="sm" class="animate-spin" />
                      <Icon v-else name="eye" size="sm" />
                      <span class="text-xs">{{ t('common.details') }}</span>
                    </button>
                    <button
                      type="button"
                      :data-testid="`proxy-pool-member-delete-${row.member_id}`"
                      :disabled="deletingMemberIds.has(row.member_id)"
                      class="flex flex-col items-center gap-0.5 rounded-lg p-1.5 text-gray-500 transition-colors hover:bg-red-50 hover:text-red-600 disabled:cursor-not-allowed disabled:opacity-50 dark:hover:bg-red-900/20 dark:hover:text-red-400"
                      @click="openMemberDelete(row)"
                    >
                      <Icon v-if="deletingMemberIds.has(row.member_id)" name="refresh" size="sm" class="animate-spin" />
                      <Icon v-else name="trash" size="sm" />
                      <span class="text-xs">{{ t('common.delete') }}</span>
                    </button>
                  </div>
                </template>
              </DataTable>
          </div>

          <Pagination
            v-if="memberPage.total > 0"
            class="shrink-0"
            :page="memberPage.page"
            :total="memberPage.total"
            :page-size="memberPage.page_size"
            :page-size-options="[20, 50, 100, 200]"
            @update:page="handleMemberPageChange"
            @update:pageSize="handleMemberPageSizeChange"
          />
        </section>

        <BaseDialog :show="memberDetailOpen" :title="memberDetailTitle" width="extra-wide" @close="closeMemberDetail">
          <section v-if="selectedMember" data-testid="proxy-pool-member-detail-dialog" class="max-h-[70vh] space-y-4 overflow-y-auto">
            <div v-if="memberDetailError" class="rounded-lg border border-red-200 bg-red-50 p-3 text-sm text-red-700 dark:border-red-800 dark:bg-red-900/20 dark:text-red-300">
              {{ memberDetailError }}
            </div>
            <div class="grid gap-2 text-xs md:grid-cols-2 xl:grid-cols-4">
              <InfoItem v-for="item in memberDetailItems" :key="item.key" :label="item.label" :value="item.value" :variant="item.variant" />
            </div>
            <div class="rounded-xl border border-gray-200 dark:border-dark-700">
              <div class="border-b border-gray-200 p-3 text-sm font-semibold text-gray-900 dark:border-dark-700 dark:text-white">
                {{ t('admin.proxies.poolObservability.logs.title') }}
              </div>
              <div v-if="memberDetailLoading && memberDetailLogs.length === 0" class="p-6 text-center text-sm text-gray-500 dark:text-dark-400">
                {{ t('admin.proxies.poolObservability.loading') }}
              </div>
              <div v-else-if="memberDetailLogs.length === 0" class="p-6 text-center text-sm text-gray-500 dark:text-dark-400">
                {{ t('admin.proxies.poolObservability.logs.empty') }}
              </div>
              <div v-else class="divide-y divide-gray-200 dark:divide-dark-700">
                <div v-for="log in memberDetailLogs" :key="log.seq" class="space-y-2 p-3 text-xs">
                  <div class="flex flex-wrap items-center gap-2">
                    <span class="font-semibold text-gray-900 dark:text-white">#{{ log.seq }}</span>
                    <span v-if="log.event_type" :data-testid="`proxy-pool-log-event-${log.seq}`" :class="eventTypeBadgeClass(log.event_type)">{{ eventTypeLabel(log.event_type) }}</span>
                    <span v-if="log.status_code" class="badge" :class="statusCodeClass(log.status_code)">{{ log.status_code }}</span>
                    <span class="text-gray-500 dark:text-dark-400">{{ formatDateTimeOrDash(log.created_at) }}</span>
                  </div>
                  <div class="break-all font-mono text-gray-700 dark:text-dark-200">{{ log.target_url || log.target_host || '-' }}</div>
                  <div v-if="log.error" class="break-all text-red-600 dark:text-red-400">{{ log.error }}</div>
                </div>
              </div>
            </div>
          </section>
        </BaseDialog>

        <BaseDialog
          :show="qualityReportOpen"
          :title="t('admin.proxies.poolObservability.members.qualityReportTitle')"
          width="normal"
          @close="closeQualityReport"
        >
          <div v-if="qualityReport" data-testid="proxy-pool-member-quality-report" class="space-y-4">
            <div class="rounded-lg border border-gray-200 bg-gray-50 p-4 dark:border-dark-600 dark:bg-dark-700">
              <div class="flex items-center justify-between gap-4">
                <div>
                  <div class="text-sm text-gray-500 dark:text-gray-400">
                    {{ qualityReportMember ? memberTitle(qualityReportMember) : '-' }}
                  </div>
                  <div class="mt-1 text-sm text-gray-700 dark:text-gray-200">
                    {{ qualityReport.summary }}
                  </div>
                </div>
                <div class="text-right">
                  <div class="text-2xl font-semibold text-gray-900 dark:text-white">{{ qualityReport.score }}</div>
                  <div class="text-xs text-gray-500 dark:text-gray-400">
                    {{ t('admin.proxies.qualityGrade', { grade: qualityReport.grade }) }}
                  </div>
                </div>
              </div>
              <div class="mt-3 grid grid-cols-2 gap-2 text-xs text-gray-600 dark:text-gray-300">
                <div>{{ t('admin.proxies.qualityExitIP') }}: {{ qualityReport.exit_ip || '-' }}</div>
                <div>{{ t('admin.proxies.qualityCountry') }}: {{ qualityReport.country || '-' }}</div>
                <div>
                  {{ t('admin.proxies.qualityBaseLatency') }}:
                  {{ typeof qualityReport.base_latency_ms === 'number' ? `${qualityReport.base_latency_ms}ms` : '-' }}
                </div>
                <div>{{ t('admin.proxies.qualityCheckedAt') }}: {{ formatQualityCheckedAt(qualityReport.checked_at) }}</div>
              </div>
            </div>

            <div class="max-h-80 overflow-auto rounded-lg border border-gray-200 dark:border-dark-600">
              <table class="min-w-full divide-y divide-gray-200 text-sm dark:divide-dark-700">
                <thead class="bg-gray-50 text-xs uppercase text-gray-500 dark:bg-dark-800 dark:text-dark-400">
                  <tr>
                    <th class="whitespace-nowrap px-3 py-2 text-left">{{ t('admin.proxies.qualityTableTarget') }}</th>
                    <th class="whitespace-nowrap px-3 py-2 text-left">{{ t('admin.proxies.qualityTableStatus') }}</th>
                    <th class="whitespace-nowrap px-3 py-2 text-left">HTTP</th>
                    <th class="whitespace-nowrap px-3 py-2 text-left">{{ t('admin.proxies.qualityTableLatency') }}</th>
                    <th class="px-3 py-2 text-left">{{ t('admin.proxies.qualityTableMessage') }}</th>
                  </tr>
                </thead>
                <tbody class="divide-y divide-gray-200 bg-white dark:divide-dark-700 dark:bg-dark-900">
                  <tr v-for="item in qualityReport.items" :key="item.target">
                    <td class="whitespace-nowrap px-3 py-2 text-gray-900 dark:text-white">{{ qualityTargetLabel(item.target) }}</td>
                    <td class="whitespace-nowrap px-3 py-2">
                      <span class="badge whitespace-nowrap" :class="qualityStatusClass(item.status)">{{ qualityStatusLabel(item.status) }}</span>
                    </td>
                    <td class="whitespace-nowrap px-3 py-2 text-gray-600 dark:text-gray-300">{{ item.http_status ?? '-' }}</td>
                    <td class="whitespace-nowrap px-3 py-2 text-gray-600 dark:text-gray-300">
                      {{ typeof item.latency_ms === 'number' ? `${item.latency_ms}ms` : '-' }}
                    </td>
                    <td class="px-3 py-2 text-gray-600 dark:text-gray-300">
                      <span>{{ item.message || '-' }}</span>
                      <span v-if="item.cf_ray" class="ml-1 text-xs text-gray-400">(cf-ray: {{ item.cf_ray }})</span>
                    </td>
                  </tr>
                </tbody>
              </table>
            </div>
          </div>
          <template #footer>
            <div class="flex justify-end">
              <button type="button" class="btn btn-secondary" @click="closeQualityReport()">{{ t('common.close') }}</button>
            </div>
          </template>
        </BaseDialog>

        <ConfirmDialog
          :show="memberDeleteOpen"
          :title="t('admin.proxies.poolObservability.members.deleteTitle')"
          :message="t('admin.proxies.poolObservability.members.deleteConfirm', { name: deletingMember ? memberTitle(deletingMember) : '-' })"
          :confirm-text="t('common.delete')"
          :cancel-text="t('common.cancel')"
          :loading="memberDeleteLoading"
          :loading-text="t('common.processing')"
          :danger="true"
          @confirm="confirmMemberDelete"
          @cancel="closeMemberDelete"
        />

        <BaseDialog :show="logsDialogOpen" :title="t('admin.proxies.poolObservability.logs.title')" width="extra-wide" @close="logsDialogOpen = false">
          <section data-testid="proxy-pool-logs-dialog" class="max-h-[70vh] overflow-y-auto rounded-xl border border-gray-200 bg-white dark:border-dark-700 dark:bg-dark-900">
          <div class="flex items-center justify-between border-b border-gray-200 p-4 dark:border-dark-700">
            <div>
              <h2 class="text-sm font-semibold text-gray-900 dark:text-white">{{ t('admin.proxies.poolObservability.logs.title') }}</h2>
              <p class="mt-1 text-sm text-gray-500 dark:text-dark-400">
                {{ t('admin.proxies.poolObservability.logs.description', { limit: logsPage?.limit || logsLimit }) }}
              </p>
            </div>
            <button type="button" class="btn btn-secondary btn-sm" :disabled="logsLoading" @click="loadLogs()">
              {{ t('common.refresh') }}
            </button>
          </div>

          <div v-if="logsLoading && logs.length === 0" class="p-8 text-center text-sm text-gray-500 dark:text-dark-400">
            {{ t('admin.proxies.poolObservability.loading') }}
          </div>
          <div v-else-if="logsError" class="p-6 text-sm text-red-600 dark:text-red-400">
            {{ logsError }}
          </div>
          <div v-else-if="logs.length === 0" class="p-8 text-center text-sm text-gray-500 dark:text-dark-400">
            {{ t('admin.proxies.poolObservability.logs.empty') }}
          </div>
          <div v-else class="divide-y divide-gray-200 dark:divide-dark-700">
            <div v-for="log in logs" :key="log.seq" class="space-y-3 p-4">
              <div class="flex flex-col gap-2 md:flex-row md:items-start md:justify-between">
                <div class="min-w-0">
                  <div class="flex flex-wrap items-center gap-2">
                    <span class="text-sm font-semibold text-gray-900 dark:text-white">#{{ log.seq }}</span>
                    <span v-if="log.event_type" :data-testid="`proxy-pool-log-event-${log.seq}`" :class="eventTypeBadgeClass(log.event_type)">{{ eventTypeLabel(log.event_type) }}</span>
                    <span v-if="log.status_code" class="badge" :class="statusCodeClass(log.status_code)">{{ log.status_code }}</span>
                    <span v-if="log.reason" class="rounded bg-gray-100 px-2 py-0.5 text-xs text-gray-600 dark:bg-dark-700 dark:text-dark-300">{{ log.reason }}</span>
                  </div>
                  <div class="mt-1 truncate font-mono text-xs text-gray-600 dark:text-dark-300" :title="log.target_url || log.target_host || ''">
                    {{ log.target_url || log.target_host || '-' }}
                  </div>
                </div>
                <div class="shrink-0 text-xs text-gray-500 dark:text-dark-400">
                  {{ formatDateTimeOrDash(log.created_at) }}
                </div>
              </div>

              <div class="grid gap-2 text-xs md:grid-cols-2 xl:grid-cols-4">
                <InfoItem v-if="log.member_id" :label="t('admin.proxies.poolObservability.logs.memberId')" :value="`#${log.member_id}`" />
                <InfoItem v-if="log.account_id" :label="t('admin.proxies.poolObservability.logs.accountId')" :value="String(log.account_id)" />
                <InfoItem v-if="log.status_code" :label="t('admin.proxies.poolObservability.logs.statusCode')" :value="String(log.status_code)" />
                <InfoItem v-if="log.error" :label="t('admin.proxies.poolObservability.logs.error')" :value="log.error" />
                <InfoItem v-if="log.latency_ms !== undefined && log.latency_ms !== null" :label="t('admin.proxies.poolObservability.logs.latency')" :value="`${log.latency_ms}ms`" />
                <InfoItem :label="t('admin.proxies.poolObservability.logs.targetHost')" :value="log.target_host" />
                <InfoItem :label="t('admin.proxies.poolObservability.logs.retryAfter')" :value="retryAfterLabel(log)" />
                <InfoItem :label="t('admin.proxies.poolObservability.logs.disabledUntil')" :value="formatDateTimeOrDash(log.disabled_until)" />
              </div>

              <details v-if="headerEntries(log).length" class="rounded-lg bg-gray-50 p-3 dark:bg-dark-800">
                <summary class="cursor-pointer text-xs font-medium text-gray-600 dark:text-dark-300">
                  {{ t('admin.proxies.poolObservability.logs.responseHeaders') }}
                </summary>
                <div class="mt-2 grid gap-1 text-xs md:grid-cols-2">
                  <div v-for="[key, value] in headerEntries(log)" :key="key" class="min-w-0">
                    <span class="font-mono text-gray-500 dark:text-dark-400">{{ key }}:</span>
                    <span class="ml-1 break-all text-gray-700 dark:text-dark-200">{{ value }}</span>
                  </div>
                </div>
              </details>
            </div>
          </div>
          </section>
        </BaseDialog>
        </div>
      </template>
    </div>
  </AppLayout>
</template>

<script setup lang="ts">
import { computed, defineComponent, h, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'

import { adminAPI } from '@/api/admin'
import { useAppStore } from '@/stores/app'
import DataTable from '@/components/common/DataTable.vue'
import Pagination from '@/components/common/Pagination.vue'
import Select from '@/components/common/Select.vue'
import AppLayout from '@/components/layout/AppLayout.vue'
import AutoRefreshButton from '@/components/common/AutoRefreshButton.vue'
import BaseDialog from '@/components/common/BaseDialog.vue'
import ConfirmDialog from '@/components/common/ConfirmDialog.vue'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import Icon from '@/components/icons/Icon.vue'
import { useAutoRefresh } from '@/composables/useAutoRefresh'
import { useClipboard } from '@/composables/useClipboard'
import { formatDateTime } from '@/utils/format'
import type { ProxyPoolMemberGeo, ProxyPoolObservabilityLogPage, ProxyPoolObservabilityMember, ProxyPoolObservabilitySnapshot, ProxyPoolObservabilityStatus, ProxyPoolSwitchLogEntry, ProxyQualityCheckResult, ProxyTestResult } from '@/types'
import type { Column, SortDescriptor } from '@/components/common/types'

const route = useRoute()
const router = useRouter()
const { t } = useI18n()
const appStore = useAppStore()
const { copyToClipboard } = useClipboard()

const proxyId = computed(() => Number(route.params.id))
const isValidProxyId = computed(() => Number.isFinite(proxyId.value) && proxyId.value > 0)

const InfoItem = defineComponent({
  name: 'InfoItem',
  props: {
    label: { type: String, required: true },
    value: { type: String, default: '' },
    variant: { type: String, default: 'default' },
  },
  setup(infoProps) {
    return () => {
      if (!infoProps.value) return null
      const isAddress = infoProps.variant === 'address'
      return h('div', {
        class: isAddress
          ? 'min-w-0 rounded bg-gray-50 p-3 dark:bg-dark-800 md:col-span-2 xl:col-span-4'
          : 'min-w-0 rounded bg-gray-50 p-2 dark:bg-dark-800',
        'data-testid': 'proxy-pool-detail-info-item',
        'data-variant': infoProps.variant,
      }, [
        h('div', { class: 'text-gray-500 dark:text-dark-400' }, infoProps.label),
        h('div', {
          class: isAddress
            ? 'mt-1 overflow-x-auto whitespace-nowrap rounded border border-gray-200 bg-white px-2 py-1.5 font-mono text-gray-700 dark:border-dark-700 dark:bg-dark-900 dark:text-dark-200'
            : 'mt-0.5 break-all font-mono text-gray-700 dark:text-dark-200',
          title: infoProps.value,
        }, infoProps.value),
      ])
    }
  },
})

const POOL_MEMBER_DEFAULT_SORTS: SortDescriptor[] = [{ key: 'last_selected_at', order: 'desc' }]
const POOL_MEMBER_SORTABLE_KEYS = new Set([
  'member_id',
  'in_use',
  'last_selected_at',
  'latency_ms',
])

const snapshot = ref<ProxyPoolObservabilitySnapshot | null>(null)
const members = ref<ProxyPoolObservabilityMember[]>([])
const memberTableRef = ref<InstanceType<typeof DataTable> | null>(null)
const logsPage = ref<ProxyPoolObservabilityLogPage | null>(null)
const snapshotLoading = ref(false)
const membersLoading = ref(false)
const logsLoading = ref(false)
const error = ref('')
const membersError = ref('')
const logsError = ref('')
const logsDialogOpen = ref(false)

const memberQuery = reactive<{
  status: ProxyPoolObservabilityStatus
  search: string
  sort_by?: string
  sort_order?: 'asc' | 'desc'
}>({
  status: 'all',
  search: '',
  sort_by: POOL_MEMBER_DEFAULT_SORTS[0].key,
  sort_order: POOL_MEMBER_DEFAULT_SORTS[0].order,
})
const memberSearchInput = ref('')
const memberPage = reactive({
  total: 0,
  page: 1,
  page_size: 20,
})
let memberSearchTimer: ReturnType<typeof setTimeout> | null = null
let suppressMemberWatchers = false

const logsLimit = 100
let snapshotController: AbortController | null = null
let membersController: AbortController | null = null
let memberGeosController: AbortController | null = null
let logsController: AbortController | null = null
let requestSeq = 0
let memberRequestSeq = 0
let memberDetailSeq = 0
let memberActionSeq = 0
const memberTestControllers = new Map<number, AbortController>()
const memberTestSeqs = new Map<number, number>()
const memberQualityControllers = new Map<number, AbortController>()
const memberQualitySeqs = new Map<number, number>()
let memberDeleteController: AbortController | null = null
let memberDeleteSeq = 0
let latestQualityReportSeq = 0

const poolLabel = computed(() => {
  const pool = snapshot.value?.pool
  if (!pool) return `#${proxyId.value}`
  return `${pool.pool_name || `#${pool.pool_id || proxyId.value}`} · ${pool.strategy || '-'} / ${pool.engine || '-'}`
})

const warmPool = computed(() => snapshot.value?.warm_pool)

const summaryCards = computed(() => {
  const summary = snapshot.value?.summary
  return [
    { key: 'member_count', label: t('admin.proxies.poolObservability.summary.memberCount'), value: summary?.member_count ?? 0 },
    { key: 'available_count', label: t('admin.proxies.poolObservability.summary.enabled'), value: summary?.available_count ?? 0 },
    { key: 'limited_count', label: t('admin.proxies.poolObservability.summary.rateLimited'), value: summary?.limited_count ?? 0 },
    { key: 'in_use_count', label: t('admin.proxies.poolObservability.summary.inUse'), value: summary?.in_use_count ?? 0 },
    { key: 'disabled_count', label: t('admin.proxies.poolObservability.summary.disabled'), value: summary?.disabled_count ?? 0 },
    { key: 'unreachable_count', label: t('admin.proxies.poolObservability.summary.unreachable'), value: summary?.unreachable_count ?? 0 },
    { key: 'recent_switch_count', label: t('admin.proxies.poolObservability.summary.recentSwitch'), value: summary?.recent_switch_count ?? 0 },
  ]
})

const statusOptions = computed(() => [
  { value: 'all', label: t('admin.proxies.poolObservability.status.all') },
  { value: 'enabled', label: t('admin.proxies.poolObservability.status.enabled') },
  { value: 'rate_limited', label: t('admin.proxies.poolObservability.status.rate_limited') },
  { value: 'unreachable', label: t('admin.proxies.poolObservability.status.unreachable') },
  { value: 'disabled', label: t('admin.proxies.poolObservability.status.disabled') },
  { value: 'in_use', label: t('admin.proxies.poolObservability.status.in_use') },
])

const memberColumns = computed<Column[]>(() => [
  { key: 'member_id', label: t('admin.proxies.poolObservability.members.columns.member'), sortable: true, class: 'min-w-[260px]' },
  { key: 'location', label: t('admin.proxies.poolObservability.members.columns.location'), class: 'min-w-[160px]' },
  { key: 'latency_ms', label: t('admin.proxies.poolObservability.members.columns.latency'), sortable: true, class: 'min-w-[120px]' },
  { key: 'display_status', label: t('admin.proxies.poolObservability.members.columns.status'), class: 'min-w-[160px]' },
  { key: 'current_state', label: t('admin.proxies.poolObservability.members.columns.currentState'), class: 'min-w-[140px]' },
  { key: 'last_selected_at', label: t('admin.proxies.poolObservability.members.columns.lastSelectedAt'), sortable: true, class: 'min-w-[170px]' },
  { key: 'actions', label: t('common.actions'), class: 'min-w-[300px]' },
])

const selectedMember = ref<ProxyPoolObservabilityMember | null>(null)
const memberDetailLogsPage = ref<ProxyPoolObservabilityLogPage | null>(null)
const memberDetailOpen = ref(false)
const memberDetailLoading = ref(false)
const memberDetailError = ref('')
const memberDetailLimit = 100
let memberDetailController: AbortController | null = null
const testingMemberIds = ref<Set<number>>(new Set())
const qualityCheckingMemberIds = ref<Set<number>>(new Set())
const deletingMemberIds = ref<Set<number>>(new Set())
const qualityReportOpen = ref(false)
const qualityReportMember = ref<ProxyPoolObservabilityMember | null>(null)
const qualityReport = ref<ProxyQualityCheckResult | null>(null)
const memberDeleteOpen = ref(false)
const deletingMember = ref<ProxyPoolObservabilityMember | null>(null)
const memberDeleteLoading = computed(() => Boolean(deletingMember.value && deletingMemberIds.value.has(deletingMember.value.member_id)))

const logs = computed(() => logsPage.value?.items || [])
const memberDetailLogs = computed(() => memberDetailLogsPage.value?.items || [])
const memberDetailTitle = computed(() => selectedMember.value ? `${memberTitle(selectedMember.value)} #${selectedMember.value.member_id}` : '')
const refreshing = computed(() => snapshotLoading.value || membersLoading.value || logsLoading.value || memberDetailLoading.value)
const isCanceled = (err: any) => err?.name === 'CanceledError' || err?.code === 'ERR_CANCELED' || err?.name === 'AbortError'

function abortMemberActions() {
  memberActionSeq += 1
  for (const controller of memberTestControllers.values()) controller.abort()
  for (const controller of memberQualityControllers.values()) controller.abort()
  memberDeleteController?.abort()
  memberTestControllers.clear()
  memberTestSeqs.clear()
  memberQualityControllers.clear()
  memberQualitySeqs.clear()
  memberDeleteController = null
  memberDeleteSeq = memberActionSeq
}

function abortAll() {
  snapshotController?.abort()
  membersController?.abort()
  memberGeosController?.abort()
  logsController?.abort()
  memberDetailController?.abort()
  memberDetailSeq += 1
  abortMemberActions()
  snapshotController = null
  membersController = null
  memberGeosController = null
  logsController = null
  memberDetailController = null
}

function restoreMemberDefaultSort() {
  memberQuery.sort_by = POOL_MEMBER_DEFAULT_SORTS[0].key
  memberQuery.sort_order = POOL_MEMBER_DEFAULT_SORTS[0].order
  memberTableRef.value?.setSortState(POOL_MEMBER_DEFAULT_SORTS)
}

function resetState() {
  snapshot.value = null
  members.value = []
  logsPage.value = null
  error.value = ''
  membersError.value = ''
  logsError.value = ''
  logsDialogOpen.value = false
  memberDetailOpen.value = false
  selectedMember.value = null
  memberDetailLogsPage.value = null
  memberDetailError.value = ''
  memberDetailLoading.value = false
  testingMemberIds.value = new Set()
  qualityCheckingMemberIds.value = new Set()
  deletingMemberIds.value = new Set()
  qualityReportOpen.value = false
  qualityReportMember.value = null
  qualityReport.value = null
  memberDeleteOpen.value = false
  deletingMember.value = null
  memberPage.total = 0
  memberPage.page = 1
  memberPage.page_size = 20
  memberQuery.status = 'all'
  memberQuery.search = ''
  restoreMemberDefaultSort()
  memberSearchInput.value = ''
}

async function loadSnapshot(seq = requestSeq) {
  if (!isValidProxyId.value) return
  snapshotController?.abort()
  snapshotController = new AbortController()
  snapshotLoading.value = true
  error.value = ''
  try {
    const data = await adminAPI.proxies.getPoolObservability(proxyId.value, { signal: snapshotController.signal })
    if (seq !== requestSeq) return
    snapshot.value = data
  } catch (err: any) {
    if (isCanceled(err) || seq !== requestSeq) return
    error.value = err?.message || t('admin.proxies.poolObservability.loadFailed')
  } finally {
    if (seq === requestSeq) snapshotLoading.value = false
  }
}

async function loadMembers(seq = requestSeq) {
  if (!isValidProxyId.value) return
  const memberSeq = ++memberRequestSeq
  membersController?.abort()
  memberGeosController?.abort()
  membersController = new AbortController()
  membersLoading.value = true
  membersError.value = ''
  try {
    const sortParams = memberQuery.sort_by && memberQuery.sort_order
      ? { sort_by: memberQuery.sort_by, sort_order: memberQuery.sort_order }
      : {}
    const page = await adminAPI.proxies.listPoolObservabilityMembers(
      proxyId.value,
      {
        page: memberPage.page,
        page_size: Math.min(memberPage.page_size, 200),
        status: memberQuery.status,
        search: memberQuery.search,
        ...sortParams,
      },
      { signal: membersController.signal }
    )
    if (seq !== requestSeq || memberSeq !== memberRequestSeq) return
    const pageMembers = (page.data || []).map(member => ({
      ...member,
      exit_ip: undefined,
      country: undefined,
      country_code: undefined,
      region: undefined,
      city: undefined,
      geo_checked_at: undefined,
    }))
    members.value = pageMembers
    memberPage.total = page.total || 0
    memberPage.page = page.page || memberPage.page
    memberPage.page_size = page.page_size || memberPage.page_size

    const memberIds = pageMembers.map(member => member.member_id).filter(memberId => memberId > 0)
    if (memberIds.length === 0) return
    memberGeosController = new AbortController()
    try {
      const geos = await adminAPI.proxies.getPoolObservabilityMemberGeos(
        proxyId.value,
        memberIds,
        { signal: memberGeosController.signal }
      )
      if (seq !== requestSeq || memberSeq !== memberRequestSeq) return
      const geoByMemberId = new Map<number, ProxyPoolMemberGeo>(geos.map(geo => [geo.member_id, geo]))
      members.value = pageMembers.map(member => {
        const geo = geoByMemberId.get(member.member_id)
        return geo ? { ...member, ...geo } : member
      })
    } catch (err: any) {
      if (!isCanceled(err) && seq === requestSeq && memberSeq === memberRequestSeq) {
        members.value = pageMembers
      }
    }
  } catch (err: any) {
    if (isCanceled(err) || seq !== requestSeq || memberSeq !== memberRequestSeq) return
    membersError.value = err?.message || t('admin.proxies.poolObservability.members.loadFailed')
  } finally {
    if (seq === requestSeq && memberSeq === memberRequestSeq) membersLoading.value = false
  }
}

async function loadLogs(seq = requestSeq) {
  if (!isValidProxyId.value) return
  logsController?.abort()
  logsController = new AbortController()
  logsLoading.value = true
  logsError.value = ''
  try {
    const data = await adminAPI.proxies.getPoolObservabilityLogs(proxyId.value, logsLimit, { signal: logsController.signal })
    if (seq !== requestSeq) return
    logsPage.value = data
  } catch (err: any) {
    if (isCanceled(err) || seq !== requestSeq) return
    logsError.value = err?.message || t('admin.proxies.poolObservability.logs.loadFailed')
  } finally {
    if (seq === requestSeq) logsLoading.value = false
  }
}

async function loadAll() {
  if (!isValidProxyId.value) return
  requestSeq += 1
  const seq = requestSeq
  await Promise.all([loadSnapshot(seq), loadMembers(seq), loadLogs(seq)])
}

function refreshAll() {
  if (!isValidProxyId.value) return Promise.resolve()
  autoRefresh.resetCountdown()
  return loadAll()
}

function goBack() {
  router.push({ name: 'AdminProxies' })
}

function openLogsDialog() {
  logsDialogOpen.value = true
}

function closeMemberDetail() {
  memberDetailOpen.value = false
  memberDetailSeq += 1
  memberDetailController?.abort()
  memberDetailController = null
  memberDetailLoading.value = false
}

async function openMemberDetail(row: ProxyPoolObservabilityMember) {
  const poolId = proxyId.value
  const detailSeq = ++memberDetailSeq
  selectedMember.value = row
  memberDetailLogsPage.value = null
  memberDetailError.value = ''
  memberDetailOpen.value = true
  memberDetailController?.abort()
  const controller = new AbortController()
  memberDetailController = controller
  memberDetailLoading.value = true
  try {
    const detail = await adminAPI.proxies.getPoolObservabilityMemberDetail(poolId, row.member_id, memberDetailLimit, { signal: controller.signal })
    if (detailSeq !== memberDetailSeq || poolId !== proxyId.value || selectedMember.value?.member_id !== row.member_id) return
    selectedMember.value = detail.member ? { ...row, ...detail.member } : row
    memberDetailLogsPage.value = detail.logs || null
  } catch (err: any) {
    if (!isCanceled(err) && detailSeq === memberDetailSeq && poolId === proxyId.value && selectedMember.value?.member_id === row.member_id) {
      memberDetailError.value = err?.message || t('admin.proxies.poolObservability.members.loadFailed')
    }
  } finally {
    if (detailSeq === memberDetailSeq) {
      memberDetailLoading.value = false
      if (memberDetailController === controller) memberDetailController = null
    }
  }
}

function setMemberLoading(target: typeof testingMemberIds, memberId: number, loading: boolean) {
  const next = new Set(target.value)
  if (loading) next.add(memberId)
  else next.delete(memberId)
  target.value = next
}

function updateMember(memberId: number, updates: Partial<ProxyPoolObservabilityMember>) {
  const index = members.value.findIndex(member => member.member_id === memberId)
  if (index < 0) return
  members.value[index] = { ...members.value[index], ...updates }
}

function applyConnectivityDisplayStatus(
  member: ProxyPoolObservabilityMember | undefined,
  updates: Partial<ProxyPoolObservabilityMember>,
  reachable: boolean,
) {
  const currentStatus = member ? memberDisplayStatus(member) : 'enabled'
  if (currentStatus === 'disabled' || currentStatus === 'rate_limited') return
  if (!reachable) {
    updates.display_status = 'unreachable'
    updates.status_label = statusLabel('unreachable')
    updates.display_status_reason = 'network_or_probe_failure'
    return
  }
  updates.display_status = 'enabled'
  updates.status_label = statusLabel('enabled')
  updates.display_status_reason = 'healthy'
}

function applyMemberTestResult(memberId: number, result: ProxyTestResult) {
  const member = members.value.find(item => item.member_id === memberId)
  const updates: Partial<ProxyPoolObservabilityMember> = {
    connectivity_status: result.success ? 'reachable' : 'unreachable',
    latency_status: result.success ? 'success' : 'failed',
    latency_message: result.message,
  }
  applyConnectivityDisplayStatus(member, updates, result.success)
  if (result.success) {
    updates.latency_ms = result.latency_ms
    updates.exit_ip = result.ip_address
    updates.country = result.country
    updates.country_code = result.country_code
    updates.region = result.region
    updates.city = result.city
  } else {
    updates.latency_ms = null
  }
  updateMember(memberId, updates)
}

function summarizeQualityStatus(result: ProxyQualityCheckResult): ProxyPoolObservabilityMember['quality_status'] {
  if (result.challenge_count > 0) return 'challenge'
  if (result.failed_count > 0) return 'failed'
  if (result.warn_count > 0) return 'warn'
  return 'healthy'
}

function applyMemberQualityResult(memberId: number, result: ProxyQualityCheckResult) {
  const member = members.value.find(item => item.member_id === memberId)
  const baseStep = result.items.find(item => item.target === 'base_connectivity')
  const updates: Partial<ProxyPoolObservabilityMember> = {
    quality_status: summarizeQualityStatus(result),
    quality_score: result.score,
    quality_grade: result.grade,
    quality_summary: result.summary,
    quality_checked: result.checked_at,
    exit_ip: result.exit_ip,
    country: result.country,
    country_code: result.country_code,
  }
  if (baseStep?.status === 'pass') {
    updates.connectivity_status = 'reachable'
    updates.latency_status = 'success'
    updates.latency_ms = result.base_latency_ms
    updates.latency_message = result.summary
    applyConnectivityDisplayStatus(member, updates, true)
  } else if (baseStep) {
    updates.connectivity_status = 'unreachable'
    updates.latency_status = 'failed'
    updates.latency_ms = null
    updates.latency_message = baseStep.message || result.summary
    applyConnectivityDisplayStatus(member, updates, false)
  }
  updateMember(memberId, updates)
}

function actionErrorMessage(err: any, fallbackKey: string): string {
  return err?.response?.data?.detail || err?.message || t(fallbackKey)
}

async function handleMemberTest(row: ProxyPoolObservabilityMember) {
  const poolId = proxyId.value
  const memberId = row.member_id
  const actionSeq = ++memberActionSeq
  memberTestControllers.get(memberId)?.abort()
  const controller = new AbortController()
  memberTestControllers.set(memberId, controller)
  memberTestSeqs.set(memberId, actionSeq)
  setMemberLoading(testingMemberIds, memberId, true)
  try {
    const result = await adminAPI.proxies.testPoolObservabilityMember(poolId, memberId, { signal: controller.signal })
    if (memberTestSeqs.get(memberId) !== actionSeq || poolId !== proxyId.value) return
    applyMemberTestResult(memberId, result)
    if (result.success) {
      appStore.showSuccess(result.latency_ms
        ? t('admin.proxies.poolObservability.members.testSuccessWithLatency', { latency: result.latency_ms })
        : t('admin.proxies.poolObservability.members.testSuccess'))
    } else {
      appStore.showError(result.message || t('admin.proxies.poolObservability.members.testFailed'))
    }
  } catch (err: any) {
    if (isCanceled(err) || memberTestSeqs.get(memberId) !== actionSeq || poolId !== proxyId.value) return
    const message = actionErrorMessage(err, 'admin.proxies.poolObservability.members.testFailed')
    applyMemberTestResult(memberId, { success: false, message })
    appStore.showError(message)
  } finally {
    if (memberTestSeqs.get(memberId) === actionSeq) {
      memberTestSeqs.delete(memberId)
      if (memberTestControllers.get(memberId) === controller) memberTestControllers.delete(memberId)
      setMemberLoading(testingMemberIds, memberId, false)
    }
  }
}

async function handleMemberQualityCheck(row: ProxyPoolObservabilityMember) {
  const poolId = proxyId.value
  const memberId = row.member_id
  const actionSeq = ++memberActionSeq
  latestQualityReportSeq = actionSeq
  closeQualityReport(false)
  memberQualityControllers.get(memberId)?.abort()
  const controller = new AbortController()
  memberQualityControllers.set(memberId, controller)
  memberQualitySeqs.set(memberId, actionSeq)
  setMemberLoading(qualityCheckingMemberIds, memberId, true)
  try {
    const result = await adminAPI.proxies.checkPoolObservabilityMemberQuality(poolId, memberId, { signal: controller.signal })
    if (memberQualitySeqs.get(memberId) !== actionSeq || latestQualityReportSeq !== actionSeq || poolId !== proxyId.value) return
    applyMemberQualityResult(memberId, result)
    qualityReportMember.value = members.value.find(member => member.member_id === memberId) || row
    qualityReport.value = result
    qualityReportOpen.value = true
    appStore.showSuccess(t('admin.proxies.poolObservability.members.qualityCheckDone', { score: result.score, grade: result.grade }))
  } catch (err: any) {
    if (isCanceled(err) || memberQualitySeqs.get(memberId) !== actionSeq || latestQualityReportSeq !== actionSeq || poolId !== proxyId.value) return
    closeQualityReport(false)
    appStore.showError(actionErrorMessage(err, 'admin.proxies.poolObservability.members.qualityCheckFailed'))
  } finally {
    if (memberQualitySeqs.get(memberId) === actionSeq) {
      memberQualitySeqs.delete(memberId)
      if (memberQualityControllers.get(memberId) === controller) memberQualityControllers.delete(memberId)
      setMemberLoading(qualityCheckingMemberIds, memberId, false)
    }
  }
}

function closeQualityReport(invalidateRequest = true) {
  if (invalidateRequest) latestQualityReportSeq = ++memberActionSeq
  qualityReportOpen.value = false
  qualityReportMember.value = null
  qualityReport.value = null
}

function openMemberDelete(row: ProxyPoolObservabilityMember) {
  if (memberDeleteLoading.value) return
  deletingMember.value = row
  memberDeleteOpen.value = true
}

function closeMemberDelete() {
  if (memberDeleteLoading.value) return
  memberDeleteOpen.value = false
  deletingMember.value = null
}

async function confirmMemberDelete() {
  const row = deletingMember.value
  if (!row || memberDeleteLoading.value) return
  const poolId = proxyId.value
  const actionSeq = ++memberActionSeq
  memberDeleteSeq = actionSeq
  memberDeleteController?.abort()
  const controller = new AbortController()
  memberDeleteController = controller
  setMemberLoading(deletingMemberIds, row.member_id, true)
  try {
    await adminAPI.proxies.deletePoolObservabilityMember(poolId, row.member_id, { signal: controller.signal })
    if (memberDeleteSeq !== actionSeq || poolId !== proxyId.value || deletingMember.value?.member_id !== row.member_id) return
    memberDeleteOpen.value = false
    deletingMember.value = null
    if (members.value.length === 1 && memberPage.page > 1) memberPage.page -= 1
    await loadAll()
    if (memberDeleteSeq === actionSeq && poolId === proxyId.value) {
      appStore.showSuccess(t('admin.proxies.poolObservability.members.deleteSuccess'))
    }
  } catch (err: any) {
    if (isCanceled(err) || memberDeleteSeq !== actionSeq || poolId !== proxyId.value) return
    appStore.showError(actionErrorMessage(err, 'admin.proxies.poolObservability.members.deleteFailed'))
  } finally {
    if (memberDeleteSeq === actionSeq) {
      if (memberDeleteController === controller) memberDeleteController = null
      setMemberLoading(deletingMemberIds, row.member_id, false)
    }
  }
}

function normalizeMemberSorts(sorts: unknown): SortDescriptor[] {
  if (!Array.isArray(sorts)) return []
  for (const candidate of sorts) {
    const item = candidate as Partial<SortDescriptor> | null | undefined
    const key = typeof item?.key === 'string' ? item.key.trim() : ''
    const order = item?.order
    if (POOL_MEMBER_SORTABLE_KEYS.has(key) && (order === 'asc' || order === 'desc')) {
      return [{ key, order }]
    }
  }
  return []
}

function applyMemberSort(sort: SortDescriptor | null) {
  if (sort) {
    memberQuery.sort_by = sort.key
    memberQuery.sort_order = sort.order
  } else {
    delete memberQuery.sort_by
    delete memberQuery.sort_order
  }
  memberPage.page = 1
  loadMembers()
}

function handleMemberSort(key: string, order: 'asc' | 'desc') {
  const [sort] = normalizeMemberSorts([{ key, order }])
  if (!sort) return
  applyMemberSort(sort)
}

function handleMemberSortStateChange(sorts: SortDescriptor[]) {
  if (sorts.length === 0) {
    applyMemberSort(null)
    return
  }
  const [sort] = normalizeMemberSorts(sorts)
  if (sort) applyMemberSort(sort)
}

function handleMemberStatusChange(value?: string | number | boolean | null) {
  if (typeof value === 'string') {
    memberQuery.status = value as ProxyPoolObservabilityStatus
  }
  if (suppressMemberWatchers || !isValidProxyId.value) return
  memberPage.page = 1
  loadMembers()
}

function handleMemberPageChange(page: number) {
  memberPage.page = page
  loadMembers()
}

function handleMemberPageSizeChange(pageSize: number) {
  memberPage.page_size = Math.min(pageSize, 200)
  memberPage.page = 1
  loadMembers()
}

function resetMemberFilters() {
  if (memberSearchTimer) {
    clearTimeout(memberSearchTimer)
    memberSearchTimer = null
  }
  suppressMemberWatchers = true
  memberQuery.status = 'all'
  memberQuery.search = ''
  restoreMemberDefaultSort()
  memberSearchInput.value = ''
  memberPage.page = 1
  queueMicrotask(() => {
    suppressMemberWatchers = false
  })
  loadMembers()
}

function memberTitle(member: ProxyPoolObservabilityMember): string {
  return member.name || member.display_address || '-'
}

function currentStateLabel(member: ProxyPoolObservabilityMember): string {
  return member.current_state_label || (member.in_use > 0 ? `使用中(${member.in_use})` : '空闲')
}

function memberDisplayStatus(member: ProxyPoolObservabilityMember): string {
  return member.display_status || member.status || 'enabled'
}

function formatDateTimeOrDash(value?: string | null): string {
  return value ? formatDateTime(value) || '-' : '-'
}

function latencyLabel(value?: number | null): string {
  return typeof value === 'number' ? `${value}ms` : '-'
}

function memberLatencyError(member: ProxyPoolObservabilityMember): string {
  return member.latency_status === 'failed' ? member.latency_message || '' : ''
}

function memberLatencyFailed(member: ProxyPoolObservabilityMember): boolean {
  return member.latency_status === 'failed'
}

function copyMemberLatencyError(member: ProxyPoolObservabilityMember) {
  void copyToClipboard(memberLatencyError(member))
}

function displayStatusReasonLabel(reason: string): string {
  const knownReasons = new Set([
    'member_disabled',
    'rate_limited',
    'network_or_probe_failure',
    'probe_or_network_failure',
    'cooldown',
    'request_in_flight',
    'healthy',
  ])
  if (knownReasons.has(reason)) {
    return t(`admin.proxies.poolObservability.members.reasons.${reason}`)
  }
  return t('admin.proxies.poolObservability.members.reasons.unknown', { reason })
}

function memberLocationLabel(member: ProxyPoolObservabilityMember): string {
  const parts = [member.country, member.city].filter(Boolean)
  if (parts.length > 0) return parts.join(' · ')
  return member.country_code || '-'
}

function flagUrl(code: string): string {
  return `https://unpkg.com/flag-icons/flags/4x3/${code.toLowerCase()}.svg`
}

function statusLabel(status?: string): string {
  const key = status || 'available'
  return t(`admin.proxies.poolObservability.status.${key}`)
}

const knownEventTypes = new Set([
  'rate_limit_switch',
  'status_switch',
  'network_switch',
  'probe_failure',
  'member_disabled',
])

function eventTypeLabel(eventType?: string): string {
  const key = eventType && knownEventTypes.has(eventType) ? eventType : 'unknown'
  return t(`admin.proxies.poolObservability.logs.eventTypes.${key}`)
}

function eventTypeBadgeClass(eventType?: string): string {
  const base = 'badge '
  switch (eventType) {
    case 'rate_limit_switch':
      return `${base}badge-warning`
    case 'status_switch':
      return `${base}badge-primary`
    case 'network_switch':
      return `${base}badge-danger`
    case 'probe_failure':
      return `${base}badge-gray`
    case 'member_disabled':
      return `${base}badge-danger`
    default:
      return `${base}badge-gray`
  }
}

function statusBadgeClass(status?: string): string {
  const base = 'badge '
  switch (status) {
    case 'rate_limited':
    case 'limited':
      return `${base}badge-warning`
    case 'in_use':
      return `${base}badge-primary`
    case 'enabled':
    case 'available':
      return `${base}badge-success`
    case 'disabled':
      return `${base}badge-danger`
    case 'unreachable':
    case 'inactive':
      return `${base}badge-gray`
    default:
      return `${base}badge-gray`
  }
}

function statusCodeClass(code: number): string {
  if (code === 429) return 'badge-warning'
  if (code >= 500) return 'badge-danger'
  if (code >= 400) return 'badge-warning'
  return 'badge-success'
}

function qualityOverallClass(status?: string): string {
  if (status === 'healthy') return 'badge-success'
  if (status === 'warn') return 'badge-warning'
  return 'badge-danger'
}

function qualityOverallLabel(status?: string): string {
  if (status === 'healthy') return t('admin.proxies.qualityStatusHealthy')
  if (status === 'warn') return t('admin.proxies.qualityStatusWarn')
  if (status === 'challenge') return t('admin.proxies.qualityStatusChallenge')
  return t('admin.proxies.qualityStatusFail')
}

function qualityStatusClass(status: string): string {
  if (status === 'pass') return 'badge-success'
  if (status === 'warn') return 'badge-warning'
  return 'badge-danger'
}

function qualityStatusLabel(status: string): string {
  if (status === 'pass') return t('admin.proxies.qualityStatusPass')
  if (status === 'warn') return t('admin.proxies.qualityStatusWarn')
  if (status === 'challenge') return t('admin.proxies.qualityStatusChallenge')
  return t('admin.proxies.qualityStatusFail')
}

function qualityTargetLabel(target: string): string {
  switch (target) {
    case 'base_connectivity':
      return t('admin.proxies.qualityTargetBase')
    case 'chatgpt_login':
      return t('admin.proxies.qualityTargetChatGPTLogin')
    case 'openai':
      return 'OpenAI'
    case 'anthropic':
      return 'Anthropic'
    case 'google':
      return 'Google'
    default:
      return target
  }
}

function formatQualityCheckedAt(timestamp: number): string {
  return new Date(timestamp * 1000).toLocaleString()
}

function retryAfterLabel(log: ProxyPoolSwitchLogEntry): string {
  const parts = [log.retry_after_raw, log.retry_after_seconds ? t('admin.proxies.poolObservability.seconds', { seconds: log.retry_after_seconds }) : ''].filter(Boolean)
  return parts.join(' / ')
}

function retryAfterMemberLabel(member: ProxyPoolObservabilityMember): string {
  const parts = [member.last_retry_after_raw, member.last_retry_after_seconds ? t('admin.proxies.poolObservability.seconds', { seconds: member.last_retry_after_seconds }) : ''].filter(Boolean)
  return parts.join(' / ')
}

function valueText(value: unknown): string {
  if (value === undefined || value === null || value === '') return '-'
  if (typeof value === 'boolean') return value ? 'true' : 'false'
  return String(value)
}

function memberDetailFieldLabel(key: string): string {
  return t(`admin.proxies.poolObservability.members.details.fields.${key}`)
}

function memberDetailFieldVariant(key: string): string {
  return ['rawUrl', 'normalizedUrl', 'displayAddress'].includes(key) ? 'address' : 'default'
}

const memberDetailItems = computed(() => {
  const member = selectedMember.value
  if (!member) return []
  return [
    ['rawUrl', member.raw_url],
    ['normalizedUrl', member.normalized_url],
    ['displayAddress', member.display_address],
    ['scheme', member.scheme],
    ['exitIp', member.exit_ip],
    ['country', member.country],
    ['countryCode', member.country_code],
    ['region', member.region],
    ['city', member.city],
    ['geoCheckedAt', formatDateTimeOrDash(member.geo_checked_at)],
    ['latency', latencyLabel(member.latency_ms)],
    ['weight', member.weight],
    ['priority', member.priority],
    ['sortOrder', member.sort_order],
    ['status', member.status_label || statusLabel(memberDisplayStatus(member))],
    ['currentState', currentStateLabel(member)],
    ['assignedAccountId', member.assigned_account_id],
    ['enabled', member.enabled],
    ['memberStatus', member.member_status],
    ['disabledUntil', formatDateTimeOrDash(member.disabled_until)],
    ['lastDisabledUntil', formatDateTimeOrDash(member.last_disabled_until)],
    ['inUse', member.in_use],
    ['totalSelections', member.total_selections],
    ['recentSwitchCount', member.recent_switch_count],
    ['successCount', member.success_count],
    ['failureCount', member.failure_count],
    ['consecutiveFailures', member.consecutive_failures],
    ['lastCheckedAt', formatDateTimeOrDash(member.last_checked_at)],
    ['lastSelectedAt', formatDateTimeOrDash(member.last_selected_at)],
    ['lastFailureAt', formatDateTimeOrDash(member.last_failure_at)],
    ['lastError', member.last_error],
    ['lastTargetUrl', member.last_target_url],
    ['lastTargetHost', member.last_target_host],
    ['lastStatusCode', member.last_status_code],
    ['retryAfter', retryAfterMemberLabel(member)],
  ].map(([key, value]) => ({ key: String(key), label: memberDetailFieldLabel(String(key)), value: valueText(value), variant: memberDetailFieldVariant(String(key)) }))
})

function headerEntries(log: ProxyPoolSwitchLogEntry): Array<[string, string]> {
  return Object.entries(log.response_headers || {}).filter(([, value]) => value !== undefined && value !== null && String(value) !== '')
}

const autoRefresh = useAutoRefresh({
  storageKey: 'proxy-pool-observability-page-auto-refresh',
  intervals: [5, 10, 30, 60] as const,
  defaultInterval: 10,
  onRefresh: refreshAll,
  shouldPause: () => !isValidProxyId.value || refreshing.value,
})

watch(
  proxyId,
  () => {
    abortAll()
    requestSeq += 1
    resetState()
    if (!isValidProxyId.value) {
      autoRefresh.stop()
      return
    }
    loadAll()
    if (autoRefresh.enabled.value) autoRefresh.start()
  },
  { immediate: true }
)

watch(memberSearchInput, (value) => {
  if (memberSearchTimer) {
    clearTimeout(memberSearchTimer)
    memberSearchTimer = null
  }
  if (suppressMemberWatchers) return
  memberSearchTimer = setTimeout(() => {
    memberSearchTimer = null
    memberQuery.search = value.trim()
    if (!isValidProxyId.value) return
    memberPage.page = 1
    loadMembers()
  }, 300)
})

onMounted(() => {
  if (isValidProxyId.value && autoRefresh.enabled.value) autoRefresh.start()
})

onBeforeUnmount(() => {
  abortAll()
  if (memberSearchTimer) clearTimeout(memberSearchTimer)
})
</script>
