import { describe, expect, it } from 'vitest'

// The client leaf list (protocolCredentialLeaves) mirrors the controller's
// runtimeProtocolCredentialLeaves. Both sources are read here, so a fixed
// leaf added or re-kinded on one side without the other fails this test.
async function readSource(relative: string): Promise<string> {
  // @ts-expect-error Vitest runs in Node, while the dashboard app intentionally omits Node types.
  const { readFileSync } = await import('node:fs')
  return readFileSync(new URL(relative, import.meta.url), 'utf8') as string
}

const GO_KINDS: Record<string, string> = {
  Secret: 'secret',
  Identity: 'identity',
  URL: 'url',
  SecretName: 'secret_name',
}

describe('protocol credential leaves shared with the server', () => {
  it('lists the same fixed leaves with the same kinds as pkg/api', async () => {
    const goSource = await readSource('../../../../pkg/api/runtime_protocol_sections.go')
    const tsSource = await readSource('./protocolCredentialLeaves.ts')
    const goLeaves = new Map<string, string>()
    for (const match of goSource.matchAll(/stringLeaf\("([a-z_.]+)", runtimeCredential(\w+),/g)) {
      expect(GO_KINDS[match[2]], `Go kind runtimeCredential${match[2]} for ${match[1]}`).toBeDefined()
      goLeaves.set(match[1], GO_KINDS[match[2]])
    }
    const tsLeaves = new Map<string, string>()
    for (const match of tsSource.matchAll(/stringLeaf\('([a-z_.]+)', '(\w+)',/g)) {
      tsLeaves.set(match[1], match[2])
    }
    expect(goLeaves.size).toBeGreaterThan(10)
    expect(Object.fromEntries([...tsLeaves].sort())).toEqual(Object.fromEntries([...goLeaves].sort()))
  })
})
