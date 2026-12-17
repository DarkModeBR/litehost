<script>
  import { connected } from '../lib/live.js'

  let { current, onlogout } = $props()
  let menuOpen = $state(false)

  const items = [
    { href: '#/bots', label: 'Bots', match: ['bots', 'newBot', 'bot'], icon: 'bots' },
    { href: '#/machines', label: 'Máquinas', match: ['machines'], icon: 'machines' },
    { href: '#/settings', label: 'Configurações', match: ['settings'], icon: 'settings' },
  ]

  // Close the mobile menu whenever the page changes.
  $effect(() => {
    current
    menuOpen = false
  })
</script>

{#snippet icon(name)}
  <svg viewBox="0 0 20 20" width="18" height="18" aria-hidden="true" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round">
    {#if name === 'bots'}
      <rect x="3.5" y="6" width="13" height="10" rx="2.5" /><path d="M10 6V3.5M7.5 11h.01M12.5 11h.01" />
    {:else if name === 'machines'}
      <rect x="3" y="3.5" width="14" height="5.5" rx="1.5" /><rect x="3" y="11" width="14" height="5.5" rx="1.5" /><path d="M6 6.25h.01M6 13.75h.01" />
    {:else if name === 'settings'}
      <path d="M4 6h7M15 6h1M4 14h1M9 14h7" /><circle cx="13" cy="6" r="2" /><circle cx="7" cy="14" r="2" />
    {:else}
      <path d="M8 4H5a1.5 1.5 0 0 0-1.5 1.5v9A1.5 1.5 0 0 0 5 16h3M12.5 13.5 16 10l-3.5-3.5M16 10H8" />
    {/if}
  </svg>
{/snippet}

<aside class="sidebar">
  <div class="top">
    <a class="brand" href="#/bots">
      <span class="mark" aria-hidden="true"><span></span><span></span></span>
      LiteHost
    </a>
    <button
      class="menu btn btn-ghost btn-sm"
      type="button"
      aria-expanded={menuOpen}
      aria-controls="main-nav"
      onclick={() => (menuOpen = !menuOpen)}
    >
      {menuOpen ? 'Fechar' : 'Menu'}
    </button>
  </div>

  <nav id="main-nav" class:open={menuOpen} aria-label="Principal">
    <ul>
      {#each items as item}
        {@const active = item.match.includes(current)}
        <li>
          <a href={item.href} class:active aria-current={active ? 'page' : undefined}>
            {@render icon(item.icon)}
            {item.label}
          </a>
        </li>
      {/each}
    </ul>
    <div class="foot">
      <p class="live" title={$connected ? 'Recebendo status e métricas em tempo real' : 'Tentando reconectar ao painel'}>
        <span class="led {$connected ? 'ok' : 'busy'}" aria-hidden="true"></span>
        {$connected ? 'Ao vivo' : 'Reconectando…'}
      </p>
      <button class="logout" type="button" onclick={onlogout}>
        {@render icon('logout')}
        Sair
      </button>
    </div>
  </nav>
</aside>

<style>
  .sidebar {
    position: sticky;
    top: 0;
    display: flex;
    flex-direction: column;
    height: 100vh;
    padding: 20px 14px;
    border-right: 1px solid var(--line);
    background: #10161f;
  }
  .top {
    display: flex;
    align-items: center;
    justify-content: space-between;
    padding: 0 8px 22px;
  }
  .brand {
    display: inline-flex;
    align-items: center;
    gap: 10px;
    font-size: 1.12rem;
    font-weight: 700;
    letter-spacing: -0.01em;
    text-decoration: none;
  }
  .mark {
    display: grid;
    gap: 3px;
    width: 22px;
  }
  .mark span {
    position: relative;
    height: 8px;
    border: 1.5px solid var(--line-strong);
    border-radius: 2px;
    background: var(--surface);
  }
  .mark span::after {
    content: '';
    position: absolute;
    top: 1.5px;
    left: 2.5px;
    width: 3px;
    height: 3px;
    border-radius: 50%;
    background: var(--ok);
  }
  .mark span + span::after {
    background: var(--accent);
  }
  .menu {
    display: none;
  }
  nav {
    display: flex;
    flex: 1;
    flex-direction: column;
    justify-content: space-between;
  }
  ul {
    display: grid;
    gap: 2px;
    margin: 0;
    padding: 0;
    list-style: none;
  }
  nav a,
  .logout {
    display: flex;
    align-items: center;
    gap: 11px;
    width: 100%;
    padding: 9px 10px;
    border: 0;
    border-radius: var(--r-sm);
    background: none;
    color: var(--muted);
    font: inherit;
    font-weight: 550;
    text-align: left;
    text-decoration: none;
    cursor: pointer;
  }
  nav a:hover,
  .logout:hover {
    background: var(--surface);
    color: var(--text);
  }
  nav a.active {
    background: var(--raised);
    color: var(--text);
    box-shadow: inset 3px 0 0 var(--accent);
  }
  .foot {
    display: grid;
    gap: 6px;
    padding-top: 16px;
    border-top: 1px solid var(--line);
  }
  .live {
    display: flex;
    align-items: center;
    gap: 10px;
    padding: 4px 10px 6px 14px;
    font-size: 0.8rem;
    color: var(--muted);
  }

  @media (max-width: 760px) {
    .sidebar {
      z-index: 20;
      height: auto;
      padding: 10px 12px;
      border-right: 0;
      border-bottom: 1px solid var(--line);
    }
    .top {
      padding: 0;
    }
    .menu {
      display: inline-flex;
    }
    nav {
      display: none;
      padding-top: 12px;
    }
    nav.open {
      display: flex;
    }
  }
</style>
