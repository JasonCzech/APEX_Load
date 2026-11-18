import type { DataPoolLinking } from './LinkedDatasetWorkspace'

/**
 * Data pools this unsaved edit created that the script no longer links
 * (after an undo, from any tab, or handed over by an earlier editor).
 * Deleting one is offered only when nothing uses it and it has not changed
 * since; it is never deleted automatically. Shown at the editor level, so the
 * offer is seen wherever the undo happened.
 */
export default function PoolSessionOffers({ linking }: { linking: DataPoolLinking | undefined }) {
  const offers = linking?.sessionOffers || []
  if (offers.length === 0) return null
  return (
    <section className="new-test-inline-note pool-session-offers" aria-label="Data pools created while editing">
      {offers.map(offer => (
        <p key={offer.pool.poolId}>
          {/* Only the sentence is a live region: the buttons beside it are not announced again. */}
          <span role="status">
            {offer.origin === 'handed'
              ? `An earlier edit of a script in this project created the data pool ${offer.pool.name}, and nothing in this script links it.`
              : offer.origin === 'never-linked'
                ? `You created the data pool ${offer.pool.name} while editing this script, and the script never linked it.`
                : `You created the data pool ${offer.pool.name} while editing this script, and the script no longer links it.`} It stays in Test data.
            {offer.pool.importUnknown !== undefined && ' Whether its rows were imported is not known yet.'}
            {offer.state === 'checking' && ' Checking whether it can be deleted…'}
            {offer.state === 'deleting' && ' Deleting…'}
            {(offer.state === 'kept' || offer.state === 'failed') && offer.problem && ` It is not offered for deletion. ${offer.problem}`}
          </span>{' '}
          {(offer.state === 'ready' || offer.state === 'deleting') && linking?.onDeleteSessionPool && (
            <button type="button" className="btn btn-sm btn-danger" disabled={offer.state === 'deleting'} onClick={() => linking.onDeleteSessionPool!(offer.pool.poolId)}>Delete data pool</button>
          )}{' '}
          {offer.state === 'failed' && linking?.onRecheckSessionPool && (
            <button type="button" className="btn btn-sm btn-secondary" onClick={() => linking.onRecheckSessionPool!(offer.pool.poolId)}>Check again</button>
          )}{' '}
          {offer.state !== 'deleting' && linking?.onKeepSessionPool && <button type="button" className="btn btn-sm btn-ghost" onClick={() => linking.onKeepSessionPool!(offer.pool.poolId)}>Keep it</button>}
        </p>
      ))}
    </section>
  )
}
