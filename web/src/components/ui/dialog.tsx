import * as React from 'react'
import { Dialog as DialogPrimitive } from '@base-ui/react/dialog'

import { cn } from '@/lib/utils'
import { Button } from '@/components/ui/button'
import { useTranslation } from '@/lib/i18n'
import { XIcon } from 'lucide-react'

export type DialogProps = DialogPrimitive.Root.Props

function Dialog({ ...props }: DialogPrimitive.Root.Props) {
  return <DialogPrimitive.Root data-slot="dialog" {...props} />
}

function DialogTrigger({ ...props }: DialogPrimitive.Trigger.Props) {
  return <DialogPrimitive.Trigger data-slot="dialog-trigger" {...props} />
}

function DialogPortal({ ...props }: DialogPrimitive.Portal.Props) {
  return <DialogPrimitive.Portal data-slot="dialog-portal" {...props} />
}

function DialogClose({ ...props }: DialogPrimitive.Close.Props) {
  return <DialogPrimitive.Close data-slot="dialog-close" {...props} />
}

function DialogOverlay({ className, ...props }: DialogPrimitive.Backdrop.Props) {
  return (
    <DialogPrimitive.Backdrop
      data-slot="dialog-overlay"
      className={cn(
        'fixed inset-0 isolate z-50 bg-black/40 duration-200 supports-backdrop-filter:backdrop-blur-sm data-open:animate-in data-open:fade-in-0 data-closed:animate-out data-closed:fade-out-0',
        className
      )}
      {...props}
    />
  )
}

/**
 * Width tiers for centered dialogs. Pick by content type, not by eye:
 * - sm: confirmations and single-field prompts
 * - md: basic forms with a few short fields (default)
 * - lg: complex forms — many fields, long text, side-by-side controls
 * - xl: details, tables, and file previews
 * Each tier still shrinks to the viewport minus a 1rem gutter per side.
 */
export type DialogSize = 'sm' | 'md' | 'lg' | 'xl'

const dialogSizeClass: Record<DialogSize, string> = {
  sm: 'max-w-[min(calc(100vw-2rem),400px)]',
  md: 'max-w-[min(calc(100vw-2rem),560px)]',
  lg: 'max-w-[min(calc(100vw-2rem),720px)]',
  xl: 'max-w-[min(calc(100vw-2rem),1024px)]',
}

function DialogContent({
  className,
  children,
  showCloseButton = true,
  placement = 'center',
  size = 'md',
  ...props
}: DialogPrimitive.Popup.Props & {
  showCloseButton?: boolean
  placement?: 'center' | 'right'
  size?: DialogSize
}) {
  const { t } = useTranslation()
  return (
    <DialogPortal>
      <DialogOverlay
        className={
          placement === 'right'
            ? 'bg-black/20 supports-backdrop-filter:backdrop-blur-none'
            : undefined
        }
      />
      <DialogPrimitive.Popup
        data-slot="dialog-content"
        data-placement={placement}
        data-size={placement === 'center' ? size : undefined}
        className={cn(
          'fixed top-1/2 left-1/2 z-50 grid w-full -translate-x-1/2 -translate-y-1/2 gap-4 rounded-[var(--radius-lg)] border bg-popover p-5 text-sm text-popover-foreground shadow-lg duration-200 outline-none overflow-x-hidden max-h-[95vh] sm:max-h-[90vh] overflow-y-auto data-open:animate-in data-open:fade-in-0 data-closed:animate-out data-closed:fade-out-0',
          placement === 'center' && dialogSizeClass[size],
          placement === 'right' &&
            'inset-y-0 right-0 left-auto top-0 flex h-dvh max-h-dvh w-full max-w-full translate-x-0 translate-y-0 flex-col gap-0 rounded-none border-y-0 border-r-0 p-0 sm:max-h-dvh sm:max-w-[min(78vw,1120px)] overflow-hidden data-open:fade-in-100 data-closed:fade-out-100 data-open:slide-in-from-right-full data-closed:slide-out-to-right-full duration-[380ms] motion-reduce:animate-none motion-reduce:duration-0',
          className
        )}
        {...props}
      >
        {children}
        {showCloseButton && (
          <DialogPrimitive.Close
            data-slot="dialog-close"
            render={<Button variant="ghost" className="absolute top-3 right-3" size="icon-sm" />}
          >
            <XIcon />
            <span className="sr-only">{t('common.closeDialog')}</span>
          </DialogPrimitive.Close>
        )}
      </DialogPrimitive.Popup>
    </DialogPortal>
  )
}

function DialogHeader({ className, ...props }: React.ComponentProps<'div'>) {
  return (
    <div data-slot="dialog-header" className={cn('flex flex-col gap-1.5', className)} {...props} />
  )
}

function DialogFooter({
  className,
  showCloseButton = false,
  children,
  ...props
}: React.ComponentProps<'div'> & {
  showCloseButton?: boolean
}) {
  const { t } = useTranslation()
  return (
    <div
      data-slot="dialog-footer"
      className={cn(
        '-mx-5 -mb-5 flex flex-row-reverse gap-2 rounded-b-[var(--radius-lg)] border-t bg-muted/50 p-5',
        className
      )}
      {...props}
    >
      {children}
      {showCloseButton && (
        <DialogPrimitive.Close render={<Button variant="outline" />}>
          {t('common.closeDialog')}
        </DialogPrimitive.Close>
      )}
    </div>
  )
}

function DialogTitle({ className, ...props }: DialogPrimitive.Title.Props) {
  return (
    <DialogPrimitive.Title
      data-slot="dialog-title"
      className={cn('font-heading text-base leading-none font-medium', className)}
      {...props}
    />
  )
}

function DialogDescription({ className, ...props }: DialogPrimitive.Description.Props) {
  return (
    <DialogPrimitive.Description
      data-slot="dialog-description"
      className={cn(
        'text-sm text-muted-foreground *:[a]:underline *:[a]:underline-offset-3 *:[a]:hover:text-foreground',
        className
      )}
      {...props}
    />
  )
}

export {
  Dialog,
  DialogClose,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogOverlay,
  DialogPortal,
  DialogTitle,
  DialogTrigger,
}
