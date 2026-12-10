import { formatDateTime } from '../utils/dateTime'
import type { ActorAttribution } from './objectAttribution'

interface Props {
  actor?: ActorAttribution | null
  fallbackDate?: string
  emptyLabel?: string
  emptyActorWithDateLabel?: string
  includeSeconds?: boolean
}

/** Renders full actor name + code-styled User ID alongside an optional recorded timestamp. */
export default function ActorAttributionValue({
  actor,
  fallbackDate,
  emptyLabel = 'Not recorded',
  emptyActorWithDateLabel = 'Not recorded',
  includeSeconds = false,
}: Props) {
  const subject = actor?.subject?.trim() || ''
  const displayName = actor?.displayName?.trim() || ''
  const initiatedBy = actor?.initiatedBy?.trim() || ''
  const timestamp = actor?.at?.trim() || fallbackDate?.trim() || ''
  const hasTimestamp = Boolean(timestamp && !Number.isNaN(Date.parse(timestamp)))

  let actorNode: JSX.Element | string
  if (displayName && subject && displayName !== subject) {
    actorNode = <>{displayName} (<code>{subject}</code>)</>
  } else if (subject) {
    actorNode = <code>{subject}</code>
  } else if (displayName) {
    actorNode = displayName
  } else {
    actorNode = hasTimestamp ? emptyActorWithDateLabel : emptyLabel
  }

  return (
    <>
      {actorNode}
      {initiatedBy ? <> · Initiated by {initiatedBy}</> : null}
      {hasTimestamp ? (
        <>
          {' · '}
          <time dateTime={timestamp}>
            {formatDateTime(timestamp, includeSeconds ? { seconds: true } : undefined)}
          </time>
        </>
      ) : null}
    </>
  )
}
