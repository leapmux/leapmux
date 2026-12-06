import type { ArtifactGraphEdge, ArtifactReportGraph } from '~/generated/proto/leapmux/v1/artifact_report_pb'

export const GRAPH_NODE_WIDTH = 128
export const GRAPH_NODE_HEIGHT = 42
export const GRAPH_GRID_WIDTH = 188
export const GRAPH_GRID_HEIGHT = 112

export interface GraphPoint {
  x: number
  y: number
}

export interface GraphEdgePath {
  edge: ArtifactGraphEdge
  points: readonly GraphPoint[]
  path: string
}

export interface ArtifactGraphLayout {
  columns: number
  coordinates: Map<string, GraphPoint>
  edgePaths: GraphEdgePath[]
  viewBox: string
  nodeLabels: Map<string, string>
}

function svgPoint(point: GraphPoint): string {
  return `${point.x} ${point.y}`
}

export function truncateGraphLabel(label: string): string {
  const chars = Array.from(label)
  return chars.length > 17
    ? `${chars.slice(0, 16).join('')}…`
    : label
}

export function computeArtifactGraphLayout(graph: ArtifactReportGraph): ArtifactGraphLayout {
  const columns = Math.min(4, Math.max(1, Math.ceil(Math.sqrt(graph.nodes.length))))
  const coordinates = new Map<string, GraphPoint>(graph.nodes.map((node, index) => [
    node.id,
    {
      x: (index % columns) * GRAPH_GRID_WIDTH + GRAPH_GRID_WIDTH / 2,
      y: Math.floor(index / columns) * GRAPH_GRID_HEIGHT + GRAPH_GRID_HEIGHT / 2,
    },
  ]))

  const pairs = new Map<string, number>()
  const edgePaths: GraphEdgePath[] = graph.edges.flatMap((edge) => {
    const source = coordinates.get(edge.from)
    const target = coordinates.get(edge.to)
    if (source === undefined || target === undefined)
      return []
    const key = JSON.stringify([edge.from, edge.to])
    const index = pairs.get(key) ?? 0
    pairs.set(key, index + 1)
    const length = Math.hypot(target.x - source.x, target.y - source.y)
    if (length === 0) {
      const spread = 27 + index * 10
      const start = { x: source.x - 14, y: source.y - 21 }
      const controls = [
        { x: source.x - spread, y: source.y - 68 },
        { x: source.x + spread, y: source.y - 68 },
      ]
      const end = { x: source.x + 14, y: source.y - 21 }
      return [
        {
          edge,
          points: [start, ...controls, end],
          path: `M${svgPoint(start)} C${controls.map(svgPoint).join(' ')} ${svgPoint(end)}`,
        },
      ]
    }
    const vx = (target.x - source.x) / length
    const vy = (target.y - source.y) / length
    const border = Math.min(GRAPH_NODE_WIDTH / 2 / Math.abs(vx), GRAPH_NODE_HEIGHT / 2 / Math.abs(vy))
    const bend = 17 + index * 13
    const x = (source.x + target.x) / 2 - vy * bend
    const y = (source.y + target.y) / 2 + vx * bend
    const start = { x: source.x + vx * border, y: source.y + vy * border }
    const end = { x: target.x - vx * border, y: target.y - vy * border }
    return [
      {
        edge,
        points: [
          start,
          { x, y },
          end,
        ],
        path: `M${svgPoint(start)} Q${x} ${y} ${svgPoint(end)}`,
      },
    ]
  })

  const padding = 8
  let left = 0
  let top = 0
  let right = columns * GRAPH_GRID_WIDTH
  let bottom = Math.max(1, Math.ceil(graph.nodes.length / columns)) * GRAPH_GRID_HEIGHT
  // Every Bézier curve lies inside the convex hull of its endpoints and control points.
  for (const { points } of edgePaths) {
    for (const point of points) {
      left = Math.min(left, point.x - padding)
      top = Math.min(top, point.y - padding)
      right = Math.max(right, point.x + padding)
      bottom = Math.max(bottom, point.y + padding)
    }
  }

  return {
    columns,
    coordinates,
    edgePaths,
    viewBox: `${left} ${top} ${right - left} ${bottom - top}`,
    nodeLabels: new Map(graph.nodes.map(node => [node.id, node.label])),
  }
}

function escapeXml(value: string): string {
  return value
    .replaceAll('&', '&amp;')
    .replaceAll('<', '&lt;')
    .replaceAll('>', '&gt;')
    .replaceAll('"', '&quot;')
    .replaceAll('\'', '&#39;')
}

/**
 * Pure standalone SVG string builder sharing the exact geometry of
 * `ArtifactGraph`, for portable HTML export.
 */
export function renderArtifactGraphSvgMarkup(
  graph: ArtifactReportGraph,
  opts: { title: string, markerId: string, activeStepIndex?: number | undefined },
): string {
  const layout = computeArtifactGraphLayout(graph)
  const step = opts.activeStepIndex !== undefined
    ? graph.steps[opts.activeStepIndex]
    : undefined
  const markerId = escapeXml(opts.markerId)
  const parts: string[] = [
    `<svg class="export-graph-svg" role="img" aria-label="${escapeXml(opts.title)}" viewBox="${layout.viewBox}">`,
    `<defs><marker id="${markerId}" viewBox="0 0 8 8" refX="8" refY="4" markerWidth="7" markerHeight="7" orient="auto"><path d="M0 0 L8 4 L0 8 Z" fill="var(--muted-foreground)"/></marker></defs>`,
  ]

  for (const { edge, path } of layout.edgePaths) {
    const highlighted = step?.edgeIds.includes(edge.id) === true
    const stroke = highlighted ? 'var(--primary)' : 'var(--muted-foreground)'
    const width = highlighted ? 3 : 1
    parts.push(`<path d="${path}" fill="none" marker-end="url(#${markerId})" stroke="${stroke}" stroke-width="${width}"/>`)
  }

  for (const node of graph.nodes) {
    const xy = layout.coordinates.get(node.id)
    if (!xy)
      continue
    const highlighted = step?.nodeIds.includes(node.id) === true
    const fill = highlighted ? 'var(--accent)' : 'var(--background)'
    parts.push(
      `<g><rect x="${xy.x - GRAPH_NODE_WIDTH / 2}" y="${xy.y - GRAPH_NODE_HEIGHT / 2}" width="${GRAPH_NODE_WIDTH}" height="${GRAPH_NODE_HEIGHT}" rx="4" fill="${fill}" stroke="var(--border)"/>`
      + `<text x="${xy.x}" y="${xy.y}" dominant-baseline="middle" text-anchor="middle" fill="currentColor" font-size="12">${escapeXml(truncateGraphLabel(node.label))}</text></g>`,
    )
  }

  parts.push('</svg>')
  return parts.join('')
}
