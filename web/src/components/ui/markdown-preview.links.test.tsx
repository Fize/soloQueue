// Real-Streamdown render tests for link handling. The sibling
// markdown-preview.test.tsx mocks Streamdown, so the parser is only exercised
// here.
import { render } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { MarkdownPreview } from './markdown-preview'

const URL = 'https://github.com/Fize/ximalaya-lite/releases/tag/v0.3.0'

function anchor(content: string) {
  const { container } = render(<MarkdownPreview content={content} />)
  return container.querySelector('a') as HTMLAnchorElement
}

describe('MarkdownPreview autolinks', () => {
  it('leaves full-width punctuation after a bare URL out of the link', () => {
    const { container } = render(
      <MarkdownPreview content={`已发布 ${URL}（非预发布，Latest）。`} />
    )
    const link = container.querySelector('a') as HTMLAnchorElement

    expect(link.getAttribute('href')).toBe(URL)
    expect(link.textContent).toBe(URL)
    expect(container.querySelector('p')?.textContent).toBe(`已发布 ${URL}（非预发布，Latest）。`)
  })

  it('keeps a bare URL that ends the sentence intact', () => {
    expect(anchor(`${URL}。`).getAttribute('href')).toBe(URL)
  })

  it('keeps a link whose destination is not its text unchanged', () => {
    const link = anchor(`[文档](${URL}/x（注）)`)
    expect(link.getAttribute('href')).toContain('x')
    expect(link.textContent).toBe('文档')
  })
})
