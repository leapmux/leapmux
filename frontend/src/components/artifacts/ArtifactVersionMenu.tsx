import type { ArtifactAddress, ArtifactRevisionView } from '~/generated/proto/leapmux/v1/artifact_pb'
import Check from 'lucide-solid/icons/check'
import ChevronDown from 'lucide-solid/icons/chevron-down'
import { createMemo, createSignal, For, Show } from 'solid-js'
import { ClippedText } from '~/components/common/ClippedText'
import {
  DropdownMenu,
  DropdownMenuDivider,
  DropdownMenuEmpty,
  DropdownMenuList,
  DropdownMenuSectionHeader,
} from '~/components/common/DropdownMenu'
import { checkIcon } from '~/components/common/DropdownMenu.css'
import { Icon } from '~/components/common/Icon'
import { Tooltip } from '~/components/common/Tooltip'
import { formatCompactAge, formatLocalDateTime } from '~/lib/dateFormat'
import { artifactViewAddress } from './artifactData'
import {
  artifactVersionGroup,
  artifactVersionList,
  artifactVersionMenu,
  artifactVersionOption,
  artifactVersionOptionHeader,
  artifactVersionOptionLabel,
  artifactVersionOptionMeta,
  artifactVersionOptionSummary,
  artifactVersionOptionTime,
  artifactVersionOptionTitle,
  artifactVersionTrigger,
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
  compact?: boolean
  currentTitle?: string | undefined
  earlier: bigint
  loading: boolean
  failed: boolean
  onOpen: (address: ArtifactAddress) => void
  onLoadMore: () => void
  onRetry: () => void
}

export function ArtifactVersionMenu(props: ArtifactVersionMenuProps) {
  let popoverEl: HTMLElement | undefined
  const [everOpened, setEverOpened] = createSignal(false)
  const newest = () => props.versions[0]
  const activeTitle = createMemo(() => {
    const explicit = props.currentTitle?.trim()
    if (explicit)
      return explicit
    return props.versions.find(item => item.revision?.ordinal === props.current)?.revision?.title?.trim() ?? ''
  })
  const open = (view: ArtifactRevisionView) => {
    const address = artifactViewAddress(view)
    if (popoverEl?.matches(':popover-open'))
      popoverEl.hidePopover()
    if (address)
      props.onOpen(address)
  }
  return (
    <div class={artifactVersionGroup}>
      <DropdownMenu
        as="div"
        structured
        aria-label="Artifact Versions"
        class={artifactVersionMenu}
        popoverRef={(el) => { popoverEl = el }}
        onBeforeToggle={(opening) => {
          if (opening)
            setEverOpened(true)
        }}
        onToggle={(opening) => {
          if (opening)
            setEverOpened(true)
        }}
        data-testid="artifact-version-menu"
        trigger={triggerProps => (
          <button
            type="button"
            class={artifactVersionTrigger}
            data-testid="artifact-version-trigger"
            aria-label={`Version ${props.current}`}
            {...triggerProps}
          >
            <span>{props.compact ? `v${props.current}` : `Version ${props.current}`}</span>
            <Icon icon={ChevronDown} size="xs" aria-hidden="true" />
          </button>
        )}
      >
        <DropdownMenuList role="menu" aria-label="Artifact Versions" aria-busy={props.loading} class={artifactVersionList}>
          <Show when={everOpened()}>
            <Show when={props.versions.length > 0}>
              <DropdownMenuSectionHeader>Versions</DropdownMenuSectionHeader>
            </Show>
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
                        role="menuitemradio"
                        aria-checked={isCurrent()}
                        data-selected={isCurrent()
                          ? 'true'
                          : undefined}
                        aria-current={isCurrent()
                          ? 'true'
                          : undefined}
                        class={artifactVersionOption}
                        disabled={isCurrent()}
                        onClick={() => open(view)}
                      >
                        <span class={artifactVersionOptionHeader}>
                          <span class={artifactVersionOptionLabel}>
                            {`Version ${revision().ordinal}`}
                          </span>
                          <span class={artifactVersionOptionMeta}>
                            <Show when={time()}>
                              {formatted => (
                                <Tooltip text={formatted().full}>
                                  <span class={artifactVersionOptionTime}>
                                    {formatted().age}
                                  </span>
                                </Tooltip>
                              )}
                            </Show>
                            <Show when={isCurrent()}>
                              <Icon icon={Check} size="xs" class={checkIcon} aria-hidden="true" />
                            </Show>
                          </span>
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
              <DropdownMenuDivider />
              <button
                type="button"
                role="menuitem"
                disabled={props.loading}
                onClick={() => props.onLoadMore()}
              >
                Earlier Versions
              </button>
            </Show>
            <Show when={props.failed}>
              <DropdownMenuEmpty role="status">The earlier versions are unavailable.</DropdownMenuEmpty>
              <button
                type="button"
                role="menuitem"
                onClick={() => props.onRetry()}
              >
                Retry
              </button>
            </Show>
          </Show>
        </DropdownMenuList>
      </DropdownMenu>
      <Show when={(newest()?.revision?.ordinal ?? 0n) > props.current
        ? newest()
        : undefined}
      >
        {view => (
          <button
            type="button"
            class={artifactVersionUpdateButton}
            aria-label={`View Version ${view().revision?.ordinal}`}
            onClick={() => open(view())}
          >
            {props.compact ? `v${view().revision?.ordinal}` : `View Version ${view().revision?.ordinal}`}
          </button>
        )}
      </Show>
    </div>
  )
}
