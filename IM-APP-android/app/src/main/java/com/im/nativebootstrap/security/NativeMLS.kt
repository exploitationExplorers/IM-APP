package com.im.nativebootstrap.security

import android.content.Context
import android.security.keystore.KeyGenParameterSpec
import android.security.keystore.KeyProperties
import android.util.AtomicFile
import com.google.gson.JsonObject
import com.google.gson.JsonParser
import java.io.File
import java.io.FileNotFoundException
import java.security.KeyStore
import java.security.MessageDigest
import java.util.Base64
import java.util.UUID
import javax.crypto.Cipher
import javax.crypto.KeyGenerator
import javax.crypto.SecretKey
import javax.crypto.spec.GCMParameterSpec

/** One serialized operation at a time. The caller must reconcile before advancing again. */
internal class NativeMLS(context: Context, scope: String, private val identity: String) {
    private val scopeHash = sha256(scope.toByteArray()).joinToString("") { "%02x".format(it) }
    private val record = AtomicFile(File(context.noBackupFilesDir, "mls-v1-$scopeHash.enc"))
    private val keyAlias = "${context.packageName}.mls.v1"
    private val binding = "$keyAlias\n$scopeHash\n$identity".toByteArray()

    init {
        require(scope.isNotEmpty() && scope.toByteArray().size <= 2048)
        require(identity.isNotEmpty() && identity.toByteArray().size <= 128)
    }

    /** Writes the next MLS state and reply together before exposing the reply. */
    fun advance(operation: UUID, previousOperation: UUID?, command: ByteArray?): ByteArray =
        update(operation, previousOperation, command, deviceScoped = false)

    fun updateDevice(operation: UUID, command: ByteArray): ByteArray =
        update(operation, null, command, deviceScoped = true)

    private fun update(operation: UUID, previousOperation: UUID?, command: ByteArray?, deviceScoped: Boolean): ByteArray = synchronized(lock) {
        require(command == null || command.size in 1..MAX_REPLY_BYTES)
        val prior = load()
        val commandHash = encode(sha256(command ?: byteArrayOf()))
        if (prior?.string("operation") == operation.toString()) {
            require(prior.string("commandHash") == commandHash) { "加密操作标识重复" }
            return@synchronized decode(prior.string("reply"))
        }
        require(deviceScoped || (prior?.string("operation") == previousOperation?.toString() && (prior == null) == (command == null))) {
            "请先核对上一笔加密操作的结果"
        }
        NativeMLSBridge.load()
        val identityBytes = identity.toByteArray()
        val state = if (deviceScoped && prior == null) {
            val seed = NativeMLSBridge.execute(identityBytes, byteArrayOf(), byteArrayOf())
                ?: throw NativeE2EEException("无法初始化加密设备")
            require(seed.size == 2)
            seed[1].fill(0)
            seed[0]
        } else prior?.let { decode(it.string("state")) } ?: byteArrayOf()
        val response = try {
            NativeMLSBridge.execute(identityBytes, state, command ?: byteArrayOf())
        } finally {
            state.fill(0)
        } ?: throw NativeE2EEException("无法处理这条加密消息")
        require(response.size == 2)
        val nextState = response[0]
        val reply = response[1]
        try {
            require(nextState.size in 1..MAX_STATE_BYTES && reply.size in 1..MAX_REPLY_BYTES)
            val next = JsonObject().apply {
                addProperty("state", encode(nextState))
                addProperty("reply", encode(reply))
                addProperty("operation", operation.toString())
                addProperty("commandHash", commandHash)
            }
            save(next)
            reply
        } catch (error: Exception) {
            reply.fill(0)
            throw error
        } finally {
            nextState.fill(0)
        }
    }

    private fun load(): JsonObject? {
        val sealed = try {
            record.openRead().use { input ->
                val output = java.io.ByteArrayOutputStream()
                val chunk = ByteArray(4096)
                while (true) {
                    val count = input.read(chunk)
                    if (count < 0) break
                    require(output.size() + count <= MAX_FILE_BYTES) { "加密状态文件超出限制" }
                    output.write(chunk, 0, count)
                }
                output.toByteArray()
            }
        } catch (error: FileNotFoundException) {
            if (record.baseFile.exists()) throw error
            return null
        }
        require(sealed.size >= IV_BYTES + 16) { "加密状态文件不完整" }
        val cipher = Cipher.getInstance("AES/GCM/NoPadding")
        cipher.init(Cipher.DECRYPT_MODE, key(create = false), GCMParameterSpec(128, sealed, 0, IV_BYTES))
        cipher.updateAAD(binding)
        val plain = cipher.doFinal(sealed, IV_BYTES, sealed.size - IV_BYTES)
        return try {
            JsonParser.parseString(plain.toString(Charsets.UTF_8)).asJsonObject
        } finally {
            plain.fill(0)
        }
    }

    private fun save(next: JsonObject) {
        val cipher = Cipher.getInstance("AES/GCM/NoPadding")
        cipher.init(Cipher.ENCRYPT_MODE, key(create = true))
        cipher.updateAAD(binding)
        val plain = next.toString().toByteArray()
        val sealed = try {
            require(plain.size + IV_BYTES + 16 <= MAX_FILE_BYTES)
            cipher.doFinal(plain)
        } finally {
            plain.fill(0)
        }
        require(cipher.iv.size == IV_BYTES)
        val stream = record.startWrite()
        try {
            stream.write(cipher.iv)
            stream.write(sealed)
            stream.fd.sync()
            record.finishWrite(stream)
        } catch (error: Exception) {
            record.failWrite(stream)
            throw error
        }
    }

    private fun key(create: Boolean): SecretKey {
        val store = KeyStore.getInstance("AndroidKeyStore").apply { load(null) }
        val saved = store.getKey(keyAlias, null)
        if (saved is SecretKey) return saved
        check(saved == null && create && !store.containsAlias(keyAlias)) { "本机加密存储密钥不可用" }
        return KeyGenerator.getInstance(KeyProperties.KEY_ALGORITHM_AES, "AndroidKeyStore").apply {
            init(KeyGenParameterSpec.Builder(keyAlias, KeyProperties.PURPOSE_ENCRYPT or KeyProperties.PURPOSE_DECRYPT)
                .setBlockModes(KeyProperties.BLOCK_MODE_GCM)
                .setEncryptionPaddings(KeyProperties.ENCRYPTION_PADDING_NONE)
                .setRandomizedEncryptionRequired(true)
                .setKeySize(256)
                .build())
        }.generateKey()
    }

    private fun JsonObject.string(name: String): String = get(name).asString

    companion object {
        private val lock = Any()
        private const val IV_BYTES = 12
        private const val MAX_STATE_BYTES = 2 * 1024 * 1024
        private const val MAX_REPLY_BYTES = 64 * 1024
        private const val MAX_FILE_BYTES = 2 * (MAX_STATE_BYTES + MAX_REPLY_BYTES)

        private fun encode(bytes: ByteArray): String = Base64.getEncoder().encodeToString(bytes)
        private fun decode(value: String): ByteArray = Base64.getDecoder().decode(value)
        private fun sha256(bytes: ByteArray): ByteArray = MessageDigest.getInstance("SHA-256").digest(bytes)
    }
}
