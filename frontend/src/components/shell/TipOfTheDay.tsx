import type { Component } from 'solid-js'
import type { SiteTip } from '~/generated/tips/tips'
import type { Platform } from '~/lib/shortcuts/types'
import ArrowUpRight from 'lucide-solid/icons/arrow-up-right'
import Lightbulb from 'lucide-solid/icons/lightbulb'
import { createMemo, For, Show } from 'solid-js'
import { isTauriApp } from '~/api/platformBridge'
import { Icon } from '~/components/common/Icon'
import { SITE_TIPS } from '~/generated/tips/tips'
import { getContext } from '~/lib/shortcuts/context'
import { formatShortcut } from '~/lib/shortcuts/display'
import { getBindingsForCommand } from '~/lib/shortcuts/keybindings'
import { getPlatform } from '~/lib/shortcuts/platform'
import * as styles from './TipOfTheDay.css'

/**
 * Return a uniformly shuffled copy of `tips`. Forward Fisher-Yates preserves
 * input order when `random` returns `0`, which makes deterministic tests clear.
 */
export function shuffleTips(tips: readonly SiteTip[], random: () => number = Math.random): SiteTip[] {
  const copy = [...tips]
  for (let i = 0; i < copy.length - 1; i++) {
    const r = Math.min(0.999999999999, Math.max(0, random()))
    const j = i + Math.floor(r * (copy.length - i))
    const tmp = copy[i]!
    copy[i] = copy[j]!
    copy[j] = tmp
  }
  return copy
}

export interface TipSegment {
  readonly code: boolean
  readonly value: string
}

export interface ResolveTipOptions {
  readonly platform?: Platform
  readonly isDesktop?: boolean
  readonly getCommandBinding?: (commandId: string) => string | undefined
}

const TIP_TOKEN_RE = /``([\s\S]+?)``|`([^`]+)`|\[\[(cmd|key):([^\]]+)\]\]/g

function resolveEnvironment(): { platform: Platform, isDesktop: boolean } {
  const ctxPlatform = getContext('platform')
  const platform: Platform = ctxPlatform === 'mac' || ctxPlatform === 'windows' || ctxPlatform === 'linux'
    ? ctxPlatform
    : getPlatform()
  const ctxDesktop = getContext('isDesktop')
  const isDesktop = typeof ctxDesktop === 'boolean'
    ? ctxDesktop
    : isTauriApp()
  return { platform, isDesktop }
}

/**
 * Split CommonMark inline code spans (single `` `code` `` or double `` ``code`` ``)
 * and dynamic shortcut placeholders (`[[cmd:<id>]]` and `[[key:<chord>]]`) into
 * plain-text and code segments.
 *
 * Returns `undefined` when any `[[cmd:<id>]]` token has no assigned keybinding
 * in the current environment so callers can skip that tip and show another one.
 */
export function resolveTipSegments(text: string, options?: ResolveTipOptions): TipSegment[] | undefined {
  const env = options?.platform !== undefined && options?.isDesktop !== undefined
    ? { platform: options.platform, isDesktop: options.isDesktop }
    : resolveEnvironment()
  const platform = options?.platform ?? env.platform
  const isDesktop = options?.isDesktop ?? env.isDesktop
  const fixedContext = { platform, isDesktop }
  const lookupBinding = options?.getCommandBinding
    ?? ((commandId: string) => getBindingsForCommand(commandId, fixedContext)[0])

  const segments: TipSegment[] = []
  let last = 0
  for (const match of text.matchAll(TIP_TOKEN_RE)) {
    const start = match.index ?? 0
    if (start > last) {
      segments.push({
        code: false,
        value: text.slice(last, start),
      })
    }

    if (match[1] !== undefined) {
      segments.push({
        code: true,
        value: match[1].replace(/^ (.*) $/, '$1'),
      })
    }
    else if (match[2] !== undefined) {
      segments.push({
        code: true,
        value: match[2],
      })
    }
    else if (match[3] === 'cmd') {
      const commandId = match[4] ?? ''
      const key = lookupBinding(commandId)
      if (!key)
        return undefined
      segments.push({
        code: true,
        value: formatShortcut(key, platform),
      })
    }
    else if (match[3] === 'key') {
      const chord = match[4] ?? ''
      if (!chord)
        return undefined
      segments.push({
        code: true,
        value: formatShortcut(chord, platform),
      })
    }

    last = start + match[0].length
  }
  if (last < text.length) {
    segments.push({
      code: false,
      value: text.slice(last),
    })
  }
  return segments
}

export interface TipOfTheDayProps {
  /** Override for deterministic tests; defaults to one random tip from `tips`. */
  tip?: SiteTip | undefined
  /** Candidate pool when `tip` is not provided; defaults to `SITE_TIPS`. */
  tips?: readonly SiteTip[] | undefined
  /** Random source in `[0, 1)` used once on mount to order `tips`. */
  random?: (() => number) | undefined
}

export const TipOfTheDay: Component<TipOfTheDayProps> = (props) => {
  // Shuffle the candidate pool once per mount so form edits do not reshuffle the
  // strip, while skipping any tip whose command shortcut is unbound and showing
  // the next eligible tip instead.
  const shuffledTips = createMemo(() => shuffleTips(props.tips ?? SITE_TIPS, props.random))
  const chosen = createMemo(() => {
    if (props.tip) {
      const segments = resolveTipSegments(props.tip.text)
      return segments
        ? { tip: props.tip, segments }
        : undefined
    }
    for (const tip of shuffledTips()) {
      const segments = resolveTipSegments(tip.text)
      if (segments) {
        return { tip, segments }
      }
    }
    return undefined
  })

  return (
    <Show when={chosen()}>
      {item => (
        <div class={styles.tipBar} data-testid="launcher-tip" role="note" aria-label="Tip of the day">
          <div class={styles.tipContent}>
            <Icon icon={Lightbulb} size="xs" class={styles.tipIcon} aria-hidden="true" />
            <p class={styles.tipBody}>
              <For each={item().segments}>
                {segment => (segment.code
                  ? <code class={styles.tipCode}>{segment.value}</code>
                  : segment.value)}
              </For>
              {' '}
              <a
                class={styles.tipLink}
                href={item().tip.url}
                target="_blank"
                rel="noopener noreferrer"
                data-testid="launcher-tip-link"
              >
                <span>{item().tip.section}</span>
                <Icon icon={ArrowUpRight} size="xs" class={styles.tipLinkIcon} aria-hidden="true" />
              </a>
            </p>
          </div>
        </div>
      )}
    </Show>
  )
}
