import { useEffect, useState } from 'react'
import { parseAuthHosts } from './authHosts'
import { runtimeConfigFieldLabel } from '../types/generated/runtimeConfigCatalog'

// AuthHostsField edits config.http.auth.hosts as a comma-separated list. The
// draft text is kept locally so typing a trailing comma does not reformat the
// field; the parsed list is committed on every change. An override mount
// passes its Inherit placeholder; the example then moves into a hint.
export default function AuthHostsField({ hosts, onChange, inheritPlaceholder }: { hosts?: string[]; onChange: (hosts: string[] | undefined) => void; inheritPlaceholder?: string }) {
  const joined = (hosts || []).join(', ')
  const [draft, setDraft] = useState(joined)
  useEffect(() => {
    setDraft(current => (parseAuthHosts(current).join(', ') === joined ? current : joined))
  }, [joined])
  return (
    <label className="full-width" data-catalog-path="config.http.auth.hosts"><span>{runtimeConfigFieldLabel('http.auth.hosts')}</span>
      <input
        aria-label="Auth hosts"
        value={draft}
        placeholder={inheritPlaceholder ?? 'Every host (e.g. shop.example.com, api.example.com:8443)'}
        onChange={event => {
          setDraft(event.target.value)
          const parsed = parseAuthHosts(event.target.value)
          onChange(parsed.length > 0 ? parsed : undefined)
        }}
      />
      {inheritPlaceholder && <small className="form-hint" data-field-example="http.auth.hosts">For example shop.example.com, api.example.com:8443</small>}
    </label>
  )
}
