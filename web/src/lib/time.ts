const minute = 60_000

/** A length of time in whole minutes, hours and days. */
export function duration(ms: number): string {
  const minutes = Math.floor(ms / minute)
  if (minutes < 1) {
    return '<1 min'
  }
  if (minutes < 60) {
    return `${minutes} min`
  }
  const hours = Math.floor(minutes / 60)
  if (hours < 24) {
    return minutes % 60 === 0 ? `${hours} h` : `${hours} h ${minutes % 60} min`
  }
  const days = Math.floor(hours / 24)

  return hours % 24 === 0 ? `${days} d` : `${days} d ${hours % 24} h`
}

export function since(iso: string, now: number): number {
  return now - Date.parse(iso)
}

/** How long an item has been in progress since it last became so; nothing runs on after its session has ended. */
export function runningFor(statusAt: string, endedAt: string | null, now: number): string {
  return duration(since(statusAt, endedAt === null ? now : Date.parse(endedAt)))
}

export function ago(iso: string, now: number): string {
  const ms = since(iso, now)

  return ms < minute ? 'just now' : `${duration(ms)} ago`
}

/** The local date and time, for tooltips and history. */
export function stamp(iso: string): string {
  return new Date(iso).toLocaleString(undefined, { dateStyle: 'medium', timeStyle: 'short' })
}
