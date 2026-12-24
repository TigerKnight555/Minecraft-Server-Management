<script>
  import { onMount } from 'svelte'
  import AddMod from './AddMod.svelte'
  import BasePack from './BasePack.svelte'
  import {
    listMods, checkMods, stageMods, applyMods, rollbackMods,
    versionWatch, versionWatchCheck, publishClientPack, modpackStatus,
    removeInfo, removeMod, discardMod, basepackToggle,
  } from './stream.js'

  let modpack = $state(null)
  async function loadModpack() {
    try {
      modpack = await modpackStatus()
    } catch {
      modpack = null // Feature aus (Route fehlt) oder nicht erreichbar
    }
  }
  onMount(loadModpack)

  async function doPublish(channel) {
    const text = channel === 'modrinth'
      ? 'Client-Paket jetzt als neue Version des Modrinth-Modpacks hochladen?'
      : 'Client-Paket als ZIP zu Dropbox hochladen und den Link in Discord posten?\nVorher einmal Mod-Lizenzen geprüft?'
    if (!confirm(text)) return
    try {
      const res = await publishClientPack(channel)
      info = res.message
      error = ''
      if (channel === 'modrinth') setTimeout(loadModpack, 15000)
    } catch (err) {
      error = err.message
    }
  }

  let profile = $state('server')
  let entries = $state([])
  let watch = $state(null)
  // gewählte Zielversion für „Jetzt prüfen" (Vorauswahl: geprüfte, sonst neueste)
  let target = $state('')
  const tgt = (w) => w?.targetVersion || w?.latestVersion || ''
  let busy = $state(false)
  let error = $state('')
  let info = $state('')

  let updatable = $derived(entries.filter((e) => e.updateVersion && !e.pending && e.source !== 'basepack'))
  // Liste: erst was Aufmerksamkeit braucht (vorgemerkt, Update), dann nach Name
  let filter = $state('')
  const title = (e) => e.name || e.filename
  const rank = (e) => (e.pending || e.staged ? 0 : e.updateVersion && e.source !== 'basepack' ? 1 : e.disabled ? 3 : 2)
  let shown = $derived.by(() => {
    const q = filter.trim().toLowerCase()
    return entries
      .filter((e) => !q || `${e.name ?? ''} ${e.filename}`.toLowerCase().includes(q))
      .sort((a, b) => rank(a) - rank(b) || title(a).localeCompare(title(b), 'de'))
  })
  let stagedCount = $derived(entries.filter((e) => e.pending).length)

  async function load() {
    const p = profile
    try {
      const list = await listMods(p)
      if (p !== profile) return // inzwischen umgeschaltet
      entries = list
      const w = await versionWatch()
      watch = w?.checked ? w : null
      // Wahl im Dropdown behalten (load läuft auch bei Profilwechsel und
      // nach Mod-Änderungen) — nur setzen, wenn leer oder nicht mehr wählbar
      if (!target || !watch?.candidates?.includes(target)) target = tgt(watch)
    } catch (err) {
      error = err.message
    }
  }

  $effect(() => { profile; load() })

  function switchProfile(p) {
    if (p === profile) return
    profile = p
    entries = []
    filter = ''
    error = ''
    info = ''
  }

  async function run(fn, okMsg) {
    busy = true
    error = ''
    info = ''
    try {
      const result = await fn()
      info = okMsg(result)
      entries = await listMods(profile)
    } catch (err) {
      error = err.message
    } finally {
      busy = false
    }
  }

  const doCheck = () => run(() => checkMods(profile).then((e) => (entries = e)),
    () => 'Update-Check abgeschlossen')
  const doStageAll = () => run(() => stageMods(profile, []),
    (r) => `${r.staged} Update(s) heruntergeladen, geprüft und vorgemerkt`)
  const doStageOne = (f) => run(() => stageMods(profile, [f]),
    (r) => `${r.staged} Update vorgemerkt`)
  // Rollback leert den Update-Cache (Dateien haben sich geändert) — danach
  // gleich neu prüfen, sonst steht die Liste leer da.
  const doRollback = () => {
    const server = profile === 'server'
    const msg = server
      ? 'Letzte Mod-Änderung am Server zurücknehmen? Wirksam erst nach einem Server-Neustart.'
      : 'Letzte Änderung am Client-Paket zurücknehmen? Wird beim nächsten Neustart an die Spieler verteilt.'
    if (!confirm(msg)) return
    run(async () => {
      const r = await rollbackMods(profile)
      await checkMods(profile).catch(() => null)
      return r
    }, (r) => `${r.restored} Datei(en) zurückgerollt` + (server ? ' — Neustart nötig' : ''))
  }
  const doApply = () => {
    const restart = profile === 'server'
    const msg = restart
      ? 'Vorgemerkte Änderungen einspielen? Der Server startet mit 5 Minuten Vorwarnung neu.'
      : 'Vorgemerkte Updates ins Client-Paket einsetzen?'
    if (!confirm(msg)) return
    run(() => applyMods(profile, restart),
      (r) => r.message ?? `${r.applied} Update(s) eingesetzt (Backup ${r.backup})`)
  }
  const doWatchCheck = () => run(async () => {
    // neueste gewählt = Standard, Server merkt sich dann keine Wahl
    const v = target && target !== watch?.latestVersion ? target : ''
    watch = await versionWatchCheck(v)
    target = tgt(watch)
  }, () => `Versions-Check für ${tgt(watch)} abgeschlossen`)

  const profileLabel = (p) => (p === 'server' ? 'Server' : 'Client-Paket')

  async function doRemove(e) {
    let info
    try {
      info = await removeInfo(profile, e.filename)
    } catch (err) {
      error = err.message
      return
    }
    let msg = `${info.name} aus dem ${profileLabel(profile)} entfernen?`
    if (profile === 'server') msg += '\nWird beim nächsten Neustart wirksam (Datei wandert ins Backup, Rollback möglich).'
    if (info.dependents.length) msg += `\n\n⚠️ Wird gebraucht von: ${info.dependents.join(', ')}`
    if (!confirm(msg)) return
    const also = info.alsoIn.filter((a) => confirm(`${info.name} auch aus dem ${profileLabel(a.profile)} entfernen?`))
    run(async () => {
      await removeMod(profile, e.filename)
      for (const a of also) await removeMod(a.profile, a.filename)
    }, () => (profile === 'server' ? 'Entfernen vorgemerkt' : 'Entfernt') + (also.length ? ' (auch im anderen Profil)' : ''))
  }

  let basePack = $state(null)
  const doTogglePack = (e) => run(async () => {
    await basepackToggle(e.packKey, !!e.disabled)
    basePack?.reload() // Zähler „abgeschaltet“ im Basis-Pack-Bereich aktualisieren
  },
    () => (e.disabled ? `${e.name || e.filename} angeschaltet` : `${e.name || e.filename} abgeschaltet`)
      + ' — wird beim nächsten Neustart an die Spieler verteilt')

  const doDiscard = (e) => run(() => discardMod(profile, e.filename), () => `Vormerkung für ${e.name || e.filename} verworfen`)
  // Mod → Profile; ein Mod kann auf dem Server und im Client-Paket fehlen
  const modList = (list) =>
    Object.entries(list).map(([m, ps]) => `${m} (${ps.map((p) => (p === 'server' ? 'Server' : 'Client')).join(' + ')})`).join(', ')
</script>

<div class="panel wide">
  <h2>Minecraft-Version</h2>
  {#if watch}
    <div class="watch">
      {#if watch.newerAvailable}
        <div class="watch-line">
          <strong>{tgt(watch)} geprüft</strong> (aktuell {watch.currentVersion}{tgt(watch) !== watch.latestVersion ? `, neueste ${watch.latestVersion}` : ''}) —
          Loader {watch.loaderReady ? '✓' : '✗'}
          {#each watch.profiles as p (p.profile)}
            {' · '}{p.profile === 'server' ? 'Server' : 'Client'}-Mods {p.ready}/{p.total}
          {/each}
          {#if watch.requiredJava}{' · '}braucht Java {watch.requiredJava}{/if}
        </div>
        {#if Object.keys(watch.stragglers ?? {}).length}
          <div class="stragglers">
            Nachzügler: {modList(watch.stragglers)}
          </div>
        {/if}
        {#if Object.keys(watch.unchecked ?? {}).length}
          <div class="stragglers">
            Konnte nicht geprüft werden: {modList(watch.unchecked)}. Modrinth hat nicht geantwortet, bitte später noch mal prüfen.
          </div>
        {/if}
      {:else}
        <div class="watch-line ok-text">Aktuell — {watch.currentVersion} ist die neueste Release.</div>
      {/if}
      {#if watch.newerAvailable && watch.basepack}
        <div class="dim-sm">
          Basis-Modpack {watch.basepack.name}:
          {#if watch.basepack.error}konnte nicht geprüft werden
          {:else if watch.basepack.ready}bereit für {tgt(watch)}
          {:else}noch nicht für {tgt(watch)}{/if}
        </div>
      {/if}
      <div class="dim-sm">Geprüft: {new Date(watch.checked).toLocaleString('de-DE')}</div>
    </div>
  {:else}
    <div class="empty">Noch kein Versions-Check gelaufen.</div>
  {/if}
  <div class="row">
    {#if watch?.candidates?.length > 1}
      <label class="dim-sm">Zielversion
        <select bind:value={target} disabled={busy}>
          {#each watch.candidates as c (c)}
            <option value={c}>{c}{c === watch.latestVersion ? ' (neueste)' : ''}</option>
          {/each}
        </select>
      </label>
    {/if}
    <button class="btn" onclick={doWatchCheck} disabled={busy}>Jetzt prüfen</button>
  </div>
</div>

<AddMod onchange={load} />

<div class="profiles wide" role="group" aria-label="Mods anzeigen für">
  <button class={profile === 'server' ? 'active' : ''} aria-pressed={profile === 'server'} disabled={busy} onclick={() => switchProfile('server')}>Server-Mods</button>
  <button class={profile === 'client' ? 'active' : ''} aria-pressed={profile === 'client'} disabled={busy} onclick={() => switchProfile('client')}>Client-Paket (Spieler)</button>
</div>

{#if profile === 'client'}<BasePack bind:this={basePack} onchange={load} />{/if}

<div class="panel wide">
  <h2>{profile === 'server' ? 'Server-Mods' : 'Client-Paket'}{entries.length ? ` (${entries.length})` : ''}</h2>

  {#if error}<div class="err-msg">{error}</div>{/if}
  {#if info}<div class="info-msg">{info}</div>{/if}

  <div class="mod-actions">
    <button class="btn" onclick={doCheck} disabled={busy}>Updates prüfen</button>
    <button class="btn" onclick={doStageAll} disabled={busy || updatable.length === 0}>
      Alle Updates vormerken ({updatable.length})
    </button>
    <button class="btn accent" onclick={doApply} disabled={busy || stagedCount === 0}>
      {profile === 'server' ? 'Anwenden + Neustart' : 'Anwenden'} ({stagedCount})
    </button>
    <button class="btn danger" onclick={doRollback} disabled={busy}>Letzte Änderung zurücknehmen</button>
    {#if profile === 'client'}
      <button class="btn" onclick={() => doPublish('dropbox')} disabled={busy}>Client-Paket veröffentlichen (Dropbox)</button>
      {#if modpack?.ready}
        <button class="btn" onclick={() => doPublish('modrinth')} disabled={busy}>Modpack veröffentlichen (Modrinth)</button>
      {/if}
    {/if}
  </div>

  {#if profile === 'client' && modpack?.ready}
    <div class="dim-sm">
      Modrinth-Modpack: {modpack.version ? `zuletzt ${modpack.version} (MC ${modpack.mc} · Fabric ${modpack.loader})` : 'noch nicht veröffentlicht'}
      {#if modpack.projectUrl} · <a href={modpack.projectUrl} target="_blank" rel="noreferrer">Projektseite</a>{/if}
    </div>
    {#if modpack.omitted?.length}
      <div class="warn-msg">⚠️ Nicht im Modpack (nicht auf Modrinth): {modpack.omitted.join(', ')}</div>
    {/if}
    {#if modpack.lastError}
      <div class="err-msg">Letzter Modpack-Versand fehlgeschlagen: {modpack.lastError}</div>
    {/if}
  {/if}

  {#if entries.length === 0}
    <div class="empty">Keine Daten — „Updates prüfen" ausführen.</div>
  {:else}
    {#if entries.length > 8}
      <input class="filter" type="search" bind:value={filter} placeholder="Mod in der Liste suchen" aria-label="Mod in der Liste suchen" />
    {/if}
    {#if shown.length === 0}<div class="empty">Keine Mod passt zu „{filter}".</div>{/if}
    <table class="mod-table stack">
      <thead>
        <tr><th>Mod</th><th>Version</th><th>Status</th><th></th></tr>
      </thead>
      <tbody>
        {#each shown as e (e.packKey ? 'bp:' + e.packKey + (e.disabled ? ':off' : '') : e.category + '/' + e.filename)}
          <tr class={e.disabled || !e.managed ? 'unmanaged' : ''}>
            <td>
              <strong>{title(e)}</strong>{#if e.source === 'basepack'} <span class="badge staged">Basis-Pack</span>{/if}
              <div class="file">{e.name ? e.filename : ''}{e.category !== 'mods' ? ' · ' + e.category : ''}</div>
            </td>
            <td class="mono">{e.version || '?'}</td>
            <td>
              {#if e.disabled}
                <span class="badge unmanaged">aus</span>
              {:else if e.pending === 'add'}
                <span class="badge staged">neu · vorgemerkt</span>
              {:else if e.pending === 'remove'}
                <span class="badge remove">wird entfernt</span>
              {:else if e.staged}
                <span class="badge staged">Update vorgemerkt</span>
              {:else if e.updateVersion}
                <span class="badge update">→ {e.updateVersion}</span>
              {:else if e.managed}
                <span class="badge ok">aktuell</span>
              {:else}
                <span class="badge unmanaged" title="Nicht auf Modrinth gefunden — wird nie angefasst">unverwaltet</span>
              {/if}
            </td>
            <td class="row-actions">
              {#if e.source === 'basepack'}
                <button class="btn sm" role="switch" aria-checked={!e.disabled} aria-label="{e.name || e.filename} im Client-Paket"
                  onclick={() => doTogglePack(e)} disabled={busy || !e.packKey}>{e.disabled ? 'Anschalten' : 'Abschalten'}</button>
              {:else if e.pending}
                <button class="btn sm" onclick={() => doDiscard(e)} disabled={busy}>Verwerfen</button>
              {:else}
                {#if e.updateVersion}
                  <button class="btn sm" onclick={() => doStageOne(e.filename)} disabled={busy}>Update vormerken</button>
                {/if}
                <button class="btn sm danger" onclick={() => doRemove(e)} disabled={busy}>Entfernen</button>
              {/if}
            </td>
          </tr>
        {/each}
      </tbody>
    </table>
  {/if}
</div>

<style>
  .profiles { grid-column: 1 / -1; display: flex; gap: 0.4rem; border-bottom: 2px solid var(--panel-border); }
  .profiles button {
    background: none; border: none; border-bottom: 3px solid transparent; margin-bottom: -2px;
    color: var(--text-dim); padding: 0.6rem 1rem; cursor: pointer; font-size: 1rem; font-weight: 600;
  }
  .profiles button:hover { color: var(--text); }
  .profiles button.active { color: var(--text); border-bottom-color: var(--accent); }
  .file { font-family: ui-monospace, monospace; font-size: 0.72rem; color: var(--text-dim); overflow-wrap: anywhere; }
  .filter { width: min(22rem, 100%); margin-bottom: 0.6rem; }
  .watch-line { font-size: 0.95rem; margin-bottom: 0.3rem; }
  .ok-text { color: var(--accent); }
  .stragglers { font-size: 0.8rem; color: var(--warn); margin-bottom: 0.3rem; }
  .dim-sm { font-size: 0.75rem; color: var(--text-dim); }
  .mod-actions { display: flex; gap: 0.5rem; margin-bottom: 0.8rem; flex-wrap: wrap; }
  .btn {
    background: var(--panel-border); border: none; border-radius: 5px;
    color: var(--text); padding: 0.4rem 0.9rem; cursor: pointer; font-size: 0.85rem;
    margin-top: 0.4rem;
  }
  .btn:hover { background: #3a4552; }
  .btn:disabled { opacity: 0.4; cursor: default; }
  .btn.accent { background: var(--accent); color: #0f1419; font-weight: 600; }
  .btn.danger:hover { background: var(--err); color: #0f1419; }
  .btn.sm { padding: 0.2rem 0.6rem; font-size: 0.75rem; margin: 0; }
  .mod-table { width: 100%; border-collapse: collapse; font-size: 0.85rem; }
  .mod-table th {
    text-align: left; color: var(--text-dim); font-weight: 500;
    padding: 0.4rem 0.6rem; border-bottom: 1px solid var(--panel-border);
  }
  .mod-table td { padding: 0.45rem 0.6rem; border-bottom: 1px solid var(--panel-border); }
  .mod-table tr.unmanaged td { opacity: 0.55; }
  .mono { font-family: ui-monospace, monospace; font-size: 0.8rem; }
  .badge {
    display: inline-block; padding: 0.1rem 0.5rem; border-radius: 10px;
    font-size: 0.72rem; font-weight: 600;
  }
  .badge.ok { background: #1c3829; color: var(--accent); }
  .badge.update { background: #3a2f14; color: var(--warn); }
  .badge.staged { background: #14293a; color: #60a5fa; }
  .badge.unmanaged { background: var(--panel-border); color: var(--text-dim); }
  .badge.remove { background: #3a1c1c; color: var(--err); }
  .row { display: flex; gap: 0.6rem; align-items: center; flex-wrap: wrap; margin-top: 0.5rem; }
  .row select { margin-left: 0.4rem; }
  .row-actions { white-space: nowrap; }
  .row-actions .btn { margin-right: 0.3rem; }
  .warn-msg { color: var(--warn); font-size: 0.85rem; margin: 0.3rem 0; }
  .err-msg { color: var(--err); font-size: 0.85rem; margin-bottom: 0.6rem; }
  .info-msg { color: var(--accent); font-size: 0.85rem; margin-bottom: 0.6rem; }
</style>
