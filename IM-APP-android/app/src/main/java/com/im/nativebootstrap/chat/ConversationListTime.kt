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

    /** 全局搜索会话行右侧：今天、昨天、3天前；超过 30 天回到列表日期。 */
    fun ago(raw: Long, now: Long = System.currentTimeMillis(), zone: TimeZone = TimeZone.getDefault()): String {
        if (raw <= 0L) return ""
        val millis = if (raw < 10_000_000_000L) raw * 1000 else raw
        val then = Calendar.getInstance(zone).apply { timeInMillis = millis }
        val today = Calendar.getInstance(zone).apply { timeInMillis = now }
        val days = ((startOfDay(today).timeInMillis - startOfDay(then).timeInMillis) / 86_400_000L).toInt()
        return when {
            days <= 0 -> "今天"
            days == 1 -> "昨天"
            days < 30 -> "${days}天前"
            else -> label(raw, now, zone)
        }
    }

    /** 聊天记录搜索的当天时间，和微信结果行一致：晚上8:04、下午4:40。更早的日期仍用列表规则。 */
    fun searchLabel(raw: Long, now: Long = System.currentTimeMillis(), zone: TimeZone = TimeZone.getDefault()): String {
        if (raw <= 0L) return ""
        val millis = if (raw < 10_000_000_000L) raw * 1000 else raw
        val calendar = Calendar.getInstance(zone)
        val today = Calendar.getInstance(zone).apply { timeInMillis = now }
        calendar.timeInMillis = millis
        if (!sameDay(calendar, today)) return label(raw, now, zone)
        val hour = calendar.get(Calendar.HOUR_OF_DAY)
        val minute = calendar.get(Calendar.MINUTE)
        val period = when (hour) {
            in 0..5 -> "凌晨"
            in 6..11 -> "上午"
            in 12..17 -> "下午"
            else -> "晚上"
        }
        val clockHour = if (hour % 12 == 0) 12 else hour % 12
        return "$period$clockHour:${minute.toString().padStart(2, '0')}"
    }

    private fun sameDay(left: Calendar, right: Calendar) =
        left.get(Calendar.YEAR) == right.get(Calendar.YEAR) && left.get(Calendar.DAY_OF_YEAR) == right.get(Calendar.DAY_OF_YEAR)

    private fun startOfDay(calendar: Calendar) = (calendar.clone() as Calendar).apply {
        set(Calendar.HOUR_OF_DAY, 0)
        set(Calendar.MINUTE, 0)
        set(Calendar.SECOND, 0)
        set(Calendar.MILLISECOND, 0)
    }
}
