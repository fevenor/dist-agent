package control

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"dist-agent/internal/defaults"
	"dist-agent/internal/protocol"
	"dist-agent/internal/worker"
)

// 阶段完整报告：活跃流程存于 ~/.dist-agent/workflows/<workflow_id>/artifacts/<stage_id>-report.md（目录 0700、文件 0600），
// 随流程归档移入 workflows/archive/<workflow_id>/artifacts/，并与归档台账一起受 30 条 / 7 天裁剪约束。

func artifactDir(home, workflowID string) string {
	return filepath.Join(home, "workflows", workflowID, "artifacts")
}

// moveArtifactDir 把活跃流程的阶段报告目录移入归档目录；没有报告时静默跳过。
func moveArtifactDir(home, workflowID string) error {
	src := artifactDir(home, workflowID)
	if _, err := os.Stat(src); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	dst := filepath.Join(home, "workflows", "archive", workflowID, "artifacts")
	if err := os.MkdirAll(filepath.Dir(dst), 0700); err != nil {
		return err
	}
	if err := os.RemoveAll(dst); err != nil {
		return err
	}
	if err := os.Rename(src, dst); err != nil {
		return err
	}
	// 顺手移除已清空的活跃流程目录 workflows/<workflowID>/，不留空目录堆积。
	_ = os.Remove(filepath.Dir(src))
	return nil
}

// writeStageReport 把阶段完整产出写入流程目录，返回相对流程目录的标准路径（artifacts/<stage_id>-report.md）。
func writeStageReport(home, workflowID, stageID, summary string) (string, error) {
	if !defaults.ValidID(workflowID) || !defaults.ValidID(stageID) {
		return "", errors.New("非法的流程或阶段标识")
	}
	dir := artifactDir(home, workflowID)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	if err := worker.AtomicWrite(filepath.Join(dir, stageID+"-report.md"), []byte(summary), 0600); err != nil {
		return "", err
	}
	return filepath.ToSlash(filepath.Join("artifacts", stageID+"-report.md")), nil
}

// resolveArtifact 定位阶段报告：先查活跃流程目录，再查归档目录；解析软链后的真实路径必须仍在 workflows/ 下。
func (s *Control) resolveArtifact(workflowID, stageID string) (string, error) {
	if !defaults.ValidID(workflowID) || !defaults.ValidID(stageID) {
		return "", errors.New("需要合法 workflow_id 和 stage_id")
	}
	root := filepath.Join(s.Home, "workflows")
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", os.ErrNotExist
	}
	for _, p := range []string{
		filepath.Join(root, workflowID, "artifacts", stageID+"-report.md"),
		filepath.Join(root, "archive", workflowID, "artifacts", stageID+"-report.md"),
	} {
		real, err := filepath.EvalSymlinks(p)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return "", err
		}
		rel, err := filepath.Rel(realRoot, real)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return "", errors.New("报告路径越出流程目录")
		}
		info, err := os.Stat(real)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		return real, nil
	}
	return "", os.ErrNotExist
}

// stageSessionKey 标识阶段绑定的执行会话兼容键（主机 + 规范工具 + 具体模型），相同才允许同阶段续接。
func stageSessionKey(st WorkflowStage) string {
	return strings.Join([]string{st.HostID, defaults.CanonicalHarnessName(st.Harness), st.ModelID}, "|")
}

// recordStageCompletionLocked 在阶段收齐执行事实时记录会话编号，并把非空摘要完整落盘为阶段报告。
// 报告写入失败不影响阶段结论本身（artifact_path 留空），调用方持有 s.mu。
func (s *Control) recordStageCompletionLocked(workflowID string, st *WorkflowStage, t TaskView) {
	st.SessionID = t.Event.SessionID
	if t.Event.SessionID != "" {
		st.LastSessionID = t.Event.SessionID
		st.LastSessionKey = stageSessionKey(*st)
	}
	if strings.TrimSpace(t.Event.Summary) == "" {
		return
	}
	if path, err := writeStageReport(s.Home, workflowID, st.ID, t.Event.Summary); err == nil {
		st.ArtifactPath = path
	}
}

// applyAutoResume 支持三种自动续接：
// 1. 同阶段超时原地续接（st.ResumeSameStage）：承接当前阶段原会话，精简续接提示避免重复塞入整段初始任务；
// 2. 同阶段返工/增量复审续接（st.Attempts > 1 且保留 LastSessionID 且主机/工具/模型未变）：
//    - standard 阶段续接自身上一轮会话；
//    - independent_ro 审查阶段首审保持 new_clean 与实现隔离，后续复审续接本流程上一轮审查者自己的会话（zero_spoiler 绝不续接）；
// 3. 连续 standard CLI 跨阶段续接：同主机 / 工具 / 模型、前序 done 且留有会话编号、本阶段首次派单且入口支持续接。
func applyAutoResume(q *protocol.TaskDispatch, f *Workflow, st *WorkflowStage, targetResumes bool) {
	if st.ResumeSameStage && targetResumes && q.Mode == "background" && q.SessionMode == "new" && st.Surface == "cli" && !st.Independent && st.SessionID != "" {
		q.SessionMode = "resume"
		q.SessionID = st.SessionID
		q.Payload.Prompt = "当前阶段：" + st.Label + "\n" + st.Note
		return
	}
	isolation := ""
	if q.Execution != nil {
		isolation = q.Execution.Isolation
	}
	if targetResumes && q.Mode == "background" && st.Surface == "cli" && st.Attempts > 1 &&
		st.LastSessionID != "" && st.LastSessionKey != "" && st.LastSessionKey == stageSessionKey(*st) &&
		isolation != "zero_spoiler" && (q.SessionMode == "new" || q.SessionMode == "new_clean") {
		if !st.Independent {
			q.SessionMode = "resume"
			q.SessionID = st.LastSessionID
			if strings.TrimSpace(st.Note) != "" {
				q.Payload.Prompt = "【同阶段返工续接】当前阶段：" + st.Label + "\n" + st.Note + "\n\n" + q.Payload.Prompt
			}
			return
		}
		if isolation == "independent_ro" {
			q.SessionMode = "resume"
			q.SessionID = st.LastSessionID
			q.Payload.Prompt = "【增量复审 · 续接上一轮独立审查会话】请基于你此前独立审查已建立的上下文，聚焦核验本轮增量改动与返工说明，未受影响模块不必重复全量重跑。\n" + q.Payload.Prompt
			return
		}
	}
	if !targetResumes || q.Mode != "background" || q.SessionMode != "new" || st.Surface != "cli" || st.Independent || st.Attempts != 1 || st.ModelID == "" {
		return
	}
	idx := -1
	for i := range f.Stages {
		if f.Stages[i].ID == st.ID {
			idx = i
			break
		}
	}
	if idx <= 0 {
		return
	}
	// 跳过从未执行过的纯人工关口与被跳过的可选阶段，取最近一个真正跑过的阶段。
	prev := (*WorkflowStage)(nil)
	for i := idx - 1; i >= 0; i-- {
		cand := &f.Stages[i]
		if cand.Role == "" || cand.Status == "skipped" {
			continue
		}
		prev = cand
		break
	}
	if prev == nil || prev.Surface != "cli" || prev.Independent || prev.Status != "done" || prev.SessionID == "" {
		return
	}
	if prev.HostID != st.HostID || prev.Harness != st.Harness || prev.ModelID != st.ModelID {
		return
	}
	q.SessionMode = "resume"
	q.SessionID = prev.SessionID
}
