<script lang="ts">
  import { deleteMediaById, lookupMedia, type MediaLookup } from '#lib/api/media.js';
  import MediaDetails from './MediaDetails.svelte';

  /** 按日记正文中的地址展示的图库详情，可从正文移除该图片。 */
  let {
    src,
    onClose,
    onRemove
  }: { src: string; onClose: () => void; onRemove?: (ref: string) => void } = $props();

  let item = $state.raw<MediaLookup | null>(null);
  let status = $state<'loading' | 'ready' | 'missing' | 'error'>('loading');

  let confirming = $state(false);
  let removing = $state(false);
  let error = $state('');

  const used = $derived(item?.expand?.diary?.length ?? 0);

  // 存储图片先进回收站：失败时正文保持原样。
  async function remove() {
    if (removing || !onRemove) return;
    const target = src;
    const id = status === 'ready' && item?.managed ? item.id : undefined;
    error = '';
    if (id) {
      removing = true;
      const ok = await deleteMediaById(id);
      removing = false;
      if (!ok) {
        if (target === src) {
          confirming = false;
          error = '删除失败，请重试';
        }
        return;
      }
    }
    onRemove(target);
  }

  $effect(() => {
    const controller = new AbortController();
    status = 'loading';
    confirming = false;
    error = '';
    if (/^(data|blob):/i.test(src)) {
      status = 'missing';
      return;
    }
    lookupMedia(src, controller.signal)
      .then((media) => {
        if (controller.signal.aborted) return;
        item = media;
        status = media ? 'ready' : 'missing';
      })
      .catch(() => {
        if (!controller.signal.aborted) status = 'error';
      });
    return () => controller.abort();
  });
</script>

{#snippet removal(managed: boolean)}
  {#if onRemove && !confirming}
    <button type="button" class="info-btn danger" onclick={() => (confirming = true)}>
      {managed ? '删除图片' : '从正文移除'}
    </button>
  {:else if onRemove}
    <span class="text-xs text-red-300">
      {#if !managed}从正文移除这张图片？{:else if used > 1}共有 {used} 篇日记用到这张图片，仍要从正文移除并移入回收站？{:else}从正文移除，并将图片移入回收站？{/if}
    </span>
    <button type="button" class="info-btn danger solid" disabled={removing} onclick={remove}>
      {removing ? '移动中…' : managed ? '删除图片' : '从正文移除'}
    </button>
    <button type="button" class="info-btn" disabled={removing} onclick={() => (confirming = false)}>
      取消
    </button>
  {/if}
{/snippet}

{#if status === 'ready' && item}
  <MediaDetails {item} {error} {onClose} theme="dark">
    {#snippet actions()}
      {#if item && !item.managed && item.url}
        <!-- 外链原图是绝对地址，不走 resolve() -->
        <!-- eslint-disable svelte/no-navigation-without-resolve -->
        <a class="info-btn" href={item.url} target="_blank" rel="noopener noreferrer">打开原图</a>
        <!-- eslint-enable svelte/no-navigation-without-resolve -->
      {/if}
      {@render removal(!!item?.managed)}
    {/snippet}
  </MediaDetails>
{:else}
  <div class="info-panel flex flex-wrap items-center justify-between gap-3">
    <span class="text-sm text-white/70" role="status">
      {status === 'loading'
        ? '正在加载详情…'
        : status === 'error'
          ? '无法加载图片详情'
          : '图库中没有这张图片，可能已被移入回收站。'}
    </span>
    {#if status === 'missing'}
      <div class="flex flex-wrap items-center gap-2">{@render removal(false)}</div>
    {/if}
  </div>
{/if}
