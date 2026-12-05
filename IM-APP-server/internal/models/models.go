package models

import "time"

type User struct {
	ID                string    `json:"id"`
	Phone             string    `json:"phone"`
	CountryCode       string    `json:"countryCode"`
	PublicID          string    `json:"publicId"`
	PasswordHash      string    `json:"-"`
	CredentialVersion string    `json:"-"`
	PasswordSet       bool      `json:"-"`
	Nickname          string    `json:"nickname"`
	Avatar            string    `json:"avatar"`
	Bio               string    `json:"bio"`
	Status            string    `json:"status,omitempty"`
	CreatedAt         time.Time `json:"createdAt"`
}

type QrcodePayload struct {
	PublicID string `json:"publicId"`
	Nickname string `json:"nickname"`
	Avatar   string `json:"avatar"`
	Payload  string `json:"payload"`
}

type LoginResult struct {
	Token string `json:"token"`
	User  User   `json:"user"`
}

type Conversation struct {
	ID            string    `json:"id"`
	Type          string    `json:"type"`
	Title         string    `json:"title"`
	Avatar        string    `json:"avatar"`
	LastMessage   string    `json:"lastMessage"`
	LastMessageAt time.Time `json:"lastMessageAt"`
	UnreadCount   int       `json:"unreadCount"`
	HighlightTag  string    `json:"highlightTag,omitempty"`
	PeerUserID    string    `json:"peerUserId,omitempty"`
}

type Message struct {
	ID             string    `json:"id"`
	ConversationID string    `json:"conversationId"`
	SenderID       string    `json:"senderId"`
	Type           string    `json:"type"`
	Content        string    `json:"content"`
	CreatedAt      time.Time `json:"createdAt"`
}

type Contact struct {
	ID           string           `json:"id"`
	PublicID     string           `json:"publicId,omitempty"`
	Nickname     string           `json:"nickname"`
	Avatar       string           `json:"avatar"`
	Remark       string           `json:"remark"`
	IsBlocked    bool             `json:"isBlocked"`
	Tags         []ContactTagItem `json:"tags,omitempty"`
	CommonGroups []GroupPreview   `json:"commonGroups"`
	// FriendSince 成为好友的时间，挽回客户时看是什么时候加上的
	FriendSince  string `json:"friendSince,omitempty"`
	FriendSource string `json:"friendSource,omitempty"`
	// LastSeenAt 对方最近上线；空表示还没有记录
	LastSeenAt string `json:"lastSeenAt,omitempty"`
}

// ContactPage 通讯录分页。全量好友请走转发 generate all_friends，不要一次拉完。
type ContactPage struct {
	Items      []Contact `json:"items"`
	NextCursor string    `json:"nextCursor,omitempty"`
	HasMore    bool      `json:"hasMore"`
	Total      int64     `json:"total"`
}

// PublicProfile 他人可见的公开资料（不含手机号）
type PublicProfile struct {
	ID        string `json:"id"`
	PublicID  string `json:"publicId"`
	Nickname  string `json:"nickname"`
	Avatar    string `json:"avatar"`
	Bio       string `json:"bio,omitempty"`
	Status    string `json:"status,omitempty"`
	CreatedAt string `json:"createdAt,omitempty"`
	Relation  string `json:"relation,omitempty"` // self|none|pending|friend|blocked
}

type GroupPreview struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	Avatar         string `json:"avatar"`
	Role           string `json:"role,omitempty"`
	ConversationID string `json:"conversationId,omitempty"`
	Status         string `json:"status,omitempty"`
}

// GroupMemberMatch 是当前用户所在群里，昵称或群昵称命中关键字的群。
// Members 只放命中的名字，供搜索页显示「包含」。
type GroupMemberMatch struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Avatar  string   `json:"avatar"`
	Members []string `json:"members"`
}

// GroupPage 群列表分页
type GroupPage struct {
	Items      []GroupPreview `json:"items"`
	NextCursor string         `json:"nextCursor,omitempty"`
	HasMore    bool           `json:"hasMore"`
}

// GroupMemberPage 群成员分页
type GroupMemberPage struct {
	Items      []GroupMember `json:"items"`
	NextCursor string        `json:"nextCursor,omitempty"`
	HasMore    bool          `json:"hasMore"`
}

// DissolvedGroupInfo 已解散群的轻量资料（通讯录详情页只读展示用）
type DissolvedGroupInfo struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Avatar string `json:"avatar"`
	Status string `json:"status"`
}

type FriendRequest struct {
	ID        string    `json:"id"`
	FromUser  Contact   `json:"fromUser"`
	Message   string    `json:"message"`
	Status    string    `json:"status"`
	CreatedAt time.Time `json:"createdAt"`
}

/** 收到的好友申请：待处理 + 近期已处理（对齐参考站好友申请页） */
type FriendRequestList struct {
	Pending []FriendRequest `json:"pending"`
	Recent  []FriendRequest `json:"recent"`
}

// PrivacySettings 个人隐私设置，缺省要求好友和入群确认。
type PrivacySettings struct {
	RequireFriendApproval bool `json:"requireFriendApproval"`
	RequireGroupApproval  bool `json:"requireGroupApproval"`
}

// SendFriendResult status: pending|accepted
type SendFriendResult struct {
	OK     bool   `json:"ok"`
	ID     string `json:"id,omitempty"`
	Status string `json:"status"`
}

type CreateGroupFriendRequest struct {
	GroupID  string `json:"groupId"`
	ToUserID string `json:"toUserId"`
	Message  string `json:"message"`
}

type GroupFriendRequestResult struct {
	OK        bool   `json:"ok"`
	RequestID string `json:"requestId"`
	Status    string `json:"status"`
}

// BlockedUser 黑名单成员简表（区别于 Contact：不含好友/标签/共同群信息）
type BlockedUser struct {
	ID        string    `json:"id"`
	PublicID  string    `json:"publicId,omitempty"`
	Nickname  string    `json:"nickname"`
	Avatar    string    `json:"avatar"`
	BlockedAt time.Time `json:"blockedAt"`
}

// BlockedListResponse 黑名单列表响应
type BlockedListResponse struct {
	Items []BlockedUser `json:"items"`
	Total int64         `json:"total"`
}
