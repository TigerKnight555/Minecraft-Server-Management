<script>
  // Backups: wann zuletzt gesichert, was liegt im Archiv, Spielerstand aus
  // einem wählbaren Zeitpunkt zurückholen.
  import { onMount } from 'svelte'
  import {
    mc, listRoutines, recentRuns, runRoutine,
    listSnapshots, listRestorePlayers, playerVersions, restorePlayer,
    restoreTestStatus, startRestoreTest, selfBackupStatus,
    secondBackupStatus, startSecondBackup,
    worldStatus, resetWorld, undoWorld, discardWorld, getSettings, saveSettings,
  } from './stream.js'
  import { describe, fmtNext } from './schedule.js'

  let routine = $state(null) // eingeschaltete Backup-Routine, sonst irgendeine
  let lastRun = $state(null)
  let runInfo = $state('')
  let self = $state(null) // MSM-Daten im Backup

  let target = $state('') // woher wiederhergestellt wird: '' = NAS, 'second'
  let from = $derived(target ? ' vom zweiten Ziel' : '')
  let snaps = $state(null)
  let snapsBusy = $state(false)
  let snapsError = $state('')
  let showAll = $state(false)

  let players = $state([])
  let uuid = $state('')
  let versions = $state(null)
  let versionsBusy = $state(false)
  let restoring = $state('')
  let error = $state('')
  let done = $state('')

  let player = $derived(players.find((p) => p.uuid === uuid))
  let playerName = $derived(player?.name || uuid)
  let online = $derived(!!player?.name && !!$mc?.players?.includes(player.name))

  // Restore-Test
  let test = $state(null)
  let settings = $state(null)
  let testError = $state('')
  let nextTest = $derived.by(() => {
    if (!settings?.restoreTest) return 'Automatischer Test ist ausgeschaltet.'
    if (test?.last && new Date(test.next) > new Date()) return `Nächster Test: nach dem ersten Backup ab ${new Date(test.next).toLocaleDateString('de-DE')}.`
    return 'Nächster Test: nach dem nächsten Backup.'
  })

  // Kopie auf ein zweites Ziel
  let second = $state(null)
  let secondError = $state('')
  const loadSecond = () => secondBackupStatus().then((s) => (second = s)).catch(() => {})
  async function copyNow() {
    secondError = ''
    try {
      second = await startSecondBackup()
    } catch (err) {
      secondError = err.message
    }
  }

  // Ganze Welt zurücksetzen
  let world = $state(null)
  let worldBusy = $state(false)
  let worldError = $state('')
  let worldLocked = $derived(worldBusy || !!world?.active)

  const loadWorld = () => worldStatus().then((s) => (world = s)).catch(() => {})

  async function worldRun(question, run) {
    if (!confirm(question)) return
    worldBusy = true
    worldError = ''
    try {
      world = await run()
    } catch (err) {
      worldError = err.message
    } finally {
      worldBusy = false
    }
  }

  const reset = (s) => worldRun(`Ganze Welt auf den Stand vom ${fmt(s.time)}${from} zurücksetzen?

Alles, was danach gebaut oder gesammelt wurde, ist dann weg, auch Inventare und Positionen aller Spieler. Mods und Einstellungen bleiben, wie sie jetzt sind.

MSM holt die Welt zuerst aus dem Backup und prüft sie. Erst dann stoppt der Server für kurze Zeit; sind Spieler online, werden sie 5 Minuten vorher gewarnt. Die jetzige Welt wird aufgehoben, du kannst das Zurücksetzen also rückgängig machen.`, () => resetWorld(s.id, target))

  const undo = () => worldRun(`Zurücksetzen rückgängig machen?

Die Welt von vorher kommt wieder. Alles, was seit dem Zurücksetzen gespielt wurde, geht dabei endgültig verloren. Der Server wird dafür kurz gestoppt.`, undoWorld)

  const discard = () => worldRun(`Die Welt von vor dem Zurücksetzen endgültig löschen?

Das gibt Speicherplatz frei. Danach lässt sich das Zurücksetzen nicht mehr rückgängig machen.`, discardWorld)

  const loadTest = () => restoreTestStatus().then((s) => (test = s)).catch(() => {})

  async function testNow() {
    if (!confirm('Restore-Test jetzt starten?\n\nMSM holt das neueste Backup in einen Testordner, prüft es und löscht den Ordner wieder. Deine Welt wird nicht verändert. Das kann einige Minuten dauern und den Server etwas ausbremsen.')) return
    testError = ''
    try {
      test = await startRestoreTest()
    } catch (err) {
      testError = err.message
    }
  }

  async function setTest(e) {
    const box = e.currentTarget
    testError = ''
    try {
      settings = (await saveSettings({ restoreTest: box.checked })).view
    } catch (err) {
      testError = err.message
    } finally {
      box.checked = settings.restoreTest
    }
  }

  async function loadStatus() {
    loadTest()
    loadWorld()
    loadSecond()
    selfBackupStatus().then((s) => (self = s)).catch(() => {})
    try {
      const rs = (await listRoutines()).filter((r) => r.kind === 'backup')
      routine = rs.find((r) => r.enabled) ?? rs[0] ?? null
      const ids = rs.map((r) => r.id)
      lastRun = (await recentRuns()).find((r) => ids.includes(r.routineId)) ?? null
    } catch { /* Kopfbereich bleibt leer, Archiv funktioniert trotzdem */ }
  }

  async function loadSnapshots(refresh) {
    const t = target
    snapsBusy = true
    snapsError = ''
    try {
      const list = await listSnapshots(refresh, t)
      if (t === target) snaps = list
    } catch (err) {
      if (t === target) snapsError = err.message
    } finally {
      if (t === target) snapsBusy = false
    }
  }

  function setTarget(t) {
    if (t === target) return
    target = t
    snaps = null
    showAll = false
    loadSnapshots(false)
    choose()
  }

  const loadPlayers = () => listRestorePlayers().then((p) => (players = p)).catch(() => (players = []))

  onMount(() => {
    getSettings().then((s) => (settings = s.view)).catch(() => {})
    loadStatus()
    loadPlayers()
    loadSnapshots(false)
    const t = setInterval(loadStatus, 15000)
    const t2 = setInterval(() => world?.active && loadWorld(), 3000)
    return () => {
      clearInterval(t)
      clearInterval(t2)
    }
  })

  async function choose() {
    const id = uuid
    const t = target
    const same = () => id === uuid && t === target
    versions = null
    error = ''
    done = ''
    versionsBusy = false
    if (!id) return
    versionsBusy = true
    try {
      const v = await playerVersions(id, t)
      if (same()) versions = v
    } catch (err) {
      if (same()) error = err.message
    } finally {
      if (same()) versionsBusy = false
    }
  }

  // sekundengenau: Restore übernimmt die Dateizeit aus dem Backup
  const sec = (t) => Math.floor(new Date(t).getTime() / 1000)
  const isCurrent = (v) => !!player?.lastSaved && sec(v.saved) === sec(player.lastSaved)

  async function restore(v) {
    if (!confirm(`${playerName} auf den Stand vom ${fmt(v.saved)}${from} zurücksetzen?\n\nInventar, Position und Erfahrung werden ersetzt. Der jetzige Stand wird vorher gesichert.`)) return
    restoring = v.snapshot
    error = ''
    done = ''
    try {
      await restorePlayer(uuid, v.snapshot, target)
      done = `${playerName} hat wieder den Stand vom ${fmt(v.saved)}.`
      await loadPlayers()
    } catch (err) {
      error = err.message
    } finally {
      restoring = ''
    }
  }

  async function backupNow() {
    if (!confirm('Jetzt sichern?\n\nDer Minecraft-Server wird dafür gestoppt und danach wieder gestartet.' + (routine.warnMinutes ? ` Spieler werden ${routine.warnMinutes} Minuten vorher gewarnt.` : ''))) return
    try {
      await runRoutine(routine.id)
      runInfo = 'Backup gestartet — das Ergebnis erscheint hier, sobald es fertig ist.'
    } catch (err) {
      runInfo = 'Nicht gestartet: ' + err.message
    }
  }

  const fmt = (t) => new Date(t).toLocaleString('de-DE', { weekday: 'short', day: '2-digit', month: '2-digit', year: 'numeric', hour: '2-digit', minute: '2-digit' })
  function fmtSize(b) {
    if (!b) return '—'
    const u = ['B', 'KB', 'MB', 'GB', 'TB']
    const i = Math.min(Math.floor(Math.log(b) / Math.log(1024)), 4)
    return (b / 1024 ** i).toLocaleString('de-DE', { maximumFractionDigits: i > 2 ? 1 : 0 }) + ' ' + u[i]
  }
  const fmtDur = (s) => (!s ? '—' : s < 60 ? `${s} s` : `${Math.round(s / 60)} min`)
  let shown = $derived(showAll ? snaps ?? [] : (snaps ?? []).slice(0, 7))
</script>

<div class="panel wide">
  <h2>Sicherung</h2>
  {#if lastRun}
    <p class={lastRun.ok ? 'ok-msg' : 'err-msg'}>
      {lastRun.ok ? '✔ Letzter Lauf erfolgreich' : '✖ Letzter Lauf fehlgeschlagen'}: {fmt(lastRun.time)}
    </p>
    <p class="dim">{lastRun.message}</p>
  {:else if snaps?.length && !target}
    <p>Letztes Backup: <strong>{fmt(snaps[0].time)}</strong></p>
  {/if}
  {#if self?.state === 'ok'}
    <p class="dim">✔ MSM selbst (Einstellungen, Routinen, .env, Client-Paket) ist mitgesichert: {fmt(self.time)}</p>
  {:else if self?.state}
    <p class="warn-msg">⚠ MSM selbst (Einstellungen, Routinen, .env, Client-Paket) wurde nicht mitgesichert. {self.message}</p>
    {#if self.command}
      <p class="dim">Führe einmal auf dem Server im MSM-Ordner aus: <br /><code>{self.command}</code><br />Danach ist MSM ab dem nächsten Backup dabei.</p>
    {/if}
    {#if self.lastOk}<p class="dim">Zuletzt gesichert: {fmt(self.lastOk)}</p>{/if}
  {/if}
  {#if routine}
    <p class="dim">
      Routine „{routine.name}": {describe(routine.cron)}{routine.enabled ? (routine.next ? ` · nächster Lauf: ${fmtNext(routine.next)}` : '') : ' · ausgeschaltet'}
    </p>
    <button class="btn" onclick={backupNow}>Jetzt sichern</button>
    {#if runInfo}<p class="dim" role="status">{runInfo}</p>{/if}
  {:else}
    <p class="warn-msg">Es gibt keine Backup-Routine. Lege im Tab „Routinen" eine vom Typ „Backup" an.</p>
  {/if}
</div>

{#if world?.active || world?.rescue || world?.last}
  <div class="panel wide">
    <h2>Ganze Welt zurücksetzen</h2>
    {#if world.active}
      <p role="status">⏳ {world.step} …</p>
      <p class="dim">Läuft auf dem Server weiter, auch wenn du diese Seite schließt.</p>
    {:else}
      {#if world.last}
        <p class={world.last.ok ? 'ok-msg' : 'err-msg'} role="status">{world.last.ok ? '✔' : '✖'} {fmt(world.last.time)}: {world.last.message}</p>
      {/if}
      {#if world.rescue}
        <p>Die Welt von vor dem Zurücksetzen ist noch da und belegt Speicherplatz.</p>
        <div class="row">
          <button class="btn" onclick={undo} disabled={worldLocked}>Rückgängig machen</button>
          <button class="btn" onclick={discard} disabled={worldLocked}>{worldBusy ? 'Läuft …' : 'Alte Welt löschen'}</button>
        </div>
      {/if}
    {/if}
  </div>
{/if}

{#if second}
  <div class="panel wide">
    <h2>Zweites Backup-Ziel</h2>
    {#if !second.configured}
      <p>Alle Backups liegen nur an einem Ort. Geht das NAS kaputt, sind sie weg.</p>
      <details>
        <summary>Zweites Ziel einrichten (einmalig, auf dem Server)</summary>
        <ol>
          <li>Ein eigenes Laufwerk einhängen, z. B. eine USB-Platte unter <code>/mnt/mc-backups2</code>.</li>
          <li>In der <code>.env</code> im MSM-Ordner eintragen: <code>MSM_BACKUP2_PATH=/mnt/mc-backups2</code></li>
          <li>Dort ausführen: <code>{second.command}</code></li>
        </ol>
      </details>
    {:else}
      {#if second.running}
        <p role="status">⏳ Kopie läuft. Beim ersten Mal kann das Stunden dauern, Minecraft läuft normal weiter.</p>
      {:else if second.state === 'ok'}
        <p class="ok-msg">✔ Letzte Kopie: {fmt(second.time)}</p>
      {:else if second.state === 'failed'}
        <p class="err-msg">✖ {fmt(second.time)}: {second.message}</p>
        <p class="dim">{second.lastOk ? `Letzte gelungene Kopie: ${fmt(second.lastOk)}` : 'Bisher gibt es keine gelungene Kopie.'}</p>
      {:else}
        <p>Eingerichtet, aber noch nicht gelaufen.</p>
      {/if}
      <p class="dim">MSM kopiert das Archiv nach jedem gelungenen Backup von selbst.</p>
      <div class="row"><button class="btn" onclick={copyNow} disabled={second.running}>Jetzt kopieren</button></div>
      {#if secondError}<p class="err-msg" role="alert">✖ {secondError}</p>{/if}
      {#if !second.restore}
        <p class="warn-msg">⚠ Fällt das NAS aus, kann MSM von hier noch nicht wiederherstellen.</p>
        <p class="dim">Führe einmal auf dem Server im MSM-Ordner aus: <br /><code>{second.command}</code></p>
      {/if}
    {/if}
  </div>
{/if}

{#if test && settings}
  <div class="panel wide">
    <h2>Restore-Test</h2>
    <p class="dim">Einmal im Monat holt MSM das neueste Backup vollständig in einen Testordner und prüft, ob die Welt brauchbar ist. Deine Welt wird nicht verändert.</p>
    {#if test.running}
      <p role="status">Test läuft … Das kann einige Minuten dauern. Solange lassen sich keine Spieler zurücksetzen.</p>
    {:else if test.last}
      <p class={test.last.state === 'ok' ? 'ok-msg' : test.last.state === 'blocked' ? 'warn-msg' : 'err-msg'}>
        {test.last.state === 'ok' ? '✔ Bestanden' : test.last.state === 'blocked' ? '⚠ Nicht möglich' : '✖ Fehlgeschlagen'}: {fmt(test.last.time)}
      </p>
      <p>{test.last.message}</p>
      {#if test.last.state === 'ok'}<p class="dim">Geprüft: Backup vom {fmt(test.last.backup)} · Dauer: {fmtDur(test.last.seconds)}</p>{/if}
    {:else}
      <p>Bisher noch nicht getestet.</p>
    {/if}
    {#if test.note && !test.running}<p class="warn-msg">{test.note}</p>{/if}
    {#if testError}<p class="err-msg" role="alert">✖ {testError}</p>{/if}
    <p class="dim">{nextTest}</p>
    <label class="check"><input type="checkbox" checked={settings.restoreTest} onchange={setTest} /> Jeden Monat automatisch testen</label>
    <button class="btn" onclick={testNow} disabled={test.running}>Jetzt testen</button>
    <p class="dim">
      {settings.adminChannel
        ? 'Bei Problemen bekommt nur der Admin-Channel eine Meldung, die Spieler nicht.'
        : 'Bei Problemen gibt es nur hier einen Hinweis. Für eine Discord-Meldung trage unter „Einstellungen" einen Admin-Webhook ein. An die Spieler geht nichts.'}
    </p>
  </div>
{/if}

{#snippet useSecond()}
  {#if !target && second?.restore}
    <button class="btn" onclick={() => setTarget('second')}>Zweites Ziel verwenden</button>
  {/if}
{/snippet}

{#if second?.restore}
  <div class="panel wide">
    <h2>Wiederherstellen aus</h2>
    <div class="row" role="group" aria-label="Wiederherstellen aus">
      {#each [['', 'NAS'], ['second', 'Zweites Ziel']] as [t, label] (t)}
        <button class="btn" class:active={target === t} aria-pressed={target === t} onclick={() => setTarget(t)} disabled={!!restoring || worldLocked}>{label}</button>
      {/each}
    </div>
    <p class="dim">Gilt für „Spieler zurücksetzen" und „Vorhandene Backups". Das zweite Ziel hilft, wenn das NAS ausgefallen ist.</p>
  </div>
{/if}

<div class="panel wide">
  <h2>Spieler zurücksetzen</h2>
  <p class="dim">Holt Inventar, Position und Erfahrung eines Spielers aus einem früheren Backup. Die Welt bleibt unverändert.</p>
  <select bind:value={uuid} onchange={choose} disabled={!!restoring || !players.length} aria-label="Spieler">
    <option value="">{players.length ? '— Spieler wählen —' : 'Keine Spielerdaten gefunden'}</option>
    {#each players as p (p.uuid)}
      <option value={p.uuid}>{p.name || `(unbekannt) ${p.uuid}`}</option>
    {/each}
  </select>
  {#if online}<p class="warn-msg">{playerName} ist gerade online und muss den Server zuerst verlassen.</p>{/if}
  {#if done}<p class="ok-msg" role="status">✔ {done}</p>{/if}
  {#if error}<p class="err-msg" role="alert">✖ {error}</p>{/if}
  {#if error && !versions}{@render useSecond()}{/if}
  {#if versionsBusy}
    <p class="dim" role="status">Durchsuche alle Backups nach {playerName} …</p>
  {:else if versions?.length === 0}
    <p class="empty">In keinem Backup gibt es Daten von {playerName}.</p>
  {:else if versions}
    <table class="tbl stack">
      <thead><tr><th>Stand vom</th><th>Enthalten in</th><th>Größe</th><th></th></tr></thead>
      <tbody>
        {#each versions as v (v.snapshot)}
          <tr>
            <td><strong>{fmt(v.saved)}</strong>{#if isCurrent(v)} <span class="badge">jetziger Stand</span>{/if}</td>
            <td class="dim">{v.backups === 1 ? `Backup vom ${fmt(v.backup)}` : `${v.backups} Backups, zuletzt ${fmt(v.backup)}`}</td>
            <td class="dim">{fmtSize(v.size)}</td>
            <td>
              {#if !isCurrent(v)}
                <button class="btn" onclick={() => restore(v)} disabled={online || !!restoring}>{restoring === v.snapshot ? 'Läuft …' : 'Zurücksetzen'}</button>
              {/if}
            </td>
          </tr>
        {/each}
      </tbody>
    </table>
  {/if}
</div>

<div class="panel wide">
  <h2>Vorhandene Backups{target ? ' auf dem zweiten Ziel' : ''}{snaps?.length ? ` (${snaps.length})` : ''}</h2>
  <p class="dim">
    {world?.rescue
      ? 'Zurücksetzen geht erst wieder, wenn du das letzte rückgängig gemacht oder die alte Welt gelöscht hast.'
      : 'Mit „Welt zurücksetzen" bekommt der Server die ganze Welt samt aller Spielerstände aus diesem Backup.'}
  </p>
  {#if worldError}<p class="err-msg" role="alert">✖ {worldError}</p>{/if}
  {#if snapsError}
    <p class="err-msg" role="alert">✖ {snapsError}</p>
    {@render useSecond()}
  {/if}
  {#if !snaps && snapsBusy}
    <p class="dim" role="status">Lese das Backup-Archiv …</p>
  {:else if snaps?.length === 0}
    <p class="empty">Noch kein Backup vorhanden.</p>
  {:else if snaps}
    <table class="tbl stack">
      <thead><tr><th>Zeitpunkt</th><th>Umfang</th><th>Neu dazugekommen</th><th>Dauer</th><th></th></tr></thead>
      <tbody>
        {#each shown as s (s.id)}
          <tr>
            <td><strong>{fmt(s.time)}</strong></td>
            <td data-label="Umfang">{fmtSize(s.size)}</td>
            <td data-label="Neu dazugekommen">{fmtSize(s.added)}</td>
            <td data-label="Dauer">{fmtDur(s.seconds)}</td>
            <td><button class="btn" onclick={() => reset(s)} disabled={worldLocked || !!world?.rescue || !!restoring}>Welt zurücksetzen</button></td>
          </tr>
        {/each}
      </tbody>
    </table>
  {/if}
  <div class="row">
    {#if snaps?.length > 7}
      <button class="btn" onclick={() => (showAll = !showAll)}>{showAll ? 'Weniger anzeigen' : `Alle ${snaps.length} anzeigen`}</button>
    {/if}
    <button class="btn" onclick={() => loadSnapshots(true)} disabled={snapsBusy}>{snapsBusy ? 'Lädt …' : 'Neu laden'}</button>
  </div>
  <p class="dim">Aufbewahrt werden standardmäßig die letzten 7 Tage, 4 Wochen und 6 Monate; ältere Backups löscht der Backup-Lauf.</p>
</div>

<style>
  p { margin: 0.3rem 0; font-size: 0.9rem; }
  .dim { color: var(--text-dim); font-size: 0.8rem; }
  .btn {
    background: var(--panel-border); border: none; border-radius: 5px;
    color: var(--text); padding: 0.4rem 0.9rem; cursor: pointer; font-size: 0.8rem;
  }
  .btn:hover { background: #3a4552; }
  .btn.active { background: var(--accent); color: #0b1a12; font-weight: 600; }
  .btn:disabled { opacity: 0.4; cursor: default; }
  select { max-width: 100%; margin: 0.4rem 0; }
  .check { display: flex; align-items: center; gap: 0.4rem; font-size: 0.85rem; margin: 0.5rem 0; }
  .row { display: flex; gap: 0.5rem; margin: 0.7rem 0 0.4rem; }
  .tbl { width: 100%; border-collapse: collapse; font-size: 0.85rem; margin-top: 0.5rem; }
  .tbl th { text-align: left; color: var(--text-dim); font-weight: 500; padding: 0.4rem 0.6rem; border-bottom: 1px solid var(--panel-border); }
  .tbl td { padding: 0.45rem 0.6rem; border-bottom: 1px solid var(--panel-border); }
  .badge { background: #1c3829; color: var(--accent); border-radius: 10px; padding: 0.1rem 0.5rem; font-size: 0.72rem; }
  summary { cursor: pointer; font-size: 0.85rem; }
  ol { margin: 0.5rem 0 0 1.2rem; font-size: 0.85rem; }
  code { overflow-wrap: anywhere; }
  .ok-msg { color: var(--accent); }
  .warn-msg { color: var(--warn); }
  .err-msg { color: var(--err); overflow-wrap: anywhere; }
  @media (max-width: 760px) { td[data-label]::before { content: attr(data-label) ': '; color: var(--text-dim); } }
</style>
