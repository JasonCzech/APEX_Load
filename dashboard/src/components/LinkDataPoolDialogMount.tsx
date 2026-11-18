import { lazy, Suspense, type ComponentProps } from 'react'

const LinkDataPoolDialog = lazy(() => import('./LinkDataPoolDialog'))

export type LinkDataPoolDialogMountProps = ComponentProps<typeof LinkDataPoolDialog>

/** Loads the link dialog on first use, so the editor bundle does not carry it. */
export default function LinkDataPoolDialogMount(props: LinkDataPoolDialogMountProps) {
  return (
    <Suspense fallback={null}>
      <LinkDataPoolDialog {...props} />
    </Suspense>
  )
}
