import { render, screen } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { describe, expect, it } from 'vitest'
import { TabAttentionMode } from '~/generated/proto/leapmux/v1/tab_creation_pb'
import { tabAttentionModeAttr, TabAttentionModeIndicator } from './TabAttentionModeIndicator'

describe('TabAttentionModeIndicator', () => {
  it('maps attention modes to data-attention-mode attribute values', () => {
    expect(tabAttentionModeAttr(undefined)).toBe('normal')
    expect(tabAttentionModeAttr(TabAttentionMode.UNSPECIFIED)).toBe('normal')
    expect(tabAttentionModeAttr(TabAttentionMode.NORMAL)).toBe('normal')
    expect(tabAttentionModeAttr(TabAttentionMode.DELEGATED)).toBe('delegated')
    expect(tabAttentionModeAttr(TabAttentionMode.MUTED)).toBe('muted')
  })

  it('renders nothing for absent, unspecified, or normal modes', () => {
    const [mode, setMode] = createSignal<TabAttentionMode | undefined>(undefined)
    const { container } = render(() => <TabAttentionModeIndicator mode={mode()} />)

    expect(container.querySelector('[data-testid="tab-attention-mode"]')).toBeNull()

    setMode(TabAttentionMode.UNSPECIFIED)
    expect(container.querySelector('[data-testid="tab-attention-mode"]')).toBeNull()

    setMode(TabAttentionMode.NORMAL)
    expect(container.querySelector('[data-testid="tab-attention-mode"]')).toBeNull()
  })

  it('renders icon-only muted and delegated indicators reactively with zero text content', () => {
    const [mode, setMode] = createSignal<TabAttentionMode | undefined>(TabAttentionMode.DELEGATED)
    render(() => <TabAttentionModeIndicator mode={mode()} class="extra-class" />)

    const delegated = screen.getByTestId('tab-attention-mode')
    expect(delegated).toHaveAttribute('data-attention-mode', 'delegated')
    expect(delegated).toHaveAttribute('aria-label', 'Notifications delegated to parent')
    expect(delegated.textContent).toBe('')
    expect(delegated.className).toContain('extra-class')
    const delegatedSvg = delegated.querySelector('svg')
    expect(delegatedSvg).toHaveAttribute('aria-hidden', 'true')
    expect(delegatedSvg).toHaveClass('lucide-corner-left-up')

    setMode(TabAttentionMode.MUTED)
    const muted = screen.getByTestId('tab-attention-mode')
    expect(muted).toHaveAttribute('data-attention-mode', 'muted')
    expect(muted).toHaveAttribute('aria-label', 'Notifications muted')
    expect(muted.textContent).toBe('')
    const mutedSvg = muted.querySelector('svg')
    expect(mutedSvg).toHaveAttribute('aria-hidden', 'true')
    expect(mutedSvg).toHaveClass('lucide-bell-off')

    setMode(TabAttentionMode.NORMAL)
    expect(screen.queryByTestId('tab-attention-mode')).toBeNull()
  })
})
