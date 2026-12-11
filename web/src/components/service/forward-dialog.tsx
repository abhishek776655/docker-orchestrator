import { useState } from 'react'
import { Check, Copy } from 'lucide-react'
import { Button } from '@/components/ui/button'
import { Dialog, DialogContent, DialogDescription, DialogTitle } from '@/components/ui/dialog'
import { forwardAllCommand, forwardCommand, validPort } from '@/lib/shell'
import { cn } from '@/lib/utils'

interface Props {
  project: string
  service: string
  ports: number[]
  open: boolean
  onOpenChange: (open: boolean) => void
}

function CopyRow({ label, command }: { label: string; command: string }) {
  const [copied, setCopied] = useState(false)
  async function copy() {
    try {
      await navigator.clipboard.writeText(command)
      setCopied(true)
      setTimeout(() => setCopied(false), 1500)
    } catch {
      // No clipboard access (plain http on a LAN address): the text is selectable.
    }
  }
  return (
    <div className="flex flex-col gap-1.5">
      <span className="text-xs font-medium text-muted-foreground">{label}</span>
      <div className="flex flex-col gap-2 sm:flex-row sm:items-stretch">
        <code className="flex min-w-0 flex-1 select-all items-baseline rounded-md [overflow-wrap:anywhere] bg-zinc-900 px-3 py-2.5 font-mono text-[13px] leading-5 text-zinc-100">
          <span className="mr-2 select-none text-zinc-500" aria-hidden="true">$</span>
          {command}
        </code>
        <Button type="button" variant="outline" className="shrink-0 self-end sm:self-auto" onClick={() => void copy()} aria-label={`Copy: ${command}`}>
          {copied ? <Check className="size-4" aria-hidden="true" /> : <Copy className="size-4" aria-hidden="true" />}
          {copied ? 'Copied' : 'Copy'}
        </Button>
      </div>
    </div>
  )
}

/**
 * Port forwarding needs a listener on the developer's own machine, which a
 * browser tab cannot open, so this gives the exact `haco port-forward`
 * command to run in a terminal there.
 */
export function ForwardDialog({ project, service, ports, open, onOpenChange }: Props) {
  const [local, setLocal] = useState<Record<number, string>>({})
  const localFor = (port: number) => {
    const n = Number(local[port])
    return local[port] !== undefined && local[port] !== '' && validPort(n) ? n : undefined
  }
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="max-h-[calc(100vh-48px)] max-w-2xl gap-5 overflow-y-auto">
        <div className="pr-10">
          <DialogTitle className="m-0 text-base font-semibold">
            Forward a port of <span className="font-mono">{service}</span>
          </DialogTitle>
          <DialogDescription className="m-0 mt-1.5 text-[13px] leading-5 text-muted-foreground">
            Reach the service from <span className="font-mono">localhost</span> on your machine, whichever node runs it. A browser tab can't open a local port,
            so run the command in a terminal. Stop it with Ctrl-C.
          </DialogDescription>
        </div>
        {ports.length === 0 ? (
          <p className="m-0 rounded-md bg-muted px-3 py-2.5 text-[13px] text-muted-foreground">
            This service publishes no port and its image exposes none. If it listens on one anyway, run{' '}
            <span className="font-mono">{forwardCommand(project, service, 8080).replace('8080', '<port>')}</span>.
          </p>
        ) : (
          ports.map((port) => {
            const typed = local[port] ?? ''
            const invalid = typed !== '' && localFor(port) === undefined
            return (
              <div key={port} className="flex flex-col gap-3 rounded-lg border border-border bg-background p-4">
                <label className="flex flex-wrap items-center gap-x-2.5 gap-y-1.5 text-[13px]">
                  <span className="font-medium">
                    Container port <span className="font-mono">{port}</span>
                  </span>
                  <span className="text-muted-foreground">on local port</span>
                  <input
                    inputMode="numeric"
                    value={typed}
                    placeholder={String(port)}
                    onChange={(e) => setLocal((cur) => ({ ...cur, [port]: e.target.value.replace(/\D/g, '') }))}
                    aria-invalid={invalid}
                    className={cn('min-h-10 w-24 rounded-md border bg-card px-3 font-mono text-sm', invalid ? 'border-bad' : 'border-zinc-300')}
                  />
                  {invalid && <span role="alert" className="text-bad-fg">Use 1 to 65535.</span>}
                </label>
                <CopyRow label="Run on your machine" command={forwardCommand(project, service, port, localFor(port))} />
              </div>
            )
          })
        )}
        <div className="border-t border-border pt-4">
          <CopyRow label={`Every service's ports in ${project} at once`} command={forwardAllCommand(project)} />
        </div>
      </DialogContent>
    </Dialog>
  )
}
