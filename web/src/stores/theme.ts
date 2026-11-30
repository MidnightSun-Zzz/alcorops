import { defineStore } from 'pinia'
import { computed, ref, watch } from 'vue'

export type Theme = 'dark' | 'light'

// Keep in sync with the pre-mount script in index.html.
const STORAGE_KEY = 'alcorops_theme'

function readStoredTheme(): Theme {
  try {
    return localStorage.getItem(STORAGE_KEY) === 'light' ? 'light' : 'dark'
  } catch {
    return 'dark'
  }
}

function applyTheme(theme: Theme) {
  const root = document.documentElement
  root.dataset.theme = theme
  root.classList.toggle('dark', theme === 'dark')
  document.querySelector('meta[name="color-scheme"]')?.setAttribute('content', theme)
}

export interface ChartColors {
  tooltipBg: string
  tooltipBorder: string
  tooltipText: string
  legend: string
  axisLine: string
  axisLabel: string
  splitLine: string
}

const darkChart: ChartColors = {
  tooltipBg: '#121216',
  tooltipBorder: '#26262E',
  tooltipText: '#FAFAFA',
  legend: '#C7C7D1',
  axisLine: '#26262E',
  axisLabel: '#8E8E9C',
  splitLine: '#1D1D24',
}

const lightChart: ChartColors = {
  tooltipBg: '#FFFFFF',
  tooltipBorder: '#E0DAEA',
  tooltipText: '#20182F',
  legend: '#463D56',
  axisLine: '#C9C0D8',
  axisLabel: '#6E667F',
  splitLine: '#EAE6F1',
}

export const useThemeStore = defineStore('theme', () => {
  const theme = ref<Theme>(readStoredTheme())
  const isLight = computed(() => theme.value === 'light')
  const chart = computed<ChartColors>(() => (isLight.value ? lightChart : darkChart))

  watch(
    theme,
    (value) => {
      applyTheme(value)
      try {
        localStorage.setItem(STORAGE_KEY, value)
      } catch {
        // Storage can be unavailable in private mode; the theme still applies for this session.
      }
    },
    { immediate: true },
  )

  function toggle() {
    theme.value = isLight.value ? 'dark' : 'light'
  }

  return { theme, isLight, chart, toggle }
})
