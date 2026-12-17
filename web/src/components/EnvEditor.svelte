<script>
  // Key/value editor for a bot's environment. Values are secrets (Discord tokens): masked
  // by default, never logged, never put in a URL. "Colar .env" imports with parseDotEnv.
  import { parseDotEnv } from '../lib/format.js'
  import { rowsToEnv } from '../lib/checks.js'

  let { rows = $bindable([]), disabled = false } = $props()

  const uid = $props.id()
  let reveal = $state(false)
  let pasteOpen = $state(false)
  let pasteText = $state('')
  let pasteErrors = $state([])
  let pasteNote = $state('')

  const check = $derived(rowsToEnv(rows))
  const errorByRow = $derived(Object.fromEntries(check.errors.map((e) => [e.row, e.message])))

  function addRow() {
    rows = [...rows, { key: '', value: '' }]
    queueMicrotask(() => document.getElementById(`${uid}-k-${rows.length - 1}`)?.focus())
  }

  function removeRow(i) {
    rows = rows.filter((_, j) => j !== i)
  }

  function importEnv() {
    const { env, errors } = parseDotEnv(pasteText)
    pasteErrors = errors
    pasteNote = ''
    if (errors.length) return
    const keys = Object.keys(env)
    if (!keys.length) {
      pasteNote = 'Nenhuma variável encontrada no texto.'
      return
    }
    const next = rows.filter((r) => r.key.trim() !== '' || r.value !== '')
    for (const key of keys) {
      const at = next.findIndex((r) => r.key.trim() === key)
      if (at >= 0) next[at] = { key, value: env[key] }
      else next.push({ key, value: env[key] })
    }
    rows = next
    pasteText = '' // don't leave secrets sitting in the textarea
    pasteOpen = false
    pasteNote = keys.length === 1 ? '1 variável adicionada.' : `${keys.length} variáveis adicionadas.`
  }
</script>

<div class="env">
  <div class="bar">
    <label class="toggle">
      <input type="checkbox" bind:checked={reveal} />
      Mostrar valores
    </label>
    <button class="btn btn-sm btn-ghost" type="button" {disabled} aria-expanded={pasteOpen} onclick={() => (pasteOpen = !pasteOpen)}>
      Colar .env
    </button>
  </div>

  {#if pasteOpen}
    <div class="paste">
      <label for="{uid}-paste">Cole o conteúdo do arquivo .env</label>
      <textarea
        id="{uid}-paste"
        class="input mono"
        rows="6"
        spellcheck="false"
        autocomplete="off"
        autocapitalize="off"
        placeholder={'DISCORD_TOKEN=seu-token\nPREFIX=!'}
        aria-invalid={pasteErrors.length > 0}
        aria-describedby="{uid}-paste-err"
        bind:value={pasteText}
        {disabled}
      ></textarea>
      <div id="{uid}-paste-err">
        {#if pasteErrors.length}
          <div class="form-error" role="alert">
            <p>Corrija estas linhas; nada foi adicionado.</p>
            <ul>
              {#each pasteErrors.slice(0, 8) as e (e.line)}<li>{e.message}</li>{/each}
              {#if pasteErrors.length > 8}<li>e mais {pasteErrors.length - 8}.</li>{/if}
            </ul>
          </div>
        {/if}
      </div>
      <div class="paste-actions">
        <button class="btn btn-sm" type="button" disabled={disabled || !pasteText.trim()} onclick={importEnv}>Adicionar variáveis</button>
        <button class="btn btn-sm btn-ghost" type="button" onclick={() => { pasteOpen = false; pasteText = ''; pasteErrors = [] }}>Cancelar</button>
      </div>
    </div>
  {/if}
  {#if pasteNote}
    <p class="note" role="status">{pasteNote}</p>
  {/if}

  {#if rows.length}
    <div class="list" role="group" aria-label="Variáveis de ambiente">
      <div class="row head" aria-hidden="true"><span>Nome</span><span>Valor</span></div>
      {#each rows as row, i (i)}
        <div class="row">
          <input
            id="{uid}-k-{i}"
            class="input mono"
            aria-label="Nome da variável {i + 1}"
            placeholder="NOME"
            spellcheck="false"
            autocomplete="off"
            autocapitalize="characters"
            aria-invalid={!!errorByRow[i]}
            aria-describedby={errorByRow[i] ? `${uid}-e-${i}` : undefined}
            bind:value={row.key}
            {disabled}
          />
          <input
            class="input mono"
            type={reveal ? 'text' : 'password'}
            aria-label="Valor de {row.key.trim() || `variável ${i + 1}`}"
            placeholder="valor"
            spellcheck="false"
            autocomplete="off"
            data-1p-ignore
            data-lpignore="true"
            bind:value={row.value}
            {disabled}
          />
          <button class="btn btn-sm btn-ghost" type="button" {disabled} onclick={() => removeRow(i)} aria-label="Remover {row.key.trim() || `variável ${i + 1}`}">
            Remover
          </button>
          {#if errorByRow[i]}
            <p class="row-error" id="{uid}-e-{i}">{errorByRow[i]}</p>
          {/if}
        </div>
      {/each}
    </div>
  {:else}
    <p class="muted none">Nenhuma variável. Bots do Discord costumam precisar do token, por exemplo DISCORD_TOKEN.</p>
  {/if}

  <div>
    <button class="btn btn-sm" type="button" {disabled} onclick={addRow}>Adicionar variável</button>
  </div>
</div>

<style>
  .env {
    display: grid;
    gap: 12px;
  }
  .bar {
    display: flex;
    justify-content: space-between;
    align-items: center;
    gap: 12px;
  }
  .toggle {
    display: inline-flex;
    align-items: center;
    gap: 8px;
    font-size: 0.88rem;
    color: var(--muted);
    cursor: pointer;
  }
  .paste {
    display: grid;
    gap: 8px;
    padding: 14px;
    border: 1px solid var(--line);
    border-radius: var(--r-sm);
    background: var(--ground);
  }
  .paste label {
    font-size: 0.88rem;
    font-weight: 550;
  }
  .paste ul {
    margin: 6px 0 0;
    padding-left: 18px;
  }
  .paste-actions {
    display: flex;
    gap: 8px;
  }
  .note {
    font-size: 0.86rem;
    color: #b9f2d8;
  }
  .mono {
    font-family: var(--mono);
    font-size: 0.86rem;
  }
  textarea.input {
    resize: vertical;
    min-height: 120px;
  }
  .list {
    display: grid;
    gap: 6px;
  }
  .row {
    display: grid;
    grid-template-columns: minmax(0, 2fr) minmax(0, 3fr) 84px;
    gap: 6px 8px;
    align-items: center;
  }
  .head {
    font-size: 0.8rem;
    color: var(--muted);
  }
  .row-error {
    grid-column: 1 / -1;
    margin: 0 0 4px;
    font-size: 0.82rem;
    color: #ffc9c9;
  }
  .none {
    font-size: 0.9rem;
  }
  @media (max-width: 560px) {
    .row {
      grid-template-columns: minmax(0, 1fr) 84px;
      padding-bottom: 8px;
      border-bottom: 1px solid var(--line);
    }
    .row > :nth-child(2) {
      grid-row: 2;
      grid-column: 1 / -1;
    }
    .head {
      display: none;
    }
  }
</style>
