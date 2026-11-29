import { describe, expect, it } from 'vitest'
import { formatConversationListTime } from '@/utils/format'

const now = new Date(2026, 10, 27, 21, 0, 0)

describe('formatConversationListTime', () => {
  it('shows a clock for today', () => {
    expect(formatConversationListTime(new Date(2026, 10, 27, 20, 51).toISOString(), now)).toBe('20:51')
    expect(formatConversationListTime(new Date(2026, 10, 27, 9, 5).toISOString(), now)).toBe('09:05')
  })

  it('keeps the clock for yesterday', () => {
    expect(formatConversationListTime(new Date(2026, 10, 26, 17, 31).toISOString(), now)).toBe('昨天 17:31')
    const justAfterMidnight = new Date(2026, 10, 27, 0, 10)
    expect(formatConversationListTime(new Date(2026, 10, 26, 23, 50).toISOString(), justAfterMidnight)).toBe('昨天 23:50')
  })

  it('drops the clock for earlier dates this year', () => {
    expect(formatConversationListTime(new Date(2026, 10, 18, 17, 31).toISOString(), now)).toBe('11月18日')
    expect(formatConversationListTime(new Date(2026, 9, 28, 8, 0).toISOString(), now)).toBe('10月28日')
    expect(formatConversationListTime(new Date(2026, 0, 5, 8, 0).toISOString(), now)).toBe('1月5日')
  })

  it('includes the year for previous years', () => {
    expect(formatConversationListTime(new Date(2025, 10, 16, 12, 0).toISOString(), now)).toBe('2025年11月16日')
  })

  it('returns empty text for an invalid timestamp', () => {
    expect(formatConversationListTime('', now)).toBe('')
  })
})
