<script lang="ts">
  /**
   * 照片位置（设置 → 图片上传）：照片是否计入打卡、后台扫描开关与手动扫描。
   */
  import { onMount } from 'svelte';
  import { resolve } from '$app/paths';
  import {
    fetchPhotoMapStatus,
    savePhotoLocationSetting,
    scanPhotoLocations,
    type PhotoLocationSetting,
    type PhotoMapStatus
  } from '#lib/api/photoMap.js';

  const POLL_MS = 1500;
  const SWITCHES: { key: PhotoLocationSetting; label: string; desc: string }[] = [
    {
      key: 'checkins',
      label: '根据照片自动生成打卡',
      desc: '带位置的照片会作为打卡点，显示在打卡地图和当天的日记中。关闭后所有照片打卡点都会隐藏，手动打卡和照片详情中的位置不受影响。'
    },
    {
      key: 'auto_scan',
      label: '后台自动扫描',
      desc: '每 10 分钟检查一次，识别导入、恢复或之前读取失败的照片。新上传的照片不受此开关影响。'
    }
  ];

  let status = $state.raw<PhotoMapStatus | null>(null);
  let saving = $state<PhotoLocationSetting | null>(null);
  let starting = $state(false);
  let error = $state('');

  const busy = $derived(starting || !!status?.running);
  const waiting = $derived(status ? status.pending + status.failed : 0);

  async function load() {
    try {
      status = await fetchPhotoMapStatus();
      error = '';
    } catch {
      error = '照片位置信息加载失败';
    }
  }

  async function toggle(key: PhotoLocationSetting) {
    if (!status || saving) return;
    const value = !status[key];
    saving = key;
    error = '';
    status = { ...status, [key]: value };
    try {
      await savePhotoLocationSetting(key, value);
    } catch {
      status = { ...status, [key]: !value };
      error = '设置保存失败';
    } finally {
      saving = null;
    }
  }

  async function scan() {
    starting = true;
    error = '';
    try {
      await scanPhotoLocations();
      await load();
    } catch {
      error = '无法开始识别';
    } finally {
      starting = false;
    }
  }

  onMount(() => {
    void load();
    const timer = setInterval(() => {
      // 保存过程中返回的轮询结果会把开关弹回去。
      if (status?.running && !saving && !document.hidden) void load();
    }, POLL_MS);
    return () => clearInterval(timer);
  });
</script>

<div
  id="photo-locations"
  class="animate-fade-in mt-6 scroll-mt-16 rounded-xl border border-border/50 bg-card p-6 shadow-sm"
>
  <div class="mb-1 flex items-center justify-between gap-3">
    <h2 class="text-lg font-semibold text-foreground">照片位置与打卡</h2>
    <a href={resolve('/map')} class="text-sm whitespace-nowrap text-primary hover:underline">
      地图 →
    </a>
  </div>
  <p class="text-sm text-muted-foreground">上传照片时，Diarum 会自动从原图中读取拍摄位置。</p>

  {#if error}
    <div
      class="mt-4 rounded-lg bg-rose-500/10 p-3 text-sm text-rose-600 dark:text-rose-400"
      role="alert"
    >
      {error}
    </div>
  {/if}

  <div class="mt-2 divide-y divide-border/50">
    {#each SWITCHES as item (item.key)}
      <div class="flex items-start justify-between gap-4 py-4">
        <div>
          <div id="photo-{item.key}" class="text-sm font-medium text-foreground">{item.label}</div>
          <div id="photo-{item.key}-desc" class="mt-0.5 text-xs text-muted-foreground">
            {item.desc}
          </div>
        </div>
        <button
          type="button"
          role="switch"
          aria-checked={!!status?.[item.key]}
          aria-labelledby="photo-{item.key}"
          aria-describedby="photo-{item.key}-desc"
          disabled={!status || !!saving}
          onclick={() => toggle(item.key)}
          class="relative mt-0.5 h-6 w-10 flex-shrink-0 rounded-full transition-colors focus-visible:ring-2 focus-visible:ring-primary/50 focus-visible:outline-none {status?.[
            item.key
          ]
            ? 'bg-primary'
            : 'bg-muted-foreground/30'} {status ? '' : 'opacity-50'}"
        >
          <span
            class="absolute top-0.5 left-0.5 h-5 w-5 rounded-full bg-white shadow transition-transform {status?.[
              item.key
            ]
              ? 'translate-x-4'
              : ''}"
          ></span>
        </button>
      </div>
    {/each}
  </div>

  <div class="rounded-xl bg-muted/40 p-3 sm:p-4">
    <dl class="grid grid-cols-2 gap-3 sm:grid-cols-4">
      {#each ['located', 'none', 'pending', 'failed'] as const as key (key)}
        <div>
          <dd class="text-xl font-semibold text-foreground tabular-nums">
            {status ? status[key].toLocaleString() : '–'}
          </dd>
          <dt class="text-xs text-muted-foreground">
            {key === 'located'
              ? '有位置信息'
              : key === 'none'
                ? '没有位置信息'
                : key === 'pending'
                  ? '等待识别'
                  : '读取失败'}
          </dt>
        </div>
      {/each}
    </dl>
    <div class="mt-4 flex flex-wrap items-center gap-3">
      <button
        type="button"
        class="flex items-center gap-2 rounded-lg border border-border/60 bg-background px-4 py-2 text-sm transition-colors hover:bg-background/80 disabled:opacity-50"
        onclick={scan}
        disabled={busy || waiting === 0}
      >
        {#if busy}
          <span
            class="h-4 w-4 animate-spin rounded-full border-2 border-muted-foreground/30 border-t-primary"
          ></span>
        {/if}
        立即扫描
      </button>
      {#if status}
        <span class="text-xs text-muted-foreground" role="status">
          {#if status.running}
            正在扫描… {status.total - status.pending}/{status.total}
          {:else if waiting}
            {waiting} 张照片待识别
          {:else}
            所有照片都已识别
          {/if}
        </span>
      {/if}
    </div>
  </div>
</div>
