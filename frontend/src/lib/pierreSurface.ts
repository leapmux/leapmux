import type {
  DiffLineAnnotation,
  FileContents,
  FileDiffMetadata,
  FileDiffOptions,
  FileOptions,
  HighlighterTypes,
  LineAnnotation,
  PostRenderPhase,
} from '@pierre/diffs'
import type { WorkerPoolManager } from '@pierre/diffs/worker'
import type { Accessor } from 'solid-js'
import {
  areDiffLineAnnotationsEqual,
  areDiffRenderOptionsEqual,
  areFileRenderOptionsEqual,
  areLineAnnotationsEqual,
  areOptionsEqual,
  areThemesEqual,
  File,
  FileDiff,
} from '@pierre/diffs'
import { batch, createEffect, on, onCleanup, untrack } from 'solid-js'
import { highlightsStatus } from './highlightsEngine'
import { PIERRE_DIFF_UNSAFE_CSS, PIERRE_FILE_UNSAFE_CSS } from './pierreUnsafeCss'
import { getPierreWorkerPool } from './pierreWorkerPool'
import { syntaxThemePair } from './syntaxThemeState'
import { syntaxCodePolarity, syntaxThemeGeneration } from './syntaxThemeStore'

export type PierreFileContents = Omit<FileContents, 'cacheKey'> & {
  cacheKey: string
}

export type PierreDiffMetadata = Omit<FileDiffMetadata, 'cacheKey'> & {
  cacheKey: string
}

export type PierrePostRenderPhase = Exclude<PostRenderPhase, 'unmount'>

interface HighlightConfirmationKey {
  targetKey: string
  themeKey: string
}

interface RenderSnapshot<TTarget extends { cacheKey: string }, TOptions, TAnnotation> {
  container: HTMLElement
  target: TTarget
  targetKey: string
  themeKey: string
  options: TOptions
  lineAnnotations: readonly TAnnotation[]
}

class ManagedPierreFile<LAnnotation = undefined, Caret = undefined> extends File<LAnnotation, Caret> {
  renderedTarget(): FileContents | undefined {
    return this.getRenderedFile()
  }

  hasError(): boolean {
    return this.errorWrapper != null
  }

  hasPre(): boolean {
    return this.pre != null
  }

  hasLocalHighlightedTokens(): boolean {
    return this.pre?.querySelector('span[style*="--diffs-token-"]') != null
  }
}

class ManagedPierreDiff<LAnnotation = undefined, Caret = undefined> extends FileDiff<LAnnotation, Caret> {
  private holdsRender = false

  /**
   * Opens the collapsed gaps that hold `lines`, with one render for all of them. Pierre renders again for each gap
   * that it opens, and each render draws more rows than the last one. A line that shows already needs no render.
   */
  revealLines(lines: readonly PierreDiffLine[]): void {
    let isOpened = false
    this.holdsRender = true
    try {
      for (const { lineNumber, side } of lines)
        isOpened = this.revealLine(lineNumber, side) || isOpened
    }
    finally {
      this.holdsRender = false
    }
    if (isOpened)
      this.rerender()
  }

  override rerender(): void {
    if (!this.holdsRender)
      super.rerender()
  }

  renderedTarget(): FileDiffMetadata | undefined {
    return this.getRenderedDiff()
  }

  hasError(): boolean {
    return this.errorWrapper != null
  }

  hasPre(): boolean {
    return this.pre != null
  }

  hasLocalHighlightedTokens(): boolean {
    return this.pre?.querySelector('span[style*="--diffs-token-"]') != null
  }
}

export type PierreFileSurfaceOptions<LAnnotation = undefined, Caret = undefined> = Omit<
  FileOptions<LAnnotation, Caret>,
  'theme' | 'themeType' | 'unsafeCSS' | 'onPostRender' | 'preferredHighlighter'
>

export type PierreDiffSurfaceOptions<LAnnotation = undefined, Caret = undefined> = Omit<
  FileDiffOptions<LAnnotation, Caret>,
  'theme' | 'themeType' | 'unsafeCSS' | 'onPostRender' | 'preferredHighlighter'
>

export interface PierreFileSurfaceParams<LAnnotation = undefined, Caret = undefined> {
  container: Accessor<HTMLElement | undefined>
  file: Accessor<PierreFileContents | undefined>
  options: Accessor<PierreFileSurfaceOptions<LAnnotation, Caret>>
  lineAnnotations?: Accessor<readonly LineAnnotation<LAnnotation>[] | undefined>
  paused?: Accessor<boolean>
  selecting?: Accessor<boolean>
  onPostRender?: (
    container: HTMLElement,
    instance: ManagedPierreFile<LAnnotation, Caret>,
    phase: PierrePostRenderPhase,
  ) => void
}

/** One line of a diff, by the version that counts it. */
export type PierreDiffLine = Pick<DiffLineAnnotation, 'side' | 'lineNumber'>

export interface PierreDiffSurfaceParams<LAnnotation = undefined, Caret = undefined> {
  container: Accessor<HTMLElement | undefined>
  fileDiff: Accessor<PierreDiffMetadata | undefined>
  options: Accessor<PierreDiffSurfaceOptions<LAnnotation, Caret>>
  lineAnnotations?: Accessor<readonly DiffLineAnnotation<LAnnotation>[] | undefined>
  /** The lines that must show. A collapsed gap that holds one opens, because Pierre draws no annotation in it. */
  revealLines?: Accessor<readonly PierreDiffLine[] | undefined> | undefined
  paused?: Accessor<boolean>
  selecting?: Accessor<boolean>
  onPostRender?: (
    container: HTMLElement,
    instance: ManagedPierreDiff<LAnnotation, Caret>,
    phase: PierrePostRenderPhase,
  ) => void
}

export interface PierreSurfaceHandle<TInstance> {
  instance: () => TInstance | undefined
}

interface ManagedPierreInstance<TTarget, TOptions> {
  options: TOptions
  setOptions: (options: TOptions | undefined) => void
  setThemeType: (themeType: 'light' | 'dark') => void
  cleanUp: (recycle?: boolean) => void
  renderedTarget: () => TTarget | undefined
  hasError: () => boolean
  hasPre: () => boolean
  hasLocalHighlightedTokens: () => boolean
}

interface PierreSurfaceAdapter<
  TTarget extends { cacheKey?: string },
  TRequiredTarget extends TTarget & { cacheKey: string },
  TOptions extends { theme?: { light: string, dark: string } | string, themeType?: 'light' | 'dark' | 'system', unsafeCSS?: string },
  TInstance extends ManagedPierreInstance<TTarget, TOptions>,
  TAnnotation,
> {
  createInstance: (
    options: TOptions,
    pool: WorkerPoolManager,
    requestOwnerRender: () => void,
  ) => TInstance
  renderTarget: (
    instance: TInstance,
    fileContainer: HTMLElement,
    target: TRequiredTarget,
    lineAnnotations: readonly TAnnotation[],
    forceRender: boolean,
  ) => boolean
  areAnnotationItemsEqual: (
    left: TAnnotation,
    right: TAnnotation,
  ) => boolean
  unsafeCSS: string
  isCacheConfirmed: (pool: WorkerPoolManager, target: TRequiredTarget, options: TOptions) => boolean
}

function matchesConfirmationKey(
  key: HighlightConfirmationKey | null,
  targetKey: string,
  themeKey: string,
): boolean {
  return key !== null && key.targetKey === targetKey && key.themeKey === themeKey
}

function createPierreSurface<
  TTarget extends { cacheKey?: string },
  TRequiredTarget extends TTarget & { cacheKey: string },
  TCallerOptions extends Record<string, unknown>,
  TOptions extends TCallerOptions & {
    theme?: { light: string, dark: string } | string
    themeType?: 'light' | 'dark' | 'system'
    unsafeCSS?: string
    preferredHighlighter?: HighlighterTypes | undefined
    onPostRender?: (fileContainer: HTMLElement, instance: TInstance, phase: PostRenderPhase) => void
  },
  TInstance extends ManagedPierreInstance<TTarget, TOptions>,
  TAnnotation,
>(
  params: {
    container: Accessor<HTMLElement | undefined>
    target: Accessor<TRequiredTarget | undefined>
    options: Accessor<TCallerOptions>
    lineAnnotations?: Accessor<readonly TAnnotation[] | undefined> | undefined
    paused?: Accessor<boolean> | undefined
    selecting?: Accessor<boolean> | undefined
    onPostRender?: ((container: HTMLElement, instance: TInstance, phase: PierrePostRenderPhase) => void) | undefined
  },
  adapter: PierreSurfaceAdapter<TTarget, TRequiredTarget, TOptions, TInstance, TAnnotation>,
): PierreSurfaceHandle<TInstance> {
  let instance: TInstance | undefined
  let pool: WorkerPoolManager | undefined
  let hasPainted = false
  let disposed = false
  let pendingOwnerRender = false
  let lastConfirmedHighlighted: HighlightConfirmationKey | null = null
  let pendingConfirmedHighlighted: HighlightConfirmationKey | null = null
  let snapshot: RenderSnapshot<TRequiredTarget, TOptions, TAnnotation> | null = null
  let renderedAnnotations: readonly TAnnotation[] = []

  const isHeld = (): boolean => (params.paused?.() ?? false) || (params.selecting?.() ?? false)

  function teardownInstance(): void {
    const prevContainer = snapshot?.container
    instance?.cleanUp()
    instance = undefined
    hasPainted = false
    pendingOwnerRender = false
    lastConfirmedHighlighted = null
    pendingConfirmedHighlighted = null
    snapshot = null
    renderedAnnotations = []
    prevContainer?.removeAttribute('data-pierre-highlighted')
  }

  function isLiveHighlighted(inst: TInstance, active: RenderSnapshot<TRequiredTarget, TOptions, TAnnotation>): boolean {
    if (pool === undefined)
      return false
    return pool.isWorkingPool()
      ? adapter.isCacheConfirmed(pool, active.target, active.options)
      : inst.hasLocalHighlightedTokens()
  }

  const wrappedOnPostRender = (fileContainer: HTMLElement, inst: TInstance, phase: PostRenderPhase): void => {
    if (disposed || phase === 'unmount')
      return
    hasPainted = true

    if (inst.hasError() || !inst.hasPre() || snapshot === null) {
      lastConfirmedHighlighted = null
      pendingConfirmedHighlighted = null
      fileContainer.removeAttribute('data-pierre-highlighted')
    }
    else {
      const rendered = inst.renderedTarget()
      const renderedMatchesSnapshot = rendered === undefined || rendered.cacheKey === snapshot.targetKey
      const liveConfirmed = renderedMatchesSnapshot && isLiveHighlighted(inst, snapshot)
      const pendingMatch = renderedMatchesSnapshot
        && matchesConfirmationKey(pendingConfirmedHighlighted, snapshot.targetKey, snapshot.themeKey)
      const previousMatch = renderedMatchesSnapshot
        && matchesConfirmationKey(lastConfirmedHighlighted, snapshot.targetKey, snapshot.themeKey)

      if (liveConfirmed || pendingMatch) {
        lastConfirmedHighlighted = { targetKey: snapshot.targetKey, themeKey: snapshot.themeKey }
        pendingConfirmedHighlighted = null
        fileContainer.setAttribute('data-pierre-highlighted', 'true')
      }
      else if (previousMatch) {
        // Preserves `data-pierre-highlighted="true"` across in-place option or
        // hunk re-renders after 100-entry LRUMap eviction while target and theme
        // remain unchanged.
        pendingConfirmedHighlighted = null
        fileContainer.setAttribute('data-pierre-highlighted', 'true')
      }
      else {
        lastConfirmedHighlighted = null
        pendingConfirmedHighlighted = null
        fileContainer.removeAttribute('data-pierre-highlighted')
      }
    }

    params.onPostRender?.(fileContainer, inst, phase)
  }

  function renderCurrent(forceRender: boolean): void {
    if (disposed || snapshot === null)
      return
    if (pool === undefined) {
      pool = getPierreWorkerPool()
      if (pool === undefined)
        return
    }
    if (instance === undefined) {
      instance = adapter.createInstance(snapshot.options, pool, requestOwnerRender)
      renderedAnnotations = snapshot.lineAnnotations
      adapter.renderTarget(instance, snapshot.container, snapshot.target, snapshot.lineAnnotations, forceRender)
      return
    }
    const optionsChanged = !areOptionsEqual(instance.options, snapshot.options)
    if (optionsChanged)
      instance.setOptions(snapshot.options)
    const nextAnnotations = snapshot.lineAnnotations
    const annotationsChanged = renderedAnnotations.length !== nextAnnotations.length
      || !renderedAnnotations.every((ann, i) => adapter.areAnnotationItemsEqual(ann, nextAnnotations[i]!))
    renderedAnnotations = nextAnnotations
    adapter.renderTarget(instance, snapshot.container, snapshot.target, snapshot.lineAnnotations, forceRender || optionsChanged || annotationsChanged)
  }

  function requestOwnerRender(): void {
    if (disposed || snapshot === null)
      return
    if (!hasPainted) {
      renderCurrent(true)
      return
    }
    if (untrack(isHeld)) {
      pendingOwnerRender = true
      if (instance !== undefined && isLiveHighlighted(instance, snapshot)) {
        pendingConfirmedHighlighted = { targetKey: snapshot.targetKey, themeKey: snapshot.themeKey }
      }
      else if (!matchesConfirmationKey(pendingConfirmedHighlighted, snapshot.targetKey, snapshot.themeKey)) {
        pendingConfirmedHighlighted = null
      }
      return
    }
    renderCurrent(true)
  }

  // Primary render effect: tracks WASM readiness, container, target, caller
  // options, and syntax theme generation (so same-polarity switches update
  // `nextOptions.theme` immediately). Does NOT track `syntaxCodePolarity` —
  // polarity-only flips run through `instance.setThemeType(...)` below.
  createEffect(() => {
    const status = highlightsStatus()
    const fileContainer = params.container()
    const target = params.target()
    const callerOptions = params.options()
    const lineAnnotations = params.lineAnnotations?.() ?? []
    void syntaxThemeGeneration()

    if (disposed || status !== 'ready' || fileContainer === undefined || target === undefined) {
      teardownInstance()
      return
    }

    if (snapshot !== null && snapshot.container !== fileContainer)
      teardownInstance()

    const pair = syntaxThemePair()
    const nextTheme = { light: pair.light, dark: pair.dark }
    const nextThemeKey = `${pair.light}\0${pair.dark}`
    const nextTargetKey = target.cacheKey
    const nextOptions = {
      ...callerOptions,
      theme: nextTheme,
      themeType: untrack(syntaxCodePolarity),
      unsafeCSS: adapter.unsafeCSS,
      preferredHighlighter: 'highlights',
      onPostRender: wrappedOnPostRender,
    } as TOptions

    const keyChanged = snapshot === null
      || nextTargetKey !== snapshot.targetKey
      || nextThemeKey !== snapshot.themeKey
    if (keyChanged) {
      pendingConfirmedHighlighted = null
      if (!matchesConfirmationKey(lastConfirmedHighlighted, nextTargetKey, nextThemeKey)) {
        lastConfirmedHighlighted = null
        fileContainer.removeAttribute('data-pierre-highlighted')
      }
    }

    snapshot = {
      container: fileContainer,
      target,
      targetKey: nextTargetKey,
      themeKey: nextThemeKey,
      options: nextOptions,
      lineAnnotations,
    }

    if (hasPainted && untrack(isHeld)) {
      pendingOwnerRender = true
      return
    }

    // Wait for `syncPierreWorkerPoolTheme` -> `pool.setRenderOptions` ->
    // `instance.onThemeChange()` when the worker pool's theme has not caught up
    // to the newly committed syntax pair yet, avoiding a stale render and
    // cancelled worker dispatch under the old theme.
    if (
      hasPainted
      && instance !== undefined
      && pool !== undefined
      && !areThemesEqual(pool.getFileRenderOptions().theme, nextTheme)
    ) {
      return
    }

    pendingOwnerRender = false
    untrack(() => renderCurrent(false))
  })

  // Flush any deferred owner render once both pause and selection holds lift.
  createEffect(() => {
    const held = isHeld()
    if (disposed || held || !pendingOwnerRender)
      return
    pendingOwnerRender = false
    untrack(() => renderCurrent(true))
  })

  // Keep light/dark code polarity synchronized without forcing full DOM
  // re-renders on polarity-only switches.
  createEffect(() => {
    const polarity = syntaxCodePolarity()
    if (disposed || instance === undefined)
      return
    if (snapshot !== null) {
      snapshot = {
        ...snapshot,
        options: { ...snapshot.options, themeType: polarity },
      }
    }
    instance.setThemeType(polarity)
  })

  onCleanup(() => {
    disposed = true
    teardownInstance()
    pool = undefined
  })

  return {
    instance: () => instance,
  }
}

/**
 * Mount and manage an imperative `@pierre/diffs` `File` instance inside a
 * Solid component, coordinating pause/selection holds, theme switches,
 * polarity flips, and `data-pierre-highlighted` confirmation.
 */
export function createPierreFileSurface<LAnnotation = undefined, Caret = undefined>(
  params: PierreFileSurfaceParams<LAnnotation, Caret>,
): PierreSurfaceHandle<ManagedPierreFile<LAnnotation, Caret>> {
  return createPierreSurface<
    FileContents,
    PierreFileContents,
    PierreFileSurfaceOptions<LAnnotation, Caret>,
    FileOptions<LAnnotation, Caret>,
    ManagedPierreFile<LAnnotation, Caret>,
    LineAnnotation<LAnnotation>
  >(
    {
      container: params.container,
      target: params.file,
      options: params.options,
      lineAnnotations: params.lineAnnotations,
      paused: params.paused,
      selecting: params.selecting,
      onPostRender: params.onPostRender,
    },
    {
      unsafeCSS: PIERRE_FILE_UNSAFE_CSS,
      createInstance: (options, pool, requestOwnerRender) => new ManagedPierreFile(options, pool, requestOwnerRender),
      // Always pass an array (never `undefined`) so `@pierre/diffs` clears Shadow DOM slots when transitioning to empty.
      renderTarget: (inst, fileContainer, file, lineAnnotations, forceRender) => inst.render({
        file,
        fileContainer,
        lineAnnotations: [...lineAnnotations],
        forceRender,
      }),
      areAnnotationItemsEqual: areLineAnnotationsEqual,
      isCacheConfirmed: (pool, file, options) => {
        const cached = pool.getFileResultCache(file)
        return cached != null
          && areFileRenderOptionsEqual(cached.options, pool.getFileRenderOptions())
          && areThemesEqual(cached.options.theme, options.theme)
      },
    },
  )
}

/**
 * Mount and manage an imperative `@pierre/diffs` `FileDiff` instance inside a
 * Solid component, coordinating pause/selection holds, theme switches,
 * polarity flips, and `data-pierre-highlighted` confirmation.
 */
export function createPierreDiffSurface<LAnnotation = undefined, Caret = undefined>(
  params: PierreDiffSurfaceParams<LAnnotation, Caret>,
): PierreSurfaceHandle<ManagedPierreDiff<LAnnotation, Caret>> {
  const reveal = (inst: ManagedPierreDiff<LAnnotation, Caret>) => inst.revealLines(untrack(() => params.revealLines?.()) ?? [])
  const surface = createPierreSurface<
    FileDiffMetadata,
    PierreDiffMetadata,
    PierreDiffSurfaceOptions<LAnnotation, Caret>,
    FileDiffOptions<LAnnotation, Caret>,
    ManagedPierreDiff<LAnnotation, Caret>,
    DiffLineAnnotation<LAnnotation>
  >(
    {
      container: params.container,
      target: params.fileDiff,
      options: params.options,
      lineAnnotations: params.lineAnnotations,
      paused: params.paused,
      selecting: params.selecting,
      onPostRender: params.onPostRender,
    },
    {
      unsafeCSS: PIERRE_DIFF_UNSAFE_CSS,
      createInstance: (options, pool, requestOwnerRender) => new ManagedPierreDiff(options, pool, requestOwnerRender),
      // Always pass an array (never `undefined`) so `@pierre/diffs` clears Shadow DOM slots when transitioning to empty.
      // The batch keeps back the report of the paint until each line shows, so that no reader scrolls to a line in a gap.
      renderTarget: (inst, fileContainer, fileDiff, lineAnnotations, forceRender) => batch(() => {
        const rendered = inst.render({
          fileDiff,
          fileContainer,
          lineAnnotations: [...lineAnnotations],
          forceRender,
        })
        reveal(inst)
        return rendered
      }),
      areAnnotationItemsEqual: areDiffLineAnnotationsEqual,
      isCacheConfirmed: (pool, fileDiff, options) => {
        const cached = pool.getDiffResultCache(fileDiff)
        return cached != null
          && areDiffRenderOptionsEqual(cached.options, pool.getDiffRenderOptions())
          && areThemesEqual(cached.options.theme, options.theme)
      },
    },
  )
  createEffect(on(() => params.revealLines?.(), () => {
    const inst = surface.instance()
    if (inst)
      reveal(inst)
  }, { defer: true }))
  return surface
}
