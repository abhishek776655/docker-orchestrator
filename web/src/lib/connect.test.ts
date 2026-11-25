import { describe, expect, it } from 'vitest'
import { connectSummary, connectTone, sshTargetError } from './connect'

describe('connect results', () => {
  it('colors outcomes by what the user can do about them', () => {
    expect(connectTone('connected')).toBe('ok')
    expect(connectTone('already running')).toBe('ok')
    expect(connectTone('no SSH target')).toBe('warn')
    expect(connectTone('unreachable over SSH')).toBe('warn')
    expect(connectTone('agent failed to start')).toBe('bad')
    expect(connectTone('credential revoked')).toBe('bad')
  })

  it('summarizes how many are up', () => {
    expect(connectSummary([{ node: 'a', outcome: 'connected' }, { node: 'b', outcome: 'already running' }, { node: 'c', outcome: 'unreachable over SSH' }])).toBe('2 of 3 nodes up.')
    expect(connectSummary([{ node: 'a', outcome: 'connected' }])).toBe('1 of 1 node up.')
    expect(connectSummary([])).toBe('No nodes to connect.')
  })
})

describe('sshTargetError', () => {
  it('accepts what the control plane accepts', () => {
    for (const ok of ['', 'me@mac-mini.local', 'me@10.0.0.4:2222', 'box']) expect(sshTargetError(ok)).toBeNull()
  })

  it('refuses what it refuses', () => {
    for (const bad of ['-oProxyCommand=x', 'me@-x', 'me@host name', 'me@host;rm']) expect(sshTargetError(bad)).toMatch(/user@host/)
    expect(sshTargetError('me@host:99999')).toMatch(/1 to 65535/)
  })
})
