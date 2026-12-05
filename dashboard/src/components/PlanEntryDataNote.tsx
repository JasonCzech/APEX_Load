/** What an entry's overrides change. */
export default function PlanEntryDataNote({ sequential }: { sequential: boolean }) {
  return (
    <p className="setting-desc pp-field-help">
      An override here replaces the data a script supplies under the same name; the rest stays as the scripts set it.
      {sequential && <> Each entry runs with its own run-scoped live tables, so rows do not pass from one entry to the next; use a project live table for that.</>}
    </p>
  )
}
