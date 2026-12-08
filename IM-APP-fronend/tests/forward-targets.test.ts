import { describe, expect, it } from 'vitest'
import { isForwardTargetSelectable } from '@/utils/forwardTargets'

describe('forward target availability', () => {
  const isFriend = (id: string) => id === 'friend-1'

  it('keeps groups and explicit contacts selectable', () => {
    expect(isForwardTargetSelectable({ kind: 'group', conversationType: 'group' }, isFriend)).toBe(true)
    expect(isForwardTargetSelectable({ kind: 'contact', businessUserId: 'unknown' }, isFriend)).toBe(true)
  })

  it('allows a confirmed friend before the full index is ready', () => {
    expect(isForwardTargetSelectable({ kind: 'conversation', conversationType: 'private', businessUserId: 'friend-1' }, isFriend)).toBe(true)
    expect(isForwardTargetSelectable({ kind: 'conversation', conversationType: 'private', businessUserId: 'unknown' }, isFriend)).toBe(false)
  })

  it('blocks confirmed non-friends and private chats without a resolvable peer id', () => {
    expect(isForwardTargetSelectable({ kind: 'conversation', conversationType: 'private', businessUserId: 'unknown' }, isFriend)).toBe(false)
    expect(isForwardTargetSelectable({ kind: 'conversation', conversationType: 'private' }, isFriend)).toBe(false)
    expect(isForwardTargetSelectable({ kind: 'conversation', conversationType: 'private', businessUserId: 'friend-1' }, isFriend)).toBe(true)
  })
})
