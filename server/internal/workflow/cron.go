package workflow

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Cron 是五段式计划：分 时 日 月 星期。支持 *、列表、范围和步长；星期 0 和 7 都是周日。
type Cron struct {
	fields [5]uint64
	// 日和星期都有限制时，满足任一个就算（标准 cron 的规则）。
	anyDay bool
	loc    *time.Location
}

var cronRanges = [5][2]int{{0, 59}, {0, 23}, {1, 31}, {1, 12}, {0, 7}}

func ParseCron(expr, timezone string) (*Cron, error) {
	if timezone == "" {
		timezone = "UTC"
	}
	loc, err := time.LoadLocation(timezone)
	if err != nil || timezone == "Local" {
		return nil, fmt.Errorf("不认识的时区 %q", timezone)
	}
	parts := strings.Fields(expr)
	if len(parts) != 5 {
		return nil, errors.New("计划要写成五段：分 时 日 月 星期")
	}
	c := &Cron{loc: loc, anyDay: parts[2][0] != '*' && parts[4][0] != '*'}
	for i, p := range parts {
		if c.fields[i], err = cronField(p, cronRanges[i][0], cronRanges[i][1]); err != nil {
			return nil, fmt.Errorf("计划第 %d 段 %q：%w", i+1, p, err)
		}
	}
	if c.fields[4]&(1<<7) != 0 {
		c.fields[4] |= 1
	}
	if c.Next(time.Now()).IsZero() {
		return nil, errors.New("这个计划永远不会触发")
	}
	return c, nil
}

func cronField(text string, low, high int) (uint64, error) {
	var bits uint64
	for _, item := range strings.Split(text, ",") {
		span, stepText, hasStep := strings.Cut(item, "/")
		step := 1
		if hasStep {
			n, err := strconv.Atoi(stepText)
			if err != nil || n < 1 || n > 1000 {
				return 0, errors.New("步长无效")
			}
			step = n
		}
		from, to := low, high
		if span != "*" {
			a, b, isRange := strings.Cut(span, "-")
			n, err := strconv.Atoi(a)
			if err != nil {
				return 0, errors.New("只能用数字")
			}
			from = n
			if isRange {
				if to, err = strconv.Atoi(b); err != nil {
					return 0, errors.New("只能用数字")
				}
			} else if !hasStep {
				to = from
			}
		}
		if from < low || to > high || from > to {
			return 0, fmt.Errorf("要在 %d–%d 之间", low, high)
		}
		for i := from; i <= to; i += step {
			bits |= 1 << i
		}
	}
	return bits, nil
}

// Next 返回 after 之后的下一次触发；五年内没有则返回零值。
// 夏令时跳过的时刻不触发，重复的时刻只触发一次。
func (c *Cron) Next(after time.Time) time.Time {
	has := func(i, v int) bool { return c.fields[i]&(1<<v) != 0 }
	start := after.In(c.loc)
	day := time.Date(start.Year(), start.Month(), start.Day(), 12, 0, 0, 0, c.loc) // 用中午推进日期：有的时区在零点拨表，零点可能不存在
	for range 366 * 5 {
		dom, dow := has(2, day.Day()), has(4, int(day.Weekday()))
		match := dom && dow
		if c.anyDay {
			match = dom || dow
		}
		if match && has(3, int(day.Month())) {
			for h := range 24 {
				if !has(1, h) {
					continue
				}
				for m := range 60 {
					if !has(0, m) {
						continue
					}
					t := time.Date(day.Year(), day.Month(), day.Day(), h, m, 0, 0, c.loc)
					if t.Hour() == h && t.Minute() == m && t.After(after) {
						return t.UTC()
					}
				}
			}
		}
		day = time.Date(day.Year(), day.Month(), day.Day()+1, 12, 0, 0, 0, c.loc)
	}
	return time.Time{}
}
