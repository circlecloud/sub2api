<template>
  <BaseDialog
    :show="show"
    :title="t('admin.accounts.testAccountConnection')"
    :width="showImageComparison ? 'wide' : 'normal'"
    :max-width="showImageComparison ? undefined : 640"
    @close="handleClose"
  >
    <div v-if="account && !canUseAccountInference(account)" role="status" class="text-sm text-amber-700 dark:text-amber-300">{{ t(siwcInferenceHintKey(account)) }}</div>
    <div v-else class="space-y-4">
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
          id="account-test-model"
          v-model="selectedModelId"
          :aria-label="t(isWebSVGOutput ? 'admin.accounts.imageSVGTextModel' : 'admin.accounts.selectTestModel')"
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
          v-model="openAITestModeSelection"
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
        <div class="flex items-center gap-1">
          <label class="text-sm font-medium text-gray-700 dark:text-gray-300">
            {{ imageUploadLabel }}
          </label>
          <HelpTooltip v-if="isNativeSVGOutput" :content="t('admin.accounts.imageSVGNoReference')" trigger="both" />
        </div>
        <div class="flex items-center gap-3">
          <button
            type="button"
            class="btn btn-secondary btn-sm shrink-0"
            :disabled="status === 'connecting' || isReadingImage || isNativeSVGOutput"
            @click="imageFileInput?.click()"
          >
            {{ t(isOAuthNativeImageFormat ? 'admin.accounts.grok.chooseImageFile' : 'admin.accounts.attachments.choose') }}
          </button>
          <span v-if="isReadingImage || !attachments.length" class="min-w-0 truncate text-xs text-gray-500 dark:text-gray-400">
            {{ isReadingImage ? t('common.loading') : t('common.noFileSelected') }}
          </span>
          <button
            v-if="attachments.length || isReadingImage"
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
            :disabled="status === 'connecting' || isNativeSVGOutput"
            @change="onTestAttachmentChange"
          />
        </div>
        <p v-if="!isOAuthNativeImageFormat" class="text-xs text-gray-500 dark:text-gray-400">{{ imageUploadHint }}</p>
        <VueDraggable
          v-model="sortableAttachments"
          :animation="200"
          :disabled="attachmentsLocked"
          filter=".attachment-remove"
          :prevent-on-filter="false"
          class="flex flex-wrap gap-2"
          data-testid="test-attachments"
        >
          <div
            v-for="(attachment, index) in attachments"
            :key="attachmentKey(attachment)"
            class="group relative flex h-20 w-20 shrink-0 items-center justify-center rounded-lg border border-gray-200 p-2 focus-visible:outline focus-visible:outline-2 focus-visible:outline-primary-500 dark:border-dark-500"
            :class="{ 'cursor-grab active:cursor-grabbing': !attachmentsLocked }"
            :title="attachment.filename"
            :aria-label="`${attachment.filename}. ${t('admin.accounts.attachments.sortHint')}`"
            :aria-disabled="attachmentsLocked"
            aria-keyshortcuts="Alt+ArrowLeft Alt+ArrowRight"
            role="group"
            :tabindex="attachmentsLocked ? -1 : 0"
            data-testid="test-attachment"
            @keydown.alt.left.prevent.stop="moveAttachment(index, -1, $event)"
            @keydown.alt.right.prevent.stop="moveAttachment(index, 1, $event)"
          >
            <img v-if="attachment.kind === 'image'" :src="attachment.dataURL" :alt="t('admin.accounts.grok.uploadPreviewAlt')" :draggable="false" class="h-16 w-16 object-contain" />
            <div v-else class="flex min-w-0 flex-col items-center gap-1">
              <Icon name="document" class="shrink-0 text-gray-400" />
              <span class="line-clamp-2 w-full break-all text-center text-[10px] leading-tight text-gray-600 dark:text-gray-300" data-testid="text-attachment-filename">{{ attachment.filename }}</span>
            </div>
            <button
              type="button"
              class="attachment-remove absolute -right-1 -top-1 flex h-6 w-6 items-center justify-center rounded-full bg-gray-800 text-white opacity-100 transition-opacity focus-visible:outline focus-visible:outline-2 focus-visible:outline-primary-500 disabled:cursor-not-allowed [@media(hover:hover)]:opacity-0 [@media(hover:hover)]:group-hover:opacity-100 [@media(hover:hover)]:group-focus-within:opacity-100"
              :disabled="attachmentsLocked"
              :title="`${t('common.remove')}: ${attachment.filename}`"
              :aria-label="`${t('common.remove')}: ${attachment.filename}`"
              data-testid="remove-attachment"
              @pointerdown.stop
              @mousedown.stop
              @touchstart.stop
              @click.stop="removeTestAttachment(index)"
            >
              <Icon name="x" size="sm" />
            </button>
          </div>
        </VueDraggable>
      </div>

      <div v-if="supportsGeminiImageParameters" class="space-y-1.5" data-testid="gemini-image-parameters">
        <div class="grid grid-cols-1 gap-3 sm:grid-cols-2">
          <div class="space-y-1.5">
            <label for="account-test-gemini-aspect-ratio" class="text-sm font-medium text-gray-700 dark:text-gray-300">{{ t('admin.accounts.geminiImageAspectRatio') }}</label>
            <Select id="account-test-gemini-aspect-ratio" v-model="geminiAspectRatio" :options="geminiAspectRatioOptions" :aria-label="t('admin.accounts.geminiImageAspectRatio')" :aria-describedby="geminiImageParametersError ? 'account-test-gemini-parameters-error' : undefined" :error="!!geminiImageParametersError" :disabled="loadingModels || status === 'connecting'" data-testid="gemini-aspect-ratio-select" />
          </div>
          <div v-if="geminiImageSizeOptions.length > 1" class="space-y-1.5">
            <label for="account-test-gemini-image-size" class="text-sm font-medium text-gray-700 dark:text-gray-300">{{ t('admin.accounts.geminiImageResolution') }}</label>
            <Select id="account-test-gemini-image-size" v-model="geminiImageSize" :options="geminiImageSizeOptions" :aria-label="t('admin.accounts.geminiImageResolution')" :aria-describedby="geminiImageParametersError ? 'account-test-gemini-parameters-error' : undefined" :error="!!geminiImageParametersError" :disabled="loadingModels || status === 'connecting'" data-testid="gemini-image-size-select" />
          </div>
        </div>
        <p v-if="geminiImageParametersError" id="account-test-gemini-parameters-error" class="text-sm text-red-500" role="alert">{{ geminiImageParametersError }}</p>
      </div>

      <div v-if="supportsOpenAIImageTest" class="space-y-1.5" data-testid="image-size-field">
        <ImageSizeSelector
          id="account-test-image-size"
          :key="`${show}-${account?.id}`"
          v-model="imageSize"
          :label="t('admin.accounts.imageSize')"
          :hint="t('admin.accounts.imageSizeHint')"
          placeholder="WxH"
          :disabled="status === 'connecting'"
          :valid="isImageSizeValid"
          test-id="image-size"
        />
      </div>

      <div v-if="supportsOpenAIImageTest" class="grid grid-cols-2 gap-3">
        <div class="space-y-1.5">
          <label for="account-test-image-quality" class="text-sm font-medium text-gray-700 dark:text-gray-300">{{ t('admin.accounts.imageQuality') }}</label>
          <Select id="account-test-image-quality" v-model="imageQuality" :options="imageQualityOptions" :aria-label="t('admin.accounts.imageQuality')" :disabled="status === 'connecting'" data-testid="image-quality-select" />
        </div>
        <div class="space-y-1.5">
          <div class="flex items-center gap-1">
            <label for="account-test-image-output-format" class="text-sm font-medium text-gray-700 dark:text-gray-300">{{ t('admin.accounts.imageOutputFormat') }}</label>
            <HelpTooltip v-if="supportsAdvancedImageFormats || (imageAccountRoute === 'codex' && hasTextAttachments)" :content="t(isWebBackendImageAccount ? 'admin.accounts.imageWebFormatsHint' : imageAccountRoute === 'codex' && hasTextAttachments ? 'admin.accounts.imageOAuthNativeNoText' : 'admin.accounts.imageNativeFormatsHint')" trigger="both" />
          </div>
          <Select id="account-test-image-output-format" v-model="imageOutputFormat" :options="imageOutputFormatOptions" :aria-label="t('admin.accounts.imageOutputFormat')" :disabled="status === 'connecting' || (imageAccountRoute === 'codex' && isReadingImage)" data-testid="image-output-format-select" />
        </div>
      </div>

      <div v-if="isGIFOutput" class="grid grid-cols-2 gap-3" data-testid="image-gif-fields">
        <div class="space-y-1.5">
          <label for="account-test-image-frame-count" class="text-sm font-medium text-gray-700 dark:text-gray-300">{{ t('admin.accounts.imageFrameCount') }}</label>
          <input id="account-test-image-frame-count" v-model.number="imageFrameCount" type="number" min="2" :max="isWebBackendImageAccount ? 120 : 16" step="1" :placeholder="isWebBackendImageAccount ? t('common.optional') : undefined" class="input" :disabled="status === 'connecting'" :aria-invalid="!isImageFrameCountValid" :aria-describedby="imageFormatError ? 'account-test-image-format-error' : undefined" data-testid="image-frame-count" />
        </div>
        <div class="space-y-1.5">
          <label for="account-test-image-frame-duration" class="text-sm font-medium text-gray-700 dark:text-gray-300">{{ t('admin.accounts.imageFrameDuration') }}</label>
          <input id="account-test-image-frame-duration" v-model.number="imageFrameDuration" type="number" min="20" :max="isWebBackendImageAccount ? 10000 : 2000" :step="isWebBackendImageAccount ? 1 : 10" :placeholder="isWebBackendImageAccount ? t('common.optional') : undefined" class="input" :disabled="status === 'connecting'" :aria-invalid="!isImageFrameDurationValid" :aria-describedby="imageFormatError ? 'account-test-image-format-error' : undefined" data-testid="image-frame-duration" />
        </div>
      </div>
      <details v-if="isNativeSVGOutput" class="space-y-3" data-testid="image-svg-fields">
        <summary class="cursor-pointer text-sm font-medium text-gray-700 dark:text-gray-300">{{ t('admin.accounts.imageSVGAdvanced') }}</summary>
        <div class="grid grid-cols-1 gap-3 sm:grid-cols-2">
          <div class="space-y-1.5">
            <div class="flex items-center gap-1">
              <label for="account-test-image-svg-model" class="text-sm font-medium text-gray-700 dark:text-gray-300">{{ t('admin.accounts.imageSVGModel') }}</label>
              <HelpTooltip :content="t('admin.accounts.imageSVGModelHint')" trigger="both" />
            </div>
            <input id="account-test-image-svg-model" v-model="imageSVGModel" type="text" class="input" :placeholder="t('common.optional')" :disabled="status === 'connecting'" data-testid="image-svg-model" />
          </div>
          <div class="space-y-1.5">
            <label for="account-test-image-svg-reasoning" class="text-sm font-medium text-gray-700 dark:text-gray-300">{{ t('admin.accounts.imageSVGReasoning') }}</label>
            <Select id="account-test-image-svg-reasoning" v-model="imageSVGReasoningEffort" :options="imageSVGReasoningOptions" :searchable="false" :disabled="status === 'connecting' || !imageSVGModel.trim()" :aria-label="t('admin.accounts.imageSVGReasoning')" data-testid="image-svg-reasoning" />
          </div>
        </div>
      </details>
      <p v-if="imageFormatNotice" role="status" class="text-xs text-amber-700 dark:text-amber-300" data-testid="image-format-notice">{{ imageFormatNotice }}</p>
      <p v-if="imageFormatError" id="account-test-image-format-error" role="alert" class="text-xs text-red-600 dark:text-red-400" data-testid="image-format-error">{{ imageFormatError }}</p>

      <div v-if="supportsOpenAIImageTest" class="space-y-1.5">
        <div class="flex items-center justify-between gap-3">
          <label for="account-test-image-upscale" class="text-sm font-medium text-gray-700 dark:text-gray-300">{{ t('admin.accounts.imageUpscale') }}</label>
          <Toggle id="account-test-image-upscale" v-model="imageUpscale" :aria-label="t('admin.accounts.imageUpscale')" aria-describedby="account-test-image-upscale-hint" :disabled="status === 'connecting' || !supportsImageUpscale" data-testid="image-upscale-switch" />
        </div>
        <p id="account-test-image-upscale-hint" class="text-xs text-gray-500 dark:text-gray-400">{{ t(supportsImageUpscale ? 'admin.accounts.imageUpscaleHint' : 'admin.accounts.imageNativeNoUpscale') }}</p>
        <div v-if="imageUpscale && supportsImageUpscale" class="space-y-3" data-testid="image-upscale-fields">
          <ImageSizeSelector
            id="account-test-image-upscale-size"
            :key="`${show}-${account?.id}`"
            v-model="imageUpscaleSizeInput"
            :label="t('admin.accounts.imageUpscaleSize')"
            :hint="t('admin.accounts.imageUpscaleSizeHint')"
            placeholder="1024x1024 / 1024*1024"
            :disabled="status === 'connecting'"
            :valid="isImageUpscaleSizeValid"
            test-id="image-upscale-size"
          >
            <template #extra>
              <div class="min-w-0 space-y-1.5">
                <label for="account-test-image-upscale-quality" class="text-sm text-gray-700 dark:text-gray-300">{{ t('admin.accounts.imageUpscaleQuality') }}</label>
                <Select id="account-test-image-upscale-quality" v-model="imageUpscaleQuality" :options="imageUpscaleQualityOptions" :searchable="false" :aria-label="t('admin.accounts.imageUpscaleQuality')" :disabled="status === 'connecting'" data-testid="image-upscale-quality-select" />
              </div>
            </template>
          </ImageSizeSelector>
          <div class="min-w-0 max-w-full space-y-1.5" data-testid="image-upscale-model-field">
            <label for="account-test-image-upscale-model" class="block text-sm font-medium text-gray-700 dark:text-gray-300">{{ t('admin.accounts.imageUpscaleModel') }}</label>
            <Select id="account-test-image-upscale-model" v-model="imageUpscaleModel" :options="imageUpscaleModelOptions" :searchable="false" dropdown-match-trigger wrap-option-labels class="min-w-0 max-w-full" :aria-label="t('admin.accounts.imageUpscaleModel')" aria-describedby="account-test-image-upscale-model-hint" :disabled="status === 'connecting'" data-testid="image-upscale-model-select" />
            <p id="account-test-image-upscale-model-hint" class="text-xs text-gray-500 dark:text-gray-400">{{ t('admin.accounts.imageUpscaleModelHint') }}</p>
          </div>
          <div class="min-w-0 max-w-full space-y-1.5" data-testid="image-upscale-text-restore-field">
            <label for="account-test-image-upscale-text-restore" class="block text-sm font-medium text-gray-700 dark:text-gray-300">{{ t('admin.accounts.imageUpscaleTextRestore') }}</label>
            <Select id="account-test-image-upscale-text-restore" v-model="imageUpscaleTextRestore" :options="imageUpscaleTextRestoreOptions" :searchable="false" dropdown-match-trigger class="min-w-0 max-w-full" :aria-label="t('admin.accounts.imageUpscaleTextRestore')" :disabled="status === 'connecting'" data-testid="image-upscale-text-restore-select" />
          </div>
          <div class="flex items-center justify-between gap-3">
            <label for="account-test-image-upscale-original" class="text-sm font-medium text-gray-700 dark:text-gray-300">{{ t('admin.accounts.imageUpscaleOriginal') }}</label>
            <Toggle id="account-test-image-upscale-original" v-model="imageUpscaleOriginal" :aria-label="t('admin.accounts.imageUpscaleOriginal')" :disabled="status === 'connecting'" data-testid="image-upscale-original-switch" />
          </div>
          <p class="text-xs text-gray-500 dark:text-gray-400">{{ t('admin.accounts.imageUpscaleOriginalHint') }}</p>
          <div v-if="imageUpscaleOriginal" class="space-y-1.5" data-testid="image-upscale-encoding-fields">
            <div class="grid grid-cols-1 items-end gap-3 sm:grid-cols-3" data-testid="image-upscale-encoding-row">
              <div class="min-w-0 space-y-1.5">
                <label for="account-test-image-upscale-output-format" class="block text-sm font-medium text-gray-700 dark:text-gray-300">{{ t('admin.accounts.imageUpscaleOutputFormat') }}</label>
                <Select id="account-test-image-upscale-output-format" v-model="imageUpscaleOutputFormat" :options="imageUpscaleOutputFormatOptions" :searchable="false" :disabled="status === 'connecting'" data-testid="image-upscale-output-format-select" />
              </div>
              <div class="min-w-0 space-y-1.5">
                <label for="account-test-image-upscale-output-compression" class="block text-sm font-medium text-gray-700 dark:text-gray-300">{{ t('admin.accounts.imageUpscaleOutputCompression') }}</label>
                <input id="account-test-image-upscale-output-compression" v-model.number="imageUpscaleOutputCompression" type="number" min="0" max="100" step="1" class="input" :disabled="status === 'connecting' || imageUpscaleOutputFormat === 'png'" :aria-invalid="!isImageUpscaleEncodingValid" aria-describedby="account-test-image-upscale-compression-hint" data-testid="image-upscale-output-compression-input" />
              </div>
              <div class="min-w-0 space-y-1.5">
                <label for="account-test-image-upscale-background" class="block text-sm font-medium text-gray-700 dark:text-gray-300">{{ t('admin.accounts.imageUpscaleBackground') }}</label>
                <Select id="account-test-image-upscale-background" v-model="imageUpscaleBackground" :options="imageUpscaleBackgroundOptions" :searchable="false" :disabled="status === 'connecting'" aria-describedby="account-test-image-upscale-background-hint" data-testid="image-upscale-background-select" />
              </div>
            </div>
            <p class="text-xs text-gray-500 dark:text-gray-400">
              <span id="account-test-image-upscale-compression-hint">{{ t(imageUpscaleOutputFormat === 'png' ? 'admin.accounts.imageUpscaleCompressionNotApplicable' : 'admin.accounts.imageUpscaleCompressionHint') }}</span>
              {{ ' ' }}<span id="account-test-image-upscale-background-hint">{{ t('admin.accounts.imageUpscaleBackgroundHint') }}</span>
            </p>
          </div>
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
      </div>

      <div v-for="collage in referenceCollage ? [referenceCollage] : []" :key="`${referenceCollageVersion}:${collage.url.length}`" data-testid="reference-collage" class="space-y-2">
        <div class="text-xs font-medium text-gray-600 dark:text-gray-300">
          {{ t('admin.accounts.referenceCollagePreview') }}
        </div>
        <div class="flex justify-center">
          <div class="overflow-hidden rounded-xl border border-gray-200 bg-white shadow-sm dark:border-dark-500 dark:bg-dark-700">
            <AccountImageStage :src="collage.url" :alt="t('admin.accounts.referenceCollagePreview')"
              @open="selectedPreviewImage = collage" @load="onReferenceCollageLoad(collage, $event)" @error="onReferenceCollageError(collage)" />
            <div class="border-t border-gray-100 px-3 py-1.5 text-xs text-gray-500 dark:border-dark-500 dark:text-gray-300">
              {{ collage.mimeType || 'image/*' }}<span v-if="collage.dimensions" data-testid="image-natural-size"> · {{ collage.dimensions }}</span>
              · {{ collage.byteSize === undefined ? t('admin.accounts.imageSizeUnknown') : formatBytes(collage.byteSize) }}
            </div>
          </div>
        </div>
      </div>

      <div v-if="generatedImages.length > 0" class="space-y-2">
        <div class="text-xs font-medium text-gray-600 dark:text-gray-300">
          {{ t('admin.accounts.imagePreview') }}
        </div>
        <div
          data-testid="generated-images"
          :class="showImageComparison ? 'grid grid-cols-1 gap-3 sm:grid-cols-2' : 'flex flex-wrap justify-center gap-3'"
        >
          <div
            v-for="(image, index) in generatedImages"
            :key="`${testGeneration}-${index}`"
            :class="{ 'min-w-0 w-full': showImageComparison }"
            class="overflow-hidden rounded-xl border border-gray-200 bg-white shadow-sm dark:border-dark-500 dark:bg-dark-700"
          >
            <AccountImageStage
              :src="image.url" :alt="t('admin.accounts.imagePreviewAlt', { index: index + 1 })"
              :square="showImageComparison" :view="inlineViewFor(image)"
              @open="selectedPreviewImage = image" @load="onGeneratedImageLoad(image, $event)"
              @error="image.dimensions = undefined"
            />
            <div class="flex items-center justify-between gap-3 border-t border-gray-100 px-3 py-1.5 text-xs text-gray-500 dark:border-dark-500 dark:text-gray-300">
              <div>
                <span v-if="image.imageRole">{{ t(image.imageRole === 'original' ? 'admin.accounts.imageOriginalLabel' : 'admin.accounts.imageUpscaledLabel') }} · </span>
                {{ image.mimeType || 'image/*' }}<span v-if="image.dimensions" data-testid="image-natural-size"> · {{ image.dimensions }}</span>
                · {{ image.byteSize === undefined ? t('admin.accounts.imageSizeUnknown') : formatBytes(image.byteSize) }}
              </div>
              <a v-if="imagePreviewDownload(image, index)" v-bind="imagePreviewDownload(image, index)" class="shrink-0 text-primary-600 hover:underline dark:text-primary-400" data-testid="image-download">{{ t('admin.accounts.imageDownload') }}</a>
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

      <AccountImageViewer
        v-if="selectedPreviewImage"
        :images="previewImages"
        @close="selectedPreviewImage = undefined"
      />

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
import Toggle from '@/components/common/Toggle.vue'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import { resolveOpenAIImageAccountRoute, resolveOpenAIEndpointCapabilities } from '@/components/account/credentialsBuilder'
import { getModelsByPlatform } from '@/composables/useModelWhitelist'
import ImageSizeSelector from './ImageSizeSelector.vue'
import AccountImageViewer from './AccountImageViewer.vue'
import AccountImageStage from './AccountImageStage.vue'
import { createImageViewport, type ImageViewport } from '@/composables/useImageViewport'
import { imagePreviewDownload, imagePreviewMetadata, pairedPreviewImages, type PreviewMedia } from '@/utils/imagePreview'
import { formatBytes } from '@/utils/format'
import TextArea from '@/components/common/TextArea.vue'
import { Icon } from '@/components/icons'
import { useClipboard } from '@/composables/useClipboard'
import { buildApiUrl } from '@/api/client'
import { ADMIN_UI_REQUEST_HEADER } from '@/api/adminUIRequest'
import { adminAPI } from '@/api/admin'
import { useGoogleSettingsStore } from '@/stores/googleSettings'
import type { Account, ClaudeModel } from '@/types'
import { isOpenAISiwcAccount, canUseAccountInference, siwcAuthorizationStatus, siwcInferenceHintKey } from '@/utils/openaiSiwc'

const { t } = useI18n()
const googleSettings = useGoogleSettingsStore()
const { copyToClipboard } = useClipboard()

interface OutputLine {
  text: string
  class: string
  isResponseHeader?: boolean
}

const onGeneratedImageLoad = (image: PreviewMedia, event: Event) => {
  const element = event.target as HTMLImageElement
  image.dimensions = element.naturalWidth > 0 && element.naturalHeight > 0
    ? `${element.naturalWidth}x${element.naturalHeight}`
    : undefined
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
const inlineViews = new Map<string | PreviewMedia, ImageViewport>()
const inlineViewFor = (image: PreviewMedia) => {
  const key = image.imagePairId && image.imageRole ? image.imagePairId : image
  let view = inlineViews.get(key)
  if (!view) {
    view = createImageViewport()
    inlineViews.set(key, view)
  }
  return view
}
const generatedAudios = ref<PreviewMedia[]>([])
const generatedVideos = ref<PreviewMedia[]>([])
const selectedPreviewImage = ref<PreviewMedia>()
const referenceCollage = ref<PreviewMedia>()
const referenceCollageVersion = ref(0)
const onReferenceCollageLoad = (image: PreviewMedia, event: Event) => {
  if (image !== referenceCollage.value) return
  onGeneratedImageLoad(image, event)
}
const onReferenceCollageError = (image: PreviewMedia) => {
  if (image !== referenceCollage.value) return
  image.dimensions = undefined
}
const previewImages = computed(() => selectedPreviewImage.value
  ? pairedPreviewImages(selectedPreviewImage.value, generatedImages.value)
  : [])
const clearReferenceCollage = () => {
  referenceCollageVersion.value++
  if (selectedPreviewImage.value === referenceCollage.value) selectedPreviewImage.value = undefined
  referenceCollage.value = undefined
}
watch(status, value => {
  if (value === 'error' || value === 'idle') {
    selectedPreviewImage.value = undefined
    clearReferenceCollage()
  }
}, { flush: 'sync' })
const testMode = ref<'default' | 'compact'>('default')
const openAIImageTestMode = ref<'image' | 'image_responses'>('image')
const imageSize = ref('auto')
const geminiAspectRatio = ref('1:1')
const geminiImageSize = ref('')
const imageUpscale = ref(false)
const imageUpscaleSizeInput = ref('auto')
const imageUpscaleSize = computed(() => imageUpscaleSizeInput.value.trim().replace('*', 'x'))
const imageUpscaleOriginal = ref(false)
const imageUpscaleOutputFormat = ref('webp')
const imageUpscaleOutputCompression = ref<number | string>(90)
const imageUpscaleBackground = ref('auto')
const imageUpscaleBackgroundOptions = computed(() => ['auto', 'opaque', 'transparent'].map(value => ({
  value, label: value, disabled: value === 'transparent' && imageUpscaleOutputFormat.value === 'jpeg'
})))
const isImageUpscaleEncodingValid = computed(() =>
  ['png', 'jpeg', 'webp'].includes(imageUpscaleOutputFormat.value) &&
  (imageUpscaleOutputFormat.value === 'png' || (typeof imageUpscaleOutputCompression.value === 'number' && Number.isInteger(imageUpscaleOutputCompression.value) && imageUpscaleOutputCompression.value >= 0 && imageUpscaleOutputCompression.value <= 100)) &&
  ['auto', 'opaque', 'transparent'].includes(imageUpscaleBackground.value) &&
  !(imageUpscaleOutputFormat.value === 'jpeg' && imageUpscaleBackground.value === 'transparent'))
const imageUpscaleQuality = ref('auto')
const imageUpscaleQualityOptions = ['auto', 'low', 'medium', 'high'].map(value => ({ value, label: value }))
const imageUpscaleModel = ref('auto')
const imageUpscaleModelOptions = computed(() => ['auto', 'realesr-general-x4v3', 'RealESRGAN_x2plus', 'RealESRGAN_x4plus', 'RealESRNet_x4plus'].map(value => ({
  value, label: value === 'auto' ? t('admin.accounts.imageUpscaleModelAuto') : value
})))
const imageUpscaleTextRestore = ref<'off' | 'auto'>('off')
const imageUpscaleTextRestoreOptions = computed(() => [
  { value: 'off', label: t('admin.accounts.imageUpscaleTextRestoreOff') },
  { value: 'auto', label: t('admin.accounts.imageUpscaleTextRestoreAuto') }
])
const isImageUpscaleSizeValid = computed(() => {
  if (/^(?:auto|[124]k)$/.test(imageUpscaleSize.value)) return true
  if (!/^[1-9][0-9]*x[1-9][0-9]*$/.test(imageUpscaleSize.value)) return false
  return imageUpscaleSize.value.split('x').every(value => Number(value) <= 4096)
})
const imageQuality = ref('auto')
const imageOutputFormat = ref('png')
const imageUpscaleOutputFormatOptions = ['png', 'jpeg', 'webp'].map(value => ({ value, label: value }))
const imageAccountRoute = computed(() => resolveOpenAIImageAccountRoute(props.account))
const isWebBackendImageAccount = computed(() => imageAccountRoute.value === 'backend')
// Separate drafts keep native defaults out of optional WebBackend fields.
const nativeImageFrameCount = ref<number | string>(9)
const nativeImageFrameDuration = ref<number | string>(200)
const webImageFrameCount = ref<number | string>('')
const webImageFrameDuration = ref<number | string>('')
const imageFrameCount = computed({
  get: () => isWebBackendImageAccount.value ? webImageFrameCount.value : nativeImageFrameCount.value,
  set: (value: number | string) => { if (isWebBackendImageAccount.value) webImageFrameCount.value = value; else nativeImageFrameCount.value = value }
})
const imageFrameDuration = computed({
  get: () => isWebBackendImageAccount.value ? webImageFrameDuration.value : nativeImageFrameDuration.value,
  set: (value: number | string) => { if (isWebBackendImageAccount.value) webImageFrameDuration.value = value; else nativeImageFrameDuration.value = value }
})
const imageFormatNotice = ref('')
const imageSVGModel = ref('')
const imageSVGReasoningEffort = ref('')
const imageSVGReasoningEfforts = ['none', 'minimal', 'low', 'medium', 'high', 'xhigh', 'max']
const imageSVGReasoningOptions = computed(() => [
  { value: '', label: t('admin.accounts.imageSVGReasoningDefault') },
  ...imageSVGReasoningEfforts.map(value => ({ value, label: value }))
])
const isImageFrameCountValid = computed(() => (isWebBackendImageAccount.value && imageFrameCount.value === '') ||
  (typeof imageFrameCount.value === 'number' && Number.isInteger(imageFrameCount.value) &&
    imageFrameCount.value >= 2 && imageFrameCount.value <= (isWebBackendImageAccount.value ? 120 : 16)))
const isImageFrameDurationValid = computed(() => (isWebBackendImageAccount.value && imageFrameDuration.value === '') ||
  (typeof imageFrameDuration.value === 'number' && Number.isInteger(imageFrameDuration.value) &&
    imageFrameDuration.value >= 20 && imageFrameDuration.value <= (isWebBackendImageAccount.value ? 10000 : 2000) &&
    (isWebBackendImageAccount.value || imageFrameDuration.value % 10 === 0)))
const isImageSizeValid = computed(() => /^(?:auto|[124]k|[1-9][0-9]*x[1-9][0-9]*)$/.test(imageSize.value.trim()))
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
  ...(props.account?.type === 'oauth' ? [{ value: 'compact', label: t('admin.accounts.openai.testModeCompact') }] : []),
  ...(showWebSVGTestMode.value ? [{ value: 'svg', label: t('admin.accounts.openai.testModeSVG') }] : [])
])
const openAIImageTestModeOptions = computed(() => [
  { value: 'image', label: t('admin.accounts.openai.imageTestProtocolImages') },
  { value: 'image_responses', label: t('admin.accounts.openai.imageTestProtocolResponses') }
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
const geminiImageCapabilities = computed(() => {
  if (props.account?.platform !== 'gemini' && props.account?.platform !== 'antigravity') return undefined
  return availableModels.value.find(model => model.id === selectedModelId.value)?.gemini_image_capabilities
})
const effectiveGeminiTestModel = computed(() => {
  const account = props.account
  if (!account || (account.platform !== 'gemini' && account.platform !== 'antigravity')) return ''
  if (geminiImageCapabilities.value) return geminiImageCapabilities.value.model_id.trim().toLowerCase().replace(/^models\//, '')
  let modelID = selectedModelId.value
  if (account.platform === 'antigravity') {
    modelID = resolveAccountMappedModel(modelID).trim()
    // Native API keys use a case-sensitive prefix; OAuth/Upstream use a case-insensitive one.
    const routeModel = account.type === 'apikey' ? modelID : modelID.toLowerCase()
    if (!routeModel.startsWith('gemini-')) return ''
  } else if (account.type === 'apikey' || account.type === 'service_account') {
    const mapping = account.credentials?.model_mapping
    if (mapping && typeof mapping === 'object' && !Array.isArray(mapping)) {
      const mapped = (mapping as Record<string, unknown>)[modelID]
      if (typeof mapped === 'string') modelID = mapped
    }
  }
  return modelID.trim().toLowerCase().replace(/^models\//, '')
})
const supportsGeminiImageTest = computed(() => !!geminiImageCapabilities.value ||
  /^gemini-(?:2\.5-flash|3-pro|3\.1-flash|3\.1-flash-lite)-image(?:$|-)/.test(effectiveGeminiTestModel.value))
// Only the server's final-model metadata grants explicit parameter capabilities.
const supportsGeminiImageParameters = computed(() => !!geminiImageCapabilities.value?.aspect_ratios.length)
const geminiAspectRatioOptions = computed(() =>
  (geminiImageCapabilities.value?.aspect_ratios || []).map(value => ({ value, label: value })))
const geminiImageSizeOptions = computed(() => [
  { value: '', label: t('admin.accounts.geminiImageResolutionDefault') },
  ...(geminiImageCapabilities.value?.image_sizes || []).map(value => ({ value, label: value === '512' ? '512px' : value }))
])
const geminiImageParametersError = computed(() => supportsGeminiImageParameters.value && (
  !geminiAspectRatioOptions.value.some(option => option.value === geminiAspectRatio.value) ||
  !geminiImageSizeOptions.value.some(option => option.value === geminiImageSize.value))
  ? t('admin.accounts.geminiImageParametersInvalid') : '')

const isGPTImageModelID = (id: string) => /^gpt-image-/.test(id.trim().toLowerCase())
const isOpenAIImageModelID = (id: string) => isGPTImageModelID(id) || /^(?:doubao-seedream-|seedream-)/.test(id.trim().toLowerCase())
const isGeminiCompatibleImageModelID = (id: string) =>
  /^(?:gemini-2\.5-flash-image(?:-preview)?|gemini-3-pro-image(?:-preview)?|gemini-3\.1-flash-image(?:-preview|-vip)?)$/.test(id.trim().toLowerCase())

const resolveAccountMappedModel = (requestedModel: string) => {
  const rawMapping = props.account?.credentials?.model_mapping
  if (!rawMapping || typeof rawMapping !== 'object' || Array.isArray(rawMapping)) {
    return requestedModel
  }

  const mapping = rawMapping as Record<string, unknown>
  const candidates = props.account?.platform === 'antigravity'
    ? [requestedModel.trim(), requestedModel.trim().replace(/^models\//, '')]
    : [requestedModel]
  for (const candidate of candidates) {
    const exact = mapping[candidate]
    if (typeof exact === 'string') return exact

    const wildcard = Object.entries(mapping)
      .filter(([pattern, target]) => pattern.endsWith('*') && typeof target === 'string' && candidate.startsWith(pattern.slice(0, -1)))
      .sort(([left], [right]) => right.length - left.length || left.localeCompare(right))[0]
    if (typeof wildcard?.[1] === 'string') return wildcard[1]
  }
  return requestedModel
}

watch(geminiImageCapabilities, () => {
  if (!geminiAspectRatioOptions.value.some(option => option.value === geminiAspectRatio.value)) geminiAspectRatio.value = '1:1'
  if (!geminiImageSizeOptions.value.some(option => option.value === geminiImageSize.value)) geminiImageSize.value = ''
}, { deep: true, flush: 'sync' })

const supportsExtendedImageQuality = computed(() => props.account?.upstream_protocol !== 'excel' &&
  /^gpt-image-2\.5-(?:flare|sunburst)(?:-2026-09-08)?$/.test(resolveAccountMappedModel(selectedModelId.value).trim().toLowerCase()))
const imageQualityOptions = computed(() => ['auto', 'low', 'medium', 'high', ...(supportsExtendedImageQuality.value ? ['xhigh', 'max'] : [])]
  .map(value => ({ value, label: value })))
watch(supportsExtendedImageQuality, () => {
  if (!imageQualityOptions.value.some(option => option.value === imageQuality.value)) imageQuality.value = 'auto'
}, { flush: 'sync' })

const modelDeclaresImageCapability = (model: ClaudeModel | undefined) => {
  if (!model) return false

  const descriptor = model as ClaudeModel & Record<string, unknown>
  const type = String(descriptor.type || '').trim().toLowerCase()
  if (type === 'image' || type === 'image_generation' || type === 'images') return true

  for (const key of ['capabilities', 'output_modalities', 'modalities']) {
    const value = descriptor[key]
    if (Array.isArray(value) && value.some((item) => String(item).toLowerCase().includes('image'))) {
      return true
    }
    if (value && typeof value === 'object' && !Array.isArray(value)) {
      const capabilities = value as Record<string, unknown>
      if (
        capabilities.image === true || capabilities.images === true || capabilities.image_generation === true ||
        capabilities.images_generations === true || capabilities.images_edits === true
      ) {
        return true
      }
    }
  }
  return false
}
const selectedModelDeclaresImageCapability = computed(() => modelDeclaresImageCapability(
  availableModels.value.find(model => model.id === selectedModelId.value)))
const modelIsImageOnly = (model: ClaudeModel | undefined) => {
  if (!model) return false
  const descriptor = model as ClaudeModel & Record<string, unknown>
  if (['text', 'text_generation'].includes(String(descriptor.type || '').trim().toLowerCase())) return false
  for (const key of ['capabilities', 'output_modalities', 'modalities']) {
    const value = descriptor[key]
    if (Array.isArray(value) && value.some(item => ['text', 'text_generation', 'chat_completions'].includes(String(item).toLowerCase()))) return false
    if (value && typeof value === 'object' && !Array.isArray(value)) {
      const capabilities = value as Record<string, unknown>
      if (capabilities.text === true || capabilities.text_generation === true || capabilities.chat_completions === true) return false
    }
  }
  return modelDeclaresImageCapability(model)
}
const isWebSVGTextModel = (id: string) => {
  const model = availableModels.value.find(model => model.id === id)
  const mapped = resolveAccountMappedModel(id)
  return (id === 'auto' || !!model) && !modelIsImageOnly(model) &&
    !modelIsImageOnly(availableModels.value.find(model => model.id === mapped)) &&
    !isOpenAIImageModelID(id) && !isOpenAIImageModelID(mapped) &&
    !isGeminiCompatibleImageModelID(id) && !isGeminiCompatibleImageModelID(mapped)
}
const isWebSVGOutput = computed(() => isWebBackendImageAccount.value && imageOutputFormat.value === 'svg')
const showWebSVGTestMode = computed(() => isWebBackendImageAccount.value &&
  (isWebSVGOutput.value || isWebSVGTextModel(selectedModelId.value)))
// SVG is an explicit image intent even when the catalog contains only text models.
const openAITestModeSelection = computed({
  get: () => isWebSVGOutput.value ? 'svg' : testMode.value,
  set: (value: string) => {
    if (value === 'svg') {
      if (!showWebSVGTestMode.value) return
      testMode.value = 'default'
      imageOutputFormat.value = 'svg'
    } else if (value === 'default' || (value === 'compact' && props.account?.type === 'oauth')) {
      if (isWebSVGOutput.value) imageOutputFormat.value = 'png'
      testMode.value = value
    }
  }
})

const supportsOpenAIImageTest = computed(() => {
  if (props.account?.platform !== 'openai' || isOpenAISiwcAccount(props.account)) return false
  if (props.account?.type === 'firefly' || isWebSVGOutput.value) return true

  const modelID = selectedModelId.value
  return (
    isOpenAIImageModelID(modelID) ||
    isOpenAIImageModelID(resolveAccountMappedModel(modelID)) ||
    (props.account?.type === 'apikey' && (
      isGeminiCompatibleImageModelID(modelID) ||
      isGeminiCompatibleImageModelID(resolveAccountMappedModel(modelID))
    )) ||
    selectedModelDeclaresImageCapability.value
  )
})

const hasReferenceImages = computed(() => attachments.value.some(attachment => attachment.kind === 'image'))
const hasTextAttachments = computed(() => attachments.value.some(attachment => attachment.kind === 'text'))
const supportsNativeImageFormats = computed(() => {
  const account = props.account
  if (!supportsOpenAIImageTest.value || !account) return false
  const model = resolveAccountMappedModel(selectedModelId.value).trim()
  if (imageAccountRoute.value === 'codex') {
    if (hasTextAttachments.value) return false
    // Text attachments become upstream file references; image data URLs stay native.
    // Match canUseOpenAICodexImages and reuse the existing catalog for direct models.
    const directModel = model.replace(/^(gpt-image-2\.5-(?:flare|sunburst))-2026-09-08$/, '$1')
    return isGPTImageModelID(directModel) && directModel !== 'gpt-image-1' && getModelsByPlatform('openai').includes(directModel)
  }
  if (imageAccountRoute.value !== 'images') return false
  const nativeModel = isGPTImageModelID(model) || (isGPTImageModelID(selectedModelId.value) &&
    !isOpenAIImageModelID(model) && !isGeminiCompatibleImageModelID(model))
  const capabilities = resolveOpenAIEndpointCapabilities(account.credentials?.openai_capabilities)
  return nativeModel && !capabilities.includes('seedream') && capabilities.includes(hasReferenceImages.value ? 'images_edits' : 'images_generations')
})
const supportsWebBackendImageFormats = computed(() => isWebBackendImageAccount.value && supportsOpenAIImageTest.value &&
  !/^(?:doubao-seedream-|seedream-)/i.test(resolveAccountMappedModel(selectedModelId.value).trim()))
const supportsAdvancedImageFormats = computed(() => supportsNativeImageFormats.value || supportsWebBackendImageFormats.value)
const isGIFOutput = computed(() => supportsOpenAIImageTest.value && imageOutputFormat.value === 'gif')
const isSVGOutput = computed(() => supportsOpenAIImageTest.value && imageOutputFormat.value === 'svg')
const isNativeSVGOutput = computed(() => isSVGOutput.value && !isWebBackendImageAccount.value)
const isOAuthNativeImageFormat = computed(() => imageAccountRoute.value === 'codex' && (isGIFOutput.value || isSVGOutput.value))
const imageUploadAccept = computed(() => isOAuthNativeImageFormat.value
  ? accountTestAttachmentAccept.split(',').filter(type => type.startsWith('image/')).join(',')
  : accountTestAttachmentAccept)
const onTestAttachmentChange = (event: Event) => {
  const input = event.target as HTMLInputElement
  if (isOAuthNativeImageFormat.value && status.value !== 'connecting' && !isReadingImage.value &&
    Array.from(input.files || []).some(file => !file.type.startsWith('image/'))) {
    input.value = ''
    errorMessage.value = t('admin.accounts.imageOAuthNativeNoText')
    status.value = 'error'
    return
  }
  return onImageFileChange(event)
}
const supportsImageUpscale = computed(() => !isGIFOutput.value && !isSVGOutput.value)
const imageOutputFormatOptions = computed(() => [
  ...imageUpscaleOutputFormatOptions,
  ...(supportsAdvancedImageFormats.value ? [
    { value: 'gif', label: 'gif', disabled: imageAccountRoute.value === 'codex' && isReadingImage.value },
    { value: 'svg', label: 'svg', disabled: !isWebBackendImageAccount.value && (hasReferenceImages.value || isReadingImage.value) }
  ] : [])
])
const imageFormatError = computed(() => {
  if (!supportsOpenAIImageTest.value) return ''
  if (isOAuthNativeImageFormat.value && hasTextAttachments.value) return t('admin.accounts.imageOAuthNativeNoText')
  if (isNativeSVGOutput.value && (hasReferenceImages.value || isReadingImage.value)) return t('admin.accounts.imageSVGNoReference')
  if ((isGIFOutput.value || isSVGOutput.value) && !supportsAdvancedImageFormats.value) return t('admin.accounts.imageFormatRouteUnavailable')
  if (isWebSVGOutput.value && !isWebSVGTextModel(selectedModelId.value)) return t('admin.accounts.imageSVGTextModelRequired')
  if (isGIFOutput.value && !isImageFrameCountValid.value) return t(isWebBackendImageAccount.value ? 'admin.accounts.imageWebFrameCountInvalid' : 'admin.accounts.imageFrameCountInvalid')
  if (isGIFOutput.value && !isImageFrameDurationValid.value) return t(isWebBackendImageAccount.value ? 'admin.accounts.imageWebFrameDurationInvalid' : 'admin.accounts.imageFrameDurationInvalid')
  if (isNativeSVGOutput.value && imageSVGModel.value.trim() && imageSVGReasoningEffort.value &&
    !imageSVGReasoningEfforts.includes(imageSVGReasoningEffort.value)) return t('admin.accounts.imageSVGReasoningInvalid')
  return ''
})
watch(imageOutputFormat, () => { imageFormatNotice.value = '' }, { flush: 'sync' })
watch(supportsAdvancedImageFormats, enabled => {
  if (isOAuthNativeImageFormat.value && hasTextAttachments.value) return
  if (!enabled && (imageOutputFormat.value === 'gif' || imageOutputFormat.value === 'svg')) {
    imageOutputFormat.value = 'png'
    nativeImageFrameCount.value = 9
    nativeImageFrameDuration.value = 200
    webImageFrameCount.value = ''
    webImageFrameDuration.value = ''
    imageSVGModel.value = ''
    imageSVGReasoningEffort.value = ''
    imageFormatNotice.value = t('admin.accounts.imageFormatRouteChanged')
  }
}, { flush: 'sync' })
watch(imageAccountRoute, (route, previous) => {
  if (route === previous || !previous) return
  if (route === 'backend') {
    imageSVGModel.value = ''
    imageSVGReasoningEffort.value = ''
  }
  if (isGIFOutput.value || isSVGOutput.value) imageFormatNotice.value = t('admin.accounts.imageFormatParametersChanged')
}, { flush: 'sync' })
watch(supportsImageUpscale, enabled => {
  if (!enabled) imageUpscale.value = false
}, { flush: 'sync' })
const showImageComparison = computed(() => supportsOpenAIImageTest.value && supportsImageUpscale.value && imageUpscale.value)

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
  if (isWebSVGOutput.value) {
    const models = availableModels.value.some(model => model.id === 'auto')
      ? availableModels.value
      : [{ id: 'auto', display_name: 'auto' }, ...availableModels.value]
    return models.map(model => ({ ...model, disabled: !isWebSVGTextModel(model.id) }))
  }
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
  if (!canUseAccountInference(props.account)) return false
  if (loadingModels.value && (props.account?.platform === 'gemini' || props.account?.platform === 'antigravity')) return false
  if (geminiImageParametersError.value) return false
  if (supportsOpenAIImageTest.value && (!isImageSizeValid.value ||
    !imageQualityOptions.value.some(option => option.value === imageQuality.value) ||
    !imageOutputFormatOptions.value.some(option => option.value === imageOutputFormat.value) || imageFormatError.value)) return false
  if (supportsOpenAIImageTest.value && imageUpscale.value && supportsImageUpscale.value && (!isImageUpscaleSizeValid.value ||
    !imageUpscaleQualityOptions.some(option => option.value === imageUpscaleQuality.value) ||
    !imageUpscaleModelOptions.value.some(option => option.value === imageUpscaleModel.value) ||
    (imageUpscaleOriginal.value && !isImageUpscaleEncodingValid.value))) return false
  if (status.value === 'connecting' || (supportsImageUpload.value && isReadingImage.value)) return false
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
  [() => props.show, () => props.account?.id, () => siwcAuthorizationStatus(props.account), () => JSON.stringify(props.account?.openai_siwc_eligibility)],
  async ([newVal, accountId], previous) => {
    modelsGeneration++
    modelsRefreshPending = false
    if (accountId !== previous?.[1]) availableModels.value = []
    if (accountId !== previous?.[1] || (newVal && props.account?.platform !== 'antigravity')) selectedModelId.value = ''
    resetState()
    if (newVal && props.account) {
      testMode.value = 'default'
      openAIImageTestMode.value = 'image'
      imageSize.value = 'auto'
      geminiAspectRatio.value = '1:1'
      geminiImageSize.value = ''
      imageUpscale.value = false
      imageUpscaleOriginal.value = false
      imageUpscaleOutputFormat.value = 'webp'
      imageUpscaleOutputCompression.value = 90
      imageUpscaleBackground.value = 'auto'
      imageUpscaleSizeInput.value = 'auto'
      imageUpscaleQuality.value = 'auto'
      imageUpscaleModel.value = 'auto'
      imageUpscaleTextRestore.value = 'off'
      imageQuality.value = 'auto'
      imageOutputFormat.value = 'png'
      nativeImageFrameCount.value = 9
      nativeImageFrameDuration.value = 200
      webImageFrameCount.value = ''
      webImageFrameDuration.value = ''
      imageFormatNotice.value = ''
      imageSVGModel.value = ''
      imageSVGReasoningEffort.value = ''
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

let draftPlatform = props.account?.platform
const updateDraftForSession = () => {
  const platform = props.account?.platform
  const isGeminiPlatform = (value: string | undefined) => value === 'gemini' || value === 'antigravity'
  if (isGeminiPlatform(draftPlatform) && (!platform || isGeminiPlatform(platform))) {
    // Keep completed files while invalidating reads started before this session boundary.
    const retainedAttachments = attachments.value
    clearMediaUploads()
    attachments.value = retainedAttachments
  } else {
    resetDraft()
  }
  if (platform) draftPlatform = platform
}

// Gemini drafts also survive the parent's temporary null account while the modal is closed.
watch([() => props.account?.id, () => props.show, () => props.account?.platform], updateDraftForSession, { flush: 'sync' })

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
  try {
    const models = options.refresh
      ? await adminAPI.accounts.getAvailableModels(account.id, { refresh: true })
      : await adminAPI.accounts.getAvailableModels(account.id)
    if (generation !== modelsGeneration || !props.show || props.account?.id !== account.id) return
    if (status.value === 'connecting') {
      modelsRefreshPending = true
      return
    }
    availableModels.value = account.platform === 'gemini' || account.platform === 'antigravity'
      ? sortTestModels(models)
      : models
    if (!(isWebSVGOutput.value && selectedModelId.value === 'auto') &&
      !availableModels.value.some((model) => model.id === selectedModelId.value)) {
      const sonnet = account.platform === 'gemini' || isOpenAISiwcAccount(account) ? undefined : availableModels.value.find((model) => model.id.includes('sonnet'))
      selectedModelId.value = sonnet?.id || availableModels.value[0]?.id || ''
    }
  } catch (error) {
    if (generation !== modelsGeneration || !props.show || props.account?.id !== account.id) return
    if (status.value === 'connecting') {
      modelsRefreshPending = true
      return
    }
    console.error('Failed to load available models:', error)
    if (isOpenAISiwcAccount(account)) {
      errorMessage.value = t('admin.accounts.syncUpstreamModelsFailed')
      status.value = 'error'
    } else {
      availableModels.value = []
      selectedModelId.value = ''
    }
  } finally {
    if (generation === modelsGeneration) loadingModels.value = false
  }
}

const modelConfiguration = computed(() => JSON.stringify({
  platform: props.account?.platform,
  type: props.account?.type,
  mapping: props.account?.credentials?.model_mapping,
  plan: props.account?.credentials?.plan_type,
  legacyPlan: props.account?.credentials?.chatgpt_plan_type,
  upstreamProtocol: props.account?.upstream_protocol,
  imageCapabilities: props.account?.credentials?.openai_capabilities,
  webBackendEnabled: props.account?.extra?.openai_oauth_web_backend_enabled,
  legacyWebBackendEnabled: props.account?.extra?.openai_oauth_images_backend_enabled,
  subscriptionStatus: props.account?.extra?.subscription_status,
  groups: props.account?.group_ids,
}))

const refreshModelsWhenIdle = () => {
  if (!props.show || !props.account) return
  modelsGeneration++
  modelsRefreshPending = true
  if (status.value !== 'connecting') void loadAvailableModels()
}

watch([() => props.account?.id, modelConfiguration, () => props.account?.platform === 'antigravity' ? googleSettings.catalogRevision : 0],
  ([accountId], [previousId]) => {
    if (accountId === previousId) refreshModelsWhenIdle()
  })
watch(status, (value, previous) => {
  if (previous === 'connecting' && value !== 'connecting' && modelsRefreshPending) refreshModelsWhenIdle()
}, { flush: 'post' })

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
  inlineViews.clear()
  generatedAudios.value = []
  generatedVideos.value = []
  selectedPreviewImage.value = undefined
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
      gemini_aspect_ratio?: string
      gemini_image_size?: string
      image_size?: string
      image_upscale?: boolean
      image_upscale_size?: string
      image_upscale_quality?: string
      image_upscale_model?: string
      image_upscale_text_restore?: 'auto'
      image_upscale_original?: boolean
      image_upscale_output_format?: string
      image_upscale_output_compression?: number
      image_upscale_background?: string
      quality?: string
      output_format?: string
      frame_count?: number
      frame_duration_ms?: number
      svg?: { model: string; reasoning?: { effort: string } }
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
    if (supportsGeminiImageParameters.value) {
      requestBody.gemini_aspect_ratio = geminiAspectRatio.value
      if (geminiImageSize.value) requestBody.gemini_image_size = geminiImageSize.value
    }
    if (supportsOpenAIImageTest.value) {
      requestBody.mode = openAIImageTestMode.value
      requestBody.image_size = imageSize.value.trim()
      requestBody.image_upscale = supportsImageUpscale.value && imageUpscale.value
      if (requestBody.image_upscale) {
        requestBody.image_upscale_size = imageUpscaleSize.value
        requestBody.image_upscale_quality = imageUpscaleQuality.value
        requestBody.image_upscale_model = imageUpscaleModel.value
        if (imageUpscaleTextRestore.value === 'auto') requestBody.image_upscale_text_restore = 'auto'
        requestBody.image_upscale_original = imageUpscaleOriginal.value
        if (imageUpscaleOriginal.value) {
          requestBody.image_upscale_output_format = imageUpscaleOutputFormat.value
          if (imageUpscaleOutputFormat.value !== 'png') {
            requestBody.image_upscale_output_compression = Number(imageUpscaleOutputCompression.value)
          }
          requestBody.image_upscale_background = imageUpscaleBackground.value
        }
      }
      requestBody.quality = imageQuality.value
      requestBody.output_format = imageOutputFormat.value
      if (isGIFOutput.value) {
        if (imageFrameCount.value !== '') requestBody.frame_count = Number(imageFrameCount.value)
        if (imageFrameDuration.value !== '') requestBody.frame_duration_ms = Number(imageFrameDuration.value)
      }
      if (isNativeSVGOutput.value && imageSVGModel.value.trim()) {
        requestBody.svg = { model: imageSVGModel.value.trim() }
        if (imageSVGReasoningEffort.value) requestBody.svg.reasoning = { effort: imageSVGReasoningEffort.value }
      }
    } else if (canUseOpenAICompactTest.value || isOpenAISiwcAccount(props.account)) {
      requestBody.mode = isOpenAISiwcAccount(props.account) ? 'default' : testMode.value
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
          consumeChunk(decoder.decode())
          if (lineParts.length) processSSELine(lineParts.join(''))
          break
        }

        consumeChunk(decoder.decode(value, { stream: true }))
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

    case 'reference_collage':
      if (status.value !== 'error' && typeof event.image_url === 'string' && /^data:image\/[\w.+-]+;base64,/.test(event.image_url)) {
        clearReferenceCollage()
        referenceCollage.value = imagePreviewMetadata(event.image_url, event)
      }
      break

    case 'image':
      if (event.image_url) {
        generatedImages.value.push(imagePreviewMetadata(event.image_url, event))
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
