export function commitGuardedNavigation(
  runGuarded: (proceed: () => void, retainedGuardIds?: readonly string[]) => void,
  commit: () => void,
  afterCommit?: () => void,
  retainedGuardIds?: readonly string[],
): void {
  runGuarded(() => {
    commit()
    afterCommit?.()
  }, retainedGuardIds)
}
