import { fireEvent, render, screen } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { expect, it, vi } from 'vitest'
import { FailedTurnFailoverBanner } from './FailedTurnFailoverBanner'

it('dismisses one failed turn and offers failover for the next', () => {
  const [seq, setSeq] = createSignal(1n)
  const [summary, setSummary] = createSignal('Original error')
  const [recovering, setRecovering] = createSignal(false)
  const failover = vi.fn()
  render(() => <FailedTurnFailoverBanner agentId="source" failedTurnSeq={seq()} failedTurnSummary={summary()} recoveryRequired={recovering()} onFailover={failover} />)
  const region = screen.getByRole('status')
  fireEvent.click(screen.getByRole('button', { name: 'Dismiss' }))
  expect(region).not.toHaveTextContent('Continue this tab')
  setSummary('Updated error')
  expect(region).not.toHaveTextContent('Continue this tab')
  setSeq(2n)
  expect(region).toHaveTextContent('Continue this tab')
  fireEvent.click(screen.getByRole('button', { name: 'Failover…' }))
  expect(failover).toHaveBeenCalledOnce()
  setRecovering(true)
  expect(region).not.toHaveTextContent('Continue this tab')
  expect(screen.getByRole('status')).toBe(region)
})

it('keeps each dismissal when the editor switches between agents', () => {
  const [agentId, setAgentId] = createSignal('first')
  const [seq, setSeq] = createSignal(1n)
  render(() => <FailedTurnFailoverBanner agentId={agentId()} failedTurnSeq={seq()} onFailover={() => {}} />)
  const dismiss = () => fireEvent.click(screen.getByRole('button', { name: 'Dismiss' }))
  dismiss()
  setAgentId('second')
  dismiss()
  setAgentId('first')
  expect(screen.queryByRole('button', { name: 'Dismiss' })).toBeNull()
  setSeq(2n)
  expect(screen.getByRole('button', { name: 'Dismiss' })).toBeVisible()
  setAgentId('second')
  setSeq(1n)
  expect(screen.queryByRole('button', { name: 'Dismiss' })).toBeNull()
})
