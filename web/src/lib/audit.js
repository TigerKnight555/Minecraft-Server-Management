// Übersetzt Audit-Einträge (Aktion + technische Details) in lesbare Sätze.
// Unbekanntes bleibt sichtbar, wie es gespeichert ist.

export const GROUPS = [
  ['server', 'Server'],
  ['mods', 'Mods'],
  ['backup', 'Backups'],
  ['routine', 'Routinen'],
  ['settings', 'Einstellungen'],
]
const PREFIX = {
  container: 'server', rcon: 'server', version: 'server', 'version-watch': 'server', system: 'server', server: 'server', player: 'server', loader: 'server',
  mods: 'mods', basepack: 'mods', backup: 'backup', routine: 'routine', maintenance: 'routine', settings: 'settings',
}

// "a=1 b=zwei drei" → { a: '1', b: 'zwei drei' }
function pairs(detail) {
  const out = {}
  for (const m of detail.matchAll(/(?:^| )([a-z-]+)=(.*?)(?= [a-z-]+=|$)/g)) out[m[1]] = m[2]
  // Fehlertexte können selbst "x=y" enthalten: err ist immer der Rest
  const err = detail.match(/(?:^| )err=(.*)$/s)
  if (err) out.err = err[1]
  return out
}

const PROFILE = { server: 'Server', client: 'Client-Paket' }
const profile = (p) => PROFILE[p] ?? p
const profiles = (s = '') => s.replace(/[[\]]/g, '').split(' ').filter(Boolean).map(profile).join(' + ')
const count = (n, one, many) => (n === '1' ? `1 ${one}` : `${n} ${many}`)
const files = (added = '') => [...new Set(added.match(/[^\s[\]:]+\.jar/g) ?? [])].join(', ')

const VALUE = { true: 'an', false: 'aus', peaceful: 'Friedlich', easy: 'Einfach', normal: 'Normal', hard: 'Schwer' }

const PLAYER = {
  'whitelist-on': 'Whitelist eingeschaltet', 'whitelist-off': 'Whitelist ausgeschaltet',
  'whitelist-add': '% auf die Whitelist gesetzt', 'whitelist-remove': '% von der Whitelist genommen',
  op: '% zum Operator gemacht', deop: '% ist kein Operator mehr', kick: '% gekickt', ban: '% gesperrt', pardon: '% entsperrt',
}

// Aktion → [Satz, Zusatz]; d = Details als Text, p = als Paare
const TEXT = {
  'container.start': (d, p) => [`${p.container} gestartet`],
  'container.stop': (d, p) => [`${p.container} gestoppt`],
  'container.restart': (d, p) => {
    const mods = p.container?.endsWith(' (mod apply)')
    return [`${p.container?.replace(' (mod apply)', '')} neu gestartet`, mods ? 'um Mod-Änderungen einzuspielen' : '']
  },
  rcon: (d) => ['Befehl ausgeführt', d],
  'version.upgrade': (d, p) => [`Minecraft-Update auf ${p.ziel} gestartet`],
  'version-watch.check': (d) => ['Nach Minecraft-Updates gesucht', d && `Ziel: ${d}`],
  'loader.changed': (d, p) => [`Fabric-Loader von ${p.von} auf ${p.auf} gewechselt`, 'automatisch beim Serverstart'],
  'system.selfupdate': (d, p) => [`MSM-Update auf ${p.tag} gestartet`],
  'server.live': (d) => {
    const [label, value] = d.split(/: (?=[^:]*$)/)
    return [`${label} geändert`, VALUE[value] ?? value]
  },
  'server.icon': (d) => ['Server-Bild geändert', d],
  'server.props.failed': (d) => ['Server-Einstellungen nicht übernommen', d],
  'server.props': (d) => ['Server-Einstellungen geändert, mit Neustart', d],
  player: (d) => {
    const [, action, name, extra] = d.match(/^(\S+?)(?: ([^:]+))?(?:: (.*))?$/s) ?? []
    return PLAYER[action] ? [PLAYER[action].replace('%', name), extra] : [d]
  },
  'mods.check': (d) => [`Mod-Updates gesucht: ${profile(d)}`],
  'mods.stage': (d, p) => [`${count(p.count, 'Mod-Update', 'Mod-Updates')} vorgemerkt: ${profile(p.profile)}`],
  'mods.apply': (d, p) => (p.count
    ? [`${count(p.count, 'Mod-Änderung', 'Mod-Änderungen')} eingespielt: ${profile(p.profile)}`]
    : ['Mod-Änderungen einspielen gestartet', 'Neustart mit 5 Minuten Vorwarnung']),
  'mods.rollback': (d, p) => [`Mods zurückgerollt: ${profile(p.profile)}`, count(p.restored, 'Datei', 'Dateien')],
  'mods.publish': (d) => ['Client-Paket verschicken gestartet', d.match(/\((.*)\)/)?.[1]],
  'mods.publish.ok': (d) => ['Client-Paket verschickt', d.match(/\((.*)\)/)?.[1]],
  'mods.add': (d, p) => ['Mod hinzugefügt', files(p.added) || p.project],
  'mods.upload': (d, p) => [`Mod-Datei hochgeladen: ${profiles(p.profiles)}`, p.file],
  'mods.remove': (d, p) => [`Mod entfernt: ${profile(p.profile)}`, p.file],
  'mods.discard': (d, p) => [`Vorgemerkte Änderung verworfen: ${profile(p.profile)}`, p.file],
  'basepack.apply': (d) => ['Basis-Modpack übernommen', d],
  'basepack.toggle': (d) => ['Mod aus dem Basis-Modpack umgeschaltet', d],
  'basepack.configs': () => ['Auswahl der Configs geändert'],
  'basepack.remove': () => ['Basis-Modpack entfernt'],
  'routine.create': (d) => [`Routine „${d}“ angelegt`],
  'routine.update': (d) => [`Routine „${d}“ geändert`],
  'routine.delete': (d) => [`Routine „${d}“ gelöscht`],
  'routine.run-now': (d) => [`Routine „${d}“ von Hand gestartet`],
  'maintenance.create': (d) => ['Wartungsfenster angelegt', d],
  'maintenance.end-now': (d) => [`Wartungsfenster „${d}“ vorzeitig beendet`],
  'maintenance.delete': (d) => [`Wartungsfenster „${d}“ gelöscht`],
  'backup.restoretest': () => ['Restore-Test von Hand gestartet'],
  'backup.second': () => ['Kopie auf das zweite Backup-Ziel von Hand gestartet'],
  'backup.restore': (d, p) => [`Spielerstand von ${p.spieler} zurückgesetzt`, (p.backup === 'latest' ? 'neuestes Backup' : `Backup ${p.backup?.slice(0, 8)}`) + source(p)],
  'backup.world.reset': (d, p) => ['Ganze Welt zurücksetzen gestartet', `Backup ${p.backup?.slice(0, 8)}${source(p)}`],
  'backup.world.undo': () => ['Zurücksetzen der Welt rückgängig gemacht'],
  'backup.world.discard': () => ['Alte Welt gelöscht'],
  'settings.discord': (d) => [d.startsWith('admin') ? 'Admin-Webhook geändert' : 'Discord-Webhook geändert'],
  'settings.discord.routes': (d) => ['Discord-Meldungen anders verteilt', d],
  'settings.discord.test': () => ['Discord-Testnachricht verschickt'],
  'settings.limits': (d, p) => ['Warnschwellen geändert', `Festplatte ${p.festplatte}, Arbeitsspeicher ${p.speicher}, Ping ${p.ping}, Paketverlust ${p.verlust}, Lags pro Stunde ${p.lags}`],
  'settings.dropbox': (d) => ['Dropbox-Zugang geändert', d.split(' ')[0]],
  'settings.dropbox.test': () => ['Dropbox-Verbindung geprüft', 'in Ordnung'],
  'settings.dropbox.connect': (d) => ['Mit Dropbox verbunden', d.match(/„(.*)“/)?.[1]],
  'settings.modrinth': (d, p) => ['Modrinth-Einstellungen geändert', p.startversion ? `Startversion ${p.startversion}` : d.split(' ')[0]],
  'settings.modrinth.test': () => ['Modrinth-Verbindung geprüft', 'in Ordnung'],
  'settings.clientpack': (d, p) => [`Client-Paket automatisch verschicken: ${p.autoversand === 'true' ? 'an' : 'aus'}`],
  'settings.backup': (d, p) => [`Monatlicher Restore-Test: ${p['restore-test'] === 'true' ? 'an' : 'aus'}`],
}

const source = (p) => (p.ziel === 'second' ? ' vom zweiten Ziel' : '')

const FAILED = {
  'container.start': (p) => `${p.container} ließ sich nicht starten`,
  'container.stop': (p) => `${p.container} ließ sich nicht stoppen`,
  'container.restart': (p) => `${p.container} ließ sich nicht neu starten`,
  rcon: () => 'Befehl fehlgeschlagen',
  'mods.stage': (p) => `Vormerken fehlgeschlagen: ${profile(p.profile)}`,
  'mods.apply': (p) => `Einspielen fehlgeschlagen: ${profile(p.profile)}`,
  'mods.rollback': (p) => `Zurückrollen fehlgeschlagen: ${profile(p.profile)}`,
  'mods.publish': () => 'Client-Paket verschicken fehlgeschlagen',
  'mods.add': () => 'Mod hinzufügen fehlgeschlagen',
  'mods.upload': (p) => `Hochladen fehlgeschlagen: ${p.file}`,
  'basepack.apply': () => 'Basis-Modpack übernehmen fehlgeschlagen',
  'backup.restore': (p) => `Spielerstand von ${p.spieler} zurücksetzen fehlgeschlagen`,
  'settings.discord.test': () => 'Discord-Testnachricht fehlgeschlagen',
  'settings.dropbox.test': () => 'Dropbox-Prüfung fehlgeschlagen',
  'settings.dropbox.connect': () => 'Verbinden mit Dropbox fehlgeschlagen',
  'settings.modrinth.test': () => 'Modrinth-Prüfung fehlgeschlagen',
}

export function describe(entry) {
  const detail = entry.detail ?? ''
  const soft = detail.startsWith('fehlgeschlagen: ')
  const failed = soft || entry.action.endsWith('.failed')
  const action = entry.action.replace(/\.failed$/, '')
  const group = PREFIX[action.split('.')[0]] ?? 'server'
  const p = pairs(detail)
  if (failed && FAILED[action]) {
    return { group, failed, text: FAILED[action](p), detail: soft ? detail.slice(16) : (p.err ?? detail) }
  }
  if (!failed && TEXT[action]) {
    const [text, extra] = TEXT[action](detail, p)
    return { group, failed, text, detail: extra || '' }
  }
  return { group, failed, text: entry.action, detail }
}

// filter: { group, failedOnly, search }
export function select(entries, { group = '', failedOnly = false, search = '' } = {}) {
  const words = search.toLowerCase().split(/\s+/).filter(Boolean)
  return entries
    .map((e) => ({ ...e, ...describe(e), raw: `${e.action} ${e.detail ?? ''}`.trim() }))
    .filter((e) => (!group || e.group === group) && (!failedOnly || e.failed))
    .filter((e) => words.every((w) => `${e.text} ${e.detail} ${e.raw}`.toLowerCase().includes(w)))
}
