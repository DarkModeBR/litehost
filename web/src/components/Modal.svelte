<script>
  // Native <dialog>: focus trap, Esc, inert background and focus return come from the browser.
  // locked = Esc and the close button do nothing (used while a one-time secret is on screen
  // or a request is in flight).
  let { open = $bindable(false), title, icon = '', locked = false, wide = false, onclose, children } = $props()
  const titleId = $props.id()
  let dlg

  $effect(() => {
    if (!dlg) return
    if (open && !dlg.open) dlg.showModal()
    else if (!open && dlg.open) dlg.close()
  })
</script>

<dialog
  bind:this={dlg}
  class:wide
  aria-labelledby={titleId}
  oncancel={(e) => locked && e.preventDefault()}
  onclose={() => {
    open = false
    onclose?.()
  }}
>
  <div class="box">
    <header>
      {#if icon}<span class="icon" aria-hidden="true"><i class="bi {icon}"></i></span>{/if}
      <h2 id={titleId}>{title}</h2>
    </header>
    {@render children?.()}
    <!-- After the content so opening the dialog focuses its first field, not this button. -->
    {#if !locked}
      <button class="btn btn-ghost btn-icon btn-sm close" type="button" aria-label="Fechar" onclick={() => (open = false)}>
        <i class="bi bi-x-lg" aria-hidden="true"></i>
      </button>
    {/if}
  </div>
</dialog>

<style>
  dialog {
    width: min(560px, calc(100vw - 24px));
    max-height: calc(100vh - 48px);
    padding: 0;
    border: 1px solid var(--border-strong);
    border-radius: var(--r-lg);
    background: var(--surface);
    color: var(--text);
    box-shadow: var(--shadow-pop);
  }
  dialog.wide {
    width: min(680px, calc(100vw - 24px));
  }
  dialog[open] {
    animation: pop var(--t) var(--ease);
  }
  dialog::backdrop {
    background: rgb(0 0 0 / 0.62);
    backdrop-filter: blur(6px);
    animation: fade var(--t) ease-out;
  }
  @keyframes pop {
    from {
      opacity: 0;
      transform: translateY(6px) scale(0.97);
    }
  }
  @keyframes fade {
    from {
      opacity: 0;
    }
  }
  .box {
    position: relative;
    display: grid;
    grid-template-columns: minmax(0, 1fr);
    gap: 18px;
    padding: 22px 24px 24px;
  }
  header {
    display: flex;
    align-items: center;
    gap: 12px;
    min-height: 34px;
    padding-right: 32px;
  }
  h2 {
    flex: 1;
    min-width: 0;
    font-size: 1.12rem;
    overflow-wrap: anywhere;
  }
  .icon {
    display: grid;
    place-items: center;
    flex: none;
    width: 34px;
    height: 34px;
    border: 1px solid var(--border-strong);
    border-radius: 10px;
    background: var(--raised);
    font-size: 1rem;
  }
  .close {
    position: absolute;
    top: 18px;
    right: 16px;
  }
  @media (max-width: 480px) {
    .box {
      padding: 18px 16px 20px;
    }
  }
</style>
