import { pb, type Media, type Diary } from './client';

export interface MediaWithDiary extends Media {
  expand?: {
    diary?: Diary[];
  };
  /** 拍摄位置（WGS84）与相机本地时间，仅媒体库时间线返回。 */
  location?: { lat: number; lng: number; taken: string };
}

/** 图库时间线条目类型：media 为存储图片，external 为外链图片。 */
export type GalleryKind = 'media' | 'external';

/**
 * GET /api/v1/media/lookup 的响应：按图片在日记正文中的地址返回图库视角
 * 的详情。存储图片带关联日记与拍摄位置；外链图片带 url、名称与引用它的
 * 日记（日记还没保存时为空）。
 */
export interface MediaLookup extends Media {
  expand?: {
    diary?: Diary[];
  };
  location?: { lat: number; lng: number; taken: string };
  kind: GalleryKind;
  /** 存储在 Diarum 的图片可移入回收站；外链图片只能从正文移除。 */
  managed: boolean;
  /** 外链图片在正文中的原始地址。 */
  url?: string;
  /** 外链图片最早被日记引用的当天（"2006-01-02 00:00:00.000Z"）。 */
  date?: string;
}

export async function getAllMedia(
  page: number = 1,
  perPage: number = 50
): Promise<{
  items: MediaWithDiary[];
  totalPages: number;
  totalItems: number;
}> {
  try {
    const response = await fetch(`/api/v1/media?page=${page}&perPage=${perPage}`, {
      headers: { Authorization: `Bearer ${pb.authStore.token}` }
    });
    if (!response.ok) return { items: [], totalPages: 0, totalItems: 0 };
    const result = await response.json();
    return {
      items: result.items || [],
      totalPages: result.totalPages || 0,
      totalItems: result.totalItems || 0
    };
  } catch (error) {
    console.error('Error fetching media:', error);
    return { items: [], totalPages: 0, totalItems: 0 };
  }
}

export async function deleteMediaById(id: string): Promise<boolean> {
  try {
    const response = await fetch(`/api/v1/media/${encodeURIComponent(id)}`, {
      method: 'DELETE',
      headers: { Authorization: `Bearer ${pb.authStore.token}` }
    });
    return response.ok;
  } catch (error) {
    console.error('Error deleting media:', error);
    return false;
  }
}

/**
 * 图库对日记正文中某张图片的详情；图库没有它（例如已移入回收站）时返回
 * null，请求失败或被中止时抛错。
 */
export async function lookupMedia(url: string, signal?: AbortSignal): Promise<MediaLookup | null> {
  const response = await fetch(`/api/v1/media/lookup?url=${encodeURIComponent(url)}`, {
    headers: { Authorization: `Bearer ${pb.authStore.token}` },
    signal
  });
  if (response.status === 404) return null;
  if (!response.ok) throw new Error(`Request failed (${response.status})`);
  return await response.json();
}

export async function getTrashMedia(
  page: number = 1,
  perPage: number = 50
): Promise<{
  items: MediaWithDiary[];
  totalPages: number;
  totalItems: number;
}> {
  try {
    const response = await fetch(`/api/v1/media/trash?page=${page}&perPage=${perPage}`, {
      headers: { Authorization: `Bearer ${pb.authStore.token}` }
    });
    if (!response.ok) return { items: [], totalPages: 0, totalItems: 0 };
    const result = await response.json();
    return {
      items: result.items || [],
      totalPages: result.totalPages || 0,
      totalItems: result.totalItems || 0
    };
  } catch (error) {
    console.error('Error fetching trashed media:', error);
    return { items: [], totalPages: 0, totalItems: 0 };
  }
}

export async function getUnreferencedMedia(
  page: number = 1,
  perPage: number = 50
): Promise<{
  items: MediaWithDiary[];
  totalPages: number;
  totalItems: number;
}> {
  try {
    const response = await fetch(`/api/v1/media/unreferenced?page=${page}&perPage=${perPage}`, {
      headers: { Authorization: `Bearer ${pb.authStore.token}` }
    });
    if (!response.ok) return { items: [], totalPages: 0, totalItems: 0 };
    const result = await response.json();
    return {
      items: result.items || [],
      totalPages: result.totalPages || 0,
      totalItems: result.totalItems || 0
    };
  } catch (error) {
    console.error('Error fetching unreferenced media:', error);
    return { items: [], totalPages: 0, totalItems: 0 };
  }
}

/**
 * 把全部未被日记正文引用的媒体一次性移入回收站。
 */
export async function trashAllUnreferencedMedia(): Promise<{ deleted: number } | null> {
  try {
    const response = await fetch('/api/v1/media/unreferenced', {
      method: 'DELETE',
      headers: { Authorization: `Bearer ${pb.authStore.token}` }
    });
    if (!response.ok) return null;
    return await response.json();
  } catch (error) {
    console.error('Error trashing unreferenced media:', error);
    return null;
  }
}

export async function restoreMediaById(id: string): Promise<boolean> {
  try {
    const response = await fetch(`/api/v1/media/${encodeURIComponent(id)}/restore`, {
      method: 'POST',
      headers: { Authorization: `Bearer ${pb.authStore.token}` }
    });
    return response.ok;
  } catch (error) {
    console.error('Error restoring media:', error);
    return false;
  }
}

export async function permanentlyDeleteMediaById(id: string): Promise<boolean> {
  try {
    const response = await fetch(`/api/v1/media/${encodeURIComponent(id)}/permanent`, {
      method: 'DELETE',
      headers: { Authorization: `Bearer ${pb.authStore.token}` }
    });
    return response.ok;
  } catch (error) {
    console.error('Error permanently deleting media:', error);
    return false;
  }
}

export async function emptyMediaTrash(): Promise<{ deleted: number; failed: number } | null> {
  try {
    const response = await fetch('/api/v1/media/trash', {
      method: 'DELETE',
      headers: { Authorization: `Bearer ${pb.authStore.token}` }
    });
    if (!response.ok) return null;
    return await response.json();
  } catch (error) {
    console.error('Error emptying media trash:', error);
    return null;
  }
}

export function getMediaFileUrl(media: Media, thumb?: string): string {
  if (!media.id || !media.file) return '';
  const url = `/api/v1/files/media/${encodeURIComponent(media.id)}/${encodeURIComponent(media.file)}`;
  return thumb ? `${url}?thumb=${encodeURIComponent(thumb)}` : url;
}

/**
 * 用于 <img> 等无法携带 Authorization header 的场景。
 * 仅在展示时拼接 token，不写入日记正文。
 */
export function getMediaDisplayUrl(media: Media, thumb?: string): string {
  const url = getMediaFileUrl(media, thumb);
  if (!url) return '';
  const token = pb.authStore.token;
  if (!token) return url;
  return `${url}${url.includes('?') ? '&' : '?'}token=${encodeURIComponent(token)}`;
}
