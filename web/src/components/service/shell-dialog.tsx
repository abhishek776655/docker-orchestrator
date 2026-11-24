import { useEffect, useState } from 'react'
import { Terminal } from '@xterm/xterm'
import { FitAddon } from '@xterm/addon-fit'
import '@xterm/xterm/css/xterm.css'
import { Button } from '@/components/ui/button'
import { Dialog, DialogContent, DialogDescription, DialogTitle } from '@/components/ui/dialog'
import { parseShellEvent, resizeMessage, shellUrl, type ShellTarget } from '@/lib/shell'

interface Props extends ShellTarget {
  node: string
  open: boolean
  onOpenChange: (open: boolean) => void
}

type Phase = 'connecting' | 'open' | 'ended' | 'failed'

/**
 * A shell inside the service's container, on whichever node runs it: the
 * browser end of `haco exec`. Closing the dialog ends the shell.
 */
export function ShellDialog({ project, service, revision, node, open, onOpenChange }: Props) {
  // A new number starts a new session without closing the dialog.
  const [session, setSession] = useState(0)
  const [phase, setPhase] = useState<Phase>('connecting')
  const [detail, setDetail] = useState('')
  // State, not a ref: the dialog's content mounts in a portal a tick after
  // `open` turns true, and the effect must run again once the element exists.
  const [host, setHost] = useState<HTMLDivElement | null>(null)

  useEffect(() => {
    const el = host
    if (!open || !el) return
    setPhase('connecting')
    setDetail('')

    const term = new Terminal({
      cursorBlink: true,
      fontFamily: '"IBM Plex Mono", ui-monospace, monospace',
      fontSize: 13,
      theme: { background: '#18181b', foreground: '#e4e4e7' },
    })
    const fit = new FitAddon()
    term.loadAddon(fit)
    term.open(el)
    fit.fit()

    const ws = new WebSocket(shellUrl(window.location, { project, service, revision }, { cols: term.cols, rows: term.rows }))
    ws.binaryType = 'arraybuffer'
    const encoder = new TextEncoder()
    let finished = false
    let opened = false

    ws.onopen = () => {
      opened = true
      setPhase('open')
      term.focus()
    }
    ws.onmessage = (e) => {
      if (typeof e.data === 'string') {
        const ev = parseShellEvent(e.data)
        if (ev?.type === 'exit') {
          finished = true
          setPhase('ended')
          setDetail(ev.code === 0 ? 'The shell exited.' : `The shell exited with code ${ev.code}.`)
        } else if (ev?.type === 'error') {
          finished = true
          setPhase('failed')
          setDetail(ev.message)
        }
        return
      }
      term.write(new Uint8Array(e.data as ArrayBuffer))
    }
    ws.onclose = () => {
      if (finished) return
      setPhase((p) => (p === 'open' ? 'ended' : 'failed'))
      // Closing before it ever opened usually means the control plane predates
      // this feature (it answers 404 to the upgrade).
      setDetail((d) => d || (opened ? 'The connection closed.' : 'Could not open a shell. If the control plane is an older version, run ./install.sh, then haco stop-cluster and haco start --web.'))
    }

    const input = term.onData((data) => {
      if (ws.readyState === WebSocket.OPEN) ws.send(encoder.encode(data))
    })
    const resized = term.onResize(({ cols, rows }) => {
      if (ws.readyState === WebSocket.OPEN) ws.send(resizeMessage(cols, rows))
    })
    const observer = new ResizeObserver(() => fit.fit())
    observer.observe(el)

    return () => {
      observer.disconnect()
      input.dispose()
      resized.dispose()
      ws.close()
      term.dispose()
    }
  }, [open, host, project, service, revision, session])

  const live = phase === 'connecting' || phase === 'open'
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      {/* Escape and outside clicks belong to the shell (vim, less), not the dialog. */}
      <DialogContent className="h-[min(640px,85vh)] max-w-4xl" onEscapeKeyDown={(e) => e.preventDefault()} onInteractOutside={(e) => e.preventDefault()}>
        <div className="pr-10">
          <DialogTitle className="m-0 text-base font-semibold">
            Shell in <span className="font-mono">{service}</span>
          </DialogTitle>
          <DialogDescription className="m-0 mt-1 text-[13px] text-muted-foreground">
            Inside the container on <span className="font-mono">{node}</span>, as its default user. Closing this window ends the shell.
          </DialogDescription>
        </div>
        <div ref={setHost} role="application" aria-label={`Terminal in ${service}`} className="min-h-0 flex-1 overflow-hidden rounded-md bg-[#18181b] p-2" />
        <div className="flex min-h-11 flex-wrap items-center justify-between gap-2 text-[13px]" role="status">
          <span className={phase === 'failed' ? 'text-bad-fg' : 'text-muted-foreground'}>
            {phase === 'connecting' && 'Connecting…'}
            {phase === 'open' && 'Connected.'}
            {(phase === 'ended' || phase === 'failed') && detail}
          </span>
          {!live && (
            <Button type="button" variant="outline" onClick={() => setSession((n) => n + 1)}>
              Reconnect
            </Button>
          )}
        </div>
      </DialogContent>
    </Dialog>
  )
}
