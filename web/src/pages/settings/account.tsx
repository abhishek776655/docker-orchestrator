import { ExternalLink, Link2, RefreshCw, Unlink } from 'lucide-react'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { sinceLabel } from '@/lib/cluster'
import { Notice, PageHead, Row, Rows, Section } from './parts'
import { accountSite, useLicense } from './use-license'

const HEAD = 'The haco account this cluster is linked to. Linking keeps its license key renewed by itself.'

/** Settings > Account: who the cluster is linked to, and linking it. */
export function AccountSettings() {
  const { q, st, error, link, unlink, refresh } = useLicense()
  if (!st) {
    return (
      <div className="flex flex-col gap-6">
        <PageHead title="Account">{HEAD}</PageHead>
        {q.error ? <Notice tone="bad">{(q.error as Error).message}</Notice> : <p className="m-0 text-sm text-muted-foreground">Loading…</p>}
      </div>
    )
  }
  if (!st.enforced) {
    return (
      <div className="flex flex-col gap-6">
        <PageHead title="Account">{HEAD}</PageHead>
        <p className="m-0 text-sm">This build of haco has no limits, so there is no account to link.</p>
      </div>
    )
  }

  const site = accountSite(st)
  const pending = st.link?.state === 'pending' ? st.link : undefined
  const warnings = [st.key_error, st.last_refresh_error, st.clock_warning].filter(Boolean) as string[]

  return (
    <div className="flex flex-col gap-8">
      <PageHead title="Account">{HEAD}</PageHead>
      {error && <Notice tone="bad">{error}</Notice>}

      {st.linked ? (
        <>
          <div className="flex flex-wrap items-center gap-4">
            <span aria-hidden="true" className="flex size-12 shrink-0 items-center justify-center rounded-full bg-info-soft font-heading text-xl font-semibold text-info-fg">
              {(st.account || '?').slice(0, 1).toUpperCase()}
            </span>
            <div className="flex min-w-0 flex-1 flex-col gap-0.5">
              <div className="flex flex-wrap items-center gap-2">
                <span className="truncate text-base font-semibold">{st.account}</span>
                <Badge tone="ok">Linked</Badge>
              </div>
              <span className="text-[13px] text-muted-foreground">
                {st.linked_at ? `Linked ${sinceLabel(st.linked_at)}` : 'Linked'} · {st.limits.plan} plan
              </span>
            </div>
            {site && (
              <Button asChild variant="outline" size="sm">
                <a href={`${site}/account`} target="_blank" rel="noopener">
                  Manage account <ExternalLink aria-hidden="true" />
                </a>
              </Button>
            )}
          </div>

          <Section title="License renewal" description="The key renews by itself before it expires. Renew now to pick up a plan change at once.">
            <Rows>
              <Row label="Key renewed">{st.last_refresh_at ? sinceLabel(st.last_refresh_at) : 'Not yet'}</Row>
              {st.subscription && <Row label="Subscription">{st.subscription}</Row>}
              {st.limits.expires && <Row label="Current key valid until">{st.limits.expires.slice(0, 10)}</Row>}
            </Rows>
            <div>
              <Button variant="outline" size="sm" disabled={refresh.isPending} onClick={() => refresh.mutate()}>
                <RefreshCw aria-hidden="true" className={refresh.isPending ? 'animate-spin' : undefined} />
                {refresh.isPending ? 'Renewing…' : 'Renew now'}
              </Button>
            </div>
          </Section>

          <Section
            title="Unlink"
            description="The cluster stops renewing its key. The current key keeps working until it expires; then the free plan's limits apply. Running services are never stopped."
            className="border-t border-border pt-8"
          >
            <div>
              <Button variant="outline" size="sm" className="text-bad-fg" disabled={unlink.isPending} onClick={() => unlink.mutate()}>
                <Unlink aria-hidden="true" /> {unlink.isPending ? 'Unlinking…' : 'Unlink this cluster'}
              </Button>
            </div>
          </Section>
        </>
      ) : pending ? (
        <Section title="Waiting for approval" description="Approve this code on the account site, signed in to your account.">
          <p className="m-0 font-mono text-3xl font-semibold tracking-[0.15em]">{pending.user_code}</p>
          <div className="flex flex-wrap items-center gap-3">
            <Button asChild size="sm">
              <a href={pending.verify_url} target="_blank" rel="noopener">
                Open approval page <ExternalLink aria-hidden="true" />
              </a>
            </Button>
            <span className="inline-flex items-center gap-2 text-[13px] text-muted-foreground">
              <RefreshCw className="size-3.5 animate-spin" aria-hidden="true" /> Checking every few seconds…
            </span>
          </div>
        </Section>
      ) : (
        <Section
          title="Not linked"
          description="Link this cluster to a haco account (free to create). Its key then renews by itself, and buying Pro reaches it without another login. An account covers one cluster."
        >
          {st.link && st.link.state !== 'approved' && <Notice tone="warn">Last link attempt: {st.link.error || st.link.state}.</Notice>}
          <div className="flex flex-wrap items-center gap-2">
            <Button size="sm" disabled={!st.can_link || link.isPending} onClick={() => link.mutate()}>
              <Link2 aria-hidden="true" /> {link.isPending ? 'Starting…' : 'Link account'}
            </Button>
            {site && (
              <Button asChild variant="ghost" size="sm">
                <a href={`${site}/sign-up`} target="_blank" rel="noopener">
                  Create an account <ExternalLink aria-hidden="true" />
                </a>
              </Button>
            )}
          </div>
          {!st.can_link && (
            <p className="m-0 text-[13px] text-muted-foreground">This build has no account service configured. Paste a key under Plan instead.</p>
          )}
        </Section>
      )}

      {warnings.length > 0 && (
        <ul className="m-0 flex list-none flex-col gap-2 p-0">
          {warnings.map((w) => (
            <li key={w}>
              <Notice tone="warn">{w}</Notice>
            </li>
          ))}
        </ul>
      )}
    </div>
  )
}
