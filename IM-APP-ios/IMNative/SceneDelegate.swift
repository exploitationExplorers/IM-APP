import UIKit
import OSLog

final class SceneDelegate: UIResponder, UIWindowSceneDelegate {
    var window: UIWindow?
    private var updateTask: Task<Void, Never>?
    private var lastUpdateCheck: Date?
    private var pendingUpdate: NativeEnterpriseUpdate.Release?
    private var updatePresentationTimer: Timer?
    private var promptedUpdateBuild: Int?
    private let updateLog = Logger(subsystem: "com.im.native", category: "AppUpdate")

    func scene(_ scene: UIScene, willConnectTo session: UISceneSession, options connectionOptions: UIScene.ConnectionOptions) {
        guard let scene = scene as? UIWindowScene else { return }
        let window = UIWindow(windowScene: scene)
        window.rootViewController = NativeNavigationController(rootViewController: LoginViewController())
        self.window = window
        window.makeKeyAndVisible()
        if let response = connectionOptions.notificationResponse {
            NativePushCoordinator.shared.receivedTap(response.notification.request.content.userInfo)
        }
    }

    func sceneDidBecomeActive(_ scene: UIScene) {
        NativePushCoordinator.shared.refresh()
        resumeUpdatePresentation()
        guard updateTask == nil,
              lastUpdateCheck.map({ Date().timeIntervalSince($0) >= 15 * 60 }) ?? true,
              let update = NativeEnterpriseUpdate() else { return }
        updateTask = Task { [weak self] in
            defer { self?.updateTask = nil }
            do {
                let release = try await update.check()
                try Task.checkCancellation()
                guard let self else { return }
                self.lastUpdateCheck = Date()
                self.pendingUpdate = release
                self.resumeUpdatePresentation()
            } catch {
                guard !Task.isCancelled else { return }
                // Startup stays usable offline; the next foreground activation retries.
                self?.updateLog.error("更新检查失败：\(String(describing: type(of: error)), privacy: .public)")
            }
        }
    }

    private func resumeUpdatePresentation() {
        guard let release = pendingUpdate, promptedUpdateBuild != release.build else { return }
        presentPendingUpdate()
        guard pendingUpdate != nil, updatePresentationTimer == nil,
              window?.windowScene?.activationState == .foregroundActive else { return }
        // Check actual UIKit readiness while an update is pending. A login transition or
        // another alert may finish without another sceneDidBecomeActive notification.
        let timer = Timer(timeInterval: 0.5, repeats: true) { [weak self] _ in
            self?.presentPendingUpdate()
        }
        timer.tolerance = 0.1
        updatePresentationTimer = timer
        RunLoop.main.add(timer, forMode: .common)
    }

    private func presentPendingUpdate() {
        guard let release = pendingUpdate else {
            stopUpdatePresentation()
            return
        }
        guard promptedUpdateBuild != release.build else {
            pendingUpdate = nil
            stopUpdatePresentation()
            return
        }
        guard
              let window, window.isKeyWindow,
              window.windowScene?.activationState == .foregroundActive,
              let root = window.rootViewController, root.presentedViewController == nil,
              root.transitionCoordinator == nil, root.viewIfLoaded?.window === window else { return }
        release.present(from: root)
        promptedUpdateBuild = release.build
        pendingUpdate = nil
        stopUpdatePresentation()
    }

    private func stopUpdatePresentation() {
        updatePresentationTimer?.invalidate()
        updatePresentationTimer = nil
    }

    func sceneWillResignActive(_ scene: UIScene) {
        stopUpdatePresentation()
    }

    func sceneDidDisconnect(_ scene: UIScene) {
        updateTask?.cancel()
        stopUpdatePresentation()
    }
}

/// 子页沿用原 ImNavBar 的居中加粗标题、原返回图与随系统变化的底色。
final class NativeNavigationController: UINavigationController {
    private var appearanceWidth: CGFloat = 0
    override var childForStatusBarStyle: UIViewController? { topViewController }
    override func viewDidLoad() { super.viewDidLoad(); view.backgroundColor = NativeUITheme.surface; navigationBar.prefersLargeTitles = false; applyOriginalAppearance() }
    override func viewDidLayoutSubviews() { super.viewDidLayoutSubviews(); applyOriginalAppearance() }
    override func traitCollectionDidChange(_ previousTraitCollection: UITraitCollection?) {
        super.traitCollectionDidChange(previousTraitCollection)
        guard previousTraitCollection?.userInterfaceStyle != traitCollection.userInterfaceStyle else { return }
        appearanceWidth = 0
        applyOriginalAppearance()
    }

    override func pushViewController(_ viewController: UIViewController, animated: Bool) {
        topViewController?.navigationItem.backButtonDisplayMode = .minimal
        viewController.navigationItem.largeTitleDisplayMode = .never
        super.pushViewController(viewController, animated: animated)
    }
    private func applyOriginalAppearance() {
        let width = view.bounds.width
        guard width > 0, abs(width - appearanceWidth) > 0.5 else { return }
        appearanceWidth = width
        let r = width / 750
        let appearance = UINavigationBarAppearance(); appearance.configureWithOpaqueBackground()
        appearance.backgroundColor = NativeUITheme.surface; appearance.shadowColor = .clear
        appearance.titleTextAttributes = [.font: UIFont.boldSystemFont(ofSize: 40 * r), .foregroundColor: NativeUITheme.body]
        if let original = NativeUITheme.image("uni_icon_back") {
            let size = CGSize(width: 44 * r, height: 44 * r)
            let image = UIGraphicsImageRenderer(size: size).image { _ in original.draw(in: CGRect(origin: .zero, size: size)) }.withRenderingMode(.alwaysTemplate)
            appearance.setBackIndicatorImage(image, transitionMaskImage: image)
        }
        navigationBar.standardAppearance = appearance; navigationBar.scrollEdgeAppearance = appearance
        navigationBar.compactAppearance = appearance; navigationBar.tintColor = NativeUITheme.body
    }
}
