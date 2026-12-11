import { useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Check, Copy, ExternalLink, Play, Square } from 'lucide-react'
import { Button } from '@/components/ui/button'
import { Dialog, DialogContent, DialogDescription, DialogTitle } from '@/components/ui/dialog'
import { api, type PortForward } from '@/lib/api'
import { forwardAllCommand, forwardCommand, onControlPlaneMachine, validPort } from '@/lib/shell'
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
 * A browser tab cannot listen on a port, but the control plane runs on the
 * operator's machine, so "Run" asks it to open the forward on that machine's
 * 127.0.0.1. The command is offered too, for a terminal (and for a console
 * opened from another computer, where the control plane's localhost is not
 * the viewer's).
 */
export function ForwardDialog({ project, service, ports, open, onOpenChange }: Props) {
  const [local, setLocal] = useState<Record<number, string>>({})
  const localFor = (port: number) => {
    const n = Number(local[port])
    return local[port] !== undefined && local[port] !== '' && validPort(n) ? n : undefined
  }
  const canRun = onControlPlaneMachine(window.location.hostname)
  const qc = useQueryClient()
  const forwardsQ = useQuery({
    queryKey: ['forwards', project],
    queryFn: () => api.forwards(project),
    enabled: open && canRun,
    refetchInterval: 3000,
    retry: false,
  })
  const running = (port: number) => (forwardsQ.data ?? []).find((f) => f.service === service && f.port === port)
  const [errors, setErrors] = useState<Record<number, string>>({})
  const refresh = () => void qc.invalidateQueries({ queryKey: ['forwards', project] })
  const start = useMutation({
    mutationFn: (port: number) => api.startForward({ project, service, port, local_port: localFor(port) ?? 0 }),
    onMutate: (port) => setErrors((e) => ({ ...e, [port]: '' })),
    onError: (err, port) => setErrors((e) => ({ ...e, [port]: forwardError(err) })),
    onSettled: refresh,
  })
  const stop = useMutation({
    mutationFn: (f: PortForward) => api.stopForward(f.id),
    onError: (err, f) => setErrors((e) => ({ ...e, [f.port]: forwardError(err) })),
    onSettled: refresh,
  })

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="max-h-[calc(100vh-48px)] max-w-2xl gap-5 overflow-y-auto">
        <div className="pr-10">
          <DialogTitle className="m-0 text-base font-semibold">
            Forward a port of <span className="font-mono">{service}</span>
          </DialogTitle>
          <DialogDescription className="m-0 mt-1.5 text-[13px] leading-5 text-muted-foreground">
            Reach the service from <span className="font-mono">localhost</span>, whichever node runs it.{' '}
            {canRun
              ? 'Run starts it here and it keeps going after you close this, until you stop it or the control plane stops.'
              : 'Run the command in a terminal on your machine. Stop it with Ctrl-C.'}
          </DialogDescription>
        </div>
        {!canRun && (
          <p className="m-0 rounded-md bg-muted px-3 py-2.5 text-[13px] leading-5 text-muted-foreground">
            Run is only offered when this console is open on the control plane's own machine (at <span className="font-mono">localhost</span>): a forward it
            starts listens there, not on the computer you are using now.
          </p>
        )}
        {ports.length === 0 ? (
          <p className="m-0 rounded-md bg-muted px-3 py-2.5 text-[13px] text-muted-foreground">
            This service publishes no port and its image exposes none. If it listens on one anyway, run{' '}
            <span className="font-mono">{forwardCommand(project, service, 8080).replace('8080', '<port>')}</span>.
          </p>
        ) : (
          ports.map((port) => {
            const typed = local[port] ?? ''
            const invalid = typed !== '' && localFor(port) === undefined
            const live = canRun ? running(port) : undefined
            const busy = (start.isPending && start.variables === port) || (stop.isPending && stop.variables?.port === port)
            return (
              <div key={port} className="flex flex-col gap-3 rounded-lg border border-border bg-background p-4">
                <div className="flex flex-wrap items-center justify-between gap-x-4 gap-y-2.5">
                  <label className="flex flex-wrap items-center gap-x-2.5 gap-y-1.5 text-[13px]">
                    <span className="font-medium">
                      Container port <span className="font-mono">{port}</span>
                    </span>
                    <span className="text-muted-foreground">on local port</span>
                    <input
                      inputMode="numeric"
                      value={live ? String(live.local_port) : typed}
                      placeholder={String(port)}
                      disabled={!!live}
                      onChange={(e) => setLocal((cur) => ({ ...cur, [port]: e.target.value.replace(/\D/g, '') }))}
                      aria-invalid={invalid}
                      className={cn(
                        'min-h-10 w-24 rounded-md border bg-card px-3 font-mono text-sm disabled:bg-muted disabled:text-muted-foreground',
                        invalid ? 'border-bad' : 'border-zinc-300',
                      )}
                    />
                    {invalid && <span role="alert" className="text-bad-fg">Use 1 to 65535.</span>}
                  </label>
                  {canRun &&
                    (live ? (
                      <Button type="button" variant="outline" disabled={busy} onClick={() => stop.mutate(live)}>
                        <Square className="size-3.5" aria-hidden="true" />
                        {busy ? 'Stopping…' : 'Stop'}
                      </Button>
                    ) : (
                      <Button type="button" disabled={busy || invalid} onClick={() => start.mutate(port)}>
                        <Play className="size-3.5" aria-hidden="true" />
                        {busy ? 'Starting…' : 'Run'}
                      </Button>
                    ))}
                </div>
                {live && <RunningLine forward={live} />}
                {errors[port] && (
                  <p role="alert" className="m-0 rounded-md bg-bad-soft px-3 py-2 text-[13px] text-bad-fg">
                    {errors[port]}
                  </p>
                )}
                <CopyRow label={canRun ? 'Or run it in a terminal' : 'Run on your machine'} command={forwardCommand(project, service, port, localFor(port))} />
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

function RunningLine({ forward }: { forward: PortForward }) {
  const where = `localhost:${forward.local_port}`
  return (
    <div role="status" className="flex flex-wrap items-center gap-x-3 gap-y-1 rounded-md bg-ok-soft px-3 py-2 text-[13px] text-ok-fg">
      <span className="flex items-center gap-2 font-medium">
        <span className="size-2 rounded-full bg-ok" aria-hidden="true" />
        Forwarding <span className="font-mono">{where}</span>
      </span>
      <span className="text-ok-fg/80">
        {forward.connections === 0 ? 'no connections yet' : `${forward.connections} ${forward.connections === 1 ? 'connection' : 'connections'} open`}
      </span>
      <a href={`http://${where}/`} target="_blank" rel="noreferrer" className="ml-auto inline-flex items-center gap-1 font-medium underline underline-offset-2">
        Open in browser <ExternalLink className="size-3.5" aria-hidden="true" />
      </a>
      {forward.last_error && <span className="basis-full text-warn-fg">Last connection failed: {forward.last_error}</span>}
    </div>
  )
}

function forwardError(err: unknown): string {
  const msg = err instanceof Error ? err.message : String(err)
  if (/^404\b/.test(msg) && /page not found|404 Not Found$/i.test(msg)) return 'The control plane is older than this console. Update it (./install.sh) and restart it.'
  if (/^409\b/.test(msg)) return `That local port is taken on this machine. Pick another one. (${msg.replace(/^409\s*/, '')})`
  return msg
}
