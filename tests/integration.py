import json, os, pathlib, shutil, socket, subprocess, time, urllib.request, urllib.error, signal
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
def start(mode,home):
 log=open(case/(mode+'-'+str(time.time_ns())+'.log'),'w');p=subprocess.Popen([str(binary),mode,'--headless','--home',str(home)],stdout=log,stderr=log,env={**os.environ,'DIST_AGENT_INTEGRATION_ENV':'inherited','DIST_AGENT_DIRECT_RUNNER': '0' if os.environ.get('DIST_AGENT_TEST_NATIVE')=='1' else '1'});processes.append((p,log));return p
base=f'http://127.0.0.1:{lp}'
def api(path,data=None):
 req=urllib.request.Request(base+path,data=None if data is None else json.dumps(data).encode(),headers={'Content-Type':'application/json'});return json.load(urllib.request.urlopen(req,timeout=10))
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
 q={'dispatch_id':'d-integration','task_id':'task-integration','project_id':'demo','agent_name':'fixture','mode':'background','vcs_and_scope':{'baseline_commit':baseline,'allowed_write_paths':['result.txt','starts.txt']},'payload':{'prompt':'fixture'},'reporting':{'require_tree_hash':True,'require_changed_files':True}}
 a=api('/local/dispatch',q);b=api('/local/dispatch',q);assert a['already_exists']==False and b['already_exists']==True
 until(lambda:task() and task()['state']=='running')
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
 assert (repo/'starts.txt').read_text()=='start\n'
 until(lambda:(worker/'runs/archive/d-integration.json').exists())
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
 report={'passed':['dispatch idempotency','worker killed -> unknown','detached child survives worker and control restarts','terminal recovery with session and changed files','archive ACK','archived dispatch idempotency','remote freeze','remote verify drift rejection','accepted tree commit','running task cancellation','needs-input exit and session retention','waiting-input cancellation'],'runner_mode':'native' if os.environ.get('DIST_AGENT_TEST_NATIVE')=='1' else 'detached', 'evidence_directory':str(case)}
 (case/'report.json').write_text(json.dumps(report,indent=2));print(json.dumps(report,indent=2))
finally:
 for p,log in processes:
  if p.poll() is None:
   p.terminate()
   try:p.wait(timeout=5)
   except subprocess.TimeoutExpired:p.kill();p.wait()
  log.close()
