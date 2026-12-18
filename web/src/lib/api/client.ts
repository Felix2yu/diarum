import { writable } from 'svelte/store';
import { createHttpClient, type RequestOptions, type ResponseContext } from './http-client';

export interface User {
  id: string;
  email: string;
  username: string;
  created: string;
  updated: string;
}

export interface Diary {
  id?: string;
  date: string;
  content: string;
  mood?: number;
  mood_states?: string[];
  scenarios?: string[];
  weather?: string;
  city?: string;
  temp_min?: number;
  temp_max?: number;
  tags?: string[];
  owner: string;
  created?: string;
  updated?: string;
  /** 编辑会话标识（仅 upsert 请求携带）：同一会话只产生一个版本快照 */
  edit_session_id?: string;
}

export interface Media {
  id?: string;
  file: string;
  name?: string;
  alt?: string;
  diary?: string[];
  owner: string;
  created?: string;
  updated?: string;
  deleted_at?: string;
}

export interface UploadProgress {
  loaded: number;
  total: number;
  percentage: number;
}

type AuthChangeCallback = () => void;

const tokenKey = 'diarum_auth_token';
const modelKey = 'diarum_auth_model';

function decodeJwtPayload(token: string): any | null {
  try {
    const payload = token.split('.')[1];
    if (!payload) return null;
    return JSON.parse(atob(payload.replace(/-/g, '+').replace(/_/g, '/')));
  } catch {
    return null;
  }
}

class AuthStore {
  token = '';
  model: User | null = null;
  private callbacks = new Set<AuthChangeCallback>();

  constructor() {
    if (typeof localStorage !== 'undefined') {
      this.token = localStorage.getItem(tokenKey) || '';
      const rawModel = localStorage.getItem(modelKey);
      try {
        this.model = rawModel ? JSON.parse(rawModel) : null;
      } catch {
        this.clear();
        return;
      }
      if (!this.isValid) {
        this.clear();
      }
    }
  }

  get isValid(): boolean {
    if (!this.token || !this.model) return false;
    const payload = decodeJwtPayload(this.token);
    if (!payload?.exp) return true;
    return payload.exp * 1000 > Date.now();
  }

  save(token: string, model: User) {
    this.token = token;
    this.model = model;
    if (typeof localStorage !== 'undefined') {
      localStorage.setItem(tokenKey, token);
      localStorage.setItem(modelKey, JSON.stringify(model));
    }
    this.notify();
  }

  clear() {
    this.token = '';
    this.model = null;
    if (typeof localStorage !== 'undefined') {
      localStorage.removeItem(tokenKey);
      localStorage.removeItem(modelKey);
    }
    this.notify();
  }

  onChange(callback: AuthChangeCallback) {
    this.callbacks.add(callback);
    return () => this.callbacks.delete(callback);
  }

  private notify() {
    for (const callback of this.callbacks) callback();
  }
}

export const pb = {
  authStore: new AuthStore()
};

pb.authStore.onChange(() => {
  currentUser.set(pb.authStore.model);
  isAuthenticated.set(pb.authStore.isValid);
});

export const currentUser = writable(pb.authStore.model);
export const isAuthenticated = writable(pb.authStore.isValid);

function resolveApiErrorMessage(ctx: ResponseContext): string | undefined {
  const body = ctx.json;
  if (body && typeof body === 'object') {
    const record = body as Record<string, unknown>;
    if (typeof record.message === 'string' && record.message) return record.message;
    if (typeof record.error === 'string' && record.error) return record.error;
  }
  return ctx.text || undefined;
}

const apiHttpClient = createHttpClient({
  baseUrl: '/api/v1',
  credentials: 'same-origin',
  resolveErrorMessage: resolveApiErrorMessage
});

/**
 * JSON API 统一入口：标准核心负责超时、信号合并、错误形状与 401 前的传输处理；
 * Bearer token 必须在每次请求时从 authStore 读取，不能在模块初始化时固化到默认头。
 */
export function apiRequest<T>(path: string, options: RequestOptions = {}): Promise<T> {
  const headers = new Headers(options.headers);
  const token = pb.authStore.token;
  if (token && !headers.has('Authorization')) {
    headers.set('Authorization', `Bearer ${token}`);
  }
  return apiHttpClient.request<T>(path, { ...options, headers });
}

let restoreFetchInterceptor: (() => void) | null = null;

function getRequestUrl(input: RequestInfo | URL): URL | null {
  if (typeof window === 'undefined') return null;

  try {
    if (typeof input === 'string' || input instanceof URL) {
      return new URL(input.toString(), window.location.origin);
    }

    return new URL(input.url, window.location.origin);
  } catch {
    return null;
  }
}

function shouldHandleUnauthorized(input: RequestInfo | URL): boolean {
  const url = getRequestUrl(input);
  if (!url || url.origin !== window.location.origin) return false;
  if (!url.pathname.startsWith('/api/v1/')) return false;
  return !['/api/v1/auth/login', '/api/v1/auth/register'].includes(url.pathname);
}

export function installUnauthorizedApiHandler(onUnauthorized: () => void): () => void {
  if (typeof window === 'undefined') return () => {};
  if (restoreFetchInterceptor) return restoreFetchInterceptor;

  const originalFetch = window.fetch.bind(window);
  let handlingUnauthorized = false;

  window.fetch = async (input, init) => {
    const response = await originalFetch(input, init);

    // Only treat a 401 as "session expired" when the local token is already
    // invalid. A transient 401 on a still-valid session (e.g. a misrouted
    // endpoint) must not wipe auth and bounce the user to the login page.
    if (response.status === 401 && shouldHandleUnauthorized(input) && !handlingUnauthorized) {
      if (!pb.authStore.isValid) {
        handlingUnauthorized = true;
        pb.authStore.clear();
        onUnauthorized();
        queueMicrotask(() => {
          handlingUnauthorized = false;
        });
      }
    }

    return response;
  };

  restoreFetchInterceptor = () => {
    window.fetch = originalFetch;
    restoreFetchInterceptor = null;
  };

  return restoreFetchInterceptor;
}
