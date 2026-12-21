import { describe, expect, it } from 'vitest'
import {
  collectDelegations,
  delegationTargetName,
  findDelegationStream,
  formatDuration,
  formatElapsed,
  sortDelegations,
} from './delegations'
import type { AgentStreamState, ChatMessage, ChatSegment } from '@/types'

function call(callId: string, name: string, args: object, extra: Partial<Extract<ChatSegment, { type: 'tool_call' }>> = {}): ChatSegment {
  return { type: 'tool_call', callId, name, args: JSON.stringify(args), done: false, ...extra }
}

function assistant(id: string, segments: ChatSegment[], requestId = `req_${id}`): ChatMessage {
  return { id, role: 'assistant', requestId, segments, timestamp: '' }
}

function user(id: string): ChatMessage {
  return { id, role: 'user', segments: [{ type: 'content', text: 'hi' }], timestamp: '' }
}

describe('collectDelegations', () => {
  it('lists delegations in order, marks the current turn, and numbers repeated targets', () => {
    const entries = collectDelegations([
      user('u1'),
      assistant('a1', [
        { type: 'content', text: 'on it' },
        call('c1', 'delegate_coder', { task: 'write auth' }, { done: true, durationMs: 2300, dispatchId: 'd1' }),
        call('c2', 'read_file', {}),
      ]),
      user('u2'),
      assistant('a2', [
        call('c3', 'delegate', { target: 'coder', task: 'fix tests' }),
        call('c4', 'request_team_help', { team_name: 'design_team', task: 'icons' }, { done: true, error: 'boom' }),
        call('c5', 'delegate_coder', { task: 'stop' }, { done: true, error: 'Cancelled by user' }),
      ]),
    ])

    expect(entries.map((entry) => [entry.key, entry.label, entry.status, entry.currentTurn])).toEqual([
      ['d1', 'coder', 'done', false],
      ['c3', 'coder #2', 'running', true],
      ['c4', 'design team', 'failed', true],
      ['c5', 'coder #3', 'cancelled', true],
    ])
    expect(entries[0]).toMatchObject({ task: 'write auth', requestId: 'req_a1', messageId: 'a1', durationMs: 2300 })
  })

  it('treats a transcript with no user message as one turn and ignores duplicate calls', () => {
    const segment = call('c1', 'delegate_x', { task: 't' })
    const entries = collectDelegations([assistant('a1', [segment]), assistant('a2', [segment])])
    expect(entries).toHaveLength(1)
    expect(entries[0].currentTurn).toBe(true)
  })
})

describe('delegationTargetName', () => {
  it('reads the target from the tool name, the arguments, or an already resolved name', () => {
    expect(delegationTargetName('delegate_code_reviewer', '{}')).toBe('code reviewer')
    expect(delegationTargetName('delegate', '{"target":"qa_team"}')).toBe('qa team')
    expect(delegationTargetName('delegate', '{"target":"broken"')).toBe('broken')
    expect(delegationTargetName('editor', '{"target":"other"}')).toBe('editor')
  })
})

describe('sortDelegations', () => {
  it('puts running agents first in start order, then failures, then finished ones newest first', () => {
    const base = collectDelegations([
      assistant('a', [
        call('done1', 'delegate_a', {}, { done: true }),
        call('run1', 'delegate_b', {}),
        call('fail1', 'delegate_c', {}, { done: true, error: 'x' }),
        call('done2', 'delegate_d', {}, { done: true }),
        call('run2', 'delegate_e', {}),
      ]),
    ])
    expect(sortDelegations(base).map((entry) => entry.key)).toEqual(['run1', 'run2', 'fail1', 'done2', 'done1'])
  })
})

describe('findDelegationStream', () => {
  const stream = (id: string, extra: Partial<AgentStreamState>): AgentStreamState => ({
    agent_id: id,
    processing: true,
    segments: [],
    iteration: 0,
    ...extra,
  })

  it('prefers the dispatch and otherwise matches the agent within the request', () => {
    const streams = {
      a: stream('inst_1', { request_id: 'r1', dispatch_id: 'd1', started_at: '2026-12-21T00:00:00Z' }),
      b: stream('inst_2', { request_id: 'r1' }),
    }
    expect(findDelegationStream({ dispatchId: 'd1' }, streams)).toBe(streams.a)
    expect(findDelegationStream({ agentInstanceId: 'inst_2', requestId: 'r1' }, streams)).toBe(streams.b)
    expect(findDelegationStream({ dispatchId: 'd9', agentInstanceId: 'inst_1', requestId: 'r1' }, streams)).toBeUndefined()
    expect(findDelegationStream({ agentInstanceId: 'inst_2', requestId: 'r1' }, undefined)).toBeUndefined()
  })
})

it('formats live timers and finished durations', () => {
  expect(formatElapsed(72_400)).toBe('1:12')
  expect(formatElapsed(-5)).toBe('0:00')
  expect(formatDuration(2300)).toBe('2.3s')
})
