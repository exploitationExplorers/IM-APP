import Foundation

/// 与旧 App 的 chatMediaUrl.ts 一致：签名保真、旧聊天图重签、按桶限制缩图。
public struct MediaURLPolicy: Sendable {
    public enum Variant: String, Sendable { case list, preview = "preview-mobile", avatar }
    public let businessBaseURL: URL
    public let accountScope: String
    public init(businessBaseURL: URL, accountScope: String = "anonymous") { self.businessBaseURL = businessBaseURL; self.accountScope = accountScope }
    private let chatHosts: Set<String> = ["oss-chat.whs188.xin", "oss-chat-test.xn--jprz53bj9s.com"]
    private let businessHosts: Set<String> = ["oss-business.whs188.xin", "oss-business-test.xn--jprz53bj9s.com"]
    private let chatPrefixes = ["im-app-production/chat/", "oss-test/chat/"]
    private let businessPrefixes = ["im-app-production/business/", "oss-test/business/"]
    private let images: Set<String> = ["jpg", "jpeg", "png", "webp", "bmp", "gif", "tif", "tiff", "heic", "heif", "avif"]
    private let nonImages: Set<String> = ["mp4", "mov", "m4v", "webm", "mkv", "avi", "aac", "m4a", "mp3", "wav", "ogg", "flac", "pdf", "zip", "rar", "7z", "doc", "docx", "xls", "xlsx", "ppt", "pptx"]

    /// 身份与下载地址分离；未知地址和 capability token 保真，不跨账号复用私有内容。
    public func cacheIdentity(_ raw: String) -> String {
        let namespace = "media-v2\n\(businessBaseURL.absoluteString.trimmingCharacters(in: CharacterSet(charactersIn: "/")))\n\(accountScope)\n"
        guard let url = absolute(raw), let parts = URLComponents(url: url, resolvingAgainstBaseURL: false) else { return namespace + raw }
        let sameOrigin = isBusinessOrigin(url)
        let host = url.host?.lowercased() ?? "", path = parts.percentEncodedPath
        let capability = sameOrigin && path == "/api/v1/public/oss-media"
        let objectRoute = sameOrigin && path.hasPrefix("/object/")
        let knownChat = chatHosts.contains(host) && chatPrefixes.contains { path.hasPrefix("/" + $0) }
        let knownBusiness = businessHosts.contains(host) && businessPrefixes.contains { path.hasPrefix("/" + $0) }
        guard capability || objectRoute || knownChat || knownBusiness else { return namespace + raw.components(separatedBy: "#")[0] }
        let temporaryAuth: Set<String> = ["ossaccesskeyid", "signature", "expires", "security-token", "x-oss-access-key-id", "x-oss-signature", "x-oss-expires", "x-oss-date", "x-oss-security-token", "x-oss-credential", "x-oss-signature-version", "x-oss-additional-headers", "x-amz-algorithm", "x-amz-credential", "x-amz-date", "x-amz-expires", "x-amz-signedheaders", "x-amz-signature", "x-amz-security-token"]
        let pairs = (parts.percentEncodedQuery ?? "").split(separator: "&").map(String.init).filter { pair in
            let name = String(pair.split(separator: "=", maxSplits: 1, omittingEmptySubsequences: false)[0]).removingPercentEncoding?.lowercased() ?? ""
            return capability || !temporaryAuth.contains(name)
        }
        let names = pairs.map { String($0.split(separator: "=", maxSplits: 1, omittingEmptySubsequences: false)[0]).removingPercentEncoding ?? "" }
        guard Set(names).count == names.count else { return namespace + raw.components(separatedBy: "#")[0] }
        let query = pairs.sorted().joined(separator: "&")
        var origin = parts; origin.path = ""; origin.query = nil; origin.fragment = nil
        return namespace + (origin.string ?? "") + path + (query.isEmpty ? "" : "?" + query)
    }

    public func image(_ raw: String, variant: Variant = .list) -> String {
        let raw = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        guard let url = absolute(raw), var parts = URLComponents(url: url, resolvingAgainstBaseURL: false) else { return raw }
        let path = url.path.trimmingCharacters(in: CharacterSet(charactersIn: "/"))
        let ext = (path as NSString).pathExtension.lowercased()
        let host = url.host?.lowercased() ?? ""
        let signed = signature(parts)
        // 动图不能经过转 WebP 的静态缩图入口，稳定代理的 key 也可能是 GIF。
        if isGIF(raw) { return original(raw) }
        let edge = variant == .list ? "360" : "960"
        if variant != .avatar, let key = logicalChatKey(url, parts: parts), !nonImages.contains(ext) {
            var destination = URLComponents(url: businessBaseURL, resolvingAgainstBaseURL: false)!
            destination.path = "/object/" + key.split(separator: "/").joined(separator: "/")
            destination.queryItems = thumbnail(edge)
            destination.fragment = nil
            return destination.url?.absoluteString ?? raw
        }
        // 其余签名 URL 必须字节级原样，不能通过 URLComponents 重编码后返回。
        if signed { return raw }
        if isBusinessOrigin(url), url.path == "/api/v1/public/oss-media", images.contains(query(parts, "key").map { ($0 as NSString).pathExtension.lowercased() } ?? ""),
           !(query(parts, "token") ?? "").isEmpty {
            set(&parts, key: "variant", value: variant.rawValue)
            return parts.url?.absoluteString ?? raw
        }
        if variant != .avatar, isBusinessOrigin(url), url.path.hasPrefix("/object/"), !nonImages.contains(ext) {
            for item in thumbnail(edge) { set(&parts, key: item.name, value: item.value ?? "") }
            return parts.url?.absoluteString ?? raw
        }
        let businessObject = businessHosts.contains(host) && businessPrefixes.contains(where: { path.hasPrefix($0) })
        let chatObject = chatHosts.contains(host) && chatPrefixes.contains(where: { path.hasPrefix($0) })
        if images.contains(ext), businessObject || (variant != .avatar && chatObject), query(parts, "x-oss-process") == nil {
            let process: String
            switch variant {
            case .list: process = "image/resize,w_360/quality,q_60/format,webp"
            case .preview: process = "image/resize,w_960/quality,q_72/format,webp"
            case .avatar: process = "image/resize,w_128/quality,q_70/format,webp"
            }
            set(&parts, key: "x-oss-process", value: process)
            return parts.url?.absoluteString ?? raw
        }
        return raw.hasPrefix("/") ? url.absoluteString : raw
    }

    /// 缩略图失败后仍可读取原地址；不能再次变换备用地址而丢掉回退路径。
    public func imageCandidates(_ raw: String, variant: Variant = .list, fallbacks: [String] = []) -> [String] {
        var seen = Set<String>()
        return ([raw] + fallbacks).flatMap { source -> [String] in
            let value = source.trimmingCharacters(in: .whitespacesAndNewlines)
            guard !value.isEmpty else { return [] }
            return [image(value, variant: variant), absolute(value)?.absoluteString ?? value]
        }.filter { candidate in
            guard absolute(candidate)?.scheme?.lowercased() == "https" else { return false }
            return seen.insert(cacheIdentity(candidate)).inserted
        }
    }

    public func original(_ raw: String) -> String {
        guard let url = absolute(raw), var parts = URLComponents(url: url, resolvingAgainstBaseURL: false) else { return raw }
        if signature(parts) {
            if let key = logicalChatKey(url, parts: parts), !nonImages.contains((key as NSString).pathExtension.lowercased()) {
                var origin = URLComponents(url: businessBaseURL, resolvingAgainstBaseURL: false)!
                origin.path = "/object/" + key; origin.query = nil; origin.fragment = nil
                return origin.url?.absoluteString ?? raw
            }
            return raw
        }
        let host = url.host?.lowercased() ?? ""
        let path = parts.percentEncodedPath
        let removed: Set<String>
        if isBusinessOrigin(url), path.hasPrefix("/object/") {
            removed = ["x-oss-process", "variant", "type", "width", "height", "format"]
        } else if isBusinessOrigin(url), path == "/api/v1/public/oss-media" {
            removed = ["variant"]
        } else if (chatHosts.contains(host) && chatPrefixes.contains { path.hasPrefix("/" + $0) }) ||
                  (businessHosts.contains(host) && businessPrefixes.contains { path.hasPrefix("/" + $0) }) {
            removed = ["x-oss-process"]
        } else {
            return raw
        }
        if let query = parts.percentEncodedQuery {
            let retained = query.split(separator: "&", omittingEmptySubsequences: false).filter { pair in
                guard let name = pair.split(separator: "=", maxSplits: 1, omittingEmptySubsequences: false).first?.removingPercentEncoding else { return true }
                return !removed.contains(name)
            }.joined(separator: "&")
            parts.percentEncodedQuery = retained.isEmpty ? nil : retained
        }
        return parts.url?.absoluteString ?? raw
    }
    /// 业务服务按 OpenIM 配置的原始对象入口取归档源，本机浏览仍使用 HTTPS。
    func legacyOpenIMArchiveURL(_ raw: String) -> String? {
        guard businessBaseURL.scheme == "https", businessBaseURL.host == URL(string: IMEndpointPolicy.defaultOrigin)?.host,
              businessBaseURL.port == nil || businessBaseURL.port == 443,
              let url = absolute(raw), isBusinessOrigin(url), url.path.hasPrefix("/object/"),
              images.contains(url.pathExtension.lowercased()) || ["aac", "m4a", "mp3", "wav", "ogg", "flac", "amr"].contains(url.pathExtension.lowercased()),
              let original = URLComponents(string: original(raw)), original.percentEncodedQuery == nil,
              original.fragment == nil else { return nil }
        return "http://8.154.44.197" + original.percentEncodedPath
    }

    /// 已知旧测试聊天桶的视频签名可过期；仅在 host、桶前缀与视频扩展名同时匹配时恢复稳定入口。
    public func playback(_ raw: String) -> String {
        guard let url = absolute(raw), let parts = URLComponents(url: url, resolvingAgainstBaseURL: false),
              ["mp4", "mov", "m4v", "webm", "mkv", "avi"].contains(url.pathExtension.lowercased()), let key = logicalChatKey(url, parts: parts) else { return original(raw) }
        var destination = URLComponents(url: businessBaseURL, resolvingAgainstBaseURL: false)!
        destination.path = "/object/" + key; destination.query = nil; destination.fragment = nil
        return destination.url?.absoluteString ?? raw
    }
    /// The chat object resolver can redirect to storage that serves video as application/octet-stream.
    public func videoPlaybackFormat(for url: URL, declaredFormat: ChatVideoFormat?) -> ChatVideoFormat? {
        if isForwardArchive(url) { return declaredFormat }
        guard url.scheme == "https", isBusinessOrigin(url), url.path.hasPrefix("/object/") else { return nil }
        return ChatVideoFormat(rawValue: url.pathExtension.lowercased())
    }

    /// Forward archives use content hashes instead of file extensions.
    public func isForwardArchive(_ url: URL) -> Bool {
        guard url.scheme == "https", let parts = URLComponents(url: url, resolvingAgainstBaseURL: false) else { return false }
        let key: String
        if isBusinessOrigin(url), url.path == "/api/v1/public/oss-media" {
            guard let value = query(parts, "key"), !(query(parts, "token") ?? "").isEmpty else { return false }
            key = value
        } else if isBusinessOrigin(url), url.path.hasPrefix("/object/") {
            key = String(url.path.dropFirst("/object/".count))
        } else if businessHosts.contains(url.host?.lowercased() ?? ""), url.port == nil || url.port == 443 {
            key = String(url.path.dropFirst())
            guard businessPrefixes.contains(where: key.hasPrefix) else { return false }
        } else { return false }
        let segments = key.split(separator: "/", omittingEmptySubsequences: false)
        guard segments.count >= 4, segments[segments.count - 4] == "forwards" else { return false }
        func isHash(_ value: Substring, length: Int) -> Bool {
            value.utf8.count == length && value.utf8.allSatisfy { (48...57).contains($0) || (97...102).contains($0) }
        }
        return !segments[segments.count - 3].isEmpty && isHash(segments[segments.count - 2], length: 32) && isHash(segments[segments.count - 1], length: 64)
    }

    public func isGIF(_ raw: String) -> Bool {
        guard let url = absolute(raw), let parts = URLComponents(url: url, resolvingAgainstBaseURL: false) else { return false }
        return url.path.lowercased().hasSuffix(".gif") || (query(parts, "key")?.lowercased().hasSuffix(".gif") ?? false)
    }

    private func isBusinessOrigin(_ url: URL) -> Bool {
        url.scheme?.lowercased() == businessBaseURL.scheme?.lowercased() &&
            url.host?.lowercased() == businessBaseURL.host?.lowercased() && url.port == businessBaseURL.port
    }

    private func logicalChatKey(_ url: URL, parts: URLComponents) -> String? {
        let host = url.host?.lowercased() ?? ""
        guard chatHosts.contains(host), host != "oss-chat.whs188.xin", signature(parts) else { return nil }
        let path = url.path.trimmingCharacters(in: CharacterSet(charactersIn: "/"))
        guard let prefix = chatPrefixes.first(where: { path.hasPrefix($0) }) else { return nil }
        let key = String(path.dropFirst(prefix.count)); return key.isEmpty ? nil : key
    }

    public func absolute(_ raw: String) -> URL? {
        let value: URL?
        if raw.hasPrefix("/"), !raw.hasPrefix("//") {
            var origin = URLComponents(url: businessBaseURL, resolvingAgainstBaseURL: false)
            origin?.path = "/"; origin?.query = nil; origin?.fragment = nil
            value = URL(string: raw, relativeTo: origin?.url)?.absoluteURL
        } else { value = URL(string: raw) }
        guard let url = value, ["https", "http"].contains(url.scheme?.lowercased() ?? ""),
              url.host != nil, url.user == nil, url.password == nil else { return nil }
        // Existing production messages can contain either the server IP or its API host with HTTP.
        let legacyHost = url.host?.lowercased()
        if url.scheme?.lowercased() == "http",
           legacyHost == "8.154.44.197" || legacyHost == URL(string: IMEndpointPolicy.defaultOrigin)?.host,
           url.port == nil || url.port == 80,
           let source = URLComponents(url: url, resolvingAgainstBaseURL: false), !signature(source),
           ["/object/", "/openim/", "/minio/", "/openim-api/"].contains(where: { url.path.hasPrefix($0) }) {
            var origin = URLComponents(url: businessBaseURL, resolvingAgainstBaseURL: false)!
            origin.percentEncodedPath = source.percentEncodedPath; origin.percentEncodedQuery = source.percentEncodedQuery; origin.percentEncodedFragment = source.percentEncodedFragment
            return origin.url
        }
        return url
    }
    private func signature(_ parts: URLComponents) -> Bool {
        let keys = Set((parts.queryItems ?? []).map { $0.name.lowercased() })
        return keys.contains("x-oss-signature") || keys.contains("x-amz-signature") ||
        (keys.contains("ossaccesskeyid") && keys.contains("signature"))
    }
    private func query(_ parts: URLComponents, _ key: String) -> String? { parts.queryItems?.first { $0.name == key }?.value }
    private func set(_ parts: inout URLComponents, key: String, value: String) {
        parts.queryItems = (parts.queryItems ?? []).filter { $0.name != key } + [URLQueryItem(name: key, value: value)]
    }
    private func thumbnail(_ edge: String) -> [URLQueryItem] {
        [URLQueryItem(name: "type", value: "image"), URLQueryItem(name: "width", value: edge), URLQueryItem(name: "height", value: edge), URLQueryItem(name: "format", value: "webp")]
    }
}
