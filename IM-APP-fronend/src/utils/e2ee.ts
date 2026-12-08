import {
  createApplicationMessage,
  createCommit,
  createGroup,
  decodeGroupState,
  decodeMlsMessage,
  defaultCapabilities,
  defaultLifetime,
  emptyPskIndex,
  encodeGroupState,
  encodeMlsMessage,
  generateKeyPackage,
  getCiphersuiteFromName,
  getCiphersuiteImpl,
  joinGroup,
  processPrivateMessage,
  type ClientState,
  type PrivateKeyPackage,
} from 'ts-mls'
import { decodeKeyPackage, encodeKeyPackage } from 'ts-mls/keyPackage.js'
import type { MessageItem } from 'openim-uniapp-polyfill'
import { ApiRequestError, getToken, request } from '@/utils/request'
import { createWebDevice, loadWebDevice, signWebDevicePayload, loadWebE2EEState, saveWebE2EEState } from '@/utils/e2ee-web-device'
import { isApp } from '@/utils/platform'

const SUITE_NAME = 'MLS_128_DHKEMX25519_AES128GCM_SHA256_Ed25519'
const textEncoder = new TextEncoder()
const textDecoder = new TextDecoder('utf-8', { fatal: true })

type SerializedPrivatePackage = {
  initPrivateKey: string
  hpkePrivateKey: string
  signaturePrivateKey: string
}

type DeviceRecord = {
  userId: string
  deviceId: string
  publicKey: string
  fingerprint: string
  mlsPublicPackage: string
  mlsPrivatePackage: SerializedPrivatePackage
  uploadedPackage?: string
  uploadedUntil?: number
}

type SessionRecord = {
  conversationId: string
  peerUserId: string
  groupId: string
  proposalId: string
  transcriptHash: string
  policyRevision: number
  bootstrapSent: boolean
  bootstrap?: E2EEBootstrap
  state: string
  seen: Record<string, string>
}

type PilotStatus = { enrolled: boolean; deviceReady: boolean; conversations: boolean }
type PeerDevice = { deviceId: string; publicKey: string; fingerprint: string; status: string }
export type SessionHandle = { record: SessionRecord; state: ClientState; device: DeviceRecord }

export type E2EEBootstrap = {
  businessKey: 'e2ee_welcome'
  version: 1
  conversationId: string
  peerUserId: string
  senderDeviceId?: string
  proposalId: string
  transcriptHash: string
  policyRevision: number
  groupId: string
  welcome: string
}

export type E2EEEnvelope = {
  businessKey: 'e2ee_message'
  version: 1
  conversationId: string
  messageId: string
  senderDeviceId: string
  transcriptHash: string
  policyRevision: number
  protocolMessage: string
}

let suitePromise: ReturnType<typeof getCiphersuiteImpl> | undefined
let operation: Promise<unknown> = Promise.resolve()

function runSerial<T>(task: () => Promise<T>): Promise<T> {
  const next = operation.then(task, task)
  operation = next.then(() => undefined, () => undefined)
  return next
}

function clientSupported(): boolean {
  return !isApp() && typeof indexedDB !== 'undefined' && typeof crypto !== 'undefined' &&
    !!crypto.subtle && typeof crypto.getRandomValues === 'function'
}

function requireClientSupport(): void {
  if (!clientSupported()) throw new Error('当前原生端尚未接入安全密钥存储，暂不能开启端到端加密试点')
}

function bytesToBase64(bytes: Uint8Array): string {
  if (typeof btoa !== 'function') throw new Error('当前运行环境不支持 Base64')
  let result = ''
  const chunk = 0x8000
  for (let offset = 0; offset < bytes.length; offset += chunk) {
    result += String.fromCharCode(...bytes.subarray(offset, offset + chunk))
  }
  return btoa(result)
}

function base64ToBytes(value: string): Uint8Array {
  if (typeof atob !== 'function') throw new Error('当前运行环境不支持 Base64')
  return Uint8Array.from(atob(value), char => char.charCodeAt(0))
}

function base64UrlDecode(value: string): Uint8Array {
  const normalized = value.replace(/-/g, '+').replace(/_/g, '/')
  return base64ToBytes(normalized.padEnd(Math.ceil(normalized.length / 4) * 4, '='))
}

export function normalizeBusinessUserId(value: string): string {
  const id = value.trim().toLowerCase()
  if (/^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/.test(id)) return id
  if (!/^[0-9a-f]{32}$/.test(id)) return ''
  return `${id.slice(0, 8)}-${id.slice(8, 12)}-${id.slice(12, 16)}-${id.slice(16, 20)}-${id.slice(20)}`
}

function sessionIdFromToken(): string {
  const token = getToken()
  const part = token.split('.')[1]
  if (!part) return ''
  try {
    const payload = JSON.parse(textDecoder.decode(base64UrlDecode(part))) as { jti?: string; id?: string }
    return String(payload.jti || payload.id || '')
  } catch {
    return ''
  }
}

function signaturePayload(fields: string[]): Uint8Array {
  return textEncoder.encode(JSON.stringify(fields))
}

async function sha256(value: Uint8Array): Promise<Uint8Array> {
  return new Uint8Array(await crypto.subtle.digest('SHA-256', value))
}

function bytesToHex(value: Uint8Array): string {
  return Array.from(value, byte => byte.toString(16).padStart(2, '0')).join('')
}

export async function verifyClaimedKeyPackage(
  peerUserId: string,
  peer: PeerDevice,
  claimed: { userId: string; deviceId: string; devicePublicKey: string; keyPackage: string; expiresAt: number; signature: string },
): Promise<Uint8Array> {
  if (claimed.userId !== peerUserId || claimed.deviceId !== peer.deviceId ||
      claimed.devicePublicKey !== peer.publicKey || !Number.isSafeInteger(claimed.expiresAt) ||
      claimed.expiresAt <= Math.floor(Date.now() / 1000)) {
    throw new Error('对方加密密钥包身份或有效期无效')
  }
  const packageBytes = base64ToBytes(claimed.keyPackage)
  const publicKeyBytes = base64ToBytes(claimed.devicePublicKey)
  const signature = base64ToBytes(claimed.signature)
  if (publicKeyBytes.byteLength !== 65 || signature.byteLength !== 64) throw new Error('对方加密密钥包签名格式无效')
  const digest = bytesToHex(await sha256(packageBytes))
  const payload = signaturePayload([
    'im-app:e2ee:mls-package-upload:v1', peerUserId, peer.deviceId, digest, String(claimed.expiresAt),
  ])
  const publicKey = await crypto.subtle.importKey(
    'raw', publicKeyBytes, { name: 'ECDSA', namedCurve: 'P-256' }, false, ['verify'],
  )
  const valid = await crypto.subtle.verify({ name: 'ECDSA', hash: 'SHA-256' }, publicKey, signature, payload)
  if (!valid) throw new Error('对方加密密钥包签名验证失败')
  return packageBytes
}

async function sign(device: DeviceRecord, payload: Uint8Array): Promise<string> {
  const current = await loadWebDevice(device.userId)
  if (!current || current.id !== device.deviceId || current.publicKey !== device.publicKey) {
    throw new Error('设备密钥已变化，请重新生成并登记设备')
  }
  return signWebDevicePayload(current, payload)
}

function serializePrivatePackage(value: PrivateKeyPackage): SerializedPrivatePackage {
  return {
    initPrivateKey: bytesToBase64(value.initPrivateKey),
    hpkePrivateKey: bytesToBase64(value.hpkePrivateKey),
    signaturePrivateKey: bytesToBase64(value.signaturePrivateKey),
  }
}

function deserializePrivatePackage(value: SerializedPrivatePackage): PrivateKeyPackage {
  return {
    initPrivateKey: base64ToBytes(value.initPrivateKey),
    hpkePrivateKey: base64ToBytes(value.hpkePrivateKey),
    signaturePrivateKey: base64ToBytes(value.signaturePrivateKey),
  }
}

async function suite() {
  suitePromise ||= getCiphersuiteImpl(getCiphersuiteFromName(SUITE_NAME))
  return suitePromise
}

async function loadDevice(userId: string): Promise<DeviceRecord | undefined> {
  requireClientSupport()
  return loadWebE2EEState<DeviceRecord>(userId, 'device')
}

async function saveDevice(device: DeviceRecord): Promise<void> {
  await saveWebE2EEState(device.userId, 'device', device)
}

async function loadSessions(userId: string): Promise<Record<string, SessionRecord>> {
  requireClientSupport()
  return (await loadWebE2EEState<Record<string, SessionRecord>>(userId, 'sessions')) || {}
}

async function ensureDevice(userId: string): Promise<DeviceRecord> {
  requireClientSupport()
  const webDevice = await createWebDevice(userId)
  const saved = await loadDevice(userId)
  if (saved && saved.deviceId === webDevice.id && saved.publicKey === webDevice.publicKey) return saved
  const cryptoSuite = await suite()
  const mls = await generateKeyPackage(
    { credentialType: 'basic', identity: textEncoder.encode(`${userId}:${webDevice.id}`) },
    defaultCapabilities(), defaultLifetime, [], cryptoSuite,
  )
  const device: DeviceRecord = {
    userId,
    deviceId: webDevice.id,
    publicKey: webDevice.publicKey,
    fingerprint: webDevice.fingerprint,
    mlsPublicPackage: bytesToBase64(encodeKeyPackage(mls.publicPackage)),
    mlsPrivatePackage: serializePrivatePackage(mls.privatePackage),
  }
  await saveDevice(device)
  return device
}

async function registerDevice(userId: string, device: DeviceRecord, pilot: PilotStatus): Promise<void> {
  const directory = await request<{ devices: Array<{ deviceId: string; publicKey: string; status: string }> }>({ url: '/e2ee/devices' })
  const existing = directory.devices.find(item => item.deviceId === device.deviceId)
  if (existing) {
    if (existing.publicKey !== device.publicKey) throw new Error('设备公钥不匹配')
    if (existing.status !== 'active') throw new Error('设备等待管理员授权')
    return
  }
  if (!pilot.deviceReady) throw new Error(`请先把设备指纹加入后台试点名单：${device.fingerprint}`)
  const challenge = await request<{ signingPayload: string; challengeToken: string; challengeId: string }>({
    url: '/e2ee/devices/challenges', method: 'POST',
    data: { action: 'register', deviceId: device.deviceId, publicKey: device.publicKey },
  })
  const payload = base64ToBytes(challenge.signingPayload)
  const intent = JSON.parse(textDecoder.decode(payload)) as Record<string, string>
  if (intent.domain !== 'im-app:e2ee:device-intent:v1' || intent.userId !== userId ||
      intent.deviceId !== device.deviceId || intent.publicKey !== device.publicKey ||
      intent.challengeId !== challenge.challengeId || !(Date.parse(intent.expiresAt) > Date.now())) {
    throw new Error('设备登记验证失败')
  }
  await request({ url: '/e2ee/devices/register', method: 'POST', data: {
    challengeToken: challenge.challengeToken,
    signature: await sign(device, payload),
  } })
}

async function ensureReady(userId: string): Promise<DeviceRecord> {
  requireClientSupport()
  const pilot = await request<PilotStatus>({ url: '/e2ee/pilot' })
  if (!pilot.enrolled || !pilot.conversations) throw new Error('当前账号未开放端到端加密试点')
  const device = await ensureDevice(userId)
  await registerDevice(userId, device, pilot)
  const expires = Math.floor(Date.now() / 1000) + 6 * 24 * 60 * 60
  if (!device.uploadedPackage || (device.uploadedUntil || 0) < Math.floor(Date.now() / 1000) + 3600) {
    const packageBytes = base64ToBytes(device.mlsPublicPackage)
    const digest = bytesToHex(await sha256(packageBytes))
    const payload = signaturePayload(['im-app:e2ee:mls-package-upload:v1', userId, device.deviceId, digest, String(expires)])
    await request({
      url: '/e2ee/key-packages/upload', method: 'POST',
      data: { deviceId: device.deviceId, keyPackage: device.mlsPublicPackage, expiresAt: expires, signature: await sign(device, payload) },
    })
    device.uploadedPackage = digest
    device.uploadedUntil = expires
    await saveDevice(device)
  }
  return device
}

function sessionKey(userId: string, peerUserId: string, conversationId: string): string {
  return `${userId}:${peerUserId}:${conversationId}`
}

async function readSession(userId: string, peerUserId: string, conversationId: string): Promise<SessionHandle | undefined> {
  const sessions = await loadSessions(userId)
  const record = sessions[sessionKey(userId, peerUserId, conversationId)]
  if (!record) return undefined
  const device = await loadDevice(userId)
  if (!device) return undefined
  const stateBytes = base64ToBytes(record.state)
  const decoded = decodeGroupState(stateBytes, 0)
  if (!decoded || decoded[1] !== stateBytes.byteLength) return undefined
  return { record, state: decoded[0] as ClientState, device }
}

async function saveSession(handle: SessionHandle): Promise<void> {
  const sessions = await loadSessions(handle.device.userId)
  sessions[sessionKey(handle.device.userId, handle.record.peerUserId, handle.record.conversationId)] = {
    ...handle.record,
    state: bytesToBase64(encodeGroupState(handle.state)),
  }
  await saveWebE2EEState(handle.device.userId, 'sessions', sessions)
}

async function peerPackage(userId: string, device: DeviceRecord, peerUserId: string) {
  const directory = await request<{ devices: PeerDevice[] }>({ url: '/e2ee/peer-devices', data: { userId: peerUserId } })
  const peer = directory.devices.find(item => item.status === 'active')
  if (!peer) throw new Error('对方没有可用的加密设备')
  const requestId = crypto.randomUUID()
  const proofExpiresAt = Math.floor(Date.now() / 1000) + 240
  const payload = signaturePayload([
    'im-app:e2ee:mls-package-claim:v1', userId, sessionIdFromToken(), device.deviceId,
    peerUserId, peer.deviceId, peer.fingerprint, requestId, String(proofExpiresAt),
  ])
  const claimed = await request<{ userId: string; deviceId: string; devicePublicKey: string; keyPackage: string; expiresAt: number; signature: string }>({
    url: '/e2ee/key-packages/claim', method: 'POST',
    data: { deviceId: device.deviceId, peerUserId, peerDeviceId: peer.deviceId, peerKeyFingerprint: peer.fingerprint,
      requestId, proofExpiresAt, signature: await sign(device, payload) },
  })
  const packageBytes = await verifyClaimedKeyPackage(peerUserId, peer, claimed)
  const decoded = decodeKeyPackage(packageBytes, 0)
  if (!decoded || decoded[1] !== packageBytes.byteLength) throw new Error('对方加密密钥包无效')
  const identity = decoded[0].leafNode.credential
  if (identity.credentialType !== 'basic' || textDecoder.decode(identity.identity) !== `${peerUserId}:${peer.deviceId}`) {
    throw new Error('对方密钥包身份不匹配')
  }
  return { peer, keyPackage: decoded[0] }
}

function binding(conversationId: string, messageId: string, transcriptHash: string, policyRevision: number): Uint8Array {
  return textEncoder.encode(JSON.stringify([conversationId, messageId, transcriptHash, policyRevision]))
}

async function transcriptHash(value: unknown): Promise<string> {
  const encoded = textEncoder.encode(JSON.stringify(value))
  return Array.from(await sha256(encoded), byte => byte.toString(16).padStart(2, '0')).join('')
}

export function isE2EEMessage(raw: unknown): boolean {
  try {
    const value = typeof raw === 'string'
      ? JSON.parse(raw)
      : raw && typeof raw === 'object'
        ? customData(raw as MessageItem)
        : raw
    const parsed = typeof value === 'string' ? JSON.parse(value) : value
    return !!parsed && typeof parsed === 'object' &&
      ['e2ee_message', 'e2ee_welcome'].includes(String((parsed as { businessKey?: string }).businessKey || ''))
  } catch {
    return false
  }
}

function customData(raw: MessageItem): unknown {
  const value = raw as MessageItem & Record<string, unknown>
  const elem = value.customElem ?? value.CustomElem
  if (elem && typeof elem === 'object') return (elem as Record<string, unknown>).data ?? (elem as Record<string, unknown>).Data
  return value.content ?? value.Content
}

function parseEnvelope(raw: MessageItem): E2EEEnvelope | E2EEBootstrap | undefined {
  const value = customData(raw)
  try {
    const parsed = typeof value === 'string' ? JSON.parse(value) : value
    if (!parsed || typeof parsed !== 'object') return undefined
    const data = parsed as Record<string, unknown>
    if (data.businessKey !== 'e2ee_message' && data.businessKey !== 'e2ee_welcome') return undefined
    return data as unknown as E2EEEnvelope | E2EEBootstrap
  } catch {
    return undefined
  }
}

export async function pilotStatus(peerUserId?: string): Promise<PilotStatus> {
  if (!clientSupported()) return { enrolled: false, deviceReady: false, conversations: false }
  try {
    const status = await request<PilotStatus>({ url: '/e2ee/pilot', data: peerUserId ? { peerUserId } : undefined })
    if (typeof status?.enrolled !== 'boolean' || typeof status?.deviceReady !== 'boolean' ||
        typeof status?.conversations !== 'boolean') {
      throw new Error('端到端加密试点状态响应无效')
    }
    return status
  } catch (error) {
    if (typeof ApiRequestError === 'function' && error instanceof ApiRequestError && error.statusCode === 404) {
      // Only an absent legacy route may retain the old plaintext path. A current
      // server's explicit "not enrolled" response is also a normal non-pilot result.
      if (error.apiCode !== 1 || error.message === '加密试点未开放') {
        return { enrolled: false, deviceReady: false, conversations: false }
      }
    }
    throw error
  }
}

type E2EEProposalDetail = {
  proposalId: string
  conversationId: string
  peerUserId: string
  transcriptHash: string
  policyRevision: number
  signingPayload: string
  status: string
}

type E2EEProposalIntent = {
  domain: string
  proposalId: string
  conversationId: string
  userLow: string
  userHigh: string
  transcriptHash: string
  policyRevision: number
  lowDirectoryRevision: number
  highDirectoryRevision: number
  expiresAt: string
}

function validateWelcomeProposal(
  userId: string,
  peerUserId: string,
  conversationId: string,
  welcome: E2EEBootstrap,
  detail: E2EEProposalDetail,
): Uint8Array {
  const userLow = [userId, peerUserId].sort()[0]
  const userHigh = [userId, peerUserId].sort()[1]
  if (!/^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/.test(welcome.proposalId) ||
      !welcome.groupId || !welcome.welcome || welcome.welcome.length > 48 * 1024 ||
      !/^[0-9a-f]{64}$/.test(welcome.transcriptHash) || !Number.isSafeInteger(welcome.policyRevision) || welcome.policyRevision < 1 ||
      welcome.conversationId !== conversationId || welcome.peerUserId !== userId ||
      detail.proposalId !== welcome.proposalId || detail.conversationId !== conversationId ||
      detail.peerUserId !== peerUserId || detail.transcriptHash !== welcome.transcriptHash ||
      detail.policyRevision !== welcome.policyRevision || !['pending', 'active'].includes(detail.status)) {
    throw new Error('加密 Welcome 与服务端会话提案不匹配')
  }
  const payload = base64ToBytes(detail.signingPayload)
  let intent: E2EEProposalIntent
  try {
    intent = JSON.parse(textDecoder.decode(payload)) as E2EEProposalIntent
  } catch {
    throw new Error('加密会话提案签名内容无效')
  }
  if (intent.domain !== 'im-app:e2ee:conversation-transcript:v1' ||
      intent.proposalId !== welcome.proposalId || intent.conversationId !== conversationId ||
      intent.userLow !== userLow || intent.userHigh !== userHigh ||
      intent.transcriptHash !== welcome.transcriptHash || intent.policyRevision !== welcome.policyRevision ||
      !Number.isSafeInteger(intent.lowDirectoryRevision) || intent.lowDirectoryRevision < 1 ||
      !Number.isSafeInteger(intent.highDirectoryRevision) || intent.highDirectoryRevision < 1 ||
      !Number.isFinite(Date.parse(intent.expiresAt))) {
    throw new Error('加密会话提案身份或版本不匹配')
  }
  return payload
}

function peerFromMessage(userId: string, raw: MessageItem, conversationId: string): string {
  const sender = normalizeBusinessUserId(String(raw.sendID || ''))
  const receiver = normalizeBusinessUserId(String(raw.recvID || ''))
  if (sender && sender !== userId) return sender
  if (receiver && receiver !== userId) return receiver
  const parts = conversationId.startsWith('si_') ? conversationId.slice(3).split('_') : []
  return parts.map(normalizeBusinessUserId).find(id => id && id !== userId) || ''
}

export async function ensureConversation(userId: string, peerUserId: string, conversationId: string): Promise<{ handle: SessionHandle; bootstrap?: E2EEBootstrap }> {
  return runSerial(async () => {
    const existing = await readSession(userId, peerUserId, conversationId)
    if (existing) return { handle: existing, bootstrap: existing.record.bootstrapSent ? undefined : existing.record.bootstrap }
    const device = await ensureReady(userId)
    const peer = await peerPackage(userId, device, peerUserId)
    const cryptoSuite = await suite()
    const ownPublic = decodeKeyPackage(base64ToBytes(device.mlsPublicPackage), 0)
    if (!ownPublic) throw new Error('本机加密密钥包无效')
    if (textDecoder.decode(ownPublic[0].leafNode.credential.identity) !== `${userId}:${device.deviceId}`) {
      throw new Error('本机加密密钥包身份不匹配')
    }
    const group = await createGroup(crypto.getRandomValues(new Uint8Array(16)), ownPublic[0], deserializePrivatePackage(device.mlsPrivatePackage), [], cryptoSuite)
    const committed = await createCommit({ state: group, cipherSuite: cryptoSuite }, {
      extraProposals: [{ proposalType: 'add', add: { keyPackage: peer.keyPackage } }], ratchetTreeExtension: true,
    })
    const groupId = bytesToBase64(group.groupContext.groupId)
    const hash = await transcriptHash({ conversationId, groupId, userId, peerUserId, deviceId: device.deviceId, peerDeviceId: peer.peer.deviceId })
    const proposal = await request<{ proposalId: string; transcriptHash: string; policyRevision: number }>({
      url: '/e2ee/conversations/proposals', method: 'POST', data: { deviceId: device.deviceId, peerUserId, transcriptHash: hash },
    })
    const detail = await request<{ signingPayload: string }>({ url: '/e2ee/conversations/proposals/detail', data: { proposalId: proposal.proposalId } })
    await request({ url: '/e2ee/conversations/proposals/sign', method: 'POST', data: {
      proposalId: proposal.proposalId, deviceId: device.deviceId, signature: await sign(device, base64ToBytes(detail.signingPayload)),
    } })
    if (!committed.welcome) throw new Error('未生成加密会话 Welcome')
    const bootstrap: E2EEBootstrap = {
      businessKey: 'e2ee_welcome', version: 1, conversationId, peerUserId, senderDeviceId: device.deviceId, proposalId: proposal.proposalId,
      transcriptHash: proposal.transcriptHash, policyRevision: proposal.policyRevision, groupId,
      welcome: bytesToBase64(encodeMlsMessage({ version: 'mls10', wireformat: 'mls_welcome', welcome: committed.welcome })),
    }
    const handle: SessionHandle = { record: {
      conversationId, peerUserId, groupId, proposalId: proposal.proposalId, transcriptHash: proposal.transcriptHash,
      policyRevision: proposal.policyRevision, bootstrapSent: false, bootstrap, state: '', seen: {},
    }, state: committed.newState, device }
    await saveSession(handle)
    return { handle, bootstrap }
  })
}

export async function markBootstrapSent(handle: SessionHandle): Promise<void> {
  await runSerial(async () => {
    const latest = await readSession(handle.device.userId, handle.record.peerUserId, handle.record.conversationId)
    if (!latest || latest.record.proposalId !== handle.record.proposalId) throw new Error('加密会话状态已变化，请重新打开会话')
    latest.record.bootstrapSent = true
    await saveSession(latest)
    Object.assign(handle, latest)
  })
}

export async function waitForActive(handle: SessionHandle, timeoutMs = 15_000): Promise<void> {
  const deadline = Date.now() + timeoutMs
  while (Date.now() < deadline) {
    const detail = await request<{ status: string; policyRevision: number; transcriptHash: string }>({ url: '/e2ee/conversations/proposals/detail', data: { proposalId: handle.record.proposalId } })
    if (detail.status === 'active') {
      if (detail.transcriptHash !== handle.record.transcriptHash) throw new Error('加密会话指纹不一致，请重新建立会话')
      await runSerial(async () => {
        const latest = await readSession(handle.device.userId, handle.record.peerUserId, handle.record.conversationId)
        if (!latest || latest.record.proposalId !== handle.record.proposalId ||
            latest.record.transcriptHash !== detail.transcriptHash || detail.policyRevision < latest.record.policyRevision) {
          throw new Error('加密会话状态已变化，请重新打开会话')
        }
        latest.record.policyRevision = detail.policyRevision
        await saveSession(latest)
        Object.assign(handle, latest)
      })
      return
    }
    await new Promise(resolve => setTimeout(resolve, 400))
  }
  throw new Error('对方尚未确认加密会话，请稍后重试')
}

export async function encryptText(handle: SessionHandle, messageId: string, text: string): Promise<E2EEEnvelope> {
  return runSerial(async () => {
    const latest = await readSession(handle.device.userId, handle.record.peerUserId, handle.record.conversationId)
    if (!latest || latest.record.proposalId !== handle.record.proposalId || !latest.record.bootstrapSent) {
      throw new Error('加密会话尚未完成双方确认')
    }
    const result = await createApplicationMessage(latest.state, textEncoder.encode(text), await suite(), binding(latest.record.conversationId, messageId, latest.record.transcriptHash, latest.record.policyRevision))
    latest.state = result.newState
    latest.record.seen[messageId] = text
    await saveSession(latest)
    Object.assign(handle, latest)
    return {
      businessKey: 'e2ee_message', version: 1, conversationId: latest.record.conversationId, messageId,
      senderDeviceId: latest.device.deviceId,
      transcriptHash: latest.record.transcriptHash, policyRevision: latest.record.policyRevision,
      protocolMessage: bytesToBase64(encodeMlsMessage({ version: 'mls10', wireformat: 'mls_private_message', privateMessage: result.privateMessage })),
    }
  })
}

export async function resolveIncomingMessage(userId: string, raw: MessageItem): Promise<{ kind: 'message'; item: MessageItem } | { kind: 'control' } | undefined> {
  const parsed = parseEnvelope(raw)
  if (!parsed) return undefined
  const conversationId = String(parsed.conversationId || '')
  const peerUserId = peerFromMessage(userId, raw, conversationId)
  if (!conversationId || !peerUserId || parsed.version !== 1) throw new Error('加密消息身份不完整')
  const rawConversationId = String((raw as MessageItem & { conversationID?: string }).conversationID || '')
  if (rawConversationId && rawConversationId !== conversationId) throw new Error('加密消息会话不匹配')
  if (parsed.businessKey === 'e2ee_welcome') {
    return runSerial(async () => {
      if (normalizeBusinessUserId(String(raw.sendID || '')) === userId) return { kind: 'control' as const }
      const senderUserId = normalizeBusinessUserId(String(raw.sendID || ''))
      if (!senderUserId || senderUserId !== peerUserId) throw new Error('加密 Welcome 发送方身份不匹配')
      const detail = await request<E2EEProposalDetail>({
        url: '/e2ee/conversations/proposals/detail', data: { proposalId: parsed.proposalId },
      })
      const signingPayload = validateWelcomeProposal(userId, senderUserId, conversationId, parsed, detail)
      const device = await ensureReady(userId)
      const welcomeBytes = base64ToBytes(parsed.welcome)
      const decoded = decodeMlsMessage(welcomeBytes, 0)
      if (!decoded || decoded[1] !== welcomeBytes.byteLength || decoded[0].wireformat !== 'mls_welcome') throw new Error('加密会话 Welcome 无效')
      const own = decodeKeyPackage(base64ToBytes(device.mlsPublicPackage), 0)
      if (!own) throw new Error('本机加密密钥包无效')
      const existing = await readSession(userId, peerUserId, conversationId)
      let handle = existing
      if (existing) {
        if (existing.record.groupId !== parsed.groupId || existing.record.proposalId !== parsed.proposalId ||
            existing.record.transcriptHash !== parsed.transcriptHash || existing.record.policyRevision !== parsed.policyRevision) {
          throw new Error('收到的加密 Welcome 与本地会话冲突')
        }
      } else {
        const state = await joinGroup(decoded[0].welcome, own[0], deserializePrivatePackage(device.mlsPrivatePackage), emptyPskIndex, await suite())
        if (bytesToBase64(state.groupContext.groupId) !== parsed.groupId) throw new Error('加密 Welcome 的群组标识不匹配')
        handle = { record: {
          conversationId, peerUserId: senderUserId, groupId: parsed.groupId, proposalId: parsed.proposalId,
          transcriptHash: parsed.transcriptHash, policyRevision: parsed.policyRevision, bootstrapSent: true, state: '', seen: {},
        }, state, device }
      }
      if (detail.status === 'pending') {
        await request({ url: '/e2ee/conversations/proposals/sign', method: 'POST', data: {
          proposalId: parsed.proposalId, deviceId: device.deviceId, signature: await sign(device, signingPayload),
        } })
      }
      if (!existing) await saveSession(handle!)
      return { kind: 'control' as const }
    })
  }
  return runSerial(async () => {
    if (parsed.messageId !== raw.clientMsgID) throw new Error('加密消息 ID 不匹配')
    const handle = await readSession(userId, peerUserId, conversationId)
    if (!handle) throw new Error('本地没有这条加密会话，请重新打开会话')
    if (parsed.transcriptHash !== handle.record.transcriptHash || parsed.policyRevision !== handle.record.policyRevision) throw new Error('加密会话版本不匹配')
    const cached = handle.record.seen[parsed.messageId]
    if (cached !== undefined) return { kind: 'message' as const, item: { ...raw, contentType: 101, content: cached } as MessageItem }
    const bytes = base64ToBytes(parsed.protocolMessage)
    const decoded = decodeMlsMessage(bytes, 0)
    if (!decoded || decoded[1] !== bytes.byteLength || decoded[0].wireformat !== 'mls_private_message') throw new Error('加密消息格式无效')
    const result = await processPrivateMessage(handle.state, decoded[0].privateMessage, emptyPskIndex, await suite())
    if (result.kind !== 'applicationMessage') throw new Error('不是加密文本消息')
    const text = textDecoder.decode(result.message)
    handle.state = result.newState
    handle.record.seen[parsed.messageId] = text
    await saveSession(handle)
    return { kind: 'message' as const, item: { ...raw, contentType: 101, content: text } as MessageItem }
  })
}

export function e2eeUserIdFromOpenIM(value: string): string {
  return normalizeBusinessUserId(value)
}

export function e2eeEnvelopeOf(raw: MessageItem): E2EEEnvelope | E2EEBootstrap | undefined {
  return parseEnvelope(raw)
}
