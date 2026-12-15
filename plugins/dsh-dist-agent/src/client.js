import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import remoteInfo from './remote-info.js';
import en from '../locale/en.json' with { type: 'json' };
import zh from '../locale/zh.json' with { type: 'json' };
import styles from './styles.js';
import { Catalog, Formation, References, WorkflowDecision } from './formation.js';
import { Icons } from './icons.js';
import {
  classifyHostVersion,
  computeOverviewBadge,
  copyText,
  filterTasks,
  nextCronRun,
  resolveScope,
  safeParseJSON,
  shortHash,
  validateCron,
} from './utils.js';
import { AddHostModal, AssetsModal, UpgradeModal, WorkspacePickerModal } from './modals.js';
import {
  LogDrawer,
  MainTabBar,
  OverviewAssetsSection,
  OverviewHostsSection,
  OverviewTaskTreeSection,
  PanelHeader,
  SettingsView,
  WorkflowCard,
  WorkspaceContextBar,
} from './views.js';

const h = React.createElement;
const NS = 'distAgent';
const TAB = 'dist-agent';
const logo = typeof __DIST_AGENT_LOGO__ === 'string' ? __DIST_AGENT_LOGO__ : undefined;

export const inject = ['remote', 'slots', 'locale'];

function createOverlayStore() {
  let state = { modal: null };
  const listeners = new Set();
  return {
    getSnapshot: () => state,
    subscribe: fn => { listeners.add(fn); return () => listeners.delete(fn); },
    setModal: modal => {
      state = { modal };
      for (const fn of listeners) fn();
    },
  };
}

function Icon({ size = 18, className = '' }) {
  return h('img', { src: logo, alt: '', width: size, height: size, className: `da-icon ${className}`.trim(), 'aria-hidden': true });
}

function Panel({ bridge, sessionId, t, active = true, overlayStore, uiWorkspace }) {
  const [state, setState] = useState(null);
  const [error, setError] = useState('');
  const [mainTab, setMainTab] = useState('current');
  const [log, setLog] = useState(null);
  const [logFile, setLogFile] = useState('output.log');
  const [busy, setBusy] = useState(false);
  const [copiedKey, setCopiedKey] = useState('');
  const [notice, setNotice] = useState('');

  // 设置页草稿
  const [cronDraft, setCronDraft] = useState('');
  const [defaultHostDraft, setDefaultHostDraft] = useState('');
  const [defaultBackendDraft, setDefaultBackendDraft] = useState('serena');
  const settingsSyncedRef = useRef('');

  // 宿主未挂载 shell.overlay 时的内联弹窗兜底
  const [inlineModal, setInlineModal] = useState(null);

  const generation = useRef(0);
  const logRef = useRef(null);

  useEffect(() => {
    if (log?.id && logRef.current?.scrollIntoView) {
      logRef.current.scrollIntoView({ behavior: 'smooth', block: 'nearest' });
    }
  }, [log?.id]);

  const inFlight = useRef(null);
  const refresh = useCallback(async (force = false) => {
    const current = generation.current;
    const last = inFlight.current;
    if (last?.generation === current && !force) return last.request;
    const request = (async () => {
    try {
      const q = sessionId ? `session_id=${encodeURIComponent(sessionId)}` : '';
      const next = safeParseJSON(await bridge.state(q), null);
      if (current === generation.current && inFlight.current?.request === request && next) {
        setState(next);
        setError('');
        return next;
      }
    } catch (e) {
      if (current === generation.current) setError(e?.message || String(e));
    }
    })();
    inFlight.current = { generation: current, request };
    try { return await request; }
    finally { if (inFlight.current?.request === request) inFlight.current = null; }
  }, [bridge, sessionId]);

  useEffect(() => {
    generation.current++;
    setLog(null);
    setBusy(false);
    if (!active) return undefined;
    let stopped = false;
    let timer;
    const poll = async () => {
      const next = await refresh();
      const processing = next?.tasks?.some(task => task.state === 'running')
        || next?.workflows?.some(wf => wf.stages?.some(stage => ['queued', 'dispatching', 'running'].includes(stage.status)));
      if (!stopped) timer = setTimeout(poll, processing ? 2500 : 10000);
    };
    void poll();
    return () => {
      stopped = true;
      generation.current++;
      clearTimeout(timer);
    };
  }, [refresh, sessionId, active]);

  useEffect(() => {
    const cfg = state?.settings;
    if (!cfg) return;
    const sig = JSON.stringify([cfg.sync_cron ?? '', cfg.default_primary_host ?? '', cfg.default_mcp_backend ?? 'serena']);
    if (settingsSyncedRef.current !== sig) {
      settingsSyncedRef.current = sig;
      setCronDraft(cfg.sync_cron ?? '');
      setDefaultHostDraft(cfg.default_primary_host ?? '');
      setDefaultBackendDraft(cfg.default_mcp_backend ?? 'serena');
    }
  }, [state]);

  async function runAction(name, body, okMsg = '') {
    setBusy(true);
    setError('');
    try {
      const raw = await bridge.action(name, JSON.stringify(body));
      const res = safeParseJSON(raw, {});
      if (res?.error) throw new Error(res.error);
      if (typeof res === 'object' && res !== null && !('ok' in res) && !('workflow' in res)) {
        const failures = Object.entries(res).filter(([, v]) => typeof v === 'string' && !['ok', 'accepted'].includes(v));
        if (failures.length) throw new Error(failures.map(([k, v]) => `${k}: ${v}`).join('\n'));
      }
      if (okMsg) {
        setNotice(okMsg);
        setTimeout(() => setNotice(''), 2600);
      }
      await refresh(true);
      return res;
    } catch (e) {
      setError(e?.message || String(e));
      return null;
    } finally {
      setBusy(false);
    }
  }

  // timeMeta 为任务卡带入的开始/结束/耗时说明；切换 output.log / runner.log 时由调用方沿用当前值
  async function loadLogs(dispatchId, file = 'output.log', timeMeta = '') {
    const current = generation.current;
    setBusy(true);
    setLogFile(file);
    try {
      const raw = file === 'output.log'
        ? await bridge.logs(dispatchId)
        : await bridge.action('logs', JSON.stringify({ dispatch_id: dispatchId, file }));
      const result = safeParseJSON(raw, {});
      if (current === generation.current) setLog({ id: dispatchId, file, timeMeta, text: result?.text ?? '' });
    } catch (e) {
      if (current === generation.current) setError(e?.message || String(e));
    } finally {
      if (current === generation.current) setBusy(false);
    }
  }

  async function handleCopy(key, value) {
    if (await copyText(value)) {
      setCopiedKey(key);
      setTimeout(() => setCopiedKey(''), 1500);
    }
  }

  function openModal(modal) {
    if (overlayStore) {
      overlayStore.setModal({ ...modal, state, bridge, uiWorkspace, t, refresh });
    } else {
      setInlineModal(modal);
    }
  }

  function closeModal() {
    if (overlayStore) overlayStore.setModal(null);
    setInlineModal(null);
  }

  const hosts = useMemo(
    () => Object.values(state?.hosts ?? {}).sort((a, b) => a.host_id.localeCompare(b.host_id)),
    [state],
  );
  const onlineHostsCount = hosts.filter(x => x.state === 'online' || x.state === 'busy').length;
  const runningTasksCount = (state?.tasks ?? []).filter(x => x.state === 'running').length;

  const controlVersion = state?.version || 'dev';
  const controlHash = shortHash(state?.control_binary_hash);
  const release = state?.release;

  const upgradableCount = hosts.filter(x => x.host_id !== 'control-local')
    .filter(x => classifyHostVersion(x, controlVersion, controlHash, release).upgradable).length;
  const overviewBadge = computeOverviewBadge({
    hosts,
    tasks: state?.tasks ?? [],
    classifyVersion: host => classifyHostVersion(host, controlVersion, controlHash, release),
  });

  // 范围切换已收口为顶部三个主 Tab：当前 Tab 仅由会话是否已有活动自动决定会话/工作区范围
  const scopeInfo = resolveScope({ sessionId, state });
  const { tasks, workflows, effectiveProjectId } = filterTasks({
    tasks: state?.tasks ?? [],
    workflows: state?.workflows ?? [],
    scope: scopeInfo.scope,
    sessionId,
    currentProjectId: scopeInfo.currentProjectId,
  });
  const currentRunningCount = tasks.filter(x => x.state === 'running').length;
  const currentWaitingCount = workflows.filter(wf => wf.stages?.some(stage => ['waiting_user', 'waiting_orchestrator', 'blocked'].includes(stage.status))).length;

  const projectMap = state?.projects ?? {};
  const hostMap = state?.hosts ?? {};
  const sessionMap = state?.sessions ?? {};
  const workflowsById = useMemo(
    () => Object.fromEntries((state?.workflows ?? []).map(wf => [wf.workflow_id, wf])),
    [state],
  );

  const activeProject = effectiveProjectId ? projectMap[effectiveProjectId] : null;
  const activeHostId = activeProject?.primary_host
    || (state?.tasks ?? []).find(x => x.request?.project_id === effectiveProjectId)?.request?.host_id;
  const activeReadOnly = Boolean(effectiveProjectId && hostMap[activeHostId]?.read_only?.[effectiveProjectId]);
  const activeCandidate = effectiveProjectId ? state?.candidates?.[effectiveProjectId] : null;
  const overviewGroups = useMemo(() => {
    const grouped = new Map();
    for (const task of state?.tasks ?? []) {
      const projectId = task.request?.project_id || 'unknown';
      const ownerSessionId = task.request?.owner_session_id || '';
      if (!grouped.has(projectId)) grouped.set(projectId, { projectId, sessions: new Map(), direct: [] });
      const project = grouped.get(projectId);
      if (!ownerSessionId) project.direct.push(task);
      else {
        if (!project.sessions.has(ownerSessionId)) project.sessions.set(ownerSessionId, []);
        project.sessions.get(ownerSessionId).push(task);
      }
    }
    return [...grouped.values()].sort((a, b) => {
      const time = group => Math.max(0, ...[...group.sessions.values()].flat().concat(group.direct).map(task => Date.parse(task.started_at || task.updated_at || '') || 0));
      return time(b) - time(a);
    });
  }, [state]);

  const cronValidation = validateCron(cronDraft);
  const cronNextDate = useMemo(() => (cronValidation.valid && !cronValidation.disabled ? nextCronRun(cronDraft) : null), [cronDraft]);

  // 任务卡上的通用快捷操作
  function copyDispatchId(id) { void handleCopy(id, id); }
  function cancelTask(id) { void runAction('cancel', { dispatch_id: id }); }
  function openLogs(id, timeMeta) { void loadLogs(id, 'output.log', timeMeta); }

  return h('section', { className: 'da-panel', 'aria-label': t('title') },
    h('style', null, styles),
    h('div', { className: 'da-body', style: { containerType: 'inline-size' } },
      /* 顶部品牌与连接状态 */
      h(PanelHeader, {
        logo,
        title: t('title'),
        connected: !error && Boolean(state),
        subtitle: error
          ? t('disconnected')
          : state
            ? t('headerSummary', { online: onlineHostsCount, total: hosts.length, running: runningTasksCount })
            : t('loading'),
        busy,
        refreshLabel: t('refresh'),
        onRefresh: refresh,
      }),

      /* 主切换：当前 / 总览 / 设置；总览角标仅来自 computeOverviewBadge */
      h(MainTabBar, {
        mainTab,
        onSelectTab: setMainTab,
        currentRunningCount,
        currentWaitingCount,
        overviewBadge,
        t,
      }),

      error && h('div', { className: 'da-banner da-banner-error', role: 'alert', style: { marginTop: 10 } }, Icons.warning(14), error),
      notice && h('div', { className: 'da-banner da-banner-info', role: 'status', style: { marginTop: 10 } }, Icons.check(14), notice),

      /* Tab 1：当前会话（新会话自动回退到所属工作区） */
      mainTab === 'current' && h('div', { className: 'da-stack' },
        scopeInfo.autoFallback && h('div', { className: 'da-banner da-banner-info' },
          Icons.clock(13),
          t('scope.autoFallbackHint', { project: scopeInfo.currentProjectId })),

        /* 工作区上下文条：归属项目、主工作机、审查只读、待验定格与资产入口 */
        h(WorkspaceContextBar, {
          projectId: effectiveProjectId,
          project: activeProject,
          hostName: activeHostId ? (hostMap[activeHostId]?.display_name || activeHostId) : '',
          hostId: activeHostId || '',
          readOnly: activeReadOnly,
          candidate: activeCandidate,
          copiedKey,
          busy,
          onToggleReadOnly: () => void runAction('mcp/readonly', { project_id: effectiveProjectId, host_id: activeHostId, read_only: !activeReadOnly }),
          onCleanTmp: () => void runAction('workspace/clean-tmp', { project_id: effectiveProjectId, force: true }, t('notice.tmpCleaned')),
          onCopyCandidate: () => void handleCopy('cand', activeCandidate.tree_hash),
          onOpenAssets: initialTab => openModal({ type: 'assets', projectId: effectiveProjectId, initialTab }),
          t,
        }),

        h(References, { key: 'references:' + sessionId + ':' + effectiveProjectId, source: effectiveProjectId, owner: sessionId, projects: projectMap,
          hosts: hostMap, bridge, writes: state?.write_grants?.[effectiveProjectId],
          grants: state?.reference_grants?.[effectiveProjectId], busy, runAction, t }),
        workflows.length > 0 && h('div', { className: 'da-grid' },
          workflows.map(wf => h('div', { key: wf.workflow_id },
            h(WorkflowCard, { wf, t }),
            h(WorkflowDecision, { key: wf.updated_at, wf, busy, runAction, t })))),
        tasks.length > 0
          ? h(Formation, { key: 'formation:' + sessionId, bridge, tasks, hostMap, sessionMap, workflowMap: workflowsById,
            busy, copiedId: copiedKey, onCopy: copyDispatchId, onLogs: openLogs, onCancel: cancelTask, t })
          : h('div', { className: 'da-empty' },
            scopeInfo.scope === 'session' && !sessionId ? t('noSession') : t('noTasks')),

        /* 内联日志抽屉 */
        h(LogDrawer, {
          log,
          logFile,
          busy,
          copiedKey,
          logRef,
          onSwitchFile: (id, file) => void loadLogs(id, file, log?.timeMeta ?? ''),
          onCopy: () => void handleCopy('log', log?.text || ''),
          onClose: () => setLog(null),
          t,
        })),

      /* Tab 2：总览（工作区 → 主会话 → 子会话 → 任务树、主机与升级、资产） */
      mainTab === 'overview' && h('div', { className: 'da-stack' },
        h(OverviewTaskTreeSection, {
          groups: overviewGroups,
          projectMap,
          hostMap,
          sessionMap,
          workflowMap: workflowsById,
          busy,
          copiedKey,
          onCopy: copyDispatchId,
          onLogs: (id, timeMeta) => { setMainTab('current'); void loadLogs(id, 'output.log', timeMeta); },
          onCancel: cancelTask,
          t,
        }),
        h(OverviewHostsSection, {
          hosts,
          controlVersion,
          controlHash,
          release,
          upgradableCount,
          busy,
          classifyVersion: host => classifyHostVersion(host, controlVersion, controlHash, release),
          onAddHost: () => openModal({ type: 'add-host' }),
          onSyncAll: () => void runAction('sync', {}, t('notice.synced')),
          onOpenUpgrade: () => openModal({ type: 'upgrade' }),
          onSyncOne: hostId => void runAction('sync', { host_id: hostId }, t('notice.synced')),
          onUpgradeOne: hostId => void runAction('upgrade', { host_ids: [hostId], version: release?.version || '' }, t('notice.upgradeSent')),
          t,
        }),
        h(OverviewAssetsSection, {
          assets: state?.assets,
          syncBundles: state?.sync?.bundles,
          busy,
          onRefreshAll: () => void runAction('workspace/refresh', {}, t('notice.refreshed')),
          onOpenGlobalAssets: () => openModal({ type: 'assets', projectId: '', initialTab: 'skills' }),
          t,
        })),

      /* Tab 3：基础设置与全局维护 */
      mainTab === 'settings' && h('div', { className: 'da-stack' }, h(Catalog, { bridge, t }), h(SettingsView, {
        cronDraft,
        defaultHostDraft,
        defaultBackendDraft,
        cronValidation,
        cronNextDate,
        hosts,
        settings: state?.settings,
        busy,
        onCronChange: setCronDraft,
        onHostChange: setDefaultHostDraft,
        onBackendChange: setDefaultBackendDraft,
        onSave: () => void runAction('settings/update', { sync_cron: cronDraft.trim(), default_primary_host: defaultHostDraft, default_mcp_backend: defaultBackendDraft }, t('notice.settingsSaved')),
        onRefreshAll: () => void runAction('workspace/refresh', {}, t('notice.refreshed')),
        onSyncAll: () => void runAction('sync', {}, t('notice.synced')),
        onCleanTmp: () => void runAction('workspace/clean-tmp', { force: false }, t('notice.tmpCleaned')),
        t,
      })),
    ),

    /* 宿主未挂载 shell.overlay 时的内联弹窗兜底 */
    !overlayStore && inlineModal?.type === 'workspace' && h(WorkspacePickerModal, {
      open: true,
      initialTab: inlineModal.initialTab || 'remote',
      uiWorkspace,
      bridge,
      state,
      onCancel: closeModal,
      onAttached: async res => {
        await refresh();
        if (res?.workspace_id && uiWorkspace?.openWorkspace) {
          try { await uiWorkspace.openWorkspace(res.workspace_id); } catch {}
        }
      },
      t,
    }),
    !overlayStore && inlineModal?.type === 'upgrade' && h(UpgradeModal, {
      open: true,
      state,
      bridge,
      onClose: closeModal,
      onDone: refresh,
      t,
    }),
    !overlayStore && inlineModal?.type === 'add-host' && h(AddHostModal, {
      open: true,
      bridge,
      state,
      onClose: closeModal,
      onDone: refresh,
      t,
    }),
    !overlayStore && inlineModal?.type === 'assets' && h(AssetsModal, {
      open: true,
      projectId: inlineModal.projectId,
      initialTab: inlineModal.initialTab,
      bridge,
      onClose: closeModal,
      t,
    }),
  );
}

function OverlayHost({ overlayStore, directoryFlow, setDirectoryFlow }) {
  const [, setTick] = useState(0);
  useEffect(() => overlayStore.subscribe(() => setTick(n => n + 1)), [overlayStore]);
  const modal = overlayStore.getSnapshot().modal;

  if (directoryFlow?.open) {
    return h(React.Fragment, null,
      h('style', null, styles),
      h(WorkspacePickerModal, {
        open: true,
        busy: directoryFlow.busy,
        initialTab: 'local',
        uiWorkspace: directoryFlow.uiWorkspace,
        bridge: directoryFlow.bridge,
        state: directoryFlow.state,
        onPicked: directoryFlow.onPicked,
        onCancel: directoryFlow.onCancel,
        onAttached: directoryFlow.refresh,
        t: directoryFlow.t,
      }));
  }
  if (!modal) return null;
  if (modal.type === 'workspace') {
    return h(React.Fragment, null,
      h('style', null, styles),
      h(WorkspacePickerModal, {
        open: true,
        initialTab: modal.initialTab || 'remote',
        uiWorkspace: modal.uiWorkspace,
        bridge: modal.bridge,
        state: modal.state,
        onCancel: () => overlayStore.setModal(null),
        onAttached: async res => {
          await modal.refresh();
          if (res?.workspace_id && modal.uiWorkspace?.openWorkspace) {
            try { await modal.uiWorkspace.openWorkspace(res.workspace_id); } catch {}
          }
        },
        t: modal.t,
      }));
  }
  if (modal.type === 'upgrade') {
    return h(React.Fragment, null,
      h('style', null, styles),
      h(UpgradeModal, {
        open: true,
        state: modal.state,
        bridge: modal.bridge,
        onClose: () => overlayStore.setModal(null),
        onDone: modal.refresh,
        t: modal.t,
      }));
  }
  if (modal.type === 'add-host') {
    return h(React.Fragment, null,
      h('style', null, styles),
      h(AddHostModal, {
        open: true,
        bridge: modal.bridge,
        state: modal.state,
        onClose: () => overlayStore.setModal(null),
        onDone: modal.refresh,
        t: modal.t,
      }));
  }
  if (modal.type === 'assets') {
    return h(React.Fragment, null,
      h('style', null, styles),
      h(AssetsModal, {
        open: true,
        projectId: modal.projectId,
        initialTab: modal.initialTab,
        bridge: modal.bridge,
        onClose: () => overlayStore.setModal(null),
        t: modal.t,
      }));
  }
  return null;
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

  const overlayStore = createOverlayStore();
  let flowSnapshot = { open: false };
  const flowListeners = new Set();
  const updateFlow = next => {
    flowSnapshot = next;
    for (const fn of flowListeners) fn();
  };

  ctx.inject(['remote.distAgent'], scope => {
    const remote = scope.remote.distAgent;
    const bridge = Object.fromEntries(['state', 'action', 'logs'].map(name => [
      name,
      async (...args) => unwrapRemote(await remote[name](...args)),
    ]));

    let latestUiWorkspace = null;
    const refreshOverlayState = async () => {
      try {
        const s = safeParseJSON(await bridge.state(''), null);
        if (flowSnapshot.open) updateFlow({ ...flowSnapshot, state: s });
        return s;
      } catch {
        return null;
      }
    };

    const hasOverlayHost = typeof scope.slots.entries === 'function';
    if (hasOverlayHost) {
      scope.slots.inject('shell.overlay', () => scope.slots.register({
        name: 'shell.overlay',
        id: `${TAB}-overlay`,
        locale: NS,
      }, () => {
        const [, setTick] = useState(0);
        useEffect(() => {
          const fn = () => setTick(n => n + 1);
          flowListeners.add(fn);
          return () => flowListeners.delete(fn);
        }, []);
        return h(OverlayHost, {
          overlayStore,
          directoryFlow: flowSnapshot,
          setDirectoryFlow: updateFlow,
        });
      }));
    }

    scope.slots.inject('conversation.view', () => scope.slots.register({
      name: 'conversation.view',
      id: TAB,
      order: 40,
      locale: NS,
      label: () => t('title'),
    }, props => h(Panel, {
      ...props,
      bridge,
      t,
      overlayStore: hasOverlayHost ? overlayStore : null,
      uiWorkspace: latestUiWorkspace,
    })));

    scope.inject(['sidebarRightTabs'], sidebar => {
      sidebar.effect(() => sidebar.sidebarRightTabs.register({
        id: TAB,
        kind: TAB,
        title: () => t('title'),
        guide: [{ id: TAB, order: 25, title: () => t('title'), description: () => t('guide'), icon: Icon }],
      }));
      sidebar.slots.inject('sidebar.right.pane.tab', () => sidebar.slots.register({
        name: 'sidebar.right.pane.tab',
        key: TAB,
        locale: NS,
      }, props => {
        const { tab } = props.useTabInfo();
        return h(Panel, {
          ...props,
          bridge,
          t,
          active: tab.visible,
          overlayStore: hasOverlayHost ? overlayStore : null,
          uiWorkspace: latestUiWorkspace,
        });
      }));
      sidebar.slots.inject('sidebar.right.pane.tab.title', () => sidebar.slots.register({
        name: 'sidebar.right.pane.tab.title',
        key: TAB,
        locale: NS,
      }, () => h('span', { className: 'da-tab-title' }, h(Icon, { size: 15 }), t('title'))));
    });

    scope.inject(['uiWorkspace'], wsScope => {
      if (!wsScope?.uiWorkspace) return;
      latestUiWorkspace = wsScope.uiWorkspace;
      const FlowBridge = props => {
        useEffect(() => {
          if (!props.open) {
            if (flowSnapshot.open) updateFlow({ open: false });
            return undefined;
          }
          let cancelled = false;
          updateFlow({
            open: true,
            busy: props.busy,
            uiWorkspace: wsScope.uiWorkspace,
            bridge,
            state: flowSnapshot.state || null,
            onPicked: props.onPicked,
            onCancel: props.onCancel,
            refresh: refreshOverlayState,
            t,
          });
          void bridge.state('').then(raw => {
            if (cancelled) return;
            const parsed = safeParseJSON(raw, null);
            updateFlow({
              open: true,
              busy: props.busy,
              uiWorkspace: wsScope.uiWorkspace,
              bridge,
              state: parsed,
              onPicked: props.onPicked,
              onCancel: props.onCancel,
              refresh: refreshOverlayState,
              t,
            });
          }).catch(() => {});
          return () => { cancelled = true; };
        }, [props.open, props.busy, props.onPicked, props.onCancel]);

        // When shell.overlay isn't available, fall back to rendering directly.
        if (hasOverlayHost) return null;
        return h(WorkspacePickerModal, {
          open: props.open,
          busy: props.busy,
          initialTab: 'local',
          uiWorkspace: wsScope.uiWorkspace,
          bridge,
          state: flowSnapshot.state,
          onPicked: props.onPicked,
          onCancel: props.onCancel,
          onAttached: refreshOverlayState,
          t,
        });
      };

      const holes = [
        'conversation.hero.workspace.directoryFlow',
        'sidebar.workspaces.directoryFlow',
        'workspace.picker.directoryFlow',
      ];
      wsScope.slots.inject(holes[0], () =>
        wsScope.slots.inject(holes[1], () =>
          wsScope.slots.inject(holes[2], () => {
            const disposers = holes.map(hole => wsScope.slots.register({ name: hole }, FlowBridge));
            return () => { for (const d of disposers.reverse()) d?.(); };
          })));
    });
  });
}
