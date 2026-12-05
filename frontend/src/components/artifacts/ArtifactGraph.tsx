import type { JSX } from 'solid-js'
import type { ArtifactPlayback } from './artifactViewState'
import type { ArtifactReportGraph } from '~/generated/proto/leapmux/v1/artifact_report_pb'
import { createMemo, createUniqueId, For, Show } from 'solid-js'
import { artifactGraphCanvas, artifactScroll, artifactStack } from './artifacts.css'
import { ArtifactTimeline } from './ArtifactTimeline'

const nodeWidth = 128
const nodeHeight = 42
const gridWidth = 188
const gridHeight = 112

function svgPoint(point: { x: number, y: number }): string {
  return `${point.x} ${point.y}`
}

export function ArtifactGraph(props: {
  graph: ArtifactReportGraph
  title: string
  visible: boolean
  reducedMotion: boolean
  index: number
  onStep: (index: number) => void
  selectedRowId?: string | undefined
  playback: ArtifactPlayback
}): JSX.Element {
  const markerId = createUniqueId()
  const columns = () => Math.min(4, Math.max(1, Math.ceil(Math.sqrt(props.graph.nodes.length))))
  const coordinates = createMemo(() => new Map(props.graph.nodes.map((node, index) => [
    node.id,
    { x: (index % columns()) * gridWidth + gridWidth / 2, y: Math.floor(index / columns()) * gridHeight + gridHeight / 2 },
  ])))
  const activeIndex = () => {
    const selection = props.selectedRowId
    if (selection === props.graph.steps[props.index]?.rowId)
      return props.index
    const selectedIndex = selection === undefined
      ? -1
      : props.graph.steps.findIndex(value => value.rowId === selection)
    return selectedIndex === -1
      ? props.index
      : selectedIndex
  }
  const step = () => props.graph.steps[activeIndex()]
  const edgePaths = createMemo(() => {
    const positions = coordinates()
    const pairs = new Map<string, number>()
    return props.graph.edges.flatMap((edge) => {
      const source = positions.get(edge.from)
      const target = positions.get(edge.to)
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
      const border = Math.min(nodeWidth / 2 / Math.abs(vx), nodeHeight / 2 / Math.abs(vy))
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
  })
  const viewBox = createMemo(() => {
    const padding = 8
    let left = 0
    let top = 0
    let right = columns() * gridWidth
    let bottom = Math.max(1, Math.ceil(props.graph.nodes.length / columns())) * gridHeight
    // Every Bézier curve lies inside the convex hull of its endpoints and control points.
    for (const { points } of edgePaths()) {
      for (const point of points) {
        left = Math.min(left, point.x - padding)
        top = Math.min(top, point.y - padding)
        right = Math.max(right, point.x + padding)
        bottom = Math.max(bottom, point.y + padding)
      }
    }
    return `${left} ${top} ${right - left} ${bottom - top}`
  })
  const nodeLabels = createMemo(() => new Map(props.graph.nodes.map(node => [node.id, node.label])))
  return (
    <div class={artifactStack}>
      <div class={artifactScroll}>
        <svg
          class={artifactGraphCanvas}
          role="img"
          aria-label={props.title}
          viewBox={viewBox()}
        >
          <defs>
            <marker id={markerId} viewBox="0 0 8 8" refX="8" refY="4" markerWidth="7" markerHeight="7" orient="auto">
              <path d="M0 0 L8 4 L0 8 Z" fill="var(--muted-foreground)" />
            </marker>
          </defs>
          <For each={edgePaths()}>
            {({ edge, path }) => (
              <path
                d={path}
                fill="none"
                marker-end={`url(#${markerId})`}
                stroke={step()?.edgeIds.includes(edge.id)
                  ? 'var(--primary)'
                  : 'var(--muted-foreground)'}
                stroke-width={step()?.edgeIds.includes(edge.id)
                  ? 3
                  : 1}
              />
            )}
          </For>
          <For each={props.graph.nodes}>
            {(node) => {
              const point = () => coordinates().get(node.id)
              return (
                <Show when={point()}>
                  {xy => (
                    <g>
                      <rect
                        x={xy().x - nodeWidth / 2}
                        y={xy().y - nodeHeight / 2}
                        width={nodeWidth}
                        height={nodeHeight}
                        rx="4"
                        fill={step()?.nodeIds.includes(node.id)
                          ? 'var(--accent)'
                          : 'var(--background)'}
                        stroke="var(--border)"
                      />
                      <text x={xy().x} y={xy().y} dominant-baseline="middle" text-anchor="middle" fill="currentColor" font-size="12">
                        {Array.from(node.label).length > 17
                          ? `${Array.from(node.label).slice(0, 16).join('')}…`
                          : node.label}
                      </text>
                    </g>
                  )}
                </Show>
              )
            }}
          </For>
        </svg>
      </div>
      <ArtifactTimeline steps={props.graph.steps} index={activeIndex()} onStep={props.onStep} visible={props.visible} reducedMotion={props.reducedMotion} playback={props.playback} />
      <details>
        <summary>Diagram description</summary>
        <ul aria-label="Nodes">
          <For each={props.graph.nodes}>{node => <li>{node.label}</li>}</For>
        </ul>
        <ul aria-label="Connections">
          <For each={props.graph.edges}>
            {edge => (
              <li>
                {nodeLabels().get(edge.from)}
                {' '}
                →
                {' '}
                {nodeLabels().get(edge.to)}
                {edge.label
                  ? ` · ${edge.label}`
                  : ''}
              </li>
            )}
          </For>
        </ul>
        <Show when={props.graph.steps.length > 0}>
          <ol aria-label="Timeline steps">
            <For each={props.graph.steps}>
              {step => (
                <li>
                  {step.label}
                  {step.description
                    ? `: ${step.description}`
                    : ''}
                </li>
              )}
            </For>
          </ol>
        </Show>
      </details>
    </div>
  )
}
