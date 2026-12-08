package com.im.nativebootstrap.security

import com.google.gson.JsonObject
import com.google.gson.JsonParser

/** Strict shared envelope parser. Invalid encrypted controls are fail-closed. */
internal object NativeE2EEWire {
    fun parse(serialized: String): JsonObject? = runCatching {
        JsonParser.parseString(serialized).takeIf { it.isJsonObject }?.asJsonObject
    }.getOrNull()

    fun isControl(serialized: String): Boolean {
        val value = parse(serialized) ?: return false
        return value.string("businessKey").startsWith("e2ee_")
    }

    fun valid(value: JsonObject, conversationId: String, messageId: String? = null): Boolean {
        val key = value.string("businessKey")
        val version = value.get("version")?.asInt ?: return false
        val hash = value.string("transcriptHash")
        val group = value.string("groupId")
        if (version != 1 || key !in setOf("e2ee_welcome", "e2ee_message") ||
            value.string("conversationId") != conversationId ||
            hash.length != 64 || !hash.matches(Regex("[0-9a-f]{64}")) ||
            (value.get("policyRevision")?.asLong ?: 0L) <= 0L) return false
        if (messageId != null && value.string("messageId") != messageId) return false
        return if (key == "e2ee_welcome") {
            group.isNotBlank() && value.string("peerUserId").isNotBlank() && value.string("senderDeviceId").isNotBlank() &&
                value.string("proposalId").isNotBlank() && value.string("welcome").isNotBlank() && !value.has("protocolMessage")
        } else {
            value.string("messageId").isNotBlank() && value.string("senderDeviceId").isNotBlank() && value.string("protocolMessage").isNotBlank() &&
                !value.has("proposalId") && !value.has("welcome")
        }
    }
}

private fun JsonObject.string(name: String): String = get(name)?.takeIf { it.isJsonPrimitive }?.asString.orEmpty()
