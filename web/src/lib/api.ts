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

export interface ApiConfig {
  baseUrl: string;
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

const STORAGE_KEY = "ctiral_panel_base_url";

export function loadConfig(): ApiConfig {
  try {
    const raw = localStorage.getItem(STORAGE_KEY);
    return { baseUrl: raw ? raw.trim().replace(/\/+$/, "") : "" };
  } catch {
    return { baseUrl: "" };
  }
}

export function saveConfig(cfg: ApiConfig): void {
  const clean = cfg.baseUrl.trim().replace(/\/+$/, "");
  if (clean) {
    localStorage.setItem(STORAGE_KEY, clean);
  } else {
    localStorage.removeItem(STORAGE_KEY);
  }
}

export function createApiClient(cfg: ApiConfig) {
  const base = cfg.baseUrl.trim().replace(/\/+$/, "");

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
