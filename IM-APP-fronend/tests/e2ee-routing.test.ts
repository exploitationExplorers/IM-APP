import { afterEach, describe, expect, it, vi } from 'vitest'
import { webcrypto } from 'node:crypto'

const mocks = vi.hoisted(() => ({ request: vi.fn(), createWebDevice: vi.fn() }))

vi.mock('@/utils/request', () => ({
  ApiRequestError: class ApiRequestError extends Error {
    constructor(message: string, readonly statusCode: number, readonly apiCode?: number) {
      super(message)
    }
  },
  getToken: () => 'test-token',
  request: mocks.request,
}))

vi.mock('@/utils/platform', () => ({ isApp: () => false }))
vi.mock('@/utils/e2ee-web-device', () => ({
  createWebDevice: mocks.createWebDevice,
  loadWebDevice: vi.fn(),
  signWebDevicePayload: vi.fn(),
  loadWebE2EEState: vi.fn(),
  saveWebE2EEState: vi.fn(),
}))

import { ApiRequestError } from '@/utils/request'
import { appendMissingE2EEMessage, handshakeYieldsToPeer, isE2EEConflictError, isE2EEMessage, isE2EEWelcomeMessage, PEER_HANDSHAKE_MESSAGE, pilotStatus, resolveIncomingMessage, verifyClaimedKeyPackage } from '@/utils/e2ee'

afterEach(() => {
  vi.unstubAllGlobals()
  vi.clearAllMocks()
})

describe('E2EE H5 routing', () => {
  it.each([
    { customElem: { data: '{"businessKey":"e2ee_message"}' } },
    { CustomElem: { Data: '{"businessKey":"e2ee_welcome"}' } },
  ])('识别 OpenIM 自定义消息包装中的 E2EE 标记 %#', message => {
    expect(isE2EEMessage(message)).toBe(true)
  })

  it('只把 e2ee_welcome 识别为握手控制消息', () => {
    expect(isE2EEWelcomeMessage({ customElem: { data: '{"businessKey":"e2ee_welcome"}' } })).toBe(true)
    expect(isE2EEWelcomeMessage({ customElem: { data: '{"businessKey":"e2ee_message"}' } })).toBe(false)
  })

  it('把会话 latestMsg 里缺失的 E2EE 消息补进历史，避免握手 Welcome 签不上', () => {
    const history = [{ clientMsgID: 'plain-1', contentType: 101, content: '111' }] as never
    const welcome = { clientMsgID: 'welcome-1', customElem: { data: '{"businessKey":"e2ee_welcome"}' } } as never
    expect(appendMissingE2EEMessage(history, welcome).map((item) => item.clientMsgID)).toEqual(['plain-1', 'welcome-1'])
    expect(appendMissingE2EEMessage([welcome], welcome)).toHaveLength(1)
    expect(appendMissingE2EEMessage(history, { clientMsgID: 'plain-2', contentType: 101, content: '222' } as never)).toEqual(history)
  })

  it('旧服务器明确缺少试点路由时保留普通消息路径', async () => {
    vi.stubGlobal('indexedDB', {})
    mocks.request.mockRejectedValue(new ApiRequestError('请求失败(404)', 404, -1))

    await expect(pilotStatus()).resolves.toEqual({ enrolled: false, deviceReady: false, conversations: false })
  })

  it('试点状态服务故障时失败关闭，不报告为未加入试点', async () => {
    vi.stubGlobal('indexedDB', {})
    mocks.request.mockRejectedValue(new ApiRequestError('请求失败(503)', 503, 1))

    await expect(pilotStatus()).rejects.toThrow('请求失败(503)')
  })

  it('服务端明确返回未加入试点时不启用加密', async () => {
    vi.stubGlobal('indexedDB', {})
    mocks.request.mockRejectedValue(new ApiRequestError('加密试点未开放', 404, 1))

    await expect(pilotStatus()).resolves.toEqual({ enrolled: false, deviceReady: false, conversations: false })
  })

  it('校验对端设备签名绑定的 MLS KeyPackage，并拒绝被替换的数据', async () => {
    vi.stubGlobal('crypto', webcrypto as unknown as Crypto)
    const peerUserId = '22222222-2222-4222-8222-222222222222'
    const deviceId = '33333333-3333-4333-8333-333333333333'
    const keyPair = await webcrypto.subtle.generateKey({ name: 'ECDSA', namedCurve: 'P-256' }, true, ['sign', 'verify'])
    const publicKey = new Uint8Array(await webcrypto.subtle.exportKey('raw', keyPair.publicKey))
    const keyPackage = new TextEncoder().encode('signed MLS key package')
    const encode = (bytes: Uint8Array) => btoa(String.fromCharCode(...bytes))
    const digest = Array.from(new Uint8Array(await webcrypto.subtle.digest('SHA-256', keyPackage)), byte => byte.toString(16).padStart(2, '0')).join('')
    const expiresAt = Math.floor(Date.now() / 1000) + 3600
    const payload = new TextEncoder().encode(JSON.stringify([
      'im-app:e2ee:mls-package-upload:v1', peerUserId, deviceId, digest, String(expiresAt),
    ]))
    const signature = new Uint8Array(await webcrypto.subtle.sign({ name: 'ECDSA', hash: 'SHA-256' }, keyPair.privateKey, payload))
    const peer = { deviceId, publicKey: encode(publicKey), fingerprint: '', status: 'active' }
    const claimed = {
      userId: peerUserId, deviceId, devicePublicKey: encode(publicKey), keyPackage: encode(keyPackage), expiresAt,
      signature: encode(signature),
    }

    await expect(verifyClaimedKeyPackage(peerUserId, peer, claimed)).resolves.toEqual(keyPackage)
    await expect(verifyClaimedKeyPackage(peerUserId, peer, { ...claimed, keyPackage: encode(new TextEncoder().encode('substituted')) }))
      .rejects.toThrow('对方加密密钥包签名验证失败')
  })

  it('拒绝与 Welcome 不匹配的服务端提案，且不创建本地设备状态', async () => {
    const userId = '11111111-1111-4111-8111-111111111111'
    const peerUserId = '22222222-2222-4222-8222-222222222222'
    const conversationId = `si_${userId.replace(/-/g, '')}_${peerUserId.replace(/-/g, '')}`
    mocks.request.mockResolvedValue({
      proposalId: '33333333-3333-4333-8333-333333333333',
      conversationId,
      peerUserId,
      transcriptHash: 'a'.repeat(64),
      policyRevision: 1,
      signingPayload: '',
      status: 'pending',
    })
    const message = {
      sendID: peerUserId.replace(/-/g, ''),
      recvID: userId.replace(/-/g, ''),
      conversationID: conversationId,
      customElem: { data: JSON.stringify({
        businessKey: 'e2ee_welcome',
        version: 1,
        conversationId,
        peerUserId: userId,
        proposalId: '44444444-4444-4444-8444-444444444444',
        transcriptHash: 'a'.repeat(64),
        policyRevision: 1,
        groupId: 'AQID',
        welcome: 'AQID',
      }) },
    }

    await expect(resolveIncomingMessage(userId, message as never)).rejects.toThrow('加密 Welcome 与服务端会话提案不匹配')
    expect(mocks.createWebDevice).not.toHaveBeenCalled()
  })

  it('用户 ID 较大的一方先等对方 Welcome，避免同时各建一套会话', () => {
    const low = '11111111-1111-4111-8111-111111111111'
    const high = '22222222-2222-4222-8222-222222222222'
    expect(handshakeYieldsToPeer(high, low)).toBe(true)
    expect(handshakeYieldsToPeer(low, high)).toBe(false)
  })

  it('只把提案冲突的 409 当成握手重试，不把其它错误当成可重试', () => {
    expect(isE2EEConflictError(new ApiRequestError('加密会话状态已变化，请重新核对设备', 409, 1))).toBe(true)
    expect(isE2EEConflictError(new ApiRequestError('对方设备暂无可用加密密钥包', 409, 1))).toBe(true)
    expect(isE2EEConflictError(new ApiRequestError(PEER_HANDSHAKE_MESSAGE, 503, 1))).toBe(false)
    expect(isE2EEConflictError(new Error(PEER_HANDSHAKE_MESSAGE))).toBe(false)
  })
})
