<script>
  import { onMount, untrack } from 'svelte'
  import { api } from '../lib/api.js'
  import { botStatus, nodeOnline, metrics, connected, primeBots, primeNodes, onNodeUpdated } from '../lib/live.js'
  import { displayStatus } from '../lib/format.js'
  import BotCard from '../components/BotCard.svelte'
  import SkeletonCards from '../components/SkeletonCards.svelte'

  let bots = $state(null)
  let nodes = $state([])
  let loadError = $state('')

  async function load() {
    try {
      const [b, n] = await Promise.all([api('GET', '/api/bots'), api('GET', '/api/nodes')])
      primeBots(b)
      primeNodes(n)
      bots = b
      nodes = n
      loadError = ''
    } catch (e) {
      if (e.status !== 401) loadError = e.message
    }
  }

  onMount(() => {
    load()
    // A machine was renamed or restyled: refresh the names and icons on the cards.
    return onNodeUpdated(() => {
      if (bots !== null) load()
    })
  })

  const nodeById = $derived(Object.fromEntries(nodes.map((n) => [n.id, n])))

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
        <p class="count num">
          <span class="dot {onlineCount ? 'ok' : 'idle'}" aria-hidden="true"></span>
          {onlineCount} de {bots.length} online
        </p>
      {:else}
        <p>Seus bots do Discord, onde rodam e como estão agora.</p>
      {/if}
    </div>
    <a class="btn btn-primary" href="#/bots/new"><i class="bi bi-plus-lg" aria-hidden="true"></i>Novo bot</a>
  </div>

  {#if loadError}
    <div class="empty failed">
      <span class="icon" aria-hidden="true"><i class="bi bi-exclamation-triangle"></i></span>
      <h2>Não foi possível carregar os bots</h2>
      <p>{loadError}</p>
      <button class="btn" type="button" onclick={load}><i class="bi bi-arrow-clockwise" aria-hidden="true"></i>Tentar de novo</button>
    </div>
  {:else if bots === null}
    <SkeletonCards count={3} label="Carregando bots…" />
  {:else if bots.length === 0 && nodes.length === 0}
    <div class="empty">
      <span class="icon" aria-hidden="true"><i class="bi bi-hdd-rack"></i></span>
      <h2>Nenhuma máquina conectada</h2>
      <p>Os bots rodam nas suas VPS. Adicione a primeira máquina e depois envie o seu bot.</p>
      <a class="btn btn-primary" href="#/machines"><i class="bi bi-plus-lg" aria-hidden="true"></i>Adicionar máquina</a>
    </div>
  {:else if bots.length === 0}
    <div class="empty">
      <span class="icon" aria-hidden="true"><i class="bi bi-robot"></i></span>
      <h2>Nenhum bot ainda</h2>
      <p>Envie o .zip do seu bot. O LiteHost detecta a linguagem, instala as dependências e mantém o bot no ar.</p>
      <a class="btn btn-primary" href="#/bots/new"><i class="bi bi-file-earmark-zip" aria-hidden="true"></i>Enviar o primeiro bot</a>
    </div>
  {:else}
    <ul class="card-grid">
      {#each bots as bot (bot.id)}
        <BotCard {bot} status={statusOf(bot)} metric={metricOf(bot)} node={nodeById[bot.nodeId]} />
      {/each}
    </ul>
  {/if}
</section>
