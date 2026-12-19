import { beforeAll, describe } from 'vitest'
import { checkKindModule } from '~/test-support/kindTestHarness'

// jsdom does not provide ResizeObserver, which the shared layouts observe with.
beforeAll(() => {
  globalThis.ResizeObserver ??= class {
    observe() {}
    unobserve() {}
    disconnect() {}
  } as unknown as typeof ResizeObserver
})

describe('report renderer', () => {
  checkKindModule({
    kind: 'report',
    request: {},
    titlePart: 'RAW TITLE',
    result: { text: 'report body', format: 'markdown' },
    resultPart: 'report body',
  })
})
