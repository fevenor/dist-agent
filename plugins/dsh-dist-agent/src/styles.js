export default String.raw`
.da-panel {
  box-sizing: border-box;
  width: 100%;
  height: 100%;
  min-height: 0;
  overflow: auto;
  padding: 14px 14px 56px;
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
.da-header-actions { display: flex; align-items: center; gap: 6px; }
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
  gap: 8px;
  margin-bottom: 10px;
}
.da-section-title {
  display: flex;
  align-items: center;
  gap: 7px;
  margin: 0;
  font-size: 13px;
  font-weight: 600;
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
.da-tree-agent, .da-history { margin: 4px 0 0 6px; padding-left: 10px; border-left: 1px solid var(--dsw-alias-border-l3); }
.da-task-detail { padding: 9px 0; min-width: 0; }
.da-task-detail + .da-task-detail { border-top: 1px solid var(--dsw-alias-border-l3); }
.da-meta-row { overflow-wrap: anywhere; }
.da-grid-2 { align-items: start; }

.da-tree-ws {
  display: flex;
  flex-direction: column;
  gap: 8px;
  border: 1px solid var(--dsw-alias-border-l3);
  border-radius: 11px;
  background: var(--dsw-alias-bg-layer-1);
  padding: 11px;
}
.da-tree-ws + .da-tree-ws { margin-top: 10px; }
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
.da-progress-step:is([data-status=waiting_orchestrator], [data-status=blocked]) { color: var(--dsw-alias-state-warning-primary, #c58015); }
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
  .da-panel { padding: 10px 10px 56px; }
  .da-seg-btn { padding: 4px 6px; gap: 4px; font-size: 11.5px; }
  .da-header-actions { flex-wrap: wrap; }
  .da-actions { gap: 5px; }
  .da-asset-btn { flex: 1 1 76px; }
  .da-kv-grid { grid-template-columns: minmax(0, 1fr); }
}
`;
