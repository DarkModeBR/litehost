<script>
  import { fly, fade } from 'svelte/transition'
  import { cubicOut } from 'svelte/easing'
  import { toasts, dismiss } from '../lib/toast.js'
  import { motion } from '../lib/motion.js'

  const ICON = { error: 'bi-x-circle-fill', info: 'bi-info-circle' }
</script>

<div class="toasts" aria-live="polite">
  {#each $toasts as t (t.id)}
    <div
      class="toast {t.kind}"
      role={t.kind === 'error' ? 'alert' : 'status'}
      in:fly={{ x: 24, duration: motion(220), easing: cubicOut }}
      out:fade={{ duration: motion(140) }}
    >
      <i class="bi {ICON[t.kind] ?? ICON.info} kind" aria-hidden="true"></i>
      <div class="body">
        <p>{t.message}</p>
        {#if t.action}
          <button
            class="btn btn-sm act"
            type="button"
            onclick={() => {
              dismiss(t.id)
              t.action.run()
            }}
          >
            {#if t.action.icon}<i class="bi {t.action.icon}" aria-hidden="true"></i>{/if}{t.action.label}
          </button>
        {/if}
      </div>
      <button class="btn btn-ghost btn-icon btn-sm" type="button" aria-label="Fechar aviso" onclick={() => dismiss(t.id)}>
        <i class="bi bi-x-lg" aria-hidden="true"></i>
      </button>
    </div>
  {/each}
</div>

<style>
  .toasts {
    position: fixed;
    right: 16px;
    bottom: 16px;
    z-index: 50;
    display: grid;
    gap: 8px;
    width: min(380px, calc(100vw - 32px));
  }
  .toast {
    display: flex;
    align-items: flex-start;
    gap: 10px;
    padding: 12px 8px 12px 14px;
    border: 1px solid var(--border-strong);
    border-radius: var(--r-md);
    background: var(--raised);
    box-shadow: var(--shadow-pop);
    font-size: 0.875rem;
  }
  .kind {
    margin-top: 3px;
    color: var(--muted);
  }
  .error .kind {
    color: var(--bad-ink);
  }
  .body {
    display: grid;
    justify-items: start;
    gap: 10px;
    flex: 1;
    min-width: 0;
  }
  p {
    padding-top: 1px;
    overflow-wrap: anywhere;
  }
  .btn.act {
    margin-top: 0;
  }
  .btn {
    margin-top: -3px;
  }
</style>
