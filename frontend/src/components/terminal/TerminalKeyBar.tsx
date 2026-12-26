import type { Component } from 'solid-js'
import type { TerminalKeySpec } from '~/lib/terminalKeyBar'
import { KeyboardOff } from 'lucide-solid'
import { createEffect, createSignal, For, on, onCleanup, Show } from 'solid-js'
import { IconButton } from '~/components/common/IconButton'
import {
  addTerminalDeactivatedListener,
  blurTerminalInstance,
  focusedTerminalId,
  focusTerminalInstance,
  isTerminalApplicationCursorKeysMode,
  isTerminalInteractive,
  writeToTerminalInstance,
} from '~/components/terminal/TerminalView'
import { dismissSoftKeyboard } from '~/lib/softKeyboard'
import {
  TERMINAL_KEY_BAR_KEYS,
  TERMINAL_KEY_BAR_SELECTOR,
  terminalKeyBarStore,
} from '~/lib/terminalKeyBar'
import * as styles from './TerminalKeyBar.css'

export interface TerminalKeyBarProps {
  visible: boolean
}

function focusedElementInsideKeyBar(): HTMLElement | null {
  const active = document.activeElement
  if (active instanceof HTMLElement && active.closest(TERMINAL_KEY_BAR_SELECTOR) !== null)
    return active
  return null
}

/**
 * Mobile accessory key bar docked directly above the visible soft keyboard
 * whenever a terminal holds focus.
 *
 * Keeps focus on xterm's helper textarea across pointer taps by cancelling
 * `pointerdown` and `mousedown` at the bar root without blocking touch `pan-x`
 * scrolling in the key strip.
 */
export const TerminalKeyBar: Component<TerminalKeyBarProps> = (props) => {
  const [activeTerminalId, setActiveTerminalId] = createSignal<string | null>(null)

  createEffect(() => {
    if (!props.visible) {
      setActiveTerminalId(null)
      return
    }

    let live = true
    const reconcileFocus = () => {
      const id = focusedTerminalId()
      if (id !== undefined)
        setActiveTerminalId(id)
      else if (focusedElementInsideKeyBar() === null)
        setActiveTerminalId(null)
    }

    setActiveTerminalId(focusedTerminalId() ?? null)

    const onFocusIn = () => {
      reconcileFocus()
    }
    const onFocusOut = () => {
      queueMicrotask(() => {
        if (!live)
          return
        reconcileFocus()
      })
    }
    const stopDeactivated = addTerminalDeactivatedListener((terminalId) => {
      if (activeTerminalId() === terminalId) {
        const next = focusedTerminalId()
        setActiveTerminalId(next !== undefined && next !== terminalId
          ? next
          : null)
      }
    })

    document.addEventListener('focusin', onFocusIn)
    document.addEventListener('focusout', onFocusOut)
    onCleanup(() => {
      live = false
      stopDeactivated()
      document.removeEventListener('focusin', onFocusIn)
      document.removeEventListener('focusout', onFocusOut)
      terminalKeyBarStore.clear()
    })
  })

  createEffect(on(activeTerminalId, () => {
    terminalKeyBarStore.clear()
  }))

  const modifiers = () => terminalKeyBarStore.modifiersFor(activeTerminalId())

  // Suppress pointer/mouse focus transfer onto bar buttons and gaps so xterm's
  // helper textarea keeps focus without blur/refocus keyboard flicker. Touch
  // `pan-x` scrolling remains unaffected because `touchstart`/`touchmove` are
  // left untouched.
  const preventFocusShift = (e: Event) => {
    e.preventDefault()
  }

  const handleKeyClick = (spec: TerminalKeySpec) => {
    const targetId = activeTerminalId()
    if (targetId === null)
      return

    if (!isTerminalInteractive(targetId)) {
      setActiveTerminalId(null)
      return
    }

    if (spec.kind === 'modifier') {
      terminalKeyBarStore.toggle(targetId, spec.id)
    }
    else {
      const applicationCursorKeysMode = isTerminalApplicationCursorKeysMode(targetId)
      const encoded = terminalKeyBarStore.consumeKey(targetId, spec.id, { applicationCursorKeysMode })
      writeToTerminalInstance(targetId, encoded)
    }

    focusTerminalInstance(targetId)
  }

  const handleHideKeyboard = () => {
    const targetId = activeTerminalId()
    terminalKeyBarStore.clear()
    focusedElementInsideKeyBar()?.blur()
    dismissSoftKeyboard()
    if (targetId !== null)
      blurTerminalInstance(targetId)
    setActiveTerminalId(null)
  }

  return (
    <Show when={props.visible && activeTerminalId() !== null}>
      <div
        class={styles.bar}
        role="toolbar"
        aria-label="Terminal keys"
        data-testid="terminal-key-bar"
        data-terminal-key-bar=""
        onPointerDown={preventFocusShift}
        onMouseDown={preventFocusShift}
      >
        <div class={styles.keyStrip} data-testid="terminal-key-bar-scroll">
          <For each={TERMINAL_KEY_BAR_KEYS}>
            {spec => (
              <button
                type="button"
                class={styles.keyButton}
                classList={{
                  [styles.keyButtonMono]: spec.kind === 'key' && spec.mono === true,
                  [styles.keyButtonActive]: spec.kind === 'modifier' && modifiers()[spec.id],
                }}
                aria-label={spec.kind === 'key'
                  ? spec.ariaLabel
                  : undefined}
                aria-pressed={spec.kind === 'modifier'
                  ? modifiers()[spec.id]
                  : undefined}
                data-testid={`terminal-key-${spec.id}`}
                onClick={() => handleKeyClick(spec)}
              >
                {spec.label}
              </button>
            )}
          </For>
        </div>
        <div class={styles.trailing}>
          <IconButton
            icon={KeyboardOff}
            iconSize="md"
            size="lg"
            title="Hide Keyboard"
            aria-label="Hide Keyboard"
            data-testid="terminal-key-bar-hide"
            data-terminal-key-bar-hide=""
            onClick={handleHideKeyboard}
          />
        </div>
      </div>
    </Show>
  )
}
