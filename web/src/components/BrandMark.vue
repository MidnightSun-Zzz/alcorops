<script setup lang="ts">
import { computed } from 'vue'
import { useThemeStore } from '@/stores/theme'

withDefaults(defineProps<{ size?: number }>(), { size: 32 })

const theme = useThemeStore()

// Dark uses the plum tile; light follows the light wordmark (plum glyph, purple accent).
const palette = computed(() =>
  theme.isLight
    ? { tile: '#F3ECFC', stroke: '#20182F', strokeOpacity: 0.1, glyph: '#20182F', accent: '#7042B3' }
    : { tile: '#20182F', stroke: '#FFFFFF', strokeOpacity: 0.12, glyph: '#F7F1FF', accent: '#C6A9FF' },
)
</script>

<template>
  <svg
    :width="size"
    :height="size"
    viewBox="0 0 64 64"
    role="img"
    aria-label="AlcorOps"
    class="shrink-0"
  >
    <rect width="64" height="64" rx="16" :fill="palette.tile" />
    <rect x="0.75" y="0.75" width="62.5" height="62.5" rx="15.25" fill="none" :stroke="palette.stroke" :stroke-opacity="palette.strokeOpacity" stroke-width="1.5" />
    <path
      :fill="palette.glyph"
      d="M12 26.5H23.8L34.4 15.7Q36.1 14 38.4 14H51.5Q54 14 54 16.5V20.5Q54 23 51.5 23H39.6L30.7 32L39.6 41H51.5Q54 41 54 43.5V47.5Q54 50 51.5 50H38.4Q36.1 50 34.4 48.3L23.8 37.5H12.5Q10 37.5 10 35V28.5Q10 26.5 12 26.5Z"
    />
    <rect x="44" y="27.5" width="10" height="9" rx="2.5" :fill="palette.accent" />
  </svg>
</template>
