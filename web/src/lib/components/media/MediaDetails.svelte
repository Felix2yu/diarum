<script lang="ts">
  import type { Snippet } from 'svelte';
  import { goto } from '$app/navigation';
  import { resolve } from '$app/paths';
  import { formatCoordinates, formatTaken } from '#lib/components/map/photos.js';
  import { formatDisplayDate, formatTime } from '#lib/utils/date.js';
  import type { MediaLookup, MediaWithDiary } from '#lib/api/media.js';

  /**
   * 图片详情：媒体库弹窗与灯箱详情面板共用。
   * theme="dark" 时套用灯箱的 .info-panel 样式并显示标题。
   */
  let {
    item,
    error = '',
    onClose,
    actions,
    theme = 'light'
  }: {
    item: MediaWithDiary | MediaLookup;
    error?: string;
    onClose: () => void;
    actions?: Snippet;
    theme?: 'light' | 'dark';
  } = $props();

  const dark = $derived(theme === 'dark');
  // 媒体库列表项没有 managed 字段，都是存储图片。
  const managed = $derived('managed' in item ? item.managed : true);
  const linked = $derived(item.expand?.diary ?? []);
  const title = $derived(item.name || item.file || '媒体');
  const location = $derived(item.location);

  const fg = $derived(dark ? 'text-white' : 'text-foreground');
  const muted = $derived(dark ? 'text-white/60' : 'text-muted-foreground');
  const border = $derived(dark ? 'border-white/10' : 'border-border/30');
  const chip = $derived(
    dark
      ? 'bg-white/12 text-white hover:bg-white/22'
      : 'bg-primary/10 text-primary hover:bg-primary/20'
  );

  function formatDate(value: string | undefined): string {
    if (!value) return '';
    return `${formatDisplayDate(value)} ${formatTime(value)}`.trim();
  }

  function goToDiary(date: string) {
    onClose();
    goto(resolve('/diary/[date]', { date: date.split(' ')[0] }));
  }
</script>

<div class={dark ? 'info-panel' : ''}>
  {#if dark || actions}
    <div class="flex flex-wrap items-start justify-between gap-3">
      {#if dark}
        <div class="min-w-0">
          <div class="truncate font-medium {fg}">{title}</div>
        </div>
      {/if}
      <div class="flex flex-wrap items-center gap-2">
        {@render actions?.()}
      </div>
    </div>
  {/if}

  <div class={dark ? 'mt-2' : ''}>
    {#if managed}
      {#if item.created}
        <div class="flex items-center justify-between gap-3 border-b py-2 {border}">
          <span class="shrink-0 text-sm {muted}">上传时间</span>
          <span class="text-sm {fg} text-right">{formatDate(item.created)}</span>
        </div>
      {/if}
    {:else if item.created}
      <div class="flex items-center justify-between gap-3 border-b py-2 {border}">
        <span class="shrink-0 text-sm {muted}">引用日期</span>
        <span class="text-sm {fg} text-right">
          {formatDisplayDate(item.created)}
          <span class={muted}>· 外链</span>
        </span>
      </div>
    {/if}

    {#if location}
      <div class="flex flex-wrap items-center justify-between gap-2 border-b py-2 {border}">
        <span class="shrink-0 text-sm {muted}">位置</span>
        <span class="flex flex-wrap items-center justify-end gap-2 text-sm {fg}">
          <span class="tabular-nums">{formatCoordinates(location.lat, location.lng)}</span>
          {#if location.taken}
            <span class={muted}>拍摄于 {formatTaken(location.taken)}</span>
          {/if}
          <a
            href="{resolve('/map')}?photo={encodeURIComponent(
              item.id ?? ''
            )}&at={location.lat},{location.lng}"
            class={dark
              ? 'text-white underline underline-offset-2 hover:text-white/80'
              : 'text-primary transition-colors hover:underline'}
          >
            在地图中查看 →
          </a>
        </span>
      </div>
    {/if}

    {#if item.deleted_at}
      <div class="flex items-center justify-between gap-3 border-b py-2 {border}">
        <span class="shrink-0 text-sm {muted}">删除时间</span>
        <span class="text-sm {fg} text-right">{formatDate(item.deleted_at)}</span>
      </div>
    {/if}

    <div class="flex flex-wrap items-center justify-between gap-2 border-b py-2 {border}">
      <span class="shrink-0 text-sm {muted}">关联日记</span>
      {#if linked.length > 0}
        <div class="flex flex-wrap justify-end gap-2">
          {#each linked as diary (diary.id ?? diary.date)}
            <button
              type="button"
              class="rounded px-2 py-1 text-sm transition-colors {chip}"
              onclick={() => goToDiary(diary.date)}
            >
              {diary.date?.split(' ')[0]}
            </button>
          {/each}
        </div>
      {:else}
        <span class="text-sm {muted}">未关联</span>
      {/if}
    </div>
  </div>

  {#if !managed}
    <div class="mt-2 text-xs {muted}">
      这张图片托管在其他地方（例如 Chevereto），Diarum 不保存它，请到其托管处删除。
    </div>
  {/if}

  {#if error}
    <div class="mt-2 text-xs text-red-400">{error}</div>
  {/if}
</div>
