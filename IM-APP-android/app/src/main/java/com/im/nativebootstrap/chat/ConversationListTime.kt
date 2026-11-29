package com.im.nativebootstrap.chat

import java.util.Calendar
import java.util.TimeZone

/** 会话列表右侧时间，和微信一致：今天 HH:mm，昨天「昨天 HH:mm」，今年更早「M月d日」，跨年「yyyy年M月d日」。 */
internal object ConversationListTime {
    fun label(raw: Long, now: Long = System.currentTimeMillis(), zone: TimeZone = TimeZone.getDefault()): String {
        if (raw <= 0L) return ""
        val millis = if (raw < 10_000_000_000L) raw * 1000 else raw
        val calendar = Calendar.getInstance(zone)
        calendar.timeInMillis = now
        val today = calendar.clone() as Calendar
        calendar.timeInMillis = millis
        val clock = String.format("%02d:%02d", calendar.get(Calendar.HOUR_OF_DAY), calendar.get(Calendar.MINUTE))
        if (sameDay(calendar, today)) return clock
        today.add(Calendar.DATE, -1)
        if (sameDay(calendar, today)) return "昨天 $clock"
        val monthDay = "${calendar.get(Calendar.MONTH) + 1}月${calendar.get(Calendar.DAY_OF_MONTH)}日"
        today.timeInMillis = now
        if (calendar.get(Calendar.YEAR) == today.get(Calendar.YEAR)) return monthDay
        return "${calendar.get(Calendar.YEAR)}年$monthDay"
    }

    private fun sameDay(left: Calendar, right: Calendar) =
        left.get(Calendar.YEAR) == right.get(Calendar.YEAR) && left.get(Calendar.DAY_OF_YEAR) == right.get(Calendar.DAY_OF_YEAR)
}
