import { request } from '@/utils/request'

export interface WebDevice {
  id: string
  publicKey: string
  fingerprint: string
  privateKey: CryptoKey
}

function base64(buffer: ArrayBuffer | Uint8Array) {
  const bytes = buffer instanceof Uint8Array ? buffer : new Uint8Array(buffer)
  return btoa(String.fromCharCode(...bytes))
}

async function withDeviceStore<T>(
  storeName: 'devices' | 'vault',
  mode: IDBTransactionMode,
  operation: (store: IDBObjectStore) => IDBRequest<T>,
): Promise<T> {
  const db = await new Promise<IDBDatabase>((resolve, reject) => {
    const open = indexedDB.open('im-e2ee-web-devices', 2)
    open.onupgradeneeded = () => {
      if (!open.result.objectStoreNames.contains('devices')) open.result.createObjectStore('devices')
      if (!open.result.objectStoreNames.contains('vault')) open.result.createObjectStore('vault')
    }
    open.onsuccess = () => resolve(open.result)
    open.onerror = () => reject(open.error)
  })
  try {
    return await new Promise<T>((resolve, reject) => {
      const tx = db.transaction(storeName, mode)
      const op = operation(tx.objectStore(storeName))
      tx.oncomplete = () => resolve(op.result)
      tx.onabort = () => reject(op.error || tx.error)
    })
  } finally {
    db.close()
  }
}

export async function loadWebDevice(userId: string): Promise<WebDevice | undefined> {
  return withDeviceStore('devices', 'readonly', store => store.get(userId))
}

export async function createWebDevice(userId: string): Promise<WebDevice> {
  const saved = await loadWebDevice(userId)
  if (saved) return saved
  const keys = await crypto.subtle.generateKey({ name: 'ECDSA', namedCurve: 'P-256' }, false, ['sign', 'verify'])
  const raw = await crypto.subtle.exportKey('raw', keys.publicKey)
  const hash = await crypto.subtle.digest('SHA-256', raw)
  const device = {
    id: crypto.randomUUID(),
    publicKey: base64(raw),
    privateKey: keys.privateKey,
    fingerprint: Array.from(new Uint8Array(hash), byte => byte.toString(16).padStart(2, '0')).join(''),
  }
  try {
    await withDeviceStore('devices', 'readwrite', store => store.add(device, userId))
    return device
  } catch (error) {
    const winner = await loadWebDevice(userId)
    if (!winner) throw error
    return winner
  }
}

export async function signWebDevicePayload(device: WebDevice, payload: Uint8Array): Promise<string> {
  const signature = await crypto.subtle.sign({ name: 'ECDSA', hash: 'SHA-256' }, device.privateKey, payload)
  return base64(signature)
}

type EncryptedState = { iv: string; ciphertext: string }
type VaultKeyRecord = { key: CryptoKey }
const vaultKeys = new Map<string, Promise<CryptoKey>>()

async function vaultKey(userId: string): Promise<CryptoKey> {
  const existing = vaultKeys.get(userId)
  if (existing) return existing
  const pending = (async () => {
    const saved = await withDeviceStore('vault', 'readonly', store => store.get(`key:${userId}`)) as VaultKeyRecord | undefined
    if (saved?.key) return saved.key
    const generated = await crypto.subtle.generateKey({ name: 'AES-GCM', length: 256 }, false, ['encrypt', 'decrypt'])
    try {
      await withDeviceStore('vault', 'readwrite', store => store.add({ key: generated }, `key:${userId}`))
      return generated
    } catch {
      const winner = await withDeviceStore('vault', 'readonly', store => store.get(`key:${userId}`)) as VaultKeyRecord | undefined
      if (!winner?.key) throw new Error('无法创建本地加密存储密钥')
      return winner.key
    }
  })()
  vaultKeys.set(userId, pending)
  try {
    return await pending
  } catch (error) {
    vaultKeys.delete(userId)
    throw error
  }
}

export async function loadWebE2EEState<T>(userId: string, name: string): Promise<T | undefined> {
  const record = await withDeviceStore('vault', 'readonly', store => store.get(`state:${userId}:${name}`)) as EncryptedState | undefined
  if (!record) return undefined
  const key = await vaultKey(userId)
  const clear = await crypto.subtle.decrypt(
    { name: 'AES-GCM', iv: Uint8Array.from(atob(record.iv), char => char.charCodeAt(0)) },
    key,
    Uint8Array.from(atob(record.ciphertext), char => char.charCodeAt(0)),
  )
  return JSON.parse(new TextDecoder().decode(clear)) as T
}

export async function saveWebE2EEState(userId: string, name: string, value: unknown): Promise<void> {
  const key = await vaultKey(userId)
  const iv = crypto.getRandomValues(new Uint8Array(12))
  const clear = new TextEncoder().encode(JSON.stringify(value))
  const ciphertext = await crypto.subtle.encrypt({ name: 'AES-GCM', iv }, key, clear)
  await withDeviceStore('vault', 'readwrite', store => store.put({ iv: base64(iv), ciphertext: base64(ciphertext) }, `state:${userId}:${name}`))
}

export async function registerWebDevice(userId: string, device: WebDevice, currentAccount: () => boolean) {
  const assertCurrent = () => {
    if (!currentAccount()) throw new Error('登录状态已变更，请重试')
  }
  assertCurrent()
  const { devices } = await request<{ devices: Array<{ deviceId: string; publicKey: string; status: string }> }>({
    url: '/e2ee/devices',
  })
  assertCurrent()
  const existing = devices.find(item => item.deviceId === device.id)
  if (existing) {
    if (existing.publicKey !== device.publicKey) throw new Error('设备公钥不匹配')
    return existing.status
  }
  const challenge = await request<{ signingPayload: string; challengeToken: string; challengeId: string }>({
    url: '/e2ee/devices/challenges', method: 'POST',
    data: { action: 'register', deviceId: device.id, publicKey: device.publicKey },
  })
  assertCurrent()
  const payload = Uint8Array.from(atob(challenge.signingPayload), char => char.charCodeAt(0))
  const intent = JSON.parse(new TextDecoder().decode(payload))
  if (intent.domain !== 'im-app:e2ee:device-intent:v1' || intent.userId !== userId || intent.action !== 'register' ||
      intent.deviceId !== device.id || intent.publicKey !== device.publicKey || intent.actorDeviceId !== '' ||
      intent.challengeId !== challenge.challengeId || !['active', 'pending'].includes(intent.newStatus) ||
      !(Date.parse(intent.expiresAt) > Date.now())) {
    throw new Error('设备登记验证失败')
  }
  const signature = await crypto.subtle.sign({ name: 'ECDSA', hash: 'SHA-256' }, device.privateKey, payload)
  assertCurrent()
  await request({ url: '/e2ee/devices/register', method: 'POST', data: { challengeToken: challenge.challengeToken, signature: base64(signature) } })
  assertCurrent()
  return intent.newStatus as 'active' | 'pending'
}
