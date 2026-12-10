// @vitest-environment node
import { describe, expect, it } from 'vitest'

import {
  DASHBOARD_HELP_TOPICS,
  getDashboardDefaultHelpTopic,
  getDashboardHelpTopic,
  type DashboardHelpTabKey,
} from './dashboardHelpCatalog'

async function collectHelpTopics(filePath: string): Promise<string[]> {
  // @ts-expect-error Vitest runs in Node, but the dashboard app tsconfig intentionally omits Node types.
  const { readFileSync } = await import('node:fs')
  // @ts-expect-error Vitest runs in Node, but the dashboard app tsconfig intentionally omits Node types.
  const { resolve } = await import('node:path')
  const cwd = (globalThis as typeof globalThis & { process: { cwd: () => string } }).process.cwd()
  const source = readFileSync(resolve(cwd, filePath), 'utf8') as string
  const matches = [
    ...source.matchAll(/data-help-topic="([^"]+)"/g),
    ...source.matchAll(/helpTopic="([^"]+)"/g),
  ]
  return matches.map(match => match[1])
}

describe('dashboardHelpCatalog', () => {
  it('resolves every data-help-topic referenced across Dashboard components', async () => {
    const files = [
      'src/components/DashboardPage.tsx',
      'src/components/DashboardLandingSummary.tsx',
      'src/components/DashboardRightRail.tsx',
      'src/components/LoadComparisonPanel.tsx',
      'src/components/ReleaseTrendPanel.tsx',
      'src/components/AnalysisSavedViews.tsx',
    ]

    const topicLists = await Promise.all(files.map(collectHelpTopics))
    const referencedTopics = Array.from(new Set(topicLists.flat()))
    expect(referencedTopics.length).toBeGreaterThan(25)

    for (const topic of referencedTopics) {
      expect(DASHBOARD_HELP_TOPICS[topic], `Missing topic definition for ${topic}`).toBeDefined()
      expect(DASHBOARD_HELP_TOPICS[topic].title.trim().length).toBeGreaterThan(0)
      expect(DASHBOARD_HELP_TOPICS[topic].summary.trim().length).toBeGreaterThan(0)
    }
  })

  it('provides audience-aware default overview guides for every dashboard tab', () => {
    const tabs: DashboardHelpTabKey[] = ['activity', 'active', 'performance', 'releaseTrend']
    for (const tab of tabs) {
      const adminTopic = getDashboardDefaultHelpTopic(tab, 'admin')
      const userTopic = getDashboardDefaultHelpTopic(tab, 'user')
      expect(adminTopic.id).toBe(`default-${tab}`)
      expect(adminTopic.points?.[adminTopic.points.length - 1]).toContain('live generator readiness')
      expect(userTopic.points?.[userTopic.points.length - 1]).toContain('release quality rollups')
    }
  })

  it('enriches Load comparison topics with dynamic selection context when provided', () => {
    const note = 'Named transaction attempts only; protocol requests are excluded.'
    const populationTopic = getDashboardHelpTopic('load-population', {
      tab: 'performance',
      loadComparisonNote: note,
    })
    const scopeTopic = getDashboardHelpTopic('load-scope', {
      tab: 'performance',
      loadComparisonNote: note,
    })
    const fallbackTopic = getDashboardHelpTopic('nonexistent-topic', {
      tab: 'releaseTrend',
      audience: 'user',
    })

    expect(populationTopic.callout).toContain(note)
    expect(scopeTopic.callout).toContain(note)
    expect(fallbackTopic.id).toBe('default-releaseTrend')
  })
})
