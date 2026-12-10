import { Streamdown } from 'streamdown'
import { code } from '@streamdown/code'
import { mermaid } from '@streamdown/mermaid'
import { memo, useMemo } from 'react'
import { cn } from '@/lib/utils'
import { getFileUrl } from '@/lib/api'
import { useTranslation } from '@/lib/i18n'
import remarkGfm from 'remark-gfm'
import {
  ExploreFileChip,
  isExplorePath,
  getExploreLabel,
  preprocessExplorePaths,
} from '@/components/chat/ExploreFileChip'

interface MarkdownPreviewProps {
  content?: string
  children?: string
  className?: string
  /** Enables Streamdown's incomplete-markdown mode for live output. */
  isAnimating?: boolean
  onToggleCheckbox?: (index: number) => void
  /** Absolute path to the .md file on disk, used to resolve relative image paths. */
  basePath?: string
  // Ignore these props to act as a drop-in replacement for ReactMarkdown
  remarkPlugins?: any[]
  rehypePlugins?: any[]
}

function MarkdownPreviewInner({
  content,
  children,
  className,
  isAnimating = false,
  onToggleCheckbox,
  basePath,
}: MarkdownPreviewProps) {
  const { t } = useTranslation()
  const contentVal = content ?? children ?? ''
  // Rewriting explore paths scans the whole document; skip it unless a path is
  // actually present and keep the result for a re-render of the same content.
  const processed = useMemo(
    () =>
      contentVal.includes('/.soloqueue/explore/') ? preprocessExplorePaths(contentVal) : contentVal,
    [contentVal]
  )
  if (!contentVal) return null

  // Streamdown calls the input renderer in source order during this render.
  // A render-local counter gives each checkbox a stable source-order index
  // without mutating a ref during render.
  let checkboxIndex = 0

  return (
    <div className={cn('markdown-preview', className)}>
      <Streamdown
        parseIncompleteMarkdown={isAnimating}
        isAnimating={isAnimating}
        shikiTheme={['github-light', 'github-dark']}
        remarkPlugins={[remarkGfm]}
        plugins={{ code, mermaid }}
        controls={{ table: false, code: { copy: true, download: false } }}
        translations={{
          copyCode: t('common.copyCode'),
          copied: t('common.copied'),
          copyTable: t('common.copyTable'),
          copyTableAsMarkdown: t('common.copyTableAsMarkdown'),
          copyTableAsCsv: t('common.copyTableAsCsv'),
          copyTableAsTsv: t('common.copyTableAsTsv'),
          tableFormatMarkdown: 'Markdown',
          tableFormatCsv: 'CSV',
          tableFormatTsv: 'TSV',
        }}
        components={{
          img({ src, alt }: any) {
            if (!src) return null
            let resolvedSrc = src
            if (basePath && !/^(https?:\/\/|data:|blob:|#|\/\/)/.test(src)) {
              const resolved = resolveRelativePath(basePath, src)
              resolvedSrc = getFileUrl(resolved)
            }
            return (
              <img
                src={resolvedSrc}
                alt={alt || ''}
                className="max-w-full h-auto rounded-lg my-2"
                loading="lazy"
              />
            )
          },
          a({ href, children, ...props }: any) {
            if (href && isExplorePath(href)) {
              return <ExploreFileChip path={href} label={getExploreLabel(children)} />
            }
            const split = splitAutolinkTail(href, children)
            if (split) {
              return (
                <>
                  <a href={split.href} {...props}>
                    {split.text}
                  </a>
                  {split.tail}
                </>
              )
            }
            return (
              <a href={href} {...props}>
                {children}
              </a>
            )
          },
          input({ type, checked, ...props }: any) {
            if (type === 'checkbox') {
              const currentIndex = checkboxIndex++
              return (
                <input
                  type="checkbox"
                  checked={checked}
                  disabled={!onToggleCheckbox}
                  onChange={() => {
                    if (onToggleCheckbox) {
                      onToggleCheckbox(currentIndex)
                    }
                  }}
                  className="mr-2 cursor-pointer h-4 w-4 rounded border-border text-primary focus:ring-primary"
                />
              )
            }
            return <input type={type} checked={checked} {...props} />
          },
        }}
      >
        {processed}
      </Streamdown>
    </div>
  )
}

/**
 * MarkdownPreview is wrapped in React.memo. The `content` prop is the
 * text to render. As long as the content string is unchanged, this component
 * skips re-rendering.
 */
export const MarkdownPreview = memo(
  MarkdownPreviewInner,
  (prev, next) =>
    (prev.content ?? prev.children) === (next.content ?? next.children) &&
    prev.className === next.className &&
    prev.isAnimating === next.isAnimating &&
    prev.basePath === next.basePath &&
    prev.onToggleCheckbox === next.onToggleCheckbox
)

// Both static documents and live chat output use the same Streamdown
// renderer. The only difference is whether incomplete Markdown is tolerated.
export const StreamdownPreview = MarkdownPreview

/** Full-width punctuation that a GFM autolink does not stop at. */
const FULL_WIDTH_PUNCT_RE = /[（）【】「」『』《》，。；：！？、…—]/

/**
 * A GFM autolink runs to the next whitespace and only trims ASCII punctuation,
 * so a CJK sentence that starts right after a URL is swallowed by the link.
 * Cut the link at the first full-width punctuation character and return the
 * remainder as plain text. Only applies to autolinks (destination equals text).
 */
function splitAutolinkTail(href: unknown, children: React.ReactNode) {
  if (typeof href !== 'string') return null
  const text = Array.isArray(children)
    ? children.length === 1 && typeof children[0] === 'string'
      ? children[0]
      : null
    : typeof children === 'string'
      ? children
      : null
  if (text === null || (href !== text && href !== encodeURI(text))) return null
  const cut = text.search(FULL_WIDTH_PUNCT_RE)
  if (cut <= 0) return null
  const tail = text.slice(cut)
  const keep = href === text ? cut : href.length - encodeURI(tail).length
  if (keep <= 0) return null
  return { href: href.slice(0, keep), text: text.slice(0, cut), tail }
}

/**
 * Resolve a relative path (e.g. `./images/foo.png` or `../other.md`) against an
 * absolute base path (the .md file on disk). Returns a normalized absolute path
 * suitable for passing to getFileUrl().
 */
function resolveRelativePath(basePath: string, relativePath: string): string {
  const baseDir = basePath.endsWith('/')
    ? basePath
    : basePath.includes('/')
      ? basePath.substring(0, basePath.lastIndexOf('/') + 1)
      : '/'
  const stack = baseDir.split('/').filter(Boolean)
  const parts = relativePath.split('/')
  for (const part of parts) {
    if (part === '..') {
      if (stack.length > 0) stack.pop()
    } else if (part !== '.' && part !== '') {
      stack.push(part)
    }
  }
  const result = stack.join('/')
  // Ensure it starts with /
  return result.startsWith('/') ? result : '/' + result
}
