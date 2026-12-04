import { useCallback, useEffect, useState, type RefObject } from 'react'

const ANCHOR_GAP = 6
const VIEWPORT_MARGIN = 12

export interface AnchoredPosition {
  top?: number
  bottom?: number
  left: number
  width: number
  maxHeight: number
}

interface AnchoredPanelOptions {
  open: boolean
  triggerRef: RefObject<HTMLElement | null>
  panelRef: RefObject<HTMLElement | null>
  /** Panel width; a function receives the trigger rect (e.g. to match a form field). */
  width: number | ((trigger: DOMRect) => number)
  maxHeight: number
  minHeight?: number
  /** Which trigger edge the panel lines up with. */
  align: 'start' | 'end'
  /** A pointer went down outside both the panel and its trigger. */
  onOutside: () => void
}

/**
 * Positions a portal panel against its trigger: below by default, flipped above
 * only when that side has more room, clamped to the viewport, and re-placed on
 * resize/scroll. A pointer outside the panel and trigger dismisses it.
 */
export function useAnchoredPanel({
  open,
  triggerRef,
  panelRef,
  width,
  maxHeight,
  minHeight = 128,
  align,
  onOutside,
}: AnchoredPanelOptions) {
  const [pos, setPos] = useState<AnchoredPosition | null>(null)

  const place = useCallback(() => {
    const rect = triggerRef.current?.getBoundingClientRect()
    if (!rect) return
    const vh = window.innerHeight
    const vw = window.innerWidth
    const w = Math.min(typeof width === 'function' ? width(rect) : width, vw - VIEWPORT_MARGIN * 2)
    const spaceBelow = vh - rect.bottom - ANCHOR_GAP - VIEWPORT_MARGIN
    const spaceAbove = rect.top - ANCHOR_GAP - VIEWPORT_MARGIN
    const openDown = spaceBelow >= spaceAbove
    const available = Math.max(minHeight, openDown ? spaceBelow : spaceAbove)
    const preferred = align === 'end' ? rect.right - w : rect.left
    const left = Math.min(Math.max(VIEWPORT_MARGIN, preferred), Math.max(VIEWPORT_MARGIN, vw - w - VIEWPORT_MARGIN))
    setPos({
      top: openDown ? rect.bottom + ANCHOR_GAP : undefined,
      bottom: openDown ? undefined : vh - rect.top + ANCHOR_GAP,
      left,
      width: w,
      maxHeight: Math.min(maxHeight, available),
    })
  }, [triggerRef, width, maxHeight, minHeight, align])

  useEffect(() => {
    if (!open) return
    const update = () => place()
    window.addEventListener('resize', update)
    window.addEventListener('scroll', update, true)
    return () => {
      window.removeEventListener('resize', update)
      window.removeEventListener('scroll', update, true)
    }
  }, [open, place])

  useEffect(() => {
    if (!open) return
    function onPointerDown(event: PointerEvent) {
      const target = event.target as Node | null
      if (!target) return
      if (panelRef.current?.contains(target)) return
      if (triggerRef.current?.contains(target)) return
      onOutside()
    }
    document.addEventListener('pointerdown', onPointerDown, true)
    return () => document.removeEventListener('pointerdown', onPointerDown, true)
  }, [open, panelRef, triggerRef, onOutside])

  return { pos, place }
}
