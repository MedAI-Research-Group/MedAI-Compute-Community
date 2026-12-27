<template>
  <div class="w-full">
    <el-input
      v-model="password"
      v-bind="$attrs"
      type="password"
      show-password
      autocomplete="new-password"
      placeholder="留空时自动生成"
    >
      <template #append>
        <el-button :disabled="$attrs.disabled" @click="generate">随机生成</el-button>
      </template>
    </el-input>
    <p class="mt-2 text-xs leading-normal" :class="valid ? 'text-gray-500' : 'text-red-600'">
      {{ passwordHint }}
    </p>
  </div>
</template>

<script>
const letters = 'ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz'
const digits = '0123456789'
const alphabet = letters + digits
export const passwordHint = '8–64 位可打印非空白字符，至少包含一个字母和一个数字或符号。'

export function isValidSshPassword(password) {
  if (password === '') return true
  const length = [...password].length
  return length >= 8 && length <= 64 &&
    /^[\p{L}\p{M}\p{N}\p{P}\p{S}]+$/u.test(password) &&
    /\p{L}/u.test(password) && /[\p{Nd}\p{P}\p{S}]/u.test(password)
}
</script>

<script setup>
import { computed } from 'vue'

defineOptions({ inheritAttrs: false })
const password = defineModel({ type: String, required: true })
const valid = computed(() => isValidSshPassword(password.value))

function generate() {
  let result
  do {
    result = ''
    while (result.length < 16) {
      const random = crypto.getRandomValues(new Uint8Array(16))
      for (const byte of random) {
        if (byte >= 248) continue
        result += alphabet[byte % alphabet.length]
        if (result.length === 16) break
      }
    }
  } while (!/[a-z]/i.test(result) || !/[0-9]/.test(result))
  password.value = result
}
</script>
