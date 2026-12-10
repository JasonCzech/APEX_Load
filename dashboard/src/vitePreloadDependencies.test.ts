import { describe, expect, it } from 'vitest'

import { createLoadedDependencyFilter, staticImportClosure } from '../scripts/preload-dependencies.mjs'

// vite.config.ts passes this filter to build.modulePreload.resolveDependencies.
// A lazy import's preload list must keep every chunk the host has not loaded;
// only the host's own static import closure may be left out.
const chunk = (imports: string[] = []) => ({ type: 'chunk' as const, imports })

const bundle = {
  'assets/index.js': chunk(['assets/vendor.js', 'assets/workspace-shared.js']),
  'assets/vendor.js': chunk(),
  'assets/workspace-shared.js': chunk(['assets/vendor.js']),
  'assets/RunReportPage.js': chunk(['assets/vendor.js', 'assets/report-models.js']),
  'assets/report-models.js': chunk(['assets/workspace-shared.js']),
  'assets/ReportBuilder.js': chunk(['assets/RunReportPage.js', 'assets/report-models.js', 'assets/builder-only.js']),
  'assets/builder-only.js': chunk(),
  'assets/index.css': { type: 'asset' as const },
}

function recordedFilter() {
  const filter = createLoadedDependencyFilter()
  filter.plugin.generateBundle.handler({}, bundle)
  return filter
}

describe('staticImportClosure', () => {
  it('follows static imports transitively and includes the chunk itself', () => {
    expect([...staticImportClosure(bundle, 'assets/index.js')].sort()).toEqual([
      'assets/index.js', 'assets/vendor.js', 'assets/workspace-shared.js',
    ])
  })

  it('returns an empty set for unknown files and assets', () => {
    expect(staticImportClosure(bundle, 'assets/missing.js').size).toBe(0)
    expect(staticImportClosure(bundle, 'assets/index.css').size).toBe(0)
  })
})

describe('createLoadedDependencyFilter', () => {
  it('drops only the JavaScript chunks the importing chunk already loaded', () => {
    const { resolveDependencies } = recordedFilter()
    const deps = ['assets/RunReportPage.js', 'assets/vendor.js', 'assets/report-models.js', 'assets/workspace-shared.js']
    expect(resolveDependencies('assets/RunReportPage.js', deps, { hostId: 'assets/index.js', hostType: 'js' }))
      .toEqual(['assets/RunReportPage.js', 'assets/report-models.js'])
  })

  it('judges each host by its own static closure', () => {
    const { resolveDependencies } = recordedFilter()
    const deps = ['assets/ReportBuilder.js', 'assets/RunReportPage.js', 'assets/report-models.js', 'assets/builder-only.js', 'assets/vendor.js']
    expect(resolveDependencies('assets/ReportBuilder.js', deps, { hostId: 'assets/RunReportPage.js', hostType: 'js' }))
      .toEqual(['assets/ReportBuilder.js', 'assets/builder-only.js'])
  })

  it('leaves HTML modulepreload lists, unknown hosts and unrecorded builds unchanged', () => {
    const deps = ['assets/vendor.js', 'assets/workspace-shared.js']
    expect(recordedFilter().resolveDependencies('assets/index.js', deps, { hostId: 'index.html', hostType: 'html' })).toEqual(deps)
    expect(recordedFilter().resolveDependencies('assets/x.js', deps, { hostId: 'assets/missing.js', hostType: 'js' })).toEqual(deps)
    expect(createLoadedDependencyFilter().resolveDependencies('assets/x.js', deps, { hostId: 'assets/index.js', hostType: 'js' })).toEqual(deps)
  })

  it('records the bundle before Vite writes preload lists, for builds only', () => {
    const { plugin } = createLoadedDependencyFilter()
    expect(plugin.apply).toBe('build')
    expect(plugin.generateBundle.order).toBe('pre')
  })
})
