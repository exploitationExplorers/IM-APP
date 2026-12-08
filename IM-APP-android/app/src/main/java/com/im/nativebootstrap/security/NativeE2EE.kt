package com.im.nativebootstrap.security

import com.im.nativebootstrap.BuildConfig
import android.content.Context
import android.security.keystore.KeyGenParameterSpec
import android.security.keystore.KeyProperties
import com.google.gson.JsonObject
import com.google.gson.JsonParser
import com.im.nativebootstrap.core.SecureSessionStore
import com.im.nativebootstrap.data.APIException
import java.security.KeyPairGenerator
import java.security.KeyStore
import java.security.MessageDigest
import java.security.PrivateKey
import java.security.Signature
import java.security.interfaces.ECPublicKey
import java.security.spec.ECGenParameterSpec
import java.time.Instant
import java.util.Base64
import java.util.UUID

/** Native pilot status. MLS data-plane support is deliberately fail-closed. */
private data class NativeE2EEStatus(val enrolled: Boolean, val deviceReady: Boolean, val conversations: Boolean)

private data class NativeE2EEIdentity(
    val deviceId: String,
    val publicKey: String,
    val fingerprint: String,
)

class NativeE2EEException(message: String) : IllegalStateException(message)

internal data class NativeE2EEDeviceSetup(val fingerprint: String, val state: State) {
    enum class State(val label: String) {
        AWAITING_FINGERPRINT("请将设备指纹交给试点管理员核对。"),
        READY("可登记本机加密设备。"),
        ACTIVE("本机加密设备已登记。"),
        PENDING("本机加密设备等待审批。"),
        REVOKED("本机加密设备已撤销。"),
    }
}

/** Authenticated device registration for one business account. Runs on the IO dispatcher. */
internal class NativeE2EEController(
    context: Context,
    baseURL: String,
    private val userId: String,
    private val sessionToken: () -> String,
    private val sendRequest: (String, String, JsonObject?, Map<String, String>) -> JsonObject,
) {
    companion object {
        private const val DEVICE_ID_KEY = "deviceId"
        private val identityLock = Any()
    }

    private val context = context.applicationContext
    private val baseScope = baseURL.trim().trimEnd('/') + "\n" + userId
    private val scope = sha256Hex(baseScope.toByteArray(Charsets.UTF_8))
    private val alias = "${context.packageName}.e2ee.identity.v1.$scope"
    // SecureSessionStore namespaces only accept lowercase letters and underscores.
    private val identityStore = SecureSessionStore(context, "mls_" + scope.take(40).map { 'a' + it.digitToInt(16) }.joinToString(""))
    private val keyStore by lazy { KeyStore.getInstance("AndroidKeyStore").apply { load(null) } }
    val supportsDataPlane: Boolean get() = BuildConfig.NATIVE_MLS_ENGINE && NativeMLSBridge.available()

    private fun request(method: String, path: String, body: JsonObject?, query: Map<String, String> = emptyMap()): JsonObject =
        sendRequest(method, path, body, query)

    private fun status(peerUserId: String? = null): NativeE2EEStatus {
        val value = try {
            request("GET", "/e2ee/pilot", null, peerUserId?.let { mapOf("peerUserId" to it) }.orEmpty())
        } catch (error: APIException) {
            if (error.httpStatus != 404) throw error
            return NativeE2EEStatus(false, false, false)
        }
        return NativeE2EEStatus(value.bool("enrolled"), value.bool("deviceReady"), value.bool("conversations"))
    }

    fun eligibleForText(resolvePeer: () -> String): String? {
        if (!status().conversations) return null
        return resolvePeer().takeIf { it.isNotBlank() && it != userId && status(it).conversations }
    }

    fun waitForActive(conversationId: String, peerUserId: String) {
        val record = sessionStore.load("$baseScope\n$conversationId\n$peerUserId")
            ?: throw NativeE2EEException("本机加密会话不可用")
        val deadline = android.os.SystemClock.elapsedRealtime() + 15_000
        do {
            val detail = request("GET", "/e2ee/conversations/proposals/detail", null,
                mapOf("proposalId" to record.string("proposalId")))
            check(detail.string("conversationId") == conversationId && detail.string("transcriptHash") == record.string("transcriptHash"))
            when (detail.string("status")) {
                "active" -> return
                "pending" -> Thread.sleep(500)
                else -> throw NativeE2EEException("加密会话未激活")
            }
        } while (android.os.SystemClock.elapsedRealtime() < deadline)
        throw NativeE2EEException("等待对方确认加密会话超时，请稍后重试")
    }

    private fun identity(): NativeE2EEIdentity = synchronized(identityLock) {
        val saved = identityStore.load()
        if (saved == null && !keyStore.containsAlias(alias)) createSigningKey()
        val key = keyStore.getCertificate(alias)?.publicKey as? ECPublicKey
            ?: throw NativeE2EEException("本机加密设备身份不可用")
        val public = rawPublicKey(key)
        val encoded = Base64.getEncoder().encodeToString(public)
        val fingerprint = sha256Hex(public)
        val deviceId = if (saved != null) {
            val id = JsonParser.parseString(saved).asJsonObject.string(DEVICE_ID_KEY)
            if (runCatching { UUID.fromString(id).toString() }.getOrNull() != id) {
                throw NativeE2EEException("本机加密设备身份不可用")
            }
            id
        } else UUID.randomUUID().toString().also {
                identityStore.save(JsonObject().apply { addProperty(DEVICE_ID_KEY, it) }.toString())
            }
        NativeE2EEIdentity(deviceId, encoded, fingerprint)
    }

    @Synchronized fun deviceSetup(register: Boolean): NativeE2EEDeviceSetup? {
        val status = status()
        if (!status.enrolled) return null
        val identity = identity()
        val directory = request("GET", "/e2ee/devices", null, mapOf("deviceId" to identity.deviceId))
        val existing = directory.getAsJsonArray("devices")?.firstOrNull { it.asJsonObject.string("deviceId") == identity.deviceId }
        val state = if (existing != null) {
            val device = existing.asJsonObject
            require(device.string("publicKey") == identity.publicKey) { "本机加密设备公钥不匹配" }
            when (device.string("status")) {
                "active" -> NativeE2EEDeviceSetup.State.ACTIVE
                "pending" -> NativeE2EEDeviceSetup.State.PENDING
                "revoked" -> NativeE2EEDeviceSetup.State.REVOKED
                else -> throw NativeE2EEException("本机设备状态无效")
            }
        } else when {
            !status.deviceReady -> NativeE2EEDeviceSetup.State.AWAITING_FINGERPRINT
            !register -> NativeE2EEDeviceSetup.State.READY
            else -> registerDevice(identity)
        }
        if (state == NativeE2EEDeviceSetup.State.ACTIVE && status.conversations && supportsDataPlane) {
            publishDevicePackage(identity)
        }
        return NativeE2EEDeviceSetup(identity.fingerprint, state)
    }

    private fun registerDevice(identity: NativeE2EEIdentity): NativeE2EEDeviceSetup.State {
        val challenge = request("POST", "/e2ee/devices/challenges", JsonObject().apply {
            addProperty("action", "register")
            addProperty("deviceId", identity.deviceId)
            addProperty("publicKey", identity.publicKey)
        })
        val payload = Base64.getDecoder().decode(challenge.string("signingPayload"))
        val intent = JsonParser.parseString(payload.toString(Charsets.UTF_8)).asJsonObject
        val expiry = runCatching { Instant.parse(intent.string("expiresAt")) }.getOrNull()
        if (!(intent.string("domain") == "im-app:e2ee:device-intent:v1" && intent.string("userId") == userId &&
            intent.string("action") == "register" && intent.string("deviceId") == identity.deviceId &&
            intent.string("actorDeviceId").isEmpty() && intent.string("publicKey") == identity.publicKey &&
            intent.string("challengeId") == challenge.string("challengeId") &&
            intent.string("newStatus") in setOf("active", "pending") && expiry?.isAfter(Instant.now()) == true)) {
            throw NativeE2EEException("加密设备登记验证失败")
        }
        val signature = signP1363(payload)
        request("POST", "/e2ee/devices/register", JsonObject().apply {
            addProperty("challengeToken", challenge.string("challengeToken"))
            addProperty("signature", Base64.getEncoder().encodeToString(signature))
        })
        return if (intent.string("newStatus") == "active") NativeE2EEDeviceSetup.State.ACTIVE else NativeE2EEDeviceSetup.State.PENDING
    }

    fun requireDataPlane() {
        if (!supportsDataPlane) throw NativeE2EEException("当前 Android 原生版本尚未开放加密聊天")
    }

    private fun deviceScope(device: NativeE2EEIdentity) = "$baseScope\nmls-device-v2\n${device.deviceId}"

    private fun publishDevicePackage(device: NativeE2EEIdentity) {
        val scope = deviceScope(device)
        val key = "$scope\npublication"
        val record = sessionStore.load(key) ?: JsonObject()
        val now = Instant.now().epochSecond
        val checkedAt = record.get("checkedAt")?.asLong ?: 0L
        if ((record.get("blockedUntil")?.asLong ?: 0L) > now) return
        val known = record.get("available")?.asInt ?: 0
        if (checkedAt > now - (if (known >= 4) 3600 else 60)) return
        var available = known
        var blockedUntil = 0L
        for (step in 1..4) {
            if (step > 1 && available >= 4) break
            val expiry = now + 6 * 24 * 60 * 60
            val value = advance(scope, device, JsonObject(), JsonObject().apply { addProperty("action", "generate_key_package") }).string("key_package")
            val bytes = Base64.getDecoder().decode(value)
            check(bytes.size in 1..8192) { "加密设备密钥包无效" }
            val digest = sha256Hex(bytes)
            val signature = signP1363("[\"im-app:e2ee:mls-package-upload:v1\",\"$userId\",\"${device.deviceId}\",\"$digest\",\"$expiry\"]".toByteArray())
            try {
                val uploaded = request("POST", "/e2ee/key-packages/upload", JsonObject().apply {
                    addProperty("deviceId", device.deviceId); addProperty("keyPackage", value); addProperty("expiresAt", expiry)
                    addProperty("signature", Base64.getEncoder().encodeToString(signature))
                })
                available = uploaded.get("available")?.asInt ?: (available + 1)
            } catch (error: APIException) {
                if (error.httpStatus != 429) throw error
                blockedUntil = now + 15 * 60
                break
            }
        }
        record.addProperty("available", available)
        record.addProperty("checkedAt", now)
        record.addProperty("blockedUntil", blockedUntil)
        sessionStore.save(key, record)
    }

    /** Returns a custom-message envelope, or a Welcome envelope on first use. */
    fun prepareOutgoingText(text: String, conversationId: String, peerUserId: String, messageId: String): JsonObject {
        if (userId > peerUserId) waitForPeerGroup(conversationId, peerUserId)
        var last: NativeE2EEException? = null
        repeat(4) { attempt ->
            try {
                return prepareOutgoingOnce(text, conversationId, peerUserId, messageId)
            } catch (error: NativeE2EEException) {
                if (error.message != "对方正在建立加密会话，请稍后重试" || attempt == 3) throw error
                last = error
                Thread.sleep(800)
                if (userId > peerUserId) waitForPeerGroup(conversationId, peerUserId)
            }
        }
        throw last ?: NativeE2EEException("对方正在建立加密会话，请稍后重试")
    }

    private fun waitForPeerGroup(conversationId: String, peerUserId: String) {
        val deadline = android.os.SystemClock.elapsedRealtime() + 3_000
        while (android.os.SystemClock.elapsedRealtime() < deadline) {
            val ready = synchronized(this) {
                sessionStore.load("$baseScope\n$conversationId\n$peerUserId")?.string("groupId")?.isNotBlank() == true
            }
            if (ready) return
            Thread.sleep(300)
        }
    }

    @Synchronized private fun prepareOutgoingOnce(text: String, conversationId: String, peerUserId: String, messageId: String): JsonObject {
        requireDataPlane()
        val pilot = status(peerUserId)
        check(pilot.enrolled && pilot.conversations) { "当前账号未开放端到端加密试点" }
        val device = identity()
        check(deviceSetup(true)?.state == NativeE2EEDeviceSetup.State.ACTIVE) { "本机加密设备未激活" }
        val scope = "$baseScope\n$conversationId"
        val key = "$scope\n$peerUserId"
        val record = sessionStore.load(key) ?: JsonObject()
        if (record.string("groupId").isBlank()) {
            val peer = claimPeerPackage(peerUserId, device)
            val create = advance(scope, device, record, JsonObject().apply {
                addProperty("action", "create"); addProperty("conversation", conversationId); addProperty("key_package", peer.keyPackage)
                addProperty("peer_identity", "$peerUserId:${peer.deviceId}"); addProperty("expires_at", peer.expiresAt)
            })
            val groupId = create.string("group_id"); val welcome = create.string("welcome")
            check(groupId.isNotBlank() && welcome.isNotBlank())
            val transcript = transcriptHash(conversationId, groupId, peerUserId, device.deviceId, peer.deviceId)
            val proposal = try {
                request("POST", "/e2ee/conversations/proposals", JsonObject().apply { addProperty("deviceId", device.deviceId); addProperty("peerUserId", peerUserId); addProperty("transcriptHash", transcript) })
            } catch (error: APIException) {
                if (error.httpStatus == 409) throw NativeE2EEException("对方正在建立加密会话，请稍后重试")
                throw error
            }
            val proposalId = proposal.string("proposalId"); val policyRevision = proposal.get("policyRevision").asLong
            val detail = request("GET", "/e2ee/conversations/proposals/detail", null, mapOf("proposalId" to proposalId))
            val payload = Base64.getDecoder().decode(detail.string("signingPayload"))
            check(detail.string("status") == "pending" && detail.string("transcriptHash") == transcript)
            request("POST", "/e2ee/conversations/proposals/sign", JsonObject().apply { addProperty("proposalId", proposalId); addProperty("deviceId", device.deviceId); addProperty("signature", Base64.getEncoder().encodeToString(signP1363(payload))) })
            advance(scope, device, record, JsonObject().apply { addProperty("action", "bind_group"); addProperty("conversation", conversationId); addProperty("group_id", groupId); addProperty("transcript_hash", transcript); addProperty("policy_revision", policyRevision) })
            record.addProperty("groupId", groupId); record.addProperty("proposalId", proposalId); record.addProperty("transcriptHash", transcript); record.addProperty("policyRevision", policyRevision); record.addProperty("peerDeviceId", peer.deviceId); record.addProperty("welcome", welcome)
            sessionStore.save(key, record)
            return JsonObject().apply { addProperty("businessKey", "e2ee_welcome"); addProperty("version", 1); addProperty("conversationId", conversationId); addProperty("peerUserId", peerUserId); addProperty("senderDeviceId", device.deviceId); addProperty("proposalId", proposalId); addProperty("transcriptHash", transcript); addProperty("policyRevision", policyRevision); addProperty("groupId", groupId); addProperty("welcome", welcome) }
        }
        val detail = request("GET", "/e2ee/conversations/proposals/detail", null, mapOf("proposalId" to record.string("proposalId")))
        check(detail.string("transcriptHash") == record.string("transcriptHash"))
        if (detail.string("status") != "active") {
            return JsonObject().apply {
                addProperty("businessKey", "e2ee_welcome"); addProperty("version", 1); addProperty("conversationId", conversationId)
                addProperty("peerUserId", peerUserId); addProperty("senderDeviceId", device.deviceId); addProperty("proposalId", record.string("proposalId"))
                addProperty("transcriptHash", record.string("transcriptHash")); addProperty("policyRevision", record.get("policyRevision").asLong)
                addProperty("groupId", record.string("groupId")); addProperty("welcome", record.string("welcome"))
            }
        }
        val result = advance(scope, device, record, JsonObject().apply { addProperty("action", "send"); addProperty("conversation", conversationId); addProperty("group_id", record.string("groupId")); addProperty("message", messageId); addProperty("transcript_hash", record.string("transcriptHash")); addProperty("policy_revision", detail.get("policyRevision").asLong); addProperty("text", text) })
        record.addProperty("policyRevision", detail.get("policyRevision").asLong); sessionStore.save(key, record)
        rememberPlaintext(messageId, text)
        return JsonObject().apply { addProperty("businessKey", "e2ee_message"); addProperty("version", 1); addProperty("conversationId", conversationId); addProperty("messageId", messageId); addProperty("senderDeviceId", device.deviceId); addProperty("transcriptHash", record.string("transcriptHash")); addProperty("policyRevision", detail.get("policyRevision").asLong); addProperty("protocolMessage", result.string("ciphertext")) }
    }

    /** Returns authenticated plaintext, or null when the envelope is a Welcome control. */
    @Synchronized fun resolveIncoming(serialized: String, conversationId: String, messageId: String, senderUserId: String): String? {
        val envelope = runCatching { JsonParser.parseString(serialized).asJsonObject }.getOrNull() ?: throw NativeE2EEException("加密消息格式无效")
        val businessKey = envelope.string("businessKey")
        check(businessKey == "e2ee_welcome" || businessKey == "e2ee_message") { "加密消息类型无效" }
        check(envelope.string("conversationId") == conversationId && envelope.get("version")?.asInt == 1) { "加密消息会话不匹配" }
        val device = identity()
        val scope = baseScope + "\n" + conversationId
        val key = "$scope\n$senderUserId"
        val record = sessionStore.load(key) ?: JsonObject()
        if (businessKey == "e2ee_welcome") {
            check(envelope.string("peerUserId") == userId && envelope.string("senderDeviceId").isNotBlank())
            val groupId = envelope.string("groupId"); val proposalId = envelope.string("proposalId"); val welcome = envelope.string("welcome")
            check(groupId.isNotBlank() && proposalId.isNotBlank() && welcome.isNotBlank())
            if (record.string("groupId").isNotBlank()) {
                check(record.string("groupId") == groupId && record.string("proposalId") == proposalId)
                return null
            }
            val detail = request("GET", "/e2ee/conversations/proposals/detail", null, mapOf("proposalId" to proposalId))
            check(detail.string("conversationId") == conversationId && detail.string("peerUserId") == senderUserId && detail.string("transcriptHash") == envelope.string("transcriptHash"))
            advance(scope, device, record, JsonObject().apply {
                addProperty("action", "join"); addProperty("conversation", conversationId); addProperty("welcome", welcome); addProperty("group_id", groupId)
                addProperty("peer_identity", "$senderUserId:${envelope.string("senderDeviceId")}"); addProperty("transcript_hash", envelope.string("transcriptHash")); addProperty("policy_revision", envelope.get("policyRevision").asLong)
            })
            record.addProperty("groupId", groupId); record.addProperty("proposalId", proposalId); record.addProperty("transcriptHash", envelope.string("transcriptHash")); record.addProperty("policyRevision", envelope.get("policyRevision").asLong); record.addProperty("peerDeviceId", envelope.string("senderDeviceId")); record.addProperty("welcome", welcome)
            if (detail.string("status") == "pending") request("POST", "/e2ee/conversations/proposals/sign", JsonObject().apply { addProperty("proposalId", proposalId); addProperty("deviceId", device.deviceId); addProperty("signature", Base64.getEncoder().encodeToString(signP1363(Base64.getDecoder().decode(detail.string("signingPayload"))))) })
            sessionStore.save(key, record)
            return null
        }
        check(envelope.string("messageId") == messageId && envelope.string("senderDeviceId").isNotBlank() && envelope.string("protocolMessage").isNotBlank())
        check(record.string("groupId").isNotBlank() && record.string("transcriptHash") == envelope.string("transcriptHash") && record.get("policyRevision").asLong == envelope.get("policyRevision").asLong)
        val seen = record.getAsJsonObject("seen")
        seen?.get(messageId)?.asString?.let { return it }
        val result = advance(scope, device, record, JsonObject().apply {
            addProperty("action", "receive"); addProperty("conversation", conversationId); addProperty("group_id", record.string("groupId")); addProperty("message", messageId)
            addProperty("transcript_hash", envelope.string("transcriptHash")); addProperty("policy_revision", envelope.get("policyRevision").asLong); addProperty("sender", "$senderUserId:${envelope.string("senderDeviceId")}"); addProperty("ciphertext", envelope.string("protocolMessage"))
        })
        val text = result.string("text")
        check(text.isNotBlank())
        record.add("seen", (seen ?: JsonObject()).apply { addProperty(messageId, text) }); sessionStore.save(key, record)
        rememberPlaintext(messageId, text)
        return text
    }

    @Synchronized fun cachedPlaintext(messageId: String): String? {
        if (messageId.isBlank()) return null
        return sessionStore.load("$baseScope\noutgoing-plaintext")?.get(messageId)?.takeIf { it.isJsonPrimitive }?.asString?.takeIf { it.isNotBlank() }
    }

    private fun rememberPlaintext(messageId: String, text: String) {
        if (messageId.isBlank() || text.isBlank()) return
        val key = "$baseScope\noutgoing-plaintext"
        val root = sessionStore.load(key) ?: JsonObject()
        root.addProperty(messageId, text)
        val names = root.entrySet().map { it.key }.sorted()
        if (names.size > 500) names.take(names.size - 500).forEach(root::remove)
        sessionStore.save(key, root)
    }

    private val sessionStore = SecureSessionStore(context, "e_sessions")

    private data class Claimed(val deviceId: String, val publicKey: String, val fingerprint: String, val keyPackage: String, val expiresAt: Long)
    private fun claimPeerPackage(peerUserId: String, device: NativeE2EEIdentity): Claimed {
        val directory = request("GET", "/e2ee/peer-devices", null, mapOf("userId" to peerUserId))
        val peer = directory.getAsJsonArray("devices").firstOrNull { it.asJsonObject.string("status") == "active" }?.asJsonObject ?: error("对方没有可用的加密设备")
        val requestId = UUID.randomUUID().toString(); val expires = System.currentTimeMillis() / 1000 + 240
        val payload = "[\"im-app:e2ee:mls-package-claim:v1\",\"$userId\",\"${sessionId()}\",\"${device.deviceId}\",\"$peerUserId\",\"${peer.string("deviceId")}\",\"${peer.string("fingerprint")}\",\"$requestId\",\"$expires\"]".toByteArray()
        val claimed = request("POST", "/e2ee/key-packages/claim", JsonObject().apply { addProperty("deviceId", device.deviceId); addProperty("peerUserId", peerUserId); addProperty("peerDeviceId", peer.string("deviceId")); addProperty("peerKeyFingerprint", peer.string("fingerprint")); addProperty("requestId", requestId); addProperty("proofExpiresAt", expires); addProperty("signature", Base64.getEncoder().encodeToString(signP1363(payload))) })
        val packageBytes = runCatching { Base64.getDecoder().decode(claimed.string("keyPackage")) }.getOrNull()
            ?: throw NativeE2EEException("密钥包签名、归属或有效期无效")
        val publicBytes = runCatching { Base64.getDecoder().decode(claimed.string("devicePublicKey")) }.getOrNull()
            ?: throw NativeE2EEException("密钥包签名、归属或有效期无效")
        val signatureBytes = runCatching { Base64.getDecoder().decode(claimed.string("signature")) }.getOrNull()
            ?: throw NativeE2EEException("密钥包签名、归属或有效期无效")
        val expiresAt = claimed.get("expiresAt")?.asLong ?: 0L
        check(claimed.string("userId") == peerUserId && claimed.string("deviceId") == peer.string("deviceId") && claimed.string("devicePublicKey") == peer.string("publicKey"))
        check(expiresAt > System.currentTimeMillis() / 1000)
        check(packageBytes.size in 1..8192 && publicBytes.size == 65 && publicBytes[0] == 4.toByte() && signatureBytes.size == 64)
        val uploadPayload = "[\"im-app:e2ee:mls-package-upload:v1\",\"$peerUserId\",\"${peer.string("deviceId")}\",\"${sha256Hex(packageBytes)}\",\"$expiresAt\"]".toByteArray()
        check(verifyP1363(publicBytes, uploadPayload, signatureBytes)) { "密钥包签名、归属或有效期无效" }
        return Claimed(peer.string("deviceId"), peer.string("publicKey"), peer.string("fingerprint"), claimed.string("keyPackage"), expiresAt)
    }

    private fun advance(scope: String, device: NativeE2EEIdentity, record: JsonObject, command: JsonObject): JsonObject {
        val previous = record.string("operation").takeIf(String::isNotBlank)?.let(UUID::fromString)
        val bytes = command.toString().toByteArray()
        val identity = "$userId:${device.deviceId}"
        val operation = if (command.string("action") == "generate_key_package") UUID.randomUUID()
            else UUID.nameUUIDFromBytes((scope + "\n" + command.toString()).toByteArray())
        val reply = if (previous == null) {
            NativeMLS(context, deviceScope(device), identity).updateDevice(operation, bytes)
        } else {
            NativeMLS(context, scope, identity).advance(operation, previous, bytes).also {
                record.addProperty("operation", operation.toString())
            }
        }
        return JsonParser.parseString(reply.toString(Charsets.UTF_8)).asJsonObject
    }

    private fun transcriptHash(conversation: String, group: String, peer: String, device: String, peerDevice: String): String = sha256Hex("{\"conversationId\":\"$conversation\",\"groupId\":\"$group\",\"userId\":\"$userId\",\"peerUserId\":\"$peer\",\"deviceId\":\"$device\",\"peerDeviceId\":\"$peerDevice\"}".toByteArray())
    private fun sessionId(): String = runCatching {
        val part = sessionToken().split('.')[1]
        val payload = Base64.getUrlDecoder().decode(part)
        JsonParser.parseString(String(payload, Charsets.UTF_8)).asJsonObject.let { it.string("jti").ifBlank { it.string("id") } }
    }.getOrDefault("")

    private fun SecureSessionStore.load(key: String): JsonObject? {
        val root = load()?.let { runCatching { JsonParser.parseString(it).asJsonObject }.getOrNull() } ?: return null
        return root.getAsJsonObject(key)?.deepCopy()
    }

    private fun SecureSessionStore.save(key: String, value: JsonObject) {
        val root = load()?.let { runCatching { JsonParser.parseString(it).asJsonObject }.getOrNull() } ?: JsonObject()
        root.add(key, value.deepCopy())
        save(root.toString())
    }

    private fun createSigningKey() {
        val generator = KeyPairGenerator.getInstance(KeyProperties.KEY_ALGORITHM_EC, "AndroidKeyStore")
        generator.initialize(KeyGenParameterSpec.Builder(alias, KeyProperties.PURPOSE_SIGN)
            .setDigests(KeyProperties.DIGEST_SHA256)
            .setAlgorithmParameterSpec(ECGenParameterSpec("secp256r1"))
            .setUserAuthenticationRequired(false)
            .build())
        generator.generateKeyPair()
    }

    private fun verifyP1363(publicRaw: ByteArray, payload: ByteArray, signature: ByteArray): Boolean = runCatching {
        val params = (keyStore.getCertificate(alias).publicKey as ECPublicKey).params
        val point = java.security.spec.ECPoint(
            java.math.BigInteger(1, publicRaw.copyOfRange(1, 33)),
            java.math.BigInteger(1, publicRaw.copyOfRange(33, 65)),
        )
        val key = java.security.KeyFactory.getInstance("EC").generatePublic(java.security.spec.ECPublicKeySpec(point, params))
        val verifier = Signature.getInstance("SHA256withECDSA")
        verifier.initVerify(key)
        verifier.update(payload)
        verifier.verify(p1363ToDer(signature))
    }.getOrDefault(false)

    private fun p1363ToDer(raw: ByteArray): ByteArray {
        require(raw.size == 64)
        fun integer(value: ByteArray): ByteArray {
            var body = value.dropWhile { it == 0.toByte() }.toByteArray()
            if (body.isEmpty()) body = byteArrayOf(0)
            if (body[0] < 0) body = byteArrayOf(0) + body
            return byteArrayOf(0x02, body.size.toByte()) + body
        }
        val body = integer(raw.copyOfRange(0, 32)) + integer(raw.copyOfRange(32, 64))
        require(body.size < 128)
        return byteArrayOf(0x30, body.size.toByte()) + body
    }

    private fun signP1363(payload: ByteArray): ByteArray {
        val signature = Signature.getInstance("SHA256withECDSA")
        val key = keyStore.getKey(alias, null) as? PrivateKey ?: throw NativeE2EEException("本机加密设备身份不可用")
        signature.initSign(key)
        signature.update(payload)
        return derToP1363(signature.sign())
    }

    private fun rawPublicKey(key: ECPublicKey): ByteArray {
        fun fixed(value: java.math.BigInteger): ByteArray = value.toByteArray().let { bytes ->
            if (bytes.size == 32) bytes else if (bytes.size == 33 && bytes[0].toInt() == 0) bytes.copyOfRange(1, 33)
            else ByteArray(32 - bytes.size) + bytes
        }
        return byteArrayOf(4) + fixed(key.w.affineX) + fixed(key.w.affineY)
    }

    private fun derToP1363(der: ByteArray): ByteArray {
        require(der.size >= 6 && der[0] == 0x30.toByte())
        var index = 2
        fun integer(): ByteArray {
            require(der[index++] == 0x02.toByte())
            val length = der[index++].toInt()
            return der.copyOfRange(index, index + length).also { index += length }
        }
        fun normalize(value: ByteArray): ByteArray {
            val trimmed = value.dropWhile { it == 0.toByte() }.toByteArray()
            return if (trimmed.size >= 32) trimmed.copyOfRange(trimmed.size - 32, trimmed.size) else ByteArray(32 - trimmed.size) + trimmed
        }
        return normalize(integer()) + normalize(integer())
    }

    private fun sha256Hex(value: ByteArray): String = MessageDigest.getInstance("SHA-256")
        .digest(value).joinToString("") { "%02x".format(it) }
}

private fun JsonObject.string(key: String): String = get(key)?.takeIf { it.isJsonPrimitive }?.asString ?: ""
private fun JsonObject.bool(key: String): Boolean = get(key)?.takeIf { it.isJsonPrimitive }?.asBoolean ?: false
private fun com.google.gson.JsonArray.firstOrNull(predicate: (com.google.gson.JsonElement) -> Boolean): com.google.gson.JsonElement? =
    asList().firstOrNull(predicate)
