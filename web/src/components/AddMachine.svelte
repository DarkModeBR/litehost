<script>
  import { api } from '../lib/api.js'
  import Modal from './Modal.svelte'
  import CopyField from './CopyField.svelte'

  // Two steps: name the machine, then show its one-time install command.
  let { open = $bindable(false), oncreated } = $props()

  let name = $state('')
  let error = $state('')
  let busy = $state(false)
  let result = $state(null) // {node, installCommand}

  $effect(() => {
    if (open) {
      name = ''
      error = ''
      result = null
    }
  })

  async function create(e) {
    e.preventDefault()
    if (!name.trim()) {
      error = 'Informe um nome.'
      return
    }
    busy = true
    error = ''
    try {
      result = await api('POST', '/api/nodes', { name: name.trim() })
      oncreated?.()
    } catch (err) {
      error = err.message
    } finally {
      busy = false
    }
  }
</script>

<Modal bind:open title="Adicionar máquina" locked={!!result}>
  {#if !result}
    <form class="form" onsubmit={create} novalidate>
      <p class="muted">Dê um nome para reconhecer esta VPS no painel.</p>
      <div class="field">
        <label for="machine-name">Nome da máquina</label>
        <input
          id="machine-name"
          class="input"
          maxlength="40"
          placeholder="vps-sp-1"
          autocomplete="off"
          bind:value={name}
          aria-invalid={error ? 'true' : undefined}
        />
      </div>
      {#if error}
        <p class="form-error" role="alert">{error}</p>
      {/if}
      <div class="buttons">
        <button class="btn btn-ghost" type="button" onclick={() => (open = false)}>Cancelar</button>
        <button class="btn btn-primary" type="submit" disabled={busy}>
          {busy ? 'Gerando…' : 'Gerar comando de instalação'}
        </button>
      </div>
    </form>
  {:else}
    <div class="form">
      <p>
        Rode este comando como root na VPS <strong>{result.node.name}</strong> (Ubuntu 22.04). Ele instala o
        agente e conecta a máquina ao painel.
      </p>
      <CopyField text={result.installCommand} />
      <div class="warning" role="note">
        <strong>Este comando só aparece uma vez</strong>
        <p>Ele contém a chave da máquina. Se perder, remova a máquina e adicione de novo.</p>
      </div>
      <div class="buttons">
        <button class="btn btn-primary" type="button" onclick={() => (open = false)}>Concluir</button>
      </div>
    </div>
  {/if}
</Modal>

<style>
  .form {
    display: grid;
    gap: 16px;
  }
  .buttons {
    display: flex;
    justify-content: flex-end;
    gap: 8px;
    flex-wrap: wrap;
  }
  .warning {
    display: grid;
    gap: 2px;
    padding: 12px 14px;
    border: 1px solid #6b5420;
    border-left: 3px solid var(--accent);
    border-radius: var(--r-sm);
    background: #2a2414;
    color: #fbe7b5;
    font-size: 0.9rem;
  }
</style>
