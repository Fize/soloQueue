import { createContext, useContext } from 'react'

export interface DelegationReveal {
  key: string
  /** Changes on every request so the same card can be revealed twice. */
  nonce: number
}

export interface DelegationFocus {
  /** Show this delegation's live stream (Agents inspector, or a dialog where there is none). */
  open: (key: string) => void
  /** The card the user asked to locate; its group expands and the card is highlighted. */
  reveal: DelegationReveal | null
}

/**
 * Provided by the chat page around its message list. Cards outside it — such
 * as nested delegations inside an agent stream — keep their own dialog.
 */
export const DelegationFocusContext = createContext<DelegationFocus | null>(null)

export function useDelegationFocus(): DelegationFocus | null {
  return useContext(DelegationFocusContext)
}

export const REVEAL_HIGHLIGHT_MS = 1600
