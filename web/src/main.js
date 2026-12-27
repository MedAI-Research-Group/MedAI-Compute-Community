import 'element-plus/es/components/base/style/css'
import 'element-plus/es/components/message/style/css'
import 'element-plus/es/components/message-box/style/css'
import 'element-plus/theme-chalk/dark/css-vars.css'
import 'uno.css'
import './style/medai.css'
import { createApp } from 'vue'
import router from '@/router'
import { store } from '@/pinia'
import App from './App.vue'

createApp(App).use(store).use(router).mount('#app')

