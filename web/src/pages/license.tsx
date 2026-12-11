import { useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { ExternalLink, KeyRound, Link2, RefreshCw, Unlink } from 'lucide-react'
import { Badge, type Tone } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Card } from '@/components/ui/card'
import { sinceLabel } from '@/lib/cluster'
import { bannerFor, licenseApi, limitLabel, shortDate, usageOf, type LicenseStatus } from '@/lib/license'
import { cn } from '@/lib/utils'

const STATE: Record<LicenseStatus['limits']['state'], { label: string; tone: Tone }> = {
  active: { label: 'Active', tone: 'ok' },
  grace: { label: 'Expired · grace period', tone: 'bad' },
  free: { label: 'Free plan', tone: 'off' },
  unlimited: { label: 'No limits', tone: 'ok' },
}

function UsageRow({ label, used, max }: { label: string; used: number; max: number }) {
  const pct = max === 0 ? 0 : Math.min(100, (used / max) * 100)
  const full = max > 0 && used >= max
  return (
    <div className="flex flex-col gap-1.5">
      <div className="flex items-baseline justify-between text-sm">
        <span className="font-medium">{label}</span>
        <span className={cn('font-mono text-[13px]', full ? 'text-warn-fg' : 'text-muted-foreground')}>
          {used} / {limitLabel(max)}
        </span>
      </div>
      <div className="h-1.5 overflow-hidden rounded-full bg-muted" aria-hidden="true">
        {max > 0 && <div className={cn('h-full rounded-full', full ? 'bg-warn' : 'bg-primary')} style={{ width: `${pct}%` }} />}
      </div>
    </div>
  )
}

function Row({ label, children }: { label: string; children: React.ReactNode }) {
  return (
    <div className="flex items-baseline justify-between gap-4 py-2 text-sm">
      <span className="shrink-0 whitespace-nowrap text-muted-foreground">{label}</span>
      <span className="min-w-0 truncate text-right">{children}</span>
    </div>
  )
}

/** Plan, limits and usage; linking the cluster to an account; pasting a key. */
export function LicensePage() {
  const qc = useQueryClient()
  const q = useQuery({
    queryKey: ['license'],
    queryFn: licenseApi.status,
    // Poll fast while a link waits for approval on the account page.
    refetchInterval: (query) => (query.state.data?.link?.state === 'pending' ? 2000 : 15000),
  })
  const [key, setKey] = useState('')
  const [error, setError] = useState('')
  const done = (st?: LicenseStatus) => {
    setError('')
    if (st) qc.setQueryData(['license'], st)
    void qc.invalidateQueries({ queryKey: ['license'] })
  }
  const fail = (e: unknown) => setError(e instanceof Error ? e.message : String(e))
  const link = useMutation({ mutationFn: () => licenseApi.link(), onSuccess: (p) => { done(); if (p.verify_url) window.open(p.verify_url, '_blank', 'noopener') }, onError: fail })
  const unlink = useMutation({ mutationFn: licenseApi.unlink, onSuccess: done, onError: fail })
  const refresh = useMutation({ mutationFn: licenseApi.refresh, onSuccess: done, onError: fail })
  const setK = useMutation({ mutationFn: () => licenseApi.setKey(key), onSuccess: (st) => { setKey(''); done(st) }, onError: fail })
  const clear = useMutation({ mutationFn: licenseApi.clearKey, onSuccess: done, onError: fail })

  const st = q.data
  const header = (
    <header className="flex flex-col gap-1">
      <h1 className="m-0 text-2xl font-semibold tracking-tight">License</h1>
      <p className="m-0 text-[13px] text-muted-foreground">
        Limits only refuse adding a node or deploying a new project. Running services are never stopped.
      </p>
    </header>
  )
  if (!st) {
    return (
      <main className="mx-auto flex max-w-[920px] flex-col gap-6 p-6">
        {header}
        {q.error ? <p role="alert" className="m-0 text-sm text-bad-fg">{(q.error as Error).message}</p> : <p className="m-0 text-sm text-muted-foreground">Loading…</p>}
      </main>
    )
  }
  if (!st.enforced) {
    return (
      <main className="mx-auto flex max-w-[920px] flex-col gap-6 p-6">
        {header}
        <Card className="p-5 text-sm">This build of haco has no limits: any number of nodes and projects.</Card>
      </main>
    )
  }

  const l = st.limits
  const u = usageOf(st)
  const banner = bannerFor(st)
  const pending = st.link?.state === 'pending' ? st.link : undefined

  return (
    <main className="mx-auto flex max-w-[920px] flex-col gap-6 p-6">
      {header}
      {error && <p role="alert" className="m-0 rounded-lg border border-bad/30 bg-bad-soft px-3.5 py-2.5 text-[13px] text-bad-fg">{error}</p>}
      {banner && (
        <p role="status" className={cn('m-0 rounded-lg border px-3.5 py-2.5 text-[13px]', banner.tone === 'bad' ? 'border-bad/30 bg-bad-soft text-bad-fg' : 'border-warn/30 bg-warn-soft text-warn-fg')}>
          {banner.text}
        </p>
      )}

      <div className="grid gap-4 md:grid-cols-2">
        <Card className="flex flex-col gap-4 p-5">
          <div className="flex items-center justify-between gap-2">
            <h2 className="m-0 text-base font-semibold">{l.plan}</h2>
            <Badge tone={STATE[l.state].tone}>{STATE[l.state].label}</Badge>
          </div>
          <UsageRow label="Nodes" used={u.nodes.used} max={u.nodes.max} />
          <UsageRow label="Projects" used={u.projects.used} max={u.projects.max} />
          <div className="divide-y divide-border">
            {l.account && <Row label="Account">{l.account}</Row>}
            {l.expires && <Row label={l.state === 'grace' ? 'Expired' : 'Valid until'}>{shortDate(l.expires)}</Row>}
            {l.grace_ends && <Row label="Grace ends">{shortDate(l.grace_ends)}</Row>}
            <Row label="Cluster ID"><span className="font-mono text-[13px]">{st.cluster_id}</span></Row>
          </div>
          {st.upgrade_url && l.state !== 'active' && (
            <a href={st.upgrade_url} target="_blank" rel="noopener" className="inline-flex items-center gap-1.5 text-sm font-medium text-primary hover:underline">
              See plans <ExternalLink className="size-3.5" aria-hidden="true" />
            </a>
          )}
        </Card>

        <Card className="flex flex-col gap-4 p-5">
          <h2 className="m-0 text-base font-semibold">Account</h2>
          {st.linked ? (
            <>
              <div className="divide-y divide-border">
                <Row label="Linked to">{st.account}</Row>
                {st.last_refresh_at && <Row label="Key renewed">{sinceLabel(st.last_refresh_at)}</Row>}
                {st.subscription && <Row label="Subscription">{st.subscription}</Row>}
              </div>
              <p className="m-0 text-[13px] text-muted-foreground">The key renews by itself before it expires.</p>
              <div className="flex flex-wrap gap-2">
                <Button variant="outline" size="sm" disabled={refresh.isPending} onClick={() => refresh.mutate()}>
                  <RefreshCw aria-hidden="true" /> Renew now
                </Button>
                <Button variant="ghost" size="sm" disabled={unlink.isPending} onClick={() => unlink.mutate()}>
                  <Unlink aria-hidden="true" /> Unlink
                </Button>
              </div>
            </>
          ) : pending ? (
            <div className="flex flex-col gap-3 text-sm">
              <p className="m-0">Approve this code on your account page:</p>
              <p className="m-0 font-mono text-2xl font-semibold tracking-widest">{pending.user_code}</p>
              <a href={pending.verify_url} target="_blank" rel="noopener" className="inline-flex items-center gap-1.5 font-medium text-primary hover:underline">
                Open approval page <ExternalLink className="size-3.5" aria-hidden="true" />
              </a>
              <p className="m-0 text-[13px] text-muted-foreground">Waiting for approval…</p>
            </div>
          ) : (
            <>
              <p className="m-0 text-sm text-muted-foreground">
                Link this cluster to your haco account to use your plan. Its key then renews every month by itself.
              </p>
              {st.link && st.link.state !== 'approved' && (
                <p className="m-0 text-[13px] text-warn-fg">Last link attempt: {st.link.error || st.link.state}.</p>
              )}
              <div>
                <Button size="sm" disabled={!st.can_link || link.isPending} onClick={() => link.mutate()}>
                  <Link2 aria-hidden="true" /> Link account
                </Button>
              </div>
              {!st.can_link && <p className="m-0 text-[13px] text-muted-foreground">This build has no account service configured; paste a key below instead.</p>}
            </>
          )}
          {(st.last_refresh_error || st.clock_warning || st.key_error) && (
            <ul className="m-0 flex list-none flex-col gap-1 p-0 text-[13px] text-warn-fg">
              {[st.key_error, st.last_refresh_error, st.clock_warning].filter(Boolean).map((w) => (
                <li key={w}>{w}</li>
              ))}
            </ul>
          )}
        </Card>
      </div>

      <Card className="flex flex-col gap-3 p-5">
        <h2 className="m-0 flex items-center gap-2 text-base font-semibold">
          <KeyRound className="size-4" aria-hidden="true" /> License key
        </h2>
        <p className="m-0 text-[13px] text-muted-foreground">For a cluster without internet: copy the key from your account page and paste it here.</p>
        <form
          className="flex flex-col gap-2 sm:flex-row"
          onSubmit={(e) => {
            e.preventDefault()
            if (key.trim()) setK.mutate()
          }}
        >
          <label htmlFor="license-key" className="sr-only">License key</label>
          <input
            id="license-key"
            value={key}
            onChange={(e) => setKey(e.target.value)}
            placeholder="haco1.…"
            spellCheck={false}
            autoComplete="off"
            className="h-9 min-w-0 flex-1 rounded-md border border-input bg-card px-3 font-mono text-[13px] outline-none focus-visible:ring-[3px] focus-visible:ring-ring/40"
          />
          <Button type="submit" size="sm" className="h-9" disabled={!key.trim() || setK.isPending}>Use key</Button>
          {st.license_id && !st.linked && (
            <Button type="button" variant="ghost" size="sm" className="h-9" disabled={clear.isPending} onClick={() => clear.mutate()}>Remove key</Button>
          )}
        </form>
      </Card>
    </main>
  )
}
