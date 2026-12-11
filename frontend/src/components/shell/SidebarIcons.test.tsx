import { render } from '@solidjs/testing-library'
import { describe, expect, it } from 'vitest'
import { PanelLeftFilled, PanelRightFilled } from './SidebarIcons'

interface Point {
  x: number
  y: number
}

interface PathTrace {
  points: Point[]
  scaledArcs: number
}

function vectorAngle(ux: number, uy: number, vx: number, vy: number): number {
  const dot = ux * vx + uy * vy
  const len = Math.hypot(ux, uy) * Math.hypot(vx, vy)
  const cos = Math.min(1, Math.max(-1, dot / len))
  const sign = ux * vy - uy * vx < 0
    ? -1
    : 1
  return sign * Math.acos(cos)
}

/**
 * Samples points along an SVG path (`M`, `H`, `V`, `L`, `A`, `Z`) using SVG 1.1
 * Appendix F.6.5/F.6.6 arc parameterization, including out-of-range radius
 * scaling so an undersized arc reproduces the browser's blown-up curve.
 */
function tracePath(d: string): PathTrace {
  const tokens = d.match(/[a-z]|-?\d*\.?\d+/gi) ?? []
  const points: Point[] = []
  let scaledArcs = 0
  let i = 0
  let x = 0
  let y = 0
  let startX = 0
  let startY = 0
  let cmd = ''

  const nextNum = () => Number(tokens[i++])

  while (i < tokens.length) {
    if (/^[a-z]$/i.test(tokens[i]!)) {
      cmd = tokens[i++]!
    }
    switch (cmd) {
      case 'M': {
        x = nextNum()
        y = nextNum()
        startX = x
        startY = y
        points.push({ x, y })
        cmd = 'L'
        break
      }
      case 'H': {
        x = nextNum()
        points.push({ x, y })
        break
      }
      case 'V': {
        y = nextNum()
        points.push({ x, y })
        break
      }
      case 'L': {
        x = nextNum()
        y = nextNum()
        points.push({ x, y })
        break
      }
      case 'A': {
        let rx = Math.abs(nextNum())
        let ry = Math.abs(nextNum())
        const xAxisRotation = nextNum()
        const largeArc = nextNum()
        const sweep = nextNum()
        const x2 = nextNum()
        const y2 = nextNum()

        if (xAxisRotation !== 0) {
          throw new Error(`unexpected non-zero arc rotation: ${xAxisRotation}`)
        }

        const x1p = (x - x2) / 2
        const y1p = (y - y2) / 2
        const lambda = (x1p * x1p) / (rx * rx) + (y1p * y1p) / (ry * ry)
        if (lambda > 1) {
          scaledArcs++
          const scale = Math.sqrt(lambda)
          rx *= scale
          ry *= scale
        }

        const rx2 = rx * rx
        const ry2 = ry * ry
        const x1p2 = x1p * x1p
        const y1p2 = y1p * y1p
        const denom = rx2 * y1p2 + ry2 * x1p2
        const num = Math.max(0, rx2 * ry2 - denom)
        const factor = (largeArc === sweep
          ? -1
          : 1) * Math.sqrt(num / denom)
        const cxp = factor * ((rx * y1p) / ry)
        const cyp = -factor * ((ry * x1p) / rx)
        const cx = cxp + (x + x2) / 2
        const cy = cyp + (y + y2) / 2

        const theta1 = vectorAngle(1, 0, (x1p - cxp) / rx, (y1p - cyp) / ry)
        let deltaTheta = vectorAngle(
          (x1p - cxp) / rx,
          (y1p - cyp) / ry,
          (-x1p - cxp) / rx,
          (-y1p - cyp) / ry,
        )
        if (sweep === 0 && deltaTheta > 0) {
          deltaTheta -= 2 * Math.PI
        }
        else if (sweep === 1 && deltaTheta < 0) {
          deltaTheta += 2 * Math.PI
        }

        const steps = 16
        for (let step = 1; step <= steps; step++) {
          const theta = theta1 + (deltaTheta * step) / steps
          points.push({
            x: cx + rx * Math.cos(theta),
            y: cy + ry * Math.sin(theta),
          })
        }
        x = x2
        y = y2
        break
      }
      case 'Z':
      case 'z': {
        x = startX
        y = startY
        points.push({ x, y })
        break
      }
      default:
        throw new Error(`unsupported SVG command: ${cmd}`)
    }
  }

  return { points, scaledArcs }
}

function boundingBox(points: Point[]) {
  const xs = points.map(p => p.x)
  const ys = points.map(p => p.y)
  return {
    minX: Math.min(...xs),
    maxX: Math.max(...xs),
    minY: Math.min(...ys),
    maxY: Math.max(...ys),
  }
}

function isInsideRoundedRect(
  point: Point,
  x: number,
  y: number,
  width: number,
  height: number,
  rx: number,
): boolean {
  const eps = 1e-5
  if (point.x < x - eps || point.x > x + width + eps || point.y < y - eps || point.y > y + height + eps) {
    return false
  }
  const cx = Math.min(Math.max(point.x, x + rx), x + width - rx)
  const cy = Math.min(Math.max(point.y, y + rx), y + height - rx)
  return Math.hypot(point.x - cx, point.y - cy) <= rx + eps
}

function renderSidebarIcon(Icon: typeof PanelLeftFilled) {
  const { container } = render(() => <Icon size={16} />)
  const svg = container.querySelector('svg')!
  const paths = Array.from(svg.querySelectorAll('path'))
  const rect = svg.querySelector('rect')!
  return {
    svg,
    rect,
    fillPath: paths[0]!,
    dividerPath: paths[1]!,
  }
}

describe('SidebarIcons', () => {
  it('keeps the left pane fill inside the outer border without out-of-range arc scaling', () => {
    const { rect, fillPath, dividerPath } = renderSidebarIcon(PanelLeftFilled)
    const trace = tracePath(fillPath.getAttribute('d')!)
    const box = boundingBox(trace.points)

    expect(rect.getAttribute('x')).toBe('3')
    expect(rect.getAttribute('y')).toBe('3')
    expect(rect.getAttribute('width')).toBe('18')
    expect(rect.getAttribute('height')).toBe('18')
    expect(rect.getAttribute('rx')).toBe('2')
    expect(dividerPath.getAttribute('d')).toBe('M9 3v18')

    // Regression: an omitted left edge and bottom-left arc forced SVG to scale
    // the rx=2 arc into a radius-9 semicircle protruding past x=3 to x=-4.
    expect(trace.scaledArcs).toBe(0)
    expect(box.minX).toBeCloseTo(3, 5)
    expect(box.maxX).toBeCloseTo(9, 5)
    expect(box.minY).toBeCloseTo(3, 5)
    expect(box.maxY).toBeCloseTo(21, 5)
    for (const point of trace.points) {
      expect(isInsideRoundedRect(point, 3, 3, 18, 18, 2)).toBe(true)
    }
  })

  it('keeps the right pane fill inside the outer border without out-of-range arc scaling', () => {
    const { fillPath, dividerPath } = renderSidebarIcon(PanelRightFilled)
    const trace = tracePath(fillPath.getAttribute('d')!)
    const box = boundingBox(trace.points)

    expect(dividerPath.getAttribute('d')).toBe('M15 3v18')
    expect(trace.scaledArcs).toBe(0)
    expect(box.minX).toBeCloseTo(15, 5)
    expect(box.maxX).toBeCloseTo(21, 5)
    expect(box.minY).toBeCloseTo(3, 5)
    expect(box.maxY).toBeCloseTo(21, 5)
    for (const point of trace.points) {
      expect(isInsideRoundedRect(point, 3, 3, 18, 18, 2)).toBe(true)
    }
  })

  it('mirrors the left and right pane fills across the 24px icon centerline', () => {
    const leftPoints = tracePath(renderSidebarIcon(PanelLeftFilled).fillPath.getAttribute('d')!).points
    const rightPoints = tracePath(renderSidebarIcon(PanelRightFilled).fillPath.getAttribute('d')!).points

    // Every sampled point on the left pane has a matching mirrored point on the right pane.
    for (const lp of leftPoints) {
      const mirrored = rightPoints.some(
        rp => Math.abs(rp.x - (24 - lp.x)) < 1e-5 && Math.abs(rp.y - lp.y) < 1e-5,
      )
      expect(mirrored, `missing mirror for (${lp.x}, ${lp.y})`).toBe(true)
    }
    for (const rp of rightPoints) {
      const mirrored = leftPoints.some(
        lp => Math.abs(lp.x - (24 - rp.x)) < 1e-5 && Math.abs(lp.y - rp.y) < 1e-5,
      )
      expect(mirrored, `missing mirror for (${rp.x}, ${rp.y})`).toBe(true)
    }
  })

  it('draws the fill with translucent currentColor and forwards frame props', () => {
    const { svg, fillPath } = renderSidebarIcon(PanelLeftFilled)

    expect(svg.getAttribute('width')).toBe('16')
    expect(svg.getAttribute('height')).toBe('16')
    expect(svg.getAttribute('aria-hidden')).toBe('true')
    expect(fillPath.getAttribute('fill')).toBe('currentColor')
    expect(fillPath.getAttribute('fill-opacity')).toBe('0.35')
    expect(fillPath.getAttribute('stroke')).toBe('none')
  })
})
