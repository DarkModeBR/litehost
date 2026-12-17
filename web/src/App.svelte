<script>
  import { onMount } from 'svelte'
  import { route, navigate } from './lib/router.js'
  import { api, onUnauthorized } from './lib/api.js'
  import { startLive, stopLive } from './lib/live.js'
  import Sidebar from './components/Sidebar.svelte'
  import Toasts from './components/Toasts.svelte'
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
  <p class="boot" role="status">Carregando o painel…</p>
{:else if auth === 'error'}
  <div class="boot">
    <p>{bootError}</p>
    <button class="btn" type="button" onclick={check}>Tentar de novo</button>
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
      {#if $route.name === 'bots'}
        <Bots />
      {:else if $route.name === 'newBot'}
        <NewBot />
      {:else if $route.name === 'bot'}
        {#key $route.params.id}
          <BotDetail id={$route.params.id} />
        {/key}
      {:else if $route.name === 'machines'}
        <Machines />
      {:else if $route.name === 'settings'}
        <Settings />
      {:else}
        <section class="page">
          <h1>Página não encontrada</h1>
          <p class="muted" style="margin-top: 8px">Este endereço não existe no painel.</p>
          <p style="margin-top: 20px"><a class="btn" href="#/bots">Ir para os bots</a></p>
        </section>
      {/if}
    </main>
  </div>
{/if}

<Toasts />

<style>
  .boot {
    display: grid;
    justify-items: center;
    gap: 16px;
    padding: 30vh 16px 0;
    color: var(--muted);
    text-align: center;
  }
  .shell {
    display: grid;
    grid-template-columns: var(--sidebar) minmax(0, 1fr);
    min-height: 100vh;
  }
  main:focus {
    outline: none;
  }
  .skip {
    position: absolute;
    top: -40px;
    left: 12px;
    z-index: 30;
    padding: 8px 12px;
    border-radius: var(--r-sm);
    background: var(--accent);
    color: var(--accent-ink);
  }
  .skip:focus {
    top: 12px;
  }
  @media (max-width: 760px) {
    .shell {
      grid-template-columns: minmax(0, 1fr);
      grid-template-rows: auto 1fr;
    }
  }
</style>
