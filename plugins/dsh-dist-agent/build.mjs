import { build } from 'esbuild';
import { mkdir, writeFile, readFile } from 'node:fs/promises';
import { fileURLToPath } from 'node:url';
import { dirname, join } from 'node:path';
const root = dirname(fileURLToPath(import.meta.url));
const logo = await readFile(join(root, 'icon.svg'), 'utf8');
const result = await build({
  absWorkingDir: root, entryPoints: ['src/client.js'], bundle: true, write: false,
  define: { __DIST_AGENT_LOGO__: JSON.stringify('data:image/svg+xml;base64,' + Buffer.from(logo).toString('base64')) },
  platform: 'browser', format: 'cjs', target: 'es2022', external: ['react'], minify: true,
});
// DSH 浏览器插件使用宿主 ModuleLoader，React 保持宿主唯一实例。
const output = `window.__ModuleLoader__.load({id:"dsh-dist-agent",factory:require=>{var module={exports:{}};var exports=module.exports;${result.outputFiles[0].text}\nreturn module.exports;}});\n`;
await mkdir(join(root, 'dist'), { recursive: true });
await writeFile(join(root, 'dist/client.js'), output);
await writeFile(join(root, 'dist/logo.svg'), logo);
