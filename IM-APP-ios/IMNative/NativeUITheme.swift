import UIKit

enum NativeUITheme {
    static let primary = UIColor(hex: 0x0a2fc2)
    static let mineBubble = UIColor(hex: 0x2b5cff)
    static let accent = adaptive(0x0a2fc2, 0x8aa3ff)
    static let danger = adaptive(0xdc2828, 0xff736d)
    static let authField = adaptive(0xf8fafc, 0x252933)
    static let body = adaptive(0x212121, 0xe9ebf2)
    static let secondary = adaptive(0x636e86, 0xa9b0c2)
    static let surface = adaptive(0xffffff, 0x1a1d26)
    static let page = adaptive(0xf5f6f8, 0x101218)
    static let field = adaptive(0xf3f4f7, 0x252933)
    static let line = adaptive(0xf0f1f4, 0x2e3240)
    static let groupSurface = adaptive(0xf3f4f7, 0x171a22)
    static let sampleNotice = "本地样例 · 不联网 · 不送达"
    static let uiRevision = "20261117-ui8"

    /// Vue 的 rpx 按实际窗口逻辑宽度换算，px 保持逻辑尺寸。
    static func rpx(_ value: CGFloat, width: CGFloat) -> CGFloat { value * width / 750 }

    /// 自绘导航栏、个人中心 hero 不叠加系统自动生成的滚动边缘模糊。
    static func useCustomScrollEdges(_ scrollView: UIScrollView) {
        if #available(iOS 26.0, *) {
            scrollView.topEdgeEffect.isHidden = true
            scrollView.bottomEdgeEffect.isHidden = true
        }
    }

    static func label(_ text: String, size: CGFloat, weight: UIFont.Weight = .regular, color: UIColor = body) -> UILabel {
        let label = UILabel()
        label.text = text
        label.font = .systemFont(ofSize: size, weight: weight)
        label.textColor = color
        return label
    }

    private static func adaptive(_ light: UInt32, _ dark: UInt32) -> UIColor {
        UIColor { traits in UIColor(hex: traits.userInterfaceStyle == .dark ? dark : light) }
    }

    static func image(_ name: String) -> UIImage? { UIImage(named: name)?.withRenderingMode(.alwaysOriginal) }

    static func templateImage(_ name: String) -> UIImage? { UIImage(named: name)?.withRenderingMode(.alwaysTemplate) }

    static func imageButton(_ name: String, accessibility: String) -> UIButton {
        let button = UIButton(type: .custom)
        button.setImage(image(name), for: .normal)
        button.imageView?.contentMode = .scaleAspectFit
        button.accessibilityLabel = accessibility
        return button
    }
}

// Chat uses a shared palette so the list, room and composer resolve the same system appearance.
enum NativeChatColor {
    static let surface = adaptive(0xffffff, 0x1a1d26)
    static let page = adaptive(0xe6e8ee, 0x101218)
    static let field = adaptive(0xf3f4f7, 0x252933)
    static let composer = adaptive(0xf7f7f7, 0x1a1d26)
    static let line = adaptive(0xf0f1f4, 0x2e3240)
    static let bubble = adaptive(0xffffff, 0x2a2e3a)
    static let body = adaptive(0x212121, 0xe9ebf2)
    static let secondary = adaptive(0x636e86, 0xa9b0c2)
    static let accent = adaptive(0x0a2fc2, 0x8aa3ff)
    static let date = adaptive(0xd8dbe2, 0x252933)

    private static func adaptive(_ light: UInt32, _ dark: UInt32) -> UIColor {
        UIColor { traits in UIColor(hex: traits.userInterfaceStyle == .dark ? dark : light) }
    }
}

extension UIColor {
    convenience init(hex: UInt32) {
        self.init(red: CGFloat((hex >> 16) & 255) / 255, green: CGFloat((hex >> 8) & 255) / 255,
                  blue: CGFloat(hex & 255) / 255, alpha: 1)
    }
}

extension UIViewController {
    func showNativeNotice(_ message: String, title: String = "提示") {
        guard isViewLoaded, !message.isEmpty else { return }
        let host: UIView = view.window ?? view
        host.viewWithTag(7831)?.removeFromSuperview()
        let toast = UILabel(); toast.tag = 7831; toast.text = message; toast.numberOfLines = 0; toast.textAlignment = .center
        toast.font = .systemFont(ofSize: 14); toast.textColor = .white; toast.backgroundColor = UIColor.black.withAlphaComponent(0.78); toast.layer.cornerRadius = 8; toast.clipsToBounds = true; toast.isUserInteractionEnabled = false
        let size = toast.sizeThatFits(CGSize(width: max(80, host.bounds.width - 104), height: max(60, host.bounds.height - 120)))
        toast.frame = CGRect(x: (host.bounds.width - size.width - 32) / 2, y: (host.bounds.height - size.height - 24) / 2, width: size.width + 32, height: size.height + 24)
        host.addSubview(toast); UIAccessibility.post(notification: .announcement, argument: message)
        UIView.animate(withDuration: 0.2, delay: 3, options: [.beginFromCurrentState], animations: { toast.alpha = 0 }, completion: { _ in toast.removeFromSuperview() })
    }

    /// 映射旧页的按钮锚定浮层，不使用平台 Action Sheet 改变普通菜单外观。
    func showAnchoredNativeMenu(anchor: UIView, items: [NativeMenuItem], width: CGFloat = 288) {
        view.viewWithTag(7824)?.removeFromSuperview()
        let r: (CGFloat) -> CGFloat = { NativeUITheme.rpx($0, width: self.view.bounds.width) }
        let overlay = NativeMenuOverlay(frame: view.bounds)
        overlay.tag = 7824
        let source = anchor.convert(anchor.bounds, to: view)
        let panelWidth = r(width)
        let panelHeight = r(32) + CGFloat(items.count) * r(72)
        let panel = UIView(frame: CGRect(x: max(r(12), min(source.maxX - panelWidth, view.bounds.width - panelWidth - r(12))),
                                        y: min(source.maxY + r(8), view.bounds.height - view.safeAreaInsets.bottom - panelHeight),
                                        width: panelWidth, height: panelHeight))
        panel.backgroundColor = NativeUITheme.surface
        panel.layer.cornerRadius = r(16)
        panel.layer.shadowColor = UIColor.black.cgColor
        panel.layer.shadowOpacity = 0.1
        panel.layer.shadowRadius = r(15)
        panel.layer.shadowOffset = CGSize(width: 0, height: r(10))
        overlay.addSubview(panel)
        for (index, item) in items.enumerated() {
            let button = NativeMenuButton(frame: .zero)
            button.frame = CGRect(x: r(16), y: r(16) + CGFloat(index) * r(72), width: panelWidth - r(32), height: r(72))
            button.onTap = { [weak overlay] in overlay?.removeFromSuperview(); item.action() }
            let iconWidth: CGFloat = item.icon == nil ? 0 : r(56)
            let foreground = item.destructive ? NativeUITheme.danger : NativeUITheme.body
            if let name = item.icon {
                let image = UIImageView(image: NativeUITheme.templateImage(name))
                image.tintColor = foreground
                image.contentMode = .scaleAspectFit
                image.frame = CGRect(x: r(16), y: r(16), width: r(40), height: r(40))
                button.addSubview(image)
            }
            let label = NativeUITheme.label(item.title, size: r(28), color: foreground)
            label.frame = CGRect(x: r(16) + iconWidth, y: 0, width: button.bounds.width - r(24) - iconWidth, height: r(72))
            button.addSubview(label)
            button.accessibilityLabel = item.title
            panel.addSubview(button)
        }
        view.addSubview(overlay)
    }
}

struct NativeMenuItem {
    let title: String
    var icon: String? = nil
    var destructive = false
    let action: () -> Void
}

private final class NativeMenuOverlay: UIControl {
    override init(frame: CGRect) {
        super.init(frame: frame)
        addTarget(self, action: #selector(dismiss), for: .touchUpInside)
    }
    required init?(coder: NSCoder) { fatalError("不使用 Storyboard") }
    @objc private func dismiss() { removeFromSuperview() }
}

private final class NativeMenuButton: UIButton {
    var onTap: (() -> Void)?
    override init(frame: CGRect) {
        super.init(frame: frame)
        addTarget(self, action: #selector(performAction), for: .touchUpInside)
    }
    required init?(coder: NSCoder) { fatalError("不使用 Storyboard") }
    @objc private func performAction() { onTap?() }
}

@MainActor
extension UITextField {
    func addAuthenticationKeyboardDismissButton() {
        let toolbar = UIToolbar()
        let done = UIBarButtonItem(title: "完成", primaryAction: UIAction { [weak self] _ in
            self?.resignFirstResponder()
        })
        done.accessibilityIdentifier = "authKeyboardDone"
        toolbar.items = [.flexibleSpace(), done]
        toolbar.sizeToFit()
        inputAccessoryView = toolbar
    }

    func toggleAuthenticationPasswordVisibility(using button: UIButton, fieldName: String = "密码") {
        let value = text
        let selection = selectedTextRange.map {
            (offset(from: beginningOfDocument, to: $0.start), offset(from: beginningOfDocument, to: $0.end))
        }
        isSecureTextEntry.toggle()
        if isSecureTextEntry, isFirstResponder, let value, !value.isEmpty {
            // 重新进入安全输入后，先由 UIKit 插入已有值，避免下一次手动编辑清空整栏。
            text = nil
            insertText(value)
        } else {
            text = value
        }
        if let selection,
           let start = position(from: beginningOfDocument, offset: selection.0),
           let end = position(from: beginningOfDocument, offset: selection.1) {
            selectedTextRange = textRange(from: start, to: end)
        }
        button.setImage(NativeUITheme.templateImage(isSecureTextEntry ? "uni_auth_eye_off" : "uni_auth_eye"), for: .normal)
        button.accessibilityLabel = (isSecureTextEntry ? "显示" : "隐藏") + fieldName
    }
}

@MainActor
final class NativeAuthPasswordRow: UIView {
    private let field: UITextField
    private let eye: UIButton
    private let fieldName: String

    init(field: UITextField, fieldName: String = "密码") {
        self.field = field
        self.fieldName = fieldName
        eye = NativeAuthPasswordButton(type: .custom)
        super.init(frame: .zero)
        backgroundColor = NativeUITheme.authField
        layer.cornerRadius = 12
        eye.tintColor = NativeUITheme.secondary
        eye.accessibilityLabel = "显示" + fieldName
        eye.setImage(NativeUITheme.templateImage("uni_auth_eye_off"), for: .normal)
        eye.imageView?.contentMode = .scaleAspectFit
        eye.addTarget(self, action: #selector(togglePassword), for: .touchUpInside)
        addSubview(field)
        addSubview(eye)
    }

    required init?(coder: NSCoder) { fatalError("不使用 Storyboard") }

    override func layoutSubviews() {
        super.layoutSubviews()
        field.frame = CGRect(x: 16, y: 1, width: max(0, bounds.width - 68), height: bounds.height - 2)
        eye.frame = CGRect(x: bounds.width - 48, y: 1, width: 44, height: bounds.height - 2)
    }

    @objc private func togglePassword() {
        field.toggleAuthenticationPasswordVisibility(using: eye, fieldName: fieldName)
    }
}

private final class NativeAuthPasswordButton: UIButton {
    override func imageRect(forContentRect contentRect: CGRect) -> CGRect {
        let iconSize: CGFloat = 22
        return CGRect(x: contentRect.midX - iconSize / 2, y: contentRect.midY - iconSize / 2,
                      width: iconSize, height: iconSize)
    }
}

@MainActor
final class NativeAuthConsentView: UIView {
    private let checkbox = UIButton(type: .custom)
    private let legal = UITextView()
    private let textOffset: CGFloat = 26
    private(set) var isAgreed = false

    init(delegate: UITextViewDelegate) {
        super.init(frame: .zero)
        checkbox.layer.cornerRadius = 8
        checkbox.layer.borderWidth = 1
        checkbox.layer.borderColor = UIColor(hex: 0xd1d9ec).cgColor
        checkbox.accessibilityLabel = "同意用户协议和隐私政策"
        checkbox.accessibilityValue = "未同意"
        checkbox.setTitleColor(NativeUITheme.primary, for: .normal)
        checkbox.titleLabel?.font = .systemFont(ofSize: 12, weight: .semibold)
        checkbox.addTarget(self, action: #selector(toggleConsent), for: .touchUpInside)
        legal.backgroundColor = .clear
        legal.isEditable = false
        legal.isScrollEnabled = false
        legal.textContainerInset = .zero
        legal.textContainer.lineFragmentPadding = 0
        legal.delegate = delegate
        let text = NSMutableAttributedString(string: "我已阅读并同意《用户协议》和《隐私政策》", attributes: [
            .font: UIFont.systemFont(ofSize: 12),
            .foregroundColor: UIColor(hex: 0xe2e8f0)
        ])
        for (title, url) in [("《用户协议》", "imlegal://agreement"), ("《隐私政策》", "imlegal://privacy")] {
            text.addAttribute(.link, value: url, range: (text.string as NSString).range(of: title))
        }
        legal.attributedText = text
        legal.linkTextAttributes = [.foregroundColor: UIColor.white]
        addSubview(checkbox)
        addSubview(legal)
    }

    required init?(coder: NSCoder) { fatalError("不使用 Storyboard") }

    func height(forWidth width: CGFloat) -> CGFloat {
        let fittingSize = CGSize(width: max(0, width - textOffset), height: .greatestFiniteMagnitude)
        return max(22, legal.sizeThatFits(fittingSize).height)
    }

    override func layoutSubviews() {
        super.layoutSubviews()
        checkbox.frame = CGRect(x: 1, y: 3, width: 16, height: 16)
        legal.frame = CGRect(x: textOffset, y: 0, width: max(0, bounds.width - textOffset), height: bounds.height)
    }

    func confirmAgreement(in presenter: UIViewController, onAgree: @escaping () -> Void) {
        guard presenter.presentedViewController == nil else { return }
        let alert = UIAlertController(
            title: "请阅读并同意协议",
            message: "请先阅读《用户协议》和《隐私政策》。点击「同意并继续」将勾选协议并继续当前操作。",
            preferredStyle: .alert
        )
        alert.addAction(UIAlertAction(title: "不同意", style: .cancel))
        let agree = UIAlertAction(title: "同意并继续", style: .default) { [weak self] _ in
            guard let self else { return }
            self.setAgreed(true)
            onAgree()
        }
        alert.addAction(agree)
        alert.preferredAction = agree
        presenter.present(alert, animated: true)
    }

    @objc private func toggleConsent() {
        setAgreed(!isAgreed)
    }

    private func setAgreed(_ agreed: Bool) {
        isAgreed = agreed
        checkbox.backgroundColor = isAgreed ? .white : .clear
        checkbox.setTitle(isAgreed ? "✓" : "", for: .normal)
        checkbox.accessibilityValue = isAgreed ? "已同意" : "未同意"
    }
}

@MainActor
final class NativeAuthFormScrollView: UIScrollView, UIGestureRecognizerDelegate {
    private weak var focusedField: UITextField?
    private var previousHeight: CGFloat = 0

    func install(in view: UIView, fields: [UITextField]) {
        keyboardDismissMode = .onDrag
        contentInsetAdjustmentBehavior = .never
        translatesAutoresizingMaskIntoConstraints = false
        view.addSubview(self)
        NSLayoutConstraint.activate([
            topAnchor.constraint(equalTo: view.topAnchor),
            leadingAnchor.constraint(equalTo: view.leadingAnchor),
            trailingAnchor.constraint(equalTo: view.trailingAnchor),
            bottomAnchor.constraint(equalTo: view.keyboardLayoutGuide.topAnchor)
        ])
        let dismiss = UITapGestureRecognizer(target: self, action: #selector(dismissKeyboard))
        dismiss.cancelsTouchesInView = false
        dismiss.delegate = self
        addGestureRecognizer(dismiss)
        for field in fields {
            field.addAuthenticationKeyboardDismissButton()
            field.addTarget(self, action: #selector(focus(_:)), for: .editingDidBegin)
        }
    }

    override func layoutSubviews() {
        super.layoutSubviews()
        guard bounds.height != previousHeight else { return }
        previousHeight = bounds.height
        if let focusedField, focusedField.isFirstResponder { reveal(focusedField) }
    }

    @objc private func focus(_ field: UITextField) {
        focusedField = field
        reveal(field)
    }

    private func reveal(_ field: UITextField) {
        scrollRectToVisible(field.convert(field.bounds, to: self).insetBy(dx: 0, dy: -12), animated: false)
    }

    @objc private func dismissKeyboard() { endEditing(true) }

    func gestureRecognizer(_ gestureRecognizer: UIGestureRecognizer, shouldReceive touch: UITouch) -> Bool {
        var target = touch.view
        while let current = target, current !== self {
            if current is UIControl || current is UITextView { return false }
            target = current.superview
        }
        return true
    }
}
