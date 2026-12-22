/**
 * Selective target parsing for `task generate-site-media -- <targets>`.
 *
 * Keeps a single authoritative mapping from every screenshot base name and clip name to its
 * capture group and setup requirements, so regenerating one screenshot or clip skips unrelated
 * captures (and skips the heavy main-workspace setup whenever every requested target is
 * self-contained).
 */

import type { ClipKey } from './siteClipSelection'
import { basename } from 'node:path'
import { CLIP_KEYS, selectedClipKeys } from './siteClipSelection'

/** Canonical clip base names (under site/static/videos/docs/) keyed by short ClipKey. */
export const CLIP_MEDIA_NAMES: Readonly<Record<ClipKey, string>> = {
  fleet: 'agent-fleet',
  parallel: 'parallel-worktrees',
  tiling: 'tiling-floating-layout',
  workers: 'remote-workers-ssh',
  queue: 'input-queue-steering',
  navigation: 'transcript-navigation',
  browser: 'browser-tab-workflow',
  usage: 'usage-dashboard',
}

/** Whether a clip depends on the seeded wsMain 3-tile workspace. */
const CLIP_NEEDS_MAIN_WORKSPACE: Readonly<Record<ClipKey, boolean>> = {
  fleet: false,
  parallel: true,
  tiling: false,
  workers: true,
  queue: true,
  navigation: false,
  browser: false,
  usage: true,
}

export type ScreenshotGroup
  = | 'coding-agent-chat'
    | 'interactive-artifacts'
    | 'clean-workspace'
    | 'floating'
    | 'quake'
    | 'markdown'
    | 'split-diff'
    | 'dialogs'
    | 'devtools'
    | 'preferences'
    | 'mobile'
    | 'login'
    | 'input-queue'
    | 'transcript-nav-views'
    | 'oauth-consent'
    | 'worker-key-mismatch'
    | 'launcher-view'
    | 'ssh-hosts'
    | 'browser-tab'
    | 'usage'

/** Every screenshot base name written by generate-site-media.ts, grouped by capture stage. */
export const SCREENSHOT_GROUPS: Readonly<Record<ScreenshotGroup, readonly string[]>> = {
  'coding-agent-chat': [
    'coding-agent-chat',
  ],
  'interactive-artifacts': [
    'interactive-artifacts',
    'interactive-artifacts-mobile',
  ],
  'clean-workspace': [
    'sidebar-workspaces',
    'sidebar-branch-tree',
    'terminal-pane',
    'tabs-tiling-layout',
    'file-browser-diff',
  ],
  'floating': [
    'hero-workspace',
    'floating-window',
  ],
  'quake': [
    'quake-terminal',
  ],
  'markdown': [
    'file-viewer-markdown',
  ],
  'split-diff': [
    'file-browser-split-diff',
  ],
  'devtools': ['preferences-devtools'],
  'dialogs': [
    'workspace-context-menu',
    'branch-context-menu',
    'file-context-menu',
    'worker-context-menu',
    'tile-grid-popover',
    'tab-bar-more-menu',
    'composer-plus-menu',
    'workspace-section-menu',
    'new-workspace-dialog',
    'launcher-model-picker',
    'new-agent-dialog',
    'launcher-git-options',
    'new-terminal-dialog',
    'launcher-browser',
    'checkout-pins',
    'agent-directories',
    'change-branch-dialog',
    'delete-branch-dialog',
    'close-last-tab-dialog',
    'register-worker-dialog',
  ],
  'preferences': [
    'preferences-dialog',
    'preferences-account',
    'preferences-apps',
    'preferences-agent-skills',
    'preferences-keyboard-shortcuts',
    'preferences-admin',
  ],
  'mobile': [
    'mobile-layout',
  ],
  'login': [
    'login-page',
  ],
  'input-queue': [
    'schedule-send-popover',
    'input-queue',
    'busy-tab-close-dialog',
    'agent-goals-subagents',
    'question-prompt-banner',
  ],
  'transcript-nav-views': [
    'transcript-scroll-rail-lens',
    'transcript-scroll-rail-scrub',
    'transcript-outline-panel',
    'transcript-outline-filtered',
    'transcript-header-mobile',
    'transcript-outline-mobile',
    'transcript-read-position',
  ],
  'oauth-consent': [
    'oauth-consent',
  ],
  'worker-key-mismatch': [
    'worker-key-mismatch',
  ],
  'launcher-view': [
    'launcher-view',
  ],
  'ssh-hosts': [
    'ssh-host-dialog',
    'ssh-host-key-verify',
    'ssh-host-key-changed',
    'workers-sidebar-ssh',
    'worker-selector-ssh',
    'ssh-setup-desktop',
  ],
  'browser-tab': [
    'browser-tab-agent-control',
    'browser-tab-user-control',
    'browser-pick-popover',
  ],
  'usage': [
    'usage-overview',
    'usage-limits',
    'usage-sessions',
    'usage-quick-popover',
  ],
}

const GROUP_NEEDS_MAIN_WORKSPACE: Readonly<Record<ScreenshotGroup, boolean>> = {
  'coding-agent-chat': true,
  'interactive-artifacts': false,
  'clean-workspace': true,
  'floating': true,
  'quake': true,
  'markdown': true,
  'split-diff': true,
  'dialogs': true,
  'devtools': false,
  'preferences': false,
  'mobile': false,
  'login': false,
  'input-queue': true,
  'transcript-nav-views': false,
  'oauth-consent': false,
  'worker-key-mismatch': true,
  'launcher-view': false,
  'ssh-hosts': false,
  'browser-tab': false,
  'usage': true,
}

const SCREENSHOT_TO_GROUP = new Map<string, ScreenshotGroup>()
for (const [group, names] of Object.entries(SCREENSHOT_GROUPS) as Array<[ScreenshotGroup, readonly string[]]>) {
  for (const name of names)
    SCREENSHOT_TO_GROUP.set(name, group)
}

const CLIP_NAME_TO_KEY = new Map<string, ClipKey>()
for (const key of CLIP_KEYS) {
  CLIP_NAME_TO_KEY.set(key, key)
  CLIP_NAME_TO_KEY.set(CLIP_MEDIA_NAMES[key], key)
}

export const ALL_SCREENSHOT_NAMES: readonly string[] = [
  ...SCREENSHOT_TO_GROUP.keys(),
]

const MEDIA_EXT_RE = /\.(?:png|mp4)$/
const MEDIA_2X_RE = /-2x$/
const MEDIA_THEME_RE = /-(?:light|dark)$/
const MEDIA_POSTER_RE = /-poster$/

/**
 * Normalize a CLI target argument into a canonical screenshot or clip identifier.
 * Accepts base names, short clip keys, filenames, or paths such as
 * `site/static/images/docs/hero-workspace-dark.png` or `transcript-navigation-light-2x.mp4`.
 */
export function normalizeMediaTarget(raw: string): string {
  const base = basename(raw.trim()).toLowerCase()
  return base
    .replace(MEDIA_EXT_RE, '')
    .replace(MEDIA_2X_RE, '')
    .replace(MEDIA_THEME_RE, '')
    .replace(MEDIA_POSTER_RE, '')
}

export interface MediaSelectionPlan {
  mode: 'run'
  isFiltered: boolean
  screenshots: ReadonlySet<string>
  groups: ReadonlySet<ScreenshotGroup>
  clips: readonly ClipKey[]
  needsMainWorkspace: boolean
  needsQueuePrep: boolean
  needsSshFixture: boolean
  needsVideoBrowser: boolean
}

export type MediaSelectionResult
  = | { mode: 'list' }
    | { mode: 'help' }
    | MediaSelectionPlan

export interface MediaSelectionEnv {
  DOCS_CLIPS_ONLY?: string
  DOCS_CLIPS_FILTER?: string
}

/** Format a human-readable list of all available screenshot and clip targets. */
export function formatMediaTargetList(): string {
  const lines = [
    'Clips (pass the clip name, short key, or any output filename):',
    ...CLIP_KEYS.map(key => `  ${CLIP_MEDIA_NAMES[key]}  (alias: ${key})`),
    '',
    'Screenshots (pass the base name or any output filename):',
    ...ALL_SCREENSHOT_NAMES.map(name => `  ${name}`),
  ]
  return lines.join('\n')
}

export function formatMediaUsage(): string {
  return [
    'Usage: task generate-site-media [-- <target> ...]',
    '',
    'Run without arguments to regenerate every screenshot, clip, and poster.',
    'Pass one or more screenshot base names, clip names, short clip keys, or output',
    'file paths (space- or comma-separated) to regenerate only those targets.',
    '',
    'Options:',
    '  --list, -l   List every available screenshot and clip target',
    '  --help, -h   Show this help message',
  ].join('\n')
}

function buildPlan(
  isFiltered: boolean,
  screenshots: ReadonlySet<string>,
  clips: readonly ClipKey[],
): MediaSelectionPlan {
  const groups = new Set<ScreenshotGroup>()
  for (const name of screenshots) {
    const group = SCREENSHOT_TO_GROUP.get(name)
    if (group)
      groups.add(group)
  }
  const needsMainWorkspace = !isFiltered
    || [...groups].some(group => GROUP_NEEDS_MAIN_WORKSPACE[group])
    || clips.some(key => CLIP_NEEDS_MAIN_WORKSPACE[key])
  const needsQueuePrep = clips.includes('queue') && !groups.has('input-queue')
  const needsSshFixture = groups.has('ssh-hosts') || clips.includes('workers')
  return {
    mode: 'run',
    isFiltered,
    screenshots,
    groups,
    clips,
    needsMainWorkspace,
    needsQueuePrep,
    needsSshFixture,
    needsVideoBrowser: clips.length > 0,
  }
}

/**
 * Parse CLI arguments and legacy DOCS_CLIPS_ONLY / DOCS_CLIPS_FILTER env vars into a
 * validated capture plan before starting any Hub, Worker, or browser.
 */
export function parseMediaSelection(
  argv: readonly string[],
  env: MediaSelectionEnv = {},
): MediaSelectionResult {
  const tokens: string[] = []
  for (const arg of argv) {
    const trimmed = arg.trim()
    if (!trimmed || trimmed === '--')
      continue
    if (trimmed === '--list' || trimmed === '-l')
      return { mode: 'list' }
    if (trimmed === '--help' || trimmed === '-h')
      return { mode: 'help' }
    if (trimmed.startsWith('-'))
      throw new Error(`Unknown flag "${trimmed}". Run with --help or --list to see valid options and targets.`)
    for (const part of trimmed.split(',')) {
      const piece = part.trim()
      if (piece)
        tokens.push(piece)
    }
  }

  if (tokens.length === 0) {
    if (env.DOCS_CLIPS_ONLY === '1') {
      const clips = selectedClipKeys(env.DOCS_CLIPS_FILTER)
      return buildPlan(true, new Set(), clips)
    }
    return buildPlan(false, new Set(ALL_SCREENSHOT_NAMES), [...CLIP_KEYS])
  }

  const screenshots = new Set<string>()
  const clipSet = new Set<ClipKey>()
  const unknown: string[] = []

  for (const raw of tokens) {
    const normalized = normalizeMediaTarget(raw)
    if (SCREENSHOT_TO_GROUP.has(normalized)) {
      screenshots.add(normalized)
      continue
    }
    const clipKey = CLIP_NAME_TO_KEY.get(normalized)
    if (clipKey) {
      clipSet.add(clipKey)
      continue
    }
    unknown.push(raw)
  }

  if (unknown.length > 0) {
    throw new Error(
      `Unknown site media target(s): ${unknown.join(', ')}. Run "task generate-site-media -- --list" to see all targets.`,
    )
  }

  const orderedClips = CLIP_KEYS.filter(key => clipSet.has(key))
  return buildPlan(true, screenshots, orderedClips)
}
