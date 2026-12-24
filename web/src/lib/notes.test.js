import { test } from 'node:test'
import assert from 'node:assert/strict'
import { parseNotes } from './notes.js'

test('parseNotes: Überschrift, Punkte, Text; Werbezeile und Auszeichnung fallen weg', () => {
  const body = '## Neu\r\n\r\nMSM kann `mehr`.\n- **Rat:** siehe [Doku](https://x.y)\n1. eins\n---\n🤖 Generated with [Claude Code](https://claude.com)'
  assert.deepEqual(parseNotes(body), [
    { type: 'head', text: 'Neu' },
    { type: 'text', text: 'MSM kann mehr.' },
    { type: 'item', text: 'Rat: siehe Doku' },
    { type: 'item', text: 'eins' },
  ])
  assert.deepEqual(parseNotes(null), [])
})
