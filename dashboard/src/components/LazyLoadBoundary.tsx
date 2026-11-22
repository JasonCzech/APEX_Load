import { Component, useId, useRef, type ErrorInfo, type ReactNode } from 'react'
import { useModalDialog } from '../hooks/useModalDialog'
import { reportClientError } from '../utils/clientErrorReporting'
import { dialogBackdropProps } from './dialogBackdropProps'
import DialogLayer from './ux/DialogLayer'

interface Props {
  children: ReactNode
  title?: string
  className?: string
  onRetry?: () => void
  onDismiss?: () => void
  /** Set when the boundary guards a modal dialog so the fallback portals into DialogLayer as an accessible alertdialog. */
  dialog?: boolean
  /**
   * Set when the boundary sits directly in a <tbody>: the fallback is then one
   * <tr> whose single cell spans this many columns, since a <div> is invalid there.
   */
  tableRowColSpan?: number
}

interface State {
  failed: boolean
}

function renderFallbackContent(
  title: string,
  onRetry: () => void,
  onDismiss?: () => void,
  ids?: { titleId: string; descId: string },
) {
  return (
    <>
      <strong id={ids?.titleId}>{title}</strong>
      <span id={ids?.descId}>The application may have been updated while this page was open.</span>
      <button type="button" className="btn btn-secondary btn-sm" onClick={onRetry}>Reload and retry</button>
      {onDismiss && (
        <button type="button" className="btn btn-ghost btn-sm" onClick={onDismiss}>Dismiss</button>
      )}
    </>
  )
}

function LazyModalFallback({
  className,
  title,
  onRetry,
  onDismiss,
}: {
  className?: string
  title: string
  onRetry: () => void
  onDismiss?: () => void
}) {
  const dialogRef = useRef<HTMLDivElement | null>(null)
  const titleId = useId()
  const descId = useId()
  useModalDialog({ dialogRef, onClose: onDismiss })
  return (
    <DialogLayer>
      <div className="modal-overlay" {...(onDismiss ? dialogBackdropProps(onDismiss) : { role: 'presentation' as const })}>
        <div
          ref={dialogRef}
          className={className || 'lazy-load-error'}
          role="alertdialog"
          aria-modal="true"
          aria-labelledby={titleId}
          aria-describedby={descId}
        >
          {renderFallbackContent(title, onRetry, onDismiss, { titleId, descId })}
        </div>
      </div>
    </DialogLayer>
  )
}

export default class LazyLoadBoundary extends Component<Props, State> {
  state: State = { failed: false }

  static getDerivedStateFromError(): State {
    return { failed: true }
  }

  componentDidCatch(error: Error, info: ErrorInfo) {
    // Keep the application mounted and leave a useful diagnostic in developer
    // tooling without exposing chunk URLs or stack details in the UI.
    console.error('Lazy dashboard surface failed to load', error, info)
    reportClientError('render', error, { component_stack: info.componentStack ?? undefined })
  }

  private retry = () => {
    if (this.props.onRetry) {
      this.props.onRetry()
      this.setState({ failed: false })
      return
    }
    window.location.reload()
  }

  render() {
    if (!this.state.failed) return this.props.children
    const heading = this.props.title || 'This part of the dashboard could not be loaded.'
    if (this.props.dialog) {
      return (
        <LazyModalFallback
          className={this.props.className}
          title={heading}
          onRetry={this.retry}
          onDismiss={this.props.onDismiss}
        />
      )
    }
    const content = renderFallbackContent(heading, this.retry, this.props.onDismiss)
    if (this.props.tableRowColSpan !== undefined) {
      return (
        <tr>
          <td colSpan={this.props.tableRowColSpan}>
            <div className={this.props.className || 'lazy-load-error'} role="alert">{content}</div>
          </td>
        </tr>
      )
    }
    return (
      <div className={this.props.className || 'page-loading lazy-load-error'} role="alert">
        {content}
      </div>
    )
  }
}
