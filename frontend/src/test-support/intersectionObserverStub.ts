/// <reference types="vitest/globals" />

// A controllable IntersectionObserver, for the tests that drive a reveal.
//
// jsdom implements none, and `createRevealed` treats a missing API as "already
// revealed" -- the behaviour before the latch existed. So without this stub a
// test can never observe the DEFERRED state, and the guard it thinks it wrote
// passes without testing anything.
//
// Same shape as `resizeObserverStub`: install it in `beforeAll` or per test,
// then deliver targeted entries via `triggerIntersectionEntries` or reveal all
// observed elements via `revealObservedElements`.

export interface IntersectionEntryInit {
  target: Element
  isIntersecting?: boolean
  intersectionRatio?: number
}

let observers: ControllableIntersectionObserver[] = []

function toIntersectionEntry(init: IntersectionEntryInit): IntersectionObserverEntry {
  const isIntersecting = init.isIntersecting ?? true
  const intersectionRatio = init.intersectionRatio ?? (isIntersecting ? 1 : 0)
  return {
    target: init.target,
    isIntersecting,
    intersectionRatio,
  } as IntersectionObserverEntry
}

class ControllableIntersectionObserver {
  private callback: IntersectionObserverCallback
  private observed = new Set<Element>()

  constructor(cb: IntersectionObserverCallback) {
    this.callback = cb
    observers.push(this)
  }

  observe(target: Element) {
    this.observed.add(target)
  }

  unobserve(target: Element) {
    this.observed.delete(target)
  }

  disconnect() {
    const idx = observers.indexOf(this)
    if (idx >= 0)
      observers.splice(idx, 1)
    this.observed.clear()
  }

  takeRecords(): IntersectionObserverEntry[] {
    return []
  }

  observes(target: Element): boolean {
    return this.observed.has(target)
  }

  observedCount(): number {
    return this.observed.size
  }

  observedElements(): Element[] {
    return [...this.observed]
  }

  deliver(entries: readonly IntersectionObserverEntry[]) {
    this.callback([...entries], this as unknown as IntersectionObserver)
  }
}

let savedOriginalObserver: { hadOwn: boolean, descriptor: PropertyDescriptor | undefined } | undefined

/** Replace the global with the stub, and forget every previous observation. */
export function installControllableIntersectionObserver() {
  observers = []
  if (savedOriginalObserver === undefined) {
    savedOriginalObserver = {
      hadOwn: Object.hasOwn(globalThis, 'IntersectionObserver'),
      descriptor: Object.getOwnPropertyDescriptor(globalThis, 'IntersectionObserver'),
    }
  }
  globalThis.IntersectionObserver = ControllableIntersectionObserver as unknown as typeof IntersectionObserver
}

/** Restore the global to what it held before the stub was installed. */
export function removeControllableIntersectionObserver() {
  observers = []
  if (savedOriginalObserver === undefined)
    return
  const original = savedOriginalObserver
  savedOriginalObserver = undefined
  if (original.hadOwn && original.descriptor)
    Object.defineProperty(globalThis, 'IntersectionObserver', original.descriptor)
  else
    Reflect.deleteProperty(globalThis, 'IntersectionObserver')
}

/** How many elements are under observation right now. */
export function intersectionObservedCount(): number {
  let count = 0
  for (const observer of observers)
    count += observer.observedCount()
  return count
}

/**
 * Deliver targeted intersection entries to each observer currently observing
 * those targets. Defaults `isIntersecting` to `true` and `intersectionRatio`
 * to `1` (or `0` when `isIntersecting` is `false`).
 */
export function triggerIntersectionEntries(entries: readonly IntersectionEntryInit[]) {
  for (const observer of [...observers]) {
    const matched: IntersectionObserverEntry[] = []
    for (const entry of entries) {
      if (observer.observes(entry.target))
        matched.push(toIntersectionEntry(entry))
    }
    if (matched.length > 0)
      observer.deliver(matched)
  }
}

/** Report every observed element as visible (`isIntersecting: true`, `intersectionRatio: 1`). */
export function revealObservedElements() {
  for (const observer of [...observers]) {
    const targets = observer.observedElements()
    if (targets.length > 0)
      observer.deliver(targets.map(target => toIntersectionEntry({ target })))
  }
}
