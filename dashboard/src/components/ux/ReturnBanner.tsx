import { returnToOriginLabel } from '../returnToOriginLabel'
import { sanitizeReturnToOrigin } from '../sharedAssetsNavigation'

interface ReturnBannerProps {
  returnTo?: string | null
  owner: 'shared-assets' | 'settings' | 'access' | 'tests' | 'monitoring' | 'scripts'
  className?: string
}

/** Shared contextual return bar linking back to the sanitized originating workflow hash. */
export default function ReturnBanner({ returnTo, owner, className }: ReturnBannerProps) {
  const validReturnTo = sanitizeReturnToOrigin(returnTo, owner)
  if (!validReturnTo) return null
  return (
    <nav className={className ? `ux-return-banner ${className}` : 'ux-return-banner'} aria-label="Return navigation">
      <a className="btn btn-secondary btn-sm" href={validReturnTo}>
        {returnToOriginLabel(validReturnTo)}
      </a>
    </nav>
  )
}
