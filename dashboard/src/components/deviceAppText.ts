/** A version and build in one phrase ("4.2.0 (120)"); empty when neither is known. */
export function appBuildText(version: string | undefined, build: string | undefined): string {
  if (version && build) return `${version} (${build})`
  return build ? `build ${build}` : version ?? ''
}
