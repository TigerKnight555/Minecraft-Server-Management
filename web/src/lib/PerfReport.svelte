<script>
  import { onMount } from 'svelte'
  import { perfReport } from './stream.js'
  import { fmtNum, fmtMinutes, LEVEL, RESULT } from './perf.js'

  let { go } = $props()
  let r = $state(null)
  let error = $state('')
  let change = $state(0) // 0 = neueste Änderung

  async function load() {
    const want = change
    try {
      const res = await perfReport(want)
      if (want !== change) return // inzwischen eine andere gewählt
      r = res
      error = ''
    } catch (err) {
      error = err.message
    }
  }
  onMount(() => {
    load()
    const t = setInterval(load, 60_000)
    return () => clearInterval(t)
  })

  const day = (iso) => new Date(iso).toLocaleDateString('de-DE', { day: '2-digit', month: '2-digit' })
  const unit = (v, u) => (v == null ? '—' : `${u === '%' ? Math.round(v) : fmtNum(v)} ${u}`)
  const COLOR = { full: 'err', tight: 'warn', good: 'ok', few: '' }
</script>

{#snippet side(s)}
  {#if s.state === 'few'}
    <span class="dim">{s.minutes ? `erst ${fmtMinutes(s.minutes)}` : 'nicht gemessen'}</span>
  {:else}
    {s.mspt == null ? `${unit(s.cpu, '%')} Kern` : unit(s.mspt, 'ms')}
  {/if}
{/snippet}

{#if error}
  <div class="panel report"><div class="hint">Auswertung: {error}</div></div>
{/if}
{#if r}
  <div class="panel report verdict {COLOR[r.verdict.state]}">
    <strong>{r.verdict.title}</strong>
    <p>{r.verdict.text}</p>
    {#if r.verdict.goto}
      <button onclick={() => go(r.verdict.goto)}>Zu den Server-Einstellungen</button>
    {/if}
  </div>

  <div class="panels report">
    <div class="panel">
      <h2>Nach Spielerzahl ({r.changed ? `seit der Änderung am ${day(r.since)}` : 'letzte 30 Tage'})</h2>
      {#if !r.levels.length}
        <div class="empty">Noch keine Messung mit Spielern</div>
      {:else}
        <div class="scroll">
          <table>
            <thead><tr><th>Spieler</th><th>Gemessen</th><th>Server-Thread</th><th>Zeit pro Tick</th><th></th></tr></thead>
            <tbody>
              {#each r.levels as l (l.players)}
                <tr>
                  <td>{l.players}</td>
                  <td>{fmtMinutes(l.minutes)}</td>
                  <td>{unit(l.cpu, '%')}</td>
                  <td>{unit(l.mspt, 'ms')}</td>
                  <td><span class="badge {LEVEL[l.state][1]}">{LEVEL[l.state][0]}</span></td>
                </tr>
              {/each}
            </tbody>
          </table>
        </div>
        <p class="legend">Typische Werte (Median). Über 50 ms pro Tick läuft das Spiel langsamer.</p>
      {/if}
    </div>

    <div class="panel">
      <h2>Vorher und nachher</h2>
      {#if !r.changes.length}
        <div class="empty">Sobald du im Tab „Server“ die Sichtweite oder Simulationsweite änderst, siehst du hier, ob es geholfen hat.</div>
      {:else}
        <label>
          Änderung
          <select value={r.selected} onchange={(e) => { change = Number(e.currentTarget.value); load() }}>
            {#each r.changes as c (c.id)}
              <option value={c.id}>{day(c.time)}: {c.text}</option>
            {/each}
          </select>
        </label>
        {#if !r.compare.length}
          <div class="empty">Dazu gibt es keine Messung mit Spielern</div>
        {:else}
          <div class="scroll">
            <table>
              <thead><tr><th>Spieler</th><th>Vorher</th><th>Nachher</th><th></th></tr></thead>
              <tbody>
                {#each r.compare as c (c.players)}
                  <tr>
                    <td>{c.players}</td>
                    <td>{@render side(c.before)}</td>
                    <td>{@render side(c.after)}</td>
                    <td><span class="badge {RESULT[c.result][1]}">{RESULT[c.result][0]}</span></td>
                  </tr>
                {/each}
              </tbody>
            </table>
          </div>
          <p class="legend">
            Zeit pro Tick bei gleicher Spielerzahl. Auch was ihr macht, zählt: Erkunden kostet mehr als Bauen.
          </p>
        {/if}
      {/if}
    </div>
  </div>
{/if}

<style>
  .report { margin-bottom: 1rem; }
  .verdict { border-left: 4px solid var(--panel-border); }
  .verdict.ok { border-left-color: var(--accent); }
  .verdict.warn { border-left-color: var(--warn); }
  .verdict.err { border-left-color: var(--err); }
  .verdict p { margin: 0.35rem 0 0; color: var(--text-dim); font-size: 0.9rem; }
  .verdict button {
    margin-top: 0.7rem; background: var(--accent); color: #0f1419; border: none; border-radius: 6px;
    padding: 0.45rem 0.9rem; cursor: pointer; font-weight: 600;
  }
  .scroll { overflow-x: auto; }
  table { width: 100%; border-collapse: collapse; font-size: 0.85rem; }
  td, th { padding: 0.35rem 0.5rem; border-bottom: 1px solid var(--panel-border); text-align: left; }
  td { white-space: nowrap; }
  th { color: var(--text-dim); font-weight: 500; }
  @media (max-width: 480px) { td, th { padding: 0.35rem 0.25rem; } }
  .badge { border-radius: 6px; padding: 0.1rem 0.5rem; background: var(--panel-border); white-space: nowrap; font-size: 0.8rem; }
  .badge.ok { color: var(--accent); }
  .badge.warn { color: var(--warn); }
  .badge.err { color: var(--err); }
  label { display: block; color: var(--text-dim); font-size: 0.8rem; margin-bottom: 0.6rem; }
  select {
    display: block; width: 100%; margin-top: 0.25rem; background: #0a0e12; color: var(--text);
    border: 1px solid var(--panel-border); border-radius: 6px; padding: 0.4rem;
  }
  .hint { color: var(--warn); font-size: 0.85rem; }
  .dim, .legend { color: var(--text-dim); }
  .legend { font-size: 0.75rem; margin: 0.6rem 0 0; }
</style>
