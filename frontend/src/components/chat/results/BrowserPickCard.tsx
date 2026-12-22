import type { JSX } from 'solid-js'
import type { ParsedBrowserPick } from '../model/browserPickBlock'
import BookmarkPlus from 'lucide-solid/icons/bookmark-plus'
import Crosshair from 'lucide-solid/icons/crosshair'
import ExternalLink from 'lucide-solid/icons/external-link'
import TriangleExclamationPoint from 'lucide-solid/icons/triangle-exclamation-point'
import { createMemo, createSignal, For, Show } from 'solid-js'
import { Icon } from '~/components/common/Icon'
import { Tooltip } from '~/components/common/Tooltip'
import { pluralize } from '~/lib/plural'
import { useMarkdownLocalLinks } from '../markdownLocalLinks'
import { formatPickElementLabel, parsePickSourceLocation, sanitizePickUrlForDisplay } from '../model/browserPickBlock'
import * as styles from './BrowserPickCard.css'

export interface BrowserPickCardProps {
  pick: ParsedBrowserPick
  premeasureMode?: boolean | undefined
  onFocusBrowserTab?: ((tabId: string) => void) | undefined
  onSavePickCrop?: ((tabId: string, pickId: string) => Promise<void>) | undefined
}

export function BrowserPickCard(props: BrowserPickCardProps): JSX.Element {
  const localLinks = useMarkdownLocalLinks()
  const [savingCrop, setSavingCrop] = createSignal(false)

  const elementLabel = createMemo(() => formatPickElementLabel(props.pick.role, props.pick.name))

  const displayUrl = createMemo(() => sanitizePickUrlForDisplay(props.pick.url))
  const sourceLoc = createMemo(() => parsePickSourceLocation(props.pick.source))
  const hasDetails = createMemo(() =>
    Boolean(
      props.pick.locator
      || props.pick.elementPath
      || props.pick.box
      || props.pick.styles
      || props.pick.outerHtml
      || props.pick.errors.length > 0,
    ),
  )

  const handleFocus = () => {
    if (props.premeasureMode || !props.pick.tabId)
      return
    props.onFocusBrowserTab?.(props.pick.tabId)
  }

  const handleSaveCrop = () => {
    if (props.premeasureMode || savingCrop() || !props.pick.tabId || !props.pick.pickId || !props.onSavePickCrop)
      return
    setSavingCrop(true)
    void props.onSavePickCrop(props.pick.tabId, props.pick.pickId)
      .catch(() => {
        // Host handler surfaces error toasts; swallow rejection here to keep the button responsive.
      })
      .finally(() => setSavingCrop(false))
  }

  const handleOpenSource = (fileRef: string) => {
    if (props.premeasureMode || !localLinks?.workerId)
      return
    localLinks.onActivate(fileRef)
  }

  return (
    <div class={styles.pickCard} data-testid="browser-pick-card" data-pick-ref={props.pick.ref}>
      <div class={styles.pickCardHeader}>
        <span class={`badge compact ${styles.pickElementBadge}`} data-variant="secondary">
          <Icon icon={Crosshair} size="xs" />
          <span class={styles.pickElementLabel}>{elementLabel()}</span>
        </span>
        <span class={`badge compact ${styles.pickRefChip}`} data-variant="secondary">{`@${props.pick.ref}`}</span>
        <Show when={displayUrl()}>
          {u => (
            <span class={styles.pickUrlPill}>
              {`${u().host}${u().path}`}
            </span>
          )}
        </Show>
        <div class={styles.pickActions}>
          <Show when={props.onFocusBrowserTab && props.pick.tabId}>
            <Tooltip text="Focus Browser Tab">
              <button
                type="button"
                class={styles.pickActionButton}
                data-testid="browser-pick-focus-tab"
                disabled={props.premeasureMode === true}
                tabIndex={props.premeasureMode
                  ? -1
                  : undefined}
                onClick={handleFocus}
              >
                <Icon icon={ExternalLink} size="xs" />
                <span>Browser</span>
              </button>
            </Tooltip>
          </Show>
          <Show when={props.onSavePickCrop && props.pick.pickId && props.pick.tabId}>
            <Tooltip text="Save Element Crop as Artifact">
              <button
                type="button"
                class={styles.pickActionButton}
                data-testid="browser-pick-save-crop"
                disabled={props.premeasureMode === true || savingCrop()}
                tabIndex={props.premeasureMode
                  ? -1
                  : undefined}
                onClick={handleSaveCrop}
              >
                <Icon icon={BookmarkPlus} size="xs" />
                <span>
                  {savingCrop()
                    ? 'Saving…'
                    : 'Save Crop'}
                </span>
              </button>
            </Tooltip>
          </Show>
        </div>
      </div>

      <Show when={sourceLoc()}>
        {src => (
          <div class={styles.pickSourceRow} data-testid="browser-pick-source">
            <Show
              when={Boolean(localLinks?.workerId) && !props.premeasureMode}
              fallback={<span class={styles.pickSourceText}>{src().fileRef}</span>}
            >
              <button
                type="button"
                class={styles.pickSourceLink}
                data-testid="browser-pick-source-link"
                onClick={() => handleOpenSource(src().fileRef)}
              >
                {src().fileRef}
              </button>
            </Show>
            <Show when={src().suffix}>
              <span>{src().suffix}</span>
            </Show>
          </div>
        )}
      </Show>

      <Show when={props.pick.errors.length > 0}>
        <div class={`badge compact ${styles.pickErrorBadge}`} data-variant="danger" data-testid="browser-pick-error-count">
          <Icon icon={TriangleExclamationPoint} size="xs" />
          <span>{pluralize(props.pick.errors.length, 'recent console error')}</span>
        </div>
      </Show>

      <Show when={hasDetails()}>
        <details class={styles.pickDetails} data-testid="browser-pick-details">
          <summary class={styles.pickDetailsSummary}>Element details</summary>
          <div class={styles.pickDetailsBody}>
            <dl class={styles.pickMetaList}>
              <Show when={props.pick.locator}>
                <dt class={styles.pickMetaTerm}>Locator</dt>
                <dd class={styles.pickMetaDef}>{props.pick.locator}</dd>
              </Show>
              <Show when={props.pick.elementPath}>
                <dt class={styles.pickMetaTerm}>Path</dt>
                <dd class={styles.pickMetaDef}>{props.pick.elementPath}</dd>
              </Show>
              <Show when={props.pick.box}>
                <dt class={styles.pickMetaTerm}>Box</dt>
                <dd class={styles.pickMetaDef}>{props.pick.box}</dd>
              </Show>
              <Show when={props.pick.styles}>
                <dt class={styles.pickMetaTerm}>Styles</dt>
                <dd class={styles.pickMetaDef}>{props.pick.styles}</dd>
              </Show>
              <Show when={props.pick.errors.length > 0}>
                <dt class={styles.pickMetaTerm}>Errors</dt>
                <dd class={styles.pickMetaDef}>
                  <For each={props.pick.errors}>
                    {err => <div>{err}</div>}
                  </For>
                </dd>
              </Show>
            </dl>
            <Show when={props.pick.outerHtml}>
              <pre class={styles.pickHtmlPre} data-no-code-copy="">
                <code>{props.pick.outerHtml}</code>
              </pre>
            </Show>
          </div>
        </details>
      </Show>
    </div>
  )
}
