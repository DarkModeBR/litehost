<script>
  // Move the bot, with its data, to another machine (POST /api/bots/{id}/move → 202; progress
  // arrives as bot.job). Machines show their free RAM with the same rule used to place a new
  // bot. The bot's machine must be online; otherwise the way out is a restore elsewhere.
  import { untrack } from 'svelte'
  import { api } from '../lib/api.js'
  import { formatMB } from '../lib/format.js'
  import { defaultChoice, machineChoices, moveNotes } from '../lib/relocate.js'
  import { toast } from '../lib/toast.js'
  import Modal from './Modal.svelte'
  import MachinePicker from './MachinePicker.svelte'

  let { open = $bindable(false), bot, sourceOnline = true, onstarted, onbackups } = $props()
  const uid = $props.id()
  const notes = moveNotes()

  let nodes = $state(null)
  let nodesError = $state('')
  let picked = $state('')
  let sending = $state(false)
  let error = $state('')

  async function loadNodes() {
    nodesError = ''
    try {
      nodes = await api('GET', '/api/nodes')
    } catch (e) {
      if (e.status !== 401) nodesError = e.message
    }
  }

  $effect(() => {
    if (!open) return
    untrack(() => {
      picked = ''
      error = ''
      nodes = null
      loadNodes()
    })
  })

  const choices = $derived(machineChoices(nodes, bot))
  const chosen = $derived(choices.find((c) => c.id === picked && c.usable) ?? choices.find((c) => c.id === defaultChoice(choices)) ?? null)

  async function submit(e) {
    e.preventDefault()
    if (!chosen || !sourceOnline) return
    sending = true
    error = ''
    try {
      await api('POST', `/api/bots/${bot.id}/move`, { nodeId: chosen.id })
      open = false
      toast.info(`Mudança para ${chosen.node.name} iniciada. Acompanhe o andamento no topo da página.`)
      onstarted?.()
    } catch (err) {
      if (err.status !== 401) error = err.message
    } finally {
      sending = false
    }
  }

  function goBackups() {
    open = false
    onbackups?.()
  }
</script>

<Modal bind:open title="Mover para outra máquina" icon="bi-arrow-left-right" locked={sending} wide>
  <form class="move" onsubmit={submit}>
    {#if !sourceOnline}
      <div class="note-warn" role="alert">
        <span>
          <strong>A máquina atual do bot está offline.</strong> Para mover é preciso copiar os arquivos de lá. Para tirar o bot de
          uma máquina que caiu, restaure um backup em outra máquina.
        </span>
      </div>
      <div class="buttons">
        <button class="btn btn-ghost" type="button" onclick={() => (open = false)}>Fechar</button>
        <button class="btn btn-primary" type="button" onclick={goBackups}>
          <i class="bi bi-shield-check" aria-hidden="true"></i>Ver backups
        </button>
      </div>
    {:else}
      <p class="muted lead">
        Escolha para onde levar <strong>{bot.name}</strong>. Ele precisa de <span class="num">{formatMB(bot.memoryMb)}</span> de RAM livre na
        máquina de destino.
      </p>

      {#if nodes === null && !nodesError}
        <div class="loading" role="status">
          <span class="sr-only">Carregando máquinas…</span>
          {#each { length: 2 } as _, i (i)}<span class="skeleton" style="height: 58px" aria-hidden="true"></span>{/each}
        </div>
      {:else if nodesError}
        <p class="form-error" role="alert">{nodesError}</p>
        <div><button class="btn btn-sm" type="button" onclick={loadNodes}><i class="bi bi-arrow-clockwise" aria-hidden="true"></i>Tentar de novo</button></div>
      {:else if choices.length === 0}
        <div class="empty slim">
          <span class="icon" aria-hidden="true"><i class="bi bi-hdd-rack"></i></span>
          <p>Não há outra máquina. Adicione uma em <a href="#/machines">Máquinas</a>.</p>
        </div>
      {:else}
        <MachinePicker
          {choices}
          value={chosen?.id ?? ''}
          onchange={(id) => (picked = id)}
          name="{uid}-node"
          legend="Mover para"
          disabled={sending}
        />
        {#if !chosen}
          <p class="note-warn" role="alert">Nenhuma outra máquina online tem RAM livre para este bot.</p>
        {/if}
      {/if}

      <ul class="notes" aria-label="O que vai acontecer">
        {#each notes as n (n.text)}
          <li><i class="bi {n.icon}" aria-hidden="true"></i><span>{n.text}</span></li>
        {/each}
      </ul>

      {#if error}<p class="form-error" role="alert">{error}</p>{/if}

      <div class="buttons">
        <button class="btn btn-ghost" type="button" disabled={sending} onclick={() => (open = false)}>Cancelar</button>
        <button class="btn btn-primary" type="submit" disabled={sending || !chosen}>
          <i class="bi bi-arrow-left-right" aria-hidden="true"></i>{sending ? 'Iniciando…' : chosen ? `Mover para ${chosen.node.name}` : 'Mover'}
        </button>
      </div>
    {/if}
  </form>
</Modal>

<style>
  .move {
    display: grid;
    gap: 18px;
  }
  .lead {
    font-size: 0.9rem;
  }
  .lead strong {
    color: var(--text);
  }
  .loading {
    display: grid;
    grid-template-columns: repeat(auto-fill, minmax(230px, 1fr));
    gap: 8px;
  }
  .empty.slim {
    padding: 28px 20px;
  }
  .notes {
    display: grid;
    gap: 9px;
    margin: 0;
    padding: 14px 16px;
    border: 1px solid var(--border);
    border-radius: var(--r-sm);
    background: var(--bg);
    list-style: none;
    font-size: 0.86rem;
  }
  .notes li {
    display: flex;
    align-items: flex-start;
    gap: 10px;
    color: var(--muted);
  }
  .notes .bi {
    flex: none;
    margin-top: 1px;
    color: var(--text);
  }
  .buttons {
    display: flex;
    justify-content: flex-end;
    flex-wrap: wrap;
    gap: 8px;
  }
</style>
