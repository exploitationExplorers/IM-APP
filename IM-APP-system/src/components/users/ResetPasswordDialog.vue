<script setup lang="ts">
import { reactive, ref } from "vue";
import { ElMessage } from "element-plus";
import { resetAdminUserPassword } from "@/api/modules/adminUsers";

const props = defineProps<{ target: { id: string; label: string } }>();
const emit = defineEmits<{ close: [] }>();
const visible = ref(true);
const submitting = ref(false);
const incomplete = ref(false);
const form = reactive({ password: "", confirmation: "", reason: "" });

function close() {
  if (!submitting.value) visible.value = false;
}

async function submit() {
  if (submitting.value || incomplete.value) return;
  if (!/^[!-~]{8,32}$/.test(form.password) || /\s/.test(form.password)) {
    ElMessage.warning("新密码需为 8 至 32 位字母、数字或英文符号，不含空格");
    return;
  }
  if (form.password !== form.confirmation) {
    ElMessage.warning("两次输入的密码不一致");
    return;
  }
  const reason = form.reason.trim();
  if (!reason || reason.includes(form.password)) {
    ElMessage.warning("请填写操作原因，勿在原因中填写密码");
    return;
  }
  submitting.value = true;
  try {
    const { data } = await resetAdminUserPassword({ userId: props.target.id, newPassword: form.password, reason });
    if (data.imLoggedOut) {
      ElMessage.success("密码已重置，旧会话已失效");
      visible.value = false;
    } else {
      incomplete.value = true;
    }
  } catch {
    // API errors are shown by the shared HTTP client.
  } finally {
    form.password = "";
    form.confirmation = "";
    submitting.value = false;
  }
}
</script>

<template>
  <el-dialog
    v-model="visible"
    title="重置登录密码"
    width="min(520px, calc(100vw - 32px))"
    append-to-body
    :show-close="!submitting"
    :close-on-press-escape="!submitting"
    :close-on-click-modal="false"
    @closed="emit('close')"
  >
    <p class="reset-target">目标账号：{{ target.label }}</p>
    <el-alert
      v-if="incomplete"
      title="密码已重置，旧的业务登录已失效"
      description="聊天服务未确认所有设备下线。请对该账号执行强制下线；若仍在发广告，先禁止发送消息。"
      type="warning"
      :closable="false"
      show-icon
    />
    <el-form v-else label-position="top" :disabled="submitting" @submit.prevent="submit">
      <el-alert title="重置后，用户已登录的设备需要重新登录。" type="warning" :closable="false" show-icon />
      <el-form-item label="新密码" required>
        <el-input v-model="form.password" type="password" show-password autocomplete="new-password" maxlength="32" placeholder="8 至 32 位，不含空格" />
      </el-form-item>
      <el-form-item label="确认新密码" required>
        <el-input v-model="form.confirmation" type="password" show-password autocomplete="new-password" maxlength="32" />
      </el-form-item>
      <el-form-item label="操作原因" required>
        <el-input v-model="form.reason" type="textarea" maxlength="200" show-word-limit :rows="3" placeholder="例如：密码泄露，账号被用于发送广告" />
      </el-form-item>
    </el-form>
    <template #footer>
      <el-button :disabled="submitting" @click="close">{{ incomplete ? "关闭" : "取消" }}</el-button>
      <el-button v-if="!incomplete" type="danger" :loading="submitting" @click="submit">确认重置</el-button>
    </template>
  </el-dialog>
</template>

<style scoped>
.reset-target { margin: 0 0 12px; overflow-wrap: anywhere; }
.el-form > .el-alert { margin-bottom: 14px; }
</style>
