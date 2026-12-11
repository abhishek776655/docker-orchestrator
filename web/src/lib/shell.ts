// The console's "open shell" and "forward port" buttons. A shell rides a
// WebSocket to /v1/admin/tunnel/ws, which the control plane bridges to the
// same exec session `haco exec` uses (controlplane/tunnel_ws.go). A browser
// cannot listen on a local port, so "forward port" hands out the exact
// `haco port-forward` command instead.

/** bash when the image has it, else sh: slim images usually only have sh. */
export const SHELL_COMMAND = ['sh', '-c', 'command -v bash >/dev/null 2>&1 && exec bash || exec sh']

export interface ShellTarget {
  project: string
  service: string
  revision: string
}

/** The WebSocket URL for a shell in one revision of a service. */
export function shellUrl(where: { protocol: string; host: string }, t: ShellTarget, size: { cols: number; rows: number }): string {
  const q = new URLSearchParams({ project: t.project, service: t.service, revision: t.revision, tty: '1', cols: String(size.cols), rows: String(size.rows) })
  for (const part of SHELL_COMMAND) q.append('cmd', part)
  return `${where.protocol === 'https:' ? 'wss' : 'ws'}://${where.host}/v1/admin/tunnel/ws?${q}`
}

export type ShellEvent = { type: 'exit'; code: number } | { type: 'error'; message: string }

/** A control message from the server, or null for anything else. */
export function parseShellEvent(text: string): ShellEvent | null {
  try {
    const m = JSON.parse(text) as { type?: unknown; code?: unknown; message?: unknown }
    if (m.type === 'exit' && typeof m.code === 'number') return { type: 'exit', code: m.code }
    if (m.type === 'error' && typeof m.message === 'string') return { type: 'error', message: m.message }
  } catch {
    // not JSON: not a control message
  }
  return null
}

export function resizeMessage(cols: number, rows: number): string {
  return JSON.stringify({ type: 'resize', cols, rows })
}

/** The `haco port-forward` command for one container port; local defaults to the same number. */
export function forwardCommand(project: string, service: string, remote: number, local?: number): string {
  const spec = local && local !== remote ? `${local}:${remote}` : String(remote)
  return `haco port-forward ${project} ${service} ${spec}`
}

export const forwardAllCommand = (project: string) => `haco port-forward ${project} --all`

/** Whether a local port number is usable: 1-65535 as a whole number. */
export function validPort(n: number): boolean {
  return Number.isInteger(n) && n >= 1 && n <= 65535
}

/** The container ports to offer: published bindings and exposed ports, each once, ascending. */
export function forwardablePorts(bindings: { container: number }[], exposed: number[] | null | undefined): number[] {
  return [...new Set([...bindings.map((b) => b.container), ...(exposed ?? [])])].filter(validPort).sort((a, b) => a - b)
}

/**
 * Whether this page was opened on the control plane's own machine. A forward
 * the control plane runs listens on that machine's 127.0.0.1, so it is only
 * reachable from a browser (and tools) on the same machine.
 */
export function onControlPlaneMachine(hostname: string): boolean {
  const h = hostname.replace(/^\[|\]$/g, '').toLowerCase()
  return h === 'localhost' || h.endsWith('.localhost') || h === '::1' || /^127\./.test(h)
}
