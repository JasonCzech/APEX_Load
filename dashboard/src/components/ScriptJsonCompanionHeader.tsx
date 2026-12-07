import { useEffect, useRef } from 'react'
import TabList from './ux/TabList'
import type { ScriptJsonSidebarTab } from './scriptEditorJsonModel'

export function ScriptJsonCompanionHeader({
  activeTab,
  hasDetailsTab,
  title,
  onChange,
}: {
  activeTab: ScriptJsonSidebarTab
  hasDetailsTab: boolean
  title: string
  onChange: (tab: ScriptJsonSidebarTab) => void
}) {
  type TopTab = 'context' | 'help' | 'agent'
  const isContextTab = activeTab !== 'help' && activeTab !== 'agent'
  const lastContextTabRef = useRef<Exclude<ScriptJsonSidebarTab, 'help' | 'agent'>>('insights')
  if (isContextTab) {
    lastContextTabRef.current = activeTab === 'details' && !hasDetailsTab ? 'insights' : activeTab
  }
  const activeTopTab: TopTab = activeTab === 'help' ? 'help' : activeTab === 'agent' ? 'agent' : 'context'
  const tabRefs = useRef<Partial<Record<TopTab, HTMLButtonElement | null>>>({})
  useEffect(() => {
    tabRefs.current[activeTopTab]?.scrollIntoView?.({ block: 'nearest', inline: 'nearest' })
  }, [activeTopTab])
  const contextTarget = lastContextTabRef.current === 'details' && !hasDetailsTab ? 'insights' : lastContextTabRef.current
  return (
    <div className="script-json-sidebar-header">
      <span className="script-json-sidebar-header-title sr-only">{title}</span>
      <TabList className="script-json-sidebar-tabs ux-underline-tabs" role="tablist" aria-label="Script JSON companion panel">
        <button id="script-json-companion-tab-context" ref={el => { tabRefs.current.context = el }} type="button" role="tab" aria-selected={activeTopTab === 'context'} aria-controls={activeTopTab === 'context' ? 'script-json-companion-panel-context' : undefined} className={`script-json-sidebar-tab ux-underline-tab ${activeTopTab === 'context' ? 'active' : ''}`} onClick={() => onChange(contextTarget)} tabIndex={activeTopTab === 'context' ? 0 : -1}>
          Context
        </button>
        <button id="script-json-companion-tab-help" ref={el => { tabRefs.current.help = el }} type="button" role="tab" aria-selected={activeTopTab === 'help'} aria-controls={activeTopTab === 'help' ? 'script-json-companion-panel-help' : undefined} className={`script-json-sidebar-tab ux-underline-tab ${activeTopTab === 'help' ? 'active' : ''}`} onClick={() => onChange('help')} tabIndex={activeTopTab === 'help' ? 0 : -1}>
          Help
        </button>
        <button id="script-json-companion-tab-agent" ref={el => { tabRefs.current.agent = el }} type="button" role="tab" aria-selected={activeTopTab === 'agent'} aria-controls={activeTopTab === 'agent' ? 'script-json-companion-panel-agent' : undefined} className={`script-json-sidebar-tab ux-underline-tab ${activeTopTab === 'agent' ? 'active' : ''}`} onClick={() => onChange('agent')} tabIndex={activeTopTab === 'agent' ? 0 : -1}>
          Agent
        </button>
      </TabList>
    </div>
  )
}
