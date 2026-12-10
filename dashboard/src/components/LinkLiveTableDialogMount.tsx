import { lazy, Suspense, type ComponentProps } from 'react'
import LazyLoadBoundary from './LazyLoadBoundary'

const LinkLiveTableDialog = lazy(() => import('./LinkLiveTableDialog'))

export type LinkLiveTableDialogMountProps = ComponentProps<typeof LinkLiveTableDialog>

/** Loads the live table link dialog on first use, so the editor bundle does not carry it. */
export default function LinkLiveTableDialogMount(props: LinkLiveTableDialogMountProps) {
  return (
    <LazyLoadBoundary
      dialog
      title="The link live table dialog could not be loaded."
      onDismiss={props.onClose}
    >
      <Suspense fallback={null}>
        <LinkLiveTableDialog {...props} />
      </Suspense>
    </LazyLoadBoundary>
  )
}
