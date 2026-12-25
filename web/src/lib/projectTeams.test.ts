import { describe, expect, it } from 'vitest'
import type { ChatSession, Project } from '@/types'
import {
  defaultTeamForProject,
  isRetiredTeam,
  lastUsedProjectPath,
  resolveNewChatContext,
} from './projectTeams'

const project = (id: string, path: string): Project => ({
  id,
  name: id,
  path,
  description: '',
  created_at: '',
  updated_at: '',
})

const session = (id: string, group: string, project_path = '', extra: Partial<ChatSession> = {}) =>
  ({ id, type: 'l2', name: id, group, project_path, ...extra }) as ChatSession

const app = project('app', '/work/app')
const site = project('site', '/work/site')
const projects = [app, site]

describe('projectTeams', () => {
  it('defaults to the team most recently used in the project', () => {
    const sessions = [
      session('s1', 'design', '/work/site'),
      session('s2', 'research', '/work/app'),
      session('s3', 'eng', '/work/app'),
    ]
    expect(defaultTeamForProject('/work/app', ['eng', 'research'], sessions)).toBe('research')
  })

  it('ignores placeholders and deleted teams, then falls back to the first team', () => {
    const sessions = [
      session('draft:x', 'research', '/work/app', { draft: true }),
      session('s1', 'retired', '/work/app'),
    ]
    expect(defaultTeamForProject('/work/app', ['eng', 'research'], sessions)).toBe('eng')
    expect(defaultTeamForProject('/work/app', [], sessions)).toBeUndefined()
  })

  it('keeps an explicitly projectless shortcut separate from recent projects', () => {
    const sessions = [
      session('project', 'eng', '/work/site'),
      session('old', 'retired'),
      session('loose', 'research'),
    ]
    expect(resolveNewChatContext(null, sessions, ['eng', 'research'], projects)).toEqual({
      group: 'research',
      projectPath: '',
    })
  })

  it('finds the last used known project', () => {
    const sessions = [
      session('s1', 'eng', ''),
      session('s2', 'eng', '/elsewhere'),
      session('s3', 'eng', '/work/site'),
    ]
    expect(lastUsedProjectPath(sessions, projects)).toBe('/work/site')
    expect(lastUsedProjectPath([], projects)).toBe('')
  })

  it('opens a new chat in the project in view, else the last used one', () => {
    const sessions = [session('s1', 'research', '/work/site')]
    expect(resolveNewChatContext('/work/app', sessions, ['eng', 'research'], projects)).toEqual({
      group: 'eng',
      projectPath: '/work/app',
      projectId: 'app',
    })
    expect(resolveNewChatContext('', sessions, ['eng', 'research'], projects)).toEqual({
      group: 'research',
      projectPath: '/work/site',
      projectId: 'site',
    })
  })

  it('falls back to the first team without a project, and to null without teams', () => {
    expect(resolveNewChatContext('', [], ['eng'], [])).toEqual({ group: 'eng', projectPath: '' })
    expect(resolveNewChatContext('', [], [], projects)).toBeNull()
  })

  it('treats a session whose team is gone as retired', () => {
    expect(isRetiredTeam('retired', ['eng'])).toBe(true)
    expect(isRetiredTeam('Eng', ['eng'])).toBe(false)
    expect(isRetiredTeam(undefined, [])).toBe(false)
  })
})
