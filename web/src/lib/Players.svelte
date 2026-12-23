<script>
  import { onMount } from 'svelte'
  import { listPlayers, changePlayer } from './stream.js'

  let st = $state(null)
  let error = $state('')
  let busy = $state(false)
  let result = $state(null) // { ok, text }
  let newName = $state('')
  let search = $state('')
  let ask = $state(null) // { action: 'kick' | 'ban', name }: wartet auf den Grund
  let reason = $state('')
  let enabling = $state(false) // Rückfrage vor dem Einschalten der Whitelist

  let locked = $derived(busy || !st?.online)
  let shown = $derived((st?.players ?? []).filter((p) => p.name.toLowerCase().includes(search.trim().toLowerCase())))

  async function load() {
    try {
      st = await listPlayers()
      error = ''
    } catch (err) {
      error = err.message
    }
  }

  onMount(() => {
    load()
    const t = setInterval(() => !busy && !document.hidden && load(), 15000)
    return () => clearInterval(t)
  })

  async function run(action, body, done) {
    busy = true
    result = null
    try {
      await changePlayer(action, body)
      result = { ok: true, text: done }
    } catch (err) {
      result = { ok: false, text: err.message }
    }
    await load() // zeigt, was wirklich gilt
    busy = false
    return result.ok
  }

  async function add(e) {
    e.preventDefault()
    const name = newName.trim()
    if (name && (await run('whitelist-add', { name }, `${name} steht auf der Whitelist.`))) newName = ''
  }

  const toggleList = (p) => p.whitelisted
    ? run('whitelist-remove', { name: p.name }, `${p.name} steht nicht mehr auf der Whitelist.`)
    : run('whitelist-add', { name: p.name }, `${p.name} steht auf der Whitelist.`)

  function toggleOp(p) {
    if (p.op) return run('deop', { name: p.name }, `${p.name} ist kein Operator mehr.`)
    if (!confirm(`${p.name} zum Operator machen?\n\nOperatoren dürfen alle Serverbefehle nutzen: Spieler sperren, Gegenstände geben, die Welt verändern und den Server stoppen.`)) return
    run('op', { name: p.name }, `${p.name} ist jetzt Operator.`)
  }

  function open(action, name) {
    ask = { action, name }
    reason = ''
  }

  async function confirmAsk(e) {
    e.preventDefault()
    const { action, name } = ask
    if (await run(action, { name, reason }, action === 'ban' ? `${name} ist gesperrt.` : `${name} wurde gekickt.`)) ask = null
  }

  async function enable(add) {
    if (await run('whitelist-on', { add }, 'Die Whitelist ist an.')) enabling = false
  }

  const seen = (t) => new Date(t).toLocaleDateString('de-DE', { day: '2-digit', month: '2-digit', year: 'numeric' })
</script>

{#if error}<div class="panel wide"><p class="err-msg" role="alert">✖ {error}</p></div>{/if}
{#if !st && !error}
  <div class="panel wide"><p class="empty">Lade …</p></div>
{:else if st}
  <div class="panel wide">
    <h2>Whitelist</h2>
    <p>
      {#if st.whitelistOn}<b class="on">An.</b> Nur Spieler auf der Whitelist und Operatoren kommen auf den Server.
      {:else}<b>Aus.</b> Jeder, der die Adresse kennt, kommt auf den Server.{/if}
    </p>
    {#if !st.online}<p class="warn-msg">Der Minecraft-Server ist nicht erreichbar. Ändern geht nur, wenn er läuft.</p>{/if}

    {#if enabling && !st.whitelistOn}
      <div class="ask">
        {#if st.missing.length}
          <p>Diese bekannten Spieler stehen nicht auf der Whitelist und kämen nicht mehr rein: <b>{st.missing.join(', ')}</b></p>
        {:else}
          <p>Alle bekannten Spieler stehen auf der Whitelist.</p>
        {/if}
        {#if st.unnamed}<p class="dim">{st.unnamed === 1 ? 'Von einem weiteren früheren Spieler' : `Von ${st.unnamed} weiteren früheren Spielern`} kennt der Server den Namen nicht mehr. Bei Bedarf bitte von Hand eintragen.</p>{/if}
        <p class="dim">Wer gerade spielt, bleibt drin, außer in der server.properties steht enforce-whitelist=true.</p>
        <div class="foot">
          {#if st.missing.length}
            <button class="btn accent" onclick={() => enable(st.missing)} disabled={locked}>Alle eintragen + einschalten</button>
            <button class="btn" onclick={() => enable([])} disabled={locked}>Ohne sie einschalten</button>
          {:else}
            <button class="btn accent" onclick={() => enable([])} disabled={locked}>Einschalten</button>
          {/if}
          <button class="btn" onclick={() => (enabling = false)} disabled={busy}>Abbrechen</button>
        </div>
      </div>
    {:else}
      <div class="foot">
        {#if st.whitelistOn}
          <button class="btn" onclick={() => confirm('Whitelist ausschalten?\n\nDanach kommt jeder auf den Server, der die Adresse kennt.') && run('whitelist-off', {}, 'Die Whitelist ist aus.')} disabled={locked}>Ausschalten</button>
        {:else}
          <button class="btn" onclick={() => (enabling = true)} disabled={locked}>Einschalten …</button>
        {/if}
        <form onsubmit={add}>
          <input bind:value={newName} maxlength="17" placeholder="Minecraft-Name" aria-label="Minecraft-Name" autocomplete="off" disabled={locked} />
          <button class="btn accent" disabled={locked || !newName.trim()}>Auf die Whitelist</button>
        </form>
      </div>
    {/if}
    {#if busy}<p class="dim" role="status">Moment …</p>
    {:else if result}<p class={result.ok ? 'ok-msg' : 'err-msg'} role="status">{result.ok ? '✔' : '✖'} {result.text}</p>{/if}
  </div>

  <div class="panel wide">
    <h2>Spieler</h2>
    {#if st.players.length > 8}<input class="search" bind:value={search} placeholder="Suchen" aria-label="Spieler suchen" />{/if}
    {#each shown as p (p.name)}
      <div class="player">
        <div class="who">
          <b>{p.name}</b>
          {#if p.online}<span class="tag on">online</span>{/if}
          {#if p.op}<span class="tag">Operator</span>{/if}
          {#if p.whitelisted}<span class="tag">Whitelist</span>{/if}
          {#if p.banned}<span class="tag bad">gesperrt</span>{/if}
          <small>
            {#if p.banned && p.banReason}Grund: {p.banReason}{:else if !p.online}{p.lastSeen ? `zuletzt da: ${seen(p.lastSeen)}` : 'war noch nie da'}{/if}
          </small>
        </div>
        <div class="acts">
          <button class="btn" onclick={() => toggleList(p)} disabled={locked}>{p.whitelisted ? 'Von Whitelist nehmen' : 'Auf Whitelist'}</button>
          <button class="btn" onclick={() => toggleOp(p)} disabled={locked}>{p.op ? 'Operator entziehen' : 'Zum Operator'}</button>
          {#if p.online}<button class="btn" onclick={() => open('kick', p.name)} disabled={locked}>Kicken</button>{/if}
          {#if p.banned}
            <button class="btn" onclick={() => run('pardon', { name: p.name }, `${p.name} ist entsperrt.`)} disabled={locked}>Entsperren</button>
          {:else}
            <button class="btn bad" onclick={() => open('ban', p.name)} disabled={locked}>Sperren</button>
          {/if}
        </div>
        {#if ask?.name === p.name}
          <form class="ask" onsubmit={confirmAsk}>
            <p>{ask.action === 'ban'
              ? `${p.name} sperren? Der Spieler fliegt raus und kommt nicht mehr rein, bis du ihn entsperrst.`
              : `${p.name} kicken? Der Spieler fliegt raus, kann aber sofort wiederkommen.`}</p>
            <input bind:value={reason} maxlength="100" placeholder="Grund, den der Spieler sieht (freiwillig)" aria-label="Grund" />
            <div class="foot">
              <button class="btn bad" disabled={locked}>{ask.action === 'ban' ? 'Sperren' : 'Kicken'}</button>
              <button type="button" class="btn" onclick={() => (ask = null)} disabled={busy}>Abbrechen</button>
            </div>
          </form>
        {/if}
      </div>
    {:else}
      <p class="empty">{search ? 'Kein Treffer.' : 'Noch keine Spieler bekannt.'}</p>
    {/each}
    {#if st.unnamed}<p class="dim">{st.unnamed === 1 ? 'Ein früherer Spieler fehlt' : `${st.unnamed} frühere Spieler fehlen`} hier, weil der Server den Namen nicht mehr kennt.</p>{/if}
  </div>
{/if}

<style>
  p { font-size: 0.9rem; margin: 0.4rem 0; }
  .player { display: flex; flex-wrap: wrap; justify-content: space-between; align-items: center; gap: 0.5rem 1rem; padding: 0.6rem 0; border-bottom: 1px solid var(--panel-border); }
  .who { min-width: 0; overflow-wrap: anywhere; font-size: 0.9rem; }
  .acts, .foot, .foot form { display: flex; flex-wrap: wrap; gap: 0.4rem; align-items: center; }
  .foot { gap: 0.6rem; margin-top: 0.7rem; }
  .tag { border: 1px solid var(--panel-border); border-radius: 4px; padding: 0.05rem 0.4rem; margin-left: 0.3rem; font-size: 0.72rem; color: var(--text-dim); }
  .on { color: var(--accent); }
  .tag.bad { color: var(--err); }
  small { display: block; color: var(--text-dim); font-size: 0.78rem; margin-top: 0.15rem; }
  .ask { flex-basis: 100%; border: 1px solid var(--panel-border); border-radius: 6px; padding: 0.6rem 0.8rem; margin-top: 0.4rem; }
  input { background: var(--panel); color: var(--text); border: 1px solid var(--panel-border); border-radius: 5px; padding: 0.4rem 0.6rem; font: inherit; font-size: 0.85rem; min-width: 0; }
  .ask input { width: 100%; box-sizing: border-box; }
  .search { margin: 0.4rem 0; }
  .btn { background: var(--panel-border); border: none; border-radius: 5px; color: var(--text); padding: 0.4rem 0.75rem; cursor: pointer; font-size: 0.82rem; }
  .btn.accent { background: var(--accent); color: #0f1419; font-weight: 600; }
  .btn.bad { color: var(--err); }
  .btn:disabled { opacity: 0.4; cursor: default; }
  .dim { color: var(--text-dim); font-size: 0.85rem; }
  .warn-msg { color: var(--warn); }
  .ok-msg { color: var(--accent); }
  .err-msg { color: var(--err); }
</style>
