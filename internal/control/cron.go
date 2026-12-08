package control

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"
)

type CronSpec struct {
	fields [5]map[int]bool
	wild   [5]bool
}

// ParseCron 支持标准五段表达式；日与周均受限时按 Unix Cron 的“或”匹配。
func ParseCron(expr string) (*CronSpec, error) {
	parts := strings.Fields(expr)
	if len(parts) != 5 {
		return nil, fmt.Errorf("Cron 必须是五段（分 时 日 月 周），不支持宏或秒字段")
	}
	c := &CronSpec{}
	bounds := [5][2]int{{0, 59}, {0, 23}, {1, 31}, {1, 12}, {0, 7}}
	for i, part := range parts {
		c.fields[i] = map[int]bool{}
		c.wild[i] = strings.HasPrefix(part, "*")
		for _, item := range strings.Split(part, ",") {
			base, stepText, stepped := strings.Cut(item, "/")
			step := 1
			var err error
			if stepped {
				step, err = strconv.Atoi(stepText)
				if err != nil || step <= 0 || strings.ContainsAny(stepText, "+-") {
					return nil, fmt.Errorf("Cron 第 %d 段步长非法", i+1)
				}
			}
			lo, hi := bounds[i][0], bounds[i][1]
			if base != "*" {
				a, b, ranged := strings.Cut(base, "-")
				lo, err = strconv.Atoi(a)
				if err != nil || strings.ContainsAny(a, "+-") {
					return nil, fmt.Errorf("Cron 第 %d 段非法", i+1)
				}
				hi = lo
				if ranged {
					hi, err = strconv.Atoi(b)
					if strings.ContainsAny(b, "+-") {
						return nil, fmt.Errorf("Cron 范围非法")
					}
				} else if stepped {
					hi = bounds[i][1]
				}
				if err != nil || lo < bounds[i][0] || hi > bounds[i][1] || hi < lo {
					return nil, fmt.Errorf("Cron 第 %d 段超出范围", i+1)
				}
			}
			for n := lo; n <= hi; {
				v := n
				if i == 4 && v == 7 {
					v = 0
				}
				c.fields[i][v] = true
				if step > hi-n {
					break
				}
				n += step
			}
		}
	}
	return c, nil
}

func (c *CronSpec) matches(t time.Time) bool {
	dom, dow := c.fields[2][t.Day()], c.fields[4][int(t.Weekday())]
	day := dom && dow
	if !c.wild[2] && !c.wild[4] {
		day = dom || dow
	}
	return c.fields[0][t.Minute()] && c.fields[1][t.Hour()] && day && c.fields[3][int(t.Month())]
}

// Next 使用调用方时区；无可达日期时返回零值，避免无界搜索。
func (c *CronSpec) Next(after time.Time) time.Time {
	t := after.Truncate(time.Minute).Add(time.Minute)
	end := after.AddDate(8, 0, 0)
	for t.Before(end) {
		if c.matches(t) {
			return t
		}
		t = t.Add(time.Minute)
	}
	return time.Time{}
}

func (s *Control) runCron(ctx context.Context) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			s.mu.Lock()
			due := !s.nextSync.IsZero() && !now.Before(s.nextSync)
			if due {
				s.lastSync = now
				s.nextSync = s.cron.Next(now)
			}
			s.mu.Unlock()
			if !due {
				continue
			}
			if err := s.BuildBundles(); err != nil {
				s.notice("control-local", "同步打包失败: "+err.Error())
			} else {
				for _, id := range s.targets("") {
					if err := s.syncHost(ctx, id, false); err != nil {
						s.notice(id, "定时同步失败: "+err.Error())
					}
				}
			}
			if err := s.cleanOrphanTmp(now); err != nil {
				s.notice("control-local", "临时目录清理失败: "+err.Error())
			}
		}
	}
}
