import type { ContextProviderComponent } from 'solid-js'
import type { LocalLinkResolveOptions } from '~/lib/localLinks'
import type { PathFlavor } from '~/lib/paths'
import { createMemo, useContext } from 'solid-js'
import { createStableContext } from '~/lib/createStableContext'
import { flavorFromOs } from '~/lib/paths'

/**
 * Snapshot passed to a local-link activation callback when a user activates a
 * local link or standalone local image in rendered Markdown.
 */
export interface MarkdownLocalLinkActivationSource extends LocalLinkResolveOptions {
  literalPath?: boolean
  workerId: string
  placement?: 'child'
  /** Bring the originating tile/tab into focus before opening or revealing. */
  activateSource?: () => void
}

/**
 * Ambient context for Markdown rendered inside a surface tied to a worker
 * (agent tab, file viewer tab, terminal tab, or sidebar Goals & To-dos).
 *
 * Callers should populate every property with a reactive getter (via
 * {@link createMarkdownLocalLinkContext}) so changes to a tab's `workingDir`,
 * `filePath`, or `workerId` propagate to descendant `MarkdownText` instances
 * without remounting the pane or re-running effects on unrelated tab metadata.
 */
export interface MarkdownLocalLinkActivateOptions {
  literalPath?: boolean
  placement?: 'child' | undefined
  /** Resolve relative links against this directory instead of the context's directories. */
  workingDir?: string | undefined
}

export interface MarkdownLocalLinkContextValue extends Readonly<LocalLinkResolveOptions> {
  readonly workerId: string
  readonly onActivate: (rawHref: string, options?: MarkdownLocalLinkActivateOptions) => void
  readonly canOpenChild?: boolean
}

export interface CreateMarkdownLocalLinkContextSpec {
  workerId: () => string
  baseDir: (flavor: PathFlavor) => string
  workingDir: () => string
  homeDir: () => string
  workerOs: (workerId: string) => string | undefined
  getOnActivate: () => ((rawHref: string, source: MarkdownLocalLinkActivationSource) => void) | undefined
  activateSource?: () => void
  canOpenChild?: () => boolean
}

/**
 * Build a stable context object backed by per-field `createMemo`s so unrelated
 * tab metadata updates (status flips, title renames, unread badges, MRU stamps)
 * do not notify descendant `MarkdownText` hydration effects, while changes to
 * `getOnActivate()` still toggle interactivity reactively without remounting.
 */
export function createMarkdownLocalLinkContext(
  spec: CreateMarkdownLocalLinkContextSpec,
): MarkdownLocalLinkContextValue {
  const hasActivator = createMemo(() => spec.getOnActivate() !== undefined)
  const workerId = createMemo(() => (hasActivator()
    ? spec.workerId()
    : ''))
  const flavor = createMemo<PathFlavor>(() => flavorFromOs(spec.workerOs(workerId())))
  const baseDir = createMemo(() => spec.baseDir(flavor()))
  const workingDir = createMemo(() => spec.workingDir())
  const homeDir = createMemo(() => spec.homeDir())

  return {
    get workerId() { return workerId() },
    get baseDir() { return baseDir() },
    get workingDir() { return workingDir() },
    get homeDir() { return homeDir() },
    get flavor() { return flavor() },
    get canOpenChild() { return spec.canOpenChild?.() ?? false },
    onActivate: (rawHref: string, options?: MarkdownLocalLinkActivateOptions) => {
      const handler = spec.getOnActivate()
      if (!handler)
        return
      const currentWorkerId = spec.workerId()
      const currentFlavor = flavorFromOs(spec.workerOs(currentWorkerId))
      const overrideDir = options?.workingDir
      handler(rawHref, {
        workerId: currentWorkerId,
        ...(options?.literalPath && { literalPath: true }),
        baseDir: overrideDir || spec.baseDir(currentFlavor),
        workingDir: overrideDir || spec.workingDir(),
        homeDir: spec.homeDir(),
        flavor: currentFlavor,
        ...(options?.placement && { placement: options.placement }),
        ...(spec.activateSource
          ? { activateSource: spec.activateSource }
          : {}),
      })
    },
  }
}

/**
 * Wrap a parent local-link context so an overlay host (such as a popover) can
 * run a dismissal callback immediately before forwarding local-link activation,
 * while preserving every reactive field getter on `parent`.
 */
export function withMarkdownLocalLinkBeforeActivate(
  parent: MarkdownLocalLinkContextValue | undefined,
  beforeActivate: () => void,
): MarkdownLocalLinkContextValue | undefined {
  if (!parent)
    return undefined
  return {
    get workerId() { return parent.workerId },
    get baseDir() { return parent.baseDir },
    get workingDir() { return parent.workingDir },
    get homeDir() { return parent.homeDir },
    get flavor() { return parent.flavor },
    get canOpenChild() { return parent.canOpenChild ?? false },
    onActivate: (rawHref: string, options?: MarkdownLocalLinkActivateOptions) => {
      beforeActivate()
      if (options)
        parent.onActivate(rawHref, options)
      else
        parent.onActivate(rawHref)
    },
  }
}

/**
 * Wrap a parent local-link context so that the relative links of one document resolve
 * against `getWorkingDir()`. An artifact version records the directory that it came
 * from, which can differ from the directory of the tab. While the getter returns an
 * empty string, the directories of `parent` apply.
 */
export function createMarkdownLocalLinkWorkingDir(
  parent: MarkdownLocalLinkContextValue | undefined,
  getWorkingDir: () => string,
): MarkdownLocalLinkContextValue | undefined {
  if (!parent)
    return undefined
  return {
    get workerId() { return parent.workerId },
    get baseDir() { return getWorkingDir() || parent.baseDir },
    get workingDir() { return getWorkingDir() || parent.workingDir },
    get homeDir() { return parent.homeDir },
    get flavor() { return parent.flavor },
    get canOpenChild() { return parent.canOpenChild ?? false },
    onActivate: (rawHref: string, options?: MarkdownLocalLinkActivateOptions) => {
      const workingDir = options?.workingDir || getWorkingDir()
      const next: MarkdownLocalLinkActivateOptions = {
        ...(options?.literalPath && { literalPath: true }),
        ...(options?.placement ? { placement: options.placement } : {}),
        ...(workingDir ? { workingDir } : {}),
      }
      if (next.placement || next.workingDir || next.literalPath)
        parent.onActivate(rawHref, next)
      else
        parent.onActivate(rawHref)
    },
  }
}

const MarkdownLocalLinkContext = createStableContext<MarkdownLocalLinkContextValue | undefined>(
  'chat/markdownLocalLinks',
  undefined,
)

/**
 * Provide local-link and local-image resolution context to descendant
 * `MarkdownText` components. Pass `value={undefined}` to opt a nested subtree
 * (such as a non-interactive hover tooltip or landmark preview) out of an
 * ancestor provider.
 */
export const MarkdownLocalLinkProvider: ContextProviderComponent<MarkdownLocalLinkContextValue | undefined>
  = MarkdownLocalLinkContext.Provider

/**
 * Read the nearest `MarkdownLocalLinkProvider` value, or `undefined` when
 * rendered outside any worker-associated surface.
 */
export function useMarkdownLocalLinks(): MarkdownLocalLinkContextValue | undefined {
  return useContext(MarkdownLocalLinkContext)
}
