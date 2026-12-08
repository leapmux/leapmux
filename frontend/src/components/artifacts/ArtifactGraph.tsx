import type { JSX } from 'solid-js'
import type { ArtifactPlayback } from './artifactViewState'
import type { ArtifactReportGraph } from '~/generated/proto/leapmux/v1/artifact_report_pb'
import { createMemo, createUniqueId, For, Show } from 'solid-js'
import {
  computeArtifactGraphLayout,
  GRAPH_NODE_HEIGHT,
  GRAPH_NODE_WIDTH,
  truncateGraphLabel,
} from './artifactGraphSvg'
import { artifactGraphCanvas, artifactScrollX, artifactStack } from './artifacts.css'
import { ArtifactTimeline } from './ArtifactTimeline'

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
  const layout = createMemo(() => computeArtifactGraphLayout(props.graph))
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
  return (
    <div class={artifactStack}>
      <div class={artifactScrollX}>
        <svg
          class={artifactGraphCanvas}
          role="img"
          aria-label={props.title}
          viewBox={layout().viewBox}
        >
          <defs>
            <marker id={markerId} viewBox="0 0 8 8" refX="8" refY="4" markerWidth="7" markerHeight="7" orient="auto">
              <path d="M0 0 L8 4 L0 8 Z" fill="var(--muted-foreground)" />
            </marker>
          </defs>
          <For each={layout().edgePaths}>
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
              const point = () => layout().coordinates.get(node.id)
              return (
                <Show when={point()}>
                  {xy => (
                    <g>
                      <rect
                        x={xy().x - GRAPH_NODE_WIDTH / 2}
                        y={xy().y - GRAPH_NODE_HEIGHT / 2}
                        width={GRAPH_NODE_WIDTH}
                        height={GRAPH_NODE_HEIGHT}
                        rx="4"
                        fill={step()?.nodeIds.includes(node.id)
                          ? 'var(--accent)'
                          : 'var(--background)'}
                        stroke="var(--border)"
                      />
                      <text x={xy().x} y={xy().y} dominant-baseline="middle" text-anchor="middle" fill="currentColor" font-size="12">
                        {truncateGraphLabel(node.label)}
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
                {layout().nodeLabels.get(edge.from)}
                {' '}
                →
                {' '}
                {layout().nodeLabels.get(edge.to)}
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
