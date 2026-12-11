import type { PortForward } from '@/lib/api'

/** A forward stopped from the console, kept so it can be started again. */
export interface StoppedForward {
  project: string
  service: string
  port: number
  local_port: number
  stopped_at: string
}

const KEY = 'haco.stopped-forwards'
const LIMIT = 20

/** project/service:port, the identity of a forward whatever its local port. */
export function forwardKey(f: { project: string; service: string; port: number }): string {
  return `${f.project}/${f.service}:${f.port}`
}

/** Adds a stopped forward to the front, replacing an older entry for the same target. */
export function withStopped(list: StoppedForward[], f: PortForward, now = new Date()): StoppedForward[] {
  const entry: StoppedForward = { project: f.project, service: f.service, port: f.port, local_port: f.local_port, stopped_at: now.toISOString() }
  return [entry, ...list.filter((s) => forwardKey(s) !== forwardKey(f))].slice(0, LIMIT)
}

/** Drops entries that are running again (or the one named). */
export function withoutKeys(list: StoppedForward[], keys: Iterable<string>): StoppedForward[] {
  const drop = new Set(keys)
  return list.filter((s) => !drop.has(forwardKey(s)))
}

export function loadStopped(): StoppedForward[] {
  try {
    const v = JSON.parse(localStorage.getItem(KEY) ?? '[]')
    return Array.isArray(v) ? v.filter((s) => s && typeof s.project === 'string' && typeof s.port === 'number') : []
  } catch {
    return []
  }
}

export function saveStopped(list: StoppedForward[]): void {
  try {
    localStorage.setItem(KEY, JSON.stringify(list))
  } catch {
    // Private mode or a full quota: the list is a convenience, not state.
  }
}

/** Records a forward the user just stopped. */
export function rememberStopped(f: PortForward): void {
  saveStopped(withStopped(loadStopped(), f))
}

/** A friendly message for a failed start or stop. */
export function forwardError(err: unknown): string {
  const msg = err instanceof Error ? err.message : String(err)
  if (/^404\b/.test(msg) && /page not found|404 Not Found$/i.test(msg)) return 'The control plane is older than this console. Update it (./install.sh) and restart it.'
  if (/^409\b/.test(msg)) return `That local port is taken on this machine. Pick another one. (${msg.replace(/^409\s*/, '')})`
  return msg
}
