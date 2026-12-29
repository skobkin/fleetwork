import { execFileSync } from 'node:child_process'

import { describe, expect, it } from 'vitest'

import { resumeCommand, shellQuote } from './shell'

const id = '270ef77e-4bec-4472-b01a-6d1e0cc02fa9'

describe('resumeCommand', () => {
  it('has the form of each harness', () => {
    expect(resumeCommand('claude', '/home/dev/src/example', id)).toBe(`cd '/home/dev/src/example' && claude --resume ${id}`)
    expect(resumeCommand('codex', '/home/dev/src/example', id)).toBe(`cd '/home/dev/src/example' && codex resume ${id}`)
  })

  // These strings reach a real shell, so every one is harmless even if the
  // quoting fails: the worst it can do is echo.
  it.each([
    '/tmp/with space',
    "/tmp/it's",
    "/tmp/'; echo injected; '",
    "/tmp/\\'; echo injected; #",
    '/tmp/back\\slash\\',
    '/tmp/$(echo injected)`echo injected`',
    '/tmp/two\nlines',
    '-dash',
    '/tmp/ünïcode 日本'
  ])('gives the shell exactly %j', (cwd) => {
    const out = execFileSync('sh', ['-c', `printf %s ${shellQuote(cwd)}`], { encoding: 'utf8' })
    expect(out).toBe(cwd)
  })

  it('writes quotes and backslashes so that fish reads them like sh', () => {
    expect(shellQuote("it's")).toBe(`'it'"'"'s'`)
    expect(shellQuote('a\\b')).toBe(`'a'"\\\\"'b'`)
  })

  it('keeps a directory that starts with a dash from being read as an option', () => {
    expect(resumeCommand('claude', '-dash', id)).toBe(`cd -- '-dash' && claude --resume ${id}`)
  })

  it.each(['', 'a b', 'a;b', '$(x)', "a'b", 'a\nb', '-x', '--help', 'a'.repeat(129)])('gives no command for the ID %j', (bad) => {
    expect(resumeCommand('claude', '/tmp', bad)).toBeNull()
  })

  it('gives no command without a directory or with control characters in it', () => {
    expect(resumeCommand('claude', '', id)).toBeNull()
    expect(resumeCommand('claude', '/tmp/\u001b[201~x', id)).toBeNull()
    expect(resumeCommand('claude', '/tmp/a\rb', id)).toBeNull()
  })
})
