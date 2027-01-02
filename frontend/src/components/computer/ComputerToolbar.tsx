import type { Component } from 'solid-js'
import type { BrowserAgentDirectory, BrowserBindSuggestion } from '~/components/browser/BrowserBindMenu'
import type { ComputerDisplay, ComputerState } from '~/generated/proto/leapmux/v1/computer_pb'
import Activity from 'lucide-solid/icons/activity'
import Camera from 'lucide-solid/icons/camera'
import ChevronDown from 'lucide-solid/icons/chevron-down'
import Circle from 'lucide-solid/icons/circle'
import Crosshair from 'lucide-solid/icons/crosshair'
import EllipsisVertical from 'lucide-solid/icons/ellipsis-vertical'
import Keyboard from 'lucide-solid/icons/keyboard'
import LayoutGrid from 'lucide-solid/icons/layout-grid'
import RefreshCw from 'lucide-solid/icons/refresh-cw'
import Square from 'lucide-solid/icons/square'
import Volume2 from 'lucide-solid/icons/volume-2'
import VolumeX from 'lucide-solid/icons/volume-x'
import { createMemo, For, Show } from 'solid-js'
import { BrowserBindMenu } from '~/components/browser/BrowserBindMenu'
import { ClippedText } from '~/components/common/ClippedText'
import { DropdownMenu, DropdownMenuCheckableItem } from '~/components/common/DropdownMenu'
import { Icon } from '~/components/common/Icon'
import { IconButton, IconButtonState } from '~/components/common/IconButton'
import { PillGroup } from '~/components/common/PillGroup'
import { isPillOptions } from '~/components/common/pillOptions'
import { Tooltip } from '~/components/common/Tooltip'
import { MediaCodec } from '~/generated/proto/leapmux/v1/media_pb'
import * as styles from './ComputerPane.css'

export type ComputerScaleMode = 'fit' | 'actual'

export interface ComputerTelemetry {
  codec: MediaCodec
  width: number
  height: number
  fps: number
}

export interface ComputerToolbarProps {
  state: ComputerState | undefined
  activeDisplayId: string
  /** Why the user cannot select the display; undefined when the user can. */
  displayDisabledReason: string | undefined
  scaleMode: ComputerScaleMode
  telemetry: ComputerTelemetry | undefined
  picking: boolean
  pickerEnabled: boolean
  recording: boolean
  recordEnabled: boolean
  recordBusy: boolean
  screenshotEnabled: boolean
  screenshotBusy: boolean
  audioMuted: boolean
  audioEnabled: boolean
  /** Why this browser cannot play the remote audio; undefined when it can. */
  audioUnavailableReason: string | undefined
  activityOpen: boolean
  captureShortcuts: boolean
  keycapHudEnabled: boolean
  boundAgentId: string
  directory: BrowserAgentDirectory
  suggestions: readonly BrowserBindSuggestion[]
  disabledReason: string | undefined
  onSelectDisplay: (displayId: string) => void
  onSelectScale: (scale: ComputerScaleMode) => void
  onBindAgent: (agentId: string) => void
  onTogglePicker: () => void
  onScreenshot: () => void
  onToggleRecording: () => void
  onToggleAudio: () => void
  onToggleActivity: () => void
  onToggleCaptureShortcuts: () => void
  /** The menu of more options closed, and the focus is back on its button. */
  onOverflowMenuClosed: () => void
  onToggleKeycapHud: () => void
  onRequestKeyframe: () => void
  onRefreshPreflight: () => void
}

function codecLabel(codec: MediaCodec): string {
  switch (codec) {
    case MediaCodec.H264:
    case MediaCodec.H264_CONSTRAINED_BASELINE:
      return 'H.264'
    case MediaCodec.HEVC_444:
      return 'HEVC 4:4:4'
    case MediaCodec.AV1:
      return 'AV1'
    case MediaCodec.JPEG:
      return 'JPEG'
    default:
      return 'Live'
  }
}

const MultiMonitorMinimap: Component<{
  displays: readonly ComputerDisplay[]
  activeDisplayId: string
  disabledReason: string | undefined
  onSelectDisplay: (displayId: string) => void
}> = (props) => {
  const layout = createMemo(() => {
    const list = props.displays
    if (list.length === 0)
      return { viewBox: '0 0 100 60', rects: [] as Array<{ display: ComputerDisplay, x: number, y: number, w: number, h: number, index: number }> }
    let minX = Number.POSITIVE_INFINITY
    let minY = Number.POSITIVE_INFINITY
    let maxX = Number.NEGATIVE_INFINITY
    let maxY = Number.NEGATIVE_INFINITY
    const raw = list.map((display, index) => {
      const w = display.logicalWidth > 0 ? display.logicalWidth : Math.max(1, display.physicalWidth)
      const h = display.logicalHeight > 0 ? display.logicalHeight : Math.max(1, display.physicalHeight)
      minX = Math.min(minX, display.originX)
      minY = Math.min(minY, display.originY)
      maxX = Math.max(maxX, display.originX + w)
      maxY = Math.max(maxY, display.originY + h)
      return { display, x: display.originX, y: display.originY, w, h, index }
    })
    const pad = 40
    const vbW = Math.max(1, (maxX - minX) + pad * 2)
    const vbH = Math.max(1, (maxY - minY) + pad * 2)
    return {
      viewBox: `${minX - pad} ${minY - pad} ${vbW} ${vbH}`,
      rects: raw,
    }
  })

  return (
    <DropdownMenu
      trigger={menuProps => (
        <Tooltip text={props.disabledReason ?? 'Multi-Monitor Minimap'} ariaLabel="Multi-Monitor Minimap">
          <button
            type="button"
            class="outline small"
            data-testid="computer-minimap-trigger"
            disabled={props.disabledReason !== undefined}
            {...menuProps}
          >
            <Icon icon={LayoutGrid} size="sm" />
            <Icon icon={ChevronDown} size="xs" />
          </button>
        </Tooltip>
      )}
    >
      <div class={styles.minimapWrap} data-testid="computer-minimap-popover">
        <p class={styles.minimapTitle}>Displays</p>
        <svg class={styles.minimapSvg} viewBox={layout().viewBox} role="img" aria-label="Display layout minimap">
          <For each={layout().rects}>
            {item => (
              <g
                onClick={() => props.onSelectDisplay(item.display.displayId)}
                style={{ cursor: 'pointer' }}
              >
                <rect
                  x={item.x}
                  y={item.y}
                  width={item.w}
                  height={item.h}
                  rx={24}
                  fill={item.display.displayId === props.activeDisplayId ? 'var(--primary)' : 'var(--card)'}
                  stroke="var(--border)"
                  stroke-width={20}
                />
                <text
                  x={item.x + item.w / 2}
                  y={item.y + item.h / 2}
                  text-anchor="middle"
                  dominant-baseline="central"
                  fill={item.display.displayId === props.activeDisplayId ? 'var(--primary-foreground)' : 'var(--foreground)'}
                  font-size={`${Math.max(120, Math.min(item.w, item.h) * 0.22)}px`}
                >
                  {String(item.index + 1)}
                </text>
              </g>
            )}
          </For>
        </svg>
        <For each={props.displays}>
          {display => (
            <DropdownMenuCheckableItem
              kind="radio"
              label={`${display.label} (${display.physicalWidth}×${display.physicalHeight})`}
              checked={display.displayId === props.activeDisplayId}
              disabled={props.disabledReason !== undefined}
              onSelect={() => props.onSelectDisplay(display.displayId)}
            />
          )}
        </For>
      </div>
    </DropdownMenu>
  )
}

export const ComputerToolbar: Component<ComputerToolbarProps> = (props) => {
  const displays = () => props.state?.displays ?? []
  const displayPillOptions = createMemo(() => {
    const list = displays().slice(0, 4).map(display => ({
      key: display.displayId,
      label: display.label,
      ...(props.displayDisabledReason === undefined ? {} : { disabledReason: props.displayDisabledReason }),
    }))
    return isPillOptions(list) ? list : undefined
  })

  const selectedDisplayKey = () => {
    const list = displays()
    if (list.some(d => d.displayId === props.activeDisplayId))
      return props.activeDisplayId
    return list[0]?.displayId ?? ''
  }

  const audioLabel = () => (props.audioMuted ? 'Unmute Remote Audio' : 'Mute Remote Audio')

  const telemetryText = createMemo(() => {
    const t = props.telemetry
    if (!t || !(t.width > 0 && t.height > 0))
      return undefined
    const fpsPart = t.fps > 0 ? ` · ${Math.round(t.fps)} fps` : ''
    return `${codecLabel(t.codec)} · ${t.width}×${t.height}${fpsPart}`
  })

  return (
    <div class={styles.toolbar} data-testid="computer-toolbar">
      <div class={styles.toolbarGroup}>
        <Show when={displays().length > 0}>
          <Show
            when={displays().length <= 4 ? displayPillOptions() : undefined}
            fallback={(
              <MultiMonitorMinimap
                displays={displays()}
                activeDisplayId={selectedDisplayKey()}
                disabledReason={props.displayDisabledReason}
                onSelectDisplay={id => props.onSelectDisplay(id)}
              />
            )}
          >
            {options => (
              <PillGroup
                label="Display"
                small
                options={options()}
                selectedKey={selectedDisplayKey()}
                onSelect={id => props.onSelectDisplay(id)}
              />
            )}
          </Show>
        </Show>
        <Show when={displays().length > 1 && displays().length <= 4}>
          <MultiMonitorMinimap
            displays={displays()}
            activeDisplayId={selectedDisplayKey()}
            disabledReason={props.displayDisabledReason}
            onSelectDisplay={id => props.onSelectDisplay(id)}
          />
        </Show>
        <PillGroup
          label="Scale"
          small
          options={[
            { key: 'fit' as ComputerScaleMode, label: 'Fit' },
            { key: 'actual' as ComputerScaleMode, label: '1:1' },
          ]}
          selectedKey={props.scaleMode}
          onSelect={mode => props.onSelectScale(mode)}
        />
      </div>

      <div class={styles.toolbarStatus}>
        <Show when={telemetryText()}>
          {text => (
            <span class={`badge compact ${styles.telemetryBadge}`} data-variant="secondary" data-testid="computer-telemetry">
              <ClippedText text={text()} />
            </span>
          )}
        </Show>
      </div>

      <div class={styles.toolbarGroup}>
        <BrowserBindMenu
          selectedAgentId={props.boundAgentId}
          directory={props.directory}
          suggestions={props.suggestions}
          disabledReason={props.disabledReason}
          onSelect={agentId => props.onBindAgent(agentId)}
          testId="computer-bind-menu"
        />

        <IconButton
          icon={Crosshair}
          size="md"
          title={props.picking ? 'Stop Point & Ask (Esc)' : 'Point & Ask'}
          data-testid="computer-pick-button"
          aria-pressed={props.picking}
          state={props.pickerEnabled
            ? IconButtonState.Enabled
            : IconButtonState.Disabled}
          onClick={() => props.onTogglePicker()}
        />

        <IconButton
          icon={Camera}
          size="md"
          title="Save Screenshot as Artifact"
          data-testid="computer-screenshot-button"
          state={props.screenshotBusy
            ? IconButtonState.Loading
            : props.screenshotEnabled
              ? IconButtonState.Enabled
              : IconButtonState.Disabled}
          onClick={() => props.onScreenshot()}
        />

        <IconButton
          icon={props.recording ? Square : Circle}
          size="md"
          {...(props.recording ? { class: styles.recordingActive } : {})}
          title={props.recording ? 'Stop Recording' : 'Start Recording'}
          data-testid="computer-record-button"
          aria-pressed={props.recording}
          state={props.recordBusy
            ? IconButtonState.Loading
            : props.recordEnabled
              ? IconButtonState.Enabled
              : IconButtonState.Disabled}
          onClick={() => props.onToggleRecording()}
        />

        <IconButton
          icon={props.audioMuted ? VolumeX : Volume2}
          size="md"
          title={props.audioUnavailableReason ?? audioLabel()}
          aria-label={audioLabel()}
          data-testid="computer-audio-button"
          aria-pressed={!props.audioMuted}
          state={props.audioEnabled
            ? IconButtonState.Enabled
            : IconButtonState.Disabled}
          onClick={() => props.onToggleAudio()}
        />

        <IconButton
          icon={Activity}
          size="md"
          title={props.activityOpen ? 'Close Activity & Recordings' : 'Activity & Recordings'}
          data-testid="computer-activity-button"
          aria-pressed={props.activityOpen}
          onClick={() => props.onToggleActivity()}
        />

        <DropdownMenu
          onToggle={(open) => {
            if (!open)
              props.onOverflowMenuClosed()
          }}
          trigger={menuProps => (
            <IconButton
              icon={EllipsisVertical}
              size="md"
              title="More Computer Options"
              data-testid="computer-overflow-button"
              {...menuProps}
            />
          )}
        >
          <DropdownMenuCheckableItem
            kind="checkbox"
            label="Send LeapMux Shortcuts to Desktop"
            checked={props.captureShortcuts}
            data-testid="computer-menu-capture-shortcuts"
            onSelect={() => props.onToggleCaptureShortcuts()}
          />
          <DropdownMenuCheckableItem
            kind="checkbox"
            label="Show Redacted Keycap HUD"
            checked={props.keycapHudEnabled}
            data-testid="computer-menu-keycap-hud"
            onSelect={() => props.onToggleKeycapHud()}
          />
          <button
            type="button"
            role="menuitem"
            data-testid="computer-menu-request-keyframe"
            onClick={() => props.onRequestKeyframe()}
          >
            <Icon icon={Keyboard} size="sm" />
            Request Video Keyframe
          </button>
          <button
            type="button"
            role="menuitem"
            data-testid="computer-menu-refresh-preflight"
            onClick={() => props.onRefreshPreflight()}
          >
            <Icon icon={RefreshCw} size="sm" />
            Refresh Preflight Checks
          </button>
        </DropdownMenu>
      </div>
    </div>
  )
}
