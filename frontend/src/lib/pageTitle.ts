/**
 * Single source of truth for the application window title across every surface:
 * HTML `document.title`, `CustomTitlebar`, and the Tauri desktop window frame.
 *
 * The title shape is:
 * - Workspace with active tab: `${tabTitle} · ${workspaceName} – LeapMux ${Web|Desktop}`
 * - Workspace without active tab: `${workspaceName} – LeapMux ${Web|Desktop}`
 * - Other pages: `${part} – LeapMux ${Web|Desktop}` (or bare `LeapMux ${Web|Desktop}` when empty)
 *
 * Routes and the active-workspace effect should call these helpers rather than
 * mutating `document.title` directly so all three surfaces stay in sync.
 */

import { createSignal } from 'solid-js'
import { getCapabilities, isTauriApp, windowSetTitle } from '~/api/platformBridge'

const [currentTitle, setCurrentTitle] = createSignal<string | null>(null)

function normalizeTitleSegment(value: string | undefined | null): string {
  return value
    ? value.replace(/[\r\n]+/g, ' ').trim()
    : ''
}

/** Product suffix for the current runtime: "LeapMux Desktop" or "LeapMux Web". */
export function appTitleSuffix(): string {
  return isTauriApp() && getCapabilities().mode !== 'tauri-mobile-distributed'
    ? 'LeapMux Desktop'
    : 'LeapMux Web'
}

/** Format an optional title prefix with the runtime suffix. */
export function formatPageTitle(part?: string | null): string {
  const suffix = appTitleSuffix()
  const normalized = normalizeTitleSegment(part)
  return normalized
    ? `${normalized} – ${suffix}`
    : suffix
}

/** Reactive application title shared by document.title, CustomTitlebar, and the desktop window frame. */
export function pageTitle(): string {
  return currentTitle() ?? appTitleSuffix()
}

/**
 * Set the application title to "${part} – LeapMux [Web|Desktop]", falling back
 * to bare "LeapMux [Web|Desktop]" when part is empty.
 */
export function setPageTitle(part: string): void {
  const next = formatPageTitle(part)
  setCurrentTitle(next)
  if (typeof document !== 'undefined')
    document.title = next
  void windowSetTitle(next)
}

/**
 * Title for a workspace route: "${tabTitle} · ${workspaceName} – LeapMux [Web|Desktop]"
 * when a tab is active, or "${workspaceName} – LeapMux [Web|Desktop]" otherwise.
 * Falls back to "Untitled" when the workspace has no title set.
 */
export function setWorkspaceTitle(
  workspaceTitle: string | undefined | null,
  tabTitle?: string | null,
): void {
  const workspaceName = normalizeTitleSegment(workspaceTitle) || 'Untitled'
  const activeTabTitle = normalizeTitleSegment(tabTitle)
  setPageTitle(activeTabTitle
    ? `${activeTabTitle} · ${workspaceName}`
    : workspaceName)
}

/** How long a title may take before the window says that it loads. Most titles need a few milliseconds. */
const PENDING_TITLE_DELAY_MS = 300

/**
 * The title of the window while the browser still opens the title of the workspace. A short wait
 * shows only the tab and the product, so a reload does not flash a word that nobody can read. It
 * returns a function that ends the wait.
 */
export function setPendingWorkspaceTitle(pendingLabel: string, tabTitle?: string | null): () => void {
  setPageTitle(normalizeTitleSegment(tabTitle))
  const timer = setTimeout(() => setWorkspaceTitle(pendingLabel, tabTitle), PENDING_TITLE_DELAY_MS)
  return () => clearTimeout(timer)
}

/** Title shown when the user is on the home route without an active workspace. */
export function setDashboardTitle(): void {
  setPageTitle('Dashboard')
}

/** Reset the reactive title signal so tests do not leak titles across cases. */
export function resetPageTitleForTests(): void {
  setCurrentTitle(null)
}
