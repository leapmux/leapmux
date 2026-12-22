import { MemoryRouter, Route } from '@solidjs/router'
import { render, screen } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { pageTitle, resetPageTitleForTests } from '~/lib/pageTitle'
import { NotFoundPage } from './NotFoundPage'

const ORIGINAL_TITLE = document.title

beforeEach(() => {
  resetPageTitleForTests()
  document.title = ''
})

afterEach(() => {
  resetPageTitleForTests()
  document.title = ORIGINAL_TITLE
})

describe('NotFoundPage', () => {
  it('sets the default "Not Found" page title and heading', () => {
    render(() => (
      <MemoryRouter>
        <Route path="/" component={() => <NotFoundPage linkHref="/" linkText="Go home" />} />
      </MemoryRouter>
    ))

    expect(screen.getByRole('heading', { name: 'Not found' })).toBeInTheDocument()
    expect(pageTitle()).toBe('Not found – LeapMux Web')
    expect(document.title).toBe('Not found – LeapMux Web')
  })

  it('uses a custom title prop and updates reactively when it changes', () => {
    const [title, setTitle] = createSignal('Workspace Not Found')
    render(() => (
      <MemoryRouter>
        <Route path="/" component={() => <NotFoundPage title={title()} linkHref="/" linkText="Go home" />} />
      </MemoryRouter>
    ))

    expect(pageTitle()).toBe('Workspace Not Found – LeapMux Web')
    expect(document.title).toBe('Workspace Not Found – LeapMux Web')

    setTitle('Session Missing')
    expect(pageTitle()).toBe('Session Missing – LeapMux Web')
    expect(document.title).toBe('Session Missing – LeapMux Web')
  })
})
