import { useState, useMemo } from 'react'
import {
  Loader2,
  AlertCircle,
  ChevronRight,
  ChevronDown,
  Wrench,
  Braces,
  Plug,
  BookOpen,
  Image,
} from 'lucide-react'
import { useRuntimeStore } from '@/stores/runtimeStore'
import { getFileUrl } from '@/lib/api'
import { cn, formatToolCallHeader, getToolSource } from '@/lib/utils'
import { useTranslation } from '@/lib/i18n'
import type { ChatMessage } from '@/types'

const SOURCE_META = {
  builtin: {
    icon: Wrench,
    label: null,
    iconClass: 'text-muted-foreground/80',
    railClass: 'bg-transparent',
  },
  lsp: { icon: Braces, label: 'LSP', iconClass: 'text-tool-lsp', railClass: 'bg-tool-lsp' },
  mcp: { icon: Plug, label: 'MCP', iconClass: 'text-tool-mcp', railClass: 'bg-tool-mcp' },
  skill: {
    icon: BookOpen,
    label: 'SKILL',
    iconClass: 'text-tool-skill',
    railClass: 'bg-tool-skill',
  },
}

export function ToolCallSegment({
  segment,
  isUser,
  onUserInteraction,
}: {
  segment: Extract<ChatMessage['segments'][number], { type: 'tool_call' }>
  isUser?: boolean
  onUserInteraction?: () => void
}) {
  const { t } = useTranslation()
  const [expanded, setExpanded] = useState(false)
  const isDesignMode = useRuntimeStore((s) => s.isDesignMode)
  const compact = isDesignMode
  const running = !segment.done

  const source = getToolSource(segment.name)
  const meta = SOURCE_META[source]
  const isImageTool = segment.name === 'ImageTool' || segment.name === 'SendFile'
  const SourceIcon = isImageTool ? Image : meta.icon
  const railClass = isUser ? 'bg-transparent' : meta.railClass
  const sourceIconClass = isUser ? 'text-primary-foreground/70' : meta.iconClass

  return (
    <div
      className={`relative text-xs border rounded-xl overflow-hidden w-full border-border/60 bg-muted/20`}
    >
      <span
        aria-hidden
        className={cn('pointer-events-none absolute inset-y-0 left-0 w-0.5', railClass)}
      />
      <button
        onClick={() => {
          setExpanded(!expanded)
          onUserInteraction?.()
        }}
        className={`flex items-center gap-2 w-full ${compact ? 'px-2 py-1.5' : 'px-3 py-2'} transition-colors text-muted-foreground hover:text-foreground`}
      >
        <span className="flex size-3.5 shrink-0 items-center justify-center">
          {running ? (
            <Loader2
              className={`size-3.5 animate-spin ${isUser ? 'text-primary-foreground' : 'text-signal'}`}
            />
          ) : segment.error ? (
            <AlertCircle className="size-3.5 text-destructive" />
          ) : (
            <span className="size-1.5 rounded-full bg-muted-foreground/50" />
          )}
        </span>
        <span className="inline-flex shrink-0 items-center gap-1.5">
          <SourceIcon className={cn('size-3 shrink-0', sourceIconClass)} aria-hidden />
          {meta.label && (
            <span className="text-[10px] font-semibold uppercase leading-none tracking-[0.08em] text-muted-foreground">
              {meta.label}
            </span>
          )}
        </span>
        <span className="font-mono text-[11px] text-left truncate flex-1 min-w-0 whitespace-nowrap">
          {formatToolCallHeader(segment.name, segment.args).replace(/\r?\n/g, ' ')}
        </span>
        <div className="flex items-center gap-2 text-xs shrink-0 select-none">
          {segment.durationMs != null && (
            <span className={`tabular-nums text-[10px] text-muted-foreground/50`}>
              {(segment.durationMs / 1000).toFixed(1)}s
            </span>
          )}
          <span
            className={cn(
              'text-[10px] uppercase tracking-wider',
              segment.error ? 'text-destructive/80' : 'text-muted-foreground/40'
            )}
          >
            {running ? t('common.running') : segment.error ? t('common.failed') : t('common.done')}
          </span>
        </div>
        {expanded ? (
          <ChevronDown className="h-3.5 w-3.5 shrink-0 text-muted-foreground/60" />
        ) : (
          <ChevronRight className="h-3.5 w-3.5 shrink-0 text-muted-foreground/60" />
        )}
      </button>
      {expanded && (
        <div
          className={`${compact ? 'px-2 pb-1.5 pt-1.5' : 'px-3 pb-2 pt-2'} space-y-2 border-t border-border/30`}
        >
          {segment.args && (
            <div>
              <div
                className={`text-[10px] font-semibold uppercase tracking-wider mb-1 text-muted-foreground/50`}
              >
                {t('common.arguments')}
              </div>
              <pre
                className={`text-[11px] leading-relaxed whitespace-pre-wrap overflow-x-auto rounded-lg p-2 max-h-[150px] overflow-y-auto font-mono bg-muted/40`}
              >
                {tryPrettify(segment.args)}
              </pre>
            </div>
          )}
          {(segment.result || segment.error) && (
            <div>
              <div
                className={`text-[10px] font-semibold uppercase tracking-wider mb-1 text-muted-foreground/50`}
              >
                {segment.error ? t('common.error') : t('common.result')}
              </div>
              <pre
                className={`text-[11px] leading-relaxed whitespace-pre-wrap overflow-x-auto rounded-lg p-2 max-h-[250px] overflow-y-auto font-mono ${
                  segment.error ? 'bg-destructive/5 text-destructive/90' : 'bg-muted/40'
                }`}
              >
                {segment.name === 'Bash' && segment.error && segment.result?.startsWith('{')
                  ? `${segment.error}\n${segment.result}`
                  : segment.error || segment.result}
              </pre>
            </div>
          )}
          {!segment.error &&
            segment.result &&
            (segment.name === 'ImageTool' || segment.name === 'SendFile') && (
              <ImageResultPreviews
                result={segment.result}
                toolName={segment.name}
                isUser={isUser}
              />
            )}
        </div>
      )}
    </div>
  )
}

export function tryPrettify(raw: string): string {
  try {
    return JSON.stringify(JSON.parse(raw), null, 2)
  } catch {
    return raw
  }
}

export function extractImagePaths(result: string, toolName: string): string[] {
  try {
    const parsed = JSON.parse(result)
    if (toolName === 'SendFile') {
      if (parsed.status === 'success' && parsed.file_type === 'image' && parsed.path) {
        return [parsed.path]
      }
    } else if (toolName === 'ImageTool') {
      if (
        parsed.status === 'completed' &&
        Array.isArray(parsed.local_paths) &&
        parsed.local_paths.length > 0
      ) {
        return parsed.local_paths
      }
      if (
        parsed.status === 'completed' &&
        Array.isArray(parsed.image_urls) &&
        parsed.image_urls.length > 0
      ) {
        return parsed.image_urls
      }
    }
  } catch {
    // Ignore JSON parsing errors
  }
  return []
}

// SendFile result's original local file, when the path is a preview copy.
function sendFileSource(result: string): string | undefined {
  try {
    const parsed = JSON.parse(result)
    return typeof parsed.source === 'string' && parsed.source ? parsed.source : undefined
  } catch {
    return undefined
  }
}

// An image generated by ImageTool and then delivered with SendFile is the
// same picture; show it once even when SendFile reports a preview copy.
export function collectGalleryImagePaths(segments: ChatMessage['segments']): string[] {
  const paths: string[] = []
  const seen = new Set<string>()
  for (const seg of segments) {
    if (seg.type !== 'tool_call' || !seg.done || seg.error || !seg.result) continue
    const source = seg.name === 'SendFile' ? sendFileSource(seg.result) : undefined
    for (const path of extractImagePaths(seg.result, seg.name)) {
      if (seen.has(path) || (source && seen.has(source))) continue
      seen.add(path)
      if (source) seen.add(source)
      paths.push(path)
    }
  }
  return paths
}

function imageSource(path: string): string {
  return /^https?:\/\//i.test(path) ? path : getFileUrl(path)
}

export function MessageImageGallery({
  segments,
  isUser,
}: {
  segments: ChatMessage['segments']
  isUser?: boolean
}) {
  const { t } = useTranslation()
  const isDesignMode = useRuntimeStore((s) => s.isDesignMode)
  const compact = isDesignMode
  const imagePaths = useMemo(() => collectGalleryImagePaths(segments), [segments])

  if (imagePaths.length === 0) return null

  return (
    <div className="mt-3 pt-3 border-t border-border/10">
      <div
        className={`text-[10px] font-semibold uppercase tracking-wider mb-2 ${
          isUser ? 'text-primary-foreground/40' : 'text-muted-foreground/50'
        }`}
      >
        {t('common.images', { count: imagePaths.length })}
      </div>
      <div className={`grid ${compact ? 'grid-cols-1' : 'grid-cols-2 sm:grid-cols-3'} gap-2`}>
        {imagePaths.map((path, i) => {
          const url = imageSource(path)
          return (
            <a
              key={i}
              href={url}
              target="_blank"
              rel="noopener noreferrer"
              className="block rounded-lg overflow-hidden border border-border/40 hover:border-primary/40 transition-colors"
            >
              <img
                src={url}
                alt={`Image ${i + 1}`}
                className="w-full h-32 object-cover bg-black/5"
                loading="lazy"
              />
            </a>
          )
        })}
      </div>
    </div>
  )
}

export function ImageResultPreviews({
  result,
  toolName,
  isUser,
}: {
  result: string
  toolName: string
  isUser?: boolean
}) {
  const { t } = useTranslation()
  const paths = extractImagePaths(result, toolName)
  if (paths.length === 0) return null
  return (
    <div>
      <div
        className={`text-[10px] font-semibold uppercase tracking-wider mb-2 ${isUser ? 'text-primary-foreground/40' : 'text-muted-foreground/50'}`}
      >
        {t('common.generatedImages')}
      </div>
      <div className="grid grid-cols-1 gap-2">
        {paths.map((path, i) => {
          const url = imageSource(path)
          return (
            <a key={i} href={url} target="_blank" rel="noopener noreferrer" className="block">
              <img
                src={url}
                alt={`Generated image ${i + 1}`}
                className="rounded-lg border border-border/50 max-h-64 object-contain bg-black/5"
                loading="lazy"
              />
            </a>
          )
        })}
      </div>
    </div>
  )
}
