<script setup lang="ts">
import { computed, reactive } from "vue";
import { ElMessageBox } from "element-plus";
import type { AnnouncementDraft } from "@/api/modules/officialAnnouncements";

defineProps<{ saving: boolean }>();
const emit = defineEmits<{ publish: [draft: AnnouncementDraft]; cancel: [] }>();
const draft = reactive<AnnouncementDraft>({ title: "", body: "", reason: "" });
const ready = computed(() => draft.title.trim() && draft.body.trim() && draft.reason.trim());

async function confirm() {
  if (!ready.value) return;
  const input = { title: draft.title.trim(), body: draft.body.trim(), reason: draft.reason.trim() };
  try {
    await ElMessageBox.confirm("发布后，所有用户都能在聊天列表中看到这条公告。", "确认发布", {
      confirmButtonText: "发布给全体用户", cancelButtonText: "返回编辑", type: "warning",
    });
  } catch { return; }
  emit("publish", input);
}
</script>

<template>
  <el-form label-position="top" @submit.prevent="confirm">
    <el-form-item label="公告标题" required><el-input v-model="draft.title" maxlength="80" show-word-limit :disabled="saving" /></el-form-item>
    <el-form-item label="公告正文" required><el-input v-model="draft.body" type="textarea" :rows="7" maxlength="4000" show-word-limit :disabled="saving" /></el-form-item>
    <el-form-item label="发布原因（仅后台审计可见）" required><el-input v-model="draft.reason" maxlength="200" :disabled="saving" /></el-form-item>
    <el-button :disabled="saving" @click="emit('cancel')">取消</el-button>
    <el-button type="primary" native-type="submit" :disabled="!ready" :loading="saving">发布</el-button>
  </el-form>
</template>
