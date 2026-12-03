import { memo, useMemo, useState } from "react";
import {
  ChevronDown,
  ChevronRight,
  GitBranch,
  HardDrive,
  KeyRound,
  Plus,
  RotateCw,
  Trash2,
} from "lucide-react";
import {
  formatDate,
  statusClass,
  type ApiClient,
  type DeployRecord,
  type ProjectInfo,
} from "../lib/api";
import { RepoInput } from "./RepoInput";

interface ProjectsTabProps {
  api: ApiClient;
  projects: ProjectInfo[];
  busyKey: string | null;
  runAction: (key: string, fn: () => Promise<void>) => Promise<void>;
  refreshAll: () => Promise<void>;
  flash: (kind: "ok" | "err", text: string) => void;
}

export const ProjectsTab = memo(function ProjectsTab({
  api,
  projects,
  busyKey,
  runAction,
  refreshAll,
  flash,
}: ProjectsTabProps) {
  const [newRepo, setNewRepo] = useState("");
  const [newRepoPort, setNewRepoPort] = useState("");
  const [expandedRepo, setExpandedRepo] = useState<string | null>(null);
  const [projectDeploys, setProjectDeploys] = useState<Record<string, DeployRecord[]>>({});

  const registeredRepos = useMemo(() => projects.map((p) => p.repo), [projects]);

  const [branchDraft, setBranchDraft] = useState("");
  const [envKey, setEnvKey] = useState("");
  const [envVal, setEnvVal] = useState("");
  const [volDraft, setVolDraft] = useState("");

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
      // Non-fatal: panel stays usable without inline history
    }
  }

  return (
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
        <h2 className="text-sm font-medium text-white mb-3">Registrar repositorio</h2>
        <div className="grid grid-cols-1 md:grid-cols-[1fr_180px_auto] gap-2.5">
          <RepoInput
            api={api}
            value={newRepo}
            onChange={setNewRepo}
            registeredRepos={registeredRepos}
            disabled={busyKey === "add-project"}
          />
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
            const envKeys = p.env_keys ?? [];
            const volumes = p.volumes ?? [];
            const recent = projectDeploys[p.repo] ?? [];
            const redeploying = busyKey === `redeploy:${p.repo}`;

            return (
              <div key={p.repo} className="bg-[#0e131b] cv-row">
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
                        <span>{envKeys.length} env</span>
                        <span>{volumes.length} vol</span>
                      </div>
                    </div>
                  </button>

                  <div className="flex items-center gap-2">
                    <button
                      type="button"
                      disabled={redeploying}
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
                      <span className={`inline-flex ${redeploying ? "animate-spin" : ""}`}>
                        <RotateCw className="h-3.5 w-3.5" />
                      </span>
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

                {open ? (
                  <div className="border-t border-[#222936] bg-[#0b0e13] px-4 py-4 grid grid-cols-1 lg:grid-cols-3 gap-6">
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
                        {recent.length === 0 ? (
                          <p className="text-xs text-slate-500">Sin deploys aún.</p>
                        ) : (
                          <ul className="space-y-1.5">
                            {recent.slice(0, 5).map((d) => (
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

                      {envKeys.length === 0 ? (
                        <p className="text-xs text-slate-500">Sin variables configuradas.</p>
                      ) : (
                        <ul className="divide-y divide-[#1d2430] border border-[#1d2430] rounded-lg">
                          {envKeys.map((k) => (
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

                      {volumes.length === 0 ? (
                        <p className="text-xs text-slate-500">Sin volúmenes configurados.</p>
                      ) : (
                        <ul className="divide-y divide-[#1d2430] border border-[#1d2430] rounded-lg">
                          {volumes.map((v) => (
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
                ) : null}
              </div>
            );
          })}
        </div>
      )}
    </section>
  );
});
