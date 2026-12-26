import type { Component } from 'solid-js'
import type { UntrustedLinkDialogDecision, UntrustedLinkTrustAction } from '~/hooks/createLinkConfirm'
import type { UntrustedLinkConfirmRequest } from '~/lib/untrustedLinks'
import { createMemo, createSignal, Show } from 'solid-js'
import { ConfirmDialog } from '~/components/common/ConfirmDialog'
import { labelRow } from '~/components/common/Dialog.css'
import { suggestTrustedLinkCandidates } from '~/lib/trustedLinkDomains'
import * as styles from './UntrustedLinkDialog.css'

type RememberScope = 'exact' | 'wildcard' | 'all'

interface UntrustedLinkDialogProps {
  request: UntrustedLinkConfirmRequest
  /** Resolves the user's open/cancel choice and any optional persistence rule. */
  onResolve: (decision: UntrustedLinkDialogDecision) => void
}

/**
 * The one sentence that states what is wrong, strongest case first.
 *
 * A terminal prints whatever a program tells it to, including an OSC 8
 * hyperlink whose text names one site and whose address points at another. The
 * user reads the text, so the text is what the sentence answers.
 */
function leadSentence(request: UntrustedLinkConfirmRequest): string {
  // "looks like an address" rather than "is one": the same test accepts a
  // filename, and this sentence has to stay true of `README.md`.
  if (request.misleadingLabel)
    return 'The link text looks like an address. It is not the address that this link opens.'
  if (request.labelMismatch)
    return 'The link text does not name the address that it opens.'
  return 'This address is not encrypted.'
}

/**
 * Asks the user before an untrusted link opens: a hyperlink a program printed
 * into a terminal, or an anchor an agent wrote into markdown.
 *
 * ONE dialog for both, because both carry the same risk. It appears only for a
 * link that gives a reason to ask: the shown text disagrees with the address,
 * or the address is `http:` to a host that is not loopback. A link whose text
 * spells its own `https:` address opens with no prompt, because a prompt on
 * every link teaches the reader to confirm without reading.
 */
export const UntrustedLinkDialog: Component<UntrustedLinkDialogProps> = (props) => {
  const candidates = createMemo(() => (props.request.insecure
    ? null
    : suggestTrustedLinkCandidates(props.request.uri)))
  const [remember, setRemember] = createSignal(false)
  const [selectedScope, setSelectedScope] = createSignal<RememberScope>('exact')

  const activeScope = createMemo<RememberScope>(() => {
    const c = candidates()
    const chosen = selectedScope()
    if (c === null)
      return 'all'
    if (chosen === 'wildcard' && c.wildcardLabel === null)
      return 'exact'
    return chosen
  })

  const buildTrustAction = (): UntrustedLinkTrustAction | undefined => {
    if (!remember())
      return undefined
    const scope = activeScope()
    if (scope === 'all')
      return { kind: 'disable-all' }
    const c = candidates()
    if (c === null)
      return { kind: 'disable-all' }
    if (scope === 'wildcard' && c.wildcardPatterns.length > 0)
      return { kind: 'domains', patterns: c.wildcardPatterns }
    return { kind: 'domains', patterns: [c.exactHost] }
  }

  return (
    <ConfirmDialog
      title="Open this link?"
      confirmLabel="Open Link"
      // Two-click arming for the two reasons that carry real risk: a label that
      // states an address it does not open, and an address that puts what the
      // reader sends on a network in the clear. A prose label such as `Click
      // here` states no destination to misstate, so it prompts without arming --
      // it is also the most common shape a program prints, and arming it would
      // only teach the reader to double-click.
      danger={props.request.misleadingLabel !== null || props.request.insecure}
      data-testid="untrusted-link-dialog"
      confirmTestId="untrusted-link-open"
      cancelTestId="untrusted-link-cancel"
      onConfirm={() => {
        const trust = buildTrustAction()
        props.onResolve(trust === undefined
          ? { approved: true }
          : { approved: true, trust })
      }}
      onCancel={() => props.onResolve({ approved: false })}
    >
      <div class="vstack gap-3">
        <p>{leadSentence(props.request)}</p>
        <Show when={props.request.label !== ''}>
          <div>
            <div class={labelRow}>Shown</div>
            <div class={styles.linkValue} data-testid="untrusted-link-shown">{props.request.label}</div>
          </div>
        </Show>
        <div>
          <div class={labelRow}>Opens</div>
          <div class={styles.linkValue} data-testid="untrusted-link-target">{props.request.uri}</div>
        </div>
        <Show when={props.request.insecure}>
          <p class={styles.note}>
            The address uses http, not https. Anything that you send to it travels unencrypted.
          </p>
        </Show>
        <div class={styles.rememberBox}>
          <label class={styles.checkboxRow}>
            <input
              type="checkbox"
              checked={remember()}
              data-testid="untrusted-link-remember"
              onChange={e => setRemember(e.currentTarget.checked)}
            />
            <span>Don't ask again</span>
          </label>
          <Show when={remember()}>
            <div
              class={styles.scopeList}
              role="radiogroup"
              aria-label="Remember scope"
              data-testid="untrusted-link-remember-scope"
            >
              <Show when={candidates()}>
                {c => (
                  <>
                    <label class={styles.radioRow}>
                      <input
                        type="radio"
                        name="untrusted-link-remember-scope"
                        value="exact"
                        checked={activeScope() === 'exact'}
                        data-testid="untrusted-link-scope-exact"
                        onChange={() => setSelectedScope('exact')}
                      />
                      <span>
                        Always open links to
                        {' '}
                        <code class={styles.domainCode}>{c().exactHost}</code>
                      </span>
                    </label>
                    <Show when={c().wildcardLabel}>
                      {label => (
                        <label class={styles.radioRow}>
                          <input
                            type="radio"
                            name="untrusted-link-remember-scope"
                            value="wildcard"
                            checked={activeScope() === 'wildcard'}
                            data-testid="untrusted-link-scope-wildcard"
                            onChange={() => setSelectedScope('wildcard')}
                          />
                          <span>
                            Always open links to
                            {' '}
                            <code class={styles.domainCode}>{label()}</code>
                          </span>
                        </label>
                      )}
                    </Show>
                  </>
                )}
              </Show>
              <label class={styles.radioRow}>
                <input
                  type="radio"
                  name="untrusted-link-remember-scope"
                  value="all"
                  checked={activeScope() === 'all'}
                  data-testid="untrusted-link-scope-all"
                  onChange={() => setSelectedScope('all')}
                />
                <span>Never ask before opening links</span>
              </label>
            </div>
            <p class={styles.rememberNote}>
              {activeScope() === 'all'
                ? 'Opens http and https links without prompting. Other schemes stay blocked. Re-enable in Preferences → Files & Applications.'
                : 'Trusted domains apply to https links only. Manage this list in Preferences → Files & Applications.'}
            </p>
          </Show>
        </div>
      </div>
    </ConfirmDialog>
  )
}
