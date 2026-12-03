import { memo, useState } from "react";
import type { ApiClient } from "../lib/api";

interface SettingsTabProps {
  api: ApiClient;
  currentUser: string;
  baseUrl: string;
  busyKey: string | null;
  runAction: (key: string, fn: () => Promise<void>) => Promise<void>;
  onSaveBaseUrl: (nextBaseUrl: string) => Promise<void>;
  flash: (kind: "ok" | "err", text: string) => void;
}

const SettingsTab = memo(function SettingsTab({
  api,
  currentUser,
  baseUrl,
  busyKey,
  runAction,
  onSaveBaseUrl,
  flash,
}: SettingsTabProps) {
  const [publicUrl, setPublicUrl] = useState("");
  const [appName, setAppName] = useState("");
  const [setupUrl, setSetupUrl] = useState("");
  const [baseUrlInput, setBaseUrlInput] = useState(baseUrl);

  return (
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

        {setupUrl ? (
          <div className="rounded-lg border border-blue-500/30 bg-blue-500/10 p-3 text-xs">
            <p className="text-slate-300 mb-1">Abre este enlace en tu navegador:</p>
            <a href={setupUrl} target="_blank" rel="noreferrer" className="font-mono text-blue-300 underline break-all">
              {setupUrl}
            </a>
          </div>
        ) : null}
      </form>

      <form
        onSubmit={(e) => {
          e.preventDefault();
          void onSaveBaseUrl(baseUrlInput);
        }}
        className="border border-[#222936] bg-[#11161f] rounded-xl p-5 space-y-4"
      >
        <div>
          <h2 className="text-sm font-medium text-white">Conexión a la API</h2>
          <p className="mt-1 text-xs text-slate-400">
            Sesión activa como <strong className="text-slate-200">{currentUser || "admin"}</strong> mediante cookie
            HttpOnly.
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
          Para cambiar la contraseña, ejecuta <code className="font-mono text-slate-300">./ctiral set-password</code> en
          el servidor.
        </p>
        <button
          type="submit"
          className="rounded-lg border border-[#283141] bg-[#161d29] hover:bg-[#1e2736] px-4 py-2 text-sm font-medium text-white cursor-pointer"
        >
          Guardar URL
        </button>
      </form>
    </section>
  );
});

export default SettingsTab;
