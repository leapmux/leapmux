import type { MarkdownRenderContext } from './renderContext'
import type { RenderReadiness } from './renderReadiness'
import type { BackgroundTaskItem } from '~/stores/chatBackgroundTasks'
import { describe, expect, it, vi } from 'vitest'
import { BackgroundTaskRole } from '~/generated/proto/leapmux/v1/agent_pb'
import { NO_FILE_IMAGES } from './fileImageResolver'
import { imageActionsFrom, isDisplayHeld, reviewActionsFrom, shouldPauseSyntaxHighlighting, subagentsFrom, withBlockKeyScope, withRenderReadiness } from './renderContext'

// The three assemblies are the ONLY way the narrow capabilities are built, so their
// edge answers are the ones every isolated mount inherits. For the subagent
// navigation, a host that supplies nothing gets no capability, and an optional member
// stays optional rather than silently becoming a no-op. The image actions require
// each member that a row always has.

describe('subagentsFrom', () => {
  it('answers undefined when the host supplies neither member', () => {
    expect(subagentsFrom(undefined)).toBeUndefined()
    expect(subagentsFrom({})).toBeUndefined()
  })

  it('keeps open OPTIONAL when only the row lookup is supplied', () => {
    const navigation = subagentsFrom({
      backgroundTask: () => undefined,
    })
    expect(navigation?.open).toBeUndefined()
    expect(navigation?.row('k')).toBeUndefined()
  })

  it('carries both members through when both are supplied', () => {
    const item: BackgroundTaskItem = {
      role: BackgroundTaskRole.TASK_OUTCOME,
      rowKey: 'k',
      kind: 'subagent',
      title: 'Inspect it',
      activity: 'Inspecting',
      status: 'running',
    }
    const open = vi.fn()
    const navigation = subagentsFrom({
      backgroundTask: key => key === 'k'
        ? item
        : undefined,
      openSubagent: open,
    })
    expect(navigation?.row('k')).toBe(item)
    navigation?.open?.(item)
    expect(open).toHaveBeenCalledWith(item)
  })
})

describe('imageActionsFrom', () => {
  it('passes the image files and the load gates of the host through', () => {
    const actions = imageActionsFrom({
      files: NO_FILE_IMAGES,
      deferLoad: () => true,
      premeasurePass: () => true,
    })

    expect(actions.files).toBe(NO_FILE_IMAGES)
    expect(actions.deferLoad()).toBe(true)
    expect(actions.premeasurePass()).toBe(true)
  })

  it('reads the load gates through the host, lazily', () => {
    let deferred = true
    let premeasure = true
    const actions = imageActionsFrom({
      files: NO_FILE_IMAGES,
      deferLoad: () => deferred,
      premeasurePass: () => premeasure,
    })
    expect(actions.deferLoad()).toBe(true)
    expect(actions.premeasurePass()).toBe(true)
    deferred = false
    premeasure = false
    expect(actions.deferLoad()).toBe(false)
    expect(actions.premeasurePass()).toBe(false)
  })

  it('opens an image through the open handler of the host', () => {
    const open = vi.fn()
    const actions = imageActionsFrom({
      files: NO_FILE_IMAGES,
      openImage: open,
      deferLoad: () => false,
      premeasurePass: () => false,
    })

    actions.openImage?.({ index: 2, filePath: '/p.png' })

    expect(open).toHaveBeenCalledExactlyOnceWith({ index: 2, filePath: '/p.png' })
  })

  it('gives no open handler for a host that has none, so the image view draws no button', () => {
    const actions = imageActionsFrom({
      files: NO_FILE_IMAGES,
      deferLoad: () => false,
      premeasurePass: () => false,
    })

    expect(actions.openImage).toBeUndefined()
  })
})

describe('reviewActionsFrom', () => {
  it('approves through the handler with the row\'s message id', async () => {
    const approve = vi.fn(async (_messageId: string, _reviewId: string) => {})
    const actions = reviewActionsFrom({
      messageId: () => 'm1',
      approveAutoReviewDenial: () => approve,
    })
    await actions.approveDenied('r1')
    expect(approve).toHaveBeenCalledWith('m1', 'r1')
  })

  it('reads the message id and the handler at call time', async () => {
    let messageId = 'm1'
    let handler: ((messageId: string, reviewId: string) => Promise<void>) | undefined
    const actions = reviewActionsFrom({
      messageId: () => messageId,
      approveAutoReviewDenial: () => handler,
    })
    const approve = vi.fn(async () => {})
    handler = approve
    messageId = 'm2'
    await actions.approveDenied('r1')
    expect(approve).toHaveBeenCalledWith('m2', 'r1')
  })

  it('fails a call after the host lost its handler, so the button shows the failure', async () => {
    const actions = reviewActionsFrom({
      messageId: () => 'm1',
      approveAutoReviewDenial: () => undefined,
    })
    await expect(actions.approveDenied('r1')).rejects.toThrow('This agent cannot record the approval now.')
  })

  it('passes a refusal of the handler through', async () => {
    const refuse = async () => {
      throw new Error('refused')
    }
    const actions = reviewActionsFrom({
      messageId: () => 'm1',
      approveAutoReviewDenial: () => refuse,
    })
    await expect(actions.approveDenied('r1')).rejects.toThrow('refused')
  })
})

describe('shouldPauseSyntaxHighlighting', () => {
  it.each([
    [
      'the hidden premeasure pass',
      { premeasureMode: true },
    ],
    [
      'a scroll',
      {
        syntaxHighlightingPaused: () => true,
      },
    ],
    [
      'a text selection',
      {
        textSelectionActive: () => true,
      },
    ],
  ] as const)('pauses during %s', (_label, context) => {
    expect(shouldPauseSyntaxHighlighting(context)).toBe(true)
  })

  it.each([
    ['no context', undefined],
    ['a context that sets no flag', {}],
    [
      'a context whose flags are all false',
      {
        premeasureMode: false,
        syntaxHighlightingPaused: () => false,
        textSelectionActive: () => false,
      },
    ],
  ] as const)('does not pause with %s', (_label, context) => {
    expect(shouldPauseSyntaxHighlighting(context)).toBe(false)
  })
})

// A held display keeps the DOM that a body shows. The hidden premeasure copy shows
// no reader anything, so it holds nothing: it takes the final HTML at once.
describe('isDisplayHeld', () => {
  it.each([
    [
      'a scroll',
      {
        syntaxHighlightingPaused: () => true,
      },
    ],
    [
      'a text selection',
      {
        textSelectionActive: () => true,
      },
    ],
  ] as const)('holds the display during %s', (_label, context) => {
    expect(isDisplayHeld(context)).toBe(true)
  })

  it.each([
    ['no context', undefined],
    ['a context that sets no flag', {}],
    [
      'the hidden premeasure pass alone',
      { premeasureMode: true },
    ],
    [
      'a context whose flags are all false',
      {
        syntaxHighlightingPaused: () => false,
        textSelectionActive: () => false,
      },
    ],
  ] as const)('does not hold the display with %s', (_label, context) => {
    expect(isDisplayHeld(context)).toBe(false)
  })
})

describe('withRenderReadiness', () => {
  const scopeA: RenderReadiness = {
    track: vi.fn(),
    trackReplacing: vi.fn(),
  }
  const scopeB: RenderReadiness = {
    track: vi.fn(),
    trackReplacing: vi.fn(),
  }

  it('handles undefined base context with or without a replacement readiness scope', () => {
    expect(withRenderReadiness(undefined, undefined)).toBeUndefined()
    expect(withRenderReadiness(undefined, scopeA)).toEqual({ readiness: scopeA })
  })

  it('preserves own reactive getters without premature evaluation while replacing readiness', () => {
    let premeasure = false
    let created = '2026-01-01T00:00:00Z'
    const premeasureSpy = vi.fn(() => premeasure)
    const createdSpy = vi.fn(() => created)

    const base: MarkdownRenderContext = {
      get premeasureMode() { return premeasureSpy() },
      get createdAt() { return createdSpy() },
      get readiness() { return scopeA },
    }

    const overlaid = withRenderReadiness(base, scopeB)
    // Creation must not evaluate any getter on the base context.
    expect(premeasureSpy).not.toHaveBeenCalled()
    expect(createdSpy).not.toHaveBeenCalled()

    expect(overlaid?.readiness).toBe(scopeB)
    expect(overlaid?.premeasureMode).toBe(false)
    expect(overlaid?.createdAt).toBe('2026-01-01T00:00:00Z')

    premeasure = true
    created = '2026-01-02T00:00:00Z'
    expect(overlaid?.premeasureMode).toBe(true)
    expect(overlaid?.createdAt).toBe('2026-01-02T00:00:00Z')
    expect(base.readiness).toBe(scopeA)
  })

  it('walks the prototype chain to preserve inherited getters from Object.create overlays', () => {
    let paused = false
    let created = '2026-05-01T00:00:00Z'
    const baseSpy = vi.fn(() => created)
    const base: MarkdownRenderContext = {
      get createdAt() { return baseSpy() },
      syntaxHighlightingPaused: () => paused,
      get readiness() { return scopeA },
    }
    // Mirrors createRowBodyContext in toolRowState.ts: Object.create(baseContext).
    const derived = Object.create(base) as MarkdownRenderContext
    Object.defineProperty(derived, 'premeasureMode', {
      get: () => true,
      enumerable: true,
      configurable: true,
    })

    const stripped = withRenderReadiness(derived, undefined)
    expect(baseSpy).not.toHaveBeenCalled()
    expect(stripped?.readiness).toBeUndefined()
    expect(stripped?.premeasureMode).toBe(true)
    expect(stripped?.createdAt).toBe('2026-05-01T00:00:00Z')
    expect(stripped?.syntaxHighlightingPaused?.()).toBe(false)

    created = '2026-05-02T00:00:00Z'
    paused = true
    expect(stripped?.createdAt).toBe('2026-05-02T00:00:00Z')
    expect(stripped?.syntaxHighlightingPaused?.()).toBe(true)
  })

  it('binds getters to the base receiver, forwards live data updates and symbol keys, and skips non-enumerable prototype keys', () => {
    const sym = Symbol('tag')
    class CustomContext implements MarkdownRenderContext {
      [sym] = 'sym-value'
      createdAt = '2026-05-01T00:00:00Z'
      #secret = 'live-secret'
      get premeasureMode(): boolean {
        return this.#secret === 'premeasure'
      }

      setSecret(v: string) {
        this.#secret = v
      }
    }

    const base = new CustomContext()
    const overlaid = withRenderReadiness(base, scopeB) as unknown as Record<PropertyKey, unknown>

    // Getter using private field on `this` must bind `this` to `base`, not throw TypeError.
    expect(overlaid.premeasureMode).toBe(false)
    base.setSecret('premeasure')
    expect(overlaid.premeasureMode).toBe(true)

    // Mutable data property updates live through the overlay.
    base.createdAt = '2026-06-01T00:00:00Z'
    expect(overlaid.createdAt).toBe('2026-06-01T00:00:00Z')

    // Symbol keys are preserved.
    expect(overlaid[sym]).toBe('sym-value')

    // Non-enumerable prototype properties (`constructor`) must not be promoted to own enumerable keys.
    expect(Object.prototype.propertyIsEnumerable.call(overlaid, 'constructor')).toBe(false)
  })

  it('preserves own non-enumerable data properties on Object.create contexts like createRowBodyContext', () => {
    const base: MarkdownRenderContext = { createdAt: '2026-05-01T00:00:00Z' }
    const getMessageUiState = vi.fn(() => true)
    const setMessageUiState = vi.fn()
    const body = Object.create(base) as MarkdownRenderContext & {
      getMessageUiState?: (key: string) => boolean | undefined
      setMessageUiState?: (key: string, value: boolean) => void
    }
    // Mirrors createRowBodyContext in toolRowState.ts, which defines these via
    // Object.defineProperties with default `enumerable: false`.
    Object.defineProperties(body, {
      getMessageUiState: { value: getMessageUiState },
      setMessageUiState: { value: setMessageUiState },
    })

    const overlaid = withRenderReadiness(body, scopeB) as typeof body | undefined
    expect(overlaid?.getMessageUiState).toBe(getMessageUiState)
    expect(overlaid?.setMessageUiState).toBe(setMessageUiState)
    expect(overlaid?.createdAt).toBe('2026-05-01T00:00:00Z')

    // Nested Object.create(body) still preserves inherited non-enumerable properties on plain overlays.
    const nested = Object.create(body) as typeof body
    const scoped = withBlockKeyScope(nested, 'extra:')
    expect(scoped.getMessageUiState).toBe(getMessageUiState)
    expect(scoped.setMessageUiState).toBe(setMessageUiState)
    expect(scoped.blockKeyPrefix).toBe('extra:')
  })
})

describe('withBlockKeyScope', () => {
  it('handles undefined context and empty scopes without allocating a new object', () => {
    expect(withBlockKeyScope(undefined, 'a:')).toBeUndefined()
    const base: MarkdownRenderContext = { createdAt: '2026-05-01T00:00:00Z' }
    expect(withBlockKeyScope(base, '')).toBe(base)
  })

  it('composes nested scopes lazily without evaluating getters on base contexts', () => {
    const premeasureSpy = vi.fn(() => false)
    const base: MarkdownRenderContext = {
      get premeasureMode() { return premeasureSpy() },
    }
    const outer = withBlockKeyScope(base, 'extra:')
    const inner = withBlockKeyScope(outer, 'mcp:0:')

    expect(premeasureSpy).not.toHaveBeenCalled()
    expect(outer.blockKeyPrefix).toBe('extra:')
    expect(inner.blockKeyPrefix).toBe('extra:mcp:0:')
    expect(base.blockKeyPrefix).toBeUndefined()
    expect(inner.premeasureMode).toBe(false)
    expect(premeasureSpy).toHaveBeenCalledTimes(1)
  })
})
