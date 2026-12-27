import { useMediaQuery } from '@vueuse/core'
import { defineStore } from 'pinia'

export const useAppStore = defineStore('app', () => ({
  drawerSize: 'min(760px, 100vw)',
  compactTable: useMediaQuery('(max-width: 760px)'),
  operateMinWith: 240
}))

