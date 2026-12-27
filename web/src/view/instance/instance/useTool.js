import { ref, onUnmounted } from 'vue'
import service from '@/utils/request'

export function useTool(name) {
  const busy = ref(false)
  const message = ref('')
  let active = true
  onUnmounted(() => { active = false })

  async function connect(op, data, valid) {
    if (busy.value || !valid()) return
    const tab = op === 'open' && window.open('about:blank', '_blank')
    if (op === 'open' && !tab) {
      message.value = '请允许弹出窗口后重试'
      return
    }
    if (tab) {
      tab.opener = null
      tab.document.body.textContent = '正在连接 ' + name + '…'
    }
    busy.value = true
    message.value = '正在处理…'
    try {
      const result = await service({ url: '/instance/' + name.toLowerCase(), method: 'post', quiet: true, data: { ...data, op } })
      if (result.code !== 0 || !active || !valid()) {
        if (tab) tab.close()
        message.value = result.msg || '请重新打开'
      } else if (!tab) {
        message.value = '已停止'
      } else {
        const { origin, ticket } = result.data
        const httpTool = location.protocol === 'http:' && /^http:\/\/[a-f0-9]{48}\.[a-z0-9.-]+$/.test(origin)
        if ((!httpTool && !/^https:\/\/[a-z0-9.-]+$/.test(origin)) || origin === location.origin || !ticket || tab.closed) throw new Error()
        // The console uses same-origin referrers. Send only its origin on
        // this cross-site POST so the tool gateway can verify the issuer.
        const meta = tab.document.createElement('meta')
        meta.name = 'referrer'
        meta.content = 'origin'
        tab.document.head.append(meta)
        const form = tab.document.createElement('form')
        form.method = 'post'
        form.action = origin + '/_enter'
        const input = tab.document.createElement('input')
        input.type = 'hidden'
        input.name = 'ticket'
        input.value = ticket
        form.append(input)
        tab.document.body.append(form)
        form.submit()
        message.value = '服务已就绪'
      }
    } catch {
      if (tab) tab.close()
      message.value = '连接失败，请重试'
    } finally {
      busy.value = false
    }
  }
  return { busy, message, connect }
}
