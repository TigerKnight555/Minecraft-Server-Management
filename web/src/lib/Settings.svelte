<script>
  import { onMount } from 'svelte'
  import DropboxConnect from './DropboxConnect.svelte'
  import { getSettings, saveSettings, testDiscord, testModrinth, testDropbox, selfUpdateStatus, selfUpdateApply } from './stream.js'

  let view = $state(null)
  let error = $state('')
  let info = $state('')
  // Felder zeigen immer die aktuell wirksamen Werte (Nutzer-Entscheidung:
  // konfigurierte Werte sind sichtbar). Leeren + Speichern = löschen.
  let fields = $state({ discordWebhook: '', dropboxKey: '', dropboxSecret: '', dropboxToken: '', modrinthProject: '', modrinthToken: '', modrinthStartVersion: '', autoPublish: true })

  function apply(res) {
    view = res.view
    fields = { ...fields, ...res.values, autoPublish: res.view.autoPublish !== false }
  }

  async function refresh() {
    try {
      apply(await getSettings())
      error = ''
    } catch (err) {
      error = err.message
    }
  }
  onMount(refresh)

  async function save() {
    error = ''
    info = ''
    // alle Felder senden: Wert = setzen, leer = löschen (.env-Fallback greift)
    try {
      apply(await saveSettings({
        discordWebhook: fields.discordWebhook.trim(),
        dropboxKey: fields.dropboxKey.trim(),
        dropboxSecret: fields.dropboxSecret.trim(),
        dropboxToken: fields.dropboxToken.trim(),
        modrinthProject: fields.modrinthProject.trim(),
        modrinthToken: fields.modrinthToken.trim(),
        modrinthStartVersion: fields.modrinthStartVersion.trim(),
        autoPublish: fields.autoPublish,
      }))
      info = 'Gespeichert — wirkt sofort, kein Neustart nötig.'
    } catch (err) {
      error = err.message
    }
  }

  async function doTest() {
    error = ''
    try {
      const res = await testDiscord()
      info = res.message
    } catch (err) {
      error = err.message
    }
  }

  // Verbindungs-Dialog; bei Erfolg liefert er den neuen Einstellungs-Stand
  let dbxDialog = $state(false)
  function dbxClosed(res) {
    dbxDialog = false
    if (res?.view) {
      apply(res)
      dbxResult = { ok: true, msg: res.message }
    }
  }

  // Dropbox-Test: Ergebnis direkt am Knopf (die Meldung oben ist weit weg)
  let dbxBusy = $state(false)
  let dbxResult = $state(null) // { ok, msg }
  async function doTestDropbox() {
    dbxBusy = true
    dbxResult = null
    try {
      const res = await testDropbox()
      dbxResult = { ok: true, msg: res.message }
    } catch (err) {
      dbxResult = { ok: false, msg: err.message }
    } finally {
      dbxBusy = false
    }
  }

  async function doTestModrinth() {
    error = ''
    info = ''
    try {
      const res = await testModrinth()
      info = res.message
    } catch (err) {
      error = err.message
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

  async function applyUpdate() {
    if (!upd?.latest) return
    if (!confirm(`MSM auf ${upd.latest} aktualisieren?

Das Dashboard ist während des Neubaus (~1-2 min) kurz nicht erreichbar. Der Minecraft-Server läuft normal weiter.`)) return
    updBusy = true
    try {
      const res = await selfUpdateApply(upd.latest)
      info = res.message
    } catch (err) {
      error = err.message
    } finally {
      updBusy = false
    }
  }
</script>

<div class="panel wide">
  <h2>Grundeinstellungen</h2>
  <p class="dim">
    Zugangsdaten für Integrationen — gespeichert auf dem Server, wirksam sofort ohne Neustart.
    Feld leeren + Speichern löscht den Wert (dann gilt wieder die .env, falls dort einer steht).
  </p>
  {#if error}<div class="err-msg">{error}</div>{/if}
  {#if info}<div class="ok-msg">{info}</div>{/if}

  {#if view}
    <h3>Discord-Benachrichtigungen</h3>
    <p class="dim">
      Webhook erstellen: Discord-Channel → ⚙️ → Integrationen → Webhooks → „Neuer Webhook" → URL kopieren.
      <strong>{status(view.discordWebhook)}</strong>
    </p>
    <div class="row">
      <input type="text" bind:value={fields.discordWebhook}
        placeholder="https://discord.com/api/webhooks/…" style="min-width: 28rem" />
      {#if view.discordWebhook?.set}
        <button class="btn" onclick={doTest}>Testnachricht senden</button>
      {/if}
    </div>

    <h3>Client-Paket-Versand</h3>
    <label class="check">
      <input type="checkbox" bind:checked={fields.autoPublish} />
      Client-Paket automatisch verschicken (nach Neustart und MC-Update)
    </label>
    <p class="dim">
      Aus: MSM verschickt ein geändertes Client-Paket nicht selbst — die Spieler lesen „Das neue Mod-Paket verteilt der Admin",
      und du verschickst es mit „Veröffentlichen" im Mods-Tab, wenn es so weit ist.
    </p>

    <h3>Dropbox (Client-Paket-Verteilung)</h3>
    <p class="dim">Status: <strong>{view.dropboxReady ? '✔ einsatzbereit' : 'nicht verbunden'}</strong></p>
    <div class="row">
      <button class="btn accent" onclick={() => (dbxDialog = true)}>{view.dropboxReady ? 'Neu mit Dropbox verbinden …' : 'Mit Dropbox verbinden …'}</button>
      <span class="dim">führt Schritt für Schritt durch die Verknüpfung</span>
    </div>
    {#if dbxDialog}
      <DropboxConnect appKey={fields.dropboxKey} appSecret={fields.dropboxSecret} onclose={dbxClosed} />
    {/if}
    <div class="grid">
      <label>App-Key <span class="dim">({status(view.dropboxKey)})</span>
        <input type="text" bind:value={fields.dropboxKey} /></label>
      <label>App-Secret <span class="dim">({status(view.dropboxSecret)})</span>
        <input type="text" bind:value={fields.dropboxSecret} /></label>
      <label>Refresh-Token <span class="dim">({status(view.dropboxToken)})</span>
        <input type="text" bind:value={fields.dropboxToken} /></label>
    </div>
    {#if view.dropboxReady}
      <div class="row">
        <button class="btn" onclick={doTestDropbox} disabled={dbxBusy}>{dbxBusy ? 'prüfe …' : 'Verbindung prüfen'}</button>
        <span class="dim">prüft die gespeicherten Daten, lädt nichts hoch</span>
      </div>
      {#if dbxResult}
        <p style="color:{dbxResult.ok ? 'var(--accent)' : 'var(--err)'}">{dbxResult.ok ? '✔ ' : '✖ '}{dbxResult.msg}</p>
      {/if}
    {/if}

    <h3>Modrinth-Modpack (Updates in der Modrinth App)</h3>
    <p class="dim">Status: <strong>{view.modrinthReady ? '✔ eingerichtet — mit „Verbindung prüfen" testen' : 'nicht eingerichtet — Anleitung unten'}</strong></p>
    <div class="grid">
      <label>Projekt (Slug oder ID) <span class="dim">({status(view.modrinthProject)})</span>
        <input type="text" bind:value={fields.modrinthProject} placeholder="mein-server-pack" /></label>
      <label>Personal Access Token <span class="dim">({status(view.modrinthToken)})</span>
        <input type="text" bind:value={fields.modrinthToken} placeholder="mrp_…" /></label>
      <label>Startversion <span class="dim">(Standard 1.0.0 — gilt nur für die erste Veröffentlichung)</span>
        <input type="text" bind:value={fields.modrinthStartVersion} placeholder="1.0.0" /></label>
    </div>
    {#if view.modrinthReady}
      <div class="row"><button class="btn" onclick={doTestModrinth}>Verbindung prüfen</button></div>
    {/if}

    <button class="btn accent" onclick={save}>Speichern</button>

    <h3>MSM-Version (Selbst-Update)</h3>
    {#if upd}
      <p class="dim">
        Läuft: <strong>{upd.current}</strong>
        {#if upd.latest} · Neuester Release-Tag: <strong>{upd.latest}</strong>{/if}
        {#if upd.error} · <span style="color:var(--err)">{upd.error}</span>{/if}
      </p>
      <div class="row">
        {#if upd.newer}
          <button class="btn accent" onclick={applyUpdate} disabled={updBusy}>Auf {upd.latest} aktualisieren</button>
        {:else if upd.latest}
          <span class="dim">✔ aktuell</span>
        {/if}
        <button class="btn" onclick={() => loadUpdate(true)}>Jetzt prüfen</button>
      </div>
    {:else}
      <p class="dim">Versions-Check nicht verfügbar.</p>
    {/if}

    <details class="howto">
      <summary>📖 Manuell ohne Dialog (für Fortgeschrittene): Dropbox-Zugangsdaten per curl beschaffen</summary>
      <ol>
        <li><a href="https://www.dropbox.com/developers/apps" target="_blank" rel="noreferrer">dropbox.com/developers/apps</a> öffnen (mit deinem Dropbox-Konto anmelden) → <strong>„Create app"</strong></li>
        <li>Auswahl: <strong>„Scoped access"</strong> → <strong>„App folder"</strong> (die App sieht nur ihren eigenen Ordner — die Pakete landen in <code>Apps/&lt;App-Name&gt;/MSM/</code>) → Name vergeben (muss Dropbox-weit eindeutig sein, z. B. <code>msm-meinserver</code>) → „Create app"</li>
        <li>Auf der App-Seite: Reiter <strong>„Permissions"</strong> → Haken bei <code>files.content.write</code>, <code>files.content.read</code>, <code>sharing.write</code>, <code>sharing.read</code> → unten <strong>„Submit"</strong>. <em>Wichtig: VOR dem nächsten Schritt — sonst gilt der Token ohne diese Rechte und alles muss wiederholt werden.</em></li>
        <li>Reiter <strong>„Settings"</strong>: dort stehen <strong>App key</strong> und <strong>App secret</strong> („Show" klicken) → beide oben eintragen</li>
        <li>Autorisierungs-Code holen — diese URL im Browser öffnen, <code>APP_KEY</code> ersetzen:<br />
          <code>https://www.dropbox.com/oauth2/authorize?client_id=APP_KEY&response_type=code&token_access_type=offline</code><br />
          → „Zulassen" → den angezeigten Code kopieren (einmalig gültig, wenige Minuten)</li>
        <li>Refresh-Token tauschen — im Terminal (PC oder Server), <code>CODE/APP_KEY/APP_SECRET</code> ersetzen (Windows-PowerShell: <code>curl.exe</code> statt <code>curl</code> schreiben):<br />
          <code>curl https://api.dropbox.com/oauth2/token -d code=CODE -d grant_type=authorization_code -u APP_KEY:APP_SECRET</code><br />
          → <strong>erst prüfen:</strong> <code>"scope"</code> in der Antwort muss <code>files.content.write</code> und <code>sharing.write</code> enthalten. Steht dort nur <code>account_info.read</code>, wurden die Rechte aus Schritt 3 nicht übernommen → dort „Submit" klicken und Schritt 5+6 wiederholen.<br />
          → dann den Wert von <code>"refresh_token"</code> kopieren (NICHT den <code>access_token</code> — der läuft nach 4 h ab) → oben eintragen</li>
        <li><strong>Speichern</strong> → Status muss auf „✔ einsatzbereit" springen → Probelauf: Mods-Tab → Profil „Client-Paket" → „Client-Paket veröffentlichen"</li>
      </ol>
      <p class="dim">Der Refresh-Token läuft nicht ab; MSM holt sich damit selbstständig kurzlebige Zugriffstoken. Bei Fehler „invalid_grant": Code war abgelaufen/verbraucht — Schritt 5+6 wiederholen.</p>
    </details>
    <details class="howto">
      <summary>📖 Anleitung: Modrinth-Modpack einrichten (einmalig, ~5 Minuten)</summary>
      <ol>
        <li><a href="https://modrinth.com" target="_blank" rel="noreferrer">modrinth.com</a> → anmelden → <strong>„Create a project"</strong> → Typ <strong>Modpack</strong> → Name, kurze Beschreibung, Lizenz und Icon eintragen. Den <strong>Slug</strong> (Teil der Adresse, z. B. <code>mein-server-pack</code>) oben als Projekt eintragen.</li>
        <li>Profilbild → <strong>Settings → Personal access tokens</strong> → „Create a PAT" → Name z. B. <code>MSM</code>, Rechte <strong>Create versions</strong>, <strong>Read projects</strong>, <strong>Read versions</strong> und <strong>Read user data</strong> → Token (beginnt mit <code>mrp_</code>) oben eintragen. <em>Der Token wird nur einmal angezeigt.</em></li>
        <li><strong>Speichern</strong> → <strong>„Verbindung prüfen"</strong> muss „✔ Verbunden …" melden.</li>
        <li>Mods-Tab → Profil „Client-Paket" → <strong>„Modpack veröffentlichen (Modrinth)"</strong> → die erste Version wird hochgeladen.</li>
        <li>Auf Modrinth beim Projekt <strong>„Submit for review"</strong> — erst nach der Freigabe durch Modrinth ist das Modpack öffentlich. Ab dann lädt MSM jede Änderung automatisch hoch, und die Spieler bekommen in der Modrinth App einen „Update"-Knopf.</li>
      </ol>
      <p class="dim">Spieler installieren das Modpack einmal über die Modrinth App (Modpack suchen → Installieren). Danach genügt bei jeder neuen Version ein Klick auf „Update"; Welten und Einstellungen bleiben erhalten.</p>
    </details>
  {:else}
    <div class="empty">Lade …</div>
  {/if}
</div>

<style>
  h3 { margin: 1.1rem 0 0.3rem; font-size: 0.95rem; }
  .dim { color: var(--text-dim); font-size: 0.8rem; }
  .row { display: flex; gap: 0.6rem; align-items: center; flex-wrap: wrap; margin-bottom: 0.4rem; }
  .grid { display: flex; flex-direction: column; gap: 0.6rem; max-width: 34rem; margin-bottom: 0.9rem; }
  .grid label { display: flex; flex-direction: column; gap: 0.2rem; font-size: 0.8rem; color: var(--text-dim); }
  input {
    background: var(--panel); border: 1px solid var(--panel-border);
    border-radius: 5px; color: var(--text); padding: 0.4rem 0.6rem; font-size: 0.85rem;
    font-family: ui-monospace, monospace;
  }
  .btn {
    background: var(--panel-border); border: none; border-radius: 5px;
    color: var(--text); padding: 0.4rem 0.9rem; cursor: pointer; font-size: 0.8rem;
  }
  .btn.accent { background: var(--accent); color: #0f1419; font-weight: 600; }
  .err-msg { color: var(--err); font-size: 0.85rem; margin: 0.4rem 0; }
  .check { display: flex; gap: 0.5rem; align-items: center; font-size: 0.85rem; }
  .check input { padding: 0; }
  .ok-msg { color: var(--accent); font-size: 0.85rem; margin: 0.4rem 0; }
  .howto { margin-top: 1.2rem; font-size: 0.85rem; }
  .howto summary { cursor: pointer; color: var(--text); }
  .howto ol { margin: 0.6rem 0 0 1.2rem; display: flex; flex-direction: column; gap: 0.5rem; }
  .howto code {
    background: #0a0e12; border-radius: 4px; padding: 0.1rem 0.35rem;
    font-size: 0.78rem; word-break: break-all;
  }
  .howto a { color: var(--accent); }
</style>
