import { describe, it, expect } from 'vitest'
import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { Dialog, DialogTrigger, DialogContent, DialogTitle } from './dialog'
import { Button } from './button'

describe('Dialog', () => {
  it('opens when trigger is clicked and shows content', async () => {
    const user = userEvent.setup()
    render(
      <Dialog>
        <DialogTrigger render={<Button>Open</Button>} />
        <DialogContent>
          <DialogTitle>My Dialog</DialogTitle>
          <p>Content here</p>
        </DialogContent>
      </Dialog>
    )
    expect(screen.queryByText('My Dialog')).not.toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Open' }))
    expect(screen.getByText('My Dialog')).toBeInTheDocument()
    expect(screen.getByText('Content here')).toBeInTheDocument()
  })
})

describe('DialogContent size', () => {
  it.each([
    [undefined, 'md', '560px'],
    ['sm', 'sm', '400px'],
    ['lg', 'lg', '720px'],
    ['xl', 'xl', '1024px'],
  ] as const)('size=%s renders the %s width tier', (size, tier, width) => {
    render(
      <Dialog open>
        <DialogContent size={size}>
          <DialogTitle>Sized</DialogTitle>
        </DialogContent>
      </Dialog>
    )
    const popup = document.querySelector('[data-slot="dialog-content"]') as HTMLElement
    expect(popup).toHaveAttribute('data-size', tier)
    expect(popup.className).toContain(`max-w-[min(calc(100vw-2rem),${width})]`)
    expect(popup.className.match(/(^|\s)max-w-/g)).toHaveLength(1)
  })

  it('does not apply a width tier to right-side panels', () => {
    render(
      <Dialog open>
        <DialogContent placement="right" size="sm">
          <DialogTitle>Panel</DialogTitle>
        </DialogContent>
      </Dialog>
    )
    const popup = document.querySelector('[data-slot="dialog-content"]') as HTMLElement
    expect(popup).not.toHaveAttribute('data-size')
    expect(popup.className).not.toContain('400px')
  })
})
