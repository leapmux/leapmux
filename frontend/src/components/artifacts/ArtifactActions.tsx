import type { JSX } from 'solid-js'
import type { ArtifactRevisionCandidate } from './artifactDiscovery'
import type { ArtifactRevisionPickerTarget, PendingArtifactCandidate } from './ArtifactRevisionPicker'
import type { ArtifactAddress, ArtifactRevisionView } from '~/generated/proto/leapmux/v1/artifact_pb'
import type { ArtifactViewMode } from '~/stores/tab.types'
import BookmarkPlus from 'lucide-solid/icons/bookmark-plus'
import CornerDownRight from 'lucide-solid/icons/corner-down-right'
import Download from 'lucide-solid/icons/download'
import ExternalLink from 'lucide-solid/icons/external-link'
import RotateCw from 'lucide-solid/icons/rotate-cw'
import { createSignal, Show } from 'solid-js'
import { Icon } from '~/components/common/Icon'
import { IconButton } from '~/components/common/IconButton'
import { base as iconButtonBase, sizeMd as iconButtonSizeMd, sizeSm as iconButtonSizeSm } from '~/components/common/IconButton.css'
import { artifactViewAddress } from './artifactData'
import { ArtifactRevisionPicker } from './ArtifactRevisionPicker'
import {
  artifactActionGhost,
  artifactActionOutline,
  artifactActionPrimary,
  artifactCardActions,
  artifactOccurrenceActions,
} from './artifacts.css'

export type ArtifactPromotion
  = | {
    workerId: string
    workspaceId: string
    candidate: ArtifactRevisionCandidate
  }
  | {
    workerId: string
    workspaceId: string
    pending: PendingArtifactCandidate
  }

export function ArtifactActions(props: {
  variant?: 'card' | 'occurrence'
  address?: ArtifactAddress | undefined
  title?: string | undefined
  open?: ((address: ArtifactAddress, mode?: ArtifactViewMode) => void) | undefined
  openAsChild?: ((address: ArtifactAddress, title?: string, mode?: ArtifactViewMode) => void) | undefined
  onTurnIntoArtifact?: (() => void) | undefined
  saving?: boolean | undefined
  html?: boolean
  onDownload?: (() => void) | undefined
  onRetry?: (() => void) | undefined
  promotion?: ArtifactPromotion | undefined
  leading?: JSX.Element
  nonInteractive?: boolean | undefined
}): JSX.Element {
  const [choosing, setChoosing] = createSignal(false)
  const [promoted, setPromoted] = createSignal<ArtifactRevisionView>()
  let promotionTrigger: HTMLButtonElement | undefined
  const close = () => {
    setChoosing(false)
    promotionTrigger?.focus()
  }
  const isOccurrence = () => props.variant === 'occurrence'
  const canPromote = () => props.promotion !== undefined
  const pickerTarget = (): ArtifactRevisionPickerTarget | undefined => {
    const promotion = props.promotion
    if (promotion === undefined)
      return undefined
    return 'candidate' in promotion
      ? { kind: 'candidate', candidate: promotion.candidate }
      : { kind: 'pending', candidate: promotion.pending }
  }

  return (
    <div class={isOccurrence()
      ? artifactOccurrenceActions
      : artifactCardActions}
    >
      {props.leading}
      <Show when={props.onRetry !== undefined}>
        <Show
          when={!props.nonInteractive}
          fallback={(
            <span class={artifactActionGhost} aria-hidden="true">
              <Icon icon={RotateCw} size="xs" />
              <span>Retry</span>
            </span>
          )}
        >
          <button type="button" class={artifactActionGhost} onClick={() => props.onRetry?.()}>
            <Icon icon={RotateCw} size="xs" />
            <span>Retry</span>
          </button>
        </Show>
      </Show>
      <Show when={props.onDownload !== undefined}>
        <Show
          when={!props.nonInteractive}
          fallback={(
            <span class={artifactActionGhost} aria-hidden="true">
              <Icon icon={Download} size="xs" />
              <span>Download</span>
            </span>
          )}
        >
          <button type="button" class={artifactActionGhost} onClick={() => props.onDownload?.()}>
            <Icon icon={Download} size="xs" />
            <span>Download</span>
          </button>
        </Show>
      </Show>
      <Show when={canPromote()}>
        <Show
          when={isOccurrence()}
          fallback={(
            <Show
              when={!props.nonInteractive}
              fallback={(
                <span class={`${iconButtonBase} ${iconButtonSizeMd}`} aria-hidden="true">
                  <Icon icon={BookmarkPlus} size="sm" />
                </span>
              )}
            >
              <IconButton
                ref={(element) => {
                  promotionTrigger = element
                }}
                icon={BookmarkPlus}
                size="md"
                title="Add as version…"
                onClick={() => setChoosing(true)}
              />
            </Show>
          )}
        >
          <Show
            when={!props.nonInteractive}
            fallback={(
              <span class={artifactActionGhost} aria-hidden="true">
                <Icon icon={BookmarkPlus} size="xs" />
                <span>Add as version…</span>
              </span>
            )}
          >
            <button
              ref={promotionTrigger}
              type="button"
              class={artifactActionGhost}
              disabled={props.saving}
              onClick={() => setChoosing(true)}
            >
              <Icon icon={BookmarkPlus} size="xs" />
              <span>Add as version…</span>
            </button>
          </Show>
        </Show>
      </Show>
      <Show when={props.address !== undefined && props.open !== undefined}>
        <Show
          when={props.html}
          fallback={(
            <Show
              when={!props.nonInteractive}
              fallback={(
                <span
                  class={isOccurrence()
                    ? artifactActionGhost
                    : artifactActionOutline}
                  aria-hidden="true"
                >
                  <Icon icon={ExternalLink} size="xs" />
                  <span>Open in tab</span>
                </span>
              )}
            >
              <button
                type="button"
                class={isOccurrence()
                  ? artifactActionGhost
                  : artifactActionOutline}
                onClick={() => props.address && props.open?.(props.address)}
              >
                <Icon icon={ExternalLink} size="xs" />
                <span>Open in tab</span>
              </button>
            </Show>
          )}
        >
          <Show
            when={!props.nonInteractive}
            fallback={(
              <>
                <span class={artifactActionGhost} aria-hidden="true">Source</span>
                <span class={artifactActionPrimary} aria-hidden="true">
                  <Icon icon={ExternalLink} size="xs" />
                  <span>Preview</span>
                </span>
              </>
            )}
          >
            <button
              type="button"
              class={artifactActionGhost}
              onClick={() => props.address && props.open?.(props.address, 'source')}
            >
              Source
            </button>
            <button
              type="button"
              class={artifactActionPrimary}
              aria-label="Open interactive preview"
              onClick={() => props.address && props.open?.(props.address, 'preview')}
            >
              <Icon icon={ExternalLink} size="xs" />
              <span>Preview</span>
            </button>
          </Show>
        </Show>
        <Show when={props.openAsChild !== undefined}>
          <Show
            when={!props.nonInteractive}
            fallback={(
              <span
                class={`${iconButtonBase} ${isOccurrence()
                  ? iconButtonSizeSm
                  : iconButtonSizeMd}`}
                aria-hidden="true"
              >
                <Icon icon={CornerDownRight} size="sm" />
              </span>
            )}
          >
            <IconButton
              icon={CornerDownRight}
              size={isOccurrence()
                ? 'sm'
                : 'md'}
              title="Open as child tab…"
              onClick={() => props.address && props.openAsChild?.(props.address, props.title, props.html ? 'preview' : undefined)}
            />
          </Show>
        </Show>
      </Show>
      <Show when={props.address === undefined && props.onTurnIntoArtifact !== undefined}>
        <Show
          when={!props.nonInteractive}
          fallback={(
            <span class={artifactActionGhost} aria-hidden="true">
              <Icon icon={ExternalLink} size="xs" />
              <span>Turn into artifact</span>
            </span>
          )}
        >
          <button
            type="button"
            class={artifactActionGhost}
            disabled={props.saving}
            onClick={() => props.onTurnIntoArtifact?.()}
          >
            <Icon icon={ExternalLink} size="xs" />
            <span>
              {props.saving
                ? 'Saving…'
                : 'Turn into artifact'}
            </span>
          </button>
        </Show>
      </Show>
      <Show when={!props.nonInteractive && choosing() && props.promotion
        ? {
            promotion: props.promotion,
            target: pickerTarget(),
          }
        : undefined}
      >
        {state => (
          <Show when={state().target}>
            {target => (
              <ArtifactRevisionPicker
                target={target()}
                workerId={state().promotion.workerId}
                workspaceId={state().promotion.workspaceId}
                close={close}
                saved={(revision) => {
                  setPromoted(revision)
                  close()
                }}
              />
            )}
          </Show>
        )}
      </Show>
      <Show when={props.open
        ? artifactViewAddress(promoted())
        : undefined}
      >
        {address => (
          <button type="button" class={artifactActionOutline} onClick={() => props.open?.(address())}>
            <Icon icon={ExternalLink} size="xs" />
            <span>{`Open saved revision ${promoted()?.revision?.ordinal}`}</span>
          </button>
        )}
      </Show>
    </div>
  )
}
