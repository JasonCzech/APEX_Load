// Lazy-import preload lists without the chunks their host has already loaded.
//
// For each dynamic import, Vite lists every chunk in the imported chunk's
// static graph so the preload helper can fetch them in parallel. The chunk
// that runs the import() has already evaluated its own static imports, so the
// part of that list inside the host's static graph only repeats files the page
// has loaded. The helper skips them at run time; the list still carries their
// names and indices. In the shell entry this is the lazy-import table that the
// Initial shell budget pays for: every route import repeats the vendor,
// workspace-shared and API chunks the shell loaded on first paint.
//
// The filter drops only JavaScript chunks in the host's static closure. Vite
// passes CSS outside resolveDependencies and keeps it, and leaves the HTML
// entry's modulepreload links (hostType 'html') to this function unchanged.
// The bundle budget reads static graphs from the manifest, not from these
// lists, so route budgets measure the same files.

/**
 * Returns the files in a bundle chunk's static import closure, the chunk
 * included. Unknown files give an empty set.
 */
export function staticImportClosure(bundle, fileName) {
  const closure = new Set()
  const pending = [fileName]
  while (pending.length > 0) {
    const file = pending.pop()
    if (closure.has(file)) continue
    const chunk = bundle[file]
    if (!chunk || chunk.type !== 'chunk') continue
    closure.add(file)
    pending.push(...chunk.imports)
  }
  return closure
}

/**
 * Creates a Vite plugin that records the output bundle and a matching
 * build.modulePreload.resolveDependencies that removes the host chunk's
 * already-loaded static imports from each lazy import's preload list.
 */
export function createLoadedDependencyFilter() {
  let bundle = null
  const closures = new Map()

  const plugin = {
    name: 'apexload:preload-without-loaded-chunks',
    apply: 'build',
    generateBundle: {
      // Record the bundle before Vite's import analysis writes preload lists.
      order: 'pre',
      handler(_options, outputBundle) {
        bundle = outputBundle
        closures.clear()
      },
    },
  }

  function resolveDependencies(_filename, deps, context) {
    if (!bundle || context.hostType !== 'js') return deps
    let loaded = closures.get(context.hostId)
    if (!loaded) {
      loaded = staticImportClosure(bundle, context.hostId)
      closures.set(context.hostId, loaded)
    }
    return deps.filter(dep => !loaded.has(dep))
  }

  return { plugin, resolveDependencies }
}
