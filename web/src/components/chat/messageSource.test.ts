import { describe, expect, it } from 'vitest'
import { Clock, ListTodo, Send, User, Users } from 'lucide-react'
import { translate } from '@/lib/i18n'
import type { ChatMessage, MessageSource } from '@/types'
import { describeSource, sourceLayout } from './messageSource'

const zh = (key: string, variables?: Record<string, string | number>) =>
  translate('zh', key, variables)

const user = (id: string, timestamp: string, source?: MessageSource): ChatMessage => ({
  id,
  role: 'user',
  segments: [{ type: 'content', text: id }],
  timestamp,
  source,
})

describe('describeSource', () => {
  it('describes a titled Telegram group with its sender', () => {
    const d = describeSource(
      zh,
      { origin: 'telegram', chat_kind: 'group', chat_title: '产品讨论', sender_name: 'Alice' },
      false
    )
    expect(d).toEqual({ sender: 'Alice', label: 'Telegram 群「产品讨论」', icon: Users })
  })

  it('shows errand turns as written by the errand, not the owner', () => {
    expect(describeSource(zh, { origin: 'errand', sender_name: 'Errand' }, true)).toEqual({
      sender: '差事',
      icon: ListTodo,
    })
  })

  it('shows the dispatcher as the sender of its answers', () => {
    expect(describeSource(zh, { origin: 'errand', sender_name: 'Dispatcher' }, true)).toEqual({
      sender: '调度员',
      icon: ListTodo,
    })
  })

  it('omits an unknown sender in a group but not in a direct chat', () => {
    expect(describeSource(zh, { origin: 'qq', chat_kind: 'group' }, false)).toEqual({
      sender: undefined,
      label: 'QQ 群',
      icon: Users,
    })
    expect(describeSource(zh, { origin: 'telegram', chat_kind: 'direct' }, false)).toEqual({
      sender: '我',
      label: 'Telegram',
      icon: Send,
    })
  })

  it('labels Web only when asked, and keeps legacy rows plain', () => {
    expect(describeSource(zh, { origin: 'desktop' }, false)).toEqual({ sender: '我', icon: User })
    expect(describeSource(zh, { origin: 'desktop' }, true).label).toBe('Web')
    expect(describeSource(zh, undefined, true)).toEqual({ sender: '我', icon: User })
    expect(describeSource(zh, { origin: 'cron' }, false)).toMatchObject({
      label: '定时任务',
      icon: Clock,
    })
  })

  it('falls back to the raw origin for an unknown channel', () => {
    expect(describeSource(zh, { origin: 'matrix' }, false).label).toBe('matrix')
  })
})

describe('sourceLayout', () => {
  const tg: MessageSource = {
    origin: 'telegram',
    chat_kind: 'group',
    chat_title: 'Team',
    sender_name: 'Alice',
  }

  it('labels Web only once another origin appears', () => {
    expect(
      sourceLayout([user('a', '2026-12-03T06:00:00Z', { origin: 'desktop' })]).showWebLabel
    ).toBe(false)
    expect(
      sourceLayout([
        user('a', '2026-12-03T06:00:00Z', { origin: 'desktop' }),
        user('b', '2026-12-03T06:01:00Z', tg),
      ]).showWebLabel
    ).toBe(true)
  })

  it('folds consecutive same-source messages within five minutes', () => {
    const reply: ChatMessage = {
      id: 'reply',
      role: 'assistant',
      segments: [],
      timestamp: '2026-12-03T06:02:00Z',
    }
    const { collapsed } = sourceLayout([
      user('a', '2026-12-03T06:00:00Z', tg),
      user('b', '2026-12-03T06:01:00Z', tg),
      user('c', '2026-12-03T06:07:00Z', tg),
      user('d', '2026-12-03T06:07:30Z', { ...tg, sender_name: 'Bob' }),
      reply,
      user('e', '2026-12-03T06:08:00Z', { ...tg, sender_name: 'Bob' }),
    ])
    expect([...collapsed]).toEqual(['b'])
  })
})
