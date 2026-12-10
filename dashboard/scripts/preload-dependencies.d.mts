// Structural types only: importing Vite's types here would pull Node globals
// into the browser test program that type-checks src/vitePreloadDependencies.test.ts.
export interface PreloadBundleChunk {
  type: 'chunk' | 'asset'
  imports?: readonly string[]
}

export type PreloadBundle = Readonly<Record<string, PreloadBundleChunk>>

export interface PreloadDependencyContext {
  hostId: string
  hostType: 'html' | 'js'
}

export function staticImportClosure(bundle: PreloadBundle, fileName: string): Set<string>

export function createLoadedDependencyFilter(): {
  plugin: {
    name: string
    apply: 'build'
    generateBundle: {
      order: 'pre'
      handler: (options: unknown, bundle: PreloadBundle) => void
    }
  }
  resolveDependencies: (filename: string, deps: string[], context: PreloadDependencyContext) => string[]
}
