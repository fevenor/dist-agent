import { request as httpRequest } from 'node:http';
import { request as httpsRequest } from 'node:https';
import { once } from 'node:events';
import { execFile, spawn } from 'node:child_process';
import { existsSync } from 'node:fs';
import { mkdir, open } from 'node:fs/promises';
import { homedir } from 'node:os';
import { join } from 'node:path';

function execFileOk(cmd, args, timeout = 3000) {
  return new Promise(resolve => {
    execFile(cmd, args, { timeout, windowsHide: true }, err => resolve(!err));
  });
}

async function defaultDetectSystemService() {
  if (process.platform === 'linux') {
    if (existsSync(join(homedir(), '.config', 'systemd', 'user', 'dist-agent-control.service'))) return true;
    return execFileOk('systemctl', ['--user', 'is-enabled', 'dist-agent-control.service']);
  }
  if (process.platform === 'darwin') {
    return existsSync(join(homedir(), 'Library', 'LaunchAgents', 'com.dist-agent.control.plist'));
  }
  return false;
}

async function defaultStartSystemService() {
  if (process.platform === 'linux') {
    return execFileOk('systemctl', ['--user', 'start', 'dist-agent-control.service'], 3000);
  }
  return false;
}

export function createBridge(config = {}) {
  const base = config.controlApiUrl ?? 'http://127.0.0.1:7701';
  const endpoint = new URL(base);
  if (!['127.0.0.1', '[::1]', 'localhost'].includes(endpoint.hostname)) throw new Error('controlApiUrl 必须为本机环回地址');
  const healthRetryAttempts = Number.isInteger(config.healthRetryAttempts) ? config.healthRetryAttempts : 8;
  const healthRetryDelayMs = Number.isFinite(config.healthRetryDelayMs) ? config.healthRetryDelayMs : 500;
  const serviceWaitAttempts = Number.isInteger(config.serviceWaitAttempts) ? config.serviceWaitAttempts : 25;
  const serviceWaitDelayMs = Number.isFinite(config.serviceWaitDelayMs) ? config.serviceWaitDelayMs : 200;
  const detectSystemService = config.detectSystemService ?? defaultDetectSystemService;
  const startSystemService = config.startSystemService ?? defaultStartSystemService;
  const spawnProcess = config.spawnProcess ?? spawn;
  let starting;
  const wait = ms => new Promise(resolve => setTimeout(resolve, ms));
  async function request(path, body, signal) {
    if (path === '/local/upgrade') {
      // 控制端逐机下载并等待任务结束，使用原生 HTTP 避免 fetch 在响应头到达前超时。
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
    // 配置保存需要原始冲突字段和校验诊断（409 / 422 原样返回给侧边栏）。其他接口仍通过异常传递 HTTP 错误。
    if (path === '/local/config/save' && (response.status === 409 || response.status === 422) && data?.error) return data;
    if (!response.ok) throw new Error(data.error ?? `HTTP ${response.status}`);
    return data;
  }
  async function checkHealth() {
    try { await request('/local/health'); return null; } catch (error) { return error; }
  }
  async function ensure() {
    const firstError = await checkHealth();
    if (!firstError) return;
    starting ??= (async () => {
      // 先短暂重试覆盖系统服务重启空档，避免瞬断抢跑拉起孤儿进程。
      let lastError = firstError;
      for (let i = 0; i < healthRetryAttempts; i++) {
        await wait(healthRetryDelayMs);
        lastError = await checkHealth();
        if (!lastError) return;
      }
      if (config.autoStartControl === false) throw lastError;
      if (await detectSystemService()) {
        await startSystemService();
        for (let i = 0; i < serviceWaitAttempts; i++) {
          await wait(serviceWaitDelayMs);
          if (!(await checkHealth())) return;
        }
        throw new Error('dist-agent-control 系统服务未就绪，请检查服务状态后重试');
      }
      const root = config.home ?? process.env.DIST_AGENT_HOME ?? join(homedir(), '.dist-agent');
      await mkdir(join(root, 'logs'), { recursive: true });
      const log = await open(join(root, 'logs', 'control.log'), 'a', 0o600);
      try {
        const env = { ...process.env };
        delete env.INVOCATION_ID;
        delete env.SYSTEMD_EXEC_PID;
        const child = spawnProcess(config.binaryPath ?? 'dist-agent', ['control', '--home', root, '--managed-by', 'plugin-fallback'], {
          detached: true, stdio: ['ignore', log.fd, log.fd], windowsHide: true, env,
        });
        await new Promise((resolve, reject) => { child.once('spawn', resolve); child.once('error', reject); });
        child.unref();
      } finally { await log.close(); }
      for (let i = 0; i < 30; i++) {
        await wait(200);
        if (!(await checkHealth())) return;
      }
      throw new Error('dist-agent control 未启动，查看 ~/.dist-agent/logs/control.log');
    })().finally(() => { starting = undefined; });
    return starting;
  }
  return { request, ensure };
}
