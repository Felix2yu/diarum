export type LocateFailure = 'insecure' | 'unsupported' | 'denied' | 'unavailable';

export interface Position {
  /** WGS84 坐标（度）。 */
  lat: number;
  lng: number;
  /** 误差范围（米）。 */
  accuracy: number;
}

export class LocateError extends Error {
  constructor(public reason: LocateFailure) {
    super(reason);
  }
}

function ask(options: PositionOptions): Promise<GeolocationPosition> {
  return new Promise((resolve, reject) =>
    navigator.geolocation.getCurrentPosition(resolve, reject, options)
  );
}

/** 向浏览器询问当前位置；失败时抛出 LocateError。 */
export async function currentPosition(): Promise<Position> {
  // 浏览器只对 HTTPS（或 localhost）页面开放定位。
  if (!window.isSecureContext) throw new LocateError('insecure');
  if (!('geolocation' in navigator)) throw new LocateError('unsupported');
  const denied = (reason: unknown) => (reason as GeolocationPositionError)?.code === 1;
  try {
    const { coords } = await ask({
      enableHighAccuracy: true,
      timeout: 10_000,
      maximumAge: 30_000
    }).catch((reason) => {
      if (denied(reason)) throw reason;
      // 没有 GPS 或在室内时，粗略位置也比没有强。
      return ask({ enableHighAccuracy: false, timeout: 10_000, maximumAge: 300_000 });
    });
    return { lat: coords.latitude, lng: coords.longitude, accuracy: coords.accuracy };
  } catch (reason) {
    throw new LocateError(denied(reason) ? 'denied' : 'unavailable');
  }
}
