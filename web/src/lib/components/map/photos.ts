import type { CheckinPoint } from '#lib/api/checkins.js';
import type { PhotoPoint } from '#lib/api/photoMap.js';
import { getMediaDisplayUrl } from '#lib/api/media.js';
import { formatDate } from '#lib/utils/date.js';

/** 手工记录的打卡，可直接显示在地图上。 */
export interface MapCheckin {
  kind: 'checkin';
  id: string;
  lat: number;
  lng: number;
  day: string;
  /** 当地钟面时间（"2024-05-01 10:20:30"）。 */
  time: string;
  name: string;
  address: string;
  note: string;
}

/** 地图上的任意点：带定位的照片同样算一次打卡。 */
export type MapSpot = MapPhoto | MapCheckin;

export function toMapSpot(point: CheckinPoint): MapSpot {
  if (point.photo) return toMapPhoto(point.photo);
  const { id, lat, lng, date, time, name, address, note } = point;
  return { kind: 'checkin', id, lat, lng, day: date, time, name, address, note };
}

/** A located photo, ready to show. */
export interface MapPhoto {
  kind: 'photo';
  id: string;
  lat: number;
  lng: number;
  /**
   * The photo's day: like the media library its entry's, for a photo no
   * entry uses the day it was taken, or uploaded when that is unknown.
   */
  day: string;
  src: string;
  thumb: string;
  title: string;
  taken: string;
  /** Days of the entries it is in. */
  diaries: string[];
}

/** 媒体时间戳以 UTC 存储（"2024-05-01 23:10:00.000Z"），按访问者本地时区取日。 */
function localDay(timestamp: string | undefined): string {
  if (!timestamp) return '';
  const date = new Date(timestamp.replace(' ', 'T'));
  if (Number.isNaN(date.getTime())) return timestamp.slice(0, 10);
  return formatDate(date);
}

export function toMapPhoto(point: PhotoPoint): MapPhoto {
  const media = { ...point, owner: '' };
  const src = getMediaDisplayUrl(media);
  return {
    kind: 'photo',
    id: point.id,
    lat: point.lat,
    lng: point.lng,
    day: point.date || point.taken.slice(0, 10) || localDay(point.created),
    src,
    thumb: getMediaDisplayUrl(media, '300x300') || src,
    title: point.name || point.file,
    taken: point.taken,
    diaries: point.diaries
  };
}

function parseDay(day: string): Date {
  const [year, month, date] = day.split('-').map(Number);
  return new Date(year, month - 1, date);
}

export function formatDay(day: string): string {
  return parseDay(day).toLocaleDateString('zh-CN', {
    year: 'numeric',
    month: 'short',
    day: 'numeric'
  });
}

/** "2024年5月1–3日"，按语言习惯尽量简短。 */
export function formatDayRange(from: string, to: string): string {
  if (from === to) return formatDay(from);
  const format = new Intl.DateTimeFormat('zh-CN', {
    year: 'numeric',
    month: 'short',
    day: 'numeric'
  });
  return format.formatRange(parseDay(from), parseDay(to));
}

/** "2024-05-01 10:20:30" → "10:20" */
export function formatClock(time: string): string {
  return time.slice(11, 16);
}

export function formatTaken(taken: string): string {
  const date = new Date(taken.replace(' ', 'T'));
  if (Number.isNaN(date.getTime())) return taken;
  return date.toLocaleString('zh-CN', {
    year: 'numeric',
    month: 'short',
    day: 'numeric',
    hour: '2-digit',
    minute: '2-digit'
  });
}

/** The first and last day of spots, in any order. */
export function daySpan(photos: { day: string }[]): { from: string; to: string } | null {
  if (photos.length === 0) return null;
  let from = photos[0].day;
  let to = from;
  for (const { day } of photos) {
    if (day < from) from = day;
    if (day > to) to = day;
  }
  return { from, to };
}

/** "31.2304° N, 121.4737° E" */
export function formatCoordinates(lat: number, lng: number): string {
  return `${Math.abs(lat).toFixed(4)}° ${lat < 0 ? 'S' : 'N'}, ${Math.abs(lng).toFixed(4)}° ${lng < 0 ? 'W' : 'E'}`;
}
