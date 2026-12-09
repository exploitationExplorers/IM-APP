import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { webcrypto } from 'node:crypto'

const mocks = vi.hoisted(() => ({ platform: 'ios', asyncApi: vi.fn(), loadWebE2EEState: vi.fn() }))
vi.mock('openim-uniapp-polyfill', async () => ({
  ...(await import('../node_modules/openim-uniapp-polyfill/src/types/enum')),
  default: { asyncApi: mocks.asyncApi, uuid: () => 'search-test', subscribe: vi.fn(), unsubscribe: vi.fn() },
}))
vi.mock('@/utils/platform', () => ({
  isApp: () => mocks.platform !== 'h5', isAndroid: () => mocks.platform === 'android',
}))
vi.mock('@/utils/request', () => ({ getToken: () => '' }))
vi.mock('@/stores/contact', () => ({ useContactStore: vi.fn() }))
vi.mock('@/utils/e2ee-web-device', () => ({ loadWebE2EEState: mocks.loadWebE2EEState }))

import { IMMethods } from 'openim-uniapp-polyfill'
let search: typeof import('@/utils/openim')
const conversationID = 'sg_search-test'

function message(index: number, content = '蛇') {
  const fields = { clientMsgID: `msg-${index}`, contentType: 101, sendTime: 1792843200000 - index, textElem: { content } }
  return mocks.platform === 'h5' ? fields : {
    ClientMsgID: fields.clientMsgID, ContentType: 101, SendTime: fields.sendTime, TextElem: { Content: content },
  }
}

beforeEach(async () => {
  vi.resetModules()
  vi.useFakeTimers()
  mocks.asyncApi.mockReset()
  mocks.loadWebE2EEState.mockReset()
  vi.stubGlobal('uni', { requireNativePlugin: () => ({ initSDK: vi.fn() }) })
  search = await import('@/utils/openim')
})

it('H5 搜索在本地密文历史中匹配当前账号已解密的文字和引用', async () => {
  mocks.platform = 'h5'
  vi.stubGlobal('indexedDB', {})
  vi.stubGlobal('crypto', webcrypto)
  const account = 'b17ee79d-4b9c-4882-a781-c957b7c8869c'
  const peer = '9c63936712374f5284cbee9ab84da695'
  search.imUserId.value = account.replaceAll('-', '')
  const conversation = `si_${peer}_${search.imUserId.value}`
  const otherConversation = `si_${peer}_00000000000000000000000000000000`
  const encrypted = (id: string, sendTime: number) => ({
    clientMsgID: id, sendTime, contentType: 110,
    customElem: { data: JSON.stringify({ businessKey: 'e2ee_message', messageId: id }) },
  })
  mocks.loadWebE2EEState.mockImplementation(async (userId, name) => userId === account && name === 'sessions' ? {
    own: {
      conversationId: conversation,
      seen: {
        text: '加密搜索测试 文字',
        quote: JSON.stringify({ v: 1, kind: 'quote', text: '加密搜索测试 引用', quoted: { kind: 'image' } }),
        deleted: '加密搜索测试 已删除',
      },
    },
    other: { conversationId: otherConversation, seen: { foreign: '加密搜索测试 其他会话' } },
  } : undefined)
  mocks.asyncApi.mockImplementation(async (method, _id, params) => {
    if (method === IMMethods.SearchLocalMessages) return { searchResultItems: [] }
    if (method === IMMethods.GetAdvancedHistoryMessageList) {
      expect(params).not.toHaveProperty('keywordList')
      return { messageList: [encrypted('text', 4), encrypted('quote', 3), encrypted('foreign', 2)], isEnd: true }
    }
    throw new Error(`Unexpected method: ${method}`)
  })
  const pending = search.searchConversationMessagesPage({ conversationID: conversation, keyword: '加密搜索测试' })
  await vi.advanceTimersByTimeAsync(1200)
  const result = await pending
  expect(result.messages.map((item) => [item.clientMsgID, search.messageSearchPreview(item)])).toEqual([
    ['text', '加密搜索测试 文字'], ['quote', '加密搜索测试 引用'],
  ])
  expect(mocks.loadWebE2EEState.mock.calls).toEqual([[account, 'sessions']])
  search.imUserId.value = '00000000000000000000000000000000'
  const switched = search.searchConversationMessagesPage({ conversationID: conversation, keyword: '加密搜索测试' })
  await vi.advanceTimersByTimeAsync(1200)
  expect((await switched).messages).toEqual([])
})
afterEach(() => { vi.clearAllTimers(); vi.useRealTimers(); vi.unstubAllGlobals() })

describe.each(['ios', 'android', 'h5'])('聊天搜索分页（%s）', (platform) => {
  beforeEach(() => { mocks.platform = platform })

  it('本地索引有 230 条命中时不能在前 100 条后提前结束', async () => {
    const all = Array.from({ length: 230 }, (_, i) => message(i))
    mocks.asyncApi.mockImplementation(async (method, _id, params) => {
      if (method === IMMethods.SearchLocalMessages) {
        const page = params.pageIndex - (platform === 'android' ? 0 : 1)
        return { SearchResultItems: [{ ConversationID: conversationID, MessageCount: all.length,
          MessageList: all.slice(page * params.count, (page + 1) * params.count) }] }
      }
      if (method === IMMethods.GetAdvancedHistoryMessageList) return { messageList: [], isEnd: true }
      throw new Error(`Unexpected method: ${method}`)
    })
    const results = await search.searchConversationMessages(conversationID, '蛇')
    expect(results).toHaveLength(230)
    expect(new Set(results.map((item) => item.clientMsgID)).size).toBe(230)
    expect(results.at(-1)?.clientMsgID).toBe('msg-229')
  })

  it('预热未完成且前 250 条无命中时，继续查到更早的消息', async () => {
    const all = Array.from({ length: 350 }, (_, i) => message(i, i === 280 ? '蛇' : '普通消息'))
    let finishWarm!: (value: unknown) => void
    let firstHistory = true
    mocks.asyncApi.mockImplementation(async (method, _id, params) => {
      if (method === IMMethods.SearchLocalMessages) return { searchResultItems: [] }
      if (method === IMMethods.GetAdvancedHistoryMessageList) {
        if (firstHistory) {
          firstHistory = false
          return new Promise((resolve) => { finishWarm = resolve })
        }
        const offset = params.startClientMsgID ? Number(params.startClientMsgID.slice(4)) + 1 : 0
        return { MessageList: all.slice(offset, offset + params.count), IsEnd: offset + params.count >= all.length }
      }
      throw new Error(`Unexpected method: ${method}`)
    })
    const pending = search.searchConversationMessagesPage({ conversationID, keyword: '蛇', continueOnEmpty: true })
    await vi.advanceTimersByTimeAsync(1200)
    const result = await pending
    finishWarm({ messageList: [], isEnd: true })
    expect(result.messages.map((item) => item.clientMsgID)).toEqual(['msg-280'])
  })
})
