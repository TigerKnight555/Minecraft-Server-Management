<script>
  // Server-Bild für die Serverliste. Minecraft will genau 64 × 64 Pixel als
  // PNG, deshalb schneidet und verkleinert der Browser jedes Bild selbst.
  import { onDestroy } from 'svelte'
  import { removeServerIcon, setServerIcon } from './stream.js'

  let { st, onchange } = $props()

  const SIZE = 64
  let picked = $state(null) // { img, square }
  let whole = $state(false) // ganzes Bild mit Rand statt Zuschnitt
  let draft = $state(null) // { blob, url }
  let busy = $state(false)
  let result = $state(null) // { ok, text }
  let input

  let motd = $derived((st.props.find((p) => p.key === 'motd')?.value ?? '').replace(/§./g, ''))
  let shown = $derived(draft?.url ?? (st.icon.version ? `/api/server-settings/icon?v=${st.icon.version}` : ''))
  let off = $derived(busy || st.active || !st.canEdit)

  function clear() {
    if (draft) URL.revokeObjectURL(draft.url)
    picked = draft = null
  }
  onDestroy(clear)

  async function pick(e) {
    const file = e.target.files[0]
    e.target.value = '' // dieselbe Datei noch einmal wählbar
    if (!file) return
    result = null
    const img = new Image()
    const url = URL.createObjectURL(file)
    try {
      img.src = url
      await img.decode()
      if (!img.naturalWidth) throw new Error()
    } catch {
      result = { ok: false, text: 'Diese Datei lässt sich nicht als Bild öffnen. Nimm am besten PNG oder JPG.' }
      return
    } finally {
      URL.revokeObjectURL(url)
    }
    clear()
    whole = false
    picked = { img, square: img.naturalWidth === img.naturalHeight }
    await render()
  }

  async function render() {
    const { img } = picked
    const [w, h] = [img.naturalWidth, img.naturalHeight]
    const scale = SIZE / (whole ? Math.max(w, h) : Math.min(w, h))
    const canvas = document.createElement('canvas')
    canvas.width = canvas.height = SIZE
    const ctx = canvas.getContext('2d')
    // Pixelbilder beim Vergrößern scharf lassen, große Bilder weich verkleinern
    ctx.imageSmoothingEnabled = scale < 1
    ctx.imageSmoothingQuality = 'high'
    ctx.drawImage(img, (SIZE - w * scale) / 2, (SIZE - h * scale) / 2, w * scale, h * scale)
    const blob = await new Promise((done) => canvas.toBlob(done, 'image/png'))
    if (draft) URL.revokeObjectURL(draft.url)
    draft = { blob, url: URL.createObjectURL(blob) }
  }

  async function run(fn, text) {
    busy = true
    result = null
    try {
      await fn()
      result = { ok: true, text: st.online ? `${text} Gilt ab dem nächsten Neustart des Servers.` : text }
      await onchange()
      clear()
    } catch (err) {
      result = { ok: false, text: err.message }
    } finally {
      busy = false
    }
  }

  const save = () => run(() => setServerIcon(draft.blob), 'Bild gespeichert.')
  function remove() {
    if (confirm('Server-Bild entfernen?')) run(removeServerIcon, 'Bild entfernt.')
  }
</script>

<div class="panel wide">
  <h2>Server-Bild</h2>
  <p class="dim">Steht in Minecraft in der Serverliste neben der Beschreibung. MSM bringt jedes Bild auf die passende Größe (64 × 64 Pixel).</p>

  <div class="entry">
    {#if shown}
      <img src={shown} width="64" height="64" alt="Server-Bild" />
    {:else}
      <div class="none">kein Bild</div>
    {/if}
    <div class="text">
      <strong>Minecraft-Server</strong>
      <span>{motd}</span>
    </div>
  </div>

  {#if picked && !picked.square}
    <label class="check"><input type="checkbox" bind:checked={whole} onchange={render} disabled={off} /> Ganzes Bild zeigen, mit durchsichtigem Rand</label>
  {/if}

  <input bind:this={input} type="file" accept="image/*" onchange={pick} hidden />
  <div class="foot">
    {#if draft}
      <button class="btn accent" onclick={save} disabled={off}>{busy ? 'Speichere …' : 'Bild speichern'}</button>
      <button class="btn" onclick={() => input.click()} disabled={off}>Anderes Bild</button>
      <button class="btn" onclick={clear} disabled={off}>Verwerfen</button>
    {:else}
      <button class="btn" onclick={() => input.click()} disabled={off}>Bild auswählen</button>
      {#if st.icon.version}<button class="btn" onclick={remove} disabled={off}>{busy ? 'Entferne …' : 'Entfernen'}</button>{/if}
    {/if}
  </div>

  {#if result}<p class={result.ok ? 'ok-msg' : 'err-msg'} role="status">{result.ok ? '✔' : '✖'} {result.text}</p>
  {:else if draft}<p class="dim">Vorschau, noch nicht gespeichert.</p>
  {:else if st.icon.pending}<p class="dim">Dieses Bild gilt ab dem nächsten Neustart des Servers.</p>{/if}
</div>

<style>
  .entry { display: flex; gap: 0.8rem; align-items: center; background: #0a0e12; border-radius: 6px; padding: 0.6rem; margin: 0.8rem 0; max-width: 30rem; }
  img, .none { width: 64px; height: 64px; flex: none; }
  img { image-rendering: pixelated; }
  .none { display: flex; align-items: center; justify-content: center; text-align: center; border: 1px dashed var(--panel-border); box-sizing: border-box; color: var(--text-dim); font-size: 0.75rem; }
  .text { min-width: 0; display: flex; flex-direction: column; gap: 0.2rem; font-size: 0.9rem; }
  .text span { color: var(--text-dim); white-space: pre-line; overflow-wrap: anywhere; font-size: 0.85rem; }
  .check { display: flex; gap: 0.5rem; align-items: center; font-size: 0.85rem; margin-bottom: 0.8rem; }
  .check input { accent-color: var(--accent); }
  .foot { display: flex; flex-wrap: wrap; gap: 0.6rem; }
  .btn { background: var(--panel-border); border: none; border-radius: 5px; color: var(--text); padding: 0.45rem 0.9rem; cursor: pointer; font-size: 0.85rem; }
  .btn.accent { background: var(--accent); color: #0f1419; font-weight: 600; }
  .btn:disabled { opacity: 0.4; cursor: default; }
  .dim { color: var(--text-dim); font-size: 0.85rem; }
  .ok-msg { color: var(--accent); font-size: 0.85rem; margin-top: 0.7rem; }
  .err-msg { color: var(--err); font-size: 0.85rem; margin-top: 0.7rem; }
</style>
