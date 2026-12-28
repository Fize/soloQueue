import { useState, useEffect } from 'react'
import { useMCPConfigStore } from '@/stores/mcpConfigStore'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Switch } from '@/components/ui/switch'
import { Select } from '@/components/ui/select'
import { Button } from '@/components/ui/button'
import { useTranslation } from '@/lib/i18n'
import { toast } from 'sonner'
import { Save, Plus, Trash2, ChevronDown, ChevronRight } from 'lucide-react'
import type { MCPServerConfig, MCPConfig } from '@/types'

function emptyServer(): MCPServerConfig {
  return { name: '', command: '', args: [], url: '', transport: 'stdio', enabled: true }
}

function fromWire(cfg: MCPConfig): MCPServerConfig[] {
  return Object.entries(cfg.mcpServers ?? {}).map(([name, s]) => ({
    name,
    command: s.command ?? '',
    args: s.args ?? [],
    env: s.env,
    url: s.url ?? '',
    headers: s.headers,
    transport: s.transport || (s.url ? 'http' : 'stdio'),
    enabled: s.enabled ?? true,
  }))
}

function toWire(servers: MCPServerConfig[]): MCPConfig {
  const mcpServers: MCPConfig['mcpServers'] = {}
  for (const s of servers) {
    const { name, ...rest } = s
    if (rest.transport === 'http') {
      mcpServers[name] = {
        url: rest.url,
        headers: rest.headers,
        transport: rest.transport,
        enabled: rest.enabled,
      }
      continue
    }
    mcpServers[name] = {
      command: rest.command,
      args: rest.args,
      env: rest.env,
      transport: rest.transport,
      enabled: rest.enabled,
    }
  }
  return { mcpServers }
}

function RecordEditor({
  label,
  pairs,
  onChange,
  addLabel,
  secret,
}: {
  label: string
  pairs: Record<string, string> | undefined
  onChange: (next: Record<string, string> | undefined) => void
  addLabel: string
  secret?: boolean
}) {
  const entries = Object.entries(pairs ?? {})
  const rename = (from: string, to: string) => {
    const next: Record<string, string> = {}
    for (const [k, v] of entries) next[k === from ? to : k] = v
    onChange(next)
  }
  const drop = (key: string) => {
    const next = { ...(pairs ?? {}) }
    delete next[key]
    onChange(Object.keys(next).length ? next : undefined)
  }
  return (
    <div className="flex flex-col gap-1.5">
      <Label>{label}</Label>
      <div className="space-y-1 mb-1">
        {entries.map(([key, value]) => (
          <div key={key} className="flex gap-2 items-center">
            <Input
              value={key}
              onChange={(e) => rename(key, e.target.value)}
              placeholder="KEY"
              className="flex-1"
            />
            <Input
              value={value}
              type={secret ? 'password' : 'text'}
              onChange={(e) => onChange({ ...(pairs ?? {}), [key]: e.target.value })}
              placeholder="VALUE"
              className="flex-1"
            />
            <Button size="sm" variant="outline" onClick={() => drop(key)}>
              <Trash2 className="h-3 w-3" />
            </Button>
          </div>
        ))}
      </div>
      <Button size="sm" variant="outline" onClick={() => onChange({ ...(pairs ?? {}), '': '' })}>
        <Plus className="mr-1 h-3 w-3" /> {addLabel}
      </Button>
    </div>
  )
}

export function MCPTab() {
  const { t } = useTranslation()
  const config = useMCPConfigStore((state) => state.config)
  const fetchConfig = useMCPConfigStore((state) => state.fetch)
  const save = useMCPConfigStore((state) => state.save)
  const saving = useMCPConfigStore((state) => state.saving)
  const [localOverride, setLocal] = useState<MCPServerConfig[] | null>(null)
  const [expanded, setExpanded] = useState<Record<number, boolean>>({})

  useEffect(() => {
    fetchConfig()
  }, [fetchConfig])

  const local = localOverride ?? (config ? fromWire(config) : null)

  if (!config || !local) {
    return <div className="text-sm text-muted-foreground">{t('mcp.loading')}</div>
  }

  const handleSave = async () => {
    try {
      await save(toWire(local))
      toast.success(t('mcp.saved'))
    } catch (err) {
      toast.error(err instanceof Error ? err.message : t('mcp.saveFailed'))
    }
  }

  const toggleExpand = (i: number) => {
    setExpanded((prev) => ({ ...prev, [i]: !prev[i] }))
  }

  const updateLocal = (transform: (servers: MCPServerConfig[]) => MCPServerConfig[]) => {
    setLocal((prev) => transform(prev ?? local))
  }

  const update = (i: number, patch: Partial<MCPServerConfig>) => {
    updateLocal((servers) => servers.map((s, j) => (j === i ? { ...s, ...patch } : s)))
  }

  const remove = (i: number) => {
    updateLocal((servers) => servers.filter((_, j) => j !== i))
  }

  const add = () => {
    updateLocal((servers) => [...servers, emptyServer()])
    setExpanded((prev) => ({ ...prev, [local.length]: true }))
  }

  return (
    <div className="space-y-6">
      <div>
        <h2 className="text-sm font-bold text-foreground">{t('mcp.servers')}</h2>
        <p className="text-[10px] text-muted-foreground">{t('mcp.serversDesc')}</p>
      </div>

      {local.length === 0 && (
        <div className="text-sm text-muted-foreground py-8 text-center border rounded-lg">
          {t('mcp.noServersDesc')}
        </div>
      )}

      <div className="space-y-3">
        {local.map((srv, i) => {
          const open = expanded[i] ?? false
          return (
            <div key={i} className="border rounded-lg bg-card p-4 shadow-sm">
              <div className="flex items-center justify-between">
                <button
                  type="button"
                  onClick={() => toggleExpand(i)}
                  className="flex items-center gap-2 text-sm font-medium text-foreground hover:text-primary focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring/50 rounded"
                >
                  {open ? (
                    <ChevronDown className="h-4 w-4" />
                  ) : (
                    <ChevronRight className="h-4 w-4" />
                  )}
                  {srv.name || t('mcp.unnamedServer')}
                </button>
                <div className="flex items-center gap-3">
                  <Switch
                    checked={srv.enabled}
                    onCheckedChange={(v) => update(i, { enabled: v })}
                  />
                  <Button size="sm" variant="outline" onClick={() => remove(i)}>
                    <Trash2 className="h-3 w-3" />
                  </Button>
                </div>
              </div>

              {open && (
                <div className="mt-4 grid gap-4 border-t border-border pt-4">
                  <Input
                    label={t('mcp.name')}
                    value={srv.name}
                    onChange={(e) => update(i, { name: e.target.value })}
                    placeholder={t('mcp.namePlaceholder')}
                  />
                  <Select
                    label={t('mcp.transport')}
                    value={srv.transport === 'http' ? 'http' : 'stdio'}
                    onChange={(v) => update(i, { transport: v })}
                    options={[
                      { value: 'stdio', label: t('mcp.transportStdio') },
                      { value: 'http', label: t('mcp.transportHttp') },
                    ]}
                  />
                  {srv.transport === 'http' ? (
                    <>
                      <Input
                        label={t('mcp.url')}
                        value={srv.url}
                        onChange={(e) => update(i, { url: e.target.value })}
                        placeholder={t('mcp.urlPlaceholder')}
                      />
                      <RecordEditor
                        label={t('mcp.headers')}
                        pairs={srv.headers}
                        onChange={(headers) => update(i, { headers })}
                        addLabel={t('mcp.addHeader')}
                        secret
                      />
                    </>
                  ) : (
                    <>
                      <Input
                        label={t('mcp.command')}
                        value={srv.command}
                        onChange={(e) => update(i, { command: e.target.value })}
                        placeholder={t('mcp.commandPlaceholder')}
                      />
                      <div className="flex flex-col gap-1.5">
                        <Label>{t('mcp.args')}</Label>
                        <Input
                          value={srv.args.join(' ')}
                          onChange={(e) =>
                            update(i, { args: e.target.value.split(/\s+/).filter(Boolean) })
                          }
                          placeholder={t('mcp.argsPlaceholder')}
                        />
                        <span className="text-[10px] text-muted-foreground">
                          {t('mcp.argsHelp')}
                        </span>
                      </div>
                      <RecordEditor
                        label={t('mcp.envVars')}
                        pairs={srv.env}
                        onChange={(env) => update(i, { env })}
                        addLabel={t('mcp.addVariable')}
                      />
                    </>
                  )}
                </div>
              )}
            </div>
          )
        })}
      </div>

      <div className="flex items-center gap-3">
        <Button size="sm" variant="outline" onClick={add}>
          <Plus className="mr-1 h-3 w-3" /> {t('mcp.addServer')}
        </Button>
        <Button size="sm" onClick={handleSave} disabled={saving}>
          <Save className="mr-1 h-3 w-3" /> {saving ? t('mcp.saving') : t('mcp.save')}
        </Button>
      </div>
    </div>
  )
}
