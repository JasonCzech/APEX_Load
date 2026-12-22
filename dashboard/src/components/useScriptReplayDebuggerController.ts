import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type KeyboardEvent as ReactKeyboardEvent,
  type PointerEvent as ReactPointerEvent,
  type SetStateAction,
} from 'react'
import type {
  BrowserReplayEvent,
  BrowserReplayReport,
  ScriptDebugAction,
  ScriptDebugBreakpoint,
  ScriptDebugLogEntry,
  ScriptDebugLogLevel,
  ScriptDebugSession,
} from '../types/replay'
import { startPointerDrag } from './pointerDrag'
import { dashboardZoom } from './ux/floatingPlacement'
import {
  debugBreakpointKey,
  debugLogLevelWeight,
  formatDebugLogEntry,
  normalizeStoredBreakpoints,
} from './scriptEditorReplayModel'
import {
  DEBUGGER_LAYOUT_DEFAULTS,
  DEBUGGER_LAYOUT_LIMITS,
  clampDebuggerPaneSize,
  debugStepPathKey,
  resolveDebugRowForEvent,
  type DebuggerResizeKind,
  type ScriptPhaseActionRow,
} from './scriptEditorWorkbench'

export type DebuggerTab = 'variables' | 'run-config' | 'help' | 'agent'
export type DebuggerNarrowPane = 'outline' | 'editor' | 'inspector'
export type DebuggerBottomTab = 'console' | 'timeline' | 'problems'
export type DebugVUserFilter = 'all' | number | readonly number[]

export function selectDebugEvents(
  session: ScriptDebugSession | null,
  report: BrowserReplayReport | null,
): BrowserReplayEvent[] {
  // Indexed WebSocket deltas can overtake the start response or a polling
  // snapshot. Array spread materializes the resulting holes as undefined.
  // Display available evidence until the next full snapshot fills the gap.
  const dense = (events: BrowserReplayEvent[] | undefined) => {
    if (!events) return events
    const present = events.filter((event): event is BrowserReplayEvent => event != null)
    return present.length === events.length ? events : present
  }
  const sessionEvents = dense(session?.events)
  const reportEvents = dense(report?.events)
  if (sessionEvents && reportEvents) return sessionEvents.length >= reportEvents.length ? sessionEvents : reportEvents
  return sessionEvents ?? reportEvents ?? []
}

export function matchesDebugVUserFilter(vuserId: number | undefined, filter: DebugVUserFilter): boolean {
  if (filter === 'all') return true
  if (Array.isArray(filter)) return filter.length === 0 || (vuserId != null && filter.includes(vuserId))
  return vuserId === filter
}

export function filterDebugLogs(
  logs: ScriptDebugLogEntry[],
  clearedAt: number,
  level: ScriptDebugLogLevel | 'all',
  search: string,
  vuserFilter: DebugVUserFilter = 'all',
): ScriptDebugLogEntry[] {
  const searchText = search.trim().toLowerCase()
  return logs
    .slice(clearedAt)
    .filter(entry => matchesDebugVUserFilter(entry.vuser_id, vuserFilter))
    .filter(entry => level === 'all' || debugLogLevelWeight(entry.level) <= debugLogLevelWeight(level))
    .filter(entry => !searchText || formatDebugLogEntry(entry).toLowerCase().includes(searchText))
}

export function buildEventIndexByLocation(events: BrowserReplayEvent[]): Map<string, number> {
  const map = new Map<string, number>()
  events.forEach((event, index) => {
    if (typeof event.action_index !== 'number') return
    const requestIndex = (event.step_path?.length ?? 0) > 1 ? undefined : event.request_index
    map.set(debugBreakpointKey(event.phase, event.action_index, requestIndex), index)
  })
  return map
}

export function buildDebugRowPositionByKey(events: BrowserReplayEvent[]): Map<string, number> {
  const map = new Map<string, number>()
  events.forEach((event, index) => {
    if (typeof event.action_index !== 'number') return
    const key = debugBreakpointKey(event.phase, event.action_index)
    if (!map.has(key)) map.set(key, index)
  })
  return map
}

export function buildEventsByStepPath(events: BrowserReplayEvent[]): Map<string, number[]> {
  const map = new Map<string, number[]>()
  events.forEach((event, index) => {
    if (typeof event.action_index !== 'number' || !event.step_path || event.step_path.length === 0) return
    const key = debugStepPathKey(event.phase, event.action_index, event.step_path)
    const existing = map.get(key)
    if (existing) existing.push(index)
    else map.set(key, [index])
  })
  return map
}

export function toggleExpandedSequence(current: Set<string>, key: string): Set<string> {
  const next = new Set(current)
  if (next.has(key)) next.delete(key)
  else next.add(key)
  return next
}

export function deriveDebuggerStatus(
  replaying: boolean,
  paused: boolean,
  report: BrowserReplayReport | null,
): 'error' | 'success' | 'running' | 'paused' | 'idle' {
  if (replaying) return paused ? 'paused' : 'running'
  if (report?.stopped) return 'idle'
  if (report) return report.success ? 'success' : 'error'
  return 'idle'
}

function loadPaneSize(kind: DebuggerResizeKind): number {
  try {
    const raw = window.localStorage.getItem(`debugger${kind === 'rail' ? 'RailWidth' : kind === 'vars' ? 'VarsWidth' : 'BottomHeight'}`)
    const parsed = raw ? Number.parseInt(raw, 10) : Number.NaN
    return Number.isFinite(parsed) ? clampDebuggerPaneSize(kind, parsed) : DEBUGGER_LAYOUT_DEFAULTS[kind]
  } catch {
    return DEBUGGER_LAYOUT_DEFAULTS[kind]
  }
}

function debuggerVarsMaximum(target: HTMLElement): number {
  const zoom = dashboardZoom()
  const shell = target.closest('.debugger-shell') as HTMLElement | null
  const shellRectWidth = shell?.getBoundingClientRect().width || 0
  const shellWidth = (shellRectWidth > 0 ? shellRectWidth : window.innerWidth) / zoom
  const railRectWidth = shell?.querySelector<HTMLElement>('.debugger-rail')?.getBoundingClientRect().width || 0
  const railWidth = railRectWidth > 0 ? railRectWidth / zoom : DEBUGGER_LAYOUT_DEFAULTS.rail
  return Math.max(DEBUGGER_LAYOUT_LIMITS.vars.min, Math.round(shellWidth - railWidth - 100))
}

function debuggerBottomMaximum(): number {
  const viewportHeight = typeof window === 'undefined' ? 800 : window.innerHeight
  return Math.max(DEBUGGER_LAYOUT_LIMITS.bottom.min, Math.round((viewportHeight * 0.5) / dashboardZoom()))
}

function currentDebugAncestorKeys(action?: ScriptDebugAction): Set<string> {
  const keys = new Set<string>()
  if (!action) return keys
  const isLeaf = action.request_index != null || (action.step_path?.length ?? 0) > 0
  if (!isLeaf) return keys
  const base = debugBreakpointKey(action.phase, action.action_index)
  keys.add(base)
  const path = action.step_path ?? []
  for (let index = 1; index < path.length; index += 1) {
    keys.add(`${base}|${path.slice(0, index).join('/')}`)
  }
  if (path.length > 0) keys.add(debugStepPathKey(action.phase, action.action_index, path))
  return keys
}

function readStoredBreakpoints(key: string): ScriptDebugBreakpoint[] | null {
  try {
    const raw = window.localStorage.getItem(key)
    return raw ? normalizeStoredBreakpoints(JSON.parse(raw)) : null
  } catch {
    return null // storage unavailable, or a malformed saved list
  }
}

interface UseScriptReplayDebuggerControllerOptions {
  browserReplaySession: ScriptDebugSession | null
  debugActionRows: ScriptPhaseActionRow[]
  expandedReplayEvent: number | null
  replayReport: BrowserReplayReport | null
  replaying: boolean
  scriptId?: string | null
}

export function useScriptReplayDebuggerController({
  browserReplaySession,
  debugActionRows,
  expandedReplayEvent,
  replayReport,
  replaying,
  scriptId,
}: UseScriptReplayDebuggerControllerOptions) {
  const [debugBreakpoints, rawSetDebugBreakpoints] = useState<ScriptDebugBreakpoint[]>([])
  const debugBreakpointsRef = useRef<ScriptDebugBreakpoint[]>(debugBreakpoints)
  debugBreakpointsRef.current = debugBreakpoints
  const setDebugBreakpoints = useCallback((update: SetStateAction<ScriptDebugBreakpoint[]>) => {
    const next = typeof update === 'function' ? update(debugBreakpointsRef.current) : update
    debugBreakpointsRef.current = next
    rawSetDebugBreakpoints(next)
  }, [])
  const [debuggerTab, setDebuggerTab] = useState<DebuggerTab>('variables')
  const [debuggerSettingsOpen, setDebuggerSettingsOpen] = useState(false)
  const [debuggerReadinessOpen, setDebuggerReadinessOpen] = useState(false)
  const [debuggerRailCollapsed, setDebuggerRailCollapsed] = useState(() => {
    try { return window.localStorage.getItem('debuggerRailCollapsed') === 'true' } catch { return false }
  })
  const [debugDetailCollapsed, setDebugDetailCollapsed] = useState(false)
  const [narrowPane, setNarrowPane] = useState<DebuggerNarrowPane>('editor')
  const [debuggerBottomTab, setDebuggerBottomTab] = useState<DebuggerBottomTab>('console')
  const [debugRawLevel, setDebugRawLevel] = useState<ScriptDebugLogLevel | 'all'>('all')
  const [debugVUserFilter, setDebugVUserFilter] = useState<DebugVUserFilter>('all')
  const [debugRawSearch, setDebugRawSearch] = useState('')
  const [debugRawAutoScroll, setDebugRawAutoScroll] = useState(true)
  useEffect(() => {
    setDebugVUserFilter('all')
  }, [browserReplaySession?.id, scriptId])
  const [debugRawClearedAt, setDebugRawClearedAt] = useState(0)
  const [debugRailFilter, setDebugRailFilter] = useState('')
  const [expandedDebugSequences, setExpandedDebugSequences] = useState<Set<string>>(() => new Set())
  const [debuggerRailWidth, setDebuggerRailWidth] = useState(() => loadPaneSize('rail'))
  const [debuggerVarsWidth, setDebuggerVarsWidth] = useState(() => loadPaneSize('vars'))
  const [debuggerDetailElement, setDebuggerDetailElement] = useState<HTMLElement | null>(null)
  const [debuggerVarsActualWidth, setDebuggerVarsActualWidth] = useState<number | null>(null)
  const [debuggerVarsMaximumWidth, setDebuggerVarsMaximumWidth] = useState(() => Math.max(DEBUGGER_LAYOUT_LIMITS.vars.min, Math.round(window.innerWidth / dashboardZoom() - 100)))
  const [debuggerBottomHeight, setDebuggerBottomHeight] = useState(() => loadPaneSize('bottom'))
  const [debuggerBottomMaximumHeight, setDebuggerBottomMaximumHeight] = useState(() => debuggerBottomMaximum())
  const [activeDebuggerResize, setActiveDebuggerResize] = useState<DebuggerResizeKind | null>(null)
  const debugRawOutputRef = useRef<HTMLDivElement | null>(null)
  const debuggerSettingsRef = useRef<HTMLDivElement | null>(null)
  const debuggerSettingsBtnRef = useRef<HTMLButtonElement | null>(null)
  const debuggerReadinessRef = useRef<HTMLDivElement | null>(null)
  const debuggerReadinessBtnRef = useRef<HTMLButtonElement | null>(null)

  const debugEvents = useMemo(
    () => selectDebugEvents(browserReplaySession, replayReport),
    [browserReplaySession, replayReport],
  )
  const selectedReplayEventIndex = expandedReplayEvent != null && expandedReplayEvent >= 0 && expandedReplayEvent < debugEvents.length
    ? expandedReplayEvent
    : null
  const selectedReplayEvent = selectedReplayEventIndex != null ? debugEvents[selectedReplayEventIndex] : null
  const selectedDebugRow = useMemo(
    () => resolveDebugRowForEvent(debugActionRows, selectedReplayEvent),
    [debugActionRows, selectedReplayEvent],
  )
  const currentDebugAction = replaying ? browserReplaySession?.current_action : undefined
  const currentDebugActionKey = currentDebugAction
    ? debugBreakpointKey(
        currentDebugAction.phase,
        currentDebugAction.action_index,
        (currentDebugAction.step_path?.length ?? 0) > 1 ? undefined : currentDebugAction.request_index,
      )
    : null
  const currentDebugStepKey = currentDebugAction && (currentDebugAction.step_path?.length ?? 0) > 0
    ? debugStepPathKey(currentDebugAction.phase, currentDebugAction.action_index, currentDebugAction.step_path ?? [])
    : null
  const debugFilteredLogs = useMemo(
    () => filterDebugLogs(browserReplaySession?.logs || [], debugRawClearedAt, debugRawLevel, debugRawSearch, debugVUserFilter),
    [browserReplaySession?.logs, debugRawClearedAt, debugRawLevel, debugRawSearch, debugVUserFilter],
  )
  const debugRawOutputText = useMemo(() => debugFilteredLogs.map(formatDebugLogEntry).join('\n\n'), [debugFilteredLogs])
  const debuggerStatusState = deriveDebuggerStatus(replaying, browserReplaySession?.status === 'paused', replayReport)
  const eventIndexByLocation = useMemo(() => buildEventIndexByLocation(debugEvents), [debugEvents])
  const debugRowPositionByKey = useMemo(() => buildDebugRowPositionByKey(debugEvents), [debugEvents])
  const eventsByStepPath = useMemo(() => buildEventsByStepPath(debugEvents), [debugEvents])
  const currentDebugAncestorKeySet = useMemo(() => currentDebugAncestorKeys(currentDebugAction), [currentDebugAction])
  const effectiveExpandedDebugSequences = useMemo(() => {
    const next = new Set(expandedDebugSequences)
    currentDebugAncestorKeySet.forEach(key => next.add(key))
    return next
  }, [currentDebugAncestorKeySet, expandedDebugSequences])

  const toggleDebugSequenceExpanded = useCallback((key: string) => {
    setExpandedDebugSequences(current => toggleExpandedSequence(current, key))
  }, [])

  useEffect(() => {
    if (selectedReplayEvent || (replaying && currentDebugAction)) {
      setDebugDetailCollapsed(false)
    }
  }, [currentDebugAction, replaying, selectedReplayEvent])

  useEffect(() => {
    try {
      window.localStorage.setItem('debuggerRailWidth', debuggerRailWidth.toString())
      window.localStorage.setItem('debuggerVarsWidth', debuggerVarsWidth.toString())
      window.localStorage.setItem('debuggerBottomHeight', debuggerBottomHeight.toString())
    } catch { /* storage may be unavailable */ }
  }, [debuggerBottomHeight, debuggerRailWidth, debuggerVarsWidth])

  useEffect(() => {
    const updateBottomMax = () => setDebuggerBottomMaximumHeight(debuggerBottomMaximum())
    updateBottomMax()
    window.addEventListener('resize', updateBottomMax)
    const rootStyleObserver = typeof MutationObserver === 'undefined' || typeof document === 'undefined'
      ? null
      : new MutationObserver(updateBottomMax)
    if (rootStyleObserver) {
      rootStyleObserver.observe(document.documentElement, { attributes: true, attributeFilter: ['style'] })
    }
    return () => {
      window.removeEventListener('resize', updateBottomMax)
      rootStyleObserver?.disconnect()
    }
  }, [])

  // Keep the splitter's accessible value in sync with the rendered track when
  // a saved width is constrained by a smaller window. Preserve the saved width
  // until the operator actually resizes it again.
  useEffect(() => {
    if (!debuggerDetailElement || debugDetailCollapsed) return
    const updateSize = () => {
      const width = debuggerDetailElement.getBoundingClientRect().width / dashboardZoom()
      setDebuggerVarsActualWidth(width > 0 ? Math.round(width) : null)
      setDebuggerVarsMaximumWidth(debuggerVarsMaximum(debuggerDetailElement))
    }
    updateSize()
    window.addEventListener('resize', updateSize)
    const observer = typeof ResizeObserver === 'undefined' ? null : new ResizeObserver(updateSize)
    observer?.observe(debuggerDetailElement)
    const shell = debuggerDetailElement.closest('.debugger-shell')
    if (shell) observer?.observe(shell)
    const rootStyleObserver = typeof MutationObserver === 'undefined' || typeof document === 'undefined'
      ? null
      : new MutationObserver(updateSize)
    if (rootStyleObserver) {
      rootStyleObserver.observe(document.documentElement, { attributes: true, attributeFilter: ['style'] })
    }
    return () => {
      window.removeEventListener('resize', updateSize)
      observer?.disconnect()
      rootStyleObserver?.disconnect()
    }
  }, [debugDetailCollapsed, debuggerDetailElement, debuggerRailCollapsed, debuggerRailWidth])

  useEffect(() => {
    if (!debugRawAutoScroll || !debugRawOutputRef.current) return
    debugRawOutputRef.current.scrollTop = debugRawOutputRef.current.scrollHeight
  }, [debugRawAutoScroll, debugRawOutputText])

  // A script's saved breakpoints are read while rendering, when its key
  // changes, so they are in place before anything is saved. Read in an effect,
  // they raced the save effect of the same commit, which wrote the list not
  // yet replaced over them (and under StrictMode's second mount, read that
  // back). Another saved script, or a new draft, starts from its own
  // breakpoints or none; a draft that is first saved keeps the ones it has.
  const breakpointStorageKey = scriptId ? `apexload.debug.breakpoints.${scriptId}` : null
  const [loadedBreakpointKey, setLoadedBreakpointKey] = useState<string | null>(null)
  if (loadedBreakpointKey !== breakpointStorageKey) {
    setLoadedBreakpointKey(breakpointStorageKey)
    const stored = breakpointStorageKey ? readStoredBreakpoints(breakpointStorageKey) : null
    if (stored) {
      debugBreakpointsRef.current = stored
      rawSetDebugBreakpoints(stored)
    } else if (loadedBreakpointKey !== null) {
      debugBreakpointsRef.current = []
      rawSetDebugBreakpoints([])
    }
  }
  useEffect(() => {
    if (!breakpointStorageKey || loadedBreakpointKey !== breakpointStorageKey) return
    try { window.localStorage.setItem(breakpointStorageKey, JSON.stringify(debugBreakpoints.filter(bp => !bp.once))) } catch { /* storage may be unavailable */ }
  }, [breakpointStorageKey, debugBreakpoints, loadedBreakpointKey])

  useEffect(() => {
    if (!debuggerSettingsOpen) return
    const onDown = (event: globalThis.MouseEvent) => {
      const target = event.target as Node
      if (debuggerSettingsRef.current?.contains(target)) return
      if (debuggerSettingsBtnRef.current?.contains(target)) return
      if (target instanceof Element && target.closest('[data-debug-options-trigger]')) return
      setDebuggerSettingsOpen(false)
    }
    const onKeyDown = (event: globalThis.KeyboardEvent) => {
      if (event.key === 'Escape') {
        event.preventDefault()
        setDebuggerSettingsOpen(false)
        debuggerSettingsBtnRef.current?.focus()
      }
    }
    window.addEventListener('mousedown', onDown)
    window.addEventListener('keydown', onKeyDown)
    return () => {
      window.removeEventListener('mousedown', onDown)
      window.removeEventListener('keydown', onKeyDown)
    }
  }, [debuggerSettingsOpen])

  useEffect(() => {
    if (!debuggerReadinessOpen) return
    const onDown = (event: globalThis.MouseEvent) => {
      const target = event.target as Node
      if (debuggerReadinessRef.current?.contains(target)) return
      if (debuggerReadinessBtnRef.current?.contains(target)) return
      setDebuggerReadinessOpen(false)
    }
    const onKeyDown = (event: globalThis.KeyboardEvent) => {
      if (event.key === 'Escape') {
        event.preventDefault()
        setDebuggerReadinessOpen(false)
        debuggerReadinessBtnRef.current?.focus()
      }
    }
    window.addEventListener('mousedown', onDown)
    window.addEventListener('keydown', onKeyDown)
    return () => {
      window.removeEventListener('mousedown', onDown)
      window.removeEventListener('keydown', onKeyDown)
    }
  }, [debuggerReadinessOpen])

  const handleDebuggerResizeKeyDown = useCallback((kind: DebuggerResizeKind, event: ReactKeyboardEvent<HTMLDivElement>) => {
    const limits = DEBUGGER_LAYOUT_LIMITS[kind]
    const step = limits.step * (event.shiftKey ? 2 : 1)
    const maxBottom = debuggerBottomMaximum()
    const rawVarsWidth = kind === 'vars' ? (event.currentTarget.parentElement?.getBoundingClientRect().width || 0) : 0
    const currentValue = kind === 'rail'
      ? debuggerRailWidth
      : kind === 'vars'
        ? (rawVarsWidth > 0 ? rawVarsWidth / dashboardZoom() : debuggerVarsWidth)
        : Math.min(maxBottom, debuggerBottomHeight)
    let nextValue: number | null = null
    if (kind === 'bottom') {
      if (event.key === 'ArrowUp') nextValue = currentValue + step
      else if (event.key === 'ArrowDown') nextValue = currentValue - step
    } else if (kind === 'rail') {
      if (event.key === 'ArrowRight') nextValue = currentValue + step
      else if (event.key === 'ArrowLeft') nextValue = currentValue - step
    } else {
      if (event.key === 'ArrowLeft') nextValue = currentValue + step
      else if (event.key === 'ArrowRight') nextValue = currentValue - step
    }
    if (event.key === 'Home') nextValue = limits.min
    if (event.key === 'End') nextValue = kind === 'vars' ? debuggerVarsMaximum(event.currentTarget) : kind === 'bottom' ? maxBottom : limits.max
    if (nextValue === null) return
    event.preventDefault()
    if (kind === 'rail') setDebuggerRailWidth(clampDebuggerPaneSize('rail', nextValue))
    else if (kind === 'vars') setDebuggerVarsWidth(Math.min(debuggerVarsMaximum(event.currentTarget), clampDebuggerPaneSize('vars', nextValue)))
    else setDebuggerBottomHeight(Math.min(maxBottom, clampDebuggerPaneSize('bottom', nextValue)))
  }, [debuggerBottomHeight, debuggerRailWidth, debuggerVarsWidth])

  const startDebuggerDrag = useCallback((kind: DebuggerResizeKind, event: ReactPointerEvent<HTMLElement>) => {
    const zoom = dashboardZoom()
    const startX = event.clientX
    const startY = event.clientY
    const startRail = debuggerRailWidth
    const rawVarsWidth = kind === 'vars' ? (event.currentTarget.parentElement?.getBoundingClientRect().width || 0) : 0
    const startVars = kind === 'vars'
      ? (rawVarsWidth > 0 ? rawVarsWidth / zoom : debuggerVarsWidth)
      : debuggerVarsWidth
    const maxBottom = kind === 'bottom' ? debuggerBottomMaximum() : 0
    const startBottom = kind === 'bottom' ? Math.min(maxBottom, debuggerBottomHeight) : debuggerBottomHeight
    const maxVars = kind === 'vars' ? debuggerVarsMaximum(event.currentTarget) : 0
    const started = startPointerDrag(event, {
      cursor: kind === 'bottom' ? 'row-resize' : 'col-resize',
      onMove: moveEvent => {
        if (kind === 'rail') setDebuggerRailWidth(clampDebuggerPaneSize('rail', startRail + (moveEvent.clientX - startX) / zoom))
        else if (kind === 'vars') setDebuggerVarsWidth(Math.min(maxVars, clampDebuggerPaneSize('vars', startVars - (moveEvent.clientX - startX) / zoom)))
        else setDebuggerBottomHeight(Math.min(maxBottom, clampDebuggerPaneSize('bottom', startBottom - (moveEvent.clientY - startY) / zoom)))
      },
      onEnd: () => setActiveDebuggerResize(null),
    })
    if (started) setActiveDebuggerResize(kind)
  }, [debuggerBottomHeight, debuggerRailWidth, debuggerVarsWidth])

  useEffect(() => {
    try { window.localStorage.setItem('debuggerRailCollapsed', String(debuggerRailCollapsed)) } catch { /* storage may be unavailable */ }
  }, [debuggerRailCollapsed])

  const resetDebuggerPaneSize = useCallback((kind: DebuggerResizeKind) => {
    if (kind === 'rail') setDebuggerRailWidth(DEBUGGER_LAYOUT_DEFAULTS.rail)
    else if (kind === 'vars') setDebuggerVarsWidth(DEBUGGER_LAYOUT_DEFAULTS.vars)
    else setDebuggerBottomHeight(DEBUGGER_LAYOUT_DEFAULTS.bottom)
  }, [])

  const resetLayout = useCallback(() => {
    setDebuggerRailWidth(DEBUGGER_LAYOUT_DEFAULTS.rail)
    setDebuggerVarsWidth(DEBUGGER_LAYOUT_DEFAULTS.vars)
    setDebuggerBottomHeight(DEBUGGER_LAYOUT_DEFAULTS.bottom)
    setDebuggerRailCollapsed(false)
    setDebugDetailCollapsed(false)
  }, [])

  return {
    resetLayout,
    resetDebuggerPaneSize,
    activeDebuggerResize,
    currentDebugAction,
    currentDebugAncestorKeys: currentDebugAncestorKeySet,
    currentDebugActionKey,
    currentDebugStepKey,
    debugBreakpoints,
    debugBreakpointsRef,
    debuggerRailCollapsed,
    debugDetailCollapsed,
    setDebuggerRailCollapsed,
    narrowPane,
    debugEvents,
    debugFilteredLogs,
    debuggerBottomHeight,
    debuggerBottomMaximumHeight,
    debuggerBottomTab,
    debuggerRailWidth,
    debuggerReadinessBtnRef,
    debuggerReadinessOpen,
    debuggerReadinessRef,
    debuggerSettingsBtnRef,
    debuggerSettingsOpen,
    debuggerSettingsRef,
    debuggerStatusState,
    debuggerTab,
    debuggerVarsWidth,
    debuggerVarsActualWidth,
    debuggerVarsMaximumWidth,
    setDebuggerDetailElement,
    debugRailFilter,
    debugRawAutoScroll,
    debugRawLevel,
    debugRawOutputRef,
    debugRawOutputText,
    debugRawSearch,
    debugVUserFilter,
    debugRowPositionByKey,
    effectiveExpandedDebugSequences,
    eventIndexByLocation,
    eventsByStepPath,
    handleDebuggerResizeKeyDown,
    selectedDebugRow,
    selectedReplayEvent,
    selectedReplayEventIndex,
    setDebugBreakpoints,
    setDebugDetailCollapsed,
    setNarrowPane,
    setDebuggerBottomTab,
    setDebuggerReadinessOpen,
    setDebuggerSettingsOpen,
    setDebuggerTab,
    setDebugRailFilter,
    setDebugRawAutoScroll,
    setDebugRawClearedAt,
    setDebugRawLevel,
    setDebugRawSearch,
    setDebugVUserFilter,
    startDebuggerDrag,
    toggleDebugSequenceExpanded,
  }
}
