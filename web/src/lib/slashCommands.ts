import { listSlashCommands, type SlashCommandInfo } from '@/lib/api'

// The backend registry (internal/slashcmd) is the source of truth. This
// fallback only covers the moments before /api/commands has answered.
const FALLBACK: SlashCommandInfo[] = [
  { name: 'help', aliases: ['?'], usage: '/help', summary: 'View available commands' },
  { name: 'cancel', usage: '/cancel [<number>… | <id>… | all]', summary: 'List running tasks, or cancel the ones you name' },
  { name: 'clear', usage: '/clear', summary: 'Clear dialogue history' },
  { name: 'compact', usage: '/compact', summary: 'Compact context window (no memory save)' },
  { name: 'model', usage: '/model [show | auto | <provider:model> [effort]] [--yes]', summary: "View or switch this session's model" },
  { name: 'init', usage: '/init', summary: 'Create/update AGENTS.md in the project directory' },
  { name: 'version', usage: '/version', summary: 'View version number' },
]

let commands: SlashCommandInfo[] = FALLBACK
let loading: Promise<SlashCommandInfo[]> | null = null

export function getSlashCommands(): SlashCommandInfo[] {
  return commands
}

/** Loads the Web Console's enabled commands once; later calls reuse it. */
export function loadSlashCommands(): Promise<SlashCommandInfo[]> {
  if (!loading) {
    loading = Promise.resolve()
      .then(() => listSlashCommands('web'))
      .then((list) => {
        if (Array.isArray(list) && list.length > 0) commands = list
        return commands
      })
      .catch(() => {
        loading = null
        return commands
      })
  }
  return loading
}

function lookup(name: string, list: SlashCommandInfo[]): SlashCommandInfo | undefined {
  const n = name.toLowerCase()
  return list.find((c) => c.name === n || c.aliases?.includes(n))
}

/**
 * Mirrors the backend interception rules: a single-line message whose first
 * token is a registered command. `//name` is the escape form and is not a
 * command. Messages with attachments are never commands (callers check).
 */
export function slashCommandName(prompt: string, list: SlashCommandInfo[] = commands): string | null {
  const trimmed = prompt.trim()
  if (!trimmed.startsWith('/') || trimmed.startsWith('//') || /[\r\n]/.test(trimmed)) return null
  const name = trimmed.slice(1).split(/[ \t]/, 1)[0]
  if (!name) return null
  return lookup(name, list)?.name ?? null
}

export function isSlashCommandName(word: string, list: SlashCommandInfo[] = commands): boolean {
  return lookup(word, list) !== undefined
}
