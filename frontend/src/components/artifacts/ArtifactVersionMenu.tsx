import type { ArtifactAddress, ArtifactRevisionView } from '~/generated/proto/leapmux/v1/artifact_pb'
import Check from 'lucide-solid/icons/check'
import { For, Show } from 'solid-js'
import { ClippedText } from '~/components/common/ClippedText'
import { Icon } from '~/components/common/Icon'
import { Tooltip } from '~/components/common/Tooltip'
import { formatCompactAge, formatLocalDateTime } from '~/lib/dateFormat'
import { artifactViewAddress } from './artifactData'
import {
  artifactVersionDetails,
  artifactVersionGroup,
  artifactVersionMenu,
  artifactVersionOption,
  artifactVersionOptionHeader,
  artifactVersionOptionLabel,
  artifactVersionOptionSummary,
  artifactVersionOptionTime,
  artifactVersionOptionTitle,
  artifactVersionSummary,
  artifactVersionUpdateButton,
} from './artifacts.css'

function formatRevisionTime(createdAt: string): { age: string, full: string } | undefined {
  if (!createdAt)
    return undefined
  const date = new Date(createdAt)
  if (Number.isNaN(date.getTime()))
    return undefined
  return {
    age: `${formatCompactAge(date)} ago`,
    full: formatLocalDateTime(date),
  }
}

export interface ArtifactVersionMenuProps {
  versions: readonly ArtifactRevisionView[]
  current: bigint
  currentTitle?: string | undefined
  earlier: bigint
  loading: boolean
  failed: boolean
  onOpen: (address: ArtifactAddress) => void
  onLoadMore: () => void
  onRetry: () => void
}

export function ArtifactVersionMenu(props: ArtifactVersionMenuProps) {
  let detailsRef: HTMLDetailsElement | undefined
  const newest = () => props.versions[0]
  const activeTitle = () => {
    const explicit = props.currentTitle?.trim()
    if (explicit)
      return explicit
    return props.versions.find(item => item.revision?.ordinal === props.current)?.revision?.title?.trim() ?? ''
  }
  const open = (view: ArtifactRevisionView) => {
    const address = artifactViewAddress(view)
    if (detailsRef)
      detailsRef.open = false
    if (address)
      props.onOpen(address)
  }
  return (
    <div class={artifactVersionGroup}>
      <details ref={detailsRef} class={artifactVersionDetails}>
        <summary class={artifactVersionSummary}>{`Version ${props.current}`}</summary>
        <div class={artifactVersionMenu} aria-busy={props.loading}>
          <For each={props.versions}>
            {view => (
              <Show when={view.revision}>
                {(revision) => {
                  const isCurrent = () => revision().ordinal === props.current
                  const time = () => formatRevisionTime(revision().createdAt ?? '')
                  const renamedTitle = () => {
                    const title = (revision().title ?? '').trim()
                    const headerTitle = activeTitle()
                    return title && headerTitle && title !== headerTitle
                      ? title
                      : undefined
                  }
                  const summary = () => (revision().summary ?? '').trim() || undefined
                  return (
                    <button
                      type="button"
                      class={artifactVersionOption}
                      disabled={isCurrent()}
                      aria-current={isCurrent()
                        ? 'true'
                        : undefined}
                      onClick={() => open(view)}
                    >
                      <span class={artifactVersionOptionHeader}>
                        <span class={artifactVersionOptionLabel}>
                          {`Version ${revision().ordinal}`}
                          <Show when={isCurrent()}>
                            <Icon icon={Check} size="xs" aria-hidden="true" />
                          </Show>
                        </span>
                        <Show when={time()}>
                          {formatted => (
                            <Tooltip text={formatted().full}>
                              <span class={artifactVersionOptionTime}>
                                {formatted().age}
                              </span>
                            </Tooltip>
                          )}
                        </Show>
                      </span>
                      <Show when={renamedTitle()}>
                        {title => <ClippedText class={artifactVersionOptionTitle} text={title()} />}
                      </Show>
                      <Show when={summary()}>
                        {text => <span class={artifactVersionOptionSummary}>{text()}</span>}
                      </Show>
                    </button>
                  )
                }}
              </Show>
            )}
          </For>
          <Show when={props.earlier > 0n}>
            <button type="button" class={artifactVersionOption} disabled={props.loading} onClick={() => props.onLoadMore()}>Earlier versions</button>
          </Show>
          <Show when={props.failed}>
            <span role="status">Revision history is unavailable.</span>
            <button type="button" class={artifactVersionOption} onClick={() => props.onRetry()}>Retry</button>
          </Show>
        </div>
      </details>
      <Show when={(newest()?.revision?.ordinal ?? 0n) > props.current
        ? newest()
        : undefined}
      >
        {view => (
          <button type="button" class={artifactVersionUpdateButton} onClick={() => open(view())}>{`View revision ${view().revision?.ordinal}`}</button>
        )}
      </Show>
    </div>
  )
}
