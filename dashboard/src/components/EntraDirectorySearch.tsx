import { useState } from 'react'
import { ApiError, request } from '../hooks/apiClient'

type DirectoryItem = { id: string; display_name: string; user_principal_name?: string }

export default function EntraDirectorySearch({ kind, onSelect }: {
  kind: 'groups' | 'users'
  onSelect: (item: DirectoryItem) => void
}) {
  const [value, setValue] = useState('')
  const [items, setItems] = useState<DirectoryItem[]>([])
  const [message, setMessage] = useState('')
  const [loading, setLoading] = useState(false)

  const search = async () => {
    setLoading(true)
    setMessage('')
    setItems([])
    try {
      const result = await request<{ items: DirectoryItem[] }>(`/auth/directory/${kind}?search=${encodeURIComponent(value.trim())}`)
      setItems(result.items)
      if (!result.items.length) setMessage('No matching directory entries.')
    } catch (cause) {
      setMessage(cause instanceof ApiError && cause.status === 501
        ? 'Graph is disabled. Enter the Entra object ID.'
        : 'Directory search is unavailable.')
    } finally {
      setLoading(false)
    }
  }

  return <div>
    <label>{kind === 'groups' ? 'Find security group' : 'Find Microsoft user'}
      <input disabled={loading} value={value} maxLength={128} onChange={event => setValue(event.target.value)} />
    </label>
    <button type="button" className="btn btn-secondary" disabled={loading || value.trim().length < 2} onClick={() => { void search() }}>Search</button>
    {message && <p role="status">{message}</p>}
    {items.map(item => <button key={item.id} type="button" className="btn btn-secondary" onClick={() => {
      onSelect(item)
      setItems([])
    }}>{[item.display_name, item.user_principal_name].filter(Boolean).join(' · ') || item.id}</button>)}
  </div>
}
