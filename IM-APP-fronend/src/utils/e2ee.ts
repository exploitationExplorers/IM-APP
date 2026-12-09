import {
  createApplicationMessage,
  createCommit,
  createGroup,
  decodeGroupState,
  decodeMlsMessage,
  defaultAuthenticationService,
  defaultCapabilities,
  defaultKeyPackageEqualityConfig,
  defaultKeyRetentionConfig,
  defaultLifetime,
  defaultLifetimeConfig,
  defaultPaddingConfig,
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
import {
  decodeAppPayload,
  encodeAppPayload,
  materializeAppPayload,
  type E2EEAppPayload,
} from '@/utils/e2ee-payload'
import { ApiRequestError, getToken, request } from '@/utils/request'
import { createWebDevice, loadWebDevice, signWebDevicePayload, loadWebE2EEState, saveWebE2EEState } from '@/utils/e2ee-web-device'
import { isApp } from '@/utils/platform'

const SUITE_NAME = 'MLS_128_DHKEMX25519_AES128GCM_SHA256_Ed25519'
const MLS_CLIENT_CONFIG = {
  keyRetentionConfig: defaultKeyRetentionConfig,
  lifetimeConfig: defaultLifetimeConfig,
  keyPackageEqualityConfig: defaultKeyPackageEqualityConfig,
  paddingConfig: defaultPaddingConfig,
  authService: defaultAuthenticationService,
}
const textEncoder = new TextEncoder()
const textDecoder = new TextDecoder('utf-8', { fatal: true })

type SerializedPrivatePackage = {
  initPrivateKey: string
  hpkePrivateKey: string
  signaturePrivateKey: string
}

type StoredKeyPackage = {
  publicPackage: string
  privatePackage: SerializedPrivatePackage
}

type DeviceRecord = {
  userId: string
  deviceId: string
  publicKey: string
  fingerprint: string
  mlsPublicPackage: string
  mlsPrivatePackage: SerializedPrivatePackage
  uploaded?: StoredKeyPackage[]
  available?: number
  checkedAt?: number
  blockedUntil?: number
  uploadedPackage?: string
  uploadedUntil?: number
}

export const PEER_HANDSHAKE_MESSAGE = '对方正在建立加密会话，请稍后重试'

export function handshakeYieldsToPeer(userId: string, peerUserId: string): boolean {
  return userId > peerUserId
}

/** 只用于会话提案 POST。领取密钥包的 409 表示库存空了，不要当成握手冲突重试。 */
export function isE2EEConflictError(error: unknown): boolean {
  return error instanceof ApiRequestError && error.statusCode === 409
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

export async function hasKnownE2EEConversation(userId: string, peerUserId?: string): Promise<boolean> {
  if (!clientSupported()) return false
  const sessions = await loadSessions(userId)
  return Object.values(sessions).some(session => !peerUserId || session.peerUserId === peerUserId)
}

/** 已验证并保存在当前账号保险库中的内容，可在离线时用于本地搜索。 */
export async function loadE2EESearchText(userId: string, conversationId: string): Promise<Map<string, string>> {
  const textById = new Map<string, string>()
  if (!clientSupported() || !conversationId.startsWith('si_')) return textById
  const sessions = await loadSessions(userId)
  for (const session of Object.values(sessions)) {
    if (session.conversationId !== conversationId) continue
    for (const [messageId, encoded] of Object.entries(session.seen)) {
      const payload = decodeAppPayload(encoded)
      if (payload.kind === 'text' || payload.kind === 'quote') textById.set(messageId, payload.text)
    }
  }
  return textById
}

export async function matchingE2EEConversationIds(userId: string, keyword: string): Promise<string[]> {
  if (!clientSupported()) return []
  const sessions = await loadSessions(userId)
  const matches = new Set<string>()
  const query = keyword.toLowerCase()
  for (const session of Object.values(sessions)) {
    const found = Object.values(session.seen).some(encoded => {
      const payload = decodeAppPayload(encoded)
      return (payload.kind === 'text' || payload.kind === 'quote') && payload.text.toLowerCase().includes(query)
    })
    if (found) matches.add(session.conversationId)
  }
  return [...matches]
}

async function newKeyPackage(userId: string, deviceId: string): Promise<StoredKeyPackage> {
  const cryptoSuite = await suite()
  const mls = await generateKeyPackage(
    { credentialType: 'basic', identity: textEncoder.encode(`${userId}:${deviceId}`) },
    defaultCapabilities(), defaultLifetime, [], cryptoSuite,
  )
  return {
    publicPackage: bytesToBase64(encodeKeyPackage(mls.publicPackage)),
    privatePackage: serializePrivatePackage(mls.privatePackage),
  }
}

async function ensureDevice(userId: string): Promise<DeviceRecord> {
  requireClientSupport()
  const webDevice = await createWebDevice(userId)
  const saved = await loadDevice(userId)
  if (saved && saved.deviceId === webDevice.id && saved.publicKey === webDevice.publicKey) return saved
  const generated = await newKeyPackage(userId, webDevice.id)
  const device: DeviceRecord = {
    userId,
    deviceId: webDevice.id,
    publicKey: webDevice.publicKey,
    fingerprint: webDevice.fingerprint,
    mlsPublicPackage: generated.publicPackage,
    mlsPrivatePackage: generated.privatePackage,
    uploaded: [],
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

async function publishKeyPackages(userId: string, device: DeviceRecord): Promise<DeviceRecord> {
  const now = Math.floor(Date.now() / 1000)
  if ((device.blockedUntil || 0) > now) return device
  const known = device.available ?? 0
  if ((device.checkedAt || 0) > now - (known >= 4 ? 3600 : 60)) return device
  let available = known
  let blockedUntil = 0
  const uploaded = device.uploaded ? [...device.uploaded] : []
  for (let step = 1; step <= 4; step++) {
    if (step > 1 && available >= 4) break
    const generated = uploaded.length === 0
      ? { publicPackage: device.mlsPublicPackage, privatePackage: device.mlsPrivatePackage }
      : await newKeyPackage(userId, device.deviceId)
    const packageBytes = base64ToBytes(generated.publicPackage)
    if (packageBytes.byteLength < 1 || packageBytes.byteLength > 8192) throw new Error('加密设备密钥包无效')
    const expiry = now + 6 * 24 * 60 * 60
    const digest = bytesToHex(await sha256(packageBytes))
    const payload = signaturePayload(['im-app:e2ee:mls-package-upload:v1', userId, device.deviceId, digest, String(expiry)])
    try {
      const stored = await request<{ packageHash: string; available?: number }>({
        url: '/e2ee/key-packages/upload', method: 'POST',
        data: { deviceId: device.deviceId, keyPackage: generated.publicPackage, expiresAt: expiry, signature: await sign(device, payload) },
      })
      available = typeof stored.available === 'number' ? stored.available : available + 1
      if (!uploaded.some(item => item.publicPackage === generated.publicPackage)) {
        uploaded.push(generated)
        if (uploaded.length > 8) uploaded.splice(0, uploaded.length - 8)
      }
    } catch (error) {
      if (error instanceof ApiRequestError && error.statusCode === 429) {
        blockedUntil = now + 15 * 60
        break
      }
      throw error
    }
  }
  device.uploaded = uploaded
  device.available = available
  device.checkedAt = now
  device.blockedUntil = blockedUntil
  device.uploadedPackage = uploaded.at(-1)?.publicPackage
  device.uploadedUntil = now + 6 * 24 * 60 * 60
  await saveDevice(device)
  return device
}

async function ensureReady(userId: string): Promise<DeviceRecord> {
  requireClientSupport()
  const pilot = await request<PilotStatus>({ url: '/e2ee/pilot' })
  if (!pilot.enrolled || !pilot.conversations) throw new Error('当前账号未开放端到端加密试点')
  const device = await ensureDevice(userId)
  await registerDevice(userId, device, pilot)
  return publishKeyPackages(userId, device)
}

/** 安全页登记完成后立刻发布一次性密钥包，避免对方先发消息时领不到包。 */
export async function activatePilotDevice(userId: string): Promise<'active' | 'pending' | 'revoked'> {
  requireClientSupport()
  const pilot = await request<PilotStatus>({ url: '/e2ee/pilot' })
  if (!pilot.enrolled) throw new Error('当前账号未开放端到端加密试点')
  const device = await ensureDevice(userId)
  await registerDevice(userId, device, pilot)
  const directory = await request<{ devices: Array<{ deviceId: string; status: string }> }>({ url: '/e2ee/devices' })
  const status = directory.devices.find(item => item.deviceId === device.deviceId)?.status
  if (status !== 'active' && status !== 'pending' && status !== 'revoked') throw new Error('设备登记失败')
  if (status === 'active' && pilot.conversations) await publishKeyPackages(userId, device)
  return status
}

function sleep(ms: number): Promise<void> {
  return new Promise(resolve => setTimeout(resolve, ms))
}

async function waitForPeerSession(userId: string, peerUserId: string, conversationId: string, timeoutMs = 3000): Promise<SessionHandle | undefined> {
  const deadline = Date.now() + timeoutMs
  while (Date.now() < deadline) {
    const existing = await runSerial(() => readSession(userId, peerUserId, conversationId))
    if (existing) return existing
    await sleep(300)
  }
  return undefined
}

function sessionKey(userId: string, peerUserId: string, conversationId: string): string {
  return `${userId}:${peerUserId}:${conversationId}`
}

/** ts-mls encodeGroupState 不持久化 clientConfig；回放后必须再挂上默认配置才能加密。 */
export function restoreMlsClientState(stateBytes: Uint8Array): ClientState | undefined {
  const decoded = decodeGroupState(stateBytes, 0)
  if (!decoded || decoded[1] !== stateBytes.byteLength) return undefined
  return { ...decoded[0], clientConfig: MLS_CLIENT_CONFIG }
}

async function readSession(userId: string, peerUserId: string, conversationId: string): Promise<SessionHandle | undefined> {
  const sessions = await loadSessions(userId)
  const record = sessions[sessionKey(userId, peerUserId, conversationId)]
  if (!record) return undefined
  const device = await loadDevice(userId)
  if (!device) return undefined
  const state = restoreMlsClientState(base64ToBytes(record.state))
  if (!state) return undefined
  return { record, state, device }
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

function e2eeBusinessKey(raw: unknown): string {
  try {
    const value = typeof raw === 'string'
      ? JSON.parse(raw)
      : raw && typeof raw === 'object'
        ? customData(raw as MessageItem)
        : raw
    const parsed = typeof value === 'string' ? JSON.parse(value) : value
    return parsed && typeof parsed === 'object'
      ? String((parsed as { businessKey?: string }).businessKey || '')
      : ''
  } catch {
    return ''
  }
}

export function isE2EEMessage(raw: unknown): boolean {
  return ['e2ee_message', 'e2ee_welcome'].includes(e2eeBusinessKey(raw))
}

export function isE2EEWelcomeMessage(raw: unknown): boolean {
  return e2eeBusinessKey(raw) === 'e2ee_welcome'
}

/** OpenIM 会话 latestMsg 经常不在 GetHistoryMessageList 里。握手 Welcome 漏掉就会签不上提案。 */
export function appendMissingE2EEMessage(
  history: MessageItem[],
  latest: MessageItem | null | undefined,
): MessageItem[] {
  if (!latest?.clientMsgID || !isE2EEMessage(latest)) return history
  if (history.some((item) => item.clientMsgID === latest.clientMsgID)) return history
  return [...history, latest]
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

async function pendingBootstrap(handle: SessionHandle): Promise<E2EEBootstrap | undefined> {
  if (!handle.record.bootstrap) return undefined
  if (!handle.record.bootstrapSent) return handle.record.bootstrap
  const detail = await request<{ status: string; transcriptHash: string }>({
    url: '/e2ee/conversations/proposals/detail', data: { proposalId: handle.record.proposalId },
  })
  if (detail.status === 'pending' && detail.transcriptHash === handle.record.transcriptHash) return handle.record.bootstrap
  return undefined
}

async function createConversation(userId: string, peerUserId: string, conversationId: string): Promise<{ handle: SessionHandle; bootstrap?: E2EEBootstrap }> {
  const existing = await readSession(userId, peerUserId, conversationId)
  if (existing) return { handle: existing, bootstrap: await pendingBootstrap(existing) }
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
  let proposal: { proposalId: string; transcriptHash: string; policyRevision: number }
  try {
    proposal = await request({
      url: '/e2ee/conversations/proposals', method: 'POST', data: { deviceId: device.deviceId, peerUserId, transcriptHash: hash },
    })
  } catch (error) {
    if (isE2EEConflictError(error)) throw new Error(PEER_HANDSHAKE_MESSAGE)
    throw error
  }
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
}

export async function ensureConversation(userId: string, peerUserId: string, conversationId: string): Promise<{ handle: SessionHandle; bootstrap?: E2EEBootstrap }> {
  if (handshakeYieldsToPeer(userId, peerUserId)) {
    const joined = await waitForPeerSession(userId, peerUserId, conversationId)
    if (joined) return { handle: joined, bootstrap: await runSerial(() => pendingBootstrap(joined)) }
  }
  let last: Error | undefined
  for (let attempt = 0; attempt < 4; attempt++) {
    try {
      return await runSerial(() => createConversation(userId, peerUserId, conversationId))
    } catch (error) {
      if (!(error instanceof Error) || error.message !== PEER_HANDSHAKE_MESSAGE || attempt === 3) throw error
      last = error
      await sleep(800)
      if (handshakeYieldsToPeer(userId, peerUserId)) {
        const joined = await waitForPeerSession(userId, peerUserId, conversationId)
        if (joined) return { handle: joined, bootstrap: await runSerial(() => pendingBootstrap(joined)) }
      }
    }
  }
  throw last || new Error(PEER_HANDSHAKE_MESSAGE)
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
    const detail = await request<{ status: string; policyRevision: number; transcriptHash: string; conversationId?: string }>({ url: '/e2ee/conversations/proposals/detail', data: { proposalId: handle.record.proposalId } })
    if (detail.status === 'active') {
      if (detail.transcriptHash !== handle.record.transcriptHash) throw new Error('加密会话指纹不一致，请重新建立会话')
      if (detail.conversationId && detail.conversationId !== handle.record.conversationId) {
        throw new Error('加密会话标识不一致，请重新打开会话')
      }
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

export async function encryptPayload(handle: SessionHandle, messageId: string, payload: E2EEAppPayload): Promise<E2EEEnvelope> {
  return runSerial(async () => {
    const latest = await readSession(handle.device.userId, handle.record.peerUserId, handle.record.conversationId)
    if (!latest || latest.record.proposalId !== handle.record.proposalId || !latest.record.bootstrapSent) {
      throw new Error('加密会话尚未完成双方确认')
    }
    const encoded = encodeAppPayload(payload)
    const result = await createApplicationMessage(latest.state, textEncoder.encode(encoded), await suite(), binding(latest.record.conversationId, messageId, latest.record.transcriptHash, latest.record.policyRevision))
    latest.state = result.newState
    latest.record.seen[messageId] = encoded
    await saveSession(latest)
    Object.assign(handle, latest)
    return {
      businessKey: 'e2ee_message', version: 1, conversationId: latest.record.conversationId, messageId,
      senderDeviceId: latest.device.deviceId,
      transcriptHash: latest.record.transcriptHash, policyRevision: Number(latest.record.policyRevision),
      protocolMessage: bytesToBase64(encodeMlsMessage({ version: 'mls10', wireformat: 'mls_private_message', privateMessage: result.privateMessage })),
    }
  })
}

export async function encryptText(handle: SessionHandle, messageId: string, text: string): Promise<E2EEEnvelope> {
  return encryptPayload(handle, messageId, { v: 1, kind: 'text', text })
}

async function localMessageFromCache(raw: MessageItem, cached: string): Promise<MessageItem> {
  return materializeAppPayload(raw, decodeAppPayload(cached))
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
      const existing = await readSession(userId, peerUserId, conversationId)
      let handle = existing
      if (existing) {
        if (existing.record.groupId !== parsed.groupId || existing.record.proposalId !== parsed.proposalId ||
            existing.record.transcriptHash !== parsed.transcriptHash || existing.record.policyRevision !== parsed.policyRevision) {
          throw new Error('收到的加密 Welcome 与本地会话冲突')
        }
      } else {
        const candidates = [
          { publicPackage: device.mlsPublicPackage, privatePackage: device.mlsPrivatePackage },
          ...(device.uploaded || []),
        ]
        let joined: { state: ClientState; used: StoredKeyPackage } | undefined
        for (const pkg of candidates) {
          const own = decodeKeyPackage(base64ToBytes(pkg.publicPackage), 0)
          if (!own) continue
          try {
            const state = await joinGroup(decoded[0].welcome, own[0], deserializePrivatePackage(pkg.privatePackage), emptyPskIndex, await suite())
            if (bytesToBase64(state.groupContext.groupId) !== parsed.groupId) continue
            joined = { state, used: pkg }
            break
          } catch {
            continue
          }
        }
        if (!joined) throw new Error('本机没有匹配的加密密钥包，请重新登记设备后再试')
        const usedPackage = joined.used.publicPackage
        if (device.uploaded?.length) {
          device.uploaded = device.uploaded.filter(item => item.publicPackage !== usedPackage)
          device.available = Math.max(0, (device.available ?? 1) - 1)
          device.checkedAt = 0
          await saveDevice(device)
        }
        handle = { record: {
          conversationId, peerUserId: senderUserId, groupId: parsed.groupId, proposalId: parsed.proposalId,
          transcriptHash: parsed.transcriptHash, policyRevision: parsed.policyRevision, bootstrapSent: true, state: '', seen: {},
        }, state: joined.state, device }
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
    const sender = normalizeBusinessUserId(String(raw.sendID || ''))
    const cached = handle?.record.seen[parsed.messageId]
    if (cached !== undefined) return { kind: 'message' as const, item: await localMessageFromCache(raw, cached) }
    if (sender === userId) {
      return { kind: 'message' as const, item: { ...raw, contentType: 101, content: '加密消息，当前设备无法解密' } as MessageItem }
    }
    if (!handle) throw new Error('本地没有这条加密会话，请重新打开会话')
    if (parsed.transcriptHash !== handle.record.transcriptHash || parsed.policyRevision !== handle.record.policyRevision) throw new Error('加密会话版本不匹配')
    const bytes = base64ToBytes(parsed.protocolMessage)
    const decoded = decodeMlsMessage(bytes, 0)
    if (!decoded || decoded[1] !== bytes.byteLength || decoded[0].wireformat !== 'mls_private_message') throw new Error('加密消息格式无效')
    const result = await processPrivateMessage(handle.state, decoded[0].privateMessage, emptyPskIndex, await suite())
    if (result.kind !== 'applicationMessage') throw new Error('不是加密文本消息')
    const encoded = textDecoder.decode(result.message)
    const payload = decodeAppPayload(encoded)
    handle.state = result.newState
    handle.record.seen[parsed.messageId] = encodeAppPayload(payload)
    await saveSession(handle)
    return { kind: 'message' as const, item: await materializeAppPayload(raw, payload) }
  })
}

export function e2eeUserIdFromOpenIM(value: string): string {
  return normalizeBusinessUserId(value)
}

export function e2eeEnvelopeOf(raw: MessageItem): E2EEEnvelope | E2EEBootstrap | undefined {
  return parseEnvelope(raw)
}
