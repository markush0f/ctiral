import { memo, useEffect, useMemo, useState } from "react";
import type { ApiClient, GitHubRepoItem } from "../lib/api";
import { Select, type SelectOption } from "./Select";

interface RepoInputProps {
  api: ApiClient;
  value: string;
  onChange: (value: string) => void;
  registeredRepos?: string[];
  disabled?: boolean;
}

export const RepoInput = memo(function RepoInput({
  api,
  value,
  onChange,
  registeredRepos,
  disabled = false,
}: RepoInputProps) {
  const [repos, setRepos] = useState<GitHubRepoItem[]>([]);
  const [loading, setLoading] = useState(true);

  useEffect(() => {
    let active = true;
    setLoading(true);
    void (async () => {
      try {
        const res = await api.listGitHubRepos();
        if (active) setRepos(res.repos ?? []);
      } catch {
        // GitHub App not configured or unreachable: fall back to manual text input
        if (active) setRepos([]);
      } finally {
        if (active) setLoading(false);
      }
    })();
    return () => {
      active = false;
    };
  }, [api]);

  const options = useMemo<SelectOption[]>(() => {
    const registeredSet = registeredRepos ? new Set(registeredRepos.map((r) => r.toLowerCase())) : null;
    return repos.map((r) => {
      const isRegistered = registeredSet ? registeredSet.has(r.repo.toLowerCase()) : r.registered;
      return {
        value: r.repo,
        label: r.repo,
        badge: isRegistered ? "registrado" : undefined,
      };
    });
  }, [repos, registeredRepos]);

  if (loading || options.length > 0) {
    return (
      <Select
        options={options}
        value={value}
        onChange={onChange}
        loading={loading}
        loadingText="Cargando repositorios de GitHub..."
        placeholder="Selecciona un repositorio..."
        searchable
        searchPlaceholder="Filtrar repositorios..."
        emptyText="No coincide ningún repositorio"
        ariaLabel="Repositorio de GitHub"
        disabled={disabled}
      />
    );
  }

  return (
    <input
      type="text"
      aria-label="Repositorio de GitHub"
      value={value}
      onChange={(e) => onChange(e.target.value)}
      disabled={disabled}
      placeholder="OWNER/REPO o https://github.com/OWNER/REPO"
      className="rounded-lg border border-[#283141] bg-[#0b0e13] px-3 py-2 text-sm text-white placeholder:text-slate-500 hover:border-[#39465c] focus:border-blue-500 transition-colors disabled:opacity-50"
    />
  );
});
