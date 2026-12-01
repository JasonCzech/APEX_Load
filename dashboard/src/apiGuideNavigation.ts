import {
  API_GUIDE_CONTENT_PAGE_IDS,
  API_GUIDE_DEFAULT_PAGE,
  isApiGuideContentPageID,
  type ApiGuideContentPageID,
  type HelpAreaID,
} from './apiGuideRouteIds'
import { preserveWorkspaceScopeHref } from './workspaceScopeHref'

export {
  API_GUIDE_CONTENT_PAGE_IDS,
  API_GUIDE_DEFAULT_PAGE,
  isApiGuideContentPageID,
  type ApiGuideContentPageID,
  type HelpAreaID,
}
export type ApiGuideToggleID = ApiGuideContentPageID | 'swagger' | 'repo-guide'
export type ApiGuideToggleOption = { value: HelpAreaID; label: string }
export const API_GUIDE_TOGGLE_OPTIONS: ApiGuideToggleOption[] = [
  { value: 'getting-started', label: 'Getting Started' },
  { value: 'user-guide', label: 'User Guide' },
  { value: 'general', label: 'API & Automation' },
  { value: 'troubleshooting', label: 'Troubleshooting' },
]
export function apiGuideToggleOptions({ includeAdminGuide }: { includeAdminGuide: boolean }): ApiGuideToggleOption[] {
  return includeAdminGuide
    ? [...API_GUIDE_TOGGLE_OPTIONS.slice(0, 2), { value: 'admin-guide', label: 'Administration' }, ...API_GUIDE_TOGGLE_OPTIONS.slice(2)]
    : API_GUIDE_TOGGLE_OPTIONS
}
export function helpAreaForPage(page: ApiGuideToggleID): HelpAreaID {
  return ['swagger', 'repo-guide', 'mcp', 'authentication', 'quick-start'].includes(page) ? 'general' : page as HelpAreaID
}

export function apiGuideHashForToggle(value: ApiGuideToggleID, currentHash = typeof window === 'undefined' ? '' : window.location.hash): string {
  if (value === 'swagger') return preserveWorkspaceScopeHref('#/swagger', currentHash)
  if (value === 'repo-guide') return preserveWorkspaceScopeHref('#/docs?article=api-workflows', currentHash)
  const target = value === API_GUIDE_DEFAULT_PAGE ? '#/docs' : `#/docs?guide=${value}`
  return preserveWorkspaceScopeHref(target, currentHash)
}
