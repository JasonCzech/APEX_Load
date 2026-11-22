import './Access.css'
import { useId } from 'react'
import type { ApplicationRepository, Domain, Project } from '../types'
import type { DirectoryGrantInput } from '../types/auth'
import { emptyEntraGrant, maxEntraGrantOperations, roleOptionsForScope } from './accessUtils'

const scopeLabels = { global: 'Global', domain: 'Domain', application_repository: 'Repository', project: 'Project' } as const

export default function EntraGrantEditor({ grants, onChange, projects, domains, repository, allowGlobal, limitRows = true }: {
  grants: DirectoryGrantInput[]
  onChange: (grants: DirectoryGrantInput[]) => void
  projects: Project[]
  domains: Domain[]
  repository?: ApplicationRepository | null
  allowGlobal: boolean
  limitRows?: boolean
}) {
  const optionsId = useId()
  const update = (index: number, grant: DirectoryGrantInput) => onChange(grants.map((item, i) => i === index ? grant : item))
  return (
    <div className="access-binding-editor" data-setting-field="access.users.bindings">
      {grants.map((grant, index) => (
        <fieldset key={index} className="access-binding-draft-row">
          <legend>Grant {index + 1}</legend>
          <div className="access-binding-draft-grid">
            <label><span>Scope</span><select value={grant.scope_type} onChange={event => update(index, { ...emptyEntraGrant, scope_type: event.target.value as DirectoryGrantInput['scope_type'] })}>
              {Object.entries(scopeLabels).filter(([value]) => value !== 'global' || allowGlobal).map(([value, label]) => <option key={value} value={value}>{label}</option>)}
            </select></label>
            {grant.scope_type !== 'global' && <label><span>{scopeLabels[grant.scope_type]} ID</span>
              <input required value={grant.scope_id} list={optionsId + grant.scope_type} onChange={event => update(index, { ...grant, scope_id: event.target.value })} />
            </label>}
            <label><span>Role</span><select value={grant.role} onChange={event => update(index, { ...grant, role: event.target.value })}>
              {roleOptionsForScope(grant.scope_type).filter(option => option.id !== 'ci_runner').map(option => <option key={option.id} value={option.id}>{option.label}</option>)}
            </select></label>
          </div>
          {(grant.scope_type === 'domain' || grant.scope_type === 'application_repository') && <p>Includes current and future projects in this scope.</p>}
          <button type="button" className="btn btn-secondary" onClick={() => onChange(grants.filter((_, i) => i !== index))}>Remove grant</button>
        </fieldset>
      ))}
      <datalist id={optionsId + 'project'}>{projects.map(project => <option key={project.id} value={project.id}>{project.name}</option>)}</datalist>
      <datalist id={optionsId + 'domain'}>{domains.map(domain => <option key={domain.id} value={domain.id}>{domain.name}</option>)}</datalist>
      <datalist id={optionsId + 'application_repository'}>{repository && <option value={repository.id}>{repository.name}</option>}</datalist>
      <button type="button" className="btn btn-secondary" disabled={limitRows && grants.length >= maxEntraGrantOperations} onClick={() => onChange([...grants, { ...emptyEntraGrant }])}>Add grant</button>
    </div>
  )
}
