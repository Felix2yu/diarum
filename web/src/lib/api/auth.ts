import { apiRequest, pb, type User } from './client';

export interface LoginCredentials {
  usernameOrEmail: string;
  password: string;
}

export interface RegisterData {
  username: string;
  email: string;
  password: string;
  passwordConfirm: string;
}

interface AuthResponse {
  token?: string;
  record?: User;
  [key: string]: unknown;
}

/**
 * Login with username/email and password
 */
export async function login(credentials: LoginCredentials) {
  try {
    const data = await apiRequest<AuthResponse>('/auth/login', {
      method: 'POST',
      headers: {
        'Content-Type': 'application/json'
      },
      body: JSON.stringify(credentials)
    });

    if (data?.token && data?.record) {
      pb.authStore.save(data.token, data.record);
    }

    return { success: true, data };
  } catch (error: unknown) {
    return {
      success: false,
      error: error instanceof Error ? error.message : 'Login failed'
    };
  }
}

/**
 * Register a new user
 */
export async function register(data: RegisterData) {
  try {
    const result = await apiRequest<unknown>('/auth/register', {
      method: 'POST',
      headers: {
        'Content-Type': 'application/json'
      },
      body: JSON.stringify(data)
    });

    // Auto-login after registration
    await login({
      usernameOrEmail: data.username,
      password: data.password
    });
    return { success: true, data: result };
  } catch (error: unknown) {
    return {
      success: false,
      error: error instanceof Error ? error.message : 'Registration failed'
    };
  }
}

/**
 * Logout current user
 */
export function logout() {
  pb.authStore.clear();
}

/**
 * Check if user is authenticated
 */
export function isLoggedIn(): boolean {
  return pb.authStore.isValid;
}

/**
 * Get current user
 */
export function getCurrentUser() {
  return pb.authStore.model;
}
