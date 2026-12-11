import { useState } from 'react'
import { Link } from 'react-router-dom'
import { Check, ExternalLink } from 'lucide-react'
import { Badge, type Tone } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { bannerFor, shortDate, usageOf, type LicenseStatus } from '@/lib/license'
import { Notice, PageHead, Row, Rows, Section, UsageRow } from './parts'
import { accountSite, useLicense } from './use-license'

const STATE: Record<LicenseStatus['limits']['state'], { label: string; tone: Tone }> = {
  active: { label: 'Active', tone: 'ok' },
  grace: { label: 'Expired · grace period', tone: 'bad' },
  free: { label: 'Free plan', tone: 'off' },
  unlimited: { label: 'No limits', tone: 'ok' },
}

const HEAD = 'Limits only refuse adding a node or deploying a new project. Running services are never stopped.'

/** Settings > Plan: the plan, its limits and usage, and the license key. */
export function PlanSettings() {
  const { q, st, error, setKey, clearKey } = useLicense()
  const [key, setK] = useState('')
  if (!st) {
    return (
      <div className="flex flex-col gap-6">
        <PageHead title="Plan">{HEAD}</PageHead>
        {q.error ? <Notice tone="bad">{(q.error as Error).message}</Notice> : <p className="m-0 text-sm text-muted-foreground">Loading…</p>}
      </div>
    )
  }
  if (!st.enforced) {
    return (
      <div className="flex flex-col gap-6">
        <PageHead title="Plan">{HEAD}</PageHead>
        <p className="m-0 text-sm">This build of haco has no limits: any number of nodes and projects.</p>
      </div>
    )
  }

  const l = st.limits
  const u = usageOf(st)
  const banner = bannerFor(st)
  const site = accountSite(st)
  const paid = l.state === 'active' && l.plan !== 'Free'
  const offerPro = !paid && l.plan !== 'Internal' && !!st.upgrade_url

  return (
    <div className="flex flex-col gap-8">
      <PageHead title="Plan">{HEAD}</PageHead>
      {error && <Notice tone="bad">{error}</Notice>}
      {banner && <Notice tone={banner.tone}>{banner.text}</Notice>}

      <div className="flex flex-wrap items-end justify-between gap-4">
        <div className="flex flex-col gap-1">
          <span className="text-[13px] text-muted-foreground">Current plan</span>
          <div className="flex flex-wrap items-center gap-3">
            <span className="font-heading text-3xl font-semibold">{l.plan}</span>
            <Badge tone={STATE[l.state].tone}>{STATE[l.state].label}</Badge>
          </div>
        </div>
        {site && paid && (
          <Button asChild size="sm" variant="outline">
            <a href={`${site}/account`} target="_blank" rel="noopener">
              Manage billing <ExternalLink aria-hidden="true" />
            </a>
          </Button>
        )}
      </div>

      {offerPro && <ProCard href={st.upgrade_url!} />}

      <Section title="Usage" description="Counted across the whole cluster, including the control plane's own machine.">
        <div className="grid gap-5 sm:grid-cols-2">
          <UsageRow label="Nodes" used={u.nodes.used} max={u.nodes.max} />
          <UsageRow label="Projects" used={u.projects.used} max={u.projects.max} />
        </div>
      </Section>

      <Section title="License" className="border-t border-border pt-8">
        <Rows>
          <Row label="Account">{l.account || <Link to="/settings/account" className="underline-offset-4 hover:underline">Not linked</Link>}</Row>
          {l.expires && <Row label={l.state === 'grace' ? 'Expired' : 'Valid until'}>{shortDate(l.expires)}</Row>}
          {l.grace_ends && <Row label="Grace ends">{shortDate(l.grace_ends)}</Row>}
          {l.expires && l.state === 'active' && <Row label="After expiry">14 days of grace, then the free plan</Row>}
          {st.license_id && <Row label="Key ID"><span className="font-mono text-[13px]">{st.license_id}</span></Row>}
          <Row label="Cluster ID"><span className="font-mono text-[13px]">{st.cluster_id}</span></Row>
        </Rows>
      </Section>

      <Section
        title="Offline key"
        description="For a cluster without internet: copy the key from the account site and paste it here. A linked cluster doesn't need this."
        className="border-t border-border pt-8"
      >
        <form
          className="flex flex-col gap-2 sm:flex-row"
          onSubmit={(e) => {
            e.preventDefault()
            if (key.trim()) setKey.mutate(key.trim(), { onSuccess: () => setK('') })
          }}
        >
          <label htmlFor="license-key" className="sr-only">License key</label>
          <input
            id="license-key"
            value={key}
            onChange={(e) => setK(e.target.value)}
            placeholder="haco1.…"
            spellCheck={false}
            autoComplete="off"
            className="h-9 min-w-0 flex-1 rounded-md border border-input bg-card px-3 font-mono text-[13px] outline-none focus-visible:ring-[3px] focus-visible:ring-ring/40"
          />
          <Button type="submit" size="sm" className="h-9" disabled={!key.trim() || setKey.isPending}>
            {setKey.isPending ? 'Checking…' : 'Use key'}
          </Button>
          {st.license_id && !st.linked && (
            <Button type="button" variant="ghost" size="sm" className="h-9" disabled={clearKey.isPending} onClick={() => clearKey.mutate()}>
              Remove key
            </Button>
          )}
        </form>
      </Section>
    </div>
  )
}

const PRO_PERKS = ['10 nodes instead of 3', 'Unlimited projects', 'This cluster picks it up within 12 hours, no new login']

/** The upgrade offer, shown while the cluster is on the free plan. */
function ProCard({ href }: { href: string }) {
  return (
    <section aria-labelledby="pro-h" className="flex flex-col gap-5 rounded-xl border border-border bg-muted/50 p-5 sm:flex-row sm:items-center sm:justify-between">
      <div className="flex flex-col gap-3">
        <div className="flex flex-wrap items-baseline gap-x-3 gap-y-1">
          <h3 id="pro-h" className="m-0 font-sans text-base font-semibold">Go Pro</h3>
          <span className="text-sm text-muted-foreground">
            <span className="font-heading text-2xl font-semibold text-foreground">$19</span> per month
          </span>
        </div>
        <ul className="m-0 flex list-none flex-col gap-1.5 p-0 text-sm">
          {PRO_PERKS.map((p) => (
            <li key={p} className="flex items-center gap-2">
              <Check className="size-4 shrink-0 text-ok" aria-hidden="true" /> {p}
            </li>
          ))}
        </ul>
      </div>
      <Button asChild className="self-start sm:self-center">
        <a href={href} target="_blank" rel="noopener">
          Upgrade to Pro <ExternalLink aria-hidden="true" />
        </a>
      </Button>
    </section>
  )
}
