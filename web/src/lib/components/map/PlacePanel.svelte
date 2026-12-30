<script lang="ts">
  import { daySpan, formatDayRange, type MapPhoto } from './photos';

  let {
    photos,
    canZoom,
    onopen,
    onzoom,
    onclose
  }: {
    photos: MapPhoto[];
    /** Zooming in would split this group. */
    canZoom: boolean;
    onopen: (index: number) => void;
    onzoom: () => void;
    onclose: () => void;
  } = $props();

  const PAGE = 60;
  const DISMISS = 90;

  let limit = $state(PAGE);
  let scroller: HTMLDivElement | undefined = $state();
  const span = $derived(daySpan(photos));

  // 滚动到底部附近时加载下一批（本地没有 galleryFeed 的 inView action，内联一个轻量版）
  function inView(node: HTMLElement, onEnter: () => void) {
    const observer = new IntersectionObserver(
      (entries) => {
        if (entries.some((entry) => entry.isIntersecting)) onEnter();
      },
      { rootMargin: '400px' }
    );
    observer.observe(node);
    return {
      destroy: () => observer.disconnect()
    };
  }

  $effect(() => {
    void photos;
    limit = PAGE;
    scroller?.scrollTo(0, 0);
  });

  // Pulling the header down puts the sheet away (phones only).
  let pull = $state(0);
  let start: number | null = $state(null);

  function onPointerDown(event: PointerEvent) {
    if (event.pointerType === 'mouse' || (event.target as HTMLElement).closest('button')) return;
    start = event.clientY;
    (event.currentTarget as HTMLElement).setPointerCapture(event.pointerId);
  }

  function onPointerMove(event: PointerEvent) {
    if (start !== null) pull = Math.max(0, event.clientY - start);
  }

  function onPointerEnd(event: PointerEvent) {
    if (start === null) return;
    start = null;
    if (event.type === 'pointerup' && pull > DISMISS) onclose();
    pull = 0;
  }
</script>

<div
  class="panel"
  class:pulling={start !== null}
  style="--pull: {pull}px"
  role="dialog"
  aria-label="此处拍摄的照片"
>
  <header
    role="presentation"
    onpointerdown={onPointerDown}
    onpointermove={onPointerMove}
    onpointerup={onPointerEnd}
    onpointercancel={onPointerEnd}
  >
    <div class="grip" aria-hidden="true"></div>
    <div class="flex items-center gap-2 px-4 pb-3 sm:pt-3">
      <div class="min-w-0 flex-1">
        <h2 class="text-base font-semibold text-foreground">{photos.length} 张照片</h2>
        {#if span}<p class="truncate text-xs text-muted-foreground">
            {formatDayRange(span.from, span.to)}
          </p>{/if}
      </div>
      {#if canZoom}
        <button type="button" class="action" onclick={onzoom}>
          <svg
            class="h-4 w-4"
            fill="none"
            stroke="currentColor"
            viewBox="0 0 24 24"
            aria-hidden="true"
          >
            <path
              stroke-linecap="round"
              stroke-linejoin="round"
              stroke-width="2"
              d="M21 21l-5.2-5.2M10.5 7.5v6m3-3h-6M18 10.5a7.5 7.5 0 11-15 0 7.5 7.5 0 0115 0z"
            />
          </svg>
          放大查看
        </button>
      {/if}
      <button type="button" class="close" aria-label="关闭" onclick={onclose}>
        <svg
          class="h-4 w-4"
          fill="none"
          stroke="currentColor"
          viewBox="0 0 24 24"
          aria-hidden="true"
        >
          <path stroke-linecap="round" stroke-width="2.2" d="M6 6l12 12M18 6L6 18" />
        </svg>
      </button>
    </div>
  </header>
  <div class="scroller" bind:this={scroller}>
    <div class="grid grid-cols-3 gap-1">
      {#each photos.slice(0, limit) as photo, i (photo.id)}
        <button type="button" class="tile" title={photo.title} onclick={() => onopen(i)}>
          <img
            src={photo.thumb}
            alt={photo.title}
            loading="lazy"
            decoding="async"
            class="h-full w-full object-cover"
            onerror={(event) => {
              const img = event.currentTarget as HTMLImageElement;
              img.onerror = null;
              img.src = photo.src;
            }}
          />
        </button>
      {/each}
    </div>
    {#if limit < photos.length}
      <div class="h-8" use:inView={() => (limit += PAGE)}></div>
    {/if}
  </div>
</div>

<style>
  .panel {
    display: flex;
    flex-direction: column;
    overflow: hidden;
    border: 1px solid hsl(var(--border) / 0.7);
    background: hsl(var(--card));
    box-shadow: 0 -6px 34px rgb(0 0 0 / 0.2);
    transform: translateY(var(--pull));
    transition: transform 0.2s ease;
    animation: panel-in 0.26s cubic-bezier(0.2, 0.9, 0.3, 1);
  }

  .panel.pulling {
    transition: none;
  }

  header {
    flex-shrink: 0;
    touch-action: none;
  }

  .grip {
    width: 38px;
    height: 4px;
    margin: 8px auto 8px;
    border-radius: 999px;
    background: hsl(var(--muted-foreground) / 0.35);
  }

  .scroller {
    flex: 1;
    min-height: 0;
    overflow-y: auto;
    overscroll-behavior: contain;
    padding: 0 4px max(4px, env(safe-area-inset-bottom));
  }

  .tile {
    position: relative;
    aspect-ratio: 1;
    overflow: hidden;
    border-radius: 6px;
  }

  .tile:focus-visible {
    outline: 3px solid hsl(var(--ring));
    outline-offset: -3px;
  }

  .action {
    display: inline-flex;
    align-items: center;
    gap: 5px;
    height: 36px;
    padding: 0 12px;
    border-radius: 999px;
    background: hsl(var(--muted));
    color: hsl(var(--foreground));
    font-size: 13px;
    font-weight: 500;
    white-space: nowrap;
  }

  .close {
    display: flex;
    align-items: center;
    justify-content: center;
    width: 36px;
    height: 36px;
    border-radius: 999px;
    background: hsl(var(--muted));
    color: hsl(var(--muted-foreground));
  }

  @media (min-width: 640px) {
    .grip {
      display: none;
    }
  }

  @keyframes panel-in {
    from {
      opacity: 0;
      transform: translateY(40px);
    }
  }

  @media (prefers-reduced-motion: reduce) {
    .panel {
      animation: none;
    }
  }
</style>
