package control

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"slices"
	"sort"
	"strings"
	"time"

	"dist-agent/internal/defaults"
	"dist-agent/internal/protocol"
	"dist-agent/internal/worker"
)

// 状态变更触发对账。空闲时不轮询，启动时扫描持久台账。
// queued 尚未尝试发送，dispatching/running 只认相同编号的执行事实。
func (s *Control) runFlows(ctx context.Context) {
	for {
		s.mu.Lock()
		type queueKey struct {
			id   string
			wait time.Time
		}
		items := []queueKey{}
		for id, f := range s.workflows {
			if f.Input != nil && f.Status == "running" {
				wt := f.UpdatedAt
				if st := f.current(); st != nil && !st.WaitingSince.IsZero() {
					wt = st.WaitingSince
				}
				items = append(items, queueKey{id: id, wait: wt})
			}
		}
		s.mu.Unlock()
		// 按入队时间与流程 ID 稳定排序（§5.2）。
		sort.Slice(items, func(i, j int) bool {
			if !items[i].wait.Equal(items[j].wait) {
				return items[i].wait.Before(items[j].wait)
			}
			return items[i].id < items[j].id
		})
		for _, item := range items {
			if ctx.Err() != nil {
				return
			}
			if err := s.reconcileFlow(ctx, item.id); err != nil {
				log.Printf("流程 %s 对账失败：%v", item.id, err)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-s.flowWake:
		}
	}
}

func outcome(t TaskView) (string, string) {
	v := t.Event.Verdict()
	actualHash := firstString(t.Event.NewTreeHash, t.Event.ContentFingerprint)
	switch {
	case t.State != protocol.StateCompleted:
		return "blocked", "执行状态为 " + string(t.State)
	case t.OutOfScopeWarning:
		return "blocked", "存在越界文件"
	case t.Event.EvidenceError != "":
		return "blocked", "证据核验失败：" + t.Event.EvidenceError
	case t.Request.Reporting.RequireTreeHash && actualHash == "":
		return "blocked", "缺少可核验的内容指纹"
	case t.Request.VCSAndScope.CandidateTreeHash != "" && actualHash != t.Request.VCSAndScope.CandidateTreeHash:
		return "blocked", "候选内容指纹已变化"
	case v == "":
		return "inconclusive", "缺少明确业务结论"
	case strings.TrimSpace(t.Event.Summary) == "":
		return "inconclusive", "缺少执行摘要"
	case v != "pass":
		return v, "业务结论为 " + v
	}
	result := t.Event.StructuredResult
	for _, key := range []string{"requires_user_decision", "scope_changed"} {
		if b, exists := result[key]; exists && b != false {
			return "needs_input", "需要统筹确认 " + key
		}
	}
	if raw, exists := result["tests"]; exists {
		tests, ok := raw.(map[string]any)
		if !ok {
			return "inconclusive", "测试统计格式无效"
		}
		for _, key := range []string{"total", "passed", "failed"} {
			if value, exists := tests[key]; exists {
				n, ok := value.(float64)
				if !ok || n < 0 || n > 1<<53-1 || math.Trunc(n) != n {
					return "inconclusive", "测试统计格式无效"
				}
			}
		}
		if tests["failed"] != nil && tests["failed"] != 0.0 || tests["passed"] != nil && tests["total"] != nil && tests["passed"] != tests["total"] {
			return "inconclusive", "测试统计与通过结论冲突"
		}
	}
	return v, ""
}

func isSmokeRetryable(t TaskView, verdict string) bool {
	if t.Event.Event == "cancelled" || t.State == protocol.StateCancelled || t.State == protocol.StateWaitingInput || t.State == protocol.StatePaused {
		return false
	}
	if t.OutOfScopeWarning || t.Event.ErrorCategory == "quota_exceeded" || verdict == "needs_input" {
		return false
	}
	return true
}

// reconcileFlow 处理自动接力流程的并发组派发、全部收齐、冒烟自修、桌面点火与人工关口流转（调用方持有 s.flowMu）。
func (s *Control) reconcileFlow(ctx context.Context, id string) error {
	agents, err := s.loadAgentsConfigOrDefault()
	if err != nil {
		return err
	}
	for pass := 0; pass < 3; pass++ {
		s.mu.Lock()
		f, ok := s.workflows[id]
		if !ok || f.Input == nil || f.Status != "running" {
			s.mu.Unlock()
			return nil
		}
		f.Stages = slices.Clone(f.Stages)
		group := activeGroupIndices(&f)
		if len(group) == 0 {
			next := nextPendingGroup(&f)
			if len(next) == 0 {
				f.Status = "completed"
				f.CurrentStage = ""
				if err := s.saveFlowLocked(&f); err != nil {
					s.mu.Unlock()
					return err
				}
				s.emitWorkflowEventLocked(&f, WorkflowStage{}, "finished", "流程已完成")
				s.mu.Unlock()
				return nil
			}
			if len(next) == 1 && f.Stages[next[0]].Role == "" {
				gate := &f.Stages[next[0]]
				gate.Status = "waiting_user"
				gate.WaitReason = firstString(gate.HumanGate, "accept")
				f.CurrentStage = gate.ID
				f.Status = "waiting_user"
				if err := s.saveFlowLocked(&f); err != nil {
					s.mu.Unlock()
					return err
				}
				s.emitWorkflowEventLocked(&f, *gate, "waiting_user", "等待人工确认："+gate.Label)
				s.mu.Unlock()
				return nil
			}
			for _, idx := range next {
				f.Stages[idx].Status = "queued"
			}
			f.CurrentStage = f.Stages[next[0]].ID
			if err := s.saveFlowLocked(&f); err != nil {
				s.mu.Unlock()
				return err
			}
			group = next
		}

		// Step 1: 收集同组内所有处于 queued 状态的阶段并发派发；主机离线时只等待，不分配 dispatch_id。
		type pendingSend struct {
			idx       int
			st        WorkflowStage
			resumable bool
		}
		toSend := []pendingSend{}
		dirty := false
		for _, idx := range group {
			st := &f.Stages[idx]
			if st.Status != "queued" {
				continue
			}
			if st.Role == "" {
				st.Status = "waiting_user"
				st.WaitReason = firstString(st.HumanGate, "accept")
				f.CurrentStage = st.ID
				f.Status = "waiting_user"
				if err := s.saveFlowLocked(&f); err != nil {
					s.mu.Unlock()
					return err
				}
				s.emitWorkflowEventLocked(&f, *st, "waiting_user", "等待人工确认："+st.Label)
				s.mu.Unlock()
				return nil
			}
			pHost := firstString(st.HostID, s.defaultPlanHostLocked(f.ProjectID, ""))
			if st.HostID == "" {
				st.HostID = pHost
			}
			host := s.hosts[pHost]
			if host.State != protocol.HostOnline && host.State != protocol.HostBusy {
				if st.WaitReason == "" || st.WaitTarget != pHost {
					st.WaitReason = "等待主机上线或重连"
					if st.WaitingSince.IsZero() {
						st.WaitingSince = time.Now().UTC()
					}
					st.WaitTarget = pHost
					dirty = true
				}
				continue
			}
			st.WaitReason, st.WaitingSince, st.WaitTarget = "", time.Time{}, ""
			st.Status = "dispatching"
			st.DispatchStatus = "dispatching"
			st.DispatchID = "dsp-" + protocol.ID()
			st.Attempts++
			dirty = true
			// 目标入口必须声明支持续接才允许自动续接；未知入口交由工作机按 resume 报错，不在此处猜测。
			hc, entryKnown := host.harness(st.Harness)
			resumable := !entryKnown || hc.Resume
			toSend = append(toSend, pendingSend{idx: idx, st: *st, resumable: resumable})
		}
		if dirty {
			if err := s.saveFlowLocked(&f); err != nil {
				s.mu.Unlock()
				return err
			}
		}
		proj := s.projectLocked(f.ProjectID)
		s.mu.Unlock()

		for _, item := range toSend {
			if err := s.sendStage(ctx, f, item.st, agents, proj, item.resumable); err != nil {
				return err
			}
		}

		// Step 2: 核对同组内所有在途阶段是否到达终态（支持多路全部收齐）。
		s.mu.Lock()
		f, ok = s.workflows[id]
		if !ok || f.Status != "running" {
			s.mu.Unlock()
			return nil
		}
		f.Stages = slices.Clone(f.Stages)
		group = activeGroupIndices(&f)
		if len(group) == 0 {
			s.mu.Unlock()
			return nil
		}
		stepDirty := false
		needAnotherPass := false
		for _, idx := range group {
			st := &f.Stages[idx]
			if st.Status != "dispatching" && st.Status != "running" && st.Status != "needs_ignition" {
				continue
			}
			t, found := s.tasks[st.DispatchID]
			if !found || t.State == protocol.StateUnknown {
				host := s.hosts[firstString(st.HostID, s.defaultPlanHostLocked(f.ProjectID, ""))]
				if (host.State == protocol.HostOnline || host.State == protocol.HostBusy) && host.LastHelloAt.After(f.UpdatedAt) && st.Verdict != "unknown" {
					st.Result = "未收到确定的执行事实，等待核对原派单，禁止重派。"
					st.Verdict = "unknown"
					st.Status = "blocked"
					stepDirty = true
					t.Request = f.buildTask(*st, agents, s.projectLocked(f.ProjectID))
					t.State, t.Event.Summary, t.UpdatedAt = protocol.StateUnknown, st.Result, f.UpdatedAt
					s.decisionEventLocked(t, "unknown")
				}
				continue
			}
			if t.State == protocol.StateRunning {
				if st.Status == "needs_ignition" {
					if t.Event.Event == "started" && st.DispatchStatus != "running" {
						st.DispatchStatus = "running"
						stepDirty = true
					}
				} else if st.Status == "dispatching" {
					st.Status = "running"
					st.DispatchStatus = "running"
					stepDirty = true
				}
				continue
			}

			// 到达终态或等待人工/暂停，消费此单阶段结果（若同组仍有其他路在跑，先暂存结论，暂不推进/唤醒）。
			verdict, reason := outcome(t)
			st.Result = worker.BoundedText(t.Event.Summary, handoffStageMaxBytes)
			st.Verdict = verdict
			st.DispatchStatus = string(t.State)
			if t.Event.TaskChangedFilesKnown {
				st.ChangedFiles = slices.Clone(t.Event.TaskChangedFiles)
			} else if len(t.Event.ChangedFiles) > 0 {
				st.ChangedFiles = slices.Clone(t.Event.ChangedFiles)
			}
			st.AwaitingTerminal = t.State == protocol.StateWaitingInput || t.State == protocol.StatePaused
			if protocol.IsTerminal(t.Event.Event) {
				st.TerminalEvent = t.Event.Event
				st.TerminalAt = time.Now().UTC()
				st.AwaitingTerminal = false
			}
			s.recordStageCompletionLocked(f.WorkflowID, st, t)
			stepDirty = true

			if reason != "" {
				isTimeout := t.Event.TerminationReason == "timeout"
				if isTimeout {
					host := s.hosts[firstString(st.HostID, s.defaultPlanHostLocked(f.ProjectID, ""))]
					hc, known := host.harness(st.Harness)
					canResume := !known || hc.Resume
					if st.Surface == "cli" && !st.Independent && st.SessionID != "" && st.TimeoutResumes < 1 && canResume {
						st.TimeoutResumes++
						st.ResumeSameStage = true
						st.Status = "queued"
						st.DispatchID = ""
						st.DispatchStatus = ""
						st.Verdict = ""
						st.TerminalEvent = ""
						st.TerminalAt = time.Time{}
						st.AwaitingTerminal = false
						st.Note = fmt.Sprintf("上一回合执行超时（已自动续接原会话第 %d 次）：请承接当前会话与工作区已有进度继续完成剩余任务并汇总结果，勿重做已完成项。", st.TimeoutResumes)
						needAnotherPass = true
						continue
					}
					why := "超时且无可续接会话"
					if st.TimeoutResumes >= 1 {
						why = fmt.Sprintf("超时且已达自动续接上限（%d 次）", st.TimeoutResumes)
					} else if !canResume {
						why = "超时且当前入口不支持会话续接"
					} else if st.Independent {
						why = "超时且独立隔离阶段不自动续接"
					}
					st.Status = "blocked"
					st.Result = worker.BoundedText(why+"\n"+reason+"\n"+st.Result, 4096)
					continue
				}
				if st.SmokeCheck && !st.SmokeRetried && !st.ReadOnly && isSmokeRetryable(t, verdict) {
					st.SmokeRetried = true
					st.Status = "queued"
					st.DispatchID = ""
					st.DispatchStatus = ""
					st.Verdict = ""
					st.TerminalEvent = ""
					st.TerminalAt = time.Time{}
					st.AwaitingTerminal = false
					st.Note = "冒烟检查未通过，自动内部返修一次：" + worker.BoundedText(reason+"\n"+t.Event.Summary, 1024)
					needAnotherPass = true
					continue
				}
				st.Status = "blocked"
				st.Result = worker.BoundedText(reason+"\n"+st.Result, 4096)
				continue
			}

			// 阶段通过
			if st.FreezeTree {
				if hash := firstString(t.Event.NewTreeHash, t.Event.ContentFingerprint); hash != "" {
					base := ""
					if f.Input != nil {
						base = f.Input.Scope.BaselineCommit
					}
					c := protocol.Candidate{ProjectID: f.ProjectID, TaskID: f.WorkflowID, TreeHash: hash, BaselineCommit: base}
					f.Candidate = &c
					s.candidates[f.ProjectID] = c
				}
			}
			if st.ReturnToTriage {
				st.Status = "done"
				f.Status = "waiting_triage"
				f.CurrentStage = st.ID
				if err := s.saveFlowLocked(&f); err != nil {
					s.mu.Unlock()
					return err
				}
				s.emitWorkflowEventLocked(&f, *st, "waiting_triage", st.Result)
				s.mu.Unlock()
				return nil
			}
			if st.HumanGate != "" {
				st.Status = "waiting_user"
				st.WaitReason = st.HumanGate
			} else {
				st.Status = "done"
			}
		}

		// Step 3: 检查同组是否全部收齐（不存在 pending/queued/dispatching/running/needs_ignition）。
		allSettled := true
		for _, idx := range group {
			st := f.Stages[idx]
			if st.Status == "pending" || isStageActiveStatus(st.Status) {
				allSettled = false
				break
			}
		}
		if !allSettled {
			if stepDirty {
				if err := s.saveFlowLocked(&f); err != nil {
					s.mu.Unlock()
					return err
				}
			}
			s.mu.Unlock()
			if needAnotherPass {
				continue
			}
			return nil
		}

		// 组内全部阶段均已到达终态，统一收齐判定！
		firstFailedIdx := -1
		firstGateIdx := -1
		var triageSummary strings.Builder
		for _, idx := range group {
			st := &f.Stages[idx]
			if st.Status == "blocked" {
				st.Status = "waiting_triage"
				if firstFailedIdx < 0 {
					firstFailedIdx = idx
				}
				fmt.Fprintf(&triageSummary, "[%s] %s; ", st.Label, worker.BoundedText(st.Result, 400))
			} else if st.Status == "waiting_user" && firstGateIdx < 0 {
				firstGateIdx = idx
			}
		}
		if firstFailedIdx >= 0 {
			f.Status = "waiting_triage"
			f.CurrentStage = f.Stages[firstFailedIdx].ID
			if err := s.saveFlowLocked(&f); err != nil {
				s.mu.Unlock()
				return err
			}
			s.emitWorkflowEventLocked(&f, f.Stages[firstFailedIdx], "waiting_triage", strings.TrimSpace(triageSummary.String()))
			s.mu.Unlock()
			return nil
		}
		if firstGateIdx >= 0 {
			gate := f.Stages[firstGateIdx]
			f.Status = "waiting_user"
			f.CurrentStage = gate.ID
			if err := s.saveFlowLocked(&f); err != nil {
				s.mu.Unlock()
				return err
			}
			s.emitWorkflowEventLocked(&f, gate, "waiting_user", firstString(gate.Result, "等待人工确认："+gate.Label))
			s.mu.Unlock()
			return nil
		}

		// 组内全部 pass，推入下一阶段或终态！
		lastGroupStage := f.Stages[group[len(group)-1]]
		next := nextPendingGroup(&f)
		if len(next) == 0 {
			f.Status = "completed"
			f.CurrentStage = ""
			if err := s.saveFlowLocked(&f); err != nil {
				s.mu.Unlock()
				return err
			}
			s.emitWorkflowEventLocked(&f, lastGroupStage, "finished", lastGroupStage.Result)
			s.mu.Unlock()
			return nil
		}
		if len(next) == 1 && f.Stages[next[0]].Role == "" {
			gate := &f.Stages[next[0]]
			gate.Status = "waiting_user"
			gate.WaitReason = firstString(gate.HumanGate, "accept")
			gate.DispatchID = lastGroupStage.DispatchID
			gate.Result = lastGroupStage.Result
			gate.Verdict = "pass"
			f.CurrentStage = gate.ID
			f.Status = "waiting_user"
			if err := s.saveFlowLocked(&f); err != nil {
				s.mu.Unlock()
				return err
			}
			s.emitWorkflowEventLocked(&f, *gate, "waiting_user", firstString(gate.Result, "等待人工确认："+gate.Label))
			s.mu.Unlock()
			return nil
		}
		for _, idx := range next {
			f.Stages[idx].Status = "queued"
		}
		f.CurrentStage = f.Stages[next[0]].ID
		if err := s.saveFlowLocked(&f); err != nil {
			s.mu.Unlock()
			return err
		}
		s.mu.Unlock()
		// 立即进入下一轮循环，自动派发下一阶段（或下一并发组）。
	}
	return nil
}

// stageReporting 冻结内容树或带基准/候选指纹的阶段必须回报改动文件清单与可核验的内容指纹，供验收与越界判定。
func stageReporting(scope protocol.VCSAndScope, freezeTree bool) protocol.ReportingSpec {
	if freezeTree || scope.BaselineCommit != "" || scope.CandidateTreeHash != "" {
		return protocol.ReportingSpec{RequireChangedFiles: true, RequireTreeHash: scope.BaselineCommit != "" || scope.CandidateTreeHash != ""}
	}
	return protocol.ReportingSpec{}
}

func (s *Control) sendStage(ctx context.Context, f Workflow, st WorkflowStage, agents defaults.AgentsConfig, proj defaults.Project, resumable bool) error {
	cctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()

	if st.HostID != "" {
		proj.PrimaryHost = st.HostID
	}
	q := f.buildTask(st, agents, proj)
	// 连续 standard CLI 阶段自动续接上一阶段会话（不满足条件时保持全新会话）。
	applyAutoResume(&q, &f, &st, resumable)
	q.Reporting = stageReporting(q.VCSAndScope, st.FreezeTree)

	var data json.RawMessage
	var err error
	if st.Surface == "desktop" && st.Harness == "" {
		err = errors.New(firstString(st.Warning, "桌面阶段缺少可用工具载体，请切换工具后重试"))
	} else {
		s.dispatchMu.Lock()
		data, err = s.dispatchLocked(cctx, q, true)
		s.dispatchMu.Unlock()
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	curFlow, ok := s.workflows[f.WorkflowID]
	if !ok {
		return nil
	}
	curFlow.Stages = slices.Clone(curFlow.Stages)
	var cur *WorkflowStage
	for i := range curFlow.Stages {
		if curFlow.Stages[i].ID == st.ID && curFlow.Stages[i].DispatchID == st.DispatchID {
			cur = &curFlow.Stages[i]
			break
		}
	}
	if cur == nil {
		return nil
	}
	_, known := s.tasks[st.DispatchID]
	if err != nil && !known {
		// 工作机明确拒绝或尚未建立派单记录：阶段直接进入 blocked 交由 triage 处理，绝不重复派单。
		cur.ResumeSameStage = false
		cur.Status = "blocked"
		cur.DispatchStatus = "failed"
		cur.Result = worker.BoundedText(err.Error(), 2048)
		cur.Verdict = "blocked"
		return s.saveFlowLocked(&curFlow)
	}
	if err != nil {
		cur.Result = "回执不明确，等待工作机对账。" + err.Error()
		return s.saveFlowLocked(&curFlow)
	}

	if st.Surface == "desktop" {
		var acc struct {
			IgnitionPrompt string `json:"ignition_prompt"`
		}
		_ = json.Unmarshal(data, &acc)
		cur.Status = "needs_ignition"
		cur.DispatchStatus = "needs_ignition"
		cur.IgnitionPrompt = firstString(acc.IgnitionPrompt, q.Payload.Prompt)
		cur.DesktopTarget = map[string]any{
			"harness":      st.Harness,
			"driver":       st.Driver,
			"model_id":     st.ModelID,
			"model_family": st.ModelFamily,
			"reasoning":    st.Reasoning,
			"host_id":      q.TargetHost,
			"isolation":    q.Execution.Isolation,
		}
		if e := s.saveFlowLocked(&curFlow); e != nil {
			return e
		}
		summary := fmt.Sprintf("桌面阶段 %s 已锁屏待点火（工具=%s，模型=%s，档位=%s，派单=%s）", cur.Label, st.Harness, firstString(st.ModelID, st.ModelFamily), st.Reasoning, cur.DispatchID)
		s.emitWorkflowEventLocked(&curFlow, *cur, "needs_ignition", summary)
		return nil
	}

	cur.ResumeSameStage = false
	cur.Status = "running"
	cur.DispatchStatus = "running"
	return s.saveFlowLocked(&curFlow)
}

// decisionEventLocked 以流程决策视角记录任务事件（续接所有者会话、当前阶段与阶段结论），序号变化时唤醒等待者。
func (s *Control) decisionEventLocked(t TaskView, decision string) {
	if f, ok := s.workflows[t.Request.WorkflowID]; ok {
		t.Request.OwnerSessionID = f.DecisionOwner
		if st := f.current(); st != nil {
			t.Request.StageID = st.ID
			if st.Verdict != "" {
				t.Event.StructuredResult = map[string]any{"verdict": st.Verdict}
			}
		}
	}
	seq := s.eventSeq
	s.recordTransitionLocked(t.Request.DispatchID, TaskView{}, false, t, decision)
	if seq != s.eventSeq {
		s.notifyWaitersLocked()
	}
}
