export default String.raw`
.da-panel {
  box-sizing: border-box;
  width: 100%;
  height: 100%;
  min-height: 0;
  overflow: auto;
  /* 底部留白：避开宿主右下角悬浮条（dsh-sysmon）遮挡滚到底部的操作控件。
     面板自身是容器查询的容器，查不了自己，所以各宽度统一 96px（窄面板要求不低于 88px）。 */
  padding: 14px 14px 96px;
  container-type: inline-size;
  color: var(--dsw-alias-label-primary);
  background: var(--dsw-alias-bg-layer-1);
  font: inherit;
  font-size: 13px;
  line-height: 1.48;
}
.da-panel *, .da-modal-root * { box-sizing: border-box; }
.da-panel :where(button, select, input),
.da-modal-root :where(button, select, input) {
  font: inherit;
  color: inherit;
}
.da-svg { display: block; flex: none; }

/* Buttons */
.da-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  gap: 5px;
  min-height: 30px;
  padding: 5px 10px;
  border-radius: 9px;
  border: 1px solid var(--dsw-alias-border-l3);
  background: var(--dsw-alias-button-elevated-fill, transparent);
  color: var(--dsw-alias-label-primary);
  cursor: pointer;
  font-size: 12px;
  font-weight: 500;
  white-space: nowrap;
  transition: background .15s ease, border-color .15s ease, opacity .15s ease;
}
.da-btn:hover:not(:disabled) {
  background: var(--dsw-alias-interactive-bg-hover);
  border-color: var(--dsw-alias-border-l2, var(--dsw-alias-border-l3));
}
.da-btn:disabled { opacity: .48; cursor: not-allowed; }
/* 下载链接样式的按钮与禁用态：<a>/<span> 不支持 :disabled，统一用 aria-disabled 表示 */
.da-panel a.da-btn, .da-modal-root a.da-btn { text-decoration: none; }
.da-panel .da-btn[aria-disabled=true], .da-modal-root .da-btn[aria-disabled=true] {
  opacity: .48;
  cursor: not-allowed;
  pointer-events: none;
}
.da-panel .da-btn-primary, .da-modal-root .da-btn-primary {
  background: var(--dsw-alias-button-primary-fill, var(--dsw-alias-brand-primary, #111));
  border-color: transparent;
  color: var(--dsw-alias-label-primary-foreground, var(--dsw-alias-label-primary-inverted, #fff));
}
.da-panel .da-btn-primary:hover:not(:disabled), .da-modal-root .da-btn-primary:hover:not(:disabled) {
  background: var(--dsw-alias-button-primary-hover, var(--dsw-alias-brand-primary, #333));
}
.da-btn-ghost {
  background: transparent;
  border-color: transparent;
  padding: 5px 8px;
}
.da-btn-ghost:hover:not(:disabled) {
  background: var(--dsw-alias-interactive-bg-hover);
}
.da-btn-danger:hover:not(:disabled) {
  background: color-mix(in srgb, var(--dsw-alias-state-error-primary, #ef4444) 12%, transparent);
  color: var(--dsw-alias-state-error-primary, currentColor);
  border-color: color-mix(in srgb, var(--dsw-alias-state-error-primary, #ef4444) 40%, var(--dsw-alias-border-l3));
}
.da-btn-sm { min-height: 26px; padding: 3px 8px; font-size: 11.5px; border-radius: 7px; }
.da-icon-btn { width: 30px; padding: 0; }
.da-icon-btn.da-btn-sm { width: 26px; }
.da-btn:focus-visible, .da-select:focus-visible, .da-input:focus-visible, .da-switch:focus-visible {
  outline: 2px solid var(--dsw-alias-brand-primary, var(--dsw-alias-label-secondary));
  outline-offset: 2px;
}

/* Header & Navigation */
.da-header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  flex-wrap: wrap;
}
.da-brand { display: flex; align-items: center; gap: 9px; min-width: 0; }
.da-icon { display: block; flex: none; border-radius: 6px; }
.da-title-wrap { min-width: 0; }
.da-title-row { display: flex; align-items: center; gap: 6px; }
.da-title-row h2 { margin: 0; font-size: 15px; font-weight: 600; letter-spacing: -.01em; }
.da-dot {
  width: 7px;
  height: 7px;
  border-radius: 99px;
  flex: none;
  background: var(--dsw-alias-state-success-primary, #10b981);
}
.da-dot[data-ok=false] { background: var(--dsw-alias-state-error-primary, #ef4444); }
.da-dot-pulse {
  box-shadow: 0 0 0 3px var(--dsw-alias-state-business-tertiary, rgba(59,130,246,.2));
  background: var(--dsw-alias-brand-primary, #3b82f6);
}
.da-subtitle {
  margin: 1px 0 0;
  font-size: 11.5px;
  color: var(--dsw-alias-label-secondary);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}
.da-header-actions { display: flex; align-items: center; gap: 6px; flex-wrap: wrap; }
.da-tab-title { display: inline-flex; align-items: center; gap: 5px; white-space: nowrap; }

/* Segmented controls */
.da-seg {
  display: flex;
  align-items: center;
  gap: 3px;
  padding: 3px;
  border-radius: 11px;
  background: var(--dsw-alias-bg-layer-2, var(--dsw-alias-card-fill));
  border: 1px solid var(--dsw-alias-border-l3);
}
.da-seg-main { margin-top: 12px; }
.da-seg-btn {
  flex: 1;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  gap: 6px;
  min-height: 28px;
  padding: 4px 10px;
  border: 0;
  border-radius: 8px;
  background: transparent;
  color: var(--dsw-alias-label-secondary);
  font-size: 12px;
  font-weight: 500;
  cursor: pointer;
  white-space: nowrap;
}
.da-seg-btn:hover { color: var(--dsw-alias-label-primary); }
.da-seg-btn[aria-selected=true] {
  background: var(--dsw-alias-bg-layer-1);
  color: var(--dsw-alias-label-primary);
  box-shadow: 0 1px 2px rgba(0, 0, 0, .08);
}
.da-seg-sm .da-seg-btn { min-height: 24px; padding: 2px 8px; font-size: 11.5px; border-radius: 7px; }

.da-pill-count {
  font-size: 10.5px;
  line-height: 1;
  padding: 2px 6px;
  border-radius: 99px;
  background: var(--dsw-alias-bg-layer-2);
  color: var(--dsw-alias-label-secondary);
}
.da-pill-warn {
  background: var(--dsw-alias-state-warn-tertiary, rgba(245,158,11,.15));
  color: var(--dsw-alias-state-warn-label, var(--dsw-alias-state-warn-primary));
}
.da-pill-brand {
  background: var(--dsw-alias-state-business-tertiary, rgba(59,130,246,.15));
  color: var(--dsw-alias-brand-primary, #3b82f6);
}
.da-pill-error {
  background: color-mix(in srgb, var(--dsw-alias-state-error-primary, #ef4444) 14%, transparent);
  color: var(--dsw-alias-state-error-primary, #ef4444);
}

/* Badges & semantic status */
.da-badge {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  padding: 2px 8px;
  border-radius: 99px;
  font-size: 11px;
  font-weight: 500;
  border: 1px solid var(--dsw-alias-border-l3);
  background: var(--dsw-alias-bg-layer-2);
  color: var(--dsw-alias-label-secondary);
  white-space: nowrap;
}
.da-badge[data-tone=success] {
  background: var(--dsw-alias-state-success-tertiary, rgba(16,185,129,.12));
  color: var(--dsw-alias-state-success-primary, #10b981);
  border-color: transparent;
}
.da-badge[data-tone=brand] {
  background: var(--dsw-alias-state-business-tertiary, rgba(59,130,246,.14));
  color: var(--dsw-alias-brand-primary, #3b82f6);
  border-color: transparent;
}
.da-badge[data-tone=warn] {
  background: var(--dsw-alias-state-warn-tertiary, rgba(245,158,11,.14));
  color: var(--dsw-alias-state-warn-primary, var(--dsw-alias-state-warn-label, #d97706));
  border-color: color-mix(in srgb, var(--dsw-alias-state-warn-primary, #f59e0b) 26%, transparent);
}
.da-badge[data-tone=error] {
  background: color-mix(in srgb, var(--dsw-alias-state-error-primary, #ef4444) 13%, transparent);
  color: var(--dsw-alias-state-error-primary, #ef4444);
  border-color: color-mix(in srgb, var(--dsw-alias-state-error-primary, #ef4444) 30%, transparent);
}
.da-badge[data-tone=muted] {
  color: var(--dsw-alias-label-tertiary);
}

/* Switch */
.da-switch-wrap {
  display: inline-flex;
  align-items: center;
  gap: 7px;
  font-size: 12px;
  color: var(--dsw-alias-label-secondary);
  cursor: pointer;
}
.da-switch {
  position: relative;
  width: 32px;
  height: 18px;
  padding: 0;
  border: 1px solid var(--dsw-alias-border-l3);
  border-radius: 99px;
  background: var(--dsw-alias-bg-layer-2);
  cursor: pointer;
  flex: none;
  transition: background .15s ease, border-color .15s ease;
}
.da-switch::after {
  content: '';
  position: absolute;
  top: 2px;
  left: 2px;
  width: 12px;
  height: 12px;
  border-radius: 99px;
  background: var(--dsw-alias-label-secondary);
  transition: transform .15s ease, background .15s ease;
}
.da-switch[aria-checked=true] {
  background: var(--dsw-alias-state-warn-primary, var(--dsw-alias-brand-primary));
  border-color: transparent;
}
.da-switch[aria-checked=true]::after {
  transform: translateX(14px);
  background: var(--dsw-alias-label-on-color, #fff);
}

/* Inputs & Selects */
.da-input, .da-select {
  min-height: 30px;
  padding: 4px 10px;
  border: 1px solid var(--dsw-alias-border-l3);
  border-radius: 8px;
  background: var(--dsw-alias-bg-layer-1);
  color: var(--dsw-alias-label-primary);
  font-size: 12px;
}
.da-input { width: 100%; }
.da-select { max-width: 100%; }

/* Cards & Sections */
.da-stack { display: flex; flex-direction: column; gap: 12px; margin-top: 12px; }
.da-section {
  border: 1px solid var(--dsw-alias-border-l3);
  border-radius: 13px;
  background: var(--dsw-alias-card-fill, var(--dsw-alias-bg-layer-2));
  padding: 12px;
}
.da-section-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: 6px 8px;
  margin-bottom: 10px;
}
.da-section-title {
  display: flex;
  align-items: center;
  gap: 7px;
  margin: 0;
  font-size: 13px;
  font-weight: 600;
  white-space: nowrap;
  flex-shrink: 0;
}
.da-grid { display: grid; gap: 10px; grid-template-columns: minmax(0, 1fr); }
.da-card {
  min-width: 0;
  border: 1px solid var(--dsw-alias-border-l3);
  border-radius: 11px;
  background: var(--dsw-alias-bg-layer-1);
  padding: 11px;
}
.da-card:hover {
  border-color: var(--dsw-alias-border-l2, var(--dsw-alias-border-l3));
}
.da-card-head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 8px;
}
.da-card-title { font-weight: 600; font-size: 13px; min-width: 0; overflow-wrap: anywhere; }
.da-meta-row {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px 10px;
  margin-top: 5px;
  font-size: 11.5px;
  color: var(--dsw-alias-label-secondary);
}
.da-mono {
  font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
  font-size: 11px;
  overflow-wrap: anywhere;
}
.da-muted { color: var(--dsw-alias-label-secondary); }
.da-panel .da-summary {
  padding: 0;
  background: transparent;
  border: 0;
  width: 100%;
  text-align: left;
  overflow-wrap: anywhere;
  cursor: pointer;
  margin: 8px 0 0;
  font-size: 12px;
  color: var(--dsw-alias-label-primary);
  display: -webkit-box;
  -webkit-line-clamp: 3;
  -webkit-box-orient: vertical;
  overflow: hidden;
}
.da-summary.da-expanded { -webkit-line-clamp: unset; white-space: pre-wrap; }
.da-actions { display: flex; align-items: center; flex-wrap: wrap; gap: 6px; margin-top: 10px; }

/* Banners & Context bar */
.da-banner {
  display: flex;
  align-items: flex-start;
  gap: 8px;
  padding: 9px 11px;
  border-radius: 10px;
  font-size: 12px;
  border: 1px solid var(--dsw-alias-border-l3);
  background: var(--dsw-alias-bg-layer-2);
}
.da-banner-info {
  background: var(--dsw-alias-state-business-tertiary, rgba(59,130,246,.08));
  border-color: transparent;
  color: var(--dsw-alias-label-primary);
}
.da-banner-warn {
  background: color-mix(in srgb, var(--dsw-alias-state-warn-primary, #f59e0b) 12%, transparent);
  border-color: color-mix(in srgb, var(--dsw-alias-state-warn-primary, #f59e0b) 28%, transparent);
  color: var(--dsw-alias-state-warn-primary, var(--dsw-alias-label-primary));
}
.da-banner-error {
  background: color-mix(in srgb, var(--dsw-alias-state-error-primary, #ef4444) 12%, transparent);
  border-color: color-mix(in srgb, var(--dsw-alias-state-error-primary, #ef4444) 30%, transparent);
  color: var(--dsw-alias-state-error-primary, var(--dsw-alias-label-primary));
}
.da-log-head { display: flex; flex-direction: column; gap: 6px; margin-bottom: 6px; }
.da-log-head-top { display: flex; align-items: center; justify-content: space-between; gap: 8px; }
.da-log-title { display: flex; align-items: center; gap: 6px; min-width: 0; font-size: 13px; font-weight: 600; }
.da-log-id { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; max-width: 200px; }
.da-log-actions { display: flex; align-items: center; flex-wrap: wrap; gap: 6px; }
.da-context-bar {
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding: 10px 12px;
  border-radius: 11px;
  border: 1px solid var(--dsw-alias-border-l3);
  background: var(--dsw-alias-card-fill, var(--dsw-alias-bg-layer-2));
}
.da-context-top {
  display: flex;
  align-items: center;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: 8px;
}
.da-candidate {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 8px 14px;
  padding-top: 8px;
  border-top: 1px dashed var(--dsw-alias-border-l3);
  font-size: 11.5px;
  color: var(--dsw-alias-label-secondary);
}
.da-candidate code { color: var(--dsw-alias-label-primary); }

/* Workflow Stepper */
.da-stepper {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
  margin-top: 9px;
}
.da-step {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  padding: 4px 8px;
  border-radius: 8px;
  font-size: 11.5px;
  border: 1px solid var(--dsw-alias-border-l3);
  background: var(--dsw-alias-bg-layer-2);
  color: var(--dsw-alias-label-secondary);
}
.da-step[data-status=done] {
  border-color: transparent;
  background: var(--dsw-alias-state-success-tertiary, rgba(16,185,129,.12));
  color: var(--dsw-alias-state-success-primary, #10b981);
}
.da-step[data-status=in_progress] {
  border-color: var(--dsw-alias-brand-primary, #3b82f6);
  background: var(--dsw-alias-state-business-tertiary, rgba(59,130,246,.12));
  color: var(--dsw-alias-label-primary);
  font-weight: 500;
}
.da-step[data-status=waiting_user] {
  border-color: var(--dsw-alias-state-warn-primary, #f59e0b);
  background: var(--dsw-alias-state-warn-tertiary, rgba(245,158,11,.14));
  color: var(--dsw-alias-state-warn-label, var(--dsw-alias-label-primary));
  font-weight: 500;
}
.da-step[data-status=skipped] {
  opacity: .55;
  text-decoration: line-through;
}

/* Logs Drawer */
.da-log-box {
  border: 1px solid var(--dsw-alias-border-l3);
  border-radius: 11px;
  background: var(--dsw-alias-bg-layer-1);
  padding: 11px;
}
.da-log-pre {
  margin: 8px 0 0;
  padding: 10px;
  border-radius: 8px;
  background: var(--dsw-alias-markdown-code-block, var(--dsw-alias-bg-layer-2));
  border: 1px solid var(--dsw-alias-border-l3);
  font: 11.5px/1.5 ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  max-height: 300px;
  overflow: auto;
}

/* Empty & Chips */
.da-empty {
  padding: 24px 12px;
  text-align: center;
  color: var(--dsw-alias-label-tertiary);
  border: 1px dashed var(--dsw-alias-border-l3);
  border-radius: 11px;
  font-size: 12px;
}
.da-chips { display: flex; flex-wrap: wrap; gap: 5px; margin-top: 7px; }
.da-chip {
  font-size: 11px;
  padding: 2px 7px;
  border-radius: 6px;
  background: var(--dsw-alias-bg-layer-2);
  border: 1px solid var(--dsw-alias-border-l3);
  color: var(--dsw-alias-label-secondary);
}
.da-kv-grid {
  display: grid;
  grid-template-columns: auto minmax(0, 1fr);
  gap: 6px 12px;
  font-size: 12px;
  align-items: center;
}
.da-kv-label { color: var(--dsw-alias-label-secondary); white-space: nowrap; }

/* Modal overlay */
.da-modal-root {
  position: fixed;
  inset: 0;
  z-index: 2100;
  display: flex;
  align-items: center;
  justify-content: center;
  padding: 16px;
  background: var(--dsw-alias-bg-mask-1, rgba(0, 0, 0, .48));
  color: var(--dsw-alias-label-primary);
  font: inherit;
  font-size: 13px;
}
.da-modal {
  width: min(680px, 100%);
  max-height: min(84vh, 660px);
  display: flex;
  flex-direction: column;
  border-radius: 16px;
  border: 1px solid var(--dsw-alias-border-l2, var(--dsw-alias-border-l3));
  background: var(--dsw-alias-bg-overlay, var(--dsw-alias-bg-layer-1));
  box-shadow: 0 20px 50px rgba(0, 0, 0, .28);
  overflow: hidden;
}
.da-modal-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  padding: 14px 16px;
  border-bottom: 1px solid var(--dsw-alias-border-l3);
}
.da-modal-head h3 { margin: 0; font-size: 15px; font-weight: 600; }
.da-modal-body {
  flex: 1;
  min-height: 0;
  overflow: auto;
  padding: 14px 16px;
  display: flex;
  flex-direction: column;
  gap: 12px;
}
.da-modal-foot {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  padding: 12px 16px;
  border-top: 1px solid var(--dsw-alias-border-l3);
  background: var(--dsw-alias-bg-layer-2);
}
.da-crumbs {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 3px;
  padding: 6px 8px;
  border-radius: 8px;
  background: var(--dsw-alias-bg-layer-2);
  border: 1px solid var(--dsw-alias-border-l3);
  font-size: 12px;
}
.da-crumb-btn {
  border: 0;
  background: transparent;
  padding: 2px 6px;
  border-radius: 5px;
  cursor: pointer;
  color: var(--dsw-alias-label-secondary);
}
.da-crumb-btn:hover { background: var(--dsw-alias-interactive-bg-hover); color: var(--dsw-alias-label-primary); }
.da-crumb-btn[data-active=true] { color: var(--dsw-alias-label-primary); font-weight: 600; }
.da-dir-list {
  display: flex;
  flex-direction: column;
  gap: 4px;
  max-height: 290px;
  overflow: auto;
  border: 1px solid var(--dsw-alias-border-l3);
  border-radius: 10px;
  padding: 6px;
  background: var(--dsw-alias-bg-layer-1);
}
.da-dir-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  width: 100%;
  text-align: left;
  padding: 7px 9px;
  border: 1px solid transparent;
  border-radius: 8px;
  background: transparent;
  cursor: pointer;
}
.da-dir-row:hover { background: var(--dsw-alias-interactive-bg-hover); }
.da-dir-row[aria-selected=true] {
  background: var(--dsw-alias-state-business-tertiary, var(--dsw-alias-interactive-bg-active));
  border-color: var(--dsw-alias-border-selected, var(--dsw-alias-brand-primary));
}
.da-dir-name { display: flex; align-items: center; gap: 7px; min-width: 0; font-weight: 500; }
.da-dir-tags { display: flex; align-items: center; gap: 4px; flex-wrap: wrap; }
.da-check-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  padding: 9px 11px;
  border-radius: 10px;
  border: 1px solid var(--dsw-alias-border-l3);
  background: var(--dsw-alias-bg-layer-1);
}
.da-check-left { display: flex; align-items: center; gap: 9px; min-width: 0; }

/* Workflow progression & level history */
.da-workflow-body {
  display: flex;
  flex-direction: column;
  gap: 8px;
  margin-top: 10px;
}
.da-level-history-button {
  cursor: pointer;
}
.da-level-history-button:hover {
  border-color: var(--dsw-alias-border-l2, var(--dsw-alias-border-l3));
  color: var(--dsw-alias-label-primary);
}
.da-level-box {
  display: flex;
  flex-direction: column;
  gap: 4px;
  margin-top: 8px;
  padding: 8px 10px;
  border-radius: 9px;
  border: 1px solid color-mix(in srgb, var(--dsw-alias-brand-primary, #3b82f6) 24%, var(--dsw-alias-border-l3));
  background: var(--dsw-alias-state-business-tertiary, rgba(59, 130, 246, .08));
  color: var(--dsw-alias-label-primary);
  font-size: 12px;
}
.da-level-box strong { font-size: 11.5px; }
.da-stage-now {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding: 8px 10px;
  border-radius: 9px;
  border: 1px solid var(--dsw-alias-border-l3);
  background: var(--dsw-alias-bg-layer-2);
}
.da-stage-now[data-waiting=true] {
  border-color: color-mix(in srgb, var(--dsw-alias-state-warn-primary, #f59e0b) 35%, transparent);
  background: var(--dsw-alias-state-warn-tertiary, rgba(245, 158, 11, .12));
}
.da-stage-now-copy {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 4px;
  min-width: 0;
  font-size: 12px;
}
.da-stage-now-copy > span {
  font-size: 11px;
  color: var(--dsw-alias-label-secondary);
}
.da-progress-rail {
  display: grid;
  grid-auto-flow: column;
  grid-auto-columns: minmax(0, 1fr);
  gap: 5px;
}
.da-progress-step {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  height: 26px;
  min-width: 0;
  padding: 0 2px;
  border-radius: 7px;
  border: 1px solid var(--dsw-alias-border-l3);
  background: var(--dsw-alias-bg-layer-2);
  color: var(--dsw-alias-label-secondary);
  cursor: pointer;
  transition: border-color .15s ease, background .15s ease;
}
.da-progress-step[data-status=done] {
  border-color: transparent;
  background: var(--dsw-alias-state-success-tertiary, rgba(16, 185, 129, .14));
  color: var(--dsw-alias-state-success-primary, #10b981);
}
.da-progress-step[data-status=in_progress] {
  border-color: var(--dsw-alias-brand-primary, #3b82f6);
  background: var(--dsw-alias-state-business-tertiary, rgba(59, 130, 246, .14));
  color: var(--dsw-alias-brand-primary, #3b82f6);
}
.da-progress-step[data-status=waiting_user] {
  border-color: var(--dsw-alias-state-warn-primary, #f59e0b);
  background: var(--dsw-alias-state-warn-tertiary, rgba(245, 158, 11, .16));
  color: var(--dsw-alias-state-warn-primary, #d97706);
}
.da-progress-step[data-status=skipped] {
  opacity: .55;
  border-style: dashed;
}
.da-progress-step[data-status=pending] {
  color: var(--dsw-alias-label-tertiary);
}
.da-progress-step[aria-pressed=true] {
  outline: 1.5px solid var(--dsw-alias-brand-primary, var(--dsw-alias-label-primary));
  outline-offset: 1px;
}
.da-progress-step > span {
  white-space: nowrap;
  text-overflow: ellipsis;
  overflow: hidden;
  font-size: 11px;
  font-weight: 600;
}
.da-stage-detail {
  padding: 8px 10px;
  border-radius: 9px;
  border: 1px solid var(--dsw-alias-border-l3);
  background: var(--dsw-alias-bg-layer-2);
  font-size: 12px;
}
.da-stage-detail strong {
  display: block;
  font-size: 11.5px;
  color: var(--dsw-alias-label-primary);
}
.da-stage-detail p {
  margin: 3px 0 0;
  font-size: 11.5px;
  color: var(--dsw-alias-label-secondary);
  overflow-wrap: anywhere;
}

/* Uniform asset trigger bar */
.da-asset-row {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
}
.da-asset-btn {
  flex: 1 1 88px;
  justify-content: center;
}

/* Session reuse pill on TaskCard */
.da-session-pill {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  padding: 1px 7px;
  border-radius: 99px;
  font-size: 10.5px;
  font-weight: 500;
  font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
  border: 1px solid var(--dsw-alias-border-l3);
  background: var(--dsw-alias-bg-layer-2);
  color: var(--dsw-alias-label-secondary);
}
.da-session-pill[data-mode=new_clean] {
  border-color: color-mix(in srgb, var(--dsw-alias-state-warn-primary, #f59e0b) 32%, transparent);
  background: var(--dsw-alias-state-warn-tertiary, rgba(245, 158, 11, .12));
  color: var(--dsw-alias-state-warn-primary, #d97706);
}
/* 当前与总览共用派单明细，整行按钮支持键盘操作。 */
.da-panel .da-group-toggle, .da-panel .da-tree-session-head {
  width: 100%;
  min-width: 0;
  display: flex;
  align-items: center;
  gap: 6px;
  border: 0;
  padding: 4px 0;
  color: inherit;
  background: transparent;
  text-align: left;
  cursor: pointer;
}
.da-group-toggle .da-card-title, .da-tree-session-head strong { flex: 1; min-width: 0; }
.da-panel .da-tree-session-head { font-size: 11px; white-space: nowrap; }
.da-tree-session-head strong { font-size: 12px; overflow: hidden; text-overflow: ellipsis; }
.da-panel .da-tree-session-head:hover, .da-panel .da-group-toggle:hover { background: var(--dsw-alias-bg-layer-2); }
.da-tree-session-head .da-dot { flex: none; background: var(--dsw-alias-label-tertiary); }
.da-tree-session-head .da-dot[data-tone=success] { background: var(--dsw-alias-state-success-primary); }
.da-tree-session-head .da-dot[data-tone=brand] { background: var(--dsw-alias-brand-primary); }
.da-tree-session-head .da-dot[data-tone=warn] { background: var(--dsw-alias-state-warn-primary); }
.da-tree-session-head .da-dot[data-tone=error] { background: var(--dsw-alias-state-error-primary); }
.da-tree-ws {
  display: flex;
  flex-direction: column;
  gap: 6px;
  border: 1px solid var(--dsw-alias-border-l3);
  border-radius: 11px;
  background: var(--dsw-alias-bg-layer-1);
  padding: 8px 10px;
}
.da-tree-ws + .da-tree-ws { margin-top: 8px; }
.da-panel .da-tree-ws-toggle {
  width: 100%;
  min-width: 0;
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 4px 6px;
  padding: 2px 4px;
  border: 0;
  border-radius: 7px;
  background: transparent;
  color: inherit;
  text-align: left;
  cursor: pointer;
}
.da-panel .da-tree-ws-toggle:hover { background: var(--dsw-alias-bg-layer-2); }
.da-tree-ws-name { font-size: 13px; font-weight: 600; min-width: 0; overflow-wrap: anywhere; }
.da-tree-ws-meta { font-size: 11.5px; min-width: 0; }
.da-tree-ws-time { font-size: 11px; margin-left: auto; font-variant-numeric: tabular-nums; white-space: nowrap; }
.da-tree-ws-body { display: flex; flex-direction: column; gap: 6px; padding-top: 2px; }
.da-wf-none-bar { align-items: center; justify-content: space-between; flex-wrap: wrap; gap: 6px 8px; }
.da-wf-none-text { flex: 1 1 160px; min-width: 0; font-size: 12px; }
.da-tree-session {
  display: flex;
  flex-direction: column;
  gap: 4px;
  margin-top: 4px;
  padding-left: 8px;
  border-left: 2px solid var(--dsw-alias-border-l3);
}
.da-tree-wf {
  display: flex;
  flex-direction: column;
  gap: 4px;
  margin: 4px 0 0 6px;
  padding-left: 10px;
  border-left: 1.5px solid var(--dsw-alias-border-l3);
}
.da-panel .da-tree-wf-head {
  width: 100%;
  min-width: 0;
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 4px 6px;
  border: 0;
  border-radius: 7px;
  padding: 4px 6px;
  color: inherit;
  background: var(--dsw-alias-bg-layer-2);
  text-align: left;
  cursor: pointer;
  font-size: 11.5px;
}
.da-panel .da-tree-wf-head:hover {
  background: var(--dsw-alias-interactive-bg-hover);
}
.da-tree-wf-head strong {
  min-width: 0;
  font-size: 12px;
  overflow-wrap: anywhere;
}
.da-tree-wf-label {
  display: flex;
  align-items: center;
  gap: 6px;
  padding: 2px 4px;
  font-size: 11px;
}
.da-tree-wf-empty {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 4px 6px;
  margin: 2px 0 0 6px;
  padding: 4px 8px;
  border-left: 1px dashed var(--dsw-alias-border-l3);
  font-size: 11px;
  color: var(--dsw-alias-label-secondary);
}
.da-tree-node-tag {
  flex: none;
  font-size: 10px;
  line-height: 1.2;
  padding: 1px 5px;
  border-radius: 5px;
  border: 1px solid var(--dsw-alias-border-l3);
  background: var(--dsw-alias-bg-layer-2);
  color: var(--dsw-alias-label-secondary);
}
.da-tree-agent, .da-history { margin: 4px 0 0 6px; padding-left: 10px; border-left: 1px solid var(--dsw-alias-border-l3); }
.da-task-detail { padding: 9px 0; min-width: 0; }
.da-task-detail + .da-task-detail { border-top: 1px solid var(--dsw-alias-border-l3); }
.da-meta-row { overflow-wrap: anywhere; }
.da-grid-2 { align-items: start; }
.da-log-time {
  font-size: 11px;
  color: var(--dsw-alias-label-secondary);
  overflow-wrap: anywhere;
}

/* 编队与时序。颜色仅作辅助，状态与结论始终分开。 */
.da-formation {
  --line: var(--dsw-alias-border-l3);
  --ink: var(--dsw-alias-label-secondary);
  --accent: var(--dsw-alias-brand-primary, #517be6);
  --tone: var(--accent);
  display: grid; gap: 10px; grid-template-columns: minmax(0, 1fr);
}
.da-formation [data-tone=success] { --tone: var(--dsw-alias-state-success-primary, #119677); }
.da-formation [data-tone=error] { --tone: var(--dsw-alias-state-error-primary, #c94c42); }
.da-formation [data-tone=warn] { --tone: var(--dsw-alias-state-warning-primary, #c58015); }
.da-formation [data-tone=muted] { --tone: var(--ink); }
.da-line { display: flex; align-items: center; gap: 4px 8px; flex-wrap: wrap; min-width: 0; overflow-wrap: anywhere; }
.da-line .da-muted { font-size: 11.5px; }
.da-line .da-input { margin-inline-start: auto; min-width: 0; max-width: 100%; width: min(240px, 100%); flex: 1 1 134px; }
.da-formation button:focus-visible { outline: 2px solid var(--accent); outline-offset: 1px; }
.da-formation .da-member, .da-formation .da-entry, .da-formation .da-lane-name {
  display: grid; text-align: start; background: transparent; min-width: 0; cursor: pointer;
  padding: 7px 9px; color: inherit; border-radius: 7px; border: 1px solid var(--line);
  gap: 4px; font-size: 12px; overflow-wrap: anywhere; position: relative;
}
.da-member:hover, .da-entry:hover, .da-lane-name:hover { background: var(--dsw-alias-interactive-bg-hover); }
.da-formation .da-entry { border-inline-start: 3px solid var(--tone); }
.da-formation .da-member { border-top: 2px solid var(--tone); }
.da-member[aria-pressed=true], .da-entry[aria-pressed=true], .da-lane[data-selected=true] {
  background: color-mix(in srgb, var(--accent) 8%, transparent); border-color: var(--accent);
}
.da-member[data-selected=true] { box-shadow: 0 0 0 1px var(--tone); }
.da-branches { margin: 10px auto 0; max-height: 340px; overflow-y: auto; padding: 2px; }
.da-formation .da-root { display: block; width: fit-content; margin: auto; max-width: 90%; text-align: center; }
.da-root::after, .da-member:not(.da-root)::before {
  content: ""; position: absolute; display: block; width: 1px; height: 12px; background: var(--line); left: 50%; bottom: -13px;
}
.da-member:not(.da-root)::before { bottom: auto; top: -15px; height: 14px; }
.da-leaves {
  display: grid; grid-template-columns: repeat(auto-fit, minmax(min(152px, 100%), 1fr)); gap: 14px 9px;
  margin-top: 12px; padding-top: 13px; border-top: 1px solid var(--line);
}
.da-formation .da-hint { display: block; color: var(--ink); font-size: 11.5px; overflow-wrap: anywhere; }
.da-lanes-body { margin-top: 10px; max-height: 340px; overflow: auto; }
.da-lane { display: grid; grid-template-columns: min(37%, 134px) minmax(0, 1fr); align-items: stretch; border-top: 1px solid var(--line); padding-right: 6px; }
.da-formation .da-lane-name { border: 0; padding: 6px 4px; gap: 0; font-weight: 500; }
.da-track { position: relative; background: repeating-linear-gradient(to right, var(--line) 0px 1px, transparent 1px 25%); }
.da-track::before { content: ""; position: absolute; top: 50%; width: 100%; border-top: 1px solid var(--line); }
.da-formation .da-span {
  position: absolute; border: 1px solid var(--tone); background: color-mix(in srgb, var(--tone) 48%, var(--dsw-alias-bg-layer-1));
  height: 12px; min-width: 8px; top: calc(50% - 6px); padding: 0; border-radius: 4px; cursor: pointer;
}
.da-span[data-terminal=false] { border-style: dashed; }
.da-span[aria-pressed=true], .da-span:hover { outline: 2px solid var(--tone); outline-offset: 2px; z-index: 1; }
.da-inbox-grid { display: grid; gap: 12px; grid-template-columns: minmax(0, 1fr); margin-top: 10px; }
.da-feed { display: flex; flex-direction: column; gap: 5px; max-height: 238px; overflow: auto; padding: 2px; }
.da-entry time { font-size: 11px; font-variant-numeric: tabular-nums; color: var(--ink); }
.da-entry .da-clip { display: -webkit-box; -webkit-box-orient: vertical; -webkit-line-clamp: 2; overflow: hidden; }
.da-inquiry { min-width: 0; }
.da-inquiry pre, .da-decision pre {
  font: inherit; line-height: 1.65; white-space: pre-wrap; max-height: 16rem; overflow: auto;
  overflow-wrap: anywhere; padding: 8px 10px; background: var(--dsw-alias-bg-layer-2); border-radius: 7px;
}
.da-inquiry .da-card, .da-catalog details, .da-inquiry details { margin-top: 8px; }
.da-refs, .da-catalog, .da-inquiry details { font-size: 12px; overflow-wrap: anywhere; }
.da-ref-list { max-height: 260px; overflow: auto; padding: 4px 0; }
.da-ref-list .da-actions { margin-top: 4px; }
.da-ref-list .da-btn { max-width: 100%; white-space: normal; text-align: start; }
.da-refs summary, .da-catalog summary, .da-inquiry summary { cursor: pointer; color: var(--dsw-alias-label-secondary); }
.da-decision { border-left: 3px solid var(--dsw-alias-state-warning-primary, #c58015); margin: 8px 0; padding: 6px 10px; }
.da-progress-step:is([data-status=running], [data-status=dispatching], [data-status=queued]) { color: var(--dsw-alias-brand-primary); }
.da-progress-step:is([data-status=waiting_triage], [data-status=blocked]) { color: var(--dsw-alias-state-warning-primary, #c58015); }
@container (min-width: 740px) {
  .da-formation { grid-template-columns: minmax(0, 1fr) minmax(0, 1fr); }
  .da-inbox { grid-column: 1 / -1; }
  .da-inbox-grid { grid-template-columns: minmax(0, 2fr) minmax(0, 3fr); }
  .da-feed { max-height: 510px; }
}
@container (min-width: 640px) {
  .da-grid-2 { grid-template-columns: repeat(2, minmax(0, 1fr)); }
}
@container (max-width: 440px) {
  .da-seg-btn { padding: 4px 6px; gap: 4px; font-size: 11.5px; }
  .da-header-actions { flex-wrap: wrap; }
  .da-actions { gap: 5px; }
  .da-asset-btn { flex: 1 1 76px; }
  .da-kv-grid { grid-template-columns: minmax(0, 1fr); }
}

/* 顶部默认模型预设下拉：独占一行、弹性占满可用宽度，单行省略，悬浮看完整名称 */
.da-header-top { display: flex; align-items: center; justify-content: space-between; gap: 8px; min-width: 0; }
.da-preset-wrap {
  display: flex;
  flex-direction: column;
  gap: 3px;
  width: 100%;
  min-width: 0;
}
.da-preset-label { font-size: 11px; color: var(--dsw-alias-label-tertiary); }
.da-preset-select {
  width: 100%;
  min-height: 28px;
  padding: 3px 8px;
  font-size: 12px;
  border-radius: 7px;
  background: var(--dsw-alias-bg-layer-2);
  max-width: none;
  min-width: 0;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

/* 计划表内嵌单步选模与思考档位 */
.da-plan-list {
  display: flex;
  flex-direction: column;
  gap: 7px;
}
.da-plan-row {
  display: flex;
  flex-direction: column;
  gap: 6px;
  padding: 8px 10px;
  border-radius: 9px;
  border: 1px solid var(--dsw-alias-border-l3);
  background: var(--dsw-alias-bg-layer-2);
  min-width: 0;
}
.da-plan-row[data-status=in_progress], .da-plan-row[data-status=running] {
  border-color: var(--dsw-alias-brand-primary, #3b82f6);
}
.da-plan-row[data-status=waiting_user], .da-plan-row[data-status=waiting_triage], .da-plan-row[data-status=blocked] {
  border-color: var(--dsw-alias-state-warn-primary, #f59e0b);
}
.da-plan-row-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  flex-wrap: wrap;
}
.da-plan-row-title {
  display: flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
  font-size: 12px;
}
.da-plan-controls {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px;
}
.da-plan-controls > .da-select {
  flex: 1 1 150px;
  min-width: 0;
}
.da-plan-controls > .da-plan-reasoning {
  flex: 0 1 112px;
}
.da-plan-extra {
  width: 100%;
  font-size: 11.5px;
}
.da-plan-extra summary {
  cursor: pointer;
  color: var(--dsw-alias-label-secondary);
  user-select: none;
}
.da-plan-extra-grid {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 6px;
  margin-top: 6px;
}
.da-stack-tight { display: flex; flex-direction: column; gap: 6px; }

/* 拍板决策卡交互区 */
.da-decision-controls {
  display: flex;
  flex-direction: column;
  gap: 6px;
  margin-top: 6px;
}

/* 总览主机已探测工具与模型池摘要（紧凑折叠行） */
.da-harness-list {
  display: flex;
  flex-direction: column;
  gap: 5px;
  margin-top: 8px;
  padding-top: 8px;
  border-top: 1px dashed var(--dsw-alias-border-l3);
}
.da-harness-row {
  border: 1px solid var(--dsw-alias-border-l3);
  border-radius: 8px;
  padding: 5px 8px;
  background: var(--dsw-alias-bg-layer-2);
}
.da-harness-row summary {
  display: flex;
  align-items: center;
  gap: 6px;
  flex-wrap: wrap;
  cursor: pointer;
  font-size: 11.5px;
  list-style: none;
}
.da-harness-row summary::-webkit-details-marker { display: none; }
.da-harness-row .da-chips { margin-top: 6px; }
.da-harness-row[data-ready=false] { border-style: dashed; }
.da-harness-default {
  margin-left: auto;
  min-width: 0;
  font-size: 11.5px;
  color: var(--dsw-alias-label-primary);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}
.da-track-hidden {
  position: absolute;
  left: 4px;
  top: 50%;
  transform: translateY(-50%);
  font-size: 11px;
  color: var(--dsw-alias-label-tertiary);
}

/* 设置页：模型优先、全下拉 */
.da-settings-section { display: flex; flex-direction: column; gap: 10px; }
.da-settings-section .da-section-head { flex-wrap: wrap; margin-bottom: 0; }
.da-settings-hint, .da-field-hint {
  margin: 0;
  white-space: normal;
  overflow: visible;
  text-overflow: clip;
}
.da-field-hint-error { color: var(--dsw-alias-state-error-primary, #ef4444); }
.da-settings-bar { display: flex; align-items: center; justify-content: space-between; gap: 6px 8px; flex-wrap: wrap; }
.da-settings-bar .da-actions { margin-top: 0; }
.da-settings-rev { font-size: 11px; }
.da-settings-rev-dirty { color: var(--dsw-alias-state-warn-label, var(--dsw-alias-state-warn-primary, #d97706)); }
/* 预设下拉独占一行（单行省略），新建 / 删除按钮在下一行右侧 */
.da-settings-toolbar { display: flex; flex-direction: column; gap: 6px; min-width: 0; }
.da-settings-toolbar .da-select { width: 100%; max-width: none; min-width: 0; text-overflow: ellipsis; }
.da-settings-toolbar-btns { display: flex; justify-content: flex-end; gap: 6px; }
/* 岗位槽位卡片：首行岗位名 + 载体标签 + 「覆盖工具」开关；次行「具体模型 / 思考档位」两列，常规与窄栏下都不换行挤压 */
.da-slot-card {
  display: flex; flex-direction: column; gap: 6px; min-width: 0;
  padding: 8px 10px; border: 1px solid var(--dsw-alias-border-l3); border-radius: 9px;
  background: var(--dsw-alias-bg-layer-1);
}
.da-slot-card + .da-slot-card { margin-top: 6px; }
.da-slot-head { display: flex; align-items: center; gap: 6px; min-width: 0; flex-wrap: wrap; }
.da-slot-title { min-width: 0; font-size: 12.5px; font-weight: 600; color: var(--dsw-alias-label-primary); overflow-wrap: anywhere; }
.da-route-tag {
  display: inline-flex; align-items: center; gap: 4px; min-width: 0; max-width: 100%;
  padding: 1px 8px; border-radius: 999px; border: 1px solid var(--dsw-alias-border-l3);
  background: var(--dsw-alias-bg-layer-2); color: var(--dsw-alias-label-secondary);
  font: 11px/16px ui-monospace, SFMono-Regular, Menlo, monospace;
  overflow: hidden; text-overflow: ellipsis; white-space: nowrap;
}
.da-route-tag[data-warn=true] { color: var(--dsw-alias-state-warn-primary); border-color: var(--dsw-alias-state-warn-primary); }
.da-route-surface { color: var(--dsw-alias-label-tertiary); }
.da-slot-toggle { margin-left: auto; flex: none; }
.da-slot-toggle[aria-expanded=true] { color: var(--dsw-alias-label-primary); border-color: var(--dsw-alias-brand-primary); }
.da-slot-main {
  display: grid; grid-template-columns: minmax(0, 1.6fr) minmax(92px, .8fr);
  gap: 6px; align-items: start; min-width: 0;
}
.da-slot-main .da-select { width: 100%; min-width: 0; min-height: 28px; padding: 3px 8px; font-size: 12px; }
.da-slot-override { display: grid; grid-template-columns: minmax(0, 1fr); gap: 3px; flex-basis: 100%; min-width: 0; }
.da-slot-override .da-select { width: 100%; min-width: 0; }
.da-slot-hint { font-size: 11px; color: var(--dsw-alias-state-warn-primary); overflow-wrap: anywhere; }
.da-seg-sm .da-seg-btn[aria-pressed=true] {
  background: var(--dsw-alias-bg-layer-1);
  color: var(--dsw-alias-label-primary);
  box-shadow: 0 1px 2px rgba(0, 0, 0, .08);
}
.da-kv-stack { display: flex; flex-direction: column; gap: 8px; }
/* 标签列须容下最长标签「屏蔽原生能力（逗号分隔）」（约 156px），否则 nowrap 的标签会被右侧输入框盖住。 */
.da-kv-row { display: grid; grid-template-columns: minmax(112px, 158px) minmax(0, 1fr); gap: 6px; align-items: center; min-width: 0; }
.da-kv-row-stacked { align-items: start; }
.da-kv-row-stacked .da-kv-label { padding-top: 7px; }
.da-kv-control { display: flex; flex-direction: column; gap: 4px; min-width: 0; }
.da-readonly { padding: 6px 0; }
.da-cron-row { display: flex; flex-direction: column; gap: 6px; }
.da-quick-picks { display: flex; flex-wrap: wrap; gap: 5px; }
.da-quick-picks .da-btn[aria-pressed=true] {
  border-color: var(--dsw-alias-brand-primary, var(--dsw-alias-label-secondary));
  color: var(--dsw-alias-label-primary);
}
.da-maintenance { display: inline-flex; flex-wrap: wrap; gap: 6px; margin-left: auto; }
.da-role-head { display: flex; align-items: center; flex-wrap: wrap; gap: 4px 8px; }
.da-role-fields { display: flex; flex-direction: column; gap: 4px; }
.da-role-card + .da-banner { margin-top: 0; }
.da-decision-aux { margin-left: auto; }
/* 排班方式 / 隔离级别：可选卡片，选中态用品牌色描边 + 底色 + 单选标记，未选中保持普通边框 */
.da-mode-choice { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 8px; }
.da-mode-card, .da-choice-card {
  display: flex; flex-direction: column; gap: 3px; align-items: flex-start; min-width: 0;
  padding: 9px 12px; text-align: left; cursor: pointer; font: inherit;
  border: 1px solid var(--dsw-alias-border-l3); border-radius: 10px;
  background: var(--dsw-alias-bg-layer-1); color: var(--dsw-alias-label-secondary);
}
.da-mode-card { position: relative; padding-left: 34px; }
.da-mode-card:hover:not(:disabled), .da-choice-card:hover:not(:disabled) {
  border-color: var(--dsw-alias-label-tertiary); color: var(--dsw-alias-label-primary);
}
.da-mode-card[aria-pressed=true], .da-choice-card[aria-checked=true] {
  border-color: var(--dsw-alias-brand-primary); color: var(--dsw-alias-label-primary);
  background: var(--dsw-alias-state-business-tertiary);
  box-shadow: inset 0 0 0 1px var(--dsw-alias-brand-primary);
}
.da-mode-card:disabled, .da-choice-card:disabled { cursor: not-allowed; opacity: .6; }
.da-mode-radio {
  position: absolute; left: 12px; top: 12px; width: 14px; height: 14px; box-sizing: border-box; border-radius: 50%;
  border: 1.5px solid var(--dsw-alias-border-l3); background: var(--dsw-alias-bg-layer-2);
}
.da-mode-card[aria-pressed=true] .da-mode-radio {
  border-color: var(--dsw-alias-brand-primary); background: var(--dsw-alias-brand-primary);
  box-shadow: inset 0 0 0 3px var(--dsw-alias-bg-layer-1);
}
.da-mode-title, .da-choice-title { font-size: 12.5px; font-weight: 600; color: var(--dsw-alias-label-primary); }
.da-mode-hint, .da-choice-hint { font-size: 11.5px; line-height: 1.45; color: var(--dsw-alias-label-tertiary); overflow-wrap: anywhere; }
.da-choice-cards { display: grid; grid-template-columns: repeat(3, minmax(0, 1fr)); gap: 8px; }

/* 勾选式多选标签 */
.da-switch-row { display: flex; align-items: center; gap: 8px; flex-wrap: wrap; cursor: pointer; }
.da-switch-row input { width: 15px; height: 15px; margin: 0; accent-color: var(--dsw-alias-brand-primary); }
.da-switch-label { font-size: 12px; font-weight: 600; color: var(--dsw-alias-label-primary); }
/* 下拉多选：触发器显示已选清单，下拉层是带勾选框的选项列表；面板是滚动容器，下方空间不足时向上展开 */
.da-ms-field { display: flex; flex-direction: column; gap: 4px; min-width: 0; }
.da-ms { position: relative; min-width: 0; }
.da-ms-trigger {
  display: flex; align-items: center; gap: 6px; width: 100%; min-height: 30px; padding: 4px 10px;
  border: 1px solid var(--dsw-alias-border-l3); border-radius: 8px;
  background: var(--dsw-alias-bg-layer-1); color: var(--dsw-alias-label-primary);
  font: inherit; font-size: 12px; text-align: left; cursor: pointer;
}
.da-ms-trigger:hover:not(:disabled), .da-ms-trigger[aria-expanded=true] { border-color: var(--dsw-alias-brand-primary); }
.da-ms-trigger:disabled { cursor: not-allowed; opacity: .55; }
.da-ms-trigger .da-svg { color: var(--dsw-alias-label-tertiary); transition: transform .12s; }
.da-ms-trigger[aria-expanded=true] .da-svg { transform: rotate(180deg); }
.da-ms-text { flex: 1; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.da-ms-menu {
  position: absolute; left: 0; right: 0; top: calc(100% + 4px); z-index: 30;
  max-height: min(220px, 40vh); overflow: auto; padding: 4px;
  border: 1px solid var(--dsw-alias-border-l3); border-radius: 10px;
  background: var(--dsw-alias-bg-overlay, var(--dsw-alias-bg-layer-2));
  box-shadow: 0 10px 28px rgba(0, 0, 0, .32);
  display: flex; flex-direction: column; gap: 2px;
}
.da-ms-up { top: auto; bottom: calc(100% + 4px); }
.da-ms-option {
  display: flex; align-items: center; gap: 8px; min-height: 28px; padding: 5px 8px;
  border: 0; border-radius: 7px; background: transparent; color: var(--dsw-alias-label-secondary);
  font: inherit; font-size: 12px; text-align: left; cursor: pointer;
}
.da-ms-option:hover { background: var(--dsw-alias-interactive-bg-hover); color: var(--dsw-alias-label-primary); }
.da-ms-option[aria-selected=true] { color: var(--dsw-alias-label-primary); font-weight: 600; }
.da-ms-check {
  flex: none; width: 14px; height: 14px; display: inline-flex; align-items: center; justify-content: center;
  border: 1px solid var(--dsw-alias-border-l3); border-radius: 4px; background: var(--dsw-alias-bg-layer-1);
}
.da-ms-option[aria-selected=true] .da-ms-check {
  border-color: var(--dsw-alias-brand-primary); background: var(--dsw-alias-brand-primary);
  color: var(--dsw-alias-label-on-color, #fff);
}
.da-ms-option-label { flex: 1; min-width: 0; overflow-wrap: anywhere; }
.da-ms-missing { flex: none; color: var(--dsw-alias-state-warn-primary); font-size: 10.5px; font-weight: 400; }

/* 模型载体路由：三列家族路由表（模型族 / CLI 首选 / 桌面端首选） */
.da-routing-row {
  display: grid; grid-template-columns: minmax(72px, .7fr) minmax(0, 1.15fr) minmax(0, 1.15fr);
  gap: 6px; align-items: center; min-width: 0;
}
.da-routing-row .da-select { width: 100%; min-width: 0; text-overflow: ellipsis; }
.da-routing-head { color: var(--dsw-alias-label-tertiary); font-size: 11px; }
.da-routing-family-name { min-width: 0; font-size: 12px; color: var(--dsw-alias-label-secondary); overflow-wrap: anywhere; }

@container (max-width: 640px) {
  .da-choice-cards { grid-template-columns: 1fr; }
}
/* 极窄面板（面板宽 < 400px）：岗位卡片两个主控件折为单列堆叠、路由表家族名独占一行，不出现挤压或单字折行。
   容器查询量的是 .da-panel 的内容盒，比面板宽少左右内边距 28px，所以断点写 371px；约 420px 的窄侧栏仍是两列 / 三列。 */
@container (max-width: 371px) {
  .da-slot-main { grid-template-columns: minmax(0, 1fr); }
  .da-routing-row { grid-template-columns: minmax(0, 1fr) minmax(0, 1fr); }
  .da-routing-row > .da-routing-family-name { grid-column: 1 / -1; }
}
@container (max-width: 440px) {
  .da-maintenance { margin-left: 0; }
  .da-mode-choice { grid-template-columns: 1fr; }
  .da-kv-row { grid-template-columns: minmax(84px, 112px) minmax(0, 1fr); }
  .da-kv-label { white-space: normal; overflow-wrap: anywhere; }
}

/* 设置页：模型优先、全下拉 */
.da-settings-card {
  display: flex;
  flex-direction: column;
  gap: 8px;
}
.da-settings-row {
  display: grid;
  grid-template-columns: minmax(76px, 96px) minmax(0, 1fr) minmax(74px, 96px);
  gap: 6px;
  align-items: center;
}
.da-settings-row-2 {
  display: grid;
  grid-template-columns: minmax(70px, 88px) minmax(0, 1fr) minmax(0, 1fr);
  gap: 6px;
  align-items: center;
}
.da-role-card {
  border: 1px solid var(--dsw-alias-border-l3);
  border-radius: 9px;
  padding: 8px 10px;
  background: var(--dsw-alias-bg-layer-2);
  display: flex;
  flex-direction: column;
  gap: 6px;
}
.da-role-card + .da-role-card { margin-top: 6px; }
/* 阶段行里的「查看完整报告」按钮：跟在状态徽标后面，窄面板下允许换行 */
.da-report-btn { flex: none; }
/* 按需挂载 MCP 维护卡片：条目一行名称 + 传输方式 + 命令/URL，编辑表单用虚线框与列表区分 */
.da-mcp-row { display: flex; flex-direction: column; gap: 2px; padding: 6px 8px; border: 1px solid var(--dsw-alias-border-l3); border-radius: 8px; background: var(--dsw-alias-bg-layer-1); }
.da-mcp-row-head { display: flex; align-items: center; justify-content: space-between; gap: 8px; min-width: 0; }
.da-mcp-row-title { display: flex; align-items: center; flex-wrap: wrap; gap: 6px; min-width: 0; }
.da-mcp-row-summary { font-size: 11px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.da-mcp-empty { padding: 12px; }
.da-mcp-form { padding: 8px 10px; border: 1px dashed var(--dsw-alias-border-l3); border-radius: 8px; }
.da-textarea { min-height: 58px; resize: vertical; line-height: 1.4; font-size: 11.5px; }
/* 角色卡默认折叠成一行摘要，点开才显示只读开关 / 隔离卡片 / 多选下拉 */
.da-role-summary {
  display: flex; align-items: center; flex-wrap: wrap; gap: 4px 8px; min-width: 0;
  cursor: pointer; list-style: none; color: var(--dsw-alias-label-primary);
}
.da-role-summary::-webkit-details-marker { display: none; }
.da-role-summary::before { content: '▸'; flex: none; color: var(--dsw-alias-label-tertiary); font-size: 11px; }
.da-role-card[open] > .da-role-summary::before { content: '▾'; }
.da-role-summary:focus-visible { outline: 2px solid var(--dsw-alias-brand-primary); outline-offset: 2px; border-radius: 4px; }
.da-role-summary-counts { font-size: 11px; overflow-wrap: anywhere; }
.da-role-body {
  display: flex; flex-direction: column; gap: 6px; min-width: 0;
  margin-top: 4px; padding-top: 8px; border-top: 1px dashed var(--dsw-alias-border-l3);
}

/* ---------- 工作流可见性：模板 × 预设 预览、最近工作流、跨项目工作流 ---------- */
.da-wf-preview { display: flex; flex-direction: column; gap: 6px; min-width: 0; }
.da-wf-preview-meta { font-size: 11px; }
.da-wf-stages { margin: 0; padding: 0; list-style: none; display: flex; flex-direction: column; gap: 4px; }
.da-wf-stage {
  display: flex; flex-wrap: wrap; align-items: center; gap: 4px 8px; min-width: 0;
  padding: 5px 8px; border-radius: 7px; border: 1px solid var(--dsw-alias-border-l3);
  background: var(--dsw-alias-bg-layer-1); font-size: 12px;
}
.da-wf-stage[data-kind=gate] { border-style: dashed; color: var(--dsw-alias-label-secondary); }
.da-wf-stage[data-kind=warn] { border-color: var(--dsw-alias-state-warn-primary); }
.da-wf-stage-name { flex: none; font-weight: 600; color: var(--dsw-alias-label-primary); }
.da-wf-stage-binding {
  display: inline-flex; flex-wrap: wrap; align-items: center; gap: 2px 5px; min-width: 0;
  color: var(--dsw-alias-label-secondary);
}
.da-wf-stage-binding > span + span::before { content: '·'; margin-right: 5px; color: var(--dsw-alias-label-tertiary); }
.da-wf-host {
  display: inline-flex;
  align-items: center;
  padding: 1px 6px;
  border-radius: 5px;
  border: 1px solid var(--dsw-alias-border-l3);
  background: var(--dsw-alias-bg-layer-2);
  color: var(--dsw-alias-label-secondary);
  font-size: 11px;
  font-weight: 500;
}
.da-wf-model { color: var(--dsw-alias-label-primary); font-weight: 600; overflow-wrap: anywhere; }
.da-wf-model[data-empty=true] { color: var(--dsw-alias-state-warn-primary); font-weight: 400; }
.da-wf-reasoning { font-family: ui-monospace, SFMono-Regular, Menlo, monospace; font-size: 11px; }
.da-wf-harness { font-family: ui-monospace, SFMono-Regular, Menlo, monospace; font-size: 11px; overflow-wrap: anywhere; }
.da-wf-flags { display: inline-flex; flex-wrap: wrap; gap: 4px; min-width: 0; }
.da-wf-note { flex-basis: 100%; font-size: 11px; }
.da-wf-warn { flex-basis: 100%; display: inline-flex; align-items: flex-start; gap: 4px; font-size: 11px; color: var(--dsw-alias-state-warn-primary); overflow-wrap: anywhere; }
.da-wf-warn .da-svg { margin-top: 2px; }
.da-wf-preview-block {
  display: flex; flex-direction: column; gap: 6px; min-width: 0;
  margin-top: 4px; padding: 8px 10px; border-radius: 9px;
  border: 1px dashed var(--dsw-alias-border-l3); background: var(--dsw-alias-bg-layer-2);
}
.da-wf-preview-title { font-size: 12.5px; font-weight: 600; color: var(--dsw-alias-label-primary); }
.da-wf-head {
  display: flex; align-items: center; gap: 6px; width: 100%; min-width: 0; padding: 0;
  border: 0; background: transparent; color: inherit; text-align: left; cursor: pointer; font: inherit;
}
.da-wf-head-summary { flex: 1 1 auto; min-width: 0; font-size: 11.5px; color: var(--dsw-alias-label-secondary); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.da-chevron { flex: none; display: inline-flex; color: var(--dsw-alias-label-tertiary); transition: transform .12s; }
.da-wf-head[aria-expanded=true] .da-chevron { transform: rotate(180deg); }
.da-wf-lineup-body { display: flex; flex-direction: column; gap: 8px; margin-top: 8px; }
.da-wf-card .da-meta-row { flex-wrap: wrap; }
.da-wf-progress { display: flex; align-items: center; justify-content: space-between; gap: 6px; flex-wrap: wrap; font-size: 12px; }
.da-wf-overview > .da-recent-workflows, .da-stack > .da-recent-workflows { margin-top: 4px; }
.da-recent-workflows { border: 1px solid var(--dsw-alias-border-l3); border-radius: 9px; background: var(--dsw-alias-bg-layer-2); padding: 6px 10px; }
.da-recent-head {
  display: flex; align-items: center; gap: 6px; min-width: 0; cursor: pointer; list-style: none;
  font-size: 12px; font-weight: 600; color: var(--dsw-alias-label-primary);
}
.da-recent-head::-webkit-details-marker { display: none; }
.da-recent-head::before { content: '▸'; flex: none; color: var(--dsw-alias-label-tertiary); font-size: 11px; }
.da-recent-workflows[open] > .da-recent-head::before { content: '▾'; }
.da-recent-list { display: flex; flex-direction: column; gap: 6px; margin-top: 6px; }
.da-recent-item { border: 1px solid var(--dsw-alias-border-l3); border-radius: 8px; background: var(--dsw-alias-bg-layer-1); padding: 6px 8px; }
.da-recent-item > summary {
  display: flex; align-items: center; flex-wrap: wrap; gap: 4px 8px; min-width: 0; cursor: pointer; list-style: none; font-size: 12px;
}
.da-recent-item > summary::-webkit-details-marker { display: none; }
.da-recent-item > summary::before { content: '▸'; flex: none; color: var(--dsw-alias-label-tertiary); font-size: 11px; }
.da-recent-item[open] > summary::before { content: '▾'; }
.da-recent-title { min-width: 0; font-weight: 600; color: var(--dsw-alias-label-primary); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; max-width: 100%; }
.da-recent-results { margin: 6px 0 0; padding: 0; list-style: none; display: flex; flex-direction: column; gap: 4px; font-size: 11.5px; }
.da-recent-results > li { display: flex; align-items: flex-start; gap: 6px; min-width: 0; }
.da-recent-result { flex: 1 1 auto; min-width: 0; color: var(--dsw-alias-label-secondary); overflow-wrap: anywhere; }

/* 主机卡：未就绪工具合并成一行灰字摘要 */
.da-harness-idle { color: var(--dsw-alias-label-tertiary); font-size: 11.5px; }
.da-harness-idle > summary { display: flex; align-items: center; gap: 6px; min-width: 0; cursor: pointer; list-style: none; }
.da-harness-idle > summary::-webkit-details-marker { display: none; }
.da-harness-idle > summary .da-mono { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.da-harness-idle-list { display: flex; flex-direction: column; gap: 3px; margin: 4px 0 2px 12px; font-size: 11px; }
.da-harness-idle-list > div { display: flex; align-items: center; gap: 6px; min-width: 0; flex-wrap: wrap; }
`;
