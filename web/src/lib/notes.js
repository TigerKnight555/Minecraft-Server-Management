// Release-Text (Markdown von GitHub) → schlichte Blöcke. Die Oberfläche zeigt
// sie als Text, nie als HTML.
export function parseNotes(body) {
  const out = []
  for (const raw of (body ?? '').split(/\r?\n/)) {
    const line = raw.trim()
    if (!line || line.startsWith('🤖') || /^(```|-{3,}$)/.test(line)) continue
    const [, mark, rest] = line.match(/^(#{1,6}|[-*]|\d+\.)\s+(.*)$/) ?? [null, '', line]
    const text = rest.replace(/\[([^\]]+)\]\([^)]*\)/g, '$1').replace(/\*\*|`/g, '')
    out.push({ type: mark.startsWith('#') ? 'head' : mark ? 'item' : 'text', text })
  }
  return out
}
