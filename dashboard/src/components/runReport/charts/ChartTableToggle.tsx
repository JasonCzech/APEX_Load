/** The run report charts' one switch between the drawing and its data table: a toggle with a fixed name. */
export default function ChartTableToggle({ asTable, onToggle }: { asTable: boolean; onToggle: () => void }) {
  return (
    <button type="button" className="btn btn-ghost btn-sm rr-chart-table-toggle" aria-pressed={asTable} onClick={onToggle}>
      View as table
    </button>
  )
}
