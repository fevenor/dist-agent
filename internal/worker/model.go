package worker

import (
	"strconv"
	"strings"

	"dist-agent/internal/defaults"
	"dist-agent/internal/protocol"
)

// DSH 和 ACP 入口通过补丁或会话选项绑定模型，固定的 custom 入口由模板自行选择模型。
func withModel(t defaults.AgentTemplate, p *protocol.Execution) defaults.AgentTemplate {
	if p.ModelID == "" || isACPTransport("", t) {
		return t
	}
	bind := func(args []string) []string {
		if len(args) == 0 {
			return nil
		}
		args = append([]string(nil), args...)
		switch p.Runtime {
		case "codex":
			// 原模板可能已经固定 -m 或独立 -c 设置。替换对应值，不重复传同一个开关。
			args = replaceModel(args, "-m", p.ModelID)
			if p.Reasoning != "" {
				v := "model_reasoning_effort=" + strconv.Quote(p.Reasoning)
				for i := 1; i < len(args); i++ {
					if (args[i-1] == "-c" || args[i-1] == "--config") && strings.HasPrefix(args[i], "model_reasoning_effort=") {
						args[i] = v
						return args
					}
				}
				args = commandOptions(args, []string{"-c", v})
			}
		case "agy":
			args = replaceModel(args, "--model", p.ModelID)
			if p.Reasoning != "" {
				args = commandOption(args, "--effort", p.Reasoning)
			}
		}
		return args
	}
	t.Cmd = bind(t.Cmd)
	t.ResumeCmd = bind(t.ResumeCmd)
	return t
}

func replaceModel(args []string, flag, value string) []string {
	for i := 1; i < len(args); i++ {
		if (args[i] == "--model" || args[i] == "-m") && i+1 < len(args) {
			args[i+1] = value
			return args
		}
		if strings.HasPrefix(args[i], "--model=") {
			args[i] = "--model=" + value
			return args
		}
	}
	return commandOption(args, flag, value)
}
