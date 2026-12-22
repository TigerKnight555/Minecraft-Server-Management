<script>
  // Dialog „Mit Dropbox verbinden". Ist ein App-Key gespeichert, bleibt nur:
  // Dropbox öffnen → freigeben → Code einfügen (verbindet von selbst).
  // Kein automatischer Rücksprung: Dropbox erlaubt nur https/localhost, das
  // Dashboard läuft über http://LAN-IP. App-Secret unnötig dank PKCE.
  import { onMount, untrack } from 'svelte'
  import { startDropbox, connectDropbox } from './stream.js'

  let { appKey = '', onclose } = $props()

  const SCOPES = ['files.content.write', 'files.content.read', 'sharing.write', 'sharing.read']
  const LABELS = ['App', 'Freigeben', 'Fertig']

  let key = $state(untrack(() => appKey.trim()))
  let step = $state(1)
  let auth = $state(null) // { url, verifier } — gehört zu genau einem Versuch
  let code = $state('')
  let busy = $state(false)
  let error = $state('')
  let result = $state(null)

  onMount(() => { if (key) toAuth() })

  // Link vorab holen: der Knopf ist ein echter Link, kein Popup-Blocker greift
  async function toAuth() {
    busy = true
    error = ''
    try {
      auth = await startDropbox(key.trim())
      code = ''
      step = 2
    } catch (err) {
      error = err.message
      step = 1
    } finally {
      busy = false
    }
  }

  function toApp() {
    error = ''
    step = 1
  }

  async function connect() {
    if (busy || !code.trim()) return
    busy = true
    error = ''
    try {
      result = await connectDropbox(key.trim(), auth.verifier, code.trim())
      step = 3
    } catch (err) {
      error = err.message
      if (err.data?.step === 'app') step = 1
      else if (err.data?.step === 'code') code = ''
      // sonst (Netzwerk): Code stehen lassen, „Verbinden" versucht es erneut
    } finally {
      busy = false
    }
  }

  function onpaste(e) {
    const text = e.clipboardData?.getData('text')?.trim()
    if (!text) return
    e.preventDefault()
    code = text
    connect()
  }

  const close = () => onclose?.(result)
  function onkey(e) {
    if (e.key === 'Escape' && !busy) close()
  }
</script>

<svelte:window onkeydown={onkey} />

<div class="overlay" role="presentation">
  <div class="dlg" role="dialog" aria-modal="true" aria-labelledby="dbx-title">
    <div class="head">
      <h3 id="dbx-title">Mit Dropbox verbinden</h3>
      <span class="dim">Schritt {step} von 3</span>
    </div>
    <div class="bar">
      {#each LABELS as l, i (l)}
        <div class="seg {i + 1 < step || step === 3 ? 'done' : i + 1 === step ? 'cur' : ''}"></div>
      {/each}
    </div>
    <div class="labels">
      {#each LABELS as l (l)}<span>{l}</span>{/each}
    </div>

    {#if error}<p class="err" role="alert">✖ {error}</p>{/if}

    {#if step === 1}
      <strong>Dropbox-App anlegen (nur einmal nötig)</strong>
      <ol>
        <li><a href="https://www.dropbox.com/developers/apps" target="_blank" rel="noreferrer">Dropbox-Apps öffnen ↗</a>
          → „Create app" → „Scoped access" → „App folder" → beliebigen Namen vergeben.</li>
        <li>Reiter <b>Permissions</b>: diese vier anhaken, dann unten <b>Submit</b>:
          <ul class="scopes">
            {#each SCOPES as s (s)}<li><code>{s}</code></li>{/each}
          </ul></li>
        <li>Reiter <b>Settings</b>: „App key" kopieren und hier einfügen:
          <label>App-Key
            <input type="text" bind:value={key} autocomplete="off" spellcheck="false" disabled={busy}
              onkeydown={(e) => e.key === 'Enter' && key.trim() && toAuth()} /></label></li>
      </ol>
    {:else if step === 2}
      <ol>
        <li>Dropbox öffnen und den Zugriff erlauben:<br />
          <a class="btn accent big" href={auth.url} target="_blank" rel="noreferrer">Dropbox öffnen ↗</a></li>
        <li>Dropbox zeigt danach einen Code. Kopieren und hier einfügen — MSM verbindet sich dann von selbst:
          <label>Code
            <input type="text" bind:value={code} {onpaste} placeholder="Code hier einfügen" autocomplete="off"
              spellcheck="false" disabled={busy} onkeydown={(e) => e.key === 'Enter' && connect()} /></label></li>
      </ol>
      {#if busy}
        <p class="dim"><span class="spin"></span>Verbinde und prüfe die Rechte …</p>
      {:else}
        <p class="dim">Zeigt Dropbox eine Fehlerseite? <button class="link" onclick={toApp}>App-Key prüfen</button></p>
      {/if}
    {:else}
      <p class="ok"><strong>✔ {result?.message}</strong></p>
      <p class="dim">Alles gespeichert. Die Verbindung läuft nicht ab — sie gilt, bis du die App bei Dropbox trennst.</p>
    {/if}

    <div class="actions">
      {#if step === 3}
        <span></span>
        <button class="btn accent" onclick={close}>Fertig</button>
      {:else}
        <button class="btn" onclick={close} disabled={busy}>Abbrechen</button>
        {#if step === 1}
          <button class="btn accent" onclick={toAuth} disabled={busy || !key.trim()}>Weiter →</button>
        {:else}
          <button class="btn accent" onclick={connect} disabled={busy || !code.trim()}>Verbinden</button>
        {/if}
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
  .scopes { margin: 0.2rem 0; padding-left: 1.2rem; }
  ol { margin: 0.5rem 0; padding-left: 1.3rem; display: flex; flex-direction: column; gap: 0.5rem; font-size: 0.88rem; }
  .big { display: inline-block; text-decoration: none; margin: 0.3rem 0; }
  .link { background: none; border: none; padding: 0; color: var(--accent); text-decoration: underline; cursor: pointer; font-size: inherit; }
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
