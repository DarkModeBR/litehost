<script>
  import { onMount } from 'svelte'
  import { fly } from 'svelte/transition'
  import { cubicOut } from 'svelte/easing'
  import { route, navigate } from './lib/router.js'
  import { api, onUnauthorized } from './lib/api.js'
  import { startLive, stopLive } from './lib/live.js'
  import { motion } from './lib/motion.js'
  import Sidebar from './components/Sidebar.svelte'
  import Toasts from './components/Toasts.svelte'
  import LeaveGuard from './components/LeaveGuard.svelte'
  import Login from './pages/Login.svelte'
  import Bots from './pages/Bots.svelte'
  import Machines from './pages/Machines.svelte'
  import Settings from './pages/Settings.svelte'
  import NewBot from './pages/NewBot.svelte'
  import BotDetail from './pages/BotDetail.svelte'

  let auth = $state('checking') // checking | in | out | error
  let bootError = $state('')

  onUnauthorized(() => {
    auth = 'out'
    stopLive()
  })

  function signedIn() {
    auth = 'in'
    startLive()
  }

  async function check() {
    auth = 'checking'
    try {
      await api('GET', '/api/me')
      signedIn()
    } catch (e) {
      if (e.status === 401) auth = 'out'
      else {
        bootError = e.message
        auth = 'error'
      }
    }
  }

  async function logout() {
    try {
      await api('POST', '/api/logout')
    } catch {
      // The session is dropped locally either way.
    }
    stopLive()
    auth = 'out'
    navigate('#/login')
  }

  onMount(check)

  // Route guard: signed out → login; signed in → never the login page.
  $effect(() => {
    if (auth === 'out' && $route.name !== 'login') navigate('#/login')
    if (auth === 'in' && $route.name === 'login') navigate('#/bots')
  })

  $effect(() => {
    $route
    window.scrollTo(0, 0)
  })
</script>

{#if auth === 'checking'}
  <div class="boot" role="status">
    <span class="spinner" aria-hidden="true"></span>
    <p>Carregando o painel…</p>
  </div>
{:else if auth === 'error'}
  <div class="boot">
    <span class="boot-icon" aria-hidden="true"><i class="bi bi-wifi-off"></i></span>
    <p>{bootError}</p>
    <button class="btn" type="button" onclick={check}><i class="bi bi-arrow-clockwise" aria-hidden="true"></i>Tentar de novo</button>
  </div>
{:else if auth === 'out'}
  {#if $route.name === 'login'}
    <Login onlogin={signedIn} />
  {/if}
{:else if $route.name !== 'login'}
  <a class="skip" href="#main" onclick={(e) => { e.preventDefault(); document.getElementById('main')?.focus() }}>
    Pular para o conteúdo
  </a>
  <div class="shell">
    <Sidebar current={$route.name} onlogout={logout} />
    <main id="main" tabindex="-1">
      <!-- Each route fades and rises in; BotDetail is also keyed by id so switching bots remounts it. -->
      {#key $route.name === 'bot' ? `bot:${$route.params.id}` : $route.name}
        <div class="view" in:fly={{ y: 8, duration: motion(180), easing: cubicOut }}>
          {#if $route.name === 'bots'}
            <Bots />
          {:else if $route.name === 'newBot'}
            <NewBot />
          {:else if $route.name === 'bot'}
            <BotDetail id={$route.params.id} />
          {:else if $route.name === 'machines'}
            <Machines />
          {:else if $route.name === 'settings'}
            <Settings />
          {:else}
            <section class="page">
              <div class="empty">
                <span class="icon" aria-hidden="true"><i class="bi bi-signpost-split"></i></span>
                <h1>Página não encontrada</h1>
                <p>Este endereço não existe no painel.</p>
                <a class="btn" href="#/bots"><i class="bi bi-robot" aria-hidden="true"></i>Ir para os bots</a>
              </div>
            </section>
          {/if}
        </div>
      {/key}
    </main>
  </div>
{/if}

<Toasts />
<LeaveGuard />

<style>
  .boot {
    display: grid;
    justify-items: center;
    gap: 16px;
    padding: 30vh 16px 0;
    color: var(--muted);
    text-align: center;
  }
  .spinner {
    width: 22px;
    height: 22px;
    border: 2px solid var(--border-strong);
    border-top-color: var(--text);
    border-radius: 50%;
    animation: spin 0.8s linear infinite;
  }
  @keyframes spin {
    to {
      transform: rotate(360deg);
    }
  }
  .boot-icon {
    display: grid;
    place-items: center;
    width: 48px;
    height: 48px;
    border: 1px solid var(--border-strong);
    border-radius: 14px;
    background: var(--surface);
    font-size: 1.3rem;
  }
  .shell {
    display: grid;
    grid-template-columns: var(--sidebar) minmax(0, 1fr);
    min-height: 100vh;
  }
  main {
    min-width: 0;
  }
  main:focus {
    outline: none;
  }
  .skip {
    position: absolute;
    top: -48px;
    left: 12px;
    z-index: 60;
    padding: 8px 12px;
    border-radius: var(--r-sm);
    background: var(--primary);
    color: var(--primary-ink);
    font-weight: 600;
  }
  .skip:focus {
    top: 12px;
  }
  .empty h1 {
    font-size: 1.25rem;
  }
  @media (max-width: 767px) {
    .shell {
      grid-template-columns: minmax(0, 1fr);
      grid-template-rows: auto 1fr;
    }
  }
</style>
