import { defineStore } from 'pinia'
import { useDark, useStorage } from '@vueuse/core'

export const useAppearanceStore = defineStore('appearance', () => {
  const dark = useDark({ storageKey: 'medai-tianqi-theme', initialValue: 'light' })
  const sidebarCollapsed = useStorage('medai-tianqi-sidebar-collapsed', false)
  return { dark, sidebarCollapsed }
})
