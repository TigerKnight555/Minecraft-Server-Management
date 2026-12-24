<script>
  // „Was ist los?": Hinweise vom Server, wichtigste zuerst.
  import { onMount } from 'svelte'
  import { attention, mc } from './stream.js'

  let { go } = $props()
  let items = $state(null)
  let failed = $state(false)

  async function load() {
    try {
      items = (await attention()).items
      failed = false
    } catch {
      failed = true // nie „alles in Ordnung" zeigen, wenn wir es nicht wissen
    }
  }
  onMount(() => {
    const t = setInterval(load, 30000)
    return () => clearInterval(t)
  })
  // sofort laden und wenn der Server aus- oder angeht
  let online = $derived($mc?.online)
  $effect(() => {
    online
    load()
  })

  let problems = $derived((items ?? []).filter((i) => i.level === 'error' || i.level === 'warn'))
  let notes = $derived((items ?? []).filter((i) => i.level === 'busy' || i.level === 'info'))
  const NAMES = { server: 'Server', perf: 'Leistung', mods: 'Mods', routines: 'Routinen', backups: 'Backups', settings: 'Einstellungen' }
  const ICONS = { error: '✖', warn: '⚠', busy: '⏳', info: '•' }
  const LABELS = { error: 'Problem', warn: 'Warnung', busy: 'Läuft gerade', info: 'Hinweis' }
</script>

{#snippet row(i)}
  <li class={i.level}>
    <span class="icon" role="img" aria-label={LABELS[i.level]}>{ICONS[i.level]}</span>
    <div class="text">
      <strong>{i.title}</strong>
      {#if i.detail}<div class="dim">{i.detail}</div>{/if}
    </div>
    {#if NAMES[i.tab]}<button class="btn" onclick={() => go(i.tab)}>{NAMES[i.tab]} öffnen</button>{/if}
  </li>
{/snippet}

<section class="panel attention" aria-label="Was ist los?">
  <h2>Was ist los?</h2>
  {#if failed}
    <p class="warn-msg" role="status">⚠ Der aktuelle Stand lässt sich gerade nicht abrufen.</p>
  {:else if !items}
    <p class="dim">Lade …</p>
  {:else}
    {#if problems.length}
      <ul>{#each problems as i (i.id)}{@render row(i)}{/each}</ul>
    {:else}
      <p class="ok-msg">✔ Alles in Ordnung</p>
    {/if}
    {#if notes.length}<ul class="notes">{#each notes as i (i.id)}{@render row(i)}{/each}</ul>{/if}
  {/if}
</section>

<style>
  .attention { margin-bottom: 1.5rem; }
  p { margin: 0; font-size: 0.9rem; }
  ul { list-style: none; margin: 0; padding: 0; }
  li { display: flex; align-items: center; gap: 0.7rem; padding: 0.5rem 0; font-size: 0.9rem; }
  li + li, .notes { border-top: 1px solid var(--panel-border); }
  p + .notes { margin-top: 0.7rem; }
  .icon { flex: none; width: 1.2rem; text-align: center; color: var(--text-dim); }
  .error .icon, .error strong { color: var(--err); }
  .warn .icon, .warn strong { color: var(--warn); }
  .notes strong { font-weight: 500; }
  .text { flex: 1; min-width: 0; overflow-wrap: anywhere; }
  .dim { color: var(--text-dim); font-size: 0.8rem; }
  .ok-msg { color: var(--accent); font-weight: 600; }
  .warn-msg { color: var(--warn); }
  .btn {
    flex: none; background: var(--panel-border); border: none; border-radius: 5px;
    color: var(--text); padding: 0.35rem 0.8rem; cursor: pointer; font-size: 0.8rem;
  }
  .btn:hover { background: #3a4552; }
  @media (max-width: 760px) {
    li { flex-wrap: wrap; align-items: flex-start; }
    .text { flex-basis: calc(100% - 1.9rem); }
    .btn { margin-left: 1.9rem; }
  }
</style>
