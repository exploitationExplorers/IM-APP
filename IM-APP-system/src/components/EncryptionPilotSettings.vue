<script setup lang="ts">
import { computed, shallowRef, watch } from "vue";
import { ElMessage } from "element-plus";
import { getEncryptionPilot, saveEncryptionPilot } from "@/api/modules/e2eePilot";
import type { EncryptionPilot } from "@/api/modules/e2eePilot";
import { useAuthStore } from "@/stores/auth";

const auth = useAuthStore();
const canRead = computed(() => auth.permissions.includes("e2ee.pilot.read"));
const canWrite = computed(() => auth.permissions.includes("e2ee.pilot.write"));
const current = shallowRef<EncryptionPilot>();
const enabled = shallowRef(false);
const accounts = shallowRef("");
const reason = shallowRef("");
const busy = shallowRef(false);

function apply(data: EncryptionPilot) {
  current.value = data;
  enabled.value = data.enabled;
  accounts.value = data.accounts.map(({ userId, fingerprint }) => [userId, fingerprint].filter(Boolean).join(" ")).join("\n");
  reason.value = "";
}

async function load() {
  if (!canRead.value || busy.value) return;
  busy.value = true;
  try {
    apply((await getEncryptionPilot()).data);
  } catch {
    current.value = undefined;
  } finally {
    busy.value = false;
  }
}

async function save() {
  if (!current.value || !canWrite.value || busy.value || !reason.value.trim()) return;
  const rows = accounts.value.split(/\r?\n/).map(line => line.trim()).filter(Boolean);
  const parsed = rows.map(line => line.split(/\s+/));
  if (parsed.some(row => row.length > 2)) {
    ElMessage.error("每行填写一个账号 ID，可在空格后填写设备指纹");
    return;
  }
  busy.value = true;
  try {
    const { data } = await saveEncryptionPilot({
      enabled: enabled.value,
      accounts: parsed.map(([userId, fingerprint = ""]) => ({ userId, fingerprint })),
      reason: reason.value.trim(),
    });
    apply(data);
    ElMessage.success("加密试点已保存");
  } catch {
    // Request layer shows the server error; keep the unsaved form.
  } finally {
    busy.value = false;
  }
}

watch(canRead, allowed => { if (allowed) void load(); }, { immediate: true });
</script>

<template>
  <section v-if="canRead" class="pilot-settings" v-loading="busy">
    <div class="pilot-header">
      <strong>端到端加密试点</strong>
      <el-button :disabled="busy" @click="load">刷新</el-button>
    </div>
    <el-form v-if="current" label-position="top" :disabled="busy || !canWrite" @submit.prevent="save">
      <el-form-item label="允许名单内的账号试点">
        <el-switch v-model="enabled" />
      </el-form-item>
      <el-form-item label="试点名单（每行：账号 ID，可附首台设备指纹）">
        <el-input v-model="accounts" type="textarea" :rows="4" spellcheck="false" />
      </el-form-item>
      <el-form-item label="操作原因">
        <el-input v-model="reason" maxlength="200" />
      </el-form-item>
      <el-button v-if="canWrite" native-type="submit" type="primary" :disabled="!reason.trim()">保存试点设置</el-button>
    </el-form>
  </section>
</template>

<style scoped>
.pilot-settings { border-top: 1px solid var(--el-border-color); margin-top: 16px; padding-top: 16px; }
.pilot-header { display: flex; align-items: center; justify-content: space-between; gap: 12px; }
</style>
