<script>
  import { api } from '../lib/api.js'

  let { onlogin } = $props()
  let password = $state('')
  let error = $state('')
  let busy = $state(false)

  function focusOnMount(node) {
    node.focus()
  }

  async function submit(e) {
    e.preventDefault()
    if (!password) {
      error = 'Digite a senha.'
      return
    }
    busy = true
    error = ''
    try {
      await api('POST', '/api/login', { password })
      password = ''
      onlogin()
    } catch (err) {
      error = err.message
    } finally {
      busy = false
    }
  }
</script>

<main class="login">
  <form class="card" onsubmit={submit} novalidate>
    <div class="brand" aria-hidden="true">
      <span class="unit"><span class="led ok"></span></span>
      <span class="unit"><span class="led busy"></span></span>
      <span class="unit"><span class="led idle"></span></span>
    </div>
    <div>
      <h1>LiteHost</h1>
      <p class="muted">Entre para gerenciar seus bots e máquinas.</p>
    </div>

    <!-- Lets password managers pair the saved password with this panel. -->
    <input class="sr-only" type="text" name="username" autocomplete="username" value="admin" tabindex="-1" aria-hidden="true" readonly />

    <div class="field">
      <label for="password">Senha</label>
      <input
        id="password"
        class="input"
        type="password"
        name="password"
        autocomplete="current-password"
        bind:value={password}
        aria-invalid={error ? 'true' : undefined}
        aria-describedby={error ? 'login-error' : undefined}
        use:focusOnMount
      />
    </div>

    {#if error}
      <p id="login-error" class="form-error" role="alert">{error}</p>
    {/if}

    <button class="btn btn-primary submit" type="submit" disabled={busy}>
      {busy ? 'Entrando…' : 'Entrar'}
    </button>
  </form>
</main>

<style>
  .login {
    display: grid;
    place-items: center;
    min-height: 100vh;
    padding: 24px 16px;
  }
  .card {
    display: grid;
    gap: 20px;
    width: min(380px, 100%);
    padding: 32px 28px;
    border: 1px solid var(--line);
    border-radius: var(--r-md);
    background: var(--surface);
  }
  h1 {
    font-size: 1.6rem;
  }
  .card p.muted {
    margin-top: 4px;
  }
  .brand {
    display: grid;
    gap: 4px;
    width: 64px;
  }
  .unit {
    display: flex;
    align-items: center;
    height: 14px;
    padding: 0 6px;
    border: 1.5px solid var(--line-strong);
    border-radius: 3px;
    background: var(--ground);
  }
  .unit .led {
    width: 5px;
    height: 5px;
  }
  .submit {
    min-height: 42px;
  }
</style>
