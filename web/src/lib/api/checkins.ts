import { pb } from './client';
import { writable } from 'svelte/store';
import type { PhotoPoint } from './photoMap';

/** 用户手工记录的一个打卡地点。 */
export interface Checkin {
  id: string;
  /** WGS84 坐标（度）。 */
  lat: number;
  lng: number;
  /** 当地钟面时间（"2024-05-01 10:20:30"）；照片未知时间时为空。 */
  time: string;
  /** 所属日期（YYYY-MM-DD）。 */
  date: string;
  name: string;
  /** 地图服务返回的地点名称；未知时为空。 */
  address: string;
  note: string;
  created: string;
  updated: string;
}

/** 任意打卡点：手工记录，或带定位的照片。 */
export interface CheckinPoint extends Checkin {
  source: 'manual' | 'photo';
  photo?: PhotoPoint;
}

export interface CheckinInput {
  lat: number;
  lng: number;
  /** 当地钟面时间；省略时已有打卡保留原时间。 */
  time?: string;
  name: string;
  address: string;
  note: string;
}

/** 每次打卡变更后自增，供列表刷新。 */
export const checkinsRevision = writable(0);

async function request<T>(path = '', method = 'GET', body?: unknown): Promise<T> {
  const response = await fetch(`/api/v1/checkins${path}`, {
    method,
    headers: {
      Authorization: `Bearer ${pb.authStore.token}`,
      ...(body ? { 'Content-Type': 'application/json' } : {})
    },
    body: body ? JSON.stringify(body) : undefined
  });
  if (response.status === 204) return undefined as T;
  const result = await response.json().catch(() => ({}));
  if (!response.ok) throw new Error(result?.message || `Request failed (${response.status})`);
  return result as T;
}

/** 打卡与带定位的照片，最新在前；传 day 时只取那一天。 */
export async function listCheckins(day = ''): Promise<CheckinPoint[]> {
  const query = day ? `?start=${day}&end=${day}` : '';
  return (await request<{ checkins: CheckinPoint[] }>(query)).checkins;
}

/** 查询坐标处的地点名称；无人知晓时两个字段都为空。 */
export function lookupPlace(lat: number, lng: number): Promise<{ name: string; address: string }> {
  const lang = typeof navigator !== 'undefined' ? navigator.language || 'zh-CN' : 'zh-CN';
  return request('/place', 'POST', { lat, lng, lang });
}

export async function createCheckin(input: CheckinInput): Promise<CheckinPoint> {
  const saved = await request<CheckinPoint>('', 'POST', input);
  checkinsRevision.update((revision) => revision + 1);
  return saved;
}

export async function updateCheckin(id: string, input: CheckinInput): Promise<CheckinPoint> {
  const saved = await request<CheckinPoint>(`/${encodeURIComponent(id)}`, 'PUT', input);
  checkinsRevision.update((revision) => revision + 1);
  return saved;
}

export async function deleteCheckin(id: string): Promise<void> {
  await request<void>(`/${encodeURIComponent(id)}`, 'DELETE');
  checkinsRevision.update((revision) => revision + 1);
}
