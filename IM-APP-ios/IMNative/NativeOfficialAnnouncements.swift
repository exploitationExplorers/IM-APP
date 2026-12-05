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
        tableView.backgroundColor = NativeChatColor.page
        tableView.separatorStyle = .none
        tableView.allowsSelection = false
        tableView.rowHeight = UITableView.automaticDimension
        tableView.estimatedRowHeight = 144
        tableView.register(OfficialAnnouncementCell.self, forCellReuseIdentifier: OfficialAnnouncementCell.reuseID)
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
        let cell = tableView.dequeueReusableCell(withIdentifier: OfficialAnnouncementCell.reuseID, for: indexPath) as! OfficialAnnouncementCell
        cell.configure(title: item.title, body: item.body, time: item.date.map(OfficialAnnouncementTime.label) ?? "")
        return cell
    }
}

/// 对齐燕聊收到的公告气泡：时间单独居中，左侧头像，白底卡片里标题和正文分开。
private enum OfficialAnnouncementTime {
    private static let sameYear: DateFormatter = {
        let formatter = DateFormatter()
        formatter.locale = Locale(identifier: "zh_CN")
        formatter.dateFormat = "M月d日 HH:mm"
        return formatter
    }()
    private static let otherYear: DateFormatter = {
        let formatter = DateFormatter()
        formatter.locale = Locale(identifier: "zh_CN")
        formatter.dateFormat = "yyyy年M月d日 HH:mm"
        return formatter
    }()

    static func label(_ date: Date) -> String {
        let year = Calendar.current.component(.year, from: date)
        let now = Calendar.current.component(.year, from: Date())
        return (year == now ? sameYear : otherYear).string(from: date)
    }
}

private final class OfficialAnnouncementCell: UITableViewCell {
    static let reuseID = "official-announcement-card"
    private let timePill = UILabel()
    private let avatar = UIImageView()
    private let card = UIView()
    private let stack = UIStackView()
    private let titleLabel = UILabel()
    private let bodyLabel = UILabel()

    override init(style: UITableViewCell.CellStyle, reuseIdentifier: String?) {
        super.init(style: style, reuseIdentifier: reuseIdentifier)
        backgroundColor = .clear
        contentView.backgroundColor = .clear
        selectionStyle = .none
        timePill.textAlignment = .center
        timePill.textColor = NativeChatColor.secondary
        timePill.backgroundColor = NativeChatColor.date
        timePill.clipsToBounds = true
        avatar.image = NativeUITheme.image("uni_logo")
        avatar.contentMode = .scaleAspectFill
        avatar.clipsToBounds = true
        card.backgroundColor = NativeChatColor.bubble
        stack.axis = .vertical
        stack.spacing = 6
        titleLabel.textColor = NativeChatColor.body
        titleLabel.numberOfLines = 0
        bodyLabel.textColor = NativeChatColor.body
        bodyLabel.numberOfLines = 0
        let scale = max(UIScreen.main.bounds.width, 320) / 375
        timePill.font = .systemFont(ofSize: 11 * scale)
        titleLabel.font = .systemFont(ofSize: 16 * scale, weight: .semibold)
        bodyLabel.font = .systemFont(ofSize: 15 * scale)
        [timePill, avatar, card].forEach { contentView.addSubview($0) }
        card.addSubview(stack)
        stack.addArrangedSubview(titleLabel)
        stack.addArrangedSubview(bodyLabel)
        [timePill, avatar, card, stack].forEach { $0.translatesAutoresizingMaskIntoConstraints = false }
        NSLayoutConstraint.activate([
            timePill.topAnchor.constraint(equalTo: contentView.topAnchor, constant: 12),
            timePill.centerXAnchor.constraint(equalTo: contentView.centerXAnchor),
            timePill.heightAnchor.constraint(equalToConstant: 22),
            avatar.leadingAnchor.constraint(equalTo: contentView.leadingAnchor, constant: 16),
            avatar.topAnchor.constraint(equalTo: timePill.bottomAnchor, constant: 10),
            avatar.widthAnchor.constraint(equalToConstant: 36),
            avatar.heightAnchor.constraint(equalToConstant: 36),
            card.leadingAnchor.constraint(equalTo: avatar.trailingAnchor, constant: 8),
            card.trailingAnchor.constraint(lessThanOrEqualTo: contentView.trailingAnchor, constant: -48),
            card.topAnchor.constraint(equalTo: avatar.topAnchor),
            card.bottomAnchor.constraint(equalTo: contentView.bottomAnchor, constant: -4),
            card.widthAnchor.constraint(greaterThanOrEqualToConstant: 160),
            stack.topAnchor.constraint(equalTo: card.topAnchor, constant: 12),
            stack.leadingAnchor.constraint(equalTo: card.leadingAnchor, constant: 12),
            stack.trailingAnchor.constraint(equalTo: card.trailingAnchor, constant: -12),
            stack.bottomAnchor.constraint(equalTo: card.bottomAnchor, constant: -12),
        ])
    }

    required init?(coder: NSCoder) { fatalError("不使用 Storyboard") }

    override func layoutSubviews() {
        super.layoutSubviews()
        timePill.layer.cornerRadius = 11
        avatar.layer.cornerRadius = 8
        card.layer.cornerRadius = 8
    }

    func configure(title: String, body: String, time: String) {
        let shownTitle = title.trimmingCharacters(in: .whitespacesAndNewlines)
        let shownBody = body.trimmingCharacters(in: .whitespacesAndNewlines)
        timePill.text = "  \(time)  "
        timePill.isHidden = time.isEmpty
        titleLabel.text = shownTitle.isEmpty ? "公告" : shownTitle
        bodyLabel.text = shownBody
        bodyLabel.isHidden = shownBody.isEmpty
    }
}
