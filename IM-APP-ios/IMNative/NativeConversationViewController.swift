import UIKit
import IMCore
import PhotosUI
import UniformTypeIdentifiers
import AVKit
import AudioToolbox
import ImageIO
import CryptoKit

private final class NativeComposerTextView: UITextView {
    private let placeholderLabel = UILabel()
    var placeholder: String = "" {
        didSet {
            placeholderLabel.text = placeholder
            updatePlaceholderVisibility()
        }
    }
    var placeholderFont: UIFont? {
        didSet {
            placeholderLabel.font = placeholderFont
            setNeedsLayout()
        }
    }

    override var font: UIFont? {
        didSet { setNeedsLayout() }
    }

    override init(frame: CGRect, textContainer: NSTextContainer?) {
        super.init(frame: frame, textContainer: textContainer)
        backgroundColor = .clear
        isScrollEnabled = true
        showsVerticalScrollIndicator = false
        textContainerInset = .zero
        self.textContainer.lineFragmentPadding = 0
        placeholderLabel.textColor = NativeChatColor.secondary
        placeholderLabel.numberOfLines = 1
        addSubview(placeholderLabel)
    }

    required init?(coder: NSCoder) { fatalError("不使用 Storyboard") }

    override func layoutSubviews() {
        super.layoutSubviews()
        // 输入条高度按 rpx 缩放，不能再用固定 16pt 内边距，否则字会被上下切掉。
        let line = (font ?? placeholderLabel.font ?? .systemFont(ofSize: 16)).lineHeight
        let vertical = max(0, floor((bounds.height - line) / 2))
        let inset = UIEdgeInsets(top: vertical, left: 0, bottom: vertical, right: 0)
        if textContainerInset != inset { textContainerInset = inset }
        placeholderLabel.frame = CGRect(x: inset.left, y: inset.top,
                                         width: max(0, bounds.width - inset.left - inset.right),
                                         height: line)
    }

    private func updatePlaceholderVisibility() {
        placeholderLabel.isHidden = !(text ?? "").isEmpty
    }

    func refreshPlaceholderVisibility() { updatePlaceholderVisibility() }
}

private final class NativeComposerActionButton: UIButton {
    private let iconBox = UIView()
    private let iconView = UIImageView()
    private let caption = UILabel()
    init(title: String, icon: String) {
        super.init(frame: .zero)
        accessibilityLabel = title; isAccessibilityElement = true
        iconBox.backgroundColor = NativeChatColor.surface; iconBox.isUserInteractionEnabled = false
        iconView.image = NativeUITheme.templateImage(icon); iconView.tintColor = NativeChatColor.body; iconView.contentMode = .scaleAspectFit
        caption.text = title; caption.textColor = NativeChatColor.secondary; caption.textAlignment = .center
        addSubview(iconBox); iconBox.addSubview(iconView); addSubview(caption)
    }
    required init?(coder: NSCoder) { fatalError("不使用 Storyboard") }
    override func layoutSubviews() {
        super.layoutSubviews()
        let scale = bounds.width / 140
        iconBox.frame = CGRect(x: (bounds.width - 100 * scale) / 2, y: 0, width: 100 * scale, height: 100 * scale)
        iconBox.layer.cornerRadius = 20 * scale
        iconView.frame = iconBox.bounds.insetBy(dx: 22 * scale, dy: 22 * scale)
        caption.frame = CGRect(x: 0, y: 112 * scale, width: bounds.width, height: 32 * scale)
        caption.font = .systemFont(ofSize: 24 * scale)
    }
    override var isHighlighted: Bool { didSet { iconBox.alpha = isHighlighted ? 0.55 : 1 } }
}

@MainActor
final class NativeConversationViewController: UIViewController, UICollectionViewDelegateFlowLayout, PHPickerViewControllerDelegate, UIDocumentPickerDelegate, UITextViewDelegate, UIImagePickerControllerDelegate, UINavigationControllerDelegate, AVAudioPlayerDelegate {
    private let service: NativeIMService
    private let conversation: NativeConversation
    private var enterToSend: Bool {
        let key = "native.\(service.business.configuration.baseURL.host ?? "").\(service.business.userID).enterToSend"
        return UserDefaults.standard.object(forKey: key) == nil || UserDefaults.standard.bool(forKey: key)
    }
    private let header = UIView()
    private let back = UIButton(type: .system)
    private let heading = UILabel()
    private let more = UIButton(type: .system)
    private let notice = UILabel()
    private let announcementBar = UIView()
    private let announcementTopLine = UIView()
    private let announcementSeparator = UIView()
    private let announcementIcon = UIImageView()
    private let announcementButton = UIButton(type: .custom)
    private let dismissAnnouncement = UIButton(type: .custom)
    private var groupDetails: NativeGroup?
    private var lastAnnouncementNotice: (id: String, timestamp: Int64)?
    private var announcementRevision: Data?
    private let pinTitle = UILabel()
    private let pinLine = UIView()
    private let dismissPin = UIButton(type: .system)
    private var pendingPinRemoval: NativeMessagePin?
    private var pinRemovalTask: Task<Void, Never>?
    private let pinRemovalProgress = NativeActionProgress()
    private var showingPin = false
    private let composer = UIView()
    private let mic = NativeUITheme.imageButton("uni_icon_mic", accessibility: "语音")
    private let inputBox = UIView()
    private let input = NativeComposerTextView()
    private let emoji = UIButton(type: .system)
    private let plus = UIButton(type: .system)
    private let send = UIButton(type: .system)
    private let refresh = UIRefreshControl()
    private let historySpinner = UIActivityIndicatorView(style: .medium)
    private let historyStatus = UIButton(type: .system)
    private var historyPreviewIDs = Set<String>()
    private var initialHistoryError = false
    private var collection: UICollectionView!
    private var dataSource: UICollectionViewDiffableDataSource<Int, String>!
    private var displayed: [String: ChatTextItem] = [:]
    private struct RenderedRow: Equatable {
        let message: ChatTextItem
        let date: String?
        let status: String
        let sending: Bool
        let preparing: Bool
        let selection: Bool?
        let inviteStatus: String?
    }
    private var renderedRows: [String: RenderedRow] = [:]
    private struct MeasuredRow {
        let row: RenderedRow; let width: CGFloat; let mediaSize: CGSize?; let height: CGFloat
    }
    private let sizingCell = NativeMessageCell(frame: .zero)
    private var measuredRows: [String: MeasuredRow] = [:]
    private var mediaSizes: [String: CGSize] = [:]
    private var pendingMediaSizes: [String: CGSize] = [:]
    private var applyingSnapshot = false
    private var renderPending = false
    private var bottomPending = false
    private var positionedInitialMessages = false
    private var userInteracted = false
    private var scrollGestureRevision: UInt64 = 0
    private var historyReloadRevision: UInt64 = 0
    private var observer: UUID?
    private let mediaPrefetch = NativeRecentMediaPrefetch()
    private var cursor = ""
    private var isEnd = false
    private var loading = false
    private var awaitingHistoryCursor: String?
    private var hasLocalHistoryPreview = false
    private var composerSubmission = ComposerSubmissionGate()
    private var submitting: Bool { composerSubmission.isSubmitting }
    private var loadOperation: UUID?
    private var headerHeight: NSLayoutConstraint!
    private var composerHeight: NSLayoutConstraint!
    private var quoteDraft: ChatTextItem? { didSet { if isViewLoaded { updateQuoteBar() } } }
    private let quoteBar = NativeComposerQuoteView()
    private var recorder: AVAudioRecorder?
    private var recordingURL: URL?
    private let audioSession = NativeAudioSessionLease()
    private var audioTask: Task<Void, Never>?
    private var recordPermissionID = UUID()
    private var voiceDraft: (url: URL, duration: Int)?; private var voiceTimer: Task<Void, Never>?; private var voicePlayer: AVAudioPlayer?
    private let voicePanel = UIView(); private let voiceLabel = UILabel(); private let voiceCancel = UIButton(type: .system); private let voiceAction = UIButton(type: .system); private let voicePlay = UIButton(type: .system)
    private let attachmentPanel = UIView(); private var attachmentButtons: [NativeComposerActionButton] = []; private var attachmentsVisible = false
    private var emojiPanel: NativeEmojiPanel!; private var emojiVisible = false
    private var mentionPanel: NativeAtMentionPanel!; private var mentionVisible = false
    private var atMentionStart = -1; private var mentionKeyword = ""; private var mentionGroup: NativeGroup?
    private var readTask: Task<Void, Never>?
    private let focusUsesLocalBoundary: Bool
    private let focusID: String?; private var focusPending: Bool; private var focusedInitially = false
    private var mentionDraft: [NativeGroupMember] = []; private var mentionAll = false
    private var multiSelecting = false; private var selectedIDs = Set<String>()
    private let messageSelectBar = UIView()
    private let messageSelectLine = UIView()
    private let selectCancelButton = UIButton(type: .custom)
    private let selectForwardButton = UIButton(type: .custom)
    private let selectRecallButton = UIButton(type: .custom)
    private let selectDeleteButton = UIButton(type: .custom)
    private var dateSeparators: [String: String] = [:]; private let latest = UIButton(type: .system)
    private var historyTask: Task<Void, Never>?
    private var historyReadID: UUID?
    private var actionTask: Task<Void, Never>? {
        didSet {
            if actionTask == nil { actionProgress.hide() }
            else { actionProgress.show(in: self) }
        }
    }
    private var groupDetailsTask: Task<Void, Never>?
    private let actionProgress = NativeActionProgress()
    private let detailsProgress = NativeActionProgress()
    private var detailsTask: Task<Void, Never>?
    private var canManageGroup = false; private var autoHistoryAllowed = true
    private var lastHistoryOffset = CGFloat.zero
    private var lastAutomaticHistoryRequest: String?
    private struct PendingAttachment {
        let id: UUID; let file: URL; let kind: Int; let filename: String
        init(id: UUID = UUID(), file: URL, kind: Int, filename: String) { self.id = id; self.file = file; self.kind = kind; self.filename = filename }
    }
    private var attachmentPreviews: [UUID: ChatTextItem] = [:]
    private var pendingAttachments: [PendingAttachment] = []; private var pendingMediaIDs = Set<UUID>(); private let pendingMediaButton = UIButton(type: .system)

    init(service: NativeIMService, conversation: NativeConversation, focusID: String? = nil, focusUsesLocalBoundary: Bool = false) {
        self.service = service; self.conversation = conversation; self.focusID = focusID; self.focusUsesLocalBoundary = focusUsesLocalBoundary; focusPending = focusID != nil
        super.init(nibName: nil, bundle: nil)
    }
    required init?(coder: NSCoder) { fatalError("不使用 Storyboard") }

    override func viewWillAppear(_ animated: Bool) {
        super.viewWillAppear(animated)
        navigationController?.setNavigationBarHidden(true, animated: animated)
        Task(priority: .utility) { await NativeRecentMediaCache.shared.maintain() }
        if observer == nil { observer = service.observe { [weak self] in self?.render() } }
        emojiPanel?.setVisible(emojiVisible)
        if pinRemovalTask != nil { pinRemovalProgress.show(in: self, text: "取消置顶中…") }
        service.beginHistoryPresentation(conversation, allowsPreview: focusID == nil)
        render()
        if groupDetailsTask == nil { refreshGroupDetails() }
        if let focusID = focusID, !focusedInitially {
            focusedInitially = true; cursor = focusID
            startFocusedHistoryRead(focusID)
        } else if cursor.isEmpty && !loading { startHistoryRead() }
        readTask = Task { [weak self] in guard let self = self else { return }; do { try await self.service.markRead(self.conversation) } catch { if !Task.isCancelled { self.showNativeNotice(error.localizedDescription) } } }
    }

    override func viewWillDisappear(_ animated: Bool) {
        super.viewWillDisappear(animated)
        service.endHistoryPresentation(conversation)
        if let observer = observer { service.removeObserver(observer) }
        observer = nil; mediaPrefetch.stop(); loadOperation = nil; loading = false; refresh.endRefreshing()
        emojiPanel?.setVisible(false); historyTask?.cancel(); historyTask = nil; groupDetailsTask?.cancel(); groupDetailsTask = nil; actionTask?.cancel()
        stopVoiceAudio(); readTask?.cancel(); readTask = nil
        actionProgress.hide(); detailsProgress.hide(); pinRemovalProgress.hide()
        detailsTask?.cancel()
        detailsTask = nil
    }

    private func refreshGroupDetails() {
        guard conversation.type == 3, service.isActive, !service.isRoomDismissed(conversation) else { return }
        groupDetailsTask?.cancel()
        groupDetailsTask = Task { [weak self] in
            guard let self else { return }
            defer { if !Task.isCancelled { groupDetailsTask = nil } }
            do {
                let id = try await service.businessPeerID(conversation)
                let group: NativeGroup = try await service.business.request("groups/detail", query: [URLQueryItem(name: "groupId", value: id)])
                try Task.checkCancellation()
                guard service.isActive else { return }
                canManageGroup = group.canManage || group.ownerId == service.business.userID
                groupDetails = group
                if await service.groupCacheSyncEnabled() {
                    service.applyServerGroupName(group.name, conversation: conversation)
                    if !multiSelecting { heading.text = service.roomTitle(conversation) }
                    try? await service.refreshGroupVisibility(conversation, requireFresh: true)
                }
                let content = announcementContent
                announcementRevision = content.isEmpty ? nil : (try? JSONEncoder().encode(content)).map { Data(SHA256.hash(data: $0)) }
                updateAnnouncementBanner()
            } catch {
                if !Task.isCancelled { canManageGroup = false }
            }
        }
    }

    private var announcementDismissalKey: String {
        "native.groupAnnouncement.dismissed.\(service.imUserID).\(conversation.id)"
    }

    private var announcementContent: [String] {
        guard let groupDetails else { return [] }
        let text = (groupDetails.announcement ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
        let images = (groupDetails.announcementImages ?? []).filter { !$0.isEmpty }
        return text.isEmpty && images.isEmpty ? [] : [text] + images
    }

    private func updateAnnouncementBanner() {
        let content = announcementContent
        let hidden = announcementRevision == nil || service.isRoomDismissed(conversation)
            || UserDefaults.standard.data(forKey: announcementDismissalKey) == announcementRevision
        [announcementBar, announcementTopLine, announcementIcon, announcementButton, dismissAnnouncement, announcementSeparator].forEach { $0.isHidden = hidden }
        if !hidden {
            let text = content[0].isEmpty ? "[图片]" : content[0]
            announcementButton.setTitle(text, for: .normal)
            announcementButton.accessibilityLabel = "群公告，\(text)"
        }
        view.setNeedsLayout()
    }

    @objc private func openAnnouncementList() {
        guard service.isActive, let groupDetails else { return }
        navigationController?.pushViewController(NativeAnnouncementsController(service: service, group: groupDetails), animated: true)
    }

    @objc private func hideAnnouncementBanner() {
        UserDefaults.standard.set(announcementRevision, forKey: announcementDismissalKey)
        updateAnnouncementBanner()
    }

    @objc private func pauseMediaPrefetch() { mediaPrefetch.stop() }

    @objc private func resumeMediaPrefetch() {
        guard observer != nil else { return }
        mediaPrefetch.update(items: service.visibleMessages(conversation.id), service: service, scope: conversation.type == 3 ? .group : .direct)
    }

    override var preferredStatusBarStyle: UIStatusBarStyle {
        traitCollection.userInterfaceStyle == .dark ? .lightContent : .darkContent
    }

    override func viewDidLoad() {
        NotificationCenter.default.addObserver(self, selector: #selector(pauseMediaPrefetch), name: UIApplication.willResignActiveNotification, object: nil)
        NotificationCenter.default.addObserver(self, selector: #selector(resumeMediaPrefetch), name: UIApplication.didBecomeActiveNotification, object: nil)
        super.viewDidLoad()
        view.backgroundColor = NativeChatColor.page
        let layout = UICollectionViewFlowLayout()
        layout.estimatedItemSize = .zero; layout.minimumLineSpacing = 0; layout.minimumInteritemSpacing = 0
        collection = UICollectionView(frame: .zero, collectionViewLayout: layout)
        collection.backgroundColor = view.backgroundColor
        NativeUITheme.useCustomScrollEdges(collection)
        collection.contentInsetAdjustmentBehavior = .never
        collection.delegate = self
        collection.keyboardDismissMode = .interactive
        collection.alwaysBounceVertical = true
        collection.accessibilityIdentifier = "realMessageList"
        collection.register(NativeMessageCell.self, forCellWithReuseIdentifier: "message")
        refresh.addTarget(self, action: #selector(pullHistory), for: .valueChanged)
        collection.refreshControl = refresh
        collection.addGestureRecognizer(UILongPressGestureRecognizer(target: self, action: #selector(messageActions(_:))))
        let contentViews: [UIView] = [header, collection, composer]
        contentViews.forEach { $0.translatesAutoresizingMaskIntoConstraints = false; view.addSubview($0) }
        installHistoryStatus()
        latest.setTitle("↓ 最新", for: .normal); latest.backgroundColor = NativeChatColor.surface; latest.setTitleColor(NativeChatColor.accent, for: .normal); latest.layer.cornerRadius = 18; latest.layer.shadowOpacity = 0.1; latest.layer.shadowRadius = 6; latest.isHidden = true; latest.addTarget(self, action: #selector(returnLatest), for: .touchUpInside); view.addSubview(latest)
        header.backgroundColor = NativeChatColor.surface
        [back, heading, more, notice, pinTitle, pinLine, dismissPin, announcementBar, announcementTopLine, announcementIcon, announcementButton, dismissAnnouncement, announcementSeparator].forEach { header.addSubview($0) }
        announcementBar.backgroundColor = NativeChatColor.surface
        let announcementLine = UIColor { traits in UIColor(hex: traits.userInterfaceStyle == .dark ? 0x2e3240 : 0xececec) }
        announcementTopLine.backgroundColor = announcementLine
        announcementSeparator.backgroundColor = announcementLine
        announcementTopLine.isUserInteractionEnabled = false
        announcementSeparator.isUserInteractionEnabled = false
        announcementIcon.image = NativeUITheme.image("uni_icon_megaphone")
            ?? UIImage(systemName: "megaphone.fill")?.withTintColor(UIColor(hex: 0x2979FF), renderingMode: .alwaysOriginal)
        announcementIcon.contentMode = .scaleAspectFit
        announcementIcon.isUserInteractionEnabled = false
        announcementButton.setTitleColor(NativeChatColor.body, for: .normal)
        announcementButton.setTitleColor(NativeChatColor.body, for: .highlighted)
        announcementButton.tintColor = NativeChatColor.body
        announcementButton.contentHorizontalAlignment = .leading
        announcementButton.backgroundColor = .clear
        announcementButton.contentEdgeInsets = .zero
        announcementButton.titleLabel?.lineBreakMode = .byTruncatingTail
        announcementButton.titleLabel?.numberOfLines = 1
        announcementButton.addTarget(self, action: #selector(openAnnouncementList), for: .touchUpInside)
        dismissAnnouncement.backgroundColor = .clear
        dismissAnnouncement.tintColor = NativeChatColor.accent
        dismissAnnouncement.contentEdgeInsets = .zero
        dismissAnnouncement.setTitle("不再提示", for: .normal)
        dismissAnnouncement.setTitleColor(NativeChatColor.accent, for: .normal)
        dismissAnnouncement.setTitleColor(NativeChatColor.accent, for: .highlighted)
        dismissAnnouncement.accessibilityLabel = "不再提示"
        dismissAnnouncement.addTarget(self, action: #selector(hideAnnouncementBanner), for: .touchUpInside)
        [announcementBar, announcementTopLine, announcementIcon, announcementButton, dismissAnnouncement, announcementSeparator].forEach { $0.isHidden = true }
        pinTitle.textColor = NativeChatColor.accent; pinLine.backgroundColor = NativeChatColor.accent
        dismissPin.setTitle("×", for: .normal)
        dismissPin.setTitleColor(NativeChatColor.secondary, for: .normal)
        dismissPin.accessibilityLabel = "取消消息置顶"
        dismissPin.addTarget(self, action: #selector(cancelPinnedFromBanner), for: .touchUpInside)
        back.setImage(NativeUITheme.image("uni_icon_back")?.withRenderingMode(.alwaysTemplate), for: .normal); back.tintColor = NativeChatColor.body; back.setTitleColor(NativeChatColor.body, for: .normal)
        back.accessibilityLabel = "返回"; back.addTarget(self, action: #selector(goBack), for: .touchUpInside)
        heading.text = service.roomTitle(conversation)
        heading.textColor = NativeChatColor.body
        heading.isUserInteractionEnabled = true
        heading.accessibilityTraits.insert(.button)
        heading.accessibilityHint = "查看聊天详情"
        heading.addGestureRecognizer(UITapGestureRecognizer(target: self, action: #selector(openDetails)))
        more.setTitle("⋯", for: .normal); more.setTitleColor(NativeChatColor.body, for: .normal)
        more.addTarget(self, action: #selector(showMenu), for: .touchUpInside)
        notice.textAlignment = .center; notice.font = .systemFont(ofSize: 10); notice.numberOfLines = 2
        notice.isUserInteractionEnabled = true; notice.addGestureRecognizer(UITapGestureRecognizer(target: self, action: #selector(openPinned))); notice.textColor = NativeChatColor.secondary; notice.backgroundColor = NativeChatColor.field
        composer.backgroundColor = NativeChatColor.composer
        composer.addSubview(pendingMediaButton); pendingMediaButton.backgroundColor = NativeChatColor.surface; pendingMediaButton.setTitleColor(NativeChatColor.accent, for: .normal); pendingMediaButton.addTarget(self, action: #selector(showPendingAttachments), for: .touchUpInside)
        [mic, inputBox, plus, send].forEach { composer.addSubview($0) }
        composer.addSubview(quoteBar)
        quoteBar.onClose = { [weak self] in
            self?.quoteDraft = nil
            self?.input.placeholder = "输入消息"
        }
        updateQuoteBar()
        composer.addSubview(voicePanel); [voiceLabel, voiceCancel, voiceAction, voicePlay].forEach { voicePanel.addSubview($0) }; voicePanel.isHidden = true
        voiceLabel.textAlignment = .center; voiceCancel.setTitle("取消", for: .normal); voiceCancel.addTarget(self, action: #selector(cancelVoice), for: .touchUpInside); voiceAction.addTarget(self, action: #selector(voiceActionTapped), for: .touchUpInside); voicePlay.setTitle("▶ 试听", for: .normal); voicePlay.addTarget(self, action: #selector(previewVoice), for: .touchUpInside)
        composer.addSubview(attachmentPanel); attachmentPanel.backgroundColor = NativeChatColor.field; attachmentPanel.isHidden = true; configureAttachments()
        emojiPanel = NativeEmojiPanel(context: service.business, onEmoji: { [weak self] value in self?.input.insertText(value); self?.inputChanged() }, onSticker: { [weak self] sticker in self?.sendSticker(sticker) }, onAdd: { [weak self] in self?.openStickerUpload() }, onDelete: { [weak self] sticker in self?.deleteSticker(sticker) }, onClose: { [weak self] in self?.emojiVisible = false; self?.emojiPanel.setVisible(false); self?.view.setNeedsLayout() }); composer.addSubview(emojiPanel); emojiPanel.setVisible(false)
        mentionPanel = NativeAtMentionPanel(context: service.business, onSelect: { [weak self] member in self?.applyMention(member, all: false) }, onSelectAll: { [weak self] in self?.applyMention(nil, all: true) }, onClose: { [weak self] in self?.closeMentionPanel() }); composer.addSubview(mentionPanel); mentionPanel.setVisible(false)
        mic.setImage(NativeUITheme.image("uni_icon_mic")?.withRenderingMode(.alwaysTemplate), for: .normal)
        mic.tintColor = NativeChatColor.body
        mic.addTarget(self, action: #selector(toggleRecording), for: .touchUpInside)
        inputBox.backgroundColor = NativeChatColor.field; inputBox.addSubview(input); inputBox.addSubview(emoji)
        input.placeholder = "输入消息"; input.textColor = NativeChatColor.body
        input.accessibilityIdentifier = "realMessageInput"
        input.delegate = self; input.returnKeyType = enterToSend ? .send : .default
        emoji.setImage(UIImage(systemName: "face.smiling"), for: .normal); emoji.tintColor = NativeChatColor.secondary
        emoji.addTarget(self, action: #selector(showEmoji), for: .touchUpInside)
        plus.setTitle("＋", for: .normal); plus.setTitleColor(NativeChatColor.body, for: .normal)
        plus.addTarget(self, action: #selector(showAttachments), for: .touchUpInside)
        send.setTitle("传送", for: .normal); send.setTitleColor(.white, for: .normal); send.backgroundColor = NativeUITheme.primary
        send.accessibilityIdentifier = "sendRealMessage"
        send.addTarget(self, action: #selector(sendText), for: .touchUpInside)
        send.isHidden = true
        installMessageSelectBar()
        headerHeight = header.heightAnchor.constraint(equalToConstant: 125)
        composerHeight = composer.heightAnchor.constraint(equalToConstant: 54)
        NSLayoutConstraint.activate([
            header.topAnchor.constraint(equalTo: view.topAnchor), header.leadingAnchor.constraint(equalTo: view.leadingAnchor),
            header.trailingAnchor.constraint(equalTo: view.trailingAnchor), headerHeight,
            collection.topAnchor.constraint(equalTo: header.bottomAnchor), collection.leadingAnchor.constraint(equalTo: view.leadingAnchor),
            collection.trailingAnchor.constraint(equalTo: view.trailingAnchor), collection.bottomAnchor.constraint(equalTo: composer.topAnchor),
            composer.leadingAnchor.constraint(equalTo: view.leadingAnchor), composer.trailingAnchor.constraint(equalTo: view.trailingAnchor),
            composer.bottomAnchor.constraint(equalTo: view.keyboardLayoutGuide.topAnchor), composerHeight
        ])
        dataSource = UICollectionViewDiffableDataSource<Int, String>(collectionView: collection) { [weak self] collection, index, id in
            guard let self = self, let message = self.displayed[id], let cell = collection.dequeueReusableCell(withReuseIdentifier: "message", for: index) as? NativeMessageCell else { return nil }
            cell.configure(message: message, service: self.service, date: self.dateSeparators[id], preparing: self.attachmentPreviews.values.contains { $0.id == id && $0.status != 3 }, group: self.conversation.type == 3, resolvedMediaSize: self.mediaSizes[id], onMediaSizeResolved: { [weak self] size in
                guard let self = self, self.mediaSizes[id] != size else { return }
                self.pendingMediaSizes[id] = size; self.applyPendingMediaSizes()
            })
            cell.onAvatarTap = { [weak self] in
                guard let self, !self.historyPreviewIDs.contains(id) else { return }
                self.openSender(message)
            }
            cell.onQuoteTap = { [weak self] in guard let self = self, let reference = MessageQuoteReference(serialized: message.serialized) else { return }; self.locate(reference.id) }
            cell.showSelectionCircle(self.renderedRows[id]?.selection)
            return cell
        }
    }

    override func viewDidLayoutSubviews() {
        super.viewDidLayoutSubviews()
        let width = view.bounds.width
        let r: (CGFloat) -> CGFloat = { NativeUITheme.rpx($0, width: width) }
        let top = view.safeAreaInsets.top
        let hasVoice = recorder != nil || voiceDraft != nil
        let quoteOffset = quoteDraft == nil ? CGFloat.zero : r(92)
        let failedDrafts = pendingAttachments.filter { !pendingMediaIDs.contains($0.id) }
        let draftOffset = failedDrafts.isEmpty ? CGFloat.zero : r(72)
        let mentionOffset = mentionVisible && !hasVoice ? r(480) : CGFloat.zero
        let attachmentRows = (attachmentButtons.count + 3) / 4
        let attachmentHeight = CGFloat(24 + attachmentRows * 144 + max(0, attachmentRows - 1) * 28 + 32)
        let panelHeight: CGFloat = hasVoice ? 180 : mentionVisible ? 108 : emojiVisible ? 650 : attachmentsVisible ? 108 + attachmentHeight : 108
        let announcementHeight: CGFloat = announcementButton.isHidden ? 0 : r(72)
        let noticeTop = top + announcementHeight
        headerHeight.constant = noticeTop + r(110) + (notice.isHidden ? 0 : r(showingPin ? 100 : 72))
        if composer.isHidden {
            composerHeight.constant = 0
        } else if multiSelecting {
            // 与 uni-app ImMessageSelectBar 一致：上 16 + 按钮 72 + 下 24。
            composerHeight.constant = r(112)
        } else {
            composerHeight.constant = r(panelHeight) + quoteOffset + draftOffset + mentionOffset
        }
        // keyboardLayoutGuide 停在安全区上缘，底部延续输入面板颜色。
        view.backgroundColor = !multiSelecting && attachmentsVisible && !hasVoice ? attachmentPanel.backgroundColor : composer.backgroundColor
        back.frame = CGRect(x: r(26), y: top + r(29), width: r(52), height: r(52)); back.titleLabel?.font = .systemFont(ofSize: r(52))
        heading.frame = CGRect(x: r(78), y: top + r(28), width: width - r(156), height: r(54)); heading.font = .systemFont(ofSize: r(34), weight: .bold)
        more.frame = CGRect(x: width - r(78), y: top + r(29), width: r(52), height: r(52)); more.titleLabel?.font = .systemFont(ofSize: r(42))
        let barY = top + r(110)
        let hairline = 1 / max(view.traitCollection.displayScale, 1)
        announcementBar.frame = CGRect(x: 0, y: barY, width: width, height: announcementHeight)
        announcementTopLine.frame = CGRect(x: 0, y: barY, width: width, height: hairline)
        announcementSeparator.frame = CGRect(x: 0, y: barY + max(0, announcementHeight - hairline), width: width, height: hairline)
        let iconSide = r(36)
        announcementIcon.frame = CGRect(x: r(24), y: barY + max(0, (announcementHeight - iconSide) / 2), width: iconSide, height: iconSide)
        let dismissFont = UIFont.systemFont(ofSize: r(26))
        dismissAnnouncement.titleLabel?.font = dismissFont
        let dismissWidth = announcementHeight == 0 ? 0 : ceil(("不再提示" as NSString).size(withAttributes: [.font: dismissFont]).width)
        dismissAnnouncement.frame = CGRect(x: width - r(24) - dismissWidth, y: barY, width: dismissWidth, height: announcementHeight)
        let textX = r(24) + iconSide + r(16)
        announcementButton.frame = CGRect(x: textX, y: barY, width: max(0, dismissAnnouncement.frame.minX - r(16) - textX), height: announcementHeight)
        announcementButton.titleLabel?.font = .systemFont(ofSize: r(26))
        announcementButton.titleLabel?.lineBreakMode = .byTruncatingTail
        if showingPin {
            pinLine.frame = CGRect(x: r(32), y: noticeTop + r(128), width: r(6), height: r(64))
            pinTitle.frame = CGRect(x: r(58), y: noticeTop + r(120), width: width - r(142), height: r(34)); pinTitle.font = .systemFont(ofSize: r(24))
            notice.frame = CGRect(x: r(58), y: noticeTop + r(154), width: width - r(142), height: r(40)); notice.font = .systemFont(ofSize: r(26)); notice.textAlignment = .left; notice.numberOfLines = 1; notice.backgroundColor = NativeChatColor.surface
            dismissPin.frame = CGRect(x: width - r(84), y: noticeTop + r(116), width: r(72), height: r(88)); dismissPin.titleLabel?.font = .systemFont(ofSize: r(36))
        } else {
            notice.frame = CGRect(x: r(12), y: noticeTop + r(110), width: width - r(24), height: r(72)); notice.font = .systemFont(ofSize: r(24)); notice.textAlignment = .center; notice.numberOfLines = 2; notice.backgroundColor = NativeChatColor.field
        }
        let inputY = quoteOffset + draftOffset + mentionOffset
        mic.frame = CGRect(x: r(20), y: inputY + r(22), width: r(64), height: r(64)); mic.imageEdgeInsets = UIEdgeInsets(top: r(10), left: r(10), bottom: r(10), right: r(10))
        let sendWidth = send.isHidden ? 0 : r(116), inputX = r(96)
        let inputWidth = width - inputX - r(96) - sendWidth
        inputBox.frame = CGRect(x: inputX, y: inputY + r(18), width: inputWidth, height: r(72)); inputBox.layer.cornerRadius = r(36)
        input.frame = CGRect(x: r(18), y: 0, width: max(r(24), inputWidth - r(96)), height: r(72)); input.font = .systemFont(ofSize: r(28)); input.placeholderFont = input.font
        emoji.frame = CGRect(x: inputWidth - r(78), y: r(6), width: r(60), height: r(60)); emoji.setPreferredSymbolConfiguration(UIImage.SymbolConfiguration(pointSize: r(36), weight: .regular), forImageIn: .normal)
        plus.frame = CGRect(x: inputBox.frame.maxX + r(12), y: inputY + r(22), width: r(64), height: r(64)); plus.titleLabel?.font = .systemFont(ofSize: r(40))
        send.frame = CGRect(x: plus.frame.maxX + r(12), y: inputY + r(22), width: r(104), height: r(64)); send.layer.cornerRadius = r(10); send.titleLabel?.font = .systemFont(ofSize: r(28))
        [mic, inputBox, plus].forEach { $0.isHidden = hasVoice }; if hasVoice { send.isHidden = true }
        voicePanel.isHidden = !hasVoice; voicePanel.frame = CGRect(x: 0, y: quoteOffset + draftOffset, width: width, height: composer.bounds.height - quoteOffset - draftOffset); voiceLabel.frame = CGRect(x: r(32), y: r(16), width: width - r(64), height: r(48)); voiceLabel.font = .systemFont(ofSize: r(30)); voiceCancel.frame = CGRect(x: r(32), y: r(88), width: r(140), height: r(64)); voiceAction.frame = CGRect(x: width - r(172), y: r(88), width: r(140), height: r(64)); voicePlay.frame = CGRect(x: (width - r(180)) / 2, y: r(88), width: r(180), height: r(64)); voicePlay.isHidden = voiceDraft == nil; voiceAction.setTitle(recorder == nil ? "发送" : "结束录音", for: .normal)
        attachmentPanel.isHidden = !attachmentsVisible || hasVoice || mentionVisible; attachmentPanel.frame = CGRect(x: 0, y: inputY + r(108), width: width, height: r(attachmentHeight))
        emojiPanel.frame = CGRect(x: 0, y: inputY + r(108), width: width, height: r(542)); emojiPanel.isHidden = !emojiVisible || hasVoice || mentionVisible
        mentionPanel.frame = CGRect(x: 0, y: quoteOffset + draftOffset, width: width, height: mentionOffset); mentionPanel.isHidden = !mentionVisible || hasVoice
        for (index, button) in attachmentButtons.enumerated() { button.frame = CGRect(x: r(32) + CGFloat(index % 4) * r(164), y: r(24) + CGFloat(index / 4) * r(172), width: r(140), height: r(144)) }
        pendingMediaButton.isHidden = failedDrafts.isEmpty; pendingMediaButton.frame = CGRect(x: 0, y: quoteOffset, width: width, height: draftOffset); pendingMediaButton.setTitle("附件未发送 · 点此重试（\(failedDrafts.count)）", for: .normal); pendingMediaButton.titleLabel?.font = .systemFont(ofSize: r(24))
        latest.frame = CGRect(x: width - r(164), y: composer.frame.minY - r(108), width: r(140), height: r(72)); latest.titleLabel?.font = .systemFont(ofSize: r(24)); view.bringSubviewToFront(latest)
        quoteBar.frame = CGRect(x: 0, y: 0, width: width, height: quoteOffset)
        layoutMessageSelectBar(width: width, r: r)
    }
    private func updateQuoteBar() {
        quoteBar.configure(message: quoteDraft, policy: service.business.media)
        view.setNeedsLayout()
    }

    private func showForwardResult(_ message: String) {
        showNativeNotice(message)
    }
    private func render(scrollToBottom: Bool = false) {
        guard isViewLoaded, dataSource != nil else { return }
        guard !applyingSnapshot else { renderPending = true; bottomPending = bottomPending || scrollToBottom; return }
        let revision = service.historyReloadRevisions[conversation.id, default: 0]
        if historyReloadRevision != revision {
            historyReloadRevision = revision
            loadOperation = nil; loading = false; historyTask?.cancel()
            cursor = ""; isEnd = false; awaitingHistoryCursor = ""
            initialHistoryError = false
            hasLocalHistoryPreview = false; autoHistoryAllowed = true; lastAutomaticHistoryRequest = nil
            historyTask = nil
            if observer != nil { startHistoryRead() }
        }
        if let requested = awaitingHistoryCursor, requested == cursor,
           let page = service.completedHistoryPage(conversation, cursor: requested) {
            applyHistoryPage(page); awaitingHistoryCursor = nil
        }
        if navigationController?.topViewController === self, presentedViewController == nil, let result = service.takeForwardNotice(in: conversation.id) { showForwardResult(result) }
        let restriction = service.sendRestriction(conversation)
        let dismissed = service.isRoomDismissed(conversation)
        if dismissed && !composer.isHidden { input.resignFirstResponder() }
        composer.isHidden = dismissed
        if dismissed && !announcementButton.isHidden { updateAnnouncementBanner() }
        let pin = service.pinnedMessage(in: conversation)
        let isRemovingPin = pendingPinRemoval.map { pin?.isSamePin(as: $0) == true } ?? false
        showingPin = restriction == nil && pin != nil && !isRemovingPin
        notice.text = restriction ?? (showingPin ? pin?.preview : "")
        notice.isHidden = notice.text?.isEmpty != false
        notice.isUserInteractionEnabled = showingPin
        pinTitle.text = pin?.shared == true ? "置顶消息" : "仅为我置顶"
        [pinTitle, pinLine, dismissPin].forEach { $0.isHidden = !showingPin }; view.setNeedsLayout()
        heading.text = service.roomTitle(conversation); more.setTitle("⋯", for: .normal)
        updateMessageSelectBar()
        input.isEditable = !submitting && service.canSend(to: conversation); send.isEnabled = !submitting && service.canSend(to: conversation)
        let stored = service.visibleMessages(conversation.id)
        if let newest = stored.last(where: { $0.contentType == ChatSystemNotice.groupAnnouncementType && $0.status != 4 }),
           lastAnnouncementNotice.map({ newest.id != $0.id && newest.timestamp >= $0.timestamp }) ?? true {
            let firstNotice = lastAnnouncementNotice == nil
            lastAnnouncementNotice = (newest.id, newest.timestamp)
            if !firstNotice || groupDetailsTask == nil { refreshGroupDetails() }
        }
        if observer != nil { mediaPrefetch.update(items: stored, service: service, scope: conversation.type == 3 ? .group : .direct) }
        let storedMedia = Set(stored.filter { $0.senderID == service.imUserID }.compactMap { $0.media?.localPath }.filter { !$0.isEmpty })
        let previews = attachmentPreviews.values.filter { $0.media?.localPath.isEmpty != false || !storedMedia.contains($0.media?.localPath ?? "") }
        let recent = stored.isEmpty && focusID == nil ? service.recentHistoryPreview(in: conversation) : []
        historyPreviewIDs = Set(recent.map(\.id))
        let history = stored.isEmpty ? recent : stored
        let items = previews.isEmpty ? history : ChatTextItem.merge(history, Array(previews))
        updateHistoryStatus(hasMessages: !items.isEmpty)
        let preparingIDs = Set(attachmentPreviews.values.filter { $0.status != 3 }.map(\.id))
        let previewIDs = Set(attachmentPreviews.values.map(\.id)).union(historyPreviewIDs)
        dateSeparators = [:]; var previousDay: Date?; let calendar = Calendar.current
        let today = calendar.startOfDay(for: Date())
        var dateFormatter: DateFormatter?
        for item in items where item.timestamp > 0 {
            guard let date = NativeMessageTimestamp.date(item.timestamp) else { continue }
            let day = calendar.startOfDay(for: date)
            defer { previousDay = day }; guard previousDay != day else { continue }
            let diff = calendar.dateComponents([.day], from: day, to: today).day ?? 0
            if diff == 0 { dateSeparators[item.id] = "今天" }
            else if diff == 1 { dateSeparators[item.id] = "昨天" }
            else if diff > 1 && diff < 7 { dateSeparators[item.id] = "星期" + ["日", "一", "二", "三", "四", "五", "六"][calendar.component(.weekday, from: date) - 1] }
            else {
                let formatter = dateFormatter ?? DateFormatter()
                dateFormatter = formatter
                formatter.dateFormat = calendar.component(.year, from: date) == calendar.component(.year, from: today) ? "M月d日" : "yyyy年M月d日"
                dateSeparators[item.id] = formatter.string(from: date)
            }
        }
        let rows = Dictionary(items.map { item in
            let selection = multiSelecting && Self.canMultiSelect(item, isAttachmentPreview: previewIDs.contains(item.id)) ? selectedIDs.contains(item.id) : nil
            let inviteStatus = item.contentType == 110 ? service.inviteStatus(for: item) : nil
            return (item.id, RenderedRow(message: item, date: dateSeparators[item.id], status: service.sendingLabel(item),
                sending: service.mediaIsSending(item), preparing: preparingIDs.contains(item.id), selection: selection,
                inviteStatus: inviteStatus))
        }, uniquingKeysWith: { _, latest in latest })
        let changedIDs = items.map(\.id).filter { renderedRows[$0] != rows[$0] }
        let previousSnapshot = dataSource.snapshot()
        guard previousSnapshot.itemIdentifiers != items.map(\.id) || !changedIDs.isEmpty || scrollToBottom || focusPending else { return }
        let anchor = captureViewport()
        let snapshotGestureRevision = scrollGestureRevision
        renderedRows = rows
        measuredRows = measuredRows.filter { rows[$0.key] != nil }
        displayed = Dictionary(items.map { ($0.id, $0) }, uniquingKeysWith: { _, b in b })
        let distance = distanceFromLatest
        let followBottom = HistoryViewportPolicy.shouldFollowBottom(
            explicit: scrollToBottom,
            initial: !positionedInitialMessages,
            userInteracted: userInteracted,
            appended: previousSnapshot.itemIdentifiers.last != items.last?.id,
            atBottom: !previousSnapshot.itemIdentifiers.isEmpty && distance <= 1,
            nearBottom: distance <= 80,
            interacting: collection.isDragging || collection.isDecelerating
        )
        let previous = Set(previousSnapshot.itemIdentifiers)
        var snapshot = NSDiffableDataSourceSnapshot<Int, String>(); snapshot.appendSections([0]); snapshot.appendItems(items.map(\.id))
        snapshot.reconfigureItems(changedIDs.filter(previous.contains))
        applyingSnapshot = true
        dataSource.apply(snapshot, animatingDifferences: false) { [weak self] in
            guard let self = self else { return }
            self.view.layoutIfNeeded()
            self.collection.collectionViewLayout.invalidateLayout()
            self.collection.layoutIfNeeded()
            if self.focusPending, let focus = self.focusID, let index = self.dataSource.indexPath(for: focus) {
                self.focusPending = false; self.collection.scrollToItem(at: index, at: .centeredVertically, animated: false)
            } else if followBottom && !items.isEmpty && (scrollToBottom || self.scrollGestureRevision == snapshotGestureRevision) {
                self.scrollToLatest(animated: false)
            } else {
                self.restoreViewport(anchor)
            }
            if !items.isEmpty { self.positionedInitialMessages = true }
            self.applyingSnapshot = false; self.updateLatestButton(); self.applyPendingMediaSizes()
            if self.renderPending {
                let bottom = self.bottomPending; self.renderPending = false; self.bottomPending = false
                self.render(scrollToBottom: bottom)
            }
        }
    }

    func collectionView(_ collectionView: UICollectionView, layout collectionViewLayout: UICollectionViewLayout, sizeForItemAt indexPath: IndexPath) -> CGSize {
        let width = collectionView.bounds.width
        guard let id = dataSource.itemIdentifier(for: indexPath), let row = renderedRows[id] else { return CGSize(width: width, height: 1) }
        let size = mediaSizes[id]
        if let cached = measuredRows[id], cached.width == width, cached.row == row, cached.mediaSize == size { return CGSize(width: width, height: cached.height) }
        sizingCell.configure(message: row.message, service: service, date: row.date, preparing: row.preparing, group: conversation.type == 3, loadResources: false, resolvedMediaSize: size)
        sizingCell.showSelectionCircle(row.selection)
        let height = sizingCell.measuredHeight(width: width)
        measuredRows[id] = MeasuredRow(row: row, width: width, mediaSize: size, height: height)
        return CGSize(width: width, height: height)
    }

    private struct ViewportAnchor {
        let id: String; let distance: CGFloat; let gestureRevision: UInt64; let translation: CGFloat
    }
    private func captureViewport() -> ViewportAnchor? {
        guard let index = collection.indexPathsForVisibleItems.sorted().first,
              let id = dataSource.itemIdentifier(for: index), let frame = collection.layoutAttributesForItem(at: index)?.frame else { return nil }
        return ViewportAnchor(id: id, distance: frame.minY - collection.contentOffset.y, gestureRevision: scrollGestureRevision, translation: collection.panGestureRecognizer.translation(in: collection).y)
    }
    private func restoreViewport(_ anchor: ViewportAnchor?) {
        guard let anchor = anchor, anchor.gestureRevision == scrollGestureRevision,
              let index = dataSource.indexPath(for: anchor.id), let frame = collection.layoutAttributesForItem(at: index)?.frame else { return }
        let delta = collection.isDragging ? anchor.translation - collection.panGestureRecognizer.translation(in: collection).y : 0
        let minimum = -collection.adjustedContentInset.top
        collection.contentOffset.y = CGFloat(HistoryViewportPolicy.restoredOffset(anchorMinY: Double(frame.minY), distanceFromTop: Double(anchor.distance), gestureDelta: Double(delta), minimum: Double(minimum), maximum: Double(latestOffsetY)))
        lastHistoryOffset = collection.contentOffset.y
    }
    private func applyPendingMediaSizes() {
        guard !pendingMediaSizes.isEmpty, !applyingSnapshot, !collection.isDragging, !collection.isDecelerating else { return }
        let wasAtBottom = distanceFromLatest <= 1
        let anchor = wasAtBottom ? nil : captureViewport()
        let updates = pendingMediaSizes; pendingMediaSizes = [:]
        for (id, size) in updates { mediaSizes[id] = size; measuredRows[id] = nil }
        for case let cell as NativeMessageCell in collection.visibleCells {
            guard let index = collection.indexPath(for: cell), let id = dataSource.itemIdentifier(for: index), let size = updates[id] else { continue }
            cell.updateResolvedMediaSize(size)
        }
        UIView.performWithoutAnimation {
            collection.collectionViewLayout.invalidateLayout()
            collection.layoutIfNeeded()
            if wasAtBottom { scrollToLatest(animated: false) }
            else { restoreViewport(anchor) }
        }
        updateLatestButton()
    }

    private func installHistoryStatus() {
        historyStatus.titleLabel?.font = .preferredFont(forTextStyle: .subheadline)
        historyStatus.setTitleColor(NativeChatColor.secondary, for: .disabled)
        historyStatus.accessibilityIdentifier = "initialHistoryStatus"
        historyStatus.addTarget(self, action: #selector(retryInitialHistory), for: .touchUpInside)
        historyStatus.isHidden = true
        historySpinner.hidesWhenStopped = true
        let stack = UIStackView(arrangedSubviews: [historySpinner, historyStatus])
        stack.alignment = .center
        stack.spacing = 10
        stack.translatesAutoresizingMaskIntoConstraints = false
        view.addSubview(stack)
        NSLayoutConstraint.activate([
            stack.centerXAnchor.constraint(equalTo: collection.centerXAnchor),
            stack.centerYAnchor.constraint(equalTo: collection.centerYAnchor),
            historyStatus.heightAnchor.constraint(greaterThanOrEqualToConstant: 44)
        ])
    }

    private func updateHistoryStatus(hasMessages: Bool) {
        let hideStatus = hasMessages || service.isRoomDismissed(conversation)
        historyStatus.isHidden = hideStatus
        guard !hideStatus else { historySpinner.stopAnimating(); return }
        let failed = initialHistoryError || service.historyNeedsRetry(conversation, cursor: cursor)
        let syncPending = isEnd && service.historyIsSyncing
        let canContinue = !isEnd && !cursor.isEmpty && awaitingHistoryCursor == nil
        let showRetry = !loading && (failed || syncPending || canContinue)
        let title: String
        if showRetry && syncPending { title = "消息仍在同步，点此重试" }
        else if showRetry && failed { title = "消息暂未加载，点此重试" }
        else if showRetry { title = "点此继续加载历史消息" }
        else if isEnd && !loading { title = "暂无消息" }
        else { title = "正在加载消息…" }
        historyStatus.setTitle(title, for: .normal)
        historyStatus.isEnabled = showRetry
        if !showRetry && !isEnd { historySpinner.startAnimating() }
        else { historySpinner.stopAnimating() }
    }

    @objc private func retryInitialHistory() {
        guard !loading, historyTask == nil else { return }
        initialHistoryError = false
        if isEnd { cursor = "" }
        isEnd = false
        if let focusID, focusPending, cursor.isEmpty || cursor == focusID {
            cursor = focusID
            startFocusedHistoryRead(focusID)
        } else {
            service.retryHistory(conversation, cursor: cursor)
            startHistoryRead()
        }
        updateHistoryStatus(hasMessages: !displayed.isEmpty)
    }

    private func startFocusedHistoryRead(_ id: String) {
        startHistoryRead(focusing: id)
    }

    private func startHistoryRead(focusing id: String? = nil) {
        guard historyTask == nil else { return }
        let request = UUID()
        historyReadID = request
        historyTask = Task { [weak self] in
            guard let self else { return }
            defer { if historyReadID == request { historyTask = nil } }
            if let id {
                do { try await service.focusMessage(id, in: conversation, useLocalBoundary: focusUsesLocalBoundary) }
                catch {
                    guard !Task.isCancelled, historyReadID == request else { return }
                    initialHistoryError = true
                    updateHistoryStatus(hasMessages: !displayed.isEmpty)
                    if !displayed.isEmpty { showNativeNotice(error.localizedDescription) }
                    return
                }
            }
            guard !Task.isCancelled else { return }
            await loadOlder()
        }
    }

    private func loadOlder() async {
        guard !loading, !isEnd, service.isActive else { refresh.endRefreshing(); return }
        let operation = UUID(); loadOperation = operation; loading = true
        let requested = cursor
        awaitingHistoryCursor = requested
        initialHistoryError = false
        updateHistoryStatus(hasMessages: !displayed.isEmpty)
        defer {
            if loadOperation == operation {
                loading = false; refresh.endRefreshing()
                updateHistoryStatus(hasMessages: !displayed.isEmpty)
            }
        }
        do {
            let page = try await service.history(conversation, cursor: requested)
            guard loadOperation == operation, service.isActive else { return }
            if page.isLocalPreview {
                hasLocalHistoryPreview = hasLocalHistoryPreview || !page.messages.isEmpty
                if page.localExhausted { autoHistoryAllowed = false }
            } else if cursor == requested { applyHistoryPage(page); awaitingHistoryCursor = nil }
            render()
        } catch {
            guard loadOperation == operation, service.isActive else { return }
            autoHistoryAllowed = false
            if displayed.isEmpty { initialHistoryError = true }
            else { showNativeNotice(error.localizedDescription) }
        }
    }

    private func applyHistoryPage(_ page: NativeHistoryPage) {
        guard !page.isLocalPreview else { return }
        if let oldest = page.messages.min(by: { $0.timestamp == $1.timestamp ? $0.id < $1.id : $0.timestamp < $1.timestamp }) { cursor = oldest.id }
        isEnd = page.isEnd
        autoHistoryAllowed = true
        refresh.attributedTitle = nil
    }

    func scrollViewWillBeginDragging(_ scrollView: UIScrollView) {
        userInteracted = true; scrollGestureRevision &+= 1
        autoHistoryAllowed = true; lastAutomaticHistoryRequest = nil; lastHistoryOffset = scrollView.contentOffset.y
    }
    func scrollViewDidEndDragging(_ scrollView: UIScrollView, willDecelerate decelerate: Bool) { if !decelerate { applyPendingMediaSizes() } }
    func scrollViewDidEndDecelerating(_ scrollView: UIScrollView) { applyPendingMediaSizes() }
    func scrollViewDidScroll(_ scrollView: UIScrollView) {
        updateLatestButton()
        let towardHistory = scrollView.contentOffset.y < lastHistoryOffset
        lastHistoryOffset = scrollView.contentOffset.y
        guard scrollView === collection, historyTask == nil,
              HistoryViewportPolicy.shouldPrefetch(distanceFromTop: Double(scrollView.contentOffset.y + scrollView.adjustedContentInset.top), viewportHeight: Double(scrollView.bounds.height), movingTowardHistory: towardHistory, interacting: scrollView.isDragging || scrollView.isDecelerating, canLoad: autoHistoryAllowed && !loading && !isEnd && (!cursor.isEmpty || hasLocalHistoryPreview)) else { return }
        // 同一次手势中，游标和已显示的最早消息都没有推进时不重复请求；新手势可重试。
        let fingerprint = cursor + "|" + (dataSource.snapshot().itemIdentifiers.first ?? "")
        guard fingerprint != lastAutomaticHistoryRequest else { return }
        lastAutomaticHistoryRequest = fingerprint
        startHistoryRead()
    }
    private var latestOffsetY: CGFloat {
        max(-collection.adjustedContentInset.top, collection.contentSize.height - collection.bounds.height + collection.adjustedContentInset.bottom)
    }

    private var distanceFromLatest: CGFloat { latestOffsetY - collection.contentOffset.y }

    private func scrollToLatest(animated: Bool) {
        collection.setContentOffset(CGPoint(x: collection.contentOffset.x, y: latestOffsetY), animated: animated)
    }

    private func updateLatestButton() {
        guard isViewLoaded, collection != nil else { return }
        latest.isHidden = distanceFromLatest < 140
    }

    @objc private func returnLatest() { scrollToLatest(animated: true) }
    private func locate(_ id: String) {
        guard actionTask == nil else { return }
        actionTask = Task { [weak self] in guard let self = self else { return }; defer { self.actionTask = nil }; do {
            try await self.service.focusMessage(id, in: self.conversation); try Task.checkCancellation(); self.render()
            guard self.navigationController?.topViewController === self else { return }
            DispatchQueue.main.async { [weak self] in guard let self = self, self.navigationController?.topViewController === self, let index = self.dataSource.indexPath(for: id) else { return }; self.collection.scrollToItem(at: index, at: .centeredVertically, animated: true) }
        } catch { if !Task.isCancelled, self.navigationController?.topViewController === self { self.showNativeNotice(error.localizedDescription) } } }
    }
    private func openSender(_ message: ChatTextItem) {
        let id = GroupVisibility.businessUserID(message.senderID)
        guard !multiSelecting, !id.isEmpty else { return }
        if id == service.business.userID {
            navigationController?.pushViewController(NativeProfileController(context: service.business, service: service), animated: true)
            return
        }
        guard conversation.type == 3 else {
            navigationController?.pushViewController(NativeContactController(service: service, userID: id, isFriend: false), animated: true)
            return
        }
        guard actionTask == nil else { return }
        actionTask = Task { [weak self] in
            guard let self = self else { return }
            defer { self.actionTask = nil }
            do {
                let groupID = try await self.service.businessPeerID(self.conversation)
                try Task.checkCancellation()
                guard self.navigationController?.topViewController === self else { return }
                self.navigationController?.pushViewController(NativeContactController(service: self.service, userID: id, isFriend: false, groupID: groupID), animated: true)
            } catch {
                if !Task.isCancelled, self.navigationController?.topViewController === self { self.showNativeNotice(error.localizedDescription) }
            }
        }
    }
    private func mentionSender(_ message: ChatTextItem) {
        guard actionTask == nil, conversation.type == 3, !multiSelecting else { return }; let user = GroupVisibility.businessUserID(message.senderID); guard !user.isEmpty else { return }
        actionTask = Task { [weak self] in guard let self = self else { return }; defer { self.actionTask = nil }; do {
            let groupID = try await self.service.businessPeerID(self.conversation); var cursor: String?; var seen = Set<String>(); var member: NativeGroupMember?
            repeat { try Task.checkCancellation(); var query = [URLQueryItem(name: "groupId", value: groupID), URLQueryItem(name: "limit", value: "40")]; if let cursor = cursor { query.append(URLQueryItem(name: "cursor", value: cursor)) }; let page: NativePage<NativeGroupMember> = try await self.service.business.request("group-members", query: query); member = page.items.first { $0.id == user }; if member != nil || !page.hasMore { break }; guard let next = page.nextCursor, seen.insert(next).inserted else { throw APIError.invalidResponse }; cursor = next } while true
            try Task.checkCancellation(); guard self.navigationController?.topViewController === self else { return }; guard let member = member else { self.showNativeNotice("该成员已不在群中。"); return }
            self.closeMentionPanel()
            if !self.mentionDraft.contains(where: { $0.id == member.id }) { self.mentionDraft.append(member) }
            self.input.insertText("@" + member.name + " "); self.inputChanged(); self.input.becomeFirstResponder()
        } catch { if !Task.isCancelled, self.navigationController?.topViewController === self { self.showNativeNotice(error.localizedDescription) } } }
    }
    private func recallMessages(_ messages: [ChatTextItem], canManageSender: Bool = false) {
        let targets = messages.filter { MessageMenuCapabilities(contentType: $0.contentType, status: $0.status).canRecall(isMine: $0.senderID == service.imUserID, canManageSender: canManageSender || canManageGroup) }
        guard actionTask == nil else { return }
        guard !targets.isEmpty else { showNativeNotice("没有可撤回的消息。"); return }
        let others = targets.contains { $0.senderID != service.imUserID }
        let alert = UIAlertController(title: "撤回消息", message: others ? "请输入撤回原因" : "确定撤回这 \(targets.count) 条消息？", preferredStyle: .alert)
        if others { alert.addTextField { $0.placeholder = "请输入撤回原因"; $0.text = "管理员撤回" } }
        alert.addAction(UIAlertAction(title: "取消", style: .cancel)); alert.addAction(UIAlertAction(title: "撤回", style: .destructive) { [weak self, weak alert] _ in guard let self = self else { return }; let reason = others ? (alert?.textFields?.first?.text ?? "").trimmingCharacters(in: .whitespacesAndNewlines) : ""; guard !others || !reason.isEmpty else { self.showNativeNotice("请输入撤回原因。"); return }; self.actionTask = Task { defer { self.actionTask = nil }; let peer: String; do { peer = try await self.service.businessPeerID(self.conversation) } catch { if !Task.isCancelled, self.navigationController?.topViewController === self { self.showNativeNotice(error.localizedDescription) }; return }; var failures: [String] = []; var offset = 0; while offset < targets.count { if Task.isCancelled || !self.service.isActive { return }; let end = min(offset + 4, targets.count); let batch = targets[offset..<end]; offset = end; await withTaskGroup(of: String?.self) { group in for item in batch { let itemReason = item.senderID == self.service.imUserID ? nil : reason; group.addTask { @MainActor in do { try await self.service.recall(item, in: self.conversation, reason: itemReason, peer: peer); return nil } catch { return Task.isCancelled ? nil : error.localizedDescription } } }; for await failure in group { if let failure, !failure.isEmpty { failures.append(failure) } } } }; guard !Task.isCancelled, self.navigationController?.topViewController === self else { return }; self.multiSelecting = false; self.selectedIDs = []; self.render(); if !failures.isEmpty { var seen: [String: Int] = [:]; var order: [String] = []; for failure in failures { if seen[failure] == nil { order.append(failure) }; seen[failure, default: 0] += 1 }; let lines = order.map { seen[$0] == 1 ? $0 : "\($0)（\(seen[$0]!)）" }; self.showNativeNotice("已撤回 \(targets.count - failures.count) 条，\(failures.count) 条失败：\n" + lines.joined(separator: "\n")) } } }); present(alert, animated: true)
    }
    private func deleteSelected(_ messages: [ChatTextItem]) {
        guard actionTask == nil else { return }; let alert = UIAlertController(title: "删除消息", message: "确定删除选中的 \(messages.count) 条消息？", preferredStyle: .alert); alert.addAction(UIAlertAction(title: "取消", style: .cancel)); alert.addAction(UIAlertAction(title: "删除", style: .destructive) { [weak self] _ in guard let self = self else { return }; self.actionTask = Task { defer { self.actionTask = nil }; var failures: [String] = []; for item in messages { guard !Task.isCancelled, self.service.isActive else { break }; do { try await self.service.delete(item, in: self.conversation) } catch { if Task.isCancelled { return }; failures.append(error.localizedDescription) } }; guard !Task.isCancelled, self.navigationController?.topViewController === self else { return }; self.multiSelecting = false; self.selectedIDs = []; self.render(); if !failures.isEmpty { self.showNativeNotice("有 \(failures.count) 条消息删除失败：\n" + failures.joined(separator: "\n")) } } }); present(alert, animated: true)
    }
    private func openBusinessCard(_ card: BusinessMessageCard) {
        if card.kind == .joinRequest {
            navigationController?.pushViewController(NativeGroupRequestsController(service: service, groupID: card.groupID), animated: true)
            return
        }
        guard actionTask == nil, presentedViewController == nil, service.beginOpeningInvite(card.token) else { return }
        let alert = UIAlertController(title: "加入群聊", message: "确认加入“\(card.groupName)”？", preferredStyle: .alert)
        alert.addAction(UIAlertAction(title: "取消", style: .cancel))
        alert.addAction(UIAlertAction(title: "申请加入", style: .default) { [weak self] _ in
            self?.acceptInvitation(card)
        })
        present(alert, animated: true)
    }

    private func acceptInvitation(_ card: BusinessMessageCard) {
        guard actionTask == nil else { return }
        actionTask = Task { [weak self] in
            guard let self else { return }
            defer { self.actionTask = nil }
            do {
                struct Result: Decodable { let nextAction: String; let group: NativeGroup? }
                let allowed = CharacterSet(charactersIn: "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-._~")
                guard let token = card.token.addingPercentEncoding(withAllowedCharacters: allowed) else { throw APIError.invalidResponse }
                let result: Result = try await service.business.request("group-invitations/\(token)/accept", method: "POST", body: [:])
                if result.nextAction == "pending_approval" {
                    service.updateInviteStatus("已申请加入", token: card.token)
                    if !Task.isCancelled, navigationController?.topViewController === self { showNativeNotice("已提交入群申请，等待管理员审核。") }
                    return
                }
                guard ["joined", "already_member"].contains(result.nextAction) else { throw APIError.invalidResponse }
                service.updateInviteStatus("已加入群聊", token: card.token)
                try Task.checkCancellation()
                guard navigationController?.topViewController === self else { return }
                let peer: NativeGroupPeer = try await service.business.request("im/groups/\(result.group?.id ?? card.groupID)")
                let chat = try await service.openConversation(target: peer.imGroupId, type: 3)
                try Task.checkCancellation()
                guard navigationController?.topViewController === self else { return }
                navigationController?.pushViewController(NativeConversationViewController(service: service, conversation: chat), animated: true)
            } catch {
                if !Task.isCancelled, navigationController?.topViewController === self { showNativeNotice(error.localizedDescription) }
            }
        }
    }

    @objc private func inputChanged() {
        input.refreshPlaceholderVisibility()
        if conversation.type == 3, !multiSelecting { syncAtMentionFromInput() }
        else if mentionVisible { closeMentionPanel() }
        send.isHidden = (input.text ?? "").trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
        view.setNeedsLayout()
    }
    @objc private func sendText() {
        let draft = input.text ?? ""
        let text = draft.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !text.isEmpty, !submitting, service.canSend(to: conversation) else { return }
        let mentions = mentionDraft
        let all = mentionAll
        let quote = quoteDraft
        guard let submission = composerSubmission.begin() else { return }
        closeMentionPanel()
        render()
        let persisted: () -> Void = { [weak self] in
            guard let self = self, self.composerSubmission.finish(submission) else { return }
            if self.input.text == draft {
                self.input.text = ""
                self.mentionDraft = []
                self.mentionAll = false
                if self.quoteDraft?.id == quote?.id { self.quoteDraft = nil }
                self.input.placeholder = "输入消息"
                self.inputChanged()
            }
            self.render(scrollToBottom: true)
        }
        Task { [weak self] in
            guard let self = self else { return }
            defer {
                self.composerSubmission.finish(submission)
                self.render()
            }
            do {
                if all || !mentions.isEmpty {
                    try await self.service.sendAt(text, users: mentions, all: all, quoted: quote,
                                                  to: self.conversation, onPersisted: persisted)
                } else if let quote = quote {
                    try await self.service.sendQuote(text, original: quote, to: self.conversation, onPersisted: persisted)
                } else {
                    try await self.service.send(text, to: self.conversation, onPersisted: persisted)
                }
                self.render(scrollToBottom: true)
            } catch {
                if self.service.isActive, self.view.window != nil { self.showNativeNotice(error.localizedDescription) }
            }
        }
    }
    @objc private func pullHistory() {
        if historyStatus.isEnabled && displayed.isEmpty { retryInitialHistory() }
        else if loading || historyTask != nil { refresh.endRefreshing() }
        else { startHistoryRead() }
    }
    @objc private func goBack() { navigationController?.popViewController(animated: true) }
    @objc private func showMenu() {
        // 与 uni-app 手机端一致：右上角直接进入聊天资料，置顶和查找记录在资料页里。
        openDetails()
    }
    private struct MessageMenuAuthority {
        let groupID: String
        let user: String
        let member: NativeGroupMember?
        let canManage: Bool
    }

    @objc private func messageActions(_ recognizer: UILongPressGestureRecognizer) {
        guard recognizer.state == .began, actionTask == nil, presentedViewController == nil,
              let index = collection.indexPathForItem(at: recognizer.location(in: collection)),
              let id = dataSource.itemIdentifier(for: index), let message = displayed[id],
              !historyPreviewIDs.contains(id) else { return }
        if let preview = attachmentPreviews.first(where: { $0.value.id == id }) {
            guard !pendingMediaIDs.contains(preview.key), let draft = pendingAttachments.first(where: { $0.id == preview.key }) else { showNativeNotice("媒体正在准备，请稍候。"); return }
            let retry = NativeMenuItem(title: "重新发送", action: { [weak self] in Task { await self?.sendPendingAttachment(draft) } })
            let remove = NativeMenuItem(title: "删除", destructive: true, action: { [weak self] in self?.pendingAttachments.removeAll { $0.id == draft.id }; self?.attachmentPreviews[draft.id] = nil; self?.render() })
            present(NativeMessageActionOverlay(grid: [retry, remove], wide: [], anchorInWindow: recognizer.location(in: view.window)), animated: true)
            return
        }
        if let cell = collection.cellForItem(at: index) as? NativeMessageCell, cell.avatarContains(recognizer.location(in: cell.contentView)), conversation.type == 3, message.senderID != service.imUserID {
            present(NativeAtActionSheet { [weak self] in self?.mentionSender(message) }, animated: true)
            return
        }
        let anchor = recognizer.location(in: view.window)
        if conversation.type != 3 || message.senderID == service.imUserID {
            presentMessageActions(message, anchor: anchor, authority: nil)
            return
        }
        // 先读取真实角色，避免管理员操作管理员、群主或把请求失败误判成已离群。
        actionTask = Task { [weak self] in
            guard let self = self else { return }; defer { self.actionTask = nil }
            var authority: MessageMenuAuthority?
            do { authority = try await self.loadMessageMenuAuthority(message) }
            catch { if Task.isCancelled { return }; self.showNativeNotice("成员权限读取失败，暂不显示管理操作。") }
            guard !Task.isCancelled, self.service.isActive, self.navigationController?.topViewController === self,
                  self.presentedViewController == nil, let current = self.displayed[id] else { return }
            self.presentMessageActions(current, anchor: anchor, authority: authority)
        }
    }

    private func loadMessageMenuAuthority(_ message: ChatTextItem) async throws -> MessageMenuAuthority? {
        let groupID = try await service.businessPeerID(conversation), user = GroupVisibility.businessUserID(message.senderID)
        guard !user.isEmpty else { return nil }
        let group: NativeGroup = try await service.business.request("groups/detail", query: [URLQueryItem(name: "groupId", value: groupID)])
        let owner = group.ownerId == service.business.userID || group.isOwner
        let admin = ["admin", "60"].contains((group.myRole ?? group.role ?? "").lowercased())
        guard group.canManage, owner || admin, user != group.ownerId else { return nil }
        var cursor: String?, member: NativeGroupMember?, seen = Set<String>()
        repeat {
            try Task.checkCancellation()
            var query = [URLQueryItem(name: "groupId", value: groupID), URLQueryItem(name: "limit", value: "100")]
            if let cursor = cursor { query.append(URLQueryItem(name: "cursor", value: cursor)) }
            let page: NativePage<NativeGroupMember> = try await service.business.request("group-members", query: query)
            member = page.items.first { $0.id == user }
            if member != nil || !page.hasMore { break }
            guard let next = page.nextCursor, seen.insert(next).inserted else { throw APIError.invalidResponse }; cursor = next
        } while true
        let targetOwner = member.map { ["owner", "100"].contains($0.role) } ?? false
        let targetAdmin = member.map { ["admin", "60"].contains($0.role) } ?? false
        let manageable = !targetOwner && (owner || !targetAdmin)
        return MessageMenuAuthority(groupID: groupID, user: user, member: member, canManage: manageable)
    }

    private func presentMessageActions(_ message: ChatTextItem, anchor: CGPoint, authority: MessageMenuAuthority?) {
        let entry = service.outboxEntries.first { $0.clientMsgID == message.id }
        let capabilities = MessageMenuCapabilities(contentType: message.contentType, status: message.status)
        var grid: [NativeMenuItem] = [], wide: [NativeMenuItem] = []
        if let entry = entry, entry.state == .failed {
            grid.append(NativeMenuItem(title: "重新发送", action: { [weak self] in guard let self = self else { return }; Task { do { try await self.service.retry(entry) } catch { self.showNativeNotice(error.localizedDescription) } } }))
        }
        if capabilities.canRecall(isMine: message.senderID == service.imUserID, canManageSender: authority?.canManage == true) {
            grid.append(NativeMenuItem(title: "撤回", action: { [weak self] in self?.recallMessages([message], canManageSender: authority?.canManage == true) }))
        }
        if capabilities.forward { grid.append(NativeMenuItem(title: "转发", action: { [weak self] in guard let self = self else { return }; self.navigationController?.pushViewController(NativeForwardPickerController(service: self.service, message: message, sourceConversation: self.conversation), animated: true) })) }
        if capabilities.quote { grid.append(NativeMenuItem(title: "引用", action: { [weak self] in self?.quoteDraft = message; self?.input.placeholder = "回复：" + message.text; self?.input.becomeFirstResponder() })) }
        if capabilities.copyText {
            grid.append(NativeMenuItem(title: "复制", action: { [weak self] in UIPasteboard.general.string = message.text; self?.showNativeNotice("已复制。") }))
            grid.append(NativeMenuItem(title: "选择文字", action: { [weak self] in self?.navigationController?.pushViewController(NativeTextSelectionController(text: message.text), animated: true) }))
        }
        if capabilities.saveImage || capabilities.saveVideo { grid.append(NativeMenuItem(title: capabilities.saveImage ? "保存图片" : "保存视频", action: { [weak self] in self?.saveMessageMedia(message) })) }
        if capabilities.addSticker { grid.append(NativeMenuItem(title: "加入表情包", action: { [weak self] in self?.addMessageSticker(message) })) }
        if capabilities.favorite {
            grid.append(NativeMenuItem(title: "收藏", action: { [weak self] in self?.favorite(message) }))
            if capabilities.pin { grid.append(NativeMenuItem(title: service.pinnedMessage(in: conversation)?.id == message.id ? "取消置顶" : "置顶", action: { [weak self] in self?.choosePin(message) })) }
            if conversation.type == 3, message.senderID != service.imUserID {
                grid.append(NativeMenuItem(title: "检举", action: { [weak self] in guard let self = self else { return }; let id = GroupVisibility.businessUserID(message.senderID); guard !id.isEmpty else { return }; self.navigationController?.pushViewController(NativeReportController(context: self.service.business, targetID: id, group: false), animated: true) }))
                grid.append(NativeMenuItem(title: "@TA", action: { [weak self] in self?.mentionSender(message) }))
            }
            if let authority = authority, authority.canManage {
                if let member = authority.member {
                    grid.append(NativeMenuItem(title: member.isMuted == true ? "解除禁言" : "禁言", action: { [weak self] in self?.chooseSenderMute(groupID: authority.groupID, user: authority.user, muted: member.isMuted == true) }))
                    for deleteMessages in [true, false] { wide.append(NativeMenuItem(title: deleteMessages ? "移除并删除其消息" : "仅移除该成员", action: { [weak self] in self?.confirmSenderChange(groupID: authority.groupID, user: authority.user, remove: true, deleteMessages: deleteMessages) })) }
                } else { wide.append(NativeMenuItem(title: "删除其全部消息", action: { [weak self] in self?.confirmSenderChange(groupID: authority.groupID, user: authority.user, remove: false, deleteMessages: true) })) }
            }
        }
        // 未确认消息保留核对入口；不会因 UI 对齐而绕过发送结果安全门。
        if let entry = entry, entry.state != .failed { grid.append(NativeMenuItem(title: "核对发送结果", action: { [weak self] in guard let self = self else { return }; Task { await self.service.reconcile(conversationID: self.conversation.id) } })) }
        grid.append(NativeMenuItem(title: "删除", action: { [weak self] in self?.deleteSelected([message]) }))
        if Self.canMultiSelect(message, isAttachmentPreview: attachmentPreviews.values.contains(where: { $0.id == message.id })) { grid.append(NativeMenuItem(title: "多选", action: { [weak self] in self?.beginMultiSelect(message) })) }
        present(NativeMessageActionOverlay(grid: grid, wide: wide, anchorInWindow: anchor), animated: true)
    }

    private func saveMessageMedia(_ message: ChatTextItem) {
        guard actionTask == nil, let media = message.media else { return }
        let local = service.ownedMediaURL(for: message)
        actionTask = Task { [weak self] in
            guard let self = self else { return }; defer { self.actionTask = nil }
            do { try await NativeMediaExport.save(media: media, policy: self.service.business.media, ownedLocal: local); try Task.checkCancellation(); if self.service.isActive { self.showNativeNotice("已保存到相册。") } }
            catch { if !Task.isCancelled, self.service.isActive { self.showNativeNotice(error.localizedDescription) } }
        }
    }
    private func addMessageSticker(_ message: ChatTextItem) {
        runAction { [self] in
            try await NativeStickerAddition.add(message, service: service) { actionProgress.update($0) }
            emojiPanel.reloadStickers(); showNativeNotice("已加入表情包。")
        }
    }

    private func runAction(_ work: @escaping () async throws -> Void) {
        guard actionTask == nil else { return }
        actionTask = Task { [weak self] in
            guard let self = self else { return }
            defer { self.actionTask = nil }
            do { try Task.checkCancellation(); try await work() }
            catch { if !Task.isCancelled, self.service.isActive, self.view.window != nil { self.showNativeNotice(error.localizedDescription) } }
        }
    }

    private func chooseSenderMute(groupID: String, user: String, muted: Bool) {
        func apply(_ seconds: Int?) {
            guard actionTask == nil else { return }
            actionTask = Task { [weak self] in guard let self = self else { return }; defer { self.actionTask = nil }; do {
                var body: [String: JSONValue] = ["groupId": .string(groupID), "memberUserId": .string(user)]; if let seconds = seconds { body["mutedSeconds"] = .number(Double(seconds)) }
                try await self.service.business.change(seconds == nil ? "group-members/unmute" : "group-members/mute", body: body); self.showNativeNotice(seconds == nil ? "已解除禁言。" : "已禁言。")
            } catch { if !Task.isCancelled { self.showNativeNotice(error.localizedDescription) } } }
        }
        if muted { apply(nil); return }
        let sheet = UIAlertController(title: "禁言时长", message: nil, preferredStyle: .actionSheet)
        for (title, seconds) in [("10 分钟", 600), ("1 小时", 3600), ("12 小时", 43200), ("1 天", 86400), ("7 天", 604800), ("30 天", 2592000)] { sheet.addAction(UIAlertAction(title: title, style: .default) { _ in apply(seconds) }) }
        sheet.addAction(UIAlertAction(title: "取消", style: .cancel)); sheet.popoverPresentationController?.sourceView = collection; present(sheet, animated: true)
    }
    private func confirmSenderChange(groupID: String, user: String, remove: Bool, deleteMessages: Bool) {
        let title = remove ? (deleteMessages ? "移除并删除其消息" : "仅移除该成员") : "删除其全部消息"
        let alert = UIAlertController(title: title, message: deleteMessages ? "确认操作？消息将对所有群成员隐藏，此操作不可恢复。" : "确定从群聊中移除该成员？", preferredStyle: .alert)
        alert.addAction(UIAlertAction(title: "取消", style: .cancel)); alert.addAction(UIAlertAction(title: "确认", style: .destructive) { [weak self] _ in
            guard let self = self, self.actionTask == nil else { return }
            self.actionTask = Task { defer { self.actionTask = nil }; do {
                if remove { try await self.service.business.change("groups/\(groupID)/members/\(user)", method: "DELETE", body: ["deleteMessages": .bool(deleteMessages)]) }
                else { try await self.service.business.change("group-members/purge-messages", body: ["groupId": .string(groupID), "memberUserId": .string(user)]) }
                try Task.checkCancellation(); if deleteMessages { try await self.service.refreshGroupVisibility(self.conversation, requireFresh: true) }; self.render(); self.showNativeNotice("操作已完成。")
            } catch { if !Task.isCancelled { self.showNativeNotice(error.localizedDescription) } } }
        }); present(alert, animated: true)
    }

    func textView(_ textView: UITextView, shouldChangeTextIn range: NSRange, replacementText text: String) -> Bool {
        guard text == "\n" else { return true }
        switch ComposerReturnBehavior.action(enterToSend: enterToSend) {
        case .send:
            sendText()
        case .insertNewline:
            return true
        }
        return false
    }
    func textViewDidChange(_ textView: UITextView) { inputChanged() }
    func textViewDidBeginEditing(_ textView: UITextView) { textView.returnKeyType = enterToSend ? .send : .default; attachmentsVisible = false; emojiVisible = false; emojiPanel.setVisible(false); view.setNeedsLayout() }
    @objc private func showEmoji() {
        guard service.canSend(to: conversation) else { return }; closeMentionPanel(); emojiVisible.toggle(); attachmentsVisible = false; input.resignFirstResponder(); emojiPanel.setVisible(emojiVisible); view.setNeedsLayout()
    }
    private func openStickerUpload() { navigationController?.pushViewController(NativeEmotionsController(context: service.business, beginUpload: true, onSelected: { [weak self] sticker in self?.sendSticker(sticker) }), animated: true) }
    private func deleteSticker(_ sticker: NativeSticker) { let alert = UIAlertController(title: "删除表情", message: "确定删除这个表情吗？", preferredStyle: .alert); alert.addAction(UIAlertAction(title: "取消", style: .cancel)); alert.addAction(UIAlertAction(title: "删除", style: .destructive) { [weak self] _ in guard let self = self else { return }; Task { do { try await self.service.business.change("stickers/delete", body: ["stickerIds": .array([.string(sticker.id)])]); self.emojiPanel.reloadStickers() } catch { self.showNativeNotice(error.localizedDescription) } } }); present(alert, animated: true) }
    @objc private func showAttachments() {
        guard service.canSend(to: conversation) else { return }; closeMentionPanel(); attachmentsVisible.toggle(); emojiVisible = false; emojiPanel.setVisible(false); input.resignFirstResponder(); view.setNeedsLayout()
    }
    private func configureAttachments() {
        var items: [(String, String, () -> Void)] = [("相机", "uni_icon_camera", { [weak self] in self?.pickCamera() }), ("照片", "uni_icon_photo", { [weak self] in self?.pickMedia(videos: false) }), ("视频", "uni_attachment_video", { [weak self] in self?.pickMedia(videos: true) })]
        if conversation.type != 3 { items.append(("名片", "uni_icon_card", { [weak self] in self?.pickCard() })) }; items += [("文件", "uni_icon_file", { [weak self] in self?.pickFile() }), ("收藏", "uni_icon_favorite", { [weak self] in self?.pickFavorite() })]
        for (title, icon, action) in items { let button = NativeComposerActionButton(title: title, icon: icon); button.addAction(UIAction { [weak self] _ in self?.attachmentsVisible = false; self?.view.setNeedsLayout(); action() }, for: .touchUpInside); attachmentPanel.addSubview(button); attachmentButtons.append(button) }
    }
    /// 输入 `(空格|^)@关键词` 时打开内嵌面板，并按关键词过滤（对齐 Android / H5）。
    private func syncAtMentionFromInput() {
        let text = input.text ?? ""
        guard let regex = try? NSRegularExpression(pattern: #"(^|[\s])@([^\s@]*)$"#),
              let match = regex.firstMatch(in: text, range: NSRange(text.startIndex..., in: text)),
              match.numberOfRanges >= 3,
              let atRange = Range(match.range(at: 2), in: text) else {
            if mentionVisible { closeMentionPanel() }
            return
        }
        let keyword = String(text[atRange])
        // atStart 指向 `@` 本身，替换时连同关键词一起覆盖。
        atMentionStart = text.distance(from: text.startIndex, to: atRange.lowerBound) - 1
        mentionKeyword = keyword
        openMentionPanelIfNeeded()
        if let group = mentionGroup {
            mentionPanel.configure(group: group, keyword: keyword)
            mentionVisible = true; mentionPanel.setVisible(true)
            emojiVisible = false; emojiPanel.setVisible(false); attachmentsVisible = false
            view.setNeedsLayout()
        }
    }

    private func openMentionPanelIfNeeded() {
        guard mentionGroup == nil, navigationController?.topViewController === self else { return }
        Task { [weak self] in
            guard let self else { return }
            do {
                let id = try await self.service.businessPeerID(self.conversation)
                let group: NativeGroup = try await self.service.business.request("groups/detail", query: [URLQueryItem(name: "groupId", value: id)])
                guard self.navigationController?.topViewController === self else { return }
                self.mentionGroup = group
                if self.atMentionStart >= 0 {
                    self.mentionPanel.configure(group: group, keyword: self.mentionKeyword)
                    self.mentionVisible = true; self.mentionPanel.setVisible(true)
                    self.emojiVisible = false; self.emojiPanel.setVisible(false); self.attachmentsVisible = false
                    self.view.setNeedsLayout()
                }
            } catch {
                if self.navigationController?.topViewController === self { self.showNativeNotice(error.localizedDescription) }
            }
        }
    }

    private func applyMention(_ member: NativeGroupMember?, all: Bool) {
        let text = input.text ?? ""
        let start = max(0, min(atMentionStart, text.count))
        let prefix = String(text.prefix(start))
        let restStart = text.index(text.startIndex, offsetBy: start, limitedBy: text.endIndex) ?? text.endIndex
        let rest = String(text[restStart...]).replacingOccurrences(of: #"^@[^\s@]*"#, with: "", options: .regularExpression)
        if all {
            mentionAll = true
            input.text = prefix + "@所有人 " + rest
        } else if let member {
            if !mentionDraft.contains(where: { $0.id == member.id }) { mentionDraft.append(member) }
            input.text = prefix + "@\(member.name) " + rest
        }
        closeMentionPanel()
        inputChanged()
        input.becomeFirstResponder()
    }

    private func closeMentionPanel() {
        guard mentionVisible || atMentionStart >= 0 else { return }
        mentionVisible = false; atMentionStart = -1; mentionKeyword = ""
        mentionPanel.setVisible(false)
        view.setNeedsLayout()
    }
    @objc private func openPinned() { guard showingPin, let pin = service.pinnedMessage(in: conversation) else { return }; Task { do { try await service.focusMessage(pin.id, in: conversation); if let index = dataSource.indexPath(for: pin.id) { collection.scrollToItem(at: index, at: .centeredVertically, animated: true) } } catch { showNativeNotice(error.localizedDescription) } } }

    @objc private func cancelPinnedFromBanner() {
        guard showingPin, let pin = service.pinnedMessage(in: conversation) else { return }
        cancelPin(pin, hideBanner: true)
    }

    private func cancelPin(_ pin: NativeMessagePin, hideBanner: Bool) {
        guard actionTask == nil, pinRemovalTask == nil else { return }
        pinRemovalProgress.show(in: self, text: "取消置顶中…")
        if hideBanner {
            pendingPinRemoval = pin
            render()
        }
        // 离开页面只隐藏提示。SDK 会话写入后，共享取消消息仍需进入当前账号的 Outbox。
        pinRemovalTask = Task { [weak self, service, conversation] in
            let notice: String
            do {
                try await service.unpinMessage(pin, in: conversation)
                notice = "已取消置顶。"
            } catch {
                notice = "取消置顶失败：" + error.localizedDescription
            }
            guard let self else { return }
            self.pinRemovalTask = nil
            self.pinRemovalProgress.hide()
            self.pendingPinRemoval = nil
            guard service.isActive, self.viewIfLoaded?.window != nil,
                  self.navigationController?.topViewController === self else { return }
            self.render()
            self.showNativeNotice(notice)
        }
    }

    private func choosePin(_ message: ChatTextItem) {
        guard pinRemovalTask == nil else { return }
        if let pin = service.pinnedMessage(in: conversation), pin.id == message.id {
            cancelPin(pin, hideBanner: false)
            return
        }
        Task { do {
            var canShare = true
            if conversation.type == 3 { let id = try await service.businessPeerID(conversation); let group: NativeGroup = try await service.business.request("groups/detail", query: [URLQueryItem(name: "groupId", value: id)]); canShare = group.canManage }
            guard navigationController?.topViewController === self else { return }
            let sheet = UIAlertController(title: "置顶消息", message: nil, preferredStyle: .actionSheet)
            for (title, shared) in (canShare ? [(conversation.type == 3 ? "为全员置顶" : "为我和对方置顶", true), ("仅为我置顶", false)] : [("仅为我置顶", false)]) { sheet.addAction(UIAlertAction(title: title, style: .default) { [weak self] _ in guard let self = self else { return }; Task { do { try await self.service.pinMessage(message, in: self.conversation, shared: shared); self.showNativeNotice("已置顶。") } catch { self.showNativeNotice(error.localizedDescription) } } }) }
            sheet.addAction(UIAlertAction(title: "取消", style: .cancel)); sheet.popoverPresentationController?.sourceView = more; present(sheet, animated: true)
        } catch { showNativeNotice(error.localizedDescription) } }
    }
    private func pickCard() {
        navigationController?.pushViewController(NativeContactPickerController(service: service, title: "选择名片", selectionLimit: 1) { [weak self] contacts in
            guard let self = self, let contact = contacts.first else { return }; Task { do { try await self.service.sendCard(contact, to: self.conversation) } catch { self.showNativeNotice(error.localizedDescription) } }
        }, animated: true)
    }
    private func pickFavorite() {
        navigationController?.pushViewController(NativeFavoritesController(context: service.business, onSelected: { [weak self] item in
            guard let self = self else { return }; Task { do { try await self.service.sendFavorite(type: item.type, content: item.content, to: self.conversation) } catch { self.showNativeNotice(error.localizedDescription) } }
        }), animated: true)
    }
    private func sendSticker(_ sticker: NativeSticker) {
        Task { do {
            guard let url = service.business.media.absolute(service.business.media.original(sticker.url)), url.scheme == "https" else { throw APIError.invalidResponse }
            let temporary = try await NativeBoundedDownload(limit: 20 * 1024 * 1024).download(url); defer { try? FileManager.default.removeItem(at: temporary) }
            guard let image = CGImageSourceCreateWithURL(temporary as CFURL, nil), let imageType = CGImageSourceGetType(image) as String?, let type = UTType(imageType), type.conforms(to: .image) else { throw APIError.invalidResponse }
            let file = try service.createMediaFile(data: Data(contentsOf: temporary, options: .mappedIfSafe), extension: type.preferredFilenameExtension ?? "png")
            try await service.sendMedia(kind: 102, file: file, filename: "表情." + (type.preferredFilenameExtension ?? "png"), to: conversation)
        } catch { showNativeNotice(error.localizedDescription) } }
    }
    private func pickMedia(videos: Bool) { var config = PHPickerConfiguration(); config.filter = videos ? .videos : .images; config.selectionLimit = videos ? 1 : 9; let picker = PHPickerViewController(configuration: config); picker.delegate = self; present(picker, animated: true) }
    private func pickCamera() {
        guard UIImagePickerController.isSourceTypeAvailable(.camera) else { showNativeNotice("此设备没有可用相机。"); return }
        let open: () -> Void = { [weak self] in guard let self = self, self.navigationController?.topViewController === self else { return }; let camera = UIImagePickerController(); camera.sourceType = .camera; camera.mediaTypes = (UIImagePickerController.availableMediaTypes(for: .camera) ?? [UTType.image.identifier]).filter { [UTType.image.identifier, UTType.movie.identifier].contains($0) }; camera.videoMaximumDuration = 60; camera.videoQuality = .typeMedium; camera.delegate = self; self.present(camera, animated: true) }
        switch AVCaptureDevice.authorizationStatus(for: .video) {
        case .authorized: open()
        case .notDetermined: AVCaptureDevice.requestAccess(for: .video) { [weak self] allowed in Task { @MainActor in if allowed { open() } else { self?.showNativeNotice("请在系统设置中允许使用相机。") } } }
        default: showNativeNotice("请在系统设置中允许使用相机。")
        }
    }
    func imagePickerControllerDidCancel(_ picker: UIImagePickerController) { picker.dismiss(animated: true) }
    func imagePickerController(_ picker: UIImagePickerController, didFinishPickingMediaWithInfo info: [UIImagePickerController.InfoKey: Any]) {
        picker.dismiss(animated: true)
        guard navigationController?.topViewController === self else { return }
        if let video = info[.mediaURL] as? URL { Task { await sendAttachment(video, kind: 104) }; return }
        if let photo = info[.imageURL] as? URL { Task { await sendAttachment(photo, kind: 102) }; return }
        guard let image = info[.originalImage] as? UIImage else { return }
        Task { do { guard let data = await Task.detached(priority: .userInitiated, operation: { image.jpegData(compressionQuality: 0.88) }).value else { throw APIError.invalidResponse }; guard navigationController?.topViewController === self else { return }; let file = try service.createMediaFile(data: data, extension: "jpg"); await sendAttachment(file, kind: 102) } catch { if navigationController?.topViewController === self { showNativeNotice(error.localizedDescription) } } }
    }
    private func pickFile() { let picker = UIDocumentPickerViewController(forOpeningContentTypes: [.item], asCopy: true); picker.delegate = self; present(picker, animated: true) }
    func picker(_ picker: PHPickerViewController, didFinishPicking results: [PHPickerResult]) {
        picker.dismiss(animated: true)
        for result in results {
            let provider = result.itemProvider, isVideo = provider.hasItemConformingToTypeIdentifier(UTType.movie.identifier)
            let previewID = UUID(), kind = isVideo ? 104 : 102
            updateAttachmentPreview(id: previewID, kind: kind, filename: provider.suggestedName ?? (isVideo ? "视频.mov" : "图片.jpg")); render(scrollToBottom: true)
            provider.loadFileRepresentation(forTypeIdentifier: isVideo ? UTType.movie.identifier : UTType.image.identifier) { [weak self] url, error in
                guard let url = url else { Task { @MainActor in self?.attachmentPreviews[previewID] = nil; self?.render(); self?.showNativeNotice(error?.localizedDescription ?? "无法读取所选媒体。") }; return }
                // Picker临时URL仅在回调期间可用，先复制到本机临时目录再交账号媒体目录接管。
                let temporary = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString).appendingPathExtension(url.pathExtension)
                do { try FileManager.default.copyItem(at: url, to: temporary) } catch { Task { @MainActor in self?.attachmentPreviews[previewID] = nil; self?.render(); self?.showNativeNotice(error.localizedDescription) }; return }
                Task { @MainActor [weak self] in guard let self = self else { return }; defer { try? FileManager.default.removeItem(at: temporary) }; await self.sendAttachment(temporary, kind: kind, previewID: previewID) }
            }
        }
    }
    func documentPicker(_ controller: UIDocumentPickerViewController, didPickDocumentsAt urls: [URL]) { for url in urls { Task { await sendAttachment(url, kind: 105) } } }
    private func sendAttachment(_ source: URL, kind: Int, previewID: UUID? = nil) async {
        guard service.isActive, navigationController?.topViewController === self || previewID.flatMap({ attachmentPreviews[$0] }) != nil else { return }
        let accessed = source.startAccessingSecurityScopedResource(); defer { if accessed { source.stopAccessingSecurityScopedResource() } }
        let draftID = previewID ?? UUID(), filename = source.lastPathComponent
        if [102, 104].contains(kind) { updateAttachmentPreview(id: draftID, kind: kind, filename: filename); render(scrollToBottom: true) }
        do {
            let file = try await service.importMediaFileInBackground(source)
            let draft = PendingAttachment(id: draftID, file: file, kind: kind, filename: filename)
            pendingAttachments.append(draft)
            updateAttachmentPreview(id: draftID, kind: kind, filename: filename, file: file)
            render(scrollToBottom: true); await sendPendingAttachment(draft)
        } catch {
            attachmentPreviews[draftID] = nil; render()
            if service.isActive, navigationController?.topViewController === self { showNativeNotice(error.localizedDescription) }
        }
    }
    /// 只展示本机准备过程；这里的 draft ID 永远不会提交 SDK、收藏或转发接口。
    private func updateAttachmentPreview(id: UUID, kind: Int, filename: String, file: URL? = nil, snapshot: URL? = nil, duration: Int = 0, width: Int = 0, height: Int = 0, failed: Bool = false) {
        guard [102, 104].contains(kind) else { return }
        let timestamp = attachmentPreviews[id]?.timestamp ?? Int64(Date().timeIntervalSince1970 * 1000)
        let element: [String: Any] = kind == 104 ? ["videoPath": file?.path ?? "", "snapshotPath": snapshot?.path ?? "", "snapshotWidth": width, "snapshotHeight": height, "duration": duration] : ["sourcePath": file?.path ?? ""]
        let body: [String: Any] = ["contentType": kind, kind == 104 ? "videoElem" : "pictureElem": element]
        let serialized = (try? JSONSerialization.data(withJSONObject: body)).map { String(decoding: $0, as: UTF8.self) } ?? ""
        attachmentPreviews[id] = ChatTextItem(id: "local-preparation-" + id.uuidString, senderID: service.imUserID, text: kind == 104 ? "[视频]" : "[图片]", timestamp: timestamp, status: failed ? 3 : 1, contentType: kind, serialized: serialized, media: ChatMedia(kind: kind, localPath: file?.path ?? "", filename: filename, duration: duration))
    }
    @objc private func showPendingAttachments() {
        let menu = UIAlertController(title: "待发送附件", message: "未发送的附件可继续发送或移除。", preferredStyle: .actionSheet)
        for draft in pendingAttachments {
            if pendingMediaIDs.contains(draft.id) { continue }
            menu.addAction(UIAlertAction(title: "继续发送：" + draft.filename, style: .default) { [weak self] _ in Task { await self?.sendPendingAttachment(draft) } })
            menu.addAction(UIAlertAction(title: "移除：" + draft.filename, style: .destructive) { [weak self] _ in self?.pendingAttachments.removeAll { $0.id == draft.id }; self?.attachmentPreviews[draft.id] = nil; self?.render() })
        }; menu.addAction(UIAlertAction(title: "取消", style: .cancel)); menu.popoverPresentationController?.sourceView = pendingMediaButton; present(menu, animated: true)
    }
    private func sendPendingAttachment(_ draft: PendingAttachment) async {
        guard service.isActive, pendingAttachments.contains(where: { $0.id == draft.id }), pendingMediaIDs.insert(draft.id).inserted else { return }
        defer { pendingMediaIDs.remove(draft.id); view.setNeedsLayout() }
        do {
            let file = draft.file; var snapshot: URL?; var duration = 0
            updateAttachmentPreview(id: draft.id, kind: draft.kind, filename: draft.filename, file: file); render(scrollToBottom: true)
            if draft.kind == 104 {
                let asset = AVURLAsset(url: file); let time = try await asset.load(.duration); duration = try VideoMessageMetadata.preparedDuration(seconds: CMTimeGetSeconds(time))
                let poster = try await Task.detached(priority: .userInitiated) { () -> (data: Data, width: Int, height: Int) in
                    let generator = AVAssetImageGenerator(asset: AVURLAsset(url: file)); generator.appliesPreferredTrackTransform = true; generator.maximumSize = CGSize(width: 720, height: 720)
                    let bitmap = try generator.copyCGImage(at: .zero, actualTime: nil)
                    guard let data = UIImage(cgImage: bitmap).jpegData(compressionQuality: 0.8) else { throw APIError.invalidResponse }
                    return (data, bitmap.width, bitmap.height)
                }.value
                try Task.checkCancellation(); guard service.isActive else { throw APIError.cancelled }
                snapshot = try service.createMediaFile(data: poster.data, extension: "jpg")
                updateAttachmentPreview(id: draft.id, kind: draft.kind, filename: draft.filename, file: file, snapshot: snapshot, duration: duration, width: poster.width, height: poster.height); render(scrollToBottom: true)
            }
            try Task.checkCancellation(); guard service.isActive else { throw APIError.cancelled }
            try await service.sendMedia(kind: draft.kind, file: file, filename: draft.filename, duration: duration, snapshot: snapshot, to: conversation) { [weak self] in self?.pendingAttachments.removeAll { $0.id == draft.id }; self?.attachmentPreviews[draft.id] = nil; self?.view.setNeedsLayout(); self?.render(scrollToBottom: true) }; render(scrollToBottom: true)
        } catch {
            if pendingAttachments.contains(where: { $0.id == draft.id }) { updateAttachmentPreview(id: draft.id, kind: draft.kind, filename: draft.filename, file: draft.file, failed: true); render() }
            if service.isActive, navigationController?.topViewController === self { showNativeNotice(error.localizedDescription) }
        }
    }
    @objc private func toggleRecording() {
        guard audioTask == nil else { return }
        if let recorder = recorder, let url = recordingURL {
            let duration = max(1, Int(ceil(recorder.currentTime))); recorder.stop(); self.recorder = nil; recordingURL = nil; mic.tintColor = NativeChatColor.body
            audioSession.deactivate()
            voiceTimer?.cancel(); voiceTimer = nil; voiceDraft = (url, duration); voiceLabel.text = "语音草稿 \(duration) 秒"; view.setNeedsLayout(); return
        }
        guard service.canSend(to: conversation) else { return }
        let request = UUID(); recordPermissionID = request
        AVAudioSession.sharedInstance().requestRecordPermission { [weak self] granted in Task { @MainActor in
            guard let self = self, self.recordPermissionID == request, self.navigationController?.topViewController === self else { return }
            guard granted else { self.showNativeNotice("请在系统设置中允许使用麦克风。"); return }
            self.beginRecording()
        } }
    }
    private func beginRecording() {
        guard audioTask == nil, service.canSend(to: conversation), view.window != nil else { return }
        voicePlayer?.stop(); voicePlayer = nil
        audioTask = Task { [weak self] in
            guard let self = self else { return }; defer { self.audioTask = nil }
            do {
                try await self.audioSession.activate(.recording)
                try Task.checkCancellation()
                guard self.service.canSend(to: self.conversation), self.navigationController?.topViewController === self else { throw CancellationError() }
                let url = try self.service.createMediaFile(data: Data(), extension: "m4a")
                let recorder = try AVAudioRecorder(url: url, settings: [AVFormatIDKey: kAudioFormatMPEG4AAC, AVSampleRateKey: 16000, AVNumberOfChannelsKey: 1, AVEncoderAudioQualityKey: AVAudioQuality.medium.rawValue])
                guard recorder.record(forDuration: 60) else { throw APIError.invalidResponse }
                self.recorder = recorder; self.recordingURL = url; self.voiceDraft = nil; self.attachmentsVisible = false; self.voiceLabel.text = "录音中 0 秒"; self.view.setNeedsLayout()
                self.voiceTimer?.cancel(); self.voiceTimer = Task { [weak self] in for seconds in 1...60 { do { try await Task.sleep(nanoseconds: 1_000_000_000) } catch { return }; guard let self = self, self.recorder != nil else { return }; self.voiceLabel.text = "录音中 \(seconds) 秒"; if seconds == 60 { self.toggleRecording() } } }
            } catch {
                self.audioSession.deactivate()
                if !(error is CancellationError), !Task.isCancelled, self.navigationController?.topViewController === self { self.showNativeNotice(error.localizedDescription) }
            }
        }
    }
    private func stopVoiceAudio() {
        recordPermissionID = UUID(); audioTask?.cancel()
        recorder?.stop(); recorder = nil; recordingURL = nil; voiceTimer?.cancel(); voiceTimer = nil
        voicePlayer?.delegate = nil; voicePlayer?.stop(); voicePlayer = nil; audioSession.deactivate()
    }
    @objc private func cancelVoice() { stopVoiceAudio(); voiceDraft = nil; inputChanged(); view.setNeedsLayout() }
    @objc private func previewVoice() {
        guard let draft = voiceDraft, audioTask == nil else { return }
        voicePlayer?.stop(); voicePlayer = nil
        audioTask = Task { [weak self] in
            guard let self = self else { return }; defer { self.audioTask = nil }
            do {
                try await self.audioSession.activate(.playback)
                try Task.checkCancellation()
                guard self.voiceDraft?.url == draft.url, self.navigationController?.topViewController === self else { throw CancellationError() }
                let player = try AVAudioPlayer(contentsOf: draft.url); player.delegate = self
                guard player.play() else { throw APIError.invalidResponse }; self.voicePlayer = player
            } catch {
                self.audioSession.deactivate()
                if !(error is CancellationError), !Task.isCancelled, self.navigationController?.topViewController === self { self.showNativeNotice(error.localizedDescription) }
            }
        }
    }
    func audioPlayerDidFinishPlaying(_ player: AVAudioPlayer, successfully flag: Bool) {
        guard voicePlayer === player else { return }; voicePlayer = nil; audioSession.deactivate()
    }
    func audioPlayerDecodeErrorDidOccur(_ player: AVAudioPlayer, error: Error?) {
        guard voicePlayer === player else { return }; voicePlayer = nil; audioSession.deactivate()
        if navigationController?.topViewController === self { showNativeNotice("语音暂时无法播放，请重新打开后再试。") }
    }
    @objc private func voiceActionTapped() {
        if recorder != nil { toggleRecording(); return }
        guard let draft = voiceDraft, let submission = composerSubmission.begin() else { return }; voiceAction.isEnabled = false; voiceCancel.isEnabled = false; voicePlay.isEnabled = false
        stopVoiceAudio()
        Task { defer { composerSubmission.finish(submission); voiceAction.isEnabled = true; voiceCancel.isEnabled = true; voicePlay.isEnabled = true }; do { try await service.sendMedia(kind: 103, file: draft.url, filename: "语音.m4a", duration: draft.duration, to: conversation) { [weak self] in self?.voiceDraft = nil; self?.inputChanged(); self?.view.setNeedsLayout() } } catch { showNativeNotice(error.localizedDescription) } }
    }
    private func installMessageSelectBar() {
        messageSelectBar.isHidden = true
        messageSelectBar.backgroundColor = NativeChatColor.composer
        composer.addSubview(messageSelectBar)
        messageSelectLine.backgroundColor = UIColor { traits in UIColor(hex: traits.userInterfaceStyle == .dark ? 0x2e3240 : 0xe8e8e8) }
        messageSelectLine.isUserInteractionEnabled = false
        messageSelectBar.addSubview(messageSelectLine)
        let ghost = UIColor { traits in UIColor(hex: traits.userInterfaceStyle == .dark ? 0xe9ebf2 : 0x333333) }
        let danger = UIColor { traits in UIColor(hex: traits.userInterfaceStyle == .dark ? 0xff736d : 0xe54d4d) }
        configureSelectButton(selectCancelButton, title: "取消", fill: NativeChatColor.surface, titleColor: ghost, action: #selector(cancelMultiSelect))
        configureSelectButton(selectForwardButton, title: "转发(0)", fill: NativeUITheme.primary, titleColor: .white, action: #selector(forwardMultiSelection))
        configureSelectButton(selectRecallButton, title: "撤回(0)", fill: NativeChatColor.surface, titleColor: danger, action: #selector(recallMultiSelection))
        configureSelectButton(selectDeleteButton, title: "删除(0)", fill: NativeChatColor.surface, titleColor: danger, action: #selector(deleteMultiSelection))
    }

    private func configureSelectButton(_ button: UIButton, title: String, fill: UIColor, titleColor: UIColor, action: Selector) {
        button.setTitle(title, for: .normal)
        button.setTitleColor(titleColor, for: .normal)
        button.setTitleColor(titleColor, for: .disabled)
        button.setTitleColor(titleColor, for: .highlighted)
        button.backgroundColor = fill
        button.clipsToBounds = true
        button.titleLabel?.adjustsFontSizeToFitWidth = true
        button.titleLabel?.minimumScaleFactor = 0.7
        button.addTarget(self, action: action, for: .touchUpInside)
        messageSelectBar.addSubview(button)
    }

    private func updateMessageSelectBar() {
        let count = selectedIDs.count
        selectForwardButton.setTitle("转发(\(count))", for: .normal)
        selectRecallButton.setTitle("撤回(\(count))", for: .normal)
        selectDeleteButton.setTitle("删除(\(count))", for: .normal)
        let enabled = count > 0
        for button in [selectForwardButton, selectRecallButton, selectDeleteButton] {
            button.isEnabled = enabled
            button.alpha = enabled ? 1 : 0.4
        }
    }

    private func layoutMessageSelectBar(width: CGFloat, r: (CGFloat) -> CGFloat) {
        let active = multiSelecting && !composer.isHidden
        messageSelectBar.isHidden = !active
        guard active else { return }
        [mic, inputBox, plus, send, quoteBar, voicePanel, attachmentPanel, pendingMediaButton].forEach { $0.isHidden = true }
        emojiPanel.isHidden = true
        mentionPanel.isHidden = true
        composer.bringSubviewToFront(messageSelectBar)
        messageSelectBar.frame = CGRect(x: 0, y: 0, width: width, height: r(112))
        let hairline = 1 / max(view.traitCollection.displayScale, 1)
        messageSelectLine.frame = CGRect(x: 0, y: 0, width: width, height: hairline)
        selectRecallButton.isHidden = false
        let buttons = [selectCancelButton, selectForwardButton, selectRecallButton, selectDeleteButton].filter { !$0.isHidden }
        let padX = r(24), gap = r(16), top = r(16), height = r(72)
        let buttonWidth = max(0, (width - padX * 2 - gap * CGFloat(max(0, buttons.count - 1))) / CGFloat(max(buttons.count, 1)))
        for (index, button) in buttons.enumerated() {
            button.frame = CGRect(x: padX + CGFloat(index) * (buttonWidth + gap), y: top, width: buttonWidth, height: height)
            button.layer.cornerRadius = r(16)
            button.titleLabel?.font = .systemFont(ofSize: r(28), weight: .semibold)
        }
    }

    private func beginMultiSelect(_ message: ChatTextItem) {
        multiSelecting = true
        selectedIDs = [message.id]
        emojiVisible = false
        attachmentsVisible = false
        emojiPanel.setVisible(false)
        input.resignFirstResponder()
        render()
    }

    @objc private func cancelMultiSelect() {
        guard multiSelecting else { return }
        multiSelecting = false
        selectedIDs = []
        render()
    }

    @objc private func forwardMultiSelection() {
        let messages = selectedVisibleMessages()
        guard !messages.isEmpty else { return }
        let picker = NativeForwardPickerController(service: service, messages: messages, sourceConversation: conversation) { [weak self] in
            self?.multiSelecting = false
            self?.selectedIDs.removeAll()
        }
        navigationController?.pushViewController(picker, animated: true)
    }

    @objc private func recallMultiSelection() {
        let messages = selectedVisibleMessages()
        guard !messages.isEmpty else { return }
        recallMessages(messages)
    }

    @objc private func deleteMultiSelection() {
        let messages = selectedVisibleMessages()
        guard !messages.isEmpty else { return }
        deleteSelected(messages)
    }

    private func selectedVisibleMessages() -> [ChatTextItem] {
        service.visibleMessages(conversation.id).filter { selectedIDs.contains($0.id) }
    }

    private static func canMultiSelect(_ item: ChatTextItem, isAttachmentPreview: Bool) -> Bool {
        !isAttachmentPreview && MessageMenuCapabilities(contentType: item.contentType, status: item.status).multiSelect
    }

    func collectionView(_ collectionView: UICollectionView, didSelectItemAt indexPath: IndexPath) {
        guard let id = dataSource.itemIdentifier(for: indexPath), let item = displayed[id],
              item.status != 4, !historyPreviewIDs.contains(id) else { return }
        if multiSelecting {
            guard Self.canMultiSelect(item, isAttachmentPreview: attachmentPreviews.values.contains(where: { $0.id == id })) else { return }
            if selectedIDs.contains(id) { selectedIDs.remove(id) } else { selectedIDs.insert(id) }; render(); return
        }
        if attachmentPreviews.values.contains(where: { $0.id == id }), service.ownedMediaURL(for: item) == nil { showNativeNotice("媒体正在准备，请稍候。"); return }
        if let card = BusinessMessageCard(serialized: item.serialized) {
            if card.kind != .invitation || item.senderID != service.imUserID { openBusinessCard(card) }
            return
        }
        if item.contentType == 107 { navigationController?.pushViewController(NativeMergedMessagesController(service: service, source: item), animated: true); return }
        if item.contentType == 108, let data = item.serialized.data(using: .utf8), let root = (try? JSONSerialization.jsonObject(with: data)) as? [String: Any], let card = root["cardElem"] as? [String: Any] ?? root["CardElem"] as? [String: Any], let user = (card["userID"] ?? card["UserID"]) as? String {
            navigationController?.pushViewController(NativeContactController(service: service, userID: GroupVisibility.businessUserID(user), isFriend: false), animated: true); return
        }
        guard let media = item.media else { return }
        if media.kind == 102 {
            let page = NativeImagePreviewController(message: item, policy: service.business.media,
                                                    gallery: service.visibleMessages(conversation.id),
                                                    ownedLocal: service.ownedImageURL(for: item))
            navigationController?.pushViewController(page, animated: true)
            return
        }
        guard let page = NativeAttachmentPreview.make(media: media, policy: service.business.media,
                                                      ownedLocal: service.ownedMediaURL(for: item),
                                                      scope: conversation.type == 3 ? .group : .direct) else {
            showNativeNotice("媒体地址尚未就绪，请核对发送状态后重试。")
            return
        }
        navigationController?.pushViewController(page, animated: true)
    }
    private func favorite(_ item: ChatTextItem) {
        let alert = UIAlertController(title: "加入收藏", message: "确定加入收藏吗？", preferredStyle: .alert)
        alert.addAction(UIAlertAction(title: "取消", style: .cancel))
        alert.addAction(UIAlertAction(title: "收藏", style: .default) { [weak self] _ in
            guard let self = self else { return }
            self.runAction {
                let type = [102: "image", 103: "voice", 104: "video", 105: "file"][item.contentType] ?? "text"
                let content = try FavoriteContent.snapshot(type: type, media: item.media, text: item.text)
                try await self.service.business.change("favorites", body: ["messageId": .string(item.id), "type": .string(type), "content": .string(content), "senderId": .string(GroupVisibility.businessUserID(item.senderID)), "conversationId": .string(self.conversation.id)])
                self.showNativeNotice("已收藏。")
            }
        })
        present(alert, animated: true)
    }
    @objc private func openDetails() {
        guard !multiSelecting, detailsTask == nil, actionTask == nil else { return }
        if service.networkUnavailable {
            openLocalDetails()
            return
        }
        detailsProgress.show(in: self, text: "正在读取聊天详情…")
        detailsTask = Task { [weak self] in
            guard let self = self else { return }
            defer { self.detailsTask = nil; self.detailsProgress.hide() }
            do {
                let id = try await self.service.businessPeerID(self.conversation)
                try Task.checkCancellation()
                guard self.service.isActive, self.navigationController?.topViewController === self else { return }
                let page: UIViewController
                if self.conversation.type == 3 {
                    page = NativeGroupController(service: self.service, groupID: id,
                                                 opensDissolved: self.service.isRoomDismissed(self.conversation),
                                                 conversation: self.conversation)
                } else {
                    page = NativeContactController(service: self.service, userID: id, isFriend: true, conversation: self.conversation)
                }
                self.navigationController?.pushViewController(page, animated: true)
            } catch let error as APIError where error == .transport || error == .timedOut {
                if !Task.isCancelled { self.openLocalDetails() }
            } catch {
                if !Task.isCancelled { self.showNativeNotice(error.localizedDescription) }
            }
        }
    }
    private func openLocalDetails() {
        guard service.isActive, navigationController?.topViewController === self else { return }
        let page = NativeBusinessListController(title: "聊天资料", context: service.business)
        page.setRows([[NativeBusinessRow(title: "搜索聊天记录", action: { [weak page, service, conversation] in
            page?.push(NativeSearchController(service: service, conversation: conversation))
        })]])
        navigationController?.pushViewController(page, animated: true)
    }
    private func confirmClear() { let alert = UIAlertController(title: "清除聊天记录", message: "聊天记录将从你的所有设备中删除，不影响其他人。", preferredStyle: .alert); alert.addAction(UIAlertAction(title: "取消", style: .cancel)); alert.addAction(UIAlertAction(title: "清除", style: .destructive) { [weak self] _ in guard let self = self else { return }; Task { do { try await self.service.clearHistory(self.conversation); self.cursor = ""; self.isEnd = true; self.render() } catch { self.showNativeNotice(error.localizedDescription) } } }); present(alert, animated: true) }
}
