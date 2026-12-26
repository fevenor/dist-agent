import React, { useEffect, useState } from 'react';
import { Icons } from './icons.js';
import { Badge, TaskCard, toneForTask, resolveTaskTitle } from './views.js';
import {
  formatDuration, formatModelLabel, formatSummaryPreview, groupAgentSessions, sameMessage, safeParseJSON, shortSessionId,
} from './utils.js';

const h = React.createElement;
const terminal = task => ['completed', 'failed', 'cancelled'].includes(task.state);
const role = task => task.request.role || task.request.phase || task.request.agent_name || task.request.mode;
const verdict = task => task.event?.structured_result?.verdict;
// 模型 ID 可能带 URL 编码（如 %3A），展示时解码；完整 ID 仍保留在请求里。
const route = req => [
  req.host_id,
  req.execution?.harness || req.agent_name,
  formatModelLabel(req.execution?.model_id || req.execution?.model),
  req.execution?.reasoning,
].filter(Boolean).join(' · ');
const clock = value => {
  const date = new Date(value ?? NaN);
  return Number.isFinite(date.getTime()) ? date.toLocaleTimeString([], { hourCycle: 'h23' }) : '—';
};
const dayLabel = (date, locale) => date.toLocaleDateString(locale || [], { month: '2-digit', day: '2-digit' });
const iso = ms => (Number.isFinite(ms) ? new Date(ms).toISOString() : '');
// 时序窗口跨天时起止时间带 MM/DD，避免「22:30 – 01:10」看不出隔夜。
export function formatTimelineRange(first, last, locale) {
  const start = new Date(first);
  const end = new Date(last);
  if (!Number.isFinite(start.getTime()) || !Number.isFinite(end.getTime())) return '—';
  const crossDay = start.toDateString() !== end.toDateString();
  const stamp = (date, value) => (crossDay ? `${dayLabel(date, locale)} ${clock(value)}` : clock(value));
  return `${stamp(start, first)} – ${stamp(end, last)}`;
}
const itemTone = task => {
  if (task.out_of_scope_warning || ['fail', 'changes_required'].includes(verdict(task))) return 'error';
  if (task.state === 'completed' && verdict(task) !== 'pass') return task.request.require_verdict || verdict(task) ? 'warn' : 'muted';
  return toneForTask(task.state);
};

// 起点与回报时间取自实际任务。未知、失联与在途不生成虚构终点。
// 总跨度超过 24 小时时默认只看最近 24 小时（或聚焦的子会话自身跨度），避免旧任务把新任务压成 1px 细线。
export const TIMELINE_WINDOW_MS = 24 * 60 * 60 * 1000;

export function formationRows(tasks, now = Date.now(), { fullHistory = false, focusKey = '' } = {}) {
  const groups = groupAgentSessions(tasks);
  const rows = groups.map(group => ({ ...group, spans: group.tasks.map(task => {
    const start = Date.parse(task.started_at) || Date.parse(task.updated_at) || now;
    const end = task.state === 'running' ? now : Date.parse(task.updated_at) || start;
    return { task, start, end: Math.max(start, end) };
  }) }));
  const spans = rows.flatMap(row => row.spans);
  const totalFirst = Math.min(...spans.map(s => s.start));
  const totalLast = Math.max(...spans.map(s => s.end));
  const overflow = spans.length > 0 && totalLast - totalFirst > TIMELINE_WINDOW_MS;
  let first = totalFirst;
  let last = totalLast;
  let windowed = false;
  if (overflow && !fullHistory) {
    windowed = true;
    const focused = (focusKey ? rows.find(row => row.key === focusKey) : undefined)?.spans ?? [];
    if (focused.length) {
      first = Math.min(...focused.map(s => s.start));
      last = Math.max(...focused.map(s => s.end));
    } else {
      first = totalLast - TIMELINE_WINDOW_MS;
    }
  }
  const period = Math.max(1, last - first);
  for (const span of spans) {
    // 完全落在窗口之外的任务不占轨道宽度，由调用方隐藏并给出提示；零时长标记仍保留。
    span.hidden = span.end < first || span.start > last;
    const viewStart = Math.max(span.start, first);
    const viewEnd = Math.min(span.end, last);
    span.left = 100 * (viewStart - first) / period;
    span.width = span.hidden ? 0 : 100 * (viewEnd - viewStart) / period;
  }
  return { rows, first, last, totalFirst, totalLast, overflow, windowed };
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
  const host = hostMap[q.host_id];
  const canExtend = full.state === 'running' && (!host?.capabilities?.length || host.capabilities.includes('task_extend'));
  const deadlineMs = Date.parse(full.deadline_at || '');
  const remainingMin = Number.isFinite(deadlineMs) ? Math.max(0, Math.round((deadlineMs - Date.now()) / 60000)) : null;
  const extendTask = addSec => actions.onExtend?.(id, full.deadline_revision || 0, addSec);
  return h('section', { className: 'da-inquiry' },
    h('div', { className: 'da-line' }, Icons.terminal(13), h('strong', null, t('formation.request')),
      h('span', { className: 'da-muted' }, t('formation.owner'), ' → ', role(task)),
      q.vcs_and_scope?.read_only && h(Badge, null, t('formation.readOnly'))),
    h('div', { className: 'da-meta-row' }, route(q)),
    (full.timeout_source || remainingMin !== null || full.last_progress_at || full.event?.facts?.termination_pending) && h('div', { className: 'da-meta-row' },
      full.timeout_source && h('span', null, `${t('formation.timeoutSource')}: ${full.timeout_source}`),
      remainingMin !== null && full.state === 'running' && h('span', null, `${t('formation.remaining')}: ${remainingMin}m`),
      full.last_progress_at && h('span', null, `${t('formation.lastProgress')}: ${clock(full.last_progress_at)}`),
      full.event?.termination_reason === 'timeout' && h(Badge, { tone: 'error' }, t('formation.timedOut')),
      full.event?.facts?.termination_pending && h(Badge, { tone: 'warn' }, t('formation.terminationPending'))),
    canExtend && actions.onExtend && h('div', { className: 'da-actions' },
      h('button', { type: 'button', className: 'da-btn da-btn-sm', disabled: actions.busy, onClick: () => extendTask(900) }, '+15m'),
      h('button', { type: 'button', className: 'da-btn da-btn-sm', disabled: actions.busy, onClick: () => extendTask(1800) }, '+30m')),
    q.execution?.instructions && h('details', null, h('summary', null, t('formation.instructions')), h('pre', null, q.execution.instructions)),
    error ? h('div', { role: 'alert' }, error, h('button', { className: 'da-btn da-btn-sm', onClick: () => setAttempt(n => n + 1) }, t('refresh')))
      : h('pre', null, q.payload?.prompt || (record?.version === version ? '—' : t('common.loading'))),
    h('div', { className: 'da-line' }, Icons.layers(13), h('strong', null, t('formation.report')),
      h('span', { className: 'da-muted' }, role(task), ' → ', t('formation.owner')), h(Outcome, { task: full, t }),
      full.event?.evidence_error
        ? h(Badge, { tone: 'warn' }, t('formation.evidenceMissing'))
        : (full.event?.task_changed_files_known && (full.event.task_changed_files?.length || 0) === 0)
          ? h(Badge, { tone: 'muted' }, t('formation.zeroChanges'))
          : null),
    h(TaskCard, { task: full, t, ...actions, sessionTitle: sessionMap[q.owner_session_id]?.title,
      hostName: host?.display_name || q.host_id, workflowTitle: workflowMap[q.workflow_id]?.title }),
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
  const [fullHistory, setFullHistory] = useState(false);
  const { rows, first, last, overflow } = formationRows(tasks, Date.now(), { fullHistory, focusKey: focus });
  const crossDay = Number.isFinite(first) && new Date(first).toDateString() !== new Date(last).toDateString();
  const stamp = value => (crossDay ? `${dayLabel(new Date(value), t('locale'))} ${clock(value)}` : clock(value));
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
        h('span', { className: 'da-muted' }, formatTimelineRange(first, last, t('locale')), ' · ', formatDuration(iso(first), iso(last))),
        // 跨度超过 24 小时：默认只看近 24 小时（或聚焦的子会话），可一键切到全部历史。
        overflow && h('button', {
          type: 'button', className: 'da-btn da-btn-sm', 'aria-pressed': fullHistory,
          title: formatTimelineRange(formationRows(tasks).totalFirst, formationRows(tasks).totalLast, t('locale')),
          onClick: () => setFullHistory(v => !v),
        }, fullHistory ? t('formation.recent24h') : t('formation.showAllHistory'))),
      h('div', { className: 'da-lanes-body' }, rows.map(row => {
        const visible = row.spans.filter(span => !span.hidden);
        return h('div', { key: row.key, className: 'da-lane', 'data-selected': selectedRow(row) },
          h('button', { className: 'da-lane-name', title: row.id, onClick: () => choose(row === focused ? null : row, row.active || row.latest) },
            role(row.latest), h('span', { className: 'da-hint' }, shortSessionId(row.id) || row.latest.request.host_id)),
          h('div', { className: 'da-track' },
            visible.map(({ task, left, width }) => {
              const label = [resolveTaskTitle(task), stamp(task.started_at), t('status.' + task.state)].join(' · ');
              return h('button', { key: task.request.dispatch_id, className: 'da-span', 'data-tone': itemTone(task),
                'data-terminal': terminal(task), 'aria-pressed': task === selected, 'aria-label': label, title: label,
                style: { left: 'min(' + left + '%, calc(100% - 8px))', width: width + '%' }, onClick: () => choose(row, task) });
            }),
            // 该子会话的任务全部落在窗口之外：留一条提示，而不是空白轨道。
            !visible.length && h('span', { className: 'da-track-hidden' }, t('formation.outOfWindow'))));
      }))),
    h('section', { className: 'da-card da-inbox' },
      h('div', { className: 'da-line' }, h('strong', null, t('formation.inspect')), h('span', { className: 'da-muted' }, entries.length + '/' + tasks.length),
        focused && h('button', { className: 'da-btn da-btn-sm', onClick: () => choose() }, role(focused.latest), Icons.close(11)),
        h('input', { className: 'da-input', type: 'search', 'aria-label': t('formation.search'), placeholder: t('formation.search'), value: filter, onChange: e => setFilter(e.target.value) })),
      h('div', { className: 'da-inbox-grid' },
        h('div', { className: 'da-feed' }, entries.map(({ task }) => h('button', { key: task.request.dispatch_id, className: 'da-entry',
          'aria-pressed': task === selected, 'data-tone': itemTone(task), onClick: () => setSelection(task.request.dispatch_id) },
          h('span', { className: 'da-line' }, h('time', null, stamp(task.started_at)), h('strong', null, role(task)),
            h(Badge, { tone: toneForTask(task.state) }, t('status.' + task.state)), h(Outcome, { task, t })),
          h('span', { className: 'da-clip' }, '↳ ', resolveTaskTitle(task, workflowMap[task.request.workflow_id]?.title)),
          task.event?.summary && h('span', { className: 'da-hint da-clip' }, '↰ ', formatSummaryPreview(task.event.summary, t))))),
        selected ? h(Inspection, { key: selected.request.dispatch_id, task: selected, t, sessionMap, workflowMap, ...props }) : h('div', { className: 'da-empty' }, t('noTasks')))));
}

export function WorkflowDecision({ wf, busy, runAction, t }) {
  const [note, setNote] = useState('');
  // 关闭流程会归档台账：首次点击只亮起确认态，再次点击才真正执行，避免误触。
  const [confirmClose, setConfirmClose] = useState(false);
  const wfStatus = wf.status || wf.state || '';
  const closeButton = h('button', {
    type: 'button',
    className: `da-btn da-btn-sm da-decision-aux ${confirmClose ? 'da-btn-danger' : 'da-btn-ghost'}`,
    title: t('workflow.closeHint'),
    disabled: busy,
    onClick: () => {
      if (!confirmClose) {
        setConfirmClose(true);
        return;
      }
      void runAction('workflow', {
        action: 'close',
        workflow_id: wf.workflow_id,
        project_id: wf.project_id,
        note: note.trim() || '人工关闭流程',
      }, t('notice.workflowClosed'));
    },
  }, confirmClose ? t('workflow.closeConfirm') : t('workflow.close'));
  if (wfStatus === 'plan_draft') {
    const startPlan = () => runAction('workflow/start', {
      workflow_id: wf.workflow_id,
      project_id: wf.project_id,
    }, t('notice.planStarted'));
    return h('div', { className: 'da-decision', role: 'status' },
      h('strong', null, t('workflow.planDraftTitle')),
      wf.summary && h('pre', null, wf.summary),
      h('div', { className: 'da-actions' },
        h('button', { type: 'button', className: 'da-btn da-btn-primary', onClick: startPlan, disabled: busy },
          t('workflow.confirmPlanStart')),
        closeButton));
  }
  const stages = Array.isArray(wf.stages) ? wf.stages : [];
  const stage = stages.find(s => s.id === wf.current_stage)
    || stages.find(s => ['blocked', 'waiting_orchestrator', 'waiting_user', 'waiting_triage'].includes(s.status));
  const effectiveStatus = ['waiting_user', 'waiting_triage', 'blocked'].includes(wfStatus) ? wfStatus : stage?.status;
  if (!effectiveStatus || !['blocked', 'waiting_orchestrator', 'waiting_user', 'waiting_triage'].includes(effectiveStatus)) return null;
  if (!['waiting_user', 'waiting_triage', 'blocked'].includes(wfStatus) && wf.mode && wf.mode !== 'automatic') return null;

  const waitReason = stage?.wait_reason || wf.circuit_reason || wf.wait_reason || '';
  const fixRounds = wf.fix_rounds ?? wf.fix_round ?? 0;
  const circuitBroken = Boolean(wf.circuit_broken || (wf.max_fix_rounds > 0 && fixRounds >= wf.max_fix_rounds));
  const canDecide = ['waiting_user', 'waiting_triage', 'blocked'].includes(effectiveStatus);
  const stageModel = stage?.model_id || stage?.model || stage?.execution?.model_id || stage?.execution?.model || '';
  const stageReasoning = stage?.reasoning || stage?.reasoning_level || stage?.execution?.reasoning || stage?.execution?.reasoning_level || '';
  const stageHarness = stage?.harness || stage?.execution?.harness || '';
  const stageHost = stage?.host_id || stage?.execution?.host_id || wf.host_id || '';

  const approve = () => runAction('workflow/approve', {
    workflow_id: wf.workflow_id,
    project_id: wf.project_id,
    stage_id: stage?.id || '',
    dispatch_id: stage?.dispatch_id || '',
    decision: 'approve',
    note: note.trim(),
  });
  const reject = () => runAction('workflow/approve', {
    workflow_id: wf.workflow_id,
    project_id: wf.project_id,
    stage_id: stage?.id || '',
    dispatch_id: stage?.dispatch_id || '',
    decision: 'reject',
    note: note.trim(),
  });
  const takeover = () => runAction('workflow/triage', {
    workflow_id: wf.workflow_id,
    project_id: wf.project_id,
    stage_id: stage?.id || '',
    dispatch_id: stage?.dispatch_id || '',
    action: 'takeover',
    reset_mode: 'continue_from_diff',
    new_target: {
      model: stageModel,
      reasoning: stageReasoning,
      harness: stageHarness,
    },
    host_id: stageHost,
    note: note.trim(),
  }, t('notice.takeoverStarted'));

  // 等待原因与阶段结果常是同一句话：已被「等待原因」展示过的内容不再用 pre 重复一遍。
  const detail = stage?.result || wf.summary || '';
  return h('div', { className: 'da-decision', role: 'status' },
    h('div', { className: 'da-line' },
      h('strong', null, t('workflow.status.' + effectiveStatus), stage ? ` · ${stage.label || stage.id}` : ''),
      circuitBroken && h(Badge, { tone: 'error' }, t('workflow.circuitBroken', { round: wf.fix_rounds ?? wf.fix_round ?? wf.max_fix_rounds ?? 2, max: wf.max_fix_rounds ?? 2 }))),
    waitReason && h('div', { className: 'da-meta-row' }, `${t('formation.waitReason')}: ${waitReason}`),
    stage?.dispatch_id && h('div', { className: 'da-mono' }, stage.dispatch_id),
    detail && !sameMessage(detail, waitReason) && h('pre', null, detail),
    canDecide && h('div', { className: 'da-decision-controls' },
      h('input', { className: 'da-input', value: note, maxLength: 512, placeholder: t('workflow.reason'), 'aria-label': t('workflow.reason'), onChange: e => setNote(e.target.value) }),
      h('div', { className: 'da-actions' },
        h('button', { type: 'button', className: 'da-btn da-btn-primary', onClick: approve, disabled: busy }, t('workflow.approve')),
        h('button', { type: 'button', className: 'da-btn', onClick: reject, disabled: busy }, t('workflow.reject')),
        h('button', { type: 'button', className: 'da-btn', onClick: takeover, disabled: busy }, t('workflow.takeover')),
        closeButton)));
}
