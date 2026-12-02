<template>
  <AppLayout>
    <div class="space-y-6">
      <section class="card overflow-hidden">
        <div class="flex flex-wrap items-center justify-between gap-3 p-4">
          <div>
            <h1 class="text-lg font-semibold text-gray-900 dark:text-white">{{ t('admin.mailServices.title') }}</h1>
            <p class="mt-1 text-sm text-gray-500 dark:text-dark-300">
              {{ t('admin.mailServices.description') }}
            </p>
          </div>
          <div class="flex flex-wrap items-center gap-2">
            <button
              type="button"
              class="btn btn-secondary"
              :disabled="providersLoading"
              data-test="reload-providers-button"
              @click="loadProviders(selectedProviderId)"
            >
              {{ t('admin.mailServices.actions.refresh') }}
            </button>
            <button
              type="button"
              class="btn btn-secondary"
              data-test="manage-providers-button"
              @click="showProvidersDialog = true"
            >
              {{ t('admin.mailServices.actions.manageProviders') }}
            </button>
            <button
              type="button"
              class="btn btn-primary"
              :disabled="!selectedProvider"
              data-test="open-import-mailboxes-button"
              @click="openMailboxImportDialog"
            >
              {{ t('admin.mailServices.actions.openImportMailboxes') }}
            </button>
          </div>
        </div>

        <div v-if="providerError" class="border-t border-red-200 bg-red-50 px-4 py-3 text-sm text-red-700 dark:border-red-900/60 dark:bg-red-900/20 dark:text-red-300">
          {{ providerError }}
        </div>
      </section>

      <section v-if="selectedProvider" class="card overflow-visible">
        <div class="border-b border-gray-200 p-4 dark:border-dark-700">
          <div class="flex flex-wrap items-start justify-between gap-3">
            <div>
              <h2 class="text-base font-semibold text-gray-900 dark:text-white">
                {{ t('admin.mailServices.mailboxes.title', { name: selectedProvider.name }) }}
              </h2>
              <p class="mt-1 text-sm text-gray-500 dark:text-dark-300">
                {{ t('admin.mailServices.mailboxes.description') }}
              </p>
            </div>
            <div class="flex flex-wrap items-center gap-2">
              <div class="min-w-48">
                <Select
                  :model-value="selectedProviderId"
                  :options="providerSelectOptions"
                  data-test="mailbox-provider-select"
                  @change="handleMailboxProviderChange"
                />
              </div>
              <button
                type="button"
                class="btn btn-secondary"
                :disabled="mailboxesLoading"
                data-test="reload-mailboxes-button"
                @click="loadMailboxes(selectedProvider.id)"
              >
                {{ t('admin.mailServices.actions.reloadMailboxes') }}
              </button>
            </div>
          </div>
        </div>

        <div v-if="mailboxError" class="border-b border-red-200 bg-red-50 px-4 py-3 text-sm text-red-700 dark:border-red-900/60 dark:bg-red-900/20 dark:text-red-300">
          {{ mailboxError }}
        </div>

        <div class="grid min-h-[calc(100vh-260px)] items-stretch gap-0 divide-y divide-gray-200 dark:divide-dark-700 xl:grid-cols-[320px_minmax(280px,420px)_1fr] xl:divide-x xl:divide-y-0" data-test="mailbox-three-column-layout">
          <aside class="flex min-h-[calc(100vh-260px)] min-w-0 flex-col bg-white dark:bg-dark-900" data-test="mailbox-list-panel">
            <div class="space-y-3 border-b border-gray-200 p-4 dark:border-dark-700">
              <div>
                <h3 class="text-sm font-semibold text-gray-900 dark:text-white">{{ t('admin.mailServices.mailboxes.allTitle') }}</h3>
                <p class="mt-1 text-xs text-gray-500 dark:text-dark-400">{{ t('admin.mailServices.mailboxes.count', { count: filteredMailboxes.length }) }}</p>
              </div>
              <input
                v-model="mailboxSearch"
                type="search"
                class="input w-full text-sm"
                :placeholder="t('admin.mailServices.mailboxes.searchPlaceholder')"
                data-test="mailbox-search-input"
              />
            </div>

            <div v-if="mailboxesLoading" class="flex items-center gap-2 p-4 text-sm text-gray-500 dark:text-dark-300">
              <LoadingSpinner size="sm" />
              {{ t('admin.mailServices.messages.loadingList') }}
            </div>

            <div v-else-if="filteredMailboxes.length === 0" class="p-4">
              <EmptyState
                :title="t('admin.mailServices.mailboxes.emptyTitle')"
                :description="t('admin.mailServices.mailboxes.emptyDescription')"
              />
            </div>

            <div v-else class="flex min-h-0 flex-1 flex-col">
              <div class="min-h-0 flex-1 overflow-y-auto p-2" data-test="mailbox-scroll-list" @scroll="closeMailboxActions">
                <div
                  v-for="mailbox in paginatedMailboxes"
                  :key="mailbox.id"
                  class="relative group rounded-lg border p-2 transition-colors"
                  :class="previewMailbox?.id === mailbox.id ? 'border-primary-400 bg-primary-50 dark:border-primary-700 dark:bg-primary-900/30' : 'border-transparent hover:border-gray-200 hover:bg-gray-50 dark:hover:border-dark-700 dark:hover:bg-dark-800'"
                  :data-test="`mailbox-list-row-${mailbox.id}`"
                  @contextmenu.prevent="openMailboxActions(mailbox, $event)"
                >
                  <div class="flex items-start gap-2">
                    <button
                      type="button"
                      class="min-w-0 flex-1 break-all text-left text-sm font-medium text-gray-900 dark:text-white"
                      :data-test="`mailbox-list-item-${mailbox.id}`"
                      @click="previewMailboxMessages(mailbox)"
                    >
                      {{ mailbox.email }}
                    </button>
                    <button
                      type="button"
                      class="rounded px-2 py-1 text-sm font-semibold text-gray-500 hover:bg-gray-100 hover:text-gray-700 dark:text-dark-300 dark:hover:bg-dark-700 dark:hover:text-white"
                      :data-test="`mailbox-actions-button-${mailbox.id}`"
                      @click.stop="toggleMailboxActions(mailbox, $event)"
                    >
                      ...
                    </button>
                  </div>

                  <p v-if="requiresMailboxCredentials(selectedProvider.type)" class="mt-1 text-xs text-gray-500 dark:text-dark-400" :data-test="`mailbox-credentials-status-${mailbox.id}`">
                    {{ t(mailbox.credentials_configured ? 'admin.mailServices.mailboxes.credentialsConfigured' : 'admin.mailServices.mailboxes.credentialsMissing') }}
                  </p>
                  <p v-if="mailbox.bound_account" class="mt-1 truncate text-xs text-gray-500 dark:text-dark-400">{{ mailbox.bound_account.name }}</p>

                  <div
                    v-if="activeMailboxMenuId === mailbox.id"
                    class="fixed z-[80] w-36 rounded-lg border border-gray-200 bg-white py-1 shadow-lg dark:border-dark-700 dark:bg-dark-800"
                    :style="mailboxMenuPosition ? { top: `${mailboxMenuPosition.top}px`, left: `${mailboxMenuPosition.left}px` } : undefined"
                    :data-test="`mailbox-actions-menu-${mailbox.id}`"
                    @click.stop
                  >
                    <button
                      v-if="requiresMailboxCredentials(selectedProvider.type)"
                      type="button"
                      class="block w-full px-3 py-2 text-left text-sm text-gray-700 hover:bg-gray-50 dark:text-gray-200 dark:hover:bg-dark-700"
                      :data-test="`edit-mailbox-credentials-${mailbox.id}`"
                      @click="openMailboxCredentials(mailbox)"
                    >{{ t('admin.mailServices.actions.editCredentials') }}</button>
                    <button
                      type="button"
                      class="block w-full px-3 py-2 text-left text-sm text-gray-700 hover:bg-gray-50 dark:text-gray-200 dark:hover:bg-dark-700"
                      :disabled="mailboxActionId === mailbox.id || (requiresMailboxCredentials(selectedProvider.type) && !mailbox.credentials_configured)"
                      :data-test="`test-mailbox-${mailbox.id}`"
                      @click="testMailboxReceiving(mailbox)"
                    >{{ t('admin.mailServices.actions.testMailbox') }}</button>
                    <button
                      type="button"
                      class="block w-full px-3 py-2 text-left text-sm text-gray-700 hover:bg-gray-50 dark:text-gray-200 dark:hover:bg-dark-700"
                      :disabled="mailboxActionId === mailbox.id"
                      :data-test="`toggle-mailbox-${mailbox.id}`"
                      @click="toggleMailboxFromMenu(mailbox)"
                    >
                      {{ mailbox.status === 'active' ? t('admin.mailServices.actions.disable') : t('admin.mailServices.actions.enable') }}
                    </button>
                    <button
                      type="button"
                      class="block w-full px-3 py-2 text-left text-sm text-red-600 hover:bg-red-50 dark:text-red-300 dark:hover:bg-red-900/20"
                      :disabled="mailboxActionId === mailbox.id"
                      :data-test="`delete-mailbox-${mailbox.id}`"
                      @click="removeMailboxFromMenu(mailbox)"
                    >
                      {{ t('admin.mailServices.actions.delete') }}
                    </button>
                  </div>
                </div>
              </div>

              <Pagination
                v-if="filteredMailboxes.length > mailboxPageSize"
                :page="mailboxPage"
                :total="filteredMailboxes.length"
                :page-size="mailboxPageSize"
                :show-page-size-selector="false"
                :show-jump="false"
                :page-size-options="[mailboxPageSize]"
                data-test="mailbox-pagination"
                @update:page="mailboxPage = $event"
              />
            </div>
          </aside>

          <section class="min-w-0 bg-white dark:bg-dark-900" data-test="message-list-panel">
            <div class="flex items-center justify-between gap-3 border-b border-gray-200 p-4 dark:border-dark-700">
              <div class="min-w-0">
                <h3 class="text-sm font-semibold text-gray-900 dark:text-white">{{ t('admin.mailServices.messages.listTitle') }}</h3>
                <p class="mt-1 truncate text-xs text-gray-500 dark:text-dark-400">{{ previewMailbox?.email || t('admin.mailServices.messages.selectMailbox') }}</p>
              </div>
              <button
                v-if="previewMailbox"
                type="button"
                class="btn btn-sm btn-secondary"
                :disabled="messagesLoading"
                data-test="reload-messages-button"
                @click="previewMailboxMessages(previewMailbox)"
              >
                {{ t('admin.mailServices.actions.reloadMessages') }}
              </button>
            </div>

            <div v-if="messageError" class="m-4 rounded-lg border border-red-200 bg-red-50 px-3 py-2 text-sm text-red-700 dark:border-red-900/60 dark:bg-red-900/20 dark:text-red-300">
              {{ messageError }}
            </div>

            <div v-if="messagesLoading" class="flex items-center gap-2 p-4 text-sm text-gray-500 dark:text-dark-300">
              <LoadingSpinner size="sm" />
              {{ t('admin.mailServices.messages.loadingList') }}
            </div>

            <div v-else-if="!previewMailbox" class="p-6 text-center text-sm text-gray-500 dark:text-dark-300">
              {{ t('admin.mailServices.messages.selectMailbox') }}
            </div>

            <div v-else-if="messages.length === 0" class="p-6 text-center text-sm text-gray-500 dark:text-dark-300">
              {{ t('admin.mailServices.messages.empty') }}
            </div>

            <div v-else class="max-h-[640px] space-y-2 overflow-auto p-2">
              <button
                v-for="message in messages"
                :key="message.id"
                type="button"
                class="w-full rounded-lg border px-3 py-2 text-left text-sm transition-colors"
                :class="selectedMessage?.id === message.id ? 'border-primary-400 bg-primary-50 text-primary-900 dark:border-primary-700 dark:bg-primary-900/30 dark:text-primary-100' : 'border-gray-200 bg-white text-gray-700 hover:border-primary-300 dark:border-dark-700 dark:bg-dark-900 dark:text-gray-200'"
                :disabled="messageLoading"
                :data-test="`message-item-${message.id}`"
                @click="loadMessage(message)"
              >
                <span class="block truncate font-medium">{{ message.subject || t('admin.mailServices.messages.noSubject') }}</span>
                <span class="mt-1 block truncate text-xs text-gray-500 dark:text-dark-400">{{ message.from || '-' }}</span>
                <span class="mt-1 block truncate text-xs text-gray-400 dark:text-dark-500">{{ formatDate(message.date) }}</span>
              </button>
            </div>
          </section>

          <section class="min-w-0 bg-gray-50 dark:bg-dark-800" data-test="message-detail-panel">
            <div class="border-b border-gray-200 p-4 dark:border-dark-700">
              <h3 class="text-sm font-semibold text-gray-900 dark:text-white">{{ t('admin.mailServices.messages.detailTitle') }}</h3>
              <p class="mt-1 text-xs text-gray-500 dark:text-dark-400">{{ t('admin.mailServices.messages.previewDescription') }}</p>
            </div>

            <div class="p-4">
              <div v-if="messageLoading" class="flex items-center gap-2 py-6 text-sm text-gray-500 dark:text-dark-300">
                <LoadingSpinner size="sm" />
                {{ t('admin.mailServices.messages.loadingBody') }}
              </div>

              <div v-else-if="selectedMessage" class="space-y-4" data-test="message-detail">
                <div>
                  <h4 class="text-lg font-semibold text-gray-900 dark:text-white" data-test="message-subject">
                    {{ selectedMessage.subject || t('admin.mailServices.messages.noSubject') }}
                  </h4>
                  <dl class="mt-2 grid gap-1 text-sm text-gray-600 dark:text-dark-300 sm:grid-cols-[72px_1fr]">
                    <dt class="font-medium">{{ t('admin.mailServices.messages.from') }}</dt>
                    <dd data-test="message-from">{{ selectedMessage.from || '-' }}</dd>
                    <dt class="font-medium">{{ t('admin.mailServices.messages.date') }}</dt>
                    <dd data-test="message-date">{{ formatDate(selectedMessage.date) }}</dd>
                  </dl>
                </div>

                <div>
                  <h5 class="mb-1 text-sm font-medium text-gray-900 dark:text-white">{{ t('admin.mailServices.messages.text') }}</h5>
                  <pre class="max-h-64 overflow-auto whitespace-pre-wrap rounded bg-white p-3 text-xs text-gray-800 dark:bg-dark-900 dark:text-gray-100" data-test="message-text">{{ selectedMessage.text || '-' }}</pre>
                </div>

                <div>
                  <h5 class="mb-1 text-sm font-medium text-gray-900 dark:text-white">{{ t('admin.mailServices.messages.htmlText') }}</h5>
                  <pre class="max-h-64 overflow-auto whitespace-pre-wrap rounded bg-white p-3 text-xs text-gray-800 dark:bg-dark-900 dark:text-gray-100" data-test="message-html">{{ selectedMessage.html || '-' }}</pre>
                </div>
              </div>

              <div v-else class="py-6 text-center text-sm text-gray-500 dark:text-dark-300">
                {{ t('admin.mailServices.messages.selectMessage') }}
              </div>
            </div>
          </section>
        </div>
      </section>

      <section v-else class="card p-8">
        <EmptyState
          :title="t('admin.mailServices.providers.selectTitle')"
          :description="t('admin.mailServices.providers.selectDescription')"
          :action-text="t('admin.mailServices.actions.createProvider')"
          @action="openCreateProviderDialog"
        />
      </section>
    </div>

    <BaseDialog
      :show="showProvidersDialog"
      :title="t('admin.mailServices.actions.manageProviders')"
      width="wide"
      @close="showProvidersDialog = false"
    >
      <div class="space-y-4" data-test="providers-management-dialog">
        <div class="flex flex-wrap items-center justify-between gap-3">
          <div>
            <h2 class="text-base font-semibold text-gray-900 dark:text-white">{{ t('admin.mailServices.providers.heading') }}</h2>
            <p class="mt-1 text-sm text-gray-500 dark:text-dark-300">{{ t('admin.mailServices.providers.helper') }}</p>
          </div>
          <button
            type="button"
            class="btn btn-primary"
            data-test="create-provider-button"
            @click="openCreateProviderDialog"
          >
            {{ t('admin.mailServices.actions.createProvider') }}
          </button>
        </div>

        <div v-if="providerError" class="rounded-lg border border-red-200 bg-red-50 px-3 py-2 text-sm text-red-700 dark:border-red-900/60 dark:bg-red-900/20 dark:text-red-300">
          {{ providerError }}
        </div>

        <DataTable :columns="providerColumns" :data="providers" :loading="providersLoading">
          <template #cell-name="{ row }">
            <button
              type="button"
              class="text-left font-medium text-primary-600 hover:text-primary-700 dark:text-primary-400 dark:hover:text-primary-300"
              :data-test="`select-provider-${row.id}`"
              @click="selectProvider(row)"
            >
              {{ row.name }}
            </button>
            <span v-if="selectedProviderId === row.id" class="ml-2 rounded bg-primary-50 px-2 py-0.5 text-xs text-primary-700 dark:bg-primary-900/30 dark:text-primary-300">
              {{ t('admin.mailServices.providers.current') }}
            </span>
          </template>

          <template #cell-type="{ value }">
            <span class="badge badge-gray">{{ value }}</span>
          </template>

          <template #cell-state="{ row }">
            <div class="flex flex-col gap-1">
              <StatusBadge :status="row.enabled ? 'active' : 'disabled'" :label="row.enabled ? t('admin.mailServices.providers.enabled') : t('admin.mailServices.providers.disabled')" />
              <span v-if="row.is_default" class="inline-flex w-fit rounded bg-emerald-50 px-2 py-0.5 text-xs font-medium text-emerald-700 dark:bg-emerald-900/30 dark:text-emerald-300">
                {{ t('admin.mailServices.providers.default') }}
              </span>
            </div>
          </template>

          <template #cell-base_url="{ row }">
            <code class="code text-xs" :data-test="`provider-base-url-${row.id}`" :title="providerConnectionLabel(row)">{{ providerConnectionLabel(row) }}</code>
          </template>

          <template #cell-actions="{ row }">
            <div class="flex flex-wrap items-center gap-1.5">
              <button
                type="button"
                class="btn btn-sm btn-secondary"
                :data-test="`edit-provider-${row.id}`"
                @click="openEditProviderDialog(row)"
              >
                {{ t('admin.mailServices.actions.edit') }}
              </button>
              <button
                type="button"
                class="btn btn-sm btn-secondary"
                :disabled="providerAction?.id === row.id || row.is_default"
                :data-test="`set-default-provider-${row.id}`"
                @click="setDefault(row)"
              >
                {{ t('admin.mailServices.actions.setDefault') }}
              </button>
              <button
                type="button"
                class="btn btn-sm btn-secondary"
                :disabled="providerAction?.id === row.id"
                :data-test="`test-provider-${row.id}`"
                @click="testProviderConnection(row)"
              >
                {{ providerAction?.id === row.id && providerAction?.action === 'test' ? t('admin.mailServices.actions.testing') : t('admin.mailServices.actions.test') }}
              </button>
              <button
                type="button"
                class="btn btn-sm btn-danger"
                :disabled="providerAction?.id === row.id"
                :data-test="`delete-provider-${row.id}`"
                @click="removeProvider(row)"
              >
                {{ t('admin.mailServices.actions.delete') }}
              </button>
            </div>
          </template>

          <template #empty>
            <EmptyState
              :title="t('admin.mailServices.providers.emptyTitle')"
              :description="t('admin.mailServices.providers.emptyDescription')"
              :action-text="t('admin.mailServices.actions.createProvider')"
              @action="openCreateProviderDialog"
            />
          </template>
        </DataTable>
      </div>
    </BaseDialog>

    <BaseDialog
      :show="showMailboxImportDialog"
      :title="t('admin.mailServices.actions.openImportMailboxes')"
      width="wide"
      @close="closeMailboxImportDialog"
    >
      <div class="space-y-4" data-test="mailbox-import-dialog">
        <form class="space-y-4" data-test="mailbox-import-form" @submit.prevent="handleImportMailboxes">
          <div>
            <label class="input-label mb-1.5 block">{{ t('admin.mailServices.form.importProviderLabel') }}</label>
            <Select
              :model-value="importProviderId"
              :disabled="importLoading"
              :options="providerSelectOptions"
              data-test="mailbox-import-provider-select"
              @change="handleImportProviderChange"
            />
          </div>
          <TextArea
            v-model="importText"
            :disabled="importLoading"
            autocomplete="off"
            :label="t('admin.mailServices.form.importMailboxesLabel')"
            :placeholder="importMailboxesPlaceholder"
            rows="8"
            data-test="mailbox-import-textarea"
          />
          <p class="text-xs text-gray-500 dark:text-dark-400">
            {{ t(`admin.mailServices.form.importHints.${requiresMailboxCredentials(selectedImportProvider?.type) ? selectedImportProvider?.type : 'inbucket'}`) }}
          </p>
          <ul v-if="parsedImport.errors.length" class="space-y-1 text-xs text-red-600 dark:text-red-300" data-test="import-validation-errors">
            <li v-for="error in parsedImport.errors" :key="error.line">{{ t('admin.mailServices.form.importLineError', { line: error.line, reason: t(`admin.mailServices.form.importErrors.${error.reason}`) }) }}</li>
          </ul>
          <ul v-if="parsedImport.previews.length" class="max-h-40 overflow-y-auto text-xs text-gray-600 dark:text-dark-300" data-test="import-preview">
            <li v-for="item in parsedImport.previews" :key="item.line">{{ item.email }}<span v-if="item.clientId"> · {{ item.clientId }}</span><span v-if="item.username"> · {{ item.username }}</span></li>
          </ul>
          <button
            type="submit"
            class="btn btn-primary"
            :disabled="importLoading || !selectedImportProvider || parsedImport.errors.length > 0"
            data-test="import-mailboxes-button"
          >
            {{ importLoading ? t('admin.mailServices.actions.importing') : t('admin.mailServices.actions.importMailboxes') }}
          </button>

          <div v-if="importResult" class="rounded-lg border border-gray-200 bg-gray-50 p-3 text-sm dark:border-dark-700 dark:bg-dark-800" data-test="import-result">
            <div class="flex flex-wrap gap-3 text-gray-700 dark:text-gray-200">
              <span>{{ t('admin.mailServices.feedback.importCreated') }}: <strong>{{ importResult.created }}</strong></span>
              <span>{{ t('admin.mailServices.feedback.importSkipped') }}: <strong>{{ importResult.skipped }}</strong></span>
              <span v-if="typeof importResult.updated === 'number'">{{ t('admin.mailServices.feedback.importUpdated') }}: <strong>{{ importResult.updated }}</strong></span>
            </div>
            <ul v-if="importResult.errors?.length" class="mt-2 space-y-1 text-xs text-red-600 dark:text-red-300">
              <li v-for="(item, index) in importResult.errors" :key="index">
                <template v-if="!requiresMailboxCredentials(selectedImportProvider?.type)">{{ item.email || item.mailbox || t('admin.mailServices.feedback.unknownMailbox') }}: {{ item.error }}</template>
                <template v-else>{{ t('admin.mailServices.errors.importItem') }}</template>
              </li>
            </ul>
          </div>
        </form>
      </div>

      <template #footer>
        <button type="button" class="btn btn-secondary" :disabled="importLoading" @click="closeMailboxImportDialog">
          {{ t('admin.mailServices.actions.cancel') }}
        </button>
      </template>
    </BaseDialog>

    <BaseDialog
      :show="showProviderDialog"
      :title="providerDialogTitle"
      width="wide"
      @close="closeProviderDialog"
    >
      <form id="mail-provider-form" class="space-y-4" data-test="provider-form" @submit.prevent="saveProvider">
        <div class="grid gap-4 md:grid-cols-2">
          <Input
            v-model="providerForm.name"
            :label="t('admin.mailServices.form.nameLabel')"
            placeholder="Inbucket Local"
            required
            data-test="provider-name-input"
          />
          <div>
            <label class="input-label mb-1.5 block">{{ t('admin.mailServices.form.typeLabel') }}</label>
            <Select
              v-model="providerForm.type"
              :options="providerTypeOptions"
              :disabled="!!editingProvider"
              data-test="provider-type-select"
            />
          </div>
        </div>

        <p class="input-hint">{{ t('admin.mailServices.form.providerTestHint') }}</p>
        <Input
          v-if="providerForm.type === 'inbucket'"
          v-model="providerForm.base_url"
          :label="t('admin.mailServices.form.baseUrlLabel')"
          placeholder="http://127.0.0.1:9000"
          required
          data-test="provider-base-url-input"
        />

        <div v-if="providerForm.type === 'imap'" class="grid gap-4 md:grid-cols-2">
          <Input v-model="providerForm.host" :label="t('admin.mailServices.form.imapHost')" placeholder="imap.example.com" required data-test="provider-imap-host-input" />
          <Input v-model="providerForm.port" type="number" min="1" max="65535" :label="t('admin.mailServices.form.imapPort')" placeholder="993" required data-test="provider-imap-port-input" />
          <p class="input-hint">{{ t('admin.mailServices.form.imapTlsHint') }}</p>
        </div>
        <div class="grid gap-4 md:grid-cols-3">
          <Input
            v-model="providerForm.timeout_seconds"
            type="number"
            :label="t('admin.mailServices.form.timeoutSecondsLabel')"
            placeholder="30"
            data-test="provider-timeout-input"
          />
          <Input
            v-model="providerForm.poll_interval_seconds"
            type="number"
            :label="t('admin.mailServices.form.pollIntervalSecondsLabel')"
            placeholder="2"
            data-test="provider-poll-interval-input"
          />
          <Input
            v-model="providerForm.max_wait_seconds"
            type="number"
            :label="t('admin.mailServices.form.maxWaitSecondsLabel')"
            placeholder="60"
            data-test="provider-max-wait-input"
          />
        </div>

        <div class="grid gap-3 md:grid-cols-3">
          <label class="flex items-center gap-3 rounded-lg border border-gray-200 p-3 dark:border-dark-700">
            <Toggle v-model="providerForm.enabled" />
            <span class="text-sm font-medium text-gray-700 dark:text-gray-200">{{ t('admin.mailServices.form.enabled') }}</span>
          </label>
          <label class="flex items-center gap-3 rounded-lg border border-gray-200 p-3 dark:border-dark-700">
            <Toggle v-model="providerForm.is_default" />
            <span class="text-sm font-medium text-gray-700 dark:text-gray-200">{{ t('admin.mailServices.form.default') }}</span>
          </label>
          <label v-if="providerForm.type === 'inbucket'" class="flex items-center gap-3 rounded-lg border border-gray-200 p-3 dark:border-dark-700">
            <Toggle v-model="providerForm.delete_after_fetch" />
            <span class="text-sm font-medium text-gray-700 dark:text-gray-200">{{ t('admin.mailServices.form.deleteAfterFetch') }}</span>
          </label>
        </div>
      </form>

      <template #footer>
        <button type="button" class="btn btn-secondary" :disabled="savingProvider" @click="closeProviderDialog">
          {{ t('admin.mailServices.actions.cancel') }}
        </button>
        <button
          type="submit"
          form="mail-provider-form"
          class="btn btn-primary"
          :disabled="savingProvider"
          data-test="save-provider-button"
        >
          {{ savingProvider ? t('admin.mailServices.actions.saving') : t('admin.mailServices.actions.save') }}
        </button>
      </template>
    </BaseDialog>

    <BaseDialog :show="!!editingMailbox" :title="t('admin.mailServices.actions.editCredentials')" @close="closeMailboxCredentials">
      <form id="mailbox-credentials-form" class="space-y-4" data-test="mailbox-credentials-form" @submit.prevent="saveMailboxCredentials">
        <p class="text-sm text-gray-700 dark:text-gray-200">{{ editingMailbox?.email }}</p>
        <template v-if="selectedProvider?.type === 'outlook'">
          <Input v-model="mailboxCredentialsForm.client_id" :label="t('admin.mailServices.form.clientId')" autocomplete="off" data-test="mailbox-client-id-input" />
          <Input v-model="mailboxCredentialsForm.refresh_token" type="password" :label="t('admin.mailServices.form.refreshToken')" autocomplete="new-password" data-test="mailbox-refresh-token-input" />
        </template>
        <template v-else-if="selectedProvider?.type === 'imap'">
          <Input v-model="mailboxCredentialsForm.username" :label="t('admin.mailServices.form.imapUsername')" autocomplete="off" data-test="mailbox-username-input" />
          <Input v-model="mailboxCredentialsForm.password" type="password" :label="t('admin.mailServices.form.imapPassword')" autocomplete="new-password" data-test="mailbox-password-input" />
        </template>
        <p class="input-hint">{{ t('admin.mailServices.form.keepSecretHint') }}</p>
        <p class="input-hint">{{ t('admin.mailServices.form.mailboxTestHint') }}</p>
      </form>
      <template #footer>
        <button type="button" class="btn btn-secondary" :disabled="savingMailboxCredentials" @click="closeMailboxCredentials">{{ t('admin.mailServices.actions.cancel') }}</button>
        <button type="submit" form="mailbox-credentials-form" class="btn btn-primary" :disabled="savingMailboxCredentials" data-test="save-mailbox-credentials-button">{{ t('admin.mailServices.actions.save') }}</button>
      </template>
    </BaseDialog>
  </AppLayout>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useAppStore } from '@/stores/app'
import { extractApiErrorMessage } from '@/utils/apiError'
import { parseMailboxImport, requiresMailboxCredentials } from '@/utils/mailServices'
import * as mailServicesAPI from '@/api/admin/mailServices'
import type {
  ImportMailboxesRequest,
  MailMessage,
  MailMessageSummary,
  MailProvider,
  MailProviderConfig,
  MailProviderType,
  Mailbox,
  MailboxImportResult,
  MailboxCredentials,
  UpsertMailProviderRequest,
} from '@/api/admin/mailServices'
import type { Column } from '@/components/common/types'
import AppLayout from '@/components/layout/AppLayout.vue'
import BaseDialog from '@/components/common/BaseDialog.vue'
import DataTable from '@/components/common/DataTable.vue'
import EmptyState from '@/components/common/EmptyState.vue'
import Input from '@/components/common/Input.vue'
import Pagination from '@/components/common/Pagination.vue'
import LoadingSpinner from '@/components/common/LoadingSpinner.vue'
import Select from '@/components/common/Select.vue'
import StatusBadge from '@/components/common/StatusBadge.vue'
import TextArea from '@/components/common/TextArea.vue'
import Toggle from '@/components/common/Toggle.vue'

interface ProviderFormState {
  name: string
  type: MailProviderType
  enabled: boolean
  is_default: boolean
  base_url: string
  host: string
  port: string
  timeout_seconds: string
  poll_interval_seconds: string
  max_wait_seconds: string
  delete_after_fetch: boolean
}

const appStore = useAppStore()
const { t } = useI18n()

const providers = ref<MailProvider[]>([])
const providersLoading = ref(false)
const providerError = ref('')
const selectedProviderId = ref<number | null>(null)
const showProvidersDialog = ref(false)
const showProviderDialog = ref(false)
const editingProvider = ref<MailProvider | null>(null)
const savingProvider = ref(false)
const providerAction = ref<{ id: number; action: 'delete' | 'default' | 'test' } | null>(null)

const mailboxes = ref<Mailbox[]>([])
const mailboxesLoading = ref(false)
const mailboxError = ref('')
const mailboxSearch = ref('')
const mailboxPage = ref(1)
const mailboxPageSize = ref(10)
const activeMailboxMenuId = ref<number | null>(null)
const mailboxMenuPosition = ref<{ top: number; left: number } | null>(null)
const showMailboxImportDialog = ref(false)
const importProviderId = ref<number | null>(null)
const importText = ref('')
const importLoading = ref(false)
const importResult = ref<MailboxImportResult | null>(null)
const mailboxActionId = ref<number | null>(null)
const editingMailbox = ref<Mailbox | null>(null)
const savingMailboxCredentials = ref(false)
const mailboxCredentialsForm = reactive({ client_id: '', refresh_token: '', username: '', password: '' })

const previewMailbox = ref<Mailbox | null>(null)
const messages = ref<MailMessageSummary[]>([])
const selectedMessage = ref<MailMessage | null>(null)
const messagesLoading = ref(false)
const messageLoading = ref(false)
const messageError = ref('')

const providerForm = reactive<ProviderFormState>({
  name: '',
  type: 'inbucket',
  enabled: true,
  is_default: false,
  base_url: '',
  host: '',
  port: '993',
  timeout_seconds: '30',
  poll_interval_seconds: '2',
  max_wait_seconds: '60',
  delete_after_fetch: false,
})

const providerTypeOptions = [
  { value: 'inbucket', label: 'Inbucket' },
  { value: 'outlook', label: 'Outlook OAuth' },
  { value: 'imap', label: 'IMAP' },
]

const providerColumns = computed<Column[]>(() => [
  { key: 'name', label: t('admin.mailServices.providers.columns.name') },
  { key: 'type', label: t('admin.mailServices.providers.columns.type') },
  { key: 'state', label: t('admin.mailServices.providers.columns.state') },
  { key: 'base_url', label: t('admin.mailServices.providers.columns.baseUrl') },
  { key: 'actions', label: t('admin.mailServices.providers.columns.actions') },
])

const providerSelectOptions = computed(() => providers.value.map(provider => ({
  value: provider.id,
  label: provider.name,
})))

const selectedProvider = computed(() => {
  if (selectedProviderId.value == null) return null
  return providers.value.find(provider => provider.id === selectedProviderId.value) || null
})

const selectedImportProvider = computed(() => {
  const id = importProviderId.value ?? selectedProviderId.value
  if (id == null) return null
  return providers.value.find(provider => provider.id === id) || null
})

const importMailboxesPlaceholder = computed(() => {
  const type = selectedImportProvider.value?.type
  const providerType = type && ['inbucket', 'outlook', 'imap'].includes(type) ? type : 'default'
  return t(`admin.mailServices.form.importMailboxesPlaceholderByType.${providerType}`)
})
const parsedImport = computed(() => parseMailboxImport(importText.value, selectedImportProvider.value?.type || 'inbucket'))

const filteredMailboxes = computed(() => {
  const query = mailboxSearch.value.trim().toLowerCase()
  if (!query) return mailboxes.value
  return mailboxes.value.filter(mailbox => mailbox.email.toLowerCase().includes(query))
})

const mailboxTotalPages = computed(() => Math.max(1, Math.ceil(filteredMailboxes.value.length / mailboxPageSize.value)))

const paginatedMailboxes = computed(() => {
  const start = (mailboxPage.value - 1) * mailboxPageSize.value
  return filteredMailboxes.value.slice(start, start + mailboxPageSize.value)
})

const providerDialogTitle = computed(() => (
  editingProvider.value
    ? t('admin.mailServices.providers.editTitle')
    : t('admin.mailServices.providers.createTitle')
))

watch(mailboxSearch, () => {
  mailboxPage.value = 1
  closeMailboxActions()
})

watch(mailboxTotalPages, (totalPages) => {
  if (mailboxPage.value > totalPages) mailboxPage.value = totalPages
})

function closeMailboxActions(): void {
  activeMailboxMenuId.value = null
  mailboxMenuPosition.value = null
}

function resolveMailboxMenuPosition(event?: MouseEvent): { top: number; left: number } {
  const menuWidth = 144
  const menuHeight = requiresMailboxCredentials(selectedProvider.value?.type) ? 176 : 136
  const padding = 8
  const viewportWidth = typeof window === 'undefined' ? 1024 : window.innerWidth
  const viewportHeight = typeof window === 'undefined' ? 768 : window.innerHeight

  let top = padding
  let left = padding
  const target = event?.currentTarget instanceof HTMLElement ? event.currentTarget : null
  if (event?.type === 'click' && target) {
    const rect = target.getBoundingClientRect()
    top = rect.bottom + 4
    left = rect.right - menuWidth
    if (top + menuHeight > viewportHeight - padding) {
      top = rect.top - menuHeight - 4
    }
  } else if (event) {
    top = event.clientY
    left = event.clientX
  }

  return {
    top: Math.max(padding, Math.min(top, viewportHeight - menuHeight - padding)),
    left: Math.max(padding, Math.min(left, viewportWidth - menuWidth - padding))
  }
}

onMounted(() => {
  document.addEventListener('click', closeMailboxActions)
  void loadProviders()
})

onBeforeUnmount(() => {
  document.removeEventListener('click', closeMailboxActions)
  clearImportState()
  resetMailboxCredentials()
})

watch(selectedProviderId, () => {
  if (!importLoading.value) clearImportState()
  resetMailboxCredentials()
})

function notifyError(error: unknown, fallback: string): string {
  const message = extractApiErrorMessage(error, fallback)
  appStore.showError(message)
  return message
}

async function loadProviders(preferredProviderId: number | null = selectedProviderId.value): Promise<void> {
  providersLoading.value = true
  providerError.value = ''
  try {
    const items = await mailServicesAPI.listProviders()
    providers.value = items

    const preferredExists = preferredProviderId != null && items.some(provider => provider.id === preferredProviderId)
    const currentExists = selectedProviderId.value != null && items.some(provider => provider.id === selectedProviderId.value)
    const nextProviderId = preferredExists
      ? preferredProviderId
      : currentExists
        ? selectedProviderId.value
        : (items[0]?.id ?? null)

    selectedProviderId.value = nextProviderId
    if (importProviderId.value == null || !items.some(provider => provider.id === importProviderId.value)) {
      importProviderId.value = nextProviderId
    }
    if (nextProviderId != null) {
      await loadMailboxes(nextProviderId)
    } else {
      resetMailboxState()
    }
  } catch (error) {
    providerError.value = notifyError(error, t('admin.mailServices.errors.loadProviders'))
  } finally {
    providersLoading.value = false
  }
}

async function selectProvider(provider: MailProvider): Promise<void> {
  selectedProviderId.value = provider.id
  clearImportState()
  closeMailboxCredentials()
  importProviderId.value = provider.id
  resetMessageState()
  await loadMailboxes(provider.id)
}

function resetMailboxState(): void {
  mailboxes.value = []
  mailboxError.value = ''
  importResult.value = null
  importText.value = ''
  importProviderId.value = null
  resetMessageState()
}

function resetMessageState(): void {
  previewMailbox.value = null
  messages.value = []
  selectedMessage.value = null
  messageError.value = ''
}

function resetProviderForm(): void {
  providerForm.name = ''
  providerForm.type = 'inbucket'
  providerForm.enabled = true
  providerForm.is_default = false
  providerForm.base_url = ''
  providerForm.host = ''
  providerForm.port = '993'
  providerForm.timeout_seconds = '30'
  providerForm.poll_interval_seconds = '2'
  providerForm.max_wait_seconds = '60'
  providerForm.delete_after_fetch = false
}

function fillProviderForm(provider: MailProvider): void {
  const config = provider.config || {}
  providerForm.name = provider.name
  providerForm.type = provider.type
  providerForm.enabled = provider.enabled
  providerForm.is_default = provider.is_default
  providerForm.base_url = String(config.base_url || '')
  providerForm.host = String(config.host || '')
  providerForm.port = String(config.port || 993)
  providerForm.timeout_seconds = config.timeout_seconds == null ? '' : String(config.timeout_seconds)
  providerForm.poll_interval_seconds = config.poll_interval_seconds == null ? '' : String(config.poll_interval_seconds)
  providerForm.max_wait_seconds = config.max_wait_seconds == null ? '' : String(config.max_wait_seconds)
  providerForm.delete_after_fetch = Boolean(config.delete_after_fetch)
}

function openCreateProviderDialog(): void {
  showProvidersDialog.value = false
  editingProvider.value = null
  resetProviderForm()
  showProviderDialog.value = true
}

function openEditProviderDialog(provider: MailProvider): void {
  showProvidersDialog.value = false
  editingProvider.value = provider
  fillProviderForm(provider)
  showProviderDialog.value = true
}

function closeProviderDialog(): void {
  if (savingProvider.value) return
  showProviderDialog.value = false
}

function clearImportState(): void {
  importText.value = ''
  importResult.value = null
}

function openMailboxImportDialog(): void {
  clearImportState()
  importProviderId.value = selectedProviderId.value ?? providers.value[0]?.id ?? null
  showMailboxImportDialog.value = true
}

function closeMailboxImportDialog(): void {
  if (importLoading.value) return
  showMailboxImportDialog.value = false
  clearImportState()
}

function normalizeProviderId(value: string | number | boolean | null): number | null {
  if (typeof value === 'number') return value
  if (typeof value === 'string') {
    const parsed = Number(value)
    return Number.isFinite(parsed) ? parsed : null
  }
  return null
}

async function handleMailboxProviderChange(value: string | number | boolean | null): Promise<void> {
  const providerId = normalizeProviderId(value)
  const provider = providers.value.find(item => item.id === providerId)
  if (provider) await selectProvider(provider)
}

function handleImportProviderChange(value: string | number | boolean | null): void {
  clearImportState()
  importProviderId.value = normalizeProviderId(value)
}

function numberOrUndefined(value: string): number | undefined {
  const trimmed = value.trim()
  if (!trimmed) return undefined
  const parsed = Number(trimmed)
  return Number.isFinite(parsed) ? parsed : undefined
}

function buildProviderPayload(): UpsertMailProviderRequest | null {
  const name = providerForm.name.trim()
  const baseUrl = providerForm.base_url.trim()
  if (!name) {
    appStore.showError(t('admin.mailServices.errors.providerNameRequired'))
    return null
  }
  if (providerForm.type === 'inbucket' && !baseUrl) {
    appStore.showError(t('admin.mailServices.errors.baseUrlRequired'))
    return null
  }
  const port = Number(providerForm.port.trim() || '993')
  if (providerForm.type === 'imap' && (!providerForm.host.trim() || !Number.isInteger(port) || port < 1 || port > 65535)) {
    appStore.showError(t('admin.mailServices.errors.imapConnectionRequired'))
    return null
  }

  const config: MailProviderConfig = {
    ...(providerForm.type === 'inbucket' ? editingProvider.value?.config : {}),
    timeout_seconds: numberOrUndefined(providerForm.timeout_seconds),
    poll_interval_seconds: numberOrUndefined(providerForm.poll_interval_seconds),
    max_wait_seconds: numberOrUndefined(providerForm.max_wait_seconds),
    ...(providerForm.type === 'inbucket' ? {
      base_url: baseUrl,
      delete_after_fetch: providerForm.delete_after_fetch,
    } : {}),
    ...(providerForm.type === 'imap' ? { host: providerForm.host.trim(), port } : {}),
  }

  return {
    name,
    type: providerForm.type,
    enabled: providerForm.enabled,
    is_default: providerForm.is_default,
    config,
  }
}

async function saveProvider(): Promise<void> {
  const payload = buildProviderPayload()
  if (!payload) return

  savingProvider.value = true
  try {
    const saved = editingProvider.value
      ? await mailServicesAPI.updateProvider(editingProvider.value.id, payload)
      : await mailServicesAPI.createProvider(payload)

    appStore.showSuccess(editingProvider.value ? t('admin.mailServices.feedback.providerUpdated') : t('admin.mailServices.feedback.providerCreated'))
    showProviderDialog.value = false
    await loadProviders(saved.id)
  } catch (error) {
    notifyError(error, t('admin.mailServices.errors.saveProvider'))
  } finally {
    savingProvider.value = false
  }
}

async function removeProvider(provider: MailProvider): Promise<void> {
  if (!window.confirm(t('admin.mailServices.confirm.deleteProvider', { name: provider.name }))) return

  providerAction.value = { id: provider.id, action: 'delete' }
  try {
    await mailServicesAPI.deleteProvider(provider.id)
    appStore.showSuccess(t('admin.mailServices.feedback.providerDeleted'))
    await loadProviders(selectedProviderId.value === provider.id ? null : selectedProviderId.value)
  } catch (error) {
    notifyError(error, t('admin.mailServices.errors.deleteProvider'))
  } finally {
    providerAction.value = null
  }
}

async function setDefault(provider: MailProvider): Promise<void> {
  providerAction.value = { id: provider.id, action: 'default' }
  try {
    await mailServicesAPI.setDefaultProvider(provider.id)
    appStore.showSuccess(t('admin.mailServices.feedback.defaultProviderUpdated'))
    await loadProviders(provider.id)
  } catch (error) {
    notifyError(error, t('admin.mailServices.errors.setDefaultProvider'))
  } finally {
    providerAction.value = null
  }
}

async function testProviderConnection(provider: MailProvider): Promise<void> {
  providerAction.value = { id: provider.id, action: 'test' }
  try {
    const result = await mailServicesAPI.testProvider(provider.id)
    if (result.success) {
      appStore.showSuccess(t('admin.mailServices.feedback.providerTestPassed'))
    } else {
      appStore.showError(result.message || t('admin.mailServices.errors.providerTestFailed'))
    }
  } catch (error) {
    notifyError(error, t('admin.mailServices.errors.providerTestFailed'))
  } finally {
    providerAction.value = null
  }
}

async function loadMailboxes(providerId: number): Promise<void> {
  mailboxesLoading.value = true
  mailboxError.value = ''
  closeMailboxActions()
  mailboxPage.value = 1
  try {
    mailboxes.value = await mailServicesAPI.listMailboxes(providerId)
  } catch (error) {
    mailboxError.value = notifyError(error, t('admin.mailServices.errors.loadMailboxes'))
  } finally {
    mailboxesLoading.value = false
  }
}

async function handleImportMailboxes(): Promise<void> {
  if (importLoading.value) return
  const provider = selectedImportProvider.value
  if (!provider) return
  const parsed = parsedImport.value
  if (parsed.errors.length) return
  if (parsed.items.length === 0) {
    appStore.showError(t('admin.mailServices.errors.importMailboxesRequired'))
    return
  }

  const payload: ImportMailboxesRequest = { items: parsed.items }
  importLoading.value = true
  importResult.value = null
  try {
    const result = await mailServicesAPI.importMailboxes(provider.id, payload)
    // Keep counts only for credential-bearing imports; never retain API error bodies or mailboxes here.
    importResult.value = requiresMailboxCredentials(provider.type)
      ? { created: result.created, skipped: result.skipped, updated: result.updated, mailboxes: [], errors: result.errors?.map(() => ({ error: '' })) }
      : result
    importText.value = ''
    selectedProviderId.value = provider.id
    resetMessageState()
    appStore.showSuccess(t('admin.mailServices.feedback.importSuccess', { created: result.created, skipped: result.skipped }))
    await loadMailboxes(provider.id)
  } catch (error) {
    if (requiresMailboxCredentials(provider.type)) appStore.showError(t('admin.mailServices.errors.importMailboxes'))
    else notifyError(error, t('admin.mailServices.errors.importMailboxes'))
  } finally {
    importLoading.value = false
  }
}

function resetMailboxCredentials(): void {
  editingMailbox.value = null
  Object.assign(mailboxCredentialsForm, { client_id: '', refresh_token: '', username: '', password: '' })
}

function openMailboxCredentials(mailbox: Mailbox): void {
  resetMailboxCredentials()
  editingMailbox.value = mailbox
  mailboxCredentialsForm.client_id = mailbox.oauth_client_id || ''
  mailboxCredentialsForm.username = mailbox.imap_username || mailbox.email
  closeMailboxActions()
}

function closeMailboxCredentials(): void {
  if (!savingMailboxCredentials.value) resetMailboxCredentials()
}

async function saveMailboxCredentials(): Promise<void> {
  const mailbox = editingMailbox.value
  const provider = selectedProvider.value
  if (!mailbox || !provider || savingMailboxCredentials.value) return
  const credentials: MailboxCredentials = {}
  if (provider.type === 'outlook') {
    const clientId = mailboxCredentialsForm.client_id.trim()
    const refreshToken = mailboxCredentialsForm.refresh_token.trim()
    if (!clientId || (!refreshToken && (!mailbox.credentials_configured || clientId !== (mailbox.oauth_client_id || '')))) {
      appStore.showError(t('admin.mailServices.errors.outlookCredentialsRequired'))
      return
    }
    credentials.client_id = clientId
    if (refreshToken) credentials.refresh_token = refreshToken
  } else if (provider.type === 'imap') {
    credentials.username = mailboxCredentialsForm.username.trim() || mailbox.email
    if (!mailboxCredentialsForm.password && !mailbox.credentials_configured) {
      appStore.showError(t('admin.mailServices.errors.imapPasswordRequired'))
      return
    }
    if (mailboxCredentialsForm.password) credentials.password = mailboxCredentialsForm.password
  } else return
  savingMailboxCredentials.value = true
  try {
    const updated = await mailServicesAPI.updateMailbox(provider.id, mailbox.id, { credentials })
    if (selectedProvider.value?.id === provider.id) {
      mailboxes.value = mailboxes.value.map(item => item.id === updated.id ? updated : item)
      if (previewMailbox.value?.id === updated.id) previewMailbox.value = updated
    }
    resetMailboxCredentials()
    appStore.showSuccess(t('admin.mailServices.feedback.credentialsSaved'))
  } catch {
    appStore.showError(t('admin.mailServices.errors.saveCredentials'))
  } finally {
    mailboxCredentialsForm.refresh_token = ''
    mailboxCredentialsForm.password = ''
    savingMailboxCredentials.value = false
  }
}

async function testMailboxReceiving(mailbox: Mailbox): Promise<void> {
  const provider = selectedProvider.value
  if (!provider) return
  closeMailboxActions()
  mailboxActionId.value = mailbox.id
  try {
    const result = await mailServicesAPI.testMailbox(provider.id, mailbox.id)
    if (result.success) appStore.showSuccess(t('admin.mailServices.feedback.mailboxTestPassed'))
    else appStore.showError(t('admin.mailServices.errors.mailboxTestFailed'))
  } catch {
    appStore.showError(t('admin.mailServices.errors.mailboxTestFailed'))
  } finally {
    mailboxActionId.value = null
  }
}

function providerConnectionLabel(provider: MailProvider): string {
  if (provider.type === 'imap') return `${provider.config.host || '-'}:${provider.config.port || 993} (TLS)`
  if (provider.type === 'outlook') return 'Microsoft Graph / IMAP'
  return maskBaseUrl(provider.config.base_url)
}

function openMailboxActions(mailbox: Mailbox, event?: MouseEvent): void {
  activeMailboxMenuId.value = mailbox.id
  mailboxMenuPosition.value = resolveMailboxMenuPosition(event)
}

function toggleMailboxActions(mailbox: Mailbox, event?: MouseEvent): void {
  if (activeMailboxMenuId.value === mailbox.id) {
    closeMailboxActions()
    return
  }
  openMailboxActions(mailbox, event)
}

async function toggleMailboxFromMenu(mailbox: Mailbox): Promise<void> {
  await toggleMailbox(mailbox)
  closeMailboxActions()
}

async function removeMailboxFromMenu(mailbox: Mailbox): Promise<void> {
  await removeMailbox(mailbox)
  closeMailboxActions()
}

async function toggleMailbox(mailbox: Mailbox): Promise<void> {
  if (!selectedProvider.value) return

  const nextStatus = mailbox.status === 'active' ? 'disabled' : 'active'
  mailboxActionId.value = mailbox.id
  try {
    const updated = await mailServicesAPI.updateMailbox(selectedProvider.value.id, mailbox.id, { status: nextStatus })
    mailboxes.value = mailboxes.value.map(item => (item.id === updated.id ? updated : item))
    if (previewMailbox.value?.id === updated.id) {
      previewMailbox.value = updated
    }
    appStore.showSuccess(nextStatus === 'active' ? t('admin.mailServices.feedback.mailboxEnabled') : t('admin.mailServices.feedback.mailboxDisabled'))
  } catch (error) {
    notifyError(error, t('admin.mailServices.errors.updateMailboxStatus'))
  } finally {
    mailboxActionId.value = null
  }
}

async function removeMailbox(mailbox: Mailbox): Promise<void> {
  if (!selectedProvider.value) return
  if (!window.confirm(t('admin.mailServices.confirm.deleteMailbox', { email: mailbox.email }))) return

  mailboxActionId.value = mailbox.id
  try {
    await mailServicesAPI.deleteMailbox(selectedProvider.value.id, mailbox.id)
    appStore.showSuccess(t('admin.mailServices.feedback.mailboxDeleted'))
    if (previewMailbox.value?.id === mailbox.id) resetMessageState()
    await loadMailboxes(selectedProvider.value.id)
  } catch (error) {
    notifyError(error, t('admin.mailServices.errors.deleteMailbox'))
  } finally {
    mailboxActionId.value = null
  }
}

async function previewMailboxMessages(mailbox: Mailbox): Promise<void> {
  if (!selectedProvider.value) return

  previewMailbox.value = mailbox
  messages.value = []
  selectedMessage.value = null
  messageError.value = ''
  messagesLoading.value = true
  try {
    messages.value = await mailServicesAPI.listMessages(selectedProvider.value.id, mailbox.id)
  } catch (error) {
    messageError.value = notifyError(error, t('admin.mailServices.errors.loadMessages'))
  } finally {
    messagesLoading.value = false
  }
}

async function loadMessage(message: MailMessageSummary): Promise<void> {
  if (!selectedProvider.value || !previewMailbox.value) return

  messageLoading.value = true
  messageError.value = ''
  try {
    selectedMessage.value = await mailServicesAPI.getMessage(selectedProvider.value.id, previewMailbox.value.id, message.id)
  } catch (error) {
    messageError.value = notifyError(error, t('admin.mailServices.errors.loadMessage'))
  } finally {
    messageLoading.value = false
  }
}

function formatDate(value?: string | null): string {
  if (!value) return '-'
  const date = new Date(value)
  if (Number.isNaN(date.getTime())) return value
  return date.toLocaleString()
}

function truncate(value: string, maxLength = 56): string {
  if (value.length <= maxLength) return value
  return `${value.slice(0, Math.max(0, maxLength - 1))}…`
}

function maskBaseUrl(value?: string | null): string {
  if (!value) return '-'
  const raw = value.trim()
  if (!raw) return '-'

  try {
    const url = new URL(raw)
    if (url.username) url.username = '***'
    if (url.password) url.password = '***'
    for (const key of Array.from(url.searchParams.keys())) {
      if (/token|key|secret|pass|password/i.test(key)) {
        url.searchParams.set(key, '***')
      }
    }
    return truncate(url.toString())
  } catch {
    return truncate(raw.replace(/(token|key|secret|pass|password)=([^&\s]+)/gi, '$1=***'))
  }
}
</script>
