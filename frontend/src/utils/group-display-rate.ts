// Only the user-facing OpenAI group label uses this reference rate.
export function groupReferenceRate(groupId?: number): number | undefined {
  return groupId === 4 ? 0.1 : undefined
}
