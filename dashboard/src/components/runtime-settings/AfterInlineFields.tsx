import type { ReactNode } from 'react'

/**
 * Calls `children` when React renders this element, which is after the
 * enclosing component's render function has returned and so after every
 * field() call of that render, however the JSX orders them.
 */
export function AfterInlineFields({ children }: { children: () => ReactNode }) {
  return <>{children()}</>
}
