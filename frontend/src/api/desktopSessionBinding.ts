// Native bindings are nonsecret and unique to one authenticated lifetime.
// A late handoff can still report a retired binding after the webview adopts
// another account. Retain the retirement for this webview's lifetime.
const retired = new Set<string>()
let adopted = ''

export function adoptDesktopSessionBinding(binding: string) {
  adopted = binding
}

export function currentDesktopSessionBinding() {
  return adopted
}

export function retireDesktopSessionBinding(binding: string) {
  if (binding)
    retired.add(binding)
}

export function isRetiredDesktopSessionBinding(binding: string) {
  return retired.has(binding)
}

export function resetDesktopSessionBindingsForTests() {
  adopted = ''
  retired.clear()
}
