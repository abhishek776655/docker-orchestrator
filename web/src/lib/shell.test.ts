import { describe, expect, it } from 'vitest'
import { forwardablePorts, forwardAllCommand, forwardCommand, onControlPlaneMachine, parseShellEvent, resizeMessage, shellUrl, validPort } from './shell'

describe('shellUrl', () => {
  const target = { project: 'shop', service: 'api', revision: 'latest' }

  it('uses ws on http and wss on https, on the console\'s own host', () => {
    expect(shellUrl({ protocol: 'http:', host: 'localhost:8099' }, target, { cols: 80, rows: 24 })).toMatch(/^ws:\/\/localhost:8099\/v1\/admin\/tunnel\/ws\?/)
    expect(shellUrl({ protocol: 'https:', host: 'cp.lan:8443' }, target, { cols: 80, rows: 24 })).toMatch(/^wss:\/\/cp\.lan:8443\//)
  })

  it('asks for a terminal of the given size and a bash-else-sh command', () => {
    const url = new URL(shellUrl({ protocol: 'http:', host: 'h' }, target, { cols: 132, rows: 43 }))
    expect(url.searchParams.get('project')).toBe('shop')
    expect(url.searchParams.get('service')).toBe('api')
    expect(url.searchParams.get('revision')).toBe('latest')
    expect(url.searchParams.get('tty')).toBe('1')
    expect(url.searchParams.get('cols')).toBe('132')
    expect(url.searchParams.get('rows')).toBe('43')
    expect(url.searchParams.getAll('cmd')).toEqual(['sh', '-c', 'command -v bash >/dev/null 2>&1 && exec bash || exec sh'])
  })

  it('escapes names so a service called "a b&c" stays one parameter', () => {
    const url = new URL(shellUrl({ protocol: 'http:', host: 'h' }, { ...target, service: 'a b&c' }, { cols: 1, rows: 1 }))
    expect(url.searchParams.get('service')).toBe('a b&c')
  })
})

describe('parseShellEvent', () => {
  it('reads exit and error messages', () => {
    expect(parseShellEvent('{"type":"exit","code":130}')).toEqual({ type: 'exit', code: 130 })
    expect(parseShellEvent('{"type":"error","message":"not running"}')).toEqual({ type: 'error', message: 'not running' })
  })

  it('ignores anything else', () => {
    expect(parseShellEvent('hello')).toBeNull()
    expect(parseShellEvent('{"type":"exit"}')).toBeNull()
    expect(parseShellEvent('{"type":"resize","cols":1,"rows":1}')).toBeNull()
  })
})

describe('resizeMessage', () => {
  it('is the control message the control plane reads', () => {
    expect(JSON.parse(resizeMessage(100, 30))).toEqual({ type: 'resize', cols: 100, rows: 30 })
  })
})

describe('port forwarding', () => {
  it('writes the haco command, mapping a different local port when asked', () => {
    expect(forwardCommand('shop', 'db', 5432)).toBe('haco port-forward shop db 5432')
    expect(forwardCommand('shop', 'db', 5432, 5432)).toBe('haco port-forward shop db 5432')
    expect(forwardCommand('shop', 'db', 5432, 15432)).toBe('haco port-forward shop db 15432:5432')
    expect(forwardAllCommand('shop')).toBe('haco port-forward shop --all')
  })

  it('offers each container port once, in order, dropping nonsense', () => {
    expect(forwardablePorts([{ container: 8080 }, { container: 80 }], [80, 9000, 0, 70000])).toEqual([80, 8080, 9000])
    expect(forwardablePorts([], null)).toEqual([])
  })

  it('validates local port numbers', () => {
    expect([0, 1, 65535, 65536, 1.5, NaN].map(validPort)).toEqual([false, true, true, false, false, false])
  })
})

describe('onControlPlaneMachine', () => {
  it('is true only for loopback names, where a forward on 127.0.0.1 is reachable', () => {
    for (const h of ['localhost', '127.0.0.1', '127.0.1.1', '[::1]', '::1', 'app.localhost']) expect(onControlPlaneMachine(h)).toBe(true)
    for (const h of ['192.168.1.5', 'mac.local', 'example.com', '10.0.0.127']) expect(onControlPlaneMachine(h)).toBe(false)
  })
})
