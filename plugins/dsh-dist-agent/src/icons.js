import React from 'react';

const h = React.createElement;

function svg(size, children, className = '') {
  return h('svg', {
    width: size,
    height: size,
    viewBox: '0 0 16 16',
    fill: 'none',
    stroke: 'currentColor',
    strokeWidth: 1.45,
    strokeLinecap: 'round',
    strokeLinejoin: 'round',
    className: `da-svg ${className}`.trim(),
    'aria-hidden': true,
  }, ...children);
}

export const Icons = {
  refresh: (size = 14) => svg(size, [
    h('path', { d: 'M13.5 8a5.5 5.5 0 1 1-1.35-3.6' }),
    h('path', { d: 'M13.5 2.5v2.9h-2.9' }),
  ]),
  plus: (size = 14) => svg(size, [
    h('path', { d: 'M8 3.2v9.6M3.2 8h9.6' }),
  ]),
  close: (size = 14) => svg(size, [
    h('path', { d: 'M4 4l8 8M12 4l-8 8' }),
  ]),
  server: (size = 14) => svg(size, [
    h('rect', { x: 2.2, y: 2.5, width: 11.6, height: 4.5, rx: 1.2 }),
    h('rect', { x: 2.2, y: 9, width: 11.6, height: 4.5, rx: 1.2 }),
    h('circle', { cx: 4.6, cy: 4.75, r: 0.7, fill: 'currentColor', stroke: 'none' }),
    h('circle', { cx: 4.6, cy: 11.25, r: 0.7, fill: 'currentColor', stroke: 'none' }),
  ]),
  folder: (size = 14) => svg(size, [
    h('path', { d: 'M2 4.2c0-.7.55-1.2 1.25-1.2h3.1l1.2 1.5h5.2c.7 0 1.25.55 1.25 1.25v6c0 .7-.55 1.25-1.25 1.25H3.25C2.55 13 2 12.45 2 11.75V4.2z' }),
  ]),
  folderGit: (size = 14) => svg(size, [
    h('path', { d: 'M2 4.2c0-.7.55-1.2 1.25-1.2h3.1l1.2 1.5h5.2c.7 0 1.25.55 1.25 1.25v6c0 .7-.55 1.25-1.25 1.25H3.25C2.55 13 2 12.45 2 11.75V4.2z' }),
    h('circle', { cx: 6.5, cy: 8.8, r: 1.1 }),
    h('circle', { cx: 10.2, cy: 8.8, r: 1.1 }),
    h('path', { d: 'M7.6 8.8h1.5' }),
  ]),
  terminal: (size = 14) => svg(size, [
    h('rect', { x: 2, y: 2.8, width: 12, height: 10.4, rx: 1.6 }),
    h('path', { d: 'M4.8 6.2L7 8l-2.2 1.8M8 10h3.2' }),
  ]),
  shield: (size = 14) => svg(size, [
    h('path', { d: 'M8 2.1l5 2v3.6c0 3.2-2.1 5.4-5 6.3-2.9-.9-5-3.1-5-6.3V4.1l5-2z' }),
  ]),
  warning: (size = 14) => svg(size, [
    h('path', { d: 'M8 2.4L14 13H2L8 2.4z' }),
    h('path', { d: 'M8 6.5v3.2' }),
    h('circle', { cx: 8, cy: 11.3, r: 0.65, fill: 'currentColor', stroke: 'none' }),
  ]),
  check: (size = 14) => svg(size, [
    h('circle', { cx: 8, cy: 8, r: 5.8 }),
    h('path', { d: 'M5.5 8.1l1.7 1.7 3.4-3.6' }),
  ]),
  upgrade: (size = 14) => svg(size, [
    h('circle', { cx: 8, cy: 8, r: 5.8 }),
    h('path', { d: 'M8 10.7V5.3M5.6 7.5L8 5.1l2.4 2.4' }),
  ]),
  sliders: (size = 14) => svg(size, [
    h('path', { d: 'M2.5 4.5h11M2.5 8h11M2.5 11.5h11' }),
    h('circle', { cx: 5.5, cy: 4.5, r: 1.3, fill: 'var(--dsw-alias-bg-layer-1)' }),
    h('circle', { cx: 10.5, cy: 8, r: 1.3, fill: 'var(--dsw-alias-bg-layer-1)' }),
    h('circle', { cx: 6.5, cy: 11.5, r: 1.3, fill: 'var(--dsw-alias-bg-layer-1)' }),
  ]),
  trash: (size = 14) => svg(size, [
    h('path', { d: 'M3 4.5h10M6 4.5V3h4v1.5M4.5 4.5l.7 8.4c.05.6.5 1.1 1.1 1.1h3.4c.6 0 1.05-.5 1.1-1.1l.7-8.4' }),
  ]),
  copy: (size = 14) => svg(size, [
    h('rect', { x: 5.2, y: 5.2, width: 8, height: 8.2, rx: 1.3 }),
    h('path', { d: 'M10.8 5.2V3.8c0-.7-.55-1.2-1.2-1.2H3.8c-.65 0-1.2.55-1.2 1.2v5.8c0 .65.55 1.2 1.2 1.2h1.4' }),
  ]),
  chevronRight: (size = 13) => svg(size, [
    h('path', { d: 'M6 3.8L10 8l-4 4.2' }),
  ]),
  chevronDown: (size = 13) => svg(size, [
    h('path', { d: 'M3.8 6L8 10l4.2-4' }),
  ]),
  layers: (size = 14) => svg(size, [
    h('path', { d: 'M8 2.3L13.5 5.2 8 8.1 2.5 5.2 8 2.3z' }),
    h('path', { d: 'M2.5 8l5.5 2.9L13.5 8M2.5 10.8l5.5 2.9 5.5-2.9' }),
  ]),
  clock: (size = 14) => svg(size, [
    h('circle', { cx: 8, cy: 8, r: 5.8 }),
    h('path', { d: 'M8 4.8V8l2.2 1.5' }),
  ]),
  file: (size = 14) => svg(size, [
    h('path', { d: 'M4 2.2h5.2l3 3v8.6H4V2.2z' }),
    h('path', { d: 'M9.2 2.2v3h3' }),
  ]),
  search: (size = 14) => svg(size, [
    h('circle', { cx: 7, cy: 7, r: 4.3 }),
    h('path', { d: 'M10.2 10.2L13.5 13.5' }),
  ]),
  message: (size = 14) => svg(size, [
    h('path', { d: 'M2.5 3.3h11v7.4H6.8L3.7 13.2v-2.5H2.5V3.3z' }),
  ]),
  // 插头：按需挂载的 MCP
  plug: (size = 14) => svg(size, [
    h('path', { d: 'M5.5 2.5v3M10.5 2.5v3' }),
    h('path', { d: 'M4 5.5h8v2.8a4 4 0 0 1-8 0V5.5z' }),
    h('path', { d: 'M8 12.3v1.7' }),
  ]),
};
