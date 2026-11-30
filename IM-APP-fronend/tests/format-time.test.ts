import { afterEach, describe, expect, it, vi } from 'vitest'
import { formatChatClock, formatChatDayLabel, formatConversationTime } from '@/utils/format'

function localDate(year: number, month: number, day: number, hour = 0, minute = 0): string {
  return new Date(year, month - 1, day, hour, minute).toISOString()
}

describe('chat time formatting', () => {
  afterEach(() => {
    vi.useRealTimers()
  })

  it('uses 24-hour clock in message bubbles', () => {
    expect(formatChatClock(localDate(2026, 11, 30, 14, 50))).toBe('14:50')
    expect(formatChatClock(localDate(2026, 11, 30, 0, 5))).toBe('00:05')
    expect(formatChatClock('invalid')).toBe('')
  })

  it('matches WeChat-style conversation list time labels', () => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date(2026, 10, 30, 12, 0))

    expect(formatConversationTime(localDate(2026, 11, 30, 10, 52))).toBe('上午10:52')
    expect(formatConversationTime(localDate(2026, 11, 30, 21, 14))).toBe('晚上9:14')
    expect(formatConversationTime(localDate(2026, 11, 29, 9, 0))).toBe('周日')
    expect(formatConversationTime(localDate(2026, 10, 29, 9, 0))).toBe('10月29日')
    expect(formatConversationTime(localDate(2025, 10, 21, 9, 0))).toBe('2025年10月21日')
  })

  it('adds a date chip for every new calendar day in a chat', () => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date(2026, 10, 30, 12, 0))

    expect(formatChatDayLabel(localDate(2026, 11, 30, 11, 0))).toBe('今天')
    expect(formatChatDayLabel(localDate(2026, 11, 29, 11, 0))).toBe('昨天')
    expect(formatChatDayLabel(localDate(2026, 11, 28, 11, 0))).toBe('星期六')
    expect(formatChatDayLabel(localDate(2025, 10, 21, 11, 0))).toBe('2025年10月21日')
  })
})
