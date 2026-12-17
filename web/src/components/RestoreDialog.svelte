<script>
  // Restore a backup: on the bot's machine (default when online; a safety backup is taken
  // first) or on another one — the way to bring a bot back when its machine is gone. The job
  // runs in the background (POST /api/bots/{id}/restore → 202); progress arrives as bot.job.
  import { untrack } from 'svelte'
  import { api } from '../lib/api.js'
  import { formatBytes, formatDate } from '../lib/format.js'
  import { kindIcon, kindLabel } from '../lib/backups.js'
  import { defaultChoice, machineChoices, restoreNotes } from '../lib/relocate.js'
  import { toast } from '../lib/toast.js'
  import Modal from './Modal.svelte'
  import MachinePicker from './MachinePicker.svelte'

  let { open = $bindable(false), bot, backup = null, onstarted } = $props()
  const uid = $props.id()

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

  const choices = $derived(machineChoices(nodes, bot, { includeCurrent: true }))
  const chosen = $derived(choices.find((c) => c.id === picked && c.usable) ?? choices.find((c) => c.id === defaultChoice(choices)) ?? null)
  const currentOnline = $derived(!!choices.find((c) => c.current)?.online)
  const when = $derived(backup ? formatDate(backup.createdAt * 1000) : '')
  const notes = $derived(
    chosen ? restoreNotes({ same: chosen.current, currentOnline, targetName: chosen.node.name, when, removed: !!bot?.nodeRemoved }) : [],
  )

  async function submit(e) {
    e.preventDefault()
    if (!chosen || !backup) return
    sending = true
    error = ''
    try {
      await api('POST', `/api/bots/${bot.id}/restore`, { backupId: backup.id, nodeId: chosen.id })
      open = false
      toast.info(
        chosen.current
          ? 'Restauração iniciada. Acompanhe o andamento no topo da página.'
          : `Restauração em ${chosen.node.name} iniciada. Acompanhe o andamento no topo da página.`,
      )
      onstarted?.()
    } catch (err) {
      if (err.status !== 401) error = err.message
    } finally {
      sending = false
    }
  }
</script>

<Modal bind:open title="Restaurar backup" icon="bi-arrow-counterclockwise" locked={sending} wide>
  {#if backup}
    <form class="restore" onsubmit={submit}>
      <div class="source">
        <span class="kind" aria-hidden="true"><i class="bi {kindIcon(backup.kind)}"></i></span>
        <div class="src-text">
          <strong>Backup {kindLabel(backup.kind).toLowerCase()} de {when}</strong>
          <span class="muted num">{formatBytes(backup.size)}{#if backup.nodeName} · guardado em {backup.nodeName}{/if}</span>
        </div>
      </div>

      {#if nodes === null && !nodesError}
        <div class="loading" role="status">
          <span class="sr-only">Carregando máquinas…</span>
          {#each { length: 2 } as _, i (i)}<span class="skeleton" style="height: 58px" aria-hidden="true"></span>{/each}
        </div>
      {:else if nodesError}
        <p class="form-error" role="alert">{nodesError}</p>
        <div><button class="btn btn-sm" type="button" onclick={loadNodes}><i class="bi bi-arrow-clockwise" aria-hidden="true"></i>Tentar de novo</button></div>
      {:else}
        <MachinePicker
          {choices}
          value={chosen?.id ?? ''}
          onchange={(id) => (picked = id)}
          name="{uid}-node"
          legend="Restaurar em"
          disabled={sending}
        />
        {#if !chosen}
          <p class="note-warn" role="alert">Nenhuma máquina online com RAM livre para este bot. Ligue uma máquina ou libere memória e tente de novo.</p>
        {:else}
          <ul class="notes" aria-label="O que vai acontecer">
            {#each notes as n (n.text)}
              <li><i class="bi {n.icon}" aria-hidden="true"></i><span>{n.text}</span></li>
            {/each}
          </ul>
        {/if}
      {/if}

      {#if error}<p class="form-error" role="alert">{error}</p>{/if}

      <div class="buttons">
        <button class="btn btn-ghost" type="button" disabled={sending} onclick={() => (open = false)}>Cancelar</button>
        <button class="btn btn-primary" type="submit" disabled={sending || !chosen}>
          <i class="bi bi-arrow-counterclockwise" class:spin={sending} aria-hidden="true"></i>{sending
            ? 'Iniciando…'
            : chosen && !chosen.current
              ? `Restaurar em ${chosen.node.name}`
              : 'Restaurar'}
        </button>
      </div>
    </form>
  {/if}
</Modal>

<style>
  .restore {
    display: grid;
    gap: 18px;
  }
  .source {
    display: flex;
    align-items: center;
    gap: 12px;
    padding: 12px 14px;
    border: 1px solid var(--border);
    border-radius: var(--r-sm);
    background:
      radial-gradient(120% 140% at 100% 0%, rgb(255 255 255 / 0.035), transparent 55%),
      var(--bg);
  }
  .kind {
    display: grid;
    place-items: center;
    flex: none;
    width: 36px;
    height: 36px;
    border: 1px solid var(--border-strong);
    border-radius: var(--r-sm);
    background: var(--raised);
    color: var(--ok);
    font-size: 1.05rem;
  }
  .src-text {
    display: grid;
    gap: 2px;
    min-width: 0;
  }
  .src-text strong {
    font-size: 0.92rem;
  }
  .src-text .muted {
    font-size: 0.82rem;
  }
  .loading {
    display: grid;
    grid-template-columns: repeat(auto-fill, minmax(230px, 1fr));
    gap: 8px;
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
    animation: rise var(--t) var(--ease);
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
  .spin {
    display: inline-block;
    animation: spin 0.9s linear infinite;
  }
  @keyframes spin {
    to {
      transform: rotate(-360deg);
    }
  }
</style>
