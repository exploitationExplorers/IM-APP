<script setup lang="ts">
import type { OfficialAnnouncement } from "@/api/modules/officialAnnouncements";

defineProps<{ items: OfficialAnnouncement[]; canWrite: boolean }>();
const emit = defineEmits<{ withdraw: [item: OfficialAnnouncement] }>();
const date = new Intl.DateTimeFormat("zh-CN", { dateStyle: "medium", timeStyle: "short" });
</script>

<template>
  <el-table :data="items" row-key="id" empty-text="暂无公告">
    <el-table-column type="expand">
      <template #default="{ row }"><div class="announcement-body">{{ row.body }}</div></template>
    </el-table-column>
    <el-table-column prop="title" label="标题" min-width="160" show-overflow-tooltip />
    <el-table-column label="发布时间" min-width="155">
      <template #default="{ row }">{{ date.format(new Date(row.publishedAt)) }}</template>
    </el-table-column>
    <el-table-column label="状态" width="100">
      <template #default="{ row }"><el-tag :type="row.withdrawnAt ? 'info' : 'success'">{{ row.withdrawnAt ? '已撤回' : '已发布' }}</el-tag></template>
    </el-table-column>
    <el-table-column v-if="canWrite" label="操作" width="100">
      <template #default="{ row }"><el-button v-if="!row.withdrawnAt" link type="danger" @click="emit('withdraw', row)">撤回</el-button></template>
    </el-table-column>
  </el-table>
</template>

<style scoped>
.announcement-body { padding: 12px 24px; white-space: pre-wrap; overflow-wrap: anywhere; }
</style>
