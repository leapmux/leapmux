import type {
  ChartPoint,
  ChartRenderContext,
  ChartRendererHostOptions,
  ChartRendererRenderContext,
  ChartTooltipBodyContext,
  ChartTooltipBodyTarget,
  ChartValue,
  DomChartDefinition,
} from '@tanstack/charts'
import type { JSX } from 'solid-js'
import { createChartRendererAdapter } from '@tanstack/charts/adapter/renderer'
import { renderChartSvg } from '@tanstack/charts/svg'
import { createSvgChartRenderer } from '@tanstack/charts/svg/renderer'
import { createEffect, createMemo, createSignal, createUniqueId, onCleanup, onMount, Show, untrack } from 'solid-js'
import { Portal } from 'solid-js/web'
import { chartHost, chartHostFillHeight } from './chartSurface.css'
import { createChartMotionRenderer } from './chartTheme'

export interface ChartSurfaceTooltipContext<
  TDatum = unknown,
  TXValue extends ChartValue = ChartValue,
  TYValue extends ChartValue = ChartValue,
> extends Omit<ChartTooltipBodyContext<TDatum, TXValue, TYValue>, 'primaryPoint'> {
  readonly primaryPoint?: ChartPoint<TDatum, TXValue, TYValue> | undefined
}

export interface ChartSurfaceProps<
  TDatum = unknown,
  TXValue extends ChartValue = ChartValue,
  TYValue extends ChartValue = ChartValue,
> {
  definition: DomChartDefinition<TDatum, TXValue, TYValue>
  width?: number | undefined
  /** Numeric pixel height, or `'100%'` to track a parent container's height/aspect ratio. */
  height?: number | '100%' | undefined
  initialWidth?: number | undefined
  /** Set `false` to bypass keyed motion and render via the static SVG renderer. */
  animate?: boolean | undefined
  /** Controls entrance motion on initial mount when `animate` is not `false`. Defaults to `true`. */
  animateInitial?: boolean | undefined
  ariaLabel?: string | undefined
  ariaDescription?: string | undefined
  svgTestId?: string | undefined
  class?: string | undefined
  style?: JSX.CSSProperties | undefined
  idPrefix?: string | undefined
  onRender?: ((context: ChartRenderContext<TDatum, TXValue, TYValue>) => void) | undefined
  renderTooltipBody?: ((context: ChartSurfaceTooltipContext<TDatum, TXValue, TYValue>) => JSX.Element) | undefined
}

function applySvgTestId(svg: Element | null, testId: string | undefined): void {
  if (!svg)
    return
  if (testId)
    svg.setAttribute('data-testid', testId)
  else
    svg.removeAttribute('data-testid')
}

/**
 * Shared SolidJS chart surface wrapping TanStack Charts' public
 * `createChartRendererAdapter` with keyed Warm Precision SVG motion,
 * reactive updates, and custom Solid `<Portal>` tooltip bodies.
 */
export function ChartSurface<
  TDatum = unknown,
  TXValue extends ChartValue = ChartValue,
  TYValue extends ChartValue = ChartValue,
>(props: ChartSurfaceProps<TDatum, TXValue, TYValue>): JSX.Element {
  const generatedIdPrefix = `ts-chart-${createUniqueId().replaceAll(/[^a-zA-Z0-9_-]/g, '')}`
  const [tooltipTarget, setTooltipTarget] = createSignal<ChartTooltipBodyTarget<TDatum, TXValue, TYValue> | null>(null)
  const tooltipMountElement = createMemo(() => tooltipTarget()?.element ?? null)

  // `animateInitial` is a mount-time option only; untrack it so post-mount
  // updates do not swap renderer identity and tear down the mounted surface.
  const renderer = createMemo(() => props.animate === false
    ? createSvgChartRenderer<TDatum, TXValue, TYValue>(renderChartSvg)
    : createChartMotionRenderer<TDatum, TXValue, TYValue>(untrack(() => props.animateInitial ?? true)))

  const buildHostOptions = (): ChartRendererHostOptions<TDatum, TXValue, TYValue> => {
    const userOnRender = props.onRender
    const onRender = (ctx: ChartRendererRenderContext<TDatum, TXValue, TYValue>) => {
      const element = ctx.surface.defaultElement ?? ctx.surface.element
      const SvgCtor = ctx.container.ownerDocument.defaultView?.SVGSVGElement
      if (!SvgCtor || !(element instanceof SvgCtor))
        return
      applySvgTestId(element, untrack(() => props.svgTestId))
      userOnRender?.({
        container: ctx.container,
        scene: ctx.scene,
        surface: ctx.surface,
        svg: element,
        interaction: ctx.interaction,
      })
    }

    const options: ChartRendererHostOptions<TDatum, TXValue, TYValue> = {
      definition: props.definition,
      ariaLabel: props.ariaLabel ?? 'Chart',
      initialWidth: props.initialWidth ?? 640,
      idPrefix: props.idPrefix ?? generatedIdPrefix,
      renderer: renderer(),
      onRender,
    }

    if (props.ariaDescription !== undefined)
      options.ariaDescription = props.ariaDescription
    if (props.width !== undefined)
      options.width = props.width
    if (typeof props.height === 'number')
      options.height = props.height
    if (props.renderTooltipBody !== undefined)
      options.onTooltipBodyChange = setTooltipTarget

    return options
  }

  const adapter = createChartRendererAdapter<TDatum, TXValue, TYValue>(untrack(buildHostOptions))

  let surfaceElement: HTMLDivElement | undefined
  let mounted = false

  createEffect(() => {
    const nextOptions = buildHostOptions()
    if (!mounted)
      return
    adapter.update(nextOptions)
  })

  // Keep `data-testid` synchronized on `<svg>` even when `svgTestId` changes
  // or clears to `undefined` without triggering an adapter re-render.
  createEffect(() => {
    const testId = props.svgTestId
    if (!mounted || !surfaceElement)
      return
    applySvgTestId(surfaceElement.querySelector('svg.ts-chart'), testId)
  })

  onMount(() => {
    if (!surfaceElement)
      return
    adapter.mount(surfaceElement)
    mounted = true
    applySvgTestId(surfaceElement.querySelector('svg.ts-chart'), untrack(() => props.svgTestId))
  })

  onCleanup(() => {
    mounted = false
    adapter.destroy()
  })

  const hostClass = () => {
    const classes = ['ts-chart-host', chartHost]
    if (props.height === '100%')
      classes.push(chartHostFillHeight)
    if (props.class)
      classes.push(props.class)
    return classes.join(' ')
  }

  const hostStyle = (): JSX.CSSProperties => ({
    width: props.width === undefined ? '100%' : `${props.width}px`,
    ...(typeof props.height === 'number'
      ? { height: `${props.height}px` }
      : props.height === '100%'
        ? {}
        : { height: '320px' }),
    ...props.style,
  })

  return (
    <>
      <div class={hostClass()} style={hostStyle()}>
        <div
          ref={(el) => {
            surfaceElement = el
          }}
          class="ts-chart-surface"
          style={{ width: '100%', height: '100%' }}
        />
      </div>
      <Show when={props.renderTooltipBody && tooltipMountElement()}>
        {mountEl => (
          <Portal mount={mountEl()}>
            {props.renderTooltipBody!({
              get primaryPoint() {
                return tooltipTarget()?.primaryPoint
              },
              get points() {
                return tooltipTarget()?.points ?? []
              },
              get content() {
                return tooltipTarget()?.content ?? { rows: [] }
              },
              get pinned() {
                return tooltipTarget()?.pinned ?? false
              },
              get dismiss() {
                return tooltipTarget()?.dismiss ?? (() => {})
              },
            })}
          </Portal>
        )}
      </Show>
    </>
  )
}
