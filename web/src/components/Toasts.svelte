<script>
  import { toasts, dismiss } from '../lib/toast.js'
</script>

<div class="toasts" aria-live="polite">
  {#each $toasts as t (t.id)}
    <div class="toast {t.kind}" role={t.kind === 'error' ? 'alert' : 'status'}>
      <p>{t.message}</p>
      <button class="close" type="button" aria-label="Fechar aviso" onclick={() => dismiss(t.id)}>×</button>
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
    padding: 12px 12px 12px 14px;
    border: 1px solid var(--line-strong);
    border-left: 3px solid var(--busy);
    border-radius: var(--r-sm);
    background: var(--raised);
    box-shadow: 0 12px 32px rgb(0 0 0 / 0.4);
    font-size: 0.9rem;
  }
  .toast.error {
    border-left-color: var(--bad);
  }
  p {
    flex: 1;
  }
  .close {
    border: 0;
    background: none;
    color: var(--muted);
    font-size: 1.2rem;
    line-height: 1;
    cursor: pointer;
  }
  .close:hover {
    color: var(--text);
  }
</style>
