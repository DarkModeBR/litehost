<script>
  // Variáveis tab: GET env → EnvEditor → PUT env (the agent rewrites the env file and
  // restarts the bot if it is running).
  import { onMount } from 'svelte'
  import { api } from '../lib/api.js'
  import { envToRows, rowsToEnv } from '../lib/checks.js'
  import EnvEditor from './EnvEditor.svelte'

  // locked: a restore or move is running (the panel answers 409 to a save meanwhile).
  // sitePort: the bot's site is on and gives it PORT=<sitePort> (0 = off).
  let { botId, locked = false, sitePort = 0 } = $props()

  let rows = $state(null)
  let saved = $state('') // JSON of the last saved env, to know when there are changes
  let loadError = $state('')
  let saving = $state(false)
  let error = $state('')
  let ok = $state('')

  const current = $derived(rows ? rowsToEnv(rows) : null)
  const dirty = $derived(!!current && (current.errors.length > 0 || JSON.stringify(sorted(current.env)) !== saved))

  function sorted(env) {
    return Object.fromEntries(Object.keys(env).sort().map((k) => [k, env[k]]))
  }

  async function load() {
    loadError = ''
    try {
      const env = await api('GET', `/api/bots/${botId}/env`)
      rows = envToRows(env)
      saved = JSON.stringify(sorted(env ?? {}))
    } catch (e) {
      if (e.status !== 401) loadError = e.message
    }
  }

  onMount(load)

  async function save(e) {
    e.preventDefault()
    ok = ''
    error = ''
    if (current.errors.length) {
      error = 'Corrija as variáveis marcadas antes de salvar.'
      return
    }
    saving = true
    try {
      await api('PUT', `/api/bots/${botId}/env`, current.env)
      saved = JSON.stringify(sorted(current.env))
      rows = envToRows(current.env)
      ok = 'Variáveis salvas.'
    } catch (err) {
      if (err.status !== 401) error = err.message
    } finally {
      saving = false
    }
  }
</script>

<form class="panel block" onsubmit={save} novalidate>
  <div class="head">
    <h2><i class="bi bi-key" aria-hidden="true"></i>Variáveis de ambiente</h2>
    <p class="muted">O bot reinicia ao salvar (se estiver ligado). Os valores ficam ocultos por padrão.</p>
  </div>
  {#if loadError}
    <p class="form-error" role="alert">{loadError}</p>
    <div><button class="btn" type="button" onclick={load}><i class="bi bi-arrow-clockwise" aria-hidden="true"></i>Tentar de novo</button></div>
  {:else if rows === null}
    <div class="loading" role="status">
      <span class="sr-only">Carregando variáveis…</span>
      {#each { length: 3 } as _, i (i)}<span class="skeleton" style="height: 40px" aria-hidden="true"></span>{/each}
    </div>
  {:else}
    <EnvEditor bind:rows disabled={saving || locked} />
    {#if sitePort}
      <p class="note-site">
        <i class="bi bi-globe2" aria-hidden="true"></i>
        <span>
          O Site do bot está ligado: o bot recebe <code>PORT={sitePort}</code>{current?.env?.PORT !== undefined
            ? ', no lugar do PORT definido aqui'
            : ''}. Para mudar a porta, use Configurações → Site do bot.
        </span>
      </p>
    {/if}
    {#if locked}<p class="hint">Disponível quando a restauração ou a mudança de máquina terminar.</p>{/if}
    {#if error}<p class="form-error" role="alert">{error}</p>{/if}
    {#if ok && !dirty}<p class="form-ok" role="status">{ok}</p>{/if}
    <div>
      <button class="btn btn-primary" type="submit" disabled={saving || !dirty || locked}>
        <i class="bi bi-check2" aria-hidden="true"></i>{saving ? 'Salvando…' : 'Salvar variáveis'}
      </button>
    </div>
  {/if}
</form>

<style>
  .note-site {
    display: flex;
    align-items: baseline;
    gap: 10px;
    padding: 10px 12px;
    border: 1px solid var(--border-strong);
    border-radius: var(--r-sm);
    background: var(--bg);
    color: var(--muted);
    font-size: 0.875rem;
  }
  .note-site .bi {
    flex: none;
  }
  .note-site code {
    color: var(--text);
    font-family: var(--mono);
    font-size: 0.8rem;
  }
  .block {
    display: grid;
    gap: 16px;
    padding: 22px;
  }
  .head {
    display: grid;
    gap: 4px;
  }
  .head h2 {
    display: flex;
    align-items: center;
    gap: 10px;
    font-size: 1.02rem;
  }
  .head h2 .bi {
    color: var(--muted);
  }
  .head p {
    font-size: 0.875rem;
  }
  .loading {
    display: grid;
    gap: 8px;
  }
</style>
