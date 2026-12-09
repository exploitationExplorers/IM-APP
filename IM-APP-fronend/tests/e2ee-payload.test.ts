import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { webcrypto } from 'node:crypto'
import type { MessageItem } from 'openim-uniapp-polyfill'
import {
  collectEncryptedObjects,
  decodeAppPayload,
  decryptBytes,
  encodeAppPayload,
  encryptBytes,
  encryptFileBytes,
  materializeAppPayload,
  type EncryptedObject,
} from '@/utils/e2ee-payload'

beforeEach(() => {
  vi.stubGlobal('crypto', webcrypto as unknown as Crypto)
  Object.defineProperty(URL, 'createObjectURL', {
    configurable: true,
    value: (blob: Blob) => `blob:e2ee-${blob.size}`,
  })
})

afterEach(() => {
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

describe('E2EE application payload', () => {
  it('旧文字密文不是 JSON 时仍当纯文本', () => {
    expect(decodeAppPayload('加密测试1')).toEqual({ v: 1, kind: 'text', text: '加密测试1' })
    expect(decodeAppPayload('{not-json')).toEqual({ v: 1, kind: 'text', text: '{not-json' })
  })

  it('v1 JSON 按 kind 解码，其它 JSON 仍当文字', () => {
    const encoded = encodeAppPayload({ v: 1, kind: 'text', text: '你好' })
    expect(decodeAppPayload(encoded)).toEqual({ v: 1, kind: 'text', text: '你好' })
    expect(decodeAppPayload('{"hello":"world"}')).toEqual({ v: 1, kind: 'text', text: '{"hello":"world"}' })
  })

  it('AES-GCM 附件往返，密钥每次不同', async () => {
    const plain = new Uint8Array([9, 8, 7, 6])
    const first = await encryptBytes(plain)
    const second = await encryptBytes(plain)
    expect(first.key).not.toBe(second.key)
    expect(first.iv).not.toBe(second.iv)
    expect(first.cipher).not.toEqual(second.cipher)
    await expect(decryptBytes(first.cipher, first.key, first.iv)).resolves.toEqual(plain)
  })

  it('加密文件名是随机 .bin，MIME 为 octet-stream', async () => {
    const sealed = await encryptFileBytes(new File([new Uint8Array([1, 2, 3])], '照片.jpg', { type: 'image/jpeg' }))
    expect(sealed.cipher.type).toBe('application/octet-stream')
    expect(sealed.cipher.name.endsWith('.bin')).toBe(true)
    expect(sealed.cipher.name.includes('照片')).toBe(false)
    expect(sealed.object.mime).toBe('image/jpeg')
  })

  it('接收端按 kind 生成本地图片气泡，去掉会同步的 customElem', async () => {
    const plain = new Uint8Array([4, 5, 6])
    const sealed = await encryptBytes(plain)
    const object: EncryptedObject = {
      url: 'https://oss.test/a.bin',
      size: sealed.cipher.byteLength,
      mime: 'image/jpeg',
      key: sealed.key,
      iv: sealed.iv,
    }
    vi.stubGlobal(
      'fetch',
      vi.fn(async () => ({
        ok: true,
        arrayBuffer: async () => sealed.cipher.buffer.slice(sealed.cipher.byteOffset, sealed.cipher.byteOffset + sealed.cipher.byteLength),
      })),
    )
    const raw = {
      clientMsgID: 'm1',
      contentType: 110,
      customElem: { data: '{"businessKey":"e2ee_message"}', description: '', extension: '' },
      CustomElem: { Data: 'cipher' },
    } as unknown as MessageItem
    const item = await materializeAppPayload(raw, { v: 1, kind: 'image', object, width: 10, height: 8 })
    expect(item.contentType).toBe(102)
    expect(item.content.startsWith('blob:')).toBe(true)
    expect(item.customElem).toBeUndefined()
    expect((item as MessageItem & { CustomElem?: unknown }).CustomElem).toBeUndefined()
    expect(item.pictureElem?.sourcePicture?.url).toBe(item.content)
  })

  it('附件解密失败时占位无法解密，不把密文当正文', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => ({ ok: false })))
    const item = await materializeAppPayload(
      { clientMsgID: 'm2', contentType: 110, content: 'cHJvdG8=' } as MessageItem,
      {
        v: 1,
        kind: 'file',
        fileName: '合同.pdf',
        object: { url: 'https://oss.test/x.bin', size: 8, mime: 'application/pdf', key: 'YQ==', iv: 'Yg==' },
      },
    )
    expect(item.contentType).toBe(101)
    expect(item.content).toBe('无法解密')
    expect(item.content).not.toContain('cHJvdG8=')
  })

  it('转发描述只收集附件对象，不含明文文件名到对象存储字段', () => {
    const object: EncryptedObject = {
      url: 'https://oss.test/random.bin',
      size: 4,
      mime: 'image/jpeg',
      key: 'k',
      iv: 'i',
    }
    expect(collectEncryptedObjects({ v: 1, kind: 'image', object, width: 1, height: 1 })).toEqual([object])
    expect(collectEncryptedObjects({ v: 1, kind: 'text', text: '你好' })).toEqual([])
  })
})
