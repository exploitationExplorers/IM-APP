package com.im.nativebootstrap.chat

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class ConversationSearchTest {
    @Test fun absorbKeepsKeywordHitsSkipsRevokedAndAdvancesCursor() {
        val hit = ChatMessage("hit", "明天开会", false, 100, sender = "群主")
        val noise = ChatMessage("noise", "无关", false, 90)
        val revoked = ChatMessage("gone", "开会", false, 80, status = 4)
        val batch = ConversationSearch.absorb(listOf(hit, noise, revoked), "开会", emptySet(), emptySet(), 40, true, null)
        assertEquals(listOf("hit"), batch.accepted.map { it.id })
        assertEquals("gone", batch.nextCursor)
        assertTrue(batch.exhausted)
    }

    @Test fun fullPageStaysPendingUntilTheNextRequest() {
        val newer = ChatMessage("newer", "开会甲", false, 200)
        val older = ChatMessage("older", "开会乙", false, 100)
        val batch = ConversationSearch.absorb(listOf(newer, older), "开会", emptySet(), emptySet(), 1, false, null)
        assertEquals(listOf("newer"), batch.accepted.map { it.id })
        assertEquals(listOf("older"), batch.pending.map { it.id })
        assertEquals("older", batch.nextCursor)
        assertFalse(batch.exhausted)
    }

    @Test fun repeatedCursorStopsTheWalk() {
        val stuck = ChatMessage("stuck", "开会", false, 100)
        val batch = ConversationSearch.absorb(listOf(stuck), "开会", emptySet(), emptySet(), 40, false, "stuck")
        assertEquals(listOf("stuck"), batch.accepted.map { it.id })
        assertEquals("stuck", batch.nextCursor)
        assertTrue(batch.exhausted)
    }

    @Test fun typeBrowseMatchesMediaWithoutAKeyword() {
        val image = ChatMessage("image", "[图片]", false, 10, contentType = 102)
        val text = ChatMessage("text", "图片", false, 9, contentType = 101)
        assertTrue(ConversationSearch.matches(image, "", setOf(102, 104)))
        assertFalse(ConversationSearch.matches(text, "", setOf(102, 104)))
        assertTrue(ConversationSearch.matches(ChatMessage("file", "", false, 8, serialized = """{"contentType":105,"fileElem":{"fileName":"纪要.pdf"}}"""), "纪要", emptySet()))
    }

    @Test fun linkAndAudioTabsKeepOnlyThoseMessages() {
        val link = ChatMessage("link", "看这个 https://example.com/a", false, 3, contentType = 101)
        val plain = ChatMessage("plain", "没有地址", false, 2, contentType = 101)
        val voice = ChatMessage("voice", "[语音]", false, 4, contentType = 103)
        val song = ChatMessage("song", "", false, 5, contentType = 105, serialized = """{"contentType":105,"fileElem":{"fileName":"夜曲.mp3"}}""")
        val pdf = ChatMessage("pdf", "", false, 6, contentType = 105, serialized = """{"contentType":105,"fileElem":{"fileName":"纪要.pdf"}}""")
        assertTrue(ConversationSearch.isLink(link))
        assertFalse(ConversationSearch.isLink(plain))
        assertTrue(ConversationSearch.isAudio(voice))
        assertTrue(ConversationSearch.isAudio(song))
        assertFalse(ConversationSearch.isAudio(pdf))
    }
}
