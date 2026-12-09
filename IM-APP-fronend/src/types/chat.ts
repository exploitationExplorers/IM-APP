/** 聊天相关类型 */

export type MessageType =
  | 'text'
  | 'image'
  | 'voice'
  | 'video'
  | 'file'
  | 'card'
  | 'groupInvite'
  | 'groupJoinRequest'
  | 'system'

/** 名片消息内容（card 消息的 content，JSON 字符串） */
export interface CardPayload {
  /** 好友的业务用户 UUID，跳详情页用 */
  userId: string
  nickname: string
  avatar: string
}

/** 入群邀请卡片（对方开启「邀请我加入群聊需验证」时下发） */
export interface GroupInvitePayload {
  token: string
  groupId: string
  groupName: string
  groupAvatar: string
  memberCount: number
}

/** 群主/管理员收到的入群申请通知卡片 */
export interface GroupJoinRequestPayload {
  requestId: string
  groupId: string
  groupConversationId?: string
  groupName: string
  applicantId: string
  applicantNickname: string
  applicantAvatar: string
}

export interface MessageQuote {
  senderNickname: string
  /**
   * 左侧缩略图：引用图片/视频用媒体本身（封面），名片用名片头像，其它类型用发送者头像。
   * 与参考站一致——引用图片时不显示用户头像。
   */
  thumbUrl?: string
  content: string
  /** 被引用原消息 clientMsgID，点击引用块时定位跳转 */
  clientMsgId?: string
}

export interface ChatMessage {
  id: string
  conversationId: string
  senderId: string
  /** OpenIM 消息上的发送者头像，群聊按人展示 */
  senderAvatar?: string
  /** OpenIM 消息上的发送者昵称，群聊对方气泡上方展示 */
  senderNickname?: string
  type: MessageType
  content: string
  /** H5 加密消息的本地展示，禁止走会上传正文的操作。 */
  encrypted?: boolean
  /**
   * 图片消息的备用地址（缩略图等）。气泡加载 `content` 失败时按序降级重试，
   * 避免原图对象缺失时整条消息只剩一个空白框。
   */
  imageFallbacks?: string[]
  /**
   * 列表气泡用的缩略图。和原图不是同一地址时才有值；
   * 旧消息三个字段都是原图时留空，气泡继续用 content。
   */
  thumbUrl?: string
  /** 点开预览、保存、收藏用的原图。缺省时用 content。 */
  sourceUrl?: string
  /** 图片或视频封面的原始宽高。有值时气泡不再调用 getImageInfo 二次下载。 */
  width?: number
  height?: number
  createdAt: string
  /** 用于折叠 OpenIM 重试产生的连续重复系统通知；普通消息不设置。 */
  systemEventKey?: string
  /**
   * OpenIM 系统通知细分类型（如 'dissolved' / 'group-muted'），便于 chat-room 监听特定事件触发副作用。
   * 群普通文本/图片/语音消息不设置此字段。
   */
  notificationKind?: 'dissolved' | 'group-muted' | 'group-cancel-muted' | string
  /** 引用回复时展示的原消息摘要 */
  quote?: MessageQuote
  /**
   * 私聊已读回执：对方是否已读「我发的」这条消息。
   * 来自 OpenIM MessageItem.isRead，实时更新靠 OnRecvC2CReadReceipt 事件翻转；
   * 群聊与对方发来的消息不展示该状态。
   */
  hasRead?: boolean
  /** OpenIM 会话内单调序号；群聊聚合已读判定使用。 */
  seq?: number
  /** 群聊中是否至少有一名其他成员读到本消息。 */
  groupHasRead?: boolean
  /** 本会话内发送的消息才追踪群已读（避免历史消息触发轮询）。 */
  trackGroupRead?: boolean
  /** 本地发送中状态 */
  status?: 'sending' | 'sent' | 'failed'
}

/** 会话内置顶消息（写入 OpenIM conversation.ex，随账号云同步） */
export interface ConversationPinnedMessage {
  clientMsgID: string
  preview: string
  senderNickname: string
  messageType: string
  /** self=仅自己可见；shared=私聊双方 / 群全员同步 */
  scope: 'self' | 'shared'
  pinnedAt: number
}

export interface Conversation {
  id: string
  type: 'private' | 'group'
  title: string
  avatar: string
  lastMessage: string
  lastMessageAt: string
  /** Authoritative SDK latest-message seq; used to suppress expired previews. */
  lastMessageSeq?: number
  /** Client message ID belonging to this preview, fencing delayed native seq ACKs. */
  lastMessageId?: string
  unreadCount: number
  /** 会话预览红色提醒，如 [有人@我]、[有新公告] */
  highlightTags?: string[]
  /** OpenIM ConversationItem.groupAtType：0 无 / 1 @我 / 2 @所有人 / 3 两者 / 4 有新公告 */
  groupAtType?: number
  /** 当前管理员/群主收到、尚未进入群聊的入群申请提醒 */
  joinRequestPending?: boolean
  pinned?: boolean
  /** 聊天页顶部「置顶消息」横幅 */
  pinnedMessage?: ConversationPinnedMessage | null
  /**
   * 会话级消息接收选项，来自 OpenIM ConversationItem.recvMsgOpt。
   * 0=正常提醒 1=不接收 2=接收但不提醒（免打扰）。前端用于决定是否播放提示音。
   */
  recvMsgOpt?: number
  /** 私聊对方的 OpenIM 用户 ID */
  peerUserId?: string
  /** 群聊的 OpenIM 群 ID */
  groupId?: string
}
