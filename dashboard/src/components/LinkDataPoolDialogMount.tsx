import { lazy, Suspense, type ComponentProps } from 'react'
import LazyLoadBoundary from './LazyLoadBoundary'

const LinkDataPoolDialog = lazy(() => import('./LinkDataPoolDialog'))

export type LinkDataPoolDialogMountProps = ComponentProps<typeof LinkDataPoolDialog>

/** Loads the link dialog on first use, so the editor bundle does not carry it. */
export default function LinkDataPoolDialogMount(props: LinkDataPoolDialogMountProps) {
  return (
    <LazyLoadBoundary
      dialog
      title="The link data pool dialog could not be loaded."
      onDismiss={props.onClose}
    >
      <Suspense fallback={null}>
        <LinkDataPoolDialog {...props} />
      </Suspense>
    </LazyLoadBoundary>
  )
}
