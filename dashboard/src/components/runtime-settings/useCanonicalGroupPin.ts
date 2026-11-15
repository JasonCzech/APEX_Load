import { useState } from 'react'
import type { CanonicalRuntimeGroupId } from './canonicalRuntimeTaxonomy'

interface CanonicalGroupPin<L> {
  groupId: CanonicalRuntimeGroupId
  location: L
  shown: boolean
}

/**
 * The canonical group pill the user last clicked, with the panel it opened,
 * for every surface that mounts the rail (Author, debugger, scenario editor).
 * A panel shared by two groups (soap: envelope and WS-Security), or a panel a
 * search hit opened in another group's tab, keeps the clicked pill active
 * while it is shown. The pin lasts only until the user moves: once its panel
 * has been shown, showing any other panel clears it, so coming back later
 * shows the derived group rather than the old pin.
 *
 * Call `pinnedGroup` once per render with whether the panel on screen is the
 * pinned one; it returns the pinned group while that panel is shown.
 */
export function useCanonicalGroupPin<L>() {
  const [pin, setPin] = useState<CanonicalGroupPin<L> | null>(null)
  const pinGroup = (groupId: CanonicalRuntimeGroupId, location: L) => setPin({ groupId, location, shown: false })
  const pinnedGroup = (isShown: (location: L, groupId: CanonicalRuntimeGroupId) => boolean): CanonicalRuntimeGroupId | null => {
    if (!pin) return null
    const shown = isShown(pin.location, pin.groupId)
    // Render-phase updates of this component's own state (React re-renders
    // before committing): mark the pin reached, or drop it once left.
    if (shown && !pin.shown) setPin({ ...pin, shown: true })
    else if (!shown && pin.shown) setPin(null)
    return shown ? pin.groupId : null
  }
  return { pinGroup, pinnedGroup }
}
