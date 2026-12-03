import { memo } from "react";
import { formatDate, statusClass, type DeployRecord } from "../lib/api";

interface HistoryTabProps {
  deploys: DeployRecord[];
}

const HistoryTab = memo(function HistoryTab({ deploys }: HistoryTabProps) {
  if (deploys.length === 0) {
    return (
      <section className="border border-[#222936] rounded-xl p-8 text-center">
        <p className="text-sm text-slate-300">Aún no hay despliegues en el historial SQLite.</p>
        <p className="mt-1 text-xs text-slate-400">
          Lanza un Redeploy desde Proyectos o haz git push a un repositorio registrado.
        </p>
      </section>
    );
  }

  return (
    <section className="border border-[#222936] rounded-xl overflow-x-auto">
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
            <tr key={d.id} className="hover:bg-[#131a26] cv-row">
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
    </section>
  );
});

export default HistoryTab;
