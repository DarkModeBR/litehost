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
  <div class="backdrop" aria-hidden="true"></div>
  <form class="login-card" onsubmit={submit} novalidate>
    <div class="head">
      <span class="mark" aria-hidden="true"><i class="bi bi-hdd-stack-fill"></i></span>
      <h1>LiteHost</h1>
      <p class="muted">Entre para gerenciar seus bots e máquinas.</p>
    </div>

    <!-- Lets password managers pair the saved password with this panel. -->
    <input class="sr-only" type="text" name="username" autocomplete="username" value="admin" tabindex="-1" aria-hidden="true" readonly />

    <div class="field">
      <label for="password">Senha</label>
      <div class="pw">
        <i class="bi bi-lock" aria-hidden="true"></i>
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
    </div>

    {#if error}
      <p id="login-error" class="form-error" role="alert">{error}</p>
    {/if}

    <button class="btn btn-primary submit" type="submit" disabled={busy}>
      {#if busy}
        <span class="spinner" aria-hidden="true"></span>Entrando…
      {:else}
        <i class="bi bi-box-arrow-in-right" aria-hidden="true"></i>Entrar
      {/if}
    </button>
  </form>
</main>

<style>
  .login {
    position: relative;
    display: grid;
    place-items: center;
    min-height: 100vh;
    padding: 24px 16px;
    overflow: hidden;
  }
  /* A faint grid that fades out from a soft white glow behind the card. */
  .backdrop {
    position: absolute;
    inset: 0;
    background:
      radial-gradient(600px 380px at 50% 42%, rgb(255 255 255 / 0.07), transparent 70%),
      linear-gradient(to right, rgb(255 255 255 / 0.045) 1px, transparent 1px) 0 0 / 44px 44px,
      linear-gradient(to bottom, rgb(255 255 255 / 0.045) 1px, transparent 1px) 0 0 / 44px 44px;
    mask-image: radial-gradient(ellipse 60% 55% at 50% 45%, #000 30%, transparent 100%);
    pointer-events: none;
  }
  .login-card {
    position: relative;
    display: grid;
    gap: 20px;
    width: min(380px, 100%);
    padding: 32px 28px 28px;
    border: 1px solid var(--border);
    border-radius: var(--r-lg);
    background: rgb(20 20 20 / 0.85);
    backdrop-filter: blur(8px);
    box-shadow: var(--shadow-pop);
    animation: enter 420ms var(--ease);
  }
  @keyframes enter {
    from {
      opacity: 0;
      transform: translateY(10px) scale(0.985);
    }
  }
  .head {
    display: grid;
    justify-items: center;
    gap: 6px;
    text-align: center;
  }
  .mark {
    display: grid;
    place-items: center;
    width: 48px;
    height: 48px;
    margin-bottom: 10px;
    border-radius: 14px;
    background: var(--primary);
    color: var(--primary-ink);
    font-size: 1.4rem;
    box-shadow: 0 0 0 1px rgb(255 255 255 / 0.1), 0 10px 40px rgb(255 255 255 / 0.12);
  }
  h1 {
    font-size: 1.5rem;
  }
  .head p {
    font-size: 0.9rem;
  }
  .pw {
    position: relative;
  }
  .pw .bi {
    position: absolute;
    top: 50%;
    left: 13px;
    color: var(--muted);
    transform: translateY(-50%);
    pointer-events: none;
  }
  .pw .input {
    padding-left: 38px;
  }
  .submit {
    min-height: 42px;
  }
  .spinner {
    width: 14px;
    height: 14px;
    border: 2px solid rgb(10 10 10 / 0.25);
    border-top-color: var(--primary-ink);
    border-radius: 50%;
    animation: spin 0.8s linear infinite;
  }
  @keyframes spin {
    to {
      transform: rotate(360deg);
    }
  }
</style>
