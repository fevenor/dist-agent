import React, { useCallback, useEffect, useRef, useState } from 'react';
import remoteInfo from './remote-info.js';
import en from '../locale/en.json' with { type: 'json' };
import zh from '../locale/zh.json' with { type: 'json' };
import styles from './styles.js';

const h = React.createElement;
const NS = 'distAgent';
const TAB = 'dist-agent';
const logo = typeof __DIST_AGENT_LOGO__ === 'string' ? __DIST_AGENT_LOGO__ : undefined;
export const inject = ['remote', 'slots', 'locale'];

function Icon({ size = 18, className = '' }) {
  return h('img', { src: logo, alt: '', width: size, height: size, className: `da-icon ${className}`, 'aria-hidden': true });
}
function Badge({ state, t }) {
  return h('span', { className: 'da-badge da-status', 'data-state': state }, t(`status.${state ?? 'unknown'}`));
}
function Panel({ bridge, sessionId, t, active = true }) {
  const [state, setState] = useState(null), [error, setError] = useState('');
  const [project, setProject] = useState(''), [log, setLog] = useState(null), [busy, setBusy] = useState(false);
  const generation = useRef(0);
  const refresh = useCallback(async () => {
    const current = generation.current;
    try {
      const next = JSON.parse(await bridge.state(''));
      if (current === generation.current) { setState(next); setError(''); }
    } catch (e) { if (current === generation.current) setError(e.message); }
  }, [bridge]);
  useEffect(() => {
    generation.current++;
    setProject(''); setLog(null); setBusy(false);
    if (!active) return;
    let stopped = false, timer;
    const update = async () => { await refresh(); if (!stopped) timer = setTimeout(update, 2000); };
    void update();
    return () => { stopped = true; generation.current++; clearTimeout(timer); };
  }, [refresh, sessionId, active]);
  async function act(name, body) {
    setBusy(true);
    try {
      const result = JSON.parse(await bridge.action(name, JSON.stringify(body)));
      const failures = Object.entries(result ?? {}).filter(([, value]) => typeof value === 'string' && !['ok', 'accepted'].includes(value));
      if (failures.length) throw new Error(failures.map(([host, reason]) => `${host}: ${reason}`).join('\n'));
      await refresh();
    } catch (e) { setError(e.message); } finally { setBusy(false); }
  }
  async function loadLogs(id) {
    const current = generation.current;
    setBusy(true);
    try { const result = JSON.parse(await bridge.logs(id)); if (current === generation.current) setLog({ id, text: result.text }); }
    catch (e) { if (current === generation.current) setError(e.message); }
    finally { if (current === generation.current) setBusy(false); }
  }
  const sessionTasks = (state?.tasks ?? []).filter(task => sessionId && task.request.owner_session_id === sessionId);
  const projects = [...new Set(sessionTasks.map(task => task.request.project_id))].sort();
  const tasks = sessionTasks.filter(task => !project || task.request.project_id === project);
  const candidate = state?.candidates?.[project];
  const hosts = Object.values(state?.hosts ?? {}).sort((a, b) => a.host_id.localeCompare(b.host_id));
  const projectHost = state?.projects?.[project]?.primary_host ?? sessionTasks.find(task => task.request.project_id === project)?.request.host_id;
  const readonly = Boolean(state?.hosts?.[projectHost]?.read_only?.[project]);
  return h('section', { className: 'da-panel', 'aria-label': t('title') },
    h('style', null, styles),
    h('header', { className: 'da-heading' },
      h('div', null, h('div', { className: 'da-row' }, h(Icon, { size: 24 }), h('h2', null, t('title'))),
        h('p', { className: 'da-subtitle', role: 'status' }, error ? t('disconnected') : state ? t('connected') : t('loading'))),
      h('button', { disabled: busy, onClick: refresh }, t('refresh'))),
    error && h('p', { className: 'da-error', role: 'alert' }, error),
    h('section', { className: 'da-section', 'aria-label': t('sessionTasks') },
      h('div', { className: 'da-section-head' }, h('h3', null, t('sessionTasks')), h('span', { className: 'da-count' }, tasks.length)),
      h('p', { className: 'da-subtitle' }, t('sessionHint')),
      projects.length > 0 && h('div', { className: 'da-controls' },
        h('label', { className: 'da-select-label' }, t('project'), h('select', { value: project, onChange: e => { setProject(e.target.value); setLog(null); } },
          h('option', { value: '' }, t('allProjects')), ...projects.map(id => h('option', { key: id, value: id }, id)))),
        project && h('button', { role: 'switch', 'aria-checked': readonly, disabled: busy, onClick: () => act('mcp/readonly', { project_id: project, host_id: projectHost, read_only: !readonly }) }, t('readonly'))),
      candidate && h('div', { className: 'da-candidate' },
        h('span', null, t('candidate'), ' ', h('code', { title: candidate.tree_hash }, candidate.tree_hash?.slice(0, 12))),
        h('span', null, t('baseline'), ' ', h('code', { title: candidate.baseline_commit }, candidate.baseline_commit?.slice(0, 12)))),
      h('div', { className: 'da-grid da-task-grid' }, ...tasks.map(task => h('article', { className: 'da-card', key: task.request.dispatch_id },
        h('div', { className: 'da-card-title' }, h('strong', null, task.request.project_id), h(Badge, { state: task.state, t })),
        h('div', { className: 'da-task-meta' }, state?.hosts?.[task.request.host_id]?.display_name ?? task.request.host_id, ' · ', t(`mode.${task.request.mode}`)),
        h('p', { className: 'da-mono da-muted', title: t('taskId') }, task.request.dispatch_id),
        task.out_of_scope_warning && h('p', { className: 'da-warning' }, t('outOfScope'), ': ', (task.out_of_scope_files ?? []).join(', ')),
        h('div', { className: 'da-actions' },
          h('button', { disabled: busy, onClick: () => loadLogs(task.request.dispatch_id) }, t('logs')),
          !['completed', 'failed', 'cancelled'].includes(task.state) && h('button', { disabled: busy, onClick: () => act('cancel', { dispatch_id: task.request.dispatch_id }) }, t('cancel')))))),
      !tasks.length && h('p', { className: 'da-empty' }, t(sessionId ? 'noTasks' : 'noSession')),
      log && h('section', { className: 'da-log', 'aria-label': t('logTitle') },
        h('div', { className: 'da-section-head' }, h('h3', null, t('logTitle')), h('button', { onClick: () => setLog(null) }, t('closeLogs'))),
        h('p', { className: 'da-mono da-muted' }, log.id), h('pre', null, log.text || t('noLogs')))),
    h('hr', { className: 'da-separator' }),
    h('section', { className: 'da-section', 'aria-label': t('globalHosts') },
      h('div', { className: 'da-section-head' }, h('h3', null, t('globalHosts')), h('span', { className: 'da-count' }, hosts.length)),
      h('p', { className: 'da-subtitle' }, t('globalHint')),
      h('div', { className: 'da-grid da-host-grid', style: { marginTop: 12 } }, ...hosts.map(host => h('article', { className: 'da-card', key: host.host_id },
        h('div', { className: 'da-card-title' }, h('strong', null, host.display_name || host.host_id), h(Badge, { state: host.state, t })),
        h('p', { className: 'da-mono da-muted' }, host.host_id),
        h('div', { className: 'da-host-details' },
          h('span', null, t('disk'), ' ', host.state === 'offline' ? t('unavailable') : `${(host.disk_free_gb ?? 0).toFixed(1)} GB`),
          host.daemon_version && h('span', null, t('version'), ' ', host.daemon_version)),
        host.desktop_paused && h('p', { className: 'da-warning' }, t('desktopPaused')),
        host.version_mismatch && h('p', { className: 'da-warning' }, t('versionMismatch')),
        host.notice && h('p', { className: 'da-warning' }, host.notice)))),
      !hosts.length && h('p', { className: 'da-empty' }, t('noHosts')),
      h('div', { className: 'da-actions', 'aria-label': t('actions') },
        h('button', { disabled: busy, onClick: () => act('sync', {}) }, t('sync')),
        h('button', { disabled: busy, onClick: () => { if (window.confirm(t('upgradeConfirm'))) void act('upgrade', {}); } }, t('upgrade')))));
}
export function unwrapRemote(result) {
  if (!result?.ok) throw new Error(result?.error?.message ?? 'DSH Remote failed');
  return result.value;
}
export async function apply(ctx) {
  ctx.effect(() => ctx.locale.register(NS, { en: en.ui, zh: zh.ui }));
  const t = ctx.locale.bind(NS);
  const dispose = await ctx.remote.$mount(remoteInfo);
  ctx.effect(() => dispose);
  ctx.inject(['remote.distAgent'], scope => {
    const remote = scope.remote.distAgent;
    const bridge = Object.fromEntries(['state', 'action', 'logs'].map(name => [name, async (...args) => unwrapRemote(await remote[name](...args))]));
    const page = props => h(Panel, { ...props, bridge, t });
    scope.slots.inject('conversation.view', () => scope.slots.register({
      name: 'conversation.view', id: TAB, order: 40, locale: NS, label: () => t('title'),
    }, page));
    scope.inject(['sidebarRightTabs'], sidebar => {
      sidebar.effect(() => sidebar.sidebarRightTabs.register({
        id: TAB, kind: TAB, title: () => t('title'),
        guide: [{ id: TAB, order: 25, title: () => t('title'), description: () => t('guide'), icon: Icon }],
      }));
      sidebar.slots.inject('sidebar.right.pane.tab', () => sidebar.slots.register({
        name: 'sidebar.right.pane.tab', key: TAB, locale: NS,
      }, props => {
        const { tab } = props.useTabInfo();
        return h(Panel, { ...props, bridge, t, active: tab.visible });
      }));
      sidebar.slots.inject('sidebar.right.pane.tab.title', () => sidebar.slots.register({
        name: 'sidebar.right.pane.tab.title', key: TAB, locale: NS,
      }, () => h('span', { className: 'da-tab-title', style: { display: 'inline-flex', alignItems: 'center', gap: 5 } }, h(Icon, { size: 15 }), t('title'))));
    });
  });
}
