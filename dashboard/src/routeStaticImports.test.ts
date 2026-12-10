import { describe, expect, it } from 'vitest'
import ts from 'typescript'

// scripts/check-bundle-budget.mjs forbids CodeMirror and Three.js on the
// initial shell, the Scripts library route and the Test execution route, and
// caps each route's static JavaScript. One static import of a module that
// reaches CodeMirror (for example a runtime-settings model importing the
// editor utilities, which import @codemirror/lang-json) pulls the whole
// shared CodeMirror language chunk onto that route. The bundle check only runs
// on a production build, so this walks the same static import graph from the
// sources and names the chain that reaches a forbidden package.

const sources = import.meta.glob<string>([
  '/src/**/*.{ts,tsx}',
  '!/src/**/*.{test,spec}.{ts,tsx}',
  '!/src/**/*.d.ts',
  '!/src/test/**',
], { query: '?raw', import: 'default', eager: true })

/** Value imports and re-exports of a module (type-only ones are erased by the build). */
function staticSpecifiers(path: string, text: string): string[] {
  const file = ts.createSourceFile(path, text, ts.ScriptTarget.Latest, false, path.endsWith('.tsx') ? ts.ScriptKind.TSX : ts.ScriptKind.TS)
  const specifiers: string[] = []
  for (const statement of file.statements) {
    if (ts.isImportDeclaration(statement) && ts.isStringLiteral(statement.moduleSpecifier)) {
      const clause = statement.importClause
      if (clause?.isTypeOnly) continue
      const bindings = clause?.namedBindings
      const onlyTypeSpecifiers = clause && !clause.name && bindings && ts.isNamedImports(bindings)
        && bindings.elements.length > 0 && bindings.elements.every(element => element.isTypeOnly)
      if (onlyTypeSpecifiers) continue
      specifiers.push(statement.moduleSpecifier.text)
    } else if (ts.isExportDeclaration(statement) && statement.moduleSpecifier && ts.isStringLiteral(statement.moduleSpecifier)) {
      if (statement.isTypeOnly) continue
      const clause = statement.exportClause
      if (clause && ts.isNamedExports(clause) && clause.elements.length > 0 && clause.elements.every(element => element.isTypeOnly)) continue
      specifiers.push(statement.moduleSpecifier.text)
    }
  }
  return specifiers
}

function resolveSource(importer: string, specifier: string): string | undefined {
  const base = importer.slice(0, importer.lastIndexOf('/'))
  const parts: string[] = []
  for (const part of `${base}/${specifier}`.split('/')) {
    if (part === '..') parts.pop()
    else if (part !== '.' && part !== '') parts.push(part)
  }
  const joined = `/${parts.join('/')}`
  return [joined, `${joined}.ts`, `${joined}.tsx`, `${joined}/index.ts`, `${joined}/index.tsx`].find(candidate => candidate in sources)
}

/** Breadth-first search along static relative imports for an external pattern or local target module. */
function findForbiddenImportChain(
  entry: string,
  options: { external?: RegExp; localTarget?: string },
): string[] | null {
  const previous = new Map<string, string | null>([[entry, null]])
  const queue = [entry]
  const buildChain = (leaf: string, module: string): string[] => {
    const chain = [leaf]
    for (let at: string | null = module; at; at = previous.get(at) ?? null) chain.unshift(at)
    return chain
  }
  while (queue.length > 0) {
    const module = queue.shift()!
    for (const specifier of staticSpecifiers(module, sources[module])) {
      if (!specifier.startsWith('.')) {
        if (options.external?.test(specifier)) return buildChain(specifier, module)
      } else {
        const resolved = resolveSource(module, specifier.split('?')[0])
        if (resolved && resolved === options.localTarget) return buildChain(resolved, module)
        if (resolved && !previous.has(resolved)) {
          previous.set(resolved, module)
          queue.push(resolved)
        }
      }
    }
  }
  return null
}

/** The import chain from entry to the first module that imports a forbidden package, or null. */
function forbiddenImportChain(entry: string, forbidden: RegExp): string[] | null {
  return findForbiddenImportChain(entry, { external: forbidden })
}

/** The import chain from entry to a forbidden local module path, or null. */
function forbiddenLocalImportChain(entry: string, target: string): string[] | null {
  return findForbiddenImportChain(entry, { localTarget: target })
}

const CODEMIRROR = /^(?:@codemirror\/|@lezer\/|@uiw\/(?:react-)?codemirror|codemirror(?:\/|$))/
const CODEMIRROR_OR_THREE = new RegExp(`${CODEMIRROR.source}|^three(?:/|$)`)
const VIRTUAL = /^@tanstack\/(?:react-virtual|virtual-core)(?:\/|$)/

describe('route static imports', () => {
  it('resolves the route entries it guards', () => {
    expect(sources['/src/main.tsx']).toBeTruthy()
    expect(sources['/src/components/ScriptsPage.tsx']).toBeTruthy()
    expect(sources['/src/components/TestExecution.tsx']).toBeTruthy()
    expect(sources['/src/components/scriptEditorRuntimeSettingsModel.ts']).toBeTruthy()
    expect(sources['/src/components/runtime-settings/ScenarioOverrideFields.tsx']).toBeTruthy()
  })

  it('keeps CodeMirror and Three.js off the initial shell', () => {
    expect(forbiddenImportChain('/src/main.tsx', CODEMIRROR_OR_THREE)).toBeNull()
  })

  it('keeps CodeMirror and virtual lists off the Scripts library route', () => {
    expect(forbiddenImportChain('/src/components/ScriptsPage.tsx', CODEMIRROR)).toBeNull()
    expect(forbiddenImportChain('/src/components/ScriptsPage.tsx', VIRTUAL)).toBeNull()
  })

  it('keeps CodeMirror, Three.js, virtual lists, and script-editor models off the Test execution route', () => {
    expect(forbiddenImportChain('/src/components/TestExecution.tsx', CODEMIRROR_OR_THREE)).toBeNull()
    expect(forbiddenImportChain('/src/components/TestExecution.tsx', VIRTUAL)).toBeNull()
    expect(forbiddenLocalImportChain('/src/components/TestExecution.tsx', '/src/components/scriptEditorRuntimeSettingsModel.ts')).toBeNull()
    expect(forbiddenLocalImportChain('/src/components/TestExecution.tsx', '/src/components/runtime-settings/ScenarioOverrideFields.tsx')).toBeNull()
  })

  it('keeps the live table link views out of the script editor chunk', () => {
    for (const lazyOnly of ['LinkLiveTableDialog.tsx', 'LiveTableDatasetWorkspace.tsx', 'scriptLiveTableModel.ts']) {
      expect(forbiddenLocalImportChain('/src/components/ScriptEditor.tsx', `/src/components/${lazyOnly}`)).toBeNull()
    }
  })

  it('keeps the run monitor timeline off the Test execution route', () => {
    // The timeline loads with the Diagnostics tab (React.lazy in TestExecution). A static import
    // of it, direct or through a module that re-exports it, would put it and its evidence panels
    // back on the live run route, whatever name the bundler gives the resulting chunk.
    expect(forbiddenLocalImportChain('/src/components/TestExecution.tsx', '/src/components/RunMonitorTimeline.tsx')).toBeNull()
    // The same holds for the panels the timeline renders, imported on their own, and for the monitor
    // source forms it was split from: none of them belongs on the live run route.
    for (const lazyOnly of ['MonitorRunEvidence.tsx', 'DependencyEvidence.tsx', 'ElasticRunEvidence.tsx', 'RunManagementEvidence.tsx', 'MonitorTimelinePlot.tsx', 'RunMonitoring.tsx']) {
      expect(forbiddenLocalImportChain('/src/components/TestExecution.tsx', `/src/components/${lazyOnly}`)).toBeNull()
    }
  })

  it('keeps the metric SLA table and its model off the Test execution route', () => {
    // The live metric SLA table loads on use (React.lazy in TestExecution and the Command Center). The
    // route itself only polls the status and draws chart limits from metricSlaChartLines, which must not
    // pull in the table, the run report scoreboard it reuses, or the authoring model.
    for (const lazyOnly of ['MetricSlaLiveStatus.tsx', 'runReport/MetricSlaScoreboard.tsx', 'metricSlaModel.ts']) {
      expect(forbiddenLocalImportChain('/src/components/TestExecution.tsx', `/src/components/${lazyOnly}`)).toBeNull()
      expect(forbiddenLocalImportChain('/src/components/metricSlaChartLines.ts', `/src/components/${lazyOnly}`)).toBeNull()
      expect(forbiddenLocalImportChain('/src/components/useMetricSlaLiveStatus.ts', `/src/components/${lazyOnly}`)).toBeNull()
    }
    expect(sources['/src/components/MetricSlaLiveStatus.tsx']).toBeTruthy()
    expect(sources['/src/components/metricSlaChartLines.ts']).toBeTruthy()
  })

  it('loads the report builder only on request, and the composer is gone', () => {
    // EX3.7: the builder (with its capture stage, registry and figure capture)
    // is React.lazy in RunReportPage; a static import would put it in the page
    // chunk, and from any shared module onto other routes. EX6.2 retired the
    // composer: commentary is edited in the builder.
    expect(sources['/src/components/ReportBuilder.tsx']).toBeTruthy()
    for (const lazyOnly of ['ReportBuilder.tsx', 'runReport/blocks/registry.ts', 'runReport/blocks/captureFigure.ts', 'runReport/blocks/BlockStage.tsx']) {
      for (const entry of ['/src/main.tsx', '/src/components/TestExecution.tsx', '/src/components/RunReportPage.tsx']) {
        expect(forbiddenLocalImportChain(entry, `/src/components/${lazyOnly}`), `${entry} → ${lazyOnly}`).toBeNull()
      }
    }
    // The commentary editor ships inside the builder chunk.
    expect(forbiddenLocalImportChain('/src/components/RunReportPage.tsx', '/src/components/runReport/builder/useReportCommentary.ts')).toBeNull()
    expect(sources['/src/components/ReportComposer.tsx']).toBeUndefined()
  })

  it('keeps the virtual list off the Test execution route', () => {
    expect(forbiddenImportChain('/src/components/TestExecution.tsx', /^@tanstack\/(?:react-virtual|virtual-core)(?:\/|$)/)).toBeNull()
  })
})
