import type { Harness } from '../api/types'

// The same characters the server accepts in session IDs. A leading dash would
// be read as an option.
const sessionID = /^[A-Za-z0-9._:][A-Za-z0-9._:-]{0,127}$/

// Control characters other than tab and newline. A terminal acts on them when
// pasted, whatever the quoting.
// eslint-disable-next-line no-control-regex
const unsafe = /[\u0000-\u0008\u000b-\u001f\u007f-\u009f]/

// Fish, unlike sh, reads a backslash inside single quotes as an escape. So
// quotes and backslashes are both written outside them, in double quotes, which
// sh and fish read alike.
export function shellQuote(value: string): string {
  return `'${value.replace(/['\\]/g, (c) => (c === "'" ? `'"'"'` : `'"\\\\"'`))}'`
}

/** The command that resumes a session, or null if none can be given safely. */
export function resumeCommand(harness: Harness, cwd: string, id: string): string | null {
  if (!sessionID.test(id) || cwd === '' || unsafe.test(cwd)) {
    return null
  }
  const cd = cwd.startsWith('-') ? 'cd --' : 'cd'
  const resume = harness === 'claude' ? 'claude --resume' : 'codex resume'

  return `${cd} ${shellQuote(cwd)} && ${resume} ${id}`
}
