import './parityPanels.css'

interface Props {
  warnings: string[]
  onDismiss: () => void
}

// The warnings a save returned with its success, such as generator host names
// a scale-out controller could not verify yet. Shown until dismissed or the
// next action. The live region stays mounted (empty and screen-reader-only
// when there is nothing to say, so it takes no place in the layout), so a
// screen reader announces the warnings when they are added, which it may not
// do for a region mounted with them.
export default function SaveWarningsNotice({ warnings, onDismiss }: Props) {
  const shown = warnings.length > 0
  return (
    <div
      className={shown ? 'pp-notice-warning' : 'sr-only'}
      role="status"
      aria-live="polite"
      data-testid="save-warnings"
    >
      {shown ? (
        <>
          <strong>Saved with {warnings.length === 1 ? 'a warning' : `${warnings.length} warnings`}</strong>
          {warnings.map(warning => <div key={warning}>{warning}</div>)}
          <button type="button" className="btn btn-secondary btn-sm" onClick={onDismiss}>Dismiss</button>
        </>
      ) : null}
    </div>
  )
}
