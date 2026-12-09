import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { MessageStatus, MessageType, SessionType } from 'openim-uniapp-polyfill'

const mocks = vi.hoisted(() => ({
  asyncApi: vi.fn(),
  encryptText: vi.fn(),
  ensureConversation: vi.fn(),
  waitForActive: vi.fn(),
  markBootstrapSent: vi.fn(),
  pilotStatus: vi.fn(),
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
    ensureConversation: mocks.ensureConversation,
    waitForActive: mocks.waitForActive,
    markBootstrapSent: mocks.markBootstrapSent,
    pilotStatus: mocks.pilotStatus,
  }
})

import { IMMethods } from 'openim-uniapp-polyfill'
import { imUserId, sendTextMessage } from '@/utils/openim'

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
  mocks.pilotStatus.mockResolvedValue({ enrolled: true, deviceReady: true, conversations: true })
  mocks.ensureConversation.mockResolvedValue({
    handle: { record: { conversationId, bootstrapSent: true, proposalId: '38f7ccc9-0000-4000-8000-000000000001' } },
  })
  mocks.waitForActive.mockResolvedValue(undefined)
  mocks.encryptText.mockImplementation(async (_handle: unknown, messageId: string) => ({
    ...envelope,
    messageId,
  }))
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
})
