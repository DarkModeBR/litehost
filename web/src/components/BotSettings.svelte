<script>
  // Configurações tab: name / RAM / entry (PATCH), the bot's site (BotSite), restore previous code (R10), typed-name delete
  // (with an offline-only "delete from the panel" when the bot's machine is gone, R28).
  import { untrack } from 'svelte'
  import { api } from '../lib/api.js'
  import { navigate } from '../lib/router.js'
  import { toast } from '../lib/toast.js'
  import BotSite from './BotSite.svelte'

  // busy: offline or installing (no code restore); locked: a restore or move is running (every
  // action here gets a 409 meanwhile).
  let { bot, busy = false, locked = false, offline = false, onchange } = $props()

  const uid = $props.id()
  // The form is seeded once; the parent remounts it ({#key}) when the bot changes elsewhere.
  const initial = untrack(() => ({ name: bot.name, memoryMb: bot.memoryMb, entry: bot.entry }))
  let name = $state(initial.name)
  let memoryMb = $state(initial.memoryMb)
  let entry = $state(initial.entry)
  let saving = $state(false)
  let saveError = $state('')
  let saveOk = $state('')

  let restoreAsk = $state(false)
  let restoring = $state(false)
  let restoreError = $state('')

  let typed = $state('')
  let deleting = $state(false)
  let deleteError = $state('')

  const dirty = $derived(name.trim() !== bot.name || Number(memoryMb) !== bot.memoryMb || entry.trim() !== bot.entry)
  const memOk = $derived(Number.isInteger(Number(memoryMb)) && memoryMb >= 32 && memoryMb <= 900)

  async function save(e) {
    e.preventDefault()
    saveOk = ''
    saveError = ''
    if (!memOk) {
      saveError = 'A memória deve ficar entre 32 e 900 MB.'
      return
    }
    saving = true
    try {
      const b = await api('PATCH', `/api/bots/${bot.id}`, { name: name.trim(), memoryMb: Number(memoryMb), entry: entry.trim() })
      onchange?.(b)
      name = b.name
      memoryMb = b.memoryMb
      entry = b.entry
      saveOk = 'Configurações salvas.'
    } catch (err) {
      if (err.status !== 401) saveError = err.message
    } finally {
      saving = false
    }
  }

  async function restore() {
    restoring = true
    restoreError = ''
    try {
      await api('POST', `/api/bots/${bot.id}/restore`)
      restoreAsk = false
      toast.info('Restauração iniciada. Acompanhe a reinstalação no console.')
      onchange?.()
    } catch (err) {
      if (err.status !== 401) restoreError = err.message
    } finally {
      restoring = false
    }
  }

  async function remove(e) {
    e.preventDefault()
    if (typed !== bot.name) return
    deleting = true
    deleteError = ''
    try {
      await api('DELETE', `/api/bots/${bot.id}${offline ? '?force=1' : ''}`)
      toast.info(offline ? `Bot ${bot.name} removido do painel.` : `Bot ${bot.name} apagado.`)
      navigate('#/bots')
    } catch (err) {
      if (err.status !== 401) deleteError = err.message
      deleting = false
    }
  }
</script>

<div class="settings">
  <form class="panel block" onsubmit={save} novalidate>
    <h2><i class="bi bi-sliders" aria-hidden="true"></i>Configurações</h2>
    <div class="field">
      <label for="{uid}-name">Nome</label>
      <input id="{uid}-name" class="input" maxlength="40" required bind:value={name} disabled={saving} />
    </div>
    <div class="two">
      <div class="field">
        <label for="{uid}-mem">Limite de RAM (MB)</label>
        <input
          id="{uid}-mem"
          class="input num"
          type="number"
          min="32"
          max="900"
          step="16"
          bind:value={memoryMb}
          aria-invalid={!memOk}
          aria-describedby="{uid}-mem-hint"
          disabled={saving}
        />
        <p class="hint" id="{uid}-mem-hint">Entre 32 e 900 MB. Se passar do limite, o sistema encerra o bot.</p>
      </div>
      <div class="field">
        <label for="{uid}-entry">Arquivo de entrada</label>
        <input id="{uid}-entry" class="input mono" spellcheck="false" maxlength="255" bind:value={entry} disabled={saving} />
        <p class="hint">Relativo à pasta do bot, por exemplo index.js ou main.py.</p>
      </div>
    </div>
    <p class="hint">Se o bot estiver ligado, ele reinicia ao salvar.</p>
    {#if locked}<p class="hint">Disponível quando a restauração ou a mudança de máquina terminar.</p>{/if}
    {#if saveError}<p class="form-error" role="alert">{saveError}</p>{/if}
    {#if saveOk && !dirty}<p class="form-ok" role="status">{saveOk}</p>{/if}
    <div>
      <button class="btn btn-primary" type="submit" disabled={saving || !dirty || locked}>
        <i class="bi bi-check2" aria-hidden="true"></i>{saving ? 'Salvando…' : 'Salvar configurações'}
      </button>
    </div>
  </form>

  <BotSite {bot} {offline} {locked} {onchange} />

  <section class="panel block" aria-labelledby="{uid}-restore">
    <h2 id="{uid}-restore"><i class="bi bi-arrow-counterclockwise" aria-hidden="true"></i>Restaurar versão anterior</h2>
    <p class="muted">
      Volta o código para o que estava antes da última atualização e reinstala as dependências.
      Os dados atuais do bot são mantidos.
    </p>
    {#if restoreAsk}
      <div class="confirm">
        <p>
          O código volta para a versão anterior; os dados atuais do bot (arquivos .json, .db etc.) são mantidos.
          O bot fica parado durante a reinstalação.
        </p>
        {#if restoreError}<p class="form-error" role="alert">{restoreError}</p>{/if}
        <div class="row">
          <button class="btn" type="button" disabled={restoring} onclick={() => { restoreAsk = false; restoreError = '' }}>Cancelar</button>
          <button class="btn" type="button" disabled={restoring || busy || locked} onclick={restore}>
            <i class="bi bi-arrow-counterclockwise" aria-hidden="true"></i>{restoring ? 'Restaurando…' : 'Restaurar código anterior'}
          </button>
        </div>
      </div>
    {:else}
      <div>
        <button class="btn" type="button" disabled={busy || locked} onclick={() => (restoreAsk = true)}>Restaurar versão anterior</button>
      </div>
    {/if}
  </section>

  <form class="panel block danger" aria-labelledby="{uid}-del" onsubmit={remove}>
    <h2 id="{uid}-del"><i class="bi bi-trash3" aria-hidden="true"></i>Apagar bot</h2>
    {#if offline}
      <p class="muted">
        A máquina deste bot está offline, então ele só pode ser apagado do painel: somem daqui o registro, as
        variáveis, o zip e todos os backups (os guardados em máquinas offline são apagados quando elas voltarem).
        Os arquivos do bot na VPS são apagados quando ela voltar a se conectar ao painel. Não dá para desfazer.
      </p>
    {:else}
      <p class="muted">
        Para o bot e apaga da máquina o código, os dados, as variáveis e o usuário do sistema, e apaga também todos
        os backups dele guardados nas outras máquinas. Não dá para desfazer.
      </p>
    {/if}
    <div class="field">
      <label for="{uid}-typed">Digite <strong class="exact">{bot.name}</strong> para confirmar</label>
      <input id="{uid}-typed" class="input" autocomplete="off" spellcheck="false" bind:value={typed} disabled={deleting} />
    </div>
    {#if deleteError}<p class="form-error" role="alert">{deleteError}</p>{/if}
    <div>
      <button class="btn btn-danger" type="submit" disabled={typed !== bot.name || deleting || locked}>
        <i class="bi bi-trash3" aria-hidden="true"></i>{deleting ? 'Apagando…' : offline ? 'Apagar mesmo assim (máquina offline)' : 'Apagar bot'}
      </button>
    </div>
  </form>
</div>

<style>
  .settings {
    display: grid;
    gap: 16px;
  }
  .block {
    display: grid;
    gap: 14px;
    padding: 22px;
  }
  .block h2 {
    display: flex;
    align-items: center;
    gap: 10px;
    font-size: 1.02rem;
  }
  .block h2 .bi {
    color: var(--muted);
  }
  .two {
    display: grid;
    grid-template-columns: minmax(0, 1fr) minmax(0, 1fr);
    gap: 14px;
  }
  .mono {
    font-size: 0.84rem;
  }
  .confirm {
    display: grid;
    gap: 10px;
    padding: 14px;
    border: 1px solid var(--border-strong);
    border-radius: var(--r-sm);
    background: var(--bg);
    animation: rise var(--t) var(--ease);
  }
  .row {
    display: flex;
    flex-wrap: wrap;
    gap: 8px;
  }
  .danger {
    border-color: rgb(239 68 68 / 0.28);
  }
  .danger h2 .bi {
    color: var(--bad-ink);
  }
  .exact {
    font-family: var(--mono);
    font-weight: 600;
    user-select: all;
  }
  @media (max-width: 640px) {
    .two {
      grid-template-columns: minmax(0, 1fr);
    }
  }
</style>
