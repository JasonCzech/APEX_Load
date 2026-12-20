// Three.js creates UUIDs for scene objects using four Math.random words.
// Keep its version/variant bits and formatting, and leave rendering randomness
// alone. getRandomValues also works on HTTP where randomUUID is unavailable.
export function secureThreeUUIDs(source, id) {
  if (!id.endsWith('/node_modules/three/build/three.core.js')) return

  const start = source.indexOf('function generateUUID() {')
  const end = source.indexOf('const uuid =', start)
  const words = [0, 1, 2, 3].map(i => `const d${i} = Math.random() * 0xffffffff | 0;`).join('\n\t')
  if (start < 0 || end < start || !source.slice(start, end).includes(words)) {
    throw new Error('Three.js UUID implementation changed. Review the Web Crypto transform.')
  }

  return source.slice(0, start) + source.slice(start, end).replace(
    words, 'const [d0, d1, d2, d3] = globalThis.crypto.getRandomValues(new Uint32Array(4));',
  ) + source.slice(end)
}
