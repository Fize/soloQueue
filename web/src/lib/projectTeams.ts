import type { ChatSession, Project } from '@/types'
import { listL2Groups, listProjects } from '@/lib/api'
import { pathsMatch } from '@/lib/utils'

// Teams are not bound to projects: every team can work in every project.
// `groupNames` is the list of teams that can currently run a conversation
// (GET /api/session/groups); a session whose team is not in it is history.

/**
 * The team a new chat in `projectPath` starts with: the team of the most
 * recent session in that project while it still exists, otherwise the first
 * available team. `sessions` must be in activity order (most recent first),
 * which is the order the chat store keeps.
 */
export function defaultTeamForProject(
  projectPath: string,
  groupNames: string[],
  sessions: ChatSession[]
): string | undefined {
  if (groupNames.length === 0) return undefined
  for (const s of sessions) {
    if (s.draft || s.type !== 'l2' || !s.group) continue
    if (projectPath) {
      if (!s.project_path || !pathsMatch(s.project_path, projectPath)) continue
    } else if (s.project_id || s.project_path) continue
    if (groupNames.includes(s.group)) return s.group
  }
  return groupNames[0]
}

/** Path of the known project used most recently, or '' when none was. */
export function lastUsedProjectPath(sessions: ChatSession[], projects: Project[]): string {
  for (const s of sessions) {
    if (s.draft || s.type !== 'l2' || !s.project_path) continue
    const proj = projects.find((p) => pathsMatch(p.path, s.project_path!))
    if (proj) return proj.path
  }
  return ''
}

/** True when the session's team can no longer run a conversation. */
export function isRetiredTeam(group: string | undefined, groupNames: string[]): boolean {
  if (!group) return false
  const key = group.toLowerCase()
  return !groupNames.some((g) => g.toLowerCase() === key)
}

export interface NewChatContext {
  group: string
  projectPath: string
  /** Registered project at projectPath, when there is one. */
  projectId?: string
}

/**
 * Resolves where a new chat opens without asking the user: the preferred
 * project (the one in view) or else the most recently used one, with that
 * project's default team. Returns null when no team exists at all.
 */
export function resolveNewChatContext(
  preferredPath: string | null,
  sessions: ChatSession[],
  groupNames: string[],
  projects: Project[]
): NewChatContext | null {
  if (groupNames.length === 0) return null
  const known = (path: string) => !!path && projects.some((p) => pathsMatch(p.path, path))
  // null explicitly requests a projectless chat. An empty string allows fallback.
  const projectPath = preferredPath === null ? '' : [preferredPath, lastUsedProjectPath(sessions, projects)].find(known) ?? ''
  return {
    group: defaultTeamForProject(projectPath, groupNames, sessions) ?? groupNames[0],
    projectPath,
    projectId: projectPath ? projects.find((p) => pathsMatch(p.path, projectPath))?.id : undefined,
  }
}

/** Fetches the team/project lists and resolves a new chat's context. */
export async function fetchNewChatContext(
  preferredPath: string | null,
  sessions: ChatSession[]
): Promise<NewChatContext | null> {
  const [groupNames, projects] = await Promise.all([listL2Groups(), listProjects()])
  return resolveNewChatContext(preferredPath, sessions, groupNames, projects)
}
