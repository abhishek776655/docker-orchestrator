import type { Tone } from '@/components/ui/badge'
import type { ConnectResult } from './api'

// Outcomes are the control plane's (controlplane/connect.go).
const UP = new Set(['connected', 'already running'])
const ACTIONABLE = new Set(['no SSH target', 'not joined', 'unreachable over SSH'])

export function connectTone(outcome: string): Tone {
  if (UP.has(outcome)) return 'ok'
  if (ACTIONABLE.has(outcome)) return 'warn'
  return 'bad'
}

export function connectSummary(results: ConnectResult[]): string {
  if (results.length === 0) return 'No nodes to connect.'
  const up = results.filter((r) => UP.has(r.outcome)).length
  return `${up} of ${results.length} ${results.length === 1 ? 'node' : 'nodes'} up.`
}

const TARGET = /^([A-Za-z0-9._-]+@)?[A-Za-z0-9][A-Za-z0-9.-]*(:[0-9]{1,5})?$/

/** Same rule as nodeadd.ParseTarget, so the form can say what is wrong before saving. */
export function sshTargetError(raw: string): string | null {
  const v = raw.trim()
  if (v === '') return null
  if (!TARGET.test(v)) return 'Use user@host or user@host:port.'
  const port = v.split(':')[1]
  if (port !== undefined && (Number(port) < 1 || Number(port) > 65535)) return 'The port must be 1 to 65535.'
  return null
}
