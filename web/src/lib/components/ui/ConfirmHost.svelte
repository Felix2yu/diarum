<script lang="ts">
  import { confirmState, getConfirmTrigger, resolveConfirm } from './confirm-store.svelte.js';

  let dialogElement = $state<HTMLDivElement | null>(null);
  let previousOverflow = '';

  const focusableSelector =
    'button:not([disabled]), [href], input:not([disabled]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])';

  function onKeydown(event: KeyboardEvent) {
    if (!confirmState.pending) return;

    if (event.key === 'Escape') {
      event.preventDefault();
      event.stopPropagation();
      resolveConfirm(false);
      return;
    }

    if (event.key !== 'Tab' || !dialogElement) return;
    const focusable = Array.from(
      dialogElement.querySelectorAll<HTMLElement>(focusableSelector)
    ).filter((element) => element.offsetParent !== null || element === document.activeElement);
    if (focusable.length === 0) {
      event.preventDefault();
      return;
    }

    const first = focusable[0];
    const last = focusable[focusable.length - 1];
    const active = document.activeElement as HTMLElement | null;

    if (event.shiftKey && (active === first || !dialogElement.contains(active))) {
      event.preventDefault();
      last.focus();
    } else if (!event.shiftKey && active === last) {
      event.preventDefault();
      first.focus();
    }
  }

  $effect(() => {
    const current = confirmState.pending;
    if (!current || typeof document === 'undefined') return;

    previousOverflow = document.body.style.overflow;
    document.body.style.overflow = 'hidden';

    const node = dialogElement;
    const initialSelector = current.danger ? '[data-confirm-cancel]' : '[data-confirm-ok]';
    node?.querySelector<HTMLElement>(initialSelector)?.focus();

    return () => {
      document.body.style.overflow = previousOverflow;
      const opener = getConfirmTrigger();
      // 等本次点击/关闭提交完成后归还，避免按钮仍处于卸载或禁用中间态。
      queueMicrotask(() => opener?.focus?.());
    };
  });
</script>

{#if confirmState.pending}
  <div class="fixed inset-0 z-[120] flex items-center justify-center p-4">
    <div
      class="absolute inset-0 bg-black/50 backdrop-blur-sm"
      role="presentation"
      onmousedown={(event) => {
        event.preventDefault();
        resolveConfirm(false);
      }}
    ></div>

    <div
      bind:this={dialogElement}
      class="relative z-10 w-full max-w-md rounded-2xl border border-border/60 bg-card p-6 text-card-foreground shadow-2xl"
      role="alertdialog"
      aria-modal="true"
      aria-labelledby="diarum-confirm-title"
      aria-describedby="diarum-confirm-message"
      tabindex={-1}
      onkeydown={onKeydown}
    >
      <h2 id="diarum-confirm-title" class="text-lg font-semibold text-foreground">
        {confirmState.pending.title ?? (confirmState.pending.danger ? '请确认危险操作' : '请确认')}
      </h2>
      <p
        id="diarum-confirm-message"
        class="mt-3 text-sm leading-6 whitespace-pre-line text-muted-foreground"
      >
        {confirmState.pending.message}
      </p>
      <div class="mt-6 flex justify-end gap-3">
        <button
          type="button"
          data-confirm-cancel=""
          class="inline-flex h-10 items-center justify-center rounded-xl border border-border bg-background px-4 text-sm font-medium text-foreground shadow-sm transition-colors hover:bg-accent hover:text-accent-foreground focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none"
          onclick={() => resolveConfirm(false)}
        >
          {confirmState.pending.cancelText}
        </button>
        <button
          type="button"
          data-confirm-ok=""
          class="inline-flex h-10 items-center justify-center rounded-xl px-4 text-sm font-medium text-white shadow-sm transition-opacity hover:opacity-90 focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none {confirmState
            .pending.danger
            ? 'bg-red-700 hover:bg-red-800 dark:bg-red-700 dark:hover:bg-red-600'
            : 'bg-primary text-primary-foreground'}"
          onclick={() => resolveConfirm(true)}
        >
          {confirmState.pending.confirmText}
        </button>
      </div>
    </div>
  </div>
{/if}
