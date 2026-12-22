<script>
  // Geführter Dialog „Mit Dropbox verbinden": App-Key/Secret → Freigabe bei
  // Dropbox → Code einfügen → MSM tauscht den Code selbst und speichert erst
  // bei Erfolg. Kein Rücksprung von Dropbox möglich (nur https/localhost
  // erlaubt, das Dashboard läuft per http://LAN-IP) — daher Code kopieren.
  import { connectDropbox } from './stream.js'

  let { appKey = '', appSecret = '', onclose } = $props()

  const SCOPES = ['files.content.write', 'files.content.read', 'sharing.write', 'sharing.read']
  const LABELS = ['App', 'Freigeben', 'Code', 'Fertig']

  let step = $state(1)
  let key = $state(appKey)
  let secret = $state(appSecret)
  let code = $state('')
  let busy = $state(false)
  let error = $state('')
  let opened = $state(false)
  let result = $state(null) // Antwort der Verbindung (message, view, values)

  let authUrl = $derived(
    'https://www.dropbox.com/oauth2/authorize?client_id=' + encodeURIComponent(key.trim()) +
    '&response_type=code&token_access_type=offline'
  )

  function next() {
    error = ''
    if (step === 1 && (!key.trim() || !secret.trim())) {
      error = 'Bitte App-Key und App-Secret eintragen.'
      return
    }
    step++
  }
  function back() {
    error = ''
    step--
  }
  function openDropbox() {
    window.open(authUrl, '_blank', 'noopener')
    opened = true
  }

  async function connect() {
    if (!code.trim()) {
      error = 'Bitte den Code von Dropbox einfügen.'
      return
    }
    busy = true
    error = ''
    try {
      result = await connectDropbox(key.trim(), secret.trim(), code.trim())
      step = 4
    } catch (err) {
      error = err.message
      // Rücksprung dorthin, wo sich der Fehler beheben lässt
      const target = err.data?.step
      if (target === 'app') step = 1
      else if (target === 'code') { step = 2; code = ''; opened = false }
    } finally {
      busy = false
    }
  }

  function close() {
    onclose?.(result)
  }
  function onkey(e) {
    if (e.key === 'Escape' && !busy) close()
  }
</script>

<svelte:window onkeydown={onkey} />

<div class="overlay" role="presentation">
  <div class="dlg" role="dialog" aria-modal="true" aria-labelledby="dbx-title">
    <div class="head">
      <h3 id="dbx-title">Mit Dropbox verbinden</h3>
      <span class="dim">Schritt {step} von 4</span>
    </div>
    <div class="bar">
      {#each LABELS as l, i (l)}
        <div class="seg {i + 1 < step || step === 4 ? 'done' : i + 1 === step ? 'cur' : ''}"></div>
      {/each}
    </div>
    <div class="labels">
      {#each LABELS as l (l)}<span>{l}</span>{/each}
    </div>

    {#if step === 1}
      <strong>Dropbox-App vorbereiten</strong>
      <p class="dim">
        Einmalig auf <a href="https://www.dropbox.com/developers/apps" target="_blank" rel="noreferrer">dropbox.com/developers/apps</a>
        eine App anlegen („Scoped access" → „App folder"). Unter <b>Permissions</b> diese Haken setzen und unten <b>Submit</b> klicken:
      </p>
      <ul class="scopes">
        {#each SCOPES as s (s)}<li><code>{s}</code></li>{/each}
      </ul>
      <label>App-Key <span class="dim">(Reiter „Settings")</span>
        <input type="text" bind:value={key} autocomplete="off" /></label>
      <label>App-Secret <span class="dim">(„Show" klicken)</span>
        <input type="text" bind:value={secret} autocomplete="off" /></label>
      <p class="dim">Schon gespeichert? Dann stehen die Werte bereits drin — einfach weiter.</p>
    {:else if step === 2}
      <strong>Bei Dropbox freigeben</strong>
      <p class="dim">
        Im neuen Tab bei Dropbox anmelden, <b>„Zulassen"</b> klicken und den angezeigten Code kopieren.
      </p>
      <button class="btn accent" onclick={openDropbox}>Dropbox öffnen ↗</button>
      <p class="dim">Der Code gilt nur wenige Minuten und nur einmal — danach gleich weiter.</p>
    {:else if step === 3}
      <strong>Code einfügen</strong>
      <label>Code von Dropbox
        <input type="text" bind:value={code} placeholder="Code hier einfügen …" autocomplete="off" disabled={busy}
          onkeydown={(e) => e.key === 'Enter' && connect()} /></label>
      {#if busy}
        <p class="dim"><span class="spin"></span>Code eintauschen, Rechte prüfen, Konto abfragen …</p>
      {/if}
    {:else}
      <p class="ok"><strong>✔ {result?.message}</strong></p>
      <p class="dim">
        App-Key, App-Secret und Refresh-Token sind gespeichert. Der Refresh-Token läuft nicht ab — er gilt, bis du
        die App bei Dropbox trennst. Den kurzlebigen Zugriffs-Token (4 h) erneuert MSM selbst.
        Pakete landen in <code>Apps/&lt;App-Name&gt;/MSM/</code>.
      </p>
    {/if}

    {#if error}<p class="err">✖ {error}</p>{/if}

    <div class="actions">
      {#if step === 1}
        <button class="btn" onclick={close}>Abbrechen</button>
        <button class="btn accent" onclick={next}>Weiter →</button>
      {:else if step === 2}
        <button class="btn" onclick={back}>← Zurück</button>
        <button class="btn accent" onclick={next} disabled={!opened}>Ich habe den Code →</button>
      {:else if step === 3}
        <button class="btn" onclick={back} disabled={busy}>← Zurück</button>
        <button class="btn accent" onclick={connect} disabled={busy}>Verbinden</button>
      {:else}
        <span></span>
        <button class="btn accent" onclick={close}>Schließen</button>
      {/if}
    </div>
  </div>
</div>

<style>
  .overlay {
    position: fixed; inset: 0; background: rgba(0, 0, 0, 0.55);
    display: flex; align-items: center; justify-content: center; z-index: 50; padding: 16px;
  }
  .dlg {
    background: var(--panel); border: 1px solid var(--panel-border); border-radius: 12px;
    padding: 1.1rem 1.2rem; width: min(520px, 100%); max-height: calc(100vh - 32px); overflow-y: auto;
    box-shadow: 0 12px 32px rgba(0, 0, 0, 0.4);
  }
  .head { display: flex; justify-content: space-between; align-items: baseline; }
  .head h3 { margin: 0 0 0.6rem; }
  .bar { display: flex; gap: 4px; }
  .seg { flex: 1; height: 6px; border-radius: 3px; background: var(--panel-border); }
  .seg.done { background: var(--accent); }
  .seg.cur { background: #60a5fa; }
  .labels { display: flex; justify-content: space-between; font-size: 0.72rem; opacity: 0.7; margin: 0.2rem 0 0.9rem; }
  label { display: block; margin-top: 0.6rem; font-size: 0.85rem; }
  label input {
    display: block; width: 100%; margin-top: 0.2rem; background: #0a0e12;
    border: 1px solid var(--panel-border); border-radius: 5px; color: var(--text);
    padding: 0.4rem 0.6rem; font-size: 0.85rem; font-family: ui-monospace, monospace;
  }
  .btn {
    background: var(--panel-border); border: none; border-radius: 5px;
    color: var(--text); padding: 0.4rem 0.9rem; cursor: pointer; font-size: 0.85rem;
  }
  .btn.accent { background: var(--accent); color: #0f1419; font-weight: 600; }
  .btn:disabled { opacity: 0.45; cursor: default; }
  a { color: var(--accent); }
  code { background: #0a0e12; border-radius: 4px; padding: 0.1rem 0.35rem; font-size: 0.8rem; }
  .scopes { margin: 0.3rem 0 0.4rem; padding-left: 1.2rem; }
  .actions { display: flex; justify-content: space-between; margin-top: 1rem; }
  .dim { opacity: 0.75; font-size: 0.88rem; }
  .ok { color: var(--accent); }
  .err { color: var(--err); }
  .spin {
    display: inline-block; width: 11px; height: 11px; margin-right: 6px; vertical-align: -1px;
    border: 2px solid rgba(255, 255, 255, 0.2); border-top-color: #60a5fa; border-radius: 50%;
    animation: spin 0.8s linear infinite;
  }
  @keyframes spin { to { transform: rotate(360deg); } }
</style>
