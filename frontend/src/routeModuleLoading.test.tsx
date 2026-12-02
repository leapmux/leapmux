import type { Component } from 'solid-js'
import { MemoryRouter } from '@solidjs/router'
import { fireEvent, render, screen } from '@solidjs/testing-library'
import { createResource, createSignal, ErrorBoundary, lazy, Show } from 'solid-js'
import { describe, expect, it, vi } from 'vitest'
import { deferred } from '~/test-support/async'
import { fileRoutesWithModuleLoading } from './routeModuleLoading'

describe('fileRoutesWithModuleLoading', () => {
  it('shows the boot splash until the module loads and keeps the view attached during later work', async () => {
    const moduleLoad = deferred<{ default: Component }>()
    const activity = deferred<string>()
    const importModule = vi.fn(() => moduleLoad.promise)
    const Activity = () => {
      const [data] = createResource(() => activity.promise)
      return <p>{data() ?? 'Checking activity'}</p>
    }
    const Workspace = () => {
      const [checking, setChecking] = createSignal(false)
      return (
        <>
          <h1>Workspace</h1>
          <button type="button" onClick={() => setChecking(true)}>Check activity</button>
          <Show when={checking()}><Activity /></Show>
        </>
      )
    }

    const routes = fileRoutesWithModuleLoading([
      {
        path: '/',
        component: lazy(importModule),
      },
    ])
    const view = render(() => <MemoryRouter>{routes}</MemoryRouter>)
    expect(screen.getByTestId('boot-splash')).toBeInTheDocument()
    expect(screen.queryByRole('heading', { name: 'Workspace' })).toBeNull()

    moduleLoad.resolve({ default: Workspace })
    const workspace = await screen.findByRole('heading', { name: 'Workspace' })
    expect(importModule).toHaveBeenCalledOnce()
    fireEvent.click(screen.getByRole('button', { name: 'Check activity' }))
    expect(screen.getByText('Checking activity')).toBeInTheDocument()
    expect(screen.queryByTestId('boot-splash')).toBeNull()
    expect(screen.getByRole('heading', { name: 'Workspace' })).toBe(workspace)

    activity.resolve('Activity checked')
    expect(await screen.findByText('Activity checked')).toBeInTheDocument()
    expect(screen.getByRole('heading', { name: 'Workspace' })).toBe(workspace)

    view.unmount()
    render(() => <MemoryRouter>{routes}</MemoryRouter>)
    expect(screen.getByRole('heading', { name: 'Workspace' })).toBeInTheDocument()
    expect(screen.queryByTestId('boot-splash')).toBeNull()
    expect(importModule).toHaveBeenCalledOnce()
  })

  it('lets the error boundary retry a failed module import', async () => {
    const importModule = vi.fn<() => Promise<{ default: Component }>>()
      .mockRejectedValueOnce(new Error('Could not load the route'))
      .mockResolvedValueOnce({
        default: () => <p>Loaded route</p>,
      })
    const routes = fileRoutesWithModuleLoading([
      {
        path: '/',
        component: lazy(importModule),
      },
    ])
    render(() => (
      <ErrorBoundary fallback={(err: Error, reset) => (
        <div role="alert">
          <p>{err.message}</p>
          <button type="button" onClick={reset}>Retry</button>
        </div>
      )}
      >
        <MemoryRouter>{routes}</MemoryRouter>
      </ErrorBoundary>
    ))

    expect(await screen.findByRole('alert')).toHaveTextContent('Could not load the route')
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
    expect(await screen.findByText('Loaded route')).toBeInTheDocument()
    expect(importModule).toHaveBeenCalledTimes(2)
  })
})
