import type { Domain, Project } from '../types'
import type { DashboardAuditEvent } from '../types/auth'
import { detailsSummary, eventResourceLabel, eventScopeLabel, formatTimestamp } from './accessUtils'

export interface AuditEventDetailsCardProps {
  event: DashboardAuditEvent
  projects: Project[]
  domains: Domain[]
  id?: string
  ariaLabel: string
  className?: string
}

/** Shared audit/activity event detail inspector card used inside right companion rails. */
export default function AuditEventDetailsCard({
  event,
  projects,
  domains,
  id,
  ariaLabel,
  className,
}: AuditEventDetailsCardProps) {
  return (
    <section
      id={id}
      className={['settings-companion-card', className].filter(Boolean).join(' ')}
      aria-label={ariaLabel}
    >
      <div className="settings-companion-card-header">
        <div className="settings-companion-card-heading">
          <strong>{event.action}</strong>
          <span className="settings-help-path">
            {eventScopeLabel(event, projects, domains)}
          </span>
        </div>
        <span className="settings-companion-chip">{event.status}</span>
      </div>
      <dl className="settings-help-kv">
        <div><dt>Time</dt><dd>{formatTimestamp(event.created_at)}</dd></div>
        <div><dt>Actor</dt><dd>{event.actor_display_name || event.actor_subject || event.actor_type}</dd></div>
        <div><dt>Actor type</dt><dd>{event.actor_type}</dd></div>
        <div><dt>Resource</dt><dd>{eventResourceLabel(event)}</dd></div>
        <div><dt>Scope</dt><dd>{eventScopeLabel(event, projects, domains)}</dd></div>
        <div><dt>Details</dt><dd>{detailsSummary(event.details)}</dd></div>
      </dl>
    </section>
  )
}
