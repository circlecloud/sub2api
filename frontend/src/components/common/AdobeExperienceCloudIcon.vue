<template>
  <svg
    :class="sizeClass"
    viewBox="18 19 44 40"
    fill="none"
    data-testid="adobe-experience-cloud-icon"
    aria-hidden="true"
  >
    <path
      data-testid="adobe-experience-cloud-glyph"
      d="M60.4177 58.1074H51.6541C50.8905 58.1074 50.1632 57.671 49.8723 56.9438L40.345 34.6892C40.2723 34.471 40.0541 34.3256 39.8359 34.3983C39.6905 34.4347 39.5814 34.5438 39.545 34.6892L33.6177 48.8347C33.5086 49.0892 33.6177 49.3801 33.8723 49.4892C33.945 49.4892 34.0177 49.5256 34.0541 49.5256H40.5632C40.9632 49.5256 41.3268 49.7801 41.4723 50.1438L44.3086 56.5074C44.5632 57.0892 44.3086 57.7801 43.6905 58.0347C43.545 58.1074 43.3996 58.1438 43.2177 58.1438H19.4723C18.8541 58.1438 18.3814 57.6347 18.4177 57.0165C18.4177 56.871 18.4177 56.7256 18.4905 56.6165L33.5814 20.6529C33.9086 19.8892 34.6723 19.3801 35.5086 19.3801H44.2359C45.0723 19.3801 45.8359 19.8892 46.1632 20.6529L61.3632 56.5801C61.5814 57.1256 61.3632 57.7801 60.7814 57.9983C60.6723 58.0347 60.5268 58.071 60.3814 58.071L60.4177 58.1074Z"
      fill="currentColor"
    />
  </svg>
</template>

<script setup lang="ts">
import { computed } from 'vue'

interface Props {
  size?: 'xs' | 'sm' | 'md' | 'lg'
}

const props = withDefaults(defineProps<Props>(), {
  size: 'sm'
})

const sizeClass = computed(() => {
  const sizes = {
    xs: 'w-3 h-3',
    sm: 'w-3.5 h-3.5',
    md: 'w-4 h-4',
    lg: 'w-5 h-5'
  }
  return `${sizes[props.size]} flex-shrink-0`
})
</script>
