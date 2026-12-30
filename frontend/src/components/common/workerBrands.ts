import type {
  WORKER_CUSTOM_ICONS,
  WORKER_OS_ICON_DARWIN,
  WORKER_OS_ICON_LINUX,
  WORKER_OS_ICON_WINDOWS,
} from '~/generated/contracts/worker-appearance'

type BrandId = Exclude<
  typeof WORKER_CUSTOM_ICONS[number],
  typeof WORKER_OS_ICON_DARWIN | typeof WORKER_OS_ICON_LINUX | typeof WORKER_OS_ICON_WINDOWS
>

interface WorkerBrand {
  label: string
  aliases: string
  suggested?: boolean
  load: () => Promise<{ default: string }>
}

// Draw each mark on the same 24-unit grid as the OS icons. SvgIconFrame sets the stroke.
export const workerBrands = {
  'os:ubuntu': {
    suggested: true,
    label: 'Ubuntu',
    aliases: 'linux distro distribution canonical',
    load: () => import('./workerBrands/worker-brand-ubuntu'),
  },
  'os:debian': {
    suggested: true,
    label: 'Debian',
    aliases: 'linux distro distribution',
    load: () => import('./workerBrands/worker-brand-debian'),
  },
  'os:fedora': {
    suggested: true,
    label: 'Fedora',
    aliases: 'linux distro distribution',
    load: () => import('./workerBrands/worker-brand-fedora'),
  },
  'os:arch-linux': {
    suggested: true,
    label: 'Arch Linux',
    aliases: 'linux distro distribution archlinux',
    load: () => import('./workerBrands/worker-brand-arch-linux'),
  },
  'os:alpine-linux': {
    label: 'Alpine Linux',
    aliases: 'linux distro distribution alpinelinux',
    load: () => import('./workerBrands/worker-brand-alpine-linux'),
  },
  'os:linux-mint': {
    label: 'Linux Mint',
    aliases: 'linux distro distribution linuxmint',
    load: () => import('./workerBrands/worker-brand-linux-mint'),
  },
  'os:nixos': {
    label: 'NixOS',
    aliases: 'linux distro distribution nix os',
    load: () => import('./workerBrands/worker-brand-nixos'),
  },
  'os:red-hat': {
    suggested: true,
    label: 'Red Hat Enterprise Linux',
    aliases: 'linux distro distribution redhat rhel',
    load: () => import('./workerBrands/worker-brand-red-hat'),
  },
  'os:rocky-linux': {
    label: 'Rocky Linux',
    aliases: 'linux distro distribution rockylinux',
    load: () => import('./workerBrands/worker-brand-rocky-linux'),
  },
  'os:opensuse': {
    label: 'openSUSE',
    aliases: 'linux distro distribution open suse leap tumbleweed',
    load: () => import('./workerBrands/worker-brand-opensuse'),
  },
  'os:gentoo': {
    label: 'Gentoo',
    aliases: 'linux distro distribution',
    load: () => import('./workerBrands/worker-brand-gentoo'),
  },
  'os:manjaro': {
    label: 'Manjaro',
    aliases: 'linux distro distribution',
    load: () => import('./workerBrands/worker-brand-manjaro'),
  },
  'os:pop-os': {
    label: 'Pop!_OS',
    aliases: 'linux distro distribution popos pop os system76',
    load: () => import('./workerBrands/worker-brand-pop-os'),
  },
  'os:raspberry-pi': {
    suggested: true,
    label: 'Raspberry Pi',
    aliases: 'linux distro distribution raspbian raspberrypi rpi sbc os',
    load: () => import('./workerBrands/worker-brand-raspberry-pi'),
  },
  'platform:docker': {
    suggested: true,
    label: 'Docker',
    aliases: 'container',
    load: () => import('./workerBrands/worker-brand-docker'),
  },
  'platform:kubernetes': {
    suggested: true,
    label: 'Kubernetes',
    aliases: 'k8s cluster',
    load: () => import('./workerBrands/worker-brand-kubernetes'),
  },
  'platform:proxmox': {
    label: 'Proxmox',
    aliases: 'pve virtualization hypervisor vm',
    load: () => import('./workerBrands/worker-brand-proxmox'),
  },
  'platform:aws': {
    label: 'Amazon Web Services',
    aliases: 'ec2 cloud',
    load: () => import('./workerBrands/worker-brand-aws'),
  },
  'platform:azure': {
    label: 'Microsoft Azure',
    aliases: 'microsoft azure cloud',
    load: () => import('./workerBrands/worker-brand-azure'),
  },
  'platform:google-cloud': {
    label: 'Google Cloud',
    aliases: 'gcp gce googlecloud compute engine',
    load: () => import('./workerBrands/worker-brand-google-cloud'),
  },
  'platform:digitalocean': {
    label: 'DigitalOcean',
    aliases: 'digital ocean droplet vps',
    load: () => import('./workerBrands/worker-brand-digitalocean'),
  },
} satisfies Record<BrandId, WorkerBrand>
