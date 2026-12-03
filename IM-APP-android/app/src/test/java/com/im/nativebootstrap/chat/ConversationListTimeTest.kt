package com.im.nativebootstrap.chat

import org.junit.Assert.assertEquals
import org.junit.Test
import java.util.Calendar
import java.util.TimeZone

class ConversationListTimeTest {
    private val zone = TimeZone.getTimeZone("Asia/Shanghai")
    private val now = at(2026, 11, 27, 21, 0)

    @Test fun todayUsesClockOnly() {
        assertEquals("20:51", ConversationListTime.label(at(2026, 11, 27, 20, 51), now, zone))
        assertEquals("09:05", ConversationListTime.label(at(2026, 11, 27, 9, 5), now, zone))
        assertEquals("00:10", ConversationListTime.label(at(2026, 11, 27, 0, 10), now, zone))
    }

    @Test fun yesterdayKeepsTheClockAcrossMidnight() {
        assertEquals("昨天 17:31", ConversationListTime.label(at(2026, 11, 26, 17, 31), now, zone))
        assertEquals("昨天 23:50", ConversationListTime.label(at(2026, 11, 26, 23, 50), now, zone))
    }

    @Test fun earlierThisYearUsesMonthAndDay() {
        assertEquals("11月18日", ConversationListTime.label(at(2026, 11, 18, 8, 0), now, zone))
        assertEquals("10月28日", ConversationListTime.label(at(2026, 10, 28, 8, 0), now, zone))
        assertEquals("1月5日", ConversationListTime.label(at(2026, 1, 5, 8, 0), now, zone))
    }

    @Test fun previousYearIncludesTheYear() {
        assertEquals("2025年11月16日", ConversationListTime.label(at(2025, 11, 16, 8, 0), now, zone))
    }

    @Test fun searchResultsUsePeriodClockForToday() {
        assertEquals("晚上8:04", ConversationListTime.searchLabel(at(2026, 11, 27, 20, 4), now, zone))
        assertEquals("下午4:40", ConversationListTime.searchLabel(at(2026, 11, 27, 16, 40), now, zone))
        assertEquals("凌晨12:10", ConversationListTime.searchLabel(at(2026, 11, 27, 0, 10), now, zone))
        assertEquals("昨天 17:31", ConversationListTime.searchLabel(at(2026, 11, 26, 17, 31), now, zone))
    }

    @Test fun secondsTimestampsAndEmptyValues() {
        assertEquals("", ConversationListTime.label(0, now, zone))
        assertEquals("20:51", ConversationListTime.label(at(2026, 11, 27, 20, 51) / 1000, now, zone))
    }

    private fun at(year: Int, month: Int, day: Int, hour: Int, minute: Int): Long {
        val calendar = Calendar.getInstance(zone)
        calendar.set(year, month - 1, day, hour, minute, 0)
        calendar.set(Calendar.MILLISECOND, 0)
        return calendar.timeInMillis
    }
}
