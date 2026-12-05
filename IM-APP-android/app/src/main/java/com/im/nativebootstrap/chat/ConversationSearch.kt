package com.im.nativebootstrap.chat

import com.im.nativebootstrap.media.MessageContents

/**
 * 群内搜索不能停在本地索引。本地索引只覆盖已经落库的近消息；
 * 更早的记录要靠高级历史一页页从服务端拉下来再比对关键词。
 */
internal object ConversationSearch {
    fun matches(message: ChatMessage, keyword: String, types: Set<Int>): Boolean {
        if (message.id.isBlank() || message.status == 4) return false
        if (types.isNotEmpty() && resolvedType(message) !in types) return false
        val key = keyword.trim()
        if (key.isEmpty()) return types.isNotEmpty()
        return searchableText(message).contains(key, ignoreCase = true)
    }

    fun searchableText(message: ChatMessage): String {
        if (message.serialized.isBlank()) return listOf(message.text, message.sender).filter { it.isNotBlank() }.joinToString("\n")
        val parsed = MessageContents.parse(message.serialized, message.text)
        return listOf(parsed.text, parsed.quoteText, parsed.fileName, message.text, message.sender).filter { it.isNotBlank() }.joinToString("\n")
    }

    private val linkPattern = Regex("""(?i)(?:https?://|www\.)\S+""")
    private val audioExtensions = setOf("mp3", "m4a", "aac", "wav", "flac", "amr", "ogg", "wma", "aiff")

    fun isLink(message: ChatMessage): Boolean {
        if (resolvedType(message) !in setOf(101, 106, 114)) return false
        return linkPattern.containsMatchIn(searchableText(message))
    }

    fun isAudio(message: ChatMessage): Boolean {
        val type = resolvedType(message)
        if (type == 103) return true
        if (type != 105) return false
        val name = MessageContents.parse(message.serialized, message.text).fileName
        return name.substringAfterLast('.', "").lowercase() in audioExtensions
    }

    private fun resolvedType(message: ChatMessage): Int =
        message.contentType.takeIf { it > 0 } ?: MessageContents.parse(message.serialized, message.text).type

    data class Batch(
        val accepted: List<ChatMessage>,
        val pending: List<ChatMessage>,
        val seen: Set<String>,
        val nextCursor: String?,
        val exhausted: Boolean,
    )

    /**
     * 从一页历史里收下尚未见过的命中。游标取本页最旧一条；没有推进时视为读尽，避免反复请求同一页。
     */
    fun absorb(
        messages: List<ChatMessage>,
        keyword: String,
        types: Set<Int>,
        seen: Set<String>,
        room: Int,
        historyEnded: Boolean,
        previousCursor: String?,
        accept: (ChatMessage) -> Boolean = { true },
    ): Batch {
        val oldest = messages.minWithOrNull(compareBy<ChatMessage>({ it.time }, { it.id }))?.id
        val advanced = oldest != null && oldest != previousCursor
        val seenNext = seen.toMutableSet()
        val fresh = mutableListOf<ChatMessage>()
        for (message in messages) {
            if (message.id.isBlank() || !seenNext.add(message.id)) continue
            if (matches(message, keyword, types) && accept(message)) fresh += message
        }
        fresh.sortWith(compareByDescending<ChatMessage> { it.time }.thenByDescending { it.id })
        val limit = room.coerceAtLeast(0)
        return Batch(
            accepted = fresh.take(limit),
            pending = fresh.drop(limit),
            seen = seenNext,
            nextCursor = if (advanced) oldest else previousCursor,
            exhausted = historyEnded || messages.isEmpty() || !advanced,
        )
    }
}

internal data class ConversationSearchWalk(
    val localPage: Int = 1,
    val localDone: Boolean = false,
    val historyCursor: String? = null,
    val historyDone: Boolean = false,
    val seen: Set<String> = emptySet(),
    val pending: List<ChatMessage> = emptyList(),
)
