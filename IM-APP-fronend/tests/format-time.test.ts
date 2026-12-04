import { afterEach, describe, expect, it, vi } from 'vitest'
import { formatChatClock, formatChatDayLabel, formatConversationTime } from '@/utils/format'

function localDate(
  year: number,
  month: number,
  day: number,
  time: { hour?: number; minute?: number } = {},
): string {
  return new Date(year, month - 1, day, time.hour ?? 0, time.minute ?? 0).toISOString()
}

describe('chat time formatting', () => {
  afterEach(() => {
    vi.useRealTimers()
  })

  it('uses 24-hour clock in message bubbles', () => {
    expect(formatChatClock(localDate(2026, 11, 30, { hour: 14, minute: 50 }))).toBe('14:50')
    expect(formatChatClock(localDate(2026, 11, 30, { minute: 5 }))).toBe('00:05')
    expect(formatChatClock('invalid')).toBe('')
  })

  it('matches WeChat-style conversation list time labels', () => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date(2026, 10, 30, 12, 0))

    expect(formatConversationTime(localDate(2026, 11, 30, { hour: 10, minute: 52 }))).toBe('上午10:52')
    expect(formatConversationTime(localDate(2026, 11, 30, { hour: 21, minute: 14 }))).toBe('晚上9:14')
    expect(formatConversationTime(localDate(2026, 11, 29, { hour: 9 }))).toBe('周日')
    expect(formatConversationTime(localDate(2026, 10, 29, { hour: 9 }))).toBe('10月29日')
    expect(formatConversationTime(localDate(2025, 10, 21, { hour: 9 }))).toBe('2025年10月21日')
  })

  it('adds a date chip for every new calendar day in a chat', () => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date(2026, 10, 30, 12, 0))

    expect(formatChatDayLabel(localDate(2026, 11, 30, { hour: 11 }))).toBe('今天')
    expect(formatChatDayLabel(localDate(2026, 11, 29, { hour: 11 }))).toBe('昨天')
    expect(formatChatDayLabel(localDate(2026, 11, 28, { hour: 11 }))).toBe('星期六')
    expect(formatChatDayLabel(localDate(2025, 10, 21, { hour: 11 }))).toBe('2025年10月21日')
  })
})
