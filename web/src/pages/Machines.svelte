<script>
  import { onMount } from 'svelte'
  import { api } from '../lib/api.js'
  import { nodeOnline, metrics, connected, primeNodes } from '../lib/live.js'
  import MachineCard from '../components/MachineCard.svelte'
  import AddMachine from '../components/AddMachine.svelte'

  let nodes = $state(null)
  let loadError = $state('')
  let adding = $state(false)

  async function load() {
    try {
      const n = await api('GET', '/api/nodes')
      primeNodes(n)
      nodes = n
      loadError = ''
    } catch (e) {
      if (e.status !== 401) loadError = e.message
    }
  }

  onMount(load)

  // A machine that came online or dropped: reload for its hostname, RAM and last-seen time.
  // Also reload after the live connection comes back.
  let wasConnected = false
  $effect(() => {
    const live = $nodeOnline
    const c = $connected
    const reconnected = c && !wasConnected
    wasConnected = c
    if (nodes && (reconnected || nodes.some((n) => n.id in live && live[n.id] !== n.online))) load()
  })

  const isOnline = (n) => $nodeOnline[n.id] ?? n.online
  const onlineCount = $derived((nodes ?? []).filter(isOnline).length)
</script>

<section class="page">
  <div class="page-head">
    <div>
      <h1>Máquinas</h1>
      {#if nodes?.length}
        <p class="num">{onlineCount} de {nodes.length} online</p>
      {/if}
    </div>
    <button class="btn btn-primary" type="button" onclick={() => (adding = true)}>Adicionar máquina</button>
  </div>

  {#if loadError}
    <div class="empty">
      <h2>Não foi possível carregar as máquinas</h2>
      <p>{loadError}</p>
      <button class="btn" type="button" onclick={load}>Tentar de novo</button>
    </div>
  {:else if nodes === null}
    <p class="loading" role="status">Carregando máquinas…</p>
  {:else if nodes.length === 0}
    <div class="empty">
      <h2>Nenhuma máquina ainda</h2>
      <p>Cada VPS roda um agente leve que recebe os seus bots. Adicione a primeira para começar.</p>
      <button class="btn" type="button" onclick={() => (adding = true)}>Adicionar a primeira máquina</button>
    </div>
  {:else}
    <div class="grid">
      {#each nodes as node (node.id)}
        <MachineCard {node} online={isOnline(node)} m={$metrics[node.id]?.node} ondeleted={load} />
      {/each}
    </div>
  {/if}
</section>

<AddMachine bind:open={adding} oncreated={load} />

<style>
  .grid {
    display: grid;
    grid-template-columns: repeat(auto-fill, minmax(320px, 1fr));
    gap: 14px;
  }
  @media (max-width: 420px) {
    .grid {
      grid-template-columns: minmax(0, 1fr);
    }
  }
</style>
