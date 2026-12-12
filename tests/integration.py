from concurrent.futures import ThreadPoolExecutor
import json, os, pathlib, shutil, socket, subprocess, time, urllib.request, urllib.error, signal, sys
# 主控内置 worker 固定使用 7710；已有服务运行时在独立网络命名空间验证。
# 只隔离当前测试进程，不停止或修改宿主服务。
if sys.platform == 'linux' and os.environ.get('DIST_AGENT_TEST_NETNS') != '1':
 probe=socket.socket()
 try:probe.bind(('127.0.0.1',7710))
 except OSError:
  if not shutil.which('unshare') or not shutil.which('ip'):
   raise SystemExit('7710 已被占用；需要在独立网络命名空间运行集成测试（unshare + ip）')
  probe.close()
  os.environ['DIST_AGENT_TEST_NETNS']='1'
  os.execvp('unshare',['unshare','--user','--map-root-user','--net','sh','-c','ip link set lo up && exec "$@"','integration',sys.executable,str(pathlib.Path(__file__).resolve())])
 finally:probe.close()
repo_root=pathlib.Path(__file__).resolve().parents[1]
root=repo_root/'tmp'/'integration'
root.mkdir(parents=True,exist_ok=True)
case=root/('run-'+str(int(time.time())))
case.mkdir()
binary=pathlib.Path(os.environ.get('DIST_AGENT_TEST_BINARY',str(repo_root/'dist'/'dist-agent-linux-amd64')))
if not binary.is_file():raise SystemExit('先执行 make build-linux，或设置 DIST_AGENT_TEST_BINARY')
processes=[]
def port():
 s=socket.socket();s.bind(('127.0.0.1',0));v=s.getsockname()[1];s.close();return v
cp,lp,wp=port(),port(),port()
control=case/'control';worker=case/'worker';projects=case/'worker-projects';anchors=case/'anchors'
for p in [control,worker,projects,anchors]:p.mkdir()
repo=projects/'demo';repo.mkdir()
def git(*args):return subprocess.check_output(['git',*args],cwd=repo,text=True).strip()
git('init','-q');git('config','user.name','Integration');git('config','user.email','integration@example.invalid');(repo/'base.txt').write_text('base');git('add','.');git('commit','-qm','fixture baseline');baseline=git('rev-parse','HEAD')
agent=case/'agent.py';agent.write_text('import json,time,pathlib,os\nassert os.environ.get("DIST_AGENT_INTEGRATION_ENV")=="inherited"\np=pathlib.Path("starts.txt")\np.write_text(p.read_text()+"start\\n" if p.exists() else "start\\n")\nprint(json.dumps({"type":"thread.started","thread_id":"fixture-session"}),flush=True)\ntime.sleep(7)\npathlib.Path("result.txt").write_text("done")\nprint(json.dumps({"type":"item.completed","item":{"type":"agent_message","text":json.dumps({"event":"completed","summary":"fixture completed"})}}),flush=True)\n')
needs=case/'needs.py';needs.write_text('import json,sys\nprint(json.dumps({"type":"thread.started","thread_id":"needs-session"}),flush=True)\nprint(json.dumps({"type":"item.completed","item":{"type":"agent_message","text":json.dumps({"event":"needs_input","summary":"fixture input"})}}),flush=True)\nsys.exit(42)\n')
(control/'control.yaml').write_text(f'projects_root: {anchors}\ncontrol_listen: 127.0.0.1:{cp}\nlocal_api: 127.0.0.1:{lp}\nauth_token: integration-token\ndefault_primary_host: worker-fixture\ndefault_mcp_backend: none\n')
(worker/'worker.yaml').write_text(f'host_id: worker-fixture\ncontrol_ws_url: ws://127.0.0.1:{cp}/v1/ws\nauth_token: integration-token\nhttp_listen: 127.0.0.1:{wp}\nprojects_root: {projects}\noverrides:\n  agent_templates:\n    fixture:\n      cmd: [{json.dumps(shutil.which("python3"))}, {json.dumps(str(agent))}]\n')
with (worker/'worker.yaml').open('a') as f: f.write(f'    needs-input:\n      cmd: [{json.dumps(shutil.which("python3"))}, {json.dumps(str(needs))}]\n')
# 升级仅替换隔离目录的 Worker 副本；主控与原始构建产物始终不变。
worker_binary=case/'dist-agent-worker'
shutil.copy2(binary,worker_binary)
def start(mode,home):
 log=open(case/(mode+'-'+str(time.time_ns())+'.log'),'w');p=subprocess.Popen([str(worker_binary if mode=="worker" else binary),mode,'--headless','--home',str(home)],stdout=log,stderr=log,env={**os.environ,'DIST_AGENT_INTEGRATION_ENV':'inherited','DIST_AGENT_DIRECT_RUNNER': '0' if os.environ.get('DIST_AGENT_TEST_NATIVE')=='1' else '1'});processes.append((p,log));return p
base=f'http://127.0.0.1:{lp}'
def api(path,data=None):
 req=urllib.request.Request(base+path,data=None if data is None else json.dumps(data).encode(),headers={'Content-Type':'application/json'});return json.load(urllib.request.urlopen(req,timeout=20))
def until(fn,timeout=20):
 end=time.monotonic()+timeout;last=None
 while time.monotonic()<end:
  try:
   last=fn()
   if last:return last
  except (ConnectionError,urllib.error.URLError,KeyError):pass
  time.sleep(.15)
 raise AssertionError(f'timeout: {last}')
def task():
 return next((v for v in api('/local/state')['tasks'] if v['request']['dispatch_id']=='d-integration'),None)
try:
 c=start('control',control);w=start('worker',worker)
 until(lambda:api('/local/state')['hosts'].get('worker-fixture',{}).get('state')=='online')
 # 跨机项目须先登记：流程台账、定格复验提交与只读 Git 状态只面向已登记的跨机项目。
 attached=api('/local/workspace/attach',{'host_id':'worker-fixture','rel_path':'demo','project_id':'demo','mcp_backend':'none'});assert attached['project']['primary_host']=='worker-fixture',attached
 def rejected(path,data,text):
  try:api(path,data)
  except urllib.error.HTTPError as e:return e.code==400 and text in e.read().decode()
  return False
 assert rejected('/local/workflow',{'action':'init','project_id':'dsh-plugins','title':'local','level':'L1','reason':'small'},'仅允许已登记的跨机项目')
 assert rejected('/local/git-status',{'project_id':'dsh-plugins'},'需要已登记的跨机项目') and rejected('/local/freeze',{'project_id':'dsh-plugins','task_id':'x','baseline_commit':baseline},'需要已登记的跨机项目')
 # 轻量事件流：无 since 只同步水位且不重放；游标等于最新序号时约 1 秒后返回空事件。
 cursor=api('/local/events');assert cursor['events']==[] and isinstance(cursor['latest_seq'],int),cursor
 t0=time.monotonic();idle=api('/local/events?since=%d&timeout_sec=1'%cursor['latest_seq']);assert idle['events']==[] and idle['latest_seq']==cursor['latest_seq'] and time.monotonic()-t0>=.8,idle
 # 只读 Git 状态：HEAD 等于夹具基线提交，工作区干净。
 status=api('/local/git-status',{'project_id':'demo'});assert status['head']==baseline and status['branch'] and not status['dirty'] and status['changed_files']==[] and status['untracked_files']==[],status
 q={'dispatch_id':'d-integration','task_id':'task-integration','project_id':'demo','agent_name':'fixture','mode':'background','vcs_and_scope':{'baseline_commit':baseline,'allowed_write_paths':['result.txt','starts.txt']},'payload':{'prompt':'fixture'},'reporting':{'require_tree_hash':True,'require_changed_files':True}}
 a=api('/local/dispatch',q);b=api('/local/dispatch',q);assert a['already_exists']==False and b['already_exists']==True
 assert task()['state']=='running'  # accepted 即为 running，不等待首次进程事件。
 until(lambda:(repo/'starts.txt').exists())
 assert (repo/'starts.txt').read_text()=='start\n'
 w.kill();w.wait(timeout=5)
 until(lambda:task()['state']=='unknown')
 c.terminate();c.wait(timeout=5)
 time.sleep(.2);c=start('control',control)
 # 让执行进程在两个守护进程都不承载它的情况下结束。
 until(lambda:(repo/'result.txt').exists(),timeout=15)
 w=start('worker',worker)
 result=until(lambda:(v if (v:=task()) and v['state']=='completed' else None))
 assert result['event']['session_id']=='fixture-session',result
 assert set(result['event']['changed_files'])=={'starts.txt','result.txt'},result
 assert result['out_of_scope_warning']==False
 # 单次派单增量只含本轮改动，同时保留基线起的全量改动。
 assert result['event'].get('task_changed_files_known')==True and set(result['event']['task_changed_files'])=={'starts.txt','result.txt'},result
 assert (repo/'starts.txt').read_text()=='start\n'
 until(lambda:(worker/'runs/archive/d-integration.json').exists())
 logs=api('/local/logs?dispatch_id=d-integration')
 assert 'fixture completed' in logs['text'] and logs['total_bytes']>0,logs
 again=api('/local/dispatch',q);assert again['already_exists']==True
 frozen=api('/local/freeze',{'project_id':'demo','task_id':'task-integration','baseline_commit':baseline});assert git('rev-parse','HEAD')==baseline
 (repo/'result.txt').write_text('drift')
 try:api('/local/verify',{'project_id':'demo','baseline_commit':baseline,'candidate_tree_hash':frozen['tree_hash']});raise AssertionError('missed drift')
 except urllib.error.HTTPError as e:assert e.code==400
 (repo/'result.txt').write_text('done')
 committed=api('/local/commit',{'project_id':'demo','task_id':'task-integration','baseline_commit':baseline,'candidate_tree_hash':frozen['tree_hash'],'message':'accepted fixture'})
 assert git('rev-parse',committed['commit']+'^{tree}')==frozen['tree_hash']
 def find_task(id):return next((v for v in api('/local/state')['tasks'] if v['request']['dispatch_id']==id),None)
 cancel_q={'dispatch_id':'d-cancel','task_id':'task-cancel','project_id':'demo','agent_name':'fixture','mode':'background','payload':{'prompt':'cancel fixture'}}
 api('/local/dispatch',cancel_q);until(lambda:(v:=find_task('d-cancel')) and v['state']=='running');api('/local/cancel',{'dispatch_id':'d-cancel'});until(lambda:(v:=find_task('d-cancel')) and v['state']=='cancelled')
 needs_q={'dispatch_id':'d-needs','task_id':'task-needs','project_id':'demo','agent_name':'needs-input','mode':'background','payload':{'prompt':'input fixture'}}
 api('/local/dispatch',needs_q);waiting=until(lambda:(v if (v:=find_task('d-needs')) and v['state']=='waiting_input' else None));assert waiting['event']['session_id']=='needs-session'
 assert (worker/'runs/d-needs.json').exists();api('/local/cancel',{'dispatch_id':'d-needs'});until(lambda:(v:=find_task('d-needs')) and v['state']=='cancelled')
 # 事件流只含实时跃迁：终态与等待输入可唤醒会话，hello 历史回填的任务不重放。
 stream=api('/local/events?since=0&timeout_sec=0');states={(e['dispatch_id'],e['state']) for e in stream['events']}
 assert {('d-cancel','cancelled'),('d-needs','waiting_input'),('d-needs','cancelled')}<=states and ('d-integration','completed') not in states,stream
 assert [e['seq'] for e in stream['events']]==sorted(e['seq'] for e in stream['events']) and stream['latest_seq']>=len(stream['events']),stream
 # 断线期间任务完成：control 未重启且仍在跟踪该任务，worker 重连回填后事件流出现该终态。
 offline_q={'dispatch_id':'d-offline','task_id':'task-offline','project_id':'demo','agent_name':'fixture','mode':'background','payload':{'prompt':'offline fixture'}}
 api('/local/dispatch',offline_q);until(lambda:(v:=find_task('d-offline')) and v['state']=='running')
 w.kill();w.wait(timeout=5)
 until(lambda:(v:=find_task('d-offline')) and v['state']=='unknown')
 until(lambda:json.loads((worker/'runs/d-offline.json').read_text())['event']['event']=='completed',timeout=20)
 w=start('worker',worker)
 until(lambda:(v:=find_task('d-offline')) and v['state']=='completed')
 stream=api('/local/events?since=0&timeout_sec=0');states={(e['dispatch_id'],e['state']) for e in stream['events']}
 assert ('d-offline','completed') in states and ('d-integration','completed') not in states,stream
 old=api('/local/state')['hosts']['worker-fixture']['instance_id']
 releases=control/'releases';releases.mkdir(exist_ok=True)
 shutil.copy2(binary,releases/'linux-amd64')
 api('/local/dispatch',{**offline_q,'dispatch_id':'d-drain','task_id':'task-drain'})
 with ThreadPoolExecutor(max_workers=1) as pool:
  upgrade=pool.submit(api,'/local/upgrade',{'host_id':'worker-fixture'})
  until(lambda:api('/local/state')['hosts']['worker-fixture'].get('draining'))
  assert not upgrade.done() and not (case/'dist-agent-worker.prev').exists()
  assert rejected('/local/dispatch',{**offline_q,'dispatch_id':'d-denied'},'排水')
  assert upgrade.result(timeout=18)=={'worker-fixture':'accepted'}
 until(lambda:find_task('d-drain')['state']=='completed')
 until(lambda:(worker/'runs/archive/d-drain.json').exists())
 assert json.loads((worker/'runs/archive/d-drain.json').read_text())['event']['event']=='completed'
 assert w.wait(timeout=6)==0
 assert (case/'dist-agent-worker.prev').read_bytes()==binary.read_bytes()
 # 由夹具模拟 Unix 服务管理器在退出后拉起新版。
 w=start('worker',worker)
 until(lambda:(h:=api('/local/state')['hosts']['worker-fixture'])['state']=='online' and h['instance_id']!=old and not h.get('draining'))
 assert 'fixture completed' in api('/local/logs?dispatch_id=d-drain')['text']
 report={'passed':['log fetch after archive','upgrade drain and rejection','Unix backup and supervised restart','dispatch idempotency','worker killed -> unknown','detached child survives worker and control restarts','terminal recovery with session and changed files','archive ACK','archived dispatch idempotency','remote freeze','remote verify drift rejection','accepted tree commit','running task cancellation','needs-input exit and session retention','waiting-input cancellation','cross-host project gate for workflow/freeze/git-status','events watermark and idle long-poll','read-only git status','per-dispatch incremental changed files','task transition event stream','completion during worker outage announced after reconnect'],'runner_mode':'native' if os.environ.get('DIST_AGENT_TEST_NATIVE')=='1' else 'detached', 'evidence_directory':str(case)}
 (case/'report.json').write_text(json.dumps(report,indent=2));print(json.dumps(report,indent=2))
finally:
 for p,log in processes:
  if p.poll() is None:
   p.terminate()
   try:p.wait(timeout=5)
   except subprocess.TimeoutExpired:p.kill();p.wait()
  log.close()
