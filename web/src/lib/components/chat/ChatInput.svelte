<script lang="ts">
  import { createEventDispatcher } from 'svelte';

  export let disabled = false;
  export let streaming = false;
  export let stopping = false;
  export let placeholder = '输入您的消息...';

  let content = '';
  const dispatch = createEventDispatcher<{ send: string; stop: void }>();

  function handleSubmit() {
    if (streaming) {
      if (!stopping) dispatch('stop');
      return;
    }
    if (content.trim() && !disabled) {
      dispatch('send', content.trim());
      content = '';
    }
  }

  function handleKeydown(e: KeyboardEvent) {
    if (e.key === 'Enter' && !e.shiftKey) {
      e.preventDefault();
      handleSubmit();
    }
  }
</script>

<form
  onsubmit={(e) => {
    e.preventDefault();
    handleSubmit();
  }}
  class="flex items-end gap-2 sm:gap-3"
>
  <div class="flex-1">
    <textarea
      bind:value={content}
      onkeydown={handleKeydown}
      {placeholder}
      {disabled}
      rows="1"
      class="box-border max-h-[200px] w-full resize-none rounded-2xl border
				border-border bg-background px-4
				text-sm leading-[1.5] shadow-sm transition-all
				duration-200 focus:border-primary
				focus:ring-2 focus:ring-primary/50 focus:outline-none disabled:cursor-not-allowed disabled:opacity-50"
      style="field-sizing: content; padding-top: 12px; padding-bottom: 12px; min-height: 46px;"
    ></textarea>
  </div>

  <div class="flex-shrink-0">
    {#if streaming}
      <button
        type="button"
        disabled={stopping}
        onclick={() => {
          if (!stopping) dispatch('stop');
        }}
        title={stopping ? '正在停止…' : '停止生成'}
        aria-label={stopping ? '正在停止…' : '停止生成'}
        class="flex h-[46px] items-center gap-1.5 rounded-2xl bg-foreground px-3.5 text-xs font-medium whitespace-nowrap text-background shadow-sm transition-all duration-150 hover:opacity-90 active:scale-95 disabled:cursor-not-allowed disabled:opacity-60 disabled:active:scale-100"
      >
        {#if stopping}
          <svg class="h-3.5 w-3.5 animate-spin" fill="none" viewBox="0 0 24 24">
            <circle class="opacity-25" cx="12" cy="12" r="10" stroke="currentColor" stroke-width="4"
            ></circle>
            <path
              class="opacity-75"
              fill="currentColor"
              d="M4 12a8 8 0 018-8V0C5.373 0 0 5.373 0 12h4z"
            ></path>
          </svg>
          <span>正在停止…</span>
        {:else}
          <span class="h-2.5 w-2.5 rounded-[2px] bg-current"></span>
          <span>停止生成</span>
        {/if}
      </button>
    {:else}
      <button
        type="submit"
        disabled={disabled || !content.trim()}
        title="发送消息"
        class="flex h-[46px] w-[46px]
				items-center justify-center
				rounded-2xl bg-primary text-primary-foreground shadow-sm
				transition-all duration-150 hover:bg-primary/90
				active:scale-95 disabled:cursor-not-allowed disabled:opacity-50 disabled:active:scale-100"
      >
        <svg class="h-5 w-5" fill="none" stroke="currentColor" viewBox="0 0 24 24">
          <path
            stroke-linecap="round"
            stroke-linejoin="round"
            stroke-width="2"
            d="M12 19l9 2-9-18-9 18 9-2zm0 0v-8"
          />
        </svg>
      </button>
    {/if}
  </div>
</form>
