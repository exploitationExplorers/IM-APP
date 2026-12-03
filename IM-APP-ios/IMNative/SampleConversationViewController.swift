import UIKit
import IMCore

@MainActor
enum NativeMessageTimestamp {
    private static let formatter: DateFormatter = {
        let value = DateFormatter()
        value.locale = Locale(identifier: "en_US_POSIX")
        value.dateFormat = "yyyy-MM-dd HH:mm"
        return value
    }()

    static func date(_ timestamp: Int64) -> Date? {
        guard timestamp > 0 else { return nil }
        let milliseconds = timestamp < 10_000_000_000 ? timestamp * 1000 : timestamp
        return Date(timeIntervalSince1970: Double(milliseconds) / 1000)
    }

    static func formatted(_ date: Date) -> String { formatter.string(from: date) }
}

final class NativeMessageCell: UICollectionViewCell {
    private let avatar = NativeRemoteImageView()
    private let mediaView = NativeRemoteImageView()
    private let mediaSpinner = UIActivityIndicatorView(style: .medium)
    private let videoPlay = UIImageView(image: UIImage(systemName: "play.fill"))
    private let videoDuration = UILabel()
    private var videoMetadata: VideoMessageMetadata?
    private var imageMetadata: ImageMessageMetadata?
    private var resolvedMediaSize: CGSize?
    private var representedMessageID: String?
    private var onMediaSizeResolved: ((CGSize) -> Void)?
    private var hasMedia = false
    private let selectionCircle = UIImageView()
    private let bubble = UIView()
    private let label = UILabel()
    private let bubbleMask = CAShapeLayer()
    private var messageText = ""
    private var cachedDimensions: (width: CGFloat, result: (CGFloat, CGFloat, CGFloat, NSAttributedString))?
    private var receiptTime = ""
    private var isMine = false
    private var statusText = ""
    private let receipt = UILabel()
    private let sender = UILabel()
    private var timestamp: Int64 = 0
    private var systemMessage = false
    private let dateLabel = UILabel(); private var dateText: String?
    private let quoteView = UIView(); private let quoteLabel = UILabel(); private let quoteImage = NativeRemoteImageView(); private var quoted: MessageQuoteReference?
    private let cardImage = NativeRemoteImageView(); private let cardAction = UILabel(); private var card: BusinessMessageCard?
    var onAvatarTap: (() -> Void)?; var onQuoteTap: (() -> Void)?
    func avatarContains(_ point: CGPoint) -> Bool { avatar.frame.contains(point) }


    override init(frame: CGRect) {
        super.init(frame: frame)
        avatar.contentMode = .scaleAspectFill
        avatar.clipsToBounds = true
        label.numberOfLines = 0
        [avatar, bubble, receipt, sender, selectionCircle].forEach { contentView.addSubview($0) }
        selectionCircle.contentMode = .scaleAspectFit
        selectionCircle.isHidden = true
        receipt.textColor = NativeChatColor.secondary
        sender.textColor = UIColor { traits in traits.userInterfaceStyle == .dark ? NativeChatColor.secondary.resolvedColor(with: traits) : .black }
        sender.lineBreakMode = .byTruncatingTail
        bubble.addSubview(label)
        bubble.addSubview(mediaView); mediaView.contentMode = .scaleAspectFill; mediaView.clipsToBounds = true
        bubble.addSubview(videoPlay); videoPlay.tintColor = .white; videoPlay.contentMode = .scaleAspectFit; videoPlay.layer.shadowColor = UIColor.black.cgColor; videoPlay.layer.shadowOpacity = 0.35; videoPlay.layer.shadowRadius = 2
        bubble.addSubview(videoDuration); videoDuration.textAlignment = .center; videoDuration.textColor = .white; videoDuration.backgroundColor = UIColor.black.withAlphaComponent(0.45); videoDuration.layer.cornerRadius = 3; videoDuration.clipsToBounds = true
        mediaView.onImageLoaded = { [weak self] in
            guard let self = self, let id = self.representedMessageID,
                  self.videoMetadata != nil || self.imageMetadata?.hasDimensions == false,
                  let size = self.mediaView.loadedImageSize, size.width > 0, size.height > 0,
                  size != self.resolvedMediaSize else { return }
            DispatchQueue.main.async { [weak self] in
                guard let self = self, self.representedMessageID == id else { return }
                self.onMediaSizeResolved?(size)
            }
        }
        bubble.addSubview(mediaSpinner); mediaSpinner.color = .white; mediaSpinner.backgroundColor = UIColor.black.withAlphaComponent(0.35); mediaSpinner.layer.cornerRadius = 18; mediaSpinner.hidesWhenStopped = true
        bubble.layer.mask = bubbleMask
        contentView.addSubview(dateLabel); dateLabel.textAlignment = .center; dateLabel.textColor = NativeChatColor.secondary
        avatar.isUserInteractionEnabled = true; avatar.addGestureRecognizer(UITapGestureRecognizer(target: self, action: #selector(avatarTapped)))
        bubble.addSubview(quoteView); quoteView.addSubview(quoteImage); quoteView.addSubview(quoteLabel); quoteView.addGestureRecognizer(UITapGestureRecognizer(target: self, action: #selector(quoteTapped))); quoteView.backgroundColor = UIColor.black.withAlphaComponent(0.06); quoteLabel.numberOfLines = 2; quoteImage.contentMode = .scaleAspectFill; quoteImage.clipsToBounds = true
        bubble.addSubview(cardImage); bubble.addSubview(cardAction); cardImage.contentMode = .scaleAspectFill; cardImage.clipsToBounds = true; cardAction.textAlignment = .center

    }

    required init?(coder: NSCoder) { fatalError("不使用 Storyboard") }

    @objc private func avatarTapped() { onAvatarTap?() }
    @objc private func quoteTapped() { onQuoteTap?() }

    func configure(text: String, isMine: Bool, status: String = "", resetResources: Bool = true) {
        cachedDimensions = nil; receiptTime = ""
        mediaSpinner.stopAnimating()
        videoMetadata = nil; videoPlay.isHidden = true; videoDuration.isHidden = true; videoDuration.text = nil
        imageMetadata = nil; timestamp = 0; receipt.text = nil; sender.text = nil; systemMessage = false
        resolvedMediaSize = nil; representedMessageID = nil; onMediaSizeResolved = nil
        hasMedia = false; mediaView.isHidden = true; card = nil; quoted = nil; dateText = nil; quoteView.isHidden = true; cardImage.isHidden = true; cardAction.isHidden = true; onAvatarTap = nil; onQuoteTap = nil
        if resetResources { mediaView.cancel(); cardImage.cancel(); quoteImage.cancel(); avatar.image = NativeUITheme.image(isMine ? "uni_avatar_me" : "uni_avatar_1") }
        messageText = text; self.isMine = isMine; statusText = status
        bubble.backgroundColor = isMine ? NativeUITheme.mineBubble : NativeChatColor.bubble
        label.textColor = isMine ? .white : NativeChatColor.body
        setNeedsLayout()
    }

    func configure(message: ChatTextItem, service: NativeIMService, date: String? = nil, preparing: Bool = false, group: Bool = false, loadResources: Bool = true, resolvedMediaSize: CGSize? = nil, onMediaSizeResolved: ((CGSize) -> Void)? = nil) {
        let mine = message.senderID == service.imUserID
        var text = message.text
        if let media = message.media { if media.kind == 103 { text = "▶  \(media.duration)″" }; if media.kind == 105 { text = "📄 " + media.filename } }
        // 同消息重配仅更新文本/状态，不取消仍在取图的任务或覆盖已经命中的头像。
        configure(text: text, isMine: mine, status: service.sendingLabel(message), resetResources: false)
        representedMessageID = message.id; self.resolvedMediaSize = resolvedMediaSize; self.onMediaSizeResolved = onMediaSizeResolved
        if let date = NativeMessageTimestamp.date(message.timestamp) {
            receiptTime = NativeMessageTimestamp.formatted(date)
        } else { receiptTime = "" }
        timestamp = message.timestamp
        systemMessage = message.status == 4 || message.contentType >= 1000 || message.contentType == 0
        sender.text = group && !mine && !systemMessage ? message.senderName : nil
        receipt.textColor = message.isRead ? NativeChatColor.accent : NativeChatColor.secondary
        if statusText == "已提交" { statusText = message.isRead ? "✓✓" : "✓" }
        else if statusText == "已读" { statusText = "✓✓" }
        else if ["发送中", "已保存待发"].contains(statusText) { statusText = "◷" }
        else if statusText.contains("失败") || statusText.contains("未发送") { receipt.textColor = UIColor(hex: 0xe54d4d) }
        dateText = date; dateLabel.text = date
        let ownAvatar = service.business.profile.avatar
        if loadResources { avatar.load(mine && !ownAvatar.isEmpty ? ownAvatar : message.avatar, policy: service.business.media, placeholder: mine ? "uni_avatar_me" : "uni_avatar_default") }
        if message.status != 4, let card = BusinessMessageCard(serialized: message.serialized) {
            self.card = card
            let ownInvitation = mine && card.kind == .invitation
            messageText = (ownInvitation ? "你邀请对方加入群聊" : card.title) + "\n" + card.summary
            bubble.backgroundColor = NativeChatColor.bubble
            cardImage.isHidden = false
            let inviteStatus = card.kind == .invitation ? service.inviteStatus(card.token) : nil
            cardAction.isHidden = ownInvitation
            cardAction.text = inviteStatus ?? card.actionTitle
            if loadResources {
                cardImage.load(card.avatar, policy: service.business.media, placeholder: "uni_group_default")
            }
            mediaView.cancel(); quoteImage.cancel(); setNeedsLayout()
            return
        }
        cardImage.cancel()
        if message.status != 4, let quote = MessageQuoteReference(serialized: message.serialized) { quoted = quote; messageText = quote.replyText; quoteView.isHidden = false; quoteLabel.text = (quote.sender.isEmpty ? "" : quote.sender + "：") + quote.summary; quoteImage.isHidden = quote.image.isEmpty; if loadResources, !quote.image.isEmpty { quoteImage.load(quote.image, policy: service.business.media, variant: .list) } }

        if quoted == nil { quoteImage.cancel() }
        guard message.status != 4, let media = message.media, [102, 104].contains(media.kind) else { mediaView.cancel(); return }
        hasMedia = true; mediaView.isHidden = false
        bubble.backgroundColor = .clear
        if media.kind == 104 { let metadata = VideoMessageMetadata(serialized: message.serialized, duration: media.duration); videoMetadata = metadata; videoPlay.isHidden = false; videoDuration.isHidden = false; videoDuration.text = metadata.durationLabel; mediaView.contentMode = .scaleAspectFit; mediaView.backgroundColor = UIColor(hex: 0x151515) }
        else { imageMetadata = ImageMessageMetadata(serialized: message.serialized); mediaView.contentMode = .scaleAspectFit; mediaView.backgroundColor = NativeChatColor.field; mediaView.tintColor = NativeChatColor.secondary }
        if preparing || service.mediaIsSending(message) { statusText = ""; mediaSpinner.startAnimating() }
        let thumbnail = media.thumbnail.isEmpty ? (videoMetadata?.thumbnail ?? media.url) : media.thumbnail
        let candidates = imageMetadata?.remoteCandidates(media: media, preferThumbnail: true) ?? [thumbnail]
        let local = videoMetadata.flatMap { mine ? service.ownedMediaURL($0.localThumbnail) : nil } ?? service.ownedImageURL(for: message)
        if loadResources {
            if let url = local {
                mediaView.loadOwnedLocal(url, remote: candidates, policy: service.business.media)
            } else {
                mediaView.load(candidates.first ?? "", policy: service.business.media, variant: .list,
                               placeholder: "", fallbacks: Array(candidates.dropFirst()))
            }
        }
        messageText = ""
        setNeedsLayout()
    }

    private func dimensions(width: CGFloat) -> (CGFloat, CGFloat, CGFloat, NSAttributedString) {
        if let cached = cachedDimensions, cached.width == width { return cached.result }
        let result = measureDimensions(width: width)
        cachedDimensions = (width, result)
        return result
    }

    private func measureDimensions(width: CGFloat) -> (CGFloat, CGFloat, CGFloat, NSAttributedString) {
        let r: (CGFloat) -> CGFloat = { NativeUITheme.rpx($0, width: width) }
        let font = UIFont.systemFont(ofSize: r(30))
        let dateHeight: CGFloat = dateText == nil ? 0 : r(68)
        let senderHeight: CGFloat = sender.text?.isEmpty == false ? r(34) : 0
        let footerHeight: CGFloat = timestamp > 0 ? r(31) : 0

        let paragraph = NSMutableParagraphStyle()
        paragraph.minimumLineHeight = r(45)
        paragraph.maximumLineHeight = r(45)
        paragraph.lineBreakMode = .byCharWrapping
        let text = NSAttributedString(string: messageText, attributes: [.font: font, .paragraphStyle: paragraph, .foregroundColor: isMine ? UIColor.white : NativeChatColor.body])
        let selectionInset = selectionCircle.isHidden ? 0 : r(50)
        let maximum = max(r(80), (width - r(48)) * 0.70 - r(44) - selectionInset)
        let rect = text.boundingRect(with: CGSize(width: maximum, height: .greatestFiniteMagnitude), options: [.usesLineFragmentOrigin, .usesFontLeading], context: nil)
        let bubbleWidth = max(ceil(rect.width) + r(44), quoted == nil ? 0 : r(360))
        let bubbleHeight = max(r(45), ceil(rect.height)) + r(36) + (quoted == nil ? 0 : r(96))
        if systemMessage { return (width - r(80), max(r(44), ceil(rect.height)), max(r(44), ceil(rect.height)) + r(24) + dateHeight, text) }
        if card != nil { return (r(460), r(248), r(280) + dateHeight + senderHeight + footerHeight, text) }

        if let video = videoMetadata {
            var size = video.fitted(maxWidth: Double(r(280)), maxHeight: Double(r(360)))
            if let actual = resolvedMediaSize, actual.width > 0, actual.height > 0 {
                let scale = min(r(280) / actual.width, r(360) / actual.height); size = (Double(actual.width * scale), Double(actual.height * scale))
            }
            return (CGFloat(size.width), CGFloat(size.height), CGFloat(size.height) + r(32) + dateHeight + senderHeight + footerHeight, text)
        }
        if hasMedia, let metadata = imageMetadata {
            let loaded = resolvedMediaSize ?? .zero
            let size = metadata.fitted(viewportWidth: Double(width), loadedWidth: Double(loaded.width), loadedHeight: Double(loaded.height))
            return (CGFloat(size.width), CGFloat(size.height), CGFloat(size.height) + r(32) + dateHeight + senderHeight + footerHeight, text)
        }
        return (bubbleWidth, bubbleHeight, max(r(72), bubbleHeight + senderHeight + footerHeight) + r(32) + dateHeight, text)
    }

    override func preferredLayoutAttributesFitting(_ layoutAttributes: UICollectionViewLayoutAttributes) -> UICollectionViewLayoutAttributes {
        let attributes = layoutAttributes.copy() as! UICollectionViewLayoutAttributes
        attributes.size.height = dimensions(width: layoutAttributes.size.width).2
        return attributes
    }

    func showSelectionCircle(_ selected: Bool?) {
        if selectionCircle.isHidden != (selected == nil) { cachedDimensions = nil }
        selectionCircle.isHidden = selected == nil
        if let selected {
            selectionCircle.image = UIImage(systemName: selected ? "checkmark.circle.fill" : "circle")
            selectionCircle.tintColor = selected ? NativeUITheme.primary : NativeChatColor.secondary
        }
        setNeedsLayout()
    }

    func measuredHeight(width: CGFloat) -> CGFloat { ceil(dimensions(width: width).2) }
    func updateResolvedMediaSize(_ size: CGSize) { resolvedMediaSize = size; cachedDimensions = nil; setNeedsLayout() }

    override func layoutSubviews() {
        super.layoutSubviews()
        let width = contentView.bounds.width
        let r: (CGFloat) -> CGFloat = { NativeUITheme.rpx($0, width: width) }
        let (bubbleWidth, bubbleHeight, _, text) = dimensions(width: width)
        let senderHeight: CGFloat = sender.text?.isEmpty == false ? r(34) : 0
        let mine = isMine
        let leadingInset: CGFloat = selectionCircle.isHidden ? 0 : r(50)
        let avatarX = mine ? width - r(24) - r(72) : r(24) + leadingInset
        let dateHeight: CGFloat = dateText == nil ? 0 : r(68); dateLabel.isHidden = dateText == nil; dateLabel.font = .systemFont(ofSize: r(22))
        let dateWidth = min(width - r(64), dateLabel.intrinsicContentSize.width + r(36))
        dateLabel.frame = CGRect(x: (width - dateWidth) / 2, y: r(12), width: dateWidth, height: r(43)); dateLabel.backgroundColor = NativeChatColor.date; dateLabel.layer.cornerRadius = r(12); dateLabel.clipsToBounds = true
        avatar.frame = CGRect(x: avatarX, y: r(16) + dateHeight, width: r(72), height: r(72))
        avatar.layer.cornerRadius = r(36)
        selectionCircle.frame = CGRect(x: r(24), y: avatar.frame.midY - r(18), width: r(36), height: r(36))
        let x = mine ? avatarX - r(16) - bubbleWidth : avatar.frame.maxX + r(16)
        bubble.frame = CGRect(x: x, y: r(16) + dateHeight + senderHeight, width: bubbleWidth, height: bubbleHeight)
        sender.frame = CGRect(x: x, y: r(16) + dateHeight, width: max(bubbleWidth, r(180)), height: senderHeight); sender.font = .systemFont(ofSize: r(22))
        receipt.isHidden = timestamp <= 0 || systemMessage; sender.isHidden = senderHeight == 0
        receipt.text = receiptTime + (statusText.isEmpty ? "" : "  " + statusText)
        receipt.font = .systemFont(ofSize: r(20)); receipt.textAlignment = mine ? .right : .left
        let receiptWidth = max(bubbleWidth, receipt.sizeThatFits(CGSize(width: width * 0.70, height: r(31))).width)
        receipt.frame = CGRect(x: mine ? bubble.frame.maxX - receiptWidth : x, y: bubble.frame.maxY + r(5), width: receiptWidth, height: r(26))
        label.attributedText = text
        label.frame = CGRect(x: r(22), y: r(18), width: bubbleWidth - r(44), height: bubbleHeight - r(36) - (quoted == nil ? 0 : r(96)))
        let mediaHeight = bubbleHeight
        if hasMedia { mediaView.frame = CGRect(x: 0, y: 0, width: bubbleWidth, height: mediaHeight); label.frame = CGRect(x: r(12), y: mediaHeight, width: bubbleWidth - r(24), height: max(0, bubbleHeight - mediaHeight)) }
        videoPlay.frame = CGRect(x: (bubbleWidth - r(64)) / 2, y: (mediaHeight - r(64)) / 2, width: r(64), height: r(64))
        videoDuration.font = .systemFont(ofSize: r(24)); let durationWidth = max(r(64), min(bubbleWidth, (videoDuration.text ?? "").size(withAttributes: [.font: UIFont.systemFont(ofSize: r(24))]).width + r(28)))
        videoDuration.frame = CGRect(x: (bubbleWidth - durationWidth) / 2, y: mediaHeight - r(55), width: durationWidth, height: r(39))
        mediaSpinner.frame = CGRect(x: (bubbleWidth - 36) / 2, y: (mediaHeight - 36) / 2, width: 36, height: 36)
        videoPlay.isHidden = videoMetadata == nil || mediaSpinner.isAnimating
        if let quote = quoted { quoteView.frame = CGRect(x: r(16), y: bubbleHeight - r(100), width: bubbleWidth - r(32), height: r(84)); quoteImage.frame = CGRect(x: r(8), y: r(10), width: r(64), height: r(64)); quoteLabel.frame = CGRect(x: quote.image.isEmpty ? r(12) : r(84), y: r(8), width: quoteView.bounds.width - (quote.image.isEmpty ? r(24) : r(96)), height: r(68)); quoteLabel.font = .systemFont(ofSize: r(24)); quoteLabel.textColor = isMine ? UIColor.white.withAlphaComponent(0.9) : NativeChatColor.secondary }
        if card != nil { cardImage.frame = CGRect(x: r(24), y: r(24), width: r(96), height: r(96)); cardImage.layer.cornerRadius = r(12); label.frame = CGRect(x: r(140), y: r(18), width: bubbleWidth - r(164), height: r(130)); label.text = messageText; label.font = .systemFont(ofSize: r(28)); label.textColor = NativeChatColor.body; cardAction.frame = CGRect(x: r(24), y: r(164), width: bubbleWidth - r(48), height: r(64)); cardAction.font = .systemFont(ofSize: r(28), weight: .medium); cardAction.textColor = NativeChatColor.accent; cardAction.backgroundColor = NativeChatColor.field; cardAction.layer.cornerRadius = r(10); cardAction.clipsToBounds = true }
        let radius = r(16)
        let sharp = r(4)
        let topLeft = mine ? radius : sharp
        let topRight = mine ? sharp : radius
        let path = UIBezierPath()
        path.move(to: CGPoint(x: topLeft, y: 0))
        path.addLine(to: CGPoint(x: bubbleWidth - topRight, y: 0))
        path.addQuadCurve(to: CGPoint(x: bubbleWidth, y: topRight), controlPoint: CGPoint(x: bubbleWidth, y: 0))
        path.addLine(to: CGPoint(x: bubbleWidth, y: bubbleHeight - radius))
        path.addQuadCurve(to: CGPoint(x: bubbleWidth - radius, y: bubbleHeight), controlPoint: CGPoint(x: bubbleWidth, y: bubbleHeight))
        path.addLine(to: CGPoint(x: radius, y: bubbleHeight))
        path.addQuadCurve(to: CGPoint(x: 0, y: bubbleHeight - radius), controlPoint: CGPoint(x: 0, y: bubbleHeight))
        path.addLine(to: CGPoint(x: 0, y: topLeft))
        path.addQuadCurve(to: CGPoint(x: topLeft, y: 0), controlPoint: .zero)
        path.close()
        bubbleMask.path = path.cgPath
        avatar.isHidden = systemMessage
        if systemMessage {
            bubble.backgroundColor = .clear; bubble.layer.mask = nil
            bubble.frame = CGRect(x: r(40), y: dateHeight + r(12), width: width - r(80), height: bubbleHeight)
            label.frame = bubble.bounds; label.text = messageText; label.textAlignment = .center; label.textColor = NativeChatColor.secondary; label.font = .systemFont(ofSize: r(23))
        } else { bubble.layer.mask = bubbleMask; label.textAlignment = .left }
    }

    override func prepareForReuse() {
        super.prepareForReuse()
        showSelectionCircle(nil)
        messageText = ""; statusText = ""; isMine = false
        videoMetadata = nil; videoPlay.isHidden = true; videoDuration.isHidden = true; mediaSpinner.stopAnimating()
        imageMetadata = nil; timestamp = 0; receipt.text = nil; sender.text = nil; systemMessage = false
        resolvedMediaSize = nil; representedMessageID = nil; onMediaSizeResolved = nil
        label.attributedText = nil
        avatar.image = nil
        avatar.cancel(); mediaView.cancel(); quoteImage.cancel(); cardImage.cancel(); hasMedia = false; card = nil; quoted = nil; dateText = nil; onAvatarTap = nil; onQuoteTap = nil
    }
}
