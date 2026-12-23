<script>
  import { onMount } from 'svelte'
  import { auditLog } from './stream.js'
  import { GROUPS, select } from './audit.js'

  const PAGE = 200 // so viele liefert der Server je Abruf
  let entries = $state([])
  let loaded = $state(false)
  let more = $state(false)
  let busy = $state(false)
  let error = $state('')

  let group = $state('')
  let failedOnly = $state(false)
  let search = $state('')
  let shown = $derived(select(entries, { group, failedOnly, search }))
  let filtered = $derived(!!group || failedOnly || !!search.trim())

  async function refresh() {
    try {
      const fresh = await auditLog()
      if (!loaded) more = fresh.length === PAGE
      // Neues vorne anfügen, nachgeladene ältere Einträge behalten
      const oldest = fresh.at(-1)?.id ?? 0
      const kept = entries.filter((e) => e.id < oldest)
      if (loaded && entries.length && oldest > entries[0].id + 1) {
        entries = fresh // Lücke (lange im Hintergrund): neu anfangen
        more = true
      } else entries = [...fresh, ...kept]
      loaded = true
      error = ''
    } catch (err) {
      error = err.message
    }
  }

  async function older() {
    busy = true
    try {
      const next = await auditLog(entries.at(-1).id)
      entries = [...entries, ...next]
      more = next.length === PAGE
      error = ''
    } catch (err) {
      error = err.message
    } finally {
      busy = false
    }
  }

  onMount(() => {
    refresh()
    const t = setInterval(refresh, 15000)
    return () => clearInterval(t)
  })

  const fmtTime = (t) => new Date(t).toLocaleString('de-DE', { day: '2-digit', month: '2-digit', year: 'numeric', hour: '2-digit', minute: '2-digit' })
</script>

<div class="panel wide">
  <h2>Audit-Log</h2>
  <div class="filter">
    <div class="chips" role="group" aria-label="Bereich">
      {#each [['', 'Alle'], ...GROUPS] as [id, label] (id)}
        <button class="chip" class:on={group === id} aria-pressed={group === id} onclick={() => (group = id)}>{label}</button>
      {/each}
    </div>
    <label class="check"><input type="checkbox" bind:checked={failedOnly} /> Nur Fehler</label>
    <input type="search" bind:value={search} placeholder="Suchen …" aria-label="Audit durchsuchen" />
  </div>
  {#if error}<div class="err-msg" role="alert">{error}</div>{/if}
  {#if !loaded && !error}
    <div class="empty">Lade …</div>
  {:else if loaded && entries.length === 0}
    <div class="empty">Noch keine Einträge. Jede Aktion im Dashboard landet hier.</div>
  {:else if loaded && shown.length === 0}
    <div class="empty">Nichts gefunden{more ? ' in den geladenen Einträgen' : ''}.</div>
  {:else}
    <table class="audit-table stack">
      <tbody>
        {#each shown as e (e.id)}
          <tr>
            <td class="time">{fmtTime(e.time)}</td>
            <td class="action" class:failed={e.failed} title={e.raw}>{#if e.failed}✖ {/if}{e.text}</td>
            <td class="dim">{e.detail}</td>
          </tr>
        {/each}
      </tbody>
    </table>
  {/if}
  {#if more}
    <div class="foot">
      <button class="btn" onclick={older} disabled={busy}>{busy ? 'Lädt …' : 'Ältere laden'}</button>
      {#if filtered}<span class="dim">Der Filter durchsucht {entries.length} geladene Einträge.</span>{/if}
    </div>
  {/if}
</div>

<style>
  .filter { display: flex; flex-wrap: wrap; gap: 0.6rem 1rem; align-items: center; margin-bottom: 0.8rem; }
  .chips { display: flex; flex-wrap: wrap; gap: 0.35rem; }
  .chip, .btn {
    background: var(--panel-border); border: none; border-radius: 5px;
    color: var(--text); padding: 0.4rem 0.8rem; cursor: pointer; font-size: 0.8rem;
  }
  .chip.on { background: var(--accent); color: #0f1419; font-weight: 600; }
  .btn:disabled { opacity: 0.4; cursor: default; }
  .check { display: flex; gap: 0.4rem; align-items: center; font-size: 0.85rem; }
  input[type='search'] {
    background: var(--panel); border: 1px solid var(--panel-border); border-radius: 5px;
    color: var(--text); padding: 0.4rem 0.6rem; font-size: 0.85rem; flex: 1 1 10rem; max-width: 20rem; min-width: 0;
  }
  .audit-table { width: 100%; border-collapse: collapse; font-size: 0.85rem; }
  .audit-table td { padding: 0.4rem 0.6rem; border-bottom: 1px solid var(--panel-border); overflow-wrap: anywhere; }
  .time { white-space: nowrap; color: var(--text-dim); font-size: 0.8rem; }
  .action { font-weight: 600; }
  .action.failed { color: var(--err); }
  .foot { display: flex; flex-wrap: wrap; gap: 0.8rem; align-items: center; margin-top: 0.8rem; }
  .dim { color: var(--text-dim); font-size: 0.8rem; }
  .err-msg { color: var(--err); font-size: 0.85rem; margin-bottom: 0.6rem; }
</style>
