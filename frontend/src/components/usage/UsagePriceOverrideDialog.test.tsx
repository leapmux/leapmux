import type { ModelCatalog } from '~/lib/modelCatalog'
import type { UsageStore, UsageWorkerTarget } from '~/stores/usage.store'
import { create } from '@bufbuild/protobuf'
import { cleanup, fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import { showInfoToast, showWarnToast } from '~/components/common/Toast'
import { ModelCatalogStatusSchema, RefreshModelCatalogResponseSchema } from '~/generated/proto/leapmux/v1/model_catalog_pb'
import { openMenu } from '~/test-support/menu'
import { UsagePriceOverrideDialog } from './UsagePriceOverrideDialog'

vi.mock('~/components/common/Toast', () => ({
  showInfoToast: vi.fn(),
  showWarnToast: vi.fn(),
}))

beforeAll(() => {
  if (!HTMLDialogElement.prototype.showModal) {
    HTMLDialogElement.prototype.showModal = function () {
      this.setAttribute('open', '')
    }
  }
})
beforeEach(() => vi.clearAllMocks())
afterEach(cleanup)

const CATALOG: ModelCatalog = {
  version: 'v1',
  updatedAt: '2026-12-23T12:00:00Z',
  vendors: ['anthropic', 'zai'],
  providers: {
    anthropic: { name: 'Anthropic' },
    zai: { name: 'Z.AI' },
  },
  models: {
    'anthropic/claude-opus-5-6': {
      provider: 'anthropic',
      id: 'claude-opus-5-6',
      name: 'Claude Opus 5.6',
      prices: [
        {
          usdPerMtok: { input: 4, output: 20 },
        },
      ],
    },
    'zai/glm-5.3-flash': {
      provider: 'zai',
      id: 'glm-5.3-flash',
      prices: [
        {
          usdPerMtok: { input: 0.075, output: 1234.5 },
        },
      ],
    },
  },
  names: { 'claude-opus-5-6': 'anthropic/claude-opus-5-6', 'glm-5.3-flash': 'zai/glm-5.3-flash' },
}
const WORKERS: UsageWorkerTarget[] = [
  { id: 'w-off', name: 'macbook', online: false },
  { id: 'w-1', name: 'imac', online: true },
  { id: 'w-2', name: 'devbox', online: true },
]

function status(fields: { version?: string, refreshEnabled?: boolean, lastError?: string } = {}) {
  return create(ModelCatalogStatusSchema, {
    version: 'v1',
    updatedAt: CATALOG.updatedAt,
    refreshEnabled: true,
    ...fields,
  })
}

function setup(options: { model?: string, loaded?: ReturnType<typeof status>, workers?: UsageWorkerTarget[] } = {}) {
  const store = {
    loadModelCatalog: vi.fn(async () => ({ catalog: CATALOG, status: options.loaded ?? status() })),
    refreshModelCatalogAllOnline: vi.fn(),
  }
  const onPricesUpdated = vi.fn()
  render(() => (
    <UsagePriceOverrideDialog
      initialModelPattern={options.model ?? 'GLM-5.3-Flash'}
      workers={options.workers ?? WORKERS}
      store={store as unknown as UsageStore}
      onPricesUpdated={onPricesUpdated}
      onClose={() => {}}
    />
  ))
  return { store, onPricesUpdated }
}

const PREFIX = 'usage-override-alias-option-'
const trigger = () => screen.getByTestId('usage-override-alias-trigger')
const choose = (name: string) => fireEvent.click(screen.getByTestId(PREFIX + name))
function search(value: string) {
  fireEvent.input(screen.getByTestId('usage-override-alias-filter'), {
    target: { value },
  })
}
function options() {
  return [
    ...document.querySelectorAll(`[role="menuitemradio"][data-testid^="${PREFIX}"]`),
  ].map(option => option.getAttribute('data-testid')?.slice(PREFIX.length))
}

describe('the price list of the price override dialog', () => {
  it('shows the price of the model and the age of the list', async () => {
    const { store } = setup()
    expect((await screen.findByTestId('usage-override-pattern-price')).textContent).toBe('Price list: glm-5.3-flash: $0.075 input, $1,234.5 output')
    expect(screen.getByTestId('usage-price-list').textContent).toContain('Price list of Dec 23, 2026')
    expect(store.loadModelCatalog).toHaveBeenCalledExactlyOnceWith('w-1')
  })

  it('shows no price for a model that the list does not have', async () => {
    setup({ model: 'my-model' })
    await screen.findByTestId('usage-price-list')
    expect(screen.queryByTestId('usage-override-pattern-price')).toBeNull()
  })

  it('finds a model by the words of its name, and shows its price', async () => {
    setup()
    await screen.findByTestId('usage-price-list')
    expect(trigger().textContent).toContain('None: use the prices below')
    openMenu('usage-override-alias')
    expect(options()).toEqual(['', 'claude-opus-5-6', 'glm-5.3-flash'])

    search('5.6 opus')
    expect(options()).toEqual(['claude-opus-5-6', '5.6 opus'])
    // Enter takes the first match.
    fireEvent.keyDown(screen.getByTestId('usage-override-alias-filter'), { key: 'Enter' })
    expect(trigger().textContent).toContain('claude-opus-5-6')
    expect(trigger().textContent).toContain('$4 / $20')
    expect(screen.queryByTestId('usage-override-alias-price')).toBeNull()
  })

  it('accepts a name that the list does not have, and says what the price list knows about it', async () => {
    setup()
    await screen.findByTestId('usage-price-list')
    openMenu('usage-override-alias')
    // The model of a reseller has a price, but the list shows the vendors only.
    search('anthropic/claude-opus-5-6')
    choose('anthropic/claude-opus-5-6')
    expect(screen.getByTestId('usage-override-alias-price').textContent).toBe('Claude Opus 5.6: $4 input, $20 output')
    search('my-model')
    choose('my-model')
    expect(trigger().textContent).toContain('my-model')
    expect(screen.getByTestId('usage-override-alias-price').textContent).toBe('The price list has no model with exactly this name.')
    search('')
    choose('')
    expect(screen.queryByTestId('usage-override-alias-price')).toBeNull()
  })

  it('offers a listed name only once, whatever its case', async () => {
    setup()
    await screen.findByTestId('usage-price-list')
    openMenu('usage-override-alias')
    search('GLM-5.3-Flash')
    expect(options()).toEqual(['glm-5.3-flash'])
  })

  it.each([
    [
      'the Workers are offline',
      WORKERS.slice(0, 1),
      0,
    ],
    ['the list does not load', WORKERS, 1],
  ])('works without the list when %s', async (_, workers, calls) => {
    const store = {
      loadModelCatalog: vi.fn().mockRejectedValue(new Error('offline')),
    }
    render(() => <UsagePriceOverrideDialog initialModelPattern="GLM-5.3-Flash" workers={workers} store={store as unknown as UsageStore} onClose={() => {}} />)
    await waitFor(() => expect(store.loadModelCatalog).toHaveBeenCalledTimes(calls))
    openMenu('usage-override-alias')
    search('claude-opus-5-6')
    expect(options()).toEqual(['claude-opus-5-6'])
    choose('claude-opus-5-6')
    expect(trigger().textContent).toContain('claude-opus-5-6')
    expect(screen.queryByTestId('usage-price-list')).toBeNull()
    expect(screen.queryByTestId('usage-override-alias-price')).toBeNull()
    expect(showWarnToast).not.toHaveBeenCalled()
  })

  it('offers no check when the Worker must not download the list', async () => {
    setup({
      loaded: status({ refreshEnabled: false }),
    })
    await screen.findByTestId('usage-price-list')
    expect(screen.queryByTestId('usage-check-prices-btn')).toBeNull()
  })

  describe('the check for new prices', () => {
    const answer = (fields?: Parameters<typeof status>[0], errors: Record<string, unknown> = {}) => ({
      updatedWorkerIds: [],
      offlineWorkerIds: [],
      responses: {
        'w-1': create(RefreshModelCatalogResponseSchema, {
          status: status(fields),
        }),
      },
      errors,
    })

    it('reports new prices, and lets the view estimate the costs again', async () => {
      const { store, onPricesUpdated } = setup()
      const button = await screen.findByTestId<HTMLButtonElement>('usage-check-prices-btn')
      let finish = (_: unknown) => {}
      store.refreshModelCatalogAllOnline.mockReturnValue(new Promise((resolve) => {
        finish = resolve
      }))
      fireEvent.click(button)
      expect(button.disabled).toBe(true)
      expect(button.textContent).toContain('Checking…')
      store.loadModelCatalog.mockResolvedValue({
        catalog: { ...CATALOG, version: 'v2' },
        status: status({ version: 'v2' }),
      })
      finish(answer({ version: 'v2' }))
      await waitFor(() => expect(showInfoToast).toHaveBeenCalledExactlyOnceWith('Downloaded new prices.'))
      expect(store.refreshModelCatalogAllOnline).toHaveBeenCalledExactlyOnceWith(WORKERS)
      expect(onPricesUpdated).toHaveBeenCalledOnce()
      await waitFor(() => expect(button.disabled).toBe(false))
    })

    it('says that the prices are up to date', async () => {
      const { store } = setup()
      store.refreshModelCatalogAllOnline.mockResolvedValue(answer())
      fireEvent.click(await screen.findByTestId('usage-check-prices-btn'))
      await waitFor(() => expect(showInfoToast).toHaveBeenCalledExactlyOnceWith('The prices are up to date.'))
    })

    it.each([
      [
        'a check fails',
        answer({ lastError: '502 Bad Gateway' }),
        '502 Bad Gateway',
      ],
      [
        'a Worker does not answer',
        answer({}, { 'w-2': new Error('timeout') }),
        'timeout',
      ],
    ])('warns when %s', async (_, result, reason) => {
      const { store } = setup()
      store.refreshModelCatalogAllOnline.mockResolvedValue(result)
      fireEvent.click(await screen.findByTestId('usage-check-prices-btn'))
      await waitFor(() => expect(showWarnToast).toHaveBeenCalledExactlyOnceWith(`Could not check for new prices on every Worker. ${reason}`))
      expect(showInfoToast).not.toHaveBeenCalled()
    })
  })
})
