import { fileURLToPath, URL } from 'node:url'
import { defineConfig } from 'vite'
import vue from '@vitejs/plugin-vue'
import UnoCSS from '@unocss/vite'
import Components from 'unplugin-vue-components/vite'
import { ElementPlusResolver } from 'unplugin-vue-components/resolvers'
import * as icons from '@element-plus/icons-vue'

export default defineConfig({
  plugins: [
    vue(),
    Components({
      dirs: [],
      dts: false,
      resolvers: [
        ElementPlusResolver(),
        (name) => Object.hasOwn(icons, name) ? { name, from: '@element-plus/icons-vue' } : undefined
      ]
    }),
    UnoCSS()
  ],
  publicDir: false,
  resolve: { alias: { '@': fileURLToPath(new URL('./src', import.meta.url)) } },
  server: {
    proxy: {
      '/api': {
        target: 'http://127.0.0.1:18880',
        ws: true,
        rewrite: (path) => path.replace(/^\/api/, '')
      }
    }
  }
})

