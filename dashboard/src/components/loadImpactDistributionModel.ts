import type { LoadImpactCell, LoadImpactPoint } from './loadImpactModel'

export type DistributionStatus = 'distribution' | 'constant' | 'sparse'
export type DistributionYAxisMode = 'intervals' | 'density'
export type DistributionShapeLabel =
  | 'Symmetric'
  | 'Right-skewed'
  | 'Left-skewed'
  | 'Constant'
  | 'Low sample'

export interface DistributionSummaryStats {
  count: number
  mean: number
  median: number
  q1: number
  q3: number
  iqr: number
  p95: number
  min: number
  max: number
  stdDev?: number
  cvPct?: number
  skewness?: number
  shapeLabel: DistributionShapeLabel
  withinOneSigmaPct?: number
  withinTwoSigmaPct?: number
  lowerFence: number
  upperFence: number
  outlierCount: number
}

export interface DistributionBin {
  index: number
  x0: number
  x1: number
  midpoint: number
  count: number
  sharePct: number
  density: number
  zScore?: number
  points: LoadImpactPoint[]
}

export interface DistributionCurvePoint {
  x: number
  kdeDensity: number
  kdeCount: number
  gaussianDensity: number
  gaussianCount: number
  comparisonKdeDensity?: number
  comparisonKdeCount?: number
}

export interface DistributionRugPoint {
  value: number
  isOutlier: boolean
  binIndex: number
  jitterRank: number
  point: LoadImpactPoint
}

export interface DistributionComparisonSummary {
  bucketId: string
  label: string
  count: number
  mean: number
  median: number
  stdDev?: number
  hasCurve: boolean
}

export interface LoadImpactDistributionModel {
  status: DistributionStatus
  domainMin: number
  domainMax: number
  binWidth: number
  nonNegativeDomain: boolean
  stats: DistributionSummaryStats | null
  bins: DistributionBin[]
  curve: DistributionCurvePoint[]
  rug: DistributionRugPoint[]
  sigmaBands?: {
    oneSigma: [number, number]
    twoSigma: [number, number]
  }
  comparisonSummary?: DistributionComparisonSummary
}

const CURVE_GRID_POINTS = 96
const INV_SQRT_2PI = 1 / Math.sqrt(2 * Math.PI)

function clamp(value: number, min: number, max: number): number {
  return Math.min(max, Math.max(min, value))
}

function safeZScore(value: number, mean: number, stdDev: number): number {
  const diff = value - mean
  if (Number.isFinite(diff)) return diff / stdDev
  const scaled = (value / 2 - mean / 2) / stdDev
  const full = scaled * 2
  return Number.isFinite(full) ? full : scaled
}

function linearQuantile(sortedValues: readonly number[], p: number): number {
  const n = sortedValues.length
  if (n === 0) return 0
  if (n === 1) return sortedValues[0]
  const clampedP = clamp(p, 0, 1)
  const position = clampedP * (n - 1)
  const lower = Math.floor(position)
  const upper = Math.ceil(position)
  if (lower === upper) return sortedValues[lower]
  const weight = position - lower
  return sortedValues[lower] * (1 - weight) + sortedValues[upper] * weight
}

function computeBasicSpread(values: readonly number[]) {
  const n = values.length
  const sorted = [...values].sort((left, right) => left - right)
  const min = sorted[0]
  const max = sorted[n - 1]
  const rawSum = values.reduce((sum, value) => sum + value, 0)
  const fallbackMean = min === max
    ? min
    : clamp(values.reduce((sum, value) => sum + value / n, 0), min, max)
  const mean = Number.isFinite(rawSum) ? rawSum / n : fallbackMean
  const median = linearQuantile(sorted, 0.5)
  const q1 = linearQuantile(sorted, 0.25)
  const q3 = linearQuantile(sorted, 0.75)
  const rawIqr = q3 - q1
  const iqr = Number.isFinite(rawIqr) ? rawIqr : Number.MAX_VALUE
  const p95 = linearQuantile(sorted, 0.95)

  let stdDev: number | undefined
  if (min === max) {
    stdDev = n >= 2 ? 0 : undefined
  } else if (n >= 2) {
    // Scale deviations by maxAbsDev before squaring so extreme finite values
    // (e.g. > 1e154) cannot overflow variance to Infinity and produce NaNs.
    const rawMaxAbsDev = values.reduce((best, value) => Math.max(best, Math.abs(value - mean)), 0)
    if (rawMaxAbsDev === 0) {
      stdDev = 0
    } else if (Number.isFinite(rawMaxAbsDev)) {
      const scaledSumSq = values.reduce((sum, value) => {
        const scaled = (value - mean) / rawMaxAbsDev
        return sum + scaled * scaled
      }, 0)
      const rawStdDev = rawMaxAbsDev * Math.sqrt(Math.max(0, scaledSumSq / (n - 1)))
      stdDev = Number.isFinite(rawStdDev) ? rawStdDev : Number.MAX_VALUE
    } else {
      const halfMean = mean / 2
      const halfMaxAbsDev = values.reduce((best, value) => Math.max(best, Math.abs(value / 2 - halfMean)), 0)
      const scaledSumSq = values.reduce((sum, value) => {
        const scaled = (value / 2 - halfMean) / halfMaxAbsDev
        return sum + scaled * scaled
      }, 0)
      const halfStdDev = halfMaxAbsDev * Math.sqrt(Math.max(0, scaledSumSq / (n - 1)))
      stdDev = Number.isFinite(halfStdDev * 2) ? halfStdDev * 2 : Number.MAX_VALUE
    }
  }

  return { sorted, min, max, mean, median, q1, q3, iqr, p95, stdDev }
}

function computeSilvermanBandwidth(
  n: number,
  min: number,
  max: number,
  stdDev: number,
  iqr: number,
): number {
  const rawSpread = max - min
  const spread = Number.isFinite(rawSpread) ? rawSpread : Number.MAX_VALUE
  const scale = iqr > 0 && Number.isFinite(iqr) ? Math.min(stdDev, iqr / 1.34) : stdDev
  const raw = 0.9 * scale * Math.pow(n, -0.2)
  // Guard against needle spikes when most samples cluster tightly with one outlier.
  const floor = spread / 36
  const resolved = Math.max(raw, floor, 1e-6)
  return Number.isFinite(resolved) ? resolved : Math.max(stdDev, 1e-6)
}

function evaluateGaussianPdf(x: number, mean: number, stdDev: number): number {
  if (stdDev <= 0) return 0
  const z = safeZScore(x, mean, stdDev)
  if (!Number.isFinite(z)) return 0
  const expTerm = Math.exp(-0.5 * z * z)
  if (expTerm === 0) return 0
  const raw = (INV_SQRT_2PI / stdDev) * expTerm
  return Number.isFinite(raw) ? raw : Number.MAX_VALUE
}

function evaluateKdeDensity(
  x: number,
  values: readonly number[],
  bandwidth: number,
  reflectAtZero: boolean,
): number {
  const n = values.length
  if (n === 0 || bandwidth <= 0) return 0
  let sum = 0
  for (let i = 0; i < n; i += 1) {
    const u = safeZScore(x, values[i], bandwidth)
    if (Number.isFinite(u)) {
      sum += Math.exp(-0.5 * u * u)
    }
    if (reflectAtZero) {
      const sumCoord = x + values[i]
      const reflected = Number.isFinite(sumCoord)
        ? sumCoord / bandwidth
        : x / bandwidth + values[i] / bandwidth
      if (Number.isFinite(reflected)) {
        sum += Math.exp(-0.5 * reflected * reflected)
      }
    }
  }
  if (sum === 0) return 0
  const raw = ((sum * INV_SQRT_2PI) / n) / bandwidth
  return Number.isFinite(raw) ? raw : Number.MAX_VALUE
}

function densityToExpectedCount(density: number, n: number, binWidth: number): number {
  if (!Number.isFinite(density) || density <= 0) return 0
  const scaled = density * binWidth * n
  if (Number.isFinite(scaled)) return scaled
  const alt = (density * n) * binWidth
  return Number.isFinite(alt) ? alt : Number.MAX_VALUE
}

function buildStrictBinEdges(min: number, max: number, targetCount: number): number[] | null {
  const spread = max - min
  for (let count = targetCount; count >= 2; count -= 1) {
    const width = spread / count
    if (width <= 0) continue
    const edges = Array.from({ length: count + 1 }, (_, index) =>
      index === 0 ? min : index === count ? max : min + index * width,
    )
    let strictlyAscending = true
    for (let i = 0; i < count; i += 1) {
      if (!(edges[i] < edges[i + 1])) {
        strictlyAscending = false
        break
      }
    }
    if (strictlyAscending) return edges
  }
  return null
}

function isOutlierValue(
  value: number,
  stats: Pick<DistributionSummaryStats, 'iqr' | 'lowerFence' | 'upperFence' | 'mean' | 'stdDev'>,
  status: DistributionStatus,
): boolean {
  if (status !== 'distribution') return false
  if (stats.iqr > 0) {
    return value < stats.lowerFence || value > stats.upperFence
  }
  if (stats.stdDev !== undefined && stats.stdDev > 0) {
    return Math.abs(safeZScore(value, stats.mean, stats.stdDev)) > 2.5
  }
  return false
}

function classifyShape(
  count: number,
  min: number,
  max: number,
  skewness?: number,
): DistributionShapeLabel {
  if (count < 3) return 'Low sample'
  if (min === max) return 'Constant'
  if (skewness !== undefined) {
    if (skewness >= 0.35) return 'Right-skewed'
    if (skewness <= -0.35) return 'Left-skewed'
  }
  return 'Symmetric'
}

export function buildLoadImpactDistribution(
  cell: LoadImpactCell,
  comparisonCell?: LoadImpactCell | null,
): LoadImpactDistributionModel {
  const validPoints = cell.points.filter(point => Number.isFinite(point.value))
  const n = validPoints.length

  if (n === 0) {
    return {
      status: 'sparse',
      domainMin: 0,
      domainMax: 1,
      binWidth: 1,
      nonNegativeDomain: true,
      stats: null,
      bins: [],
      curve: [],
      rug: [],
    }
  }

  const values = validPoints.map(point => point.value)
  const base = computeBasicSpread(values)
  const status: DistributionStatus = n < 3 ? 'sparse' : base.min === base.max ? 'constant' : 'distribution'

  const rawCvPct = base.stdDev !== undefined && Math.abs(base.mean) > 1e-9
    ? (base.stdDev / Math.abs(base.mean)) * 100
    : undefined
  const cvPct = rawCvPct !== undefined && Number.isFinite(rawCvPct) ? rawCvPct : undefined

  let skewness: number | undefined
  if (status === 'distribution' && base.stdDev !== undefined && base.stdDev > 0) {
    const cubedSum = values.reduce((sum, value) => {
      const z = safeZScore(value, base.mean, base.stdDev!)
      return sum + z * z * z
    }, 0)
    skewness = (n / ((n - 1) * (n - 2))) * cubedSum
  }

  let withinOneSigmaPct: number | undefined
  let withinTwoSigmaPct: number | undefined
  if (status === 'distribution' && base.stdDev !== undefined && base.stdDev > 0) {
    let withinOne = 0
    let withinTwo = 0
    for (const value of values) {
      const absZ = Math.abs(safeZScore(value, base.mean, base.stdDev))
      if (absZ <= 1) withinOne += 1
      if (absZ <= 2) withinTwo += 1
    }
    withinOneSigmaPct = (withinOne / n) * 100
    withinTwoSigmaPct = (withinTwo / n) * 100
  }

  const rawLowerFence = base.q1 - 1.5 * base.iqr
  const lowerFence = Number.isFinite(rawLowerFence) ? rawLowerFence : -Number.MAX_VALUE
  const rawUpperFence = base.q3 + 1.5 * base.iqr
  const upperFence = Number.isFinite(rawUpperFence) ? rawUpperFence : Number.MAX_VALUE
  const tempSpreadStats = {
    iqr: base.iqr,
    lowerFence,
    upperFence,
    mean: base.mean,
    stdDev: base.stdDev,
  }
  const outlierCount = values.reduce(
    (count, value) => count + (isOutlierValue(value, tempSpreadStats, status) ? 1 : 0),
    0,
  )

  const stats: DistributionSummaryStats = {
    count: n,
    mean: base.mean,
    median: base.median,
    q1: base.q1,
    q3: base.q3,
    iqr: base.iqr,
    p95: base.p95,
    min: base.min,
    max: base.max,
    stdDev: base.stdDev,
    cvPct,
    skewness,
    shapeLabel: classifyShape(n, base.min, base.max, skewness),
    withinOneSigmaPct,
    withinTwoSigmaPct,
    lowerFence,
    upperFence,
    outlierCount,
  }

  const comparisonPoints = (comparisonCell?.points ?? []).filter(point => Number.isFinite(point.value))
  const comparisonValues = comparisonPoints.map(point => point.value)
  const comparisonSpread = comparisonValues.length > 0 ? computeBasicSpread(comparisonValues) : null
  const comparisonHasCurve = Boolean(
    comparisonSpread && comparisonValues.length >= 3 && comparisonSpread.max > comparisonSpread.min,
  )

  const combinedMin = comparisonSpread ? Math.min(base.min, comparisonSpread.min) : base.min
  const combinedMax = comparisonSpread ? Math.max(base.max, comparisonSpread.max) : base.max
  const nonNegativeDomain = combinedMin >= 0

  const primaryBandwidth = status === 'distribution' && base.stdDev !== undefined && base.stdDev > 0
    ? computeSilvermanBandwidth(n, base.min, base.max, base.stdDev, base.iqr)
    : 0
  const comparisonBandwidth = comparisonHasCurve && comparisonSpread && comparisonSpread.stdDev !== undefined && comparisonSpread.stdDev > 0
    ? computeSilvermanBandwidth(
      comparisonValues.length,
      comparisonSpread.min,
      comparisonSpread.max,
      comparisonSpread.stdDev,
      comparisonSpread.iqr,
    )
    : 0

  let domainMin: number
  let domainMax: number
  if (combinedMax > combinedMin) {
    const rawCombinedSpan = combinedMax - combinedMin
    const combinedSpan = Number.isFinite(rawCombinedSpan) ? rawCombinedSpan : Number.MAX_VALUE
    const rawPad = Math.max(combinedSpan * 0.14, primaryBandwidth * 1.6, comparisonBandwidth * 1.2)
    const pad = Number.isFinite(rawPad) ? rawPad : combinedSpan * 0.14
    const rawMin = combinedMin - pad
    const rawMax = combinedMax + pad
    domainMin = nonNegativeDomain ? Math.max(0, rawMin) : Number.isFinite(rawMin) ? rawMin : combinedMin
    domainMax = Number.isFinite(rawMax) ? rawMax : combinedMax
  } else {
    const anchor = combinedMin
    const rawSpan = anchor === 0 ? 1 : Math.max(Math.abs(anchor) * 0.2, 0.5)
    const span = Number.isFinite(rawSpan) ? rawSpan : Math.abs(anchor) * 0.2
    const rawMin = anchor - span
    const rawMax = anchor + span
    domainMin = nonNegativeDomain
      ? Math.max(0, Number.isFinite(rawMin) ? rawMin : -Number.MAX_VALUE)
      : Number.isFinite(rawMin)
        ? rawMin
        : -Number.MAX_VALUE
    domainMax = Number.isFinite(rawMax) ? rawMax : Number.MAX_VALUE
  }

  let binWidth = 1
  const bins: DistributionBin[] = []

  if (status === 'distribution') {
    const rawSpread = base.max - base.min
    const minBins = Math.min(5, Math.max(3, n))
    const maxBins = n < 12 ? 8 : n < 30 ? 14 : 20

    if (Number.isFinite(rawSpread)) {
      const spread = rawSpread
      const rawIdealWidth = base.iqr > 0
        ? (base.iqr * Math.cbrt(1 / n)) * 2
        : base.stdDev && base.stdDev > 0
          ? (base.stdDev * Math.cbrt(1 / n)) * 3.49
          : spread / Math.ceil(Math.log2(n) + 1)
      const idealWidth = Number.isFinite(rawIdealWidth) ? rawIdealWidth : Number.MAX_VALUE

      const rawBinCount = idealWidth > 0 ? Math.round(spread / idealWidth) : minBins
      const targetBinCount = clamp(rawBinCount, minBins, maxBins)
      const strictEdges = buildStrictBinEdges(base.min, base.max, targetBinCount)

      if (!strictEdges) {
        const rawSpan = domainMax - domainMin
        const safeSpan = Number.isFinite(rawSpan) ? rawSpan * 0.08 : (domainMax / 2 - domainMin / 2) * 0.16
        binWidth = Math.max(spread, safeSpan, 1e-6)
        const rawMid = base.min + base.max
        const midpoint = Number.isFinite(rawMid) ? rawMid / 2 : base.min / 2 + base.max / 2
        const rawDensity = 1 / binWidth
        bins.push({
          index: 0,
          x0: base.min,
          x1: base.max,
          midpoint,
          count: n,
          sharePct: 100,
          density: Number.isFinite(rawDensity) ? rawDensity : Number.MAX_VALUE,
          zScore: base.stdDev && base.stdDev > 0 ? safeZScore(midpoint, base.mean, base.stdDev) : undefined,
          points: validPoints,
        })
      } else {
        const binCount = strictEdges.length - 1
        binWidth = spread / binCount

        const buckets: LoadImpactPoint[][] = Array.from({ length: binCount }, () => [])
        for (const point of validPoints) {
          let idx = binCount - 1
          for (let i = 0; i < binCount - 1; i += 1) {
            if (point.value < strictEdges[i + 1]) {
              idx = i
              break
            }
          }
          buckets[idx].push(point)
        }

        for (let index = 0; index < binCount; index += 1) {
          const x0 = strictEdges[index]
          const x1 = strictEdges[index + 1]
          const rawMid = x0 + x1
          const midpoint = Number.isFinite(rawMid) ? rawMid / 2 : x0 / 2 + x1 / 2
          const pointsInBin = buckets[index]
          const count = pointsInBin.length
          const densityDenom = n * binWidth
          const rawDensity = binWidth > 0
            ? Number.isFinite(densityDenom)
              ? count / densityDenom
              : (count / n) / binWidth
            : 0
          const density = Number.isFinite(rawDensity) ? rawDensity : Number.MAX_VALUE
          bins.push({
            index,
            x0,
            x1,
            midpoint,
            count,
            sharePct: (count / n) * 100,
            density,
            zScore: base.stdDev && base.stdDev > 0 ? safeZScore(midpoint, base.mean, base.stdDev) : undefined,
            points: pointsInBin,
          })
        }
      }
    } else {
      // Half-scale intervals when max - min overflows Number.MAX_VALUE (e.g. [-1e308, 0, 1e308]).
      const halfMin = base.min / 2
      const halfMax = base.max / 2
      const halfSpread = halfMax - halfMin
      const halfIqr = base.iqr / 2
      const halfStd = base.stdDev !== undefined ? base.stdDev / 2 : 0
      const idealHalfWidth = halfIqr > 0
        ? 2 * halfIqr * Math.cbrt(1 / n)
        : halfStd > 0
          ? 3.49 * halfStd * Math.cbrt(1 / n)
          : halfSpread / Math.ceil(Math.log2(n) + 1)

      const rawBinCount = idealHalfWidth > 0 ? Math.round(halfSpread / idealHalfWidth) : minBins
      const binCount = clamp(rawBinCount, minBins, maxBins)
      const halfBinWidth = halfSpread / binCount
      const doubleBinWidth = halfBinWidth * 2
      binWidth = Number.isFinite(doubleBinWidth) ? doubleBinWidth : Number.MAX_VALUE

      const buckets: LoadImpactPoint[][] = Array.from({ length: binCount }, () => [])
      for (const point of validPoints) {
        const idx = clamp(Math.floor((point.value / 2 - halfMin) / halfBinWidth), 0, binCount - 1)
        buckets[idx].push(point)
      }

      for (let index = 0; index < binCount; index += 1) {
        const rawHalfX0 = halfMin + index * halfBinWidth
        const rawHalfX1 = halfMin + (index + 1) * halfBinWidth
        const scaledX0 = rawHalfX0 * 2
        const scaledX1 = rawHalfX1 * 2
        const x0 = index === 0
          ? base.min
          : Number.isFinite(scaledX0)
            ? scaledX0
            : rawHalfX0 < 0
              ? -Number.MAX_VALUE
              : Number.MAX_VALUE
        const x1 = index === binCount - 1
          ? base.max
          : Number.isFinite(scaledX1)
            ? scaledX1
            : rawHalfX1 < 0
              ? -Number.MAX_VALUE
              : Number.MAX_VALUE
        const midpoint = x0 / 2 + x1 / 2
        const pointsInBin = buckets[index]
        const count = pointsInBin.length
        const rawDensity = halfBinWidth > 0 ? (count / (2 * n)) / halfBinWidth : 0
        bins.push({
          index,
          x0,
          x1,
          midpoint,
          count,
          sharePct: (count / n) * 100,
          density: Number.isFinite(rawDensity) ? rawDensity : Number.MAX_VALUE,
          zScore: base.stdDev && base.stdDev > 0 ? safeZScore(midpoint, base.mean, base.stdDev) : undefined,
          points: pointsInBin,
        })
      }
    }
  } else {
    const rawSpan = domainMax - domainMin
    const safeSpan = Number.isFinite(rawSpan) ? rawSpan * 0.08 : (domainMax / 2 - domainMin / 2) * 0.16
    binWidth = Math.max(safeSpan, 1e-6)
    const rawDensity = 1 / binWidth
    bins.push({
      index: 0,
      x0: base.min,
      x1: base.max,
      midpoint: base.mean,
      count: n,
      sharePct: 100,
      density: Number.isFinite(rawDensity) ? rawDensity : Number.MAX_VALUE,
      zScore: base.stdDev && base.stdDev > 0 ? 0 : undefined,
      points: validPoints,
    })
  }

  const gaussianResolvable = Boolean(base.stdDev && base.stdDev > 0 && base.stdDev >= binWidth * 1e-6)
  const curve: DistributionCurvePoint[] = []
  if (status === 'distribution') {
    const reflectPrimary = nonNegativeDomain && domainMin === 0 && base.min - 2.5 * primaryBandwidth < 0
    const reflectComparison = Boolean(
      nonNegativeDomain && domainMin === 0 && comparisonSpread && comparisonSpread.min - 2.5 * comparisonBandwidth < 0,
    )
    const rawDomainSpan = domainMax - domainMin
    const domainSpanFinite = Number.isFinite(rawDomainSpan)
    const step = domainSpanFinite
      ? rawDomainSpan / (CURVE_GRID_POINTS - 1)
      : (domainMax / 2 - domainMin / 2) / (CURVE_GRID_POINTS - 1)
    for (let i = 0; i < CURVE_GRID_POINTS; i += 1) {
      const x = i === 0
        ? domainMin
        : i === CURVE_GRID_POINTS - 1
          ? domainMax
          : domainSpanFinite
            ? domainMin + i * step
            : clamp((domainMin / 2 + i * step) * 2, domainMin, domainMax)
      const kdeDensity = evaluateKdeDensity(x, values, primaryBandwidth, reflectPrimary)
      // When binWidth is floored orders of magnitude above stdDev (spread << 1e-6),
      // point-sampling a continuous Dirac Gaussian spike cannot be scaled meaningfully to interval counts.
      const gaussianDensity = gaussianResolvable
        ? evaluateGaussianPdf(x, base.mean, base.stdDev!)
        : 0
      const comparisonKdeDensity = comparisonHasCurve
        ? evaluateKdeDensity(x, comparisonValues, comparisonBandwidth, reflectComparison)
        : undefined

      curve.push({
        x,
        kdeDensity,
        kdeCount: densityToExpectedCount(kdeDensity, n, binWidth),
        gaussianDensity,
        gaussianCount: densityToExpectedCount(gaussianDensity, n, binWidth),
        comparisonKdeDensity,
        comparisonKdeCount: comparisonKdeDensity !== undefined
          ? densityToExpectedCount(comparisonKdeDensity, n, binWidth)
          : undefined,
      })
    }
  }

  const binPointRankMap = new Map<LoadImpactPoint, { binIndex: number; orderInBin: number; totalInBin: number }>()
  bins.forEach((bin) => {
    bin.points.forEach((point, idx) => {
      binPointRankMap.set(point, {
        binIndex: bin.index,
        orderInBin: idx,
        totalInBin: bin.points.length,
      })
    })
  })

  const rug: DistributionRugPoint[] = validPoints.map((point, index) => {
    const placement = binPointRankMap.get(point)
    const binIndex = placement?.binIndex ?? 0
    const totalInBin = placement?.totalInBin ?? 1
    const orderInBin = placement?.orderInBin ?? (index % 5)
    const jitterRank = totalInBin <= 1 ? 0.5 : (orderInBin % 5) / 4
    return {
      value: point.value,
      isOutlier: isOutlierValue(point.value, stats, status),
      binIndex,
      jitterRank,
      point,
    }
  })

  const sigmaBands = status === 'distribution' && base.stdDev && base.stdDev > 0
    ? {
        oneSigma: [
          clamp(base.mean - base.stdDev, domainMin, domainMax),
          clamp(base.mean + base.stdDev, domainMin, domainMax),
        ] as [number, number],
        twoSigma: [
          clamp(base.mean - 2 * base.stdDev, domainMin, domainMax),
          clamp(base.mean + 2 * base.stdDev, domainMin, domainMax),
        ] as [number, number],
      }
    : undefined

  const comparisonSummary: DistributionComparisonSummary | undefined = comparisonCell && comparisonSpread
    ? {
        bucketId: comparisonCell.bucket.id,
        label: comparisonCell.bucket.label,
        count: comparisonValues.length,
        mean: comparisonSpread.mean,
        median: comparisonSpread.median,
        stdDev: comparisonSpread.stdDev,
        hasCurve: comparisonHasCurve,
      }
    : undefined

  return {
    status,
    domainMin,
    domainMax,
    binWidth,
    nonNegativeDomain,
    stats,
    bins,
    curve,
    rug,
    sigmaBands,
    comparisonSummary,
  }
}

/**
 * Builds a Fritsch-Carlson monotone cubic Hermite spline path so smoothed KDE
 * and Gaussian curves never overshoot above peaks or dip below the x-axis.
 */
export function buildMonotoneCubicPath(
  points: ReadonlyArray<{ x: number; y: number }>,
  baselineY?: number,
): { linePath: string; areaPath: string } {
  const n = points.length
  if (n === 0) return { linePath: '', areaPath: '' }
  if (n === 1) {
    const p = points[0]
    const linePath = `M ${p.x.toFixed(2)} ${p.y.toFixed(2)}`
    const areaPath = baselineY !== undefined
      ? `${linePath} L ${p.x.toFixed(2)} ${baselineY.toFixed(2)} Z`
      : ''
    return { linePath, areaPath }
  }

  const dx: number[] = []
  const slopes: number[] = []
  for (let i = 0; i < n - 1; i += 1) {
    const stepX = points[i + 1].x - points[i].x
    dx.push(stepX)
    slopes.push(Math.abs(stepX) > 1e-9 ? (points[i + 1].y - points[i].y) / stepX : 0)
  }

  const tangents: number[] = new Array(n).fill(0)
  tangents[0] = slopes[0]
  tangents[n - 1] = slopes[n - 2]

  for (let i = 1; i < n - 1; i += 1) {
    if (slopes[i - 1] * slopes[i] <= 0) {
      tangents[i] = 0
    } else {
      tangents[i] = (slopes[i - 1] + slopes[i]) / 2
    }
  }

  for (let i = 0; i < n - 1; i += 1) {
    if (Math.abs(slopes[i]) <= 1e-12) {
      tangents[i] = 0
      tangents[i + 1] = 0
      continue
    }
    const alpha = tangents[i] / slopes[i]
    const beta = tangents[i + 1] / slopes[i]
    const magSq = alpha * alpha + beta * beta
    if (magSq > 9) {
      const tau = 3 / Math.sqrt(magSq)
      tangents[i] = tau * alpha * slopes[i]
      tangents[i + 1] = tau * beta * slopes[i]
    }
  }

  const segments: string[] = [`M ${points[0].x.toFixed(2)} ${points[0].y.toFixed(2)}`]
  for (let i = 0; i < n - 1; i += 1) {
    const p0 = points[i]
    const p1 = points[i + 1]
    const stepX = dx[i]
    const c1x = p0.x + stepX / 3
    const c1y = p0.y + (tangents[i] * stepX) / 3
    const c2x = p1.x - stepX / 3
    const c2y = p1.y - (tangents[i + 1] * stepX) / 3
    segments.push(
      `C ${c1x.toFixed(2)} ${c1y.toFixed(2)}, ${c2x.toFixed(2)} ${c2y.toFixed(2)}, ${p1.x.toFixed(2)} ${p1.y.toFixed(2)}`,
    )
  }

  const linePath = segments.join(' ')
  if (baselineY === undefined) {
    return { linePath, areaPath: '' }
  }

  const first = points[0]
  const last = points[n - 1]
  const areaPath = `${linePath} L ${last.x.toFixed(2)} ${baselineY.toFixed(2)} L ${first.x.toFixed(2)} ${baselineY.toFixed(2)} Z`
  return { linePath, areaPath }
}
