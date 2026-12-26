import type { CustomEditorComponent } from '../types'
import Pencil from 'lucide-solid/icons/pencil'
import X from 'lucide-solid/icons/x'
import { createSignal, For, Show } from 'solid-js'
import { actionsFooter } from '~/components/common/actionsFooter.css'
import { ConfirmButton } from '~/components/common/ConfirmButton'
import { IconButton } from '~/components/common/IconButton'
import {
  MAX_TRUSTED_LINK_DOMAINS,
  TRUSTED_LINK_DEFAULT_DOMAINS,
} from '~/generated/contracts/trusted-links'
import { createKeyedSeq } from '~/lib/keyedSeq'
import {
  areDomainListsEqual,
  normalizeTrustedDomainInput,
  validateTrustedDomainPattern,
} from '~/lib/trustedLinkDomains'
import { errorText } from '~/styles/shared.css'
import * as styles from './TrustedLinkDomainsControl.css'

/**
 * Custom Preferences editor for `trusted_link_domains`: displays exact hosts
 * and strict `*.domain` patterns, supports adding (including URL paste
 * normalization), inline editing, per-entry removal, Reset to Defaults, and
 * two-click Clear List.
 */
export const TrustedLinkDomainsControl: CustomEditorComponent = (props) => {
  const [newPattern, setNewPattern] = createSignal('')
  const [message, setMessage] = createSignal<string | null>(null)
  const [busy, setBusy] = createSignal(false)

  const [editingIndex, setEditingIndex] = createSignal<number | null>(null)
  const [editingValue, setEditingValue] = createSignal('')
  const [editingError, setEditingError] = createSignal<string | null>(null)

  const [pending, setPending] = createSignal<string[] | null>(null)
  const storedValue = (): string[] => {
    const raw = props.binding.value()
    return Array.isArray(raw)
      ? raw.filter((item): item is string => typeof item === 'string')
      : []
  }
  const currentValue = (): string[] => pending() ?? storedValue()

  const writeSeq = createKeyedSeq()

  const write = (next: string[]) => {
    const seq = writeSeq.next()
    const newest = () => writeSeq.isNewest(undefined, seq)
    setPending(next)
    setMessage(null)
    let result: void | Promise<unknown>
    try {
      result = props.binding.set(next)
    }
    catch (err) {
      if (newest()) {
        setPending(null)
        setMessage(err instanceof Error
          ? err.message
          : String(err))
      }
      return
    }
    if (!(result instanceof Promise)) {
      if (newest())
        setPending(null)
      return
    }
    setBusy(true)
    void result
      .catch((err: unknown) => {
        if (newest()) {
          setMessage(err instanceof Error
            ? err.message
            : String(err))
        }
      })
      .finally(() => {
        if (!newest())
          return
        setBusy(false)
        setPending(null)
      })
  }

  const cancelEdit = () => {
    setEditingIndex(null)
    setEditingError(null)
  }

  const add = () => {
    const normalized = normalizeTrustedDomainInput(newPattern())
    const err = validateTrustedDomainPattern(normalized)
    if (err !== null) {
      setMessage(err)
      return
    }
    const items = currentValue()
    if (items.includes(normalized)) {
      setMessage(`${normalized} is already in the list.`)
      return
    }
    if (items.length >= MAX_TRUSTED_LINK_DOMAINS) {
      setMessage(`Too many domains (max ${MAX_TRUSTED_LINK_DOMAINS}).`)
      return
    }
    write([...items, normalized])
    setNewPattern('')
  }

  const remove = (index: number) => {
    if (editingIndex() !== null)
      cancelEdit()
    write(currentValue().filter((_, i) => i !== index))
  }

  const startEdit = (index: number, current: string) => {
    setEditingIndex(index)
    setEditingValue(current)
    setEditingError(null)
  }

  const commitEdit = (index: number) => {
    if (editingIndex() !== index)
      return
    const normalized = normalizeTrustedDomainInput(editingValue())
    const err = validateTrustedDomainPattern(normalized)
    if (err !== null) {
      setEditingError(err)
      return
    }
    const items = currentValue()
    if (normalized !== items[index]) {
      if (items.some((item, i) => i !== index && item === normalized)) {
        setEditingError(`${normalized} is already in the list.`)
        return
      }
      const next = [...items]
      next[index] = normalized
      write(next)
    }
    setEditingIndex(null)
    setEditingError(null)
  }

  const resetToDefaults = () => {
    if (editingIndex() !== null)
      cancelEdit()
    write([...TRUSTED_LINK_DEFAULT_DOMAINS])
  }

  const clearAll = () => {
    if (editingIndex() !== null)
      cancelEdit()
    write([])
  }

  const matchesDefaults = () => areDomainListsEqual(currentValue(), TRUSTED_LINK_DEFAULT_DOMAINS)

  return (
    <div class="vstack gap-2" data-testid="trusted-link-domains-control">
      <Show
        when={currentValue().length > 0}
        fallback={<div class={styles.listEmpty}>No trusted domains configured. Every untrusted link will prompt.</div>}
      >
        <div class={styles.list} data-testid="trusted-link-domains-list">
          <For each={currentValue()}>
            {(item, i) => (
              <div class={styles.listItem} data-testid="trusted-link-domain-row">
                <Show
                  when={editingIndex() === i()}
                  fallback={(
                    <span
                      class={styles.itemPattern}
                      role="button"
                      tabIndex={0}
                      aria-label={`Edit ${item}`}
                      onDblClick={() => startEdit(i(), item)}
                      onKeyDown={(e) => {
                        if (e.key === 'Enter' || e.key === ' ') {
                          e.preventDefault()
                          startEdit(i(), item)
                        }
                      }}
                    >
                      {item}
                    </span>
                  )}
                >
                  <div class={styles.editWrapper}>
                    <input
                      class={styles.editInput}
                      type="text"
                      aria-label="Edit trusted link domain"
                      spellcheck={false}
                      value={editingValue()}
                      onInput={(e) => {
                        setEditingValue(e.currentTarget.value)
                        setEditingError(null)
                      }}
                      onKeyDown={(e) => {
                        if (e.key === 'Enter') {
                          e.preventDefault()
                          commitEdit(i())
                        }
                        else if (e.key === 'Escape') {
                          // Consume Escape so the enclosing Preferences dialog stays open.
                          e.preventDefault()
                          cancelEdit()
                        }
                      }}
                      onBlur={() => commitEdit(i())}
                      ref={(el) => {
                        requestAnimationFrame(() => {
                          el.focus()
                          el.select()
                        })
                      }}
                    />
                    <Show when={editingError()}>
                      <span class={errorText}>{editingError()}</span>
                    </Show>
                  </div>
                </Show>
                <div class={styles.itemActions}>
                  <Show when={editingIndex() !== i()}>
                    <IconButton
                      icon={Pencil}
                      class={styles.actionButton}
                      title="Edit"
                      onClick={() => startEdit(i(), item)}
                    />
                  </Show>
                  <IconButton
                    icon={X}
                    class={styles.removeButton}
                    title="Remove"
                    onClick={() => remove(i())}
                  />
                </div>
              </div>
            )}
          </For>
        </div>
      </Show>

      <div class={styles.addRow}>
        <input
          type="text"
          class={styles.addInput}
          aria-label="Add trusted link domain"
          placeholder="example.com or *.example.com"
          spellcheck={false}
          value={newPattern()}
          disabled={busy()}
          data-testid="trusted-link-domains-input"
          onInput={(e) => {
            setNewPattern(e.currentTarget.value)
            setMessage(null)
          }}
          onKeyDown={(e) => {
            if (e.key === 'Enter') {
              e.preventDefault()
              add()
            }
          }}
        />
        <button
          type="button"
          class="small outline"
          disabled={busy() || !newPattern().trim()}
          data-testid="trusted-link-domains-add"
          onClick={() => add()}
        >
          Add
        </button>
      </div>

      <div class={styles.examplesNote}>
        Examples:
        {' '}
        <code class={styles.exampleCode}>github.com</code>
        ,
        {' '}
        <code class={styles.exampleCode}>*.acme.example</code>
        {' '}
        (matches
        {' '}
        <code class={styles.exampleCode}>a.acme.example</code>
        {' '}
        and
        {' '}
        <code class={styles.exampleCode}>a.b.acme.example</code>
        )
      </div>

      <Show when={message()}>
        <div class={errorText} role="alert" data-testid="trusted-link-domains-error">{message()}</div>
      </Show>

      <div class={actionsFooter}>
        <button
          type="button"
          class="small outline"
          disabled={busy() || matchesDefaults()}
          data-testid="trusted-link-domains-reset-defaults"
          onClick={() => resetToDefaults()}
        >
          Reset to Defaults
        </button>
        <ConfirmButton
          class="small outline"
          data-variant="danger"
          disabled={busy() || currentValue().length === 0}
          data-testid="trusted-link-domains-clear"
          onClick={() => clearAll()}
        >
          Clear List
        </ConfirmButton>
      </div>
    </div>
  )
}
