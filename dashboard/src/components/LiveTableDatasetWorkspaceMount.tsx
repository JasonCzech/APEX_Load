import { lazy, Suspense, type ComponentProps } from 'react'
import LazyLoadBoundary from './LazyLoadBoundary'
import LoadingState from './ux/LoadingState'

const LiveTableDatasetWorkspace = lazy(() => import('./LiveTableDatasetWorkspace'))

/** Loads the live table dataset view on first use, so the editor bundle does not carry it. */
export default function LiveTableDatasetWorkspaceMount(props: ComponentProps<typeof LiveTableDatasetWorkspace>) {
  return (
    <LazyLoadBoundary title="The live table view could not be loaded.">
      <Suspense fallback={<LoadingState what="live table" inline />}>
        <LiveTableDatasetWorkspace {...props} />
      </Suspense>
    </LazyLoadBoundary>
  )
}
