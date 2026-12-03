import UIKit
import AVKit
import IMCore

@MainActor
final class NativeSearchController: NativeBusinessListController, UISearchResultsUpdating {
    private let service: NativeIMService
    private let conversation: NativeConversation?
    private let announcement: NativeOfficialAnnouncementPage?
    private var startsEditing: Bool
    private let search = UISearchController(searchResultsController: nil); private var types: [Int] = []; private var page = 1
    private var localPosition = 0
    private var hits: [NativeSearchHit] = []; private var task: Task<Void, Never>?; private var operation = UUID()
    init(service: NativeIMService, conversation: NativeConversation? = nil, initialTypes: [Int] = [],
         startsEditing: Bool = false, announcement: NativeOfficialAnnouncementPage? = nil) {
        self.service = service
        self.conversation = conversation
        self.types = initialTypes
        self.startsEditing = startsEditing
        self.announcement = announcement
        super.init(title: conversation == nil ? "搜索聊天" : "查找聊天记录", context: service.business)
    }
    required init?(coder: NSCoder) { fatalError("不使用 Storyboard") }
    override func viewDidLoad() {
        super.viewDidLoad()
        search.searchResultsUpdater = self
        search.obscuresBackgroundDuringPresentation = false
        search.searchBar.placeholder = conversation == nil ? "搜索会话或聊天记录" : "搜索聊天记录"
        placeSearchBelowTitle(search)
        let filter = UISegmentedControl(items: ["全部", "图片", "视频", "文件", "语音"])
        filter.selectedSegmentIndex = [[], [102], [104], [105], [103]].firstIndex(of: types) ?? UISegmentedControl.noSegment
        filter.addTarget(self, action: #selector(filterChanged(_:)), for: .valueChanged)
        let header = UIView(frame: CGRect(x: 0, y: 0, width: tableView.bounds.width, height: 52))
        filter.translatesAutoresizingMaskIntoConstraints = false
        header.addSubview(filter)
        NSLayoutConstraint.activate([
            filter.leadingAnchor.constraint(equalTo: header.leadingAnchor, constant: 16),
            filter.trailingAnchor.constraint(equalTo: header.trailingAnchor, constant: -16),
            filter.topAnchor.constraint(equalTo: header.topAnchor, constant: 8),
            filter.heightAnchor.constraint(equalToConstant: 36)
        ])
        tableView.tableHeaderView = header
    }
    override func viewDidAppear(_ animated: Bool) {
        super.viewDidAppear(animated)
        guard startsEditing else { return }
        startsEditing = false
        search.isActive = true
        search.searchBar.searchTextField.becomeFirstResponder()
    }
    override func reloadContent() { load(reset: true) }
    func updateSearchResults(for searchController: UISearchController) { load(reset: true, debounce: true) }
    @objc private func filterChanged(_ sender: UISegmentedControl) { types = sender.selectedSegmentIndex == 0 ? [] : [[102], [104], [105], [103]][sender.selectedSegmentIndex - 1]; reloadContent() }
    private func matchingConversations(_ query: String) -> [NativeBusinessRow] {
        guard conversation == nil, types.isEmpty, !query.isEmpty else { return [] }
        var rows = service.conversationsWithForwardPreviews.filter {
            service.conversationMatchesListSearch($0, keyword: query)
        }.map { item in
            let title = service.conversationTitle(item)
            return NativeBusinessRow(title: title.isEmpty ? "聊天" : title,
                                     detail: service.conversationPreview(item), avatar: item.avatar,
                                     avatarStyle: item.type == 3 ? .group : .person, action: { [weak self] in
                guard let self else { return }
                guard item.canOpen else { self.showNativeNotice("此类型会话尚未接入。"); return }
                self.push(NativeConversationViewController(service: self.service, conversation: item))
            })
        }
        let channelTitle = NativeOfficialAnnouncementsViewController.channelTitle
        if let announcement, channelTitle.localizedCaseInsensitiveContains(query) ||
            announcement.items.first?.title.localizedCaseInsensitiveContains(query) == true {
            rows.append(NativeBusinessRow(title: channelTitle, detail: announcement.items.first?.title ?? "", icon: "uni_logo", action: { [weak self] in
                guard let self else { return }
                self.push(NativeOfficialAnnouncementsViewController(business: self.context))
            }))
        }
        return rows
    }
    private func showResults(conversations: [NativeBusinessRow], messages: [NativeBusinessRow]) {
        if conversations.isEmpty { setRows([messages], titles: conversation == nil ? ["聊天记录"] : []) }
        else { setRows([conversations, messages], titles: ["会话", "聊天记录"]) }
    }
    private func load(reset: Bool, debounce: Bool = false) {
        task?.cancel(); let id = UUID(); operation = id
        let query = (search.searchBar.text ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
        guard !query.isEmpty || !types.isEmpty else { hits = []; setRows([]); refreshControl?.endRefreshing(); return }
        let conversations = matchingConversations(query)
        if reset {
            localPosition = Int(Date().timeIntervalSince1970) + 1
            hits = []
            showResults(conversations: conversations, messages: [NativeBusinessRow(title: "正在搜索本机聊天记录…")])
        }
        let requestedPage = reset ? 1 : page
        let position = localPosition
        task = Task { [weak self, service, conversation, types] in do {
            if debounce { try await Task.sleep(nanoseconds: 300_000_000) }
            let result = try await service.searchPage(query, conversation: conversation, types: types,
                                                      page: requestedPage, localPosition: position)
            guard let self, self.operation == id, !Task.isCancelled else { return }
            var seen = Set(hits.map { [$0.conversationID, $0.message.id] })
            hits += result.items.filter { seen.insert([$0.conversationID, $0.message.id]).inserted }
            if conversation == nil, !query.isEmpty {
                let exactIDs = Set(hits.lazy.filter {
                    $0.message.text.trimmingCharacters(in: .whitespacesAndNewlines).localizedCaseInsensitiveCompare(query) == .orderedSame
                }.map { $0.message.id })
                hits.sort {
                    let leftExact = exactIDs.contains($0.message.id)
                    let rightExact = exactIDs.contains($1.message.id)
                    return leftExact == rightExact ? $0.message.timestamp > $1.message.timestamp : leftExact
                }
            } else {
                hits.sort { $0.message.timestamp > $1.message.timestamp }
            }
            page = result.nextPage ?? requestedPage
            let scoped = conversation != nil
            var rows = hits.map { hit in
                let when = NativeMessageTimestamp.date(hit.message.timestamp).map(NativeMessageTimestamp.formatted) ?? ""
                let presented = ChatSearchHit.row(sender: hit.message.senderName, text: hit.message.text, time: when)
                let detail = scoped || hit.title.isEmpty ? presented.detail : [hit.title, presented.detail].filter { !$0.isEmpty }.joined(separator: " · ")
                return NativeBusinessRow(title: presented.title, detail: detail, avatar: hit.message.avatar, action: { [weak self] in self?.open(hit) })
            }
            if result.hasMore {
                rows.append(NativeBusinessRow(title: "继续搜索更早记录", action: { [weak self] in self?.load(reset: false) }))
            } else if rows.isEmpty {
                rows = [NativeBusinessRow(title: "本机没有匹配的聊天记录")]
            }
            showResults(conversations: conversations, messages: rows)
        } catch {
            guard let self, self.operation == id, !Task.isCancelled else { return }
            if reset { showResults(conversations: conversations, messages: [NativeBusinessRow(title: error.localizedDescription, action: { [weak self] in self?.reloadContent() })]) }
            else { showNativeNotice(error.localizedDescription) }
        }
        if let self, self.operation == id { self.refreshControl?.endRefreshing() }
        }

    }
    private func open(_ hit: NativeSearchHit) {
        if let media = hit.message.media {
            if media.kind == 102 { push(NativeImagePreviewController(message: hit.message, policy: context.media, gallery: hits.map(\.message))); return }
            if let page = NativeAttachmentPreview.make(media: media, policy: context.media) { push(page); return }
        }
        perform { [self] in let conversation = try await service.conversationForSearch(hit); push(NativeConversationViewController(service: service, conversation: conversation, focusID: hit.message.id, focusUsesLocalBoundary: true)) }
    }
    override func viewDidDisappear(_ animated: Bool) { super.viewDidDisappear(animated); if navigationController?.viewControllers.contains(where: { $0 === self }) != true { task?.cancel(); operation = UUID() } }
}

@MainActor
final class NativeGroupMediaController: UIViewController, UICollectionViewDataSource, UICollectionViewDelegateFlowLayout {
    private let service: NativeIMService; private let conversation: NativeConversation
    private let tabs = UIStackView(); private var buttons: [UIButton] = []; private let collection: UICollectionView; private let footer = UIButton(type: .system); private let status = UILabel()
    private var selected = 0; private var page = 1; private var items: [NativeSearchHit] = []; private var hasMore = true; private var task: Task<Void, Never>?; private var operation = UUID()
    init(service: NativeIMService, conversation: NativeConversation) { self.service = service; self.conversation = conversation; let layout = UICollectionViewFlowLayout(); layout.minimumLineSpacing = 2; layout.minimumInteritemSpacing = 2; layout.sectionInset = UIEdgeInsets(top: 0, left: 4, bottom: 8, right: 4); collection = UICollectionView(frame: .zero, collectionViewLayout: layout); super.init(nibName: nil, bundle: nil); title = "图片与视频" }
    required init?(coder: NSCoder) { fatalError("不使用 Storyboard") }
    override func viewDidLoad() {
        super.viewDidLoad(); view.backgroundColor = NativeUITheme.surface; [tabs, collection, footer, status].forEach { view.addSubview($0) }; tabs.axis = .horizontal; tabs.distribution = .fillEqually; tabs.spacing = 4
        for (index, title) in ["全部", "图片", "视频", "档案"].enumerated() { let button = UIButton(type: .system); button.setTitle(title, for: .normal); button.tag = index; button.addTarget(self, action: #selector(change(_:)), for: .touchUpInside); tabs.addArrangedSubview(button); buttons.append(button) }
        collection.backgroundColor = NativeUITheme.surface; collection.dataSource = self; collection.delegate = self; collection.register(NativeGroupMediaCell.self, forCellWithReuseIdentifier: "group-media"); collection.refreshControl = UIRefreshControl(); collection.refreshControl?.addTarget(self, action: #selector(refresh), for: .valueChanged)
        footer.setTitle("加载更多", for: .normal); footer.addTarget(self, action: #selector(more), for: .touchUpInside); status.font = .systemFont(ofSize: 14); status.textAlignment = .center; status.textColor = NativeUITheme.secondary; refresh()
    }
    override func viewWillAppear(_ animated: Bool) { super.viewWillAppear(animated); navigationController?.setNavigationBarHidden(false, animated: animated) }
    override func viewDidLayoutSubviews() { super.viewDidLayoutSubviews(); let r = view.bounds.width / 750, top = view.safeAreaInsets.top; tabs.frame = CGRect(x: 16 * r, y: top + 8 * r, width: view.bounds.width - 32 * r, height: 64 * r); for button in buttons { button.titleLabel?.font = .systemFont(ofSize: 28 * r, weight: button.tag == selected ? .semibold : .regular); button.setTitleColor(button.tag == selected ? NativeUITheme.accent : NativeUITheme.secondary, for: .normal); button.backgroundColor = button.tag == selected ? NativeUITheme.field : .clear; button.layer.cornerRadius = 8 * r }; footer.frame = CGRect(x: 16, y: view.bounds.height - view.safeAreaInsets.bottom - 44, width: view.bounds.width - 32, height: 44); collection.frame = CGRect(x: 0, y: tabs.frame.maxY + 16 * r, width: view.bounds.width, height: max(0, footer.frame.minY - tabs.frame.maxY - 16 * r)); status.frame = collection.frame; status.isHidden = !items.isEmpty; collection.collectionViewLayout.invalidateLayout() }
    @objc private func change(_ sender: UIButton) { guard selected != sender.tag else { return }; selected = sender.tag; refresh() }
    @objc private func refresh() { task?.cancel(); page = 1; items = []; hasMore = true; collection.reloadData(); load() }
    @objc private func more() { guard task == nil, hasMore else { return }; load() }
    private func load() {
        let id = UUID(); operation = id; let types = selected == 0 ? [102, 104, 105] : [[102], [104], [105]][selected - 1]; footer.isEnabled = false; status.text = "加载中..."
        task = Task { defer { if operation == id { task = nil; footer.isEnabled = hasMore; footer.setTitle(hasMore ? "加载更多" : "已加载全部", for: .normal); collection.refreshControl?.endRefreshing(); view.setNeedsLayout() } }; do { let result = try await service.searchPage("", conversation: conversation, types: types, page: page); try Task.checkCancellation(); guard operation == id else { return }; var seen = Set(items.map { $0.message.id }); items += result.items.filter { seen.insert($0.message.id).inserted }; page += 1; hasMore = result.hasMore; collection.reloadData(); status.text = "暂无图片和视频" } catch { if !Task.isCancelled, operation == id { status.text = "加载失败，请下拉重试"; showNativeNotice(error.localizedDescription) } } }
    }
    func collectionView(_ collectionView: UICollectionView, numberOfItemsInSection section: Int) -> Int { items.count }
    func collectionView(_ collectionView: UICollectionView, layout collectionViewLayout: UICollectionViewLayout, sizeForItemAt indexPath: IndexPath) -> CGSize { if selected == 3 { return CGSize(width: collection.bounds.width - 8, height: NativeUITheme.rpx(96, width: view.bounds.width)) }; let edge = floor((collection.bounds.width - 12) / 3); return CGSize(width: edge, height: edge) }
    func collectionView(_ collectionView: UICollectionView, cellForItemAt indexPath: IndexPath) -> UICollectionViewCell { let cell = collection.dequeueReusableCell(withReuseIdentifier: "group-media", for: indexPath) as! NativeGroupMediaCell; cell.configure(items[indexPath.item].message, policy: service.business.media); return cell }
    func collectionView(_ collectionView: UICollectionView, didSelectItemAt indexPath: IndexPath) {
        let item = items[indexPath.item].message
        guard let media = item.media else { return }
        let policy = service.business.media
        let page: UIViewController
        if media.kind == 102 {
            page = NativeImagePreviewController(message: item, policy: policy, gallery: items.map(\.message))
        } else if let preview = NativeAttachmentPreview.make(media: media, policy: policy, scope: .group) {
            page = preview
        } else {
            showNativeNotice("媒体地址尚未就绪。")
            return
        }
        navigationController?.pushViewController(page, animated: true)
    }
    override func viewDidDisappear(_ animated: Bool) { super.viewDidDisappear(animated); if isMovingFromParent || navigationController?.viewControllers.contains(where: { $0 === self }) != true { task?.cancel(); operation = UUID() } }
}

@MainActor
private final class NativeGroupMediaCell: UICollectionViewCell {
    private let image = NativeRemoteImageView(); private let text = UILabel(); private let play = UILabel()
    override init(frame: CGRect) { super.init(frame: frame); [image, text, play].forEach { contentView.addSubview($0) }; image.contentMode = .scaleAspectFill; image.clipsToBounds = true; text.numberOfLines = 2; text.font = .systemFont(ofSize: 14); play.text = "▶"; play.textColor = .white; play.textAlignment = .center; play.backgroundColor = UIColor.black.withAlphaComponent(0.4); play.layer.cornerRadius = 14; play.clipsToBounds = true; contentView.backgroundColor = NativeUITheme.field }
    required init?(coder: NSCoder) { fatalError("不使用 Storyboard") }
    func configure(_ item: ChatTextItem, policy: MediaURLPolicy) {
        guard let media = item.media else { image.cancel(); return }
        image.isHidden = media.kind == 105
        text.isHidden = media.kind != 105
        play.isHidden = media.kind != 104
        text.text = media.filename.isEmpty ? "文件" : media.filename
        switch media.kind {
        case 105:
            image.cancel()
        case 102:
            let candidates = ImageMessageMetadata(serialized: item.serialized).remoteCandidates(media: media, preferThumbnail: true)
            image.load(candidates.first ?? "", policy: policy, variant: .list, placeholder: "", fallbacks: Array(candidates.dropFirst()))
        default:
            image.load(media.thumbnail, policy: policy, variant: .list)
        }
    }
    override func layoutSubviews() { super.layoutSubviews(); image.frame = contentView.bounds; text.frame = contentView.bounds.insetBy(dx: 12, dy: 8); play.frame = CGRect(x: (bounds.width - 28) / 2, y: (bounds.height - 28) / 2, width: 28, height: 28) }
    override func prepareForReuse() { super.prepareForReuse(); image.cancel() }
}
