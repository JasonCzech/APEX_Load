import { readStoredString, writeStoredString } from '../utils/browserStorage'

export type CommandCenterRightRailTab = 'details' | 'groups' | 'options' | 'help'

export const COMMAND_CENTER_RIGHT_RAIL_COLLAPSED_KEY = 'apexload.commandCenter.rightRailCollapsed'
export const COMMAND_CENTER_RIGHT_RAIL_TAB_KEY = 'apexload.commandCenter.rightRailTab'

export function readStoredCommandCenterRightRailCollapsed(): boolean {
  return readStoredString(COMMAND_CENTER_RIGHT_RAIL_COLLAPSED_KEY) === 'true'
}

export function writeStoredCommandCenterRightRailCollapsed(collapsed: boolean): void {
  writeStoredString(COMMAND_CENTER_RIGHT_RAIL_COLLAPSED_KEY, collapsed ? 'true' : 'false')
}

export function readStoredCommandCenterRightRailTab(): CommandCenterRightRailTab {
  const stored = readStoredString(COMMAND_CENTER_RIGHT_RAIL_TAB_KEY)
  if (stored === 'details' || stored === 'groups' || stored === 'options' || stored === 'help') {
    return stored
  }
  return 'details'
}

export function writeStoredCommandCenterRightRailTab(tab: CommandCenterRightRailTab): void {
  writeStoredString(COMMAND_CENTER_RIGHT_RAIL_TAB_KEY, tab)
}

export interface ChartZoomSpanState {
  startMs?: number
  endMs?: number
}

export function isDistinctChartZoomSpan(span: ChartZoomSpanState): boolean {
  return (
    typeof span.startMs === 'number'
    && Number.isFinite(span.startMs)
    && typeof span.endMs === 'number'
    && Number.isFinite(span.endMs)
    && span.startMs !== span.endMs
  )
}
