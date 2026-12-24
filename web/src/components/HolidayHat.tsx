import type { ReactNode } from 'react'
import { useSiteEffect } from '../lib/siteEffects'

/** Puts a Santa hat on the site logo while the Christmas effect is on. The red stays on the logo, away from any price. */
export default function HolidayHat({ children }: { children: ReactNode }) {
  if (useSiteEffect() !== 'christmas') return <>{children}</>
  return (
    <span className="rp-hat-host">
      {children}
      <svg className="rp-hat" viewBox="0 0 32 24" focusable={false} aria-hidden="true">
        <path d="M4 18C6 8 12 2 19 2.5c5 .4 8.5 4 9.5 10-2.5-2-4.5-2.5-6-2 1.5 2.5 2 5 2 7.5z" fill="#d63a3a" />
        <path d="M22.5 10.5c-1.5-2.2-3.5-3.5-6-4" fill="none" stroke="#a82727" strokeWidth="1" strokeLinecap="round" />
        <rect x="1.5" y="16.5" width="25" height="6" rx="3" fill="#fff" stroke="#86a3cb" strokeWidth="1.1" />
        <circle cx="28" cy="14" r="3.2" fill="#fff" stroke="#86a3cb" strokeWidth="1.1" />
      </svg>
    </span>
  )
}
