<script>
  import { connected } from '../lib/live.js'

  let { current, onlogout } = $props()

  const items = [
    { href: '#/bots', label: 'Bots', match: ['bots', 'newBot', 'bot'], icon: 'bi-robot' },
    { href: '#/machines', label: 'Máquinas', match: ['machines'], icon: 'bi-hdd-rack' },
    { href: '#/settings', label: 'Configurações', match: ['settings'], icon: 'bi-gear' },
  ]
</script>

<!-- A left rail on desktop; under 768px a sticky top bar with the three sections below the brand. -->
<aside class="sidebar">
  <div class="top">
    <a class="brand" href="#/bots">
      <span class="mark" aria-hidden="true"><i class="bi bi-hdd-stack-fill"></i></span>
      <span class="word">LiteHost</span>
    </a>
    <span
      class="live compact"
      role="status"
      title={$connected ? 'Recebendo status e métricas em tempo real' : 'Tentando reconectar ao painel'}
    >
      <span class="dot {$connected ? 'ok pulse' : 'warn blink'}" aria-hidden="true"></span>
      <span class="sr-only">{$connected ? 'Ao vivo' : 'Reconectando…'}</span>
    </span>
    <button class="btn btn-ghost btn-icon compact" type="button" onclick={onlogout} aria-label="Sair" title="Sair">
      <i class="bi bi-box-arrow-right" aria-hidden="true"></i>
    </button>
  </div>

  <nav aria-label="Principal">
    <ul>
      {#each items as item (item.href)}
        {@const active = item.match.includes(current)}
        <li>
          <a href={item.href} class:active aria-current={active ? 'page' : undefined}>
            <i class="bi {item.icon}" aria-hidden="true"></i>
            <span>{item.label}</span>
          </a>
        </li>
      {/each}
    </ul>
  </nav>

  <div class="foot">
    <p class="live" title={$connected ? 'Recebendo status e métricas em tempo real' : 'Tentando reconectar ao painel'}>
      <span class="dot {$connected ? 'ok pulse' : 'warn blink'}" aria-hidden="true"></span>
      {$connected ? 'Ao vivo' : 'Reconectando…'}
    </p>
    <button class="logout" type="button" onclick={onlogout}>
      <i class="bi bi-box-arrow-right" aria-hidden="true"></i>
      Sair
    </button>
  </div>
</aside>

<style>
  .sidebar {
    position: sticky;
    top: 0;
    z-index: 20;
    display: flex;
    flex-direction: column;
    gap: 24px;
    height: 100vh;
    padding: 20px 14px 16px;
    border-right: 1px solid var(--border);
    background: var(--bg);
  }
  .top {
    display: flex;
    align-items: center;
    gap: 10px;
    padding: 0 6px;
  }
  .brand {
    display: inline-flex;
    flex: 1;
    align-items: center;
    gap: 10px;
    min-width: 0;
    text-decoration: none;
    border-radius: var(--r-sm);
  }
  .mark {
    display: grid;
    place-items: center;
    width: 30px;
    height: 30px;
    border-radius: 9px;
    background: var(--primary);
    color: var(--primary-ink);
    font-size: 0.95rem;
    box-shadow: 0 0 0 1px rgb(255 255 255 / 0.08), 0 6px 18px rgb(255 255 255 / 0.06);
    transition: transform var(--t) var(--ease);
  }
  .brand:hover .mark {
    transform: rotate(-6deg) scale(1.04);
  }
  .word {
    font-size: 1.06rem;
    font-weight: 700;
    letter-spacing: -0.03em;
  }
  .top .compact {
    display: none;
  }
  nav {
    flex: 1;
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
    gap: 12px;
    width: 100%;
    padding: 9px 12px;
    border: 1px solid transparent;
    border-radius: var(--r-sm);
    background: none;
    color: var(--muted);
    font: inherit;
    font-size: 0.9rem;
    font-weight: 550;
    text-align: left;
    text-decoration: none;
    cursor: pointer;
    transition:
      background var(--t-fast),
      color var(--t-fast),
      border-color var(--t-fast);
  }
  nav a .bi,
  .logout .bi {
    font-size: 1.05rem;
    transition: transform var(--t) var(--ease);
  }
  nav a:hover,
  .logout:hover {
    background: var(--surface);
    color: var(--text);
  }
  nav a:hover .bi {
    transform: translateX(1px) scale(1.06);
  }
  nav a.active {
    border-color: var(--border);
    background: var(--raised);
    color: var(--text);
  }
  .foot {
    display: grid;
    gap: 4px;
    padding-top: 14px;
    border-top: 1px solid var(--border);
  }
  .live {
    display: flex;
    align-items: center;
    gap: 10px;
    padding: 4px 12px 6px 14px;
    font-size: 0.8125rem;
    color: var(--muted);
  }

  @media (max-width: 767px) {
    .sidebar {
      height: auto;
      gap: 10px;
      padding: 10px 12px 8px;
      border-right: 0;
      border-bottom: 1px solid var(--border);
      background: rgb(10 10 10 / 0.86);
      backdrop-filter: blur(12px);
    }
    .top {
      padding: 0;
    }
    .top .compact {
      display: inline-flex;
    }
    .live.compact {
      padding: 8px;
    }
    .foot {
      display: none;
    }
    ul {
      grid-template-columns: repeat(3, minmax(0, 1fr));
      gap: 4px;
    }
    nav a {
      justify-content: center;
      gap: 6px;
      padding: 8px 4px;
      font-size: 0.78rem;
    }
    nav a span {
      overflow: hidden;
      text-overflow: ellipsis;
      white-space: nowrap;
    }
  }
</style>
