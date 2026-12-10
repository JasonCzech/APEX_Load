import type { ProjectLiveTableRunReference } from '../types/projectLiveTables'
import { sharedAssetsHrefWithReturn } from './sharedAssetsNavigation'

function referenceHref(tableId: string, projectId: string, returnTo?: string): string {
  const currentHash = returnTo || (typeof window === 'undefined' ? '' : window.location.hash)
  const origin = currentHash || '#/dashboard'
  const [base, rawQuery = ''] = origin.split('?')
  const params = new URLSearchParams(rawQuery)
  if (!params.get('projectId')) params.set('projectId', projectId)
  const query = params.toString()
  return sharedAssetsHrefWithReturn('test-data', query ? `${base}?${query}` : base, tableId, 'live')
}

export default function ProjectLiveTableReferences({ tables, projectId, returnTo }: { tables?: ProjectLiveTableRunReference[]; projectId?: string; returnTo?: string }) {
  if (!tables?.length) return null
  return <section className="project-live-table-references" aria-label="Project table references"><h3>Project table references</h3>
    <p>These tables are shared with other runs. Each reference records this run’s attachment; global row counts and operations are not attributed to this run. Open the project table to inspect its current state with current project permissions.</p>
    <ul>{tables.map(table => <li key={table.attachment_id}>
      {projectId ? <a href={referenceHref(table.table_id, projectId, returnTo)}>{table.alias} · {table.group}</a> : <span>{table.alias} · {table.group}</span>}
      {' · '}{table.state.replace(/_/g, ' ')}{' · Recorded revision '}{table.revision}
      <p>Table <code>{table.table_id}</code> · Instance <code>{table.instance_id}</code> · Attachment <code>{table.attachment_id}</code></p>
    </li>)}</ul>
  </section>
}
