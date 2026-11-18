import type { DataPoolLinking } from './LinkedDatasetWorkspace'
import { usesTableSteps, type DataAliasUsage } from './scriptDataUsageModel'

/**
 * For a name the script reads but does not hold: link a data pool as its
 * default data. Table steps change rows, which a linked data pool cannot.
 */
export default function LinkAliasToDataPool({ item, linking }: { item: DataAliasUsage; linking: DataPoolLinking | undefined }) {
  if (!linking?.onLinkAlias || item.suppliedByScript) return null
  if (usesTableSteps(item)) {
    return (
      <p className="new-test-inline-note">
        Table steps use <code>{item.alias}</code> as a live table, which a scenario supplies. A linked data pool cannot run table steps.
      </p>
    )
  }
  return (
    <p>
      <button type="button" className="btn btn-sm btn-secondary" onClick={() => linking.onLinkAlias!(item.alias)}>Link a data pool</button>{' '}
      <small>Gives this script default data for <code>{item.alias}</code>. A scenario binding with the same name still replaces it.</small>
    </p>
  )
}
