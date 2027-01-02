<script lang="ts">
  import { onMount, untrack } from 'svelte';
  import { slide } from 'svelte/transition';
  import {
    createCheckin,
    lookupPlace,
    updateCheckin,
    type Checkin,
    type CheckinInput,
    type CheckinPoint
  } from '#lib/api/checkins.js';
  import { formatCoordinates, formatTaken } from '#lib/components/map/photos.js';
  import { formatDate, getToday } from '#lib/utils/date.js';
  import { currentPosition, LocateError } from '#lib/utils/geolocation.js';
  import LocationPicker from './LocationPicker.svelte';

  type EditableCheckin = Pick<Checkin, 'id' | 'lat' | 'lng' | 'time' | 'name' | 'address' | 'note'>;

  /** 打卡：在当前位置打卡，或在地图上选一个地点。 */
  let {
    checkin = null,
    date = '',
    view = null,
    onclose,
    onsaved
  }: {
    /** 要编辑的打卡；为空表示新建。 */
    checkin?: EditableCheckin | null;
    /** 新建打卡所属的日记日；为空表示今天。 */
    date?: string;
    /** 定位成功前地图打开的位置。 */
    view?: { lat: number; lng: number; zoom: number } | null;
    onclose: () => void;
    onsaved?: (saved: CheckinPoint) => void;
  } = $props();

  const seed = untrack(() => checkin);
  const opened = getToday();
  const day = untrack(() => date) || opened;
  const opening = seed
    ? { lat: seed.lat, lng: seed.lng, zoom: 16 }
    : (untrack(() => view) ?? { lat: 32, lng: 108, zoom: 4 });

  let picker: LocationPicker | undefined = $state();
  let place = $state.raw<{ lat: number; lng: number } | null>(
    seed ? { lat: seed.lat, lng: seed.lng } : null
  );
  let accuracy = $state<number | null>(null);
  let locating = $state(false);
  let locateError = $state('');
  let request = 0;

  let name = $state(seed?.name ?? '');
  let note = $state(seed?.note ?? '');
  let address = $state(seed?.address ?? '');
  /** 自动填入的名称；用户手写过的就不动它。 */
  let suggested = '';
  let lookup: Promise<void> | undefined;
  let lookups = 0;
  let lookupTimer: ReturnType<typeof setTimeout> | undefined;
  let advanced = $state(false);
  /** 手动选择的时间，"2024-05-01T10:20"；为空使用默认时间。 */
  let time = $state('');
  let saving = $state(false);
  let error = $state('');

  /** 未手动选择时使用的时间：此刻，落在日记所属的日期。 */
  function defaultTime(): string {
    if (seed) return seed.time;
    const now = new Date();
    const clock = [now.getHours(), now.getMinutes(), now.getSeconds()]
      .map((part) => String(part).padStart(2, '0'))
      .join(':');
    // 页面可能一直开着过了午夜。
    return `${date && date !== opened ? date : formatDate(now)} ${clock}`;
  }
  const inputTime = (value: string) => value.replace(' ', 'T').slice(0, 16);

  const timeLabel = $derived.by(() => {
    if (time) return formatTaken(time);
    return seed || day !== opened ? formatTaken(defaultTime()) : '现在';
  });
  const status = $derived.by(() => {
    if (locating) return '定位中…';
    if (locateError) {
      switch (locateError as 'insecure' | 'unsupported' | 'denied' | 'unavailable') {
        case 'insecure':
          return '只能通过 HTTPS（或 localhost）获取位置';
        case 'unsupported':
          return '此浏览器不支持定位';
        case 'denied':
          return '定位权限被拒绝';
        default:
          return '无法获取当前位置';
      }
    }
    if (!place) return '在地图上选择地点，或使用当前位置';
    if (accuracy !== null) return `已定位（误差约 ${Math.max(1, Math.round(accuracy))} 米）`;
    return seed && place.lat === seed.lat && place.lng === seed.lng
      ? '在地图上选择地点，或使用当前位置'
      : '已选择位置';
  });

  /** 查询所选地点的名称。 */
  function describe({ lat, lng }: { lat: number; lng: number }, fillName = true) {
    const current = ++lookups;
    clearTimeout(lookupTimer);
    address = '';
    if (fillName && name === suggested) name = suggested = '';
    // 地图可能还在移向目标地点的路上。
    lookup = new Promise<void>((resolve) => (lookupTimer = setTimeout(resolve, 400))).then(
      async () => {
        const found = await lookupPlace(lat, lng).catch(() => null);
        if (!found || current !== lookups) return;
        address = found.address;
        if (fillName && !name) name = suggested = [...found.name].slice(0, 100).join('');
      }
    );
  }

  async function locate() {
    const current = ++request;
    locating = true;
    locateError = '';
    try {
      const position = await currentPosition();
      if (current !== request) return;
      place = { lat: position.lat, lng: position.lng };
      accuracy = position.accuracy;
      describe(place);
      picker?.moveTo(place, position.accuracy > 1000 ? 13 : 16);
    } catch (reason) {
      if (current === request) {
        locateError = reason instanceof LocateError ? reason.reason : 'unavailable';
      }
    } finally {
      if (current === request) locating = false;
    }
  }

  function pick(next: { lat: number; lng: number }) {
    // 手动选点优先于还在路上的定位结果。
    request++;
    locating = false;
    locateError = '';
    accuracy = null;
    place = next;
    describe(next);
  }

  async function save(event: SubmitEvent) {
    event.preventDefault();
    if (!place || saving) return;
    saving = true;
    error = '';
    try {
      // 地址是锦上添花，不值得久等。
      if (!address && lookup) {
        await Promise.race([lookup, new Promise((resolve) => setTimeout(resolve, 3000))]);
      }
      const spot = { ...place, name: name.trim(), address: [...address].slice(0, 500).join('') };
      const input: CheckinInput = { ...spot, time: time || defaultTime(), note: note.trim() };
      onsaved?.(seed ? await updateCheckin(seed.id, input) : await createCheckin(input));
    } catch (reason) {
      error = `保存失败${reason instanceof Error && reason.message ? `: ${reason.message}` : ''}`;
    } finally {
      saving = false;
    }
  }

  /** 打开弹层的页面可能带 transform，会把 fixed 定位困住，所以挂到 body 下。 */
  function portal(node: HTMLElement) {
    document.body.append(node);
    return { destroy: () => node.remove() };
  }

  function handleKeydown(event: KeyboardEvent) {
    if (event.key === 'Escape') onclose();
  }

  onMount(() => {
    // 补记以前的日子时，当前所在位置意义不大。
    if (!seed && day === opened) void locate();
    // 早期记录的打卡没有地址，补查一次。
    if (seed && !seed.address) describe(seed, false);
    return () => {
      request++;
      lookups++;
      clearTimeout(lookupTimer);
    };
  });
</script>

<svelte:window onkeydown={handleKeydown} />

<div use:portal>
  <div
    class="fixed inset-0 z-[170] flex items-end justify-center bg-black/45 sm:items-center"
    role="presentation"
    onclick={(event) => {
      if (event.target === event.currentTarget) onclose();
    }}
  >
    <div
      class="flex max-h-[90dvh] w-full max-w-md flex-col overflow-hidden rounded-t-2xl border border-border/70 bg-card shadow-2xl sm:rounded-2xl"
      role="dialog"
      aria-modal="true"
      aria-label={seed ? '编辑打卡' : '添加打卡'}
    >
      <header class="flex items-center justify-between border-b border-border/50 px-4 py-3">
        <h2 class="text-sm font-semibold text-foreground">{seed ? '编辑打卡' : '添加打卡'}</h2>
        <button
          type="button"
          class="flex h-8 w-8 items-center justify-center rounded-full bg-muted text-muted-foreground transition-colors hover:bg-muted/80"
          aria-label="关闭"
          onclick={onclose}
        >
          <svg
            class="h-4 w-4"
            viewBox="0 0 24 24"
            fill="none"
            stroke="currentColor"
            stroke-width="2.2"
          >
            <path stroke-linecap="round" d="M6 6l12 12M18 6L6 18" />
          </svg>
        </button>
      </header>

      <form id="checkin-form" class="flex-1 space-y-3 overflow-y-auto p-4" onsubmit={save}>
        <div class="relative h-[min(280px,36dvh)] overflow-hidden rounded-2xl border border-border">
          <LocationPicker
            bind:this={picker}
            view={opening}
            placed={!!place && !locating}
            onpick={pick}
          />
          <button
            type="button"
            class="absolute right-2.5 bottom-2.5 z-[2] inline-flex h-9 items-center gap-1.5 rounded-full border border-border/60 bg-card/95 px-3.5 text-[13px] font-semibold text-foreground shadow-md transition-colors hover:bg-card disabled:opacity-60"
            disabled={locating}
            onclick={locate}
          >
            {#if locating}
              <span
                class="h-4 w-4 animate-spin rounded-full border-2 border-muted-foreground/30 border-t-primary"
              ></span>
            {:else}
              <svg
                class="h-4 w-4 text-primary"
                viewBox="0 0 24 24"
                fill="none"
                stroke="currentColor"
                stroke-width="2"
              >
                <circle cx="12" cy="12" r="6" />
                <circle cx="12" cy="12" r="1.5" fill="currentColor" />
                <path stroke-linecap="round" d="M12 2.5V6M12 18v3.5M2.5 12H6M18 12h3.5" />
              </svg>
            {/if}
            定位
          </button>
        </div>

        <p
          class="flex flex-wrap justify-between gap-x-3 gap-y-0.5 px-0.5 text-xs"
          class:text-destructive={!!locateError}
          class:text-muted-foreground={!locateError}
          role="status"
        >
          <span>{status}</span>
          {#if place && !locating}
            <span class="tabular-nums">{formatCoordinates(place.lat, place.lng)}</span>
          {/if}
        </p>
        {#if place && address}
          <p class="px-0.5 text-[13px] leading-relaxed break-words text-foreground">{address}</p>
        {/if}

        <input
          class="w-full rounded-xl border border-input bg-background px-3 py-2 text-base text-foreground placeholder:text-muted-foreground/60 focus:ring-2 focus:ring-ring/40 focus:outline-none sm:text-sm"
          bind:value={name}
          maxlength="100"
          aria-label="地点名称"
          placeholder="地点名称（如：咖啡馆）"
        />
        <textarea
          class="w-full resize-none rounded-xl border border-input bg-background px-3 py-2 text-base text-foreground placeholder:text-muted-foreground/60 focus:ring-2 focus:ring-ring/40 focus:outline-none sm:text-sm"
          rows="2"
          bind:value={note}
          maxlength="2000"
          aria-label="备注"
          placeholder="备注（可选）"></textarea>

        <div>
          <button
            type="button"
            class="flex min-h-8 w-full items-center gap-1.5 text-[13px] text-muted-foreground"
            aria-expanded={advanced}
            onclick={() => (advanced = !advanced)}
          >
            <svg
              class="h-3.5 w-3.5 transition-transform duration-150 {advanced ? 'rotate-90' : ''}"
              viewBox="0 0 24 24"
              fill="none"
              stroke="currentColor"
              stroke-width="2.4"
            >
              <path stroke-linecap="round" stroke-linejoin="round" d="M9 6l6 6-6 6" />
            </svg>
            更多选项
            <span class="ml-auto text-xs">{timeLabel}</span>
          </button>
          {#if advanced}
            <div class="pt-2" transition:slide={{ duration: 160 }}>
              <div class="mb-1.5 flex items-center justify-between text-xs text-muted-foreground">
                <label for="checkin-time">时间</label>
                {#if time}
                  <button type="button" class="underline" onclick={() => (time = '')}>
                    恢复默认
                  </button>
                {/if}
              </div>
              <input
                id="checkin-time"
                type="datetime-local"
                class="w-full rounded-xl border border-input bg-background px-3 py-2 text-base text-foreground focus:ring-2 focus:ring-ring/40 focus:outline-none sm:text-sm"
                value={time || inputTime(defaultTime())}
                oninput={(event) => (time = event.currentTarget.value)}
              />
            </div>
          {/if}
        </div>

        {#if error}
          <p class="text-destructive text-xs break-words" role="alert">{error}</p>
        {/if}
      </form>

      <footer class="border-t border-border/50 p-4 pt-3">
        <button
          type="submit"
          form="checkin-form"
          class="h-11 w-full rounded-xl bg-primary text-[15px] font-semibold text-primary-foreground transition-opacity disabled:opacity-45"
          disabled={!place || locating || saving}
        >
          {saving ? '保存中…' : seed ? '保存' : '打卡'}
        </button>
      </footer>
    </div>
  </div>
</div>
