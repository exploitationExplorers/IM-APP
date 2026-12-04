import { describe, expect, it } from 'vitest'
import { isForwardTargetSelectable } from '@/utils/forwardTargets'

describe('forward target availability', () => {
  const isFriend = (id: string) => id === 'friend-1'

  it('keeps groups and explicit contacts selectable', () => {
    expect(isForwardTargetSelectable({ kind: 'group', conversationType: 'group' }, true, isFriend)).toBe(true)
    expect(isForwardTargetSelectable({ kind: 'contact', businessUserId: 'unknown' }, true, isFriend)).toBe(true)
  })

  it('blocks private chats until the full index is ready', () => {
    expect(isForwardTargetSelectable({ kind: 'conversation', conversationType: 'private', businessUserId: 'friend-1' }, false, isFriend)).toBe(false)
  })

  it('blocks confirmed non-friends and private chats without a resolvable peer id', () => {
    expect(isForwardTargetSelectable({ kind: 'conversation', conversationType: 'private', businessUserId: 'unknown' }, true, isFriend)).toBe(false)
    expect(isForwardTargetSelectable({ kind: 'conversation', conversationType: 'private' }, true, isFriend)).toBe(false)
    expect(isForwardTargetSelectable({ kind: 'conversation', conversationType: 'private', businessUserId: 'friend-1' }, true, isFriend)).toBe(true)
  })
})
