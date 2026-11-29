import UIKit
import UserNotifications
import IMCore

/// Owns APNs registration for exactly one authenticated business session.
/// Requests are serialized so a late registration cannot follow logout.
@MainActor
final class NativePushCoordinator {
    static let shared = NativePushCoordinator()
    private weak var context: NativeBusinessContext?
    private var deviceToken: String?
    private var generation = UUID()
    private var task: Task<Void, Never>?
    private var pendingRoute: PushNotificationRoute?
    private var routeHandler: (() -> Void)?
    static let statusDidChange = Notification.Name("NativePushStatusDidChange")
    private(set) var status: String? {
        didSet {
            guard status != oldValue else { return }
            NotificationCenter.default.post(name: Self.statusDidChange, object: self)
        }
    }
    private var backendUnavailable = false
    private var registrationMayExist = false

    private var environment: String? {
        guard let value = Bundle.main.object(forInfoDictionaryKey: "NativeAPNsEnvironment") as? String,
              value == "sandbox" || value == "production" else { return nil }
        return value
    }

    var supportsRemotePush: Bool { environment != nil }

    func attach(_ context: NativeBusinessContext) {
        guard self.context !== context else { return }
        self.context = context
        generation = UUID()
        status = nil
        backendUnavailable = false
        registrationMayExist = false
        refresh(requestPermission: true)
    }

    func refresh(requestPermission: Bool = false, requestRegistration: Bool = true) {
        guard let context else { return }
        let current = generation
        let previous = task
        task = Task { [weak self, weak context] in
            await previous?.value
            guard let self, let context, self.generation == current, !Task.isCancelled else { return }
            do {
                let center = UNUserNotificationCenter.current()
                var settings = await center.notificationSettings()
                if requestPermission && settings.authorizationStatus == .notDetermined {
                    _ = try await center.requestAuthorization(options: [.alert, .sound, .badge])
                    settings = await center.notificationSettings()
                }
                guard self.generation == current else { return }
                let authorized = [.authorized, .provisional, .ephemeral].contains(settings.authorizationStatus)
                let prefix = "native.\(context.configuration.baseURL.host ?? "").\(context.userID)."
                let defaults = UserDefaults.standard
                let enabled = authorized && !defaults.bool(forKey: prefix + "noDisturb") &&
                    (defaults.object(forKey: prefix + "message") == nil || defaults.bool(forKey: prefix + "message"))
                #if targetEnvironment(simulator)
                return
                #else
                guard let environment = self.environment else { return }
                if authorized && requestRegistration { UIApplication.shared.registerForRemoteNotifications() }
                guard let token = self.deviceToken else {
                    self.status = authorized ? nil : "系统通知权限未开启"
                    return
                }
                do {
                    try await context.change("im/me/apns-token", body: [
                        "deviceToken": .string(token), "environment": .string(environment), "enabled": .bool(enabled)
                    ])
                    self.registrationMayExist = true
                    self.backendUnavailable = false
                    if self.generation == current { self.status = nil }
                } catch APIError.httpStatus(404), APIError.notFound {
                    self.backendUnavailable = true
                    if self.generation == current { self.status = "当前服务暂不支持系统通知" }
                } catch {
                    // A request without a definitive reply may have registered the device.
                    self.registrationMayExist = true
                    throw error
                }
                #endif
            } catch {
                guard self.generation == current else { return }
                self.status = "通知设置暂未同步，请重试"
            }
        }
    }

    func registered(_ token: Data) {
        deviceToken = token.map { String(format: "%02x", $0) }.joined()
        refresh(requestRegistration: false)
    }

    func registrationFailed() {
        status = "系统推送注册失败，请检查签名和网络后重试"
    }

    func detach(_ owner: NativeBusinessContext) async throws {
        guard context === owner else { return }
        generation = UUID()
        let previous = task
        task = nil
        context = nil
        pendingRoute = nil
        routeHandler = nil
        if supportsRemotePush { UIApplication.shared.unregisterForRemoteNotifications() }
        let center = UNUserNotificationCenter.current()
        center.removeAllDeliveredNotifications()
        center.removeAllPendingNotificationRequests()
        await previous?.value
        guard !(backendUnavailable && !registrationMayExist),
              let token = deviceToken, let environment else { return }
        try await owner.change("im/me/apns-token/unregister", body: [
            "deviceToken": .string(token), "environment": .string(environment)
        ])
        status = nil
    }

    func receivedTap(_ userInfo: [AnyHashable: Any]) {
        guard supportsRemotePush, let payload = userInfo["im"] as? [String: String],
              let route = PushNotificationRoute(payload: payload) else { return }
        pendingRoute = route
        routeHandler?()
    }

    func installRouteHandler(_ handler: @escaping () -> Void) {
        routeHandler = handler
    }

    func takeRoute(accountID: String) -> PushNotificationRoute? {
        guard let route = pendingRoute else { return nil }
        pendingRoute = nil
        guard route.accountID == accountID.lowercased() else { return nil }
        return route
    }
}
