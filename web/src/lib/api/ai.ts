import { pb } from './client';

export const DEFAULT_AI_REQUEST_TIMEOUT_SECONDS = 300;
export const MIN_AI_REQUEST_TIMEOUT_SECONDS = 30;
export const MAX_AI_REQUEST_TIMEOUT_SECONDS = 3600;

export interface AISettings {
  api_key: string;
  base_url: string;
  chat_model: string;
  embedding_model: string;
  request_timeout_seconds: number;
  analysis_system_prompt: string;
  analysis_user_prefix: string;
  enabled: boolean;
  speech_provider: string;
  speech_base_url: string;
  speech_api_key: string;
  speech_model: string;
  speech_language: string;
}

export interface ModelInfo {
  id: string;
  object: string;
  created?: number;
  owned_by?: string;
}

export interface BuildVectorsResult {
  success: number;
  failed: number;
  total: number;
  errors?: string[];
  error_details?: string[];
}

export interface VectorStats {
  diary_count: number;
  indexed_count: number;
  outdated_count: number;
  pending_count: number;
}

// week/month/year analyses are addressed by a period key (2026-W36 / 2026-09 / 2026);
// 'custom' keeps an explicit date range (start/end) with optional keywords.
export type PeriodType = 'week' | 'month' | 'year' | 'custom';

export interface PeriodAnalysisResult {
  id?: string;
  period: PeriodType;
  key?: string;
  start: string;
  end: string;
  keywords?: string;
  count: number;
  summary: string;
  system_prompt?: string;
  user_prefix?: string;
  created?: string;
  updated?: string;
}

export interface SavedPeriodAnalysisResult extends PeriodAnalysisResult {
  id: string;
}

/**
 * Retrieve a previously saved analysis: week/month/year by period key, custom by
 * date range (+ optional keywords).
 */
export async function getSavedAnalysis(
  period: PeriodType,
  opts: { key?: string; start?: string; end?: string; keywords?: string }
): Promise<SavedPeriodAnalysisResult | null> {
  const params = new URLSearchParams({ period });
  if (opts.key) params.set('key', opts.key);
  if (opts.start) params.set('start', opts.start);
  if (opts.end) params.set('end', opts.end);
  if (opts.keywords !== undefined) params.set('keywords', opts.keywords);
  const response = await fetch(`/api/v1/ai/analysis?${params.toString()}`, {
    headers: {
      Authorization: `Bearer ${pb.authStore.token}`
    }
  });

  if (!response.ok) {
    let message = '获取分析失败';
    try {
      const data = await response.json();
      if (data?.message) message = data.message;
    } catch {
      // ignore
    }
    throw new Error(message);
  }

  const data = await response.json();
  if (!data || data.found === false) return null;
  return data as SavedPeriodAnalysisResult;
}

/**
 * List saved period analyses, optionally filtered by period.
 */
export async function getSavedAnalyses(
  period?: PeriodType | 'all'
): Promise<SavedPeriodAnalysisResult[]> {
  const params = new URLSearchParams();
  if (period) params.set('period', period);
  const qs = params.toString();
  const response = await fetch(`/api/v1/ai/analyses${qs ? `?${qs}` : ''}`, {
    headers: {
      Authorization: `Bearer ${pb.authStore.token}`
    }
  });

  if (!response.ok) {
    let message = '获取历史分析列表失败';
    try {
      const data = await response.json();
      if (data?.message) message = data.message;
    } catch {
      // ignore
    }
    throw new Error(message);
  }

  const data = await response.json();
  return (data?.items ?? []) as SavedPeriodAnalysisResult[];
}

export const DEFAULT_ANALYSIS_SYSTEM_PROMPT =
  '你是一个贴心的日记分析助手，基于用户提供的日记内容进行深入分析。你需要：\n1) 归纳总结日记的主要内容；\n2) 分析用户的情绪变化、生活模式；\n3) 找出亮点和值得改进的地方；\n4) 给出具体、可操作的建议。\n请用温暖、鼓励且理性的语气，分段输出，便于阅读。使用中文回答。';

/**
 * Request analysis for a calendar period (by key) or a custom date range with
 * optional keyword filtering. Optional system_prompt and user_prefix override
 * saved settings.
 */
export async function analyzePeriod(
  period: PeriodType,
  opts: {
    key?: string;
    start?: string;
    end?: string;
    keywords?: string;
    system_prompt?: string;
    user_prefix?: string;
  }
): Promise<PeriodAnalysisResult> {
  const payload: Record<string, unknown> = { period };
  if (opts.key) payload.key = opts.key;
  if (opts.start) payload.start = opts.start;
  if (opts.end) payload.end = opts.end;
  if (opts.keywords !== undefined) payload.keywords = opts.keywords;
  if (opts.system_prompt !== undefined) payload.system_prompt = opts.system_prompt;
  if (opts.user_prefix !== undefined) payload.user_prefix = opts.user_prefix;

  const response = await fetch('/api/v1/ai/analysis', {
    method: 'POST',
    headers: {
      Authorization: `Bearer ${pb.authStore.token}`,
      'Content-Type': 'application/json'
    },
    body: JSON.stringify(payload)
  });

  if (!response.ok) {
    let message = 'AI 分析失败';
    try {
      const data = await response.json();
      if (data && data.message) {
        message = data.message;
      }
    } catch {
      // ignore
    }
    throw new Error(message);
  }

  return await response.json();
}

/**
 * Manually save (fill in) a weekly / monthly / yearly report without invoking AI.
 * Overwrites any existing analysis for the same period + key.
 */
export async function saveAnalysisSummary(
  period: PeriodType,
  key: string,
  summary: string
): Promise<PeriodAnalysisResult> {
  const response = await fetch('/api/v1/ai/analysis', {
    method: 'PUT',
    headers: {
      Authorization: `Bearer ${pb.authStore.token}`,
      'Content-Type': 'application/json'
    },
    body: JSON.stringify({ period, key, summary })
  });

  if (!response.ok) {
    let message = '保存报告失败';
    try {
      const data = await response.json();
      if (data?.message) message = data.message;
    } catch {
      // ignore
    }
    throw new Error(message);
  }

  return await response.json();
}

/**
 * Get AI settings
 */
export async function getAISettings(): Promise<AISettings> {
  try {
    const response = await fetch('/api/v1/ai/settings', {
      headers: {
        Authorization: `Bearer ${pb.authStore.token}`
      }
    });

    if (!response.ok) {
      throw new Error('Failed to get AI settings');
    }

    const data = await response.json();
    return {
      api_key: data.api_key ?? '',
      base_url: data.base_url ?? '',
      chat_model: data.chat_model ?? '',
      embedding_model: data.embedding_model ?? '',
      request_timeout_seconds:
        typeof data.request_timeout_seconds === 'number' && data.request_timeout_seconds > 0
          ? data.request_timeout_seconds
          : DEFAULT_AI_REQUEST_TIMEOUT_SECONDS,
      analysis_system_prompt: data.analysis_system_prompt ?? '',
      analysis_user_prefix: data.analysis_user_prefix ?? '',
      enabled: Boolean(data.enabled),
      speech_provider: data.speech_provider ?? 'none',
      speech_base_url: data.speech_base_url ?? '',
      speech_api_key: data.speech_api_key ?? '',
      speech_model: data.speech_model ?? '',
      speech_language: data.speech_language ?? ''
    };
  } catch (error) {
    console.error('Error fetching AI settings:', error);
    return {
      api_key: '',
      base_url: '',
      chat_model: '',
      embedding_model: '',
      request_timeout_seconds: DEFAULT_AI_REQUEST_TIMEOUT_SECONDS,
      analysis_system_prompt: '',
      analysis_user_prefix: '',
      enabled: false,
      speech_provider: 'none',
      speech_base_url: '',
      speech_api_key: '',
      speech_model: '',
      speech_language: ''
    };
  }
}

/**
 * Save AI settings
 */
export async function saveAISettings(settings: AISettings): Promise<{ success: boolean }> {
  const response = await fetch('/api/v1/ai/settings', {
    method: 'PUT',
    headers: {
      Authorization: `Bearer ${pb.authStore.token}`,
      'Content-Type': 'application/json'
    },
    body: JSON.stringify(settings)
  });

  if (!response.ok) {
    const data = await response.json();
    throw new Error(data.message || 'Failed to save AI settings');
  }

  return await response.json();
}

/**
 * Fetch available models from OpenAI-compatible API
 */
export async function fetchModels(apiKey: string, baseUrl: string): Promise<ModelInfo[]> {
  const response = await fetch('/api/v1/ai/models', {
    method: 'POST',
    headers: {
      Authorization: `Bearer ${pb.authStore.token}`,
      'Content-Type': 'application/json'
    },
    body: JSON.stringify({
      api_key: apiKey,
      base_url: baseUrl
    })
  });

  if (!response.ok) {
    const data = await response.json();
    throw new Error(data.message || 'Failed to fetch models');
  }

  const data = await response.json();
  return data.models || [];
}

/**
 * Build vectors for all diaries (full rebuild)
 */
export async function buildVectors(): Promise<BuildVectorsResult> {
  const response = await fetch('/api/v1/ai/vectors/build', {
    method: 'POST',
    headers: {
      Authorization: `Bearer ${pb.authStore.token}`,
      'Content-Type': 'application/json'
    }
  });

  if (!response.ok) {
    const data = await response.json();
    throw new Error(data.message || 'Failed to build vectors');
  }

  return await response.json();
}

/**
 * Build vectors incrementally (only new and outdated)
 */
export async function buildVectorsIncremental(): Promise<BuildVectorsResult> {
  const response = await fetch('/api/v1/ai/vectors/build-incremental', {
    method: 'POST',
    headers: {
      Authorization: `Bearer ${pb.authStore.token}`,
      'Content-Type': 'application/json'
    }
  });

  if (!response.ok) {
    const data = await response.json();
    throw new Error(data.message || 'Failed to build vectors');
  }

  return await response.json();
}

/**
 * Get vector stats
 */
export async function getVectorStats(): Promise<VectorStats> {
  const response = await fetch('/api/v1/ai/vectors/stats', {
    headers: {
      Authorization: `Bearer ${pb.authStore.token}`
    }
  });

  if (!response.ok) {
    const data = await response.json();
    throw new Error(data.message || 'Failed to get vector stats');
  }

  return await response.json();
}

export interface PolishResult {
  content: string;
  mode: string;
}

/**
 * Polish / rewrite diary text using AI.
 * mode: "medium" (去语气词纠错分段) | "strong" (重组精简) | "custom" (自定义 prompt)
 */
export async function polishText(
  content: string,
  mode: 'medium' | 'strong' | 'custom',
  customPrompt?: string
): Promise<PolishResult> {
  const payload: Record<string, unknown> = {
    content,
    mode
  };
  if (customPrompt !== undefined) {
    payload.prompt = customPrompt;
  }

  const response = await fetch('/api/v1/ai/polish', {
    method: 'POST',
    headers: {
      Authorization: `Bearer ${pb.authStore.token}`,
      'Content-Type': 'application/json'
    },
    body: JSON.stringify(payload)
  });

  if (!response.ok) {
    let message = 'AI 整理失败';
    try {
      const data = await response.json();
      if (data?.message) message = data.message;
    } catch {
      // ignore
    }
    throw new Error(message);
  }

  return await response.json();
}

export interface TranscribeResult {
  text: string;
}

/**
 * Upload a recorded audio Blob and receive a text transcription using the
 * configured speech recognition provider.
 */
export async function transcribeAudio(
  audio: Blob,
  opts?: { language?: string; model?: string; prompt?: string }
): Promise<TranscribeResult> {
  const formData = new FormData();
  const fileName = 'audio.webm';
  formData.append('file', audio, fileName);
  if (opts?.language) formData.append('language', opts.language);
  if (opts?.model) formData.append('model', opts.model);
  if (opts?.prompt) formData.append('prompt', opts.prompt);

  const response = await fetch('/api/v1/ai/transcribe', {
    method: 'POST',
    headers: {
      Authorization: `Bearer ${pb.authStore.token}`
    },
    body: formData
  });

  if (!response.ok) {
    let message = '语音识别失败';
    try {
      const data = await response.json();
      if (data?.message) message = data.message;
    } catch {
      // ignore
    }
    throw new Error(message);
  }

  return (await response.json()) as TranscribeResult;
}

/**
 * Returns whether the provided settings are considered ready for speech
 * transcription from the editor UI.
 */
export function isSpeechConfigured(settings: AISettings | undefined | null): boolean {
  if (!settings) return false;
  const provider = (settings.speech_provider || '').trim().toLowerCase();
  if (provider === '' || provider === 'none' || provider === 'off' || provider === 'disabled') {
    return false;
  }
  const hasExplicit =
    (settings.speech_base_url || '').trim() !== '' && (settings.speech_api_key || '').trim() !== '';
  const hasFallback =
    (settings.base_url || '').trim() !== '' && (settings.api_key || '').trim() !== '';
  return hasExplicit || hasFallback;
}
