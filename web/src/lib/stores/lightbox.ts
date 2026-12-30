import { get, writable } from 'svelte/store';

export interface LightboxImage {
  src: string;
  alt?: string;
  /** 日记正文里保存的原始地址，用于按它查询图库详情。 */
  ref?: string;
}

interface LightboxState {
  open: boolean;
  images: LightboxImage[];
  index: number;
  /** 显示每张图片的图库详情面板。 */
  details?: boolean;
  /** 把图片按 ref 从日记正文移除；未提供时详情面板只读。 */
  onRemove?: (ref: string) => void;
}

const initialState: LightboxState = {
  open: false,
  images: [],
  index: 0
};

export const lightbox = writable<LightboxState>(initialState);

/**
 * 打开灯箱。支持单张图片、图片数组或带索引的图片数组。
 * options.details 为 true 时展示图库详情面板。
 */
export function openLightbox(
  input: string | LightboxImage | LightboxImage[],
  index: number = 0,
  options: Pick<LightboxState, 'details' | 'onRemove'> = {}
): void {
  const images: LightboxImage[] =
    typeof input === 'string'
      ? [{ src: input }]
      : Array.isArray(input)
        ? input.filter((image) => Boolean(image?.src))
        : [input];

  if (images.length === 0) return;

  lightbox.set({
    open: true,
    images,
    index: Math.min(Math.max(index, 0), images.length - 1),
    ...options
  });
}

export function closeLightbox(): void {
  lightbox.set(initialState);
}

/**
 * 把图片从灯箱所在的日记正文中移除，并前进到下一张；最后一张移除后关闭。
 */
export function removeFromEntry(ref: string): void {
  const state = get(lightbox);
  if (!state.open || !state.onRemove) return;
  state.onRemove(ref);
  const images = state.images.filter((image) => image.ref !== ref);
  if (images.length === 0) {
    closeLightbox();
    return;
  }
  lightbox.set({
    ...state,
    images,
    index: Math.min(state.index, images.length - 1)
  });
}

export function showLightboxImage(index: number): void {
  const state = get(lightbox);
  if (!state.open || state.images.length === 0) return;
  lightbox.set({
    ...state,
    index: Math.min(Math.max(index, 0), state.images.length - 1)
  });
}

export function showNextLightboxImage(): void {
  const state = get(lightbox);
  if (!state.open || state.images.length <= 1) return;
  lightbox.set({ ...state, index: (state.index + 1) % state.images.length });
}

export function showPrevLightboxImage(): void {
  const state = get(lightbox);
  if (!state.open || state.images.length <= 1) return;
  lightbox.set({
    ...state,
    index: (state.index - 1 + state.images.length) % state.images.length
  });
}

/**
 * 地址去掉访问 token 后的原样形式：正文保存的是无 token 的稳定 URL，
 * 详情查询也按它进行。
 */
function addressOf(raw: string): string {
  if (!raw) return raw;
  try {
    const url = new URL(raw, window.location.href);
    url.searchParams.delete('token');
    if (raw.startsWith('/') && !raw.startsWith('//')) {
      return url.pathname + url.search;
    }
    return url.toString();
  } catch {
    return raw;
  }
}

function imageItem(img: HTMLImageElement): LightboxImage {
  const shown = img.currentSrc || img.src;
  return {
    src: shown,
    ref: addressOf(img.getAttribute('src') || shown),
    alt: img.alt || undefined
  };
}

function videoItem(video: HTMLVideoElement): LightboxImage {
  return {
    src: video.currentSrc || video.src,
    ref: addressOf(video.getAttribute('src') || video.src),
    alt: video.getAttribute('aria-label') || video.title || undefined
  };
}

/**
 * 打开日记正文里的图片（或视频），带上图库详情面板；正文中的其他图片
 * 可以通过上一张/下一张浏览。onRemove 提供时，面板可以把它从正文移除。
 */
export function openMediaDetails(
  target: HTMLImageElement | HTMLVideoElement,
  scope: ParentNode,
  onRemove?: (ref: string) => void
): void {
  const media = Array.from(
    scope.querySelectorAll<HTMLImageElement | HTMLVideoElement>('img, video')
  ).filter(
    (el) =>
      el === target ||
      (!!el.getAttribute('src') &&
        !el.closest('[data-lightbox-ignore]') &&
        el.dataset.uploading !== 'true')
  );
  if (media.length === 0) return;
  openLightbox(
    media.map((el) => (el instanceof HTMLVideoElement ? videoItem(el) : imageItem(el))),
    Math.max(0, media.indexOf(target)),
    { details: true, onRemove }
  );
}
