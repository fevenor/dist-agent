import { request as httpRequest } from 'node:http';
import { request as httpsRequest } from 'node:https';
import { once } from 'node:events';
import { spawn } from 'node:child_process';
import { mkdir, open } from 'node:fs/promises';
import { homedir } from 'node:os';
import { join } from 'node:path';

export function createBridge(config = {}) {
  const base = config.controlApiUrl ?? 'http://127.0.0.1:7701';
  const endpoint = new URL(base);
  if (!['127.0.0.1', '[::1]', 'localhost'].includes(endpoint.hostname)) throw new Error('controlApiUrl 必须为本机环回地址');
  let starting;
  async function request(path, body, signal) {
    if (path === '/local/upgrade') {
      // 控制端逐机下载并排水，使用原生 HTTP 避免 fetch 在响应头到达前超时。
      const send = endpoint.protocol === 'https:' ? httpsRequest : httpRequest;
      const timeout = AbortSignal.timeout(15 * 60_000 * (body?.host_ids?.length || 1));
      const req = send(new URL(path, base), {
        method: 'POST', headers: { 'Content-Type': 'application/json' },
        signal: signal ? AbortSignal.any([signal, timeout]) : timeout,
      });
      req.end(JSON.stringify(body));
      const [response] = await once(req, 'response');
      let text = '';
      for await (const chunk of response.setEncoding('utf8')) text += chunk;
      const result = JSON.parse(text);
      if (response.statusCode !== 200) throw new Error(result.error ?? `HTTP ${response.statusCode}`);
      return result;
    }
    const response = await fetch(new URL(path, base), {
      method: body === undefined ? 'GET' : 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: body === undefined ? undefined : JSON.stringify(body),
      signal: signal ? AbortSignal.any([signal, AbortSignal.timeout(180000)]) : AbortSignal.timeout(180000),
    });
    const data = await response.json();
    if (!response.ok) throw new Error(data.error ?? `HTTP ${response.status}`);
    return data;
  }
  async function ensure() {
    try { await request('/local/health'); return; } catch (error) {
      if (config.autoStartControl === false) throw error;
    }
    starting ??= (async () => {
      const root = config.home ?? process.env.DIST_AGENT_HOME ?? join(homedir(), '.dist-agent');
      await mkdir(join(root, 'logs'), { recursive: true });
      const log = await open(join(root, 'logs', 'control.log'), 'a', 0o600);
      try {
        const child = spawn(config.binaryPath ?? 'dist-agent', ['control', '--home', root], {
          detached: true, stdio: ['ignore', log.fd, log.fd], windowsHide: true,
        });
        await new Promise((resolve, reject) => { child.once('spawn', resolve); child.once('error', reject); });
        child.unref();
      } finally { await log.close(); }
      for (let i = 0; i < 30; i++) {
        await new Promise(resolve => setTimeout(resolve, 200));
        try { await request('/local/health'); return; } catch {}
      }
      throw new Error('dist-agent control 未启动，查看 ~/.dist-agent/logs/control.log');
    })().finally(() => { starting = undefined; });
    return starting;
  }
  return { request, ensure };
}
