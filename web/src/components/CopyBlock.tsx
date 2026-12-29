import { useState } from 'preact/hooks'

/** Text to paste, with a button that copies it. */
export function CopyBlock({ label, text }: { label: string; text: string }) {
  const [result, setResult] = useState<'' | 'Copied' | 'Copy failed. Select the text instead.'>('')
  const copy = async (): Promise<void> => {
    try {
      await navigator.clipboard.writeText(text)
      setResult('Copied')
    } catch {
      setResult('Copy failed. Select the text instead.')
    }
  }

  return (
    <div class="copy">
      <div class="copy-bar">
        <span>{label}</span>
        <span role="status">{result}</span>
        <button type="button" aria-label={`Copy: ${label}`} onClick={() => void copy()}>
          Copy
        </button>
      </div>
      {/* Focusable so that long lines can be scrolled by keyboard. */}
      {/* eslint-disable-next-line jsx-a11y/no-noninteractive-tabindex */}
      <pre tabIndex={0}>
        <code>{text}</code>
      </pre>
    </div>
  )
}
