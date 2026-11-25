import { useEffect, useState } from 'react'
import type { ObjectActivityEvent } from '../types/objectActivity'
import { formatDateTime } from '../utils/dateTime'
import ActorAttributionValue from './ActorAttributionValue'
import { actorFromEvent } from './objectAttribution'
import {
  activityActionLabel,
  activityObjectDisplayName,
  activityObjectHref,
  activityResourceTypeLabel,
  activityStatusTone,
} from './objectActivityModel'

interface Props {
  event: ObjectActivityEvent | null
  projectName?: string
  onFilterByObject?: (event: ObjectActivityEvent) => void
  onFilterByActor?: (event: ObjectActivityEvent) => void
  onCloseDetails?: () => void
}

export default function ActivityDetailsPanel({
  event,
  projectName,
  onFilterByObject,
  onFilterByActor,
  onCloseDetails,
}: Props) {
  const [copiedKey, setCopiedKey] = useState('')
  const currentId = event?.id || ''

  useEffect(() => {
    setCopiedKey('')
  }, [currentId])

  if (!event) return null

  const copyValue = async (key: string, value: string) => {
    if (!value) return
    try {
      await navigator.clipboard?.writeText(value)
      setCopiedKey(key)
    } catch {
      setCopiedKey('')
    }
  }

  const typeLabel = activityResourceTypeLabel(event.resource_type)
  const actionLabel = activityActionLabel(event.action)
  const changedFields = event.changed_fields || []
  const statusTone = activityStatusTone(event.status)
  const objectTitle = activityObjectDisplayName(event)

  return (
    <>
      <div className="settings-companion-card">
        <div className="settings-companion-card-header">
          <div className="settings-companion-card-heading">
            <h3 className="settings-companion-eyebrow">Activity event</h3>
            <strong>{objectTitle}</strong>
          </div>
          <div className="settings-companion-badges">
            <span className="script-health-token">{typeLabel}</span>
            <span className={`script-health-token ${statusTone}`.trim()}>{event.status}</span>
            {event.deleted && <span className="script-health-token warning">Deleted</span>}
          </div>
        </div>

        <div className="settings-inline-actions">
          {!event.deleted && (
            <a className="btn btn-sm btn-primary" href={activityObjectHref(event)}>
              Open {typeLabel.toLowerCase()}
            </a>
          )}
          {onFilterByObject && (event.resource_name || event.resource_id) && (
            <button
              type="button"
              className="btn btn-sm btn-secondary"
              onClick={() => onFilterByObject(event)}
            >
              Filter by object
            </button>
          )}
          {onFilterByActor && event.actor_subject && (
            <button
              type="button"
              className="btn btn-sm btn-secondary"
              onClick={() => onFilterByActor(event)}
            >
              Filter by actor
            </button>
          )}
          {onCloseDetails && (
            <button
              type="button"
              className="btn btn-sm btn-ghost"
              onClick={onCloseDetails}
            >
              Close details
            </button>
          )}
        </div>

        {event.deleted && (
          <p className="settings-help-copy">
            This object was deleted; its audit trail remains retained here, but direct navigation is no longer available.
          </p>
        )}

        <dl className="settings-help-kv">
          <div>
            <dt>Recorded</dt>
            <dd>
              <time dateTime={event.created_at}>
                {formatDateTime(event.created_at, { seconds: true })}
              </time>
            </dd>
          </div>
          <div>
            <dt>Action</dt>
            <dd>
              {actionLabel}
              {actionLabel.toLowerCase() !== event.action.toLowerCase() && (
                <> <code>{event.action}</code></>
              )}
            </dd>
          </div>
          <div><dt>Outcome</dt><dd>{event.status}</dd></div>
          <div><dt>Object type</dt><dd>{typeLabel}</dd></div>
          <div>
            <dt>Object ID</dt>
            <dd>
              <code>{event.resource_id}</code>{' '}
              <button
                type="button"
                className="btn btn-sm btn-ghost"
                onClick={() => { void copyValue('resource', event.resource_id) }}
              >
                {copiedKey === 'resource' ? 'Copied' : 'Copy ID'}
              </button>
            </dd>
          </div>
          <div><dt>Project</dt><dd>{projectName || event.project_id}</dd></div>
          <div>
            <dt>Actor</dt>
            <dd>
              <ActorAttributionValue
                actor={actorFromEvent({ ...event, created_at: '', initiated_by: undefined })}
                emptyLabel="Unknown"
              />
            </dd>
          </div>
          <div><dt>Actor type</dt><dd>{event.actor_type || 'Unknown'}</dd></div>
          {event.initiated_by && (
            <div><dt>Initiated by</dt><dd>{event.initiated_by}</dd></div>
          )}
          <div>
            <dt>Event ID</dt>
            <dd>
              <code>{event.id}</code>{' '}
              <button
                type="button"
                className="btn btn-sm btn-ghost"
                onClick={() => { void copyValue('event', event.id) }}
              >
                {copiedKey === 'event' ? 'Copied' : 'Copy'}
              </button>
            </dd>
          </div>
        </dl>
      </div>

      <div className="settings-companion-card">
        <div className="settings-companion-card-header">
          <div className="settings-companion-card-heading">
            <h3 className="settings-companion-eyebrow">Changed fields</h3>
            <strong>
              {changedFields.length > 0
                ? `${changedFields.length} recorded field${changedFields.length === 1 ? '' : 's'}`
                : 'No field diff recorded'}
            </strong>
          </div>
        </div>
        {changedFields.length > 0 ? (
          <ul className="activity-changed-fields-list" aria-label="Changed fields list">
            {changedFields.map(field => (
              <li key={field}><code>{field}</code></li>
            ))}
          </ul>
        ) : (
          <p className="settings-help-copy">
            No field-level changes were recorded for this event.
          </p>
        )}
      </div>
    </>
  )
}
