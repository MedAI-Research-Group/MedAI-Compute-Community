import { defineStore } from 'pinia'
import { useDark } from '@vueuse/core'

export const useAppearanceStore = defineStore('appearance', () => {
  const dark = useDark({ storageKey: 'medai-tianqi-theme', initialValue: 'light' })
  return { dark }
})
