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
flow_agent = case / 'flow-agent.py'
flow_agent.write_text(r"""import json,sys,time
prompt=sys.stdin.read()
if 'second-stage' in prompt:
 assert 'first-ok' in prompt
 msg='second-ok'
else:
 time.sleep(2)
 msg='first-ok'
verdict='fail' if 'fail-example' in prompt else 'pass'
print(json.dumps({'type':'result','result':'answer\n'+json.dumps({'event':'completed','verdict':verdict,'summary':msg})}))
""")
with (worker/'worker.yaml').open('a') as f:
 f.write(f'    flow-agent:\n      runtime: custom\n      stdin: true\n      cmd: [{json.dumps(shutil.which("python3"))}, {json.dumps(str(flow_agent))}]\n')
write_agent=case/'target-agent.py'
write_agent.write_text("""import json,pathlib
pathlib.Path('release.txt').write_text('generated')
print(json.dumps({'event':'completed','summary':'target completed','verdict':'pass'}))
""")
with (worker/'worker.yaml').open('a') as f:
 f.write(f'    target-agent:\n      runtime: custom\n      cmd: [{json.dumps(shutil.which("python3"))}, {json.dumps(str(write_agent))}]\n')
(control/'agents.yaml').write_text("""
executors:
  fixture-custom:
    host: worker-fixture
    harness: custom
    agent: flow-agent
    models:
      demo: {id: demo}
presets:
  basic: {model: demo}
roles:
  analyst: {preset: basic, read_only: true}
  tester: {preset: basic, read_only: true}
""")
(control/'workflows.yaml').write_text("""
workflows:
  two-steps:
    mode: automatic
    stages:
      - {id: analyze, role: analyst, decision: auto}
      - {id: check, role: tester, decision: orchestrator, prompt: second-stage, freeze: true}
      - {id: accept, decision: user}
""")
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
 # 跨机流程、定格复验提交和独立 Git 接口要求已登记项目。跨目录查询走 /local/code。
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
 # 工作机上线后才建立嵌套项目和空目录，不依赖挂载或提前添加关联。
 target=projects/'taixu'/'avatar-deploy'
 target.mkdir(parents=True)
 (target.parent/'empty').mkdir()
 def target_git(*args):
  return subprocess.check_output(['git',*args],cwd=target,text=True).strip()
 target_git('init','-q')
 (target/'README.md').write_text('deploy fixture\n')
 target_git('add','README.md')
 target_git('-c','user.name=Integration','-c','user.email=integration@example.invalid','commit','-qm','target baseline')
 target_head=target_git('rev-parse','HEAD')
 (target/'existing.txt').write_text('preexisting')
 directory=dict(source='demo',owner_session_id='session-fixture',host_id='worker-fixture',project_rel_path='taixu/avatar-deploy')
 def code(action,**params):
  return api('/local/code',{**directory,'action':action,**params})
 listing=code('browse',project_rel_path='taixu')
 assert {'avatar-deploy','empty'}<={e['name'] for e in listing['entries']},listing
 assert not code('list',project_rel_path='taixu/empty').get('entries')
 assert {'README.md','existing.txt'}=={e['name'] for e in code('list')['entries']}
 assert 'deploy fixture' in code('read',path='README.md')['text']
 assert [m['path'] for m in code('search',query='deploy fixture')['matches']]==['README.md']
 assert code('git_status')['head']==target_head
 assert 'avatar-deploy' not in api('/local/state?view=registry')['projects']
 ref={**directory,'project_id':'avatar-deploy'}
 api('/local/references',{**ref,'scope':'session','action':'add'})
 cross=dict(source_project='demo',owner_session_id='session-fixture',project_id='avatar-deploy',host_id='worker-fixture',
            project_rel_path='taixu/avatar-deploy',dispatch_id='d-target',task_id='task-target',agent_name='target-agent',
            mode='background',vcs_and_scope={'allowed_write_paths':['release.txt']},payload={'prompt':'create release.txt'})
 assert rejected('/local/dispatch',cross,'授权') and not (target/'release.txt').exists()
 api('/local/references',{**ref,'scope':'turn','action':'write'})
 assert rejected('/local/dispatch',{**cross,'owner_session_id':'other-session'},'授权')
 accepted=api('/local/dispatch',cross)
 assert not accepted['already_exists'],accepted
 done=until(lambda:next((v for v in api('/local/state')['tasks'] if v['request']['dispatch_id']=='d-target' and v['state']=='completed'),None))
 result=done['event']
 assert result['task_changed_files_known'] and result['task_changed_files']==['release.txt'] and not result.get('evidence_error'),result
 assert set(result['changed_files'])=={'existing.txt','release.txt'} and not done['out_of_scope_warning'],done
 assert (target/'release.txt').read_text()=='generated' and not (repo/'release.txt').exists()
 diff=code('diff',baseline_commit=target_head,candidate_tree_hash=result['new_tree_hash'])
 assert 'release.txt' in diff['diff'] and target_git('rev-parse','HEAD')==target_head,diff
 target_events=[e for e in api('/local/events?since=0&timeout_sec=1')['events'] if e['dispatch_id']=='d-target']
 assert [(e['owner_session_id'],e['project_id'],e['state']) for e in target_events]==[('session-fixture','avatar-deploy','completed')],target_events
 api('/local/references',{**ref,'action':'revoke'})
 assert rejected('/local/dispatch',{**cross,'dispatch_id':'d-revoked'},'授权')
 assert code('read',path='release.txt')['text'].strip()=='generated'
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
 # 顺序交接、审批、重启对账和明确的失败结论。
 flow_url='/local/workflow'
 def start_flow(fid,prompt):
  result=api(flow_url,{'action':'init','workflow_id':fid,'project_id':'demo','session_id':'agent-fixture','template':'two-steps','title':'test flow','reason':'test','input':{'prompt':prompt,'vcs_and_scope':{'read_only':True}}})
  assert result['workflow']['current_stage']=='analyze',result
  api(flow_url,{'action':'start','workflow_id':fid,'stage_id':'analyze'})
 def flow(fid):
  return next(f for f in api('/local/state')['workflows'] if f['workflow_id']==fid)
 def stage_is(fid,index,status):
  st=flow(fid)['stages'][index]
  if st['status']=='blocked' and status!='blocked':raise AssertionError(st)
  return st if st['status']==status else None
 start_flow('wf-happy','test handoff')
 first=until(lambda:stage_is('wf-happy',0,'running'))
 assert rejected(flow_url,{'action':'start','workflow_id':'wf-happy','stage_id':'analyze'},'已启动')
 c.terminate();c.wait(timeout=6);c=start('control',control)
 check=until(lambda:stage_is('wf-happy',1,'waiting_orchestrator'),timeout=40)
 assert check['result']=='second-ok' and check['verdict']=='pass',check
 assert flow('wf-happy')['stages'][0]['dispatch_id']==first['dispatch_id']
 assert len([t for t in api('/local/state')['tasks'] if t['request'].get('workflow_id')=='wf-happy'])==2
 assert flow('wf-happy')['candidate']['tree_hash']
 decision=dict(action='continue',workflow_id='wf-happy',stage_id='check',dispatch_id=check['dispatch_id'],note='fixture decision')
 assert rejected(flow_url,{**decision,'dispatch_id':'stale'},'dispatch_id')
 api(flow_url,decision)
 gate=stage_is('wf-happy',2,'waiting_user')
 assert gate and rejected(flow_url,{**decision,'stage_id':'accept'},'人工确认')
 api(flow_url+'/approve',{**decision,'stage_id':'accept','note':'fixture approval'})
 assert not flow('wf-happy')['current_stage']
 decisions=[(e['stage_id'],e['decision']) for e in api('/local/events?since=0&timeout_sec=1')['events'] if e['workflow_id']=='wf-happy']
 assert decisions==[('check','waiting_orchestrator'),('accept','waiting_user'),('accept','finished')],decisions
 api(flow_url,dict(action='close',workflow_id='wf-happy'))
 start_flow('wf-block','fail-example')
 blocked=until(lambda:stage_is('wf-block',0,'blocked'))
 assert blocked['verdict']=='fail' and flow('wf-block')['stages'][1]['status']=='pending',blocked
 assert find_task(blocked['dispatch_id'])['state']=='completed'
 events=[e for e in api('/local/events?since=0&timeout_sec=0')['events'] if e['workflow_id']=='wf-block']
 assert len(events)==1 and events[0]['decision']=='blocked',events
 api(flow_url,dict(action='close',workflow_id='wf-block',note='expected failure'))
 old=api('/local/state')['hosts']['worker-fixture']['instance_id']
 releases=control/'releases';releases.mkdir(exist_ok=True)
 shutil.copy2(binary,releases/'linux-amd64')
 api('/local/dispatch',{**offline_q,'dispatch_id':'d-drain','task_id':'task-drain'})
 with ThreadPoolExecutor(max_workers=1) as pool:
  upgrade=pool.submit(api,'/local/upgrade',{'host_id':'worker-fixture'})
  until(lambda:api('/local/state')['hosts']['worker-fixture'].get('draining'))
  assert not upgrade.done() and not (case/'dist-agent-worker.prev').exists()
  assert rejected('/local/dispatch',{**offline_q,'dispatch_id':'d-denied'},'准备升级')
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
 report={'passed':['log fetch after archive','upgrade drain and rejection','Unix backup and supervised restart','automatic stage handoff, recovery, approval and failed verdict','dispatch idempotency','worker killed -> unknown','detached child survives worker and control restarts','terminal recovery with session and changed files','archive ACK','archived dispatch idempotency','remote freeze','remote verify drift rejection','accepted tree commit','running task cancellation','needs-input exit and session retention','waiting-input cancellation','cross-host project gate for workflow/freeze/git-status','events watermark and idle long-poll','read-only git status','per-dispatch incremental changed files','task transition event stream','completion during worker outage announced after reconnect'],'runner_mode':'native' if os.environ.get('DIST_AGENT_TEST_NATIVE')=='1' else 'detached', 'evidence_directory':str(case)}
 report['passed'].extend(['unregistered nested directory and empty folder queries','target grant, dispatch, revoke and owner event','automatic Git evidence for target project','workflow decision notifications'])
 (case/'report.json').write_text(json.dumps(report,indent=2));print(json.dumps(report,indent=2))
finally:
 for p,log in processes:
  if p.poll() is None:
   p.terminate()
   try:p.wait(timeout=5)
   except subprocess.TimeoutExpired:p.kill();p.wait()
  log.close()
