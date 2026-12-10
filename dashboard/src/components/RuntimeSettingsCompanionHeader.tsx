import { useEffect, useRef } from 'react'
import TabList from './ux/TabList'
import type { AuthorCompanionMode, RuntimeSettingsCompanionTab } from './useRuntimeSettingsCompanionState'

interface CompanionHeaderBaseProps {
  title: string
  ariaLabel?: string
  idPrefix?: string
  bothPanelsMounted?: boolean
}

export type RuntimeSettingsCompanionHeaderProps = CompanionHeaderBaseProps & (
  | {
      primaryTab?: undefined
      activeTab: RuntimeSettingsCompanionTab
      onChange: (tab: RuntimeSettingsCompanionTab) => void
    }
  | {
      primaryTab: { label: string }
      activeTab: AuthorCompanionMode
      onChange: (tab: AuthorCompanionMode) => void
    }
)

export function RuntimeSettingsCompanionHeader(props: RuntimeSettingsCompanionHeaderProps) {
  const { title, ariaLabel, idPrefix, bothPanelsMounted = false } = props
  const tabButtonRefs = useRef<Partial<Record<AuthorCompanionMode, HTMLButtonElement | null>>>({})
  const effectivePrefix = idPrefix ?? (props.primaryTab ? 'author-companion' : 'runtime-companion')

  useEffect(() => {
    tabButtonRefs.current[props.activeTab]?.scrollIntoView?.({ block: 'nearest', inline: 'nearest' })
  }, [props.activeTab])

  const handleSelect = (tab: AuthorCompanionMode) => {
    if (props.primaryTab) {
      props.onChange(tab)
      return
    }
    if (tab === 'help' || tab === 'agent') {
      props.onChange(tab)
    }
  }

  return (
    <div className="script-json-sidebar-header">
      <span className="script-json-sidebar-header-title sr-only">{title}</span>
      <TabList
        className="script-json-sidebar-tabs ux-underline-tabs"
        role="tablist"
        aria-label={ariaLabel ?? (props.primaryTab ? `${title} companion panel` : 'Runtime settings companion panel')}
      >
        {props.primaryTab && (
          <button
            ref={el => { tabButtonRefs.current.primary = el }}
            id={`${effectivePrefix}-tab-primary`}
            type="button"
            role="tab"
            aria-selected={props.activeTab === 'primary'}
            aria-controls={props.activeTab === 'primary' ? `${effectivePrefix}-panel-primary` : undefined}
            className={`script-json-sidebar-tab ux-underline-tab ${props.activeTab === 'primary' ? 'active' : ''}`}
            onClick={() => handleSelect('primary')}
            tabIndex={props.activeTab === 'primary' ? 0 : -1}
          >
            {props.primaryTab.label}
          </button>
        )}
        <button
          ref={el => { tabButtonRefs.current.help = el }}
          id={`${effectivePrefix}-tab-help`}
          type="button"
          role="tab"
          aria-selected={props.activeTab === 'help'}
          aria-controls={bothPanelsMounted || props.activeTab === 'help' ? `${effectivePrefix}-panel-help` : undefined}
          className={`script-json-sidebar-tab ux-underline-tab ${props.activeTab === 'help' ? 'active' : ''}`}
          onClick={() => handleSelect('help')}
          tabIndex={props.activeTab === 'help' ? 0 : -1}
        >
          Help
        </button>
        <button
          ref={el => { tabButtonRefs.current.agent = el }}
          id={`${effectivePrefix}-tab-agent`}
          type="button"
          role="tab"
          aria-selected={props.activeTab === 'agent'}
          aria-controls={bothPanelsMounted || props.activeTab === 'agent' ? `${effectivePrefix}-panel-agent` : undefined}
          className={`script-json-sidebar-tab ux-underline-tab ${props.activeTab === 'agent' ? 'active' : ''}`}
          onClick={() => handleSelect('agent')}
          tabIndex={props.activeTab === 'agent' ? 0 : -1}
        >
          Agent
        </button>
      </TabList>
    </div>
  )
}

export default RuntimeSettingsCompanionHeader
