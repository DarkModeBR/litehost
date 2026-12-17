<script>
  // The "what happens to the bot's data" part shared by the update dialog and the version
  // rollback. stage 'preview' = pick data files to overwrite (or replace everything);
  // stage 'confirm' = what will happen, with the extra confirmation for wiping the data.
  import { pluralize as n, summarize } from '../lib/conflicts.js'

  let {
    stage,
    preview, // normalised preview: {conflicts, conflictCount, dataFileCount}
    botName,
    overwrite = $bindable({}),
    replaceAll = $bindable(false),
    wipeOk = $bindable(false),
    busy = false,
    verb = 'atualizado', // "O bot será parado, o código trocado…"
  } = $props()

  const sum = $derived(summarize(preview, overwrite, replaceAll))

  function toggleAll() {
    const v = !sum.allChecked
    overwrite = Object.fromEntries(preview.conflicts.map((p) => [p, v]))
  }
</script>

{#if stage === 'preview'}
  {#if !replaceAll}
    {#if preview.conflicts.length}
      <fieldset class="conflicts">
        <legend>
          O zip traz {n(preview.conflictCount, 'arquivo', 'arquivos')} com o mesmo nome de dados do bot.
          Por padrão os dados atuais ficam. Marque o que deve ser sobrescrito.
        </legend>
        <button class="btn btn-sm btn-ghost" type="button" onclick={toggleAll}>
          <i class="bi {sum.allChecked ? 'bi-square' : 'bi-check2-square'}" aria-hidden="true"></i>{sum.allChecked ? 'Desmarcar todos' : 'Marcar todos'}
        </button>
        <ul>
          {#each preview.conflicts as path (path)}
            <li>
              <label>
                <input type="checkbox" bind:checked={overwrite[path]} />
                <code>{path}</code>
                <span class="muted">sobrescrever</span>
              </label>
            </li>
          {/each}
        </ul>
        {#if preview.conflictCount > preview.conflicts.length}
          <p class="muted more">
            e mais {preview.conflictCount - preview.conflicts.length} que não cabem na lista: esses mantêm os dados
            atuais. Para trocar todos, use "Substituir tudo".
          </p>
        {/if}
      </fieldset>
    {/if}
    <p class="kept num">
      {sum.kept === 1 ? '1 arquivo de dados será mantido.' : `${sum.kept} arquivos de dados serão mantidos.`}
    </p>
  {/if}

  <label class="wipe">
    <input type="checkbox" bind:checked={replaceAll} onchange={() => (wipeOk = false)} />
    <span>
      <strong>Substituir tudo (apaga os dados do bot)</strong>
      <span class="muted">Apaga a pasta do bot inteira e deixa só o conteúdo do novo zip.</span>
    </span>
  </label>
{:else if replaceAll}
  <div class="danger">
    <p><strong>Os dados do bot serão apagados.</strong></p>
    <p>
      {n(preview.dataFileCount, 'arquivo de dados', 'arquivos de dados')} (bancos .db, .json e outros que o bot
      gravou) {preview.dataFileCount === 1 ? 'será apagado' : 'serão apagados'}. "Restaurar versão anterior"
      volta só o código; não traz esses dados de volta.
    </p>
    <label class="wipe-ok">
      <input type="checkbox" bind:checked={wipeOk} disabled={busy} />
      Sim, apagar os dados de {botName}
    </label>
  </div>
{:else}
  <p>
    O bot será parado, o código trocado e as dependências reinstaladas. {sum.kept === 1
      ? '1 arquivo de dados será mantido'
      : `${sum.kept} arquivos de dados serão mantidos`}{sum.chosen.length
      ? ` e ${n(sum.chosen.length, 'será sobrescrito', 'serão sobrescritos')}`
      : ''}.
  </p>
  {#if sum.chosen.length}
    <p class="warn">
      "Restaurar versão anterior" volta só o código: {sum.chosen.length === 1
        ? 'o arquivo sobrescrito não volta ao que era e é apagado'
        : 'os arquivos sobrescritos não voltam ao que eram e são apagados'} se você restaurar depois.
    </p>
  {/if}
{/if}

<style>
  code {
    font-size: 0.85em;
    overflow-wrap: anywhere;
  }
  .warn {
    margin-top: 6px;
    font-size: 0.875rem;
    color: var(--warn-ink);
  }
  .conflicts {
    display: grid;
    gap: 8px;
    margin: 0;
    padding: 12px;
    border: 1px solid var(--border);
    border-radius: var(--r-sm);
    background: var(--bg);
  }
  .conflicts legend {
    float: left;
    font-size: 0.875rem;
  }
  .conflicts .btn {
    justify-self: start;
  }
  .conflicts ul {
    max-height: 220px;
    overflow: auto;
    margin: 0;
    padding: 0;
    list-style: none;
  }
  .conflicts li label {
    display: flex;
    align-items: center;
    gap: 8px;
    padding: 4px 0;
    cursor: pointer;
  }
  .conflicts li .muted {
    margin-left: auto;
    font-size: 0.8rem;
  }
  .kept {
    font-weight: 550;
  }
  .wipe {
    display: flex;
    align-items: flex-start;
    gap: 10px;
    padding: 12px;
    border: 1px solid rgb(239 68 68 / 0.35);
    border-radius: var(--r-sm);
    cursor: pointer;
    transition: background var(--t-fast);
  }
  .wipe:hover {
    background: rgb(239 68 68 / 0.05);
  }
  .wipe input {
    margin-top: 4px;
  }
  .wipe > span {
    display: grid;
    gap: 2px;
    font-size: 0.875rem;
  }
  .danger {
    display: grid;
    gap: 8px;
    padding: 14px;
    border: 1px solid rgb(239 68 68 / 0.35);
    border-radius: var(--r-sm);
    background: var(--bad-bg);
    color: var(--bad-text);
  }
  .wipe-ok {
    display: flex;
    align-items: center;
    gap: 8px;
    font-weight: 550;
    cursor: pointer;
  }
</style>
