import UIKit

/// Height follows the text up to six lines, then the draft scrolls inside the field.
final class NativeComposerTextView: UITextView {
    private let placeholderLabel = UILabel()
    var placeholder = "" { didSet { refreshPlaceholderVisibility() } }
    var isRestricted = false {
        didSet {
            guard isRestricted != oldValue else { return }
            // Keep the draft so removing a mute restores it without losing user input.
            textColor = isRestricted ? .clear : NativeChatColor.body
            accessibilityValue = isRestricted ? "禁用中" : nil
            refreshPlaceholderVisibility()
        }
    }

    override init(frame: CGRect, textContainer: NSTextContainer?) {
        super.init(frame: frame, textContainer: textContainer)
        backgroundColor = .clear
        isScrollEnabled = false
        showsVerticalScrollIndicator = false
        self.textContainer.lineFragmentPadding = 0
        placeholderLabel.textColor = NativeChatColor.secondary
        placeholderLabel.isUserInteractionEnabled = false
        addSubview(placeholderLabel)
    }

    required init?(coder: NSCoder) { fatalError("不使用 Storyboard") }

    func fittedHeight(width: CGFloat, minimumHeight: CGFloat, maximumHeight: CGFloat) -> CGFloat {
        let lineHeight = (font ?? .systemFont(ofSize: 16)).lineHeight
        let padding = max(0, (minimumHeight - lineHeight) / 2)
        let insets = UIEdgeInsets(top: padding, left: 0, bottom: padding, right: 0)
        if textContainerInset != insets { textContainerInset = insets }
        let limit = min(maximumHeight, ceil(lineHeight * 6 + padding * 2))
        let measured = isRestricted ? minimumHeight : ceil(sizeThatFits(CGSize(width: width, height: .greatestFiniteMagnitude)).height)
        let scrolls = !isRestricted && measured > limit
        if isScrollEnabled != scrolls { isScrollEnabled = scrolls }
        if !scrolls, contentOffset != .zero { contentOffset = .zero }
        return max(minimumHeight, min(limit, measured))
    }

    override func layoutSubviews() {
        super.layoutSubviews()
        placeholderLabel.font = font
        placeholderLabel.frame = CGRect(x: 0, y: textContainerInset.top,
                                        width: bounds.width, height: font?.lineHeight ?? 20)
    }

    func refreshPlaceholderVisibility() {
        placeholderLabel.text = isRestricted ? "禁用中" : placeholder
        placeholderLabel.isHidden = !isRestricted && !(text ?? "").isEmpty
    }
}
