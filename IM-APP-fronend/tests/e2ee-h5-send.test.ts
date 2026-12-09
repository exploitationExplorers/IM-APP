import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { webcrypto } from 'node:crypto'
import { MessageStatus, MessageType, SessionType } from 'openim-uniapp-polyfill'

const mocks = vi.hoisted(() => ({
  asyncApi: vi.fn(),
  encryptText: vi.fn(),
  encryptPayload: vi.fn(),
  ensureConversation: vi.fn(),
  hasKnownE2EEConversation: vi.fn(),
  waitForActive: vi.fn(),
  markBootstrapSent: vi.fn(),
  pilotStatus: vi.fn(),
  uploadVoiceViaApi: vi.fn(),
}))

vi.mock('openim-uniapp-polyfill', async () => ({
  ...(await import('../node_modules/openim-uniapp-polyfill/src/types/enum')),
  default: {
    asyncApi: mocks.asyncApi,
    uuid: () => 'operation-test',
    subscribe: vi.fn(),
    unsubscribe: vi.fn(),
  },
}))
vi.mock('@/utils/platform', () => ({
  isApp: () => false,
  isAppPlatform: () => false,
  isAndroid: () => false,
}))
vi.mock('@/api/im', () => ({ reportSendFailure: vi.fn() }))
vi.mock('@/api/forward', () => ({ preserveForwardMedia: vi.fn() }))
vi.mock('@/api/groupRetention', () => ({ fetchGroupRetentionStates: vi.fn() }))
vi.mock('@/utils/request', () => ({ getToken: () => 'test-token' }))
vi.mock('@/stores/contact', () => ({ useContactStore: vi.fn() }))
vi.mock('@/utils/e2ee', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/utils/e2ee')>()
  return {
    ...actual,
    encryptText: mocks.encryptText,
    encryptPayload: mocks.encryptPayload,
    ensureConversation: mocks.ensureConversation,
    hasKnownE2EEConversation: mocks.hasKnownE2EEConversation,
    waitForActive: mocks.waitForActive,
    markBootstrapSent: mocks.markBootstrapSent,
    pilotStatus: mocks.pilotStatus,
  }
})
vi.mock('@/utils/mediaApi', () => ({
  uploadVoiceViaApi: mocks.uploadVoiceViaApi,
}))
vi.mock('@/utils/file-upload', () => ({
  prepareImageFile: async (file: File) => file,
}))

import { IMMethods } from 'openim-uniapp-polyfill'
import { buildMessageMenuItems } from '@/composables/chatMessageActions/buildMenuItems'
import {
  imUserId,
  sendFileMessage,
  sendForwardMessage,
  sendImageMessage,
  sendImageUrlMessage,
  sendQuoteMessage,
  sendTextMessage,
  sendVideoMessage,
  sendVoiceMessage,
  toChatMessage,
} from '@/utils/openim'

const self = 'a1e10e286ac4411c8ff5bfab0b59f292'
const peer = '2c838f377cab4039bbc5e6d2e8c1a2e9'
const conversationId = `si_${peer}_${self}`
const target = {
  conversationId,
  sessionType: SessionType.Single,
  groupId: '',
  recvId: peer,
}
const envelope = {
  businessKey: 'e2ee_message',
  version: 1,
  conversationId,
  messageId: 'wasm-client-1',
  senderDeviceId: 'device-1',
  transcriptHash: 'a'.repeat(64),
  policyRevision: 1,
  protocolMessage: 'cHJvdG8=',
}

beforeEach(() => {
  vi.clearAllMocks()
  imUserId.value = self
  mocks.hasKnownE2EEConversation.mockResolvedValue(false)
  mocks.pilotStatus.mockResolvedValue({ enrolled: true, deviceReady: true, conversations: true })
  mocks.ensureConversation.mockResolvedValue({
    handle: { record: { conversationId, bootstrapSent: true, proposalId: '38f7ccc9-0000-4000-8000-000000000001' } },
  })
  mocks.waitForActive.mockResolvedValue(undefined)
  mocks.encryptText.mockImplementation(async (_handle: unknown, messageId: string) => ({
    ...envelope,
    messageId,
  }))
  mocks.encryptPayload.mockImplementation(async (_handle: unknown, messageId: string) => ({
    ...envelope,
    messageId,
  }))
  mocks.uploadVoiceViaApi.mockResolvedValue({ url: 'https://oss.test/transcoded.m4a', size: 12, format: 'm4a' })
  vi.stubGlobal('crypto', webcrypto as unknown as Crypto)
  vi.stubGlobal('uni', {
    getImageInfo: (opt: { success: (info: { width: number; height: number }) => void }) => {
      opt.success({ width: 12, height: 8 })
    },
    getSystemInfoSync: () => ({ uniPlatform: 'web' }),
  })
  if (typeof URL.createObjectURL !== 'function') {
    Object.defineProperty(URL, 'createObjectURL', { configurable: true, value: () => 'blob:e2ee-local' })
  }
  vi.stubGlobal(
    'fetch',
    vi.fn(async (input: RequestInfo) => {
      const href = String(input)
      const type = href.includes('video')
        ? 'video/mp4'
        : href.includes('voice') || href.includes('audio')
          ? 'audio/webm'
          : href.includes('file')
            ? 'application/pdf'
            : 'image/jpeg'
      const bytes = new Uint8Array([1, 2, 3, 4])
      return {
        ok: true,
        blob: async () => new Blob([bytes], { type }),
        arrayBuffer: async () => bytes.buffer.slice(bytes.byteOffset, bytes.byteOffset + bytes.byteLength),
      }
    }),
  )
  mocks.asyncApi.mockImplementation((method: unknown, _id: string, params: unknown) => {
    if (method === IMMethods.CreateCustomMessage) {
      return Promise.resolve({
        clientMsgID: 'wasm-client-1',
        contentType: MessageType.CustomMessage,
        status: MessageStatus.Sending,
        customElem: { data: '{}', description: '', extension: '' },
        _wasmRef: true,
      })
    }
    if (method === IMMethods.UploadFile) {
      const file = (params as { name?: string; file?: File }).file
      return Promise.resolve({
        url: `https://oss.test/${(params as { name?: string }).name || file?.name || 'cipher.bin'}`,
      })
    }
    if (method === IMMethods.SendMessage) {
      const message = (params as { message: Record<string, unknown> }).message
      return Promise.resolve({
        ...message,
        status: MessageStatus.Succeed,
        serverMsgID: 'server-1',
      })
    }
    return Promise.resolve({ clientMsgID: 'text', contentType: 101, status: MessageStatus.Succeed })
  })
})

afterEach(() => {
  imUserId.value = ''
  vi.unstubAllGlobals()
})

describe('H5 E2EE ciphertext send', () => {
  it('发给 OpenIM 的 customElem 只有 data/description/extension，且 clientMsgID 与密文 messageId 一致', async () => {
    let createCount = 0
    mocks.asyncApi.mockImplementation((method: unknown, _id: string, params: unknown) => {
      if (method === IMMethods.CreateCustomMessage) {
        createCount += 1
        const data = (params as { data?: string }).data || '{}'
        return Promise.resolve({
          clientMsgID: createCount === 1 ? 'wasm-client-1' : 'wasm-client-2',
          contentType: MessageType.CustomMessage,
          status: MessageStatus.Sending,
          customElem: { data, description: '', extension: '' },
        })
      }
      if (method === IMMethods.SendMessage) {
        const message = (params as { message: Record<string, unknown> }).message
        return Promise.resolve({
          ...message,
          status: MessageStatus.Succeed,
          serverMsgID: 'server-1',
        })
      }
      return Promise.resolve({})
    })

    await sendTextMessage(target, '加密测试')

    const sendCall = mocks.asyncApi.mock.calls.find((call) => call[0] === IMMethods.SendMessage)
    expect(sendCall).toBeTruthy()
    const sent = (sendCall?.[2] as { message: { clientMsgID: string; customElem: Record<string, unknown> } }).message
    expect(sent.clientMsgID).toBe('wasm-client-1')
    expect(Object.keys(sent.customElem).sort()).toEqual(['data', 'description', 'extension'])
    const payload = JSON.parse(String(sent.customElem.data))
    expect(payload.businessKey).toBe('e2ee_message')
    expect(payload.messageId).toBe('wasm-client-1')
    expect(JSON.parse(JSON.stringify(sent.customElem))).toEqual({
      data: sent.customElem.data,
      description: '',
      extension: '',
    })
  })

  it('SendMessage 只回 PascalCase clientMsgID 时仍视为发送成功', async () => {
    mocks.asyncApi.mockImplementation((method: unknown, _id: string, params: unknown) => {
      if (method === IMMethods.CreateCustomMessage) {
        return Promise.resolve({
          clientMsgID: 'wasm-client-1',
          contentType: MessageType.CustomMessage,
          customElem: { data: '{}' },
        })
      }
      if (method === IMMethods.SendMessage) {
        const message = (params as { message: { clientMsgID?: string } }).message
        return Promise.resolve({
          ClientMsgID: message.clientMsgID,
          Status: MessageStatus.Succeed,
          ServerMsgID: 'server-1',
        })
      }
      return Promise.resolve({})
    })

    await expect(sendTextMessage(target, '加密测试')).resolves.toMatchObject({
      clientMsgID: 'wasm-client-1',
      contentType: MessageType.TextMessage,
      content: '加密测试',
    })
  })

  function sentMessage() {
    const sendCall = mocks.asyncApi.mock.calls.find((call) => call[0] === IMMethods.SendMessage)
    return (sendCall?.[2] as { message: { clientMsgID: string; customElem: { data: string }; contentType: number } }).message
  }

  function called(method: unknown) {
    return mocks.asyncApi.mock.calls.some((call) => call[0] === method)
  }

  it('已建立的加密会话暂停后，在发明文或上传附件之前阻止发送', async () => {
    mocks.pilotStatus.mockResolvedValue({ enrolled: false, deviceReady: false, conversations: false })
    mocks.hasKnownE2EEConversation.mockResolvedValue(true)
    await expect(sendTextMessage(target, '暂停时的内容')).rejects.toThrow('此加密会话的发送已暂停')
    await expect(sendImageMessage(target, 'https://cdn.test/photo.jpg')).rejects.toThrow('此加密会话的发送已暂停')
    await expect(sendVoiceMessage(target, 'https://cdn.test/voice.webm', 2)).rejects.toThrow('此加密会话的发送已暂停')
    expect(mocks.asyncApi).not.toHaveBeenCalled()
    expect(mocks.uploadVoiceViaApi).not.toHaveBeenCalled()
  })

  it('加密图片仅保留本地保存和加密转发等操作', async () => {
    const sent = await sendImageMessage(target, 'https://cdn.test/photo.jpg')
    const message = toChatMessage(sent)
    expect(message.encrypted).toBe(true)
    const menu = (encrypted: boolean) => buildMessageMenuItems({
      message: { ...message, encrypted },
      mine: true,
      isGroup: false,
      canManage: false,
      canRevoke: true,
      senderInGroup: false,
      muted: false,
    }).map(item => item.key)
    expect(menu(true)).toEqual(expect.arrayContaining(['save', 'forward', 'quote']))
    for (const action of ['favorite', 'sticker', 'pin']) {
      expect(menu(true)).not.toContain(action)
      expect(menu(false)).toContain(action)
    }
  })

  it('未建立加密会话的普通联系人仍可收发文字', async () => {
    mocks.pilotStatus.mockResolvedValue({ enrolled: false, deviceReady: false, conversations: false })
    await sendTextMessage(target, '普通会话')
    expect(called(IMMethods.CreateTextMessage)).toBe(true)
    expect(called(IMMethods.SendMessage)).toBe(true)
    expect(mocks.encryptText).not.toHaveBeenCalled()
  })

  it('加密单聊发图走密文 110，不走 CreateImageMessageByURL', async () => {
    await sendImageMessage(target, 'https://cdn.test/photo.jpg')
    expect(called(IMMethods.CreateImageMessageByURL)).toBe(false)
    expect(called(IMMethods.UploadFile)).toBe(true)
    const upload = mocks.asyncApi.mock.calls.find((call) => call[0] === IMMethods.UploadFile)?.[2] as {
      name: string
      contentType: string
    }
    expect(upload.contentType).toBe('application/octet-stream')
    expect(upload.name.endsWith('.bin')).toBe(true)
    expect(mocks.encryptPayload).toHaveBeenCalled()
    const payload = mocks.encryptPayload.mock.calls[0]?.[2] as { kind: string }
    expect(payload.kind).toBe('image')
    const sent = sentMessage()
    expect(JSON.parse(sent.customElem.data).businessKey).toBe('e2ee_message')
  })

  it('加密单聊发视频走密文，不走 CreateVideoMessageByURL', async () => {
    await sendVideoMessage(target, 'https://cdn.test/clip.video.mp4', 3, 'https://cdn.test/cover.jpg')
    expect(called(IMMethods.CreateVideoMessageByURL)).toBe(false)
    const payload = mocks.encryptPayload.mock.calls[0]?.[2] as { kind: string }
    expect(payload.kind).toBe('video')
    expect(JSON.parse(sentMessage().customElem.data).businessKey).toBe('e2ee_message')
  })

  it('加密语音不走服务端转码，也不回退明文 Sound URL', async () => {
    await sendVoiceMessage(target, 'https://cdn.test/voice.webm', 2)
    expect(mocks.uploadVoiceViaApi).not.toHaveBeenCalled()
    expect(called(IMMethods.CreateSoundMessageByURL)).toBe(false)
    const payload = mocks.encryptPayload.mock.calls[0]?.[2] as { kind: string; duration: number }
    expect(payload.kind).toBe('voice')
    expect(payload.duration).toBe(2)
  })

  it('加密会话不支持的语音格式直接失败，不回退明文', async () => {
    await expect(sendVoiceMessage(target, 'https://cdn.test/note.file.bin', 1)).rejects.toThrow('加密会话暂不支持这种语音')
    expect(mocks.uploadVoiceViaApi).not.toHaveBeenCalled()
    expect(called(IMMethods.CreateSoundMessageByURL)).toBe(false)
    expect(mocks.encryptPayload).not.toHaveBeenCalled()
  })

  it('加密单聊发文件走密文，不走 CreateFileMessageByURL', async () => {
    await sendFileMessage(target, 'https://cdn.test/doc.file.pdf', '合同.pdf')
    expect(called(IMMethods.CreateFileMessageByURL)).toBe(false)
    const payload = mocks.encryptPayload.mock.calls[0]?.[2] as { kind: string; fileName: string }
    expect(payload.kind).toBe('file')
    expect(payload.fileName).toBe('合同.pdf')
  })

  it('加密单聊引用不走 CreateQuoteMessage', async () => {
    await sendQuoteMessage(target, '回复你', {
      clientMsgID: 'src-1',
      contentType: MessageType.TextMessage,
      content: '原文',
      senderNickname: '测试',
    } as never)
    expect(called(IMMethods.CreateQuoteMessage)).toBe(false)
    const payload = mocks.encryptPayload.mock.calls[0]?.[2] as { kind: string; text: string }
    expect(payload.kind).toBe('quote')
    expect(payload.text).toBe('回复你')
  })

  it('转发到加密单聊按目标会话重新加密，不走 CreateForwardMessage', async () => {
    await sendForwardMessage(target, {
      clientMsgID: 'pic-1',
      contentType: MessageType.PictureMessage,
      pictureElem: {
        sourcePicture: { url: 'https://cdn.test/plain.jpg', width: 10, height: 6, type: 'image/jpeg' },
        snapshotPicture: { url: 'https://cdn.test/plain.jpg', width: 10, height: 6, type: 'image/jpeg' },
      },
    } as never)
    expect(called(IMMethods.CreateForwardMessage)).toBe(false)
    const payload = mocks.encryptPayload.mock.calls[0]?.[2] as { kind: string; object: { key: string; url: string } }
    expect(payload.kind).toBe('image')
    expect(payload.object.url).toContain('https://oss.test/')
    expect(payload.object.key).toBeTruthy()
  })

  it('收藏图片 URL 发到加密单聊也改走密文', async () => {
    await sendImageUrlMessage(target, 'https://cdn.test/saved.jpg', undefined, { width: 20, height: 10, type: 'image/jpeg' })
    expect(called(IMMethods.CreateImageMessageByURL)).toBe(false)
    const payload = mocks.encryptPayload.mock.calls[0]?.[2] as { kind: string }
    expect(payload.kind).toBe('image')
  })
})
