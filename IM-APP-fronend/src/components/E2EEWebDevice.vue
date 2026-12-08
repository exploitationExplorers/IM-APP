<script setup lang="ts">
import { computed, shallowRef, watch } from 'vue'
import { createWebDevice, loadWebDevice, registerWebDevice } from '@/utils/e2ee-web-device'
import { getToken, request } from '@/utils/request'

const props = defineProps<{ userId?: string }>()
const supported = typeof window !== 'undefined' && window.isSecureContext && !!window.crypto?.subtle && !!window.indexedDB
const enrolled = shallowRef(false)
const deviceReady = shallowRef(false)
const busy = shallowRef(false)
const fingerprint = shallowRef('')
const status = shallowRef('')
const message = shallowRef('')
const shown = computed(() => supported && enrolled.value)

let accountGeneration = 0

async function refresh(id: string, generation: number) {
  const current = () => generation === accountGeneration && props.userId === id && !!getToken()
  const pilot = await request<{ enrolled: boolean; deviceReady: boolean }>({ url: '/e2ee/pilot' })
  if (!current()) return
  enrolled.value = pilot.enrolled
  deviceReady.value = pilot.deviceReady
  if (!pilot.enrolled) return
  const local = await loadWebDevice(id)
  if (current()) fingerprint.value = local?.fingerprint || ''
}

watch(() => props.userId, async (id, _, onCleanup) => {
  const generation = ++accountGeneration
  onCleanup(() => { accountGeneration++ })
  enrolled.value = false
  deviceReady.value = false
  busy.value = false
  fingerprint.value = status.value = message.value = ''
  if (!supported || !id) return
  try {
    await refresh(id, generation)
  } catch {
    // The existing profile screen is also used against builds without the pilot endpoint.
  }
}, { immediate: true })

async function prepare() {
  const id = props.userId
  if (!id || !shown.value || busy.value) return
  const generation = accountGeneration
  const current = () => generation === accountGeneration && props.userId === id && !!getToken()
  busy.value = true
  message.value = ''
  try {
    const device = await createWebDevice(id)
    if (current()) fingerprint.value = device.fingerprint
  } catch {
    if (current()) message.value = '无法在当前浏览器保存设备密钥'
  } finally {
    if (current()) busy.value = false
  }
}

async function register() {
  const id = props.userId
  if (!id || !shown.value || busy.value) return
  const generation = accountGeneration
  busy.value = true
  message.value = ''
  const current = () => generation === accountGeneration && props.userId === id && !!getToken()
  try {
    await refresh(id, generation)
    if (!current() || !enrolled.value) return
    if (!deviceReady.value) {
      message.value = '等待管理员核对设备指纹'
      return
    }
    const device = await loadWebDevice(id)
    if (device && current()) {
      const result = await registerWebDevice(id, device, current)
      if (current()) status.value = result
    }
  } catch (error) {
    if (current()) message.value = error instanceof Error ? error.message : '设备登记失败'
  } finally {
    if (current()) busy.value = false
  }
}
</script>

<template>
  <view v-if="shown" class="device">
    <text>加密试点设备</text>
    <text v-if="fingerprint" class="fingerprint" selectable>{{ fingerprint }}</text>
    <button v-if="!fingerprint" size="mini" :disabled="busy" @click="prepare">生成设备指纹</button>
    <button v-else size="mini" :disabled="busy" @click="register">登记设备</button>
    <text v-if="status === 'active'">设备已授权</text>
    <text v-else-if="status === 'pending'">等待已授权设备确认</text>
    <text v-else-if="status === 'revoked'">设备已撤销</text>
    <text v-if="message">{{ message }}</text>
  </view>
</template>

<style scoped>
.device { display: flex; flex-direction: column; align-items: flex-start; gap: 8px; padding: 12px 0; }
.fingerprint { overflow-wrap: anywhere; }
</style>
