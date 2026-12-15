// Presentation of where a user message came from (Web Console, Telegram,
// a QQ group, a scheduled task, ...), shown above the user bubble.

import {
  Clock,
  ListTodo,
  MessageCircle,
  Send,
  Settings,
  Terminal,
  User,
  Users,
  type LucideIcon,
} from 'lucide-react'
import type { ChatMessage, MessageSource } from '@/types'

/** Origin of messages typed in this Web Console. */
export const WEB_ORIGIN = 'desktop'

/** Consecutive same-source user messages closer than this share one header. */
const HEADER_GROUP_MS = 5 * 60 * 1000

export interface SourceLayout {
  /** Label Web messages only once the conversation also has other origins. */
  showWebLabel: boolean
  /** User messages whose header is folded into the previous message's. */
  collapsed: Set<string>
}

function sourceKey(source?: MessageSource): string {
  if (!source) return ''
  return [source.origin, source.chat_kind, source.chat_title, source.sender_name].join('\u0000')
}

function closeInTime(a: string, b: string): boolean {
  const ta = Date.parse(a)
  const tb = Date.parse(b)
  return Number.isFinite(ta) && Number.isFinite(tb) && Math.abs(tb - ta) < HEADER_GROUP_MS
}

export function sourceLayout(messages: ChatMessage[]): SourceLayout {
  const collapsed = new Set<string>()
  let showWebLabel = false
  let previous: ChatMessage | undefined
  for (const message of messages) {
    if (message.role === 'user') {
      if (message.source && message.source.origin !== WEB_ORIGIN) showWebLabel = true
      if (
        previous?.role === 'user' &&
        sourceKey(previous.source) === sourceKey(message.source) &&
        closeInTime(previous.timestamp, message.timestamp)
      ) {
        collapsed.add(message.id)
      }
    }
    previous = message
  }
  return { showWebLabel, collapsed }
}

type Translate = (key: string, variables?: Record<string, string | number>) => string

function originName(t: Translate, origin: string): string {
  const key = `chat.source.origin.${origin}`
  const name = t(key)
  return name === key ? origin : name
}

export interface SourceDisplay {
  /** Sender display name; absent when the platform gives none (QQ groups). */
  sender?: string
  /** Channel label such as "Telegram group “Team”"; absent for unlabelled Web input. */
  label?: string
  /** Icon for the label and the avatar. */
  icon: LucideIcon
}

export function describeSource(
  t: Translate,
  source: MessageSource | undefined,
  showWebLabel: boolean
): SourceDisplay {
  if (!source || (source.origin === WEB_ORIGIN && !showWebLabel)) {
    return { sender: t('chat.source.you'), icon: User }
  }
  const name = originName(t, source.origin)
  // Errand turns are written by the Runner, not by the owner; the ones
  // carrying the Dispatcher's answer are shown as the Dispatcher's.
  if (source.origin === 'errand') {
    const sender = source.sender_name === 'Dispatcher' ? t('errands.actor.dispatcher') : name
    return { sender, icon: ListTodo }
  }
  const shared = source.chat_kind === 'group' || source.chat_kind === 'channel'
  let label = name
  if (shared) {
    const kind = source.chat_kind === 'group' ? 'group' : 'channel'
    label = source.chat_title
      ? t(`chat.source.${kind}Titled`, { channel: name, title: source.chat_title })
      : t(`chat.source.${kind}`, { channel: name })
  }
  // In a shared chat the sender is unknown without a name; in a direct chat
  // (or Web) it is the owner.
  const sender = source.sender_name || (shared ? undefined : t('chat.source.you'))
  return { sender, label, icon: sourceIcon(source) }
}

function sourceIcon(source: MessageSource): LucideIcon {
  if (source.chat_kind === 'group' || source.chat_kind === 'channel') return Users
  switch (source.origin) {
    case WEB_ORIGIN:
      return User
    case 'api':
      return Terminal
    case 'cron':
      return Clock
    case 'errand':
      return ListTodo
    case 'system':
      return Settings
    case 'telegram':
      return Send
    default:
      return MessageCircle
  }
}
