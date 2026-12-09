<script setup lang="ts">
import { ref, computed, onMounted, watch, watchEffect } from 'vue'
import { onHide, onShow, onUnload } from '@dcloudio/uni-app'
import AppSearchBar from '@/components/AppSearchBar.vue'
import ConversationItem from '@/components/ConversationItem.vue'
import ImSwipeActionItem from '@/components/ImSwipeActionItem.vue'
import ImTabBar from '@/components/ImTabBar.vue'
import ImNotificationPermissionDialog from '@/components/ImNotificationPermissionDialog.vue'
import ImDesktopSidebar from '@/components/desktop/ImDesktopSidebar.vue'
import ImDesktopListResizer from '@/components/desktop/ImDesktopListResizer.vue'
import ChatRoom from '@/pages/chat/room.vue'
import { useChatStore } from '@/stores/chat'
import { useContactStore } from '@/stores/contact'
import { useGroupStore } from '@/stores/group'
import { useAuthGuard } from '@/composables/useAuthGuard'
import { usePullRefresh } from '@/composables/usePullRefresh'
import { useTabBar } from '@/composables/useTabBar'
import { useDesktopLayout } from '@/composables/useDesktopLayout'
import { useDesktopListResize } from '@/composables/useDesktopListResize'
import type { Conversation } from '@/types'
import { getStatusBarHeight } from '@/utils/status-bar'
import { isDissolvedGroupConversationPreview, isGroupUnavailableError, notifyGroupUnavailable } from '@/utils/im-notification'
import { setConversationRecvOpt } from '@/utils/openim'
import { resolveIMGroupByIM } from '@/api/im'
import {
  businessUserIdFromIM,
  ensureLocalConversationHistory,
  imSyncProgress,
  imSyncing,
  imUserId,
  isNotInGroupIMError,
  messageSearchPreview,
  searchConversationMessagesPage,
  searchLocalMessages,
  type ConversationMessageSearchCursor,
} from '@/utils/openim'
// #ifdef H5
import { matchingE2EEConversationIds } from '@/utils/e2ee'
// #endif
import type { MessageItem } from 'openim-uniapp-polyfill'

type MessageHitRow = { preview: string; clientMsgId: string; sendTime: number }
type MessageHitBucket = { messages: MessageHitRow[] }

useAuthGuard()
useTabBar()
const { isDesktop } = useDesktopLayout()
const { listWidth, isResizing, onResizeStart } = useDesktopListResize(isDesktop)

const statusBarHeight = getStatusBarHeight()
const chatStore = useChatStore()
const contactStore = useContactStore()
const groupStore = useGroupStore()
const keyword = ref('')
/** 关键词命中：同一会话里的每一条都保留，不能只留最新一条 */
const messageHitMeta = ref<Map<string, MessageHitBucket>>(new Map())
/** 对标微信：首屏先出最近命中，上滑再挖更早历史 */
const messageSearchHasMore = ref(false)
const messageSearchLoadingMore = ref(false)
let messageSearchSeq = 0
let messageSearchTimer: ReturnType<typeof setTimeout> | null = null
/** 全局 SearchLocalMessages 翻页 */
let globalSdkPage = 1
let globalSdkDone = false
/** 候选会话：标题命中 / 已有消息命中，加载更多时向历史补扫 */
let digQueue: string[] = []
let encryptedSearchConversations: string[] = []
const digCursors = new Map<string, ConversationMessageSearchCursor>()
const digDone = new Set<string>()
/** 连续空挖次数：关键词很稀时避免一直转圈 */
const digEmptyStreak = new Map<string, number>()
/**
 * 列表不满一屏时 scrolltolower 会立刻连打，必须先有一次真实上滑再允许触底加载。
 * 底部「点击加载更多」不走这个开关。
 */
let searchScrollArmed = false
let searchLoadCooldownUntil = 0
const showAddMenu = ref(false)
const showReadMenu = ref(false)
const showFilter = ref(false)
const filterKey = ref<'all' | 'unread'>('all')
const selectedConv = ref<Conversation | null>(null)
/** 桌面端打开会话时定位到搜索命中的消息 */
const selectedClientMsgId = ref('')

watch(
  () => chatStore.conversations.find((c) => c.id === selectedConv.value?.id)?.title,
  (title) => {
    if (!title || !selectedConv.value || selectedConv.value.title === title) return
    selectedConv.value = { ...selectedConv.value, title }
  },
)

const filterLabel = computed(() => (filterKey.value === 'unread' ? '未读' : '全部'))

const activeSwipeId = ref<string | null>(null)
/** 从通讯录点进的会话：未读筛选里暂时没有它时，不要被自动选中顶成另一个群 */
const openedFromOutside = ref(false)
const convMenu = ref<{ item: Conversation; x: number; y: number } | null>(null)
let convMenuOpenedAt = 0

const convMenuStyle = computed(() => {
  if (!convMenu.value) return {}
  return { left: `${convMenu.value.x}px`, top: `${convMenu.value.y}px` }
})

const convMenuMuted = computed(() => {
  const opt = convMenu.value?.item.recvMsgOpt
  return opt === 1 || opt === 2
})

function onSwipeChange(item: Conversation, open: string) {
  activeSwipeId.value = open === 'right' ? item.id : null
}

/**
 * iOS 网页里 uni-swipe 的 click 会错位：点「移除」打到「置顶」，点「置顶」打到会话行。
 * 触摸落点是准的，用 touchend 判定点击，并丢掉随后那次错位 click。
 */
let actionTouch: { x: number; y: number; at: number } | null = null
let ignoreSwipeClickUntil = 0

function touchPoint(e: Event): { x: number; y: number } | null {
  const ev = e as TouchEvent
  const t = ev.changedTouches?.[0] || ev.touches?.[0]
  if (!t) return null
  return { x: t.clientX, y: t.clientY }
}

function onActionTouchStart(e: Event) {
  const point = touchPoint(e)
  if (!point) return
  actionTouch = { ...point, at: Date.now() }
}

function runSwipeAction(item: Conversation, action: 'pin' | 'remove') {
  if (action === 'pin') void onTogglePin(item)
  else void onHideConversation(item)
}

function onActionTouchEnd(e: Event, item: Conversation, action: 'pin' | 'remove') {
  const point = touchPoint(e)
  const start = actionTouch
  actionTouch = null
  if (!point || !start) return
  const moved = Math.abs(point.x - start.x) > 40 || Math.abs(point.y - start.y) > 40
  if (moved || Date.now() - start.at > 300) return
  ignoreSwipeClickUntil = Date.now() + 500
  runSwipeAction(item, action)
}

function onActionClick(item: Conversation, action: 'pin' | 'remove') {
  if (Date.now() < ignoreSwipeClickUntil) return
  runSwipeAction(item, action)
}

async function onTogglePin(item: Conversation) {
  activeSwipeId.value = null
  try {
    await chatStore.togglePin(item.id)
  } catch (e) {
    uni.showToast({
      title: (e as Error)?.message || '置顶失败',
      icon: 'none',
    })
  }
}

async function onHideConversation(item: Conversation) {
  activeSwipeId.value = null
  // 群聊：删除会话同时退出，否则通讯录「群组」里还会挂着，客户会觉得删了还在
  if (item.type === 'group') {
    const res = await uni.showModal({
      title: '退出群聊',
      content: '退出后将不再接收此群消息，并删除本群对话。群主请先转让或解散。确定退出吗？',
      confirmText: '退出',
      cancelText: '取消',
    })
    if (!res.confirm) return
    try {
      // 会话上的 groupId 是 OpenIM ID，退群接口要业务群 ID
      const imGroupId = item.groupId || ''
      const mapped = imGroupId
        ? await resolveIMGroupByIM(imGroupId).catch(() => null)
        : null
      const businessGroupId = mapped?.businessGroupId || ''
      if (!businessGroupId) {
        await chatStore.hideConversationLocal(item.id)
        if (selectedConv.value?.id === item.id) selectedConv.value = null
        uni.showToast({ title: '已删除会话', icon: 'none' })
        return
      }
      await groupStore.leave(businessGroupId)
      await chatStore.removeExitedGroupConversation(item.id)
      if (selectedConv.value?.id === item.id) selectedConv.value = null
    } catch (e) {
      const msg = (e as Error)?.message || '删除失败'
      // 群主 leave 会被拒：只藏会话，并提示去解散/转让
      if (/无权限|群主|owner|转让|解散|Forbidden/i.test(msg)) {
        try {
          await chatStore.hideConversationLocal(item.id)
          if (selectedConv.value?.id === item.id) selectedConv.value = null
          uni.showToast({ title: '已删除会话；群主需转让或解散后才会离开群组', icon: 'none' })
        } catch (hideErr) {
          uni.showToast({ title: (hideErr as Error)?.message || msg, icon: 'none' })
        }
        return
      }
      uni.showToast({ title: msg, icon: 'none' })
    }
    return
  }
  try {
    await chatStore.hideConversationLocal(item.id)
    if (selectedConv.value?.id === item.id) {
      selectedConv.value = null
    }
  } catch (e) {
    uni.showToast({
      title: (e as Error)?.message || '移除失败',
      icon: 'none',
    })
  }
}

function onSwipeItemClick(item: Conversation) {
  if (Date.now() < ignoreSwipeClickUntil) return
  activeSwipeId.value = null
  openConversation(item)
}

function truncateSearchPreview(text: string, max = 48): string {
  const t = text.replace(/\s+/g, ' ').trim()
  if (!t) return ''
  return t.length > max ? `${t.slice(0, max)}…` : t
}

function hitPreviewOf(item: MessageItem, fallback = ''): string {
  return truncateSearchPreview(messageSearchPreview(item) || fallback)
}

function resetMessageSearchCursor() {
  globalSdkPage = 1
  globalSdkDone = false
  digQueue = []
  encryptedSearchConversations = []
  digCursors.clear()
  digDone.clear()
  digEmptyStreak.clear()
  searchScrollArmed = false
  searchLoadCooldownUntil = 0
  messageSearchHasMore.value = false
  messageSearchLoadingMore.value = false
}

function hitCountOf(map: Map<string, MessageHitBucket>): number {
  let n = 0
  for (const bucket of map.values()) n += bucket.messages.length
  return n
}

function mergeLocalSearchHits(
  map: Map<string, MessageHitBucket>,
  hits: Awaited<ReturnType<typeof searchLocalMessages>>,
): number {
  let added = 0
  for (const hit of hits) {
    if (!hit.conversationID) continue
    const bucket = map.get(hit.conversationID) || { messages: [] }
    const seen = new Set(bucket.messages.map((m) => m.clientMsgId))
    const batch = hit.messages.length ? hit.messages : []
    for (const item of batch) {
      if (!item.clientMsgID || seen.has(item.clientMsgID)) continue
      seen.add(item.clientMsgID)
      bucket.messages.push({
        preview: hitPreviewOf(item, hit.preview),
        clientMsgId: item.clientMsgID,
        sendTime: Number(item.sendTime || 0),
      })
      added += 1
    }
    if (!batch.length && hit.clientMsgID && !seen.has(hit.clientMsgID)) {
      bucket.messages.push({
        preview: truncateSearchPreview(hit.preview),
        clientMsgId: hit.clientMsgID,
        sendTime: 0,
      })
      added += 1
    }
    bucket.messages.sort((a, b) => b.sendTime - a.sendTime)
    map.set(hit.conversationID, bucket)
  }
  return added
}

function mergeConversationHits(
  map: Map<string, MessageHitBucket>,
  conversationID: string,
  messages: MessageItem[],
): number {
  if (!conversationID || !messages.length) return 0
  const bucket = map.get(conversationID) || { messages: [] }
  const seen = new Set(bucket.messages.map((m) => m.clientMsgId))
  let added = 0
  for (const item of messages) {
    if (!item.clientMsgID || seen.has(item.clientMsgID)) continue
    seen.add(item.clientMsgID)
    bucket.messages.push({
      preview: hitPreviewOf(item),
      clientMsgId: item.clientMsgID,
      sendTime: Number(item.sendTime || 0),
    })
    added += 1
  }
  if (added) {
    bucket.messages.sort((a, b) => b.sendTime - a.sendTime)
    map.set(conversationID, bucket)
  }
  return added
}

/**
 * 标题 / 摘要命中 + 已有消息命中的会话优先挖；其余会话兜底排到队尾。
 * 对标微信：关键词可能埋在既不是标题也不是最新一条摘要的历史深处，不能因为首屏零命中就判死刑，
 * 否则这些会话永远进不了补扫队列，表现为「有的词搜得到、有的词怎么翻都搜不到」。
 */
function rebuildDigQueue(keywordText: string, map: Map<string, MessageHitBucket>) {
  const k = keywordText.trim().toLowerCase()
  const prioritized = new Set<string>(map.keys())
  const visibleIds = new Set(chatStore.conversations.map(c => c.id))
  for (const id of encryptedSearchConversations) if (visibleIds.has(id)) prioritized.add(id)
  for (const c of chatStore.conversations) {
    if (
      c.title.toLowerCase().includes(k) ||
      c.lastMessage.toLowerCase().includes(k)
    ) {
      prioritized.add(c.id)
    }
  }
  const rest = chatStore.conversations.map((c) => c.id).filter((id) => !prioritized.has(id))
  digQueue = [...prioritized, ...rest]
  for (const id of digQueue) {
    if (digCursors.has(id) || digDone.has(id)) continue
    const existing = map.get(id)?.messages || []
    // 全局索引已扫过的命中写进 seen，后续只挖更早历史，避免重复打 SDK
    digCursors.set(id, {
      sdkPage: 1,
      sdkDone: true,
      historyStartId: '',
      historyDone: false,
      seenIds: existing.map((m) => m.clientMsgId).filter(Boolean),
      pending: [],
    })
    // 兜底的长尾会话不抢先预热，避免一次搜索把所有会话的历史都并发拉一遍；真正挖到它时再预热
    if (prioritized.has(id)) void ensureLocalConversationHistory(id)
  }
}

function refreshMessageSearchHasMore() {
  messageSearchHasMore.value =
    !globalSdkDone || digQueue.some((id) => !digDone.has(id))
}

/**
 * 首屏：只打全局本地索引（毫秒级），先把最近命中摊开。
 * 更早记录靠上滑 loadMoreMessageSearch 按会话翻历史。
 */
async function runMessageSearch(raw: string) {
  const k = raw.trim()
  const seq = ++messageSearchSeq
  resetMessageSearchCursor()
  if (!k) {
    messageHitMeta.value = new Map()
    return
  }
  const map = new Map<string, MessageHitBucket>()
  // 首屏最多 3 页本地索引，够填一屏；其余留给上滑
  for (let i = 0; i < 3 && !globalSdkDone; i++) {
    const hits = await searchLocalMessages({
      keyword: k,
      count: 100,
      pageIndex: globalSdkPage,
    })
    if (seq !== messageSearchSeq) return
    if (!hits.length) {
      globalSdkDone = true
      break
    }
    const added = mergeLocalSearchHits(map, hits)
    globalSdkPage += 1
    if (!added) {
      globalSdkDone = true
      break
    }
    if (hitCountOf(map) >= 40) break
  }
  if (seq !== messageSearchSeq) return
  // #ifdef H5
  const searchAccount = imUserId.value
  const userId = businessUserIdFromIM(searchAccount)
  const encryptedIds = userId ? await matchingE2EEConversationIds(userId, k).catch(() => []) : []
  if (seq !== messageSearchSeq || searchAccount !== imUserId.value) return
  encryptedSearchConversations = encryptedIds
  // #endif
  rebuildDigQueue(k, map)
  messageHitMeta.value = map
  refreshMessageSearchHasMore()
}

/**
 * 一轮只干有限的活：先翻全局索引，再最多挖 1 个会话的一小段历史。
 * 禁止自动连挖——否则结果不满一屏时触底会一直停在「加载更多…」。
 */
async function loadMoreMessageSearch() {
  const k = keyword.value.trim()
  if (
    !k ||
    !messageSearchHasMore.value ||
    messageSearchLoadingMore.value ||
    Date.now() < searchLoadCooldownUntil
  ) {
    return
  }
  const seq = messageSearchSeq
  messageSearchLoadingMore.value = true
  try {
    const map = new Map(messageHitMeta.value)
    let gained = 0

    if (!globalSdkDone) {
      for (let i = 0; i < 2 && !globalSdkDone; i++) {
        const hits = await searchLocalMessages({
          keyword: k,
          count: 100,
          pageIndex: globalSdkPage,
        })
        if (seq !== messageSearchSeq) return
        if (!hits.length) {
          globalSdkDone = true
          break
        }
        const added = mergeLocalSearchHits(map, hits)
        globalSdkPage += 1
        gained += added
        if (!added) {
          globalSdkDone = true
          break
        }
      }
      rebuildDigQueue(k, map)
    }

    if (gained < 15) {
      const id = digQueue.find((cid) => !digDone.has(cid) && digCursors.has(cid))
      if (id) {
        // 长尾会话到这一步才真正要挖，预热是幂等的（已预热过直接命中缓存）
        void ensureLocalConversationHistory(id)
        const cursor = digCursors.get(id)!
        // 同步已展示命中，避免历史补扫重复入列
        const seenIds = new Set(cursor.seenIds)
        for (const row of map.get(id)?.messages || []) {
          if (row.clientMsgId) seenIds.add(row.clientMsgId)
        }
        cursor.seenIds = [...seenIds]
        const page = await searchConversationMessagesPage({
          conversationID: id,
          keyword: k,
          cursor,
          limit: 15,
          historyScanBatch: 100,
          isCancelled: () => seq !== messageSearchSeq,
        }).catch((error) => {
          const conversation = chatStore.conversations.find(c => c.id === id)
          if (conversation?.type === 'group' && isNotInGroupIMError(error)) {
            return { messages: [], cursor, hasMore: false }
          }
          throw error
        })
        if (seq !== messageSearchSeq) return
        const added = mergeConversationHits(map, id, page.messages)
        gained += added
        digCursors.set(id, page.cursor)
        if (!page.hasMore) {
          digDone.add(id)
          digEmptyStreak.delete(id)
        } else if (!added) {
          const streak = (digEmptyStreak.get(id) || 0) + 1
          digEmptyStreak.set(id, streak)
          // 连续多轮空挖：先换下一个会话，避免死磕同一会话转圈
          if (streak >= 3) {
            digDone.add(id)
            digEmptyStreak.delete(id)
          }
        } else {
          digEmptyStreak.set(id, 0)
        }
      }
    }

    if (seq !== messageSearchSeq) return
    messageHitMeta.value = map
    refreshMessageSearchHasMore()
  } catch (e) {
    if (seq !== messageSearchSeq) return
    uni.showToast({ title: (e as Error)?.message || '加载更多失败', icon: 'none' })
  } finally {
    // 仅清理本轮；换关键词后 seq 已变，不能把新一轮的 loading 误清掉
    if (seq === messageSearchSeq) {
      messageSearchLoadingMore.value = false
      searchLoadCooldownUntil = Date.now() + 500
    }
  }
}

watch(keyword, (value) => {
  if (messageSearchTimer) clearTimeout(messageSearchTimer)
  const k = value.trim()
  if (!k) {
    messageSearchSeq += 1
    resetMessageSearchCursor()
    messageHitMeta.value = new Map()
    return
  }
  // 输入法组字中会频繁触发，短防抖后再打本地库
  messageSearchTimer = setTimeout(() => {
    void runMessageSearch(k).then(() => {
      if (!searchRows.value.length) void autoDigUntilHit(messageSearchSeq)
    })
  }, 280)
})

watch(imUserId, () => {
  messageSearchSeq += 1
  if (messageSearchTimer) clearTimeout(messageSearchTimer)
  keyword.value = ''
  resetMessageSearchCursor()
  messageHitMeta.value = new Map()
})

const filtered = computed(() => {
  let list = chatStore.conversations
  if (filterKey.value === 'unread') {
    list = list.filter((c) => c.unreadCount > 0)
  }
  if (!keyword.value.trim()) return list
  const k = keyword.value.trim().toLowerCase()
  return list
    .filter(
      (c) =>
        c.title.toLowerCase().includes(k) ||
        c.lastMessage.toLowerCase().includes(k) ||
        messageHitMeta.value.has(c.id),
    )
})

/**
 * 空列表 + 服务端同步未完成 ≠ 没有会话。
 * 大账号首次同步时会话还没写进本地库，这里改成显示同步进度，避免「无聊天消息」误导。
 */
const showSyncPending = computed(
  () => !filtered.value.length && filterKey.value === 'all' && imSyncing.value,
)
/** 进度条宽度：0% 时也留一点，避免看起来像没反应 */
const syncBannerPercent = computed(() => Math.min(100, Math.max(3, imSyncProgress.value)))
const syncBannerText = computed(() => {
  const p = imSyncProgress.value
  if (p >= 100) return '消息同步完成'
  return p > 0 ? `正在同步消息 ${p}%` : '正在同步消息…'
})
const syncEmptyTitle = computed(() => {
  const p = imSyncProgress.value
  return p > 0 && p < 100 ? `正在同步聊天记录 ${p}%，请稍候…` : '正在同步聊天记录，请稍候…'
})

/** 搜索时按「每条命中消息一行」展开，同一会话里的历史都列出来 */
const searchRows = computed(() => {
  const k = keyword.value.trim()
  if (!k) return [] as Array<{ key: string; item: Conversation; clientMsgId: string }>
  const rows: Array<{ key: string; item: Conversation; clientMsgId: string }> = []
  for (const conv of filtered.value) {
    const hits = messageHitMeta.value.get(conv.id)?.messages || []
    if (!hits.length) {
      rows.push({ key: conv.id, item: conv, clientMsgId: '' })
      continue
    }
    for (const hit of hits) {
      rows.push({
        key: `${conv.id}:${hit.clientMsgId}`,
        clientMsgId: hit.clientMsgId,
        item: {
          ...conv,
          lastMessage: hit.preview || conv.lastMessage,
          lastMessageAt: hit.sendTime ? new Date(hit.sendTime).toISOString() : conv.lastMessageAt,
          unreadCount: 0,
        },
      })
    }
  }
  return rows
})

/**
 * 首屏零命中时自动续挖，而不是直接判「无匹配聊天」。
 * 列表是空的，没有行可以触发上滑/点击加载更多，必须自己跑完整个 digQueue 才罢休。
 * 换关键词 / 已出结果 / 彻底挖完都会让条件不成立，循环自然收尾。
 */
async function autoDigUntilHit(seq: number) {
  while (seq === messageSearchSeq && !searchRows.value.length && messageSearchHasMore.value) {
    await loadMoreMessageSearch()
    if (seq !== messageSearchSeq) return
    const wait = searchLoadCooldownUntil - Date.now()
    if (wait > 0) await new Promise((resolve) => setTimeout(resolve, wait))
  }
}

async function reloadConversations() {
  try {
    await chatStore.loadConversations()
  } catch (e) {
    const message = (e as Error)?.message || '会话加载失败'
    // 登录过期由 request 层 reLaunch 登录页，这里不再挡在聊天页只弹 toast
    if (message.includes('登录已过期') || message.includes('未登录')) return
    if (message.includes('自定义调试基座')) {
      uni.showModal({ title: '无法连接聊天', content: message, showCancel: false })
      return
    }
    uni.showToast({ title: message, icon: 'none' })
  }
}

const { refreshing, onRefresherRefresh } = usePullRefresh(reloadConversations)

function openSearchRow(row: { item: Conversation; clientMsgId: string }) {
  showAddMenu.value = false
  showFilter.value = false
  const item = chatStore.conversations.find((c) => c.id === row.item.id) || row.item
  const hitMsgId = row.clientMsgId
  if (isDesktop.value) {
    if (isDissolvedGroupConversation(item)) {
      notifyGroupUnavailable(true)
      return
    }
    selectedClientMsgId.value = hitMsgId
    selectedConv.value = item
    return
  }
  const locate = hitMsgId ? `&clientMsgId=${encodeURIComponent(hitMsgId)}` : ''
  uni.navigateTo({
    url: `/pages/chat/room?conversationId=${encodeURIComponent(item.id)}&type=${item.type}&title=${encodeURIComponent(item.title)}&avatar=${encodeURIComponent(item.avatar)}${locate}`,
  })
}

async function openConversation(item: Conversation) {
  openedFromOutside.value = false
  showAddMenu.value = false
  showFilter.value = false
  const hits = messageHitMeta.value.get(item.id)?.messages || []
  const hitMsgId = keyword.value.trim() && hits.length === 1 ? hits[0].clientMsgId : ''
  if (isDesktop.value) {
    if (isDissolvedGroupConversation(item)) {
      notifyGroupUnavailable(true)
      return
    }
    if (item.type === 'group') {
      try {
        await chatStore.assertConversationAccessible(item)
      } catch (e) {
        const msg = (e as Error)?.message || ''
        if (isGroupUnavailableError(msg)) {
          notifyGroupUnavailable(true)
          return
        }
        uni.showToast({ title: msg || '打开群聊失败', icon: 'none' })
        return
      }
    }
    selectedClientMsgId.value = hitMsgId
    selectedConv.value = item
    return
  }
  const locate = hitMsgId
    ? `&clientMsgId=${encodeURIComponent(hitMsgId)}`
    : ''
  uni.navigateTo({
    url: `/pages/chat/room?conversationId=${encodeURIComponent(item.id)}&type=${item.type}&title=${encodeURIComponent(item.title)}&avatar=${encodeURIComponent(item.avatar)}${locate}`,
  })
}

async function onMarkAllRead() {
  showFilter.value = false
  showAddMenu.value = false
  showReadMenu.value = false
  if (!chatStore.totalUnread) {
    uni.showToast({ title: '没有未读消息', icon: 'none' })
    return
  }
  try {
    await chatStore.markAllAsRead()
    uni.showToast({ title: '已全部标为已读', icon: 'none' })
  } catch (e) {
    uni.showToast({ title: (e as Error)?.message || '操作失败', icon: 'none' })
  }
}

function onAdd() {
  showFilter.value = false
  showReadMenu.value = false
  showAddMenu.value = !showAddMenu.value
}

function onReadMenu() {
  showFilter.value = false
  showAddMenu.value = false
  showReadMenu.value = !showReadMenu.value
}

function go(url: string) {
  showAddMenu.value = false
  uni.navigateTo({ url })
}

function goAddGroup() {
  showAddMenu.value = false
  uni.navigateTo({ url: '/pages/contacts/add-group' })
}

function setFilter(key: 'all' | 'unread') {
  filterKey.value = key
  showFilter.value = false
}

function closeMenus() {
  showAddMenu.value = false
  showReadMenu.value = false
  showFilter.value = false
  activeSwipeId.value = null
  convMenu.value = null
}

function onListScroll(e?: { detail?: { scrollTop?: number } }) {
  if (convMenu.value) convMenu.value = null
  // 只有用户真的滑过列表，才允许触底加载，避免短列表一进来就卡在「加载更多…」
  if (keyword.value.trim() && Number(e?.detail?.scrollTop || 0) > 40) {
    searchScrollArmed = true
  }
}

function onSearchScrollToLower() {
  if (!keyword.value.trim() || !searchScrollArmed) return
  void loadMoreMessageSearch()
}

/** 底部点击：不依赖上滑武装，短列表也能手动加载 */
function onSearchFooterLoadMore() {
  if (!keyword.value.trim()) return
  searchScrollArmed = true
  void loadMoreMessageSearch()
}

function onConvMenu(payload: { item: Conversation; x: number; y: number }) {
  showAddMenu.value = false
  showFilter.value = false
  const menuW = 168
  const menuH = 196
  let x = payload.x
  let y = payload.y
  if (typeof window !== 'undefined') {
    x = Math.min(Math.max(8, x), window.innerWidth - menuW - 8)
    y = Math.min(Math.max(8, y), window.innerHeight - menuH - 8)
  }
  convMenuOpenedAt = Date.now()
  convMenu.value = { item: payload.item, x, y }
}

function takeMenuItem(): Conversation | null {
  if (Date.now() - convMenuOpenedAt < 280) return null
  const item = convMenu.value?.item || null
  convMenu.value = null
  return item
}

async function onMenuPin() {
  const item = takeMenuItem()
  if (!item) return
  await onTogglePin(item)
}

async function onMenuMute() {
  const item = takeMenuItem()
  if (!item) return
  const muted = item.recvMsgOpt === 1 || item.recvMsgOpt === 2
  const opt = muted ? 0 : 2
  try {
    await setConversationRecvOpt(item.id, opt)
    chatStore.patchConversation(item.id, { recvMsgOpt: opt })
  } catch (e) {
    uni.showToast({ title: (e as Error)?.message || '设置失败', icon: 'none' })
  }
}

async function onMenuRead() {
  const item = takeMenuItem()
  if (!item) return
  await chatStore.markAsRead(item.id)
}

async function onMenuDelete() {
  const item = takeMenuItem()
  if (!item) return
  await onHideConversation(item)
}

function clearSelectedConv() {
  selectedConv.value = null
  selectedClientMsgId.value = ''
}

/** PC 宽屏：已解散群聊不允许进入右侧聊天区（对齐参考站「这个聊天已不存在」） */
function isDissolvedGroupConversation(conv: Conversation): boolean {
  if (conv.type !== 'group') return false
  if (isDissolvedGroupConversationPreview(conv.lastMessage)) return true
  const msgs = chatStore.messagesMap[conv.id]
  if (msgs?.length) {
    const last = msgs[msgs.length - 1]
    if (last.notificationKind === 'dissolved') return true
  }
  return false
}

function pickDesktopConversation(list: Conversation[]): Conversation | null {
  return list.find((c) => !isDissolvedGroupConversation(c)) ?? null
}

/** 消费「桌面端待打开会话」：onShow 与 watch 共用，避免已在聊天 tab 时 switchTab 不触发 onShow */
async function consumePendingDesktopChat() {
  if (!isDesktop.value) return
  const pending = contactStore.takePendingDesktopChat()
  if (!pending) return
  openedFromOutside.value = true
  try {
    if (!chatStore.conversations.length) {
      await chatStore.loadConversations()
    }
    const conv = await chatStore.enterConversation({
      type: pending.type,
      businessId: pending.businessId,
      reveal: true,
    })
    const matched = chatStore.conversations.find((c) => c.id === conv.id)
    const candidate: Conversation =
      matched ||
      ({
        id: conv.id,
        type: pending.type,
        title: conv.title || pending.title,
        avatar: conv.avatar || pending.avatar,
        lastMessage: conv.lastMessage || '',
        lastMessageAt: conv.lastMessageAt || '',
        unreadCount: conv.unreadCount || 0,
        pinned: false,
      } as Conversation)
    if (isDissolvedGroupConversation(candidate)) {
      openedFromOutside.value = false
      notifyGroupUnavailable(true)
      return
    }
    try {
      await chatStore.assertConversationAccessible(candidate)
    } catch (e) {
      const msg = (e as Error)?.message || ''
      if (isGroupUnavailableError(msg)) {
        openedFromOutside.value = false
        notifyGroupUnavailable(true)
        return
      }
      throw e
    }
    selectedConv.value = candidate
  } catch (e) {
    const msg = (e as Error)?.message || ''
    if (isGroupUnavailableError(msg)) {
      openedFromOutside.value = false
      notifyGroupUnavailable(true)
      return
    }
    openedFromOutside.value = false
    uni.showToast({ title: msg || '打开会话失败', icon: 'none' })
  }
}

const JOIN_REQUEST_POLL_MS = 5_000
let joinRequestPollTimer: ReturnType<typeof setInterval> | undefined

function stopJoinRequestPolling() {
  if (joinRequestPollTimer !== undefined) {
    clearInterval(joinRequestPollTimer)
    joinRequestPollTimer = undefined
  }
}

function startJoinRequestPolling() {
  stopJoinRequestPolling()
  void chatStore.reconcileJoinRequestHighlights()
  joinRequestPollTimer = setInterval(() => {
    void chatStore.reconcileJoinRequestHighlights()
  }, JOIN_REQUEST_POLL_MS)
}

onShow(() => {
  void consumePendingDesktopChat()
  startJoinRequestPolling()
})

onMounted(startJoinRequestPolling)
onHide(stopJoinRequestPolling)
onUnload(stopJoinRequestPolling)

/**
 * 同步进行中且列表仍为空时，每 15 秒轻量重拉一次本地会话表。
 * 会话是在离线消息同步之前就写进本地库的，靠这一步能提前把列表顶出来，
 * 不必干等 OnSyncServerFinish（大账号要等好几分钟）。最多轮询 10 分钟。
 */
const SYNC_POLL_INTERVAL_MS = 15_000
const SYNC_POLL_MAX_TICKS = 40
let syncPollTimer: ReturnType<typeof setTimeout> | undefined
let syncPollTicksLeft = 0

function stopSyncPolling() {
  if (syncPollTimer !== undefined) {
    clearTimeout(syncPollTimer)
    syncPollTimer = undefined
  }
  syncPollTicksLeft = 0
}

function tickSyncPolling() {
  syncPollTimer = undefined
  if (!imSyncing.value || chatStore.conversations.length || syncPollTicksLeft <= 0) {
    syncPollTicksLeft = 0
    return
  }
  syncPollTicksLeft -= 1
  // 只读本地库：同步期间别再做黑名单/退群/备注这些网络对账，也别重登
  void chatStore.loadConversations({ localOnly: true }).catch(() => undefined)
  syncPollTimer = setTimeout(tickSyncPolling, SYNC_POLL_INTERVAL_MS)
}

function startSyncPollingIfNeeded() {
  if (!imSyncing.value || chatStore.conversations.length) return
  syncPollTicksLeft = SYNC_POLL_MAX_TICKS
  if (syncPollTimer === undefined) syncPollTimer = setTimeout(tickSyncPolling, SYNC_POLL_INTERVAL_MS)
}

watch(imSyncing, (syncing) => {
  if (syncing) startSyncPollingIfNeeded()
  else stopSyncPolling()
})

onShow(startSyncPollingIfNeeded)
onHide(stopSyncPolling)
onUnload(stopSyncPolling)

watch(
  () => contactStore.pendingDesktopChat?.token,
  (token) => {
    if (!token || !isDesktop.value) return
    void consumePendingDesktopChat()
  },
)

/** PC 宽屏：默认选中第一条可用会话，跳过已解散群聊 */
watchEffect(() => {
  if (!isDesktop.value) return
  if (openedFromOutside.value && selectedConv.value) {
    const stillThere = chatStore.conversations.some((c) => c.id === selectedConv.value!.id)
    if (stillThere) return
    openedFromOutside.value = false
  }
  const list = filtered.value
  if (!list.length) {
    selectedConv.value = null
    return
  }
  if (
    selectedConv.value &&
    list.some((c) => c.id === selectedConv.value!.id) &&
    !isDissolvedGroupConversation(selectedConv.value)
  ) {
    return
  }
  selectedConv.value = pickDesktopConversation(list)
})
</script>

<template>
  <view
    :class="isDesktop ? 'im-desktop-workspace' : 'page'"
    @click="closeMenus"
  >
    <ImDesktopSidebar
      v-if="isDesktop"
      current="chat"
    />

    <view
      :class="isDesktop ? 'im-desktop-list-column page-desktop-list' : ''"
      class="list-panel"
      :style="isDesktop ? { width: `${listWidth}px` } : undefined"
    >
      <view
        class="header"
        :style="isDesktop ? undefined : { paddingTop: statusBarHeight + 'px' }"
      >
        <view class="header-row">
          <text class="title">
            聊天
          </text>
          <view class="header-actions">
            <view
              class="add-wrap"
              @click.stop="onReadMenu"
            >
              <text class="icon-more">
                ⋯
              </text>
              <view
                v-if="showReadMenu"
                class="popup-menu"
              >
                <view
                  class="popup-item"
                  @click="onMarkAllRead"
                >
                  <text>全部已读</text>
                </view>
              </view>
            </view>
            <view
              class="add-wrap"
              @click.stop="onAdd"
            >
              <image
                class="icon-plus"
                src="/static/icons/icon-plus.svg"
                mode="aspectFit"
              />
              <view
                v-if="showAddMenu"
                class="popup-menu"
              >
                <view
                  class="popup-item"
                  @click="go('/pages/contacts/add-friend')"
                >
                  <image
                    class="popup-icon"
                    src="/static/icons/menu-add-friend.svg"
                    mode="aspectFit"
                  />
                  <text>添加朋友</text>
                </view>
                <view
                  class="popup-item"
                  @click="goAddGroup"
                >
                  <image
                    class="popup-icon"
                    src="/static/icons/menu-add-group.svg"
                    mode="aspectFit"
                  />
                  <text>添加群聊</text>
                </view>
                <view
                  class="popup-item"
                  @click="go('/pages/group/create')"
                >
                  <image
                    class="popup-icon"
                    src="/static/icons/menu-create-group.svg"
                    mode="aspectFit"
                  />
                  <text>创建群聊</text>
                </view>
              </view>
            </view>
          </view>
        </view>
      </view>

      <AppSearchBar
        v-model="keyword"
        placeholder="搜索聊天 / 关键词"
      />

      <view
        v-if="imSyncing"
        class="sync-banner"
      >
        <view class="sync-banner-bar">
          <view
            class="sync-banner-fill"
            :style="{ width: syncBannerPercent + '%' }"
          />
        </view>
        <view class="sync-banner-text">
          {{ syncBannerText }}
        </view>
      </view>

      <view class="filter-row">
        <view
          v-if="chatStore.totalUnread > 0"
          class="mark-all"
          @click.stop="onMarkAllRead"
        >
          全部已读
        </view>
        <view
          class="filter-wrap"
          @click.stop="showFilter = !showFilter"
        >
          <text class="filter">
            {{ filterLabel }}
          </text>
          <view class="filter-caret" />
          <view
            v-if="showFilter"
            class="popup-menu filter-menu"
          >
            <view
              class="popup-item"
              :class="{ active: filterKey === 'all' }"
              @click="setFilter('all')"
            >
              全部
            </view>
            <view
              class="popup-item"
              :class="{ active: filterKey === 'unread' }"
              @click="setFilter('unread')"
            >
              未读
            </view>
          </view>
        </view>
      </view>

      <scroll-view
        scroll-y
        class="list"
        refresher-enabled
        refresher-default-style="black"
        :refresher-triggered="refreshing"
        lower-threshold="120"
        @refresherrefresh="onRefresherRefresh"
        @scroll="onListScroll"
        @scrolltolower="onSearchScrollToLower"
      >
        <template v-if="keyword.trim()">
          <ConversationItem
            v-for="row in searchRows"
            :key="row.key"
            :item="row.item"
            :selected="isDesktop && selectedConv?.id === row.item.id && selectedClientMsgId === row.clientMsgId"
            @click="openSearchRow(row)"
          />
          <view
            v-if="messageSearchLoadingMore"
            class="search-footer"
          >
            加载中…
          </view>
          <view
            v-else-if="messageSearchHasMore && searchRows.length"
            class="search-footer"
            @click="onSearchFooterLoadMore"
          >
            点击或上拉加载更多
          </view>
          <view
            v-else-if="searchRows.length && !messageSearchHasMore"
            class="search-footer"
          >
            没有更多了
          </view>
        </template>
        <template v-else-if="isDesktop">
          <ConversationItem
            v-for="item in filtered"
            :key="item.id"
            :item="item"
            context-menu
            :selected="selectedConv?.id === item.id"
            @click="openConversation"
            @menu="onConvMenu"
          />
        </template>
        <uni-swipe-action v-else>
          <ImSwipeActionItem
            v-for="item in filtered"
            :key="item.id"
            :item="item"
            :show="activeSwipeId === item.id ? 'right' : 'none'"
            @item-click="onSwipeItemClick"
            @change="(open) => onSwipeChange(item, open)"
          >
            <template #right>
              <view class="swipe-actions">
                <view
                  class="swipe-btn swipe-btn-pin"
                  :class="{ active: item.pinned }"
                  @touchstart.stop="onActionTouchStart"
                  @touchend.stop.prevent="onActionTouchEnd($event, item, 'pin')"
                  @click.stop="onActionClick(item, 'pin')"
                >
                  <text>{{ item.pinned ? '取消置顶' : '置顶' }}</text>
                </view>
                <view
                  class="swipe-btn swipe-btn-remove"
                  @touchstart.stop="onActionTouchStart"
                  @touchend.stop.prevent="onActionTouchEnd($event, item, 'remove')"
                  @click.stop="onActionClick(item, 'remove')"
                >
                  <text>移除</text>
                </view>
              </view>
            </template>
          </ImSwipeActionItem>
        </uni-swipe-action>
        <view
          v-if="keyword.trim() && !searchRows.length && (messageSearchLoadingMore || messageSearchHasMore)"
          class="search-footer"
        >
          搜索中…
        </view>
        <view
          v-else-if="keyword.trim() ? !searchRows.length : !filtered.length"
          class="empty"
        >
          <template v-if="showSyncPending">
            <view class="empty-sync-title">
              {{ syncEmptyTitle }}
            </view>
            <view class="empty-sync-sub">
              首次同步数据量大时需要几分钟，保持 App 在前台会自动完成
            </view>
            <view class="empty-sync-sub">
              也可以下拉刷新，先看已经同步下来的会话
            </view>
          </template>
          <template v-else>
            {{ keyword.trim() ? '无匹配聊天' : '无聊天消息' }}
          </template>
        </view>
      </scroll-view>
    </view>

    <ImDesktopListResizer
      v-if="isDesktop"
      :active="isResizing"
      @start="onResizeStart"
    />

    <view
      v-if="isDesktop"
      class="im-desktop-room-column"
    >
      <ChatRoom
        v-if="selectedConv"
        :key="selectedConv.id + (selectedClientMsgId ? `:${selectedClientMsgId}` : '')"
        embedded
        :conversation-id="selectedConv.id"
        :type="selectedConv.type"
        :title="selectedConv.title"
        :avatar="selectedConv.avatar"
        :client-msg-id="selectedClientMsgId || undefined"
        @close="clearSelectedConv"
        @dissolved="clearSelectedConv"
      />
      <view
        v-else
        class="im-desktop-room-empty"
      >
        选择一个会话开始聊天
      </view>
    </view>

    <ImTabBar
      v-if="!isDesktop"
      current="chat"
    />
    <ImNotificationPermissionDialog />

    <view
      v-if="convMenu"
      class="conv-menu"
      :style="convMenuStyle"
      @click.stop
      @contextmenu.prevent.stop
    >
      <view
        class="conv-menu-item"
        @click="onMenuPin"
      >
        {{ convMenu.item.pinned ? '取消置顶' : '置顶' }}
      </view>
      <view
        class="conv-menu-item"
        @click="onMenuMute"
      >
        {{ convMenuMuted ? '取消免打扰' : '免打扰' }}
      </view>
      <view
        class="conv-menu-item"
        @click="onMenuRead"
      >
        已读
      </view>
      <view
        class="conv-menu-item"
        @click="onMenuDelete"
      >
        删除
      </view>
    </view>
  </view>
</template>

<style scoped lang="scss">
.page {
  height: 100vh;
  height: 100dvh;
  overflow: hidden;
  background: #fff;
  display: flex;
  flex-direction: column;
  padding-bottom: calc(144rpx + env(safe-area-inset-bottom));
  box-sizing: border-box;
}

.list-panel {
  flex: 1;
  min-width: 0;
  min-height: 0;
  display: flex;
  flex-direction: column;
  overflow: hidden;
  background: #fff;
}

.header {
  background: #fff;
}

.header-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  height: 96rpx;
  padding: 0 40rpx;
  box-sizing: border-box;
}

.title {
  font-size: 48rpx;
  font-weight: 700;
  color: #212121;
  line-height: 64rpx;
}

.header-actions {
  display: flex;
  align-items: center;
  gap: 8rpx;
}

.add-wrap {
  position: relative;
  width: 64rpx;
  height: 64rpx;
  display: flex;
  align-items: center;
  justify-content: center;
}

.icon-more {
  font-size: 44rpx;
  font-weight: 700;
  color: #212121;
  line-height: 1;
  letter-spacing: 1rpx;
}

.icon-plus {
  width: 48rpx;
  height: 48rpx;
}

.popup-menu {
  position: absolute;
  top: 72rpx;
  right: 0;
  min-width: 288rpx;
  padding: 16rpx;
  background: #fff;
  border-radius: 16rpx;
  box-shadow: 0 20rpx 30rpx -6rpx rgba(0, 0, 0, 0.1), 0 8rpx 12rpx -8rpx rgba(0, 0, 0, 0.1);
  z-index: 30;
}

.filter-menu {
  top: 48rpx;
  min-width: 200rpx;
  right: 0;
}

.popup-item {
  display: flex;
  align-items: center;
  gap: 16rpx;
  padding: 16rpx 32rpx;
  font-size: 28rpx;
  color: #212121;
  white-space: nowrap;
  border-radius: 8rpx;
}

.popup-icon {
  width: 40rpx;
  height: 40rpx;
  flex-shrink: 0;
}

.popup-item.active {
  color: #0a2fc2;
}

.filter-row {
  display: flex;
  align-items: center;
  justify-content: flex-end;
  gap: 24rpx;
  padding: 0 40rpx 8rpx;
}

.mark-all {
  margin-right: auto;
  color: #0a2fc2;
  font-size: 24rpx;
  line-height: 40rpx;
}

.filter-wrap {
  position: relative;
  display: flex;
  align-items: center;
  gap: 4rpx;
}

.filter {
  color: #636e86;
  font-size: 24rpx;
  line-height: 40rpx;
}

.filter-caret {
  width: 0;
  height: 0;
  border-left: 8rpx solid transparent;
  border-right: 8rpx solid transparent;
  border-top: 10rpx solid #636e86;
  margin-left: 4rpx;
}

.list {
  flex: 1;
  min-height: 0;
  /* #ifdef H5 */
  overflow-y: auto;
  -webkit-overflow-scrolling: touch;
  /* #endif */
}

.empty {
  text-align: center;
  color: #212121;
  padding: 80rpx 40rpx;
  font-size: 32rpx;
}

.empty-sync-title {
  font-size: 30rpx;
  color: #3b4150;
}

.empty-sync-sub {
  margin-top: 16rpx;
  font-size: 24rpx;
  line-height: 1.6;
  color: #9aa0ad;
}

.sync-banner {
  margin: 12rpx 24rpx 4rpx;
  padding: 16rpx 20rpx;
  background: #f2f6ff;
  border-radius: 12rpx;
}

.sync-banner-bar {
  height: 6rpx;
  border-radius: 3rpx;
  background: rgba(59, 124, 255, 0.16);
  overflow: hidden;
}

.sync-banner-fill {
  height: 100%;
  border-radius: 3rpx;
  background: #3b7cff;
  transition: width 0.3s ease;
}

.sync-banner-text {
  margin-top: 10rpx;
  font-size: 22rpx;
  color: #4a5670;
}

.search-footer {
  text-align: center;
  color: #9aa0ad;
  font-size: 24rpx;
  padding: 28rpx 0 40rpx;
}

.swipe-actions {
  display: flex;
  flex-direction: row;
}

.swipe-btn {
  width: 140rpx;
  height: 100%;
  display: flex;
  align-items: center;
  justify-content: center;
  font-size: 28rpx;
  color: #212121;
}

:deep(.button-group--right) {
  z-index: 2;
}

.swipe-btn-pin {
  background: #f0f1f4;
}

.swipe-btn-remove {
  background: #ffe5e5;
  color: #e54d42;
}

.swipe-btn.active {
  background: #e7e8ec;
}

.conv-menu {
  position: fixed;
  z-index: 80;
  min-width: 148px;
  padding: 6px 0;
  background: #fff;
  border-radius: 12px;
  box-shadow: 0 8px 28px rgba(0, 0, 0, 0.16);
}

.conv-menu-item {
  padding: 12px 28px;
  text-align: center;
  font-size: 15px;
  line-height: 22px;
  color: #212121;
  cursor: pointer;
}

.conv-menu-item:hover {
  background: #f5f6f8;
}
</style>
