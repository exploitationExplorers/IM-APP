import type { MessageItem } from 'openim-uniapp-polyfill'

const TEXT = 101
const PICTURE = 102
const VOICE = 103
const VIDEO = 104
const FILE = 105
const QUOTE = 114

export type E2EEAppKind = 'text' | 'image' | 'video' | 'voice' | 'file' | 'quote' | 'forward'

export type EncryptedObject = {
  url: string
  size: number
  mime: string
  key: string
  iv: string
}

export type E2EEQuotedPreview = {
  messageId: string
  kind: E2EEAppKind
  text?: string
  preview?: string
  senderNickname?: string
  thumb?: EncryptedObject
}

export type E2EEAppPayload =
  | { v: 1; kind: 'text'; text: string }
  | { v: 1; kind: 'image'; object: EncryptedObject; thumb?: EncryptedObject; width: number; height: number }
  | { v: 1; kind: 'video'; object: EncryptedObject; snapshot: EncryptedObject; duration: number; width: number; height: number }
  | { v: 1; kind: 'voice'; object: EncryptedObject; duration: number }
  | { v: 1; kind: 'file'; object: EncryptedObject; fileName: string }
  | { v: 1; kind: 'quote'; text: string; quoted: E2EEQuotedPreview }
  | { v: 1; kind: 'forward'; items: E2EEAppPayload[] }

const blobCache = new Map<string, string>()
const decryptedBlobUrls = new Set<string>()
const localE2EEView = Symbol('local E2EE view')

export function markLocalE2EEView(item: MessageItem): MessageItem {
  return Object.assign(item, { [localE2EEView]: true })
}

export function isLocalE2EEView(item: MessageItem): boolean {
  return (item as MessageItem & { [localE2EEView]?: boolean })[localE2EEView] === true
}

export function createE2EEMediaUrl(blob: Blob): string {
  const url = URL.createObjectURL(blob)
  decryptedBlobUrls.add(url)
  return url
}

export function isDecryptedBlobUrl(url: string): boolean {
  return decryptedBlobUrls.has(url)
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

export function encodeAppPayload(payload: E2EEAppPayload): string {
  return JSON.stringify(payload)
}

export function decodeAppPayload(raw: string): E2EEAppPayload {
  const trimmed = raw.trim()
  if (trimmed.startsWith('{')) {
    try {
      const parsed: unknown = JSON.parse(trimmed)
      if (parsed && typeof parsed === 'object' && (parsed as { v?: unknown }).v === 1) {
        const kind = (parsed as { kind?: unknown }).kind
        if (kind === 'text' || kind === 'image' || kind === 'video' || kind === 'voice' ||
            kind === 'file' || kind === 'quote' || kind === 'forward') {
          return parsed as E2EEAppPayload
        }
      }
    } catch {
      /* 旧文字密文不是 JSON */
    }
  }
  return { v: 1, kind: 'text', text: raw }
}

export async function encryptBytes(plain: Uint8Array): Promise<{ cipher: Uint8Array; key: string; iv: string }> {
  const keyBytes = crypto.getRandomValues(new Uint8Array(32))
  const iv = crypto.getRandomValues(new Uint8Array(12))
  const key = await crypto.subtle.importKey('raw', keyBytes, 'AES-GCM', false, ['encrypt'])
  const cipher = new Uint8Array(await crypto.subtle.encrypt({ name: 'AES-GCM', iv }, key, plain))
  return { cipher, key: bytesToBase64(keyBytes), iv: bytesToBase64(iv) }
}

export async function decryptBytes(cipher: Uint8Array, keyB64: string, ivB64: string): Promise<Uint8Array> {
  const keyBytes = base64ToBytes(keyB64)
  const iv = base64ToBytes(ivB64)
  if (keyBytes.byteLength !== 32 || iv.byteLength !== 12) throw new Error('加密附件密钥无效')
  const key = await crypto.subtle.importKey('raw', keyBytes, 'AES-GCM', false, ['decrypt'])
  return new Uint8Array(await crypto.subtle.decrypt({ name: 'AES-GCM', iv }, key, cipher))
}

export async function encryptFileBytes(file: Blob): Promise<{ cipher: File; object: Omit<EncryptedObject, 'url'> }> {
  const plain = new Uint8Array(await file.arrayBuffer())
  const sealed = await encryptBytes(plain)
  const name = `${crypto.randomUUID()}.bin`
  const cipher = new File([sealed.cipher], name, { type: 'application/octet-stream' })
  return {
    cipher,
    object: {
      size: sealed.cipher.byteLength,
      mime: file.type || 'application/octet-stream',
      key: sealed.key,
      iv: sealed.iv,
    },
  }
}

function objectCacheKey(object: EncryptedObject): string {
  return `${object.url}|${object.key}|${object.iv}`
}

export async function decryptObjectBlobUrl(object: EncryptedObject): Promise<string> {
  const cached = blobCache.get(objectCacheKey(object))
  if (cached) return cached
  const response = await fetch(object.url)
  if (!response.ok) throw new Error('加密附件下载失败')
  const cipher = new Uint8Array(await response.arrayBuffer())
  const plain = await decryptBytes(cipher, object.key, object.iv)
  const url = createE2EEMediaUrl(new Blob([plain], { type: object.mime || 'application/octet-stream' }))
  blobCache.set(objectCacheKey(object), url)
  return url
}

function pictureItem(base: MessageItem, url: string, width: number, height: number, thumbUrl?: string): MessageItem {
  const snapshot = { url: thumbUrl || url, width, height, type: 'image/jpeg', uuid: '', size: 0 }
  const source = { url, width, height, type: 'image/jpeg', uuid: '', size: 0 }
  return {
    ...base,
    contentType: PICTURE,
    content: url,
    pictureElem: { sourcePath: url, sourcePicture: source, bigPicture: source, snapshotPicture: snapshot },
  }
}

function videoItem(
  base: MessageItem,
  url: string,
  snapshotUrl: string,
  duration: number,
  width: number,
  height: number,
): MessageItem {
  return {
    ...base,
    contentType: VIDEO,
    content: JSON.stringify({ url, snapshotUrl, duration }),
    videoElem: {
      videoPath: '',
      videoUUID: '',
      videoUrl: url,
      videoType: 'mp4',
      videoSize: 0,
      duration,
      snapshotPath: '',
      snapshotUUID: '',
      snapshotUrl,
      snapshotSize: 0,
      snapshotWidth: width,
      snapshotHeight: height,
    },
  }
}

function voiceItem(base: MessageItem, url: string, duration: number): MessageItem {
  return {
    ...base,
    contentType: VOICE,
    content: JSON.stringify({ path: url, duration }),
    soundElem: { uuid: '', soundPath: '', sourceUrl: url, dataSize: 0, duration },
  }
}

function fileItem(base: MessageItem, url: string, fileName: string, size: number): MessageItem {
  return {
    ...base,
    contentType: FILE,
    content: JSON.stringify({ url, fileName }),
    fileElem: { filePath: '', uuid: '', sourceUrl: url, fileName, fileSize: size },
  }
}

function quoteItem(base: MessageItem, text: string, quoted: MessageItem): MessageItem {
  return {
    ...base,
    contentType: QUOTE,
    content: text,
    textElem: { content: text },
    quoteElem: {
      text,
      quoteMessage: quoted,
    },
  }
}

function localViewBase(raw: MessageItem): MessageItem {
  const record = { ...raw } as Record<string, unknown>
  delete record.customElem
  delete record.CustomElem
  return markLocalE2EEView(record as MessageItem)
}

export async function materializeAppPayload(raw: MessageItem, payload: E2EEAppPayload): Promise<MessageItem> {
  const base = localViewBase(raw)
  try {
    switch (payload.kind) {
      case 'text':
        return { ...base, contentType: TEXT, content: payload.text, textElem: { content: payload.text } }
      case 'image': {
        const url = await decryptObjectBlobUrl(payload.object)
        const thumb = payload.thumb ? await decryptObjectBlobUrl(payload.thumb).catch(() => url) : url
        return pictureItem(base, url, payload.width, payload.height, thumb)
      }
      case 'video': {
        const url = await decryptObjectBlobUrl(payload.object)
        const snapshotUrl = await decryptObjectBlobUrl(payload.snapshot)
        return videoItem(base, url, snapshotUrl, payload.duration, payload.width, payload.height)
      }
      case 'voice': {
        const url = await decryptObjectBlobUrl(payload.object)
        return voiceItem(base, url, payload.duration)
      }
      case 'file': {
        const url = await decryptObjectBlobUrl(payload.object)
        return fileItem(base, url, payload.fileName, payload.object.size)
      }
      case 'quote': {
        let thumbUrl = ''
        if (payload.quoted.thumb) {
          thumbUrl = await decryptObjectBlobUrl(payload.quoted.thumb).catch(() => '')
        }
        const quoted = {
          ...base,
          clientMsgID: payload.quoted.messageId,
          contentType: TEXT,
          content: payload.quoted.text || payload.quoted.preview || '',
          senderNickname: payload.quoted.senderNickname || '',
          pictureElem: thumbUrl && payload.quoted.kind === 'image' ? { snapshotPicture: { url: thumbUrl } } : undefined,
          videoElem: thumbUrl && payload.quoted.kind === 'video' ? { snapshotUrl: thumbUrl } : undefined,
        } as MessageItem
        return quoteItem(base, payload.text, quoted)
      }
      case 'forward': {
        const first = payload.items[0]
        if (payload.items.length === 1 && first && first.kind !== 'forward') {
          return materializeAppPayload(raw, first)
        }
        const summary = payload.items.map(item => {
          if (item.kind === 'text') return item.text
          if (item.kind === 'image') return '[图片]'
          if (item.kind === 'video') return '[视频]'
          if (item.kind === 'voice') return '[语音]'
          if (item.kind === 'file') return `[文件] ${item.fileName}`
          if (item.kind === 'quote') return item.text
          return '[聊天记录]'
        }).join('\n')
        return { ...base, contentType: TEXT, content: summary || '[聊天记录]', textElem: { content: summary || '[聊天记录]' } }
      }
      default:
        return { ...base, contentType: TEXT, content: '无法解密', textElem: { content: '无法解密' } }
    }
  } catch {
    return { ...base, contentType: TEXT, content: '无法解密', textElem: { content: '无法解密' } }
  }
}

export function quotedPreviewOfItem(item: MessageItem, kind: E2EEAppKind, preview: string): E2EEQuotedPreview {
  return {
    messageId: item.clientMsgID,
    kind,
    preview,
    senderNickname: item.senderNickname || '',
    text: kind === 'text' ? String(item.content || '') : undefined,
  }
}

export function collectEncryptedObjects(payload: E2EEAppPayload): EncryptedObject[] {
  switch (payload.kind) {
    case 'image':
      return payload.thumb ? [payload.object, payload.thumb] : [payload.object]
    case 'video':
      return [payload.object, payload.snapshot]
    case 'voice':
    case 'file':
      return [payload.object]
    case 'quote':
      return payload.quoted.thumb ? [payload.quoted.thumb] : []
    case 'forward':
      return payload.items.flatMap(collectEncryptedObjects)
    default:
      return []
  }
}
