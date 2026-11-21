export type HelpAreaID = 'getting-started' | 'user-guide' | 'admin-guide' | 'general' | 'troubleshooting'
// Existing public URLs remain valid aliases for the consolidated automation area.
export type ApiGuideContentPageID = HelpAreaID | 'mcp' | 'authentication' | 'quick-start'
export const API_GUIDE_DEFAULT_PAGE: ApiGuideContentPageID = 'getting-started'
export const API_GUIDE_CONTENT_PAGE_IDS: ApiGuideContentPageID[] = ['getting-started', 'user-guide', 'admin-guide', 'general', 'troubleshooting', 'mcp', 'authentication', 'quick-start']
export function isApiGuideContentPageID(value: string | null | undefined): value is ApiGuideContentPageID {
  return API_GUIDE_CONTENT_PAGE_IDS.includes(value as ApiGuideContentPageID)
}
