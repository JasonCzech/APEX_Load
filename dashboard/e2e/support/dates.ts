import type { Page } from '@playwright/test'

// The dashboard states moments with formatDateTime and times of day with
// formatTimeOfDay, in the browser's own locale and zone. These format the same
// moment in the page, so a spec asserts what the dashboard shows wherever the
// suite runs.
export function pageDateTime(page: Page, iso: string): Promise<string> {
  return page.evaluate(value => new Date(value).toLocaleString(undefined, { year: 'numeric', month: 'short', day: 'numeric', hour: 'numeric', minute: '2-digit', second: '2-digit', timeZoneName: 'short' }), iso)
}

export function pageClock(page: Page, iso: string): Promise<string> {
  return page.evaluate(value => new Date(value).toLocaleTimeString(undefined, { hour: 'numeric', minute: '2-digit', second: '2-digit' }), iso)
}

// The run report's exact time range writes clock time as the browser's local
// time with its offset ("2026-10-05T07:00:10.000-05:00").
export function pageLocalTimestamp(page: Page, iso: string): Promise<string> {
  return page.evaluate(value => {
    const date = new Date(value)
    const pad = (part: number, width = 2) => String(part).padStart(width, '0')
    const offset = -date.getTimezoneOffset()
    const zone = `${offset < 0 ? '-' : '+'}${pad(Math.floor(Math.abs(offset) / 60))}:${pad(Math.abs(offset) % 60)}`
    return `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())}T${pad(date.getHours())}:${pad(date.getMinutes())}:${pad(date.getSeconds())}.${pad(date.getMilliseconds(), 3)}${zone}`
  }, iso)
}
