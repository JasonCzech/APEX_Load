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
  const tabRefs = useRef<Partial<Record<ScriptJsonSidebarTab, HTMLButtonElement | null>>>({})
  useEffect(() => {
    tabRefs.current[activeTab]?.scrollIntoView?.({ block: 'nearest', inline: 'nearest' })
  }, [activeTab])
  return (
    <div className="script-json-sidebar-header">
      <span className="script-json-sidebar-header-title sr-only">{title}</span>
      <TabList className="script-json-sidebar-tabs ux-underline-tabs" role="tablist" aria-label="Script JSON companion panel">
        <button id="script-json-companion-tab-insights" ref={el => { tabRefs.current.insights = el }} type="button" role="tab" aria-selected={activeTab === 'insights'} aria-controls={activeTab === 'insights' ? 'script-json-companion-panel-insights' : undefined} className={`script-json-sidebar-tab ux-underline-tab ${activeTab === 'insights' ? 'active' : ''}`} onClick={() => onChange('insights')} tabIndex={(activeTab === 'insights') ? 0 : -1}>
          Insights
        </button>
        <button id="script-json-companion-tab-auto-params" ref={el => { tabRefs.current['auto-params'] = el }} type="button" role="tab" aria-selected={activeTab === 'auto-params'} aria-controls={activeTab === 'auto-params' ? 'script-json-companion-panel-auto-params' : undefined} className={`script-json-sidebar-tab ux-underline-tab ${activeTab === 'auto-params' ? 'active' : ''}`} onClick={() => onChange('auto-params')} tabIndex={(activeTab === 'auto-params') ? 0 : -1}>
          Parameters
        </button>
        {hasDetailsTab && (
          <button id="script-json-companion-tab-details" ref={el => { tabRefs.current.details = el }} type="button" role="tab" aria-selected={activeTab === 'details'} aria-controls={activeTab === 'details' ? 'script-json-companion-panel-details' : undefined} className={`script-json-sidebar-tab ux-underline-tab ${activeTab === 'details' ? 'active' : ''}`} onClick={() => onChange('details')} tabIndex={(activeTab === 'details') ? 0 : -1}>
            Details
          </button>
        )}
        <button id="script-json-companion-tab-help" ref={el => { tabRefs.current.help = el }} type="button" role="tab" aria-selected={activeTab === 'help'} aria-controls={activeTab === 'help' ? 'script-json-companion-panel-help' : undefined} className={`script-json-sidebar-tab ux-underline-tab ${activeTab === 'help' ? 'active' : ''}`} onClick={() => onChange('help')} tabIndex={(activeTab === 'help') ? 0 : -1}>
          Help
        </button>
        <button id="script-json-companion-tab-agent" ref={el => { tabRefs.current.agent = el }} type="button" role="tab" aria-selected={activeTab === 'agent'} aria-controls={activeTab === 'agent' ? 'script-json-companion-panel-agent' : undefined} className={`script-json-sidebar-tab ux-underline-tab ${activeTab === 'agent' ? 'active' : ''}`} onClick={() => onChange('agent')} tabIndex={(activeTab === 'agent') ? 0 : -1}>
          Agent
        </button>
      </TabList>
    </div>
  )
}
