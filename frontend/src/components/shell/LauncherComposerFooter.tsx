import type { Accessor, Component } from 'solid-js'
import type { AgentProvider, AvailableAgentProvider, AvailableOptionGroup, PermissionPreset, PermissionPresetKind } from '~/generated/proto/leapmux/v1/agent_pb'
import Check from 'lucide-solid/icons/check'
import Ellipsis from 'lucide-solid/icons/ellipsis'
import Layers from 'lucide-solid/icons/layers'
import Paperclip from 'lucide-solid/icons/paperclip'
import SendHorizontal from 'lucide-solid/icons/send-horizontal'
import { createMemo, createSignal, For, onCleanup, onMount, Show } from 'solid-js'
import { OptionAxisChip } from '~/components/chat/composer/OptionAxisChip'
import { pluginFor } from '~/components/chat/providers/registry'
import {
  PERMISSION_PRESET_SPECS,
  permissionPresetAvailable,
  permissionPresetsFromProto,
} from '~/components/chat/providerSettings'
import {
  effectiveCurrent,
  groupHasOptions,
  OPTION_ID_EFFORT,
  OPTION_ID_MODEL,
  optionGroup,
} from '~/components/chat/settingsGroups'
import { DropdownMenu } from '~/components/common/DropdownMenu'
import { Icon } from '~/components/common/Icon'
import { Tooltip } from '~/components/common/Tooltip'
import { createRafResizeObserver } from '~/lib/resizeObserver'
import * as styles from './LauncherComposerFooter.css'
import { LauncherModelPicker } from './LauncherModelPicker'

export type FooterOverflowTier = 0 | 1 | 2 | 3

const TIER1_MAX = 520
const TIER2_MAX = 420
const TIER3_MAX = 350
const HYSTERESIS_PX = 4

export function resolveFooterOverflowTier(width: number, prev: FooterOverflowTier): FooterOverflowTier {
  if (width <= 0)
    return 0
  if (prev === 0) {
    if (width < TIER3_MAX)
      return 3
    if (width < TIER2_MAX)
      return 2
    if (width < TIER1_MAX)
      return 1
    return 0
  }
  if (prev === 1) {
    if (width < TIER3_MAX)
      return 3
    if (width < TIER2_MAX)
      return 2
    if (width >= TIER1_MAX + HYSTERESIS_PX)
      return 0
    return 1
  }
  if (prev === 2) {
    if (width < TIER3_MAX)
      return 3
    if (width >= TIER1_MAX + HYSTERESIS_PX)
      return 0
    if (width >= TIER2_MAX + HYSTERESIS_PX)
      return 1
    return 2
  }
  // prev === 3
  if (width >= TIER1_MAX + HYSTERESIS_PX)
    return 0
  if (width >= TIER2_MAX + HYSTERESIS_PX)
    return 1
  if (width >= TIER3_MAX + HYSTERESIS_PX)
    return 2
  return 3
}

export interface LauncherComposerFooterProps {
  provider: Accessor<AgentProvider | undefined>
  catalogs: Accessor<readonly AvailableAgentProvider[]>
  availableProviders: Accessor<readonly AgentProvider[] | undefined>
  loadingProviders?: boolean | undefined
  onRefreshProviders?: (() => void) | undefined
  forkFixedProvider?: boolean | undefined
  optionGroups: Accessor<AvailableOptionGroup[]>
  optionValues: Accessor<Record<string, string>>
  permissionPresets: Accessor<readonly PermissionPreset[]>
  onSelectProviderModel: (provider: AgentProvider, modelId: string | undefined) => void
  onOptionChange: (groupId: string, value: string) => void
  onApplyPermissionPreset: (preset: PermissionPreset) => void
  onAttachFiles?: ((files: File[]) => void) | undefined
  attachAccept?: string | undefined
  attachDisabled?: boolean | undefined
  showCreateMore?: boolean | undefined
  createMore?: boolean | undefined
  onToggleCreateMore?: (() => void) | undefined
  hasContent: boolean
  submitDisabled: boolean
  submitting: boolean
  sendHint?: string | undefined
  sendHintTooltip?: string | undefined
  onSubmit: () => void
  onPickerClose?: (() => void) | undefined
}

export const LauncherComposerFooter: Component<LauncherComposerFooterProps> = (props) => {
  let barRef: HTMLDivElement | undefined
  let fileInputRef: HTMLInputElement | undefined
  const [tier, setTier] = createSignal<FooterOverflowTier>(0)

  onMount(() => {
    if (!barRef)
      return
    const width = barRef.getBoundingClientRect().width
    if (width > 0)
      setTier(prev => resolveFooterOverflowTier(width, prev))
    const observer = createRafResizeObserver((entries) => {
      const nextWidth = entries[0]?.contentRect.width ?? 0
      if (nextWidth > 0)
        setTier(prev => resolveFooterOverflowTier(nextWidth, prev))
    })
    if (observer) {
      observer.observe(barRef)
      onCleanup(() => observer.disconnect())
    }
  })

  const pluginConfig = createMemo(() => pluginFor(props.provider())?.configuration)
  const effortGroupKey = createMemo(() => pluginConfig()?.effortGroupKey ?? OPTION_ID_EFFORT)
  const modeGroupKey = createMemo(() => pluginConfig()?.triggerModeGroupKey)

  const currentModelId = createMemo(() => {
    const modelGroup = optionGroup(props.optionGroups(), OPTION_ID_MODEL)
    return effectiveCurrent(props.optionValues(), modelGroup)
  })

  const hasEffort = createMemo(() => groupHasOptions(props.optionGroups(), effortGroupKey()))
  const hasMode = createMemo(() => {
    const key = modeGroupKey()
    return !!key && groupHasOptions(props.optionGroups(), key)
  })

  // Hide-when-default permissions: show the mode chip inline at Tier 0 if the
  // provider has Plan/Mode switching or its mode differs from the default.
  // At Tier 1 (< 520px), move Mode into [...] first so Effort + [...] stay
  // unclipped beside "Open without sending".
  const showModeChipInline = createMemo(() => {
    if (!hasMode() || tier() >= 1)
      return false
    const key = modeGroupKey()!
    if (pluginConfig()?.planMode)
      return true
    const group = optionGroup(props.optionGroups(), key)
    if (!group)
      return false
    const current = effectiveCurrent(props.optionValues(), group)
    return current !== '' && current !== group.defaultValue
  })

  const showEffortChipInline = createMemo(() => hasEffort() && tier() < 2)

  const usablePresets = createMemo(() => {
    const map = permissionPresetsFromProto(props.permissionPresets())
    const list: { kind: PermissionPresetKind, label: string, proto: PermissionPreset }[] = []
    for (const spec of PERMISSION_PRESET_SPECS) {
      const preset = map[spec.kind]
      const proto = props.permissionPresets().find(p => p.kind === spec.protoKind)
      if (!preset || !proto || !permissionPresetAvailable(preset, props.optionGroups()))
        continue
      list.push({ kind: spec.protoKind, label: spec.fullLabel, proto })
    }
    return list
  })

  const presetMatches = (preset: PermissionPreset): boolean => {
    const entries = Object.entries(preset.options)
    if (entries.length === 0)
      return false
    return entries.every(([id, val]) => {
      const g = optionGroup(props.optionGroups(), id)
      return effectiveCurrent(props.optionValues(), g) === val
    })
  }

  const collapsedAndExtraGroups = createMemo(() => {
    const visibleInline = new Set<string>([OPTION_ID_MODEL])
    if (showEffortChipInline())
      visibleInline.add(effortGroupKey())
    if (showModeChipInline() && modeGroupKey())
      visibleInline.add(modeGroupKey()!)
    return props.optionGroups()
      .filter(g => !visibleInline.has(g.id) && g.options.length > 0)
      .sort((a, b) => a.order - b.order)
  })

  const hasMoreMenu = createMemo(() =>
    usablePresets().length > 0 || collapsedAndExtraGroups().length > 0,
  )

  const primaryLabel = () => {
    if (props.submitting)
      return 'Opening…'
    if (props.hasContent)
      return 'Send'
    return tier() >= 3
      ? 'Open'
      : 'Open without sending'
  }

  return (
    <div
      ref={barRef}
      class={styles.bar}
      data-testid="launcher-composer-footer"
      data-overflow-tier={String(tier())}
    >
      <div class={styles.left}>
        <Show when={props.onAttachFiles}>
          <input
            ref={fileInputRef}
            type="file"
            multiple
            accept={props.attachAccept}
            class={styles.hiddenFileInput}
            data-testid="launcher-attach-input"
            onChange={(e) => {
              const files = Array.from(e.currentTarget.files ?? [])
              e.currentTarget.value = ''
              if (files.length > 0)
                props.onAttachFiles?.(files)
            }}
          />
          <Tooltip text="Attach files or images" ariaLabel>
            <button
              type="button"
              class={styles.iconBtn}
              data-testid="launcher-attach-button"
              disabled={props.attachDisabled}
              onClick={() => fileInputRef?.click()}
            >
              <Icon icon={Paperclip} size="xs" />
            </button>
          </Tooltip>
        </Show>

        <LauncherModelPicker
          provider={props.provider}
          modelId={currentModelId}
          catalogs={props.catalogs}
          availableProviders={props.availableProviders}
          loading={props.loadingProviders}
          onRefresh={props.onRefreshProviders}
          onSelect={props.onSelectProviderModel}
          disabled={props.forkFixedProvider}
          compact={tier() >= 3}
          onClose={props.onPickerClose}
        />

        <Show when={showEffortChipInline()}>
          <OptionAxisChip
            groupId={effortGroupKey()}
            optionGroups={props.optionGroups()}
            optionValues={props.optionValues()}
            onChange={(change) => {
              for (const [id, value] of Object.entries(change.sets))
                props.onOptionChange(id, value)
            }}
            {...(props.onPickerClose === undefined
              ? {}
              : { onClose: props.onPickerClose })}
            testIdPrefix="launcher-effort"
          />
        </Show>

        <Show when={showModeChipInline() && modeGroupKey()}>
          <OptionAxisChip
            groupId={modeGroupKey()!}
            optionGroups={props.optionGroups()}
            optionValues={props.optionValues()}
            onChange={(change) => {
              for (const [id, value] of Object.entries(change.sets))
                props.onOptionChange(id, value)
            }}
            {...(props.onPickerClose === undefined
              ? {}
              : { onClose: props.onPickerClose })}
            testIdPrefix="launcher-mode"
          />
        </Show>

        <Show when={hasMoreMenu()}>
          <DropdownMenu
            as="div"
            class={styles.moreMenu}
            data-testid="launcher-more-options-menu"
            onToggle={(open) => {
              if (!open)
                props.onPickerClose?.()
            }}
            trigger={triggerProps => (
              <Tooltip text="More agent options" ariaLabel>
                <button
                  type="button"
                  class={styles.iconBtn}
                  data-testid="launcher-more-options-trigger"
                  aria-expanded={triggerProps['aria-expanded']}
                  ref={triggerProps.ref}
                  onPointerDown={triggerProps.onPointerDown}
                  onClick={triggerProps.onClick}
                >
                  <Icon icon={Ellipsis} size="xs" />
                </button>
              </Tooltip>
            )}
          >
            <Show when={usablePresets().length > 0}>
              <div class={styles.moreSection}>
                <div class={styles.moreSectionTitle}>Permissions</div>
                <For each={usablePresets()}>
                  {(item) => {
                    const active = () => presetMatches(item.proto)
                    return (
                      <button
                        type="button"
                        class={styles.morePresetBtn}
                        data-testid={`launcher-preset-${item.kind}`}
                        data-active={active()
                          ? 'true'
                          : undefined}
                        onClick={() => props.onApplyPermissionPreset(item.proto)}
                      >
                        <span>{item.label}</span>
                        <Show when={active()}>
                          <Icon icon={Check} size="xs" class={styles.checkIcon} />
                        </Show>
                      </button>
                    )
                  }}
                </For>
              </div>
            </Show>
            <Show when={collapsedAndExtraGroups().length > 0}>
              <div class={styles.moreSection}>
                <div class={styles.moreSectionTitle}>Settings</div>
                <For each={collapsedAndExtraGroups()}>
                  {group => (
                    <div class={styles.moreOptionRow}>
                      <span>{group.label || group.id}</span>
                      <OptionAxisChip
                        groupId={group.id}
                        optionGroups={props.optionGroups()}
                        optionValues={props.optionValues()}
                        onChange={(change) => {
                          for (const [id, value] of Object.entries(change.sets))
                            props.onOptionChange(id, value)
                        }}
                        {...(props.onPickerClose === undefined
                          ? {}
                          : { onClose: props.onPickerClose })}
                        testIdPrefix={
                          group.id === effortGroupKey()
                            ? 'launcher-effort'
                            : group.id === modeGroupKey()
                              ? 'launcher-mode'
                              : `launcher-opt-${group.id}`
                        }
                      />
                    </div>
                  )}
                </For>
              </div>
            </Show>
          </DropdownMenu>
        </Show>
      </div>

      <div class={styles.right}>
        <Show when={props.showCreateMore}>
          <Tooltip text="Launch in background and keep this draft open">
            <button
              type="button"
              class={styles.createMoreBtn}
              data-testid="launcher-create-more"
              aria-pressed={props.createMore ? 'true' : 'false'}
              aria-label="Create more"
              onClick={() => props.onToggleCreateMore?.()}
            >
              <Icon icon={Layers} size="xs" />
              <Show when={tier() === 0}>
                <span>Create more</span>
              </Show>
            </button>
          </Tooltip>
        </Show>

        <Show
          when={props.sendHintTooltip}
          fallback={(
            <button
              type="button"
              class={styles.primaryBtn}
              data-testid="launch-agent"
              disabled={props.submitDisabled}
              onClick={() => props.onSubmit()}
            >
              <Show when={props.hasContent && !props.submitting}>
                <Icon icon={SendHorizontal} size="xs" />
              </Show>
              <span>{primaryLabel()}</span>
              <Show when={props.sendHint && tier() === 0 && !props.submitting}>
                <span class={styles.shortcutHint} data-testid="launcher-send-hint">{props.sendHint}</span>
              </Show>
            </button>
          )}
        >
          {tooltip => (
            <Tooltip text={tooltip()}>
              <button
                type="button"
                class={styles.primaryBtn}
                data-testid="launch-agent"
                disabled={props.submitDisabled}
                onClick={() => props.onSubmit()}
              >
                <Show when={props.hasContent && !props.submitting}>
                  <Icon icon={SendHorizontal} size="xs" />
                </Show>
                <span>{primaryLabel()}</span>
                <Show when={props.sendHint && tier() === 0 && !props.submitting}>
                  <span class={styles.shortcutHint} data-testid="launcher-send-hint">{props.sendHint}</span>
                </Show>
              </button>
            </Tooltip>
          )}
        </Show>
      </div>
    </div>
  )
}
