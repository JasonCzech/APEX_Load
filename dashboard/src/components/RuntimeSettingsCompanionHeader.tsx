import TabList from './ux/TabList'
import { handleTabKey } from './tabKeyboard'
import type { RuntimeSettingsCompanionTab } from './useRuntimeSettingsCompanionState'

export interface RuntimeSettingsCompanionHeaderProps {
  activeTab: RuntimeSettingsCompanionTab
  title: string
  onChange: (tab: RuntimeSettingsCompanionTab) => void
}

export function RuntimeSettingsCompanionHeader({
  activeTab,
  title,
  onChange,
}: RuntimeSettingsCompanionHeaderProps) {
  return (
    <div className="script-json-sidebar-header">
      <span className="script-json-sidebar-header-title">{title}</span>
      <TabList
        className="script-json-sidebar-tabs"
        role="tablist"
        aria-label="Runtime settings companion panel"
        onKeyDown={handleTabKey}
      >
        <button
          id="runtime-companion-tab-help"
          type="button"
          role="tab"
          aria-selected={activeTab === 'help'}
          aria-controls="runtime-companion-panel-help"
          className={`script-json-sidebar-tab ${activeTab === 'help' ? 'active' : ''}`}
          onClick={() => onChange('help')}
          tabIndex={activeTab === 'help' ? 0 : -1}
        >
          Help
        </button>
        <button
          id="runtime-companion-tab-agent"
          type="button"
          role="tab"
          aria-selected={activeTab === 'agent'}
          aria-controls="runtime-companion-panel-agent"
          className={`script-json-sidebar-tab ${activeTab === 'agent' ? 'active' : ''}`}
          onClick={() => onChange('agent')}
          tabIndex={activeTab === 'agent' ? 0 : -1}
        >
          Agent
        </button>
      </TabList>
    </div>
  )
}

export default RuntimeSettingsCompanionHeader
