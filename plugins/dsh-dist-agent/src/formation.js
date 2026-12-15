import React, { useEffect, useState } from 'react';
import { Icons } from './icons.js';
import { Badge, TaskCard, toneForTask, resolveTaskTitle } from './views.js';
import { formatDuration, formatSummaryPreview, groupAgentSessions, safeParseJSON, shortSessionId } from './utils.js';

const h = React.createElement;
const terminal = task => ['completed', 'failed', 'cancelled'].includes(task.state);
const role = task => task.request.role || task.request.phase || task.request.agent_name || task.request.mode;
const verdict = task => task.event?.structured_result?.verdict;
const route = req => [req.host_id, req.execution?.harness || req.agent_name, req.execution?.model_id, req.execution?.reasoning].filter(Boolean).join(' · ');
const clock = value => {
  const date = new Date(value ?? NaN);
  return Number.isFinite(date.getTime()) ? date.toLocaleTimeString([], { hourCycle: 'h23' }) : '—';
};
const itemTone = task => {
  if (task.out_of_scope_warning || ['fail', 'changes_required'].includes(verdict(task))) return 'error';
  if (task.state === 'completed' && verdict(task) !== 'pass') return task.request.require_verdict || verdict(task) ? 'warn' : 'muted';
  return toneForTask(task.state);
};

// 起点与回报时间取自实际任务。未知、失联与在途不生成虚构终点。
export function formationRows(tasks, now = Date.now()) {
  const groups = groupAgentSessions(tasks);
  const rows = groups.map(group => ({ ...group, spans: group.tasks.map(task => {
    const start = Date.parse(task.started_at) || Date.parse(task.updated_at) || now;
    const end = task.state === 'running' ? now : Date.parse(task.updated_at) || start;
    return { task, start, end: Math.max(start, end) };
  }) }));
  const spans = rows.flatMap(row => row.spans);
  const first = Math.min(...spans.map(s => s.start));
  const last = Math.max(...spans.map(s => s.end));
  const period = Math.max(1, last - first);
  for (const span of spans) {
    span.left = 100 * (span.start - first) / period;
    span.width = 100 * (span.end - span.start) / period;
  }
  return { rows, first, last };
}

function Outcome({ task, t }) {
  const v = verdict(task);
  if (!v && task.state !== 'completed') return null;
  const key = ['pass', 'fail', 'changes_required', 'blocked', 'needs_input', 'inconclusive'].includes(v) ? v : 'unknown';
  return h(Badge, { tone: itemTone(task) }, t('verdict.' + key));
}

function Inspection({ task, bridge, t, sessionMap, workflowMap, hostMap, ...actions }) {
  const id = task.request.dispatch_id;
  const [record, setRecord] = useState(null);
  const [error, setError] = useState('');
  const [attempt, setAttempt] = useState(0);
  const version = [id, task.state, terminal(task) ? task.updated_at : ''].join('/');
  useEffect(() => {
    if (task.request.payload?.prompt || !id) return;
    let disposed = false;
    setError('');
    bridge.action('task', JSON.stringify({ dispatch_id: id })).then(raw => {
      if (disposed) return;
      const full = safeParseJSON(raw)?.tasks?.find(entry => entry.request?.dispatch_id === id);
      if (full) setRecord({ version, task: full });
      else setError(t('formation.gone'));
    }).catch(e => { if (!disposed) setError(e.message || String(e)); });
    return () => { disposed = true; };
  }, [bridge, version, attempt]);
  const full = record?.version === version ? record.task : task;
  const q = full.request;
  const result = full.event?.structured_result;
  return h('section', { className: 'da-inquiry' },
    h('div', { className: 'da-line' }, Icons.terminal(13), h('strong', null, t('formation.request')),
      h('span', { className: 'da-muted' }, t('formation.owner'), ' → ', role(task)),
      q.vcs_and_scope?.read_only && h(Badge, null, t('formation.readOnly'))),
    h('div', { className: 'da-meta-row' }, route(q)),
    q.references?.length > 0 && h('div', { className: 'da-meta-row' }, t('references.title'), ' · ', q.references.join(', ')),
    q.execution?.instructions && h('details', null, h('summary', null, t('formation.instructions')), h('pre', null, q.execution.instructions)),
    error ? h('div', { role: 'alert' }, error, h('button', { className: 'da-btn da-btn-sm', onClick: () => setAttempt(n => n + 1) }, t('refresh')))
      : h('pre', null, q.payload?.prompt || (record?.version === version ? '—' : t('common.loading'))),
    h('div', { className: 'da-line' }, Icons.layers(13), h('strong', null, t('formation.report')),
      h('span', { className: 'da-muted' }, role(task), ' → ', t('formation.owner')), h(Outcome, { task: full, t })),
    h(TaskCard, { task: full, t, ...actions, sessionTitle: sessionMap[q.owner_session_id]?.title,
      hostName: hostMap[q.host_id]?.display_name || q.host_id, workflowTitle: workflowMap[q.workflow_id]?.title }),
    full.event?.evidence_error && h('div', { className: 'da-meta-row', role: 'status' }, t('formation.unverified'), ' · ', full.event.evidence_error),
    (result || full.event?.new_tree_hash || full.event?.task_changed_files_known) && h('details', null,
      h('summary', null, t('formation.evidence')),
      h('pre', null, JSON.stringify({ ...result, new_tree_hash: full.event?.new_tree_hash,
        task_changed_files: full.event?.task_changed_files_known ? full.event.task_changed_files || [] : undefined,
        evidence_paths: full.event?.evidence_paths }, null, 2))));
}

export function Formation({ tasks, t, sessionMap, workflowMap, ...props }) {
  const [focus, setFocus] = useState('');
  const [selection, setSelection] = useState('');
  const [filter, setFilter] = useState('');
  const { rows, first, last } = formationRows(tasks);
  const focused = rows.find(row => row.key === focus);
  const entries = (focused ? [focused] : rows).flatMap(row => row.spans)
    .filter(({ task }) => [role(task), route(task.request), task.request.title, task.request.dispatch_id, task.event?.summary]
      .join(' ').toLowerCase().includes(filter.trim().toLowerCase()))
    .sort((a, b) => b.start - a.start);
  const picked = entries.find(s => s.task.request.dispatch_id === selection) || entries.find(s => !terminal(s.task)) || entries[0];
  const selected = picked?.task;
  const owner = selected?.request.owner_session_id;
  const choose = (row, task) => { setFocus(row?.key || ''); setSelection(task?.request.dispatch_id || ''); setFilter(''); };
  const selectedRow = row => row.tasks.some(x => x === selected);
  return h('div', { className: 'da-formation' },
    h('section', { className: 'da-card da-network' },
      h('div', { className: 'da-line' }, Icons.layers(), h('strong', null, t('formation.title')),
        h('span', { className: 'da-muted' }, t('tasks.branchCount', { groups: rows.length, count: tasks.length }))),
      h('div', { className: 'da-branches' },
        h('button', { className: 'da-member da-root', 'aria-pressed': !focused, onClick: () => choose() },
          h('strong', null, owner ? t('formation.owner') : t('tasks.directSource')), ' · ', sessionMap[owner]?.title || shortSessionId(owner) || t('formation.all')),
        h('div', { className: 'da-leaves' }, rows.map((row, i) => {
          const task = row.active || row.latest;
          return h('button', { key: row.key, className: 'da-member', 'data-tone': itemTone(task),
            'aria-pressed': row.key === focused?.key, 'data-selected': selectedRow(row), onClick: () => choose(row === focused ? null : row, task) },
          h('span', { className: 'da-line' }, h('strong', null, role(task)), h('span', { className: 'da-mono', title: row.id }, shortSessionId(row.id) || '#' + (i + 1))),
          h('span', { className: 'da-hint' }, route(task.request)),
          h('span', { className: 'da-line' }, h(Badge, { tone: toneForTask(task.state), pulse: task.state === 'running' }, t('status.' + task.state)),
            h(Outcome, { task, t }), h('span', { className: 'da-muted' }, '×' + row.tasks.length)));
        })))),
    h('section', { className: 'da-card da-lanes' },
      h('div', { className: 'da-line' }, Icons.clock(), h('strong', null, t('formation.time')),
        h('span', { className: 'da-muted' }, clock(first), ' – ', clock(last), ' · ', formatDuration(new Date(first).toISOString(), new Date(last).toISOString()))),
      h('div', { className: 'da-lanes-body' }, rows.map(row => h('div', { key: row.key, className: 'da-lane', 'data-selected': selectedRow(row) },
        h('button', { className: 'da-lane-name', title: row.id, onClick: () => choose(row === focused ? null : row, row.active || row.latest) },
          role(row.latest), h('span', { className: 'da-hint' }, shortSessionId(row.id) || row.latest.request.host_id)),
        h('div', { className: 'da-track' }, row.spans.map(({ task, left, width }) => {
          const label = [resolveTaskTitle(task), clock(task.started_at), t('status.' + task.state)].join(' · ');
          return h('button', { key: task.request.dispatch_id, className: 'da-span', 'data-tone': itemTone(task),
            'data-terminal': terminal(task), 'aria-pressed': task === selected, 'aria-label': label, title: label,
            style: { left: 'min(' + left + '%, calc(100% - 8px))', width: width + '%' }, onClick: () => choose(row, task) });
        })))))),
    h('section', { className: 'da-card da-inbox' },
      h('div', { className: 'da-line' }, h('strong', null, t('formation.inspect')), h('span', { className: 'da-muted' }, entries.length + '/' + tasks.length),
        focused && h('button', { className: 'da-btn da-btn-sm', onClick: () => choose() }, role(focused.latest), Icons.close(11)),
        h('input', { className: 'da-input', type: 'search', 'aria-label': t('formation.search'), placeholder: t('formation.search'), value: filter, onChange: e => setFilter(e.target.value) })),
      h('div', { className: 'da-inbox-grid' },
        h('div', { className: 'da-feed' }, entries.map(({ task }) => h('button', { key: task.request.dispatch_id, className: 'da-entry',
          'aria-pressed': task === selected, 'data-tone': itemTone(task), onClick: () => setSelection(task.request.dispatch_id) },
          h('span', { className: 'da-line' }, h('time', null, clock(task.started_at)), h('strong', null, role(task)),
            h(Badge, { tone: toneForTask(task.state) }, t('status.' + task.state)), h(Outcome, { task, t })),
          h('span', { className: 'da-clip' }, '↳ ', resolveTaskTitle(task, workflowMap[task.request.workflow_id]?.title)),
          task.event?.summary && h('span', { className: 'da-hint da-clip' }, '↰ ', formatSummaryPreview(task.event.summary, t))))),
        selected ? h(Inspection, { key: selected.request.dispatch_id, task: selected, t, sessionMap, workflowMap, ...props }) : h('div', { className: 'da-empty' }, t('noTasks')))));
}

export function References({ source, owner, projects, grants = [], writes = [], hosts, bridge, runAction, busy, t }) {
  const [draft, setDraft] = useState('');
  const [host, setHost] = useState(projects[source]?.primary_host || '');
  const [listing, setListing] = useState(null);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState('');
  const fixed = projects[source]?.references ?? [];
  const eligible = id => id && id !== 'control-local' && hosts[id]?.sync_bundle !== 'walkthrough';
  const choices = Object.keys(projects).filter(id => id !== source && eligible(projects[id].primary_host)
    && !fixed.some(ref => ref.project === id) && !grants.includes(id)).sort();
  if (!source || !owner || !eligible(projects[source]?.primary_host)) return null;
  const update = (action, project_id, extra) => runAction('references', { source, owner_session_id: owner, project_id, action, scope: 'session', ...extra });
  const browse = async rel_path => {
    setLoading(true);
    setError('');
    try {
      const res = JSON.parse(await bridge.action('browse', JSON.stringify({ host_id: host, rel_path })));
      if (res.error) throw new Error(res.error);
      setListing(res);
    } catch (e) { setError(e.message || String(e)); }
    finally { setLoading(false); }
  };
  const btn = { className: 'da-btn da-btn-sm', disabled: loading || busy };
  const ids = [...new Set([...fixed.map(r => r.project), ...grants, ...writes])];
  return h('details', { className: 'da-refs' },
    h('summary', null, t('references.title'), ' · ', ids.join(', ') || t('references.default')),
    h('div', { className: 'da-meta-row' }, t('references.note')),
    fixed.map(ref => h('div', { key: ref.project, className: 'da-meta-row' }, Icons.shield(), ref.project, ref.paths?.join(', '), ref.roles?.join(', '), 'projects.yaml')),
    writes.map(id => h('div', { key: id, className: 'da-actions' }, Icons.shield(), id, t('references.write'),
      h('button', { ...btn, onClick: () => update('revoke', id) }, Icons.close(11), t('references.revoke')))),
    h('div', { className: 'da-actions' },
      grants.map(id => h('button', { key: id, ...btn, onClick: () => update('remove', id) }, id, t('references.remove'), Icons.close(11))),
      !!choices.length && h('select', { value: draft, className: 'da-select', 'aria-label': t('references.target'), onChange: e => setDraft(e.target.value) },
        h('option', { value: '' }, t('references.target')), choices.map(id => h('option', { key: id, value: id }, id))),
      !!choices.length && h('button', { ...btn, disabled: busy || !choices.includes(draft),
        onClick: async () => { if (await update('add', draft)) setDraft(''); } }, Icons.plus(), t('references.add'))),
    h('div', { className: 'da-actions' },
      Object.keys(hosts).filter(eligible).length > 1 && h('select', { value: host, className: 'da-select', disabled: loading, 'aria-label': t('references.host'), onChange: e => { setHost(e.target.value); setListing(null); setError(''); } },
        Object.keys(hosts).filter(eligible).map(id => h('option', { key: id, value: id }, hosts[id].display_name || id))),
      h('button', { ...btn, onClick: () => browse('') }, Icons.folder(), loading ? t('common.loading') : t('references.browse'))),
    error && h('div', { role: 'alert' }, error),
    listing && h('div', { className: 'da-ref-list' },
      h('div', { className: 'da-actions' }, listing.crumbs?.map(c => h('button', { ...btn, key: c.rel_path || '', onClick: () => browse(c.rel_path || '') }, c.name))),
      listing.entries?.map(e => {
        const id = e.project_id || e.name;
        return h('div', { key: e.rel_path, className: 'da-actions' },
          h('button', { ...btn, title: e.rel_path, onClick: () => browse(e.rel_path) }, e.is_git ? Icons.folderGit() : Icons.folder(), e.name),
          id !== source && !ids.includes(id) && h('button', { ...btn, onClick: () => update('add', id, { host_id: host, project_rel_path: e.rel_path }) }, Icons.plus(), t('references.add')));
      }),
      !listing.entries?.length && h('span', { className: 'da-muted' }, t('references.empty'))));
}

export function WorkflowDecision({ wf, busy, runAction, t }) {
  const [note, setNote] = useState('');
  if (wf.mode !== 'automatic') return null;
  const stage = wf.stages.find(s => s.id === wf.current_stage);
  if (!stage || !['blocked', 'waiting_orchestrator', 'waiting_user'].includes(stage.status)) return null;
  const approve = () => runAction('workflow/approve', { workflow_id: wf.workflow_id, project_id: wf.project_id,
    stage_id: stage.id, dispatch_id: stage.dispatch_id, note: note.trim() });
  return h('div', { className: 'da-decision', role: 'status' },
    h('strong', null, t('workflow.status.' + stage.status), ' · ', stage.label || stage.id),
    h('div', { className: 'da-mono' }, stage.dispatch_id),
    h('pre', null, stage.result),
    stage.status === 'waiting_user' && h('div', { className: 'da-line' },
      h('input', { className: 'da-input', value: note, maxLength: 512, placeholder: t('workflow.reason'), 'aria-label': t('workflow.reason'), onChange: e => setNote(e.target.value) }),
      h('button', { className: 'da-btn da-btn-primary', onClick: approve, disabled: busy || !note.trim() || !stage.dispatch_id }, t('workflow.approve'))));
}

export function Catalog({ bridge, t }) {
  const [catalog, setCatalog] = useState(null);
  const [error, setError] = useState('');
  const [reload, setReload] = useState(0);
  useEffect(() => {
    let disposed = false;
    bridge.action('catalog', '{}').then(raw => {
      if (disposed) return;
      setCatalog(safeParseJSON(raw));
      setError('');
    }).catch(e => { if (!disposed) setError(e.message || String(e)); });
    return () => { disposed = true; };
  }, [bridge, reload]);
  const agents = catalog?.agents ?? {};
  const resource = policy => ['Skills', policy.skills?.join(', ') || '—', 'MCP', policy.mcp?.join(', ') || '—', policy.project_skills && t('catalog.local')].filter(Boolean).join(' · ');
  const binding = q => [q.preset, q.executor, q.model, q.reasoning, q.isolation, q.read_only && t('formation.readOnly')].filter(Boolean).join(' · ');
  return h('section', { className: 'da-card da-catalog' },
    h('div', { className: 'da-line' }, h('strong', null, t('catalog.title')),
      h('button', { className: 'da-btn da-btn-sm', onClick: () => setReload(n => n + 1) }, Icons.refresh(11), t('refresh'))),
    h('p', { className: 'da-muted' }, t('catalog.hint')),
    error ? h('div', { role: 'alert' }, error) : !catalog ? t('common.loading') : [
      ['executors', agents.executors, x => [x.host, x.harness, ...Object.entries(x.models ?? {}).map(([id, m]) => id + ' → ' + [m.id, ...(m.reasoning || [])].join(' / '))].join(' · ')],
      ['harnesses', agents.harnesses, resource], ['presets', agents.presets, binding],
      ['roles', agents.roles, r => [r.label, binding(r), r.prefer?.join(' → '), (r.skills != null || r.mcp != null || r.project_skills != null) && resource(r)].filter(Boolean).join(' · ')],
      ['workflows', catalog?.workflows, w => w.stages.map(s => [s.label || s.id, s.role, s.decision].filter(Boolean).join(' / ')).join(' → ')],
    ].map(([name, values, describe]) => h('details', { key: name },
      h('summary', null, t('catalog.' + name), ' · ', Object.keys(values || {}).length),
      Object.entries(values || {}).map(([id, value]) => h('div', { key: id, className: 'da-meta-row' }, h('strong', null, id), describe(value))))));
}
