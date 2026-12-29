<template>
  <main class="auth-layout">
    <section class="auth-form medai-card">
      <div class="brand"><MedaiMark /> MedAI 课题组</div>
      <slot />
    </section>
  </main>
</template>

<script setup>
import MedaiMark from './MedaiMark.vue'
</script>

<style scoped>
.auth-layout { min-height: 100dvh; background: var(--medai-sidebar); display: grid; place-items: center; padding: 24px 16px; }
.auth-form {
  width: min(100%, 438px);
  padding: clamp(22px, 5vw, 42px);
}
.brand { display:flex; align-items:center; gap: 9px; padding: 5px 15px 5px 6px; font-weight: 650; margin-bottom: 26px; }
.auth-form :deep(.el-input__wrapper) { min-height: 44px; border-radius: 8px; }
.auth-form :deep(.submit) { min-height: 44px; }
</style>
