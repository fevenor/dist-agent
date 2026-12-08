package control

import (
	"errors"
	"net/http"
	"strconv"
	"time"

	"dist-agent/internal/protocol"
)

// eventsDefaultTimeout 与 eventsMaxTimeout 约束事件流长轮询时长。
const (
	eventsDefaultTimeout = 25 * time.Second
	eventsMaxTimeout     = 30 * time.Second
)

// eventsResponse 是 GET /local/events 的响应；events 始终为数组。
type eventsResponse struct {
	LatestSeq int64                 `json:"latest_seq"`
	Events    []TaskTransitionEvent `json:"events"`
}

// parseEventsSince 解析事件游标：缺省或 -1 表示只同步水位，其余必须是 -1 或非负整数。
func parseEventsSince(raw string) (int64, error) {
	if raw == "" {
		return -1, nil
	}
	value, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return 0, errors.New("since 必须为整数")
	}
	if value < -1 {
		return 0, errors.New("since 必须为 -1 或非负整数")
	}
	return value, nil
}

// parseEventsTimeout 解析长轮询时长：缺省 25 秒，0 表示立即返回，超过 30 秒截为 30 秒。
func parseEventsTimeout(raw string) (time.Duration, error) {
	if raw == "" {
		return eventsDefaultTimeout, nil
	}
	value, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return 0, errors.New("timeout_sec 必须为整数")
	}
	if value < 0 {
		return 0, errors.New("timeout_sec 不能为负数")
	}
	return time.Duration(min(value, int64(eventsMaxTimeout/time.Second))) * time.Second, nil
}

// events 提供轻量任务状态跃迁事件流。since 缺省或为 -1 时只同步水位、立即返回，
// 供插件启动时对齐游标而不重放历史；否则长轮询直到出现序号大于 since 的事件、超时或请求取消。
// since 超前于最新序号（如 control 重启后序号回退）时同样立即返回，由调用方回退游标。
func (s *Control) events(w http.ResponseWriter, r *http.Request) {
	since, err := parseEventsSince(r.URL.Query().Get("since"))
	if err != nil {
		localResult(w, nil, err)
		return
	}
	timeout, err := parseEventsTimeout(r.URL.Query().Get("timeout_sec"))
	if err != nil {
		localResult(w, nil, err)
		return
	}
	var (
		latest int64
		list   []TaskTransitionEvent
	)
	// 先取广播通道再读事件，保证读取之后到达的变更不会丢失唤醒。
	snapshot := func() <-chan struct{} {
		s.mu.Lock()
		defer s.mu.Unlock()
		ch := s.waitChannelLocked()
		latest, list = s.taskEventsSinceLocked(since)
		return ch
	}
	ch := snapshot()
	// 只同步水位、立即返回、游标超前或已有新事件时都不阻塞。
	if since >= 0 && timeout > 0 && since <= latest && len(list) == 0 {
		// 与 /local/wait 一致：总时长不因中途广播而重置。
		timer := time.NewTimer(timeout)
		defer timer.Stop()
		timedOut := false
		for !timedOut && len(list) == 0 {
			select {
			case <-ch:
				if r.Context().Err() != nil {
					// 请求已取消，不再写响应。
					return
				}
				ch = snapshot()
			case <-timer.C:
				snapshot()
				timedOut = true
			case <-r.Context().Done():
				// 请求已取消，不再写响应。
				return
			}
		}
	}
	if r.Context().Err() != nil {
		return
	}
	protocol.JSON(w, 200, eventsResponse{LatestSeq: latest, Events: list})
}
