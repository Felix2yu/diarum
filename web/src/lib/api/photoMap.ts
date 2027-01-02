import { pb } from './client';

export interface PhotoPoint {
  id: string;
  file: string;
  name: string;
  /** The clip of a live photo. */
  live?: string;
  /** WGS84 degrees. */
  lat: number;
  lng: number;
  /** The photo's day on the library timeline; '' until an entry uses it. */
  date: string;
  /** The camera's local time ("2024-05-01 10:20:30"); '' when unknown. */
  taken: string;
  /** Upload time (UTC). */
  created: string;
  /** Days (YYYY-MM-DD) of the entries the photo is linked to. */
  diaries: string[];
}

export interface PhotoMapStatus {
  /** Photos that can carry a location at all. */
  total: number;
  located: number;
  /** Read, but without a location. */
  none: number;
  /** Could not be read; tried again later. */
  failed: number;
  /** Not read yet. */
  pending: number;
  running: boolean;
  /** 设置：后台扫描照片位置；带定位的照片计入打卡。 */
  auto_scan: boolean;
  checkins: boolean;
}

/** 状态中各开关对应的设置项。 */
const SETTING_KEYS = { auto_scan: 'media.auto_locate', checkins: 'checkins.from_photos' } as const;

export type PhotoLocationSetting = keyof typeof SETTING_KEYS;

async function request<T>(path = '', init: RequestInit = {}): Promise<T> {
  const response = await fetch(`/api/v1/media/map${path}`, {
    ...init,
    headers: { Authorization: `Bearer ${pb.authStore.token}` }
  });
  const result = await response.json().catch(() => ({}));
  if (!response.ok) throw new Error(result?.message || `Request failed (${response.status})`);
  return result as T;
}

/** Every located photo, newest first, and how far the location scan is. */
export function fetchPhotoMap(): Promise<{ points: PhotoPoint[]; status: PhotoMapStatus }> {
  return request();
}

export function fetchPhotoMapStatus(): Promise<PhotoMapStatus> {
  return request('/status');
}

/** Reads outstanding photos now, unreadable ones included. */
export function scanPhotoLocations(): Promise<{ success: boolean }> {
  return request('/scan', { method: 'POST' });
}

/** 保存照片位置相关的开关设置。 */
export async function savePhotoLocationSetting(
  setting: PhotoLocationSetting,
  value: boolean
): Promise<void> {
  const response = await fetch(`/api/v1/settings/${SETTING_KEYS[setting]}`, {
    method: 'PUT',
    headers: {
      Authorization: `Bearer ${pb.authStore.token}`,
      'Content-Type': 'application/json'
    },
    body: JSON.stringify({ value })
  });
  if (!response.ok) throw new Error(`Request failed (${response.status})`);
}
