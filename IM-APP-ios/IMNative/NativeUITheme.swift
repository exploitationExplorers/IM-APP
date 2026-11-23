import UIKit

enum NativeUITheme {
    static let primary = UIColor(hex: 0x0a2fc2)
    static let mineBubble = UIColor(hex: 0x2b5cff)
    static let body = UIColor(hex: 0x212121)
    static let secondary = UIColor(hex: 0x636e86)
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

    static func image(_ name: String) -> UIImage? { UIImage(named: name)?.withRenderingMode(.alwaysOriginal) }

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

    /// 映射旧页的按钮锚定白浮层，不使用平台 Action Sheet 改变普通菜单外观。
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
        panel.backgroundColor = .white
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
            if let name = item.icon {
                let image = UIImageView(image: NativeUITheme.image(name))
                image.contentMode = .scaleAspectFit
                image.frame = CGRect(x: r(16), y: r(16), width: r(40), height: r(40))
                button.addSubview(image)
            }
            let label = NativeUITheme.label(item.title, size: r(28), color: item.destructive ? UIColor(hex: 0xe54d42) : NativeUITheme.body)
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
