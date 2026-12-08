package com.im.nativebootstrap.security

import android.app.Activity
import android.app.Instrumentation
import android.os.Bundle
import com.google.gson.JsonArray
import com.google.gson.JsonObject
import java.io.File
import java.math.BigInteger
import java.security.AlgorithmParameters
import java.security.KeyFactory
import java.security.MessageDigest
import java.security.Signature
import java.security.spec.ECGenParameterSpec
import java.security.spec.ECParameterSpec
import java.security.spec.ECPoint
import java.security.spec.ECPublicKeySpec
import java.time.Instant
import java.util.Base64
import java.util.UUID

/** No login or network. Verifies the packaged JNI library and AndroidKeyStore together. */
class NativeMLSInstrumentation : Instrumentation() {
    override fun onCreate(arguments: Bundle?) {
        super.onCreate(arguments)
        start()
    }

    override fun onStart() {
        val result = Bundle()
        val scope = "mls-instrumentation:${UUID.randomUUID()}"
        val identity = "mls-local-fixture"
        val firstOperation = UUID.randomUUID()
        val scopeHash = MessageDigest.getInstance("SHA-256").digest(scope.toByteArray()).joinToString("") { "%02x".format(it) }
        val file = File(targetContext.noBackupFilesDir, "mls-v1-$scopeHash.enc")
        val status = try {
            val first = NativeMLS(targetContext, scope, identity).advance(firstOperation, null, null)
            check(first.toString(Charsets.UTF_8).contains("key_package"))
            val disk = file.readBytes()
            check(!disk.toString(Charsets.UTF_8).contains("key_package"))
            val restored = NativeMLS(targetContext, scope, identity).advance(firstOperation, null, null)
            check(first.contentEquals(restored))
            check(runCatching { NativeMLS(targetContext, scope, "another-fixture").advance(firstOperation, null, null) }.isFailure)
            check(runCatching { NativeMLS(targetContext, scope, identity).advance(UUID.randomUUID(), null, null) }.isFailure)
            check(file.readBytes().contentEquals(disk))
            disk[disk.lastIndex] = (disk.last().toInt() xor 1).toByte()
            file.writeBytes(disk)
            check(runCatching { NativeMLS(targetContext, scope, identity).advance(firstOperation, null, null) }.isFailure)
            check(file.readBytes().contentEquals(disk))
            verifyDeviceRegistration()
            result.putString("mls", "passed: JNI, AndroidKeyStore, operation reconciliation, scope binding, tamper rejection, device challenge signature, revoked device")
            Activity.RESULT_OK
        } catch (error: Exception) {
            result.putString("mls", "failed: ${error.javaClass.simpleName}: ${error.message}")
            Activity.RESULT_CANCELED
        } catch (error: UnsatisfiedLinkError) {
            result.putString("mls", "failed: ${error.javaClass.simpleName}")
            Activity.RESULT_CANCELED
        } finally {
            file.delete()
        }
        finish(status, result)
    }

    private fun verifyDeviceRegistration() {
        val account = UUID.randomUUID().toString()
        val challengeId = UUID.randomUUID().toString()
        var enrolled = false
        var allowed = false
        var registered: JsonObject? = null
        var intent: ByteArray? = null
        var rawKey: ByteArray? = null
        val controller = NativeE2EEController(targetContext, "https://fixture.invalid/api/v1", account, { "fixture-token" }) { method, path, body, query ->
            when (path) {
                "/e2ee/pilot" -> JsonObject().apply {
                    check(method == "GET")
                    addProperty("enrolled", enrolled)
                    addProperty("deviceReady", allowed)
                    addProperty("conversations", false)
                }
                "/e2ee/devices" -> JsonObject().apply {
                    check(method == "GET" && enrolled && query.keys == setOf("deviceId"))
                    registered?.let { check(query["deviceId"] == it.get("deviceId").asString) }
                    add("devices", JsonArray().apply { registered?.let(::add) })
                }
                "/e2ee/devices/challenges" -> {
                    check(method == "POST" && allowed && body != null)
                    val deviceId = body.get("deviceId").asString
                    val publicKey = body.get("publicKey").asString
                    check(body.get("action").asString == "register")
                    rawKey = Base64.getDecoder().decode(publicKey)
                    val payload = JsonObject().apply {
                        addProperty("domain", "im-app:e2ee:device-intent:v1")
                        addProperty("userId", account)
                        addProperty("action", "register")
                        addProperty("deviceId", deviceId)
                        addProperty("actorDeviceId", "")
                        addProperty("publicKey", publicKey)
                        addProperty("challengeId", challengeId)
                        addProperty("newStatus", "active")
                        addProperty("expiresAt", Instant.now().plusSeconds(60).toString())
                    }.toString().toByteArray()
                    intent = payload
                    registered = JsonObject().apply {
                        addProperty("deviceId", deviceId)
                        addProperty("publicKey", publicKey)
                        addProperty("status", "active")
                    }
                    JsonObject().apply {
                        addProperty("challengeId", challengeId)
                        addProperty("challengeToken", "local-fixture")
                        addProperty("signingPayload", Base64.getEncoder().encodeToString(payload))
                    }
                }
                "/e2ee/devices/register" -> {
                    check(method == "POST" && body?.get("challengeToken")?.asString == "local-fixture")
                    verifySignature(checkNotNull(rawKey), checkNotNull(intent), checkNotNull(body).get("signature").asString)
                    JsonObject().apply { addProperty("revision", 1) }
                }
                else -> error("Unexpected fixture request: $path")
            }
        }
        check(controller.deviceSetup(register = false) == null)
        enrolled = true
        val awaiting = checkNotNull(controller.deviceSetup(register = false))
        check(awaiting.state == NativeE2EEDeviceSetup.State.AWAITING_FINGERPRINT && awaiting.fingerprint.length == 64)
        allowed = true
        check(controller.deviceSetup(register = false)?.state == NativeE2EEDeviceSetup.State.READY)
        val active = checkNotNull(controller.deviceSetup(register = true))
        check(active.state == NativeE2EEDeviceSetup.State.ACTIVE && active.fingerprint == awaiting.fingerprint)
        check(controller.deviceSetup(register = false) == active)
        checkNotNull(registered).addProperty("status", "revoked")
        check(controller.deviceSetup(register = true)?.state == NativeE2EEDeviceSetup.State.REVOKED)
    }

    private fun verifySignature(rawKey: ByteArray, payload: ByteArray, encodedSignature: String) {
        check(rawKey.size == 65 && rawKey.first() == 4.toByte())
        val curve = AlgorithmParameters.getInstance("EC").apply { init(ECGenParameterSpec("secp256r1")) }
            .getParameterSpec(ECParameterSpec::class.java)
        val x = BigInteger(1, rawKey.copyOfRange(1, 33))
        val y = BigInteger(1, rawKey.copyOfRange(33, 65))
        val key = KeyFactory.getInstance("EC").generatePublic(ECPublicKeySpec(ECPoint(x, y), curve))
        val signature = Base64.getDecoder().decode(encodedSignature)
        check(signature.size == 64)
        val r = BigInteger(1, signature.copyOfRange(0, 32)).toByteArray()
        val s = BigInteger(1, signature.copyOfRange(32, 64)).toByteArray()
        val der = byteArrayOf(0x30, (4 + r.size + s.size).toByte(), 0x02, r.size.toByte()) + r + byteArrayOf(0x02, s.size.toByte()) + s
        val verifier = Signature.getInstance("SHA256withECDSA")
        verifier.initVerify(key)
        verifier.update(payload)
        check(verifier.verify(der))
    }

}
