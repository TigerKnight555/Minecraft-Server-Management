<script>
  import { onMount, onDestroy } from 'svelte'
  import DropboxConnect from './DropboxConnect.svelte'
  import { parseNotes } from './notes.js'
  import { unsavedSettings, getSettings, saveSettings, testDiscord, testModrinth, testDropbox, selfUpdateStatus, selfUpdateApply } from './stream.js'

  let view = $state(null)
  let loadError = $state('')
  // Felder zeigen immer die aktuell wirksamen Werte (Nutzer-Entscheidung:
  // konfigurierte Werte sind sichtbar). Leeren + Speichern = löschen.
  let fields = $state({})
  let saved = $state({}) // letzter Stand vom Server
  let msg = $state({}) // Meldung je Karte: { ok, text }
  let busy = $state('')

  // Jede Karte speichert nur ihre eigenen Felder
  const CARDS = {
    discord: ['discordWebhook', 'discordAdminWebhook'],
    dropbox: ['dropboxKey', 'dropboxSecret', 'dropboxToken'],
    modrinth: ['modrinthProject', 'modrinthToken', 'modrinthStartVersion'],
  }
  const clean = (v) => (v ?? '').trim()
  const isDirty = (card) => CARDS[card].some((f) => clean(fields[f]) !== clean(saved[f]))
  let dirty = $derived({ discord: isDirty('discord'), dropbox: isDirty('dropbox'), modrinth: isDirty('modrinth') })
  $effect(() => { unsavedSettings.set(dirty.discord || dirty.dropbox || dirty.modrinth || limitsDirty || routesDirty) })
  onDestroy(() => unsavedSettings.set(false))

  // nur die genannten Felder übernehmen — Eingaben in anderen Karten bleiben
  function apply(res, names) {
    view = res.view
    for (const f of names) saved[f] = fields[f] = res.values[f] ?? ''
  }

  onMount(async () => {
    try {
      apply(await getSettings(), Object.values(CARDS).flat())
      resetExtra()
    } catch (err) {
      loadError = err.message
    }
  })

  // Aktion einer Karte ausführen, Ergebnis direkt in der Karte zeigen
  async function act(card, fn) {
    busy = card
    msg[card] = null
    try {
      msg[card] = { ok: true, text: await fn() }
    } catch (err) {
      msg[card] = { ok: false, text: err.message }
    } finally {
      busy = ''
    }
  }

  const save = (card) => act(card, async () => {
    apply(await saveSettings(Object.fromEntries(CARDS[card].map((f) => [f, clean(fields[f])]))), CARDS[card])
    return 'Gespeichert — wirkt sofort.'
  })
  // Warnschwellen und Zustellung: eigene Karten mit Zahlen bzw. Auswahl
  const LIMITS = [
    ['disk', 'Festplatte belegt', '%', 50, 99],
    ['mem', 'Arbeitsspeicher belegt', '%', 50, 99],
    ['rtt', 'Ping ins Internet', 'ms', 20, 2000],
    ['loss', 'Paketverlust', '%', 1, 50],
    ['lags', 'Lags pro Stunde (nur im Dashboard)', '', 1, 100],
  ]
  let limits = $state({})
  let routes = $state({})
  const routesOf = (v) => Object.fromEntries((v?.discordRoutes ?? []).map((g) => [g.id, g.route]))
  function resetExtra() {
    limits = { ...view.limits }
    routes = routesOf(view)
  }
  let limitsDirty = $derived(!!view && LIMITS.some(([k]) => limits[k] !== view.limits[k]))
  let routesDirty = $derived(!!view && view.discordRoutes.some((g) => routes[g.id] !== g.route))
  let limitsDefault = $derived(!!view && LIMITS.every(([k]) => limits[k] === view.limitDefaults[k]))

  const saveLimits = () => act('limits', async () => {
    const bad = LIMITS.find(([k, , , min, max]) => !Number.isInteger(limits[k]) || limits[k] < min || limits[k] > max)
    if (bad) throw new Error(`${bad[1]}: bitte eine ganze Zahl von ${bad[3]} bis ${bad[4]} eintragen.`)
    apply(await saveSettings({ limits: { ...limits } }), [])
    limits = { ...view.limits }
    return 'Gespeichert — wirkt sofort.'
  })
  const saveRoutes = () => act('routes', async () => {
    const changed = view.discordRoutes.filter((g) => routes[g.id] !== g.route).map((g) => [g.id, routes[g.id]])
    apply(await saveSettings({ discordRoutes: Object.fromEntries(changed) }), [])
    routes = routesOf(view)
    return 'Gespeichert — wirkt sofort.'
  })

  const test = (card, fn) => act(card, async () => (await fn()).message)

  // Schalter speichert sofort; bei Fehler springt er zurück
  const setAutoPublish = (e) => {
    const box = e.currentTarget
    act('publish', async () => {
      try {
        apply(await saveSettings({ autoPublish: box.checked }), [])
        return 'Gespeichert.'
      } finally {
        box.checked = view.autoPublish !== false
      }
    })
  }

  // Verbindungs-Dialog; bei Erfolg liefert er den neuen Einstellungs-Stand
  let dbxDialog = $state(false)
  function dbxClosed(res) {
    dbxDialog = false
    if (res?.view) {
      apply(res, CARDS.dropbox)
      msg.dropbox = { ok: true, text: res.message }
    }
  }

  function status(m) {
    if (!m?.set) return 'nicht gesetzt'
    return `Quelle: ${m.source === 'env' ? '.env' : 'Dashboard'}`
  }

  // --- MSM-Selbst-Update ---
  let upd = $state(null)
  let updBusy = $state(false)

  async function loadUpdate(force) {
    try {
      upd = await selfUpdateStatus(force)
    } catch {
      upd = null
    }
  }
  onMount(() => loadUpdate(false))

  // Nach dem Start mitlesen, bis der Host-Helfer ein Ergebnis meldet.
  // Während MSM neu startet, schlägt die Abfrage fehl — das gehört dazu.
  let watching = $state(false)
  let unreachable = $state(false)
  let running = $derived(upd?.result?.state === 'running' && Date.now() - Date.parse(upd.result.time) < 3600e3)
  let updateFailed = $derived(upd?.newer && upd.result?.to === upd.latest && ['failed', 'rolledback', 'broken'].includes(upd.result.state))
  let pollTimer
  onDestroy(() => clearTimeout(pollTimer))

  function watchUpdate(before, version, since = Date.now()) {
    watching = true
    pollTimer = setTimeout(async () => {
      try {
        upd = await selfUpdateStatus(false)
        unreachable = false
      } catch {
        unreachable = true
      }
      const r = upd?.result
      const done = !unreachable && (upd.current !== version || (r && r.time !== before && r.state !== 'running'))
      if (done && upd.current !== version) return location.reload() // neue Oberfläche laden
      if (done || Date.now() - since > 3600e3) {
        watching = false
        msg.update = null
        return
      }
      watchUpdate(before, version, since)
    }, 3000)
  }

  async function applyUpdate() {
    if (!upd?.latest) return
    if (!confirm(`MSM auf ${upd.latest} aktualisieren?

${upd.rollback ? 'Startet die neue Version nicht sauber, kommt die jetzige von selbst zurück. Einstellungen, die du während des Updates änderst, können dabei verloren gehen.' : 'Achtung: Startet die neue Version nicht, musst du sie auf dem Server von Hand zurücknehmen.'} Der Minecraft-Server läuft normal weiter.`)) return
    updBusy = true
    const before = upd.result?.time
    await test('update', () => selfUpdateApply(upd.latest))
    updBusy = false
    if (msg.update?.ok) watchUpdate(before, upd.current)
  }
</script>

{#snippet state(ok, yes, no)}<span class="pill {ok ? 'on' : ''}">{ok ? yes : no}</span>{/snippet}

{#snippet result(card)}
  {#if msg[card]}<p class={msg[card].ok ? 'ok-msg' : 'err-msg'} role="status">{msg[card].ok ? '✔ ' : '✖ '}{msg[card].text}</p>{/if}
{/snippet}

{#snippet saveRow(card)}
  <div class="row">
    <button class="btn accent" onclick={() => save(card)} disabled={!dirty[card] || busy === card}>Speichern</button>
    {#if dirty[card]}<span class="unsaved">● nicht gespeichert</span>{/if}
  </div>
{/snippet}

{#if loadError}
  <div class="panel wide"><div class="err-msg">{loadError}</div></div>
{:else if !view}
  <div class="panel wide"><div class="empty">Lade …</div></div>
{:else}
  <section class="panel">
    <h2>Discord {@render state(view.discordWebhook?.set, 'eingerichtet', 'nicht eingerichtet')}</h2>
    <p class="dim">MSM meldet Neustarts, Updates und Störungen in deinem Discord-Channel.</p>
    <div class="grid">
      <label>Webhook-URL <span class="dim">({status(view.discordWebhook)})</span>
        <input type="text" bind:value={fields.discordWebhook} placeholder="https://discord.com/api/webhooks/…" /></label>
      <label>Admin-Webhook-URL <span class="dim">(optional — {view.discordAdminWebhook?.set ? 'eingerichtet' : view.adminChannel ? 'kommt aus der .env' : 'nicht gesetzt'})</span>
        <input type="text" bind:value={fields.discordAdminWebhook} placeholder="https://discord.com/api/webhooks/…" /></label>
    </div>
    <p class="dim">An den Admin-Webhook gehen Meldungen, die nur dich angehen, zum Beispiel ein gescheiterter Restore-Test. Spieler bekommen sie nie. Nimm dafür einen Channel, den nur du siehst.</p>
    <p class="dim">So bekommst du sie: Discord-Channel → ⚙️ → Integrationen → Webhooks → „Neuer Webhook" → URL kopieren.</p>
    {@render saveRow('discord')}
    <div class="row">
      {#if view.discordWebhook?.set}
        <button class="btn" onclick={() => test('discord', () => testDiscord())} disabled={dirty.discord || busy === 'discord'}>Testnachricht senden</button>
      {/if}
      {#if view.adminChannel}
        <button class="btn" onclick={() => test('discord', () => testDiscord('admin'))} disabled={dirty.discord || busy === 'discord'}>Admin-Testnachricht senden</button>
      {/if}
    </div>
    {@render result('discord')}
    {#if view.discordWebhook?.set || view.adminChannel}
      <details class="howto">
        <summary>Welche Meldung geht wohin?</summary>
        {#if !view.adminChannel}<p class="dim">„Nur Admin“ und „Beide“ gibt es, sobald ein Admin-Webhook gespeichert ist.</p>{/if}
        <div class="routes">
          {#each view.discordRoutes as g (g.id)}
            <label>{g.label}
              <select bind:value={routes[g.id]}>
                <option value="players">Spieler</option>
                <option value="admin" disabled={!view.adminChannel}>Nur Admin</option>
                <option value="both" disabled={!view.adminChannel}>Beide</option>
                <option value="off">Aus</option>
              </select>
            </label>
          {/each}
        </div>
        <p class="dim">Restore-Test, MSM-Update und andere Technik-Meldungen bekommt immer nur der Admin.</p>
        <div class="row">
          <button class="btn accent" onclick={saveRoutes} disabled={!routesDirty || busy === 'routes'}>Auswahl speichern</button>
          {#if routesDirty}<span class="unsaved">● nicht gespeichert</span>{/if}
        </div>
        {@render result('routes')}
      </details>
    {/if}
  </section>

  <section class="panel">
    <h2>Dropbox {@render state(view.dropboxReady, 'eingerichtet', 'nicht verbunden')}</h2>
    <p class="dim">MSM lädt das Client-Paket als ZIP hoch und postet den Link in Discord.</p>
    <div class="row">
      {#if view.dropboxReady}
        <button class="btn" onclick={() => test('dropbox', testDropbox)} disabled={dirty.dropbox || busy === 'dropbox'}>{busy === 'dropbox' ? 'prüfe …' : 'Verbindung prüfen'}</button>
        <button class="btn" class:accent={msg.dropbox?.ok === false} onclick={() => (dbxDialog = true)}>Neu verbinden</button>
      {:else}
        <button class="btn accent" onclick={() => (dbxDialog = true)}>Mit Dropbox verbinden</button>
      {/if}
    </div>
    {@render result('dropbox')}
    {#if dbxDialog}
      <DropboxConnect appKey={fields.dropboxKey} onclose={dbxClosed} />
    {/if}
    <details class="howto">
      <summary>Zugangsdaten von Hand eintragen (normalerweise nicht nötig)</summary>
      <div class="grid">
        <label>App-Key <span class="dim">({status(view.dropboxKey)})</span>
          <input type="text" bind:value={fields.dropboxKey} /></label>
        <label>App-Secret <span class="dim">({status(view.dropboxSecret)} — nach „Mit Dropbox verbinden" nicht nötig)</span>
          <input type="text" bind:value={fields.dropboxSecret} /></label>
        <label>Refresh-Token <span class="dim">({status(view.dropboxToken)})</span>
          <input type="text" bind:value={fields.dropboxToken} /></label>
      </div>
      {@render saveRow('dropbox')}
    </details>
  </section>

  <section class="panel">
    <h2>Modrinth-Modpack {@render state(view.modrinthReady, 'eingerichtet', 'nicht eingerichtet')}</h2>
    <p class="dim">Spieler bekommen Updates über die Modrinth App.</p>
    <div class="grid">
      <label>Projekt (Slug oder ID) <span class="dim">({status(view.modrinthProject)})</span>
        <input type="text" bind:value={fields.modrinthProject} placeholder="mein-server-pack" /></label>
      <label>Personal Access Token <span class="dim">({status(view.modrinthToken)})</span>
        <input type="text" bind:value={fields.modrinthToken} placeholder="mrp_…" /></label>
      <label>Startversion <span class="dim">(Standard 1.0.0 — gilt nur für die erste Veröffentlichung)</span>
        <input type="text" bind:value={fields.modrinthStartVersion} placeholder="1.0.0" /></label>
    </div>
    {@render saveRow('modrinth')}
    {#if view.modrinthReady}
      <div class="row"><button class="btn" onclick={() => test('modrinth', testModrinth)} disabled={dirty.modrinth || busy === 'modrinth'}>Verbindung prüfen</button></div>
    {/if}
    {@render result('modrinth')}
    <details class="howto">
      <summary>Anleitung: Modrinth-Modpack einrichten (einmalig, ~5 Minuten)</summary>
      <ol>
        <li><a href="https://modrinth.com" target="_blank" rel="noreferrer">modrinth.com</a> → anmelden → <strong>„Create a project"</strong> → Typ <strong>Modpack</strong> → Name, kurze Beschreibung, Lizenz und Icon eintragen. Den <strong>Slug</strong> (Teil der Adresse, z. B. <code>mein-server-pack</code>) oben als Projekt eintragen.</li>
        <li>Profilbild → <strong>Settings → Personal access tokens</strong> → „Create a PAT" → Name z. B. <code>MSM</code>, Rechte <strong>Create versions</strong>, <strong>Read projects</strong>, <strong>Read versions</strong> und <strong>Read user data</strong> → Token (beginnt mit <code>mrp_</code>) oben eintragen. <em>Der Token wird nur einmal angezeigt.</em></li>
        <li><strong>Speichern</strong> → <strong>„Verbindung prüfen"</strong> muss „✔ Verbunden …" melden.</li>
        <li>Mods-Tab → Profil „Client-Paket" → <strong>„Modpack veröffentlichen (Modrinth)"</strong> → die erste Version wird hochgeladen.</li>
        <li>Auf Modrinth beim Projekt <strong>„Submit for review"</strong> — erst nach der Freigabe durch Modrinth ist das Modpack öffentlich. Ab dann lädt MSM jede Änderung automatisch hoch, und die Spieler bekommen in der Modrinth App einen „Update"-Knopf.</li>
      </ol>
      <p class="dim">Spieler installieren das Modpack einmal über die Modrinth App (Modpack suchen → Installieren). Danach genügt bei jeder neuen Version ein Klick auf „Update"; Welten und Einstellungen bleiben erhalten.</p>
    </details>
  </section>

  <div class="col">
    <section class="panel">
      <h2>Client-Paket automatisch verschicken</h2>
      <label class="check">
        <input type="checkbox" checked={view.autoPublish !== false} onchange={setAutoPublish} disabled={busy === 'publish'} />
        Nach Neustart und MC-Update an die Spieler verteilen
      </label>
      <p class="dim">
        Aus: Du verschickst Änderungen selbst mit „Veröffentlichen" im Mods-Tab. Die Spieler lesen bis dahin
        „Das neue Mod-Paket verteilt der Admin".
      </p>
      {@render result('publish')}
    </section>

    <section class="panel">
      <h2>Warnungen</h2>
      <p class="dim">Ab diesen Werten warnt MSM im Dashboard und in Discord.</p>
      <div class="routes">
        {#each LIMITS as [key, label, unit, min, max] (key)}
          <label>{label}
            <span class="num"><input type="number" {min} {max} step="1" bind:value={limits[key]} />{unit}</span>
          </label>
        {/each}
      </div>
      <div class="row">
        <button class="btn accent" onclick={saveLimits} disabled={!limitsDirty || busy === 'limits'}>Speichern</button>
        {#if !limitsDefault}<button class="btn" onclick={() => (limits = { ...view.limitDefaults })}>Standardwerte</button>{/if}
        {#if limitsDirty}<span class="unsaved">● nicht gespeichert</span>{/if}
      </div>
      {@render result('limits')}
    </section>

    <section class="panel">
      <h2>MSM-Version {#if upd?.latest}{@render state(!upd.newer, 'aktuell', 'Update verfügbar')}{/if}</h2>
      {#if upd}
        <p class="dim">
          Läuft: <strong>{upd.current}</strong>
          {#if upd.latest} · Neueste Version: <strong>{upd.latest}</strong>{/if}
          {#if upd.error} · <span style="color:var(--err)">{upd.error}</span>{/if}
        </p>
        {#if watching || running}
          <p class="ok-msg" role="status">
            ⏳ {unreachable ? 'MSM startet gerade neu …' : (running ? upd.result.message + ' …' : 'Update wird vorbereitet …')}
          </p>
        {:else if updateFailed}
          <p class="err-msg" role="status">✖ Update auf {upd.result.to} hat nicht geklappt. {upd.result.message}</p>
        {/if}
        <div class="row">
          {#if upd.newer}
            <button class="btn accent" onclick={applyUpdate} disabled={updBusy || watching || running}>Auf {upd.latest} aktualisieren</button>
          {/if}
          <button class="btn" onclick={() => loadUpdate(true)}>Jetzt prüfen</button>
        </div>
        {#if upd.newer && upd.notes?.length}
          <details class="notes">
            <summary>Was ist neu?{upd.notes.length > 1 ? ` (${upd.notes.length} Versionen)` : ''}</summary>
            {#each upd.notes as n (n.tag)}
              <h3>{n.name || n.tag}</h3>
              {#each parseNotes(n.body) as b, i (i)}
                <p class={b.type}>{b.type === 'item' ? '• ' : ''}{b.text}</p>
              {/each}
            {/each}
          </details>
        {/if}
        {#if upd.rollback}
          <p class="dim">Startet eine neue Version nicht sauber, stellt MSM die vorherige von selbst wieder her.</p>
        {:else}
          <p class="dim">
            Updates haben noch keinen Rückweg. Führe dafür einmal auf dem Server im MSM-Ordner aus:
            <code>sudo bash deploy/host-watcher/install.sh</code>
          </p>
        {/if}
      {:else}
        <p class="dim">Versions-Check nicht verfügbar.</p>
      {/if}
      {@render result('update')}
    </section>

    <section class="panel">
      <h2>Diagnose</h2>
      <p class="dim">
        Ein Bericht für die Fehlersuche: Versionen, Einstellungen, Mods, Leistung, letzte Aktionen und Logs.
        Zugangsdaten und IP-Adressen sind verdeckt, Spielernamen nicht. Sieh ihn kurz durch, bevor du ihn weitergibst.
      </p>
      <div class="row"><a class="btn" href="/api/diagnostics" download>Bericht herunterladen</a></div>
    </section>
  </div>

  <p class="dim wide-note">
    Änderungen wirken sofort, ohne Neustart. Feld leeren und speichern löscht den Wert (steht einer in der .env, gilt wieder der).
  </p>
{/if}

<style>
  .col { display: flex; flex-direction: column; gap: 1rem; min-width: 0; }
  .wide-note { grid-column: 1 / -1; margin: 0; }
  .pill {
    margin-left: 0.5rem; padding: 0.15rem 0.55rem; border-radius: 10px; font-size: 0.72rem;
    text-transform: none; letter-spacing: 0; background: #3a2f14; color: var(--warn);
  }
  .pill.on { background: #1c3829; color: var(--accent); }
  .unsaved { color: var(--warn); font-size: 0.8rem; }
  .dim { color: var(--text-dim); font-size: 0.8rem; }
  .row { display: flex; gap: 0.6rem; align-items: center; flex-wrap: wrap; margin-bottom: 0.4rem; }
  .grid { display: flex; flex-direction: column; gap: 0.6rem; max-width: 34rem; margin-bottom: 0.9rem; }
  .grid label { display: flex; flex-direction: column; gap: 0.2rem; font-size: 0.8rem; color: var(--text-dim); }
  input {
    background: var(--panel); border: 1px solid var(--panel-border);
    border-radius: 5px; color: var(--text); padding: 0.4rem 0.6rem; font-size: 0.85rem;
    font-family: ui-monospace, monospace;
  }
  .routes { display: flex; flex-direction: column; gap: 0.45rem; margin: 0.6rem 0 0.8rem; max-width: 34rem; }
  .routes label { display: flex; justify-content: space-between; align-items: center; gap: 0.8rem; font-size: 0.85rem; }
  .num { display: flex; align-items: center; gap: 0.4rem; flex: none; width: 7.5rem; }
  .num input { width: 5rem; }
  .routes select { flex: none; }
  .btn {
    background: var(--panel-border); border: none; border-radius: 5px;
    color: var(--text); padding: 0.4rem 0.9rem; cursor: pointer; font-size: 0.8rem;
  }
  .btn:disabled { opacity: 0.4; cursor: default; }
  .btn.accent { background: var(--accent); color: #0f1419; font-weight: 600; }
  .err-msg { color: var(--err); font-size: 0.85rem; margin: 0.4rem 0; }
  .check { display: flex; gap: 0.5rem; align-items: center; font-size: 0.85rem; }
  .check input { padding: 0; }
  .ok-msg { color: var(--accent); font-size: 0.85rem; margin: 0.4rem 0; }
  a.btn { text-decoration: none; display: inline-block; }
  .notes { margin: 0.6rem 0; font-size: 0.85rem; }
  .notes summary { cursor: pointer; }
  .notes h3 { margin: 0.9rem 0 0.3rem; font-size: 0.95rem; }
  .notes p { margin: 0.25rem 0; color: var(--text-dim); }
  .notes .head { margin-top: 0.6rem; color: var(--text); font-weight: 600; }
  .notes .item { padding-left: 0.9rem; text-indent: -0.9rem; margin-left: 0.4rem; }
  .howto { margin-top: 1.2rem; font-size: 0.85rem; }
  .howto .grid { margin-top: 0.6rem; }
  .howto summary { cursor: pointer; color: var(--text); }
  .howto ol { margin: 0.6rem 0 0 1.2rem; display: flex; flex-direction: column; gap: 0.5rem; }
  .howto code {
    background: #0a0e12; border-radius: 4px; padding: 0.1rem 0.35rem;
    font-size: 0.78rem; word-break: break-all;
  }
  .howto a { color: var(--accent); }
</style>
