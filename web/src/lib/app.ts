import {
  apiFetch,
  setToken,
  type CheckResult,
  type ContainerInfo,
  type ConvertedService,
  type DeployRecord,
  type DeployStepRecord,
  type NginxRoute,
  type PairNewResponse,
  type ProjectInfo,
} from './api';

interface AppState {
  view: 'projects' | 'containers' | 'deploys' | 'proxy' | 'settings';
  projects: ProjectInfo[];
  containers: ContainerInfo[];
  checks: Record<string, CheckResult>;
  deploys: DeployRecord[];
  nginxRoutes: NginxRoute[];
}

const state: AppState = {
  view: 'projects',
  projects: [],
  containers: [],
  checks: {},
  deploys: [],
  nginxRoutes: [],
};

function byId<T extends HTMLElement = HTMLElement>(id: string): T {
  const node = document.getElementById(id);
  if (!node) throw new Error(`Missing element #${id}`);
  return node as T;
}

type ElAttrs = {
  class?: string;
  text?: string;
  type?: string;
  placeholder?: string;
  hidden?: boolean;
  required?: boolean;
  onclick?: (ev: Event) => void;
  onsubmit?: (ev: Event) => void;
};

function el<K extends keyof HTMLElementTagNameMap>(
  tag: K,
  attrs: ElAttrs = {},
  children: Array<Node | string | null | undefined> = [],
): HTMLElementTagNameMap[K] {
  const node = document.createElement(tag);
  if (attrs.class) node.className = attrs.class;
  if (attrs.text !== undefined) node.textContent = attrs.text;
  if (attrs.type) node.setAttribute('type', attrs.type);
  if (attrs.placeholder) node.setAttribute('placeholder', attrs.placeholder);
  if (attrs.hidden) node.hidden = true;
  if (attrs.required) node.setAttribute('required', '');
  if (attrs.onclick) node.addEventListener('click', attrs.onclick);
  if (attrs.onsubmit) node.addEventListener('submit', attrs.onsubmit);
  for (const child of children) {
    if (typeof child === 'string') node.appendChild(document.createTextNode(child));
    else if (child) node.appendChild(child);
  }
  return node;
}

function statusPill(status: string, label?: string): HTMLSpanElement {
  const s = (status || '').toLowerCase();
  let tone = 'border-ira-purple-soft/20 text-ira-muted bg-ira-bg';
  if (s === 'ok' || s === 'up' || s.startsWith('up ')) {
    tone = 'border-ira-ok/35 text-ira-ok bg-ira-ok/10';
  } else if (s === 'failed' || s === 'error' || s === 'detenido' || s === 'no_responde') {
    tone = 'border-ira-red/40 text-ira-red-soft bg-ira-red/10';
  } else if (s === 'running' || s === 'queued') {
    tone = 'border-ira-purple/50 text-ira-purple-soft bg-ira-purple/15';
  }
  return el('span', {
    class: `inline-flex items-center rounded-full border px-2 py-0.5 text-[11px] font-semibold tracking-tight ${tone}`,
    text: label || status || '—',
  });
}

function fmtDate(iso?: string): string {
  if (!iso) return '—';
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return iso;
  return d.toLocaleString('es-ES', { dateStyle: 'short', timeStyle: 'short' });
}

let toastTimer: number | undefined;
function showToast(msg: string, isErr = false): void {
  const node = byId('toast');
  node.textContent = msg;
  node.className = isErr
    ? 'mb-4 rounded-xl border border-ira-red/45 bg-ira-elevated px-3.5 py-2.5 text-[13px] text-ira-red-soft'
    : 'mb-4 rounded-xl border border-ira-purple-soft/30 bg-ira-elevated px-3.5 py-2.5 text-[13px] text-ira-white';
  node.hidden = false;
  window.clearTimeout(toastTimer);
  toastTimer = window.setTimeout(() => {
    node.hidden = true;
  }, 4500);
}

const BTN_PRIMARY =
  'inline-flex items-center justify-center gap-1.5 rounded-lg bg-ira-purple px-3 py-1.5 text-xs font-semibold text-ira-white transition hover:bg-ira-purple-hover disabled:opacity-45 cursor-pointer';
const BTN_SUBTLE =
  'inline-flex items-center justify-center gap-1.5 rounded-lg border border-ira-purple-soft/15 bg-ira-elevated px-2.5 py-1.5 text-xs font-semibold text-ira-white transition hover:border-ira-purple-soft/35 disabled:opacity-45 cursor-pointer';
const BTN_DANGER =
  'inline-flex items-center justify-center gap-1.5 rounded-lg px-2.5 py-1.5 text-xs font-semibold text-ira-red-soft transition hover:bg-ira-red/15 hover:text-ira-white disabled:opacity-45 cursor-pointer';
const INPUT_CLS =
  'w-full rounded-lg border border-ira-purple-soft/15 bg-ira-bg px-3 py-2 text-sm text-ira-white placeholder:text-ira-muted/55 focus:border-ira-purple focus:outline-none';
const LOG_PRE_CLS =
  'max-h-80 overflow-x-auto whitespace-pre-wrap break-words rounded-lg border border-ira-purple-soft/15 bg-ira-bg p-3 font-mono text-xs leading-relaxed text-ira-white';

async function checkHealth(): Promise<void> {
  const dot = byId('server-dot');
  try {
    const res = await fetch('/api/health');
    if (!res.ok) throw new Error();
    dot.className = 'h-2 w-2 shrink-0 rounded-full bg-ira-ok';
    dot.title = 'Servidor activo';
  } catch {
    dot.className = 'h-2 w-2 shrink-0 rounded-full bg-ira-red';
    dot.title = 'Sin conexión';
  }
}

async function refreshAll(): Promise<void> {
  const btn = byId<HTMLButtonElement>('btn-refresh');
  btn.disabled = true;
  try {
    const [projRes, contRes, checkRes, depRes, nginxRes] = await Promise.all([
      apiFetch<{ projects?: ProjectInfo[] }>('/api/projects'),
      apiFetch<{ containers?: ContainerInfo[] }>('/api/containers'),
      apiFetch<{ results?: CheckResult[] }>('/api/check').catch(() => ({ results: [] })),
      apiFetch<{ deploys?: DeployRecord[] }>('/api/deploys?limit=30'),
      apiFetch<{ routes?: NginxRoute[] }>('/api/nginx/routes').catch(() => ({ routes: [] })),
    ]);
    state.projects = projRes.projects || [];
    state.containers = contRes.containers || [];
    state.checks = {};
    for (const r of checkRes.results || []) state.checks[r.app] = r;
    state.deploys = depRes.deploys || [];
    state.nginxRoutes = nginxRes.routes || [];
    renderProjects();
    renderContainers();
    renderDeploys();
    renderNginxRoutes();
    await checkHealth();
  } catch (err) {
    showToast(err instanceof Error ? err.message : String(err), true);
  } finally {
    btn.disabled = false;
  }
}

function renderProjects(): void {
  const root = byId('projects-list');
  root.textContent = '';
  if (!state.projects.length) {
    root.appendChild(
      el('div', {
        class: 'px-4 py-10 text-center text-ira-muted',
        text: 'Sin proyectos registrados. Genera un código o añade un repositorio.',
      }),
    );
    return;
  }

  for (const p of state.projects) {
    const chk = state.checks[p.container];
    const drawer = el('div', {
      class: 'mt-3 border-t border-ira-purple-soft/15 pt-3',
      hidden: true,
    });

    const btnRedeploy = el('button', {
      class: BTN_PRIMARY,
      type: 'button',
      text: 'Redesplegar',
      onclick: async () => {
        btnRedeploy.disabled = true;
        try {
          await apiFetch(`/api/projects/${p.repo}/redeploy`, { method: 'POST' });
          showToast(`Redespliegue encolado para ${p.repo}`);
          window.setTimeout(() => void refreshAll(), 1200);
        } catch (err) {
          showToast(err instanceof Error ? err.message : String(err), true);
        } finally {
          btnRedeploy.disabled = false;
        }
      },
    });

    const btnConfig = el('button', {
      class: BTN_SUBTLE,
      type: 'button',
      text: 'Config',
      onclick: () => void toggleProjectConfigDrawer(p, drawer),
    });

    const btnLogs = el('button', {
      class: BTN_SUBTLE,
      type: 'button',
      text: 'Logs',
      onclick: async () => {
        if (!drawer.hidden && drawer.dataset.mode === 'logs') {
          drawer.hidden = true;
          return;
        }
        drawer.dataset.mode = 'logs';
        drawer.hidden = false;
        drawer.textContent = 'Cargando logs...';
        try {
          const res = await apiFetch<{ logs?: string }>(`/api/containers/${encodeURIComponent(p.container)}/logs`);
          drawer.textContent = '';
          drawer.appendChild(el('pre', { class: LOG_PRE_CLS, text: res.logs || '(sin salida)' }));
        } catch (err) {
          drawer.textContent = err instanceof Error ? err.message : String(err);
        }
      },
    });

    const btnRemove = el('button', {
      class: BTN_DANGER,
      type: 'button',
      text: 'Eliminar',
      onclick: async () => {
        if (!window.confirm(`¿Eliminar el proyecto ${p.repo}?`)) return;
        try {
          await apiFetch(`/api/projects/${p.repo}`, { method: 'DELETE' });
          showToast(`Proyecto ${p.repo} eliminado`);
          await refreshAll();
        } catch (err) {
          showToast(err instanceof Error ? err.message : String(err), true);
        }
      },
    });

    const meta = [
      el('span', { class: 'font-mono', text: p.branch || 'main' }),
      p.port ? el('span', { class: 'font-mono', text: p.port }) : null,
      p.healthcheck ? el('span', { class: 'font-mono', text: p.healthcheck }) : null,
      p.domain ? el('span', { class: 'font-mono', text: p.domain }) : null,
      chk ? el('span', { text: chk.detail }) : null,
    ];

    root.appendChild(
      el('div', { class: 'border-b border-ira-purple-soft/15 px-4 py-3.5 last:border-b-0' }, [
        el('div', { class: 'flex flex-wrap items-center justify-between gap-3' }, [
          el('div', { class: 'flex min-w-0 flex-col gap-1' }, [
            el('div', { class: 'flex items-center gap-2 font-semibold text-ira-white' }, [
              el('span', { text: p.repo }),
              chk ? statusPill(chk.state) : null,
            ]),
            el('div', { class: 'flex flex-wrap items-center gap-3 text-xs text-ira-muted' }, meta),
          ]),
          el('div', { class: 'flex flex-wrap items-center gap-2' }, [btnRedeploy, btnLogs, btnConfig, btnRemove]),
        ]),
        drawer,
      ]),
    );
  }
}

async function toggleProjectConfigDrawer(project: ProjectInfo, drawer: HTMLElement): Promise<void> {
  if (!drawer.hidden && drawer.dataset.mode === 'config') {
    drawer.hidden = true;
    return;
  }
  drawer.dataset.mode = 'config';
  drawer.hidden = false;
  drawer.textContent = 'Cargando configuración...';
  try {
    const [envRes, volRes] = await Promise.all([
      apiFetch<{ keys?: string[] }>(`/api/projects/${project.repo}/env`),
      apiFetch<{ volumes?: string[] }>(`/api/projects/${project.repo}/volumes`),
    ]);
    const envKeys = envRes.keys || [];
    const volumes = volRes.volumes || [];
    drawer.textContent = '';

    // Branch / Healthcheck / Domain quick-save row
    const branchInput = el('input', { class: INPUT_CLS, type: 'text', placeholder: 'main' });
    branchInput.value = project.branch || 'main';
    const hcInput = el('input', { class: INPUT_CLS, type: 'text', placeholder: '/health' });
    hcInput.value = project.healthcheck || '';
    const domInput = el('input', { class: INPUT_CLS, type: 'text', placeholder: 'app.midominio.com' });
    domInput.value = project.domain || '';

    const settingsForm = el(
      'form',
      {
        class: 'grid gap-2.5 sm:grid-cols-4',
        onsubmit: async (ev) => {
          ev.preventDefault();
          try {
            await Promise.all([
              apiFetch(`/api/projects/${project.repo}/branch`, {
                method: 'PUT',
                body: JSON.stringify({ branch: branchInput.value.trim() }),
              }),
              apiFetch(`/api/projects/${project.repo}/healthcheck`, {
                method: 'PUT',
                body: JSON.stringify({ path: hcInput.value.trim() }),
              }),
              apiFetch(`/api/projects/${project.repo}/domain`, {
                method: 'PUT',
                body: JSON.stringify({ domain: domInput.value.trim() }),
              }),
            ]);
            showToast(`Configuración guardada para ${project.repo}`);
            await refreshAll();
          } catch (err) {
            showToast(err instanceof Error ? err.message : String(err), true);
          }
        },
      },
      [
        el('label', { class: 'flex flex-col gap-1' }, [el('span', { class: 'text-[11px] text-ira-muted', text: 'Rama' }), branchInput]),
        el('label', { class: 'flex flex-col gap-1' }, [el('span', { class: 'text-[11px] text-ira-muted', text: 'Healthcheck' }), hcInput]),
        el('label', { class: 'flex flex-col gap-1' }, [el('span', { class: 'text-[11px] text-ira-muted', text: 'Dominio' }), domInput]),
        el('div', { class: 'flex items-end' }, [el('button', { class: `${BTN_PRIMARY} w-full py-2`, type: 'submit', text: 'Guardar config' })]),
      ],
    );
    drawer.appendChild(settingsForm);

    // Env vars section
    const envBlock = el('div', { class: 'mt-4 border-t border-ira-purple-soft/10 pt-3' }, [
      el('div', { class: 'mb-2 text-xs font-semibold text-ira-white', text: `Variables de entorno (${envKeys.length})` }),
    ]);
    for (const k of envKeys) {
      envBlock.appendChild(
        el('div', { class: 'flex items-center justify-between border-b border-ira-purple-soft/10 py-1.5 text-xs last:border-b-0' }, [
          el('span', { class: 'font-mono text-ira-white', text: k }),
          el('button', {
            class: BTN_DANGER,
            type: 'button',
            text: 'Quitar',
            onclick: async () => {
              try {
                await apiFetch(`/api/projects/${project.repo}/env/${encodeURIComponent(k)}`, { method: 'DELETE' });
                showToast(`Variable ${k} eliminada`);
                drawer.hidden = true;
                await toggleProjectConfigDrawer(project, drawer);
              } catch (err) {
                showToast(err instanceof Error ? err.message : String(err), true);
              }
            },
          }),
        ]),
      );
    }
    const keyInput = el('input', { class: INPUT_CLS, type: 'text', placeholder: 'CLAVE', required: true });
    const valInput = el('input', { class: INPUT_CLS, type: 'password', placeholder: 'VALOR', required: true });
    envBlock.appendChild(
      el(
        'form',
        {
          class: 'mt-2 flex flex-col gap-2 sm:flex-row',
          onsubmit: async (ev) => {
            ev.preventDefault();
            try {
              await apiFetch(`/api/projects/${project.repo}/env`, {
                method: 'PUT',
                body: JSON.stringify({ key: keyInput.value.trim(), value: valInput.value }),
              });
              showToast(`Variable ${keyInput.value.trim()} guardada`);
              drawer.hidden = true;
              await toggleProjectConfigDrawer(project, drawer);
            } catch (err) {
              showToast(err instanceof Error ? err.message : String(err), true);
            }
          },
        },
        [keyInput, valInput, el('button', { class: BTN_PRIMARY, type: 'submit', text: 'Añadir env' })],
      ),
    );
    drawer.appendChild(envBlock);

    // Volumes section
    const volBlock = el('div', { class: 'mt-4 border-t border-ira-purple-soft/10 pt-3' }, [
      el('div', { class: 'mb-2 text-xs font-semibold text-ira-white', text: `Volúmenes (${volumes.length})` }),
    ]);
    for (const v of volumes) {
      volBlock.appendChild(
        el('div', { class: 'flex items-center justify-between border-b border-ira-purple-soft/10 py-1.5 text-xs last:border-b-0' }, [
          el('span', { class: 'font-mono text-ira-white', text: v }),
          el('button', {
            class: BTN_DANGER,
            type: 'button',
            text: 'Quitar',
            onclick: async () => {
              try {
                await apiFetch(`/api/projects/${project.repo}/volumes`, {
                  method: 'DELETE',
                  body: JSON.stringify({ volume: v }),
                });
                showToast(`Volumen ${v} eliminado`);
                drawer.hidden = true;
                await toggleProjectConfigDrawer(project, drawer);
              } catch (err) {
                showToast(err instanceof Error ? err.message : String(err), true);
              }
            },
          }),
        ]),
      );
    }
    const volInput = el('input', { class: INPUT_CLS, type: 'text', placeholder: 'datos:/data', required: true });
    volBlock.appendChild(
      el(
        'form',
        {
          class: 'mt-2 flex flex-col gap-2 sm:flex-row',
          onsubmit: async (ev) => {
            ev.preventDefault();
            try {
              await apiFetch(`/api/projects/${project.repo}/volumes`, {
                method: 'POST',
                body: JSON.stringify({ volume: volInput.value.trim() }),
              });
              showToast('Volumen añadido');
              drawer.hidden = true;
              await toggleProjectConfigDrawer(project, drawer);
            } catch (err) {
              showToast(err instanceof Error ? err.message : String(err), true);
            }
          },
        },
        [volInput, el('button', { class: BTN_PRIMARY, type: 'submit', text: 'Añadir volumen' })],
      ),
    );
    drawer.appendChild(volBlock);
  } catch (err) {
    drawer.textContent = err instanceof Error ? err.message : String(err);
  }
}

function renderContainers(): void {
  const root = byId('containers-list');
  root.textContent = '';
  if (!state.containers.length) {
    root.appendChild(
      el('div', {
        class: 'px-4 py-10 text-center text-ira-muted',
        text: 'No hay contenedores gestionados por Ctiral.',
      }),
    );
    return;
  }

  for (const c of state.containers) {
    const chk = state.checks[c.name];
    const running = (c.status || '').startsWith('Up');
    const drawer = el('div', {
      class: 'mt-3 border-t border-ira-purple-soft/15 pt-3',
      hidden: true,
    });

    const actionBtn = el('button', {
      class: BTN_SUBTLE,
      type: 'button',
      text: running ? 'Detener' : 'Iniciar',
      onclick: async () => {
        try {
          await apiFetch(`/api/containers/${encodeURIComponent(c.name)}/${running ? 'stop' : 'start'}`, {
            method: 'POST',
          });
          showToast(`${c.name}: ${running ? 'detenido' : 'iniciado'}`);
          await refreshAll();
        } catch (err) {
          showToast(err instanceof Error ? err.message : String(err), true);
        }
      },
    });

    const logsBtn = el('button', {
      class: BTN_SUBTLE,
      type: 'button',
      text: 'Logs',
      onclick: async () => {
        if (!drawer.hidden) {
          drawer.hidden = true;
          return;
        }
        drawer.hidden = false;
        drawer.textContent = 'Cargando logs...';
        try {
          const res = await apiFetch<{ logs?: string }>(`/api/containers/${encodeURIComponent(c.name)}/logs`);
          drawer.textContent = '';
          drawer.appendChild(el('pre', { class: LOG_PRE_CLS, text: res.logs || '(sin salida)' }));
        } catch (err) {
          drawer.textContent = err instanceof Error ? err.message : String(err);
        }
      },
    });

    const rmBtn = el('button', {
      class: BTN_DANGER,
      type: 'button',
      text: 'Eliminar',
      onclick: async () => {
        if (!window.confirm(`¿Eliminar contenedor ${c.name}?`)) return;
        try {
          await apiFetch(`/api/containers/${encodeURIComponent(c.name)}`, { method: 'DELETE' });
          showToast(`Contenedor ${c.name} eliminado`);
          await refreshAll();
        } catch (err) {
          showToast(err instanceof Error ? err.message : String(err), true);
        }
      },
    });

    const pill = chk ? statusPill(chk.state) : statusPill(running ? 'ok' : 'detenido', running ? 'UP' : 'DETENIDO');
    const meta = [
      el('span', { class: 'font-mono', text: c.image }),
      c.ports ? el('span', { class: 'font-mono', text: c.ports }) : null,
      el('span', { text: chk ? chk.detail : c.status }),
    ];

    root.appendChild(
      el('div', { class: 'border-b border-ira-purple-soft/15 px-4 py-3.5 last:border-b-0' }, [
        el('div', { class: 'flex flex-wrap items-center justify-between gap-3' }, [
          el('div', { class: 'flex min-w-0 flex-col gap-1' }, [
            el('div', { class: 'flex items-center gap-2 font-semibold text-ira-white' }, [
              el('span', { text: c.name }),
              pill,
            ]),
            el('div', { class: 'flex flex-wrap items-center gap-3 text-xs text-ira-muted' }, meta),
          ]),
          el('div', { class: 'flex flex-wrap items-center gap-2' }, [actionBtn, logsBtn, rmBtn]),
        ]),
        drawer,
      ]),
    );
  }
}

function renderDeploys(): void {
  const root = byId('deploys-list');
  root.textContent = '';
  if (!state.deploys.length) {
    root.appendChild(
      el('div', {
        class: 'px-4 py-10 text-center text-ira-muted',
        text: 'Sin despliegues registrados todavía.',
      }),
    );
    return;
  }

  for (const d of state.deploys) {
    const drawer = el('div', {
      class: 'mt-3 border-t border-ira-purple-soft/15 pt-3',
      hidden: true,
    });

    const stepsBtn = el('button', {
      class: BTN_SUBTLE,
      type: 'button',
      text: 'Pasos',
      onclick: async () => {
        if (!drawer.hidden) {
          drawer.hidden = true;
          return;
        }
        drawer.hidden = false;
        drawer.textContent = 'Cargando pasos...';
        try {
          const res = await apiFetch<{ steps?: DeployStepRecord[] }>(`/api/deploys/${d.id}/steps`);
          const steps = res.steps || [];
          drawer.textContent = '';
          if (!steps.length) {
            drawer.appendChild(el('p', { class: 'text-xs text-ira-muted', text: 'Sin pasos registrados.' }));
            return;
          }
          for (const s of steps) {
            drawer.appendChild(
              el('div', { class: 'flex flex-col gap-1.5 border-b border-ira-purple-soft/10 py-2 last:border-b-0' }, [
                el('div', { class: 'flex items-center justify-between gap-2 text-xs' }, [
                  el('span', { class: 'font-mono text-ira-white', text: `${s.step_order}. ${s.name}` }),
                  statusPill(s.status),
                ]),
                s.output ? el('pre', { class: LOG_PRE_CLS, text: s.output }) : null,
              ]),
            );
          }
        } catch (err) {
          drawer.textContent = err instanceof Error ? err.message : String(err);
        }
      },
    });

    const meta = [
      el('span', { class: 'font-mono', text: (d.commit || '').slice(0, 12) || '—' }),
      el('span', { class: 'font-mono', text: d.branch || 'main' }),
      el('span', { text: d.source || 'manual' }),
      el('span', { class: 'font-mono', text: fmtDate(d.started_at) }),
      d.error ? el('span', { class: 'text-ira-red-soft', text: d.error }) : null,
    ];

    root.appendChild(
      el('div', { class: 'border-b border-ira-purple-soft/15 px-4 py-3.5 last:border-b-0' }, [
        el('div', { class: 'flex flex-wrap items-center justify-between gap-3' }, [
          el('div', { class: 'flex min-w-0 flex-col gap-1' }, [
            el('div', { class: 'flex items-center gap-2 font-semibold text-ira-white' }, [
              el('span', { class: 'font-mono text-ira-purple-soft', text: `#${d.id}` }),
              el('span', { text: d.repo }),
              statusPill(d.status),
            ]),
            el('div', { class: 'flex flex-wrap items-center gap-3 text-xs text-ira-muted' }, meta),
          ]),
          el('div', { class: 'flex items-center gap-2' }, [stepsBtn]),
        ]),
        drawer,
      ]),
    );
  }
}

function renderNginxRoutes(): void {
  const root = byId('nginx-routes-list');
  root.textContent = '';
  if (!state.nginxRoutes.length) {
    root.appendChild(
      el('div', {
        class: 'px-4 py-10 text-center text-ira-muted',
        text: 'Sin rutas Nginx configuradas.',
      }),
    );
    return;
  }

  for (const r of state.nginxRoutes) {
    const actions: Array<Node | null> = [];
    if (r.source === 'manual') {
      actions.push(
        el('button', {
          class: BTN_DANGER,
          type: 'button',
          text: 'Eliminar',
          onclick: async () => {
            try {
              await apiFetch(`/api/nginx/routes/${encodeURIComponent(r.domain)}`, { method: 'DELETE' });
              showToast(`Ruta ${r.domain} eliminada`);
              await refreshAll();
            } catch (err) {
              showToast(err instanceof Error ? err.message : String(err), true);
            }
          },
        }),
      );
    }

    root.appendChild(
      el('div', { class: 'flex flex-wrap items-center justify-between gap-3 border-b border-ira-purple-soft/15 px-4 py-3.5 last:border-b-0' }, [
        el('div', { class: 'flex min-w-0 flex-col gap-1' }, [
          el('div', { class: 'flex items-center gap-2 font-semibold text-ira-white' }, [
            el('span', { class: 'font-mono', text: r.domain }),
            statusPill('ok', r.source),
          ]),
          el('div', { class: 'font-mono text-xs text-ira-muted', text: `→ ${r.target}` }),
        ]),
        el('div', { class: 'flex items-center gap-2' }, actions),
      ]),
    );
  }
}

export function initApp(): void {
  const authView = byId('auth-view');
  const appView = byId('app-view');
  const authError = byId('auth-error');

  function enterApp(): void {
    authView.hidden = true;
    appView.hidden = false;
    byId<HTMLInputElement>('pair-url').value = window.location.origin;
    void refreshAll();
  }

  byId('tab-token').addEventListener('click', () => {
    byId('tab-token').className = 'rounded-md bg-ira-elevated px-2.5 py-1.5 text-xs font-semibold text-ira-white cursor-pointer';
    byId('tab-pass').className = 'rounded-md px-2.5 py-1.5 text-xs font-semibold text-ira-muted hover:text-ira-white cursor-pointer';
    byId('form-token').hidden = false;
    byId('form-pass').hidden = true;
    authError.hidden = true;
  });

  byId('tab-pass').addEventListener('click', () => {
    byId('tab-pass').className = 'rounded-md bg-ira-elevated px-2.5 py-1.5 text-xs font-semibold text-ira-white cursor-pointer';
    byId('tab-token').className = 'rounded-md px-2.5 py-1.5 text-xs font-semibold text-ira-muted hover:text-ira-white cursor-pointer';
    byId('form-pass').hidden = false;
    byId('form-token').hidden = true;
    authError.hidden = true;
  });

  byId('form-token').addEventListener('submit', async (ev) => {
    ev.preventDefault();
    authError.hidden = true;
    const input = byId<HTMLInputElement>('input-token');
    const tok = input.value.trim();
    if (!tok) return;
    setToken(tok);
    try {
      await apiFetch('/api/auth/me');
      input.value = '';
      enterApp();
    } catch (err) {
      setToken('');
      authError.textContent = `Token inválido (${err instanceof Error ? err.message : String(err)})`;
      authError.hidden = false;
    }
  });

  byId('form-pass').addEventListener('submit', async (ev) => {
    ev.preventDefault();
    authError.hidden = true;
    const userInput = byId<HTMLInputElement>('input-user');
    const passInput = byId<HTMLInputElement>('input-pass');
    try {
      await apiFetch('/api/auth/login', {
        method: 'POST',
        body: JSON.stringify({ username: userInput.value.trim(), password: passInput.value }),
      });
      passInput.value = '';
      enterApp();
    } catch (err) {
      authError.textContent = err instanceof Error ? err.message : String(err);
      authError.hidden = false;
    }
  });

  byId('btn-logout').addEventListener('click', async () => {
    try {
      await apiFetch('/api/auth/logout', { method: 'POST' });
    } catch {
      // ignore logout error
    }
    setToken('');
    appView.hidden = true;
    authView.hidden = false;
  });

  const navBtns = Array.from(document.querySelectorAll<HTMLButtonElement>('[data-view]'));
  for (const btn of navBtns) {
    btn.addEventListener('click', () => {
      const target = btn.dataset.view as AppState['view'];
      state.view = target;
      for (const b of navBtns) {
        b.className =
          b === btn
            ? 'rounded-lg bg-ira-elevated px-3 py-1.5 text-sm font-medium text-ira-white cursor-pointer'
            : 'rounded-lg px-3 py-1.5 text-sm font-medium text-ira-muted transition hover:bg-ira-purple-soft/10 hover:text-ira-white cursor-pointer';
      }
      for (const sec of document.querySelectorAll<HTMLElement>('[data-section]')) {
        sec.hidden = sec.dataset.section !== target;
      }
    });
  }

  byId('btn-refresh').addEventListener('click', () => void refreshAll());

  byId('btn-toggle-pair').addEventListener('click', () => {
    byId('form-pair').hidden = !byId('form-pair').hidden;
    byId('form-add-proj').hidden = true;
  });
  byId('btn-cancel-pair').addEventListener('click', () => {
    byId('form-pair').hidden = true;
  });

  byId('form-pair').addEventListener('submit', async (ev) => {
    ev.preventDefault();
    try {
      const res = await apiFetch<PairNewResponse>('/api/pair/new', {
        method: 'POST',
        body: JSON.stringify({
          url: byId<HTMLInputElement>('pair-url').value.trim(),
          port: byId<HTMLInputElement>('pair-port').value.trim(),
          domain: byId<HTMLInputElement>('pair-domain').value.trim(),
        }),
      });
      byId('pair-cmd').textContent = `ctiral add ${res.token}`;
      byId('pair-result').hidden = false;
      showToast('Código generado (caduca en 10 min)');
    } catch (err) {
      showToast(err instanceof Error ? err.message : String(err), true);
    }
  });

  byId('btn-copy-pair').addEventListener('click', async () => {
    try {
      await navigator.clipboard.writeText(byId('pair-cmd').textContent || '');
      showToast('Comando copiado');
    } catch {
      showToast('No se pudo copiar', true);
    }
  });

  byId('btn-toggle-add-proj').addEventListener('click', () => {
    byId('form-add-proj').hidden = !byId('form-add-proj').hidden;
    byId('form-pair').hidden = true;
  });
  byId('btn-cancel-add-proj').addEventListener('click', () => {
    byId('form-add-proj').hidden = true;
  });

  byId('form-add-proj').addEventListener('submit', async (ev) => {
    ev.preventDefault();
    const repoInput = byId<HTMLInputElement>('proj-repo');
    const portInput = byId<HTMLInputElement>('proj-port');
    try {
      await apiFetch('/api/projects', {
        method: 'POST',
        body: JSON.stringify({ repo: repoInput.value.trim(), port: portInput.value.trim() }),
      });
      repoInput.value = '';
      portInput.value = '';
      byId('form-add-proj').hidden = true;
      showToast('Proyecto registrado');
      await refreshAll();
    } catch (err) {
      showToast(err instanceof Error ? err.message : String(err), true);
    }
  });

  byId('btn-toggle-deploy').addEventListener('click', () => {
    byId('form-deploy').hidden = !byId('form-deploy').hidden;
  });
  byId('btn-cancel-deploy').addEventListener('click', () => {
    byId('form-deploy').hidden = true;
  });

  byId('form-deploy').addEventListener('submit', async (ev) => {
    ev.preventDefault();
    const nameInput = byId<HTMLInputElement>('dep-name');
    const imgInput = byId<HTMLInputElement>('dep-image');
    const portInput = byId<HTMLInputElement>('dep-port');
    try {
      await apiFetch('/api/containers', {
        method: 'POST',
        body: JSON.stringify({
          name: nameInput.value.trim(),
          image: imgInput.value.trim(),
          port: portInput.value.trim(),
        }),
      });
      nameInput.value = '';
      imgInput.value = '';
      portInput.value = '';
      byId('form-deploy').hidden = true;
      showToast('Contenedor desplegado');
      await refreshAll();
    } catch (err) {
      showToast(err instanceof Error ? err.message : String(err), true);
    }
  });

  byId('form-nginx-route').addEventListener('submit', async (ev) => {
    ev.preventDefault();
    const domInput = byId<HTMLInputElement>('nginx-domain');
    const tgtInput = byId<HTMLInputElement>('nginx-target');
    try {
      await apiFetch('/api/nginx/routes', {
        method: 'POST',
        body: JSON.stringify({ domain: domInput.value.trim(), target: tgtInput.value.trim() }),
      });
      domInput.value = '';
      tgtInput.value = '';
      showToast('Ruta Nginx guardada');
      await refreshAll();
    } catch (err) {
      showToast(err instanceof Error ? err.message : String(err), true);
    }
  });

  byId('btn-nginx-render').addEventListener('click', async () => {
    const box = byId('nginx-render-box');
    if (!box.hidden) {
      box.hidden = true;
      return;
    }
    try {
      const res = await apiFetch<{ config?: string }>('/api/nginx/render');
      byId('nginx-render-pre').textContent = res.config || '(vacío)';
      box.hidden = false;
    } catch (err) {
      showToast(err instanceof Error ? err.message : String(err), true);
    }
  });

  byId('btn-nginx-test').addEventListener('click', async () => {
    try {
      const res = await apiFetch<{ output?: string }>('/api/nginx/test', { method: 'POST' });
      showToast(res.output || 'Nginx OK');
    } catch (err) {
      showToast(err instanceof Error ? err.message : String(err), true);
    }
  });

  byId('btn-nginx-sync').addEventListener('click', async () => {
    try {
      const res = await apiFetch<{ path?: string }>('/api/nginx/sync', { method: 'POST' });
      showToast(`Nginx sincronizado (${res.path || 'ok'})`);
    } catch (err) {
      showToast(err instanceof Error ? err.message : String(err), true);
    }
  });

  byId('btn-caddy-sync').addEventListener('click', async () => {
    try {
      await apiFetch('/api/proxy/sync', { method: 'POST' });
      showToast('Caddy sincronizado');
    } catch (err) {
      showToast(err instanceof Error ? err.message : String(err), true);
    }
  });

  byId('form-git-token').addEventListener('submit', async (ev) => {
    ev.preventDefault();
    const input = byId<HTMLInputElement>('git-token-input');
    try {
      await apiFetch('/api/git-token', {
        method: 'PUT',
        body: JSON.stringify({ token: input.value.trim() }),
      });
      input.value = '';
      showToast('Token Git guardado');
    } catch (err) {
      showToast(err instanceof Error ? err.message : String(err), true);
    }
  });

  byId('btn-clear-git-token').addEventListener('click', async () => {
    try {
      await apiFetch('/api/git-token', { method: 'DELETE' });
      showToast('Token Git eliminado');
    } catch (err) {
      showToast(err instanceof Error ? err.message : String(err), true);
    }
  });

  async function runConvert(apply: boolean): Promise<void> {
    const input = byId<HTMLTextAreaElement>('convert-input').value;
    const outBox = byId('convert-output');
    try {
      const res = await apiFetch<{ services?: ConvertedService[] }>('/api/convert', {
        method: 'POST',
        body: JSON.stringify({ input, apply }),
      });
      outBox.textContent = '';
      for (const svc of res.services || []) {
        const block = el('div', { class: 'rounded-lg border border-ira-purple-soft/15 bg-ira-bg p-3 flex flex-col gap-1.5' }, [
          el('div', { class: 'flex items-center justify-between gap-2 text-xs font-semibold text-ira-white' }, [
            el('span', { class: 'font-mono', text: `${svc.name} (${svc.image})` }),
            svc.deployed ? statusPill('ok', 'DESPLEGADO') : null,
          ]),
          el('pre', { class: 'overflow-x-auto font-mono text-xs text-ira-purple-soft', text: svc.podman }),
          svc.ctiral ? el('pre', { class: 'overflow-x-auto font-mono text-xs text-ira-muted', text: svc.ctiral }) : null,
        ]);
        outBox.appendChild(block);
      }
      outBox.hidden = false;
      if (apply) {
        showToast('Servicio(s) desplegado(s)');
        await refreshAll();
      }
    } catch (err) {
      showToast(err instanceof Error ? err.message : String(err), true);
    }
  }

  byId('form-convert').addEventListener('submit', (ev) => {
    ev.preventDefault();
    void runConvert(false);
  });
  byId('btn-convert-apply').addEventListener('click', () => void runConvert(true));

  void (async () => {
    await checkHealth();
    try {
      await apiFetch('/api/auth/me');
      enterApp();
    } catch {
      authView.hidden = false;
      appView.hidden = true;
    }
  })();
}
