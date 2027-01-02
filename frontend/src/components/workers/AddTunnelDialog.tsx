import type { Component } from 'solid-js'
import type { TunnelConfig, TunnelInfo } from '~/api/platformBridge'
import type { TunnelKeyApproval } from '~/api/workerRpc'
import type { WorkerTrustScope } from '~/context/AuthContext'
import type { Worker } from '~/generated/proto/leapmux/v1/worker_pb'
import { createEffect, createMemo, createSignal, createUniqueId, onCleanup, Show, untrack } from 'solid-js'
import { TunnelKeyApprovalExpiredError, TunnelKeyPinMissingError } from '~/api/workerRpc'
import { actionsFooter } from '~/components/common/actionsFooter.css'
import { Alert } from '~/components/common/Alert'
import { CommandSnippet } from '~/components/common/CommandSnippet'
import { Dialog } from '~/components/common/Dialog'
import { Spinner } from '~/components/common/Spinner'
import { useTunnel } from '~/context/TunnelContext'
import { createTrustScopeGuard } from '~/hooks/createTrustScopeGuard'
import { useDialogSubmit } from '~/hooks/useDialogSubmit'
import { formatErrorMessage } from '~/lib/errors'
import { isLoopbackAddress, isValidPort, normalizeBindAddr } from '~/lib/ipAddress'
import { WORKER_KEY_COMMAND, WORKER_KEY_LINE } from '~/lib/workerKeyStatus'
import { errorText } from '~/styles/shared.css'
import * as styles from './AddTunnelDialog.css'
import { TUNNEL_KEY_MISMATCH_LEAD } from './tunnelKeyMismatch'
import { trustWorkerOnFirstContact, verifyWorkerKey, WorkerKeyPinMissingError, WorkerKeyPinPresentError } from './verifyWorkerKey'

export interface AddTunnelTarget {
  worker: Worker
  scope: WorkerTrustScope
  replacement?: { config: TunnelConfig } & (
    | { approval: TunnelKeyApproval, firstContactRequired?: never }
    | { approval?: never, firstContactRequired: true, expectedPublicKeyHex: string }
  )
}

interface AddTunnelDialogProps {
  target: AddTunnelTarget
  onClose: () => void
  onCreated: (tunnel: TunnelInfo) => void
}

type FormTrust
  = | { kind: 'ordinary' }
    | { kind: 'needsReview' | 'needsFirstContact', expectedPublicKeyHex: string | undefined }
    | { kind: 'approved', approval: TunnelKeyApproval }

export const AddTunnelDialog: Component<AddTunnelDialogProps> = (props) => {
  const tunnelStore = useTunnel()
  const target = untrack(() => props.target)
  const scope = target.scope
  const workerId = target.worker.id
  const fieldId = createUniqueId()
  const original = target.replacement?.config
  const [tunnelType, setTunnelType] = createSignal<TunnelConfig['type']>(original?.type ?? 'port_forward')
  const [targetAddr, setTargetAddr] = createSignal(original?.targetAddr ?? '127.0.0.1')
  const [targetPort, setTargetPort] = createSignal(original?.targetPort
    ? String(original.targetPort)
    : '')
  const [bindAddr, setBindAddr] = createSignal(original?.bindAddr ?? '127.0.0.1')
  const [bindPort, setBindPort] = createSignal(original
    ? String(original.bindPort)
    : '')
  const [trust, setTrust] = createSignal<FormTrust>(target.replacement?.firstContactRequired
    ? { kind: 'needsFirstContact', expectedPublicKeyHex: target.replacement.expectedPublicKeyHex }
    : target.replacement?.approval
      ? { kind: 'approved', approval: target.replacement.approval }
      : { kind: 'ordinary' })
  const [submissionError, setSubmissionError] = createSignal<string | null>(null)
  const [verifying, setVerifying] = createSignal(false)
  const scopeGuard = createTrustScopeGuard()
  const reviewLifetime = new AbortController()

  const identityIsLive = () => scopeGuard.isLive(scope)
  const { submitting, formHandler } = useDialogSubmit({
    onError: (err) => {
      if (!identityIsLive())
        return
      const current = trust()
      const expectedPublicKeyHex = current.kind === 'approved'
        ? current.approval.pinSnapshot.pin.publicKeyHex
        : undefined
      if (err instanceof TunnelKeyPinMissingError)
        setTrust({ kind: 'needsFirstContact', expectedPublicKeyHex })
      else if (err instanceof TunnelKeyApprovalExpiredError)
        setTrust({ kind: 'needsReview', expectedPublicKeyHex })
      setSubmissionError(formatErrorMessage(err, 'Could not create the tunnel. Adjust the fields and try again.'))
    },
  })

  onCleanup(() => reviewLifetime.abort())
  createEffect(() => {
    if (!identityIsLive())
      props.onClose()
  })

  const targetPortError = createMemo(() => {
    const v = targetPort().trim()
    if (tunnelType() === 'socks5')
      return null
    if (!v)
      return null // will be caught by disabled button
    return isValidPort(v)
      ? null
      : 'Must be 1-65535'
  })

  const bindPortError = createMemo(() => {
    const v = bindPort().trim()
    if (!v)
      return null
    return isValidPort(v)
      ? null
      : 'Must be 1-65535'
  })

  const targetAddrError = createMemo(() => {
    if (tunnelType() === 'socks5')
      return null
    const v = targetAddr().trim()
    if (!v)
      return 'Required'
    return null
  })

  // The sidecar refuses a non-loopback bind address, because neither tunnel
  // listener authenticates: binding 0.0.0.0 would expose an open gateway into the
  // worker's network to the whole LAN. Mirror that here so the user sees why up
  // front rather than a failed create.
  const bindAddrError = createMemo(() => {
    const v = normalizeBindAddr(bindAddr())
    if (!v)
      return 'Required'
    if (v === 'localhost')
      return null
    if (!isLoopbackAddress(v))
      return 'Must be a loopback address (127.0.0.1 or ::1) — the tunnel listener is unauthenticated'
    return null
  })

  const requiresReview = createMemo(() => trust().kind === 'needsReview' || trust().kind === 'needsFirstContact')

  const isDisabled = createMemo(() => {
    if (submitting.loading() || verifying() || requiresReview())
      return true
    if (bindAddrError() || bindPortError())
      return true
    return tunnelType() === 'port_forward' && (!targetPort().trim() || Boolean(targetPortError() || targetAddrError()))
  })

  const handleVerify = async () => {
    const currentTrust = trust()
    if (!identityIsLive() || verifying()
      || (currentTrust.kind !== 'needsReview' && currentTrust.kind !== 'needsFirstContact')) {
      return
    }
    setVerifying(true)
    setSubmissionError(null)
    try {
      const approval = currentTrust.kind === 'needsFirstContact'
        ? await trustWorkerOnFirstContact(workerId, scope, reviewLifetime.signal, currentTrust.expectedPublicKeyHex)
        : await verifyWorkerKey(workerId, scope, reviewLifetime.signal, currentTrust.expectedPublicKeyHex)
      if (!identityIsLive())
        return
      setTrust({ kind: 'approved', approval })
    }
    catch (err) {
      if (identityIsLive()) {
        if (err instanceof WorkerKeyPinMissingError)
          setTrust({ ...currentTrust, kind: 'needsFirstContact' })
        else if (err instanceof WorkerKeyPinPresentError)
          setTrust({ ...currentTrust, kind: 'needsReview' })
        setSubmissionError(formatErrorMessage(err, 'Could not verify the Worker key.'))
      }
    }
    finally {
      if (identityIsLive())
        setVerifying(false)
    }
  }

  const handleSubmit = formHandler(isDisabled, async () => {
    if (!identityIsLive())
      return
    const currentTrust = trust()
    if (currentTrust.kind === 'needsReview' || currentTrust.kind === 'needsFirstContact')
      return

    setSubmissionError(null)
    const portForward = tunnelType() === 'port_forward'
    const effectiveBindPort = bindPort().trim()
      ? Number(bindPort())
      : portForward
        ? Number(targetPort())
        : 1080
    const result = await tunnelStore.add({
      workerId,
      type: tunnelType(),
      targetAddr: portForward
        ? targetAddr().trim()
        : '',
      targetPort: portForward
        ? Number(targetPort())
        : 0,
      // Submit the same address the validator sees after stripping brackets.
      bindAddr: normalizeBindAddr(bindAddr()),
      bindPort: effectiveBindPort,
      ...(original?.replacesTunnelId
        ? { replacesTunnelId: original.replacesTunnelId }
        : {}),
    }, scope, currentTrust.kind === 'approved'
      ? currentTrust.approval
      : undefined)
    if (!identityIsLive())
      return
    if (result.kind === 'bindFailure') {
      setSubmissionError(result.bindFailure.message)
      return
    }
    if (result.kind === 'workerKeyMismatch') {
      setTrust({ kind: 'needsReview', expectedPublicKeyHex: result.keyMismatch.expectedPublicKeyHex })
      return
    }
    props.onCreated(result.info)
  })

  return (
    <Dialog title="Add Tunnel" busy={submitting.loading()} data-testid="add-tunnel-dialog" onClose={() => props.onClose()}>
      <form onSubmit={handleSubmit}>
        <section>
          <div class={styles.typeSelector}>
            <label class={styles.typeOption}>
              <input
                type="radio"
                name="tunnel-type"
                value="port_forward"
                checked={tunnelType() === 'port_forward'}
                onChange={() => setTunnelType('port_forward')}
              />
              Port forwarding
            </label>
            <label class={styles.typeOption}>
              <input
                type="radio"
                name="tunnel-type"
                value="socks5"
                checked={tunnelType() === 'socks5'}
                onChange={() => setTunnelType('socks5')}
              />
              SOCKS5
            </label>
          </div>

          <Show when={tunnelType() === 'port_forward'}>
            <div class={styles.fieldRow}>
              <div>
                <label for={`${fieldId}-target-addr`}>Target address</label>
                <input
                  type="text"
                  value={targetAddr()}
                  onInput={e => setTargetAddr(e.currentTarget.value)}
                  placeholder="127.0.0.1"
                  id={`${fieldId}-target-addr`}
                  data-testid="target-addr"
                />
                <Show when={targetAddrError()}>
                  <div class={errorText}>{targetAddrError()}</div>
                </Show>
              </div>
              <div>
                <label for={`${fieldId}-target-port`}>Target port</label>
                <input
                  type="text"
                  inputMode="numeric"
                  value={targetPort()}
                  onInput={e => setTargetPort(e.currentTarget.value)}
                  placeholder="e.g. 3000"
                  id={`${fieldId}-target-port`}
                  data-testid="target-port"
                />
                <Show when={targetPortError()}>
                  <div class={errorText}>{targetPortError()}</div>
                </Show>
              </div>
            </div>
          </Show>

          <div class={styles.fieldRow}>
            <div>
              <label for={`${fieldId}-bind-addr`}>Bind address</label>
              <input
                type="text"
                value={bindAddr()}
                onInput={e => setBindAddr(e.currentTarget.value)}
                placeholder="127.0.0.1"
                id={`${fieldId}-bind-addr`}
                data-testid="bind-addr"
              />
              <Show when={bindAddrError()}>
                <div class={errorText}>{bindAddrError()}</div>
              </Show>
            </div>
            <div>
              <label for={`${fieldId}-bind-port`}>Bind port</label>
              <input
                type="text"
                inputMode="numeric"
                value={bindPort()}
                onInput={e => setBindPort(e.currentTarget.value)}
                placeholder={tunnelType() === 'socks5'
                  ? '1080'
                  : targetPort() || 'Same as target'}
                id={`${fieldId}-bind-port`}
                data-testid="bind-port"
              />
              <Show when={bindPortError()}>
                <div class={errorText}>{bindPortError()}</div>
              </Show>
            </div>
          </div>

          <Show when={trust().kind === 'needsReview' && submissionError() === null}>
            <Alert variant="danger" class={styles.trustNotice} data-testid="tunnel-key-mismatch">
              <div class={styles.trustNoticeContent}>
                <strong>{TUNNEL_KEY_MISMATCH_LEAD}</strong>
                <div>{`Run this command directly on the Worker machine. Compare the ${WORKER_KEY_LINE} line with the key that the Hub presented.`}</div>
                <CommandSnippet command={WORKER_KEY_COMMAND} testId="tunnel-key-check" />
              </div>
            </Alert>
          </Show>

          <Show when={trust().kind === 'needsFirstContact' && submissionError() === null}>
            <Alert variant="warning" class={styles.trustNotice}>
              The saved Worker key was removed. Trust the Worker again before you create this tunnel.
            </Alert>
          </Show>

          <Show when={submissionError()}>
            <div class={errorText} role="alert" data-testid="tunnel-create-error">{submissionError()}</div>
          </Show>
        </section>

        <footer class={actionsFooter}>
          <button type="button" class="outline" disabled={submitting.loading()} onClick={() => props.onClose()} data-testid="tunnel-cancel">
            Cancel
          </button>
          <Show
            when={requiresReview()}
            fallback={(
              <button type="submit" disabled={isDisabled()} data-testid="tunnel-create">
                <Show when={submitting.loading()}><Spinner /></Show>
                {submitting.loading()
                  ? 'Creating…'
                  : 'Create'}
              </button>
            )}
          >
            <button
              type="button"
              disabled={verifying()}
              onClick={() => void handleVerify()}
              data-testid={trust().kind === 'needsFirstContact'
                ? 'tunnel-trust-first-contact'
                : 'tunnel-verify-key'}
            >
              <Show when={verifying()}><Spinner /></Show>
              {trust().kind === 'needsFirstContact'
                ? 'Trust This Worker'
                : 'Verify Worker Key'}
            </button>
          </Show>
        </footer>
      </form>
    </Dialog>
  )
}
