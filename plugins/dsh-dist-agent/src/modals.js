import React, { useEffect, useMemo, useRef, useState } from 'react';
import { Icons } from './icons.js';
import { classifyHostVersion, formatBytes, platformCommandKey, releaseDownloadUrl, safeParseJSON, shortHash } from './utils.js';

const h = React.createElement;

function Badge({ tone = 'default', children }) {
  return h('span', { className: 'da-badge', 'data-tone': tone }, children);
}

function ModalShell({ open, title, onClose, busy = false, footer, children, labelClose }) {
  useEffect(() => {
    if (!open || typeof window === 'undefined') return undefined;
    const onKey = e => {
      if (e.key === 'Escape' && !busy) {
        e.stopPropagation();
        onClose();
      }
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [open, busy, onClose]);

  if (!open) return null;
  return h('div', {
    className: 'da-modal-root',
    role: 'presentation',
    onClick: e => { if (e.target === e.currentTarget && !busy) onClose(); },
  },
  h('div', {
    className: 'da-modal',
    role: 'dialog',
    'aria-modal': 'true',
    'aria-label': title,
  },
  h('div', { className: 'da-modal-head' },
    h('h3', null, title),
    h('button', {
      type: 'button',
      className: 'da-btn da-btn-ghost da-icon-btn da-btn-sm',
      disabled: busy,
      'aria-label': labelClose,
      onClick: onClose,
    }, Icons.close(14))),
  h('div', { className: 'da-modal-body' }, children),
  footer && h('div', { className: 'da-modal-foot' }, footer)));
}

function normalizeProjectId(name) {
  return String(name ?? '')
    .trim()
    .toLowerCase()
    .replace(/[^a-z0-9_-]+/g, '-')
    .replace(/^-+|-+$/g, '')
    .slice(0, 25);
}

function isValidProjectId(id) {
  return /^[a-z0-9][a-z0-9_-]*$/.test(id) && id.length <= 25;
}

export function WorkspacePickerModal({
  open,
  busy: externalBusy = false,
  initialTab = 'local',
  uiWorkspace,
  bridge,
  state,
  onPicked,
  onCancel,
  onAttached,
  t,
}) {
  const canLocal = Boolean(uiWorkspace?.listDirectory);
  const [tab, setTab] = useState(canLocal ? initialTab : 'remote');

  // Local directory browser state
  const [listing, setListing] = useState(null);
  const [localSelected, setLocalSelected] = useState('');
  const [localFilter, setLocalFilter] = useState('');
  const [showHidden, setShowHidden] = useState(false);
  const [editingPath, setEditingPath] = useState(false);
  const [pathDraft, setPathDraft] = useState('');
  const [newFolderOpen, setNewFolderOpen] = useState(false);
  const [newFolderName, setNewFolderName] = useState('');
  const [localLoading, setLocalLoading] = useState(false);
  const [localError, setLocalError] = useState('');
  const localAbort = useRef(null);

  // Remote workspace wizard state
  const hosts = useMemo(() => {
    const all = Object.values(state?.hosts ?? {});
    return all.sort((a, b) => {
      const aRemote = a.host_id !== 'control-local' ? 0 : 1;
      const bRemote = b.host_id !== 'control-local' ? 0 : 1;
      if (aRemote !== bRemote) return aRemote - bRemote;
      return (a.display_name || a.host_id).localeCompare(b.display_name || b.host_id);
    });
  }, [state]);

  const onlineRemoteHosts = useMemo(
    () => hosts.filter(x => x.host_id !== 'control-local' && (x.state === 'online' || x.state === 'busy')),
    [hosts],
  );

  const [step, setStep] = useState(1);
  const [hostId, setHostId] = useState('');
  const [remoteListing, setRemoteListing] = useState(null);
  const [remoteSelected, setRemoteSelected] = useState(null);
  const [remoteFilter, setRemoteFilter] = useState('');
  const [remoteLoading, setRemoteLoading] = useState(false);
  const [remoteError, setRemoteError] = useState('');
  const [projectId, setProjectId] = useState('');
  const [mcpBackend, setMcpBackend] = useState(state?.settings?.default_mcp_backend || 'serena');
  const [attaching, setAttaching] = useState(false);

  const busy = externalBusy || attaching || localLoading;

  useEffect(() => {
    if (!open) return;
    setTab(canLocal ? initialTab : 'remote');
    setLocalError('');
    setRemoteError('');
    setNewFolderOpen(false);
    setNewFolderName('');
    setEditingPath(false);
    setLocalFilter('');
    setRemoteFilter('');
    setRemoteSelected(null);
    setRemoteListing(null);
    const preferredHost = state?.settings?.default_primary_host;
    const defaultHost =
      onlineRemoteHosts.find(x => x.host_id === preferredHost)?.host_id ||
      onlineRemoteHosts[0]?.host_id ||
      '';
    setHostId(defaultHost);
    if (defaultHost && initialTab === 'remote') {
      setStep(2);
    } else {
      setStep(1);
    }
  }, [open, initialTab, canLocal]);

  useEffect(() => {
    if (!open || hostId || !onlineRemoteHosts.length) return;
    const preferredHost = state?.settings?.default_primary_host;
    const defaultHost =
      onlineRemoteHosts.find(x => x.host_id === preferredHost)?.host_id ||
      onlineRemoteHosts[0]?.host_id ||
      '';
    if (defaultHost) setHostId(defaultHost);
  }, [open, hostId, onlineRemoteHosts, state]);

  async function loadLocal(targetPath) {
    if (!uiWorkspace?.listDirectory) return;
    localAbort.current?.abort();
    const ctrl = new AbortController();
    localAbort.current = ctrl;
    setLocalLoading(true);
    setLocalError('');
    try {
      const res = await uiWorkspace.listDirectory(targetPath || undefined, ctrl.signal);
      if (ctrl.signal.aborted) return;
      setListing(res);
      setLocalSelected('');
      setPathDraft(res?.path || '');
    } catch (e) {
      if (!ctrl.signal.aborted) setLocalError(e?.message || String(e));
    } finally {
      if (!ctrl.signal.aborted) setLocalLoading(false);
    }
  }

  async function loadRemote(targetHost, relPath) {
    if (!targetHost || !bridge) return;
    setRemoteLoading(true);
    setRemoteError('');
    try {
      const raw = await bridge.action('browse', JSON.stringify({ host_id: targetHost, rel_path: relPath || '' }));
      const data = typeof raw === 'string' ? safeParseJSON(raw, {}) : raw;
      if (data?.error) throw new Error(data.error);
      setRemoteListing(data);
      setRemoteSelected(null);
      setRemoteFilter('');
    } catch (e) {
      setRemoteError(e?.message || String(e));
    } finally {
      setRemoteLoading(false);
    }
  }

  useEffect(() => {
    if (open && tab === 'local' && canLocal && !listing) {
      void loadLocal();
    }
    return () => { localAbort.current?.abort(); };
  }, [open, tab, canLocal]);

  useEffect(() => {
    if (open && tab === 'remote' && step === 2 && hostId && !remoteListing && !remoteLoading) {
      void loadRemote(hostId, '');
    }
  }, [open, tab, step, hostId]);

  const localVisibleEntries = useMemo(() => {
    const entries = listing?.entries ?? [];
    const q = localFilter.trim().toLowerCase();
    return entries.filter(entry => {
      if (!showHidden && entry.hidden && !q.startsWith('.')) return false;
      if (q && !entry.name.toLowerCase().includes(q)) return false;
      return true;
    });
  }, [listing, localFilter, showHidden]);

  const remoteVisibleEntries = useMemo(() => {
    const entries = remoteListing?.entries ?? [];
    const q = remoteFilter.trim().toLowerCase();
    return entries.filter(entry => {
      if (q && !entry.name.toLowerCase().includes(q)) return false;
      return true;
    });
  }, [remoteListing, remoteFilter]);

  async function handleCreateFolder() {
    const name = newFolderName.trim();
    if (!name || !uiWorkspace?.createDirectory) return;
    const parent = localSelected || listing?.path;
    if (!parent) return;
    setLocalLoading(true);
    setLocalError('');
    try {
      const created = await uiWorkspace.createDirectory(parent, name);
      setNewFolderOpen(false);
      setNewFolderName('');
      await loadLocal(parent);
      if (created) setLocalSelected(created);
    } catch (e) {
      setLocalError(e?.message || String(e));
    } finally {
      setLocalLoading(false);
    }
  }

  function proceedToConfigure() {
    const rel = remoteSelected?.rel_path ?? remoteListing?.rel_path ?? '';
    if (!rel) {
      setRemoteError(t('picker.selectSubdir'));
      return;
    }
    const baseName = remoteSelected?.name || rel.split('/').filter(Boolean).pop() || '';
    const existingId = remoteSelected?.project_id;
    setProjectId(existingId || normalizeProjectId(baseName));
    setMcpBackend(remoteSelected?.recommended_backend || state?.settings?.default_mcp_backend || 'serena');
    setRemoteError('');
    setStep(3);
  }

  async function handleAttachRemote() {
    const rel = remoteSelected?.rel_path ?? remoteListing?.rel_path ?? '';
    const pid = projectId.trim();
    if (!hostId || !rel || !isValidProjectId(pid)) {
      setRemoteError(t('picker.invalidProjectId'));
      return;
    }
    setAttaching(true);
    setRemoteError('');
    try {
      const raw = await bridge.action('workspace/attach', JSON.stringify({
        host_id: hostId,
        rel_path: rel,
        project_id: pid,
        mcp_backend: mcpBackend,
      }));
      const res = typeof raw === 'string' ? safeParseJSON(raw, {}) : raw;
      if (res?.error) throw new Error(res.error);
      const anchorPath = res?.anchor_path || `${(state?.settings?.projects_root || '~/projects').replace(/\/$/, '')}/${rel}`;
      if (onAttached) await onAttached(res);
      if (onPicked) {
        onPicked(anchorPath);
      } else {
        onCancel();
      }
    } catch (e) {
      setRemoteError(e?.message || String(e));
    } finally {
      setAttaching(false);
    }
  }

  const localTargetPath = localSelected || listing?.path || '';
  const selectedRelPath = remoteSelected?.rel_path ?? remoteListing?.rel_path ?? '';
  const anchorPreview = selectedRelPath
    ? `${(state?.settings?.projects_root || '~/projects').replace(/\/$/, '')}/${selectedRelPath}`
    : '';

  const footer = tab === 'local'
    ? h(React.Fragment, null,
      h('div', { className: 'da-header-actions' },
        h('button', {
          type: 'button',
          className: 'da-btn da-btn-sm',
          disabled: busy || !localTargetPath,
          onClick: () => setNewFolderOpen(v => !v),
        }, Icons.plus(13), t('picker.newFolder')),
        h('label', { className: 'da-switch-wrap', style: { marginLeft: 4 } },
          h('input', {
            type: 'checkbox',
            checked: showHidden,
            onChange: e => setShowHidden(e.target.checked),
          }),
          t('picker.showHidden'))),
      h('div', { className: 'da-header-actions' },
        h('button', { type: 'button', className: 'da-btn', disabled: busy, onClick: onCancel }, t('common.cancel')),
        h('button', {
          type: 'button',
          className: 'da-btn da-btn-primary',
          disabled: busy || !localTargetPath,
          onClick: () => onPicked?.(localTargetPath),
        }, t('picker.openLocal'))))
    : h(React.Fragment, null,
      h('div', { className: 'da-header-actions' },
        step > 1 && h('button', {
          type: 'button',
          className: 'da-btn',
          disabled: busy,
          onClick: () => setStep(s => Math.max(1, s - 1)),
        }, t('picker.prevStep'))),
      h('div', { className: 'da-header-actions' },
        h('button', { type: 'button', className: 'da-btn', disabled: busy, onClick: onCancel }, t('common.cancel')),
        step === 1 && h('button', {
          type: 'button',
          className: 'da-btn da-btn-primary',
          disabled: !hostId,
          onClick: () => { setRemoteListing(null); setStep(2); },
        }, t('picker.nextStep')),
        step === 2 && h('button', {
          type: 'button',
          className: 'da-btn da-btn-primary',
          disabled: remoteLoading || !selectedRelPath,
          onClick: proceedToConfigure,
        }, t('picker.nextStep')),
        step === 3 && h('button', {
          type: 'button',
          className: 'da-btn da-btn-primary',
          disabled: attaching || !isValidProjectId(projectId.trim()),
          onClick: handleAttachRemote,
        }, attaching ? t('picker.attaching') : t('picker.attachConfirm'))));

  return h(ModalShell, {
    open,
    title: t('picker.title'),
    onClose: onCancel,
    busy,
    footer,
    labelClose: t('common.close'),
  },
  canLocal && h('div', { className: 'da-seg', role: 'tablist' },
    h('button', {
      type: 'button',
      role: 'tab',
      className: 'da-seg-btn',
      'aria-selected': tab === 'local',
      onClick: () => setTab('local'),
    }, Icons.folder(13), t('picker.tabLocal')),
    h('button', {
      type: 'button',
      role: 'tab',
      className: 'da-seg-btn',
      'aria-selected': tab === 'remote',
      onClick: () => setTab('remote'),
    }, Icons.server(13), t('picker.tabRemote'))),

  tab === 'local' && h(React.Fragment, null,
    localError && h('div', { className: 'da-banner da-banner-error', role: 'alert' }, Icons.warning(14), localError),
    h('div', { className: 'da-crumbs' },
      editingPath
        ? h('form', {
          style: { display: 'flex', gap: 6, width: '100%' },
          onSubmit: e => { e.preventDefault(); setEditingPath(false); void loadLocal(pathDraft.trim()); },
        },
        h('input', {
          className: 'da-input',
          value: pathDraft,
          autoFocus: true,
          onChange: e => setPathDraft(e.target.value),
        }),
        h('button', { type: 'submit', className: 'da-btn da-btn-sm da-btn-primary' }, t('picker.go')),
        h('button', { type: 'button', className: 'da-btn da-btn-sm', onClick: () => setEditingPath(false) }, t('common.cancel')))
        : h(React.Fragment, null,
          ...(listing?.crumbs ?? []).map((crumb, idx) => h(React.Fragment, { key: crumb.path || idx },
            idx > 0 && h('span', { className: 'da-muted' }, '/'),
            h('button', {
              type: 'button',
              className: 'da-crumb-btn',
              'data-active': idx === (listing?.crumbs?.length ?? 0) - 1,
              onClick: () => void loadLocal(crumb.path),
            }, crumb.path === listing?.home ? t('picker.home') : (crumb.name || '/')))),
          h('button', {
            type: 'button',
            className: 'da-btn da-btn-ghost da-btn-sm',
            style: { marginLeft: 'auto' },
            onClick: () => { setPathDraft(listing?.path || ''); setEditingPath(true); },
          }, t('picker.editPath')))),
    h('input', {
      className: 'da-input',
      placeholder: t('picker.filterPlaceholder'),
      value: localFilter,
      onChange: e => setLocalFilter(e.target.value),
    }),
    newFolderOpen && h('div', { className: 'da-banner', style: { alignItems: 'center' } },
      h('input', {
        className: 'da-input',
        placeholder: t('picker.folderNamePlaceholder'),
        value: newFolderName,
        autoFocus: true,
        onChange: e => setNewFolderName(e.target.value),
        onKeyDown: e => { if (e.key === 'Enter') void handleCreateFolder(); },
      }),
      h('button', {
        type: 'button',
        className: 'da-btn da-btn-sm da-btn-primary',
        disabled: !newFolderName.trim() || localLoading,
        onClick: handleCreateFolder,
      }, t('picker.create'))),
    h('div', { className: 'da-dir-list', role: 'listbox', 'aria-label': t('picker.tabLocal') },
      localLoading && !listing
        ? h('div', { className: 'da-empty' }, t('common.loading'))
        : !localVisibleEntries.length
          ? h('div', { className: 'da-empty' }, t('picker.emptyDir'))
          : localVisibleEntries.map(entry => h('button', {
            key: entry.path,
            type: 'button',
            role: 'option',
            className: 'da-dir-row',
            'aria-selected': localSelected === entry.path,
            onClick: () => setLocalSelected(entry.path),
            onDoubleClick: () => void loadLocal(entry.path),
          },
          h('span', { className: 'da-dir-name' }, Icons.folder(14), h('span', null, entry.name)),
          h('span', { className: 'da-muted', style: { fontSize: 11 } }, Icons.chevronRight(12)))))),

  tab === 'remote' && h(React.Fragment, null,
    h('div', { className: 'da-stepper', style: { marginTop: 0 } },
      [
        [1, t('picker.stepHost')],
        [2, t('picker.stepBrowse')],
        [3, t('picker.stepConfig')],
      ].map(([n, label]) => h('span', {
        key: n,
        className: 'da-step',
        'data-status': step > n ? 'done' : step === n ? 'in_progress' : 'pending',
      }, `${n}. ${label}`))),
    remoteError && h('div', { className: 'da-banner da-banner-error', role: 'alert' }, Icons.warning(14), remoteError),

    step === 1 && h('div', { className: 'da-grid' },
      !hosts.filter(x => x.host_id !== 'control-local').length
        ? h('div', { className: 'da-empty' }, t('picker.noRemoteHosts'))
        : hosts.filter(x => x.host_id !== 'control-local').map(host => {
          const online = host.state === 'online' || host.state === 'busy';
          const selected = hostId === host.host_id;
          return h('button', {
            key: host.host_id,
            type: 'button',
            className: 'da-dir-row da-card',
            disabled: !online,
            'aria-selected': selected,
            onClick: () => {
              setHostId(host.host_id);
              setRemoteListing(null);
              setStep(2);
            },
          },
          h('div', { style: { minWidth: 0 } },
            h('div', { className: 'da-dir-name' }, Icons.server(14), h('span', null, host.display_name || host.host_id)),
            h('div', { className: 'da-meta-row' },
              h('span', { className: 'da-mono' }, host.host_id),
              host.os && h('span', null, `${host.os}/${host.arch}`),
              online && h('span', null, `${t('hosts.disk')} ${(host.disk_free_gb ?? 0).toFixed(1)} GB`))),
          h('div', { className: 'da-dir-tags' },
            h(Badge, { tone: online ? 'success' : 'muted' }, t(`status.${host.state || 'offline'}`))));
        })),

    step === 2 && h(React.Fragment, null,
      h('div', { className: 'da-crumbs' },
        h('button', {
          type: 'button',
          className: 'da-crumb-btn',
          'data-active': !(remoteListing?.rel_path),
          onClick: () => void loadRemote(hostId, ''),
        }, 'projects'),
        ...(remoteListing?.crumbs ?? []).filter(c => c.rel_path).map((crumb, idx, arr) => h(React.Fragment, { key: crumb.rel_path },
          h('span', { className: 'da-muted' }, '/'),
          h('button', {
            type: 'button',
            className: 'da-crumb-btn',
            'data-active': idx === arr.length - 1,
            onClick: () => void loadRemote(hostId, crumb.rel_path),
          }, crumb.name))),
        h('button', {
          type: 'button',
          className: 'da-btn da-btn-ghost da-btn-sm',
          style: { marginLeft: 'auto' },
          disabled: remoteLoading,
          onClick: () => void loadRemote(hostId, remoteListing?.rel_path || ''),
        }, Icons.refresh(13))),
      h('input', {
        className: 'da-input',
        placeholder: t('picker.filterPlaceholder'),
        value: remoteFilter,
        onChange: e => setRemoteFilter(e.target.value),
      }),
      h('div', { className: 'da-dir-list', role: 'listbox', 'aria-label': t('picker.stepBrowse') },
        remoteLoading
          ? h('div', { className: 'da-empty' }, t('common.loading'))
          : !remoteVisibleEntries.length
            ? h('div', { className: 'da-empty' }, t('picker.emptyDir'))
            : remoteVisibleEntries.map(entry => {
              const selected = remoteSelected?.rel_path === entry.rel_path;
              return h('button', {
                key: entry.rel_path,
                type: 'button',
                role: 'option',
                className: 'da-dir-row',
                'aria-selected': selected,
                onClick: () => setRemoteSelected(entry),
                onDoubleClick: () => void loadRemote(hostId, entry.rel_path),
              },
              h('span', { className: 'da-dir-name' },
                entry.is_git ? Icons.folderGit(14) : Icons.folder(14),
                h('span', null, entry.name)),
              h('span', { className: 'da-dir-tags' },
                entry.is_git && h(Badge, { tone: 'brand' }, 'Git'),
                entry.has_openspec && h(Badge, { tone: 'success' }, 'OpenSpec'),
                entry.has_agents_md && h(Badge, null, 'AGENTS'),
                entry.skill_count > 0 && h(Badge, null, `Skills ${entry.skill_count}`),
                entry.already_mapped && h(Badge, { tone: 'warn' }, t('picker.mapped'))));
            })),
      h('p', { className: 'da-subtitle', style: { whiteSpace: 'normal' } }, t('picker.browseHint'))),

    step === 3 && h('div', { className: 'da-card' },
      h('div', { className: 'da-kv-grid' },
        h('span', { className: 'da-kv-label' }, t('picker.targetHost')),
        h('span', { className: 'da-mono' }, hostId),
        h('span', { className: 'da-kv-label' }, t('picker.remotePath')),
        h('span', { className: 'da-mono' }, selectedRelPath),
        h('span', { className: 'da-kv-label' }, t('picker.anchorPath')),
        h('span', { className: 'da-mono' }, anchorPreview),
        h('label', { className: 'da-kv-label', htmlFor: 'da-attach-pid' }, t('picker.projectId')),
        h('input', {
          id: 'da-attach-pid',
          className: 'da-input',
          value: projectId,
          onChange: e => setProjectId(e.target.value),
        }),
        h('label', { className: 'da-kv-label', htmlFor: 'da-attach-mcp' }, t('picker.mcpBackend')),
        h('select', {
          id: 'da-attach-mcp',
          className: 'da-select',
          value: mcpBackend,
          onChange: e => setMcpBackend(e.target.value),
        },
        h('option', { value: 'serena' }, 'serena (LSP)'),
        h('option', { value: 'desktop-commander' }, 'desktop-commander (ripgrep)'),
        h('option', { value: 'none' }, t('picker.mcpNone')))),
      h('div', { className: 'da-banner da-banner-info', style: { marginTop: 10 } },
        Icons.shield(14),
        h('span', null, remoteSelected?.has_openspec ? t('picker.attachOpenspecNote') : t('picker.attachAnchorNote'))))));
}

const ASSET_TABS = ['skills', 'mcp', 'agents'];
const normalizeAssetTab = tab => (ASSET_TABS.includes(tab) ? tab : 'skills');

export function AssetsModal({ open, projectId, initialTab = 'skills', bridge, onClose, t }) {
  const [tab, setTab] = useState(() => normalizeAssetTab(initialTab));
  const [data, setData] = useState(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  // 每次 open 变为真时按 initialTab 初始化激活 Tab（工作区上下文条与全局资产入口按需跳转）
  useEffect(() => {
    if (open) setTab(normalizeAssetTab(initialTab));
  }, [open, initialTab]);
  useEffect(() => {
    if (!open) return;
    let cancelled = false;
    setBusy(true); setError('');
    bridge.action('assets', JSON.stringify(projectId ? { project_id: projectId } : {}))
      .then(raw => {
        const result = typeof raw === 'string' ? safeParseJSON(raw, {}) : raw;
        if (result?.error) throw new Error(result.error);
        if (!cancelled) setData(result);
      })
      .catch(e => { if (!cancelled) setError(e?.message || String(e)); })
      .finally(() => { if (!cancelled) setBusy(false); });
    return () => { cancelled = true; };
  }, [open, projectId, bridge]);
  const skills = data?.skills ?? [];
  const mcps = data?.mcp ?? [];
  const docs = data?.agents_docs ?? [];
  const counts = { skills: skills.length, mcp: mcps.length, agents: docs.length };
  const items = tab === 'skills' ? skills : tab === 'mcp' ? mcps : docs;
  return h(ModalShell, { open, title: t('assets.title'), onClose, labelClose: t('common.close') },
    h('div', { className: 'da-stack' },
      h('div', { className: 'da-seg da-seg-sm', role: 'tablist' },
        [['skills', 'Skills'], ['mcp', 'MCP'], ['agents', 'AGENTS']].map(([id, label]) => h('button', {
          key: id, type: 'button', role: 'tab', className: 'da-seg-btn',
          'aria-selected': tab === id, onClick: () => setTab(id),
        }, `${label} (${counts[id]})`))),
      busy && h('div', { className: 'da-empty' }, t('loading')),
      error && h('div', { className: 'da-banner da-banner-error', role: 'alert' }, error),
      !busy && !error && items.map((item, index) => h('article', { className: 'da-card', key: item.id || item.path || index },
        h('div', { className: 'da-card-title' }, item.name || item.id || item.path || item.title || '—'),
        (item.path || item.rel_path || item.backend) && h('div', { className: 'da-mono da-muted' }, item.path || item.rel_path || item.backend),
        item.offline_degraded && h('div', { className: 'da-banner da-banner-warn' }, t('assets.offline')),
        item.content && h('pre', { className: 'da-log-pre' }, item.content),
        item.read_tools && h('div', { className: 'da-meta-row' }, `${t('assets.read')}: ${item.read_tools.join(', ') || '—'}`),
        item.write_tools && h('div', { className: 'da-meta-row' }, `${t('assets.write')}: ${item.write_tools.join(', ') || '—'}`),
        item.deny_tools && h('div', { className: 'da-meta-row' }, `${t('assets.denied')}: ${item.deny_tools.join(', ') || '—'}`))),
      !busy && !error && !items.length && h('div', { className: 'da-empty' }, t('assets.empty'))));
}

// 安装包平台标签：标签键与 state.release.platforms 的平台键保持一致
const HOST_PLATFORMS = [
  ['linux-amd64', 'host.linux'],
  ['darwin-arm64', 'host.macos'],
  ['darwin-amd64', 'host.macosIntel'],
  ['windows-amd64.exe', 'host.windows'],
];

export function AddHostModal({ open, bridge, state, onClose, onDone, t }) {
  const [hostId, setHostId] = useState('');
  const [displayName, setDisplayName] = useState('');
  const [syncBundle, setSyncBundle] = useState('dev');
  const [platform, setPlatform] = useState('linux-amd64');
  const [onboarding, setOnboarding] = useState(null);
  // 当前展示的 onboarding 结果是否为含 Token 版本（用于明确标注）
  const [onboardingWithToken, setOnboardingWithToken] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  useEffect(() => {
    if (!open) return;
    setError('');
    setOnboarding(null);
  }, [open]);

  async function load(includeToken = false) {
    setBusy(true);
    setError('');
    try {
      const params = new URLSearchParams({
        host_id: hostId.trim(),
        sync_bundle: syncBundle,
        ...(includeToken ? { include_token: 'true' } : {}),
      });
      const raw = await bridge.action('host/onboarding', JSON.stringify(Object.fromEntries(params)));
      const data = typeof raw === 'string' ? safeParseJSON(raw, {}) : raw;
      if (data?.error) throw new Error(data.error);
      setOnboarding(data);
      setOnboardingWithToken(includeToken);
      return data;
    } catch (e) {
      setError(e?.message || String(e));
      return null;
    } finally { setBusy(false); }
  }

  async function copyInstall(includeToken) {
    const data = await load(includeToken);
    const command = data?.[platformCommandKey(platform)];
    if (!command) return;
    try {
      await navigator.clipboard.writeText(typeof command === 'string' ? command : JSON.stringify(command, null, 2));
    } catch (e) { setError(e?.message || 'Clipboard unavailable'); }
  }

  async function register() {
    setBusy(true);
    setError('');
    try {
      await bridge.action('hosts/add', JSON.stringify({ host_id: hostId.trim(), display_name: displayName.trim(), sync_bundle: syncBundle }));
      await onDone?.();
      onClose();
    } catch (e) { setError(e?.message || String(e)); }
    finally { setBusy(false); }
  }

  const installCommand = onboarding?.[platformCommandKey(platform)] || '';
  // 发布包就绪状态：优先取 onboarding 响应（刚生成），其次取面板状态快照；两处都拿不到时不做就绪判断
  const releasePlatforms = onboarding?.release?.platforms ?? state?.release?.platforms;
  const readinessKnown = Boolean(releasePlatforms) && Object.prototype.hasOwnProperty.call(releasePlatforms, platform);
  const releaseReady = readinessKnown ? Boolean(releasePlatforms[platform]?.ready) : true;
  const downloadUrl = releaseDownloadUrl(platform);
  return h(ModalShell, {
    open, title: t('host.addTitle'), onClose, busy,
    labelClose: t('common.close'),
    footer: h(React.Fragment, null,
      h('button', { type: 'button', className: 'da-btn', disabled: busy, onClick: onClose }, t('common.cancel')),
      h('button', { type: 'button', className: 'da-btn da-btn-primary', disabled: busy || !/^[a-z0-9][a-z0-9_-]{0,63}$/.test(hostId.trim()), onClick: () => void register() }, t('host.register'))),
  },
  h('div', { className: 'da-stack' },
    h('label', { className: 'da-kv-grid' },
      h('span', { className: 'da-kv-label' }, t('host.id')),
      h('input', { className: 'da-input da-mono', value: hostId, onChange: e => setHostId(e.target.value), onBlur: () => { if (hostId) void load(); } })),
    h('label', { className: 'da-kv-grid' },
      h('span', { className: 'da-kv-label' }, t('host.displayName')),
      h('input', { className: 'da-input', value: displayName, onChange: e => setDisplayName(e.target.value) })),
    h('label', { className: 'da-kv-grid' },
      h('span', { className: 'da-kv-label' }, t('host.syncBundle')),
      h('select', { className: 'da-select', value: syncBundle, onChange: e => { setSyncBundle(e.target.value); setOnboarding(null); } },
        h('option', { value: 'dev' }, 'dev'), h('option', { value: 'walkthrough' }, 'walkthrough'))),
    h('div', { className: 'da-seg da-seg-sm', role: 'tablist' },
      HOST_PLATFORMS.map(([key, label]) => h('button', {
        key, type: 'button', role: 'tab', className: 'da-seg-btn', 'aria-selected': platform === key, onClick: () => setPlatform(key),
      }, t(label)))),
    /* 所选平台安装包直接下载入口：发布包未就绪时显示禁用态提示 */
    h('div', { className: `da-banner${releaseReady ? '' : ' da-banner-warn'}`, style: { flexWrap: 'wrap', alignItems: 'center' } },
      !releaseReady && Icons.warning(13),
      h('span', { style: { flex: '1 1 220px' } },
        t('host.downloadHint'),
        releaseReady ? '' : ` ${t('host.downloadNotReady')}`),
      releaseReady
        ? h('a', { className: 'da-btn da-btn-sm', href: downloadUrl, download: true }, t('host.download'))
        : h('span', { className: 'da-btn da-btn-sm', 'aria-disabled': 'true', title: t('host.downloadNotReady') }, t('host.download'))),
    /* onboarding 加载后：worker.yaml 预览与所选平台的安装命令只读展示，便于查看与手动复制 */
    onboarding && h('div', null,
      h('div', { className: 'da-subtitle' }, t('host.workerYamlPreview')),
      h('pre', { className: 'da-log-pre', style: { maxHeight: 180 } }, onboarding.worker_yaml || '')),
    installCommand && h('div', null,
      h('div', { className: 'da-subtitle' }, t(onboardingWithToken ? 'host.installCommandToken' : 'host.installCommand')),
      h('pre', { className: 'da-log-pre', style: { maxHeight: 220 } }, installCommand)),
    error && h('div', { className: 'da-banner da-banner-error', role: 'alert' }, error),
    h('div', { className: 'da-actions' },
      h('button', { type: 'button', className: 'da-btn da-btn-sm', disabled: busy, onClick: () => void load(false) }, t('host.showCommand')),
      h('button', { type: 'button', className: 'da-btn da-btn-sm', disabled: busy, onClick: () => void copyInstall(false) }, t('host.copyMasked')),
      h('button', { type: 'button', className: 'da-btn da-btn-sm', disabled: busy, onClick: () => void copyInstall(true) }, t('host.copyWithToken')))));
}

export function UpgradeModal({ open, state, bridge, onClose, onDone, t }) {
  const hosts = useMemo(
    () => Object.values(state?.hosts ?? {}).filter(x => x.host_id !== 'control-local').sort((a, b) => a.host_id.localeCompare(b.host_id)),
    [state],
  );
  const release = state?.release;
  const controlVersion = state?.version || 'dev';
  const controlHash = shortHash(state?.control_binary_hash);

  const [selected, setSelected] = useState({});
  const [running, setRunning] = useState(false);
  const [results, setResults] = useState(null);
  const [error, setError] = useState('');

  useEffect(() => {
    if (!open) return;
    setError('');
    setResults(null);
    const next = {};
    for (const host of hosts) {
      const info = classifyHostVersion(host, controlVersion, controlHash, release);
      if (info.upgradable) next[host.host_id] = true;
    }
    setSelected(next);
  }, [open]);

  const pickedIds = Object.entries(selected).filter(([, on]) => on).map(([id]) => id);

  async function runUpgrade() {
    if (!pickedIds.length || !bridge) return;
    setRunning(true);
    setError('');
    try {
      const raw = await bridge.action('upgrade', JSON.stringify({
        host_ids: pickedIds,
        version: release?.version || '',
      }));
      const res = typeof raw === 'string' ? safeParseJSON(raw, {}) : raw;
      if (res?.error) throw new Error(res.error);
      setResults(res);
      if (onDone) await onDone();
    } catch (e) {
      setError(e?.message || String(e));
    } finally {
      setRunning(false);
    }
  }

  const footer = h(React.Fragment, null,
    h('span', { className: 'da-muted', style: { fontSize: 12 } },
      t('upgrade.selectedCount', { count: pickedIds.length })),
    h('div', { className: 'da-header-actions' },
      h('button', { type: 'button', className: 'da-btn', disabled: running, onClick: onClose }, t('common.close')),
      h('button', {
        type: 'button',
        className: 'da-btn da-btn-primary',
        disabled: running || !pickedIds.length,
        onClick: runUpgrade,
      }, running ? t('upgrade.running') : t('upgrade.confirm', { count: pickedIds.length }))));

  return h(ModalShell, {
    open,
    title: t('upgrade.modalTitle'),
    onClose,
    busy: running,
    footer,
    labelClose: t('common.close'),
  },
  h('div', { className: 'da-card' },
    h('div', { className: 'da-kv-grid' },
      h('span', { className: 'da-kv-label' }, t('upgrade.controlVersion')),
      h('span', { className: 'da-mono' }, `${controlVersion}${controlHash ? ` #${controlHash}` : ''}`),
      h('span', { className: 'da-kv-label' }, t('upgrade.targetRelease')),
      h('span', { className: 'da-mono' }, release?.version || t('upgrade.noRelease'))),
    release?.platforms && h('div', { className: 'da-chips' },
      Object.entries(release.platforms).map(([plat, pkg]) => h(Badge, {
        key: plat,
        tone: pkg.ready ? 'success' : 'muted',
      }, `${plat}${pkg.ready && pkg.binary_hash ? ` #${shortHash(pkg.binary_hash)}` : ''}${pkg.ready && pkg.size_bytes ? ` (${formatBytes(pkg.size_bytes)})` : pkg.ready ? ' ✓' : ' ✗'}`)))),

  error && h('div', { className: 'da-banner da-banner-error', role: 'alert' }, Icons.warning(14), error),
  running && h('div', { className: 'da-banner da-banner-info', role: 'status' }, Icons.clock(14), t('upgrade.runningHint')),

  h('div', { className: 'da-grid' },
    !hosts.length
      ? h('div', { className: 'da-empty' }, t('hosts.empty'))
      : hosts.map(host => {
        const info = classifyHostVersion(host, controlVersion, controlHash, release);
        const online = host.state === 'online' || host.state === 'busy';
        const canSelect = online && info.kind !== 'missing_pkg';
        const tone = info.kind === 'latest' ? 'success'
          : (info.kind === 'upgradable' || info.kind === 'mismatch') ? 'warn'
          : 'muted';
        const hostRes = results?.[host.host_id];
        return h('label', { key: host.host_id, className: 'da-check-row' },
          h('span', { className: 'da-check-left' },
            h('input', {
              type: 'checkbox',
              disabled: !canSelect || running,
              checked: Boolean(selected[host.host_id]),
              onChange: e => setSelected(s => ({ ...s, [host.host_id]: e.target.checked })),
            }),
            h('span', { style: { minWidth: 0 } },
              h('div', { className: 'da-card-title' }, host.display_name || host.host_id),
              h('div', { className: 'da-meta-row' },
                h('span', { className: 'da-mono' }, `${host.host_id} (${host.os || '?'}/${host.arch || '?'})`),
                h('span', { className: 'da-mono' },
                  `${info.currentVer}${info.currentHash ? ` #${info.currentHash}` : ''} → ${info.targetVer}${info.targetHash ? ` #${info.targetHash}` : ''}`)))),
          h('span', { className: 'da-dir-tags' },
            h(Badge, { tone }, t(`versionState.${info.kind}`)),
            hostRes && h(Badge, { tone: hostRes === 'accepted' ? 'success' : 'error' }, hostRes)));
      })));
}
