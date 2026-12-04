export interface ForwardTargetAvailability {
  kind: string
  conversationType?: 'private' | 'group'
  businessUserId?: string
}

/** The recent chat list can contain private conversations that are not friends. */
export function isForwardTargetSelectable(
  target: ForwardTargetAvailability,
  friendIndexReady: boolean,
  isFriend: (businessUserId: string) => boolean,
): boolean {
  if (target.kind !== 'conversation' || target.conversationType !== 'private') return true
  if (!friendIndexReady) return false
  if (!target.businessUserId) return false
  return isFriend(target.businessUserId)
}
