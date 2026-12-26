import type { LucideIcon } from 'lucide-solid'
import type { LevelKind } from './levelKeys'
import Book from 'lucide-solid/icons/book'
import Layers from 'lucide-solid/icons/layers'
import Sparkle from 'lucide-solid/icons/sparkle'
import User from 'lucide-solid/icons/user'

export const LEVEL_ICONS: Record<LevelKind, LucideIcon> = {
  user: User,
  repository: Book,
  workspace: Layers,
  role: Sparkle,
}
