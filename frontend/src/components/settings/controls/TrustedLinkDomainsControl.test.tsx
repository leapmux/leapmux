import type { SettingBinding } from '../types'
import { fireEvent, render, screen } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { describe, expect, it, vi } from 'vitest'
import { MAX_TRUSTED_LINK_DOMAINS, TRUSTED_LINK_DEFAULT_DOMAINS } from '~/generated/contracts/trusted-links'
import { TrustedLinkDomainsControl } from './TrustedLinkDomainsControl'

function renderControl(initial: string[] = [...TRUSTED_LINK_DEFAULT_DOMAINS]) {
  const [list, setList] = createSignal<string[]>(initial)
  const set = vi.fn((v: unknown) => {
    setList(v as string[])
  })
  const binding: SettingBinding = {
    value: list,
    set,
  }
  const view = render(() => <TrustedLinkDomainsControl binding={binding} />)
  return { view, list, set }
}

describe('TrustedLinkDomainsControl', () => {
  it('adds normalized domains including pasted URLs and rejects invalid or duplicate entries', () => {
    const { set } = renderControl(['github.com'])
    const input = screen.getByTestId('trusted-link-domains-input')
    const addBtn = screen.getByTestId('trusted-link-domains-add')

    // Paste full URL -> normalized to bare hostname.
    fireEvent.input(input, { target: { value: 'https://Docs.Example.com/guide' } })
    fireEvent.click(addBtn)
    expect(set).toHaveBeenLastCalledWith(['github.com', 'docs.example.com'])

    // Reject duplicate.
    fireEvent.input(input, { target: { value: 'GITHUB.COM' } })
    fireEvent.click(addBtn)
    expect(screen.getByTestId('trusted-link-domains-error')).toHaveTextContent('already in the list')
    expect(set).toHaveBeenCalledTimes(1)

    // Reject overly broad public-suffix wildcard.
    fireEvent.input(input, { target: { value: '*.co.uk' } })
    fireEvent.click(addBtn)
    expect(screen.getByTestId('trusted-link-domains-error')).toHaveTextContent('too broad')
    expect(set).toHaveBeenCalledTimes(1)

    // Accept valid strict wildcard.
    fireEvent.input(input, { target: { value: '*.acme.example' } })
    fireEvent.keyDown(input, { key: 'Enter' })
    expect(set).toHaveBeenLastCalledWith(['github.com', 'docs.example.com', '*.acme.example'])
  })

  it('edits entries inline, cancels on Escape without propagating, and removes entries', () => {
    const { set } = renderControl(['github.com', 'gitlab.com'])

    fireEvent.dblClick(screen.getByRole('button', { name: 'Edit github.com' }))
    const editInput = screen.getByRole('textbox', { name: 'Edit trusted link domain' })

    // Escape cancels the inline edit and consumes the keydown so the Preferences dialog stays open.
    const escape = new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true })
    editInput.dispatchEvent(escape)
    expect(escape.defaultPrevented).toBe(true)
    expect(set).not.toHaveBeenCalled()

    // Edit and commit via Enter.
    fireEvent.click(screen.getAllByRole('button', { name: 'Edit' })[0]!)
    const editInput2 = screen.getByRole('textbox', { name: 'Edit trusted link domain' })
    fireEvent.input(editInput2, { target: { value: '*.acme.example' } })
    fireEvent.keyDown(editInput2, { key: 'Enter' })
    expect(set).toHaveBeenLastCalledWith(['*.acme.example', 'gitlab.com'])

    // Remove second entry.
    fireEvent.click(screen.getAllByRole('button', { name: 'Remove' })[1]!)
    expect(set).toHaveBeenLastCalledWith(['*.acme.example'])
  })

  it('requires two-click confirmation for both Clear List and Reset to Defaults', () => {
    const { set } = renderControl([...TRUSTED_LINK_DEFAULT_DOMAINS])

    // Already at defaults -> Reset to Defaults is disabled.
    const resetBtn = screen.getByTestId('trusted-link-domains-reset-defaults')
    const clearBtn = screen.getByTestId('trusted-link-domains-clear')
    expect(resetBtn).toBeDisabled()
    expect(clearBtn).toBeEnabled()

    // First click arms Clear List; second click writes [].
    fireEvent.click(clearBtn)
    expect(set).not.toHaveBeenCalled()
    expect(clearBtn).toHaveTextContent('Confirm?')
    fireEvent.click(clearBtn)
    expect(set).toHaveBeenLastCalledWith([])
    expect(screen.getByText(/No trusted domains configured/)).toBeInTheDocument()
    expect(clearBtn).toBeDisabled()
    expect(resetBtn).toBeEnabled()

    // First click arms Reset to Defaults; second click restores the curated list.
    fireEvent.click(resetBtn)
    expect(set).toHaveBeenCalledTimes(1)
    expect(resetBtn).toHaveTextContent('Confirm?')
    fireEvent.click(resetBtn)
    expect(set).toHaveBeenLastCalledWith([...TRUSTED_LINK_DEFAULT_DOMAINS])
    expect(resetBtn).toBeDisabled()
  })

  it('refuses adding past MAX_TRUSTED_LINK_DOMAINS', () => {
    const full = Array.from({ length: MAX_TRUSTED_LINK_DOMAINS }, (_, i) => `host-${i}.example`)
    const { set } = renderControl(full)

    fireEvent.input(screen.getByTestId('trusted-link-domains-input'), { target: { value: 'extra.example' } })
    fireEvent.click(screen.getByTestId('trusted-link-domains-add'))
    expect(screen.getByTestId('trusted-link-domains-error')).toHaveTextContent(`max ${MAX_TRUSTED_LINK_DOMAINS}`)
    expect(set).not.toHaveBeenCalled()
  })

  it('rejects invalid and duplicate inline edits without committing and surfaces async write errors', async () => {
    const { set } = renderControl(['github.com', 'gitlab.com'])

    fireEvent.dblClick(screen.getByRole('button', { name: 'Edit github.com' }))
    const editInput = screen.getByRole('textbox', { name: 'Edit trusted link domain' })

    // Invalid wildcard during inline edit.
    fireEvent.input(editInput, { target: { value: '*.com' } })
    fireEvent.keyDown(editInput, { key: 'Enter' })
    expect(screen.getByText(/at least two labels/)).toBeInTheDocument()
    expect(set).not.toHaveBeenCalled()

    // Duplicate of another row during inline edit.
    fireEvent.input(editInput, { target: { value: 'gitlab.com' } })
    fireEvent.keyDown(editInput, { key: 'Enter' })
    expect(screen.getByText(/already in the list/)).toBeInTheDocument()
    expect(set).not.toHaveBeenCalled()

    // Async rejection from binding.set surfaces inline and releases busy state.
    const rejectingBinding: SettingBinding = {
      value: () => ['github.com'],
      set: vi.fn(() => Promise.reject(new Error('hub rejected domain list'))),
    }
    const rejectedView = render(() => <TrustedLinkDomainsControl binding={rejectingBinding} />)
    const inputs = rejectedView.getAllByTestId('trusted-link-domains-input')
    const addButtons = rejectedView.getAllByTestId('trusted-link-domains-add')
    const rejectedInput = inputs[inputs.length - 1]!
    const rejectedAdd = addButtons[addButtons.length - 1]!
    fireEvent.input(rejectedInput, { target: { value: 'linear.app' } })
    fireEvent.click(rejectedAdd)
    await vi.waitFor(() => {
      expect(rejectedView.getByText('hub rejected domain list')).toBeInTheDocument()
    })
    expect(rejectedInput).toBeEnabled()
  })
})
