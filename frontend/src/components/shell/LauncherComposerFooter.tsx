import type { Accessor, Component } from 'solid-js'
import type { LauncherModelPickerProps } from './LauncherModelPicker'
import type { AgentProvider, AvailableOptionGroup, PermissionPreset, PermissionPresetKind } from '~/generated/proto/leapmux/v1/agent_pb'
import ChevronRight from 'lucide-solid/icons/chevron-right'
import Ellipsis from 'lucide-solid/icons/ellipsis'
import Layers from 'lucide-solid/icons/layers'
import Paperclip from 'lucide-solid/icons/paperclip'
import SendHorizontal from 'lucide-solid/icons/send-horizontal'
import { createMemo, createSignal, For, onCleanup, onMount, Show } from 'solid-js'
import * as composerStyles from '~/components/chat/composer/composer.css'
import { OptionAxisChip } from '~/components/chat/composer/OptionAxisChip'
import { OptionGroupPopover } from '~/components/chat/composer/OptionGroupPopover'
import { pluginFor } from '~/components/chat/providers/registry'
import {
  activePermissionPreset,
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
import {
  DropdownMenu,
  DropdownMenuCheckableItem,
  DropdownMenuDivider,
  DropdownMenuSectionHeader,
} from '~/components/common/DropdownMenu'
import { Icon } from '~/components/common/Icon'
import { Tooltip } from '~/components/common/Tooltip'
import { createRafResizeObserver } from '~/lib/resizeObserver'
import { menuItemDetail, menuSubTrigger, menuSubTriggerLabel } from '~/styles/shared.css'
import * as styles from './LauncherComposerFooter.css'
import { LauncherModelPicker } from './LauncherModelPicker'

export type FooterOverflowTier = 0 | 1 | 2 | 3

const TIER_CUTOFFS = [520, 420, 350] as const
const HYSTERESIS_PX = 4

export function resolveFooterOverflowTier(width: number, prev: FooterOverflowTier): FooterOverflowTier {
  if (width <= 0)
    return 0
  let tier: FooterOverflowTier = 0
  for (let i = 0; i < TIER_CUTOFFS.length; i++) {
    const cutoff = TIER_CUTOFFS[i]! + (prev > i
      ? HYSTERESIS_PX
      : 0)
    if (width < cutoff)
      tier = (i + 1) as FooterOverflowTier
  }
  return tier
}

export interface LauncherComposerModelPickerProps
  extends Omit<LauncherModelPickerProps, 'provider' | 'modelId' | 'compact' | 'onClose' | 'loading'> {
  loading?: Accessor<boolean> | undefined
}

export interface KeepDraftToggleProps {
  checked: boolean
  onChange: (checked: boolean) => void
  compact?: boolean | undefined
}

export const KeepDraftToggle: Component<KeepDraftToggleProps> = props => (
  <Tooltip text="Launch in background and keep this draft open">
    <label
      class={styles.keepDraftToggle}
      data-testid="launcher-keep-draft"
      data-checked={props.checked
        ? 'true'
        : 'false'}
    >
      <input
        type="checkbox"
        class={styles.keepDraftInput}
        checked={props.checked}
        aria-label="Keep draft"
        onChange={e => props.onChange(e.currentTarget.checked)}
      />
      <Show
        when={!props.compact}
        fallback={<Icon icon={Layers} size="xs" aria-hidden="true" />}
      >
        <span>Keep draft</span>
      </Show>
    </label>
  </Tooltip>
)

export interface LauncherComposerFooterProps {
  provider: Accessor<AgentProvider | undefined>
  modelPicker: LauncherComposerModelPickerProps
  optionGroups: Accessor<AvailableOptionGroup[]>
  optionValues: Accessor<Record<string, string>>
  permissionPresets: Accessor<readonly PermissionPreset[]>
  onOptionChange: (groupId: string, value: string) => void
  onApplyPermissionPreset: (preset: PermissionPreset) => void
  onAttachFiles?: ((files: File[]) => void) | undefined
  attachAccept?: string | undefined
  attachDisabled?: boolean | undefined
  showKeepDraft?: boolean | undefined
  keepDraft?: boolean | undefined
  onKeepDraftChange?: ((checked: boolean) => void) | undefined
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
  let moreMenuEl: HTMLElement | undefined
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
  // unclipped beside "Open Without Sending".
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

  const presetMap = createMemo(() => permissionPresetsFromProto(props.permissionPresets()))

  const usablePresets = createMemo(() => {
    const map = presetMap()
    const list: { kind: PermissionPresetKind, specKind: (typeof PERMISSION_PRESET_SPECS)[number]['kind'], label: string, proto: PermissionPreset }[] = []
    for (const spec of PERMISSION_PRESET_SPECS) {
      const preset = map[spec.kind]
      const proto = props.permissionPresets().find(p => p.kind === spec.protoKind)
      if (!preset || !proto || !permissionPresetAvailable(preset, props.optionGroups()))
        continue
      list.push({
        kind: spec.protoKind,
        specKind: spec.kind,
        label: spec.fullLabel,
        proto,
      })
    }
    return list
  })

  const currentActivePreset = createMemo(() =>
    activePermissionPreset(presetMap(), props.optionGroups(), props.optionValues()),
  )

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
      : 'Open Without Sending'
  }

  const handleOptionChipChange = (change: { sets: Record<string, string> }) => {
    for (const [id, value] of Object.entries(change.sets))
      props.onOptionChange(id, value)
  }

  const renderOptionChip = (groupId: string, testIdPrefix: string) => (
    <OptionAxisChip
      groupId={groupId}
      optionGroups={props.optionGroups()}
      optionValues={props.optionValues()}
      onChange={handleOptionChipChange}
      size="bar"
      {...(props.onPickerClose === undefined
        ? {}
        : { onClose: props.onPickerClose })}
      testIdPrefix={testIdPrefix}
    />
  )

  const handleMoreOptionChange = (change: { sets: Record<string, string> }) => {
    handleOptionChipChange(change)
    if (moreMenuEl?.isConnected && moreMenuEl.matches(':popover-open'))
      moreMenuEl.hidePopover()
  }

  const renderMoreOptionSubmenu = (groupId: string, testIdPrefix: () => string) => (
    <OptionGroupPopover
      groupId={groupId}
      optionGroups={props.optionGroups()}
      optionValues={props.optionValues()}
      onChange={handleMoreOptionChange}
      popoverClass={composerStyles.subPopover}
      popoverTestId={`${testIdPrefix()}-popover`}
      itemTestIdPrefix={testIdPrefix()}
      trigger={(triggerProps, view) => (
        <button
          type="button"
          role="menuitem"
          class={menuSubTrigger}
          data-testid={`${testIdPrefix()}-trigger`}
          {...triggerProps}
        >
          <span class={menuSubTriggerLabel}>{view.label}</span>
          <span class={styles.moreSubmenuRight}>
            <Show when={view.currentLabel}>
              {val => <span class={`${menuItemDetail} ${styles.moreSubmenuValue}`}>{val()}</span>}
            </Show>
            <Icon icon={ChevronRight} size="xs" />
          </span>
        </button>
      )}
    />
  )

  const renderLaunchButton = () => (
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
  )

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
          catalogs={props.modelPicker.catalogs}
          availableProviders={props.modelPicker.availableProviders}
          loading={props.modelPicker.loading?.()}
          onRefresh={props.modelPicker.onRefresh}
          refreshingProvider={props.modelPicker.refreshingProvider}
          onRefreshProviderCatalog={props.modelPicker.onRefreshProviderCatalog}
          onSelect={props.modelPicker.onSelect}
          disabled={props.modelPicker.disabled}
          workerId={props.modelPicker.workerId}
          compact={tier() >= 3}
          onClose={props.onPickerClose}
        />

        <Show when={showEffortChipInline()}>
          {renderOptionChip(effortGroupKey(), 'launcher-effort')}
        </Show>

        <Show when={showModeChipInline() && modeGroupKey()}>
          {renderOptionChip(modeGroupKey()!, 'launcher-mode')}
        </Show>

        <Show when={hasMoreMenu()}>
          <DropdownMenu
            aria-label="More agent options"
            class={styles.moreMenu}
            data-testid="launcher-more-options-menu"
            popoverRef={(el) => { moreMenuEl = el }}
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
              <DropdownMenuSectionHeader>Permissions</DropdownMenuSectionHeader>
              <For each={usablePresets()}>
                {(item) => {
                  const active = () => currentActivePreset() === item.specKind
                  return (
                    <DropdownMenuCheckableItem
                      kind="radio"
                      label={item.label}
                      checked={active()}
                      data-testid={`launcher-preset-${item.kind}`}
                      onSelect={() => props.onApplyPermissionPreset(item.proto)}
                    />
                  )
                }}
              </For>
            </Show>
            <Show when={usablePresets().length > 0 && collapsedAndExtraGroups().length > 0}>
              <DropdownMenuDivider />
            </Show>
            <Show when={collapsedAndExtraGroups().length > 0}>
              <DropdownMenuSectionHeader>Settings</DropdownMenuSectionHeader>
              <For each={collapsedAndExtraGroups()}>
                {group => renderMoreOptionSubmenu(
                  group.id,
                  () => (group.id === effortGroupKey()
                    ? 'launcher-effort'
                    : group.id === modeGroupKey()
                      ? 'launcher-mode'
                      : `launcher-opt-${group.id}`),
                )}
              </For>
            </Show>
          </DropdownMenu>
        </Show>
      </div>

      <div class={styles.right}>
        <Show when={props.showKeepDraft}>
          <KeepDraftToggle
            checked={Boolean(props.keepDraft)}
            onChange={checked => props.onKeepDraftChange?.(checked)}
            compact={tier() > 0}
          />
        </Show>

        <Show
          when={props.sendHintTooltip}
          fallback={renderLaunchButton()}
        >
          {tooltip => (
            <Tooltip text={tooltip()}>
              {renderLaunchButton()}
            </Tooltip>
          )}
        </Show>
      </div>
    </div>
  )
}
