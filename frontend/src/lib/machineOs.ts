export function formatMachineOS(os: string) {
  switch (os.toLowerCase()) {
    case 'darwin': return 'macOS'
    case 'linux': return 'Linux'
    case 'windows': return 'Windows'
    default: return os
  }
}
