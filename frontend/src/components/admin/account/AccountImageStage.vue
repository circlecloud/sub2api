<template>
  <div class="relative">
    <div
      class="touch-none select-none overflow-hidden"
      :class="[square ? 'aspect-square w-full' : '', drag ? 'cursor-grabbing' : 'cursor-grab']"
      data-testid="inline-image-stage"
      role="button"
      tabindex="0"
      :aria-label="alt"
      @wheel.prevent.stop="onWheel"
      @pointerdown="onPointerDown"
      @pointermove="onPointerMove"
      @pointerup="stopDrag"
      @pointercancel="stopDrag"
      @lostpointercapture="stopDrag"
      @click.stop="onClick"
      @keydown.enter.prevent.stop="emit('open')"
      @keydown.space.prevent.stop="emit('open')"
      @keydown.home.prevent.stop="reset"
    >
      <img :src="src" :alt="alt" draggable="false"
        class="pointer-events-none w-full select-none object-contain"
        :class="square ? 'h-full' : 'max-h-[360px]'"
        :style="{ transform }" @load="emit('load', $event)" @error="emit('error', $event)" />
    </div>
    <button v-if="scale !== 1 || x !== 0 || y !== 0" type="button"
      class="absolute right-2 top-2 rounded bg-black/60 px-2 py-1 text-xs text-white"
      data-testid="inline-image-reset" @click.stop="reset">
      {{ t('admin.accounts.imageZoomReset') }} · {{ Math.round(scale * 100) }}%
    </button>
  </div>
</template>

<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import { useImageViewport, type ImageViewport } from '@/composables/useImageViewport'

const props = defineProps<{ src: string; alt: string; square?: boolean; view?: ImageViewport }>()
const emit = defineEmits<{ open: []; load: [event: Event]; error: [event: Event] }>()
const { t } = useI18n()
const { transform, scale, x, y, drag, reset, onWheel, onPointerDown, onPointerMove, stopDrag, canOpen } = useImageViewport(props.view)
function onClick() {
  if (canOpen()) emit('open')
}
</script>
