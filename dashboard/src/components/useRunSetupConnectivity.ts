import { useCallback, useEffect, useState } from 'react'

import { ApiError, request } from '../hooks/apiClient'
import type { ImportedDashboard, TestRunManifest, TestSummary } from '../types'
import type { ClusterConnection, ClusterConnectionListResponse } from '../types/cluster'
import type { FleetPool, FleetPoolListResponse } from '../types/fleet'
import type {
  DynatraceConnection,
  DynatraceConnectionListResponse,
  ELKConnection,
  ELKConnectionListResponse,
  MonitoringCollector,
  MonitoringCollectorListResponse,
} from '../types/monitoring'
import type { PrometheusConnection } from '../types/prometheus'
import type { MonitorSource, RunMonitorJob } from '../types/runMonitoring'
import type {
  ControllerInstancesResponse,
  SystemInventoryResponse,
  SystemServicesResponse,
} from '../types/system'

export interface ReportAutoOutputSummary {
  id: string
  template_id?: string
  template_name?: string
  format?: string
  status?: string
  created_at?: string
  error?: string
}

export interface RunSetupConnectivityData {
  systemInventory: SystemInventoryResponse | null
  systemServices: SystemServicesResponse | null
  runMonitors: RunMonitorJob[]
  projectMonitorSources: MonitorSource[]
  prometheusConnections: PrometheusConnection[]
  dynatraceConnections: DynatraceConnection[]
  elkConnections: ELKConnection[]
  elkAccessRestricted: boolean
  collectors: MonitoringCollector[]
  importedDashboards: ImportedDashboard[]
  reportAutoOutputs: ReportAutoOutputSummary[]
  controllers: ControllerInstancesResponse | null
  fleetPools: FleetPool[]
  clusters: ClusterConnection[]
  adminTopologyAvailable: boolean
}

export interface RunSetupConnectivityState {
  data: RunSetupConnectivityData
  loading: boolean
  errors: Partial<Record<keyof RunSetupConnectivityData, string>>
  reload: () => void
}

const EMPTY_CONNECTIVITY: RunSetupConnectivityData = {
  systemInventory: null,
  systemServices: null,
  runMonitors: [],
  projectMonitorSources: [],
  prometheusConnections: [],
  dynatraceConnections: [],
  elkConnections: [],
  elkAccessRestricted: false,
  collectors: [],
  importedDashboards: [],
  reportAutoOutputs: [],
  controllers: null,
  fleetPools: [],
  clusters: [],
  adminTopologyAvailable: false,
}

function isPermissionOrMissing(error: unknown): boolean {
  return error instanceof ApiError && (error.status === 401 || error.status === 403 || error.status === 404)
}

function errorMessage(error: unknown): string {
  if (error instanceof Error && error.message) return error.message
  return 'Request failed'
}

export function useRunSetupConnectivity(
  test: TestSummary | null,
  manifest: TestRunManifest | null,
): RunSetupConnectivityState {
  const testId = test?.id || ''
  const projectId = test?.project_id || manifest?.identity?.project_id || ''
  const [nonce, setNonce] = useState(0)
  const [state, setState] = useState<{
    key: string
    data: RunSetupConnectivityData
    loading: boolean
    errors: Partial<Record<keyof RunSetupConnectivityData, string>>
  }>({
    key: '',
    data: EMPTY_CONNECTIVITY,
    loading: false,
    errors: {},
  })

  const reload = useCallback(() => setNonce(value => value + 1), [])

  useEffect(() => {
    if (!testId) return undefined
    const controller = new AbortController()
    const requestKey = `${testId}\u0000${projectId}\u0000${nonce}`
    setState(current => ({
      key: requestKey,
      data: current.key.startsWith(`${testId}\u0000`) ? current.data : EMPTY_CONNECTIVITY,
      loading: true,
      errors: {},
    }))

    const encodedTest = encodeURIComponent(testId)
    const encodedProject = encodeURIComponent(projectId)

    const settle = async <T>(fn: () => Promise<T>): Promise<{ ok: true; value: T } | { ok: false; error: unknown }> => {
      try {
        return { ok: true, value: await fn() }
      } catch (error) {
        return { ok: false, error }
      }
    }

    const run = async () => {
      const [
        inventoryRes,
        servicesRes,
        monitorsRes,
        sourcesRes,
        promRes,
        dtRes,
        elkRes,
        collectorsRes,
        dashboardsRes,
        outputsRes,
        controllersRes,
        poolsRes,
        clustersRes,
      ] = await Promise.all([
        settle(() => request<SystemInventoryResponse>('/system/inventory', { signal: controller.signal })),
        settle(() => request<SystemServicesResponse>('/system/services', { signal: controller.signal })),
        settle(() => request<RunMonitorJob[]>(`/tests/${encodedTest}/monitors`, { signal: controller.signal })),
        projectId
          ? settle(() => request<MonitorSource[]>(`/projects/${encodedProject}/monitor-sources`, { signal: controller.signal }))
          : Promise.resolve({ ok: true as const, value: [] as MonitorSource[] }),
        projectId
          ? settle(() => request<{ connections: PrometheusConnection[]; count?: number }>(`/projects/${encodedProject}/monitoring/prometheus-connections`, { signal: controller.signal }))
          : Promise.resolve({ ok: true as const, value: { connections: [] as PrometheusConnection[] } }),
        projectId
          ? settle(() => request<DynatraceConnectionListResponse>(`/projects/${encodedProject}/monitoring/dynatrace-connections`, { signal: controller.signal }))
          : Promise.resolve({ ok: true as const, value: { connections: [] as DynatraceConnection[], count: 0 } }),
        projectId
          ? settle(() => request<ELKConnectionListResponse>(`/projects/${encodedProject}/monitoring/elk-connections`, { signal: controller.signal }))
          : Promise.resolve({ ok: true as const, value: { connections: [] as ELKConnection[], count: 0 } }),
        projectId
          ? settle(() => request<MonitoringCollectorListResponse>(`/monitoring/collectors?project_id=${encodedProject}`, { signal: controller.signal }))
          : Promise.resolve({ ok: true as const, value: { collectors: [] as MonitoringCollector[], count: 0 } }),
        settle(() => request<{ dashboards: ImportedDashboard[]; count?: number }>(`/monitoring/dashboards${projectId ? `?project_id=${encodedProject}` : ''}`, { signal: controller.signal })),
        settle(() => request<{ outputs?: ReportAutoOutputSummary[]; auto_outputs?: ReportAutoOutputSummary[] } | ReportAutoOutputSummary[]>(`/tests/${encodedTest}/report/auto-outputs`, { signal: controller.signal })),
        settle(() => request<ControllerInstancesResponse>('/system/controllers', { signal: controller.signal })),
        settle(() => request<FleetPoolListResponse>('/fleet/pools', { signal: controller.signal })),
        settle(() => request<ClusterConnectionListResponse>('/system/clusters', { signal: controller.signal })),
      ])

      if (controller.signal.aborted) return

      const errors: Partial<Record<keyof RunSetupConnectivityData, string>> = {}
      const data: RunSetupConnectivityData = { ...EMPTY_CONNECTIVITY }

      if (inventoryRes.ok) data.systemInventory = inventoryRes.value
      else if (!isPermissionOrMissing(inventoryRes.error)) errors.systemInventory = errorMessage(inventoryRes.error)

      if (servicesRes.ok) data.systemServices = servicesRes.value
      else if (!isPermissionOrMissing(servicesRes.error)) errors.systemServices = errorMessage(servicesRes.error)

      if (monitorsRes.ok && Array.isArray(monitorsRes.value)) data.runMonitors = monitorsRes.value
      else if (!monitorsRes.ok && !isPermissionOrMissing(monitorsRes.error)) errors.runMonitors = errorMessage(monitorsRes.error)

      if (sourcesRes.ok && Array.isArray(sourcesRes.value)) data.projectMonitorSources = sourcesRes.value
      else if (!sourcesRes.ok && !isPermissionOrMissing(sourcesRes.error)) errors.projectMonitorSources = errorMessage(sourcesRes.error)

      if (promRes.ok) data.prometheusConnections = promRes.value.connections ?? []
      else if (!isPermissionOrMissing(promRes.error)) errors.prometheusConnections = errorMessage(promRes.error)

      if (dtRes.ok) data.dynatraceConnections = dtRes.value.connections ?? []
      else if (!isPermissionOrMissing(dtRes.error)) errors.dynatraceConnections = errorMessage(dtRes.error)

      if (elkRes.ok) {
        data.elkConnections = elkRes.value.connections ?? []
      } else if (isPermissionOrMissing(elkRes.error)) {
        data.elkAccessRestricted = true
      } else {
        errors.elkConnections = errorMessage(elkRes.error)
      }

      if (collectorsRes.ok) data.collectors = collectorsRes.value.collectors ?? []
      else if (!isPermissionOrMissing(collectorsRes.error)) errors.collectors = errorMessage(collectorsRes.error)

      if (dashboardsRes.ok) data.importedDashboards = dashboardsRes.value.dashboards ?? []
      else if (!isPermissionOrMissing(dashboardsRes.error)) errors.importedDashboards = errorMessage(dashboardsRes.error)

      if (outputsRes.ok) {
        const raw = outputsRes.value
        data.reportAutoOutputs = Array.isArray(raw) ? raw : raw.outputs ?? raw.auto_outputs ?? []
      } else if (!isPermissionOrMissing(outputsRes.error)) {
        errors.reportAutoOutputs = errorMessage(outputsRes.error)
      }

      let adminAvailable = false
      if (controllersRes.ok) {
        data.controllers = controllersRes.value
        adminAvailable = true
      } else if (!isPermissionOrMissing(controllersRes.error)) {
        errors.controllers = errorMessage(controllersRes.error)
      }
      if (poolsRes.ok) {
        data.fleetPools = poolsRes.value.fleet_pools ?? []
        adminAvailable = true
      } else if (!isPermissionOrMissing(poolsRes.error)) {
        errors.fleetPools = errorMessage(poolsRes.error)
      }
      if (clustersRes.ok) {
        data.clusters = clustersRes.value.clusters ?? []
        adminAvailable = true
      } else if (!isPermissionOrMissing(clustersRes.error)) {
        errors.clusters = errorMessage(clustersRes.error)
      }
      data.adminTopologyAvailable = adminAvailable

      setState({
        key: requestKey,
        data,
        loading: false,
        errors,
      })
    }

    void run()
    return () => controller.abort()
  }, [nonce, projectId, testId])

  return {
    data: state.data,
    loading: Boolean(testId) && state.loading,
    errors: state.errors,
    reload,
  }
}
