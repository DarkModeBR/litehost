<script>
  import { onMount } from 'svelte'
  import { api } from '../lib/api.js'
  import { nodeOnline, metrics, connected, primeNodes, onNodeUpdated } from '../lib/live.js'
  import MachineCard from '../components/MachineCard.svelte'
  import AddMachine from '../components/AddMachine.svelte'
  import MachineEdit from '../components/MachineEdit.svelte'
  import SkeletonCards from '../components/SkeletonCards.svelte'
  import { accountOptions } from '../lib/nodes.js'

  let nodes = $state(null)
  let loadError = $state('')
  let adding = $state(false)
  let editing = $state(null) // the node being edited
  let editOpen = $state(false)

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

  // Edited here or elsewhere, or the agent reconnected from a new IP: refetch.
  onMount(() => {
    load()
    return onNodeUpdated(() => {
      if (nodes) load()
    })
  })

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

  function edit(node) {
    editing = node
    editOpen = true
  }

  function saved(updated) {
    if (nodes && updated?.id) nodes = nodes.map((n) => (n.id === updated.id ? { ...n, ...updated } : n))
  }

  const isOnline = (n) => $nodeOnline[n.id] ?? n.online
  const onlineCount = $derived((nodes ?? []).filter(isOnline).length)
</script>

<section class="page">
  <div class="page-head">
    <div>
      <h1>Máquinas</h1>
      {#if nodes?.length}
        <p class="count num">
          <span class="dot {onlineCount ? 'ok' : 'idle'}" aria-hidden="true"></span>
          {onlineCount} de {nodes.length} online
        </p>
      {:else}
        <p>As VPS que rodam os seus bots.</p>
      {/if}
    </div>
    <button class="btn btn-primary" type="button" onclick={() => (adding = true)}>
      <i class="bi bi-plus-lg" aria-hidden="true"></i>Adicionar máquina
    </button>
  </div>

  {#if loadError}
    <div class="empty failed">
      <span class="icon" aria-hidden="true"><i class="bi bi-exclamation-triangle"></i></span>
      <h2>Não foi possível carregar as máquinas</h2>
      <p>{loadError}</p>
      <button class="btn" type="button" onclick={load}><i class="bi bi-arrow-clockwise" aria-hidden="true"></i>Tentar de novo</button>
    </div>
  {:else if nodes === null}
    <SkeletonCards count={2} label="Carregando máquinas…" />
  {:else if nodes.length === 0}
    <div class="empty">
      <span class="icon" aria-hidden="true"><i class="bi bi-hdd-rack"></i></span>
      <h2>Nenhuma máquina ainda</h2>
      <p>Cada VPS roda um agente leve que recebe os seus bots. Adicione a primeira para começar.</p>
      <button class="btn btn-primary" type="button" onclick={() => (adding = true)}>
        <i class="bi bi-plus-lg" aria-hidden="true"></i>Adicionar a primeira máquina
      </button>
    </div>
  {:else}
    <div class="card-grid">
      {#each nodes as node (node.id)}
        <MachineCard {node} online={isOnline(node)} m={$metrics[node.id]?.node} ondeleted={load} onedit={edit} />
      {/each}
    </div>
  {/if}
</section>

<AddMachine bind:open={adding} oncreated={load} />
<MachineEdit bind:open={editOpen} node={editing} accounts={accountOptions(nodes)} onsaved={saved} />
