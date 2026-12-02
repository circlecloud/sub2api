<template>
  <BaseDialog
    :show="show"
    :title="t('admin.accounts.testAccountConnection')"
    width="normal"
    @close="handleClose"
  >
    <div class="space-y-4">
      <!-- Account Info Card -->
      <div
        v-if="account"
        class="flex items-center justify-between gap-3 rounded-xl border border-gray-200 bg-gradient-to-r from-gray-50 to-gray-100 p-3 dark:border-dark-500 dark:from-dark-700 dark:to-dark-600"
      >
        <div class="flex min-w-0 flex-1 items-center gap-3">
          <div
            class="flex h-10 w-10 shrink-0 items-center justify-center rounded-lg bg-gradient-to-br from-primary-500 to-primary-600"
          >
            <Icon name="play" size="md" class="text-white" :stroke-width="2" />
          </div>
          <div class="min-w-0 flex-1">
            <div class="font-semibold text-gray-900 [overflow-wrap:anywhere] dark:text-gray-100">{{ account.name }}</div>
            <div class="flex items-center gap-1.5 text-xs text-gray-500 dark:text-gray-400">
              <span
                class="rounded bg-gray-200 px-1.5 py-0.5 text-[10px] font-medium uppercase dark:bg-dark-500"
              >
                {{ account.type }}
              </span>
              <span>{{ t('admin.accounts.account') }}</span>
            </div>
          </div>
        </div>
        <span
          :class="[
            'shrink-0 rounded-full px-2.5 py-1 text-xs font-semibold',
            account.status === 'active'
              ? 'bg-green-100 text-green-700 dark:bg-green-500/20 dark:text-green-400'
              : 'bg-gray-100 text-gray-600 dark:bg-gray-700 dark:text-gray-400'
          ]"
        >
          {{ account.status }}
        </span>
      </div>

      <!-- Grok: mode first, then optional model / mode params -->
      <div v-if="isGrokAccount" class="space-y-1.5">
        <label class="text-sm font-medium text-gray-700 dark:text-gray-300">
          {{ t('admin.accounts.grok.testMode') }}
        </label>
        <Select
          v-model="grokTestMode"
          :options="grokTestModeOptions"
          :disabled="status === 'connecting'"
        />
        <p class="text-xs text-gray-500 dark:text-gray-400">
          {{ t('admin.accounts.grok.testModeHint') }}
        </p>
      </div>

      <div v-if="showModelSelect" class="space-y-1.5">
        <div class="flex items-center justify-between gap-2">
          <div class="flex items-center gap-1">
            <label for="account-test-model" class="text-sm font-medium text-gray-700 dark:text-gray-300">
              {{ t(isWebSVGOutput ? 'admin.accounts.imageSVGTextModel' : 'admin.accounts.selectTestModel') }}
            </label>
            <HelpTooltip v-if="isWebSVGOutput" :content="t('admin.accounts.imageSVGTextModelHint')" trigger="both" />
          </div>
          <button
            v-if="canRefreshKiroUpstreamModels"
            type="button"
            @click="refreshKiroUpstreamModels"
            :disabled="loadingModels || status === 'connecting'"
            :class="[
              'inline-flex items-center gap-1.5 rounded-lg border border-primary-200 px-2.5 py-1 text-xs font-medium text-primary-600 transition-colors dark:border-primary-500/30 dark:text-primary-400',
              loadingModels || status === 'connecting'
                ? 'cursor-not-allowed opacity-60'
                : 'hover:bg-primary-50 dark:hover:bg-primary-500/10'
            ]"
          >
            <Icon name="refresh" size="sm" :class="{ 'animate-spin': loadingModels }" :stroke-width="2" />
            {{ t('admin.accounts.refreshUpstreamModels') }}
          </button>
        </div>
        <Select
          v-model="selectedModelId"
          :options="modelOptionsForMode"
          :disabled="loadingModels || status === 'connecting'"
          value-key="id"
          label-key="display_name"
          :placeholder="loadingModels ? t('common.loading') + '...' : t('admin.accounts.selectTestModel')"
        />
        <div
          v-if="modelAudit.requested_model || modelAudit.upstream_model || modelAudit.upstream_response_model"
          class="flex min-w-0 items-center gap-1 overflow-x-auto whitespace-nowrap text-xs text-gray-500 dark:text-gray-400"
          data-testid="test-model-audit"
        >
          <span>{{ t('admin.accounts.testModelAuditRequestedModel') }}: {{ modelAudit.requested_model || t('admin.accounts.testModelAuditPlaceholder') }}</span>
          <span aria-hidden="true"> → </span>
          <span>{{ t('admin.accounts.testModelAuditUpstreamModel') }}: {{ modelAudit.upstream_model || t('admin.accounts.testModelAuditPlaceholder') }}</span>
          <span aria-hidden="true"> → </span>
          <span>{{ t('admin.accounts.testModelAuditResponseModel') }}: {{ modelAudit.upstream_response_model || t('admin.accounts.testModelAuditPlaceholder') }}</span>
        </div>
        <div
          v-if="modelAudit.upstream_model_mismatch === true && modelAudit.upstream_response_model?.trim()"
          data-testid="test-model-warning"
          class="inline-flex rounded px-1 py-px text-[10px] font-medium ring-1 ring-inset"
          :class="modelVariant ? 'bg-amber-50 text-amber-700 ring-amber-200 dark:bg-amber-500/10 dark:text-amber-300 dark:ring-amber-500/30' : 'bg-orange-50 text-orange-700 ring-orange-200 dark:bg-orange-500/10 dark:text-orange-300 dark:ring-orange-500/30'"
        >
          {{ modelVariant ? t('usage.modelVariant') : t('usage.modelMismatch') }}
        </div>
      </div>

      <div v-if="canUseOpenAICompactTest || showWebSVGTestMode" class="space-y-1.5" data-testid="openai-test-mode">
        <label class="text-sm font-medium text-gray-700 dark:text-gray-300">
          {{ t('admin.accounts.openai.testMode') }}
        </label>
        <Select
          v-model="testMode"
          :options="openAITestModeOptions"
          :disabled="status === 'connecting'"
        />
      </div>

      <div v-if="supportsOpenAIImageTest" class="space-y-1.5" data-testid="openai-image-api-mode">
        <label class="text-sm font-medium text-gray-700 dark:text-gray-300">
          {{ t('admin.accounts.openai.imageTestProtocol') }}
        </label>
        <Select
          v-model="openAIImageTestMode"
          :options="openAIImageTestModeOptions"
          :disabled="status === 'connecting'"
        />
        <p class="text-xs text-gray-500 dark:text-gray-400">
          {{ t('admin.accounts.openai.imageTestProtocolHint') }}
        </p>
      </div>

      <div v-if="supportsPromptInput" class="space-y-1.5">
        <TextArea
          v-model="testPrompt"
          @update:model-value="promptEdited = true"
          :label="promptInputLabel"
          :placeholder="promptInputPlaceholder"
          :hint="promptInputHint"
          :disabled="status === 'connecting'"
          rows="3"
        />
      </div>
      <p
        v-else-if="isCompactTest"
        class="text-xs text-gray-500 dark:text-gray-400"
        data-testid="compact-test-hint"
      >
        {{ t('admin.accounts.openai.compactTestHint') }}
      </p>
      <p
        v-else-if="isGrokAccount && promptInputHint"
        class="text-xs text-gray-500 dark:text-gray-400"
      >
        {{ promptInputHint }}
      </p>

      <!-- Shared image and text attachments for text and media tests -->
      <div v-if="supportsImageUpload" class="space-y-1.5">
        <label class="text-sm font-medium text-gray-700 dark:text-gray-300">
          {{ imageUploadLabel }}
        </label>
        <div class="flex items-center gap-3">
          <button
            type="button"
            class="btn btn-secondary btn-sm shrink-0"
            :disabled="status === 'connecting' || isReadingImage || isNativeSVGOutput"
            @click="imageFileInput?.click()"
          >
            {{ t(isOAuthNativeImageFormat ? 'admin.accounts.grok.chooseImageFile' : 'admin.accounts.attachments.choose') }}
          </button>
          <span class="min-w-0 truncate text-xs text-gray-500 dark:text-gray-400">
            {{
              uploadImageName
                ? t('common.selectedFile', { name: uploadImageName })
                : t('common.noFileSelected')
            }}
          </span>
          <button
            type="button"
            class="btn btn-secondary btn-sm shrink-0"
            :disabled="status === 'connecting'"
            data-testid="clear-image-upload"
            @click="clearImageUpload"
          >
            {{ t('common.clear') }}
          </button>
          <input
            ref="imageFileInput"
            type="file"
            :accept="imageUploadAccept"
            multiple
            class="hidden"
            :disabled="status === 'connecting'"
            @change="onImageFileChange"
          />
        </div>
        <p class="text-xs text-gray-500 dark:text-gray-400">{{ imageUploadHint }}</p>
        <div v-if="uploadImagePreview" class="overflow-hidden rounded-lg border border-gray-200 dark:border-dark-500">
          <img
            :src="uploadImagePreview"
            :alt="t('admin.accounts.grok.uploadPreviewAlt')"
            class="max-h-40 w-full object-contain bg-gray-50 dark:bg-dark-700"
          />
        </div>
      </div>

      <div v-if="supportsAudioUpload" class="space-y-1.5">
        <label class="text-sm font-medium text-gray-700 dark:text-gray-300">
          {{ t('admin.accounts.grok.audioUploadLabel') }}
        </label>
        <div class="flex items-center gap-3">
          <button
            type="button"
            class="btn btn-secondary btn-sm shrink-0"
            :disabled="status === 'connecting'"
            @click="audioFileInput?.click()"
          >
            {{ t('admin.accounts.grok.chooseAudioFile') }}
          </button>
          <span class="min-w-0 truncate text-xs text-gray-500 dark:text-gray-400">
            {{
              uploadAudioName
                ? t('common.selectedFile', { name: uploadAudioName })
                : t('common.noFileSelected')
            }}
          </span>
          <input
            ref="audioFileInput"
            type="file"
            accept="audio/*,.wav,.mp3,.m4a,.ogg,.webm"
            class="hidden"
            :disabled="status === 'connecting'"
            @change="onAudioFileChange"
          />
        </div>
        <p class="text-xs text-gray-500 dark:text-gray-400">{{ t('admin.accounts.grok.audioUploadHint') }}</p>
      </div>



      <!-- Terminal Output -->
      <div
        data-testid="test-terminal"
        class="relative min-w-0"
      >
        <div
          v-if="outputLines.length > 0 || imageProtocolLines.length > 0 || status === 'error'"
          data-testid="test-terminal-actions"
          class="absolute right-2 top-2 z-10 flex max-w-[calc(100%-1rem)] items-center justify-end gap-2"
        >
          <button
            v-if="hasRawResponse"
            type="button"
            data-testid="test-raw-response"
            :aria-label="t('admin.accounts.rawResponse')"
            @click="showRawResponse = true"
            class="rounded-lg bg-gray-800/80 px-2 py-1.5 text-xs font-medium text-gray-300 transition-colors hover:bg-gray-700 hover:text-white focus-visible:ring-2 focus-visible:ring-primary-500"
          >
            {{ t('admin.accounts.rawResponse') }}
          </button>
          <button
            type="button"
            @click="copyOutput"
            class="rounded-lg bg-gray-800/80 p-1.5 text-gray-300 transition-colors hover:bg-gray-700 hover:text-white focus-visible:ring-2 focus-visible:ring-primary-500"
            :title="t('admin.accounts.copyOutput')"
            :aria-label="t('admin.accounts.copyOutput')"
          >
            <Icon name="link" size="sm" :stroke-width="2" />
          </button>
        </div>
        <div
          ref="terminalRef"
          data-testid="test-terminal-output"
          class="max-h-[240px] min-h-[120px] overflow-y-auto rounded-xl border border-gray-700 bg-gray-900 p-4 font-mono text-sm dark:border-gray-800 dark:bg-black"
        >
          <!-- Status Line -->
          <div v-if="status === 'idle'" class="flex items-center gap-2 text-gray-500">
            <Icon name="play" size="sm" :stroke-width="2" />
            <span>{{ t('admin.accounts.readyToTest') }}</span>
          </div>
          <div v-else-if="status === 'connecting'" class="flex items-center gap-2 text-yellow-400">
            <Icon name="refresh" size="sm" class="animate-spin" :stroke-width="2" />
            <span>{{ t('admin.accounts.connectingToApi') }}</span>
          </div>

          <!-- Output Lines -->
          <template v-for="(line, index) in outputLines" :key="index">
            <div class="whitespace-pre-wrap break-words [overflow-wrap:anywhere]" :class="line.class">
              {{ line.text }}<span v-if="interruptedContentIndex === index && status === 'connecting'" class="animate-pulse">_</span>
            </div>
            <!-- Protocol metadata stays together directly after the response heading. -->
            <div v-if="line.isResponseHeader && imageProtocolLines.length" data-testid="image-test-protocols" class="text-cyan-300">
              <div v-for="protocol in imageProtocolLines" :key="protocol" class="whitespace-pre-wrap break-words [overflow-wrap:anywhere]">{{ protocol }}</div>
            </div>
          </template>

          <!-- Streaming Content -->
          <div v-if="streamingContent" data-testid="streaming-content" class="whitespace-pre-wrap break-words [overflow-wrap:anywhere] text-green-400">
            {{ streamingContent }}<span class="animate-pulse">_</span>
          </div>

          <!-- Result Status -->
          <div
            v-if="status === 'success'"
            class="mt-3 flex items-center gap-2 border-t border-gray-700 pt-3 text-green-400"
          >
            <Icon name="check" size="sm" :stroke-width="2" />
            <span>{{ t('admin.accounts.testCompleted') }}</span>
          </div>
          <div
            v-else-if="status === 'error'"
            class="mt-3 flex items-center gap-2 border-t border-gray-700 pt-3 text-red-400"
          >
            <Icon name="x" size="sm" :stroke-width="2" />
            <span data-testid="test-error" class="min-w-0 whitespace-pre-wrap break-words [overflow-wrap:anywhere]">{{ errorMessage }}</span>
          </div>
        </div>

        <!-- Copy Button -->
        <button
          v-if="outputLines.length > 0"
          @click="copyOutput"
          class="absolute right-2 top-2 rounded-lg bg-gray-800/80 p-1.5 text-gray-400 opacity-0 transition-all hover:bg-gray-700 hover:text-white group-hover:opacity-100"
          :title="t('admin.accounts.copyOutput')"
        >
          <Icon name="link" size="sm" :stroke-width="2" />
        </button>
      </div>

      <div v-if="generatedImages.length > 0" class="space-y-2">
        <div class="text-xs font-medium text-gray-600 dark:text-gray-300">
          {{ t('admin.accounts.imagePreview') }}
        </div>
        <div class="flex flex-wrap justify-center gap-3">
          <div
            v-for="(image, index) in generatedImages"
            :key="`${image.url}-${index}`"
            class="group/img relative cursor-pointer overflow-hidden rounded-xl border border-gray-200 bg-white shadow-sm transition hover:border-primary-300 hover:shadow-md dark:border-dark-500 dark:bg-dark-700"
            @click="previewImageUrl = image.url"
          >
            <img
              :src="image.url"
              :alt="t('admin.accounts.imagePreviewAlt', { index: index + 1 })"
              class="max-h-[360px] w-full object-contain"
            />
            <div class="absolute inset-0 flex items-center justify-center bg-black/0 transition-colors group-hover/img:bg-black/20">
              <Icon name="eye" size="lg" class="text-white opacity-0 drop-shadow-lg transition-opacity group-hover/img:opacity-100" :stroke-width="2" />
            </div>
            <div class="border-t border-gray-100 px-3 py-1.5 text-xs text-gray-500 dark:border-dark-500 dark:text-gray-300">
              {{ image.mimeType || 'image/*' }}
            </div>
          </div>
        </div>
      </div>

      <div v-if="generatedAudios.length > 0" class="space-y-2">
        <div class="text-xs font-medium text-gray-600 dark:text-gray-300">
          {{ t('admin.accounts.audioPreview') }}
        </div>
        <div
          v-for="(audio, index) in generatedAudios"
          :key="`audio-${index}`"
          class="rounded-xl border border-gray-200 bg-white p-3 dark:border-dark-500 dark:bg-dark-700"
        >
          <audio :src="audio.url" controls class="w-full" :type="audio.mimeType" />
          <div class="mt-1 text-xs text-gray-500 dark:text-gray-300">{{ audio.mimeType || 'audio/*' }}</div>
        </div>
      </div>

      <div v-if="generatedVideos.length > 0" class="space-y-2">
        <div class="text-xs font-medium text-gray-600 dark:text-gray-300">
          {{ t('admin.accounts.videoPreview') }}
        </div>
        <div
          v-for="(video, index) in generatedVideos"
          :key="`video-${index}`"
          class="overflow-hidden rounded-xl border border-gray-200 bg-black dark:border-dark-500"
        >
          <video :src="video.url" controls class="max-h-[360px] w-full" :type="video.mimeType" />
          <div class="border-t border-gray-100 bg-white px-3 py-1.5 text-xs text-gray-500 dark:border-dark-500 dark:bg-dark-700 dark:text-gray-300">
            {{ video.mimeType || 'video/*' }}
          </div>
        </div>
      </div>

      <!-- Image Lightbox -->
      <Teleport to="body">
        <Transition name="fade">
          <div
            v-if="previewImageUrl"
            class="fixed inset-0 z-[100] flex items-center justify-center bg-black/80 p-4"
            @click.self="previewImageUrl = ''"
          >
            <button
              class="absolute right-4 top-4 rounded-full bg-black/50 p-2 text-white transition-colors hover:bg-black/70"
              @click="previewImageUrl = ''"
            >
              <Icon name="x" size="lg" :stroke-width="2" />
            </button>
            <img
              :src="previewImageUrl"
              :alt="t('admin.accounts.imageLightboxAlt')"
              class="max-h-[90vh] max-w-[90vw] rounded-lg object-contain shadow-2xl"
            />
          </div>
        </Transition>
      </Teleport>

      <!-- Test Info -->
      <div class="flex items-center justify-between px-1 text-xs text-gray-500 dark:text-gray-400">
        <div class="flex items-center gap-3">
          <span class="flex items-center gap-1">
            <Icon name="grid" size="sm" :stroke-width="2" />
            {{ t('admin.accounts.testModel') }}
          </span>
        </div>
        <span class="flex items-center gap-1">
          <Icon name="chat" size="sm" :stroke-width="2" />
          {{ testModeSummary }}
        </span>
      </div>
    </div>

    <BaseDialog
      :show="show && showRawResponse"
      :title="t('admin.accounts.rawResponse')"
      width="wide"
      :z-index="60"
      @close="showRawResponse = false"
    >
      <div v-if="show && showRawResponse" data-testid="test-raw-response-dialog" class="min-w-0 space-y-3 text-sm text-gray-700 dark:text-gray-200">
        <div v-if="upstreamStatusText" data-testid="test-upstream-status">{{ upstreamStatusText }}</div>
        <div v-if="upstreamError.error_response_body !== undefined" data-testid="test-error-body-section" class="min-w-0 space-y-2">
          <div class="font-medium">{{ errorBodyLabel }}</div>
          <pre
            v-if="upstreamError.error_response_body !== ''"
            data-testid="test-error-body"
            tabindex="0"
            :aria-label="errorBodyLabel"
            class="max-h-[60vh] overflow-auto whitespace-pre rounded-lg border border-gray-200 bg-gray-50 p-3 font-mono text-xs dark:border-dark-600 dark:bg-dark-900"
          >{{ upstreamError.error_response_body }}</pre>
          <div v-else data-testid="test-error-body-empty">{{ t('admin.accounts.testErrorBodyEmpty') }}</div>
        </div>
        <div v-if="upstreamTruncationText" data-testid="test-error-body-limit" class="text-amber-700 dark:text-amber-400">{{ upstreamTruncationText }}</div>
      </div>
      <template #footer>
        <button type="button" class="btn btn-secondary" @click="showRawResponse = false">
          {{ t('common.close') }}
        </button>
      </template>
    </BaseDialog>

    <template #footer>
      <div class="flex justify-end gap-3">
        <button
          @click="handleClose"
          class="rounded-lg bg-gray-100 px-4 py-2 text-sm font-medium text-gray-700 transition-colors hover:bg-gray-200 dark:bg-dark-600 dark:text-gray-300 dark:hover:bg-dark-500"
        >
          {{ t('common.close') }}
        </button>
        <button
          @click="startTest"
          :disabled="!canStartTest"
          :class="[
            'flex items-center gap-2 rounded-lg px-4 py-2 text-sm font-medium transition-all',
            !canStartTest
              ? 'cursor-not-allowed bg-primary-400 text-white'
              : status === 'success'
                ? 'bg-green-500 text-white hover:bg-green-600'
                : status === 'error'
                  ? 'bg-orange-500 text-white hover:bg-orange-600'
                  : 'bg-primary-500 text-white hover:bg-primary-600'
          ]"
        >
          <Icon
            v-if="status === 'connecting'"
            name="refresh"
            size="sm"
            class="animate-spin"
            :stroke-width="2"
          />
          <Icon v-else-if="status === 'idle'" name="play" size="sm" :stroke-width="2" />
          <Icon v-else name="refresh" size="sm" :stroke-width="2" />
          <span>
            {{
              status === 'connecting'
                ? t('admin.accounts.testing')
                : status === 'idle'
                  ? t('admin.accounts.startTest')
                  : t('admin.accounts.retry')
            }}
          </span>
        </button>
      </div>
    </template>
  </BaseDialog>
</template>

<script setup lang="ts">
import { computed, ref, watch, nextTick, onBeforeUnmount } from 'vue'
import { VueDraggable } from 'vue-draggable-plus'
import { accountTestAttachmentAccept, useAccountTestAttachments, type TestAttachment } from '@/composables/useAccountTestAttachments'
import { isLikelyModelVariant, type ModelAudit } from '@/utils/modelAudit'
import { useI18n } from 'vue-i18n'
import BaseDialog from '@/components/common/BaseDialog.vue'
import Select from '@/components/common/Select.vue'
import TextArea from '@/components/common/TextArea.vue'
import { Icon } from '@/components/icons'
import { useClipboard } from '@/composables/useClipboard'
import { buildApiUrl } from '@/api/client'
import { ADMIN_UI_REQUEST_HEADER } from '@/api/adminUIRequest'
import { adminAPI } from '@/api/admin'
import type { Account, ClaudeModel } from '@/types'

const { t } = useI18n()
const { copyToClipboard } = useClipboard()

interface OutputLine {
  text: string
  class: string
  isResponseHeader?: boolean
}

interface PreviewMedia {
  url: string
  mimeType?: string
}

const props = defineProps<{
  show: boolean
  account: Account | null
}>()

const emit = defineEmits<{
  (e: 'close'): void
}>()

const terminalRef = ref<HTMLElement | null>(null)
const status = ref<'idle' | 'connecting' | 'success' | 'error'>('idle')
const outputLines = ref<OutputLine[]>([])
const imageRequestProtocol = ref('')
const imageUpstreamProtocol = ref('')
const imageProtocolLines = computed(() => [imageRequestProtocol.value, imageUpstreamProtocol.value].filter(Boolean))
const streamingContent = ref('')
const interruptedContentIndex = ref<number | null>(null)
const errorMessage = ref('')
interface UpstreamErrorDetails {
  upstream_status_code?: number
  upstream_response_received?: boolean
  error_response_body?: string
  error_response_body_truncated?: boolean
  error_response_body_limit?: number
}
const upstreamError = ref<UpstreamErrorDetails>({})
const showRawResponse = ref(false)
const adminHttpStatus = ref<number>()
const errorBodyLabel = computed(() => t(adminHttpStatus.value !== undefined ? 'admin.accounts.testAdminErrorBody' : 'admin.accounts.testErrorBody'))
const upstreamStatusText = computed(() => {
  if (adminHttpStatus.value !== undefined) return t('admin.accounts.testAdminStatus', { status: adminHttpStatus.value })
  if (upstreamError.value.upstream_response_received === false) return t('admin.accounts.testNoUpstreamResponse')
  if (upstreamError.value.upstream_status_code !== undefined) return t('admin.accounts.testUpstreamStatus', { status: upstreamError.value.upstream_status_code })
  return ''
})
const upstreamTruncationText = computed(() => {
  if (!upstreamError.value.error_response_body_truncated) return ''
  return upstreamError.value.error_response_body_limit !== undefined && upstreamError.value.error_response_body_limit > 0
    ? t('admin.accounts.testErrorBodyLimit', { limit: upstreamError.value.error_response_body_limit })
    : t('admin.accounts.testErrorBodyTruncated')
})
const hasRawResponse = computed(() => status.value === 'error' && (
  upstreamError.value.error_response_body !== undefined || !!upstreamStatusText.value || !!upstreamTruncationText.value
))
interface AccountTestModel extends ClaudeModel {
  gemini_image_capabilities?: {
    model_id: string
    aspect_ratios: string[]
    image_sizes: string[]
  }
}
const availableModels = ref<AccountTestModel[]>([])
const selectedModelId = ref('')
const testPrompt = ref('')
const promptEdited = ref(false)
const loadingModels = ref(false)
let abortController: AbortController | null = null
let testGeneration = 0
let modelsGeneration = 0
let modelsRefreshPending = false
const modelAudit = ref<ModelAudit>({})
const modelVariant = computed(() => isLikelyModelVariant(modelAudit.value.upstream_model, modelAudit.value.upstream_response_model))
const generatedImages = ref<PreviewMedia[]>([])
const generatedAudios = ref<PreviewMedia[]>([])
const generatedVideos = ref<PreviewMedia[]>([])
const previewImageUrl = ref('')
const testMode = ref<'default' | 'compact'>('default')
const openAIImageTestMode = ref<'image' | 'image_responses'>('image')
const imageSize = ref('auto')
const imageQuality = ref('auto')
const imageOutputFormat = ref('png')
const grokTestMode = ref<'text' | 'image' | 'video' | 'search' | 'tts' | 'stt' | 'realtime'>('text')
const { attachments, isReadingImage, imageFileInput, clearImageUpload, removeAttachment, onImageFileChange, attachmentRequest } = useAccountTestAttachments({
  enabled: () => supportsImageUpload.value && !isNativeSVGOutput.value && status.value !== 'connecting',
  singleImage: () => isGrokAccount.value,
  preserveBlankText: () => supportsTextTestInput.value || supportsGeminiImageTest.value,
  onError: (key) => { errorMessage.value = t(key); status.value = 'error' }
})
const attachmentsLocked = computed(() => status.value === 'connecting' || isReadingImage.value)
// Keep UI identity stable even when duplicate files are added or moved.
const attachmentKeys = new WeakMap<TestAttachment, number>()
let nextAttachmentKey = 0
const attachmentKey = (attachment: TestAttachment) => {
  if (!attachmentKeys.has(attachment)) attachmentKeys.set(attachment, nextAttachmentKey++)
  return attachmentKeys.get(attachment)!
}
// The draggable list and request payload share the same ordered source.
const sortableAttachments = computed({
  get: () => attachments.value,
  set: (items: TestAttachment[]) => {
    if (!attachmentsLocked.value) attachments.value = items
  }
})
const removeTestAttachment = (index: number) => {
  if (!attachmentsLocked.value) removeAttachment(index)
}
const moveAttachment = async (index: number, direction: number, event: KeyboardEvent) => {
  if (attachmentsLocked.value || event.target !== event.currentTarget) return
  const destination = index + direction
  if (destination < 0 || destination >= attachments.value.length) return
  const target = event.currentTarget as HTMLElement
  const items = [...attachments.value]
  const [item] = items.splice(index, 1)
  if (!item) return
  items.splice(destination, 0, item)
  sortableAttachments.value = items
  await nextTick()
  target.focus()
}
const uploadAudioDataURL = ref('')
const uploadAudioName = ref('')
const audioFileInput = ref<HTMLInputElement | null>(null)
const isOpenAIAccount = computed(() => props.account?.platform === 'openai')
const isGrokAccount = computed(() => props.account?.platform === 'grok')
const canRefreshKiroUpstreamModels = computed(() => props.account?.platform === 'kiro')
const openAITestModeOptions = computed(() => [
  { value: 'default', label: t('admin.accounts.openai.testModeDefault') },
  { value: 'compact', label: t('admin.accounts.openai.testModeCompact') }
])
const grokTestModeOptions = computed(() => [
  { value: 'text', label: t('admin.accounts.grok.testModeText') },
  { value: 'image', label: t('admin.accounts.grok.testModeImage') },
  { value: 'video', label: t('admin.accounts.grok.testModeVideo') },
  { value: 'search', label: t('admin.accounts.grok.testModeSearch') },
  { value: 'tts', label: t('admin.accounts.grok.testModeTTS') },
  { value: 'stt', label: t('admin.accounts.grok.testModeSTT') },
  { value: 'realtime', label: t('admin.accounts.grok.testModeRealtime') }
])
const prioritizedGeminiModels = ['gemini-3.1-flash-image', 'gemini-2.5-flash-image', 'gemini-3.5-flash', 'gemini-2.5-flash', 'gemini-2.5-pro', 'gemini-3-flash-preview', 'gemini-3-pro-preview', 'gemini-2.0-flash']
const supportsGeminiImageTest = computed(() => {
  const modelID = selectedModelId.value.toLowerCase()
  if (!modelID.startsWith('gemini-') || !modelID.includes('-image')) return false

  return props.account?.platform === 'gemini' || props.account?.platform === 'antigravity'
})

const supportsOpenAIImageTest = computed(() => {
  const modelID = selectedModelId.value.toLowerCase()
  if (!modelID.startsWith('gpt-image-')) return false
  return props.account?.platform === 'openai'
})
const canUseOpenAICompactTest = computed(
  () => isOpenAIAccount.value && props.account?.type === 'oauth' && !isOpenAISiwcAccount(props.account) && props.account?.upstream_protocol !== 'excel' && !supportsOpenAIImageTest.value
)

const isGrokImageModel = (id: string) => {
  const modelID = id.toLowerCase()
  return (
    modelID === 'grok-imagine' ||
    modelID === 'grok-imagine-edit' ||
    modelID.startsWith('grok-imagine-image')
  )
}
const isGrokVideoModel = (id: string) => {
  const modelID = id.toLowerCase()
  return modelID.startsWith('grok-imagine-video') || modelID.startsWith('grok-video')
}
const isGrokTextModel = (id: string) => !isGrokImageModel(id) && !isGrokVideoModel(id)

const supportsGrokImageTest = computed(
  () => isGrokAccount.value && grokTestMode.value === 'image'
)
const supportsGrokVideoTest = computed(
  () => isGrokAccount.value && grokTestMode.value === 'video'
)

const supportsImageTest = computed(
  () => supportsGeminiImageTest.value || supportsOpenAIImageTest.value || supportsGrokImageTest.value
)

// Model select only when the mode needs a model.
const showModelSelect = computed(() => {
  if (!isGrokAccount.value) return true
  return grokTestMode.value === 'text' || grokTestMode.value === 'image' || grokTestMode.value === 'video'
})

const modelOptionsForMode = computed(() => {
  if (!isGrokAccount.value) return availableModels.value
  if (grokTestMode.value === 'image') {
    return availableModels.value.filter((m) => isGrokImageModel(m.id))
  }
  if (grokTestMode.value === 'video') {
    return availableModels.value.filter((m) => isGrokVideoModel(m.id))
  }
  if (grokTestMode.value === 'text') {
    return availableModels.value.filter((m) => isGrokTextModel(m.id))
  }
  return []
})

const isCompactTest = computed(() => canUseOpenAICompactTest.value && testMode.value === 'compact')
const supportsTextTestInput = computed(() => !!props.account &&
  props.account.platform !== 'typesafe' &&
  !isCompactTest.value &&
  !supportsImageTest.value &&
  (!isGrokAccount.value || grokTestMode.value === 'text'))

const supportsPromptInput = computed(() => {
  if (supportsTextTestInput.value) return true
  if (!isGrokAccount.value) {
    return supportsImageTest.value
  }
  return (
    grokTestMode.value === 'image' ||
    grokTestMode.value === 'video' ||
    grokTestMode.value === 'search' ||
    grokTestMode.value === 'tts'
  )
})

const supportsImageUpload = computed(
  () => supportsTextTestInput.value || supportsOpenAIImageTest.value || supportsGeminiImageTest.value ||
    (isGrokAccount.value && (grokTestMode.value === 'image' || grokTestMode.value === 'video'))
)
const supportsAudioUpload = computed(() => isGrokAccount.value && grokTestMode.value === 'stt')
const imageUploadLabel = computed(() =>
  supportsTextTestInput.value || supportsGeminiImageTest.value
    ? t('admin.accounts.attachments.label')
    : grokTestMode.value === 'video'
      ? t('admin.accounts.grok.videoFirstFrameLabel')
      : t('admin.accounts.grok.imageUploadLabel')
)

const imageUploadHint = computed(() => {
  if (supportsTextTestInput.value) {
    return [
      t('admin.accounts.imageUploadHint'),
      ...(isGrokAccount.value ? [t('admin.accounts.attachments.singleImage')] : []),
      t('admin.accounts.attachments.visionHint')
    ].join(' ')
  }
  return !isGrokAccount.value
    ? t('admin.accounts.imageUploadHint')
    : grokTestMode.value === 'video'
      ? t('admin.accounts.grok.videoFirstFrameHint')
      : t('admin.accounts.grok.imageUploadHint')
})

const readFileAsDataURL = (file: File): Promise<string> =>
  new Promise((resolve, reject) => {
    const reader = new FileReader()
    reader.onload = () => resolve(String(reader.result || ''))
    reader.onerror = () => reject(new Error(t('admin.accounts.grok.fileReadFailed')))
    reader.readAsDataURL(file)
  })

let audioUploadVersion = 0
const onAudioFileChange = async (event: Event) => {
  const version = ++audioUploadVersion
  const input = event.target as HTMLInputElement
  const file = input.files?.[0]
  if (!file) {
    uploadAudioDataURL.value = ''
    uploadAudioName.value = ''
    return
  }
  if (file.size > 6 * 1024 * 1024) {
    errorMessage.value = t('admin.accounts.grok.mediaTooLarge')
    status.value = 'error'
    input.value = ''
    return
  }
  try {
    const dataURL = await readFileAsDataURL(file)
    if (version !== audioUploadVersion) return
    uploadAudioDataURL.value = dataURL
    uploadAudioName.value = file.name
  } catch {
    if (version !== audioUploadVersion) return
    uploadAudioDataURL.value = ''
    uploadAudioName.value = ''
    errorMessage.value = t('admin.accounts.grok.fileReadFailed')
    status.value = 'error'
  }
}

const clearMediaUploads = () => {
  audioUploadVersion++
  clearImageUpload()
  uploadAudioDataURL.value = ''
  uploadAudioName.value = ''
  if (imageFileInput.value) imageFileInput.value.value = ''
  if (audioFileInput.value) audioFileInput.value.value = ''
}

const promptInputLabel = computed(() => {
  if (supportsTextTestInput.value) return t('admin.accounts.testMessageLabel')
  if (supportsGrokVideoTest.value || grokTestMode.value === 'video') {
    return t('admin.accounts.videoPromptLabel')
  }
  if (supportsImageTest.value || grokTestMode.value === 'image') {
    return t('admin.accounts.imagePromptLabel')
  }
  if (grokTestMode.value === 'search') {
    return t('admin.accounts.grok.searchQueryLabel')
  }
  if (grokTestMode.value === 'tts') {
    return t('admin.accounts.grok.ttsTextLabel')
  }
  return t('admin.accounts.imagePromptLabel')
})

const promptInputPlaceholder = computed(() => {
  if (supportsTextTestInput.value) return t('admin.accounts.testMessagePlaceholder')
  if (grokTestMode.value === 'video') {
    return t('admin.accounts.videoPromptPlaceholder')
  }
  if (grokTestMode.value === 'image' || supportsImageTest.value) {
    return t('admin.accounts.imagePromptPlaceholder')
  }
  if (grokTestMode.value === 'search') {
    return t('admin.accounts.grok.searchQueryPlaceholder')
  }
  if (grokTestMode.value === 'tts') {
    return t('admin.accounts.grok.ttsTextPlaceholder')
  }
  return ''
})

const promptInputHint = computed(() => {
  if (supportsTextTestInput.value) return t('admin.accounts.testMessageHint')
  if (grokTestMode.value === 'video') {
    return t('admin.accounts.videoTestHint')
  }
  if (supportsOpenAIImageTest.value) {
    return openAIImageTestMode.value === 'image_responses'
      ? t('admin.accounts.openai.imageTestHintResponses')
      : t('admin.accounts.openai.imageTestHintImages')
  }
  if (grokTestMode.value === 'image' || supportsImageTest.value) {
    return t('admin.accounts.imageTestHint')
  }
  if (grokTestMode.value === 'search') {
    return t('admin.accounts.grok.searchTestHint')
  }
  if (grokTestMode.value === 'tts') {
    return t('admin.accounts.grok.ttsTestHint')
  }
  if (grokTestMode.value === 'stt') {
    return t('admin.accounts.grok.sttTestHint')
  }
  if (grokTestMode.value === 'realtime') {
    return t('admin.accounts.grok.realtimeTestHint')
  }
  return ''
})

const testModeSummary = computed(() => {
  if (isCompactTest.value) return t('admin.accounts.openai.testModeCompact')
  if (supportsOpenAIImageTest.value) {
    return openAIImageTestMode.value === 'image_responses'
      ? t('admin.accounts.openai.imageTestModeResponses')
      : t('admin.accounts.openai.imageTestModeImages')
  }
  if (isGrokAccount.value) {
    switch (grokTestMode.value) {
      case 'video':
        return t('admin.accounts.videoTestMode')
      case 'image':
        return t('admin.accounts.imageTestMode')
      case 'search':
        return t('admin.accounts.grok.searchTestMode')
      case 'tts':
        return t('admin.accounts.grok.ttsTestMode')
      case 'stt':
        return t('admin.accounts.grok.sttTestMode')
      case 'realtime':
        return t('admin.accounts.grok.realtimeTestMode')
      default:
        return t('admin.accounts.grok.textTestMode')
    }
  }
  if (supportsImageTest.value) return t('admin.accounts.imageTestMode')
  if (supportsTextTestInput.value) return t('admin.accounts.textTestMode')
  return t('admin.accounts.testPrompt')
})

const canStartTest = computed(() => {
  if (status.value === 'connecting') return false
  if (isGrokAccount.value) {
    if (
      grokTestMode.value === 'search' ||
      grokTestMode.value === 'tts' ||
      grokTestMode.value === 'stt' ||
      grokTestMode.value === 'realtime'
    ) {
      return true // standalone modes (prompt/model optional)
    }
    return Boolean(selectedModelId.value)
  }
  return Boolean(selectedModelId.value)
})

const sortTestModels = (models: ClaudeModel[]) => {
  const priorityMap = new Map(prioritizedGeminiModels.map((id, index) => [id, index]))

  return [...models].sort((a, b) => {
    const aPriority = priorityMap.get(a.id) ?? Number.MAX_SAFE_INTEGER
    const bPriority = priorityMap.get(b.id) ?? Number.MAX_SAFE_INTEGER
    if (aPriority !== bPriority) return aPriority - bPriority
    return 0
  })
}

// Load available models when modal opens
const applyDefaultPromptForMode = () => {
  if (!supportsPromptInput.value || promptEdited.value) return
  if (testPrompt.value.trim()) return
  if (grokTestMode.value === 'video') {
    testPrompt.value = t('admin.accounts.videoPromptDefault')
  } else if (grokTestMode.value === 'image' || supportsImageTest.value) {
    testPrompt.value = t('admin.accounts.imagePromptDefault')
  } else if (grokTestMode.value === 'search') {
    testPrompt.value = t('admin.accounts.grok.searchQueryDefault')
  } else if (grokTestMode.value === 'tts') {
    testPrompt.value = t('admin.accounts.grok.ttsTextDefault')
  }
}

const pickDefaultModelForMode = () => {
  const opts = modelOptionsForMode.value
  if (!opts.length) {
    selectedModelId.value = ''
    return
  }
  if (opts.some((m) => m.id === selectedModelId.value)) return
  if (grokTestMode.value === 'text') {
    const preferred =
      opts.find((m) => m.id.includes('grok-4.5')) ||
      opts.find((m) => m.id === 'grok') ||
      opts[0]
    selectedModelId.value = preferred.id
    return
  }
  selectedModelId.value = opts[0].id
}

watch(
  () => props.show,
  async (newVal) => {
    if (newVal && props.account) {
      testMode.value = 'default'
      openAIImageTestMode.value = 'image'
      imageSize.value = 'auto'
      imageQuality.value = 'auto'
      imageOutputFormat.value = 'png'
      grokTestMode.value = 'text'
      resetState()
      await loadAvailableModels()
      if (isGrokAccount.value) pickDefaultModelForMode()
      if (isGrokAccount.value || supportsOpenAIImageTest.value) applyDefaultPromptForMode()
    } else {
      abortStream()
    }
  }
)

const resetDraft = () => {
  testPrompt.value = ''
  promptEdited.value = false
  clearMediaUploads()
}


watch(grokTestMode, () => {
  if (!isGrokAccount.value) return
  if (!promptEdited.value) testPrompt.value = ''
  pickDefaultModelForMode()
  applyDefaultPromptForMode()
})

watch(supportsOpenAIImageTest, (supportsImage, previouslySupportedImage) => {
  if (supportsImage) {
    applyDefaultPromptForMode()
    return
  }
  if (
    previouslySupportedImage &&
    !promptEdited.value &&
    testPrompt.value === t('admin.accounts.imagePromptDefault')
  ) {
    testPrompt.value = ''
  }
})

type LoadAvailableModelsOptions = {
  refresh?: boolean
}

const loadAvailableModels = async (options: LoadAvailableModelsOptions = {}) => {
  const account = props.account
  if (!account || !props.show || !canUseAccountInference(account)) { loadingModels.value = false; return }

  const generation = ++modelsGeneration
  modelsRefreshPending = false
  loadingModels.value = true
  selectedModelId.value = '' // Reset selection before loading
  try {
    const models = await adminAPI.accounts.getAvailableModels(props.account.id)
    availableModels.value = props.account.platform === 'gemini' || props.account.platform === 'antigravity'
      ? sortTestModels(models)
      : models
    // Default selection by platform
    if (availableModels.value.length > 0) {
      if (props.account.platform === 'gemini') {
        selectedModelId.value = availableModels.value[0].id
      } else {
        // Try to select Sonnet as default, otherwise use first model
        const sonnetModel = availableModels.value.find((m) => m.id.includes('sonnet'))
        selectedModelId.value = sonnetModel?.id || availableModels.value[0].id
      }
    }
  } catch (error) {
    console.error('Failed to load available models:', error)
    // Fallback to empty list
    availableModels.value = []
    selectedModelId.value = ''
  } finally {
    if (generation === modelsGeneration) loadingModels.value = false
  }
}

const refreshKiroUpstreamModels = async () => {
  if (!canRefreshKiroUpstreamModels.value || loadingModels.value || status.value === 'connecting') return
  await loadAvailableModels({ refresh: true })
}

const resetState = () => {
  abortStream()
  modelAudit.value = {}
  status.value = 'idle'
  outputLines.value = []
  imageRequestProtocol.value = ''
  imageUpstreamProtocol.value = ''
  streamingContent.value = ''
  interruptedContentIndex.value = null
  errorMessage.value = ''
  showRawResponse.value = false
  upstreamError.value = {}
  adminHttpStatus.value = undefined
  clearReferenceCollage()
  generatedImages.value = []
  generatedAudios.value = []
  generatedVideos.value = []
  previewImageUrl.value = ''
}

const handleClose = () => {
  updateDraftForSession()
  resetState()
  emit('close')
}

const abortStream = () => {
  testGeneration++
  if (abortController) {
    abortController.abort()
    abortController = null
  }
}

const flushStreamingContent = (preservePartialLine = false) => {
  if (!preservePartialLine) interruptedContentIndex.value = null
  if (!streamingContent.value) return
  outputLines.value.push({ text: streamingContent.value, class: 'text-green-300' })
  if (preservePartialLine && !streamingContent.value.endsWith('\n')) {
    interruptedContentIndex.value = outputLines.value.length - 1
  }
  streamingContent.value = ''
}

const appendStreamingContent = (text: string) => {
  // Status logs are independent of content deltas. A stage's duration (or a
  // body's next token) still belongs to its open line, even after a log arrives.
  if (interruptedContentIndex.value !== null) {
    const newline = text.indexOf('\n')
    outputLines.value[interruptedContentIndex.value].text += newline < 0 ? text : text.slice(0, newline)
    if (newline < 0) return
    interruptedContentIndex.value = null
    // The output row boundary supplies this newline; subsequent paragraphs
    // and whitespace remain untouched in the streaming block.
    text = text.slice(newline + 1)
  }
  streamingContent.value += text
}

const addLine = (text: string, className: string = 'text-gray-300', preservePartialLine = false) => {
  flushStreamingContent(preservePartialLine)
  outputLines.value.push({ text, class: className })
  scrollToBottom()
}

const scrollToBottom = async () => {
  await nextTick()
  if (terminalRef.value) {
    terminalRef.value.scrollTop = terminalRef.value.scrollHeight
  }
}

const startTest = async () => {
  if (!props.account || !canStartTest.value) return

  resetState()
  status.value = 'connecting'
  addLine(t('admin.accounts.startingTestForAccount', { name: props.account.name }), 'text-blue-400')
  addLine(t('admin.accounts.testAccountTypeLabel', { type: props.account.type }), 'text-gray-400')
  if (isGrokAccount.value) {
    const modeLabel =
      grokTestModeOptions.value.find((o) => o.value === grokTestMode.value)?.label || grokTestMode.value
    addLine(t('admin.accounts.grok.selectedTestMode', { mode: modeLabel }), 'text-gray-400')
  }
  addLine('', 'text-gray-300')

  abortStream()

  abortController = new AbortController()
  const generation = testGeneration

  try {
    // Use the configured API base; EventSource does not support POST.
    const url = buildApiUrl(`/admin/accounts/${props.account.id}/test`)
    const requestBody: {
      model_id: string
      prompt: string
      mode?: string
      image_size?: string
      quality?: string
      output_format?: string
      image_data_url?: string
      image_data_urls?: string[]
      text_files?: { filename: string; file_data: string }[]
      audio_data_url?: string
    } = {
      model_id: showModelSelect.value ? selectedModelId.value : '',
      prompt: supportsTextTestInput.value
        ? (testPrompt.value.trim() ? testPrompt.value : '')
        : supportsPromptInput.value ? testPrompt.value.trim() : ''
    }
    if (isOpenAIAccount.value) {
      requestBody.mode = testMode.value
    }
    if (isGrokAccount.value) {
      // Always send explicit Grok mode. search/tts/stt/realtime are standalone
      // endpoints (no free-form model select). text/image/video use optional model.
      requestBody.mode = grokTestMode.value
      if (
        grokTestMode.value === 'search' ||
        grokTestMode.value === 'tts' ||
        grokTestMode.value === 'stt' ||
        grokTestMode.value === 'realtime'
      ) {
        requestBody.model_id = ''
      }
      if (uploadAudioDataURL.value && grokTestMode.value === 'stt') {
        requestBody.audio_data_url = uploadAudioDataURL.value
      }
    }

    if (supportsImageUpload.value) Object.assign(requestBody, attachmentRequest.value)

    const performRequest = async () => {
      if (generation !== testGeneration) return
      // Use fetch with streaming for SSE since EventSource doesn't support POST.
      const response = await fetch(url, {
        method: 'POST',
        headers: {
          Authorization: `Bearer ${localStorage.getItem('auth_token')}`,
          'Content-Type': 'application/json',
          [ADMIN_UI_REQUEST_HEADER]: '1'
        },
        body: JSON.stringify(requestBody),
        signal: abortController!.signal
      })

      if (generation !== testGeneration) { await response.body?.cancel(); return }
      if (!response.ok) {
        let payload: Record<string, unknown> = {}
        adminHttpStatus.value = response.status
        try {
          const body = await response.text()
          if (generation !== testGeneration) return
          upstreamError.value = { error_response_body: body }
          const parsed = JSON.parse(body)
          if (parsed && typeof parsed === 'object') payload = parsed as Record<string, unknown>
        } catch {
          // Preserve non-JSON response bodies as plain text diagnostics.
        }
        throw {
          status: response.status,
          code: typeof payload.code === 'string' ? payload.code : undefined,
          reason: typeof payload.reason === 'string' ? payload.reason : undefined,
          message: t('admin.accounts.testFailed')
        }
      }

      adminHttpStatus.value = undefined
      upstreamError.value = {}
      const reader = response.body?.getReader()
      if (!reader) {
        throw new Error(t('admin.accounts.grok.noResponseBody'))
      }

      const decoder = new TextDecoder()
      // Reference collages can exceed 33 MiB as base64. Accumulate fragments
      // without repeatedly copying/scanning the entire unfinished SSE line.
      let lineParts: string[] = []
      let sawCompletion = false

      const processSSELine = (line: string) => {
        const normalized = line.endsWith('\r') ? line.slice(0, -1) : line
        if (!normalized.startsWith('data:')) return
        const jsonStr = normalized.slice(5).trim()
        if (!jsonStr) return
        try {
          const event = JSON.parse(jsonStr)
          if (event.type === 'test_complete') sawCompletion = true
          handleEvent(event)
        } catch {
          // Malformed debug frames can contain credentials; never log parser input.
        }
      }

      const consumeChunk = (chunk: string) => {
        const lines = chunk.split('\n')
        for (let i = 0; i < lines.length - 1; i++) {
          lineParts.push(lines[i])
          processSSELine(lineParts.join(''))
          lineParts = []
        }
        if (lines[lines.length - 1]) lineParts.push(lines[lines.length - 1])
      }

      while (true) {
        const { done, value } = await reader.read()
        if (generation !== testGeneration) { await reader.cancel(); return }
        if (done) {
          // A final SSE frame may not include a trailing newline.
          break
        }

      }
      if (!sawCompletion && status.value !== 'error') {
        flushStreamingContent()
        status.value = 'error'
        errorMessage.value = t('admin.accounts.testStreamIncomplete')
      }
    }
    await performRequest()
  } catch (error: unknown) {
    if (generation !== testGeneration) return
    if (error instanceof DOMException && error.name === 'AbortError') {
      status.value = 'idle'
      return
    }
    status.value = 'error'
    const msg = error instanceof Error
        ? error.message
        : typeof error === 'object' && error && 'message' in error && typeof (error as { message?: unknown }).message === 'string'
          ? (error as { message: string }).message
          : t('common.unknownError')
    errorMessage.value = errorMessage.value.trim() || msg.trim() || t('common.unknownError')
    addLine(t('admin.accounts.errorPrefix', { message: errorMessage.value }), 'text-red-400')
  }
}

watch(isWebSVGOutput, (enabled, previouslyEnabled) => {
  if (!enabled && previouslyEnabled && selectedModelId.value === 'auto' &&
    !availableModels.value.some(model => model.id === 'auto')) {
    selectedModelId.value = availableModels.value.find(model => isWebSVGTextModel(model.id))?.id || availableModels.value[0]?.id || ''
  }
}, { flush: 'sync' })
watch(selectedModelId, resetState, { flush: 'sync' })
watch([testMode, openAIImageTestMode, grokTestMode], () => {
  resetState()
}, { flush: 'sync' })
onBeforeUnmount(() => {
  resetDraft()
  modelsGeneration++
  abortStream()
})

const handleEvent = (event: ModelAudit & UpstreamErrorDetails & {
  type: string
  text?: string
  model?: string
  success?: boolean
  error?: string
  image_url?: string
  audio_url?: string
  video_url?: string
  mime_type?: string
  byte_size?: number
  image_role?: 'original' | 'upscaled'
  image_pair_id?: string
} & Record<string, unknown>) => {
  if ('requested_model' in event || 'upstream_model' in event || 'upstream_response_model' in event || 'upstream_model_mismatch' in event) {
    modelAudit.value = {
      requested_model: event.requested_model,
      upstream_model: event.upstream_model,
      upstream_response_model: event.upstream_response_model,
      upstream_model_mismatch: event.upstream_model_mismatch
    }
  }
  switch (event.type) {
    case 'test_start':
      addLine(t('admin.accounts.connectedToApi'), 'text-green-400')
      if (event.model) {
        addLine(t('admin.accounts.usingModel', { model: event.model }), 'text-cyan-400')
      }
      addLine(
        isGrokAccount.value
          ? grokTestMode.value === 'video'
            ? t('admin.accounts.sendingVideoRequest')
            : grokTestMode.value === 'image'
              ? t('admin.accounts.sendingImageRequest')
              : grokTestMode.value === 'search'
                ? t('admin.accounts.grok.sendingSearchRequest')
                : grokTestMode.value === 'tts'
                  ? t('admin.accounts.grok.sendingTTSRequest')
                  : grokTestMode.value === 'stt'
                    ? t('admin.accounts.grok.sendingSTTRequest')
                    : grokTestMode.value === 'realtime'
                      ? t('admin.accounts.grok.sendingRealtimeRequest')
                      : t('admin.accounts.sendingTestMessage')
          : supportsImageTest.value
            ? t('admin.accounts.sendingImageRequest')
            : t('admin.accounts.sendingTestMessage'),
        'text-gray-400'
      )
      addLine('', 'text-gray-300')
      outputLines.value.push({ text: t('admin.accounts.response'), class: 'text-yellow-400', isResponseHeader: true })
      break

    case 'content':
      if (event.text) {
        appendStreamingContent(event.text)
        scrollToBottom()
      }
      break

    case 'image':
      if (event.image_url) {
        generatedImages.value.push({
          url: event.image_url,
          mimeType: event.mime_type
        })
        addLine(t('admin.accounts.imageReceived', { count: generatedImages.value.length }), 'text-purple-300')
      }
      break

    case 'audio':
      if (event.audio_url) {
        generatedAudios.value.push({
          url: event.audio_url,
          mimeType: event.mime_type
        })
        addLine(t('admin.accounts.audioReceived', { count: generatedAudios.value.length }), 'text-purple-300')
      }
      break

    case 'video':
      if (event.video_url) {
        generatedVideos.value.push({
          url: event.video_url,
          mimeType: event.mime_type
        })
        addLine(t('admin.accounts.videoReceived', { count: generatedVideos.value.length }), 'text-purple-300')
      }
      break

    case 'status':
      if (event.text) {
        // Account image tests report the request and first actual upstream as
        // separate status events. Keep their exact text outside content deltas.
        if (supportsOpenAIImageTest.value && event.text.startsWith('请求协议: ')) {
          imageRequestProtocol.value = event.text
        } else if (supportsOpenAIImageTest.value && event.text.startsWith('上游协议: ')) {
          imageUpstreamProtocol.value ||= event.text
        } else {
          addLine(event.text, 'text-cyan-300', true)
        }
      }
      break

    case 'test_complete':
      // Move streaming content to output lines
      flushStreamingContent()
      scrollToBottom()
      if (event.success && status.value !== 'error') {
        status.value = 'success'
      } else {
        status.value = 'error'
        errorMessage.value = event.error?.trim() || errorMessage.value.trim() || t('admin.accounts.testFailed')
      }
      break

    case 'error':
      upstreamError.value = {
        upstream_status_code: event.upstream_status_code,
        upstream_response_received: event.upstream_response_received,
        error_response_body: event.error_response_body,
        error_response_body_truncated: event.error_response_body_truncated,
        error_response_body_limit: event.error_response_body_limit
      }
      status.value = 'error'
      errorMessage.value = event.error?.trim() || errorMessage.value.trim() || t('common.unknownError')
      flushStreamingContent()
      scrollToBottom()
      break
  }
}

const copyOutput = () => {
  const lines = outputLines.value.flatMap(line => line.isResponseHeader
    ? [line.text, ...imageProtocolLines.value]
    : [line.text])
  if (status.value === 'error') {
    lines.push(errorMessage.value)
    if (upstreamStatusText.value) lines.push(upstreamStatusText.value)
    if (upstreamError.value.error_response_body !== undefined) {
      lines.push(errorBodyLabel.value, upstreamError.value.error_response_body === ''
        ? t('admin.accounts.testErrorBodyEmpty') : upstreamError.value.error_response_body)
    }
    if (upstreamTruncationText.value) lines.push(upstreamTruncationText.value)
  }
  copyToClipboard(lines.join('\n'), t('admin.accounts.outputCopied'))
}
</script>

<style>
.fade-enter-active,
.fade-leave-active {
  transition: opacity 0.2s ease;
}
.fade-enter-from,
.fade-leave-to {
  opacity: 0;
}
</style>
