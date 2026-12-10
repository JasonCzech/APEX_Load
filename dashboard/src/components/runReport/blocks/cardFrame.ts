import type { ReactNode } from 'react'

import type { CardBlockId } from './types'

/**
 * How a component that draws several report cards (Setup's execution
 * details, the Browser section) lets the page wrap each one in its "Add to
 * report" frame without importing the frame itself: the page passes this, and
 * the component calls it around each card. Omitted, the cards draw as before.
 */
export type CardFrame = (
  block: CardBlockId,
  node: ReactNode,
  options?: { unavailable?: boolean; getView?: () => object | undefined },
) => ReactNode
