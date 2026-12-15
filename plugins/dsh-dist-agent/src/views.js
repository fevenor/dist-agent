import React, { useState } from 'react';
import { Icons } from './icons.js';
import { agentSessionId, formatSummaryPreview, groupAgentSessions, formatDuration, formatTaskStart, shortHash, shortSessionId } from './utils.js';

const h = React.createElement;

export function toneForTask(state) {
  switch (state) {
    case 'completed': return 'success';
    case 'running': return 'brand';
    case 'waiting_input':
    case 'paused': return 'warn';
    case 'failed': return 'error';
    default: return 'muted';
  }
}

export function toneForHost(state) {
  switch (state) {
    case 'online': return 'success';
    case 'busy': return 'brand';
    case 'unreachable': return 'error';
    default: return 'muted';
  }
}

export function toneForLevel(level) {
  switch (level) {
    case 'L3': return 'warn';
    case 'L2': return 'brand';
    default: return 'default';
  }
}

export function workflowStageLabel(stage, t) {
  const known = {
    intake: 'workflow.stage.intake',
    detail_design: 'workflow.stage.detail_design',
    implement: 'workflow.stage.implement',
    freeze_smoke: 'workflow.stage.freeze_smoke',
    verify: 'workflow.stage.verify',
    deliver: 'workflow.stage.deliver',
    outline: 'workflow.stage.outline',
    ui_design: 'workflow.stage.ui_design',
  }[stage?.id];
  return known ? t(known) : stage?.label || stage?.id || '';
}

export function resolveTaskTitle(task, workflowTitle = '') {
  const req = task?.request ?? {};
  const ev = task?.event ?? {};
  const explicit = typeof req.title === 'string' ? req.title.trim() : '';
  if (explicit) return explicit;

  const wfTitle = typeof workflowTitle === 'string' ? workflowTitle.trim() : '';
  const rolePart = req.phase
    ? `${req.phase}${req.role ? ` (${req.role})` : ''}`
    : (req.role || '');
  if (wfTitle) {
    return rolePart ? `${wfTitle} · ${rolePart}` : wfTitle;
  }

  const lines = String(ev.summary || '')
    .split(/\r?\n/)
    .map(line => line.trim())
    .filter(line => line && !line.startsWith('== '));
  if (lines.length) return lines[0];

  if (rolePart) return rolePart;
  return req.project_id || req.dispatch_id || '';
}

export function Badge({ tone = 'default', pulse = false, children }) {
  return h('span', { className: 'da-badge', 'data-tone': tone },
    pulse && h('span', { className: 'da-dot da-dot-pulse' }),
    children);
}

export function Icon({ logo, size = 18, className = '' }) {
  return h('img', {
    src: logo,
    alt: '',
    width: size,
    height: size,
    className: `da-icon ${className}`.trim(),
    'aria-hidden': true,
  });
}

export function PanelHeader({ logo, title, connected, subtitle, busy, refreshLabel, onRefresh }) {
  return h('header', { className: 'da-header' },
    h('div', { className: 'da-brand' },
      h(Icon, { logo, size: 22 }),
      h('div', { className: 'da-title-wrap' },
        h('div', { className: 'da-title-row' },
          h('h2', null, title),
          h('span', {
            className: 'da-dot',
            'data-ok': String(Boolean(connected)),
            title: subtitle,
          })),
        h('p', { className: 'da-subtitle', role: 'status' }, subtitle))),
    h('div', { className: 'da-header-actions' },
      h('button', {
        type: 'button',
        className: 'da-btn da-icon-btn da-btn-sm',
        disabled: busy,
        title: refreshLabel,
        'aria-label': refreshLabel,
        onClick: onRefresh,
      }, Icons.refresh(13))));
}

export function MainTabBar({ mainTab, onSelectTab, currentRunningCount, currentWaitingCount, overviewBadge, t }) {
  const overviewPillClass = overviewBadge?.kind === 'unreachable'
    ? 'da-pill-error'
    : overviewBadge?.kind === 'upgradable'
      ? 'da-pill-warn'
      : 'da-pill-brand';

  return h('div', { className: 'da-seg da-seg-main', role: 'tablist' },
    h('button', {
      type: 'button',
      role: 'tab',
      className: 'da-seg-btn',
      'aria-selected': mainTab === 'current',
      onClick: () => onSelectTab('current'),
    },
    Icons.layers(13),
    t('tabs.current'),
    currentRunningCount > 0
      ? h('span', { className: 'da-pill-count da-pill-brand' }, `${currentRunningCount} ${t('tabs.current.running')}`)
      : currentWaitingCount > 0 && h('span', { className: 'da-pill-count da-pill-warn' }, t('tabs.current.waiting'))),
    h('button', {
      type: 'button',
      role: 'tab',
      className: 'da-seg-btn',
      'aria-selected': mainTab === 'overview',
      onClick: () => onSelectTab('overview'),
    },
    Icons.server(13),
    t('tabs.overview'),
    overviewBadge && h('span', { className: `da-pill-count ${overviewPillClass}` },
      `${overviewBadge.count} ${t(`tabs.badge.${overviewBadge.kind}`)}`)),
    h('button', {
      type: 'button',
      role: 'tab',
      className: 'da-seg-btn',
      'aria-selected': mainTab === 'settings',
      onClick: () => onSelectTab('settings'),
    }, Icons.sliders(13), t('tabs.settings')));
}

export function WorkspaceContextBar({
  projectId,
  project,
  hostName,
  hostId,
  readOnly,
  candidate,
  copiedKey,
  busy,
  onToggleReadOnly,
  onCleanTmp,
  onCopyCandidate,
  onOpenAssets,
  t,
}) {
  if (!projectId) return null;
  const counts = project?.asset_counts;
  const skillsCount = Number.isFinite(counts?.skills)
    ? counts.skills
    : ((project?.remote_skills?.length || 0) + (project?.local_skills?.length || 0));
  const mcpCount = Number.isFinite(counts?.mcp)
    ? counts.mcp
    : (project?.mcp_backend && project.mcp_backend !== 'none' ? 1 : 0);
  const agentsCount = Number.isFinite(counts?.agents_docs)
    ? counts.agents_docs
    : (project?.has_agents_md ? 1 : 0);
  const relPath = project?.rel_path || projectId;

  return h('div', { className: 'da-context-bar' },
    h('div', { className: 'da-context-top' },
      h('div', { style: { minWidth: 0 } },
        h('div', { className: 'da-card-title' }, projectId),
        h('div', { className: 'da-meta-row' },
          hostName && h(Badge, { tone: 'default' }, hostName),
          h('span', { className: 'da-mono' }, `~/projects/${relPath}`))),
      h('div', { className: 'da-header-actions' },
        h('label', { className: 'da-switch-wrap' },
          h('button', {
            type: 'button',
            role: 'switch',
            className: 'da-switch',
            'aria-checked': Boolean(readOnly),
            disabled: busy || !hostId,
            onClick: onToggleReadOnly,
          }),
          t('readonly')),
        h('button', {
          type: 'button',
          className: 'da-btn da-btn-sm',
          disabled: busy,
          title: t('actions.cleanTmp'),
          onClick: onCleanTmp,
        }, Icons.trash(12), 'tmp', project?.tmp_count > 0 ? ` (${project.tmp_count})` : ''))),
    candidate && h('div', { className: 'da-candidate' },
      h('span', null, t('baseline'), ' ', h('code', null, shortHash(candidate.baseline_commit, 10))),
      h('span', null, t('candidate'), ' ', h('code', null, shortHash(candidate.tree_hash, 10))),
      h('button', {
        type: 'button',
        className: 'da-btn da-btn-ghost da-btn-sm',
        onClick: onCopyCandidate,
      }, Icons.copy(11), copiedKey === 'cand' ? t('common.copied') : t('common.copy'))),
    h('div', { className: 'da-asset-row' },
      [
        ['skills', `${t('assets.skills')} (${skillsCount})`],
        ['mcp', `${t('assets.mcp')} (${mcpCount})`],
        ['agents', `${t('assets.agents')} (${agentsCount})`],
      ].map(([tabKey, label]) => h('button', {
        key: tabKey,
        type: 'button',
        className: 'da-btn da-btn-sm da-asset-btn',
        onClick: () => onOpenAssets?.(tabKey),
      }, label))));
}

function pickCurrentStage(wf, stages) {
  if (!stages.length) return undefined;
  const byId = wf?.current_stage ? stages.find(stage => stage.id === wf.current_stage) : undefined;
  if (byId && (wf.mode === 'automatic' || ['in_progress', 'waiting_user'].includes(byId.status))) return byId;
  return stages.find(stage => stage.status === 'in_progress')
    || stages.find(stage => stage.status === 'waiting_user')
    || stages.find(stage => stage.status === 'pending')
    || stages[stages.length - 1];
}

function stageShortName(stage, t) {
  return ['intake', 'detail_design', 'implement', 'freeze_smoke', 'verify', 'deliver', 'outline', 'ui_design'].includes(stage.id)
    ? t(`workflow.short.${stage.id}`) : workflowStageLabel(stage, t);
}

export function WorkflowCard({ wf, t }) {
  const [showHistory, setShowHistory] = useState(false);
  const [showAll, setShowAll] = useState(false);
  const [selectedStageID, setSelectedStageID] = useState('');
  const history = wf.level_history ?? [];
  const lastChange = history[history.length - 1];
  const stages = Array.isArray(wf.stages) ? wf.stages : [];
  const currentStage = pickCurrentStage(wf, stages);
  const selectedStage = stages.find(stage => stage.id === selectedStageID) || currentStage;
  const doneCount = stages.filter(stage => ['done', 'skipped'].includes(stage.status)).length;

  const header = h('div', { className: 'da-card-head' },
    h('div', { style: { minWidth: 0 } },
      h('div', { className: 'da-card-title' }, wf.title || wf.workflow_id),
      h('div', { className: 'da-meta-row' },
        h('span', { className: 'da-mono' }, wf.project_id),
        wf.level_reason && h('span', null, wf.level_reason))),
    h('div', { className: 'da-dir-tags' },
      lastChange && h('button', {
        type: 'button',
        className: 'da-badge da-level-history-button',
        'aria-expanded': showHistory,
        onClick: () => setShowHistory(v => !v),
      }, `${lastChange.from} → ${lastChange.to}`, showHistory ? Icons.chevronDown(11) : Icons.chevronRight(11)),
      h(Badge, { tone: toneForLevel(wf.level) }, wf.template ? wf.level || wf.template : `${wf.level || 'L1'} · ${t(`level.${wf.level || 'L1'}`)}`)));

  const historyBlock = showHistory && history.length > 0 && h('div', { className: 'da-level-box' },
    h('strong', null, t('workflow.levelHistoryTitle', { level: wf.level || 'L1', count: stages.length })),
    history.map((item, idx) => h('div', { key: idx, style: { fontSize: 11.5 } },
      `${item.from} → ${item.to}: ${item.reason || '—'}`)));

  const workflowBody = stages.length > 0 && h('div', { className: 'da-workflow-body' },
    h('div', { className: 'da-stage-now', 'data-waiting': String(currentStage?.status === 'waiting_user') },
      h('div', { className: 'da-stage-now-copy' },
        h('strong', null, wf.mode === 'automatic' ? (wf.current_stage ? [currentStage?.label || wf.current_stage, t('workflow.status.' + currentStage.status)].join(' · ') : t('workflow.finished')) : currentStage?.status === 'waiting_user'
          ? t('workflow.waitingAt', { stage: workflowStageLabel(currentStage, t) })
          : t('workflow.currentAt', { stage: workflowStageLabel(currentStage, t) })),
        h('span', null, ` · ${doneCount}/${stages.length}`)),
      h('button', {
        type: 'button',
        className: 'da-btn da-btn-ghost da-btn-sm',
        'aria-expanded': showAll,
        onClick: () => setShowAll(v => !v),
      }, showAll ? t('workflow.hideStages') : t('workflow.showStages'))),
    h('div', { className: 'da-progress-rail', role: 'group', 'aria-label': t('workflow.stages') },
      stages.map((stage, index) => h('button', {
        key: stage.id,
        type: 'button',
        className: 'da-progress-step',
        'data-status': stage.status || 'pending',
        'aria-pressed': selectedStage?.id === stage.id,
        title: wf.template ? stage.label : workflowStageLabel(stage, t),
        onClick: () => setSelectedStageID(stage.id),
      }, h('span', null, `${index + 1}.${wf.template ? stage.label : stageShortName(stage, t)}`)))),
    showAll
      ? h('div', { className: 'da-stage-detail' },
        stages.map(stage => h('div', { key: stage.id, style: { marginBottom: 6 } },
          h('strong', null, `${wf.template ? stage.label : workflowStageLabel(stage, t)} · ${t(`workflow.status.${stage.status || 'pending'}`)}`),
          stage.note && h('p', null, stage.note))))
      : (selectedStage?.note || selectedStageID && selectedStage?.result) && h('div', { className: 'da-stage-detail' },
        h('strong', null, wf.template ? selectedStage.label : workflowStageLabel(selectedStage, t)),
        selectedStage.result && h('p', null, selectedStage.result),
        selectedStage.note && h('p', null, selectedStage.note)));

  return h('article', { className: 'da-card' }, header, historyBlock, workflowBody);
}

function ErrorBadge({ category, t }) {
  if (!category) return null;
  const known = ['quota_exceeded', 'network_error', 'tool_error', 'business_or_test_failed', 'runtime_crash', 'out_of_scope'];
  return h('span', { className: 'da-badge', 'data-tone': 'error', title: category },
    known.includes(category) ? t(`errorCategory.${category}`) : category);
}

function taskTime(task, t) {
  const started = task.started_at || task.event?.started_at;
  const running = task.state === 'running';
  const ended = running ? undefined : task.event?.finished_at || task.updated_at;
  return {
    label: formatTaskStart(started, ended, { running, locale: t('locale') }),
    full: `${t('tasks.started')} ${started || '—'} · ${t('tasks.ended')} ${running ? t('status.running') : ended || '—'} · ${t('tasks.duration')} ${formatDuration(started, ended)}`,
  };
}

function TaskSummary({ text, t }) {
  const [expanded, setExpanded] = useState(false);
  return text && h('button', {
    type: 'button', className: `da-summary ${expanded ? 'da-expanded' : ''}`,
    'aria-expanded': expanded, onClick: () => setExpanded(v => !v),
  }, expanded ? text : formatSummaryPreview(text, t));
}

function SessionLabel({ task, t }) {
  const id = agentSessionId(task);
  return task.request?.session_mode === 'new_clean'
    ? h('span', { className: 'da-session-pill', 'data-mode': 'new_clean', title: id }, t('tasks.independent'))
    : id && h('span', { className: 'da-mono', title: id }, shortSessionId(id));
}

export function TaskCard({ task, index, hostName, sessionTitle, workflowTitle, busy, onLogs, onCancel, onCopy, copiedId, t }) {
  const [showFiles, setShowFiles] = useState(false);
  const req = task.request ?? {};
  const ev = task.event ?? {};
  const id = req.dispatch_id;
  const terminal = ['completed', 'failed', 'cancelled'].includes(task.state);
  const time = taskTime(task, t);
  const title = resolveTaskTitle({ request: req }, workflowTitle) || resolveTaskTitle(task);
  const nested = index != null;

  return h('article', { className: nested ? 'da-task-detail' : 'da-card' },
    h('div', { className: 'da-card-head' },
      h('div', { style: { minWidth: 0 } },
        nested && h('span', { className: 'da-muted', title: agentSessionId(task) },
          `#${index + 1} ${t(`sessionMode.${req.session_mode || 'new'}`)}`),
        h('div', { className: 'da-card-title' }, title),
        h('div', { className: 'da-meta-row' },
          !nested && sessionTitle && h('span', null, `${t('tasks.session')}: ${sessionTitle}`),
          hostName && h('span', null, hostName),
          req.agent_name && h('span', { className: 'da-mono' }, req.agent_name),
          req.role && h('span', null, req.role),
          time.label && h('span', { title: time.full }, time.label))),
      h(Badge, { tone: toneForTask(task.state), pulse: task.state === 'running' }, t(`status.${task.state || 'unknown'}`))),

    h('div', { className: 'da-meta-row' },
      (!nested || req.session_mode === 'new_clean') && h(SessionLabel, { task, t }),
      workflowTitle && h('span', null, `${t('tasks.workflow')}: ${workflowTitle}`),
      h('span', { className: 'da-mono', title: t('tasks.dispatchId') }, id),
      h(ErrorBadge, { category: ev.error_category, t })),
    h(TaskSummary, { text: ev.summary, t }),

    task.out_of_scope_warning && h('div', { className: 'da-banner da-banner-error', style: { marginTop: 8, flexDirection: 'column', gap: 4 } },
      h('div', { style: { display: 'flex', alignItems: 'center', justifyContent: 'space-between', width: '100%' } },
        h('span', { style: { display: 'inline-flex', alignItems: 'center', gap: 5, fontWeight: 600 } },
          Icons.warning(13),
          t('tasks.outOfScopeCount', { count: (task.out_of_scope_files ?? []).length })),
        h('button', {
          type: 'button',
          className: 'da-btn da-btn-ghost da-btn-sm',
          onClick: () => setShowFiles(v => !v),
        }, showFiles ? t('common.collapse') : t('common.expand'))),
      showFiles && h('div', { className: 'da-mono', style: { fontSize: 11 } },
        (task.out_of_scope_files ?? []).join('\n'))),

    h('div', { className: 'da-actions' },
      h('button', {
        type: 'button',
        className: 'da-btn da-btn-sm',
        disabled: busy,
        onClick: () => onLogs(id, time.full),
      }, Icons.terminal(12), t(nested ? 'tasks.logs' : 'tasks.latestLogs')),
      h('button', {
        type: 'button',
        className: 'da-btn da-btn-sm',
        onClick: () => onCopy(id),
      }, Icons.copy(12), copiedId === id ? t('common.copied') : t('tasks.copyId')),
      !terminal && h('button', {
        type: 'button',
        className: 'da-btn da-btn-sm da-btn-danger',
        disabled: busy,
        onClick: () => onCancel(id),
      }, t('tasks.cancel'))));
}

export function LogDrawer({ log, logFile, busy, copiedKey, logRef, onSwitchFile, onCopy, onClose, t }) {
  if (!log) return null;
  return h('section', { ref: logRef, className: 'da-log-box', 'aria-label': t('logTitle') },
    h('div', { className: 'da-log-head' },
      h('div', { className: 'da-log-head-top' },
        h('div', { className: 'da-log-title' }, Icons.terminal(14), h('span', null, t('logTitle'))),
        h('button', {
          type: 'button',
          className: 'da-btn da-btn-ghost da-icon-btn da-btn-sm',
          'aria-label': t('common.close'),
          onClick: onClose,
        }, Icons.close(13))),
      log.timeMeta && h('div', { className: 'da-log-time' }, log.timeMeta),
      h('div', { className: 'da-log-actions' },
        h('span', { className: 'da-mono da-muted da-log-id', title: log.id, style: { marginRight: 'auto' } }, log.id),
        ['output.log', 'runner.log'].map(fname => h('button', {
          key: fname,
          type: 'button',
          className: `da-btn da-btn-sm ${logFile === fname ? 'da-btn-primary' : ''}`,
          disabled: busy,
          onClick: () => onSwitchFile(log.id, fname),
        }, fname)),
        h('button', {
          type: 'button',
          className: 'da-btn da-btn-sm',
          onClick: onCopy,
        }, Icons.copy(12), copiedKey === 'log' ? t('common.copied') : t('common.copy')))),
    h('pre', { className: 'da-log-pre' }, log.text || t('noLogs')));
}

function recentTime(ms, t) {
  if (!ms) return '';
  const date = new Date(ms);
  return date.toLocaleString(t('locale'), { month: 'numeric', day: 'numeric', hour: '2-digit', minute: '2-digit', hour12: false });
}

function TaskHistory({ group, hostMap, workflowMap, ...props }) {
  return h('div', { className: 'da-history' }, group.tasks.map((task, index) => {
    const req = task.request;
    return h(TaskCard, {
      ...props, key: req.dispatch_id, task, index,
      hostName: hostMap?.[req.host_id]?.display_name || req.host_id,
      workflowTitle: workflowMap?.[req.workflow_id]?.title,
    });
  }));
}

function BranchRow({ expanded, toggle, id, showId = true, label, state, count, updated, t }) {
  return h('button', { type: 'button', className: 'da-tree-session-head', 'aria-expanded': expanded, onClick: toggle },
    expanded ? Icons.chevronDown(12) : Icons.chevronRight(12),
    h('span', { className: 'da-dot', 'data-tone': toneForTask(state), title: t(`status.${state}`) }),
    h('strong', { title: id || label }, label),
    id && showId && h('span', { className: 'da-mono', title: id }, shortSessionId(id)),
    h('span', { className: 'da-muted' }, count),
    h('time', { className: 'da-muted' }, recentTime(updated, t)));
}

export function AgentSessionCard({ group, compact, ...props }) {
  const { latest, active, tasks, id, state, updated } = group;
  const { t, hostMap, workflowMap, sessionMap, onLogs, onCancel, busy } = props;
  const [manual, setManual] = useState(null);
  const expanded = manual ?? !!active;
  const toggle = () => setManual(!expanded);
  const req = latest.request;
  const workflowTitle = workflowMap?.[req.workflow_id]?.title;
  const sessionTitle = sessionMap?.[req.owner_session_id]?.title;
  const hostName = hostMap?.[req.host_id]?.display_name || req.host_id;
  const label = req.title?.trim() || resolveTaskTitle({ request: req }, workflowTitle);
  const count = t('tasks.count', { count: tasks.length });
  const history = expanded && h(TaskHistory, { group, ...props });
  if (compact) return h('div', { className: 'da-tree-agent' },
    h(BranchRow, { expanded, toggle, label, id, state, count, updated, t }), history);
  if (tasks.length === 1) return h(TaskCard, { ...props, task: latest, hostName, sessionTitle, workflowTitle });

  return h('article', { className: 'da-card da-agent-group' },
    h('button', { type: 'button', className: 'da-group-toggle', 'aria-expanded': expanded, onClick: toggle },
      expanded ? Icons.chevronDown(14) : Icons.chevronRight(14),
      h('span', { className: 'da-card-title' }, label),
      h(Badge, { tone: toneForTask(state), pulse: state === 'running' }, t(`status.${state}`))),
    h('div', { className: 'da-meta-row' },
      [hostName, req.agent_name, req.role].filter(Boolean).join(' · '),
      h(SessionLabel, { task: latest, t }),
      h('span', null, count), h('time', null, recentTime(updated, t)),
      h(ErrorBadge, { category: latest.event?.error_category, t })),
    h(TaskSummary, { key: req.dispatch_id, text: latest.event?.summary, t }),
    h('div', { className: 'da-actions' },
      h('button', { type: 'button', className: 'da-btn da-btn-sm', disabled: busy,
        onClick: () => onLogs(req.dispatch_id, taskTime(latest, t).full) }, Icons.terminal(12), t('tasks.latestLogs')),
      active && h('button', { type: 'button', className: 'da-btn da-btn-danger da-btn-sm', disabled: busy,
        onClick: () => onCancel(active.request.dispatch_id) }, t('tasks.cancel'))),
    history);
}

function OwnerSession({ sid, tasks, ...props }) {
  const { t, sessionMap } = props;
  const groups = groupAgentSessions(tasks);
  const [manual, setManual] = useState(null);
  const expanded = manual ?? !!groups[0].active;
  const title = sessionMap?.[sid]?.title?.trim();
  const label = sid ? title || `${t('tasks.session')} ${shortSessionId(sid)}` : t('overview.directTasks');
  const updated = Math.max(Date.parse(sessionMap?.[sid]?.updated_at) || 0, ...groups.map(g => g.updated));
  return h('div', { className: 'da-tree-session' },
    h(BranchRow, { expanded, toggle: () => setManual(!expanded), label, id: sid, showId: !!title,
      state: groups[0].state, count: t('tasks.branchCount', { groups: groups.length, count: tasks.length }), updated, t }),
    expanded && groups.map(group => h(AgentSessionCard, { ...props, key: group.key, group, compact: true })));
}

export function OverviewTaskTreeSection({ groups, projectMap, copiedKey, ...props }) {
  const { t, hostMap } = props;
  return h('section', { className: 'da-section' },
    h('div', { className: 'da-section-head' },
      h('h3', { className: 'da-section-title' }, Icons.layers(14), t('overview.taskTree'))),
    groups.length ? groups.map(group => {
      const project = projectMap?.[group.projectId];
      const host = hostMap?.[project?.primary_host];
      const sessions = [...group.sessions.entries()];
      if (group.direct.length) sessions.push(['', group.direct]);
      const recent = ([sid, tasks]) => Math.max(Date.parse(props.sessionMap?.[sid]?.updated_at) || 0,
        ...tasks.map(task => Date.parse(task.updated_at || task.started_at) || 0));
      sessions.sort((a, b) => recent(b) - recent(a));
      return h('article', { className: 'da-tree-ws', key: group.projectId },
        h('div', { className: 'da-card-title' }, group.projectId),
        h('div', { className: 'da-meta-row' },
          `${host?.display_name || project?.primary_host || '—'} · ~/projects/${project?.rel_path || group.projectId}`),
        sessions.map(([sid, tasks]) => h(OwnerSession, { ...props, key: sid, sid, tasks, copiedId: copiedKey })));
    }) : h('div', { className: 'da-empty' }, t('overview.noTasks')));
}

export function OverviewHostsSection({
  hosts,
  controlVersion,
  controlHash,
  release,
  upgradableCount,
  busy,
  classifyVersion,
  onAddHost,
  onSyncAll,
  onOpenUpgrade,
  onSyncOne,
  onUpgradeOne,
  t,
}) {
  return h('section', { className: 'da-section' },
    h('div', { className: 'da-section-head' },
      h('h3', { className: 'da-section-title' }, Icons.server(14), t('globalHosts'), h('span', { className: 'da-pill-count' }, hosts.length)),
      h('div', { className: 'da-header-actions' },
        h('button', {
          type: 'button',
          className: 'da-btn da-btn-sm',
          disabled: busy,
          onClick: onAddHost,
        }, Icons.plus(12), t('host.addTitle')),
        h('button', {
          type: 'button',
          className: 'da-btn da-btn-sm',
          disabled: busy,
          onClick: onSyncAll,
        }, Icons.refresh(11), t('sync')),
        h('button', {
          type: 'button',
          className: `da-btn da-btn-sm ${upgradableCount > 0 ? 'da-btn-primary' : ''}`,
          disabled: busy,
          onClick: onOpenUpgrade,
        }, Icons.upgrade(12), upgradableCount > 0 ? `${t('upgrade')} (${upgradableCount})` : t('upgrade')))),
    h('div', { className: 'da-banner', style: { marginBottom: 10, justifyContent: 'space-between', flexWrap: 'wrap' } },
      h('span', { className: 'da-mono' }, `${t('upgrade.controlVersion')}: ${controlVersion}${controlHash ? ` #${controlHash}` : ''}`),
      h('span', { className: 'da-mono da-muted' }, `${t('upgrade.targetRelease')}: ${release?.version || t('upgrade.noRelease')}`)),
    hosts.length > 0
      ? h('div', { className: 'da-grid da-grid-2' },
        hosts.map(host => {
          const verInfo = classifyVersion(host);
          const verTone = verInfo.kind === 'latest' ? 'success'
            : (verInfo.kind === 'upgradable' || verInfo.kind === 'mismatch') ? 'warn'
            : 'muted';
          const online = host.state === 'online' || host.state === 'busy';
          return h('article', { className: 'da-card', key: host.host_id },
            h('div', { className: 'da-card-head' },
              h('div', { style: { minWidth: 0 } },
                h('div', { className: 'da-card-title' }, host.display_name || host.host_id),
                h('div', { className: 'da-meta-row' },
                  h('span', { className: 'da-mono' }, host.host_id),
                  host.os && h('span', null, `${host.os}/${host.arch}`))),
              h(Badge, { tone: toneForHost(host.state), pulse: host.state === 'busy' }, t(`status.${host.state || 'offline'}`))),
            h('div', { className: 'da-meta-row' },
              h('span', { className: 'da-mono' }, `${t('version')}: ${verInfo.currentVer}${verInfo.currentHash ? ` #${verInfo.currentHash}` : ''}`),
              h(Badge, { tone: verTone }, t(`versionState.${verInfo.kind}`))),
            h('div', { className: 'da-meta-row' },
              h('span', null, `${t('disk')} ${host.state === 'offline' ? t('unavailable') : `${(host.disk_free_gb ?? 0).toFixed(1)} GB`}`),
              host.sync_bundle && h('span', null, `${t('infra.syncGroup')}: ${host.sync_bundle}`),
              host.sync_hash && h('span', { className: 'da-mono' }, `#${shortHash(host.sync_hash)}`)),
            host.agents?.length > 0 && h('div', { className: 'da-chips' },
              host.agents.map(a => h('span', { key: a, className: 'da-chip' }, a))),
            host.desktop_paused && h('div', { className: 'da-banner da-banner-warn', style: { marginTop: 8 } }, Icons.shield(13), t('desktopPaused')),
            host.notice && h('div', { className: 'da-banner da-banner-warn', style: { marginTop: 8 } }, Icons.warning(13), host.notice),
            host.host_id !== 'control-local' && online && h('div', { className: 'da-actions' },
              h('button', {
                type: 'button',
                className: 'da-btn da-btn-sm',
                disabled: busy,
                onClick: () => onSyncOne(host.host_id),
              }, t('actions.syncOne')),
              h('button', {
                type: 'button',
                className: 'da-btn da-btn-sm',
                disabled: busy || verInfo.kind === 'missing_pkg',
                onClick: () => onUpgradeOne(host.host_id),
              }, t('actions.upgradeOne'))));
        }))
      : h('div', { className: 'da-empty' }, t('noHosts')));
}

export function OverviewAssetsSection({ assets, syncBundles, busy, onRefreshAll, onOpenGlobalAssets, t }) {
  return h('section', { className: 'da-section' },
    h('div', { className: 'da-section-head' },
      h('h3', { className: 'da-section-title' }, Icons.file(14), t('infra.assets')),
      h('div', { className: 'da-header-actions' },
        onOpenGlobalAssets && h('button', {
          type: 'button',
          className: 'da-btn da-btn-sm',
          disabled: busy,
          onClick: onOpenGlobalAssets,
        }, t('assets.openGlobal')),
        h('button', {
          type: 'button',
          className: 'da-btn da-btn-sm',
          disabled: busy,
          onClick: onRefreshAll,
        }, Icons.refresh(11), t('actions.refreshAll')))),
    h('div', { className: 'da-grid da-grid-2' },
      h('div', { className: 'da-card' },
        h('div', { className: 'da-card-title' }, t('infra.anchorShared')),
        h('div', { className: 'da-meta-row' },
          h('span', { className: 'da-mono' }, assets?.anchor_shared_dir || '~/.dist-agent/anchor-shared'),
          assets?.shared_agents_md_hash && h('span', { className: 'da-mono' }, `#${shortHash(assets.shared_agents_md_hash)}`)),
        h('div', { className: 'da-chips' },
          (assets?.managed_skills ?? ['dist-orchestrator', 'dist-workflow']).map(s => h(Badge, { key: s, tone: 'brand' }, s)))),
      h('div', { className: 'da-card' },
        h('div', { className: 'da-card-title' }, t('infra.workerBundles')),
        syncBundles
          ? Object.entries(syncBundles).map(([bName, bInfo]) => h('div', { key: bName, style: { marginTop: 6 } },
            h('div', { className: 'da-meta-row' },
              h('strong', null, bName),
              bInfo.hash && h('span', { className: 'da-mono' }, `#${shortHash(bInfo.hash)}`)),
            bInfo.files?.length > 0 && h('div', { className: 'da-chips' },
              bInfo.files.map(f => h('span', { key: f, className: 'da-chip da-mono' }, f)))))
          : h('p', { className: 'da-subtitle' }, t('infra.noBundleData')))));
}

export function SettingsView({
  cronDraft,
  defaultHostDraft,
  defaultBackendDraft,
  cronValidation,
  cronNextDate,
  hosts,
  settings,
  busy,
  onCronChange,
  onHostChange,
  onBackendChange,
  onSave,
  onRefreshAll,
  onSyncAll,
  onCleanTmp,
  t,
}) {
  return h('div', { className: 'da-stack' },
    h('div', { className: 'da-banner da-banner-info' }, t('settings.workspaceHint')),
    h('section', { className: 'da-section' },
      h('div', { className: 'da-section-head' },
        h('h3', { className: 'da-section-title' }, Icons.sliders(14), t('infra.settings'))),
      h('div', { className: 'da-card' },
        h('div', { className: 'da-kv-grid' },
          h('label', { className: 'da-kv-label', htmlFor: 'da-sync-cron-settings' }, t('settings.syncCron')),
          h('div', { style: { display: 'flex', flexDirection: 'column', gap: 6 } },
            h('input', {
              id: 'da-sync-cron-settings',
              className: 'da-input da-mono',
              placeholder: '0 9,21 * * *',
              value: cronDraft,
              onChange: e => onCronChange(e.target.value),
            }),
            h('span', { className: 'da-subtitle' }, cronValidation.valid
              ? (cronValidation.disabled ? t('settings.cronDisabledHint') : cronNextDate ? t('settings.cronNextHint', { time: cronNextDate.toLocaleString() }) : '')
              : t(`settings.${cronValidation.error}`))),
          h('label', { className: 'da-kv-label', htmlFor: 'da-def-host-settings' }, t('settings.defaultHost')),
          h('select', {
            id: 'da-def-host-settings',
            className: 'da-select',
            value: defaultHostDraft,
            onChange: e => onHostChange(e.target.value),
          },
          h('option', { value: '' }, '—'),
          ...hosts.filter(x => x.host_id !== 'control-local').map(host =>
            h('option', { key: host.host_id, value: host.host_id }, host.display_name || host.host_id))),
          h('label', { className: 'da-kv-label', htmlFor: 'da-def-mcp-settings' }, t('settings.defaultMcp')),
          h('select', {
            id: 'da-def-mcp-settings',
            className: 'da-select',
            value: defaultBackendDraft,
            onChange: e => onBackendChange(e.target.value),
          },
          h('option', { value: 'serena' }, 'serena'),
          h('option', { value: 'desktop-commander' }, 'desktop-commander'),
          h('option', { value: 'none' }, 'none')),
          h('span', { className: 'da-kv-label' }, t('settings.endpoints')),
          h('span', { className: 'da-mono da-muted' }, `${settings?.local_api || '127.0.0.1:7701'} · LAN ${settings?.control_listen || '0.0.0.0:7700'}`)),
        h('div', { className: 'da-actions' },
          h('button', {
            type: 'button',
            className: 'da-btn da-btn-primary da-btn-sm',
            disabled: busy || !cronValidation.valid,
            onClick: onSave,
          }, t('settings.save'))))),
    h('section', { className: 'da-section' },
      h('div', { className: 'da-section-head' },
        h('h3', { className: 'da-section-title' }, Icons.refresh(14), t('settings.maintenance'))),
      h('div', { className: 'da-actions' },
        h('button', {
          type: 'button',
          className: 'da-btn da-btn-sm',
          disabled: busy,
          onClick: onRefreshAll,
        }, t('actions.refreshAll')),
        h('button', {
          type: 'button',
          className: 'da-btn da-btn-sm',
          disabled: busy,
          onClick: onSyncAll,
        }, t('sync')),
        h('button', {
          type: 'button',
          className: 'da-btn da-btn-sm',
          disabled: busy,
          onClick: onCleanTmp,
        }, t('actions.cleanTmp')))));
}
