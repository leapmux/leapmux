import type {
  FileContents,
  FileDiffMetadata,
  FileDiffOptions,
  FileOptions,
  PostRenderPhase,
} from '@pierre/diffs'
import type { WorkerPoolManager } from '@pierre/diffs/worker'
import type { Accessor } from 'solid-js'
import {
  areDiffRenderOptionsEqual,
  areFileRenderOptionsEqual,
  areOptionsEqual,
  areThemesEqual,
  File,
  FileDiff,
} from '@pierre/diffs'
import { createEffect, onCleanup, untrack } from 'solid-js'
import { highlightsStatus } from './highlightsEngine'
import { PIERRE_SURFACE_UNSAFE_CSS } from './pierreUnsafeCss'
import { getPierreWorkerPool } from './pierreWorkerPool'
import { syntaxThemePair } from './syntaxThemeState'
import { syntaxCodePolarity, syntaxThemeGeneration } from './syntaxThemeStore'

interface HighlightConfirmationKey {
  targetKey: string
  themeKey: string
}

export type PierreFileSurfaceOptions<LAnnotation = undefined, Caret = undefined> = Omit<
  FileOptions<LAnnotation, Caret>,
  'theme' | 'themeType' | 'unsafeCSS' | 'onPostRender'
>

export type PierreDiffSurfaceOptions<LAnnotation = undefined, Caret = undefined> = Omit<
  FileDiffOptions<LAnnotation, Caret>,
  'theme' | 'themeType' | 'unsafeCSS' | 'onPostRender'
>

export interface PierreFileSurfaceParams<LAnnotation = undefined, Caret = undefined> {
  container: Accessor<HTMLElement | undefined>
  file: Accessor<FileContents | undefined>
  options: Accessor<PierreFileSurfaceOptions<LAnnotation, Caret>>
  paused?: Accessor<boolean>
  selecting?: Accessor<boolean>
  onPostRender?: (container: HTMLElement, instance: File<LAnnotation, Caret>, phase: PostRenderPhase) => void
}

export interface PierreDiffSurfaceParams<LAnnotation = undefined, Caret = undefined> {
  container: Accessor<HTMLElement | undefined>
  fileDiff: Accessor<FileDiffMetadata | undefined>
  options: Accessor<PierreDiffSurfaceOptions<LAnnotation, Caret>>
  paused?: Accessor<boolean>
  selecting?: Accessor<boolean>
  onPostRender?: (container: HTMLElement, instance: FileDiff<LAnnotation, Caret>, phase: PostRenderPhase) => void
}

export interface PierreSurfaceHandle<TInstance> {
  instance: () => TInstance | undefined
}

interface ManagedPierreInstance<TOptions> {
  options: TOptions
  setOptions: (options: TOptions | undefined) => void
  setThemeType: (themeType: 'light' | 'dark') => void
  cleanUp: (recycle?: boolean) => void
}

interface PierreSurfaceAdapter<
  TTarget,
  TOptions extends { theme?: { light: string, dark: string } | string, themeType?: 'light' | 'dark' | 'system', unsafeCSS?: string },
  TInstance extends ManagedPierreInstance<TOptions>,
> {
  getTargetKey: (target: TTarget) => string
  createInstance: (
    options: TOptions,
    pool: WorkerPoolManager,
    requestOwnerRender: () => void,
  ) => TInstance
  renderTarget: (
    instance: TInstance,
    fileContainer: HTMLElement,
    target: TTarget,
    forceRender: boolean,
  ) => boolean
  isCacheConfirmed: (pool: WorkerPoolManager, target: TTarget, options: TOptions) => boolean
}

function fileTargetKey(file: FileContents): string {
  return file.cacheKey ?? `${file.name}\0${file.lang ?? ''}\0${file.contents.length}`
}

function diffTargetKey(diff: FileDiffMetadata): string {
  return diff.cacheKey ?? `${diff.name}\0${diff.prevName ?? ''}\0${diff.hunks.length}`
}

function createPierreSurface<
  TTarget,
  TCallerOptions extends Record<string, unknown>,
  TOptions extends TCallerOptions & {
    theme?: { light: string, dark: string } | string
    themeType?: 'light' | 'dark' | 'system'
    unsafeCSS?: string
    onPostRender?: (fileContainer: HTMLElement, instance: TInstance, phase: PostRenderPhase) => void
  },
  TInstance extends ManagedPierreInstance<TOptions>,
>(
  params: {
    container: Accessor<HTMLElement | undefined>
    target: Accessor<TTarget | undefined>
    options: Accessor<TCallerOptions>
    paused?: Accessor<boolean> | undefined
    selecting?: Accessor<boolean> | undefined
    onPostRender?: ((container: HTMLElement, instance: TInstance, phase: PostRenderPhase) => void) | undefined
  },
  adapter: PierreSurfaceAdapter<TTarget, TOptions, TInstance>,
): PierreSurfaceHandle<TInstance> {
  let instance: TInstance | undefined
  let pool: WorkerPoolManager | undefined
  let hasPainted = false
  let disposed = false
  let pendingOwnerRender = false
  let lastConfirmedHighlighted: HighlightConfirmationKey | null = null
  let pendingConfirmedHighlighted: HighlightConfirmationKey | null = null
  let latestContainer: HTMLElement | undefined
  let latestTarget: TTarget | undefined
  let latestTargetKey = ''
  let latestThemeKey = ''
  let latestOptions: TOptions | undefined

  const isHeld = (): boolean => (params.paused?.() ?? false) || (params.selecting?.() ?? false)

  const wrappedOnPostRender = (fileContainer: HTMLElement, inst: TInstance, phase: PostRenderPhase): void => {
    if (disposed || phase === 'unmount')
      return
    hasPainted = true

    const shadow = fileContainer.shadowRoot
    const hasError = shadow?.querySelector('[data-error-wrapper]') != null
    const hasPre = shadow?.querySelector('pre') != null

    if (hasError || !hasPre || latestTarget === undefined || latestOptions === undefined) {
      lastConfirmedHighlighted = null
      pendingConfirmedHighlighted = null
      fileContainer.removeAttribute('data-pierre-highlighted')
    }
    else {
      const liveConfirmed = pool !== undefined
        && adapter.isCacheConfirmed(pool, latestTarget, latestOptions)
      const pendingMatch = pendingConfirmedHighlighted !== null
        && pendingConfirmedHighlighted.targetKey === latestTargetKey
        && pendingConfirmedHighlighted.themeKey === latestThemeKey
      const previousMatch = lastConfirmedHighlighted !== null
        && lastConfirmedHighlighted.targetKey === latestTargetKey
        && lastConfirmedHighlighted.themeKey === latestThemeKey

      if (liveConfirmed || pendingMatch) {
        lastConfirmedHighlighted = { targetKey: latestTargetKey, themeKey: latestThemeKey }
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
    if (disposed || latestContainer === undefined || latestTarget === undefined || latestOptions === undefined)
      return
    if (pool === undefined) {
      pool = getPierreWorkerPool()
      if (pool === undefined)
        return
    }
    if (instance === undefined) {
      instance = adapter.createInstance(latestOptions, pool, requestOwnerRender)
      adapter.renderTarget(instance, latestContainer, latestTarget, forceRender)
      return
    }
    const optionsChanged = !areOptionsEqual(instance.options, latestOptions)
    if (optionsChanged)
      instance.setOptions(latestOptions)
    adapter.renderTarget(instance, latestContainer, latestTarget, forceRender || optionsChanged)
  }

  function requestOwnerRender(): void {
    if (disposed)
      return
    if (!hasPainted) {
      renderCurrent(true)
      return
    }
    if (untrack(isHeld)) {
      pendingOwnerRender = true
      if (
        pool !== undefined
        && latestTarget !== undefined
        && latestOptions !== undefined
        && adapter.isCacheConfirmed(pool, latestTarget, latestOptions)
      ) {
        pendingConfirmedHighlighted = { targetKey: latestTargetKey, themeKey: latestThemeKey }
      }
      else {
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
    void syntaxThemeGeneration()

    if (disposed || status !== 'ready' || fileContainer === undefined || target === undefined)
      return

    if (latestContainer !== undefined && latestContainer !== fileContainer) {
      instance?.cleanUp()
      instance = undefined
      hasPainted = false
      pendingOwnerRender = false
      lastConfirmedHighlighted = null
      pendingConfirmedHighlighted = null
    }

    const pair = syntaxThemePair()
    const nextTheme = { light: pair.light, dark: pair.dark }
    const nextThemeKey = `${pair.light}\0${pair.dark}`
    const nextTargetKey = adapter.getTargetKey(target)
    const nextOptions = {
      ...callerOptions,
      theme: nextTheme,
      themeType: untrack(syntaxCodePolarity),
      unsafeCSS: PIERRE_SURFACE_UNSAFE_CSS,
      onPostRender: wrappedOnPostRender,
    } as TOptions

    const keyChanged = nextTargetKey !== latestTargetKey || nextThemeKey !== latestThemeKey
    if (keyChanged) {
      pendingConfirmedHighlighted = null
      if (
        lastConfirmedHighlighted === null
        || lastConfirmedHighlighted.targetKey !== nextTargetKey
        || lastConfirmedHighlighted.themeKey !== nextThemeKey
      ) {
        lastConfirmedHighlighted = null
        fileContainer.removeAttribute('data-pierre-highlighted')
      }
    }

    latestContainer = fileContainer
    latestTarget = target
    latestTargetKey = nextTargetKey
    latestThemeKey = nextThemeKey
    latestOptions = nextOptions

    if (hasPainted && untrack(isHeld)) {
      pendingOwnerRender = true
      return
    }

    pendingOwnerRender = false
    renderCurrent(false)
  })

  // Flush any deferred owner render once both pause and selection holds lift.
  createEffect(() => {
    const held = isHeld()
    if (disposed || held || !pendingOwnerRender)
      return
    pendingOwnerRender = false
    renderCurrent(true)
  })

  // Keep light/dark code polarity synchronized without forcing full DOM
  // re-renders on polarity-only switches.
  createEffect(() => {
    const polarity = syntaxCodePolarity()
    if (disposed || instance === undefined)
      return
    if (latestOptions !== undefined)
      latestOptions = { ...latestOptions, themeType: polarity }
    instance.setThemeType(polarity)
  })

  onCleanup(() => {
    disposed = true
    pendingOwnerRender = false
    lastConfirmedHighlighted = null
    pendingConfirmedHighlighted = null
    instance?.cleanUp()
    instance = undefined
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
): PierreSurfaceHandle<File<LAnnotation, Caret>> {
  return createPierreSurface<
    FileContents,
    PierreFileSurfaceOptions<LAnnotation, Caret>,
    FileOptions<LAnnotation, Caret>,
    File<LAnnotation, Caret>
  >(
    {
      container: params.container,
      target: params.file,
      options: params.options,
      paused: params.paused,
      selecting: params.selecting,
      onPostRender: params.onPostRender,
    },
    {
      getTargetKey: fileTargetKey,
      createInstance: (options, pool, requestOwnerRender) => new File(options, pool, requestOwnerRender),
      renderTarget: (inst, fileContainer, file, forceRender) => inst.render({ file, fileContainer, forceRender }),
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
): PierreSurfaceHandle<FileDiff<LAnnotation, Caret>> {
  return createPierreSurface<
    FileDiffMetadata,
    PierreDiffSurfaceOptions<LAnnotation, Caret>,
    FileDiffOptions<LAnnotation, Caret>,
    FileDiff<LAnnotation, Caret>
  >(
    {
      container: params.container,
      target: params.fileDiff,
      options: params.options,
      paused: params.paused,
      selecting: params.selecting,
      onPostRender: params.onPostRender,
    },
    {
      getTargetKey: diffTargetKey,
      createInstance: (options, pool, requestOwnerRender) => new FileDiff(options, pool, requestOwnerRender),
      renderTarget: (inst, fileContainer, fileDiff, forceRender) => inst.render({ fileDiff, fileContainer, forceRender }),
      isCacheConfirmed: (pool, fileDiff, options) => {
        const cached = pool.getDiffResultCache(fileDiff)
        return cached != null
          && areDiffRenderOptionsEqual(cached.options, pool.getDiffRenderOptions())
          && areThemesEqual(cached.options.theme, options.theme)
      },
    },
  )
}
