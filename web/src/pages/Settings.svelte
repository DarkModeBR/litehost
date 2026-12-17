<script>
  import { onMount } from 'svelte'
  import { api } from '../lib/api.js'

  const MIN = 12

  let current = $state('')
  let next = $state('')
  let confirm = $state('')
  let error = $state('')
  let done = $state(false)
  let busy = $state(false)
  let version = $state('')

  onMount(async () => {
    try {
      version = (await api('GET', '/api/me')).version ?? ''
    } catch {
      // Version is informative only.
    }
  })

  const runes = (s) => [...s].length

  async function submit(e) {
    e.preventDefault()
    done = false
    if (!current) error = 'Digite a senha atual.'
    else if (runes(next) < MIN) error = `A nova senha precisa ter pelo menos ${MIN} caracteres.`
    else if (next !== confirm) error = 'A confirmação não é igual à nova senha.'
    else error = ''
    if (error) return

    busy = true
    try {
      await api('POST', '/api/password', { current, new: next })
      current = ''
      next = ''
      confirm = ''
      done = true
    } catch (err) {
      error = err.message
    } finally {
      busy = false
    }
  }
</script>

<section class="page">
  <div class="page-head">
    <div>
      <h1>Configurações</h1>
    </div>
  </div>

  <form class="panel card" onsubmit={submit} novalidate>
    <div>
      <h2>Trocar senha</h2>
      <p class="muted">Ao trocar, as sessões abertas em outros aparelhos são encerradas.</p>
    </div>

    <input class="sr-only" type="text" name="username" autocomplete="username" value="admin" tabindex="-1" aria-hidden="true" readonly />

    <div class="field">
      <label for="pw-current">Senha atual</label>
      <input id="pw-current" class="input" type="password" autocomplete="current-password" bind:value={current} />
    </div>
    <div class="field">
      <label for="pw-new">Nova senha</label>
      <input id="pw-new" class="input" type="password" autocomplete="new-password" bind:value={next} aria-describedby="pw-hint" />
      <span id="pw-hint" class="hint num">Pelo menos {MIN} caracteres.</span>
    </div>
    <div class="field">
      <label for="pw-confirm">Confirmar nova senha</label>
      <input id="pw-confirm" class="input" type="password" autocomplete="new-password" bind:value={confirm} />
    </div>

    {#if error}
      <p class="form-error" role="alert">{error}</p>
    {:else if done}
      <p class="form-ok" role="status">Senha alterada. As outras sessões foram encerradas.</p>
    {/if}

    <div>
      <button class="btn btn-primary" type="submit" disabled={busy}>{busy ? 'Salvando…' : 'Trocar senha'}</button>
    </div>
  </form>

  {#if version}
    <p class="muted version">LiteHost {version}</p>
  {/if}
</section>

<style>
  .card {
    display: grid;
    gap: 18px;
    max-width: 460px;
    padding: 24px;
  }
  .card p.muted {
    margin-top: 4px;
    font-size: 0.9rem;
  }
  .version {
    margin-top: 24px;
    font-size: 0.82rem;
  }
</style>
