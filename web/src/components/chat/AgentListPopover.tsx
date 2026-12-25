import { useRef, useState, type ReactElement } from 'react'
import { Popover } from '@base-ui/react/popover'
import { ChevronRight } from 'lucide-react'
import type { LiveDelegation } from '@/hooks/useSessionDelegations'
import { sortDelegations } from '@/lib/delegations'
import { useTranslation } from '@/lib/i18n'
import { DelegationStatusDot, delegationTimeText } from './delegationBits'

export function AgentListPopover({
  children,
  entries,
  onOpen,
  now,
  offline,
  history = false,
}: {
  children: ReactElement
  entries: LiveDelegation[]
  onOpen: (key: string) => void
  now: number
  offline?: boolean
  history?: boolean
}) {
  const { t } = useTranslation()
  const [open, setOpen] = useState(false)
  const trigger = useRef<HTMLButtonElement>(null)
  return (
    <Popover.Root open={open} onOpenChange={setOpen}>
      <Popover.Trigger ref={trigger} render={children} />
      <Popover.Portal>
        <Popover.Positioner
          side={history ? 'bottom' : 'top'}
          align="end"
          sideOffset={8}
          className="z-50"
        >
          <Popover.Popup className="flex max-h-[min(45vh,var(--available-height))] w-[min(420px,var(--available-width))] flex-col overflow-hidden rounded-xl border bg-popover text-popover-foreground shadow-lg outline-none">
            <Popover.Title className="shrink-0 px-4 py-3 text-xs font-semibold">
              {t(history ? 'chat.agents.open' : 'chat.agents.scopeBatch')} · {entries.length}
              {offline && (
                <span className="ml-2 font-normal text-muted-foreground">
                  {t('chat.agents.offline')}
                </span>
              )}
            </Popover.Title>
            <div className="overflow-y-auto overscroll-contain border-t p-1">
              {open &&
                sortDelegations(entries).map((entry) => (
                  <button
                    type="button"
                    key={entry.key}
                    onClick={() => {
                      // Keep the dialog's return focus on a persistent element.
                      trigger.current?.focus({ preventScroll: true })
                      setOpen(false)
                      onOpen(entry.key)
                    }}
                    className="flex w-full items-center gap-2 rounded-lg px-3 py-2 text-left text-xs hover:bg-muted focus-visible:bg-muted"
                  >
                    <DelegationStatusDot
                      status={entry.status}
                      pending={entry.status === 'running' && offline}
                    />
                    <span className="min-w-0 flex-1">
                      <span className="block truncate font-medium">{entry.label}</span>
                      {entry.task && (
                        <span className="mt-1 block truncate text-muted-foreground">
                          {entry.task}
                        </span>
                      )}
                    </span>
                    <span className="shrink-0 text-[11px] tabular-nums text-muted-foreground">
                      {t('common.' + entry.status)} {delegationTimeText(entry, now)}
                    </span>
                    <ChevronRight className="size-3.5 text-muted-foreground" />
                  </button>
                ))}
            </div>
          </Popover.Popup>
        </Popover.Positioner>
      </Popover.Portal>
    </Popover.Root>
  )
}
