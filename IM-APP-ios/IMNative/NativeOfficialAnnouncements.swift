import IMCore
import UIKit

struct NativeOfficialAnnouncement: Decodable, Equatable {
    let id: Int64
    let title: String
    let body: String
    let publishedAt: String

    var date: Date? {
        let formatter = ISO8601DateFormatter()
        formatter.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
        if let date = formatter.date(from: publishedAt) { return date }
        formatter.formatOptions = [.withInternetDateTime]
        return formatter.date(from: publishedAt)
    }
}

struct NativeOfficialAnnouncementPage: Decodable, Equatable {
    let items: [NativeOfficialAnnouncement]
    let nextBeforeId: Int64
    let unread: Int
    private let pinned: Bool?

    var isPinned: Bool { pinned ?? false }

    @MainActor static func fetch(_ business: NativeBusinessContext, before: Int64 = 0, limit: Int = 20) async throws -> Self {
        try await business.request("official-announcements", query: [
            URLQueryItem(name: "beforeId", value: String(before)), URLQueryItem(name: "limit", value: String(limit))
        ])
    }
}

@MainActor
final class NativeOfficialAnnouncementsViewController: UITableViewController {
    static let channelTitle = "易可聊官方公告"
    private let business: NativeBusinessContext
    private let loadButton = UIButton(type: .system)
    private var items: [NativeOfficialAnnouncement] = []
    private var loadTask: Task<Void, Never>?

    init(business: NativeBusinessContext) {
        self.business = business
        super.init(style: .plain)
    }
    required init?(coder: NSCoder) { fatalError("不使用 Storyboard") }

    override func viewDidLoad() {
        super.viewDidLoad()
        title = Self.channelTitle
        tableView.backgroundColor = NativeChatColor.surface
        tableView.separatorStyle = .none
        tableView.allowsSelection = false
        tableView.rowHeight = UITableView.automaticDimension
        tableView.estimatedRowHeight = 144
        let refresh = UIRefreshControl()
        refresh.addAction(UIAction { [weak self] _ in self?.load(before: 0) }, for: .valueChanged)
        refreshControl = refresh
        loadButton.frame = CGRect(x: 0, y: 0, width: tableView.bounds.width, height: 48)
        loadButton.tintColor = NativeChatColor.accent
        load(before: 0)
    }

    override func viewWillAppear(_ animated: Bool) {
        super.viewWillAppear(animated)
        navigationController?.setNavigationBarHidden(false, animated: animated)
    }

    override func viewDidDisappear(_ animated: Bool) {
        super.viewDidDisappear(animated)
        loadTask?.cancel()
    }

    private func load(before: Int64) {
        guard loadTask == nil else { return }
        setFooter("加载中…", retry: nil)
        loadTask = Task { [weak self, business] in
            defer { self?.loadTask = nil; self?.refreshControl?.endRefreshing() }
            do {
                let page = try await NativeOfficialAnnouncementPage.fetch(business, before: before)
                guard let self, !Task.isCancelled else { return }
                self.items = before == 0 ? page.items : self.items + page.items
                self.tableView.reloadData()
                if page.nextBeforeId > 0 { self.setFooter("查看更早的公告", retry: page.nextBeforeId) }
                else if self.items.isEmpty { self.setFooter("暂无公告", retry: nil) }
                else { self.tableView.tableFooterView = nil }
                if before == 0, page.unread > 0, let first = page.items.first {
                    do {
                        try await business.change("official-announcements/read", body: ["throughId": .number(Double(first.id))])
                    } catch {
                        if !Task.isCancelled { self.setFooter("更新已读状态失败，点击重试", retry: 0) }
                    }
                }
            } catch {
                if !Task.isCancelled { self?.setFooter("公告加载失败，点击重试", retry: before) }
            }
        }
    }

    private var footerAction: UIAction?
    private func setFooter(_ title: String, retry: Int64?) {
        if let footerAction { loadButton.removeAction(footerAction, for: .touchUpInside) }
        footerAction = retry.map { before in UIAction { [weak self] _ in self?.load(before: before) } }
        if let footerAction { loadButton.addAction(footerAction, for: .touchUpInside) }
        loadButton.setTitle(title, for: .normal)
        loadButton.setTitleColor(retry == nil ? NativeChatColor.secondary : NativeChatColor.accent, for: .normal)
        loadButton.isEnabled = retry != nil
        tableView.tableFooterView = loadButton
    }

    override func tableView(_ tableView: UITableView, numberOfRowsInSection section: Int) -> Int { items.count }

    override func tableView(_ tableView: UITableView, cellForRowAt indexPath: IndexPath) -> UITableViewCell {
        let item = items[indexPath.row]
        let cell = tableView.dequeueReusableCell(withIdentifier: "official-announcement")
            ?? UITableViewCell(style: .default, reuseIdentifier: "official-announcement")
        var background = UIBackgroundConfiguration.listGroupedCell()
        background.backgroundColor = NativeChatColor.field
        background.backgroundInsets = .init(top: 5, leading: 12, bottom: 5, trailing: 12)
        background.cornerRadius = 12
        cell.backgroundConfiguration = background
        var content = UIListContentConfiguration.subtitleCell()
        let date = item.date?.formatted(date: .abbreviated, time: .shortened) ?? ""
        content.text = date.isEmpty ? item.title : "\(item.title)\n\(date)"
        content.secondaryText = item.body
        content.textProperties.numberOfLines = 0
        content.textProperties.color = NativeChatColor.body
        content.secondaryTextProperties.numberOfLines = 0
        content.secondaryTextProperties.font = .preferredFont(forTextStyle: .body)
        content.secondaryTextProperties.color = NativeChatColor.body
        content.textToSecondaryTextVerticalPadding = 10
        content.directionalLayoutMargins = .init(top: 16, leading: 20, bottom: 16, trailing: 20)
        cell.contentConfiguration = content
        return cell
    }
}
