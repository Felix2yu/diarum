<script lang="ts">
  import { onMount, untrack } from 'svelte';
  import type * as Leaflet from 'leaflet';
  import 'leaflet/dist/leaflet.css';
  import {
    baseMap,
    gcj02ToWgs84,
    wgs84ToGcj02,
    type BaseMapId
  } from '#lib/components/map/tiles.js';

  /**
   * 图钉固定在屏幕中央、地图在下方移动：手指和鼠标都容易对准。
   * 点击地图某处会把该点移到图钉下方。
   */
  let {
    view,
    placed,
    onpick
  }: {
    /** 打开时的地图视野（WGS84）。 */
    view: { lat: number; lng: number; zoom: number };
    /** 图钉是否已经代表一个选中的地点。 */
    placed: boolean;
    onpick: (place: { lat: number; lng: number }) => void;
  } = $props();

  const BASE_KEY = 'photoMapBase';
  const MAX_ZOOM = 18;

  function storedBase(): BaseMapId {
    try {
      return localStorage.getItem(BASE_KEY) === 'amap' ? 'amap' : 'osm';
    } catch {
      return 'osm';
    }
  }

  let container: HTMLDivElement;
  let L: typeof Leaflet | undefined;
  let map: Leaflet.Map | undefined = $state.raw();
  let tiles: Leaflet.TileLayer | undefined;
  let base = $state<BaseMapId>(storedBase());
  let moving = $state(false);
  // 用户移动过地图之前，中心点还代表不了什么，浏览器定位来的位置也不该被取整到像素。
  let picking = false;
  /** 图钉下方的地点，无论底图用哪种坐标系，始终是 WGS84。 */
  const initial = untrack(() => view);
  let center = { lat: initial.lat, lng: initial.lng };
  let pendingZoom = initial.zoom;

  function place(point: { lat: number; lng: number }): [number, number] {
    return baseMap(base).gcj02 ? wgs84ToGcj02(point.lat, point.lng) : [point.lat, point.lng];
  }

  /** 把某个地点放到图钉下方，且不回传 onpick。 */
  export function moveTo(next: { lat: number; lng: number }, zoom = 16) {
    picking = false;
    center = { lat: next.lat, lng: next.lng };
    if (map) map.setView(place(next), Math.max(zoom, map.getZoom()));
    else pendingZoom = zoom;
  }

  onMount(() => {
    let gone = false;
    let observer: ResizeObserver | undefined;
    void import('leaflet').then((module) => {
      if (gone) return;
      L = (module as unknown as { default?: typeof Leaflet }).default ?? module;
      const created = L.map(container, {
        zoomControl: false,
        attributionControl: false,
        minZoom: 2,
        maxZoom: MAX_ZOOM,
        worldCopyJump: true,
        // 缩放不能把地点从图钉下移走。
        scrollWheelZoom: 'center',
        touchZoom: 'center',
        doubleClickZoom: false
      });
      L.control.attribution({ position: 'bottomleft', prefix: false }).addTo(created);
      created.setView(place(center), Math.max(view.zoom, pendingZoom), { animate: false });
      created.on('dragstart', () => {
        picking = true;
        moving = true;
      });
      created.on('click', (event) => {
        picking = true;
        created.panTo(event.latlng);
      });
      created.on('moveend', () => {
        moving = false;
        if (!picking) return;
        const { lat, lng } = created.getCenter().wrap();
        const [wLat, wLng] = baseMap(base).gcj02 ? gcj02ToWgs84(lat, lng) : [lat, lng];
        center = { lat: wLat, lng: wLng };
        onpick(center);
      });
      container.addEventListener(
        'keydown',
        (event) => {
          if (event.key.startsWith('Arrow')) picking = true;
        },
        true
      );
      observer = new ResizeObserver(() => created.invalidateSize({ pan: false }));
      observer.observe(container);
      map = created;
    });
    return () => {
      gone = true;
      observer?.disconnect();
      map?.remove();
      map = undefined;
    };
  });

  // 底图切换：保持同一地点在图钉下，坐标系不同时 place() 会换算中心点。
  $effect(() => {
    if (!map) return;
    const wasPicking = picking;
    picking = false;
    map.setView(place(center), map.getZoom(), { animate: false });
    picking = wasPicking;
  });

  // 底图瓦片；OSM 加载失败时自动切到高德。
  $effect(() => {
    if (!map || !L) return;
    const current = base;
    const source = baseMap(current);
    let loaded = false;
    let errors = 0;
    const layer = L.tileLayer(source.url, {
      subdomains: source.subdomains,
      maxZoom: MAX_ZOOM,
      maxNativeZoom: source.maxZoom,
      attribution: source.attribution
    });
    layer.on('tileload', () => {
      loaded = true;
    });
    layer.on('tileerror', () => {
      if (!loaded && ++errors >= 4 && current === 'osm') base = 'amap';
    });
    layer.addTo(map);
    tiles?.remove();
    tiles = layer;
    return () => {
      layer.remove();
      if (tiles === layer) tiles = undefined;
    };
  });
</script>

<div class="picker">
  <div bind:this={container} class="map" role="application" aria-label="在地图上选择地点"></div>
  <div class="pin" class:placed class:moving aria-hidden="true">
    <span class="drop">
      <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="3">
        <path stroke-linecap="round" stroke-linejoin="round" d="M6 12.5l4 4 8-9" />
      </svg>
    </span>
    <span class="shadow"></span>
  </div>
  <div class="zoom">
    <button type="button" aria-label="放大" onclick={() => map?.zoomIn()}>+</button>
    <button type="button" aria-label="缩小" onclick={() => map?.zoomOut()}>−</button>
  </div>
</div>

<style>
  .picker {
    position: relative;
    height: 100%;
    overflow: hidden;
    isolation: isolate;
  }

  .map {
    position: absolute;
    inset: 0;
    z-index: 0;
    background: hsl(var(--muted));
    font-family: inherit;
    -webkit-tap-highlight-color: transparent;
  }

  .map :global(.leaflet-tile-pane) {
    filter: saturate(0.72) brightness(1.03);
  }

  .map :global(img.leaflet-tile) {
    width: 257px !important;
    height: 257px !important;
    mix-blend-mode: normal !important;
  }

  :global(.dark) .map :global(.leaflet-tile-pane) {
    filter: invert(1) hue-rotate(180deg) brightness(0.95) contrast(0.88) saturate(0.7);
  }

  .map :global(.leaflet-control-attribution) {
    margin: 6px;
    padding: 1px 6px;
    border-radius: 6px;
    background: hsl(var(--card) / 0.7);
    color: hsl(var(--muted-foreground));
    font-size: 10px;
    line-height: 1.5;
  }

  .map :global(.leaflet-control-attribution a) {
    color: inherit;
  }

  .pin {
    position: absolute;
    top: 50%;
    left: 50%;
    z-index: 1;
    pointer-events: none;
    color: #fff;
  }

  .drop {
    position: absolute;
    bottom: 8px;
    left: -21px;
    display: flex;
    align-items: center;
    justify-content: center;
    width: 42px;
    height: 42px;
    border: 3px solid #fff;
    border-radius: 50% 50% 4px 50%;
    background: hsl(30 10% 55%);
    transform: rotate(45deg);
    box-shadow: 4px 4px 12px rgb(0 0 0 / 0.28);
    transition:
      bottom 0.18s cubic-bezier(0.3, 1.4, 0.5, 1),
      background-color 0.2s ease;
  }

  .placed .drop {
    background: hsl(20 74% 53%);
  }

  .moving .drop {
    bottom: 18px;
  }

  .drop svg {
    width: 21px;
    height: 21px;
    transform: rotate(-45deg);
  }

  .shadow {
    position: absolute;
    top: -3px;
    left: -5px;
    width: 10px;
    height: 6px;
    border-radius: 50%;
    background: rgb(0 0 0 / 0.35);
  }

  .zoom {
    position: absolute;
    top: 10px;
    right: 10px;
    z-index: 1;
    display: flex;
    flex-direction: column;
    overflow: hidden;
    border-radius: 10px;
    background: hsl(var(--card) / 0.94);
    box-shadow: 0 2px 8px rgb(0 0 0 / 0.16);
  }

  .zoom button {
    width: 34px;
    height: 34px;
    color: hsl(var(--foreground));
    font-size: 18px;
    line-height: 1;
  }

  .zoom button + button {
    border-top: 1px solid hsl(var(--border) / 0.6);
  }
</style>
