<template>
  <div class="auth-layout">
    <aside class="auth-brand" aria-label="MedAI 课题组">
      <div class="brand">
        <img :src="logo" alt="" class="medai-logo" />
        <strong>MedAI 课题组</strong>
      </div>
      <p>算力工作空间</p>
    </aside>
    <main class="auth-form">
      <div class="auth-form-content">
        <div class="brand mobile-brand">
          <img :src="logo" alt="" class="medai-logo" />
          <strong>MedAI 算力平台</strong>
        </div>
        <slot />
      </div>
    </main>
  </div>
</template>

<script setup>
import logo from '@/assets/medai-logo.png'
</script>

<style scoped>
.auth-layout {
  display: grid;
  grid-template-columns: 1fr 1fr;
  min-height: 100dvh;
}

.auth-brand {
  background: #101827;
  color: #fff;
  display: flex;
  flex-direction: column;
  overflow: hidden;
  padding: 40px;
  position: relative;
}

.auth-brand::after {
  content: '';
  position: absolute;
  inset: auto -150px -200px auto;
  width: 600px;
  height: 600px;
  border: 1px solid #ffffff0b;
  border-radius: 50%;
  box-shadow: 0 0 0 90px #ffffff03, 0 0 0 180px #ffffff02;
  pointer-events: none;
}

.auth-brand p {
  position: relative;
  z-index: 1;
  margin: auto 0;
  font-size: 26px;
  letter-spacing: -.03em;
}

.brand {
  display: flex;
  align-items: center;
  gap: 10px;
}

.auth-form {
  display: grid;
  place-items: center;
  padding: 40px 24px;
}

.auth-form-content { width: min(100%, 350px); }
.mobile-brand { display: none; }

@media (max-width: 800px) {
  .auth-layout { grid-template-columns: 1fr; }
  .auth-brand { display: none; }
  .mobile-brand { display: flex; margin-bottom: 28px; }
}
</style>
