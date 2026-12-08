import { useCallback, useEffect, useRef, useState } from 'react'
import type { RefObject } from 'react'

interface UseStickToBottomOptions {
  scrollRef?: RefObject<HTMLDivElement | null>
}

export function useStickToBottom(options?: UseStickToBottomOptions) {
  const internalScrollRef = useRef<HTMLDivElement>(null)
  const scrollRef = options?.scrollRef ?? internalScrollRef
  const activeScrollRef = useRef(scrollRef)
  const resizeObserverRef = useRef<ResizeObserver | null>(null)
  const isAttachedRef = useRef(true)
  const [showReturnToLatest, setShowReturnToLatest] = useState(false)
  const viewportHeightRef = useRef(0)
  // Where the hook itself last put the viewport. The browser delivers the
  // scroll event for a programmatic scroll a frame later; streamed output can
  // grow in between, so that event must not be mistaken for the user leaving.
  const followAnchorRef = useRef<number | null>(null)

  const frameRef = useRef<number | null>(null)

  /** Scroll to the newest output now. Only a user action needs this. */
  const followNow = useCallback(() => {
    const viewport = activeScrollRef.current.current
    if (!viewport || !isAttachedRef.current) return
    viewport.scrollTo({ top: viewport.scrollHeight, behavior: 'auto' })
    followAnchorRef.current = viewport.scrollTop
  }, [])

  /**
   * Follow the newest output on the next animation frame.
   *
   * Streamed output changes size many times per second and each follow reads
   * scrollHeight, which forces layout. Coalescing per frame keeps a burst of
   * deltas from laying the document out once per delta.
   */
  const followOutput = useCallback(() => {
    if (frameRef.current !== null) return
    if (typeof requestAnimationFrame !== 'function') {
      followNow()
      return
    }
    frameRef.current = requestAnimationFrame(() => {
      frameRef.current = null
      followNow()
    })
  }, [followNow])

  useEffect(
    () => () => {
      if (frameRef.current !== null) cancelAnimationFrame(frameRef.current)
      frameRef.current = null
    },
    []
  )

  const resetFollow = useCallback(() => {
    isAttachedRef.current = true
    setShowReturnToLatest(false)
  }, [])

  const detachFollow = useCallback(() => {
    isAttachedRef.current = false
    followAnchorRef.current = null
  }, [])

  const jumpToLatest = useCallback(() => {
    resetFollow()
    followNow()
  }, [followNow, resetFollow])

  const syncFollowState = useCallback(() => {
    const viewport = activeScrollRef.current.current
    if (!viewport) return
    const resized = viewportHeightRef.current > 0 && viewportHeightRef.current !== viewport.clientHeight
    viewportHeightRef.current = viewport.clientHeight
    // A shrinking composer viewport can emit scroll before ResizeObserver.
    // Preserve bottom attachment until its new geometry has been followed.
    if (resized && isAttachedRef.current) {
      followOutput()
      return
    }
    const distanceFromBottom = viewport.scrollHeight - viewport.scrollTop - viewport.clientHeight
    // Attached and not above where we last followed to: output grew after our
    // own scroll, the user did not move. Keep following instead of detaching.
    const anchor = followAnchorRef.current
    if (isAttachedRef.current && anchor !== null && viewport.scrollTop >= anchor - 1) {
      if (distanceFromBottom > 48) followOutput()
      return
    }
    setShowReturnToLatest(distanceFromBottom > 48)
    if (distanceFromBottom > 48) {
      detachFollow()
    } else {
      resetFollow()
    }
  }, [detachFollow, followOutput, resetFollow])

  const contentRef = useCallback((content: HTMLDivElement | null) => {
    resizeObserverRef.current?.disconnect()
    resizeObserverRef.current = null
    if (!content) return

    const observer = new ResizeObserver(() => {
      if (isAttachedRef.current) {
        followOutput()
      } else {
        const viewport = activeScrollRef.current.current
        if (viewport) {
          setShowReturnToLatest(viewport.scrollHeight - viewport.scrollTop - viewport.clientHeight > 48)
        }
      }
    })
    observer.observe(content)
    resizeObserverRef.current = observer
  }, [followOutput])

  useEffect(() => {
    const viewport = scrollRef.current
    if (!viewport) return

    viewportHeightRef.current = viewport.clientHeight
    const viewportObserver = new ResizeObserver(() => {
      viewportHeightRef.current = viewport.clientHeight
      followOutput()
    })
    viewportObserver.observe(viewport)

    const handleWheel = (event: WheelEvent) => {
      if (event.deltaY < 0) {
        detachFollow()
        return
      }
      // A downward wheel at the bottom can be an overscroll, which produces no
      // scroll event. Reconcile from the current geometry so it cannot leave a
      // bottom-attached viewport detached from later streamed output.
      syncFollowState()
    }
    const handleTouchStart = () => {
      // Touch direction is not known until scrolling begins. Reconcile the
      // current geometry now; the scroll event will detach once the viewport
      // actually moves away from the bottom.
      syncFollowState()
    }
    viewport.addEventListener('scroll', syncFollowState, { passive: true })
    viewport.addEventListener('wheel', handleWheel, { passive: true })
    viewport.addEventListener('touchstart', handleTouchStart, { passive: true })

    return () => {
      viewportObserver.disconnect()
      viewport.removeEventListener('scroll', syncFollowState)
      viewport.removeEventListener('wheel', handleWheel)
      viewport.removeEventListener('touchstart', handleTouchStart)
    }
    // The viewport is conditionally mounted after the empty chat state, so its
    // ref can change while all hook dependencies remain the same.
  })

  return { scrollRef, contentRef, followOutput, resetFollow, detachFollow, syncFollowState, showReturnToLatest, jumpToLatest }
}
