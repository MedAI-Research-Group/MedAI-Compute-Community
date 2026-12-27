<template>
  <el-dropdown trigger="click" :placement="detailed ? 'top-start' : 'bottom-end'" @command="accountAction">
    <button type="button" class="account" :class="{ detailed, compact }" aria-label="打开个人菜单">
      <span class="avatar" aria-hidden="true">{{ name.slice(0, 1) }}</span>
      <span v-if="detailed && !compact" class="account-name">
        <strong>{{ name }}</strong>
        <small>{{ user.isAdmin ? '管理员' : '成员' }}</small>
      </span>
      <el-icon v-if="detailed && !compact" class="account-arrow"><ArrowDown /></el-icon>
    </button>
    <template #dropdown>
      <el-dropdown-menu>
        <el-dropdown-item v-if="user.isAdmin" command="person">个人信息</el-dropdown-item>
        <el-dropdown-item v-if="user.userInfo.computeRole" command="localPassword">算力登录密码</el-dropdown-item>
        <el-dropdown-item command="logout">退出登录</el-dropdown-item>
      </el-dropdown-menu>
    </template>
  </el-dropdown>
  <LocalPasswordDialog ref="passwordDialog" :key="user.userInfo.uuid" />
</template>

<script setup>
import { computed, ref } from 'vue'
import LocalPasswordDialog from './localPasswordDialog.vue'
import { useRouter } from 'vue-router'
import { useUserStore } from '@/pinia/modules/user'

defineProps({ detailed: Boolean, compact: Boolean })

const passwordDialog = ref()
const user = useUserStore()
const router = useRouter()
const name = computed(() => user.userInfo.nickName || user.userInfo.userName || '成员')

async function accountAction(action) {
  if (action === 'localPassword') {
    await passwordDialog.value.open()
  } else if (action === 'logout') {
    await user.LoginOut()
    await router.replace({ name: 'Login' })
  } else {
    await router.push({ name: 'person' })
  }
}
</script>

<style scoped>
.account {
  display: flex;
  align-items: center;
  gap: 10px;
  border: 0;
  background: none;
  color: var(--medai-text);
  cursor: pointer;
  padding: 0;
  text-align: left;
}

.account.detailed { width: 100%; height: 52px; padding: 8px 4px; border-radius: 7px; }
.account.detailed:hover { background: var(--medai-secondary); }
.avatar {
  display: grid;
  place-items: center;
  flex: none;
  width: 32px;
  height: 32px;
  border: 1px solid var(--medai-border);
  border-radius: 50%;
  background: var(--medai-secondary);
  font-size: 12px;
  font-weight: 600;
}

.account-name { flex: 1; min-width: 0; }
.account-name strong { display: block; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-size: 12px; }
.account-name small { display: block; color: var(--medai-muted); font-size: 11px; }
.account-arrow { flex: none; font-size: 12px; color: var(--medai-muted); }
.account.compact { justify-content: center; }
</style>
