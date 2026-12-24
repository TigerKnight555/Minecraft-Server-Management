<script>
  import { onMount } from 'svelte'
  import ServerIcon from './ServerIcon.svelte'
  import { serverSettings, serverSettingsProgress, setServerLive, saveServerProps, unsavedSettings } from './stream.js'

  const LEVELS = [['peaceful', 'Friedlich'], ['easy', 'Einfach'], ['normal', 'Normal'], ['hard', 'Schwer']]
  const levelName = (v) => LEVELS.find(([id]) => id === v)?.[1] ?? v

  let st = $state(null)
  let error = $state('')
  let busy = $state('') // Kennung der Einstellung, die gerade gesetzt wird
  let live = $state(null) // { ok, text } zum Sofort-Teil
  let form = $state({}) // server.properties, als Text bzw. Zahl
  let formError = $state('')
  let saving = $state(false)

  const valuesOf = (s) => Object.fromEntries(s.props.map((p) => [p.key, p.kind === 'int' ? Number(p.value) : p.value]))
  let changed = $derived((st?.props ?? []).filter((p) => String(form[p.key] ?? '') !== p.value))
  $effect(() => {
    unsavedSettings.set(changed.length > 0 && !st?.active)
  })

  async function load(keepForm) {
    try {
      const s = await serverSettings()
      st = s
      if (!keepForm) form = valuesOf(s)
      error = ''
    } catch (err) {
      error = err.message
    }
  }

  // Während des Neustarts nur den Ablauf abfragen, danach alles neu laden
  async function poll() {
    if (!st?.active) return
    try {
      const p = await serverSettingsProgress()
      if (p.active) Object.assign(st, { step: p.step, active: true })
      else await load(false)
    } catch {
      // kurz weg, nächster Takt
    }
  }

  onMount(() => {
    load(false)
    const t = setInterval(poll, 2000)
    return () => {
      clearInterval(t)
      unsavedSettings.set(false)
    }
  })

  async function setLive(id, label, value, shown) {
    busy = id
    live = null
    try {
      await setServerLive(id, String(value))
      live = { ok: true, text: `${label}: ${shown}` }
    } catch (err) {
      live = { ok: false, text: `${label}: ${err.message}` }
    }
    await load(true) // zeigt, was auf dem Server wirklich gilt
    busy = ''
  }

  function setNumber(rule, el) {
    const n = Number(el.value)
    if (el.value === '' || !Number.isInteger(n) || n < rule.min || n > rule.max) {
      live = { ok: false, text: `${rule.label}: bitte eine ganze Zahl von ${rule.min} bis ${rule.max} eintragen.` }
      el.value = rule.value
      return
    }
    setLive(rule.id, rule.label, n, `${n} ${rule.unit ?? ''}`.trim())
  }

  async function save() {
    formError = ''
    const bad = changed.find((p) => p.kind === 'int' && (!Number.isInteger(form[p.key]) || form[p.key] < p.min || form[p.key] > p.max))
    if (bad) {
      formError = `${bad.label}: bitte eine ganze Zahl von ${bad.min} bis ${bad.max} eintragen.`
      return
    }
    // Spielerzahl frisch holen, der Tab kann lange offen sein
    try {
      const { online, players } = await serverSettingsProgress()
      Object.assign(st, { online, players })
    } catch (err) {
      formError = err.message
      return
    }
    const who = st.players > 0
      ? `${st.players === 1 ? 'Ein Spieler ist online und wird' : `${st.players} Spieler sind online und werden`} 5 Minuten vorher gewarnt.`
      : 'Es ist niemand online, der Neustart beginnt sofort.'
    if (!confirm(`Einstellungen speichern und Server neu starten?\n\n${st.online ? who : 'Läuft der Server gerade nicht, wird nur gespeichert.'}`)) return
    saving = true
    try {
      const p = await saveServerProps(Object.fromEntries(changed.map((c) => [c.key, String(form[c.key])])))
      Object.assign(st, { active: true, step: p.step, last: null })
    } catch (err) {
      formError = err.message
    } finally {
      saving = false
    }
  }

  const fmt = (t) => new Date(t).toLocaleString('de-DE', { day: '2-digit', month: '2-digit', hour: '2-digit', minute: '2-digit' })
</script>

{#if error}<div class="panel wide"><p class="err-msg" role="alert">✖ {error}</p></div>{/if}
{#if !st && !error}
  <div class="panel wide"><p class="empty">Lade …</p></div>
{:else if st}
  {#if st.active}
    <div class="panel wide"><p role="status">⏳ {st.step || 'Die Einstellungen werden übernommen'} …</p></div>
  {/if}

  <div class="panel wide">
    <h2>Spiel</h2>
    <p class="dim">Wirkt sofort, ohne Neustart.</p>
    {#if st.active}
      <p class="dim">Wieder verfügbar, sobald der Neustart fertig ist.</p>
    {:else if !st.online}
      <p class="warn-msg">Der Minecraft-Server ist nicht erreichbar. Diese Einstellungen gehen nur, wenn er läuft.</p>
    {:else}
      <div class="rows">
        <label class="line">
          <span>Schwierigkeit</span>
          <select value={st.difficulty} disabled={!!busy || !st.difficulty}
            onchange={(e) => setLive('difficulty', 'Schwierigkeit', e.target.value, levelName(e.target.value))}>
            {#each LEVELS as [id, name] (id)}<option value={id}>{name}</option>{/each}
          </select>
        </label>
        {#each st.rules as r (r.id)}
          <label class="line">
            <span>{r.label}{#if r.hint}<small>{r.hint}</small>{/if}</span>
            {#if r.kind === 'bool'}
              <input type="checkbox" checked={r.value === 'true'} disabled={!!busy}
                onchange={(e) => setLive(r.id, r.label, e.target.checked, e.target.checked ? 'an' : 'aus')} />
            {:else}
              <span class="num"><input type="number" min={r.min} max={r.max} value={r.value} disabled={!!busy} onchange={(e) => setNumber(r, e.target)} />{r.unit}</span>
            {/if}
          </label>
        {/each}
      </div>
      {#if busy}<p class="dim" role="status">Wird gesetzt …</p>
      {:else if live}<p class={live.ok ? 'ok-msg' : 'err-msg'} role="status">{live.ok ? '✔' : '✖'} {live.text}</p>{/if}
    {/if}
  </div>

  <ServerIcon {st} onchange={() => load(true)} />

  <div class="panel wide">
    <h2>Server</h2>
    <p class="dim">Wirkt nach einem Neustart. Sind Spieler online, werden sie 5 Minuten vorher gewarnt.</p>
    {#if st.propsError}
      <p class="err-msg">✖ {st.propsError}</p>
    {:else}
      {#if !st.canEdit}<p class="warn-msg">Zum Ändern braucht MSM den Container mc-restore. Er entsteht beim Einrichten der Backups (siehe INSTALL.md).</p>{/if}
      <div class="rows">
        {#each st.props as p (p.key)}
          {@const off = p.locked || !st.canEdit || st.active || saving}
          <label class="line" class:tall={p.kind === 'text'}>
            <span>{p.label}
              {#if p.locked}<small>🔒 In der Docker-Konfiguration festgelegt, hier nicht änderbar.</small>{:else if p.hint}<small>{p.hint}</small>{/if}
            </span>
            {#if p.kind === 'bool'}
              <input type="checkbox" checked={form[p.key] === 'true'} disabled={off} onchange={(e) => (form[p.key] = String(e.target.checked))} />
            {:else if p.kind === 'text'}
              <textarea rows="2" maxlength={p.max} bind:value={form[p.key]} disabled={off}></textarea>
            {:else}
              <span class="num"><input type="number" min={p.min} max={p.max} step="1" bind:value={form[p.key]} disabled={off} />{p.unit ?? ''}</span>
            {/if}
          </label>
        {/each}
      </div>
      {#if st.canEdit}
        <div class="foot">
          <button class="btn accent" onclick={save} disabled={!changed.length || st.active || saving}>Speichern + Neustart</button>
          {#if changed.length && !st.active}
            <button class="btn" onclick={() => (form = valuesOf(st))}>Verwerfen</button>
            <span class="unsaved">● {changed.length === 1 ? '1 Änderung' : `${changed.length} Änderungen`} nicht gespeichert</span>
          {/if}
        </div>
      {/if}
      {#if formError}<p class="err-msg" role="alert">✖ {formError}</p>{/if}
      {#if st.last && !st.active}<p class={st.last.ok ? 'ok-msg' : 'err-msg'}>{st.last.ok ? '✔' : '✖'} {fmt(st.last.time)}: {st.last.message}</p>{/if}
    {/if}
  </div>
{/if}

<style>
  .rows { max-width: 44rem; margin-top: 0.6rem; }
  .line { display: flex; justify-content: space-between; align-items: center; gap: 1rem; padding: 0.55rem 0; border-bottom: 1px solid var(--panel-border); font-size: 0.9rem; }
  .line > span:first-child { min-width: 0; }
  small { display: block; color: var(--text-dim); font-size: 0.78rem; margin-top: 0.15rem; }
  input[type='checkbox'] { width: 1.15rem; height: 1.15rem; flex: none; accent-color: var(--accent); }
  .num { display: flex; align-items: center; gap: 0.4rem; flex: none; width: 9.5rem; font-size: 0.85rem; color: var(--text-dim); }
  .num input { width: 5rem; }
  .num input, select, textarea { background: var(--panel); color: var(--text); border: 1px solid var(--panel-border); border-radius: 5px; padding: 0.4rem 0.6rem; font: inherit; font-size: 0.85rem; }
  select { flex: none; width: 9.5rem; }
  textarea { flex: 0 1 22rem; min-width: 0; resize: vertical; }
  :is(input, select, textarea):disabled { opacity: 0.55; }
  .foot { display: flex; flex-wrap: wrap; gap: 0.6rem; align-items: center; margin-top: 0.9rem; }
  .btn { background: var(--panel-border); border: none; border-radius: 5px; color: var(--text); padding: 0.45rem 0.9rem; cursor: pointer; font-size: 0.85rem; }
  .btn.accent { background: var(--accent); color: #0f1419; font-weight: 600; }
  .btn:disabled { opacity: 0.4; cursor: default; }
  .dim { color: var(--text-dim); font-size: 0.85rem; }
  .unsaved, .warn-msg { color: var(--warn); font-size: 0.85rem; }
  .ok-msg { color: var(--accent); font-size: 0.85rem; margin-top: 0.7rem; }
  .err-msg { color: var(--err); font-size: 0.85rem; margin-top: 0.7rem; }
  @media (max-width: 560px) {
    .line.tall { flex-direction: column; align-items: stretch; }
    .line.tall textarea { flex: none; width: 100%; box-sizing: border-box; }
  }
</style>
