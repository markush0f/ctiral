import { memo, useState } from "react";
import { Play, Plus, Square, Terminal, Trash2, X } from "lucide-react";
import { statusClass, type ApiClient, type ContainerInfo } from "../lib/api";

interface ContainersTabProps {
  api: ApiClient;
  containers: ContainerInfo[];
  busyKey: string | null;
  runAction: (key: string, fn: () => Promise<void>) => Promise<void>;
  refreshAll: () => Promise<void>;
  flash: (kind: "ok" | "err", text: string) => void;
}

const ContainersTab = memo(function ContainersTab({
  api,
  containers,
  busyKey,
  runAction,
  refreshAll,
  flash,
}: ContainersTabProps) {
  const [ctrName, setCtrName] = useState("");
  const [ctrImage, setCtrImage] = useState("");
  const [ctrPort, setCtrPort] = useState("");
  const [logsFor, setLogsFor] = useState<{ name: string; logs: string } | null>(null);

  return (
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
            flash("ok", "Contenedor desplegado.");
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
                <tr key={c.name} className="hover:bg-[#131a26] cv-row">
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
                            setLogsFor((prev) => (prev?.name === c.name ? null : prev));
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

      {logsFor ? (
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
      ) : null}
    </section>
  );
});

export default ContainersTab;
