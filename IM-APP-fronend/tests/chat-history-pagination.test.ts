import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import type { MessageItem } from 'openim-uniapp-polyfill'
import type { ChatMessage, Conversation } from '@/types'

const mocks = vi.hoisted(() => ({
  platform: 'ios',
  history: vi.fn(),
  conversations: vi.fn(),
  events: new Map<string, (data: unknown) => void>(),
}))

vi.mock('openim-uniapp-polyfill', async () => ({
  ...(await import('../node_modules/openim-uniapp-polyfill/src/types/enum')),
  default: {
    asyncApi: vi.fn(), uuid: () => 'history-test',
    subscribe: (event: string, handler: (data: unknown) => void) => mocks.events.set(event, handler),
    unsubscribe: (event: string) => mocks.events.delete(event),
  },
}))
vi.mock('@/utils/openim', async (original) => ({
  ...(await original<typeof import('@/utils/openim')>()),
  getHistoryMessages: mocks.history,
  getConversationList: mocks.conversations,
  markConversationRead: vi.fn(async () => {}),
}))
vi.mock('@/utils/platform', () => ({
  isApp: () => mocks.platform !== 'h5',
  isAndroid: () => mocks.platform === 'android',
  isH5: () => mocks.platform === 'h5',
}))
vi.mock('@/utils/request', () => ({ getToken: () => '' }))
vi.mock('@/api/contact', () => ({ fetchBlacklist: vi.fn(async () => ({ items: [] })) }))
vi.mock('@/stores/contact', () => ({ useContactStore: () => ({ remarkByUserId: {}, remarkOf: () => '' }) }))
vi.mock('@/stores/chatSettings', () => ({ useChatSettingsStore: () => ({ noDisturb: true }) }))
vi.mock('@/utils/notify', () => ({ playMessageSound: vi.fn(), vibrateShort: vi.fn() }))

import { IMEvents } from 'openim-uniapp-polyfill'
import { useChatStore } from '@/stores/chat'
import { groupRetention } from '@/utils/groupRetention'
import { MESSAGE_WINDOW_SIZE } from '@/constants/chat'

const conversationId = 'sg_11111111111141118111111111111111'
let store: ReturnType<typeof useChatStore>

function rawMessage(index: number): MessageItem {
  return {
    clientMsgID: `msg-${index}`, contentType: 101, sessionType: 3,
    sendID: 'peer', recvID: 'me', groupID: conversationId.slice(3),
    sendTime: 1792843200000 + index, textElem: { content: `message ${index}` },
  } as MessageItem
}

function seedHistory(count: number) {
  store.messagesMap[conversationId] = Array.from({ length: count }, (_, index): ChatMessage => ({
    id: `msg-${index}`, conversationId, senderId: 'peer', type: 'text',
    content: `message ${index}`, createdAt: '2026-10-24T12:00:00Z', status: 'sent',
  }))
  store.historyEnd[conversationId] = false
}

function historyPage(start: number, isEnd = false, count = 20) {
  return { messageList: Array.from({ length: count }, (_, i) => rawMessage(start + i)), isEnd }
}

beforeEach(() => {
  vi.useFakeTimers()
  vi.clearAllMocks()
  mocks.events.clear()
  mocks.history.mockReset()
  mocks.conversations.mockReset().mockResolvedValue([])
  vi.stubGlobal('uni', { getStorageSync: () => '', setStorageSync: vi.fn() })
  setActivePinia(createPinia())
  groupRetention.setOwner('')
  store = useChatStore()
  store.conversations = [{ id: conversationId, type: 'group', title: 'test', avatar: '',
    lastMessage: '', lastMessageAt: '2026-10-24T12:00:00Z', unreadCount: 0 } as Conversation]
  store.setActiveConversation(conversationId)
})

afterEach(() => {
  store.reset()
  vi.clearAllTimers()
  vi.useRealTimers()
  vi.unstubAllGlobals()
})

describe.each(['ios', 'android', 'h5'])('历史持续翻页（%s）', (platform) => {
  beforeEach(() => { mocks.platform = platform })

  it('翻页请求期间收到的新消息不能被旧列表覆盖', async () => {
    seedHistory(100)
    let finish!: (value: ReturnType<typeof historyPage>) => void
    mocks.history.mockImplementationOnce(() => new Promise((resolve) => { finish = resolve }))
    const pending = store.loadMoreMessages(conversationId)
    store.subscribeRealtime()
    mocks.events.get(IMEvents.OnRecvNewMessage)!({ data: rawMessage(100) })
    finish(historyPage(-20))
    await pending
    expect(store.messagesMap[conversationId]).toHaveLength(121)
    expect(store.messagesMap[conversationId].some(m => m.id === 'msg-100')).toBe(true)
  })

  it('刷新等待会话资料期间，新翻出的历史不能被覆盖', async () => {
    seedHistory(100)
    store.messagesMap[conversationId].forEach((m, i) => { m.createdAt = new Date(1792843200000 + i).toISOString() })
    let finish!: (value: []) => void
    mocks.conversations.mockImplementationOnce(() => new Promise((resolve) => { finish = resolve }))
    mocks.history.mockResolvedValueOnce(historyPage(80)).mockResolvedValueOnce(historyPage(-20))
    const pending = store.loadMessages(conversationId)
    await vi.waitFor(() => expect(finish).toBeTypeOf('function'))
    await store.loadMoreMessages(conversationId)
    finish([])
    await pending
    expect(store.messagesMap[conversationId]).toHaveLength(120)
    expect(store.messagesMap[conversationId][0].id).toBe('msg--20')
  })

  it('刷新最近一页时保留其他成员已经翻出的历史，仍可继续翻页', async () => {
    seedHistory(800)
    store.messagesMap[conversationId].forEach((m, i) => {
      m.senderId = i % 2 ? 'member-a' : 'member-b'
      m.createdAt = new Date(1792843200000 + i).toISOString()
    })
    mocks.history.mockResolvedValueOnce(historyPage(780))
    await store.loadMessages(conversationId)
    expect(store.messagesMap[conversationId]).toHaveLength(800)
    expect(store.messagesMap[conversationId][0].id).toBe('msg-0')
    expect(store.messagesMap[conversationId].filter(m => m.senderId === 'member-b')).toHaveLength(390)
    mocks.history.mockResolvedValueOnce(historyPage(-20))
    await store.loadMoreMessages(conversationId)
    expect(mocks.history).toHaveBeenLastCalledWith(conversationId, 20, 'msg-0')
    expect(store.messagesMap[conversationId]).toHaveLength(820)
  })

  it('刷新不恢复最近一页中已经被 SDK 删除的消息', async () => {
    seedHistory(30)
    store.messagesMap[conversationId].forEach((m, i) => {
      m.createdAt = new Date(1792843200000 + i).toISOString()
    })
    const page = historyPage(10)
    page.messageList = page.messageList.filter(m => m.clientMsgID !== 'msg-15')
    mocks.history.mockResolvedValueOnce(page)
    await store.loadMessages(conversationId)
    expect(store.messagesMap[conversationId]).toHaveLength(29)
    expect(store.messagesMap[conversationId].some(m => m.id === 'msg-15')).toBe(false)
  })

  it.each([400, 800, 1200])('已有 %i 条消息后仍按最早消息继续翻页', async (count) => {
    seedHistory(count)
    mocks.history.mockResolvedValueOnce(historyPage(-20)).mockResolvedValueOnce(historyPage(-40))
    expect(await store.loadMoreMessages(conversationId)).toBe(true)
    expect(await store.loadMoreMessages(conversationId)).toBe(true)
    expect(mocks.history.mock.calls).toEqual([
      [conversationId, 20, 'msg-0'], [conversationId, 20, 'msg--20'],
    ])
    expect(store.messagesMap[conversationId]).toHaveLength(count + 40)
    expect(store.messagesMap[conversationId][0].id).toBe('msg--40')
    expect(store.messagesMap[conversationId].at(-1)?.id).toBe(`msg-${count - 1}`)
    expect(store.historyEnd[conversationId]).toBe(false)
  })

  it('SDK 返回历史结束后才停止继续请求', async () => {
    seedHistory(800)
    mocks.history.mockResolvedValueOnce(historyPage(-20, true))
    expect(await store.loadMoreMessages(conversationId)).toBe(true)
    expect(await store.loadMoreMessages(conversationId)).toBe(false)
    expect(mocks.history).toHaveBeenCalledTimes(1)
    expect(store.messagesMap[conversationId]).toHaveLength(820)
    expect(store.historyEnd[conversationId]).toBe(true)
  })

  it('能定位超过旧页数上限的搜索结果，并保留连续历史', async () => {
    seedHistory(20)
    for (let page = 1; page <= 21; page++) {
      const older = historyPage(-50 * page, page === 21, 50)
      if (platform === 'h5') older.messageList.reverse()
      mocks.history.mockResolvedValueOnce(older)
    }

    expect(await store.locateMessage(conversationId, 'msg--1025')).toBe(true)
    expect(mocks.history).toHaveBeenCalledTimes(21)
    expect(mocks.history).toHaveBeenLastCalledWith(conversationId, 50, 'msg--1000')
    expect(store.messagesMap[conversationId]).toHaveLength(1070)
    expect(store.messagesMap[conversationId][25].id).toBe('msg--1025')
    expect(store.getRawMessage('msg--1025')?.clientMsgID).toBe('msg--1025')
    expect(store.historyEnd[conversationId]).toBe(true)
  })

  it('SDK 重复返回同一游标时结束定位，不往会话追加部分结果', async () => {
    seedHistory(20)
    mocks.history.mockResolvedValue(historyPage(-20))

    expect(await store.locateMessage(conversationId, 'missing')).toBe(false)
    expect(mocks.history).toHaveBeenCalledTimes(2)
    expect(store.messagesMap[conversationId]).toHaveLength(20)
  })

  it('退出会话后丢弃在途的定位结果', async () => {
    seedHistory(20)
    let finish!: (value: ReturnType<typeof historyPage>) => void
    mocks.history.mockImplementationOnce(() => new Promise((resolve) => { finish = resolve }))
    let cancelled = false
    const pending = store.locateMessage(conversationId, 'msg--10', () => cancelled)
    cancelled = true
    finish(historyPage(-20))

    expect(await pending).toBe(false)
    expect(mocks.history).toHaveBeenCalledTimes(1)
    expect(store.messagesMap[conversationId]).toHaveLength(20)
    expect(store.getRawMessage('msg--10')).toBeUndefined()
  })

  it('翻过 400 条后收到新消息，保留正在看的旧消息及其原始数据', async () => {
    seedHistory(800)
    mocks.history.mockResolvedValueOnce(historyPage(-20))
    await store.loadMoreMessages(conversationId)
    store.subscribeRealtime()
    const raw = rawMessage(800)
    const incoming = platform === 'h5' ? raw : Object.freeze({
      ClientMsgID: raw.clientMsgID, ContentType: 101, SessionType: 3,
      GroupID: raw.groupID, SendID: 'peer', RecvID: 'me', SendTime: raw.sendTime,
      TextElem: Object.freeze({ Content: 'message 800' }),
    })
    mocks.events.get(IMEvents.OnRecvNewMessage)!({ data: incoming })
    expect(store.messagesMap[conversationId]).toHaveLength(821)
    expect(store.messagesMap[conversationId][0].id).toBe('msg--20')
    expect(store.messagesMap[conversationId].at(-1)?.id).toBe('msg-800')
    expect(store.getRawMessage('msg--20')).toBeDefined()
    expect(store.historyEnd[conversationId]).toBe(false)
  })

  it('离开会话后仍可回收内存，返回会话后可以再次翻页', async () => {
    seedHistory(800)
    store.trimConversationMemory(conversationId)
    expect(store.messagesMap[conversationId]).toHaveLength(MESSAGE_WINDOW_SIZE)
    expect(store.historyEnd[conversationId]).toBe(false)
    mocks.history.mockResolvedValueOnce(historyPage(580))
    expect(await store.loadMoreMessages(conversationId)).toBe(true)
    expect(mocks.history).toHaveBeenCalledWith(conversationId, 20, 'msg-600')
    expect(store.messagesMap[conversationId][0].id).toBe('msg-580')
  })
})
