import { useMemo } from 'react'
import { Link } from 'react-router-dom'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { ConnectResults } from '@/components/connect-results'
import { Button } from '@/components/ui/button'
import { OsMonitor } from '@/components/os-monitor'
import { Badge } from '@/components/ui/badge'
import { Card } from '@/components/ui/card'
import { api } from '@/lib/api'
import { OS_LABEL, STATE_LABEL, ageLabel, deriveNodes, stateTone, thermalLabel, type NodeView } from '@/lib/cluster'
import { cn } from '@/lib/utils'

function pct(used: number, cap: number) {
  return cap > 0 ? Math.min(100, Math.round((used / cap) * 100)) : 0
}

export function MiniBar({ used, cap, unit }: { used: number; cap: number; unit: string }) {
  const p = pct(used, cap)
  return (
    <div className="flex min-w-[104px] flex-col gap-1">
      <span className="whitespace-nowrap font-mono text-xs">
        {used.toFixed(1)} / {cap.toFixed(1)} {unit}
      </span>
      <div className="h-1.5 overflow-hidden rounded-full bg-off-soft">
        <div className={cn('h-full rounded-full', p >= 85 ? 'bg-bad' : p >= 70 ? 'bg-warn' : 'bg-ok')} style={{ width: `${p}%` }} />
      </div>
    </div>
  )
}

function running(n: NodeView) {
  return n.workloads.filter((w) => w.DesiredState === 'running' && w.Status !== 'stopped').length
}

export function NodesPage() {
  const nodesQ = useQuery({ queryKey: ['nodes'], queryFn: api.nodes, refetchInterval: 3000 })
  const workloadsQ = useQuery({ queryKey: ['workloads'], queryFn: api.workloads, refetchInterval: 3000 })
  const nodes = useMemo(
    () => deriveNodes(nodesQ.data ?? [], workloadsQ.data ?? []).sort((a, b) => Number(b.isHost) - Number(a.isHost) || a.id.localeCompare(b.id)),
    [nodesQ.data, workloadsQ.data],
  )
  const schedulable = nodes.filter((n) => n.state === 'available' || n.state === 'throttling').length
  const silent = nodes.filter((n) => n.state === 'offline' && !n.isHost).length
  const queryClient = useQueryClient()
  const connect = useMutation({ mutationFn: () => api.connectNodes(), onSuccess: () => queryClient.invalidateQueries({ queryKey: ['nodes'] }) })
  const names = Object.fromEntries(nodes.map((n) => [n.id, n.name]))

  return (
    <main className="mx-auto flex max-w-[1480px] flex-col gap-6 p-6">
      <div className="flex flex-wrap items-end justify-between gap-3">
        <div>
          <h1 className="m-0 text-2xl font-semibold tracking-tight">Nodes</h1>
          <p className="m-0 mt-1 text-muted-foreground">
            {nodes.length} joined · {schedulable} taking new workloads{silent > 0 && ` · ${silent} without a heartbeat`}
          </p>
        </div>
        <Button
          type="button"
          variant={silent > 0 ? 'default' : 'outline'}
          disabled={connect.isPending}
          title="Start the agent of every node that is not heartbeating, over SSH (haco connect)"
          onClick={() => connect.mutate()}
        >
          {connect.isPending ? 'Connecting…' : 'Connect all'}
        </Button>
      </div>
      {(connect.isPending || connect.data || connect.error) && (
        <Card className="p-4">
          {connect.isPending && <p role="status" className="m-0 text-[13px] text-muted-foreground">Starting agents over SSH and waiting for each to report in. A node that is off takes a few seconds to show as unreachable.</p>}
          {connect.error && <p role="alert" className="m-0 text-[13px] text-bad-fg">{connect.error.message}</p>}
          {connect.data && <ConnectResults results={connect.data} names={names} />}
        </Card>
      )}
      <Card className="overflow-x-auto">
        <table className="w-full min-w-[860px] border-collapse">
          <thead>
            <tr className="text-left text-xs text-muted-foreground">
              {['Node', 'State', 'CPU reserved', 'Memory reserved', 'RAM used', 'Hardware', 'Workloads'].map((h) => (
                <th key={h} className="whitespace-nowrap px-3 py-3 font-medium first:pl-4 last:pr-4">{h}</th>
              ))}
            </tr>
          </thead>
          <tbody>
            {nodes.map((n) => (
              <tr key={n.id} className="border-t border-muted align-middle">
                <td className="py-3 pl-4 pr-3">
                  <Link to={`/nodes/${encodeURIComponent(n.id)}`} className="flex items-center gap-3 no-underline">
                    <OsMonitor os={n.os} size={36} dim={n.state === 'offline'} />
                    <span className="flex flex-col leading-tight">
                      <span className="whitespace-nowrap font-mono font-medium text-foreground underline">{n.name}</span>
                      <span className="text-xs text-muted-foreground">
                        {n.name !== n.id && `${n.id} · `}{n.address} · {OS_LABEL[n.os]} · {n.arch}{n.isHost ? ' · host' : ''}
                      </span>
                    </span>
                  </Link>
                </td>
                <td className="px-3 py-3">
                  <div className="flex flex-wrap items-center gap-1.5">
                    <Badge tone={stateTone(n.state)}>{STATE_LABEL[n.state]}</Badge>
                    {n.maybeAsleep && <Badge tone="warn" title="No heartbeat from a laptop: most likely asleep. Its containers were left in place.">may be asleep</Badge>}
                    {n.isLaptop && !n.maybeAsleep && <Badge tone="off" title="Treated as a laptop: stateful services prefer other nodes.">laptop</Badge>}
                  </div>
                  <span className="mt-1 block whitespace-nowrap font-mono text-[11px] text-muted-foreground" title="Last heartbeat">
                    {n.heartbeatAgeSec === null ? 'no heartbeat yet' : `seen ${ageLabel(n.heartbeatAgeSec)} ago`}
                  </span>
                </td>
                <td className="px-3 py-3"><MiniBar used={n.cpuUsed} cap={n.cpuCap} unit="cores" /></td>
                <td className="px-3 py-3"><MiniBar used={n.memUsed} cap={n.memCap} unit="GiB" /></td>
                <td className="px-3 py-3">
                  {n.memLive === null ? <span className="text-muted-foreground">—</span> : <MiniBar used={n.memLive} cap={n.detected.mem} unit="GiB" />}
                </td>
                <td className="px-3 py-3 text-[13px]">
                  <span className="block whitespace-nowrap">{n.gpus.length ? n.gpus.map((g) => g.Model).join(', ') : <span className="text-muted-foreground">No GPU</span>}</span>
                  <span className="block whitespace-nowrap text-xs text-muted-foreground">{thermalLabel(n)}</span>
                </td>
                <td className="py-3 pl-3 pr-4 font-mono">{running(n)}</td>
              </tr>
            ))}
            {nodes.length === 0 && (
              <tr className="border-t border-muted">
                <td colSpan={7} className="px-4 py-8 text-center text-muted-foreground">{nodesQ.isPending ? 'Loading…' : 'No nodes have joined yet.'}</td>
              </tr>
            )}
          </tbody>
        </table>
      </Card>
    </main>
  )
}
