import { Link, useLocation } from 'react-router-dom'
import { useQuery } from '@tanstack/react-query'
import { bannerFor, licenseApi } from '@/lib/license'
import { cn } from '@/lib/utils'

/** A slim notice under the top bar when the license needs attention. */
export function LicenseBanner() {
  const { pathname } = useLocation()
  const q = useQuery({ queryKey: ['license'], queryFn: licenseApi.status, refetchInterval: 60000, retry: false })
  const banner = bannerFor(q.data)
  // Settings > Plan shows the same notice itself.
  if (!banner || pathname.startsWith('/settings')) return null
  return (
    <div
      role="status"
      className={cn(
        'flex items-center justify-between gap-3 border-y px-4 py-2 text-[13px] md:px-6',
        banner.tone === 'bad' ? 'border-bad/30 bg-bad-soft text-bad-fg' : 'border-warn/30 bg-warn-soft text-warn-fg',
      )}
    >
      <span className="min-w-0">{banner.text}</span>
      <Link to="/settings/plan" className="shrink-0 font-medium underline-offset-4 hover:underline">
        Plan
      </Link>
    </div>
  )
}
