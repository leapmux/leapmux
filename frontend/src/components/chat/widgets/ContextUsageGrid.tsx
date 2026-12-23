import type { Component } from 'solid-js'
import type { AutoCompactInfo, ContextUsageInfo } from '~/models/agentSession'
import Info from 'lucide-solid/icons/info'
import { createMemo, Show } from 'solid-js'
import { PIP_GRID_COLUMNS, PIP_GRID_PIPS, PipGrid } from '~/components/common/PipGrid'
import { Tooltip } from '~/components/common/Tooltip'

interface ContextUsageGridProps {
  contextUsage?: ContextUsageInfo
  modelContextWindow?: number
  autoCompact?: AutoCompactInfo
  size: number
}

export const DEFAULT_CONTEXT_WINDOW = 200_000

/** The context window that the provider or the model metadata states, or undefined when neither states one. */
export function statedContextWindow(usage: ContextUsageInfo, modelContextWindow?: number, autoCompact?: AutoCompactInfo): number | undefined {
  // The session can use a smaller window than the model has, so its own window comes first.
  return [autoCompact?.window, usage.contextWindow, modelContextWindow].find(window => window !== undefined && window > 0)
}

/** Resolve the effective context window from the provider, model metadata, or the default. */
export function resolveContextWindow(usage: ContextUsageInfo, modelContextWindow?: number, autoCompact?: AutoCompactInfo): number {
  return statedContextWindow(usage, modelContextWindow, autoCompact) ?? DEFAULT_CONTEXT_WINDOW
}

/** Total context size. Prefer an authoritative provider-reported total when present. */
export function contextSize(usage: ContextUsageInfo): number {
  if (usage.contextTokens != null)
    return usage.contextTokens
  return usage.cacheCreationInputTokens + usage.cacheReadInputTokens + usage.inputTokens + (usage.outputTokens ?? 0)
}

/**
 * Compute how full the context of a reading is, in percent.
 *
 * The percentage has one of these bases, in this order:
 *
 * - The token count at which the provider compacts the context by itself, so 100% is the moment of the compaction.
 * - The percentage that the provider reports. The provider knows the window that it measures against.
 * - The context window: the one that the provider states, then modelContextWindow, then DEFAULT_CONTEXT_WINDOW. The
 *   agent states modelContextWindow for the selected model, or the Worker takes it from the model catalog.
 *
 * `extractContextUsage` in the Worker applies the same order for the Usage View.
 */
export function computePercentage(usage: ContextUsageInfo | undefined, modelContextWindow?: number, autoCompact?: AutoCompactInfo): number | null {
  if (!usage)
    return null
  const total = contextSize(usage)
  const threshold = autoCompact?.threshold ?? 0
  if (total > 0 && threshold > 0)
    return Math.min(100, (total / threshold) * 100)
  if (usage.usagePercent !== undefined)
    return Math.min(100, Math.max(0, usage.usagePercent))
  if (total <= 0)
    return null
  return Math.min(100, (total / resolveContextWindow(usage, modelContextWindow, autoCompact)) * 100)
}

/** Map a percentage (0-100) to the number of filled pips (0-9). */
function filledCount(pct: number): number {
  if (pct <= 0)
    return 0
  if (pct >= 81)
    return PIP_GRID_PIPS
  return Math.ceil(pct / 10)
}

// Fill order: bottom-left to top-right (row 2 L-R, row 1 L-R, row 0 L-R), so
// the meter fills upwards the way a bar chart does. `PipGrid` takes its fills
// row-major, so `fills` below maps this order onto that one.
const fillOrder: [row: number, col: number][] = [
  [2, 0],
  [2, 1],
  [2, 2],
  [1, 0],
  [1, 1],
  [1, 2],
  [0, 0],
  [0, 1],
  [0, 2],
]

export const ContextUsageGrid: Component<ContextUsageGridProps> = (props) => {
  const percentage = createMemo(() => computePercentage(props.contextUsage, props.modelContextWindow, props.autoCompact))

  const filled = createMemo(() => {
    const pct = percentage()
    return pct != null
      ? filledCount(pct)
      : 0
  })

  const warning = createMemo(() => (percentage() ?? 0) >= 91)

  const activeColor = () => warning()
    ? 'var(--context-grid-warning)'
    : 'currentColor'

  const fills = createMemo(() => {
    const active = activeColor()
    const lit = new Set(fillOrder.slice(0, filled()).map(([row, col]) => row * PIP_GRID_COLUMNS + col))
    return Array.from(
      { length: PIP_GRID_PIPS },
      (_, i) => lit.has(i)
        ? active
        : 'var(--context-grid-inactive)',
    )
  })

  const tooltip = createMemo(() => {
    const pct = percentage()
    return pct != null
      ? `Context: ${Math.round(pct)}%`
      : undefined
  })
  // Set only when there is a tooltip to show: an explicit `undefined` is not
  // assignable to the optional `text` under exactOptionalPropertyTypes. One
  // read of `tooltip`, so the branch keeps the narrowed type.
  const tooltipProps = () => {
    const text = tooltip()
    return text === undefined
      ? {}
      : { text }
  }

  return (
    <Show when={percentage() != null} fallback={<Info size={props.size} />}>
      {/* The `Show` guarantees a percentage, so `tooltip()` is set whenever
          this renders. */}
      <Tooltip {...tooltipProps()} ariaLabel>
        <PipGrid size={props.size} fills={fills()} testId="context-usage-grid" />
      </Tooltip>
    </Show>
  )
}
