<script lang="ts">
  // 触屏设备编辑时的轻量工具栏：贴在虚拟键盘上方，
  // 提供常用 Markdown 格式与图片入口。所有按钮都不抢焦点（mousedown 阻止默认），
  // 以免键盘收起、页面跳动。
  export type TouchToolbarAction =
    | 'bold'
    | 'italic'
    | 'heading'
    | 'list'
    | 'quote'
    | 'divider'
    | 'upload'
    | 'gallery';

  let {
    visible = false,
    onaction
  }: {
    visible?: boolean;
    onaction: (action: TouchToolbarAction) => void;
  } = $props();

  // 键盘占用的高度（px），由 visualViewport 推算
  let keyboardInset = $state(0);

  $effect(() => {
    if (!visible) {
      keyboardInset = 0;
      return;
    }
    if (typeof window === 'undefined' || !window.visualViewport) return;
    const viewport = window.visualViewport;
    const update = () => {
      // 可视视口底部到布局视口底部的距离，即键盘/浏览器底栏遮挡的高度
      keyboardInset = Math.max(
        0,
        Math.round(window.innerHeight - viewport.height - viewport.offsetTop)
      );
    };
    update();
    viewport.addEventListener('resize', update);
    viewport.addEventListener('scroll', update);
    return () => {
      viewport.removeEventListener('resize', update);
      viewport.removeEventListener('scroll', update);
    };
  });

  function keepFocus(event: MouseEvent) {
    event.preventDefault();
  }

  // 挂到 body 下，避免被带 transform / backdrop-filter 的祖先元素当作 fixed 定位参照
  function portal(node: HTMLElement) {
    document.body.appendChild(node);
    return {
      destroy() {
        node.remove();
      }
    };
  }
</script>

{#if visible}
  <div
    use:portal
    class="fixed right-0 left-0 z-[150] flex items-center gap-1 overflow-x-auto border-t border-border/60 bg-card/95 px-2 py-1.5 shadow-[0_-4px_16px_rgba(0,0,0,0.12)] backdrop-blur"
    style="bottom: {keyboardInset}px; padding-bottom: max(0.375rem, env(safe-area-inset-bottom));"
    role="toolbar"
    aria-label="编辑工具栏"
  >
    <button
      type="button"
      class="touch-toolbar-btn"
      aria-label="粗体"
      title="粗体"
      tabindex="-1"
      onmousedown={keepFocus}
      onclick={() => onaction('bold')}
    >
      <span class="text-[15px] font-bold">B</span>
    </button>
    <button
      type="button"
      class="touch-toolbar-btn"
      aria-label="斜体"
      title="斜体"
      tabindex="-1"
      onmousedown={keepFocus}
      onclick={() => onaction('italic')}
    >
      <span class="font-serif text-[15px] italic">I</span>
    </button>
    <button
      type="button"
      class="touch-toolbar-btn"
      aria-label="二级标题"
      title="标题"
      tabindex="-1"
      onmousedown={keepFocus}
      onclick={() => onaction('heading')}
    >
      <span class="text-[13px] font-semibold">H2</span>
    </button>
    <button
      type="button"
      class="touch-toolbar-btn"
      aria-label="列表"
      title="列表"
      tabindex="-1"
      onmousedown={keepFocus}
      onclick={() => onaction('list')}
    >
      <svg class="h-4 w-4" fill="none" stroke="currentColor" viewBox="0 0 24 24" aria-hidden="true">
        <path
          stroke-linecap="round"
          stroke-linejoin="round"
          stroke-width="2"
          d="M8 6h13M8 12h13M8 18h13M3 6h.01M3 12h.01M3 18h.01"
        />
      </svg>
    </button>
    <button
      type="button"
      class="touch-toolbar-btn"
      aria-label="引用"
      title="引用"
      tabindex="-1"
      onmousedown={keepFocus}
      onclick={() => onaction('quote')}
    >
      <span class="text-[17px] leading-none">❝</span>
    </button>
    <button
      type="button"
      class="touch-toolbar-btn"
      aria-label="分割线"
      title="分割线"
      tabindex="-1"
      onmousedown={keepFocus}
      onclick={() => onaction('divider')}
    >
      <svg class="h-4 w-4" fill="none" stroke="currentColor" viewBox="0 0 24 24" aria-hidden="true">
        <path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M4 12h16" />
      </svg>
    </button>

    <span class="mx-1 h-5 w-px shrink-0 bg-border" aria-hidden="true"></span>

    <button
      type="button"
      class="touch-toolbar-btn text-primary"
      aria-label="上传图片"
      title="上传图片"
      tabindex="-1"
      onmousedown={keepFocus}
      onclick={() => onaction('upload')}
    >
      <svg class="h-4 w-4" fill="none" stroke="currentColor" viewBox="0 0 24 24" aria-hidden="true">
        <path
          stroke-linecap="round"
          stroke-linejoin="round"
          stroke-width="2"
          d="M4 16l4.586-4.586a2 2 0 012.828 0L16 16m-2-2l1.586-1.586a2 2 0 012.828 0L20 14m-6-6h.01M6 20h12a2 2 0 002-2V6a2 2 0 00-2-2H6a2 2 0 00-2 2v12a2 2 0 002 2z"
        />
      </svg>
    </button>
    <button
      type="button"
      class="touch-toolbar-btn"
      aria-label="从媒体库选择"
      title="媒体库"
      tabindex="-1"
      onmousedown={keepFocus}
      onclick={() => onaction('gallery')}
    >
      <svg class="h-4 w-4" fill="none" stroke="currentColor" viewBox="0 0 24 24" aria-hidden="true">
        <path
          stroke-linecap="round"
          stroke-linejoin="round"
          stroke-width="2"
          d="M19 11H5m14 0a2 2 0 012 2v6a2 2 0 01-2 2H5a2 2 0 01-2-2v-6a2 2 0 012-2m14 0V9a2 2 0 00-2-2M5 11V9a2 2 0 012-2m0 0V5a2 2 0 012-2h6a2 2 0 012 2v2M7 7h10"
        />
      </svg>
    </button>
  </div>
{/if}

<style>
  .touch-toolbar-btn {
    display: inline-flex;
    height: 2.25rem;
    min-width: 2.25rem;
    flex-shrink: 0;
    align-items: center;
    justify-content: center;
    border-radius: 0.5rem;
    padding: 0 0.4rem;
    color: hsl(var(--foreground) / 0.9);
    transition: background-color 0.15s ease;
    -webkit-tap-highlight-color: transparent;
    user-select: none;
    touch-action: manipulation;
  }

  .touch-toolbar-btn:active {
    background-color: hsl(var(--muted));
  }
</style>
