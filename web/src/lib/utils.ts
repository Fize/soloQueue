import { clsx, type ClassValue } from 'clsx'
import { twMerge } from 'tailwind-merge'

export function cn(...inputs: ClassValue[]) {
  return twMerge(clsx(inputs))
}

// Project paths cross the browser/backend boundary in two equivalent forms:
// configured projects may keep a leading "~/", while the backend persists an
// expanded absolute work directory. Compare their home-relative forms so a
// restored session remains associated with its configured project.
export function pathsMatch(a: string, b: string): boolean {
  if (a === b) return true
  if (!a || !b) return false

  const normalize = (path: string) =>
    path
      .replace(/\\/g, '/')
      .replace(/\/+$/, '')
      .replace(/^~(?=\/|$)/, '')
      .replace(/^\/Users\/[^/]+(?=\/|$)/, '')
      .replace(/^\/home\/[^/]+(?=\/|$)/, '')

  return normalize(a) === normalize(b)
}

function extractPropertyFromPartialJson(jsonStr: string, propName: string): string | null {
  const regex = new RegExp(`"${propName}"\\s*:\\s*"([^"\\\\]*(?:\\\\.[^"\\\\]*)*)"`)
  const match = jsonStr.match(regex)
  if (match && match[1]) {
    try {
      return JSON.parse(`"${match[1]}"`)
    } catch {
      return match[1]
    }
  }
  return null
}

export function getToolCallSummary(name: string, argsStr: string): string {
  if (!argsStr) return ''
  try {
    const args = JSON.parse(argsStr)

    // Check specific tool names first
    switch (name) {
      case 'Bash':
        return args.command || ''
      case 'Read':
      case 'Write':
      case 'Edit':
      case 'MultiEdit':
      case 'SendFile':
        return args.path || args.TargetFile || ''
      case 'MultiWrite':
        if (args.files && Array.isArray(args.files)) {
          return args.files
            .map((f: { path?: string; TargetFile?: string }) => f.path || f.TargetFile || '')
            .filter(Boolean)
            .join(', ')
        }
        return args.path || ''
      case 'Grep':
        return `${args.query || ''} in ${args.path || args.SearchPath || ''}`
      case 'Glob':
        return args.pattern || args.SearchPath || ''
      case 'WebFetch':
        return args.url || ''
      case 'ImageTool':
        return args.prompt || ''
      case 'inspect_agent':
        return args.agent_id || args.name || ''
      case 'KGIndex':
        return `entities/relations`
      case 'MemoryTimeline':
        return `${args.start_date || args.From || ''} to ${args.end_date || args.To || ''}`
      case 'RecallEntity':
        return args.entity || ''
      case 'RecallMemory':
        return args.query || ''
      case 'Remember':
        return args.content || ''
      case 'create_cron_job':
        return args.instruction || args.Prompt || ''
      case 'WebSearch':
        return args.query || ''
      case 'ConnectEntities':
        return `${args.source || ''} -> ${args.target || ''}`
      case 'Skill': {
        const skillName = args.skill || ''
        const skillArgs = args.args || ''
        return skillName + (skillArgs ? ` (${skillArgs})` : '')
      }
    }

    // LSP tools custom handler
    if (name.startsWith('lsp__')) {
      const file = args.file || args.uri || ''
      const query = args.query || ''
      if (file) {
        return file.substring(file.lastIndexOf('/') + 1)
      }
      return query || ''
    }

    // General fallback
    if (args && typeof args === 'object') {
      const keys = [
        'command',
        'path',
        'TargetFile',
        'SearchPath',
        'query',
        'url',
        'pattern',
        'prompt',
        'entity',
        'source',
        'text',
      ]
      for (const key of keys) {
        if (typeof args[key] === 'string' && args[key]) {
          return args[key]
        }
      }
    }
  } catch {
    // regex fallback for partial json
    const keysToCheck =
      name === 'Bash'
        ? ['command']
        : name === 'Skill'
          ? ['skill', 'args']
          : ['Read', 'Write', 'Edit', 'MultiEdit', 'SendFile'].includes(name) || name.startsWith('lsp__')
            ? ['path', 'TargetFile', 'file', 'uri']
            : name === 'Grep'
              ? ['query', 'path', 'SearchPath']
              : name === 'Glob'
                ? ['pattern', 'SearchPath']
                : name === 'WebFetch'
                  ? ['url']
                  : name === 'ImageTool'
                    ? ['prompt']
                    : ['WebSearch', 'RecallMemory'].includes(name)
                      ? ['query']
                      : [
                          'command',
                          'path',
                          'TargetFile',
                          'SearchPath',
                          'query',
                          'url',
                          'pattern',
                          'prompt',
                          'entity',
                          'source',
                          'text',
                          'skill',
                        ]

    let foundSkill = ''
    let foundArgs = ''

    for (const key of keysToCheck) {
      const val = extractPropertyFromPartialJson(argsStr, key)
      if (val) {
        if (name === 'Skill') {
          if (key === 'skill') foundSkill = val
          if (key === 'args') foundArgs = val
          continue
        }
        if (name === 'Grep' && key === 'query') {
          const pathVal =
            extractPropertyFromPartialJson(argsStr, 'path') ||
            extractPropertyFromPartialJson(argsStr, 'SearchPath') ||
            ''
          return `${val} in ${pathVal}`
        }
        if (name.startsWith('lsp__') && (key === 'file' || key === 'uri' || key === 'path')) {
          return val.substring(val.lastIndexOf('/') + 1)
        }
        return val
      }
    }
    if (name === 'Skill' && foundSkill) {
      return foundSkill + (foundArgs ? ` (${foundArgs})` : '')
    }
  }
  return ''
}

export type ToolSource = 'builtin' | 'lsp' | 'mcp' | 'skill'

export function getToolSource(name: string): ToolSource {
  if (name.startsWith('lsp__')) return 'lsp'
  if (name.startsWith('mcp__')) return 'mcp'
  if (name === 'Skill') return 'skill'
  return 'builtin'
}

export function formatToolCallHeader(name: string, argsStr: string): string {
  const source = getToolSource(name)
  const summary = getToolCallSummary(name, argsStr)

  if (source === 'skill') return summary

  if (source === 'mcp') {
    const [server = '', ...tool] = name.split('__').slice(1)
    const displayName = `${server}/${tool.join('__')}`
    return summary ? `${displayName}   ${summary}` : displayName
  }

  const displayName = source === 'lsp' ? name.slice('lsp__'.length) : name
  return summary ? `${displayName}   ${summary}` : displayName
}

function knownVendorColorVar(name: string): string | undefined {
  const lower = name.toLowerCase()
  if (lower.includes('deepseek')) return 'var(--color-model-deepseek)'
  if (lower.includes('glm')) return 'var(--color-model-glm)'
  if (lower.includes('minimax')) return 'var(--color-model-minimax)'
  if (lower.includes('kimi')) return 'var(--color-model-kimi)'
  return undefined
}

export function getModelColorVar(modelName?: string): string {
  if (!modelName) return 'var(--color-primary)'
  return knownVendorColorVar(modelName) ?? 'var(--color-primary)'
}

const PROVIDER_PALETTE_SIZE = 8

/**
 * Stable identity color for a provider id. A known vendor keeps its model
 * color; any other id hashes onto the provider palette, so user-named
 * providers (`my-proxy`) are still told apart.
 */
export function getProviderColorVar(providerId?: string): string {
  if (!providerId) return 'var(--color-primary)'
  const known = knownVendorColorVar(providerId)
  if (known) return known
  let hash = 0
  for (let i = 0; i < providerId.length; i++) hash = (hash * 31 + providerId.charCodeAt(i)) | 0
  return `var(--color-provider-${(Math.abs(hash) % PROVIDER_PALETTE_SIZE) + 1})`
}
