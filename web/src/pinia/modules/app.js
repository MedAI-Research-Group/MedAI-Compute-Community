import { defineStore } from 'pinia'

export const useAppStore = defineStore('app', () => ({
  drawerSize: 'min(760px, 100vw)',
  operateMinWith: 240
}))

