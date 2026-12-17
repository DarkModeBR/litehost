<script>
  // Variáveis tab: GET env → EnvEditor → PUT env (the agent rewrites the env file and
  // restarts the bot if it is running).
  import { onMount } from 'svelte'
  import { api } from '../lib/api.js'
  import { envToRows, rowsToEnv } from '../lib/checks.js'
  import EnvEditor from './EnvEditor.svelte'

  let { botId } = $props()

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
    <h2>Variáveis de ambiente</h2>
    <p class="muted">O bot reinicia ao salvar (se estiver ligado). Os valores ficam ocultos por padrão.</p>
  </div>
  {#if loadError}
    <p class="form-error" role="alert">{loadError}</p>
    <div><button class="btn" type="button" onclick={load}>Tentar de novo</button></div>
  {:else if rows === null}
    <p class="loading" role="status">Carregando variáveis…</p>
  {:else}
    <EnvEditor bind:rows disabled={saving} />
    {#if error}<p class="form-error" role="alert">{error}</p>{/if}
    {#if ok && !dirty}<p class="form-ok" role="status">{ok}</p>{/if}
    <div>
      <button class="btn btn-primary" type="submit" disabled={saving || !dirty}>
        {saving ? 'Salvando…' : 'Salvar variáveis'}
      </button>
    </div>
  {/if}
</form>

<style>
  .block {
    display: grid;
    gap: 16px;
    padding: 20px;
  }
  .head {
    display: grid;
    gap: 4px;
  }
  .head h2 {
    font-size: 1.02rem;
  }
  .head p {
    font-size: 0.88rem;
  }
</style>
