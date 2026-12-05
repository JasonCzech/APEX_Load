import type { DataPoolLinking } from './LinkedDatasetWorkspace'
import { usesTableSteps, type DataAliasUsage } from './scriptDataUsageModel'

/**
 * For a name the script reads but does not hold: link a data pool or a live
 * table as its data. Table steps change rows, which only a live table can.
 */
export default function LinkAliasToDataPool({ item, linking }: { item: DataAliasUsage; linking: DataPoolLinking | undefined }) {
  if (!linking || item.suppliedByScript) return null
  if (usesTableSteps(item)) {
    if (!linking.onLinkLiveTableAlias) return null
    return (
      <p>
        <button type="button" className="btn btn-sm btn-secondary" onClick={() => linking.onLinkLiveTableAlias!(item.alias)}>Link a live table</button>{' '}
        <small>Gives this script the table its table steps use.</small>
      </p>
    )
  }
  if (!linking.onLinkAlias && !linking.onLinkLiveTableAlias) return null
  return (
    <p>
      {linking.onLinkAlias && <><button type="button" className="btn btn-sm btn-secondary" onClick={() => linking.onLinkAlias!(item.alias)}>Link a data pool</button>{' '}</>}
      {linking.onLinkLiveTableAlias && <><button type="button" className="btn btn-sm btn-secondary" onClick={() => linking.onLinkLiveTableAlias!(item.alias)}>Link a live table</button>{' '}</>}
      <small>Gives this script default data for <code>{item.alias}</code>. A plan entry or run can still supply its own.</small>
    </p>
  )
}
