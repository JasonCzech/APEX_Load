import { describe, expect, it } from 'vitest'

import type { MetricsHistoryPoint } from '../types'
import { buildLoadImpactModel, type LoadImpactCell } from './loadImpactModel'
import {
  buildLoadImpactDistribution,
  buildMonotoneCubicPath,
} from './loadImpactDistributionModel'

function makeCell(values: number[], metricId: 'avgMs' | 'errorPct' | 'tps' = 'avgMs', vusers = 20): LoadImpactCell {
  const points: MetricsHistoryPoint[] = values.map((val, index) => ({
    time: `10:00:${String(index).padStart(2, '0')}`,
    timestampMs: Date.parse('2026-11-28T16:00:00Z') + index * 1000,
    vusers,
    tps: metricId === 'tps' ? val : 10,
    avgMs: metricId === 'avgMs' ? val : 100,
    errorPct: metricId === 'errorPct' ? val : 0,
    p50: 90,
    p90: 120,
    p99: 150,
  }))
  const model = buildLoadImpactModel(points)
  const row = model.rows.find(candidate => candidate.metric.id === metricId)
  if (!row || !row.cells[0]) {
    throw new Error(`Expected cell for ${metricId}`)
  }
  return row.cells[0]
}

describe('loadImpactDistributionModel', () => {
  it.each([
    {
      name: 'symmetric sample',
      values: [90, 95, 100, 100, 105, 110],
      expectedShape: 'Symmetric' as const,
      expectedMean: 100,
      expectedMedian: 100,
    },
    {
      name: 'right-skewed latency tail',
      values: [80, 82, 85, 86, 88, 90, 92, 115, 160, 240],
      expectedShape: 'Right-skewed' as const,
      expectedMean: 111.8,
      expectedMedian: 89,
    },
    {
      name: 'left-skewed throughput dip',
      values: [15, 40, 85, 92, 94, 95, 96, 97, 98, 99],
      expectedShape: 'Left-skewed' as const,
      expectedMean: 81.1,
      expectedMedian: 94.5,
    },
  ])('computes exact summary stats and shape classification for $name', ({ values, expectedShape, expectedMean, expectedMedian }) => {
    const cell = makeCell(values)
    const dist = buildLoadImpactDistribution(cell)

    expect(dist.status).toBe('distribution')
    expect(dist.stats).not.toBeNull()
    expect(dist.stats!.count).toBe(values.length)
    expect(dist.stats!.mean).toBeCloseTo(expectedMean, 3)
    expect(dist.stats!.median).toBeCloseTo(expectedMedian, 3)
    expect(dist.stats!.shapeLabel).toBe(expectedShape)
    expect(dist.stats!.stdDev).toBeGreaterThan(0)
    expect(dist.stats!.withinOneSigmaPct).toBeGreaterThan(0)
    expect(dist.stats!.withinTwoSigmaPct).toBeGreaterThanOrEqual(dist.stats!.withinOneSigmaPct!)
  })

  it('conserves every interval across histogram bins including the maximum value', () => {
    const values = [101, 104, 108, 110, 112, 115, 118, 121, 124, 127, 130, 135, 142, 150]
    const cell = makeCell(values)
    const dist = buildLoadImpactDistribution(cell)

    expect(dist.status).toBe('distribution')
    const totalCount = dist.bins.reduce((sum, bin) => sum + bin.count, 0)
    expect(totalCount).toBe(values.length)
    expect(dist.bins[0].x0).toBe(101)
    expect(dist.bins[dist.bins.length - 1].x1).toBe(150)
    expect(dist.bins[dist.bins.length - 1].points.some(p => p.value === 150)).toBe(true)

    const assignedValues = dist.bins.flatMap(bin => bin.points.map(p => p.value)).sort((a, b) => a - b)
    expect(assignedValues).toEqual([...values].sort((a, b) => a - b))
  })

  it('evaluates finite non-negative KDE and Gaussian curves and clamps non-negative domains', () => {
    const values = [0, 0, 0.1, 0.2, 0.4, 0.5, 0.9, 1.3, 1.8]
    const cell = makeCell(values, 'errorPct')
    const dist = buildLoadImpactDistribution(cell)

    expect(dist.nonNegativeDomain).toBe(true)
    expect(dist.domainMin).toBe(0)
    expect(dist.curve).toHaveLength(96)
    for (const point of dist.curve) {
      expect(Number.isFinite(point.x)).toBe(true)
      expect(Number.isFinite(point.kdeDensity)).toBe(true)
      expect(Number.isFinite(point.gaussianDensity)).toBe(true)
      expect(point.kdeDensity).toBeGreaterThanOrEqual(0)
      expect(point.gaussianDensity).toBeGreaterThanOrEqual(0)
    }

    // KDE peak should lie near the dense cluster (around 0..0.5), not at the sparse tail
    const peakPoint = dist.curve.reduce((best, curr) => (curr.kdeDensity > best.kdeDensity ? curr : best))
    expect(peakPoint.x).toBeLessThan(1.0)
  })

  it('handles sparse (n = 0, 1, 2) and constant (min === max) edge cases cleanly', () => {
    const emptyCell: LoadImpactCell = {
      ...makeCell([100]),
      average: undefined,
      min: undefined,
      max: undefined,
      sampleCount: 0,
      points: [],
    }
    const emptyDist = buildLoadImpactDistribution(emptyCell)
    expect(emptyDist.status).toBe('sparse')
    expect(emptyDist.stats).toBeNull()
    expect(emptyDist.bins).toEqual([])
    expect(emptyDist.curve).toEqual([])

    const singleDist = buildLoadImpactDistribution(makeCell([125]))
    expect(singleDist.status).toBe('sparse')
    expect(singleDist.stats?.count).toBe(1)
    expect(singleDist.stats?.stdDev).toBeUndefined()
    expect(singleDist.stats?.shapeLabel).toBe('Low sample')
    expect(singleDist.bins[0]?.zScore).toBeUndefined()
    expect(singleDist.rug).toHaveLength(1)

    const pairDist = buildLoadImpactDistribution(makeCell([100, 140]))
    expect(pairDist.status).toBe('sparse')
    expect(pairDist.stats?.count).toBe(2)
    expect(pairDist.stats?.mean).toBe(120)
    expect(pairDist.stats?.stdDev).toBeCloseTo(Math.sqrt(800), 6)
    expect(pairDist.bins[0]?.zScore).toBe(0)

    const constantDist = buildLoadImpactDistribution(makeCell([0, 0, 0, 0, 0], 'errorPct'))
    expect(constantDist.status).toBe('constant')
    expect(constantDist.stats?.stdDev).toBe(0)
    expect(constantDist.stats?.shapeLabel).toBe('Constant')
    expect(constantDist.bins[0]?.zScore).toBeUndefined()
    expect(constantDist.domainMin).toBe(0)
    expect(constantDist.domainMax).toBeGreaterThan(0)
  })

  it('bounds bin count and flags Tukey outliers when a cell contains extreme spikes', () => {
    const values = [...Array.from({ length: 19 }, (_, idx) => 95 + (idx % 6) * 2), 4500]
    const dist = buildLoadImpactDistribution(makeCell(values))

    expect(dist.status).toBe('distribution')
    expect(dist.bins.length).toBeGreaterThanOrEqual(5)
    expect(dist.bins.length).toBeLessThanOrEqual(20)
    expect(dist.stats!.outlierCount).toBe(1)
    expect(dist.rug.filter(item => item.isOutlier)).toHaveLength(1)
    expect(dist.curve.every(pt => Number.isFinite(pt.kdeDensity) && pt.kdeDensity >= 0)).toBe(true)
  })

  it('aligns joint x-domain and comparison KDE curve when a sibling load bucket is supplied', () => {
    const lowLoad = makeCell([75, 82, 88, 92, 95, 99, 105], 'avgMs', 10)
    const highLoad = makeCell([180, 195, 210, 225, 240, 260, 290], 'avgMs', 40)
    const dist = buildLoadImpactDistribution(lowLoad, highLoad)

    expect(dist.domainMax).toBeGreaterThan(290)
    expect(dist.comparisonSummary).toMatchObject({
      bucketId: highLoad.bucket.id,
      count: 7,
      hasCurve: true,
    })
    expect(dist.curve.every(pt => typeof pt.comparisonKdeDensity === 'number' && pt.comparisonKdeDensity >= 0)).toBe(true)
  })

  it('generates monotone cubic SVG paths without NaN or baseline overshoot', () => {
    const pts = [
      { x: 0, y: 180 },
      { x: 20, y: 180 },
      { x: 40, y: 60 },
      { x: 60, y: 180 },
      { x: 80, y: 180 },
    ]
    const { linePath, areaPath } = buildMonotoneCubicPath(pts, 180)
    expect(linePath).toContain('M 0.00 180.00')
    expect(linePath).not.toContain('NaN')
    expect(areaPath).toContain('Z')

    // Monotone segments between flat (y=180) and peak (y=60) should keep all control y values <= 180
    const yControlMatches = Array.from(linePath.matchAll(/C [\d.-]+ ([\d.-]+), [\d.-]+ ([\d.-]+), [\d.-]+ ([\d.-]+)/g))
    for (const match of yControlMatches) {
      expect(Number(match[1])).toBeLessThanOrEqual(180)
      expect(Number(match[2])).toBeLessThanOrEqual(180)
      expect(Number(match[3])).toBeLessThanOrEqual(180)
    }
  })

  it('prevents variance overflow and NaN curves on extreme finite outliers with zero IQR', () => {
    const dist = buildLoadImpactDistribution(makeCell([0, 0, 0, 0, 1e160]))
    expect(dist.status).toBe('distribution')
    expect(Number.isFinite(dist.stats!.stdDev)).toBe(true)
    expect(Number.isFinite(dist.domainMax)).toBe(true)
    expect(dist.curve.every(pt => Number.isFinite(pt.kdeDensity) && Number.isFinite(pt.gaussianDensity))).toBe(true)
  })

  it('bins extreme negative-to-positive and identical boundary values without Infinity/NaN overflow', () => {
    const extremeSpan = buildLoadImpactDistribution(makeCell([-1e308, 0, 1e308]))
    expect(extremeSpan.status).toBe('distribution')
    expect(extremeSpan.bins.reduce((sum, bin) => sum + bin.count, 0)).toBe(3)
    expect(extremeSpan.bins.every(bin =>
      Number.isFinite(bin.x0)
      && Number.isFinite(bin.x1)
      && Number.isFinite(bin.midpoint)
      && Number.isFinite(bin.density)
      && (bin.zScore === undefined || Number.isFinite(bin.zScore)),
    )).toBe(true)
    expect(extremeSpan.curve).toHaveLength(96)
    expect(extremeSpan.curve.every(pt =>
      Number.isFinite(pt.x)
      && Number.isFinite(pt.kdeDensity)
      && Number.isFinite(pt.kdeCount)
      && Number.isFinite(pt.gaussianDensity)
      && Number.isFinite(pt.gaussianCount),
    )).toBe(true)

    const extremeConstant = buildLoadImpactDistribution(makeCell([Number.MAX_VALUE, Number.MAX_VALUE, Number.MAX_VALUE]))
    expect(extremeConstant.status).toBe('constant')
    expect(Number.isFinite(extremeConstant.stats!.mean)).toBe(true)
    expect(extremeConstant.stats!.mean).toBe(Number.MAX_VALUE)
    expect(Number.isFinite(extremeConstant.bins[0]!.midpoint)).toBe(true)
    expect(Number.isFinite(extremeConstant.domainMin)).toBe(true)
    expect(Number.isFinite(extremeConstant.domainMax)).toBe(true)
    expect(Number.isFinite(extremeConstant.bins[0]!.density)).toBe(true)
    expect(extremeConstant.bins[0]!.zScore).toBeUndefined()

    const bimodalExtreme = buildLoadImpactDistribution(makeCell([-1.6e308, -1.6e308, 1.6e308, 1.6e308]))
    expect(Number.isFinite(bimodalExtreme.stats!.stdDev)).toBe(true)
    expect(bimodalExtreme.bins.every(bin => Number.isFinite(bin.density))).toBe(true)

    const pairExtreme = buildLoadImpactDistribution(makeCell([-1.7e308, 1.7e308]))
    expect(Number.isFinite(pairExtreme.stats!.stdDev)).toBe(true)

    const nearlyCancelingExtreme = buildLoadImpactDistribution(makeCell([-1e308, 1e308, 1]))
    expect(nearlyCancelingExtreme.stats!.cvPct).toBeUndefined()

    const subnormalDist = buildLoadImpactDistribution(makeCell([0, 1e-310, 2e-310]))
    expect(subnormalDist.status).toBe('distribution')
    expect(subnormalDist.bins.every(bin => Number.isFinite(bin.density))).toBe(true)
    expect(subnormalDist.curve.every(pt =>
      Number.isFinite(pt.kdeDensity)
      && Number.isFinite(pt.kdeCount)
      && Number.isFinite(pt.gaussianDensity)
      && Number.isFinite(pt.gaussianCount),
    )).toBe(true)

    const hugePeakDensity = buildLoadImpactDistribution(makeCell([0, 2.4e-309, 4.8e-309]))
    expect(hugePeakDensity.curve.every(pt => Number.isFinite(pt.gaussianDensity) && Number.isFinite(pt.gaussianCount))).toBe(true)

    const underflowBinWidth = buildLoadImpactDistribution(makeCell([0, 0, Number.MIN_VALUE]))
    expect(underflowBinWidth.status).toBe('distribution')
    expect(underflowBinWidth.bins.reduce((sum, bin) => sum + bin.count, 0)).toBe(3)
    expect(underflowBinWidth.bins.every(bin => Number.isFinite(bin.density) && bin.x0 < bin.x1)).toBe(true)
    expect(underflowBinWidth.curve.every(pt =>
      Number.isFinite(pt.kdeDensity)
      && Number.isFinite(pt.kdeCount)
      && pt.gaussianCount <= 3,
    )).toBe(true)

    const denseUnderflow = buildLoadImpactDistribution(makeCell([
      0, 0, 0, 0, 1e-323, 1e-323, 1e-323, 1e-323, 2e-323, 2e-323, 2e-323, 2e-323,
    ]))
    expect(denseUnderflow.status).toBe('distribution')
    expect(denseUnderflow.bins.reduce((sum, bin) => sum + bin.count, 0)).toBe(12)
    expect(denseUnderflow.bins.every(bin => Number.isFinite(bin.density) && bin.x0 < bin.x1)).toBe(true)

    const invertedSubnormal = buildLoadImpactDistribution(makeCell([0, 0, 0, 0, 1.5e-323]))
    expect(invertedSubnormal.bins.reduce((sum, bin) => sum + bin.count, 0)).toBe(5)
    expect(invertedSubnormal.bins.every(bin =>
      bin.x0 < bin.x1
      && bin.x0 >= invertedSubnormal.stats!.min
      && bin.x1 <= invertedSubnormal.stats!.max,
    )).toBe(true)

    const ulpCluster = buildLoadImpactDistribution(makeCell([1e16, 1e16, 1e16 + 2]))
    expect(ulpCluster.bins.reduce((sum, bin) => sum + bin.count, 0)).toBe(3)
    expect(ulpCluster.bins.every(bin => bin.x0 < bin.x1 && Number.isFinite(bin.density))).toBe(true)
  })
})
