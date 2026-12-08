import { defineStore } from 'pinia'
import { computed, ref } from 'vue'
import type { Contact, ContactListSort, FriendRequest, GroupPreview, SendFriendResult } from '@/types'
import {
  acceptFriendRequest,
  fetchContacts,
  fetchFriendRequests,
  fetchGroups,
  rejectFriendRequest,
  sendFriendRequest,
} from '@/api/contact'
import { fetchGroupDetail } from '@/api/group'
import { getToken, isAuthFailureError } from '@/utils/request'
import { isGroupUnavailableError, notifyGroupUnavailable } from '@/utils/im-notification'
import { writeFriendRequestBadge } from '@/utils/friend-request-badge'

const PAGE_SIZE = 50
/** 备注索引分页拉全量时用服务端上限，少打几轮 */
const REMARK_INDEX_PAGE_SIZE = 100
const REMARK_INDEX_MAX_PAGES = 50
/** 冷启动时等 token 落盘；鉴权失败不重试 */
const FRIEND_REQUEST_TOKEN_RETRY_MS = [0, 400, 1200]
const FRIEND_REQUEST_NETWORK_RETRY_MS = [0, 1500]

let friendRequestSyncInFlight: Promise<void> | null = null
let remarkIndexInFlight: Promise<void> | null = null
let groupsLoadErrorToastShown = false

/** 业务 UUID / OpenIM 32 位 id 统一成无横线小写，方便对会话 peer */
function normalizeUserKey(id: string): string {
  return id.trim().toLowerCase().replace(/-/g, '')
}

export const useContactStore = defineStore('contact', () => {
  const contacts = ref<Contact[]>([])
  const contactTotal = ref(0)
  const contactCursor = ref('')
  const contactHasMore = ref(false)
  const contactsLoading = ref(false)
  const contactKeyword = ref('')
  const contactSort = ref<ContactListSort>('recent')
  /** True only after the full paged friend index has loaded successfully. */
  const friendIndexReady = ref(false)
  const groups = ref<GroupPreview[]>([])
  const pendingFriendRequests = ref<FriendRequest[]>([])
  const recentFriendRequests = ref<FriendRequest[]>([])
  const groupsExpanded = ref(false)
  /**
   * 备注索引与通讯录分页列表解耦。
   * 列表只保留当前页，会话标题要用全量备注，否则超过一页的好友只能看到昵称。
   */
  const remarkByUserId = ref<Record<string, string>>({})
  /**
   * 全量好友 id 集合（无横线小写）。
   * 通讯录 `contacts` 只是当前页，群成员点好友开聊不能只靠那一页判断。
   */
  const friendKeySet = ref<Record<string, true>>({})
  const pendingDesktopChat = ref<{
    type: 'private' | 'group'
    businessId: string
    title: string
    avatar: string
    /** 同会话重复点开会话时也触发 watch（已在聊天 tab 时 onShow 不重跑） */
    token: number
  } | null>(null)

  /** 待处理的收到申请数，对齐参考站通讯录 / 新的朋友角标 */
  const pendingFriendRequestCount = computed(() => pendingFriendRequests.value.length)

  function mergeRemarks(items: Contact[]) {
    if (!items.length) return
    let changed = false
    const next = { ...remarkByUserId.value }
    for (const item of items) {
      const key = normalizeUserKey(item.id)
      if (!key) continue
      const remark = item.remark?.trim() || ''
      if (remark) {
        if (next[key] !== remark) {
          next[key] = remark
          changed = true
        }
      } else if (next[key]) {
        delete next[key]
        changed = true
      }
    }
    if (changed) remarkByUserId.value = next
  }

  /** 会话列表 / 聊天顶栏统一走这里，不依赖通讯录当前页有没有这个人 */
  function remarkOf(userId?: string): string {
    if (!userId) return ''
    return remarkByUserId.value[normalizeUserKey(userId)] || ''
  }

  function markFriendKeys(items: Contact[]) {
    if (!items.length) return
    let changed = false
    const next = { ...friendKeySet.value }
    for (const item of items) {
      const key = normalizeUserKey(item.id)
      if (!key || next[key]) continue
      next[key] = true
      changed = true
    }
    if (changed) friendKeySet.value = next
  }

  /** 是否已是好友；兼容业务 UUID 与无横线 id，不依赖通讯录当前页 */
  function isFriend(userId?: string): boolean {
    if (!userId) return false
    const key = normalizeUserKey(userId)
    if (!key) return false
    if (friendKeySet.value[key]) return true
    return contacts.value.some((c) => normalizeUserKey(c.id) === key)
  }

  /** 改备注后立刻写进索引和当前列表，不必等整页 reload */
  function patchContactRemark(contactId: string, remark: string) {
    const key = normalizeUserKey(contactId)
    if (!key) return
    const value = remark.trim()
    const next = { ...remarkByUserId.value }
    if (value) next[key] = value
    else delete next[key]
    remarkByUserId.value = next
    contacts.value = contacts.value.map((c) =>
      normalizeUserKey(c.id) === key ? { ...c, remark: value } : c,
    )
  }

  /** 翻页拉全量备注 + 好友 id；通讯录 UI 仍用分页，互不覆盖 */
  async function ensureRemarkIndex() {
    if (!getToken()) return
    if (remarkIndexInFlight) return remarkIndexInFlight
    remarkIndexInFlight = (async () => {
      const collected: Record<string, string> = {}
      const friendKeys: Record<string, true> = {}
      let cursor = ''
      let complete = false
      for (let pageNo = 0; pageNo < REMARK_INDEX_MAX_PAGES; pageNo += 1) {
        const page = await fetchContacts({
          keyword: '',
          sort: 'recent',
          cursor: cursor || undefined,
          limit: REMARK_INDEX_PAGE_SIZE,
        })
        for (const item of page.items) {
          const key = normalizeUserKey(item.id)
          if (!key) continue
          friendKeys[key] = true
          const remark = item.remark?.trim() || ''
          if (remark) collected[key] = remark
        }
        if (!page.hasMore || !page.nextCursor) {
          complete = true
          break
        }
        cursor = page.nextCursor
      }
      remarkByUserId.value = collected
      friendKeySet.value = friendKeys
      friendIndexReady.value = complete
    })()
      .catch((e) => {
        if (import.meta.env.DEV) console.warn('[contact] 备注索引加载失败', e)
      })
      .finally(() => {
        remarkIndexInFlight = null
      })
    return remarkIndexInFlight
  }

  /** 群成员点好友开聊前调用：保证全量好友索引就绪 */
  async function ensureFriendIndex() {
    await ensureRemarkIndex()
  }

  async function reloadContacts(opts?: { keyword?: string; sort?: ContactListSort; limit?: number }) {
    if (opts?.keyword !== undefined) contactKeyword.value = opts.keyword
    if (opts?.sort) contactSort.value = opts.sort
    const limit = opts?.limit && opts.limit > 0 ? opts.limit : PAGE_SIZE
    contactsLoading.value = true
    try {
      const page = await fetchContacts({
        keyword: contactKeyword.value,
        sort: contactSort.value,
        limit,
      })
      contacts.value = page.items
      contactTotal.value = page.total
      contactCursor.value = page.nextCursor || ''
      contactHasMore.value = page.hasMore
      mergeRemarks(page.items)
      markFriendKeys(page.items)
    } finally {
      contactsLoading.value = false
    }
  }

  async function loadMoreContacts(limit = PAGE_SIZE) {
    if (!contactHasMore.value || contactsLoading.value || !contactCursor.value) return
    contactsLoading.value = true
    try {
      const page = await fetchContacts({
        keyword: contactKeyword.value,
        sort: contactSort.value,
        cursor: contactCursor.value,
        limit,
      })
      const seen = new Set(contacts.value.map((c) => c.id))
      contacts.value = contacts.value.concat(page.items.filter((c) => !seen.has(c.id)))
      contactCursor.value = page.nextCursor || ''
      contactHasMore.value = page.hasMore
      contactTotal.value = page.total
      mergeRemarks(page.items)
      markFriendKeys(page.items)
    } finally {
      contactsLoading.value = false
    }
  }

  /** 建群/邀请不能停在第一页。接口单页最多 100，这里把后续页拉完 */
  async function loadAllContacts(opts?: { keyword?: string; sort?: ContactListSort }) {
    const limit = 100
    await reloadContacts({ ...opts, limit })
    for (let i = 0; i < 40; i += 1) {
      if (!contactHasMore.value) return
      const before = contacts.value.length
      await loadMoreContacts(limit)
      if (contacts.value.length === before) return
    }
  }

  async function loadGroups() {
    try {
      groups.value = await fetchGroups()
    } catch (e) {
      groups.value = []
      if (import.meta.env.DEV) {
        console.warn('[contact] 群列表加载失败', e)
      }
      if (!groupsLoadErrorToastShown) {
        groupsLoadErrorToastShown = true
        uni.showToast({ title: '群列表加载失败', icon: 'none', duration: 2000 })
      }
    }
  }

  async function loadDirectory() {
    await Promise.all([reloadContacts(), loadGroups()])
    void ensureRemarkIndex()
  }

  async function loadFriendRequests() {
    if (!getToken()) return
    if (friendRequestSyncInFlight) return friendRequestSyncInFlight

    friendRequestSyncInFlight = (async () => {
      let lastError: unknown
      try {
        for (const delayMs of FRIEND_REQUEST_TOKEN_RETRY_MS) {
          if (delayMs > 0) {
            await new Promise((resolve) => setTimeout(resolve, delayMs))
          }
          if (!getToken()) return
          try {
            const list = await fetchFriendRequests(getToken())
            pendingFriendRequests.value = list.pending
            recentFriendRequests.value = list.recent
            writeFriendRequestBadge(list.pending.length)
            return
          } catch (err) {
            if (isAuthFailureError(err)) return
            lastError = err
            break
          }
        }

        for (const delayMs of FRIEND_REQUEST_NETWORK_RETRY_MS) {
          if (delayMs > 0) {
            await new Promise((resolve) => setTimeout(resolve, delayMs))
          }
          if (!getToken()) return
          try {
            const list = await fetchFriendRequests(getToken())
            pendingFriendRequests.value = list.pending
            recentFriendRequests.value = list.recent
            writeFriendRequestBadge(list.pending.length)
            return
          } catch (err) {
            if (isAuthFailureError(err)) return
            lastError = err
          }
        }
      } finally {
        friendRequestSyncInFlight = null
      }
      if (lastError && import.meta.env.DEV) {
        console.warn('[contact] 好友申请同步失败', lastError)
      }
    })()

    return friendRequestSyncInFlight
  }

  async function loadAll() {
    await Promise.all([loadDirectory(), loadFriendRequests()])
  }

  async function acceptRequest(id: string) {
    await acceptFriendRequest(id)
    await Promise.all([loadFriendRequests(), loadDirectory()])
  }

  async function rejectRequest(id: string) {
    await rejectFriendRequest(id)
    await loadFriendRequests()
  }

  /** 只有真正成为好友才回通讯录；仅发出申请时留在原页面等对方通过 */
  async function addFriend(toUserId: string, message: string): Promise<SendFriendResult> {
    const result = await sendFriendRequest(toUserId, message)
    if (result.status === 'accepted') {
      await loadDirectory()
      goToContacts()
    }
    return result
  }

  /** 通讯录是 tabBar 页，只能用 switchTab；跳转前列表已经拉过最新的 */
  function goToContacts() {
    uni.switchTab({ url: '/pages/contacts/index' })
  }

  // 只带业务好友 ID，OpenIM 会话 ID 由聊天页向后端换取
  function openChatWithContact(contactId: string, nickname: string, avatar: string) {
    uni.navigateTo({
      url: `/pages/chat/room?type=private&targetId=${encodeURIComponent(contactId)}&title=${encodeURIComponent(nickname)}&avatar=${encodeURIComponent(avatar)}`,
    })
  }

  /** H5 PC 三栏：切到聊天 tab 并在右侧内嵌打开私聊。
   * 已在聊天 tab 时 switchTab 不一定触发 onShow，靠 pendingDesktopChat 的 watch 消费。
   */
  function openChatWithContactDesktop(contactId: string, nickname: string, avatar: string) {
    pendingDesktopChat.value = {
      type: 'private',
      businessId: contactId,
      title: nickname,
      avatar,
      token: Date.now(),
    }
    uni.switchTab({ url: '/pages/chat/index' })
  }

  function openChatWithGroup(groupId: string, groupName: string, avatar: string) {
    uni.navigateTo({
      url: `/pages/chat/room?type=group&targetId=${encodeURIComponent(groupId)}&title=${encodeURIComponent(groupName)}&avatar=${encodeURIComponent(avatar)}`,
    })
  }

  /** H5 PC 三栏：切到聊天 tab 并在右侧内嵌打开群聊；进房前校验群是否仍有效 */
  async function openChatWithGroupDesktop(groupId: string, groupName: string, avatar: string) {
    try {
      await fetchGroupDetail(groupId)
    } catch (e) {
      const msg = (e as Error)?.message || ''
      if (isGroupUnavailableError(msg)) {
        notifyGroupUnavailable(true)
        return
      }
      uni.showToast({ title: msg || '打开群聊失败', icon: 'none' })
      return
    }
    pendingDesktopChat.value = {
      type: 'group',
      businessId: groupId,
      title: groupName,
      avatar,
      token: Date.now(),
    }
    uni.switchTab({ url: '/pages/chat/index' })
  }

  function takePendingDesktopChat() {
    const pending = pendingDesktopChat.value
    pendingDesktopChat.value = null
    return pending
  }

  function toggleGroupsExpanded() {
    groupsExpanded.value = !groupsExpanded.value
  }

  function reset() {
    contacts.value = []
    contactTotal.value = 0
    contactCursor.value = ''
    contactHasMore.value = false
    friendIndexReady.value = false
    remarkByUserId.value = {}
    friendKeySet.value = {}
    groups.value = []
    pendingFriendRequests.value = []
    recentFriendRequests.value = []
    groupsExpanded.value = false
    writeFriendRequestBadge(0)
  }

  return {
    contacts,
    contactTotal,
    contactHasMore,
    contactsLoading,
    contactKeyword,
    contactSort,
    friendIndexReady,
    remarkByUserId,
    groups,
    pendingFriendRequests,
    recentFriendRequests,
    pendingFriendRequestCount,
    groupsExpanded,
    remarkOf,
    isFriend,
    patchContactRemark,
    ensureRemarkIndex,
    ensureFriendIndex,
    reloadContacts,
    loadMoreContacts,
    loadAllContacts,
    loadGroups,
    loadAll,
    loadDirectory,
    loadFriendRequests,
    acceptRequest,
    rejectRequest,
    addFriend,
    goToContacts,
    openChatWithContact,
    openChatWithContactDesktop,
    openChatWithGroup,
    openChatWithGroupDesktop,
    pendingDesktopChat,
    takePendingDesktopChat,
    toggleGroupsExpanded,
    reset,
  }
})
