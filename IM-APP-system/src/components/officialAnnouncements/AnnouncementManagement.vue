<script setup lang="ts">
import { computed, shallowRef, watch } from "vue";
import { ElMessage, ElMessageBox } from "element-plus";
import { useAuthStore } from "@/stores/auth";
import { listOfficialAnnouncements, publishOfficialAnnouncement, setOfficialAnnouncementsPinned, withdrawOfficialAnnouncement } from "@/api/modules/officialAnnouncements";
import type { AnnouncementDraft, OfficialAnnouncement } from "@/api/modules/officialAnnouncements";
import AnnouncementForm from "./AnnouncementForm.vue";
import AnnouncementTable from "./AnnouncementTable.vue";

const auth = useAuthStore();
const canRead = computed(() => auth.permissions.includes("official-announcements.read"));
const canWrite = computed(() => auth.permissions.includes("official-announcements.write"));
const items = shallowRef<OfficialAnnouncement[]>([]);
const next = shallowRef(0);
const loading = shallowRef(false);
const editing = shallowRef(false);
const saving = shallowRef(false);
const pinned = shallowRef<boolean>();
const pinSaving = shallowRef(false);
let pending: { payload: string; key: string } | undefined;

async function load(before = 0) {
  if (loading.value || pinSaving.value || !canRead.value) return;
  loading.value = true;
  try {
    const { data } = await listOfficialAnnouncements(before);
    items.value = before ? [...items.value, ...data.items] : data.items;
    next.value = data.nextBeforeId;
    pinned.value = data.pinned;
  } catch { /* 请求层展示错误。 */ }
  finally { loading.value = false; }
}

async function changePinned(value: boolean) {
  if (!canWrite.value || loading.value || pinSaving.value || pinned.value === undefined) return;
  pinSaving.value = true;
  try {
    const { data } = await setOfficialAnnouncementsPinned(value);
    pinned.value = data.pinned;
    ElMessage.success(data.pinned ? "官方公告已置顶" : "官方公告已取消置顶");
  } catch { /* 请求层展示错误。 */ }
  finally { pinSaving.value = false; }
}

function openForm() {
  pending = undefined;
  editing.value = true;
}

async function publish(draft: AnnouncementDraft) {
  if (saving.value) return;
  const payload = JSON.stringify(draft);
  if (pending?.payload !== payload) {
    const bytes = crypto.getRandomValues(new Uint8Array(16));
    bytes[6] = (bytes[6] & 15) | 64;
    bytes[8] = (bytes[8] & 63) | 128;
    const hex = Array.from(bytes, value => value.toString(16).padStart(2, "0")).join("");
    pending = { payload, key: `${hex.slice(0,8)}-${hex.slice(8,12)}-${hex.slice(12,16)}-${hex.slice(16,20)}-${hex.slice(20)}` };
  }
  saving.value = true;
  try {
    await publishOfficialAnnouncement(draft, pending.key);
    editing.value = false;
    ElMessage.success("公告已发布");
    await load();
  } catch { /* 保留输入和重试标识。 */ }
  finally { saving.value = false; }
}

async function withdraw(item: OfficialAnnouncement) {
  if (saving.value) return;
  saving.value = true;
  try {
    const { value } = await ElMessageBox.prompt(`撤回后，用户端将隐藏「${item.title}」。`, "撤回公告", {
      confirmButtonText: "撤回", cancelButtonText: "取消", inputPlaceholder: "填写撤回原因",
      inputValidator: value => !!value?.trim() && value.trim().length <= 200 || "请输入 1–200 字的原因",
    });
    await withdrawOfficialAnnouncement(item.id, value.trim());
    ElMessage.success("公告已撤回");
    await load();
  } catch { /* 取消或请求层已展示错误。 */ }
  finally { saving.value = false; }
}

watch(canRead, granted => { if (granted) void load(); }, { immediate: true });
</script>

<template>
  <el-card v-if="canRead">
    <template #header>
      <div class="heading"><strong>官方公告</strong><el-button v-if="canWrite" type="primary" :disabled="saving || loading || pinSaving" @click="openForm">新建公告</el-button></div>
    </template>
    <div class="pin-setting">
      <span id="announcement-pin-label">在聊天列表置顶</span>
      <el-switch :model-value="pinned ?? false" :disabled="!canWrite || loading || saving || pinned === undefined"
        :loading="pinSaving" aria-labelledby="announcement-pin-label" @change="changePinned($event === true)" />
    </div>
    <div v-loading="loading"><AnnouncementTable :items="items" :can-write="canWrite && !saving && !loading && !pinSaving" @withdraw="withdraw" /></div>
    <el-button v-if="next" class="more" :loading="loading" :disabled="saving || pinSaving" @click="load(next)">加载更多</el-button>
    <el-dialog v-model="editing" title="新建官方公告" width="min(580px, 94vw)" destroy-on-close :close-on-click-modal="false" :close-on-press-escape="!saving" :show-close="!saving">
      <AnnouncementForm :saving="saving" @publish="publish" @cancel="editing = false" />
    </el-dialog>
  </el-card>
  <el-alert v-else title="当前角色无权查看官方公告" type="warning" :closable="false" />
</template>

<style scoped>
.heading { display: flex; justify-content: space-between; align-items: center; gap: 16px; }
.pin-setting { display: flex; align-items: center; gap: 12px; margin-bottom: 16px; }
.more { margin-top: 16px; }
</style>
