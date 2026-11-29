import UIKit
import IMCore

private final class ConversationRowCell: UITableViewCell {
    let avatar = NativeRemoteImageView()
    let name = UILabel()
    let preview = UILabel()
    let time = UILabel()
    private let muteLabel = UILabel()
    let line = UIView()
    private let unread = NativeCountBadge()
    var unreadCount = 0 { didSet { if oldValue != unreadCount { updateUnreadBadge() } } }
    var muted = false { didSet { if oldValue != muted { updateUnreadBadge() } } }
    var joinRequestPending = false { didSet { if oldValue != joinRequestPending { updateUnreadBadge() } } }

    private func updateUnreadBadge() {
        muteLabel.isHidden = !muted
        unread.setCount(joinRequestPending ? 1 : unreadCount, muted: joinRequestPending || muted)
        if joinRequestPending { unread.accessibilityLabel = "待审核入群申请" }
        setNeedsLayout()
    }

    override init(style: UITableViewCell.CellStyle, reuseIdentifier: String?) {
        super.init(style: style, reuseIdentifier: reuseIdentifier)
        selectionStyle = .none
        backgroundColor = NativeChatColor.surface
        avatar.image = NativeUITheme.image("uni_avatar_1")
        avatar.contentMode = .scaleAspectFill
        avatar.clipsToBounds = true
        [avatar, name, preview, time, muteLabel, unread, line].forEach { contentView.addSubview($0) }
#if DEBUG
        name.text = "样例会话"
        preview.text = "这是本机样例会话，不会发送到服务器。"
#endif
        name.textColor = NativeChatColor.body
        name.lineBreakMode = .byTruncatingTail
        preview.textColor = NativeChatColor.secondary
        time.textColor = NativeChatColor.secondary
        time.lineBreakMode = .byClipping
        time.numberOfLines = 1
        time.text = "本地"
        muteLabel.text = "免打扰"; muteLabel.textColor = NativeChatColor.secondary
        muteLabel.isHidden = true
        line.backgroundColor = NativeChatColor.line
    }

    override func prepareForReuse() {
        super.prepareForReuse()
        avatar.cancel()
        preview.attributedText = nil
    }

    required init?(coder: NSCoder) { fatalError("不使用 Storyboard") }

    override func layoutSubviews() {
        super.layoutSubviews()
        let r: (CGFloat) -> CGFloat = { NativeUITheme.rpx($0, width: self.bounds.width) }
        avatar.frame = CGRect(x: r(40), y: r(24), width: r(96), height: r(96))
        avatar.layer.cornerRadius = r(48)
        let bodyX = r(160)
        let bodyWidth = bounds.width - bodyX - r(40)
        time.font = .systemFont(ofSize: r(24))
        time.textAlignment = .right
        let measured = (time.text as NSString?)?.size(withAttributes: [.font: time.font as Any]).width ?? 0
        let fitted = measured > 0 ? ceil(measured) + 1 : 0
        let timeWidth = min(fitted, max(0, bounds.width - bodyX - r(56)))
        time.lineBreakMode = timeWidth < fitted ? .byTruncatingTail : .byClipping
        let timeX = bounds.width - r(40) - timeWidth
        time.frame = CGRect(x: timeX, y: r(29), width: timeWidth, height: r(34))
        let nameLimit = timeWidth > 0 ? timeX - r(16) : bounds.width - r(40)
        name.frame = CGRect(x: bodyX, y: r(27), width: max(0, nameLimit - bodyX), height: r(40))
        name.font = .systemFont(ofSize: r(32), weight: .medium)
        let badgeDiameter: CGFloat = (joinRequestPending || muted) ? 6 : 16
        unread.frame = CGRect(x: bounds.width - r(40) - badgeDiameter, y: r(97) - badgeDiameter / 2, width: badgeDiameter, height: badgeDiameter)
        let trailing = unread.isHidden ? 0 : badgeDiameter + 8
        let muteWidth = muted ? r(70) : 0
        muteLabel.font = .systemFont(ofSize: r(20)); muteLabel.textAlignment = .right
        muteLabel.frame = CGRect(x: bounds.width - r(40) - trailing - muteWidth, y: r(79), width: muteWidth, height: r(36))
        preview.frame = CGRect(x: bodyX, y: r(79), width: max(0, bodyWidth - trailing - muteWidth - (muted ? r(12) : 0)), height: r(36))
        preview.font = .systemFont(ofSize: r(26))
        line.frame = CGRect(x: 0, y: bounds.height - r(1), width: bounds.width, height: r(1))
    }
}

enum NativeMainMode {
#if DEBUG
    case localSample
#endif
    case realAccount(NativeIMService)
}

@MainActor
final class SampleMainViewController: UIViewController, UITableViewDataSource, UITableViewDelegate, UITextFieldDelegate {
    private let mode: NativeMainMode
    private let header = UIView()
    private let titleLabel = UILabel()
    private let more = UIButton(type: .system)
    private let add = NativeUITheme.imageButton("uni_icon_plus", accessibility: "添加")
    private let sampleNotice = UILabel()
    private let searchBox = UIView()
    private let search = UITextField()
    private let searchIcon = UIImageView(image: UIImage(systemName: "magnifyingglass"))
    private let filter = UIButton(type: .system)
    private let table = UITableView(frame: .zero, style: .plain)
    private let empty = UILabel()
    private let profilePanel = UIScrollView()
    private let profileAvatar = UIImageView(image: NativeUITheme.image("uni_avatar_1"))
    private let profileName = UILabel()
    private let profileFields = UILabel()
    private let profileWarning = UILabel()
    private let tabbar = UIView()
    private var tabs: [UIButton] = []
    private var tabImages: [UIImageView] = []
    private var tabLabels: [UILabel] = []
    private let chatUnread = NativeCountBadge()
    private let contactsUnread = NativeCountBadge()
    private var currentTab = 1
    private var unreadOnly = false
#if DEBUG
    private var latestPreview = "这是本机样例会话，不会发送到服务器。"
    private let conversation: LocalSampleConversation?
#endif
    private lazy var pendingJoins = chat.map { NativePendingRequests(service: $0, source: .groupJoins(groupID: nil)) }
    private lazy var pendingFriends = chat.map { NativePendingRequests(service: $0, source: .friends) }
    private var chatObserver: UUID?
    private let conversationRefresh = UIRefreshControl()
    private let loadMore = UIButton(type: .system)
    private let announcementRow = UIButton(type: .system)
    private lazy var announcementIcon: UIImage? = {
        guard let logo = NativeUITheme.image("uni_logo") else { return nil }
        let bounds = CGRect(x: 0, y: 0, width: 44, height: 44)
        return UIGraphicsImageRenderer(size: bounds.size).image { _ in
            UIBezierPath(roundedRect: bounds, cornerRadius: 11).addClip()
            logo.draw(in: bounds)
        }.withRenderingMode(.alwaysOriginal)
    }()
    private var announcementSummary: NativeOfficialAnnouncementPage?
    private var announcementTask: Task<Void, Never>?
    private var contactsPage: NativeContactsViewController?
    private var minePage: NativeMineViewController?
    private struct RenderedConversation: Equatable {
        let conversation: NativeConversation
        let title: String
        let preview: String
        let timestamp: Int64
        let unread: Int
        let joinRequestPending: Bool

        func hasSamePresentation(as other: Self) -> Bool {
            preview == other.preview && timestamp == other.timestamp && unread == other.unread
                && joinRequestPending == other.joinRequestPending && title == other.title
                && conversation.avatar == other.conversation.avatar && conversation.type == other.conversation.type
                && conversation.muted == other.conversation.muted
                && conversation.groupAtType == other.conversation.groupAtType
        }
    }
    private var renderedConversations: [RenderedConversation] = []

    init(mode: NativeMainMode) {
        self.mode = mode
#if DEBUG
        if case .localSample = mode { self.conversation = LocalSampleConversation() }
        else { self.conversation = nil }
#endif
        super.init(nibName: nil, bundle: nil)
    }

    required init?(coder: NSCoder) { fatalError("不使用 Storyboard") }

    private var realAccount: BusinessAccountSession? {
        if case .realAccount(let chat) = mode { return chat.account }
        return nil
    }
    override var preferredStatusBarStyle: UIStatusBarStyle {
        if currentTab == 2, realAccount != nil { return .lightContent }
        return traitCollection.userInterfaceStyle == .dark ? .lightContent : .darkContent
    }
    private var chat: NativeIMService? {
        if case .realAccount(let chat) = mode { return chat }
        return nil
    }
    private var filteredConversations: [NativeConversation] {
        let keyword = (search.text ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
        guard let chat else { return [] }
        return chat.conversationsWithForwardPreviews.filter {
            (!unreadOnly || chat.conversationUnread($0) > 0) &&
            (keyword.isEmpty || chat.conversationTitle($0).localizedCaseInsensitiveContains(keyword) || chat.conversationPreview($0).localizedCaseInsensitiveContains(keyword))
        }
    }

    override func viewWillAppear(_ animated: Bool) {
        super.viewWillAppear(animated)
        navigationController?.setNavigationBarHidden(true, animated: animated)
        if let chat = chat, chatObserver == nil { chatObserver = chat.observe { [weak self] in self?.refreshTab() } }
        pendingJoins?.start { [weak self] in self?.refreshTab() }
        pendingFriends?.start { [weak self] in self?.refreshTab() }
#if DEBUG
        guard let conversation = conversation else { refreshTab(); return }
        Task { [weak self] in
            let messages = await conversation.snapshot()
            guard let self = self else { return }
            self.latestPreview = messages.last?.text ?? "暂无消息"
            self.refreshTab()
        }
#else
        refreshTab()
#endif
    }

    override func viewDidAppear(_ animated: Bool) {
        super.viewDidAppear(animated)
        prepareVisibleGroupPreviews()
        refreshOfficialAnnouncements()
    }

    override func viewWillDisappear(_ animated: Bool) {
        super.viewWillDisappear(animated)
        announcementTask?.cancel()
        chat?.prepareVisibleGroupPreviews([])
        if let chatObserver = chatObserver { chat?.removeObserver(chatObserver) }
        chatObserver = nil
        pendingJoins?.stop()
        pendingFriends?.stop()
    }

    override func viewDidDisappear(_ animated: Bool) {
        super.viewDidDisappear(animated)
        // 只在真正离开导航栈后退出，取消的交互式返回不注销仍可见的账号。
        if let chat = chat, navigationController?.viewControllers.contains(where: { $0 === self }) != true {
            Task { await chat.logout() }
        }
    }

    override func viewDidLoad() {
        super.viewDidLoad()
        view.backgroundColor = NativeChatColor.surface
        NativeUITheme.useCustomScrollEdges(table)
        [header, sampleNotice, searchBox, filter, table, empty, profilePanel, tabbar].forEach { view.addSubview($0) }
        [titleLabel, more, add].forEach { header.addSubview($0) }
        titleLabel.textColor = NativeChatColor.body
        more.setImage(UIImage(systemName: "ellipsis"), for: .normal)
        more.tintColor = NativeChatColor.body
        more.accessibilityLabel = "更多"
        more.addTarget(self, action: #selector(showMore), for: .touchUpInside)
        add.setImage(NativeUITheme.image("uni_icon_plus")?.withRenderingMode(.alwaysTemplate), for: .normal)
        add.tintColor = NativeChatColor.body
        add.addTarget(self, action: #selector(showAdd), for: .touchUpInside)
#if DEBUG
        sampleNotice.text = chat?.statusText ?? NativeUITheme.sampleNotice
#else
        sampleNotice.text = chat?.statusText
#endif
        sampleNotice.isHidden = chat != nil && chat?.shouldShowStatusBanner == false
        sampleNotice.isUserInteractionEnabled = true
        sampleNotice.addGestureRecognizer(UITapGestureRecognizer(target: self, action: #selector(refreshRealConversations)))
        sampleNotice.textColor = NativeChatColor.secondary
        sampleNotice.textAlignment = .center
        sampleNotice.font = .systemFont(ofSize: 11)
        sampleNotice.backgroundColor = NativeChatColor.field
        searchBox.backgroundColor = NativeChatColor.field
        searchBox.addSubview(searchIcon)
        searchBox.addSubview(search)
        searchIcon.tintColor = UIColor(hex: 0x8a8f9c)
        search.placeholder = "搜索聊天 / 关键词"
        search.clearButtonMode = .whileEditing
        search.textColor = NativeChatColor.body
        search.returnKeyType = .search
        search.addTarget(self, action: #selector(searchChanged), for: .editingChanged)
        search.delegate = self
        filter.setTitleColor(NativeChatColor.secondary, for: .normal)
        filter.addTarget(self, action: #selector(showFilter), for: .touchUpInside)
        table.separatorStyle = .none
        table.backgroundColor = NativeChatColor.surface
        table.dataSource = self
        table.delegate = self
        table.register(ConversationRowCell.self, forCellReuseIdentifier: "conversation")
        table.keyboardDismissMode = .onDrag
        conversationRefresh.addTarget(self, action: #selector(refreshRealConversations), for: .valueChanged)
        if chat != nil { table.refreshControl = conversationRefresh }
        announcementRow.addTarget(self, action: #selector(openOfficialAnnouncements), for: .touchUpInside)
        NotificationCenter.default.addObserver(self, selector: #selector(refreshOfficialAnnouncements),
                                               name: UIApplication.didBecomeActiveNotification, object: nil)
        loadMore.setTitle("加载更多会话", for: .normal)
        loadMore.frame.size.height = 44
        loadMore.addTarget(self, action: #selector(loadMoreConversations), for: .touchUpInside)
        empty.textAlignment = .center
        empty.textColor = NativeChatColor.body
        empty.numberOfLines = 0
        configureProfile()
        if let chat = chat {
            let contacts = NativeContactsViewController(service: chat) { [weak self] in self?.showGroupCreationSuccess() }
            let mine = NativeMineViewController(service: chat)
            for child in [contacts as UIViewController, mine as UIViewController] { addChild(child); view.insertSubview(child.view, belowSubview: tabbar); child.didMove(toParent: self) }
            contactsPage = contacts; minePage = mine
        }
        tabbar.backgroundColor = NativeChatColor.surface
        tabbar.layer.shadowColor = UIColor.black.cgColor
        tabbar.layer.shadowOpacity = 0.05
        tabbar.layer.shadowOffset = CGSize(width: 0, height: -1)
        tabbar.layer.shadowRadius = 3
        for (index, title) in ["通讯录", "聊天", "我的"].enumerated() {
            let button = UIButton(type: .custom)
            button.tag = index
            button.addTarget(self, action: #selector(selectTab(_:)), for: .touchUpInside)
            let icon = UIImageView()
            icon.contentMode = .scaleAspectFit
            let label = UILabel()
            label.text = title
            label.textAlignment = .center
            button.addSubview(icon)
            button.addSubview(label)
            if index == 1 { button.addSubview(chatUnread) }
            if index == 0 { button.addSubview(contactsUnread) }
            tabbar.addSubview(button)
            tabs.append(button)
            tabImages.append(icon)
            tabLabels.append(label)
        }
        refreshTab()
    }

    override func viewDidLayoutSubviews() {
        super.viewDidLayoutSubviews()
        let width = view.bounds.width
        let r: (CGFloat) -> CGFloat = { NativeUITheme.rpx($0, width: width) }
        let top = view.safeAreaInsets.top
        header.frame = CGRect(x: 0, y: top, width: width, height: r(96))
        titleLabel.frame = CGRect(x: r(40), y: 0, width: width / 2, height: r(96))
        titleLabel.font = .systemFont(ofSize: r(48), weight: .bold)
        more.frame = CGRect(x: width - r(176), y: r(16), width: r(64), height: r(64))
        more.setPreferredSymbolConfiguration(UIImage.SymbolConfiguration(pointSize: r(40), weight: .semibold), forImageIn: .normal)
        add.frame = CGRect(x: width - r(104), y: r(16), width: r(64), height: r(64))
        add.imageEdgeInsets = UIEdgeInsets(top: r(8), left: r(8), bottom: r(8), right: r(8))
        let statusBottom = sampleNotice.isHidden ? header.frame.maxY : header.frame.maxY + 24
        sampleNotice.frame = CGRect(x: 0, y: header.frame.maxY, width: width, height: 24)
        searchBox.frame = CGRect(x: r(40), y: statusBottom + r(16), width: width - r(80), height: r(72))
        searchBox.layer.cornerRadius = r(8)
        searchIcon.frame = CGRect(x: r(32), y: (r(72) - 16) / 2, width: 16, height: 16)
        search.frame = CGRect(x: r(32) + 16 + r(16), y: 0, width: searchBox.bounds.width - r(72) - 16, height: r(72))
        search.font = .systemFont(ofSize: r(28))
        filter.frame = CGRect(x: width - r(160), y: searchBox.frame.maxY + r(16), width: r(120), height: r(40))
        filter.titleLabel?.font = .systemFont(ofSize: r(24))
        let tabHeight = r(144) + view.safeAreaInsets.bottom
        tabbar.frame = CGRect(x: 0, y: view.bounds.height - tabHeight, width: width, height: tabHeight)
        for index in 0..<tabs.count {
            tabs[index].frame = CGRect(x: CGFloat(index) * width / 3, y: r(16), width: width / 3, height: r(112))
            tabImages[index].frame = CGRect(x: (width / 3 - r(48)) / 2, y: r(14), width: r(48), height: r(48))
            tabLabels[index].frame = CGRect(x: 0, y: r(66), width: width / 3, height: r(32))
            tabLabels[index].font = .systemFont(ofSize: r(24))
        }
        chatUnread.frame = CGRect(x: width / 6 + r(10), y: r(3),
                                  width: r(chatUnread.displaysDot ? 12 : 50), height: r(chatUnread.displaysDot ? 12 : 32))
        contactsUnread.frame = CGRect(x: width / 6 + r(10), y: r(3), width: r(50), height: r(32))
        table.frame = CGRect(x: 0, y: filter.frame.maxY + r(8), width: width, height: max(0, tabbar.frame.minY - filter.frame.maxY - r(8)))
        table.rowHeight = r(144) + r(1)
        if table.tableHeaderView === announcementRow && announcementRow.frame.size != CGSize(width: width, height: table.rowHeight) {
            announcementRow.frame = CGRect(x: 0, y: 0, width: width, height: table.rowHeight)
            table.tableHeaderView = announcementRow
        }
        empty.frame = CGRect(x: r(40), y: searchBox.frame.maxY + r(100), width: width - r(80), height: r(140))
        empty.font = .systemFont(ofSize: r(32))
        profilePanel.frame = CGRect(x: r(40), y: statusBottom + r(40), width: width - r(80), height: max(0, tabbar.frame.minY - statusBottom - r(40)))
        profileAvatar.frame = CGRect(x: r(8), y: 0, width: r(120), height: r(120))
        profileAvatar.layer.cornerRadius = r(60)
        profileName.frame = CGRect(x: r(160), y: r(30), width: profilePanel.bounds.width - r(160), height: r(60))
        profileName.font = .systemFont(ofSize: r(36), weight: .semibold)
        let profileWidth = max(0, profilePanel.bounds.width - r(16))
        profileFields.font = .systemFont(ofSize: r(28))
        let fieldsHeight = profileFields.sizeThatFits(CGSize(width: profileWidth, height: .greatestFiniteMagnitude)).height
        profileFields.frame = CGRect(x: r(8), y: r(160), width: profileWidth, height: fieldsHeight)
        profileWarning.font = .systemFont(ofSize: r(24))
        let warningHeight = profileWarning.sizeThatFits(CGSize(width: profileWidth, height: .greatestFiniteMagnitude)).height
        profileWarning.frame = CGRect(x: r(8), y: profileFields.frame.maxY + r(32), width: profileWidth, height: warningHeight)
        profilePanel.contentSize = CGSize(width: profilePanel.bounds.width, height: profileWarning.frame.maxY + r(48))
        contactsPage?.view.frame = CGRect(x: 0, y: header.frame.maxY, width: width, height: max(0, tabbar.frame.minY - header.frame.maxY))
        minePage?.view.frame = CGRect(x: 0, y: 0, width: width, height: tabbar.frame.minY)
    }

    private func configureProfile() {
        [profileAvatar, profileName, profileFields, profileWarning].forEach { profilePanel.addSubview($0) }
        profileAvatar.contentMode = .scaleAspectFill
        profileAvatar.clipsToBounds = true
        profileAvatar.accessibilityLabel = "默认头像"
        profileName.textColor = NativeChatColor.body
        profileFields.textColor = NativeChatColor.body
        profileFields.numberOfLines = 0
        profileWarning.textColor = NativeChatColor.secondary
        profileWarning.numberOfLines = 0
        guard let account = realAccount else { return }
        let profile = account.profile
        profileName.text = profile.nickname.isEmpty ? "未设置昵称" : profile.nickname
        profileFields.text = "易可聊号：\(profile.publicId)\n\n手机号：\(profile.phoneMasked)\n\n个人简介：\(profile.bio.isEmpty ? "未填写" : profile.bio)"
        profileWarning.text = account.profileLoadWarning
    }

#if DEBUG
    private var hasVisibleConversation: Bool {
        let keyword = (search.text ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
        return conversation != nil && currentTab == 1 && !unreadOnly && (keyword.isEmpty || "样例会话".contains(keyword) || latestPreview.contains(keyword))
    }
#endif

    private func openPendingPush() {
        guard let chat, chat.isActive, chat.loggedIn,
              let route = NativePushCoordinator.shared.takeRoute(accountID: chat.business.userID) else { return }
        Task { [weak self, weak chat] in
            guard let self, let chat else { return }
            do {
                let conversation = try await chat.openConversation(target: route.targetID, type: route.sessionType)
                guard chat.isActive, let navigation = self.navigationController else { return }
                navigation.popToViewController(self, animated: false)
                navigation.pushViewController(NativeConversationViewController(service: chat, conversation: conversation), animated: true)
            } catch {
                if chat.isActive { self.showNativeNotice("无法打开推送会话：" + error.localizedDescription) }
            }
        }
    }

    private func refreshTab() {
        NativePushCoordinator.shared.installRouteHandler { [weak self] in self?.openPendingPush() }
        openPendingPush()
        let names = ["contacts", "chat", "mine"]
        let titles = ["通讯录", "聊天", "我的"]
        titleLabel.text = titles[currentTab]
        for index in 0..<tabs.count {
            tabImages[index].image = NativeUITheme.image("uni_tab_" + names[index] + (currentTab == index ? "_active" : ""))?.withRenderingMode(.alwaysTemplate)
            tabImages[index].tintColor = currentTab == index ? NativeChatColor.accent : NativeChatColor.body
            tabLabels[index].textColor = currentTab == index ? NativeChatColor.accent : NativeChatColor.body
        }
        let conversations = chat?.conversations ?? []
        func total(muted: Bool) -> Int {
            conversations.filter { $0.muted == muted }.reduce(0) {
                min(100, $0 + min(100, max(0, self.chat?.conversationUnread($1) ?? 0)))
            }
        }
        let badge = HomeChatBadge(unmutedUnread: total(muted: false) + min(100, announcementSummary?.unread ?? 0), mutedUnread: total(muted: true))
        chatUnread.setCount(badge.count, muted: badge.mutedOnly)
        chatUnread.accessibilityLabel = "聊天未读"
        chatUnread.accessibilityValue = badge.mutedOnly ? "免打扰消息" : ConversationUnreadBadge.text(badge.count)
        let friendCount = pendingFriends?.monitor.count ?? 0
        contactsUnread.setCount(friendCount)
        contactsUnread.accessibilityLabel = "待处理好友申请"
        contactsPage?.setPendingFriendCount(friendCount)
        let chat = currentTab == 1
        searchBox.isHidden = !chat
        filter.isHidden = !chat
        table.isHidden = !chat
        if !chat { self.chat?.prepareVisibleGroupPreviews([]) }
        add.isHidden = currentTab == 2
        profilePanel.isHidden = true
        contactsPage?.view.isHidden = currentTab != 0; minePage?.view.isHidden = currentTab != 2
        header.isHidden = currentTab == 2 && realAccount != nil
        sampleNotice.isHidden = !chat || (realAccount != nil && self.chat?.shouldShowStatusBanner == false)
        filter.setTitle(unreadOnly ? "未读 ▾" : "全部 ▾", for: .normal)
        if realAccount != nil {
            sampleNotice.text = self.chat?.statusText
            if self.chat?.loadingConversations == true { empty.text = "正在读取会话…" }
            else if self.chat?.conversations.isEmpty == true, self.chat?.lastError != nil { empty.text = "会话暂未读取成功\n点击上方状态重试" }
            else { empty.text = "暂无符合条件的会话\n点击上方状态可重新读取" }
            updateConversationRows()
            updateAnnouncementRow()
            empty.isHidden = !chat || !renderedConversations.isEmpty || table.tableHeaderView === announcementRow
            loadMore.isEnabled = self.chat?.loadingConversations != true
            table.tableFooterView = self.chat?.conversationsEnd == false ? loadMore : nil
        }
#if DEBUG
        if realAccount == nil {
            empty.text = chat ? "暂无对话…" : (currentTab == 0 ? "通讯录页面尚未接入\n当前仅提供聊天页面本地样例" : "个人中心页面尚未接入\n当前仅提供聊天页面本地样例")
            empty.isHidden = chat && hasVisibleConversation
        }
#endif
        if self.chat == nil { table.reloadData() }
        if self.chat?.loadingConversations != true { conversationRefresh.endRefreshing() }
        view.setNeedsLayout()
    }

    private func updateConversationRows() {
        guard let service = chat else { return }
        let pendingIDs = pendingJoins?.monitor.snapshot.conversationIDs ?? []
        let next = filteredConversations.map {
            RenderedConversation(conversation: $0, title: service.conversationTitle($0), preview: service.conversationPreview($0),
                                 timestamp: service.conversationTimestamp($0),
                                 unread: service.conversationUnread($0),
                                 joinRequestPending: $0.type == 3 && pendingIDs.contains($0.id))
        }
        guard next != renderedConversations else { return }
        let previous = renderedConversations
        renderedConversations = next
        guard table.window != nil, !table.isHidden else {
            table.reloadData()
            return
        }

        let oldIDs = previous.map { $0.conversation.id }
        let newIDs = next.map { $0.conversation.id }
        let previousByID = Dictionary(uniqueKeysWithValues: previous.map { ($0.conversation.id, $0) })
        let changed = next.enumerated().compactMap { index, row -> IndexPath? in
            guard let old = previousByID[row.conversation.id], !row.hasSamePresentation(as: old) else { return nil }
            return IndexPath(row: index, section: 0)
        }
        let atTop = table.contentOffset.y <= -table.adjustedContentInset.top + 1
        let anchor = table.indexPathsForVisibleRows?.first.flatMap { index -> (String, CGFloat)? in
            guard oldIDs.indices.contains(index.row) else { return nil }
            return (oldIDs[index.row], table.rectForRow(at: index).minY - table.contentOffset.y)
        }

        UIView.performWithoutAnimation {
            if oldIDs != newIDs {
                applyConversationChanges(newIDs.difference(from: oldIDs).inferringMoves())
            }
            if !changed.isEmpty { table.reconfigureRows(at: changed) }
            guard oldIDs != newIDs, !atTop, let anchor, let row = newIDs.firstIndex(of: anchor.0) else { return }
            table.layoutIfNeeded()
            let top = -table.adjustedContentInset.top
            let proposed = table.rectForRow(at: IndexPath(row: row, section: 0)).minY - anchor.1
            let maximum = max(top, table.contentSize.height - table.bounds.height + table.adjustedContentInset.bottom)
            table.contentOffset.y = min(maximum, max(top, proposed))
        }
    }

    private func applyConversationChanges(_ changes: CollectionDifference<String>) {
        table.performBatchUpdates {
            for change in changes {
                switch change {
                case let .remove(offset, _, destination):
                    let source = IndexPath(row: offset, section: 0)
                    if let destination { table.moveRow(at: source, to: IndexPath(row: destination, section: 0)) }
                    else { table.deleteRows(at: [source], with: .none) }
                case let .insert(offset, _, nil):
                    table.insertRows(at: [IndexPath(row: offset, section: 0)], with: .none)
                case .insert: break
                }
            }
        }
    }

    @objc private func selectTab(_ sender: UIButton) { selectTab(at: sender.tag) }

    private func selectTab(at index: Int) {
        let previousStatusBarStyle = preferredStatusBarStyle
        currentTab = index
        // SDK 通知、搜索和未读刷新不改变状态栏；只在切页确实改变样式时请求更新。
        if preferredStatusBarStyle != previousStatusBarStyle {
            setNeedsStatusBarAppearanceUpdate()
        }
        refreshTab()
        if currentTab == 0 { contactsPage?.reloadContent() }
        if currentTab == 1 { prepareVisibleGroupPreviews(); refreshOfficialAnnouncements() }
    }
    @objc private func searchChanged() { refreshTab() }
    func textFieldShouldReturn(_ textField: UITextField) -> Bool { textField.resignFirstResponder(); if let chat = chat, !(textField.text ?? "").trimmingCharacters(in: .whitespacesAndNewlines).isEmpty { navigationController?.pushViewController(NativeSearchController(service: chat, initialQuery: textField.text ?? ""), animated: true) }; return true }

    @objc private func showFilter() {
        showAnchoredNativeMenu(anchor: filter, items: [
            NativeMenuItem(title: "全部", action: { [weak self] in self?.unreadOnly = false; self?.refreshTab() }),
            NativeMenuItem(title: "未读", action: { [weak self] in self?.unreadOnly = true; self?.refreshTab() })
        ], width: 200)
    }

    @objc private func showMore() {
        if realAccount != nil {
            showAnchoredNativeMenu(anchor: more, items: [
                NativeMenuItem(title: "重新读取会话", action: { [weak self] in self?.refreshRealConversations() }),
                NativeMenuItem(title: "全部已读", action: { [weak self] in guard let self = self, let chat = self.chat else { return }; Task { do { let all = try await chat.loadAllConversations(); for conversation in all { try await chat.markRead(conversation) } } catch { self.showNativeNotice(error.localizedDescription) } } }),
                NativeMenuItem(title: "退出登录", destructive: true, action: { [weak self] in
                    guard let self = self, let chat = self.chat else { return }
                    self.more.isEnabled = false
                    Task { await chat.logout(); let root = self.navigationController?.viewControllers.first; self.navigationController?.popViewController(animated: true); if let warning = chat.business.logoutWarning { DispatchQueue.main.asyncAfter(deadline: .now() + 0.4) { root?.showNativeNotice(warning) } } }
                })
            ])
            return
        }
#if DEBUG
        showAnchoredNativeMenu(anchor: more, items: [
            NativeMenuItem(title: "全部已读", action: { [weak self] in self?.showNativeNotice("本地样例没有真实未读消息，不会更新服务器。") }),
            NativeMenuItem(title: "退出本地样例", destructive: true, action: { [weak self] in
                guard let self = self else { return }
                if let conversation = self.conversation { Task { await conversation.clear() } }
                self.navigationController?.popViewController(animated: true)
            })
        ])
#endif
    }

    @objc private func showAdd() {
        if let chat = chat {
            showAnchoredNativeMenu(anchor: add, items: [
                NativeMenuItem(title: "扫一扫", icon: "uni_icon_camera", action: { [weak self] in self?.navigationController?.pushViewController(NativeQRScannerController(service: chat), animated: true) }),
                NativeMenuItem(title: "添加朋友", icon: "uni_menu_add_friend", action: { [weak self] in self?.navigationController?.pushViewController(NativeAddFriendController(service: chat), animated: true) }),
                NativeMenuItem(title: "添加群聊", icon: "uni_menu_add_group", action: { [weak self] in self?.openGroupAction(create: false) }),
                NativeMenuItem(title: "创建群聊", icon: "uni_menu_create_group", action: { [weak self] in self?.openGroupAction(create: true) })
            ]); return
        }
#if DEBUG
        let items = [("添加朋友", "uni_menu_add_friend"), ("添加群聊", "uni_menu_add_group"), ("创建群聊", "uni_menu_create_group")].map { title, icon in
            NativeMenuItem(title: title, icon: icon, action: { [weak self] in self?.showNativeNotice("\(title)尚未接入；本地样例不会修改账号或群关系。") })
        }
        showAnchoredNativeMenu(anchor: add, items: items)
#endif
    }
    private func openGroupAction(create: Bool) {
        guard let chat else { return }
        let page = NativeGroupsController(service: chat) { [weak self] in self?.showGroupCreationSuccess() }
        navigationController?.pushViewController(page, animated: false)
        if create { page.createGroup() } else { page.joinGroup() }
    }

    enum GroupExitDestination {
        case conversations
        case contacts
    }

    func showGroupExitDestination(_ destination: GroupExitDestination, notice: String? = nil) {
        guard let chat, chat.isActive, let navigationController else { return }
        switch destination {
        case .conversations:
            selectChatListFromTop()
        case .contacts:
            selectTab(at: 0)
        }
        navigationController.popToViewController(self, animated: true)
        if let notice { showNativeNotice(notice) }
    }

    private func showGroupCreationSuccess() {
        guard let chat, chat.isActive, let navigationController else { return }
        selectChatListFromTop()
        navigationController.popToViewController(self, animated: true)
        showNativeNotice("创建成功")
        Task { await chat.loadConversations(reset: true) }
    }

    private func selectChatListFromTop() {
        search.text = nil
        unreadOnly = false
        selectTab(at: 1)
        table.setContentOffset(CGPoint(x: 0, y: -table.adjustedContentInset.top), animated: false)
    }

    @objc private func refreshOfficialAnnouncements() {
        guard currentTab == 1, view.window != nil, navigationController?.topViewController === self,
              let business = chat?.business else { return }
        announcementTask?.cancel()
        announcementTask = Task { [weak self] in
            do {
                let summary = try await NativeOfficialAnnouncementPage.fetch(business, limit: 1)
                guard let self, !Task.isCancelled, self.announcementSummary != summary else { return }
                self.announcementSummary = summary
                self.refreshTab()
            } catch {
                // Announcement availability is independent of the chat list.
                if !Task.isCancelled { NSLog("Official announcement summary unavailable") }
            }
        }
    }

    private func updateAnnouncementRow() {
        let unread = announcementSummary?.unread ?? 0
        let keyword = (search.text ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
        let title = NativeOfficialAnnouncementsViewController.channelTitle
        let latest = announcementSummary?.items.first
        guard announcementSummary != nil, !unreadOnly || unread > 0,
              keyword.isEmpty || title.localizedCaseInsensitiveContains(keyword) || latest?.title.localizedCaseInsensitiveContains(keyword) == true else {
            if table.tableHeaderView === announcementRow { table.tableHeaderView = nil }
            return
        }
        var style = UIButton.Configuration.plain()
        style.title = ConversationUnreadBadge.text(unread).map { "\(title) · \($0)" } ?? title
        let preview = latest?.title ?? "暂无公告"
        let date = latest?.date.map { ConversationListTime.label(for: $0) } ?? ""
        style.subtitle = date.isEmpty ? preview : "\(preview) · \(date)"
        style.image = announcementIcon
        style.imagePadding = 14
        style.titleAlignment = .leading
        style.contentInsets = .init(top: 10, leading: 20, bottom: 10, trailing: 20)
        style.baseForegroundColor = NativeChatColor.accent
        style.titleTextAttributesTransformer = UIConfigurationTextAttributesTransformer { source in
            var result = source; result.foregroundColor = NativeChatColor.body; return result
        }
        style.subtitleTextAttributesTransformer = UIConfigurationTextAttributesTransformer { source in
            var result = source; result.foregroundColor = NativeChatColor.secondary; return result
        }
        announcementRow.configuration = style
        announcementRow.contentHorizontalAlignment = .leading
        if table.tableHeaderView !== announcementRow {
            announcementRow.frame = CGRect(x: 0, y: 0, width: table.bounds.width, height: max(64, table.rowHeight))
            table.tableHeaderView = announcementRow
        }
    }

    @objc private func openOfficialAnnouncements() {
        guard let business = chat?.business else { return }
        navigationController?.pushViewController(NativeOfficialAnnouncementsViewController(business: business), animated: true)
    }

    @objc private func refreshRealConversations() {
        refreshOfficialAnnouncements()
        guard let chat = chat else { return }
        Task { [weak self] in
            await chat.retryConversations()
            self?.prepareVisibleGroupPreviews()
        }
    }
    @objc private func loadMoreConversations() {
        guard let chat = chat else { return }
        Task { await chat.loadConversations() }
    }

    func tableView(_ tableView: UITableView, trailingSwipeActionsConfigurationForRowAt indexPath: IndexPath) -> UISwipeActionsConfiguration? {
        guard let chat, renderedConversations.indices.contains(indexPath.row) else { return nil }
        let conversation = renderedConversations[indexPath.row].conversation
        func action(_ title: String, color: UIColor, work: @escaping () async throws -> Void) -> UIContextualAction {
            let result = UIContextualAction(style: .normal, title: title) { [weak self] _, _, completion in Task { do { try await work(); completion(true) } catch { completion(false); self?.showNativeNotice(error.localizedDescription) } } }; result.backgroundColor = color; return result
        }
        let items = [action("隐藏", color: .systemRed) { try await chat.hide(conversation) }, action(conversation.muted ? "取消免打扰" : "免打扰", color: .systemGray) { try await chat.mute(conversation) }, action(conversation.pinned ? "取消置顶" : "置顶", color: NativeUITheme.primary) { try await chat.pin(conversation) }]
        let config = UISwipeActionsConfiguration(actions: items); config.performsFirstActionWithFullSwipe = false; return config
    }
    func tableView(_ tableView: UITableView, numberOfRowsInSection section: Int) -> Int {
#if DEBUG
        if chat == nil { return hasVisibleConversation ? 1 : 0 }
#endif
        return renderedConversations.count
    }
    func tableView(_ tableView: UITableView, cellForRowAt indexPath: IndexPath) -> UITableViewCell {
        let cell = tableView.dequeueReusableCell(withIdentifier: "conversation", for: indexPath) as! ConversationRowCell
        if let chat, renderedConversations.indices.contains(indexPath.row) {
            let row = renderedConversations[indexPath.row]
            let item = row.conversation
            cell.name.text = row.title.isEmpty ? "聊天" : row.title
            cell.muted = item.muted; cell.unreadCount = row.unread
            cell.joinRequestPending = row.joinRequestPending
            let preview = row.joinRequestPending && row.preview.isEmpty ? "[入群申请]" : row.preview
            if item.type == 3, !item.groupDismissed, !item.muted, row.unread > 0, !row.preview.isEmpty,
               let reminder = ConversationMentionReminder.label(groupAtType: item.groupAtType) {
                let text = NSMutableAttributedString(string: reminder + " " + preview, attributes: [.foregroundColor: NativeChatColor.secondary])
                text.addAttribute(.foregroundColor, value: UIColor.systemRed, range: NSRange(location: 0, length: (reminder as NSString).length))
                cell.preview.attributedText = text
            } else {
                cell.preview.attributedText = nil
                cell.preview.text = preview
            }
            cell.avatar.load(item.avatar, policy: chat.business.media, placeholder: item.type == 3 ? "uni_group_default" : "uni_avatar_default")
            cell.time.text = NativeMessageTimestamp.date(row.timestamp).map { ConversationListTime.label(for: $0) } ?? ""
        }
#if DEBUG
        if chat == nil {
            cell.joinRequestPending = false
            cell.muted = false
            cell.unreadCount = 0
            cell.preview.text = latestPreview
        }
#endif
        return cell
    }
    func tableView(_ tableView: UITableView, willDisplay cell: UITableViewCell, forRowAt indexPath: IndexPath) {
        prepareVisibleGroupPreviews(including: indexPath)
    }

    private func prepareVisibleGroupPreviews(including indexPath: IndexPath? = nil) {
        guard let chat, currentTab == 1, view.window != nil,
              navigationController?.topViewController === self else { return }
        var visible = Set(table.indexPathsForVisibleRows ?? [])
        if let indexPath { visible.insert(indexPath) }
        chat.prepareVisibleGroupPreviews(visible.sorted().compactMap { path in
            renderedConversations.indices.contains(path.row) ? renderedConversations[path.row].conversation : nil
        })
    }

    func tableView(_ tableView: UITableView, didSelectRowAt indexPath: IndexPath) {
        if let chat = chat {
            guard renderedConversations.indices.contains(indexPath.row) else { return }
            let item = renderedConversations[indexPath.row].conversation
            guard item.canOpen else { showNativeNotice("此类型会话尚未接入。"); return }
            navigationController?.pushViewController(NativeConversationViewController(service: chat, conversation: item), animated: true)
            return
        }
#if DEBUG
        guard let conversation = conversation else { return }
        navigationController?.pushViewController(SampleConversationViewController(sample: conversation), animated: true)
#endif
    }
}
