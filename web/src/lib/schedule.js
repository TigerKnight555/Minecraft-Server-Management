// Zeitplan einer Routine: übersetzt zwischen Cron-Ausdruck (Speicherformat)
// und dem, was das Formular zeigt. Was sich nicht einfach darstellen lässt,
// bleibt unverändert als eigener Cron-Ausdruck stehen.
export const DAYS = [[1, 'Mo'], [2, 'Di'], [3, 'Mi'], [4, 'Do'], [5, 'Fr'], [6, 'Sa'], [0, 'So']]
export const HOUR_STEPS = [1, 2, 3, 4, 6, 8, 12]
const NAMES = ['SUN', 'MON', 'TUE', 'WED', 'THU', 'FRI', 'SAT']
const ORDER = DAYS.map(([d]) => d)

export const defaultSchedule = () => ({ mode: 'days', time: '04:30', days: [...ORDER], step: 6, minute: 0, cron: '' })

const num = (s, max) => (/^\d{1,2}$/.test(s) && Number(s) <= max ? Number(s) : null)
const pad = (n) => String(n).padStart(2, '0')

function parseDays(field) {
  if (field === '*' || field === '?') return [...ORDER]
  const day = (s) => (NAMES.includes(s.toUpperCase()) ? NAMES.indexOf(s.toUpperCase()) : num(s, 6))
  const set = new Set()
  for (const part of field.split(',')) {
    const ends = part.split('-').map(day)
    if (ends.length > 2 || ends.includes(null)) return null
    const [from, to = from] = ends
    if (from > to) return null
    for (let d = from; d <= to; d++) set.add(d)
  }
  return ORDER.filter((d) => set.has(d))
}

export function parseCron(cron) {
  const custom = { ...defaultSchedule(), mode: 'cron', cron }
  const f = cron.trim().split(/\s+/)
  if (f.length !== 5) return custom
  const [m, h, dom, mon, dow] = f
  const minute = num(m, 59)
  if (minute === null || !['*', '?'].includes(dom) || mon !== '*') return custom
  const days = parseDays(dow)
  if (!days) return custom
  const hour = num(h, 23)
  if (hour !== null) return { ...defaultSchedule(), time: `${pad(hour)}:${pad(minute)}`, days, cron }
  const step = h === '*' ? 1 : /^\*\/\d+$/.test(h) ? Number(h.slice(2)) : 0
  if (HOUR_STEPS.includes(step) && days.length === 7) return { ...defaultSchedule(), mode: 'hours', step, minute, cron }
  return custom
}

// '' = unvollständig (kein Tag oder keine Uhrzeit gewählt)
export function toCron(s) {
  if (s.mode === 'cron') return s.cron.trim()
  if (s.mode === 'hours') return `${Number(s.minute) || 0} ${s.step === 1 ? '*' : '*/' + s.step} * * *`
  const [h, m] = (s.time || '').split(':').map(Number)
  if (!s.days.length || !Number.isInteger(h) || !Number.isInteger(m)) return ''
  return `${m} ${h} * * ${s.days.length === 7 ? '*' : [...s.days].sort().join(',')}`
}

export function describe(cron) {
  const s = parseCron(cron)
  if (s.mode === 'cron') return cron
  if (s.mode === 'hours') {
    return (s.step === 1 ? 'stündlich' : `alle ${s.step} Stunden`) + (s.minute ? ` (Minute ${pad(s.minute)})` : '')
  }
  const set = s.days.join()
  const when = s.days.length === 7 ? 'täglich' : set === '1,2,3,4,5' ? 'Mo–Fr' : set === '6,0' ? 'am Wochenende'
    : DAYS.filter(([d]) => s.days.includes(d)).map(([, l]) => l).join(', ')
  return `${when} um ${s.time}`
}

// „heute 04:30", „morgen 04:30", sonst „Fr., 25.12., 04:30"
export function fmtNext(iso, now = new Date()) {
  if (!iso) return ''
  const d = new Date(iso)
  const time = d.toLocaleTimeString('de-DE', { hour: '2-digit', minute: '2-digit' })
  const tomorrow = new Date(now.getFullYear(), now.getMonth(), now.getDate() + 1)
  if (d.toDateString() === now.toDateString()) return `heute ${time}`
  if (d.toDateString() === tomorrow.toDateString()) return `morgen ${time}`
  return `${d.toLocaleDateString('de-DE', { weekday: 'short', day: '2-digit', month: '2-digit' })}, ${time}`
}
