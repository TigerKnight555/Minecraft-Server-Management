import test from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync, readdirSync } from 'node:fs'
import { describe, select } from './audit.js'

const d = (action, detail = '') => describe({ action, detail })

test('übersetzt typische Einträge', () => {
  assert.deepEqual(d('container.restart', 'container=mc-fabric (mod apply)'), { group: 'server', failed: false, text: 'mc-fabric neu gestartet', detail: 'um Mod-Änderungen einzuspielen' })
  assert.equal(d('mods.add', 'project=AANobbMI added=map[client:[sodium-1.jar api.jar] server:[api.jar]]').detail, 'sodium-1.jar, api.jar')
  assert.equal(d('mods.stage', 'profile=server count=1').text, '1 Mod-Update vorgemerkt: Server')
  assert.equal(d('mods.upload', 'profiles=[server client] file=my mod.jar managed=true').text, 'Mod-Datei hochgeladen: Server + Client-Paket')
  assert.equal(d('mods.upload', 'profiles=[server] file=my mod.jar managed=true').detail, 'my mod.jar')
  assert.equal(d('mods.apply', 'profile=server (angekündigter Neustart, 5 min)').detail, 'Neustart mit 5 Minuten Vorwarnung')
  assert.equal(d('backup.restore', 'spieler=Alex uuid=x backup=latest').text, 'Spielerstand von Alex zurückgesetzt')
  assert.deepEqual([d('server.live', 'Schwierigkeit: hard').text, d('server.live', 'Schwierigkeit: hard').detail], ['Schwierigkeit geändert', 'Schwer'])
  const player = (x) => [d('player', x).text, d('player', x).detail]
  assert.deepEqual(player('kick Steve: Grund: a=b'), ['Steve gekickt', 'Grund: a=b'])
  assert.deepEqual(player('whitelist-on: Steve, Alex'), ['Whitelist eingeschaltet', 'Steve, Alex'])
  assert.equal(player('whitelist-off')[0], 'Whitelist ausgeschaltet')
  assert.deepEqual(d('loader.changed', 'von=0.19.4 auf=0.20.1'), { group: 'server', failed: false, text: 'Fabric-Loader von 0.19.4 auf 0.20.1 gewechselt', detail: 'automatisch beim Serverstart' })
  assert.equal(d('settings.clientpack', 'autoversand=false').text, 'Client-Paket automatisch verschicken: aus')
})

test('Fehler: Grund bleibt vollständig', () => {
  assert.deepEqual(d('container.stop.failed', 'container=mc-fabric err=status 500 code=7 weg'), { group: 'server', failed: true, text: 'mc-fabric ließ sich nicht stoppen', detail: 'status 500 code=7 weg' })
  assert.deepEqual(d('settings.dropbox.test', 'fehlgeschlagen: invalid_grant'), { group: 'settings', failed: true, text: 'Dropbox-Prüfung fehlgeschlagen', detail: 'invalid_grant' })
  assert.equal(d('rcon.failed', 'say hi').detail, 'say hi')
})

test('Unbekanntes bleibt sichtbar', () => {
  assert.deepEqual(d('neu.aktion', 'x=1'), { group: 'server', failed: false, text: 'neu.aktion', detail: 'x=1' })
})

test('Filter', () => {
  const list = [{ id: 3, action: 'mods.check', detail: 'server' }, { id: 2, action: 'rcon', detail: 'say Hallo Welt' }, { id: 1, action: 'rcon.failed', detail: 'list' }]
  const ids = (f) => select(list, f).map((e) => e.id)
  assert.deepEqual(ids(), [3, 2, 1])
  assert.deepEqual(ids({ group: 'server' }), [2, 1])
  assert.deepEqual(ids({ failedOnly: true }), [1])
  assert.deepEqual(ids({ search: 'welt hallo' }), [2])
  assert.deepEqual(ids({ search: 'gibtsnicht' }), [])
})

test('jede im Server protokollierte Aktion hat einen Text', () => {
  const dir = new URL('../../../internal/api/', import.meta.url)
  const actions = new Set()
  for (const f of readdirSync(dir).filter((f) => f.endsWith('.go') && !f.endsWith('_test.go'))) {
    const src = readFileSync(new URL(f, dir), 'utf8')
    for (const m of src.matchAll(/(?:audit\([^"\n]*|worldAction\(w, r, )"([a-z.-]+)"/g)) actions.add(m[1])
  }
  assert.ok(actions.size > 40, `nur ${actions.size} Aktionen gefunden`)
  const missing = [...actions].filter((a) => !a.endsWith('.') && d(a, 'x').text === a)
  assert.deepEqual(missing, [])
})
