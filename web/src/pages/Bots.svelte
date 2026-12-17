<script>
  import { onMount, untrack } from 'svelte'
  import { api } from '../lib/api.js'
  import { botStatus, nodeOnline, metrics, connected, primeBots, primeNodes } from '../lib/live.js'
  import { displayStatus } from '../lib/format.js'
  import BotRow from '../components/BotRow.svelte'

  let bots = $state(null)
  let nodeCount = $state(0)
  let loadError = $state('')

  async function load() {
    try {
      const [b, n] = await Promise.all([api('GET', '/api/bots'), api('GET', '/api/nodes')])
      primeBots(b)
      primeNodes(n)
      bots = b
      nodeCount = n.length
      loadError = ''
    } catch (e) {
      if (e.status !== 401) loadError = e.message
    }
  }

  onMount(load)

  // After a reconnect, reload so nothing missed while offline stays stale.
  let wasConnected = false
  $effect(() => {
    const c = $connected
    if (c && !wasConnected && untrack(() => bots) !== null) load()
    wasConnected = c
  })

  function statusOf(bot) {
    return displayStatus($botStatus[bot.id] ?? bot.status, $nodeOnline[bot.nodeId])
  }

  function metricOf(bot) {
    return $metrics[bot.nodeId]?.bots?.find((m) => m.botId === bot.id)
  }

  const onlineCount = $derived((bots ?? []).filter((b) => statusOf(b) === 'running').length)
</script>

<section class="page">
  <div class="page-head">
    <div>
      <h1>Bots</h1>
      {#if bots?.length}
        <p class="num">{onlineCount} de {bots.length} online</p>
      {/if}
    </div>
    <a class="btn btn-primary" href="#/bots/new">Novo bot</a>
  </div>

  {#if loadError}
    <div class="empty">
      <h2>Não foi possível carregar os bots</h2>
      <p>{loadError}</p>
      <button class="btn" type="button" onclick={load}>Tentar de novo</button>
    </div>
  {:else if bots === null}
    <p class="loading" role="status">Carregando bots…</p>
  {:else if bots.length === 0 && nodeCount === 0}
    <div class="empty">
      <h2>Nenhuma máquina conectada</h2>
      <p>Os bots rodam nas suas VPS. Adicione a primeira máquina e depois envie o seu bot.</p>
      <a class="btn" href="#/machines">Adicionar máquina</a>
    </div>
  {:else if bots.length === 0}
    <div class="empty">
      <h2>Nenhum bot ainda</h2>
      <p>Envie o .zip do seu bot. O LiteHost detecta a linguagem, instala as dependências e mantém o bot no ar.</p>
      <a class="btn" href="#/bots/new">Enviar o primeiro bot</a>
    </div>
  {:else}
    <ul class="list">
      {#each bots as bot (bot.id)}
        <BotRow {bot} status={statusOf(bot)} metric={metricOf(bot)} />
      {/each}
    </ul>
  {/if}
</section>

<style>
  .list {
    container: bots / inline-size;
    display: grid;
    gap: 8px;
    margin: 0;
    padding: 0;
    list-style: none;
  }
</style>
