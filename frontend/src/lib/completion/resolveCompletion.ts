import type { CompletionQueryArgs } from './controller'
import type { CompletionItem, CompletionSourceResult } from './types'
import { recordEntityUsage, resolveCharacterCompletions } from './sources/characterSource'
import { recordEmojiUsage, resolveEmojiCompletions } from './sources/emojiSource'
import { resolveMentionCompletions } from './sources/mentionSource'
import { resolveSettingOptions, resolveSkillCompletions } from './sources/skillSource'

export function resolveCompletion(args: CompletionQueryArgs): CompletionSourceResult | Promise<CompletionSourceResult> {
  switch (args.match.trigger) {
    case 'skill':
      return args.match.settingCommand
        ? resolveSettingOptions(args.match, args.target)
        : resolveSkillCompletions(args.match, args.target, args.signal)
    case 'mention':
      return resolveMentionCompletions(args.match, args.target, {
        category: args.category,
        publishPartial: args.publishPartial,
        signal: args.signal,
        ...(args.prioritizeDurableMentions !== undefined ? { prioritizeDurableMentions: args.prioritizeDurableMentions } : {}),
      })
    case 'emoji':
      return resolveEmojiCompletions(args.match, args.skinTone)
    case 'character':
      return resolveCharacterCompletions(args.match, args.signal)
  }
}

export function recordCompletionAccepted(item: CompletionItem): void {
  if (item.trigger === 'emoji') {
    const code = item.label.replace(/^:+|:+$/g, '')
    if (code)
      recordEmojiUsage(code)
  }
  else if (item.trigger === 'character' && item.label.startsWith('&') && item.label.endsWith(';')) {
    const name = item.label.slice(1, -1)
    if (name)
      recordEntityUsage(name)
  }
}
