<template>
  <el-tabs class="page-tabs" v-model="active">
    <el-tab-pane label="用户管理" name="users" lazy><Users /></el-tab-pane>
    <el-tab-pane label="角色与权限" name="roles" lazy><Roles /></el-tab-pane>
  </el-tabs>
</template>

<script setup>
import { ref } from 'vue'
import Users from './user/user.vue'
import Roles from './authority/authority.vue'

const active = ref('users')
</script>

