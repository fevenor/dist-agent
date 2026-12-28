import React, { useEffect, useMemo, useRef, useState } from 'react';
import { Icons } from './icons.js';
import {
  ARCHETYPES,
  agentSessionId,
  alignReasoningLevel,
  canonicalHarness,
  collectHarnessChoices,
  collectHostHarnesses,
  collectModelFamilies,
  BLOCK_NATIVE_OPTIONS,
  dedupeModels,
  DEFAULT_PREVIEW_TEMPLATE,
  distinctFamilyModels,
  familyModelByKey,
  formatDuration,
  formatModelLabel,
  formatSummaryPreview,
  formatTaskStart,
  groupAgentSessions,
  groupModelOptions,
  harnessOptionsForTarget,
  injectableSkills,
  isFixedReasoningModel,
  ISOLATIONS,
  modelOptionsForStage,
  nextCronRun,
  normalizeArchetype,
  reasoningOptionsForTarget,
  safeParseJSON,
  shortHash,
  shortSessionId,
  stageHint,
  validateAgentsDraft,
  validateCron,
  workflowTemplateList,
} from './utils.js';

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

export function toneForTemplate(template) {
  const id = String(template || '').toLowerCase();
  if (id.startsWith('l3')) return 'warn';
  if (id.startsWith('l2')) return 'brand';
  return 'default';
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
  const rolePart = req.stage_id
    ? `${req.stage_id}${req.role ? ` (${req.role})` : ''}`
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

export function PanelHeader({
  logo,
  title,
  connected,
  subtitle,
  busy,
  refreshLabel,
  onRefresh,
  presets = [],
  activePreset = '',
  onSelectPreset,
  t,
}) {
  const presetLabel = t ? t('preset.defaultLabel') : '默认模型预设';
  const presetPlaceholder = presets.length
    ? (t ? t('preset.placeholder') : '选择预设…')
    : (t ? t('preset.none') : '暂无预设');
  const showPresetSelect = presets.length > 0 || Boolean(onSelectPreset);
  // 预设下拉独占一行、弹性占满可用宽度：单行省略，悬浮（title）看完整名称，不与品牌区争宽度。
  const activePresetLabel = presets.find(p => p.id === activePreset)?.label || '';
  return h('header', { className: 'da-header' },
    h('div', { className: 'da-header-top' },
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
        }, Icons.refresh(13)))),
    showPresetSelect && h('label', { className: 'da-preset-wrap' },
      h('span', { className: 'da-preset-label' }, presetLabel),
      h('select', {
        className: 'da-select da-preset-select',
        'aria-label': presetLabel,
        title: activePresetLabel || presetLabel,
        value: activePreset || '',
        disabled: busy || !presets.length,
        onChange: e => onSelectPreset?.(e.target.value),
      },
      (!activePreset || !presets.some(p => p.id === activePreset)) && h('option', { value: '' }, presetPlaceholder),
      presets.map(p => h('option', { key: p.id, value: p.id }, p.label || p.id)))));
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
    /* 第三 Tab：轻量热配置（模型优先、全下拉），不是原始 YAML 编辑台 */
    h('button', {
      type: 'button',
      role: 'tab',
      className: 'da-seg-btn',
      'aria-selected': mainTab === 'settings',
      onClick: () => onSelectTab('settings'),
    },
    Icons.sliders(13),
    t('tabs.settings')));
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
          h('span', { className: 'da-mono' }, `~/projects/${relPath}`),
          project?.source && project.source !== 'disk' && project.source !== 'registered' && h(Badge, { tone: 'muted' }, t(`projectSource.${project.source}`)))),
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
  if (byId) return byId;
  return stages.find(stage => ['running', 'dispatching', 'needs_ignition'].includes(stage.status))
    || stages.find(stage => stage.status === 'waiting_user')
    || stages.find(stage => stage.status === 'pending')
    || stages[stages.length - 1];
}

function stageShortName(stage, t) {
  return ['intake', 'detail_design', 'implement', 'freeze_smoke', 'verify', 'deliver', 'outline', 'ui_design'].includes(stage.id)
    ? t(`workflow.short.${stage.id}`) : workflowStageLabel(stage, t);
}

export function WorkflowCard({ wf, state = null, busy = false, onUpdateNode, onOpenArtifact, t }) {
  const [showHistory, setShowHistory] = useState(false);
  const [showAll, setShowAll] = useState(false);
  const [selectedStageID, setSelectedStageID] = useState('');
  const history = wf.escalations ?? [];
  const lastChange = history[history.length - 1];
  const stages = Array.isArray(wf.stages) ? wf.stages : [];
  const currentStage = pickCurrentStage(wf, stages);
  const selectedStage = stages.find(stage => stage.id === selectedStageID) || currentStage;
  const doneCount = stages.filter(stage => ['done', 'skipped'].includes(stage.status)).length;
  const wfStatus = wf.status || wf.state || '';
  const fixRounds = wf.fix_rounds ?? wf.fix_round ?? 0;
  const circuitBroken = Boolean(wf.circuit_broken || (wf.max_fix_rounds > 0 && fixRounds >= wf.max_fix_rounds));
  const warnings = [
    ...(wf.warning ? [wf.warning] : []),
    ...(Array.isArray(wf.warnings) ? wf.warnings : []),
  ].filter(Boolean);
  const hasAgentBinding = stages.some(s => s.role || s.model_id || s.model || s.harness || s.execution);
  const isPlanEditable = ['plan_draft', 'waiting_user', 'waiting_triage', 'blocked'].includes(wfStatus)
    || Boolean(wf.supports_takeover)
    || stages.some(s => ['waiting_user', 'waiting_triage', 'blocked'].includes(s.status) || s.supports_takeover);

  const allHarnesses = collectHostHarnesses(state);
  const harnessNames = [...new Set(allHarnesses.map(item => item.name).filter(Boolean))];
  const allHosts = Object.values(state?.hosts ?? {}).sort((a, b) => String(a.host_id).localeCompare(String(b.host_id)));

  const header = h('div', { className: 'da-card-head' },
    h('div', { style: { minWidth: 0 } },
      h('div', { className: 'da-card-title' }, wf.title || wf.workflow_id),
      h('div', { className: 'da-meta-row' },
        h('span', { className: 'da-mono' }, wf.project_id),
        wf.active_preset && h('span', { className: 'da-chip' }, wf.active_preset),
        wf.reason && h('span', null, wf.reason))),
    h('div', { className: 'da-dir-tags' },
      circuitBroken && h('span', { className: 'da-badge da-circuit-badge', 'data-tone': 'error' },
        t('workflow.circuitBroken', { round: wf.fix_rounds ?? wf.fix_round ?? wf.max_fix_rounds ?? 2, max: wf.max_fix_rounds ?? 2 })),
      lastChange && h('button', {
        type: 'button',
        className: 'da-badge da-level-history-button',
        'aria-expanded': showHistory,
        onClick: () => setShowHistory(v => !v),
      }, `${lastChange.from} → ${lastChange.to}`, showHistory ? Icons.chevronDown(11) : Icons.chevronRight(11)),
      h(Badge, { tone: toneForTemplate(wf.template) }, wf.template_label || state?.workflow_templates?.[wf.template]?.label || wf.template || '')));

  const historyBlock = showHistory && history.length > 0 && h('div', { className: 'da-level-box' },
    h('strong', null, t('workflow.escalationTitle', { template: wf.template_label || wf.template || '', count: stages.length })),
    history.map((item, idx) => h('div', { key: idx, style: { fontSize: 11.5 } },
      `${item.from} → ${item.to}: ${item.reason || '—'}`)));

  const warningBlock = warnings.length > 0 && h('div', { className: 'da-stack-tight', style: { marginTop: 8 } },
    warnings.map((msg, idx) => h('div', { key: idx, className: 'da-banner da-banner-warn', role: 'status' },
      Icons.warning(13),
      h('span', null, msg))));

  const planRowsBlock = hasAgentBinding && h('div', { className: 'da-plan-list' },
    stages.map((stage, index) => {
      const stageLabel = wf.template ? (stage.label || workflowStageLabel(stage, t)) : workflowStageLabel(stage, t);
      const currentModel = stage.model_id || stage.model || stage.execution?.model_id || stage.execution?.model || '';
      const currentReasoning = stage.reasoning || stage.reasoning_level || stage.execution?.reasoning || stage.execution?.reasoning_level || '';
      const currentHarness = stage.harness || stage.execution?.harness || '';
      const currentHost = stage.host_id || stage.execution?.host_id || wf.host_id || '';
      const isAgentStage = Boolean(stage.role || currentModel || currentHarness || stage.execution);
      const stageEditable = Boolean(
        isAgentStage && onUpdateNode && isPlanEditable && (
          stage.supports_takeover
          || ['waiting_user', 'waiting_triage', 'blocked'].includes(stage.status)
          || !['done', 'skipped'].includes(stage.status)
          || stage.id === wf.current_stage
        ),
      );
      const options = stageEditable ? modelOptionsForStage(state, stage, wf) : [];
      const matchedOpt = options.find(o => o.model === currentModel && (!currentHarness || o.harness === currentHarness) && (!currentHost || o.host_id === currentHost))
        || options.find(o => o.model === currentModel && (!currentHarness || o.harness === currentHarness))
        || options.find(o => o.model === currentModel);
      const modelValue = matchedOpt ? matchedOpt.key : currentModel;
      const fixedReasoning = Boolean(matchedOpt && (!Array.isArray(matchedOpt.reasoning_levels) || matchedOpt.reasoning_levels.length === 0));
      const baseReasoningLevels = fixedReasoning
        ? []
        : (matchedOpt?.reasoning_levels?.length ? matchedOpt.reasoning_levels : ['low', 'medium', 'high']);
      const reasoningLevels = currentReasoning && !baseReasoningLevels.includes(currentReasoning)
        ? [currentReasoning, ...baseReasoningLevels]
        : baseReasoningLevels;
      const hostChoices = allHosts.some(x => x.host_id === currentHost) || !currentHost
        ? allHosts
        : [{ host_id: currentHost, display_name: currentHost }, ...allHosts];
      const harnessChoices = currentHarness && !harnessNames.includes(currentHarness)
        ? [currentHarness, ...harnessNames]
        : harnessNames;
      // 对齐提示只在有内容、且未在流程级/阶段级告警里出现过时展示，避免同一报错渲染两遍。
      const hint = stageHint(stage, [...warnings, stage.warning]);
      const hostLabel = hostId => state?.hosts?.[hostId]?.display_name || hostId;

      return h('div', { key: stage.id, className: 'da-plan-row', 'data-status': stage.status || 'pending' },
        h('div', { className: 'da-plan-row-head' },
          h('div', { className: 'da-plan-row-title' },
            h('span', { className: 'da-muted' }, `${index + 1}.`),
            h('strong', null, stageLabel),
            stage.role && h('span', { className: 'da-chip da-mono' }, stage.role)),
          h(Badge, { tone: stage.status === 'done' ? 'success' : ['waiting_user', 'waiting_triage', 'blocked'].includes(stage.status) ? 'warn' : stage.status === 'in_progress' || stage.status === 'running' ? 'brand' : 'default' },
            t(`workflow.status.${stage.status || 'pending'}`)),
          // 阶段收齐后主控把完整产出落盘为报告：摘要被截断时从这里读全文。
          stage.artifact_path && onOpenArtifact && h('button', {
            type: 'button',
            className: 'da-btn da-btn-ghost da-btn-sm da-report-btn',
            'aria-label': t('workflow.viewReport', { stage: stageLabel }),
            title: stage.artifact_path,
            onClick: () => onOpenArtifact(wf, stage),
          }, Icons.file(12), t('workflow.viewReportLabel'))),
        stageEditable
          ? h('div', { className: 'da-plan-controls' },
            h('select', {
              className: 'da-select',
              'aria-label': t('workflow.nodeModel', { stage: stageLabel }),
              disabled: busy,
              value: modelValue,
              onChange: e => {
                const picked = options.find(o => o.key === e.target.value);
                if (!picked) return;
                const nextReasoning = (!Array.isArray(picked.reasoning_levels) || picked.reasoning_levels.length === 0)
                  ? ''
                  : alignReasoningLevel(currentReasoning, picked.reasoning_levels, picked.default_reasoning);
                onUpdateNode(wf, stage, {
                  model: picked.model,
                  reasoning: nextReasoning,
                  harness: picked.harness || currentHarness,
                  host_id: picked.host_id || currentHost,
                });
              },
            },
            !matchedOpt && currentModel && h('option', { value: currentModel, title: currentModel }, formatModelLabel(currentModel)),
            !matchedOpt && !currentModel && h('option', { value: '' }, t('workflow.selectModel')),
            // 按「主机 · 工具」分组，首选主机的分组排在最前；完整模型 ID 放在 title 里。
            groupModelOptions(options, currentHost).map(group => h('optgroup', {
              key: group.key,
              label: [hostLabel(group.host_id), group.harness].filter(Boolean).join(' · '),
            }, group.options.map(opt => h('option', { key: opt.key, value: opt.key, title: opt.model }, opt.label))))),
            h('select', {
              className: 'da-select da-plan-reasoning',
              'aria-label': t('workflow.nodeReasoning', { stage: stageLabel }),
              disabled: busy || (fixedReasoning && !currentReasoning),
              value: currentReasoning || '',
              onChange: e => onUpdateNode(wf, stage, {
                model: currentModel,
                reasoning: e.target.value,
                harness: currentHarness,
                host_id: currentHost,
              }),
            },
            !currentReasoning && h('option', { value: '' }, fixedReasoning ? t('settings.reasoningFixed') : t('workflow.selectReasoning')),
            reasoningLevels.map(lvl => h('option', { key: lvl, value: lvl }, lvl))),
            (harnessChoices.length > 0 || hostChoices.length > 0) && h('details', { className: 'da-plan-extra' },
              h('summary', null, t('workflow.tweakToolHost')),
              h('div', { className: 'da-plan-extra-grid' },
                harnessChoices.length > 0 && h('select', {
                  className: 'da-select',
                  'aria-label': t('workflow.nodeHarness', { stage: stageLabel }),
                  disabled: busy,
                  value: currentHarness || '',
                  onChange: e => onUpdateNode(wf, stage, {
                    model: currentModel,
                    reasoning: currentReasoning,
                    harness: e.target.value,
                    host_id: currentHost,
                  }),
                },
                !currentHarness && h('option', { value: '' }, t('workflow.selectHarness')),
                harnessChoices.map(name => h('option', { key: name, value: name }, name))),
                hostChoices.length > 0 && h('select', {
                  className: 'da-select',
                  'aria-label': t('workflow.nodeHost', { stage: stageLabel }),
                  disabled: busy,
                  value: currentHost || '',
                  onChange: e => onUpdateNode(wf, stage, {
                    model: currentModel,
                    reasoning: currentReasoning,
                    harness: currentHarness,
                    host_id: e.target.value,
                  }),
                },
                !currentHost && h('option', { value: '' }, t('workflow.selectHost')),
                hostChoices.map(host => h('option', { key: host.host_id, value: host.host_id }, host.display_name || host.host_id))))))
          : isAgentStage && (currentModel || currentHarness || currentHost) && h('div', { className: 'da-meta-row' },
            [currentModel, currentReasoning, currentHarness, currentHost].filter(Boolean).map((val, idx) =>
              h('span', { key: idx, className: 'da-chip da-mono', title: val }, idx === 0 ? formatModelLabel(val) : val))),
        hint && h('div', { className: 'da-meta-row da-muted' }, hint),
        stage.warning && h('div', { className: 'da-banner da-banner-warn', style: { marginTop: 4 } },
          Icons.warning(12),
          h('span', null, stage.warning)));
    }));

  const workflowBody = stages.length > 0 && h('div', { className: 'da-workflow-body' },
    h('div', { className: 'da-stage-now', 'data-waiting': String(currentStage?.status === 'waiting_user') },
      h('div', { className: 'da-stage-now-copy' },
        h('strong', null, wfStatus === 'plan_draft'
          ? t('workflow.planDraftTitle')
          : wf.current_stage
            ? [currentStage?.label || wf.current_stage, stageStatusLabel(currentStage?.status || 'pending', t)].join(' · ')
            : t('workflow.finished')),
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
    planRowsBlock,
    showAll
      ? h('div', { className: 'da-stage-detail' },
        stages.map(stage => h('div', { key: stage.id, style: { marginBottom: 6 } },
          h('strong', null, `${wf.template ? stage.label : workflowStageLabel(stage, t)} · ${t(`workflow.status.${stage.status || 'pending'}`)}`),
          stage.note && h('p', null, stage.note))))
      : (selectedStage?.note || selectedStageID && selectedStage?.result) && h('div', { className: 'da-stage-detail' },
        h('strong', null, wf.template ? selectedStage.label : workflowStageLabel(selectedStage, t)),
        selectedStage.result && h('p', null, selectedStage.result),
        selectedStage.note && h('p', null, selectedStage.note)));

  return h('article', { className: 'da-card' }, header, historyBlock, warningBlock, workflowBody);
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
          (req.execution?.harness || req.harness) && h('span', { className: 'da-mono' }, req.execution?.harness || req.harness),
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
  // 阶段完整报告复用日志抽屉：标题换成流程 · 阶段，不提供日志文件切换。
  const artifact = log.file === 'artifact';
  return h('section', { ref: logRef, className: 'da-log-box', 'aria-label': artifact ? log.title : t('logTitle') },
    h('div', { className: 'da-log-head' },
      h('div', { className: 'da-log-head-top' },
        h('div', { className: 'da-log-title' }, artifact ? Icons.file(14) : Icons.terminal(14), h('span', null, artifact ? log.title : t('logTitle'))),
        h('button', {
          type: 'button',
          className: 'da-btn da-btn-ghost da-icon-btn da-btn-sm',
          'aria-label': t('common.close'),
          onClick: onClose,
        }, Icons.close(13))),
      log.timeMeta && h('div', { className: 'da-log-time' }, log.timeMeta),
      h('div', { className: 'da-log-actions' },
        h('span', { className: 'da-mono da-muted da-log-id', title: artifact ? log.path : log.id, style: { marginRight: 'auto' } }, artifact ? log.path : log.id),
        !artifact && ['output.log', 'runner.log'].map(fname => h('button', {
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
    log.error
      ? h('div', { className: 'da-banner da-banner-warn', role: 'status', style: { marginTop: 8 } }, Icons.warning(13), log.error)
      : h('pre', { className: 'da-log-pre' }, log.text || (artifact ? t('log.reportEmpty') : t('noLogs'))));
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

function BranchRow({ expanded, toggle, id, showId = true, label, state, count, updated, icon = null, nodeTag = '', t }) {
  return h('button', { type: 'button', className: 'da-tree-session-head', 'aria-expanded': expanded, onClick: toggle },
    expanded ? Icons.chevronDown(12) : Icons.chevronRight(12),
    icon,
    h('span', { className: 'da-dot', 'data-tone': toneForTask(state), title: t(`status.${state}`) }),
    nodeTag && h('span', { className: 'da-tree-node-tag' }, nodeTag),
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
    h(BranchRow, { expanded, toggle, label, id, state, count, updated, nodeTag: t('overview.nodeType.agent'), t }), history);
  if (tasks.length === 1) return h(TaskCard, { ...props, task: latest, hostName, sessionTitle, workflowTitle });

  return h('article', { className: 'da-card da-agent-group' },
    h('button', { type: 'button', className: 'da-group-toggle', 'aria-expanded': expanded, onClick: toggle },
      expanded ? Icons.chevronDown(14) : Icons.chevronRight(14),
      h('span', { className: 'da-card-title' }, label),
      h(Badge, { tone: toneForTask(state), pulse: state === 'running' }, t(`status.${state}`))),
    h('div', { className: 'da-meta-row' },
      [hostName, req.execution?.harness || req.harness, req.role].filter(Boolean).join(' · '),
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

const taskTimestamp = task => Date.parse(task?.updated_at || task?.started_at || '') || 0;

function WorkflowBranch({ wf, tasks = [], templates = {}, ...props }) {
  const { t } = props;
  const wfStatus = wf.status || wf.state || '';
  const stages = Array.isArray(wf.stages) ? wf.stages : [];
  const doneCount = stages.filter(stage => ['done', 'skipped'].includes(stage.status)).length;
  const currentStage = stages.find(stage => stage.id === wf.current_stage)
    ?? stages.find(stage => !['done', 'skipped'].includes(stage.status));
  const groups = groupAgentSessions(tasks);
  const isWfActive = ['active', 'running', 'plan_draft', 'waiting_user', 'waiting_triage', 'blocked', 'paused'].includes(wfStatus);
  const hasActiveTask = groups.some(g => g.active);
  const [manual, setManual] = useState(null);
  const expanded = manual ?? (isWfActive || hasActiveTask);
  const templateLabel = wf.template_label || templates[wf.template]?.label || wf.template || '';
  const updated = formatStamp(wf.updated_at || wf.created_at);

  return h('div', { className: 'da-tree-wf' },
    h('button', {
      type: 'button',
      className: 'da-tree-wf-head',
      'aria-expanded': expanded,
      onClick: () => setManual(!expanded),
    },
    expanded ? Icons.chevronDown(11) : Icons.chevronRight(11),
    Icons.layers(12),
    h('span', { className: 'da-tree-node-tag' }, t('overview.nodeType.workflow')),
    templateLabel && h('span', { className: 'da-badge', 'data-tone': 'muted' }, templateLabel),
    h('strong', { title: wf.workflow_id }, wf.title || wf.workflow_id),
    wfStatus && h(Badge, { tone: flowTone(wfStatus), pulse: wfStatus === 'running' || wfStatus === 'active' }, flowStatusLabel(wfStatus, t)),
    stages.length > 0 && h('span', { className: 'da-muted da-mono' }, `${doneCount}/${stages.length}`),
    currentStage && h('span', { className: 'da-muted' }, `${t('overview.workflowCurrentStage')}：${currentStage.label || currentStage.id}`),
    updated && h('time', { className: 'da-muted' }, updated)),
    expanded && (groups.length > 0
      ? groups.map(group => h(AgentSessionCard, { ...props, key: group.key, group, compact: true }))
      : h('div', { className: 'da-tree-wf-empty' },
        stages.length > 0
          ? stages.map(stage => h('span', {
            key: stage.id,
            className: 'da-badge',
            'data-tone': stageTone(stage.status),
          }, `${stage.label || stage.id} · ${stageStatusLabel(stage.status, t)}`))
          : t('overview.workflowNoTasks'))));
}

function OwnerSession({ sid, tasks = [], workflows = [], templates = {}, ...props }) {
  const { t, sessionMap, workflowMap } = props;
  const wfById = new Map();
  for (const wf of workflows) {
    if (wf?.workflow_id) wfById.set(wf.workflow_id, wf);
  }
  for (const task of tasks) {
    const wfId = task.request?.workflow_id;
    if (wfId && workflowMap?.[wfId] && !wfById.has(wfId)) wfById.set(wfId, workflowMap[wfId]);
  }
  const wfTasksMap = new Map();
  const directTasks = [];
  for (const task of tasks) {
    const wfId = task.request?.workflow_id;
    if (wfId && wfById.has(wfId)) {
      if (!wfTasksMap.has(wfId)) wfTasksMap.set(wfId, []);
      wfTasksMap.get(wfId).push(task);
    } else {
      directTasks.push(task);
    }
  }
  const wfEntries = [...wfById.values()].sort((a, b) => {
    const tA = Math.max(Date.parse(a.updated_at || a.created_at || '') || 0, ...(wfTasksMap.get(a.workflow_id) ?? []).map(taskTimestamp));
    const tB = Math.max(Date.parse(b.updated_at || b.created_at || '') || 0, ...(wfTasksMap.get(b.workflow_id) ?? []).map(taskTimestamp));
    return tB - tA;
  });
  const allGroups = groupAgentSessions(tasks);
  const directGroups = groupAgentSessions(directTasks);
  const hasActiveWorkflow = wfEntries.some(wf => ['active', 'running', 'plan_draft', 'waiting_user', 'waiting_triage', 'blocked', 'paused'].includes(wf.status || wf.state));
  const [manual, setManual] = useState(null);
  const expanded = manual ?? (allGroups.some(g => g.active) || hasActiveWorkflow);
  const title = sessionMap?.[sid]?.title?.trim();
  const label = sid ? title || `${t('tasks.session')} ${shortSessionId(sid)}` : t('overview.directTasks');
  const updated = Math.max(
    Date.parse(sessionMap?.[sid]?.updated_at) || 0,
    ...allGroups.map(g => g.updated),
    ...wfEntries.map(wf => Date.parse(wf.updated_at || wf.created_at || '') || 0),
  );
  const sessionState = allGroups[0]?.state || (hasActiveWorkflow ? 'running' : 'completed');
  const countText = wfEntries.length > 0
    ? (tasks.length > 0
      ? t('overview.sessionWorkflowCount', { workflows: wfEntries.length, count: tasks.length })
      : t('overview.sessionWorkflowOnlyCount', { workflows: wfEntries.length }))
    : t('tasks.branchCount', { groups: allGroups.length, count: tasks.length });

  return h('div', { className: 'da-tree-session' },
    h(BranchRow, {
      expanded,
      toggle: () => setManual(!expanded),
      label,
      id: sid,
      showId: Boolean(title),
      icon: Icons.message(12),
      state: sessionState,
      count: countText,
      updated,
      t,
    }),
    expanded && wfEntries.map(wf => h(WorkflowBranch, {
      ...props,
      key: `wf:${wf.workflow_id}`,
      wf,
      tasks: wfTasksMap.get(wf.workflow_id) ?? [],
      templates,
    })),
    expanded && directGroups.length > 0 && h('div', { className: 'da-tree-wf', 'data-kind': 'direct' },
      wfEntries.length > 0 && h('div', { className: 'da-tree-wf-label' },
        Icons.terminal(11),
        h('span', { className: 'da-tree-node-tag' }, t('overview.nodeType.direct')),
        h('span', { className: 'da-muted' }, t('tasks.branchCount', { groups: directGroups.length, count: directTasks.length }))),
      directGroups.map(group => h(AgentSessionCard, { ...props, key: group.key, group, compact: true }))));
}

const ACTIVE_WORKFLOW_STATUSES = new Set(['active', 'plan_draft', 'running', 'waiting_user', 'waiting_triage', 'blocked', 'paused']);
const ACTIVE_TASK_STATUSES = new Set(['running', 'waiting_input', 'paused', 'unknown']);

function WorkspaceBranch({ group, project, host, sessions, defaultExpanded, forceState, t, ...props }) {
  const [manual, setManual] = useState(null);
  const lastForceToken = useRef(forceState?.token ?? 0);
  if ((forceState?.token ?? 0) !== lastForceToken.current) {
    lastForceToken.current = forceState?.token ?? 0;
    if (manual !== null) setManual(null);
  }
  const expanded = manual ?? (forceState?.open !== null && forceState?.open !== undefined ? forceState.open : defaultExpanded);
  const totalTasks = sessions.reduce((sum, s) => sum + s.tasks.length, 0);
  const totalWfs = sessions.reduce((sum, s) => sum + s.workflows.length, 0);
  const hasActiveWf = sessions.some(s => s.workflows.some(wf => ACTIVE_WORKFLOW_STATUSES.has(wf.status || wf.state)));
  const hasActiveTask = sessions.some(s => s.tasks.some(task => ACTIVE_TASK_STATUSES.has(task.state)));
  const latest = Math.max(
    0,
    ...sessions.flatMap(s => [
      Date.parse(props.sessionMap?.[s.sid]?.updated_at) || 0,
      ...s.tasks.map(taskTimestamp),
      ...s.workflows.map(wf => Date.parse(wf.updated_at || wf.created_at || '') || 0),
    ]),
  );
  const summaryBits = [
    t('overview.wsSummarySessions', { count: sessions.length }),
    totalWfs > 0 ? t('overview.wsSummaryWorkflows', { count: totalWfs }) : '',
    totalTasks > 0 ? t('tasks.count', { count: totalTasks }) : '',
  ].filter(Boolean).join(' · ');

  return h('article', { className: 'da-tree-ws', 'data-expanded': String(expanded) },
    h('button', {
      type: 'button',
      className: 'da-tree-ws-toggle',
      'aria-expanded': expanded,
      onClick: () => setManual(!expanded),
    },
    expanded ? Icons.chevronDown(13) : Icons.chevronRight(13),
    project?.is_git ? Icons.folderGit(14) : Icons.folder(14),
    h('span', { className: 'da-tree-node-tag' }, t('overview.nodeType.workspace')),
    h('strong', { className: 'da-tree-ws-name' }, group.projectId),
    (hasActiveWf || hasActiveTask) && h(Badge, { tone: 'brand', pulse: true }, t('overview.wsActive')),
    h('span', { className: 'da-muted da-tree-ws-meta' },
      [host?.display_name || project?.primary_host || '—', summaryBits].filter(Boolean).join(' · ')),
    latest > 0 && h('time', { className: 'da-muted da-tree-ws-time' }, recentTime(latest, t))),
    expanded && h('div', { className: 'da-tree-ws-body' },
      h('div', { className: 'da-meta-row' },
        `${host?.display_name || project?.primary_host || '—'} · ~/projects/${project?.rel_path || group.projectId}`),
      sessions.map(({ sid, tasks, workflows }) => h(OwnerSession, {
        ...props,
        t,
        key: sid,
        sid,
        tasks,
        workflows,
        templates: props.templates,
        copiedId: props.copiedKey,
      }))));
}

export function OverviewTaskTreeSection({ groups, projectMap, copiedKey, templates = {}, ...props }) {
  const { t, hostMap } = props;
  const [forceState, setForceState] = useState({ token: 0, open: null });
  const prepared = groups.map(group => {
    const project = projectMap?.[group.projectId];
    const host = hostMap?.[project?.primary_host];
    const sessionWfs = group.sessionWorkflows instanceof Map ? group.sessionWorkflows : new Map();
    const directWfs = Array.isArray(group.directWorkflows) ? group.directWorkflows : [];
    const sessionIds = new Set([...group.sessions.keys(), ...sessionWfs.keys()]);
    const sessions = [...sessionIds].map(sid => ({
      sid,
      tasks: group.sessions.get(sid) ?? [],
      workflows: sessionWfs.get(sid) ?? [],
    }));
    if (group.direct.length || directWfs.length) {
      sessions.push({ sid: '', tasks: group.direct, workflows: directWfs });
    }
    const recent = ({ sid, tasks, workflows }) => Math.max(
      Date.parse(props.sessionMap?.[sid]?.updated_at) || 0,
      ...tasks.map(taskTimestamp),
      ...workflows.map(wf => Date.parse(wf.updated_at || wf.created_at || '') || 0),
    );
    sessions.sort((a, b) => recent(b) - recent(a));
    const defaultExpanded = sessions.some(s =>
      s.tasks.some(task => ACTIVE_TASK_STATUSES.has(task.state))
      || s.workflows.some(wf => ACTIVE_WORKFLOW_STATUSES.has(wf.status || wf.state)));
    return { group, project, host, sessions, defaultExpanded };
  });
  const anyAllOpen = forceState.open === true || (forceState.open === null && prepared.every(item => item.defaultExpanded));
  return h('section', { className: 'da-section' },
    h('div', { className: 'da-section-head' },
      h('h3', { className: 'da-section-title' }, Icons.layers(14), t('overview.taskTree'),
        prepared.length > 0 && h('span', { className: 'da-pill-count' }, prepared.length)),
      prepared.length > 1 && h('div', { className: 'da-header-actions' },
        h('button', {
          type: 'button',
          className: 'da-btn da-btn-sm',
          onClick: () => setForceState(prev => ({ token: prev.token + 1, open: !anyAllOpen })),
        }, anyAllOpen ? t('overview.collapseAll') : t('overview.expandAll')))),
    prepared.length
      ? prepared.map(({ group, project, host, sessions, defaultExpanded }) => h(WorkspaceBranch, {
        ...props,
        key: group.projectId,
        group,
        project,
        host,
        sessions,
        defaultExpanded,
        forceState,
        templates,
        copiedKey,
      }))
      : h('div', { className: 'da-empty' }, t('overview.noTasks')));
}

// 工具行默认展示的型号：优先挑 model_routing 里把该工具设为家族载体的那个家族的型号（如 codebuddy 优先显示 DeepSeek 系，
// 而不是排在首位的 MiniMax），其次该工具自己的默认型号，最后第一项。
export function preferredPreviewModel(models = [], harnessName = '', routing = {}) {
  const canon = canonicalHarness(harnessName);
  const families = Object.keys(routing ?? {}).filter(family => {
    const carrier = routing[family] ?? {};
    return (carrier.cli && canonicalHarness(carrier.cli) === canon) || (carrier.desktop && carrier.desktop === harnessName);
  });
  const inFamily = model => {
    const id = String(model?.id ?? '').toLowerCase();
    const provider = String(model?.provider ?? '').toLowerCase();
    return families.some(family => id.includes(family.toLowerCase()) || provider === family.toLowerCase());
  };
  const isDefault = model => typeof model === 'object' && (model.is_default || model.isDefault);
  return models.find(model => inFamily(model) && isDefault(model))
    ?? models.find(model => inFamily(model))
    ?? models.find(model => isDefault(model))
    ?? models[0];
}

export function OverviewHostsSection({
  hosts,
  state = null,
  controlVersion,
  controlHash,
  release,
  upgradableCount,
  busy,
  classifyVersion,
  onAddHost,
  onRefreshCapabilities,
  onSyncAll,
  onOpenUpgrade,
  onSyncOne,
  onUpgradeOne,
  routing = {},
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
        onRefreshCapabilities && h('button', {
          type: 'button',
          className: 'da-btn da-btn-sm',
          disabled: busy,
          onClick: onRefreshCapabilities,
        }, Icons.refresh(11), t('hosts.refreshCapabilities')),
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
          const discoveredHarnesses = Array.isArray(host.harnesses) && host.harnesses.length
            ? host.harnesses
            : collectHostHarnesses(state, host.host_id);
          return h('article', { className: 'da-card', key: host.host_id },
            h('div', { className: 'da-card-head' },
              h('div', { style: { minWidth: 0 } },
                h('div', { className: 'da-card-title' }, host.display_name || host.host_id),
                h('div', { className: 'da-meta-row' },
                  h('span', { className: 'da-mono' }, host.host_id),
                  host.os && h('span', null, `${host.os}/${host.arch}`))),
              h('div', { className: 'da-dir-tags' },
                h(Badge, { tone: toneForHost(host.state), pulse: host.state === 'busy' }, t(`status.${host.state || 'offline'}`)))),
            h('div', { className: 'da-meta-row' },
              h('span', { className: 'da-mono' }, `${t('version')}: ${verInfo.currentVer}${verInfo.currentHash ? ` #${verInfo.currentHash}` : ''}`),
              h(Badge, { tone: verTone }, t(`versionState.${verInfo.kind}`))),
            h('div', { className: 'da-meta-row' },
              h('span', null, `${t('disk')} ${host.state === 'offline' ? t('unavailable') : `${(host.disk_free_gb ?? 0).toFixed(1)} GB`}`),
              host.sync_bundle && h('span', null, `${t('infra.syncGroup')}: ${host.sync_bundle}`),
              host.sync_hash && h('span', { className: 'da-mono' }, `#${shortHash(host.sync_hash)}`)),
            discoveredHarnesses.length > 0 && h('div', { className: 'da-harness-list' },
                // 每个就绪工具一行紧凑折叠：summary 只放工具名、运行面、模型数与默认模型，展开才看去重后的模型标签。
                // 未就绪的工具（未安装或没探测到模型）合并成一行灰字摘要，不再各占一行拉长主机卡。
                (() => {
                  const items = discoveredHarnesses
                    .map(item => ({ item, models: dedupeModels(Array.isArray(item.models) ? item.models : []) }))
                    .map(entry => ({ ...entry, ready: entry.item.available !== false && entry.models.length > 0 }));
                  const idle = items.filter(entry => !entry.ready);
                  return h(React.Fragment, null,
                    idle.length > 0 && h('details', { className: 'da-harness-idle' },
                      h('summary', { title: idle.map(entry => `${entry.item.name}：${entry.item.reason || entry.item.status || ''}`).join('\n') },
                        t('hosts.idleSummary', { count: idle.length }),
                        h('span', { className: 'da-mono' }, idle.map(entry => entry.item.name).join('、'))),
                      h('div', { className: 'da-harness-idle-list' }, idle.map(entry => h('div', { key: entry.item.name },
                        h('span', { className: 'da-chip da-mono' }, entry.item.name),
                        h('span', { className: 'da-muted' }, entry.item.reason || entry.item.status || ''))))),
                    items.filter(entry => entry.ready).map(({ item, models }) => {
                  const ready = true;
                  const defaultModel = preferredPreviewModel(models, item.name, routing);
                  const describe = m => {
                    const mid = typeof m === 'string' ? m : (m.id || m.model || '');
                    const label = (typeof m === 'object' && (m.label || m.name)) || mid;
                    const levels = (typeof m === 'object' && (m.reasoning_levels || m.reasoning)) || [];
                    return { mid, label: formatModelLabel(mid, label), levels: Array.isArray(levels) ? levels : [] };
                  };
                  const summary = defaultModel ? describe(defaultModel) : null;
                  return h('details', { key: item.name, className: 'da-harness-row', 'data-ready': String(ready) },
                    h('summary', null,
                      h('span', { className: 'da-chip da-mono' }, item.name),
                      item.surface && h('span', { className: 'da-muted' }, item.surface),
                      h('span', { className: 'da-badge', 'data-tone': ready ? 'muted' : 'warn', title: item.reason || item.status || '' },
                        ready ? t('hosts.modelsCount', { count: models.length }) : t('hosts.unavailable')),
                      summary && h('span', { className: 'da-harness-default', title: summary.mid }, summary.label)),
                    ready && h('div', { className: 'da-chips' },
                      models.map((m, idx) => {
                        const { mid, label, levels } = describe(m);
                        return h('span', {
                          key: `${mid}::${idx}`,
                          className: 'da-chip',
                          title: levels.length ? `${mid} (${levels.join(' / ')})` : mid,
                        }, label);
                      })));
                }));
                })()),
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

// ---------- 工作流可见性：模板 × 预设 预览、最近（已归档）工作流、跨项目工作流 ----------

const FLOW_STATUS_KEYS = ['plan_draft', 'running', 'waiting_user', 'waiting_triage', 'blocked', 'paused', 'completed', 'failed', 'closed', 'escalated'];
const STAGE_STATUS_KEYS = ['pending', 'waiting_user', 'done', 'skipped', 'queued', 'dispatching', 'running', 'needs_ignition', 'paused', 'waiting_triage', 'blocked'];

// 状态文案只查已知键：主控新增的未知状态原样显示，不让文案表缺键把整块渲染打断。
const flowStatusLabel = (status, t) => (FLOW_STATUS_KEYS.includes(status) ? t(`workflow.flowStatus.${status}`) : (status || '—'));
const stageStatusLabel = (status, t) => (STAGE_STATUS_KEYS.includes(status) ? t(`workflow.status.${status}`) : (status || '—'));
const flowTone = status => (status === 'completed' ? 'success'
  : ['failed', 'blocked'].includes(status) ? 'error'
    : ['plan_draft', 'waiting_user', 'waiting_triage', 'paused'].includes(status) ? 'warn'
      : status === 'running' ? 'brand' : 'muted');
const stageTone = status => (status === 'done' ? 'success'
  : ['failed', 'blocked'].includes(status) ? 'error'
    : ['running', 'dispatching', 'needs_ignition'].includes(status) ? 'brand' : 'muted');

function formatStamp(iso) {
  const ms = Date.parse(iso || '');
  if (!Number.isFinite(ms)) return '';
  const date = new Date(ms);
  const pad = value => String(value).padStart(2, '0');
  return `${pad(date.getMonth() + 1)}-${pad(date.getDate())} ${pad(date.getHours())}:${pad(date.getMinutes())}`;
}

// 已归档流程的条目：标题、项目、模板、终态徽标、时间与各阶段状态芯片；展开看每个阶段的结论摘要。
function RecentWorkflowItem({ wf, templates = {}, projectMap, onOpenArtifact, t }) {
  const stages = Array.isArray(wf.stages) ? wf.stages : [];
  const template = wf.template_label || templates[wf.template]?.label || wf.template || '';
  return h('details', { className: 'da-recent-item', 'data-status': wf.status || '' },
    h('summary', null,
      h('span', { className: 'da-recent-title' }, wf.title || wf.workflow_id),
      projectMap && wf.project_id && h('span', { className: 'da-muted' }, projectMap[wf.project_id]?.id || wf.project_id),
      template && h('span', { className: 'da-badge', 'data-tone': 'muted' }, template),
      h(Badge, { tone: flowTone(wf.status) }, flowStatusLabel(wf.status, t)),
      h('span', { className: 'da-muted da-mono' }, formatStamp(wf.updated_at || wf.created_at)),
      h('span', { className: 'da-wf-flags' },
        stages.map(stage => h('span', {
          key: stage.id,
          className: 'da-badge',
          'data-tone': stageTone(stage.status),
          title: `${stage.label || stage.id} · ${stageStatusLabel(stage.status, t)}`,
        }, `${stage.label || stage.id} · ${stageStatusLabel(stage.status, t)}`)))),
    stages.length > 0 && h('ol', { className: 'da-recent-results' }, stages.map(stage => h('li', { key: stage.id },
      h('span', { className: 'da-mono da-muted' }, stage.id),
      stage.verdict && h('span', { className: 'da-badge', 'data-tone': stage.verdict === 'pass' ? 'success' : 'warn' }, stage.verdict),
      h('span', { className: 'da-recent-result' }, formatSummaryPreview(stage.result || stage.note || '', t)),
      // 归档流程的阶段报告随台账保留（同受 30 条 / 7 天清理约束），仍可打开全文。
      stage.artifact_path && onOpenArtifact && h('button', {
        type: 'button',
        className: 'da-btn da-btn-ghost da-btn-sm da-report-btn',
        'aria-label': t('workflow.viewReport', { stage: stage.label || stage.id }),
        onClick: () => onOpenArtifact(wf, stage),
      }, Icons.file(12), t('workflow.viewReportLabel'))))));
}

// 当前会话或当前工作区的历史工作流，默认折叠。
export function RecentWorkflowsSection({ workflows = [], templates = {}, projectMap, scope = 'session', onOpenArtifact, t }) {
  if (!workflows.length) return null;
  const headingKey = scope === 'workspace' ? 'current.workspaceRecentWorkflows' : 'current.sessionRecentWorkflows';
  return h('details', { className: 'da-section da-recent-workflows' },
    h('summary', { className: 'da-recent-head' }, Icons.clock(13), t(headingKey, { count: workflows.length })),
    h('div', { className: 'da-recent-list' },
      workflows.map(wf => h(RecentWorkflowItem, { key: wf.workflow_id, wf, templates, projectMap, onOpenArtifact, t }))));
}

// 「工作流模板与当前阵容」：直接消费主控下发的 workflow_previews（单真相源），
// 展开后逐阶段展示主机、工具、具体模型与思考档位；有任务或活跃流程时默认折叠。
export function TemplateLineupSection({
  previews, templates, presetLabel = '', roles = {}, state, defaultOpen = true, t,
}) {
  const [manual, setManual] = useState(null);
  const open = manual ?? defaultOpen;
  const previewMap = previews ?? state?.workflow_previews ?? {};
  const list = workflowTemplateList(Object.keys(previewMap).length ? previewMap : (templates ?? state?.workflow_templates ?? {}));
  return h('section', { className: 'da-section da-wf-lineup' },
    h('button', { type: 'button', className: 'da-wf-head', 'aria-expanded': open, onClick: () => setManual(!open) },
      Icons.layers(13),
      h('span', { className: 'da-section-title' }, t('current.workflowLineupTitle')),
      h('span', { className: 'da-wf-head-summary', title: presetLabel },
        `${list.map(item => templateShortName(item.id)).join(' / ')} · ${t('current.workflowLineupPreset', { preset: presetShortName(presetLabel) || '—' })}`),
      h('span', { className: 'da-chevron', 'aria-hidden': 'true' }, Icons.chevronDown(12))),
    open && h('div', { className: 'da-wf-lineup-body' },
      !presetLabel && !Object.keys(previewMap).length && h('div', { className: 'da-banner da-banner-warn', role: 'status' }, Icons.warning(12), t('current.workflowLineupNoPreset')),
      h(WorkflowPreview, { previews: previewMap, templates, roles, state, t })));
}

// ---------- 设置 Tab：轻量热配置（模型优先、全下拉免手敲；不做原始 YAML 编辑台） ----------
// 草稿由 client.js 持有（切 Tab 不丢），本层只负责展示与回调。

const CRON_PRESETS = [
  ['settings.twiceDaily', '0 9,21 * * *'],
  ['settings.daily', '0 9 * * *'],
  ['settings.disabled', ''],
];
const MCP_BACKENDS = ['serena', 'desktop-commander', 'none'];
const VALID_ID = /^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$/;

const omit = (obj, ...keys) => Object.fromEntries(Object.entries(obj ?? {}).filter(([key]) => !keys.includes(key)));
const splitList = value => (Array.isArray(value) ? value : String(value ?? '').split(',')).map(item => String(item).trim()).filter(Boolean);
const cloneAgents = data => JSON.parse(JSON.stringify(data ?? {}));

function SettingsSection({ icon, title, hint, actions, children }) {
  return h('section', { className: 'da-section da-settings-section' },
    h('div', { className: 'da-section-head' },
      h('div', { className: 'da-section-title' }, icon, title),
      actions),
    hint && h('p', { className: 'da-subtitle da-settings-hint' }, hint),
    children);
}

// 从当前实时预览（或回退家族路由）解析岗位槽位的落地主机与工具载体。
function resolveSlotRoute(archetype, target = {}, routing = {}, roles = {}, previews = {}) {
  const surface = archetype === 'all'
    ? 'cli'
    : (Object.values(roles).find(role => normalizeArchetype(role?.archetype) === archetype)?.surface || 'cli');
  const order = ['l2-standard', 'l3-full', 'l1-quick', ...Object.keys(previews ?? {})];
  const seen = new Set();
  let matchedStage = null;
  for (const tid of order) {
    if (seen.has(tid)) continue;
    seen.add(tid);
    const stages = previews?.[tid]?.stages;
    if (!Array.isArray(stages)) continue;
    matchedStage = stages.find(stage => !stage.gate_only && (
      archetype === 'all' ? true : normalizeArchetype(stage.archetype) === archetype
    ));
    if (matchedStage) break;
  }
  const explicitHarness = target.harness ? canonicalHarness(target.harness) : '';
  const carrier = routing?.[target.model_family] ?? {};
  const fallbackHarness = explicitHarness || (surface === 'desktop' ? (carrier.desktop || '') : canonicalHarness(carrier.cli || ''));
  if (matchedStage && (!explicitHarness || canonicalHarness(matchedStage.harness) === explicitHarness)) {
    return {
      host: matchedStage.host_name || matchedStage.host_id || '',
      harness: matchedStage.harness || fallbackHarness,
      driver: matchedStage.driver || '',
      warn: (matchedStage.warning_level || matchedStage.level) === 'warn',
      warning: matchedStage.warning || '',
    };
  }
  return {
    host: '',
    harness: fallbackHarness,
    driver: surface === 'desktop' ? 'cua-desktop' : '',
    warn: false,
    warning: '',
  };
}

// 岗位卡片首行的只读载体标签：优先展示实时预览中的落地主机 + 工具载体，或简洁回退家族路由载体。
function RouteTag({ route, t }) {
  const warn = Boolean(route.warn);
  const label = [route.host, route.harness].filter(Boolean).join(' · ') || t('settings.routeNoCarrier');
  return h('span', { className: 'da-route-tag', 'data-warn': String(warn), title: route.warning || label },
    '→ ',
    label,
    route.driver === 'cua-desktop' && h('span', { className: 'da-route-surface' }, 'desktop'));
}

// 单个岗位槽位：两行紧凑卡片。首行是岗位名、载体结果与「覆盖工具」开关（默认收起，仅当该槽位已显式指定工具时展开）；
// 次行是「具体模型」（按模型族分组）与严格联动的「思考档位」两个下拉，常规与窄栏下都是清晰的两列。
function SlotRow({ label, archetype, target = {}, families, routing = {}, roles = {}, previews = {}, disabled, onChange, t }) {
  const { family, model } = familyModelByKey(families, target);
  const harnesses = harnessOptionsForTarget(families, target);
  const fixedReasoning = isFixedReasoningModel(families, target);
  const reasoningLevels = reasoningOptionsForTarget(families, target);
  const [overrideOpen, setOverrideOpen] = useState(Boolean(target.harness));
  const route = resolveSlotRoute(archetype, target, routing, roles, previews);
  const encode = (familyName, key) => `${familyName}::${key ?? ''}`;
  const groups = families.map(item => {
    const entries = distinctFamilyModels(item).map(entry => ({
      value: encode(item.family, entry.key),
      label: entry.label,
      title: entry.harnesses.length ? [...entry.harnesses].sort().join(', ') : t('settings.familyNoModels'),
    }));
    // 配置里写了、但探测池里没有的型号仍作为可选项保留，避免下拉丢值。
    if (model?.unprobed && target.model_family === item.family && !entries.some(entry => entry.value === encode(item.family, model.key))) {
      entries.push({ value: encode(item.family, model.key), label: `${model.label} · ${t('settings.familyNoModels')}`, title: model.label });
    }
    return { family: item.family, label: item.models.length ? item.family : `${item.family} · ${t('settings.familyNoModels')}`, entries };
  });
  const currentValue = model ? encode(family?.family ?? target.model_family ?? '', model.key) : '';
  if (currentValue && !groups.some(group => group.entries.some(entry => entry.value === currentValue))) {
    groups.push({ family: '', label: t('settings.familyNoModels'), entries: [{ value: currentValue, label: model?.label ?? currentValue, title: model?.label ?? '' }] });
  }
  const onPick = value => {
    const sep = value.indexOf('::');
    const familyName = value.slice(0, sep);
    const key = value.slice(sep + 2);
    const picked = key ? (distinctFamilyModels(families.find(item => item.family === familyName)).find(item => item.key === key) ?? null) : null;
    const next = omit(target, 'model_family', 'model', 'harness');
    if (familyName) next.model_family = familyName;
    if (picked) next.model = picked.key;
    // 已显式覆盖的工具不提供新选的模型时回到跟随家族路由，否则保留覆盖。
    if (target.harness && (!picked || picked.harnesses.includes(canonicalHarness(target.harness)))) next.harness = target.harness;
    else setOverrideOpen(false);
    // 切换模型时：固定推理模型自动清空思考档位；其余模型按档位高低就近对齐；型号未探测到时保留原值。
    if (picked && !picked.levels?.length && isFixedReasoningModel(families, next)) {
      next.reasoning = '';
    } else {
      next.reasoning = !picked?.levels?.length || picked.levels.includes(target.reasoning)
        ? target.reasoning
        : (alignReasoningLevel(target.reasoning, picked.levels, picked.defaults[0]) || target.reasoning);
    }
    onChange(next);
  };
  return h('div', { className: 'da-slot-card', 'data-archetype': archetype },
    h('div', { className: 'da-slot-head' },
      h('span', { className: 'da-slot-title' }, label),
      h(RouteTag, { route, t }),
      h('button', {
        type: 'button',
        className: 'da-btn da-btn-sm da-btn-ghost da-slot-toggle',
        'aria-expanded': overrideOpen,
        disabled,
        onClick: () => setOverrideOpen(value => !value),
      }, t('settings.harnessOverride')),
      overrideOpen && h('div', { className: 'da-slot-override' },
        h('select', {
          className: 'da-select',
          'aria-label': `${label} · ${t('settings.harnessOverride')}`,
          disabled,
          value: target.harness || '',
          onChange: e => {
            const next = { ...target };
            if (e.target.value) next.harness = e.target.value;
            else delete next.harness;
            if (!reasoningOptionsForTarget(families, next).includes(next.reasoning)) next.reasoning = '';
            onChange(next);
          },
        },
        h('option', { value: '' }, t('settings.followRouting')),
        harnesses.map(name => h('option', { key: name, value: name }, name))),
        h('span', { className: 'da-field-hint' }, t('settings.harnessOverrideHint')))),
    h('div', { className: 'da-slot-main' },
      h('select', {
        className: 'da-select',
        'aria-label': `${label} · ${t('settings.specificModel')}`,
        title: model?.label ?? '',
        disabled,
        value: currentValue,
        onChange: e => onPick(e.target.value),
      }, groups.map(group => h('optgroup', { key: group.family || '__unknown', label: group.label },
        group.entries.map(entry => h('option', { key: entry.value, value: entry.value, title: entry.title }, entry.label))))),
      h('select', {
        className: 'da-select',
        'aria-label': t('workflow.nodeReasoning', { stage: label }),
        disabled: disabled || (fixedReasoning && !target.reasoning),
        value: target.reasoning || '',
        onChange: e => onChange({ ...target, reasoning: e.target.value }),
      },
      h('option', { value: '' }, fixedReasoning ? t('settings.reasoningFixed') : t('settings.reasoningUnspecified')),
      reasoningLevels.map(lvl => h('option', { key: lvl, value: lvl }, lvl)))),
    model?.unprobed && h('div', { className: 'da-slot-hint', role: 'status' }, t('settings.modelUnprobedHint', { model: target.model })));
}

// 排班方式：两张带单选标记的卡片，选中态用品牌色描边 + 底色区分。
function ModeCard({ active, title, hint, disabled, onClick }) {
  return h('button', { type: 'button', className: 'da-mode-card', 'aria-pressed': active, disabled, onClick },
    h('span', { className: 'da-mode-radio', 'aria-hidden': 'true' }),
    h('span', { className: 'da-mode-title' }, title),
    h('span', { className: 'da-mode-hint' }, hint));
}

// 模板简称：l1-quick → L1、l2-standard → L2、l3-full → L3，自定义模板用原 ID。
export function templateShortName(id) {
  const matched = /^l(\d)-/.exec(String(id ?? ''));
  return matched ? `L${matched[1]}` : String(id ?? '');
}

// 预设短名：去掉末尾括号里的说明（「日常混编（Gemini 出方案 + …）」→「日常混编」），用于窄栏里只占一行的摘要；完整名称放 title。
export function presetShortName(label) {
  const text = String(label ?? '').trim();
  return text.replace(/\s*[（(][^（）()]*[）)]\s*$/, '').trim() || text;
}

// 「模板 × 预设」只读预览：直接消费主控返回的 workflow_previews / workflow/preview，
// 逐阶段展示主机、工具、具体模型、思考档位以及关卡 / 定格 / 冒烟 / 并行标记。
export function WorkflowPreview({ previews, templates, roles = {}, state, t }) {
  const previewMap = previews && Object.keys(previews).length ? previews : (state?.workflow_previews ?? {});
  const list = useMemo(() => {
    const source = Object.keys(previewMap).length ? previewMap : (templates ?? state?.workflow_templates ?? {});
    return workflowTemplateList(source);
  }, [previewMap, templates, state?.workflow_templates]);
  const [picked, setPicked] = useState('');
  const templateId = previewMap?.[picked] ? picked
    : previewMap?.[DEFAULT_PREVIEW_TEMPLATE] ? DEFAULT_PREVIEW_TEMPLATE
      : (list[0]?.id ?? '');
  const preview = previewMap?.[templateId] ?? null;
  const stages = Array.isArray(preview?.stages) ? preview.stages : [];
  return h('div', { className: 'da-wf-preview' },
    list.length > 1 && h('div', { className: 'da-seg da-seg-sm', role: 'tablist', 'aria-label': t('settings.previewTemplate') },
      list.map(item => h('button', {
        key: item.id,
        type: 'button',
        role: 'tab',
        className: 'da-seg-btn',
        'aria-selected': item.id === templateId,
        title: item.label,
        onClick: () => setPicked(item.id),
      }, templateShortName(item.id)))),
    preview && h('div', { className: 'da-muted da-wf-preview-meta' },
      `${preview.label || templateId} · ${t('settings.previewMaxFixRounds', { count: preview.max_fix_rounds ?? 0 })}`),
    h('ol', { className: 'da-wf-stages' }, stages.map((stage, index) => {
      const warn = !stage.gate_only && (stage.warning_level || stage.level) === 'warn';
      const hostLabel = stage.host_name || stage.host_id || '';
      const modelLabel = stage.model_label || formatModelLabel(stage.model_id, stage.model?.label) || '';
      return h('li', { key: stage.id || index, className: 'da-wf-stage', 'data-kind': stage.gate_only ? 'gate' : warn ? 'warn' : 'run' },
        h('span', { className: 'da-wf-stage-name' }, stage.label || stage.id),
        stage.gate_only
          ? h('span', { className: 'da-muted' }, t('settings.previewGateOnly'))
          : h('span', { className: 'da-wf-stage-binding' },
            h('span', null, (stage.role && roles[stage.role]?.label) || (stage.archetype ? t(`settings.archetype.${stage.archetype}`) : stage.role || '')),
            hostLabel && h('span', { className: 'da-wf-host', title: stage.host_id || hostLabel }, hostLabel),
            h('span', { className: 'da-wf-harness' }, stage.harness || '—'),
            h('span', { className: 'da-wf-model', 'data-empty': String(!modelLabel), title: stage.model_id || modelLabel },
              modelLabel || t('settings.previewModelUnspecified')),
            h('span', { className: 'da-wf-reasoning' }, stage.reasoning || '—')),
        h('span', { className: 'da-wf-flags' },
          stage.human_gate && h('span', { className: 'da-badge', 'data-tone': 'muted' }, t('settings.flagHumanGate')),
          stage.freeze_tree && h('span', { className: 'da-badge', 'data-tone': 'muted' }, t('settings.flagFreeze')),
          stage.smoke_check && h('span', { className: 'da-badge', 'data-tone': 'muted' }, t('settings.flagSmoke')),
          stage.parallel_group && h('span', { className: 'da-badge', 'data-tone': 'muted' }, t('settings.flagParallel', { group: stage.parallel_group })),
          stage.optional_when && h('span', { className: 'da-badge', 'data-tone': 'muted' }, t('settings.flagOptional'))),
        stage.reasoning_note && h('span', { className: 'da-muted da-wf-note' }, stage.reasoning_note),
        !stage.gate_only && !warn && stage.warning && h('span', { className: 'da-muted da-wf-note' }, stage.warning),
        warn && stage.warning && h('span', { className: 'da-wf-warn', role: 'status', title: stage.warning }, Icons.warning(11), stage.warning));
    })));
}

function PresetsSection({ draft, onAgentsChange, builtinPresets = [], families, state, workflowTemplates, bridge = null, disabled, t }) {
  const presets = draft.presets ?? {};
  const ids = Object.keys(presets).sort((a, b) =>
    Number(builtinPresets.includes(b)) - Number(builtinPresets.includes(a)) || a.localeCompare(b));
  const [selected, setSelected] = useState('');
  const [creating, setCreating] = useState(false);
  const [newId, setNewId] = useState('');
  const [newLabel, setNewLabel] = useState('');
  const [livePreviews, setLivePreviews] = useState(null);
  const modeCacheRef = useRef(new Map());
  const currentId = presets[selected] ? selected : (ids[0] ?? '');
  const preset = presets[currentId];
  const builtin = builtinPresets.includes(currentId);
  const newIdClean = newId.trim();
  const idTaken = Boolean(presets[newIdClean]);
  const idValid = VALID_ID.test(newIdClean) && !idTaken;
  const mixMode = Boolean(preset?.slots && Object.keys(preset.slots).length);

  useEffect(() => {
    if (!bridge || !preset) return undefined;
    let cancelled = false;
    const timer = setTimeout(async () => {
      try {
        const raw = await bridge.action('workflow/preview', JSON.stringify({
          preset: currentId,
          preset_override: preset,
          model_routing: draft.model_routing ?? {},
          roles: draft.roles ?? {},
        }));
        const res = typeof raw === 'string' ? safeParseJSON(raw, null) : raw;
        if (!cancelled && res?.templates && typeof res.templates === 'object') {
          setLivePreviews(res.templates);
        }
      } catch {}
    }, 150);
    return () => {
      cancelled = true;
      clearTimeout(timer);
    };
  }, [bridge, currentId, preset, draft.model_routing, draft.roles]);

  const effectivePreviews = livePreviews ?? state?.workflow_previews ?? {};
  const patchPreset = patch => onAgentsChange({
    ...draft,
    presets: { ...presets, [currentId]: omit({ ...preset, ...patch }, ...Object.keys(patch).filter(key => patch[key] === undefined)) },
  });
  const switchMode = mix => {
    if (mix === mixMode) return;
    const cached = modeCacheRef.current.get(currentId) ?? {};
    const nextCache = { ...cached };
    if (preset.slots && Object.keys(preset.slots).length) nextCache.slots = cloneAgents(preset.slots);
    if (preset.default) nextCache.default = cloneAgents(preset.default);
    modeCacheRef.current.set(currentId, nextCache);

    const base = preset.default ?? Object.values(preset.slots ?? {})[0] ?? {};
    const fallbackTarget = {
      model_family: base.model_family ?? families[0]?.family ?? '',
      reasoning: base.reasoning ?? '',
      ...(base.model ? { model: base.model } : {}),
      ...(base.harness ? { harness: base.harness } : {}),
    };
    if (mix) {
      const restoredSlots = cached.slots && Object.keys(cached.slots).length
        ? cloneAgents(cached.slots)
        : Object.fromEntries(ARCHETYPES.map(archetype => [archetype, { ...fallbackTarget }]));
      patchPreset({ default: undefined, slots: restoredSlots });
    } else {
      const restoredDefault = cached.default ? cloneAgents(cached.default) : fallbackTarget;
      patchPreset({ slots: undefined, default: restoredDefault });
    }
  };
  const create = () => {
    if (!idValid) return;
    modeCacheRef.current.delete(newIdClean);
    onAgentsChange({
      ...draft,
      presets: { ...presets, [newIdClean]: { label: newLabel.trim() || newIdClean, default: { model_family: families[0]?.family ?? '', reasoning: '' } } },
    });
    setSelected(newIdClean);
    setCreating(false);
    setNewId('');
    setNewLabel('');
  };
  const remove = () => {
    if (builtin) return;
    modeCacheRef.current.delete(currentId);
    onAgentsChange({ ...draft, presets: omit(presets, currentId) });
    setSelected('');
  };
  const slotRow = (key, label, target) => h(SlotRow, {
    key,
    label,
    archetype: key,
    target,
    families,
    routing: draft.model_routing ?? {},
    roles: draft.roles ?? {},
    previews: effectivePreviews,
    disabled,
    t,
    onChange: next => patchPreset(mixMode ? { slots: { ...preset.slots, [key]: next } } : { default: next }),
  });

  return h(SettingsSection, {
    icon: Icons.layers(14),
    title: t('settings.presetsTitle'),
    hint: t('settings.presetsHint'),
  },
  // 预设下拉独占一行（单行省略、悬浮看全名），新建 / 删除按钮在下一行右侧，不挤压下拉。
  h('div', { className: 'da-settings-toolbar' },
    h('select', {
      className: 'da-select',
      'aria-label': t('settings.presetsTitle'),
      disabled: disabled || !ids.length,
      value: currentId,
      title: preset?.label || currentId,
      onChange: e => setSelected(e.target.value),
    }, ids.map(id => h('option', { key: id, value: id }, presets[id].label || id))),
    h('div', { className: 'da-settings-toolbar-btns' },
      h('button', { type: 'button', className: 'da-btn da-btn-sm', disabled, onClick: () => setCreating(v => !v) }, Icons.plus(12), t('settings.newPreset')),
      h('button', {
        type: 'button',
        className: 'da-btn da-btn-sm da-btn-danger',
        disabled: disabled || builtin,
        title: builtin ? t('settings.presetBuiltin') : t('settings.deletePreset'),
        onClick: remove,
      }, Icons.trash(12), t('settings.deletePreset')))),
  creating && h('div', { className: 'da-role-card' },
    h('input', {
      className: 'da-input da-mono', 'aria-label': t('settings.presetIdPlaceholder'), placeholder: t('settings.presetIdPlaceholder'),
      value: newId, maxLength: 128, onChange: e => setNewId(e.target.value),
    }),
    h('input', {
      className: 'da-input', 'aria-label': t('settings.presetLabel'), placeholder: t('settings.presetLabel'),
      value: newLabel, maxLength: 128, onChange: e => setNewLabel(e.target.value),
    }),
    newIdClean && !idValid && h('div', { className: 'da-banner da-banner-warn', role: 'status' },
      t(idTaken ? 'settings.presetIdTaken' : 'settings.presetIdInvalid')),
    h('div', { className: 'da-actions' },
      h('button', { type: 'button', className: 'da-btn da-btn-sm', onClick: () => setCreating(false) }, t('common.cancel')),
      h('button', { type: 'button', className: 'da-btn da-btn-sm da-btn-primary', disabled: !idValid, onClick: create }, t('settings.createPreset')))),
  preset && h('div', { className: 'da-settings-card' },
    h('label', { className: 'da-kv-row' },
      h('span', { className: 'da-kv-label' }, t('settings.presetLabel')),
      h('input', {
        className: 'da-input', 'aria-label': t('settings.presetLabel'), value: preset.label ?? '', maxLength: 128, disabled,
        onChange: e => patchPreset({ label: e.target.value }),
      })),
    h('div', { className: 'da-mode-choice', role: 'group', 'aria-label': t('settings.presetMode') },
      h(ModeCard, { active: !mixMode, title: t('settings.presetModeDefault'), hint: t('settings.presetModeDefaultHint'), disabled, onClick: () => switchMode(false) }),
      h(ModeCard, { active: mixMode, title: t('settings.presetModeMix'), hint: t('settings.presetModeMixHint'), disabled, onClick: () => switchMode(true) })),
    mixMode
      ? ARCHETYPES.map(archetype => slotRow(archetype, t(`settings.archetype.${archetype}`), preset.slots?.[archetype] ?? {}))
      : slotRow('all', t('settings.archetype.all'), preset.default ?? {}),
    // 套用到工作流预览：直接展示实时预览或 state.workflow_previews。
    h('div', { className: 'da-wf-preview-block' },
      h('div', { className: 'da-wf-preview-title' }, t('settings.workflowPreviewTitle')),
      h('p', { className: 'da-field-hint' }, t('settings.workflowPreviewHint')),
      h(WorkflowPreview, { previews: effectivePreviews, templates: workflowTemplates, roles: { ...(state.roles ?? {}), ...(draft.roles ?? {}) }, state, t }))));
}

// 模型载体路由：只按模型族配置 CLI / 桌面端首选，下拉只列出实际探测到该家族模型的工具。
function RoutingSection({ draft, onAgentsChange, families, choices, disabled, t }) {
  const routing = draft.model_routing ?? {};
  const familyNames = Object.keys(routing).sort();
  const setCarrier = (family, field, value) => {
    const next = omit({ ...routing[family], [field]: value }, ...(value ? [] : [field]));
    onAgentsChange({ ...draft, model_routing: { ...routing, [family]: next } });
  };
  // filtered 表示候选已按探测能力过滤：此时不在候选里的当前值标注「未探测到」；探测池里没有该家族模型时回退到全部工具。
  const carrierSelect = (ariaLabel, current, options, filtered, onChange) => {
    const list = [...new Set([...options, ...(current ? [current] : [])])];
    return h('select', {
      className: 'da-select',
      'aria-label': ariaLabel,
      disabled,
      value: current,
      title: list.find(name => name === current && filtered && !options.includes(canonicalHarness(name))) ? `${current} · ${t('settings.carrierNotProbed')}` : current,
      onChange: e => onChange(e.target.value),
    },
    h('option', { value: '' }, t('settings.unset')),
    list.map(name => {
      const missing = filtered && !options.includes(canonicalHarness(name));
      return h('option', { key: name, value: name, title: missing ? t('settings.carrierNotProbed') : name },
        missing ? `${name} · ${t('settings.carrierNotProbed')}` : name);
    }));
  };
  return h('div', { className: 'da-settings-card' },
    h('div', { className: 'da-routing-row da-routing-head' },
      h('span', null, t('settings.routingFamily')),
      h('span', null, t('settings.routingCLI')),
      h('span', null, t('settings.routingDesktop'))),
    familyNames.map(family => {
      const info = families.find(item => item.family === family);
      const carrier = routing[family] ?? {};
      const entries = info?.models ?? [];
      // 探测池里没有该家族的模型时无法按能力过滤，回退到全部工具。
      const cliOptions = entries.length
        ? [...new Set(entries.filter(entry => (entry.surface || 'cli') !== 'desktop').map(entry => canonicalHarness(entry.harness)))]
        : choices.cli;
      const desktopOptions = entries.length
        ? [...new Set(entries.filter(entry => entry.surface === 'desktop').map(entry => canonicalHarness(entry.harness)))]
        : choices.desktop;
      return h('div', { key: family, className: 'da-routing-row' },
        h('span', { className: 'da-routing-family-name da-mono' }, family),
        carrierSelect(`${family} · ${t('settings.routingCLI')}`, carrier.cli || '', cliOptions, entries.length > 0, value => setCarrier(family, 'cli', value)),
        carrierSelect(`${family} · ${t('settings.routingDesktop')}`, carrier.desktop || '', desktopOptions, entries.length > 0, value => setCarrier(family, 'desktop', value)));
    }));
}

// 下拉多选：收起时显示已选清单，点开是带勾选框的选项列表；选项来自主控同步包 / 配置定义，
// 配置里已有但不在选项里的值也列出并标「未找到」。点面板其他位置或按 Esc 收起。
function MultiSelect({ legend, options, selected = [], disabled, hint, emptyText, emptyHint, onChange, t }) {
  const [open, setOpen] = useState(false);
  const [dropUp, setDropUp] = useState(false);
  const [maxHeight, setMaxHeight] = useState(220);
  const rootRef = useRef(null);
  const chosen = splitList(selected);
  const known = new Set(options.map(item => item.value));
  const items = [...options, ...chosen.filter(value => !known.has(value)).map(value => ({ value, label: value, missing: true }))];
  const locked = disabled || !items.length;
  // 字段被锁定（零剧透 / 保存中）时立即收起，解锁后不会自己弹回来。
  if (locked && open) setOpen(false);
  const shown = open && !locked;
  const labelOf = value => items.find(item => item.value === value)?.label ?? value;

  useEffect(() => {
    if (!shown || typeof document === 'undefined') return undefined;
    const close = event => {
      if (event.key === 'Escape' || !rootRef.current?.contains(event.target)) setOpen(false);
    };
    document.addEventListener('pointerdown', close);
    document.addEventListener('keydown', close);
    return () => {
      document.removeEventListener('pointerdown', close);
      document.removeEventListener('keydown', close);
    };
  }, [shown]);

  const toggleOpen = () => {
    if (locked) return;
    if (!shown && rootRef.current?.getBoundingClientRect && typeof document !== 'undefined' && typeof window !== 'undefined') {
      // 下拉层会被面板外的宿主元素盖住（滚动区边界、底部悬浮输入条）：从触发器上下逐点探测可用空间，
      // 下方放不下且上方更宽裕时向上展开，并把菜单高度限制在可见范围内。
      const rect = rootRef.current.getBoundingClientRect();
      const panel = rootRef.current.closest('.da-panel');
      const inside = y => Boolean(panel?.contains(document.elementFromPoint(rect.left + rect.width / 2, y)));
      const need = Math.min(220, items.length * 30 + 10, Math.round(window.innerHeight * 0.4));
      let floor = window.innerHeight;
      for (let y = rect.bottom + 4; y < floor; y += 12) if (!inside(y)) { floor = y; break; }
      let ceiling = 0;
      for (let y = rect.top - 4; y > ceiling; y -= 12) if (!inside(y)) { ceiling = y; break; }
      const below = floor - rect.bottom - 8;
      const above = rect.top - ceiling - 8;
      const up = below < need && above > below;
      setDropUp(up);
      setMaxHeight(Math.max(96, Math.min(need, up ? above : below)));
    }
    setOpen(value => !value);
  };
  const toggle = value => onChange(chosen.includes(value) ? chosen.filter(item => item !== value) : [...chosen, value]);
  // 选项来源为空却仍勾着配置里的值：这些值只是「未找到」的残留，收起态要点明，避免误以为该 Skill / MCP 实际可用。
  const missingOnly = options.length === 0 && chosen.length > 0;
  const summary = options.length
    ? (chosen.length ? chosen.map(labelOf).join('、') : t('settings.multiSelectNone'))
    : (missingOnly ? chosen.map(value => `${labelOf(value)}（${t('settings.valueMissing')}）`).join('、') : emptyText);

  return h('div', { className: 'da-ms-field' },
    h('span', { className: 'da-kv-label' }, legend),
    h('div', { className: 'da-ms', ref: rootRef },
      h('button', {
        type: 'button',
        className: 'da-ms-trigger',
        'aria-haspopup': 'listbox',
        'aria-expanded': shown,
        'aria-label': `${legend}：${summary}`,
        title: chosen.length ? summary : undefined,
        disabled: locked,
        onClick: toggleOpen,
      },
      h('span', { className: chosen.length ? 'da-ms-text' : 'da-ms-text da-muted' }, summary),
      Icons.chevronDown(13)),
      shown && h('div', {
        className: `da-ms-menu${dropUp ? ' da-ms-up' : ''}`,
        role: 'listbox',
        'aria-multiselectable': 'true',
        'aria-label': legend,
        style: { maxHeight: `${maxHeight}px` },
      }, items.map(item => {
        const checked = chosen.includes(item.value);
        return h('button', {
          key: item.value,
          type: 'button',
          role: 'option',
          className: 'da-ms-option',
          'aria-selected': checked,
          'aria-label': `${legend} · ${item.label}`,
          title: item.missing ? t('settings.valueMissing') : (item.title || item.label),
          onClick: () => toggle(item.value),
        },
        h('span', { className: 'da-ms-check', 'aria-hidden': 'true' }, checked ? Icons.check(11) : null),
        h('span', { className: 'da-ms-option-label' }, item.label),
        item.missing && h('span', { className: 'da-ms-missing' }, t('settings.valueMissing')));
      }))),
    h('div', { className: 'da-field-hint' }, options.length ? hint : (emptyHint || hint)));
}

const ROLE_LIST_FIELDS = ['inject_skills', 'enable_mcps', 'block_native', 'allowed_write_paths'];

const parseWritePaths = raw => String(raw ?? '').split(/[,\n]/).map(item => item.trim()).filter(Boolean);

// 受控写入白名单输入框：保留用户键入中的尾部逗号/空格，仅在失焦或外部草稿变化时规整展示文本。
function WritePathsInput({ ariaLabel, paths, disabled, onChange }) {
  const normalized = paths.join(', ');
  const [text, setText] = useState(normalized);
  const lastSubmittedRef = useRef(normalized);
  if (normalized !== lastSubmittedRef.current) {
    lastSubmittedRef.current = normalized;
    if (text !== normalized) setText(normalized);
  }
  return h('input', {
    className: 'da-input da-mono',
    'aria-label': ariaLabel,
    disabled,
    value: text,
    placeholder: 'docs/**, openspec/**',
    spellCheck: false,
    onChange: e => {
      const raw = e.target.value;
      setText(raw);
      const parsed = parseWritePaths(raw);
      lastSubmittedRef.current = parsed.join(', ');
      onChange(parsed);
    },
    onBlur: () => {
      const formatted = parseWritePaths(text).join(', ');
      lastSubmittedRef.current = formatted;
      if (text !== formatted) setText(formatted);
    },
  });
}

function RolesSection({ draft, onAgentsChange, skills = [], hosts = {}, disabled, t }) {
  const roles = draft.roles ?? {};
  const mcps = Object.keys(draft.mcps ?? {}).sort().map(value => ({ value, label: value }));
  const skillOptions = skills.map(value => ({ value, label: value }));
  const blockOptions = BLOCK_NATIVE_OPTIONS.map(value => ({
    value, label: t(`settings.blockNativeItem.${value}`), title: t(`settings.blockNativeItemHint.${value}`),
  }));
  const hostOptions = Object.values(hosts ?? {}).sort((a, b) => String(a.host_id).localeCompare(String(b.host_id)));
  const sorted = Object.entries(roles).sort((a, b) =>
    ARCHETYPES.indexOf(a[1].archetype) - ARCHETYPES.indexOf(b[1].archetype) || a[0].localeCompare(b[0]));
  const setRole = (id, patch) => {
    const next = { ...roles[id] };
    for (const [key, value] of Object.entries(patch)) {
      // 清单字段清空后直接删键，保持 agents.yaml 简洁；偏好主机留空同样删键（等同「自动」）。
      if (ROLE_LIST_FIELDS.includes(key) && Array.isArray(value) && !value.length) delete next[key];
      else if (key === 'preferred_host' && !value) delete next[key];
      else next[key] = value;
    }
    onAgentsChange({ ...draft, roles: { ...roles, [id]: next } });
  };
  const stackedRow = (label, control, hint, key) => h('div', { key, className: 'da-kv-row da-kv-row-stacked' },
    h('span', { className: 'da-kv-label' }, label),
    h('div', { className: 'da-kv-control' }, control, hint && h('div', { className: 'da-field-hint' }, hint)));
  return h('div', { className: 'da-settings-card' },
    sorted.map(([id, role]) => {
      const name = role.label || id;
      const zeroSpoiler = role.isolation === 'zero_spoiler';
      const isolation = role.isolation || 'standard';
      const writePaths = splitList(role.allowed_write_paths);
      // 摘要行：角色名 · ID · 岗位类型 · 运行面 · 隔离级别 · 只读 · 偏好主机 · 注入 X / 挂载 Y / 屏蔽 Z / 可写 N 项；点开才显示完整装备编辑。
      const counts = [
        splitList(role.inject_skills).length ? t('settings.roleSummaryInject', { count: splitList(role.inject_skills).length }) : '',
        splitList(role.enable_mcps).length ? t('settings.roleSummaryMcp', { count: splitList(role.enable_mcps).length }) : '',
        splitList(role.block_native).length ? t('settings.roleSummaryBlock', { count: splitList(role.block_native).length }) : '',
        !role.read_only && writePaths.length ? t('settings.roleSummaryWrite', { count: writePaths.length }) : '',
      ].filter(Boolean);
      const preferredKnown = hostOptions.some(host => host.host_id === role.preferred_host);
      return h('details', { key: id, className: 'da-role-card', 'data-isolation': isolation },
        h('summary', { className: 'da-role-summary' },
          h('strong', null, name),
          h('span', { className: 'da-mono da-muted' }, id),
          h('span', { className: 'da-badge' }, t(`settings.archetype.${role.archetype || 'execute'}`)),
          role.surface && h('span', { className: 'da-muted' }, role.surface),
          h('span', { className: 'da-badge', 'data-tone': isolation === 'standard' ? 'muted' : 'brand' }, t(`settings.isolation.${isolation}`)),
          role.read_only && h('span', { className: 'da-badge', 'data-tone': 'muted' }, t('settings.readOnly')),
          role.preferred_host && h('span', { className: 'da-chip', 'data-tone': preferredKnown ? '' : 'warn', title: preferredKnown ? role.preferred_host : t('settings.preferredHostUnknown') },
            t('settings.roleSummaryHost', { host: (preferredKnown ? hostOptions.find(host => host.host_id === role.preferred_host)?.display_name : null) || role.preferred_host })),
          counts.length > 0 && h('span', { className: 'da-muted da-role-summary-counts' }, counts.join(' · '))),
        h('div', { className: 'da-role-body' },
          h('label', { className: 'da-switch-row' },
            h('input', {
              type: 'checkbox',
              'aria-label': `${name} · ${t('settings.readOnly')}`,
              checked: Boolean(role.read_only),
              disabled,
              onChange: e => setRole(id, { read_only: e.target.checked }),
            }),
            h('span', { className: 'da-switch-label' }, t('settings.readOnly')),
            h('span', { className: 'da-field-hint' }, t('settings.readOnlyHint'))),
          h('div', { className: 'da-kv-row da-kv-row-stacked' },
            h('span', { className: 'da-kv-label' }, t('settings.isolation')),
            h('div', { className: 'da-choice-cards', role: 'radiogroup', 'aria-label': `${name} · ${t('settings.isolation')}` },
              ISOLATIONS.map(level => h('button', {
                key: level,
                type: 'button',
                role: 'radio',
                className: 'da-choice-card',
                'aria-checked': isolation === level,
                disabled,
                onClick: () => {
                  // 零剧透角色禁止注入内部技能与按需 MCP：切换时自动清空；独立只读按名称约定同时开启只读运行。
                  if (level === 'zero_spoiler') setRole(id, { isolation: level, inject_skills: [], enable_mcps: [] });
                  else setRole(id, level === 'independent_ro' && !role.read_only ? { isolation: level, read_only: true } : { isolation: level });
                },
              },
              h('span', { className: 'da-choice-title' }, t(`settings.isolation.${level}`)),
              h('span', { className: 'da-choice-hint' }, t(`settings.isolationHint.${level}`)))))),
          // 告警条放在角色正文直接子级，占满整行；放在隔离级别的两列行里会被挤成一窄条。
          zeroSpoiler && h('div', { className: 'da-banner da-banner-warn', role: 'status' }, Icons.shield(12), t('settings.zeroSpoilerCleared')),
          h('div', { className: 'da-role-fields' },
            stackedRow(t('settings.preferredHost'),
              h('select', {
                className: 'da-select',
                'aria-label': `${name} · ${t('settings.preferredHost')}`,
                disabled,
                value: role.preferred_host || '',
                onChange: e => setRole(id, { preferred_host: e.target.value }),
              },
              h('option', { value: '' }, t('settings.preferredHostAuto')),
              (role.preferred_host && !preferredKnown ? [{ host_id: role.preferred_host, display_name: role.preferred_host }] : [])
                .concat(hostOptions).map(host => h('option', { key: host.host_id, value: host.host_id, title: host.host_id }, host.display_name || host.host_id))),
              t('settings.preferredHostHint'), 'preferred_host'),
            // 受限写入白名单只在非只读角色上有意义：逗号或换行分隔的项目内相对路径 / glob，留空不限制。
            !role.read_only && stackedRow(t('settings.allowedWritePaths'),
              h(WritePathsInput, {
                ariaLabel: `${name} · ${t('settings.allowedWritePaths')}`,
                paths: writePaths,
                disabled,
                onChange: value => setRole(id, { allowed_write_paths: value }),
              }),
              t('settings.allowedWritePathsHint'), 'allowed_write_paths'),
            h(MultiSelect, {
              legend: t('settings.injectSkills'),
              options: skillOptions,
              selected: role.inject_skills,
              disabled: disabled || zeroSpoiler,
              hint: t('settings.injectSkillsHint'),
              emptyText: t('settings.injectSkillsNone'),
              emptyHint: t('settings.injectSkillsEmptyHint'),
              onChange: value => setRole(id, { inject_skills: value }),
              t,
            }),
            h(MultiSelect, {
              legend: t('settings.mcps'),
              options: mcps,
              selected: role.enable_mcps,
              disabled: disabled || zeroSpoiler,
              hint: t('settings.mcpHint'),
              emptyText: t('settings.mcpNone'),
              emptyHint: t('settings.mcpEmptyHint'),
              onChange: value => setRole(id, { enable_mcps: value }),
              t,
            }),
            h(MultiSelect, {
              legend: t('settings.blockNative'),
              options: blockOptions,
              selected: role.block_native,
              disabled,
              hint: t('settings.blockNativeHint'),
              emptyText: t('settings.blockNativeNone'),
              onChange: value => setRole(id, { block_native: value }),
              t,
            }))),
        );
    }));
}

const MCP_TRANSPORTS = ['stdio', 'streamable-http', 'sse'];
const MCP_NAME_RE = /^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$/;
const EMPTY_MCP_FORM = { key: '', name: '', transport: 'stdio', cmd: '', url: '', env: '', headers: '' };

// KEY=VALUE 行 ↔ 映射：环境变量与请求头按行编辑，保持轻量。
const parsePairs = text => Object.fromEntries(String(text ?? '').split('\n')
  .map(line => line.trim()).filter(Boolean)
  .map(line => {
    const idx = line.indexOf('=');
    return idx > 0 ? [line.slice(0, idx).trim(), line.slice(idx + 1).trim()] : [line, ''];
  })
  .filter(([key]) => key));
const formatPairs = pairs => Object.entries(pairs ?? {}).map(([key, value]) => `${key}=${value}`).join('\n');

// 按需挂载 MCP 维护卡片：一览名称 / 传输方式 / 命令或 URL，支持新增、编辑、删除，随 agents.yaml 草稿一起热保存。
function MCPsSection({ draft, onAgentsChange, disabled, t }) {
  const mcps = draft.mcps ?? {};
  const [form, setForm] = useState(null);
  const [formError, setFormError] = useState('');
  const setMcps = next => onAgentsChange({ ...draft, mcps: next });
  const sorted = Object.keys(mcps).sort();
  const summary = spec => (spec?.transport === 'stdio' || !spec?.transport ? (spec?.cmd ?? []).join(' ') : (spec?.url || ''));
  const startEdit = (key = '') => {
    const spec = key ? mcps[key] : {};
    setFormError('');
    setForm({
      key, name: key, transport: spec.transport || 'stdio', cmd: (spec.cmd ?? []).join(' '), url: spec.url ?? '',
      env: formatPairs(spec.env), headers: formatPairs(spec.headers),
    });
  };
  const patch = value => setForm(prev => ({ ...prev, ...value }));
  const submit = () => {
    const name = form.name.trim();
    const error = !MCP_NAME_RE.test(name) || name === '.' || name === '..' ? t('settings.mcpNameInvalid')
      : form.key !== name && mcps[name] ? t('settings.mcpDuplicate', { name })
      : !MCP_TRANSPORTS.includes(form.transport) ? t('settings.mcpTransportInvalid')
      : form.transport === 'stdio' && !form.cmd.trim() ? t('settings.mcpCmdRequired')
      : form.transport !== 'stdio' && !/^https?:\/\/\S+$/i.test(form.url.trim()) ? t('settings.mcpUrlRequired') : '';
    setFormError(error);
    if (error) return;
    const spec = { name, transport: form.transport };
    if (form.transport === 'stdio') {
      spec.cmd = form.cmd.trim().split(/\s+/);
      const env = parsePairs(form.env);
      if (Object.keys(env).length) spec.env = env;
    } else {
      spec.url = form.url.trim();
      const headers = parsePairs(form.headers);
      if (Object.keys(headers).length) spec.headers = headers;
    }
    const next = { ...mcps };
    if (form.key && form.key !== name) delete next[form.key];
    next[name] = spec;
    setMcps(next);
    setForm(null);
  };
  const row = (label, control, hint, key) => h('div', { key, className: 'da-kv-row da-kv-row-stacked' },
    h('span', { className: 'da-kv-label' }, label),
    h('div', { className: 'da-kv-control' }, control, hint && h('div', { className: 'da-field-hint' }, hint)));
  return h('div', { className: 'da-settings-card da-mcp-card' },
    h('div', { className: 'da-kv-stack' },
      sorted.length
        ? sorted.map(key => h('div', { key, className: 'da-mcp-row' },
          h('div', { className: 'da-mcp-row-head' },
            h('div', { className: 'da-mcp-row-title' },
              h('strong', { className: 'da-mono' }, key),
              h('span', { className: 'da-chip da-mono' }, mcps[key].transport || 'stdio'),
              (mcps[key].env && Object.keys(mcps[key].env).length || mcps[key].headers && Object.keys(mcps[key].headers).length)
                && h('span', { className: 'da-muted' }, t('settings.mcpHasSecrets'))),
            h('span', { className: 'da-decision-aux' },
              h('button', { type: 'button', className: 'da-btn da-btn-sm da-btn-ghost', disabled, onClick: () => startEdit(key) }, t('settings.mcpEdit')),
              h('button', {
                type: 'button', className: 'da-btn da-btn-sm da-btn-danger', disabled,
                'aria-label': t('settings.mcpDeleteNamed', { name: key }),
                onClick: () => { const next = { ...mcps }; delete next[key]; setMcps(next); if (form?.key === key) setForm(null); },
              }, Icons.trash(12), t('settings.mcpDelete')))),
          h('div', { className: 'da-mono da-muted da-mcp-row-summary', title: summary(mcps[key]) }, summary(mcps[key]) || '—')))
        : h('div', { className: 'da-empty da-mcp-empty' }, t('settings.mcpsNone'))),
    form && h('div', { className: 'da-mcp-form da-kv-stack', role: 'group', 'aria-label': t('settings.mcpFormTitle') },
      row(t('settings.mcpName'), h('input', {
        className: 'da-input da-mono', 'aria-label': t('settings.mcpName'), disabled, value: form.name, spellCheck: false,
        onChange: e => patch({ name: e.target.value }),
      }), t('settings.mcpNameHint'), 'name'),
      row(t('settings.mcpTransport'), h('select', {
        className: 'da-select', 'aria-label': t('settings.mcpTransport'), disabled, value: form.transport,
        onChange: e => patch({ transport: e.target.value }),
      }, MCP_TRANSPORTS.map(name => h('option', { key: name, value: name }, name))), t('settings.mcpTransportHint'), 'transport'),
      form.transport === 'stdio'
        ? [
          row(t('settings.mcpCommand'), h('input', {
            className: 'da-input da-mono', 'aria-label': t('settings.mcpCommand'), disabled, value: form.cmd, spellCheck: false,
            placeholder: 'npx -y @playwright/mcp@latest',
            onChange: e => patch({ cmd: e.target.value }),
          }), t('settings.mcpCmdHint'), 'cmd'),
          row(t('settings.mcpEnv'), h('textarea', {
            className: 'da-input da-textarea da-mono', 'aria-label': t('settings.mcpEnv'), disabled, value: form.env, spellCheck: false,
            placeholder: 'API_KEY=...',
            onChange: e => patch({ env: e.target.value }),
          }), t('settings.mcpPairsHint'), 'env'),
        ]
        : [
          row(t('settings.mcpURL'), h('input', {
            className: 'da-input da-mono', 'aria-label': t('settings.mcpURL'), disabled, value: form.url, spellCheck: false,
            placeholder: 'http://127.0.0.1:8765/mcp',
            onChange: e => patch({ url: e.target.value }),
          }), t('settings.mcpUrlHint'), 'url'),
          row(t('settings.mcpHeaders'), h('textarea', {
            className: 'da-input da-textarea da-mono', 'aria-label': t('settings.mcpHeaders'), disabled, value: form.headers, spellCheck: false,
            placeholder: 'Authorization=Bearer ...',
            onChange: e => patch({ headers: e.target.value }),
          }), t('settings.mcpPairsHint'), 'headers'),
        ],
      formError && h('div', { className: 'da-banner da-banner-error', role: 'alert' }, Icons.warning(13), formError),
      h('div', { className: 'da-actions' },
        h('button', { type: 'button', className: 'da-btn da-btn-primary da-btn-sm', disabled, onClick: submit }, t('settings.mcpSave')),
        h('button', { type: 'button', className: 'da-btn da-btn-sm', disabled, onClick: () => setForm(null) }, t('common.cancel')))),
    !form && h('div', { className: 'da-actions' },
      h('button', {
        type: 'button', className: 'da-btn da-btn-sm', disabled, onClick: () => startEdit(''),
      }, Icons.plus(12), t('settings.mcpAdd'))));
}
function BasicSection({ basic, basicDirty, hosts, settings, disabled, onChange, onSave, onRefreshAnchors, onSyncNow, onRefreshCapabilities, t }) {
  const cron = validateCron(basic.sync_cron);
  // 无效或永不触发的表达式不预览；366 天扫描结果按表达式缓存。
  const next = useMemo(() => (cron.valid && !cron.disabled ? nextCronRun(basic.sync_cron) : null), [basic.sync_cron, cron.valid, cron.disabled]);
  const minutes = Number.parseInt(basic.no_progress_min, 10);
  const minutesValid = basic.no_progress_min.trim() !== '' && Number.isInteger(minutes) && minutes >= 0;
  const cronHint = cron.disabled
    ? t('settings.cronDisabledHint')
    : !cron.valid
      ? t(`settings.${cron.error}`)
      : next
        ? t('settings.cronNextHint', { time: next.toLocaleString(t('locale'), { month: 'numeric', day: 'numeric', hour: '2-digit', minute: '2-digit', hour12: false }) })
        : t('settings.cronNever');
  const hostOptions = Object.values(hosts ?? {}).sort((a, b) => String(a.host_id).localeCompare(String(b.host_id)));
  const field = (label, control, hint) => h('div', { className: 'da-kv-row da-kv-row-stacked' },
    h('span', { className: 'da-kv-label' }, label),
    h('div', { className: 'da-kv-control' }, control, hint && h('div', { className: 'da-subtitle da-field-hint', role: 'status' }, hint)));
  return h(SettingsSection, {
    icon: Icons.sliders(14),
    title: t('settings.basicTitle'),
    hint: t('settings.basicHint'),
  },
  h('div', { className: 'da-kv-stack' },
    field(t('settings.syncCron'), h('div', { className: 'da-cron-row' },
      h('input', {
        className: 'da-input da-mono', 'aria-label': t('settings.syncCron'), value: basic.sync_cron, disabled,
        placeholder: '0 9,21 * * *', spellCheck: false, onChange: e => onChange({ sync_cron: e.target.value }),
      }),
      h('div', { className: 'da-quick-picks' }, CRON_PRESETS.map(([key, value]) => h('button', {
        key,
        type: 'button',
        className: 'da-btn da-btn-sm',
        'aria-pressed': basic.sync_cron.trim() === value,
        disabled,
        onClick: () => onChange({ sync_cron: value }),
      }, t(key)))),
      h('div', { className: `da-field-hint ${cron.valid ? '' : 'da-field-hint-error'}`, role: 'status' }, cronHint))),
    field(t('settings.defaultHost'),
      h('select', {
        className: 'da-select', 'aria-label': t('settings.defaultHost'), disabled, value: basic.default_primary_host,
        onChange: e => onChange({ default_primary_host: e.target.value }),
      },
      h('option', { value: '' }, t('settings.unset')),
      hostOptions.map(host => h('option', { key: host.host_id, value: host.host_id }, host.display_name || host.host_id))),
      t('settings.defaultHostHint')),
    field(t('settings.defaultMcp'),
      h('select', {
        className: 'da-select', 'aria-label': t('settings.defaultMcp'), disabled, value: basic.default_mcp_backend,
        onChange: e => onChange({ default_mcp_backend: e.target.value }),
      }, MCP_BACKENDS.map(name => h('option', { key: name, value: name }, name === 'none' ? t('picker.mcpNone') : name)))),
    field(t('settings.noProgressMin'),
      h('input', {
        className: 'da-input', type: 'number', min: 0, step: 1, 'aria-label': t('settings.noProgressMin'), disabled,
        value: basic.no_progress_min, onChange: e => onChange({ no_progress_min: e.target.value }),
      }),
      minutesValid || basic.no_progress_min.trim() === '' ? t('settings.noProgressHint') : t('settings.noProgressInvalid'))),
  h('div', { className: 'da-kv-stack' },
    field(t('settings.controlListen'), h('span', { className: 'da-mono da-readonly' }, settings?.control_listen || '—')),
    field(t('settings.localApi'), h('span', { className: 'da-mono da-readonly' }, settings?.local_api || '—'))),
  h('div', { className: 'da-actions' },
    h('button', {
      type: 'button',
      className: `da-btn da-btn-primary ${basicDirty ? '' : 'da-btn-idle'}`.trim(),
      disabled: disabled || !basicDirty || !cron.valid || (basic.no_progress_min.trim() !== '' && !minutesValid),
      onClick: () => onSave({
        sync_cron: basic.sync_cron.trim(),
        default_primary_host: basic.default_primary_host,
        default_mcp_backend: basic.default_mcp_backend,
        no_progress_min: Number.isInteger(minutes) && minutes >= 0 ? minutes : 0,
      }),
    }, t('settings.save')),
    h('span', { className: 'da-maintenance' },
      onRefreshAnchors && h('button', { type: 'button', className: 'da-btn da-btn-sm', disabled, onClick: onRefreshAnchors }, Icons.refresh(11), t('settings.refreshAnchors')),
      onSyncNow && h('button', { type: 'button', className: 'da-btn da-btn-sm', disabled, onClick: onSyncNow }, Icons.refresh(11), t('settings.syncNow')),
      onRefreshCapabilities && h('button', { type: 'button', className: 'da-btn da-btn-sm', disabled, onClick: onRefreshCapabilities }, Icons.search(11), t('hosts.refreshCapabilities')))));
}

export function SettingsView({
  state = {},
  draft = null,
  revision = '',
  builtinPresets = [],
  basic,
  agentsDirty = false,
  basicDirty = false,
  loading = false,
  loadError = '',
  busy = false,
  bridge = null,
  onAgentsChange,
  onBasicChange,
  onSaveAgents,
  onReloadAgents,
  onSaveSettings,
  onRefreshAnchors,
  onSyncNow,
  onRefreshCapabilities,
  t,
}) {
  const families = useMemo(() => collectModelFamilies(state, draft?.model_routing), [state, draft?.model_routing]);
  const harnessChoices = useMemo(() => collectHarnessChoices(state), [state]);
  const [validation, setValidation] = useState('');
  if (!draft) {
    return h('div', { className: 'da-stack' }, loadError
      ? h('div', { className: 'da-banner da-banner-error', role: 'alert' }, Icons.warning(13), loadError,
        h('button', { type: 'button', className: 'da-btn da-btn-sm', disabled: loading, onClick: onReloadAgents }, t('common.retry')))
      : h('div', { className: 'da-empty' }, t('common.loading')));
  }
  const save = () => {
    const message = validateAgentsDraft(draft, t);
    setValidation(message);
    if (!message) onSaveAgents(cloneAgents(draft));
  };
  return h('div', { className: 'da-stack' },
    h('div', { className: 'da-settings-bar' },
      h('div', { className: 'da-actions' },
        h('button', {
          type: 'button', className: 'da-btn da-btn-primary da-btn-sm',
          disabled: busy || loading || !agentsDirty, onClick: save,
        }, t('settings.saveAgents')),
        h('button', {
          type: 'button', className: 'da-btn da-btn-sm',
          disabled: busy || loading || !agentsDirty, onClick: onReloadAgents,
        }, t('settings.discardAgents'))),
      h('span', { className: `da-muted da-settings-rev ${agentsDirty ? 'da-settings-rev-dirty' : ''}`, role: 'status' },
        agentsDirty ? t('settings.unsavedHint') : `agents.yaml${revision ? ` · #${shortHash(revision)}` : ''}${loading ? ` · ${t('common.loading')}` : ''}`)),
    validation && h('div', { className: 'da-banner da-banner-error', role: 'alert' }, Icons.warning(13), validation),
    h(PresetsSection, {
      draft, onAgentsChange, builtinPresets, families, state, workflowTemplates: state.workflow_templates ?? {}, bridge, disabled: busy || loading, t,
    }),
    h(SettingsSection, {
      icon: Icons.server(14),
      title: t('settings.routingTitle'),
      hint: t('settings.routingHint'),
    }, h(RoutingSection, { draft, onAgentsChange, families, choices: harnessChoices, disabled: busy || loading, t })),
    h(SettingsSection, {
      icon: Icons.shield(14),
      title: t('settings.rolesTitle'),
      hint: t('settings.rolesHint'),
    }, h(RolesSection, { draft, onAgentsChange, skills: injectableSkills(state), hosts: state.hosts ?? {}, disabled: busy || loading, t })),
    h(SettingsSection, {
      icon: Icons.plug(14),
      title: t('settings.mcpsTitle'),
      hint: t('settings.mcpsHint'),
    }, h(MCPsSection, { draft, onAgentsChange, disabled: busy || loading, t })),
    h(BasicSection, {
      basic,
      basicDirty,
      hosts: state.hosts,
      settings: state.settings,
      disabled: busy,
      onChange: onBasicChange,
      onSave: onSaveSettings,
      onRefreshAnchors,
      onSyncNow,
      onRefreshCapabilities,
      t,
    }));
}
