import { useCallback, useEffect, useMemo, useState } from "react";
import {
  Box,
  ChevronDown,
  ChevronRight,
  FolderGit2,
  GitBranch,
  HardDrive,
  History,
  KeyRound,
  LogOut,
  Play,
  Plus,
  RefreshCw,
  RotateCw,
  Settings,
  Square,
  Terminal,
  Trash2,
  X,
} from "lucide-react";
import {
  ApiError,
  createApiClient,
  loadConfig,
  saveConfig,
  type ApiConfig,
  type ContainerInfo,
  type DeployRecord,
  type GitHubRepoItem,
  type ProjectInfo,
} from "../lib/api";

type Tab = "projects" | "containers" | "history" | "settings";

function statusClass(status: string): string {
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

function formatDate(iso?: string): string {
  if (!iso) return "—";
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return iso;
  return d.toLocaleString("es-ES", {
    month: "2-digit",
    day: "2-digit",
    hour: "2-digit",
    minute: "2-digit",
    second: "2-digit",
  });
}

export default function Panel() {
  const [config, setConfig] = useState<ApiConfig>({ baseUrl: "" });
  const [hydrated, setHydrated] = useState(false);
  const [connected, setConnected] = useState(false);
  const [adminConfigured, setAdminConfigured] = useState(true);
  const [currentUser, setCurrentUser] = useState("");
  const [tab, setTab] = useState<Tab>("projects");

  const [notice, setNotice] = useState<{ kind: "ok" | "err"; text: string } | null>(null);
  const [loading, setLoading] = useState(false);

  const [projects, setProjects] = useState<ProjectInfo[]>([]);
  const [containers, setContainers] = useState<ContainerInfo[]>([]);
  const [deploys, setDeploys] = useState<DeployRecord[]>([]);
  const [ghRepos, setGhRepos] = useState<GitHubRepoItem[]>([]);

  // Auth form
  const [usernameInput, setUsernameInput] = useState("admin");
  const [passwordInput, setPasswordInput] = useState("");
  const [baseUrlInput, setBaseUrlInput] = useState("");

  // Add project form
  const [newRepo, setNewRepo] = useState("");
  const [newRepoPort, setNewRepoPort] = useState("");
  const [expandedRepo, setExpandedRepo] = useState<string | null>(null);
  const [projectDeploys, setProjectDeploys] = useState<Record<string, DeployRecord[]>>({});

  // Project inline controls
  const [branchDraft, setBranchDraft] = useState("");
  const [envKey, setEnvKey] = useState("");
  const [envVal, setEnvVal] = useState("");
  const [volDraft, setVolDraft] = useState("");

  // Deploy container form
  const [ctrName, setCtrName] = useState("");
  const [ctrImage, setCtrImage] = useState("");
  const [ctrPort, setCtrPort] = useState("");
  const [logsFor, setLogsFor] = useState<{ name: string; logs: string } | null>(null);

  // GitHub login form
  const [publicUrl, setPublicUrl] = useState("");
  const [appName, setAppName] = useState("");
  const [setupUrl, setSetupUrl] = useState("");

  const [busyKey, setBusyKey] = useState<string | null>(null);

  const api = useMemo(() => createApiClient(config), [config]);

  useEffect(() => {
    const saved = loadConfig();
    setConfig(saved);
    setBaseUrlInput(saved.baseUrl);
    setHydrated(true);
  }, []);

  const flash = useCallback((kind: "ok" | "err", text: string) => {
    setNotice({ kind, text });
  }, []);

  const handleError = useCallback(
    (err: unknown) => {
      if (err instanceof ApiError && err.status === 401) {
        setConnected(false);
        setCurrentUser("");
        flash("err", "Sesión cerrada o expirada. Vuelve a iniciar sesión.");
        return;
      }
      flash("err", err instanceof Error ? err.message : "Error inesperado al consultar la API");
    },
    [flash],
  );

  const refreshAll = useCallback(
    async (client = api) => {
      setLoading(true);
      try {
        const [projRes, ctrRes, depRes] = await Promise.all([
          client.listProjects(),
          client.listContainers(),
          client.listDeploys(50),
        ]);
        setProjects(projRes.projects ?? []);
        setContainers(ctrRes.containers ?? []);
        setDeploys(depRes.deploys ?? []);
        setConnected(true);
      } catch (err) {
        handleError(err);
      } finally {
        setLoading(false);
      }
    },
    [api, handleError],
  );

  useEffect(() => {
    if (!hydrated) return;
    let active = true;
    void (async () => {
      try {
        const me = await api.authMe();
        if (!active) return;
        setAdminConfigured(me.admin_configured);
        if (me.authenticated) {
          setCurrentUser(me.username ?? "admin");
          await refreshAll(api);
        }
      } catch {
        // Server unreachable until user logs in or adjusts API URL
      }
    })();
    return () => {
      active = false;
    };
  }, [hydrated, api, refreshAll]);

  async function onLogin(e: React.SyntheticEvent<HTMLFormElement>) {
    e.preventDefault();
    const next: ApiConfig = { baseUrl: baseUrlInput.trim() };
    if (!usernameInput.trim() || !passwordInput) {
      flash("err", "Introduce usuario y contraseña.");
      return;
    }
    setNotice(null);
    setLoading(true);
    saveConfig(next);
    setConfig(next);
    const client = createApiClient(next);
    try {
      const res = await client.login(usernameInput.trim(), passwordInput);
      setPasswordInput("");
      setCurrentUser(res.username);
      setAdminConfigured(true);
      await refreshAll(client);
    } catch (err) {
      flash("err", err instanceof Error ? err.message : "Error al iniciar sesión");
      setLoading(false);
    }
  }

  async function onSaveBaseUrl(e: React.SyntheticEvent<HTMLFormElement>) {
    e.preventDefault();
    const next: ApiConfig = { baseUrl: baseUrlInput.trim() };
    saveConfig(next);
    setConfig(next);
    await refreshAll(createApiClient(next));
    flash("ok", "URL de API actualizada.");
  }

  async function onDisconnect() {
    try {
      await api.logout();
    } catch {
      // Clear local UI state even if server is unreachable
    }
    setConnected(false);
    setCurrentUser("");
    setPasswordInput("");
    setNotice(null);
  }

  async function runAction(key: string, fn: () => Promise<void>) {
    setBusyKey(key);
    setNotice(null);
    try {
      await fn();
    } catch (err) {
      handleError(err);
    } finally {
      setBusyKey(null);
    }
  }

  async function loadGitHubRepos() {
    await runAction("gh-repos", async () => {
      const res = await api.listGitHubRepos();
      setGhRepos(res.repos ?? []);
      if ((res.repos ?? []).length === 0) {
        flash("ok", "No se encontraron repositorios accesibles en la GitHub App.");
      }
    });
  }

  async function toggleProject(p: ProjectInfo) {
    if (expandedRepo === p.repo) {
      setExpandedRepo(null);
      return;
    }
    setExpandedRepo(p.repo);
    setBranchDraft(p.branch);
    setEnvKey("");
    setEnvVal("");
    setVolDraft("");
    try {
      const res = await api.listProjectDeploys(p.repo, 8);
      setProjectDeploys((prev) => ({ ...prev, [p.repo]: res.deploys ?? [] }));
    } catch {
      // Non-fatal: table remains usable even if history fetch fails
    }
  }

  if (!hydrated) {
    return <div className="min-h-screen bg-[#0b0e13]" />;
  }

  if (!connected) {
    return (
      <main className="min-h-screen bg-[#0b0e13] text-[#e6edf5] flex items-center justify-center px-4 py-12">
        <div className="w-full max-w-md border border-[#222936] bg-[#11161f] rounded-xl p-6">
          <div className="flex items-center gap-2.5 mb-5">
            <div className="h-8 w-8 rounded-lg bg-blue-600/20 border border-blue-500/40 flex items-center justify-center text-blue-400">
              <Box className="h-4 w-4" />
            </div>
            <div>
              <h1 className="text-lg font-semibold tracking-tight text-white">Ctiral</h1>
              <p className="text-xs text-slate-400">Panel de despliegues sobre Podman</p>
            </div>
          </div>

          {notice && (
            <div
              role="alert"
              className={`mb-4 rounded-lg border px-3 py-2 text-sm ${
                notice.kind === "err"
                  ? "border-rose-500/35 bg-rose-500/10 text-rose-200"
                  : "border-emerald-500/35 bg-emerald-500/10 text-emerald-200"
              }`}
            >
              {notice.text}
            </div>
          )}

          {!adminConfigured && (
            <div className="mb-4 rounded-lg border border-amber-500/35 bg-amber-500/10 px-3 py-2 text-xs text-amber-200">
              Aún no hay usuario admin en el servidor. Ejecuta <code className="font-mono">./ctiral set-password</code>{" "}
              para crearlo.
            </div>
          )}

          <form onSubmit={onLogin} className="space-y-4">
            <div>
              <label htmlFor="login-user" className="block text-xs font-medium text-slate-300 mb-1.5">
                Usuario
              </label>
              <input
                id="login-user"
                type="text"
                autoComplete="username"
                value={usernameInput}
                onChange={(e) => setUsernameInput(e.target.value)}
                placeholder="admin"
                className="w-full rounded-lg border border-[#283141] bg-[#0b0e13] px-3 py-2 text-sm text-white placeholder:text-slate-500 focus:border-blue-500"
              />
            </div>

            <div>
              <label htmlFor="login-pass" className="block text-xs font-medium text-slate-300 mb-1.5">
                Contraseña
              </label>
              <input
                id="login-pass"
                type="password"
                autoComplete="current-password"
                value={passwordInput}
                onChange={(e) => setPasswordInput(e.target.value)}
                placeholder="Tu contraseña de Ctiral"
                className="w-full rounded-lg border border-[#283141] bg-[#0b0e13] px-3 py-2 text-sm text-white placeholder:text-slate-500 focus:border-blue-500"
              />
            </div>

            <div>
              <label htmlFor="api-base" className="block text-xs font-medium text-slate-300 mb-1.5">
                URL de la API (opcional)
              </label>
              <input
                id="api-base"
                type="url"
                value={baseUrlInput}
                onChange={(e) => setBaseUrlInput(e.target.value)}
                placeholder="Vacío para usar mismo dominio (/api)"
                className="w-full rounded-lg border border-[#283141] bg-[#0b0e13] px-3 py-2 text-sm text-white placeholder:text-slate-500 focus:border-blue-500"
              />
            </div>

            <button
              type="submit"
              disabled={loading}
              className="w-full rounded-lg bg-blue-600 hover:bg-blue-500 disabled:opacity-50 px-4 py-2 text-sm font-medium text-white transition-colors cursor-pointer"
            >
              {loading ? "Entrando..." : "Iniciar sesión"}
            </button>
          </form>
        </div>
      </main>
    );
  }

  const navItems: { id: Tab; label: string; count?: number; icon: typeof FolderGit2 }[] = [
    { id: "projects", label: "Proyectos", count: projects.length, icon: FolderGit2 },
    { id: "containers", label: "Contenedores", count: containers.length, icon: Box },
    { id: "history", label: "Historial", count: deploys.length, icon: History },
    { id: "settings", label: "GitHub y API", icon: Settings },
  ];

  return (
    <div className="min-h-screen bg-[#0b0e13] text-[#e6edf5] flex flex-col md:flex-row">
      <aside className="w-full md:w-60 shrink-0 border-b md:border-b-0 md:border-r border-[#222936] bg-[#11161f] flex flex-col">
        <div className="flex items-center justify-between px-4 py-3.5 border-b border-[#222936]">
          <div className="flex items-center gap-2.5">
            <div className="h-7 w-7 rounded-lg bg-blue-600/20 border border-blue-500/40 flex items-center justify-center text-blue-400">
              <Box className="h-4 w-4" />
            </div>
            <span className="font-semibold tracking-tight text-white">Ctiral</span>
          </div>
          <span className="inline-flex items-center gap-1.5 text-xs text-emerald-300">
            <span className="h-2 w-2 rounded-full bg-emerald-400" />
            Online
          </span>
        </div>

        <nav className="flex md:flex-col gap-1 p-2 overflow-x-auto" aria-label="Navegación principal">
          {navItems.map((item) => {
            const Icon = item.icon;
            const active = tab === item.id;
            return (
              <button
                key={item.id}
                type="button"
                onClick={() => {
                  setTab(item.id);
                  setNotice(null);
                }}
                className={`flex items-center justify-between gap-2 rounded-lg px-3 py-2 text-sm font-medium transition-colors whitespace-nowrap cursor-pointer ${
                  active
                    ? "bg-blue-600/15 text-blue-300 border border-blue-500/30"
                    : "text-slate-300 hover:bg-[#19212e] border border-transparent"
                }`}
              >
                <span className="flex items-center gap-2.5">
                  <Icon className="h-4 w-4 shrink-0" />
                  {item.label}
                </span>
                {item.count !== undefined && (
                  <span className="tabular-nums text-xs text-slate-400">{item.count}</span>
                )}
              </button>
            );
          })}
        </nav>

        <div className="hidden md:flex mt-auto p-3 border-t border-[#222936] items-center justify-between">
          <span className="text-xs text-slate-300 truncate">{currentUser || "admin"}</span>
          <button
            type="button"
            onClick={() => void onDisconnect()}
            title="Cerrar sesión"
            className="rounded-md p-1.5 text-slate-400 hover:text-white hover:bg-[#19212e] cursor-pointer"
          >
            <LogOut className="h-4 w-4" />
          </button>
        </div>
      </aside>

      <main className="flex-1 min-w-0 p-4 md:p-6 max-w-6xl w-full mx-auto">
        <header className="flex flex-wrap items-center justify-between gap-3 mb-6">
          <h1 className="text-xl font-semibold tracking-tight text-white">
            {tab === "projects" && "Proyectos"}
            {tab === "containers" && "Contenedores"}
            {tab === "history" && "Historial de despliegues"}
            {tab === "settings" && "GitHub y conexión"}
          </h1>
          <div className="flex items-center gap-2">
            <button
              type="button"
              onClick={() => void refreshAll()}
              disabled={loading}
              className="inline-flex items-center gap-1.5 rounded-lg border border-[#283141] bg-[#11161f] hover:bg-[#19212e] disabled:opacity-50 px-3 py-1.5 text-xs font-medium text-slate-200 transition-colors cursor-pointer"
            >
              <RefreshCw className={`h-3.5 w-3.5 ${loading ? "animate-spin" : ""}`} />
              Actualizar
            </button>
            <button
              type="button"
              onClick={() => void onDisconnect()}
              className="md:hidden inline-flex items-center gap-1.5 rounded-lg border border-[#283141] bg-[#11161f] px-3 py-1.5 text-xs text-slate-300 cursor-pointer"
            >
              <LogOut className="h-3.5 w-3.5" />
              Salir
            </button>
          </div>
        </header>

        {notice && (
          <div
            role="status"
            className={`mb-5 flex items-center justify-between gap-3 rounded-lg border px-3.5 py-2.5 text-sm ${
              notice.kind === "err"
                ? "border-rose-500/35 bg-rose-500/10 text-rose-200"
                : "border-emerald-500/35 bg-emerald-500/10 text-emerald-200"
            }`}
          >
            <span>{notice.text}</span>
            <button
              type="button"
              onClick={() => setNotice(null)}
              aria-label="Cerrar aviso"
              className="opacity-70 hover:opacity-100 cursor-pointer"
            >
              <X className="h-4 w-4" />
            </button>
          </div>
        )}

        {tab === "projects" && (
          <section className="space-y-6">
            <form
              onSubmit={(e) => {
                e.preventDefault();
                void runAction("add-project", async () => {
                  const res = await api.addProject(newRepo, newRepoPort);
                  setNewRepo("");
                  setNewRepoPort("");
                  await refreshAll();
                  flash("ok", res.updated ? `Proyecto ${res.repo} actualizado.` : `Proyecto ${res.repo} registrado.`);
                });
              }}
              className="border border-[#222936] bg-[#11161f] rounded-xl p-4"
            >
              <div className="flex flex-wrap items-center justify-between gap-2 mb-3">
                <h2 className="text-sm font-medium text-white">Registrar repositorio</h2>
                <button
                  type="button"
                  onClick={() => void loadGitHubRepos()}
                  disabled={busyKey === "gh-repos"}
                  className="text-xs text-blue-400 hover:text-blue-300 disabled:opacity-50 cursor-pointer"
                >
                  {busyKey === "gh-repos" ? "Cargando repos..." : "Cargar repos de GitHub App"}
                </button>
              </div>
              <div className="grid grid-cols-1 md:grid-cols-[1fr_180px_auto] gap-2.5">
                {ghRepos.length > 0 ? (
                  <select
                    value={newRepo}
                    onChange={(e) => setNewRepo(e.target.value)}
                    className="rounded-lg border border-[#283141] bg-[#0b0e13] px-3 py-2 text-sm text-white"
                  >
                    <option value="">Selecciona un repositorio...</option>
                    {ghRepos.map((r) => (
                      <option key={r.repo} value={r.repo}>
                        {r.repo} {r.registered ? "(registrado)" : ""}
                      </option>
                    ))}
                  </select>
                ) : (
                  <input
                    type="text"
                    value={newRepo}
                    onChange={(e) => setNewRepo(e.target.value)}
                    placeholder="OWNER/REPO o https://github.com/OWNER/REPO"
                    className="rounded-lg border border-[#283141] bg-[#0b0e13] px-3 py-2 text-sm text-white placeholder:text-slate-500"
                  />
                )}
                <input
                  type="text"
                  value={newRepoPort}
                  onChange={(e) => setNewRepoPort(e.target.value)}
                  placeholder="Puerto (8081:80)"
                  className="rounded-lg border border-[#283141] bg-[#0b0e13] px-3 py-2 text-sm font-mono text-white placeholder:text-slate-500"
                />
                <button
                  type="submit"
                  disabled={!newRepo.trim() || busyKey === "add-project"}
                  className="inline-flex items-center justify-center gap-1.5 rounded-lg bg-blue-600 hover:bg-blue-500 disabled:opacity-50 px-4 py-2 text-sm font-medium text-white transition-colors cursor-pointer"
                >
                  <Plus className="h-4 w-4" />
                  Añadir
                </button>
              </div>
            </form>

            {projects.length === 0 ? (
              <div className="border border-[#222936] rounded-xl p-8 text-center">
                <p className="text-sm text-slate-300">No hay proyectos registrados todavía.</p>
                <p className="mt-1 text-xs text-slate-400">
                  Añade un repositorio con Dockerfile arriba o configura tu GitHub App en la pestaña GitHub y API.
                </p>
              </div>
            ) : (
              <div className="border border-[#222936] rounded-xl overflow-hidden divide-y divide-[#222936]">
                {projects.map((p) => {
                  const open = expandedRepo === p.repo;
                  return (
                    <div key={p.repo} className="bg-[#0e131b]">
                      <div className="flex flex-wrap items-center justify-between gap-3 px-4 py-3 hover:bg-[#131a26] transition-colors">
                        <button
                          type="button"
                          onClick={() => void toggleProject(p)}
                          className="flex items-center gap-2.5 text-left min-w-0 cursor-pointer"
                        >
                          {open ? (
                            <ChevronDown className="h-4 w-4 text-slate-400 shrink-0" />
                          ) : (
                            <ChevronRight className="h-4 w-4 text-slate-400 shrink-0" />
                          )}
                          <div className="min-w-0">
                            <div className="text-sm font-medium text-white truncate">{p.repo}</div>
                            <div className="flex flex-wrap items-center gap-3 mt-0.5 text-xs text-slate-400 font-mono">
                              <span>{p.container}</span>
                              <span className="inline-flex items-center gap-1 text-slate-300">
                                <GitBranch className="h-3 w-3" />
                                {p.branch}
                              </span>
                              <span>{p.port || "sin puerto"}</span>
                              <span>{(p.env_keys ?? []).length} env</span>
                              <span>{(p.volumes ?? []).length} vol</span>
                            </div>
                          </div>
                        </button>

                        <div className="flex items-center gap-2">
                          <button
                            type="button"
                            disabled={busyKey === `redeploy:${p.repo}`}
                            onClick={() =>
                              void runAction(`redeploy:${p.repo}`, async () => {
                                const res = await api.redeployProject(p.repo);
                                await refreshAll();
                                flash(
                                  "ok",
                                  `Deploy encolado para ${res.repo} (${res.branch} @ ${res.commit.slice(0, 12)}).`,
                                );
                              })
                            }
                            className="inline-flex items-center gap-1.5 rounded-lg bg-blue-600 hover:bg-blue-500 disabled:opacity-50 px-3 py-1.5 text-xs font-medium text-white transition-colors cursor-pointer"
                          >
                            <RotateCw
                              className={`h-3.5 w-3.5 ${busyKey === `redeploy:${p.repo}` ? "animate-spin" : ""}`}
                            />
                            Redeploy
                          </button>
                          <button
                            type="button"
                            disabled={busyKey === `rm-proj:${p.repo}`}
                            onClick={() =>
                              void runAction(`rm-proj:${p.repo}`, async () => {
                                await api.removeProject(p.repo);
                                if (expandedRepo === p.repo) setExpandedRepo(null);
                                await refreshAll();
                                flash("ok", `Proyecto ${p.repo} eliminado.`);
                              })
                            }
                            aria-label={`Eliminar ${p.repo}`}
                            className="rounded-lg border border-[#283141] hover:border-rose-500/40 hover:text-rose-300 p-1.5 text-slate-400 transition-colors cursor-pointer"
                          >
                            <Trash2 className="h-3.5 w-3.5" />
                          </button>
                        </div>
                      </div>

                      {open && (
                        <div className="border-t border-[#222936] bg-[#0b0e13] px-4 py-4 grid grid-cols-1 lg:grid-cols-3 gap-6">
                          {/* Branch */}
                          <div className="space-y-3">
                            <h3 className="text-xs font-medium text-slate-300 flex items-center gap-1.5">
                              <GitBranch className="h-3.5 w-3.5 text-slate-400" />
                              Rama objetivo
                            </h3>
                            <form
                              onSubmit={(e) => {
                                e.preventDefault();
                                void runAction(`branch:${p.repo}`, async () => {
                                  await api.setBranch(p.repo, branchDraft);
                                  await refreshAll();
                                  flash("ok", `Rama de ${p.repo} cambiada a ${branchDraft}.`);
                                });
                              }}
                              className="flex gap-2"
                            >
                              <input
                                type="text"
                                value={branchDraft}
                                onChange={(e) => setBranchDraft(e.target.value)}
                                className="flex-1 rounded-lg border border-[#283141] bg-[#11161f] px-2.5 py-1.5 text-xs font-mono text-white"
                              />
                              <button
                                type="submit"
                                disabled={!branchDraft.trim() || busyKey === `branch:${p.repo}`}
                                className="rounded-lg border border-[#283141] bg-[#161d29] hover:bg-[#1e2736] px-3 py-1.5 text-xs font-medium text-white cursor-pointer"
                              >
                                Guardar
                              </button>
                            </form>

                            <div className="pt-2">
                              <h4 className="text-xs font-medium text-slate-400 mb-2">Últimos deploys</h4>
                              {(projectDeploys[p.repo] ?? []).length === 0 ? (
                                <p className="text-xs text-slate-500">Sin deploys aún.</p>
                              ) : (
                                <ul className="space-y-1.5">
                                  {(projectDeploys[p.repo] ?? []).slice(0, 5).map((d) => (
                                    <li key={d.id} className="flex items-center justify-between gap-2 text-xs">
                                      <span className="font-mono text-slate-300">{d.commit.slice(0, 8)}</span>
                                      <span className={`px-1.5 py-0.5 rounded border text-[11px] ${statusClass(d.status)}`}>
                                        {d.status}
                                      </span>
                                      <span className="text-slate-500 tabular-nums">{formatDate(d.started_at)}</span>
                                    </li>
                                  ))}
                                </ul>
                              )}
                            </div>
                          </div>

                          {/* Env vars */}
                          <div className="space-y-3">
                            <h3 className="text-xs font-medium text-slate-300 flex items-center gap-1.5">
                              <KeyRound className="h-3.5 w-3.5 text-slate-400" />
                              Variables de entorno
                            </h3>
                            <form
                              onSubmit={(e) => {
                                e.preventDefault();
                                void runAction(`env:${p.repo}`, async () => {
                                  await api.setEnv(p.repo, envKey.trim(), envVal);
                                  setEnvKey("");
                                  setEnvVal("");
                                  await refreshAll();
                                  flash("ok", `Variable guardada en ${p.repo}.`);
                                });
                              }}
                              className="space-y-2"
                            >
                              <div className="grid grid-cols-2 gap-2">
                                <input
                                  type="text"
                                  value={envKey}
                                  onChange={(e) => setEnvKey(e.target.value)}
                                  placeholder="CLAVE"
                                  className="rounded-lg border border-[#283141] bg-[#11161f] px-2.5 py-1.5 text-xs font-mono text-white placeholder:text-slate-500"
                                />
                                <input
                                  type="password"
                                  value={envVal}
                                  onChange={(e) => setEnvVal(e.target.value)}
                                  placeholder="VALOR"
                                  className="rounded-lg border border-[#283141] bg-[#11161f] px-2.5 py-1.5 text-xs font-mono text-white placeholder:text-slate-500"
                                />
                              </div>
                              <button
                                type="submit"
                                disabled={!envKey.trim() || busyKey === `env:${p.repo}`}
                                className="rounded-lg border border-[#283141] bg-[#161d29] hover:bg-[#1e2736] px-3 py-1.5 text-xs font-medium text-white cursor-pointer"
                              >
                                Guardar variable
                              </button>
                            </form>

                            {(p.env_keys ?? []).length === 0 ? (
                              <p className="text-xs text-slate-500">Sin variables configuradas.</p>
                            ) : (
                              <ul className="divide-y divide-[#1d2430] border border-[#1d2430] rounded-lg">
                                {(p.env_keys ?? []).map((k) => (
                                  <li key={k} className="flex items-center justify-between px-2.5 py-1.5 text-xs">
                                    <span className="font-mono text-slate-200">{k}</span>
                                    <button
                                      type="button"
                                      onClick={() =>
                                        void runAction(`unset:${p.repo}:${k}`, async () => {
                                          await api.unsetEnv(p.repo, k);
                                          await refreshAll();
                                          flash("ok", `Variable ${k} eliminada.`);
                                        })
                                      }
                                      className="text-slate-400 hover:text-rose-300 cursor-pointer"
                                    >
                                      Quitar
                                    </button>
                                  </li>
                                ))}
                              </ul>
                            )}
                          </div>

                          {/* Volumes */}
                          <div className="space-y-3">
                            <h3 className="text-xs font-medium text-slate-300 flex items-center gap-1.5">
                              <HardDrive className="h-3.5 w-3.5 text-slate-400" />
                              Volúmenes persistentes
                            </h3>
                            <form
                              onSubmit={(e) => {
                                e.preventDefault();
                                void runAction(`vol:${p.repo}`, async () => {
                                  await api.addVolume(p.repo, volDraft);
                                  setVolDraft("");
                                  await refreshAll();
                                  flash("ok", `Volumen añadido a ${p.repo}.`);
                                });
                              }}
                              className="flex gap-2"
                            >
                              <input
                                type="text"
                                value={volDraft}
                                onChange={(e) => setVolDraft(e.target.value)}
                                placeholder="datos:/app/data"
                                className="flex-1 rounded-lg border border-[#283141] bg-[#11161f] px-2.5 py-1.5 text-xs font-mono text-white placeholder:text-slate-500"
                              />
                              <button
                                type="submit"
                                disabled={!volDraft.trim() || busyKey === `vol:${p.repo}`}
                                className="rounded-lg border border-[#283141] bg-[#161d29] hover:bg-[#1e2736] px-3 py-1.5 text-xs font-medium text-white cursor-pointer"
                              >
                                Añadir
                              </button>
                            </form>

                            {(p.volumes ?? []).length === 0 ? (
                              <p className="text-xs text-slate-500">Sin volúmenes configurados.</p>
                            ) : (
                              <ul className="divide-y divide-[#1d2430] border border-[#1d2430] rounded-lg">
                                {(p.volumes ?? []).map((v) => (
                                  <li key={v} className="flex items-center justify-between px-2.5 py-1.5 text-xs">
                                    <span className="font-mono text-slate-200 truncate">{v}</span>
                                    <button
                                      type="button"
                                      onClick={() =>
                                        void runAction(`rmvol:${p.repo}:${v}`, async () => {
                                          await api.removeVolume(p.repo, v);
                                          await refreshAll();
                                          flash("ok", `Volumen ${v} eliminado.`);
                                        })
                                      }
                                      className="text-slate-400 hover:text-rose-300 shrink-0 ml-2 cursor-pointer"
                                    >
                                      Quitar
                                    </button>
                                  </li>
                                ))}
                              </ul>
                            )}
                          </div>
                        </div>
                      )}
                    </div>
                  );
                })}
              </div>
            )}
          </section>
        )}

        {tab === "containers" && (
          <section className="space-y-6">
            <form
              onSubmit={(e) => {
                e.preventDefault();
                void runAction("deploy-ctr", async () => {
                  await api.deployContainer(ctrName.trim(), ctrImage.trim(), ctrPort.trim());
                  setCtrName("");
                  setCtrImage("");
                  setCtrPort("");
                  await refreshAll();
                  flash("ok", `Contenedor desplegado.`);
                });
              }}
              className="border border-[#222936] bg-[#11161f] rounded-xl p-4"
            >
              <h2 className="text-sm font-medium text-white mb-3">Desplegar imagen manual</h2>
              <div className="grid grid-cols-1 md:grid-cols-[180px_1fr_160px_auto] gap-2.5">
                <input
                  type="text"
                  value={ctrName}
                  onChange={(e) => setCtrName(e.target.value)}
                  placeholder="Nombre (mi-nginx)"
                  className="rounded-lg border border-[#283141] bg-[#0b0e13] px-3 py-2 text-sm text-white placeholder:text-slate-500"
                />
                <input
                  type="text"
                  value={ctrImage}
                  onChange={(e) => setCtrImage(e.target.value)}
                  placeholder="Imagen (nginx:alpine)"
                  className="rounded-lg border border-[#283141] bg-[#0b0e13] px-3 py-2 text-sm font-mono text-white placeholder:text-slate-500"
                />
                <input
                  type="text"
                  value={ctrPort}
                  onChange={(e) => setCtrPort(e.target.value)}
                  placeholder="Puerto (8081:80)"
                  className="rounded-lg border border-[#283141] bg-[#0b0e13] px-3 py-2 text-sm font-mono text-white placeholder:text-slate-500"
                />
                <button
                  type="submit"
                  disabled={!ctrName.trim() || !ctrImage.trim() || busyKey === "deploy-ctr"}
                  className="inline-flex items-center justify-center gap-1.5 rounded-lg bg-blue-600 hover:bg-blue-500 disabled:opacity-50 px-4 py-2 text-sm font-medium text-white transition-colors cursor-pointer"
                >
                  <Plus className="h-4 w-4" />
                  Desplegar
                </button>
              </div>
            </form>

            {containers.length === 0 ? (
              <div className="border border-[#222936] rounded-xl p-8 text-center">
                <p className="text-sm text-slate-300">No hay contenedores gestionados por Ctiral.</p>
                <p className="mt-1 text-xs text-slate-400">Despliega una imagen arriba o haz push a un proyecto.</p>
              </div>
            ) : (
              <div className="border border-[#222936] rounded-xl overflow-x-auto">
                <table className="w-full text-left text-sm">
                  <thead className="bg-[#11161f] text-xs text-slate-400 border-b border-[#222936]">
                    <tr>
                      <th className="px-4 py-2.5 font-medium">Nombre</th>
                      <th className="px-4 py-2.5 font-medium">Imagen</th>
                      <th className="px-4 py-2.5 font-medium">Estado</th>
                      <th className="px-4 py-2.5 font-medium">Puertos</th>
                      <th className="px-4 py-2.5 font-medium text-right">Acciones</th>
                    </tr>
                  </thead>
                  <tbody className="divide-y divide-[#222936]">
                    {containers.map((c) => (
                      <tr key={c.name} className="hover:bg-[#131a26]">
                        <td className="px-4 py-3 font-mono text-white">{c.name}</td>
                        <td className="px-4 py-3 font-mono text-xs text-slate-300">{c.image}</td>
                        <td className="px-4 py-3">
                          <span className={`inline-block px-2 py-0.5 rounded border text-xs ${statusClass(c.status)}`}>
                            {c.status}
                          </span>
                        </td>
                        <td className="px-4 py-3 font-mono text-xs text-slate-400">{c.ports || "—"}</td>
                        <td className="px-4 py-3">
                          <div className="flex items-center justify-end gap-1.5">
                            <button
                              type="button"
                              title="Iniciar"
                              onClick={() =>
                                void runAction(`start:${c.name}`, async () => {
                                  await api.startContainer(c.name);
                                  await refreshAll();
                                  flash("ok", `Contenedor ${c.name} iniciado.`);
                                })
                              }
                              className="rounded-md border border-[#283141] hover:border-emerald-500/40 hover:text-emerald-300 p-1.5 text-slate-300 cursor-pointer"
                            >
                              <Play className="h-3.5 w-3.5" />
                            </button>
                            <button
                              type="button"
                              title="Detener"
                              onClick={() =>
                                void runAction(`stop:${c.name}`, async () => {
                                  await api.stopContainer(c.name);
                                  await refreshAll();
                                  flash("ok", `Contenedor ${c.name} detenido.`);
                                })
                              }
                              className="rounded-md border border-[#283141] hover:border-amber-500/40 hover:text-amber-300 p-1.5 text-slate-300 cursor-pointer"
                            >
                              <Square className="h-3.5 w-3.5" />
                            </button>
                            <button
                              type="button"
                              title="Ver logs"
                              onClick={() =>
                                void runAction(`logs:${c.name}`, async () => {
                                  const res = await api.getContainerLogs(c.name);
                                  setLogsFor({ name: c.name, logs: res.logs || "(sin salida)" });
                                })
                              }
                              className="rounded-md border border-[#283141] hover:border-blue-500/40 hover:text-blue-300 p-1.5 text-slate-300 cursor-pointer"
                            >
                              <Terminal className="h-3.5 w-3.5" />
                            </button>
                            <button
                              type="button"
                              title="Eliminar"
                              onClick={() =>
                                void runAction(`rm:${c.name}`, async () => {
                                  await api.removeContainer(c.name);
                                  if (logsFor?.name === c.name) setLogsFor(null);
                                  await refreshAll();
                                  flash("ok", `Contenedor ${c.name} eliminado.`);
                                })
                              }
                              className="rounded-md border border-[#283141] hover:border-rose-500/40 hover:text-rose-300 p-1.5 text-slate-300 cursor-pointer"
                            >
                              <Trash2 className="h-3.5 w-3.5" />
                            </button>
                          </div>
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            )}

            {logsFor && (
              <div className="border border-[#222936] bg-[#0d1117] rounded-xl overflow-hidden">
                <div className="flex items-center justify-between px-4 py-2.5 bg-[#11161f] border-b border-[#222936]">
                  <span className="text-xs font-mono text-slate-200">Logs de {logsFor.name} (últimas 200 líneas)</span>
                  <button
                    type="button"
                    onClick={() => setLogsFor(null)}
                    className="text-slate-400 hover:text-white cursor-pointer"
                    aria-label="Cerrar logs"
                  >
                    <X className="h-4 w-4" />
                  </button>
                </div>
                <pre className="p-4 text-xs font-mono text-slate-300 overflow-x-auto max-h-96 whitespace-pre-wrap">
                  {logsFor.logs}
                </pre>
              </div>
            )}
          </section>
        )}

        {tab === "history" && (
          <section>
            {deploys.length === 0 ? (
              <div className="border border-[#222936] rounded-xl p-8 text-center">
                <p className="text-sm text-slate-300">Aún no hay despliegues en el historial SQLite.</p>
                <p className="mt-1 text-xs text-slate-400">
                  Lanza un Redeploy desde Proyectos o haz git push a un repositorio registrado.
                </p>
              </div>
            ) : (
              <div className="border border-[#222936] rounded-xl overflow-x-auto">
                <table className="w-full text-left text-sm">
                  <thead className="bg-[#11161f] text-xs text-slate-400 border-b border-[#222936]">
                    <tr>
                      <th className="px-4 py-2.5 font-medium">#</th>
                      <th className="px-4 py-2.5 font-medium">Proyecto</th>
                      <th className="px-4 py-2.5 font-medium">Rama</th>
                      <th className="px-4 py-2.5 font-medium">Commit</th>
                      <th className="px-4 py-2.5 font-medium">Origen</th>
                      <th className="px-4 py-2.5 font-medium">Estado</th>
                      <th className="px-4 py-2.5 font-medium">Fecha</th>
                      <th className="px-4 py-2.5 font-medium">Detalle</th>
                    </tr>
                  </thead>
                  <tbody className="divide-y divide-[#222936]">
                    {deploys.map((d) => (
                      <tr key={d.id} className="hover:bg-[#131a26]">
                        <td className="px-4 py-2.5 font-mono text-xs text-slate-400 tabular-nums">{d.id}</td>
                        <td className="px-4 py-2.5 text-white font-medium">{d.repo}</td>
                        <td className="px-4 py-2.5 font-mono text-xs text-slate-300">{d.branch}</td>
                        <td className="px-4 py-2.5 font-mono text-xs text-slate-300">{d.commit.slice(0, 12)}</td>
                        <td className="px-4 py-2.5 text-xs text-slate-400">{d.source}</td>
                        <td className="px-4 py-2.5">
                          <span className={`inline-block px-2 py-0.5 rounded border text-xs ${statusClass(d.status)}`}>
                            {d.status}
                          </span>
                        </td>
                        <td className="px-4 py-2.5 text-xs text-slate-400 tabular-nums whitespace-nowrap">
                          {formatDate(d.started_at)}
                        </td>
                        <td className="px-4 py-2.5 text-xs text-rose-300 max-w-xs truncate" title={d.error || ""}>
                          {d.error || "—"}
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            )}
          </section>
        )}

        {tab === "settings" && (
          <section className="grid grid-cols-1 lg:grid-cols-2 gap-6">
            <form
              onSubmit={(e) => {
                e.preventDefault();
                void runAction("gh-login", async () => {
                  const res = await api.startGitHubLogin(publicUrl.trim(), appName.trim());
                  setSetupUrl(res.setup_url);
                  flash("ok", `Configuración lista para ${res.app_name}. Abre el enlace para crear tu GitHub App.`);
                });
              }}
              className="border border-[#222936] bg-[#11161f] rounded-xl p-5 space-y-4"
            >
              <div>
                <h2 className="text-sm font-medium text-white">Conectar GitHub App</h2>
                <p className="mt-1 text-xs text-slate-400">
                  Activa el flujo GitHub App Manifest directamente en el servidor en ejecución.
                </p>
              </div>
              <div>
                <label htmlFor="gh-url" className="block text-xs text-slate-300 mb-1.5">
                  URL pública HTTPS
                </label>
                <input
                  id="gh-url"
                  type="url"
                  value={publicUrl}
                  onChange={(e) => setPublicUrl(e.target.value)}
                  placeholder="https://deploy.tudominio.com"
                  className="w-full rounded-lg border border-[#283141] bg-[#0b0e13] px-3 py-2 text-sm text-white placeholder:text-slate-500"
                />
              </div>
              <div>
                <label htmlFor="gh-name" className="block text-xs text-slate-300 mb-1.5">
                  Nombre de la App (opcional)
                </label>
                <input
                  id="gh-name"
                  type="text"
                  value={appName}
                  onChange={(e) => setAppName(e.target.value)}
                  placeholder="ctiral-mi-servidor"
                  className="w-full rounded-lg border border-[#283141] bg-[#0b0e13] px-3 py-2 text-sm text-white placeholder:text-slate-500"
                />
              </div>
              <button
                type="submit"
                disabled={!publicUrl.trim() || busyKey === "gh-login"}
                className="rounded-lg bg-blue-600 hover:bg-blue-500 disabled:opacity-50 px-4 py-2 text-sm font-medium text-white cursor-pointer"
              >
                Generar enlace de setup
              </button>

              {setupUrl && (
                <div className="rounded-lg border border-blue-500/30 bg-blue-500/10 p-3 text-xs">
                  <p className="text-slate-300 mb-1">Abre este enlace en tu navegador:</p>
                  <a
                    href={setupUrl}
                    target="_blank"
                    rel="noreferrer"
                    className="font-mono text-blue-300 underline break-all"
                  >
                    {setupUrl}
                  </a>
                </div>
              )}
            </form>

            <form onSubmit={onSaveBaseUrl} className="border border-[#222936] bg-[#11161f] rounded-xl p-5 space-y-4">
              <div>
                <h2 className="text-sm font-medium text-white">Conexión a la API</h2>
                <p className="mt-1 text-xs text-slate-400">
                  Sesión activa como <strong className="text-slate-200">{currentUser || "admin"}</strong> mediante cookie HttpOnly.
                </p>
              </div>
              <div>
                <label htmlFor="cfg-url" className="block text-xs text-slate-300 mb-1.5">
                  URL base de la API
                </label>
                <input
                  id="cfg-url"
                  type="url"
                  value={baseUrlInput}
                  onChange={(e) => setBaseUrlInput(e.target.value)}
                  placeholder="Vacío para usar mismo dominio (/api)"
                  className="w-full rounded-lg border border-[#283141] bg-[#0b0e13] px-3 py-2 text-sm text-white placeholder:text-slate-500"
                />
              </div>
              <p className="text-xs text-slate-400">
                Para cambiar la contraseña, ejecuta <code className="font-mono text-slate-300">./ctiral set-password</code> en el servidor.
              </p>
              <button
                type="submit"
                className="rounded-lg border border-[#283141] bg-[#161d29] hover:bg-[#1e2736] px-4 py-2 text-sm font-medium text-white cursor-pointer"
              >
                Guardar URL
              </button>
            </form>
          </section>
        )}
      </main>
    </div>
  );
}
