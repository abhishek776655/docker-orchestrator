import { useEffect, useMemo, useState } from 'react'
import { Link } from 'react-router-dom'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { ExternalLink, Play, RotateCw, Square, X } from 'lucide-react'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Card } from '@/components/ui/card'
import { api, type PortForward } from '@/lib/api'
import { sinceLabel } from '@/lib/cluster'
import { forwardError, forwardKey, loadStopped, saveStopped, withoutKeys, withStopped, type StoppedForward } from '@/lib/forwards'
import { onControlPlaneMachine } from '@/lib/shell'

const serviceLink = (f: { project: string; service: string }) =>
  `/projects/${encodeURIComponent(f.project)}/services/${encodeURIComponent(f.service)}`

const th = 'px-4 py-2.5 text-left text-xs font-medium text-muted-foreground'
const td = 'px-4 py-3 align-middle'

// Both tables share these widths so the stopped rows line up with the running ones.
function Cols() {
  return (
    <colgroup>
      <col className="w-[24%]" />
      <col className="w-[22%]" />
      <col className="w-[13%]" />
      <col className="w-[12%]" />
      <col className="w-[11%]" />
      <col />
    </colgroup>
  )
}

/**
 * Every port forward the control plane runs for the console, across
 * projects, plus the ones stopped from this browser so they can be started
 * again on the same local port.
 */
export function ForwardsPage() {
  const qc = useQueryClient()
  const canRun = onControlPlaneMachine(window.location.hostname)
  const forwardsQ = useQuery({ queryKey: ['forwards', ''], queryFn: () => api.forwards(), refetchInterval: 3000 })
  const running = useMemo(() => [...(forwardsQ.data ?? [])].sort((a, b) => forwardKey(a).localeCompare(forwardKey(b))), [forwardsQ.data])
  const [stopped, setStoppedState] = useState<StoppedForward[]>(loadStopped)
  const [errors, setErrors] = useState<Record<string, string>>({})

  const setStopped = (next: StoppedForward[]) => {
    saveStopped(next)
    setStoppedState(next)
  }
  // A forward running again (from here or the service page) leaves the stopped list.
  const runningKeys = running.map(forwardKey).join('|')
  useEffect(() => {
    const keys = runningKeys ? runningKeys.split('|') : []
    const current = loadStopped()
    const next = withoutKeys(current, keys)
    if (next.length !== current.length) setStopped(next)
    else setStoppedState(current)
  }, [runningKeys])

  const refresh = () => void qc.invalidateQueries({ queryKey: ['forwards'] })
  const setError = (key: string, msg: string) => setErrors((e) => ({ ...e, [key]: msg }))

  const stop = useMutation({
    mutationFn: (f: PortForward) => api.stopForward(f.id),
    onMutate: (f) => setError(forwardKey(f), ''),
    onSuccess: (_, f) => setStopped(withStopped(loadStopped(), f)),
    onError: (err, f) => setError(forwardKey(f), forwardError(err)),
    onSettled: refresh,
  })
  // Restart: stop, then start on the same local port. Picks up a service that
  // moved to another node and drops connections that hung.
  const restart = useMutation({
    mutationFn: async (f: PortForward) => {
      await api.stopForward(f.id)
      return api.startForward({ project: f.project, service: f.service, port: f.port, local_port: f.local_port })
    },
    onMutate: (f) => setError(forwardKey(f), ''),
    onError: (err, f) => setError(forwardKey(f), forwardError(err)),
    onSettled: refresh,
  })
  const start = useMutation({
    mutationFn: (s: StoppedForward) => api.startForward({ project: s.project, service: s.service, port: s.port, local_port: s.local_port }),
    onMutate: (s) => setError(forwardKey(s), ''),
    onSuccess: (_, s) => setStopped(withoutKeys(loadStopped(), [forwardKey(s)])),
    onError: (err, s) => setError(forwardKey(s), forwardError(err)),
    onSettled: refresh,
  })
  const busy = (key: string) =>
    (stop.isPending && stop.variables && forwardKey(stop.variables) === key) ||
    (restart.isPending && restart.variables && forwardKey(restart.variables) === key) ||
    (start.isPending && start.variables && forwardKey(start.variables) === key)

  return (
    <main className="mx-auto flex max-w-[1180px] flex-col gap-6 p-6">
      <header className="flex flex-col gap-1">
        <h1 className="m-0 text-2xl font-semibold tracking-tight">Port forwards</h1>
        <p className="m-0 text-[13px] text-muted-foreground">
          Ports the control plane opens on <span className="font-mono">localhost</span> of its machine, each leading to a container wherever it runs. Start one from a service's Forward port… action.
        </p>
      </header>

      {!canRun && (
        <p role="status" className="m-0 rounded-lg border border-warn/30 bg-warn-soft px-3.5 py-2.5 text-[13px] text-warn-fg">
          This console is open from another computer. The forwards listen on the control-plane machine, not on this one, so their links won't open here.
        </p>
      )}
      {forwardsQ.error && (
        <p role="alert" className="m-0 rounded-lg border border-bad/30 bg-bad-soft px-3.5 py-2.5 text-[13px] text-bad-fg">{forwardError(forwardsQ.error)}</p>
      )}

      <section className="flex flex-col gap-3" aria-labelledby="running-h">
        <div className="flex items-baseline gap-2">
          <h2 id="running-h" className="m-0 text-base font-semibold">Running</h2>
          <span className="text-[13px] text-muted-foreground">{running.length}</span>
        </div>
        <Card className="overflow-x-auto">
          <table className="w-full min-w-[860px] table-fixed border-collapse text-sm">
            <Cols />
            <thead>
              <tr className="border-b border-border">
                <th className={th}>Local address</th>
                <th className={th}>Service</th>
                <th className={th}>Container port</th>
                <th className={th}>Connections</th>
                <th className={th}>Started</th>
                <th className={`${th} text-right`}>Actions</th>
              </tr>
            </thead>
            <tbody>
              {running.map((f) => {
                const key = forwardKey(f)
                const err = errors[key] || f.last_error
                return (
                  <tr key={f.id} className="border-b border-border last:border-0">
                    <td className={td}>
                      <div className="flex items-center gap-2">
                        <span aria-hidden="true" className="size-1.5 shrink-0 rounded-full bg-ok" />
                        {canRun ? (
                          <a href={`http://localhost:${f.local_port}`} target="_blank" rel="noreferrer" className="inline-flex items-center gap-1 font-mono text-[13px] hover:underline">
                            localhost:{f.local_port} <ExternalLink className="size-3 text-muted-foreground" aria-hidden="true" />
                          </a>
                        ) : (
                          <span className="font-mono text-[13px]">localhost:{f.local_port}</span>
                        )}
                      </div>
                      {err && <p role="alert" className="m-0 mt-1 text-xs text-bad-fg">{err}</p>}
                    </td>
                    <td className={td}>
                      <Link to={serviceLink(f)} className="font-mono text-[13px] hover:underline">
                        <span className="text-muted-foreground">{f.project}/</span>{f.service}
                      </Link>
                    </td>
                    <td className={`${td} font-mono text-[13px]`}>{f.port}</td>
                    <td className={td}>
                      <Badge tone={f.connections > 0 ? 'ok' : 'off'}>{f.connections} open</Badge>
                    </td>
                    <td className={`${td} whitespace-nowrap text-[13px] text-muted-foreground`} title={new Date(f.started_at).toLocaleString()}>{sinceLabel(f.started_at)}</td>
                    <td className={`${td} text-right`}>
                      <div className="inline-flex gap-2">
                        <Button size="sm" variant="outline" disabled={!!busy(key)} onClick={() => restart.mutate(f)} title="Stop and start again on the same local port">
                          <RotateCw aria-hidden="true" /> Restart
                        </Button>
                        <Button size="sm" variant="outline" disabled={!!busy(key)} onClick={() => stop.mutate(f)} title="Close the local port and its connections">
                          <Square aria-hidden="true" /> Stop
                        </Button>
                      </div>
                    </td>
                  </tr>
                )
              })}
              {running.length === 0 && (
                <tr>
                  <td colSpan={6} className="px-4 py-10 text-center text-[13px] text-muted-foreground">
                    {forwardsQ.isPending ? 'Loading…' : 'No port forwards are running. Open a service and use Actions → Forward port… to start one.'}
                  </td>
                </tr>
              )}
            </tbody>
          </table>
        </Card>
      </section>

      {stopped.length > 0 && (
        <section className="flex flex-col gap-3" aria-labelledby="stopped-h">
          <div className="flex items-baseline justify-between gap-2">
            <div className="flex items-baseline gap-2">
              <h2 id="stopped-h" className="m-0 text-base font-semibold">Stopped</h2>
              <span className="text-[13px] text-muted-foreground">from this browser</span>
            </div>
            <Button size="sm" variant="ghost" onClick={() => setStopped([])}>Clear list</Button>
          </div>
          <Card className="overflow-x-auto">
            <table className="w-full min-w-[860px] table-fixed border-collapse text-sm">
              <Cols />
              <tbody>
                {stopped.map((s) => {
                  const key = forwardKey(s)
                  return (
                    <tr key={key} className="border-b border-border last:border-0">
                      <td className={td}>
                        <div className="flex items-center gap-2">
                          <span aria-hidden="true" className="size-1.5 shrink-0 rounded-full bg-off" />
                          <span className="font-mono text-[13px] text-muted-foreground">localhost:{s.local_port}</span>
                        </div>
                        {errors[key] && <p role="alert" className="m-0 mt-1 text-xs text-bad-fg">{errors[key]}</p>}
                      </td>
                      <td className={td}>
                        <Link to={serviceLink(s)} className="font-mono text-[13px] hover:underline">
                          <span className="text-muted-foreground">{s.project}/</span>{s.service}
                        </Link>
                      </td>
                      <td className={`${td} font-mono text-[13px]`}>{s.port}</td>
                      <td colSpan={2} className={`${td} whitespace-nowrap text-[13px] text-muted-foreground`} title={new Date(s.stopped_at).toLocaleString()}>stopped {sinceLabel(s.stopped_at)}</td>
                      <td className={`${td} text-right`}>
                        <div className="inline-flex gap-2">
                          <Button size="sm" variant="outline" disabled={!canRun || !!busy(key)} onClick={() => start.mutate(s)} title="Start again on the same local port">
                            <Play aria-hidden="true" /> Start
                          </Button>
                          <Button size="icon-sm" variant="ghost" onClick={() => setStopped(withoutKeys(stopped, [key]))} aria-label={`Forget ${key}`} title="Remove from this list">
                            <X aria-hidden="true" />
                          </Button>
                        </div>
                      </td>
                    </tr>
                  )
                })}
              </tbody>
            </table>
          </Card>
        </section>
      )}
    </main>
  )
}
