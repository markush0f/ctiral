export interface ProjectInfo {
  repo: string;
  container: string;
  branch: string;
  port?: string;
  env_keys?: string[];
  volumes?: string[];
  healthcheck?: string;
  domain?: string;
}

export interface ContainerInfo {
  name: string;
  image: string;
  status: string;
  ports: string;
}

export interface CheckResult {
  app: string;
  state: string;
  target: string;
  detail: string;
  ok: boolean;
}

export interface DeployRecord {
  id: number;
  repo: string;
  branch: string;
  commit: string;
  source: string;
  status: string;
  error?: string;
  started_at: string;
  finished_at?: string;
}

export interface DeployStepRecord {
  id: number;
  deploy_id: number;
  step_order: number;
  name: string;
  status: string;
  output?: string;
  started_at: string;
  finished_at?: string;
}

export interface PairNewResponse {
  token: string;
  url: string;
  port: string;
  domain: string;
}

export interface NginxRoute {
  domain: string;
  target: string;
  source: string;
}

export interface ConvertedService {
  name: string;
  image: string;
  podman: string;
  ctiral?: string;
  warnings?: string[];
  deployed?: boolean;
  containerId?: string;
}

const TOKEN_KEY = 'ctiral_api_token';

export function getToken(): string {
  return sessionStorage.getItem(TOKEN_KEY) || '';
}

export function setToken(tok: string): void {
  if (tok) sessionStorage.setItem(TOKEN_KEY, tok);
  else sessionStorage.removeItem(TOKEN_KEY);
}

export async function apiFetch<T = Record<string, unknown>>(
  path: string,
  opts: RequestInit = {},
): Promise<T> {
  const headers = new Headers(opts.headers);
  const tok = getToken();
  if (tok) headers.set('Authorization', `Bearer ${tok}`);
  if (opts.body && !headers.has('Content-Type')) {
    headers.set('Content-Type', 'application/json');
  }
  const res = await fetch(path, { ...opts, headers, credentials: 'same-origin' });
  const data = (await res.json().catch(() => ({}))) as { error?: string } & T;
  if (!res.ok) {
    throw new Error(data.error || `HTTP ${res.status}`);
  }
  return data;
}
