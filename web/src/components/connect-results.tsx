import { Badge } from '@/components/ui/badge'
import type { ConnectResult } from '@/lib/api'
import { connectSummary, connectTone } from '@/lib/connect'

/** One line per node from a connect run: outcome, and how it was started or why not. */
export function ConnectResults({ results, names }: { results: ConnectResult[]; names?: Record<string, string> }) {
  return (
    <div role="status" className="flex flex-col gap-2">
      <p className="m-0 text-[13px] font-medium">{connectSummary(results)}</p>
      <ul className="m-0 flex list-none flex-col gap-1.5 p-0">
        {results.map((r) => (
          <li key={r.node} className="flex flex-wrap items-baseline gap-x-2.5 gap-y-1 text-[13px]">
            <span className="font-mono font-medium">{names?.[r.node] || r.node}</span>
            <Badge tone={connectTone(r.outcome)}>{r.outcome}</Badge>
            {r.detail && <span className="text-muted-foreground [overflow-wrap:anywhere]">{r.detail}</span>}
          </li>
        ))}
      </ul>
    </div>
  )
}
