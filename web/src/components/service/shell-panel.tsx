import { useEffect, useState } from 'react'
import type React from 'react'
import { Terminal } from '@xterm/xterm'
import { FitAddon } from '@xterm/addon-fit'
import '@xterm/xterm/css/xterm.css'
import { createPortal } from 'react-dom'
import { ChevronDown, ChevronUp, RotateCw, Terminal as TerminalIcon, X } from 'lucide-react'
import { cn } from '@/lib/utils'
import { parseShellEvent, resizeMessage, shellUrl, type ShellTarget } from '@/lib/shell'

interface Props extends ShellTarget {
  node: string
  open: boolean
  onOpenChange: (open: boolean) => void
}

type Phase = 'connecting' | 'open' | 'ended' | 'failed'

/**
 * A shell inside the service's container, on whichever node runs it: the
 * browser end of `haco exec`. It docks under the page like an editor's
 * terminal panel; closing it ends the shell.
 */
export function ShellPanel({ project, service, revision, node, open, onOpenChange }: Props) {
  const [height, setHeight] = useState(320)
  const [maximized, setMaximized] = useState(false)
  // A new number starts a new session without closing the panel.
  const [session, setSession] = useState(0)
  const [phase, setPhase] = useState<Phase>('connecting')
  const [detail, setDetail] = useState('')
  // State, not a ref: the panel mounts in a portal, and the effect must run
  // again once the element exists.
  const [host, setHost] = useState<HTMLDivElement | null>(null)

  useEffect(() => {
    const el = host
    if (!open || !el) return
    setPhase('connecting')
    setDetail('')

    const term = new Terminal({
      cursorBlink: true,
      fontFamily: '"JetBrains Mono Variable", "JetBrains Mono", ui-monospace, monospace',
      fontSize: 13,
      theme: { background: '#18181b', foreground: '#e4e4e7', cursor: '#e4e4e7', selectionBackground: '#3f3f46' },
    })
    const fit = new FitAddon()
    term.loadAddon(fit)
    term.open(el)
    fit.fit()
    // The web font may still be loading; measure the cells again once it is.
    void document.fonts?.load('13px "JetBrains Mono Variable"').then(() => {
      if (term.element) {
        term.options.fontFamily = term.options.fontFamily
        fit.fit()
      }
    })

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
  const dock = typeof document !== 'undefined' ? document.getElementById('app-bottom-dock') : null
  if (!open) return null

  // Drag the top edge to resize, like an editor's terminal panel.
  const startResize = (e: React.PointerEvent) => {
    e.preventDefault()
    const startY = e.clientY
    const startH = height
    const move = (ev: PointerEvent) => setHeight(clampHeight(startH + startY - ev.clientY))
    const up = () => {
      window.removeEventListener('pointermove', move)
      window.removeEventListener('pointerup', up)
      document.body.style.cursor = ''
    }
    document.body.style.cursor = 'ns-resize'
    window.addEventListener('pointermove', move)
    window.addEventListener('pointerup', up)
  }

  const panel = (
    <section
      aria-label={`Terminal in ${service}`}
      style={{ height: maximized ? undefined : height }}
      className={cn(
        'relative flex flex-col bg-[#18181b] text-zinc-300',
        dock ? 'border-t border-zinc-800' : 'fixed inset-x-0 bottom-0 z-40',
        maximized && (dock ? 'h-[calc(100dvh-3.5rem)] md:h-[calc(100dvh-4.5rem)]' : 'h-dvh'),
      )}
    >
      {!maximized && (
        <div
          role="separator"
          aria-orientation="horizontal"
          aria-label="Resize terminal"
          onPointerDown={startResize}
          className="absolute inset-x-0 -top-1 z-10 h-2 cursor-ns-resize hover:bg-ring/40"
        />
      )}
      <div className="flex h-9 shrink-0 items-center gap-3 border-b border-zinc-800 pl-3 pr-1.5 text-xs">
        <span className="flex items-center gap-1.5 border-b border-zinc-300 py-2 font-medium uppercase tracking-wide text-zinc-100">
          <TerminalIcon className="size-3.5" aria-hidden="true" /> Terminal
        </span>
        <span className="min-w-0 truncate font-mono text-zinc-400" title={`${service} on ${node}`}>
          {service} <span className="text-zinc-600">@</span> {node}
        </span>
        <span role="status" className={cn('flex min-w-0 items-center gap-1.5 truncate', phase === 'failed' ? 'text-red-400' : 'text-zinc-500')} title={detail || undefined}>
          <span aria-hidden="true" className={cn('size-1.5 shrink-0 rounded-full', phase === 'open' ? 'bg-emerald-400' : phase === 'connecting' ? 'bg-amber-400' : phase === 'failed' ? 'bg-red-400' : 'bg-zinc-500')} />
          {phase === 'connecting' && 'Connecting…'}
          {phase === 'open' && 'Connected'}
          {(phase === 'ended' || phase === 'failed') && detail}
        </span>
        <div className="ml-auto flex shrink-0 items-center gap-0.5">
          {!live && (
            <button type="button" onClick={() => setSession((n) => n + 1)} className={iconBtn} title="Reconnect" aria-label="Reconnect">
              <RotateCw className="size-3.5" aria-hidden="true" />
            </button>
          )}
          <button type="button" onClick={() => setMaximized((m) => !m)} className={iconBtn} title={maximized ? 'Restore panel size' : 'Maximize panel'} aria-label={maximized ? 'Restore panel size' : 'Maximize panel'}>
            {maximized ? <ChevronDown className="size-4" aria-hidden="true" /> : <ChevronUp className="size-4" aria-hidden="true" />}
          </button>
          <button type="button" onClick={() => onOpenChange(false)} className={iconBtn} title="Close terminal (ends the shell)" aria-label="Close terminal">
            <X className="size-4" aria-hidden="true" />
          </button>
        </div>
      </div>
      <div ref={setHost} role="application" aria-label={`Shell in ${service}`} className="min-h-0 flex-1 overflow-hidden pl-3 pt-1" />
    </section>
  )
  return dock ? createPortal(panel, dock) : createPortal(panel, document.body)
}

const iconBtn = 'flex size-7 items-center justify-center rounded text-zinc-400 hover:bg-zinc-800 hover:text-zinc-100'

function clampHeight(h: number) {
  return Math.min(Math.max(h, 140), Math.round(window.innerHeight * 0.85))
}
