import type { LucideIcon } from 'lucide-solid'
import type { JSX, ParentComponent } from 'solid-js'
import type { MarkdownLocalLinkContextValue } from './markdownLocalLinks'
import type { MentionKind, ParsedMentionHref } from '~/lib/mentions/mentionUri'
import AppWindow from 'lucide-solid/icons/app-window'
import Book from 'lucide-solid/icons/book'
import Bot from 'lucide-solid/icons/bot'
import FileIcon from 'lucide-solid/icons/file'
import FileChartColumn from 'lucide-solid/icons/file-chart-column'
import FolderClosed from 'lucide-solid/icons/folder-closed'
import GitBranch from 'lucide-solid/icons/git-branch'
import GitFork from 'lucide-solid/icons/git-fork'
import Globe from 'lucide-solid/icons/globe'
import Layers from 'lucide-solid/icons/layers'
import Library from 'lucide-solid/icons/library'
import Monitor from 'lucide-solid/icons/monitor'
import Server from 'lucide-solid/icons/server'
import Sparkle from 'lucide-solid/icons/sparkle'
import Sparkles from 'lucide-solid/icons/sparkles'
import Terminal from 'lucide-solid/icons/terminal'
import Zap from 'lucide-solid/icons/zap'
import { createEffect, createSignal, onCleanup, Show, useContext } from 'solid-js'
import { render } from 'solid-js/web'
import { createStableContext } from '~/lib/createStableContext'
import {
  isMentionKind,
  MENTION_CHIP_ATTRIBUTE,
  MENTION_HREF_ATTRIBUTE,
  parseLeapMuxMentionHref,
} from '~/lib/mentions/mentionUri'
import { calcPopoverPosition } from '~/lib/popoverPosition'
import * as styles from './markdownMentionChips.css'

/** Data attribute recording the mention kind on each prepended chip SVG icon. */
export const MENTION_CHIP_ICON_ATTRIBUTE = 'data-mention-chip-icon'

const MENTION_ICON_COMPONENTS: Record<MentionKind, LucideIcon> = {
  'agent': Bot,
  'terminal': Terminal,
  'browser': Globe,
  'computer': Monitor,
  'tab': AppWindow,
  'worker': Server,
  'workspace': Layers,
  'memory': Book,
  'role': Sparkle,
  'artifact': FileChartColumn,
  'artifact-group': Library,
  'automation': Zap,
  'branch': GitBranch,
  'worktree': GitFork,
  'file': FileIcon,
  'dir': FolderClosed,
  'skill': Sparkles,
}

const prototypeCache = new Map<MentionKind, SVGSVGElement>()

export function getMentionIconPrototype(kind: MentionKind): SVGSVGElement {
  const cached = prototypeCache.get(kind)
  if (cached)
    return cached

  const IconComponent = MENTION_ICON_COMPONENTS[kind]
  const host = document.createElement('span')
  let prototype: SVGSVGElement | undefined
  // Render with `{ owner: null }` so the shared cache never captures an ancestor context.
  const dispose = render(() => <IconComponent />, host, undefined, { owner: null })
  try {
    const svg = host.querySelector('svg')
    if (!svg)
      throw new Error(`Expected Lucide icon for mention kind "${kind}" to render an <svg> element`)
    prototype = svg.cloneNode(true) as SVGSVGElement
  }
  finally {
    dispose()
  }

  prototype.setAttribute('aria-hidden', 'true')
  prototype.setAttribute('focusable', 'false')
  prototype.setAttribute(MENTION_CHIP_ICON_ATTRIBUTE, kind)
  prototypeCache.set(kind, prototype)
  return prototype
}

function findDirectMentionIcons(el: HTMLElement): Element[] {
  const icons: Element[] = []
  for (const child of el.children) {
    if (child.classList.contains(styles.mentionChipIconClass))
      icons.push(child)
  }
  return icons
}

/** Ensure a rendered mention chip starts with its cached decorative SVG icon. */
export function syncMentionChipIcon(el: HTMLElement, kind: MentionKind | undefined): void {
  const existing = findDirectMentionIcons(el)
  if (kind === undefined) {
    for (const icon of existing)
      icon.remove()
    return
  }

  if (
    existing.length === 1
    && existing[0] === el.firstChild
    && existing[0].getAttribute(MENTION_CHIP_ICON_ATTRIBUTE) === kind
  ) {
    return
  }

  for (const icon of existing)
    icon.remove()
  const iconSvg = getMentionIconPrototype(kind).cloneNode(true) as SVGSVGElement
  iconSvg.classList.add(styles.mentionChipIconClass)
  el.prepend(iconSvg)
}

export interface MentionLiveMetadata {
  /** Current live title/name of the entity, if known. */
  title?: string | undefined
  /** Worker name hosting the entity, if known. */
  workerName?: string | undefined
  /** Short description (used for skills, roles, automations). */
  description?: string | undefined
  /** Source label badge (used for skills, e.g., "Project", "User", "LeapMux"). */
  sourceLabel?: string | undefined
  /** Leading slash/dollar token to insert into the composer for skills (e.g., "/review "). */
  leadingText?: string | undefined
  /** False when the entity is closed, deleted, or its Worker is offline. */
  available: boolean
  /** Reason shown in tooltip when `available === false`. */
  unavailableReason?: string | undefined
}

export interface MentionActivationRequest {
  mention: ParsedMentionHref
  href: string
  label: string
  anchorEl: HTMLElement
  localLinks?: MarkdownLocalLinkContextValue | undefined
}

export interface MentionActivationContextValue {
  /** Read-only navigation for non-skill mention chips. Never executes a skill or approves a prompt. */
  activate: (req: MentionActivationRequest) => void
  /** Resolve live store metadata for hover tooltips and unavailable styling. */
  resolveMetadata?: ((mention: ParsedMentionHref, label: string) => MentionLiveMetadata | undefined) | undefined
  /** Insert a skill token into the active composer (explicit button inside the skill info popover). */
  insertSkillIntoComposer?: ((skillName: string, leadingText: string) => void) | undefined
}

const [registeredHandler, setRegisteredHandler] = createSignal<MentionActivationContextValue | undefined>(undefined)

/**
 * Register the active shell's mention activation handler (mirroring `provideMemoryShell`).
 * Cleans up automatically when the registering component unmounts.
 */
export function provideMentionActivation(handler: MentionActivationContextValue): void {
  setRegisteredHandler(handler)
  onCleanup(() => setRegisteredHandler(prev => (prev === handler ? undefined : prev)))
}

const MentionActivationContext = createStableContext<(() => MentionActivationContextValue | undefined) | undefined>(
  'chat/mentionActivation',
  undefined,
)

/**
 * Single top-level provider mounted in `app.tsx` wrapping both `<DesktopRouteChrome>`
 * and `<UserMenuDialogs />`, so chat messages, artifacts, and `MemoryDialog` share
 * the active shell's mention activation and metadata lookup.
 */
export const MentionActivationProvider: ParentComponent<{
  value?: MentionActivationContextValue | undefined
}> = (props) => {
  const getter = () => props.value ?? registeredHandler()
  return (
    <MentionActivationContext.Provider value={getter}>
      {props.children}
    </MentionActivationContext.Provider>
  )
}

export function useMentionActivation(): () => MentionActivationContextValue | undefined {
  const getter = useContext(MentionActivationContext)
  return () => (getter ? getter() : registeredHandler())
}

/** Extract the visible label text of a rendered mention chip (ignoring its decorative SVG icon). */
export function mentionChipLabelText(el: HTMLElement): string {
  return (el.textContent ?? '').trim()
}

/** Build the hover/focus tooltip text for a rendered mention chip. */
export function formatMentionTooltip(
  mention: ParsedMentionHref,
  sentLabel: string,
  meta: MentionLiveMetadata | undefined,
): string {
  const parts: string[] = []
  const currentTitle = meta?.title?.trim()
  if (currentTitle) {
    parts.push(currentTitle)
    if (sentLabel && sentLabel !== currentTitle)
      parts.push(`Was "${sentLabel}" when sent`)
  }
  else {
    parts.push(sentLabel || mention.id)
  }

  const details: string[] = []
  if (meta?.workerName)
    details.push(meta.workerName)
  else if (mention.params.worker)
    details.push(`Worker ${mention.params.worker}`)
  details.push(`${mention.kind}:${mention.id}`)
  if (meta && !meta.available && meta.unavailableReason)
    details.push(meta.unavailableReason)

  parts.push(details.join(' · '))
  return parts.join('\n')
}

export function parseMentionChipElement(el: Element): { mention: ParsedMentionHref, href: string, label: string } | undefined {
  const href = el.getAttribute(MENTION_HREF_ATTRIBUTE)
  if (!href)
    return undefined
  const mention = parseLeapMuxMentionHref(href)
  if (!mention)
    return undefined
  const kindAttr = el.getAttribute(MENTION_CHIP_ATTRIBUTE)
  if (!kindAttr || !isMentionKind(kindAttr) || kindAttr !== mention.kind)
    return undefined
  return {
    mention,
    href,
    label: el instanceof HTMLElement ? mentionChipLabelText(el) : (el.textContent ?? '').trim(),
  }
}

export interface SkillMentionPopoverState {
  anchorEl: HTMLElement
  mention: ParsedMentionHref
  label: string
  meta?: MentionLiveMetadata | undefined
}

/**
 * Read-only info popover shown when clicking a `leapmux:skill/` mention chip.
 * Never executes a skill directly; offers an explicit **Insert into Composer** button.
 */
export function SkillMentionInfoPopover(props: {
  state: () => SkillMentionPopoverState | undefined
  onClose: () => void
  onInsert?: ((skillName: string, leadingText: string) => void) | undefined
}): JSX.Element {
  let popoverEl: HTMLDivElement | undefined

  createEffect(() => {
    const current = props.state()
    const el = popoverEl
    if (!current || !el)
      return

    try {
      if (typeof el.showPopover === 'function')
        el.showPopover()
    }
    catch {
      // Ignore in test environments without Popover API.
    }

    const pos = calcPopoverPosition(current.anchorEl, el, { placement: 'auto', offset: 4 })
    el.style.left = `${Math.round(pos.left)}px`
    el.style.top = `${Math.round(pos.top)}px`

    const onPointerDown = (ev: MouseEvent) => {
      if (ev.target instanceof Node && (el.contains(ev.target) || current.anchorEl.contains(ev.target)))
        return
      props.onClose()
    }
    const onKeyDown = (ev: KeyboardEvent) => {
      if (ev.key === 'Escape') {
        ev.preventDefault()
        ev.stopPropagation()
        props.onClose()
      }
    }
    document.addEventListener('mousedown', onPointerDown, true)
    document.addEventListener('keydown', onKeyDown, true)
    onCleanup(() => {
      document.removeEventListener('mousedown', onPointerDown, true)
      document.removeEventListener('keydown', onKeyDown, true)
      try {
        if (typeof el.hidePopover === 'function')
          el.hidePopover()
      }
      catch {
        // Ignore when already closed.
      }
    })
  })

  return (
    <Show when={props.state()}>
      {(current) => {
        const skillName = () => current().mention.id
        const leadingText = () => current().meta?.leadingText || `/${skillName()} `
        const sourceLabel = () => current().meta?.sourceLabel || 'Skill'
        const description = () => current().meta?.description || 'Reusable skill or command. Inserting prepares it in the active composer without executing it.'
        return (
          <div
            ref={popoverEl}
            popover="manual"
            role="dialog"
            aria-label={`Skill ${skillName()}`}
            data-testid="skill-mention-info-popover"
            class={styles.skillInfoPopover}
          >
            <div class={styles.skillInfoHeader}>
              <span class={styles.skillInfoTitle}>
                {`/${skillName()}`}
              </span>
              <span class={styles.skillInfoBadge}>{sourceLabel()}</span>
            </div>
            <p class={styles.skillInfoDesc}>{description()}</p>
            <Show when={props.onInsert}>
              <div class={styles.skillInfoFooter}>
                <button
                  type="button"
                  class={styles.skillInsertButton}
                  onClick={() => {
                    const insert = props.onInsert
                    const name = skillName()
                    const text = leadingText()
                    props.onClose()
                    insert?.(name, text)
                  }}
                >
                  Insert into Composer
                </button>
              </div>
            </Show>
          </div>
        )
      }}
    </Show>
  )
}
