<script setup lang="ts">
import { computed } from 'vue'
import { Moon, Sun } from 'lucide-vue-next'
import { useThemeStore } from '@/stores/theme'

const theme = useThemeStore()
const label = computed(() => (theme.isLight ? '切换到深色主题' : '切换到浅色主题'))
</script>

<template>
  <button
    type="button"
    class="grid h-8 w-8 place-items-center rounded-lg border border-[var(--border)] bg-transparent text-[var(--fg-2)] transition-colors hover:border-[var(--border-strong)] hover:bg-[var(--surface-2)] hover:text-[var(--fg)]"
    :title="label"
    :aria-label="label"
    @click="theme.toggle()"
  >
    <Moon v-if="theme.isLight" :size="15" />
    <Sun v-else :size="15" />
  </button>
</template>
