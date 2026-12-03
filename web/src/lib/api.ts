export interface ContainerInfo {
  name: string;
  image: string;
  status: string;
  ports: string;
}

export interface ProjectInfo {
  repo: string;
  container: string;
  branch: string;
  port?: string;
  env_keys?: string[];
  volumes?: string[];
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

export interface GitHubRepoItem {
  repo: string;
  registered: boolean;
}

export interface AuthMe {
  authenticated: boolean;
  username?: string;
  admin_configured: boolean;
}

export class ApiError extends Error {
  status: number;
  constructor(status: number, message: string) {
    super(message);
    this.status = status;
  }
}

const STORAGE_KEY = "ctiral_panel_base_url:v1";
const LEGACY_STORAGE_KEY = "ctiral_panel_base_url";
let cachedBaseUrl: string | null = null;

// Hoisted formatter avoids recreating Intl.DateTimeFormat on every table row render.
const dateFormatter = new Intl.DateTimeFormat("es-ES", {
  month: "2-digit",
  day: "2-digit",
  hour: "2-digit",
  minute: "2-digit",
  second: "2-digit",
});

export function formatDate(iso?: string): string {
  if (!iso) return "—";
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return iso;
  return dateFormatter.format(d);
}

export function statusClass(status: string): string {
  const s = status.toLowerCase();
  if (s === "ok" || s.startsWith("up")) {
    return "bg-emerald-500/15 text-emerald-300 border-emerald-500/30";
  }
  if (s === "failed" || s.startsWith("exited")) {
    return "bg-rose-500/15 text-rose-300 border-rose-500/30";
  }
  if (s === "running" || s === "queued") {
    return "bg-amber-500/15 text-amber-300 border-amber-500/30";
  }
  return "bg-slate-500/15 text-slate-300 border-slate-500/30";
}

export function loadBaseUrl(): string {
  if (cachedBaseUrl !== null) return cachedBaseUrl;
  if (typeof window === "undefined") return "";
  try {
    const raw = localStorage.getItem(STORAGE_KEY) ?? localStorage.getItem(LEGACY_STORAGE_KEY);
    cachedBaseUrl = raw ? raw.trim().replace(/\/+$/, "") : "";
    return cachedBaseUrl;
  } catch {
    cachedBaseUrl = "";
    return "";
  }
}

export function saveBaseUrl(baseUrl: string): string {
  const clean = baseUrl.trim().replace(/\/+$/, "");
  cachedBaseUrl = clean;
  if (typeof window === "undefined") return clean;
  try {
    if (clean) {
      localStorage.setItem(STORAGE_KEY, clean);
    } else {
      localStorage.removeItem(STORAGE_KEY);
      localStorage.removeItem(LEGACY_STORAGE_KEY);
    }
  } catch {
    // Ignore storage quota/privacy errors
  }
  return clean;
}

export function createApiClient(baseUrl: string) {
  const base = baseUrl.trim().replace(/\/+$/, "");

  async function request<T>(method: string, path: string, body?: unknown): Promise<T> {
    const headers: Record<string, string> = {};
    if (body !== undefined) {
      headers["Content-Type"] = "application/json";
    }
    const res = await fetch(`${base}${path}`, {
      method,
      headers,
      credentials: "include",
      body: body !== undefined ? JSON.stringify(body) : undefined,
    });
    const text = await res.text();
    let data: unknown = {};
    if (text) {
      try {
        data = JSON.parse(text);
      } catch {
        data = { error: text };
      }
    }
    if (!res.ok) {
      const msg =
        typeof data === "object" && data !== null && "error" in data && typeof (data as { error: unknown }).error === "string"
          ? (data as { error: string }).error
          : `Error HTTP ${res.status}`;
      throw new ApiError(res.status, msg);
    }
    return data as T;
  }

  const repoPath = (fullRepo: string) => {
    const [owner, repo] = fullRepo.split("/");
    return `${encodeURIComponent(owner)}/${encodeURIComponent(repo)}`;
  };

  return {
    authMe: async (): Promise<AuthMe> => {
      const res = await fetch(`${base}/api/auth/me`, { credentials: "include" });
      const data = (await res.json().catch(() => ({}))) as Partial<AuthMe>;
      return {
        authenticated: Boolean(res.ok && data.authenticated),
        username: data.username,
        admin_configured: Boolean(data.admin_configured),
      };
    },
    login: (username: string, password: string) =>
      request<{ authenticated: boolean; username: string }>("POST", "/api/auth/login", { username, password }),
    logout: () => request<{ ok: boolean }>("POST", "/api/auth/logout"),

    listContainers: () => request<{ containers: ContainerInfo[] }>("GET", "/api/containers"),
    deployContainer: (name: string, image: string, port: string) =>
      request<{ name: string; id: string }>("POST", "/api/containers", { name, image, port }),
    startContainer: (name: string) =>
      request<{ name: string; id: string }>("POST", `/api/containers/${encodeURIComponent(name)}/start`),
    stopContainer: (name: string) =>
      request<{ name: string; id: string }>("POST", `/api/containers/${encodeURIComponent(name)}/stop`),
    getContainerLogs: (name: string) =>
      request<{ name: string; logs: string }>("GET", `/api/containers/${encodeURIComponent(name)}/logs`),
    removeContainer: (name: string) =>
      request<{ name: string; id: string }>("DELETE", `/api/containers/${encodeURIComponent(name)}`),

    listProjects: () => request<{ projects: ProjectInfo[] }>("GET", "/api/projects"),
    addProject: (repo: string, port: string) =>
      request<{ repo: string; updated: boolean }>("POST", "/api/projects", { repo, port }),
    removeProject: (repo: string) =>
      request<{ removed: string }>("DELETE", `/api/projects/${repoPath(repo)}`),

    listEnv: (repo: string) =>
      request<{ keys: string[] }>("GET", `/api/projects/${repoPath(repo)}/env`),
    setEnv: (repo: string, key: string, value: string) =>
      request<{ repo: string; key: string }>("PUT", `/api/projects/${repoPath(repo)}/env`, { key, value }),
    unsetEnv: (repo: string, key: string) =>
      request<{ repo: string; removed: string }>(
        "DELETE",
        `/api/projects/${repoPath(repo)}/env/${encodeURIComponent(key)}`,
      ),

    listVolumes: (repo: string) =>
      request<{ volumes: string[] }>("GET", `/api/projects/${repoPath(repo)}/volumes`),
    addVolume: (repo: string, volume: string) =>
      request<{ repo: string; volume: string; existed: boolean }>(
        "POST",
        `/api/projects/${repoPath(repo)}/volumes`,
        { volume },
      ),
    removeVolume: (repo: string, volume: string) =>
      request<{ repo: string; removed: string }>(
        "DELETE",
        `/api/projects/${repoPath(repo)}/volumes`,
        { volume },
      ),

    setBranch: (repo: string, branch: string) =>
      request<{ repo: string; branch: string }>("PUT", `/api/projects/${repoPath(repo)}/branch`, { branch }),
    redeployProject: (repo: string) =>
      request<{ deploy_id?: number; repo: string; branch: string; commit: string; status: string }>(
        "POST",
        `/api/projects/${repoPath(repo)}/redeploy`,
      ),

    listDeploys: (limit = 50) =>
      request<{ deploys: DeployRecord[] }>("GET", `/api/deploys?limit=${limit}`),
    listProjectDeploys: (repo: string, limit = 15) =>
      request<{ deploys: DeployRecord[] }>("GET", `/api/projects/${repoPath(repo)}/deploys?limit=${limit}`),

    listGitHubRepos: () => request<{ repos: GitHubRepoItem[] }>("GET", "/api/github/repos"),
    startGitHubLogin: (public_url: string, app_name: string) =>
      request<{ app_name: string; setup_url: string }>("POST", "/api/github/login", { public_url, app_name }),
  };
}

export type ApiClient = ReturnType<typeof createApiClient>;
