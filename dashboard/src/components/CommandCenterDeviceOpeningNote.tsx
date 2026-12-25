import type { GroupLiveMetrics, TestSummary } from '../types'

const sentSomething = (metrics: GroupLiveMetrics | undefined) => Boolean(metrics && (
  metrics.requests || metrics.run_requests || metrics.request_errors || metrics.run_request_errors
  || metrics.transactions || metrics.run_transactions || metrics.errors || metrics.run_errors
  || metrics.completed_iterations
))

/**
 * The device groups of a run that have sent no step yet. The run's own totals
 * stand in for a single group that reports no figures of its own.
 */
function deviceGroupsWithoutSteps(test: Pick<TestSummary, 'groups' | 'live_metrics'>): string[] {
  const groups = test.groups ?? []
  const live = test.live_metrics
  const whole = groups.length === 1 && Boolean(live && (live.total_transactions || live.total_errors || live.run_total_transactions || live.run_total_errors || live.run_total_requests))
  return groups
    .filter(group => group.protocol === 'appium' && !whole && !sentSomething(live?.groups?.[group.name]))
    .map(group => group.name)
}

/** Says why a running device group shows nothing: its session takes a while to open. */
export default function CommandCenterDeviceOpeningNote({ test }: { test: Pick<TestSummary, 'groups' | 'live_metrics'> }) {
  const names = deviceGroupsWithoutSteps(test)
  if (!names.length) return null
  return (
    <section className="command-panel" aria-label="Device session opening">
      <p role="status">No step yet from {names.join(', ')}. A device session can take minutes to open, and longer the first time, while Appium builds its helper app on the Mac for an iPad. The load does not wait for it, and a device that cannot open does not stop the load. The run&apos;s duration already counts, so add this time to the scenario. A group with a start offset opens its session when the offset has passed.</p>
    </section>
  )
}
