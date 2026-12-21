import type { PierrePostRenderPhase } from '~/lib/pierreSurface'
import * as realPierreSurface from '~/lib/pierreSurface'
import { _setPierreSurfaceModuleForTests } from '~/lib/pierreSurfaceLoader'

interface HeldPostRender {
  deliver: () => void
  emitError: () => void
}

/**
 * Held `onPostRender` callbacks from `createPierreDiffSurface` and
 * `createPierreFileSurface`. `vitest.setup.ts` restores the real surface
 * module after each test.
 */
export interface PierrePostRenderHold {
  /** Number of held `onPostRender` callbacks currently queued. */
  pending: () => number
  /**
   * Deliver a synthetic failed paint (`renderedTarget() === undefined`,
   * `hasError() === true`, `hasPre() === false`) for the oldest held
   * callback without dequeueing the real paint. Throws if none is held.
   */
  emitError: () => void
  /** Deliver the oldest held callback and keep holding subsequent paints. */
  releaseNext: () => void
  /** Deliver all queued callbacks and keep holding subsequent paints. */
  releasePending: () => void
  /**
   * End the hold and deliver every held callback in capture order.
   * Subsequent `onPostRender` callbacks pass straight through.
   */
  release: () => void
}

/**
 * Intercept `createPierreDiffSurface` and `createPierreFileSurface` via
 * `_setPierreSurfaceModuleForTests` so `onPostRender` callbacks queue
 * until `release()` is called.
 */
export function holdPierrePostRender(): PierrePostRenderHold {
  let holding = true
  const held: HeldPostRender[] = []

  const intercept = <TInst extends object>(
    callback: ((el: HTMLElement, inst: TInst, phase: PierrePostRenderPhase) => void) | undefined,
  ) => (el: HTMLElement, inst: TInst, phase: PierrePostRenderPhase): void => {
    if (!holding) {
      callback?.(el, inst, phase)
      return
    }
    held.push({
      deliver: () => callback?.(el, inst, phase),
      emitError: () => {
        const errorInst = Object.create(inst, {
          renderedTarget: {
            value: () => undefined,
          },
          hasError: {
            value: () => true,
          },
          hasPre: {
            value: () => false,
          },
        }) as TInst
        callback?.(el, errorInst, phase)
      },
    })
  }

  _setPierreSurfaceModuleForTests({
    ...realPierreSurface,
    createPierreDiffSurface: params => realPierreSurface.createPierreDiffSurface({
      ...params,
      onPostRender: intercept(params.onPostRender),
    }),
    createPierreFileSurface: params => realPierreSurface.createPierreFileSurface({
      ...params,
      onPostRender: intercept(params.onPostRender),
    }),
  })

  const releasePending = () => {
    while (held.length > 0)
      held.shift()!.deliver()
  }
  return {
    pending: () => held.length,
    emitError: () => {
      const first = held[0]
      if (first === undefined)
        throw new Error('no held Pierre post-render callback to emit an error for')
      first.emitError()
    },
    releaseNext: () => {
      const first = held.shift()
      if (first === undefined)
        throw new Error('no held Pierre post-render callback to deliver')
      first.deliver()
    },
    releasePending,
    release: () => {
      holding = false
      releasePending()
    },
  }
}
