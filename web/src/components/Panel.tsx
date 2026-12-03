import { lazy, Suspense, startTransition, useCallback, useEffect, useMemo, useState } from "react";
import { Box, FolderGit2, History, LogOut, RefreshCw, Settings, X } from "lucide-react";
import {
  ApiError,
  createApiClient,
  loadBaseUrl,
  saveBaseUrl,
  type ContainerInfo,
  type DeployRecord,
  type ProjectInfo,
} from "../lib/api";
import { ProjectsTab } from "./ProjectsTab";

const ContainersTab = lazy(() => import("./ContainersTab"));
const HistoryTab = lazy(() => import("./HistoryTab"));
const SettingsTab = lazy(() => import("./SettingsTab"));

type Tab = "projects" | "containers" | "history" | "settings";

const TAB_TITLES: Record<Tab, string> = {
  projects: "Proyectos",
  containers: "Contenedores",
  history: "Historial de despliegues",
  settings: "GitHub y conexión",
};

const TAB_FALLBACK = (
  <div className="border border-[#222936] bg-[#11161f] rounded-xl p-6 space-y-3 animate-pulse">
    <div className="h-4 w-40 rounded bg-[#1d2533]" />
    <div className="h-10 w-full rounded bg-[#161d29]" />
    <div className="h-10 w-full rounded bg-[#161d29]" />
  </div>
);

export default function Panel() {
  const [baseUrl, setBaseUrl] = useState<string>(() => loadBaseUrl());
  const [hydrated, setHydrated] = useState(false);
  const [connected, setConnected] = useState(false);
  const [adminConfigured, setAdminConfigured] = useState(true);
  const [currentUser, setCurrentUser] = useState("");
  const [tab, setTab] = useState<Tab>("projects");

  const [notice, setNotice] = useState<{ kind: "ok" | "err"; text: string } | null>(null);
  const [loading, setLoading] = useState(false);
  const [busyKey, setBusyKey] = useState<string | null>(null);

  const [projects, setProjects] = useState<ProjectInfo[]>([]);
  const [containers, setContainers] = useState<ContainerInfo[]>([]);
  const [deploys, setDeploys] = useState<DeployRecord[]>([]);

  const [usernameInput, setUsernameInput] = useState("admin");
  const [passwordInput, setPasswordInput] = useState("");
  const [baseUrlInput, setBaseUrlInput] = useState<string>(() => loadBaseUrl());

  const api = useMemo(() => createApiClient(baseUrl), [baseUrl]);

  useEffect(() => {
    const saved = loadBaseUrl();
    setBaseUrl(saved);
    setBaseUrlInput(saved);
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
        startTransition(() => {
          setProjects(projRes.projects ?? []);
          setContainers(ctrRes.containers ?? []);
          setDeploys(depRes.deploys ?? []);
          setConnected(true);
        });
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
    const client = createApiClient(baseUrl);
    void (async () => {
      try {
        const me = await client.authMe();
        if (!active) return;
        setAdminConfigured(me.admin_configured);
        if (me.authenticated) {
          setCurrentUser(me.username ?? "admin");
          await refreshAll(client);
        }
      } catch {
        // Server unreachable until user logs in or adjusts API URL
      }
    })();
    return () => {
      active = false;
    };
  }, [hydrated, baseUrl, refreshAll]);

  const runAction = useCallback(
    async (key: string, fn: () => Promise<void>) => {
      setBusyKey(key);
      setNotice(null);
      try {
        await fn();
      } catch (err) {
        handleError(err);
      } finally {
        setBusyKey(null);
      }
    },
    [handleError],
  );

  async function onLogin(e: React.SyntheticEvent<HTMLFormElement>) {
    e.preventDefault();
    if (!usernameInput.trim() || !passwordInput) {
      flash("err", "Introduce usuario y contraseña.");
      return;
    }
    const cleanUrl = saveBaseUrl(baseUrlInput);
    setNotice(null);
    setLoading(true);
    setBaseUrl(cleanUrl);
    const client = createApiClient(cleanUrl);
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

  const onSaveBaseUrl = useCallback(
    async (nextBaseUrl: string) => {
      const cleanUrl = saveBaseUrl(nextBaseUrl);
      setBaseUrl(cleanUrl);
      setBaseUrlInput(cleanUrl);
      await refreshAll(createApiClient(cleanUrl));
      flash("ok", "URL de API actualizada.");
    },
    [refreshAll, flash],
  );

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

          {notice ? (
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
          ) : null}

          {!adminConfigured ? (
            <div className="mb-4 rounded-lg border border-amber-500/35 bg-amber-500/10 px-3 py-2 text-xs text-amber-200">
              Aún no hay usuario admin en el servidor. Ejecuta <code className="font-mono">./ctiral set-password</code>{" "}
              para crearlo.
            </div>
          ) : null}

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
                  startTransition(() => {
                    setTab(item.id);
                    setNotice(null);
                  });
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
                {item.count !== undefined ? (
                  <span className="tabular-nums text-xs text-slate-400">{item.count}</span>
                ) : null}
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
          <h1 className="text-xl font-semibold tracking-tight text-white">{TAB_TITLES[tab]}</h1>
          <div className="flex items-center gap-2">
            <button
              type="button"
              onClick={() => void refreshAll()}
              disabled={loading}
              className="inline-flex items-center gap-1.5 rounded-lg border border-[#283141] bg-[#11161f] hover:bg-[#19212e] disabled:opacity-50 px-3 py-1.5 text-xs font-medium text-slate-200 transition-colors cursor-pointer"
            >
              <span className={`inline-flex ${loading ? "animate-spin" : ""}`}>
                <RefreshCw className="h-3.5 w-3.5" />
              </span>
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

        {notice ? (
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
        ) : null}

        {tab === "projects" ? (
          <ProjectsTab
            api={api}
            projects={projects}
            busyKey={busyKey}
            runAction={runAction}
            refreshAll={refreshAll}
            flash={flash}
          />
        ) : (
          <Suspense fallback={TAB_FALLBACK}>
            {tab === "containers" ? (
              <ContainersTab
                api={api}
                containers={containers}
                busyKey={busyKey}
                runAction={runAction}
                refreshAll={refreshAll}
                flash={flash}
              />
            ) : tab === "history" ? (
              <HistoryTab deploys={deploys} />
            ) : (
              <SettingsTab
                api={api}
                currentUser={currentUser}
                baseUrl={baseUrl}
                busyKey={busyKey}
                runAction={runAction}
                onSaveBaseUrl={onSaveBaseUrl}
                flash={flash}
              />
            )}
          </Suspense>
        )}
      </main>
    </div>
  );
}
