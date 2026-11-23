import { DraftCapacityEstimate } from '../types'
import PodCapacityMeter from './PodCapacityMeter'
import LoadPlanChart from './LoadPlanChart'
import { LOAD_PLAN_COLORS } from './loadPlanSteps'
import type { RunLoadProfilePreview } from './newTestRunModel'

interface PreviewGroup {
  name: string
}

interface Props {
  /** The draft as it will run: the load picture every page draws. */
  plan: RunLoadProfilePreview
  groups: PreviewGroup[]
  draftEstimate: DraftCapacityEstimate | null
  estimateLoading: boolean
  estimateError: string
}

function formatDraftAvailabilitySource(source?: 'configured' | 'configured_plus_live', hasLive?: boolean): string {
  if (source === 'configured_plus_live') {
    return hasLive ? 'Live snapshot + configured ceiling' : 'Configured ceiling'
  }
  return 'Configured inventory'
}

function formatDraftAvailabilityDetail(estimate: DraftCapacityEstimate): string {
  const advisory = estimate.capacity_advisory
  if (!advisory) return 'Configured inventory only'
  if (advisory.availability_source === 'configured_plus_live') {
    if (advisory.live_available_generators !== undefined) {
      return `${advisory.live_available_generators} live / ${advisory.configured_available_generators || advisory.available_generators} configured`
    }
    return `${advisory.configured_available_generators || advisory.available_generators} configured ceiling`
  }
  return `${advisory.configured_available_generators || advisory.available_generators} configured`
}

export default function CreateTestCapacityPreview({ plan, groups, draftEstimate, estimateLoading, estimateError }: Props) {
  return (
    <div className="load-profile-preview">
      {draftEstimate?.pod_capacity_warnings?.map(message => <p role="alert" key={message}>{message}</p>)}
      {!!draftEstimate?.pod_placements?.length && <div>
        <h4>Peak capacity reservations</h4>
        <p>Estimated from summed group peaks; held until completion. Launch revalidates availability.</p>
        <div className="data-table" role="region" aria-label="Peak capacity reservations" tabIndex={0}>
          <table><thead><tr><th>Generator</th><th>Current</th><th>After launch</th></tr></thead>
            <tbody>{draftEstimate.pod_placements.map(row => <tr key={row.target}><td>{row.target}</td><td><PodCapacityMeter capacity={row.before} /></td><td><PodCapacityMeter capacity={row.after} /></td></tr>)}</tbody>
          </table>
        </div>
      </div>}
      <div className="chart-container">
        <LoadPlanChart
          compact
          label="Scenario load profile"
          points={plan.points}
          totalSeconds={plan.totalSeconds}
          showVUsers={plan.showVUsers}
          groups={groups.map((group, index) => ({ key: `group${index}`, label: group.name || `Group ${index + 1}`, color: LOAD_PLAN_COLORS[index % LOAD_PLAN_COLORS.length] }))}
          phases={plan}
          height={160}
        />
        <div className="chart-label">Scenario load profile</div>
      </div>

      <div className={`draft-capacity-card ${draftEstimate?.capacity_advisory?.requires_override ? 'warning' : 'ready'}`}>
        <div className="draft-capacity-header">
          <h4>Draft Capacity Estimate</h4>
          {estimateLoading && <span className="draft-capacity-status">Refreshing…</span>}
        </div>
        {estimateError ? (
          <p className="draft-capacity-error">{estimateError}</p>
        ) : draftEstimate?.capacity_advisory ? (
          <>
            <div className="draft-capacity-metrics">
              <div className="draft-capacity-metric">
                <span className="draft-capacity-label">Recommended</span>
                <strong>{draftEstimate.capacity_advisory.recommended_generators}</strong>
                <span>{draftEstimate.capacity_advisory.recommended_generators === 1 ? 'generator' : 'generators'}</span>
              </div>
              <div className="draft-capacity-metric">
                <span className="draft-capacity-label">Available</span>
                <strong>{draftEstimate.capacity_advisory.available_generators}</strong>
                <span>{formatDraftAvailabilityDetail(draftEstimate)}</span>
              </div>
              <div className="draft-capacity-metric">
                <span className="draft-capacity-label">Bottleneck</span>
                <strong>{draftEstimate.capacity_advisory.bottleneck}</strong>
                <span>{draftEstimate.capacity_advisory.headroom_pct}% headroom</span>
              </div>
            </div>
            <p className="draft-capacity-copy secondary">
              Availability source: {formatDraftAvailabilitySource(draftEstimate.capacity_advisory.availability_source, draftEstimate.capacity_advisory.live_available_generators !== undefined)}. Snapshot: {formatDraftAvailabilityDetail(draftEstimate)}.
            </p>
            <p className="draft-capacity-copy">
              Estimated total load: {draftEstimate.capacity_advisory.estimated_total.cpu_cores.toFixed(2)} CPU, {Math.round(draftEstimate.capacity_advisory.estimated_total.memory_mb)} MB memory, {Math.round(draftEstimate.capacity_advisory.estimated_total.network_mbps)} Mbps network.
            </p>
            {draftEstimate.capacity_advisory.warnings && draftEstimate.capacity_advisory.warnings.length > 0 && (
              <div className="draft-capacity-warnings">
                {draftEstimate.capacity_advisory.warnings.map((warning) => (
                  <p key={warning}>{warning}</p>
                ))}
              </div>
            )}
          </>
        ) : (
          <p className="draft-capacity-copy">Enter a complete scenario to estimate the required load generators.</p>
        )}
      </div>
    </div>
  )
}
