// @vitest-environment jsdom

import { afterEach, describe, expect, it, vi } from 'vitest'

import { bytesToBase64, captureFigure, FIGURE_TOO_LARGE_MESSAGE, FigureCaptureError, figureFrameLayout, MAX_LEGEND_ENTRIES, svgReachesOutside } from './captureFigure'

const SVG_NS = 'http://www.w3.org/2000/svg'

function mountChart(width = 820, height = 138, extra = ''): SVGSVGElement {
  const host = document.createElement('div')
  host.innerHTML = `<svg xmlns="${SVG_NS}" width="${width}" height="${height}" onclick="alert(1)">
    <script>alert(1)</script>
    <defs><linearGradient id="g"><stop offset="0" stop-color="#000"/></linearGradient></defs>
    <a href="https://example.com/"><text>link</text></a>
    <image href="https://example.com/x.png" width="10" height="10"/>
    <rect width="10" height="10" fill="url(#g)" onmouseover="alert(2)"/>
    <path d="M0 0 L10 10" stroke="url(https://example.com/paint)"/>
    ${extra}
  </svg>`
  document.body.appendChild(host)
  return host.querySelector('svg') as SVGSVGElement
}

const decode = (b64: string) => new TextDecoder().decode(Uint8Array.from(atob(b64), char => char.charCodeAt(0)))

afterEach(() => {
  document.body.innerHTML = ''
})

describe('captureFigure', () => {
  it('captures a sanitised SVG with no script, handler or external reference, at the stage size', async () => {
    const rasterize = vi.fn(async () => new Uint8Array([137, 80, 78, 71]))
    const figure = await captureFigure(mountChart(), { title: 'P95', alt: 'P95 over the run' }, { rasterize })
    const svg = decode(figure.svg_b64)
    expect(svg).not.toMatch(/<script/i)
    expect(svg).not.toMatch(/\son[a-z]+=/i)
    expect(svg).not.toMatch(/href="https?:/i)
    expect(svg).not.toMatch(/url\(https?:/i)
    expect(svg).not.toMatch(/<image/i)
    // A local gradient is kept.
    expect(svg).toContain('url(#g)')
    expect(svgReachesOutside(svg)).toBe(false)
    expect(svg).toContain('<title>P95</title>')
    expect(svg).toContain('<desc>P95 over the run</desc>')
    expect(figure.width).toBe(820)
    expect(figure.height).toBe(138)
    // Rasterised at 2x for print.
    expect(rasterize).toHaveBeenCalledWith(expect.any(String), 1640, 276)
    expect(figure.pngWidth).toBe(1640)
    expect(figure.png_b64).toBe(bytesToBase64(new Uint8Array([137, 80, 78, 71])))
  })

  it('keeps the PNG within 2000 pixels a side', async () => {
    const rasterize = vi.fn(async () => new Uint8Array([1]))
    const figure = await captureFigure(mountChart(1600, 400), { title: 'Wide', alt: 'Wide chart' }, { rasterize })
    expect(figure.pngWidth).toBeLessThanOrEqual(2000)
    expect(rasterize).toHaveBeenCalledWith(expect.any(String), 2000, 500)
  })

  it('refuses a chart over the size a report takes, with the documented message', async () => {
    const huge = `<text>${'x'.repeat(600 * 1024)}</text>`
    const capture = captureFigure(mountChart(820, 138, huge), { title: 'Huge', alt: 'Huge chart' }, { rasterize: async () => new Uint8Array([1]) })
    await expect(capture).rejects.toBeInstanceOf(FigureCaptureError)
    await expect(capture).rejects.toThrow(FIGURE_TOO_LARGE_MESSAGE)
  })

  it('refuses a PNG over 1 MiB', async () => {
    const capture = captureFigure(mountChart(), { title: 'P95', alt: 'P95' }, { rasterize: async () => new Uint8Array((1 << 20) + 1) })
    await expect(capture).rejects.toBeInstanceOf(FigureCaptureError)
  })

  it('draws the heading and legend into the figure, since the report prints only the image', async () => {
    const rasterize = vi.fn(async () => new Uint8Array([1]))
    const legend = [{ label: 'P95 response time', color: 'rgb(27, 80, 169)' }, { label: 'Baseline · P95', color: 'url(https://x/)', dashed: true }]
    const figure = await captureFigure(mountChart(), { title: 'P95', alt: 'P95 over the run', heading: 'P95 response time (ms)', legend }, { rasterize })
    const svg = decode(figure.svg_b64)
    expect(svg).toContain('>P95 response time (ms)</text>')
    expect(svg).toContain('>P95 response time</text>')
    expect(svg).toContain('>Baseline · P95</text>')
    expect(svg).toContain('stroke="rgb(27, 80, 169)"')
    // A colour that is not a colour draws muted, never as a reference.
    expect(svg).not.toContain('url(https')
    expect(svg).toContain('stroke-dasharray="5 3"')
    expect(svgReachesOutside(svg)).toBe(false)
    expect(figure.width).toBe(820)
    expect(figure.height).toBeGreaterThan(138 + 26)
    expect(rasterize).toHaveBeenCalledWith(expect.any(String), 1640, figure.height * 2)
  })

  it('wraps, cuts and caps the legend, and sizes the frame by it', () => {
    const many = Array.from({ length: 40 }, (_, index) => ({ label: `Transaction number ${index} · P95 response time`, color: '#123456' }))
    const layout = figureFrameLayout(820, { heading: 'P95 (ms)', legend: many })
    expect(layout.entries).toHaveLength(MAX_LEGEND_ENTRIES + 1)
    expect(layout.entries[MAX_LEGEND_ENTRIES].label).toBe('and 16 more')
    expect(layout.entries[MAX_LEGEND_ENTRIES].item).toBeUndefined()
    // Twenty-five entries of ~300 px wrap to many rows: far more than one row of legend.
    const rows = Math.max(...layout.entries.map(entry => entry.row)) + 1
    expect(rows).toBeGreaterThan(8)
    expect(layout.legendHeight).toBe(rows * 18 + 6)
    expect(layout.headingHeight).toBe(26)
    const wide = figureFrameLayout(300, { legend: [{ label: 'x'.repeat(200), color: '#000' }] })
    expect(wide.entries[0].label.endsWith('…')).toBe(true)
    expect(wide.entries[0].x + 28 + wide.entries[0].label.length * 6.6).toBeLessThanOrEqual(300)
  })

  it('names what reaches outside a figure', () => {
    expect(svgReachesOutside(`<svg xmlns="${SVG_NS}"><rect fill="url('#a')"/></svg>`)).toBe(false)
    expect(svgReachesOutside(`<svg xmlns="${SVG_NS}"><rect fill="url(https://x/y)"/></svg>`)).toBe(true)
    expect(svgReachesOutside(`<svg xmlns="${SVG_NS}"><a href="https://x/"/></svg>`)).toBe(true)
    expect(svgReachesOutside(`<svg xmlns="${SVG_NS}"><rect onload="x()"/></svg>`)).toBe(true)
    expect(svgReachesOutside('<svg')).toBe(true)
  })
})
