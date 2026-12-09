package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"im-app-server/internal/config"
	"im-app-server/internal/db"
	"im-app-server/internal/handler"
	"im-app-server/internal/im"
	"im-app-server/internal/infra"
	"im-app-server/internal/middleware"
	"im-app-server/internal/moderation"
	"im-app-server/internal/repository"
	"im-app-server/internal/service"
	"im-app-server/internal/ws"

	"github.com/gin-gonic/gin"
)

func main() {
	cfg := config.Load()
	startWorkers, err := cfg.StartAPIWorkers()
	if err != nil {
		log.Fatalf("API process configuration: %v", err)
	}
	pilotKeys, err := cfg.E2EEPilotKeys()
	if err != nil {
		log.Fatalf("E2EE device pilot configuration: %v", err)
	}
	if err := cfg.ValidateMobileSeat(); err != nil {
		log.Fatalf("mobile seat configuration: %v", err)
	}
	if err := cfg.ValidateRetention(); err != nil {
		log.Fatalf("retention configuration: %v", err)
	}
	if err := cfg.ValidateMigrations(); err != nil {
		log.Fatalf("migration configuration: %v", err)
	}
	if err := cfg.ValidateStorage(); err != nil {
		log.Fatalf("storage configuration: %v", err)
	}
	if err := infra.ValidateArchiveSources(cfg.MediaSourcePrefixes); err != nil {
		log.Fatalf("favorite media configuration: %v", err)
	}
	// Validate OSS locally BEFORE touching any DB/migrations. No cloud I/O.
	if cfg.StorageBackend() == "oss" || cfg.OSS.Bucket != "" {
		if _, err := infra.NewOSS(cfg.OSS); err != nil {
			log.Fatalf("OSS configuration: %v", err)
		}
	}

	pool, err := db.Connect(cfg.DatabaseURL)
	if err != nil {
		log.Fatalf("database: %v", err)
	}
	defer pool.Close()

	migrationsDir := filepath.Join("migrations")
	if err := db.RunStartupMigrations(context.Background(), pool, migrationsDir, cfg.MigrationsMode); err != nil {
		log.Fatalf("migrate: %v", err)
	}
	requiredColumns := map[string][]string{
		"favorites":                  {"media_archived"},
		"files":                      {"storage_provider", "storage_bucket"},
		"report_reasons":             {"id", "target_type", "reason", "language", "sort_order", "status"},
		"reports":                    {"id", "report_no", "reporter_id", "target_type", "target_id", "reason_id", "reason_text", "description", "status", "created_at", "updated_at"},
		"report_files":               {"id", "report_id", "file_id", "file_url", "content_type", "created_at"},
		"feedbacks":                  {"id", "user_id", "contact", "content", "image_file_id", "status", "created_at"},
		"app_releases":               {"id", "platform", "channel", "version_name", "version_code", "package_type", "min_native_version", "download_url", "published"},
		"forward_tasks":              {"id", "user_id", "source_snapshot", "media_archived", "target_count", "done_count", "success_count", "failed_count", "skipped_count", "cancelled_count", "status"},
		"forward_media_snapshots":    {"user_id", "source_hash", "snapshot", "created_at"},
		"group_retention_visibility": {"group_id", "min_visible_seq", "revision", "updated_at"},
		"forward_task_targets":       {"id", "task_id", "user_id", "status", "attempts", "next_retry_at", "locked_by", "locked_until"},
		"forward_kafka_outbox":       {"id", "task_id", "status", "attempts", "next_attempt_at", "locked_by", "locked_until"},
		"im_message_recalls":         {"id", "conversation_id", "seq", "client_msg_id", "operator_user_id", "status", "recalled_at"},
		"im_group_read_cursors":      {"conversation_id", "group_id", "user_id", "has_read_seq", "updated_at"},
		"group_member_limit_logs":    {"id", "group_id", "old_limit", "new_limit", "member_count_snapshot", "platform_limit_snapshot"},
		"group_message_purges":       {"group_id", "user_id", "purged_at"},
		"users":                      {"id", "public_id", "public_id_changed_at", "last_seen_at"},
		"groups":                     {"id", "public_id", "public_id_changed_at", "retention_max_messages", "retention_keep_hours"},
		"user_stickers":              {"id", "user_id", "file_id", "url", "created_at"},
		"friend_source_grants":       {"from_user", "to_user", "source", "expires_at", "granted_at"},
		"friendships":                {"user_id", "friend_id", "source"},
		"friend_request_attempts":    {"user_id", "created_at"},
		// 058 账号注销：新二进制依赖这张审计表，缺表时宁可不启动也别让注销静默失败
		"official_announcements":      {"id", "title", "body", "published_at", "withdrawn_at", "published_by", "request_key"},
		"official_announcement_reads": {"user_id", "through_id"},
		"account_deletions":           {"id", "user_id", "phone_e164_hash", "summary", "im_cleanup_status"},
	}
	if cfg.OpenIM.MobileSessionTakeover {
		requiredColumns["auth_sessions"] = []string{"im_mobile_platform", "im_mobile_token_epoch"}
	}
	if cfg.OpenIM.MobileDeliverySync {
		requiredColumns["im_mobile_delivery"] = []string{"user_id", "conversation_id", "received"}
	}
	if cfg.E2EEDevicesEnabled {
		requiredColumns["app_configs"] = []string{"key", "value"}
		requiredColumns["e2ee_devices"] = []string{"user_id", "device_id", "public_key", "status"}
		requiredColumns["e2ee_device_events"] = []string{"user_id", "revision", "signed_intent", "signature", "occurred_at"}
	}
	if cfg.E2EEKeyPackagesEnabled {
		requiredColumns["e2ee_key_packages"] = []string{"package_hash", "user_id", "device_id", "wire_data", "upload_signature", "expires_at", "uploaded_at", "claimed_at", "claimant_user_id", "claimant_device_id", "claim_id"}
	}
	if cfg.E2EEConversationsEnabled {
		requiredColumns["e2ee_conversation_policies"] = []string{"user_low", "user_high", "transcript_hash", "policy_revision", "low_device_id", "high_device_id", "low_directory_revision", "high_directory_revision", "low_signature", "high_signature", "proposal_id"}
		requiredColumns["e2ee_conversation_proposals"] = []string{"id", "user_low", "user_high", "transcript_hash", "policy_revision", "expires_at", "status", "low_device_id", "high_device_id", "low_signature", "high_signature"}
	}
	if err := db.RequireColumns(context.Background(), pool, requiredColumns); err != nil {
		log.Fatalf("schema check: %v; required migrations include 052 through 058, 070, 073 and 074, plus 071/072 for mobile features and 076/077/078 for the E2EE pilot features", err)
	}
	if cfg.MigrationsMode == "verify" {
		log.Println("database schema verified; startup migration replay disabled")
	} else {
		log.Println("migrations applied")
	}

	if cfg.SeedDemo {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		if err := db.SeedDemo(ctx, pool); err != nil {
			cancel()
			log.Fatalf("seed: %v", err)
		}
		cancel()
	}

	var hub *ws.Hub
	if cfg.LegacyChatEnabled {
		hub = ws.NewHub(cfg.JWTSecret, (&repository.UserRepo{DB: pool}).ActiveCredential)
	}

	redisClient, err := infra.NewRedis(cfg.RedisURL)
	if err != nil {
		log.Printf("redis disabled: %v", err)
		redisClient = &infra.Redis{}
	} else if redisClient.Available() {
		log.Println("redis connected")
		defer redisClient.Close()
	}

	storageClient, err := infra.NewStorage(cfg)
	if err != nil {
		if cfg.StorageBackend() == "oss" || cfg.OSS.Bucket != "" {
			log.Fatalf("storage: %v", err)
		}
		log.Printf("minio disabled: %v", err)
		storageClient = &infra.Storage{Current: &infra.MinIO{}, Legacy: &infra.MinIO{}}
	} else if storageClient.Available() {
		log.Printf("object storage configured: %s", storageClient.Current.Provider())
	}

	contentModeration, err := moderation.FromEnv()
	if err != nil {
		log.Fatal(err)
	}
	imClient := im.NewClient(cfg.OpenIM)
	if contentModeration != nil && (!imClient.Available() || cfg.OpenIM.WebhookSecret == "" || len(cfg.OpenIM.WebhookAllowCIDRs) == 0) {
		log.Fatal("content moderation requires OpenIM and authenticated beforeSend webhooks")
	}
	kafkaQueue := infra.NewKafka(cfg.Kafka.Brokers, cfg.Kafka.Topic, cfg.Kafka.GroupID)
	defer kafkaQueue.Close()

	userRepo := &repository.UserRepo{DB: pool}
	contactRepo := &repository.ContactRepo{DB: pool}
	friendSecurityRepo := &repository.FriendSecurityRepo{DB: pool}
	contactTagRepo := &repository.ContactTagRepo{DB: pool}
	privacyRepo := &repository.PrivacyRepo{DB: pool}
	chatRepo := &repository.ChatRepo{DB: pool}
	fileRepo := &repository.FileRepo{DB: pool}
	imOutboxRepo := &repository.IMSyncOutboxRepo{DB: pool}
	imAccessRepo := &repository.IMAccessRepo{DB: pool}
	reportRepo := &repository.ReportRepo{DB: pool}
	feedbackRepo := &repository.FeedbackRepo{DB: pool}
	appReleaseRepo := &repository.AppReleaseRepo{DB: pool}
	forwardRepo := &repository.ForwardRepo{DB: pool}

	groupRepo := &repository.GroupRepo{DB: pool, LegacyChatEnabled: cfg.LegacyChatEnabled}
	groupRepo.GroupMemberHardLimit = cfg.GroupMemberHardLimit
	groupRepo.GroupMemberMax = cfg.GroupMemberMax
	groupRepo.DefaultGroupMaxMembers = cfg.DefaultGroupMaxMembers
	groupReadCursorRepo := &repository.GroupReadCursorRepo{DB: pool}
	retentionVisibilityRepo := &repository.GroupRetentionRepo{DB: pool}

	userSvc := &service.UserService{Moderation: contentModeration, Users: userRepo, Files: fileRepo, Contacts: contactRepo, Privacy: privacyRepo, Groups: groupRepo, FriendSecurity: friendSecurityRepo}
	imSessions := &repository.IMSessionRepo{DB: pool}
	apiAuth := middleware.AuthRequired(cfg.JWTSecret)
	if cfg.OpenIM.MobileSessionTakeover {
		apiAuth = middleware.AuthRequired(cfg.JWTSecret, func(ctx context.Context, userID, sessionID string) (bool, error) {
			if !cfg.OpenIM.MobileSeatEnabledFor(userID) {
				return true, nil
			}
			return imSessions.Active(ctx, userID, sessionID)
		})
	}
	imSvc := &service.IMService{
		Client: imClient, Users: userRepo, Groups: groupRepo, Access: imAccessRepo, ReadCursors: groupReadCursorRepo, Retention: retentionVisibilityRepo, Config: cfg.OpenIM, TokenCache: redisClient, MobileSessions: imSessions,
	}
	imAdminSvc := &service.IMAdminService{
		Client: imClient, Users: userRepo, Groups: groupRepo, Access: imAccessRepo, Outbox: imOutboxRepo,
	}
	contactSvc := &service.ContactService{Contacts: contactRepo, Groups: groupRepo, Users: userRepo, Tags: contactTagRepo, Privacy: privacyRepo, FriendSecurity: friendSecurityRepo}
	chatSvc := &service.ChatService{Chat: chatRepo}
	if cfg.LegacyChatEnabled {
		chatSvc.Hub = hub
	}
	favRepo := &repository.FavoriteRepo{DB: pool}
	mediaGuard := &repository.MediaGuard{DB: pool}
	mediaArchive := infra.NewArchive(storageClient, infra.SourcePrefixes(cfg.MediaSourcePrefixes,
		cfg.OpenIM.PublicAPIURL, cfg.OSS.MediaProxyURL, cfg.OSS.PublicUploadURL,
		cfg.OSS.KeyPrefix, cfg.MinIO.PublicURL, cfg.MinIO.Bucket)).WithCDNRewrites(cfg.MediaCDNRewrites)
	var mediaProtection *infra.MediaProtection
	if cfg.MediaGCReferenceGuardEnabled {
		mediaProtection, err = infra.NewMediaProtection(cfg.GroupRetentionAdapterURL, cfg.GroupRetentionAdapterKey)
		if err != nil {
			log.Fatal("media GC reference guard requires a private bridge URL/key")
		}
		mediaArchive.BeforeCopy = mediaProtection.Hold
	}
	favSvc := &service.FavoriteService{Fav: favRepo, Guard: mediaGuard,
		Media: mediaArchive}
	forwardMedia := &service.ForwardMediaService{
		Repo: &repository.ForwardMediaRepo{DB: pool}, Media: mediaArchive, Guard: mediaGuard, Files: fileRepo}
	stickerRepo := &repository.StickerRepo{DB: pool}
	stickerSvc := &service.StickerService{Stickers: stickerRepo, Files: fileRepo}
	countryRepo := &repository.CountryRepo{DB: pool}
	groupSvc := &service.GroupService{Moderation: contentModeration, Groups: groupRepo, Files: fileRepo, Users: userRepo, IM: imClient}
	forwardSvc := &service.ForwardService{Repo: forwardRepo, Client: imClient, Kafka: kafkaQueue, Media: forwardMedia}
	reportSvc := &service.ReportService{Reports: reportRepo}
	feedbackSvc := &service.FeedbackService{Feedbacks: feedbackRepo}
	appReleaseSvc := &service.AppReleaseService{Releases: appReleaseRepo, Storage: storageClient}

	// 短信网关：配置了阿里云短信签名+模板则真发，否则用 dev 网关（仅记日志）
	var smsGateway service.SMSGateway = service.DevSMSGateway{}
	if cfg.SMS.SignName != "" && cfg.SMS.TemplateCode != "" {
		smsGateway = &service.AliyunSMSGateway{
			AccessKeyID:     cfg.SMS.AccessKeyID,
			AccessKeySecret: cfg.SMS.AccessKeySecret,
			SignName:        cfg.SMS.SignName,
			TemplateCode:    cfg.SMS.TemplateCode,
			RegionID:        cfg.SMS.RegionID,
		}
	}
	countryH := &handler.CountryHandler{Repo: countryRepo}
	authH := &handler.AuthHandler{
		DB: pool, Cfg: cfg, Redis: redisClient, SMS: smsGateway,
		Restrictions: &repository.RestrictionRepo{DB: pool},
	}
	userH := &handler.UserHandler{Svc: userSvc}
	// 账号注销（Apple 5.1.1(v) 合规）：审计哈希复用服务端长期密钥 JWTSecret，
	// 换了密钥只会让历史哈希无法复现核对，不影响已完成的删除。
	accountDeletionH := &handler.AccountDeletionHandler{
		Svc: &service.AccountDeletionService{
			Deletions: &repository.AccountDeletionRepo{DB: pool},
			Users:     userRepo,
			IM:        imClient,
			HashKey:   cfg.JWTSecret,
		},
		Auth: authH,
	}
	contactH := &handler.ContactHandler{Svc: contactSvc}
	chatH := &handler.ChatHandler{Svc: chatSvc}
	groupH := &handler.GroupHandler{Svc: groupSvc}
	adminGroupH := &handler.AdminGroupHandler{Groups: groupSvc, Repo: groupSvc.Groups}
	fileH := &handler.FileHandler{Moderation: contentModeration, Storage: storageClient, Files: fileRepo}
	voiceH := &handler.VoiceHandler{Storage: storageClient}
	imH := &handler.IMHandler{Service: imSvc}
	if cfg.OpenIM.MobileDeliverySync {
		key := sha256.Sum256([]byte("im-app/mobile-delivery/v1\x00" + cfg.JWTSecret))
		imH.MobileDeliverySecret = hex.EncodeToString(key[:])
	}
	retentionH := &handler.GroupRetentionHandler{Reader: retentionVisibilityRepo}
	officialAnnouncements := handler.OfficialAnnouncementsHandler{Repo: repository.OfficialAnnouncementsRepo{DB: pool}}
	reportH := &handler.ReportHandler{Svc: reportSvc}
	feedbackH := &handler.FeedbackHandler{Svc: feedbackSvc}
	appReleaseH := &handler.AppReleaseHandler{Svc: appReleaseSvc}
	imInternalH := &handler.IMInternalHandler{Service: imAdminSvc}
	var apns *service.APNsService
	var pushSvc service.PushService // After-send audit must not also trigger APNs.
	if cfg.APNs.Enabled {
		apns, err = service.NewAPNsService(service.APNsConfig{KeyPath: cfg.APNs.KeyPath, KeyID: cfg.APNs.KeyID, TeamID: cfg.APNs.TeamID, Topic: cfg.APNs.Topic, Environment: cfg.APNs.Environment}, redisClient.Client)
		if err != nil {
			log.Fatalf("APNs configuration invalid: %v", err)
		}
		if cfg.OpenIM.MobileSessionTakeover {
			apns.ActiveMobileSession = func(ctx context.Context, userID, sessionID string) (bool, error) {
				if !cfg.OpenIM.MobileSeatEnabledFor(userID) {
					return true, nil
				}
				if sessionID == "" {
					return false, nil
				}
				return imSessions.ActiveMobilePush(ctx, userID, sessionID)
			}
		}
		apns.Policy = func(ctx context.Context, businessID string, message service.PushMessage) (bool, error) {
			active, err := userRepo.Active(ctx, businessID)
			if err != nil || !active {
				return false, err
			}
			senderBusinessID, err := im.BusinessIDFromUserID(message.SenderOpenIMID)
			if err != nil {
				return false, err
			}
			if message.GroupID == "" {
				peer, err := imAccessRepo.ResolvePeer(ctx, senderBusinessID, businessID)
				if err != nil {
					return false, err
				}
				if !peer.CanChat {
					return false, nil
				}
			} else {
				groupBusinessID, err := im.BusinessIDFromUserID(message.GroupID)
				if err != nil {
					return false, err
				}
				membership, err := imAccessRepo.ResolveGroup(ctx, businessID, groupBusinessID)
				if err != nil {
					return false, err
				}
				if membership.DenyReason == "group_inactive" || membership.DenyReason == "not_member" {
					return false, nil
				}
				// A member forbidden to send is still allowed to receive messages.
			}
			imID, err := im.UserIDFromBusinessID(businessID)
			if err != nil {
				return false, err
			}
			globalOpt, err := imClient.GlobalMsgRecvOpt(ctx, imID)
			if err != nil || globalOpt != 0 {
				return false, err
			}
			items, err := imClient.GetConversations(ctx, imID, []string{message.ConversationID})
			if err != nil {
				return false, err
			}
			// The offline callback has already applied global/mute options. A first message may precede conversation materialization.
			if len(items) == 0 {
				return true, nil
			}
			return items[0].RecvMsgOpt == 0 && !items[0].IsNotInGroup, nil
		}
	}
	apnsH := &handler.APNsHandler{Service: apns}
	webhookAccess := &service.IMWebhookAccess{Access: imAccessRepo, Redis: redisClient}
	openIMWebhookH := handler.NewOpenIMWebhookHandler(
		imAccessRepo, webhookAccess, imClient, &repository.RestrictionRepo{DB: pool}, redisClient,
		cfg.OpenIM.WebhookSecret, cfg.OpenIM.AdminUser, cfg.OpenIM.WebhookAllowCIDRs, pushSvc,
	)
	if apns != nil {
		openIMWebhookH.OfflinePusher = apns
	}
	// 安全提醒：配置了 webhook 密钥却没配来源 CIDR 白名单时，authorized 会整体拒绝所有回调，
	// 等同于 webhook 功能静默失效——显式打 warning，避免排查时一脸懵。
	if cfg.OpenIM.WebhookSecret != "" && len(cfg.OpenIM.WebhookAllowCIDRs) == 0 {
		log.Println("WARN: OPENIM_WEBHOOK_SECRET 已配置，但未配置 OPENIM_WEBHOOK_ALLOW_CIDRS；" +
			"OpenIM 回调来源 IP 不在白名单内将被全部拒绝（webhook 实际失效）")
	}
	openIMWebhookH.Moderation = contentModeration
	sensitiveWords := &repository.SensitiveWords{DB: pool}
	openIMWebhookH.Words = sensitiveWords
	groupSvc.Words = sensitiveWords
	openIMWebhookH.AccountActive = userRepo.Active
	openIMWebhookH.E2EEConversations = repository.E2EEConversationRepo{DB: pool}
	openIMWebhookH.E2EEConversationsEnabled = cfg.E2EEConversationsEnabled
	var pilot handler.E2EEPilotSource
	if cfg.E2EEDevicesEnabled {
		pilot = handler.NewE2EEPilotSource(pool, pilotKeys)
	}
	if cfg.E2EEConversationsEnabled {
		openIMWebhookH.E2EEPilot = pilot
	} else {
		openIMWebhookH.E2EEPilot = func(context.Context) (handler.E2EEPilotKeys, error) { return nil, nil }
	}
	forwardH := &handler.ForwardHandler{Svc: forwardSvc}
	adminForwardH := &handler.AdminForwardHandler{Forward: forwardSvc}
	adminUserH := &handler.AdminUserHandler{Restrictions: &repository.RestrictionRepo{DB: pool}, Client: imClient, Sessions: imSessions, LegacyHub: hub}
	adminMessageH := &handler.AdminMessageHandler{Client: imClient, DB: pool, IMAccess: imAccessRepo}
	favH := &handler.FavoriteHandler{Svc: favSvc}
	stickerH := &handler.StickerHandler{Svc: stickerSvc}

	r := gin.New()
	// 信任本机 nginx / Docker 网段，才能从 X-Forwarded-For / X-Real-IP 取真实客户端 IP。
	// 不信任时 ClientIP 恒为 127.0.0.1，短信 IP 限流会把全站用户当成同一人。
	_ = r.SetTrustedProxies([]string{
		"127.0.0.1", "::1",
		"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16",
	})
	// Media capability query tokens must not be persisted in access logs.
	loggerConfig := gin.LoggerConfig{SkipPaths: []string{"/api/v1/public/oss-media"}}
	if cfg.OpenIM.WebhookSecret != "" {
		base := "/internal/openim/webhooks/" + cfg.OpenIM.WebhookSecret
		loggerConfig.SkipPaths = append(loggerConfig.SkipPaths,
			base+"/callbackBeforeOfflinePushCommand",
			base+"/callbackBeforeSendSingleMsgCommand",
			base+"/callbackBeforeSendGroupMsgCommand",
			base+"/callbackAfterSendSingleMsgCommand",
			base+"/callbackAfterSendGroupMsgCommand",
			base+"/callbackBeforeAfterMsgCommand",
			base+"/callbackAfterDismissGroupCommand",
			base+"/callbackBeforeAddFriendCommand",
			base+"/callbackBeforeAddFriendAgreeCommand",
		)
	}
	r.Use(gin.LoggerWithConfig(loggerConfig), gin.Recovery())
	r.Use(corsMiddleware(cfg.CORSAllowOrigins))

	// health 限流：每 IP 每分钟最多 20 次，防止前端频繁轮询
	r.GET("/health", middleware.RateLimitIP(redisClient, 20, time.Minute, "health"), func(c *gin.Context) {
		if mediaProtection != nil {
			c.Header("X-IM-Media-Reference-Guard", infra.MediaGCProtocol)
		}
		c.JSON(http.StatusOK, gin.H{"status": "ok"})
	})
	if cfg.LegacyChatEnabled {
		r.GET("/ws", hub.HandleWS)
	}
	// webhook 回调：路径里的 secret 会被 SkipPaths 挡在访问日志外（避免密钥落盘），
	// 所以这里单独挂一层脱敏日志，记耗时和异常状态码。见 middleware.WebhookLog。
	webhooks := r.Group("/internal/openim/webhooks/:secret", middleware.WebhookLog())
	{
		webhooks.POST("/callbackBeforeSendSingleMsgCommand", openIMWebhookH.BeforeSingle)
		webhooks.POST("/callbackBeforeSendGroupMsgCommand", openIMWebhookH.BeforeGroup)
		webhooks.POST("/callbackBeforeOfflinePushCommand", openIMWebhookH.BeforeOfflinePush)
		webhooks.POST("/callbackAfterSendSingleMsgCommand", openIMWebhookH.AfterMessage)
		webhooks.POST("/callbackAfterSendGroupMsgCommand", openIMWebhookH.AfterMessage)
		webhooks.POST("/callbackBeforeAfterMsgCommand", openIMWebhookH.AfterMessage)
		webhooks.POST("/callbackAfterDismissGroupCommand", openIMWebhookH.AfterDismissGroup)
		webhooks.POST("/callbackBeforeAddFriendCommand", openIMWebhookH.BeforeFriendMutation)
		webhooks.POST("/callbackBeforeAddFriendAgreeCommand", openIMWebhookH.BeforeFriendMutation)
	}
	internalIM := r.Group("/internal/im")
	internalIM.Use(middleware.InternalAPIKey(cfg.IMInternalAPIKey))
	if mediaProtection != nil {
		internalIM.Use(middleware.ProtectMedia(mediaProtection))
	}
	{
		internalIM.POST("/messages", imInternalH.SendMessage)
		internalIM.GET("/health", imInternalH.Health)
		internalIM.POST("/reconcile", imInternalH.Reconcile)
		internalIM.GET("/outbox", imInternalH.ListOutbox)
		internalIM.POST("/outbox/:id/replay", imInternalH.ReplayOutbox)
	}

	// 管理后台内部接口（方案 A：admin 经 HTTP 调 server 执行业务逻辑 + OpenIM 同步）
	internalAdmin := r.Group("/internal/admin")
	internalAdmin.Use(middleware.InternalAPIKey(cfg.IMInternalAPIKey))
	if mediaProtection != nil {
		internalAdmin.Use(middleware.ProtectMedia(mediaProtection))
	}
	{
		internalAdmin.POST("/groups/:id/dismiss", adminGroupH.DismissGroup)
		internalAdmin.POST("/groups/:id/mute", adminGroupH.MuteGroup)
		internalAdmin.POST("/groups/:id/add-friend", adminGroupH.SetAddFriend)
		internalAdmin.POST("/group-member-limits/update", adminGroupH.UpdateMemberLimit)
		internalAdmin.POST("/forward-tasks/:id/cancel", adminForwardH.CancelForwardTask)
		internalAdmin.POST("/forward-tasks/:id/retry", adminForwardH.RetryForwardTask)
		internalAdmin.GET("/forward-settings", adminForwardH.GetForwardSettings)
		internalAdmin.GET("/forward-queue-metrics", adminForwardH.GetForwardQueueMetrics)
		internalAdmin.POST("/forward-settings/update", adminForwardH.UpdateForwardSettings)
		internalAdmin.POST("/users/:id/restriction", adminUserH.SetRestriction)
		internalAdmin.POST("/users/:id/status", adminUserH.SetUserStatus)
		internalAdmin.POST("/users/:id/sessions/revoke", adminUserH.RevokeSessions)
		internalAdmin.POST("/users/password/reset", adminUserH.ResetPassword)
		internalAdmin.POST("/users/:id/reset-profile", adminUserH.ResetProfile)
		internalAdmin.POST("/messages/:id/recall", adminMessageH.RecallMessage)
		internalAdmin.POST("/app-releases/uploads", appReleaseH.CreateUpload)
		internalAdmin.POST("/app-releases", appReleaseH.Publish)
		internalAdmin.GET("/app-releases", appReleaseH.List)
	}

	api := r.Group("/api/v1")
	{
		api.GET("/public/oss-media", fileH.OSSMedia)
		api.GET("/public/countries", countryH.Countries)
		api.GET("/public/app-release", middleware.RateLimitIP(redisClient, 30, time.Minute, "app-release"), appReleaseH.Check)
		// 线上 Nginx 只反代 /api/，本机 pack:wgt 走公网发布时用这组，仍要内部密钥
		adminRelease := api.Group("/admin")
		adminRelease.Use(middleware.InternalAPIKey(cfg.IMInternalAPIKey))
		if mediaProtection != nil {
			adminRelease.Use(middleware.ProtectMedia(mediaProtection))
		}
		{
			adminRelease.POST("/app-releases/uploads", appReleaseH.CreateUpload)
			adminRelease.POST("/app-releases", appReleaseH.Publish)
			adminRelease.GET("/app-releases", appReleaseH.List)
		}
		api.POST("/auth/sms/send", authH.SendSMS)
		api.POST("/auth/login", authH.Login)
		api.POST("/auth/login/sms", authH.LoginSMS)
		api.POST("/auth/register", authH.Register)
		api.POST("/auth/token/refresh", authH.RefreshToken)
		api.POST("/auth/password/reset", authH.ResetPassword)
		api.POST("/auth/logout", authH.Logout)

		if imH.MobileDeliverySecret != "" {
			mobileDelivery := &handler.MobileDeliveryHandler{Sessions: imSessions}
			delivery := api.Group("/im/mobile-delivery", middleware.AuthRequired(imH.MobileDeliverySecret, func(ctx context.Context, userID, sessionID string) (bool, error) {
				if !cfg.OpenIM.MobileDeliveryEnabledFor(userID) {
					return false, nil
				}
				return imSessions.Active(ctx, userID, sessionID)
			}), middleware.ActiveAccount(userRepo.Active))
			delivery.GET("", mobileDelivery.List)
			delivery.POST("/ack", mobileDelivery.Acknowledge)
		}
		auth := api.Group("")
		auth.Use(apiAuth, middleware.ActiveCredential(userRepo.ActiveCredential), middleware.TouchLastSeen(userRepo.TouchLastSeen), middleware.NoStore())
		if mediaProtection != nil {
			auth.Use(middleware.ProtectMedia(mediaProtection))
		}
		deviceRepo := repository.NewE2EEDeviceRepo(pool, cfg.E2EEDeviceSecret())
		handler.RegisterE2EEPilotStatus(auth, pilot, cfg.E2EEConversationsEnabled)
		handler.RegisterE2EEDeviceRoutes(auth, deviceRepo, pilot, redisClient)
		if cfg.E2EEKeyPackagesEnabled {
			handler.RegisterE2EEKeyPackageRoutes(auth, deviceRepo, pilot, redisClient)
		}
		if cfg.E2EEConversationsEnabled {
			handler.RegisterE2EEConversationRoutes(auth, repository.E2EEConversationRepo{DB: pool}, pilot, redisClient)
		}
		{
			auth.POST("/auth/logout-all", authH.LogoutAll)
			auth.GET("/me", userH.Profile)
			auth.GET("/config/features", (&handler.ConfigHandler{DB: pool}).Features)
			auth.PATCH("/me", userH.UpdateProfile)
			// 账号注销：先出前置检查（群主等阻碍项），确认后再物理删除
			auth.GET("/me/deletion-preview", accountDeletionH.Preview)
			auth.POST("/me/account/delete", middleware.RateLimitIP(redisClient, 10, time.Minute, "account-delete"), accountDeletionH.Delete)
			auth.PUT("/me/public-id", userH.UpdatePublicID)
			auth.POST("/me/password/verify", userH.VerifyPassword)
			auth.PUT("/me/password", userH.ChangePassword)
			auth.GET("/me/privacy-settings", userH.GetPrivacySettings)
			auth.POST("/me/privacy-settings", userH.UpdatePrivacySettings)
			auth.GET("/me/qrcode", userH.Qrcode)
			auth.POST("/users/qrcode/resolve", userH.ResolveUserQRCode)
			auth.GET("/users/search", userH.Search)
			auth.GET("/users/:id", userH.GetUser)
			auth.GET("/official-announcements", officialAnnouncements.List)
			auth.POST("/official-announcements/read", officialAnnouncements.MarkRead)
			auth.GET("/report-reasons", reportH.ListReasons)
			auth.POST("/reports", reportH.Create)
			auth.POST("/feedbacks", feedbackH.Create)

			if cfg.LegacyChatEnabled {
				auth.GET("/conversations", chatH.ListConversations)
				auth.POST("/conversations/read-all", chatH.ReadAll)
				auth.GET("/conversations/:id/messages", chatH.ListMessages)
				auth.POST("/conversations/:id/messages", chatH.SendMessage)
				auth.GET("/contacts/:id/conversation", contactH.GetConversation)
			}

			auth.GET("/contacts", contactH.ListContacts)
			auth.GET("/contacts/:id", contactH.GetContact)
			auth.PATCH("/contacts/:id", contactH.UpdateContact)
			auth.DELETE("/contacts/:id", contactH.DeleteContact)
			auth.GET("/contacts/blocked", contactH.ListBlockedContacts)
			auth.POST("/contacts/:id/block", contactH.BlockContact)
			auth.DELETE("/contacts/:id/block", contactH.UnblockContact)

			auth.GET("/contact-tags", contactH.ListTags)
			auth.POST("/contact-tags", contactH.CreateTag)
			auth.PATCH("/contact-tags/:tagId", contactH.UpdateTag)
			auth.DELETE("/contact-tags/:tagId", contactH.DeleteTag)
			auth.GET("/contact-tags/:tagId/members", contactH.ListTagMembers)
			auth.PUT("/contact-tags/:tagId/members", contactH.SetTagMembers)

			auth.GET("/groups", contactH.ListGroups)
			auth.GET("/groups/member-matches", contactH.SearchGroupMemberMatches)
			auth.POST("/groups", groupH.Create)
			auth.POST("/groups/qrcode/resolve", groupH.ResolveQRCode)
			auth.POST("/groups/qrcode/join", groupH.JoinByQRCode)
			auth.GET("/groups/detail", groupH.DetailStatic)
			auth.GET("/groups/pending-join-requests", groupH.PendingJoinRequests)
			auth.GET("/groups/:id", groupH.Detail)
			auth.GET("/group-members", groupH.Members)
			auth.GET("/groups/:id/qrcode", groupH.Qrcode)
			auth.POST("/groups/:id/join", groupH.Join)
			auth.POST("/groups/:id/invitations", groupH.InviteMembers)
			auth.POST("/groups/:id/join-requests", groupH.CreateJoinRequest)
			auth.GET("/groups/:id/join-requests", groupH.ListJoinRequests)
			auth.POST("/groups/:id/join-requests/:requestId/approve", groupH.ApproveJoinRequest)
			auth.POST("/groups/:id/join-requests/:requestId/reject", groupH.RejectJoinRequest)
			auth.PUT("/groups/:id/members/:userId/role", groupH.UpdateMemberRole)
			auth.POST("/group-members/mute", groupH.MuteMember)
			auth.POST("/group-members/unmute", groupH.UnmuteMember)
			auth.POST("/group-members/purge-messages", groupH.PurgeMemberMessages)
			auth.DELETE("/groups/:id/members/:userId", groupH.RemoveMember)
			auth.GET("/groups/:id/message-purges", groupH.MessagePurges)
			auth.PUT("/groups/:id/me/nickname", groupH.UpdateMyNickname)
			auth.PUT("/groups/:id/remark", groupH.UpdateGroupRemark)
			auth.PUT("/groups/:id/members/:userId/remark", groupH.UpdateMemberRemark)
			auth.POST("/groups/settings/update", groupH.UpdateSettings)
			auth.POST("/groups/public-id/update", groupH.UpdatePublicID)
			auth.GET("/group-announcements", groupH.ListAnnouncementHistory)
			auth.POST("/group-announcements/create", groupH.CreateAnnouncement)
			auth.POST("/group-announcements/update", groupH.UpdateAnnouncement)
			auth.POST("/group-announcements/delete", groupH.DeleteAnnouncement)
			auth.POST("/groups/reports", groupH.CreateReport)
			auth.POST("/groups/:id/leave", groupH.Leave)
			auth.POST("/groups/:id/dismiss", groupH.Dismiss)
			auth.GET("/groups/:id/dissolved", groupH.DissolvedInfo)
			auth.POST("/groups/:id/dissolved/remove", groupH.RemoveDissolvedGroup)
			auth.POST("/group-invitations/:token/accept", groupH.AcceptInvitation)
			auth.GET("/friend-requests", contactH.ListFriendRequests)
			auth.POST("/friend-requests/sync", contactH.ListFriendRequests)
			auth.POST("/friend-requests", contactH.CreateFriendRequest)
			auth.POST("/group-friend-requests", contactH.CreateGroupFriendRequest)
			auth.POST("/friend-requests/:id/accept", contactH.AcceptFriendRequest)
			auth.POST("/friend-requests/:id/reject", contactH.RejectFriendRequest)

			if storageClient.Available() {
				auth.POST("/files/presign", fileH.Presign)
			} else {
				auth.POST("/files/presign", handler.DevPresign)
			}
			auth.POST("/files/uploads", fileH.Uploads)
			auth.POST("/files/uploads/complete", fileH.Complete)
			auth.GET("/files", fileH.Get)
			// 网页端语音上传：后端统一转码成 m4a，解决 iOS AVPlayer 不支持 opus-in-webm
			auth.POST("/files/voice", voiceH.UploadVoice)

			auth.POST("/im/token", imH.Token)
			auth.GET("/im/group-retention/states", retentionH.States)
			auth.GET("/im/peers/:businessUserId", imH.Peer)
			auth.GET("/im/groups/:businessGroupId", imH.Group)
			auth.GET("/im/groups/by-im/:imGroupId", imH.GroupByIM)

			// 会话设置配置接口（IM 有的都要出）：免打扰/置顶/阅后即焚/消息定时销毁/备注/@强提醒/草稿/已读/全局免打扰
			// peerType ∈ {c2c, group}，peerId 为业务好友 ID 或业务群 ID（后端拼 conversationId）
			auth.GET("/im/conversations/:peerType/:peerId", imH.GetConversation)
			auth.PATCH("/im/conversations/:peerType/:peerId", imH.UpdateConversation)
			auth.POST("/im/conversations/recent-messages", imH.RecentMessages)
			auth.GET("/im/group-history-previews", imH.GroupHistoryPreviews)
			auth.POST("/im/conversation-messages/clear", imH.ClearConversationMessages)
			auth.POST("/im/messages/recall", imH.RecallMessage)
			auth.POST("/im/message-send-failures", imH.ReportSendFailure)
			auth.POST("/im/group-read-cursors/report", imH.ReportGroupReadCursor)
			auth.GET("/im/group-read-state", imH.GroupReadState)
			auth.POST("/im/conversations/:peerType/:peerId/read", imH.MarkConversationRead)
			auth.PUT("/im/me/global-msg-recv-opt", imH.SetGlobalMsgRecvOpt)

			// 消息推送（来消息提示）：前端注册/注销设备推送凭证
			auth.POST("/im/me/apns-token", apnsH.Register)
			auth.POST("/im/me/apns-token/unregister", apnsH.Unregister)
			auth.POST("/im/me/push-token", imH.RegisterPushToken)
			auth.DELETE("/im/me/push-token", imH.UnregisterPushToken)

			// 新增写接口全部使用静态路径 + JSON body；旧 GET 动态路径仅保留兼容。
			auth.POST("/forward-tasks", forwardH.Create)
			auth.POST("/forward-media/preserve", forwardH.PreserveMedia)
			auth.POST("/forward-batches", forwardH.CreateBatch)
			auth.GET("/forward-tasks", forwardH.List)
			auth.GET("/forward-tasks/:id", forwardH.GetLegacy)
			auth.GET("/forward-task-progress", forwardH.Progress)
			auth.GET("/forward-task-targets", forwardH.ListTargets)
			auth.POST("/forward-task-targets/add", forwardH.AddTargets)
			auth.POST("/forward-task-targets/generate", forwardH.GenerateTargets)
			auth.POST("/forward-task-targets/remove", forwardH.RemoveTargets)
			auth.POST("/forward-task-targets/clear", forwardH.ClearTargets)
			auth.POST("/forward-tasks/submit", forwardH.Submit)
			auth.POST("/forward-tasks/cancel", forwardH.Cancel)
			auth.POST("/forward-tasks/retry", forwardH.Retry)
			auth.POST("/forward-tasks/pause", forwardH.Pause)
			auth.POST("/forward-tasks/resume", forwardH.Resume)

			// 收藏
			auth.POST("/favorites/list", favH.List)
			auth.POST("/favorites", favH.Create)
			auth.DELETE("/favorites/:favoriteId", favH.Delete)

			// 我的表情
			auth.GET("/stickers", stickerH.List)
			auth.POST("/stickers", stickerH.Create)
			auth.POST("/stickers/delete", stickerH.Delete)
		}
	}

	srv := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           r,
		ReadHeaderTimeout: 10 * time.Second,
	}

	workerCtx, stopWorker := context.WithCancel(context.Background())
	if !startWorkers {
		log.Println("API serving HTTP with background workers disabled")
	} else {
		if apns != nil {
			if err := apns.Start(workerCtx); err != nil {
				log.Fatalf("APNs queue initialization failed: %v", err)
			}
		}
		if cfg.FavoriteArchiveWorkerEnabled {
			if cfg.StorageBackend() != "oss" {
				log.Fatal("legacy favorite archive worker requires OSS")
			}
			go (&service.LegacyFavoriteArchiveWorker{Pending: favRepo, Archiver: favSvc}).Run(workerCtx)
			log.Println("legacy favorite archive worker enabled; bounded copying only, no source deletion")
		}
		if cfg.GroupRetentionMode != "off" {
			if err := db.RequireColumns(workerCtx, pool, map[string][]string{
				"group_retention_jobs": {"id", "group_id", "run_day", "status", "lease_token", "plan", "committed_watermark"},
			}); err != nil {
				log.Fatalf("retention schema check: %v; requires 054_group_retention_plans.sql", err)
			}
			retentionRepo := &repository.GroupRetentionRepo{DB: pool, GroupIDs: cfg.GroupRetentionGroupIDs}
			retentionScheduler := &service.GroupRetentionScheduler{Store: retentionRepo}
			if cfg.GroupRetentionMode == "queue_only" {
				go retentionScheduler.RunQueueOnly(workerCtx)
				log.Println("group retention queue_only enabled; no messages/files are deleted and no client cleanup state is published")
			} else {
				if err := db.RequireColumns(workerCtx, pool, map[string][]string{
					"group_retention_applications": {"job_id", "status", "attempts", "lease_token", "locked_until", "next_attempt_at"},
				}); err != nil {
					log.Fatalf("retention apply schema requires migration 055: %v", err)
				}
				adapter, err := service.NewRetentionHTTPAdapter(cfg.GroupRetentionAdapterURL, cfg.GroupRetentionAdapterKey)
				if err != nil {
					log.Fatal("invalid private retention adapter")
				}
				worker := &service.GroupRetentionWorker{Scheduler: retentionScheduler,
					Applier: &service.GroupRetentionApplier{Store: retentionRepo}, Provider: adapter}
				go worker.Run(workerCtx)
				log.Println("group retention visibility_only enabled; source messages and OSS files remain protected")
			}
		}
		if kafkaQueue.Available() {
			outboxPublisher := &service.ForwardOutboxPublisher{
				Repo: forwardRepo, Kafka: kafkaQueue,
				BatchSize: 20, PollInterval: time.Duration(cfg.Forward.PollSeconds) * time.Second,
				LockTTL: time.Minute,
			}
			go outboxPublisher.Run(workerCtx)
			log.Printf("forward Kafka enabled: brokers=%s topic=%s group=%s",
				cfg.Kafka.Brokers, cfg.Kafka.Topic, cfg.Kafka.GroupID)
		} else {
			log.Println("forward Kafka disabled: tasks remain persisted in the outbox until Kafka is configured")
		}
		if imClient.Available() {
			imWorker := &service.IMSyncWorker{
				Outbox: imOutboxRepo, Users: userRepo, Groups: groupRepo, Access: imAccessRepo, Client: imClient,
				BatchSize: 20, MaxAttempts: 10, PollInterval: 2 * time.Second,
			}
			go imWorker.Run(workerCtx)
			if cfg.Forward.WorkerEnabled {
				forwardWorker := &service.ForwardWorker{
					Repo: forwardRepo, Client: imClient, Kafka: kafkaQueue,
					Media:     forwardMedia,
					BatchSize: cfg.Forward.BatchSize, MaxAttempts: cfg.Forward.MaxAttempts,
					Concurrency: cfg.Forward.Concurrency, QPS: cfg.Forward.QPS,
					PollInterval: time.Duration(cfg.Forward.PollSeconds) * time.Second,
					LockTTL:      time.Duration(cfg.Forward.LockSeconds) * time.Second,
				}
				go forwardWorker.RunPolling(workerCtx)
				log.Printf("forward worker enabled: batch=%d concurrency=%d qps=%d",
					cfg.Forward.BatchSize, cfg.Forward.Concurrency, cfg.Forward.QPS)
			}
		} else {
			log.Println("OpenIM sync worker disabled: OPENIM_API_URL or OPENIM_SECRET is missing")
		}
	}

	go func() {
		log.Printf("IM API listening on %s", cfg.HTTPAddr)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("listen: %v", err)
		}
	}()

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit
	stopWorker()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = srv.Shutdown(ctx)
}

// corsMiddleware 跨域处理。配置了允许源白名单时，仅对白名单内的 Origin 回显
// （并允许携带凭证）；未配置白名单时回退为通配 *（仅建议本地开发）。
func corsMiddleware(allowedOrigins []string) gin.HandlerFunc {
	allowed := make(map[string]struct{}, len(allowedOrigins))
	allowAll := len(allowedOrigins) == 0
	for _, o := range allowedOrigins {
		o = strings.TrimSpace(o)
		switch o {
		case "":
			continue
		case "*":
			allowAll = true
		default:
			allowed[o] = struct{}{}
		}
	}
	return func(c *gin.Context) {
		origin := c.GetHeader("Origin")
		switch {
		case allowAll:
			c.Header("Access-Control-Allow-Origin", "*")
		case origin != "":
			if _, ok := allowed[origin]; ok {
				c.Header("Access-Control-Allow-Origin", origin)
				c.Header("Access-Control-Allow-Credentials", "true")
				c.Header("Vary", "Origin")
			}
		}
		c.Header("Access-Control-Allow-Headers", "Authorization, Content-Type")
		c.Header("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
		if c.Request.Method == http.MethodOptions {
			c.AbortWithStatus(http.StatusNoContent)
			return
		}
		c.Next()
	}
}
