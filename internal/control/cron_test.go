package control

import (
	"testing"
	"time"
)

func TestCronNext(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	for _, tc := range []struct{ expr, after, want string }{
		{"0 9,21 * * *", "2026-12-08T09:00:00", "2026-12-08T21:00:00"},
		{"*/15 9-10 * * 1-5", "2026-12-08T09:16:00", "2026-12-08T09:30:00"},
		{"1-50/7 0 * * *", "2026-12-08T00:08:10", "2026-12-08T00:15:00"},
		{"0 0 * * 7", "2026-12-08T00:00:00", "2026-12-13T00:00:00"},
		{"0 0 * * 0", "2026-12-08T00:00:00", "2026-12-13T00:00:00"},
		{"0 0 29 2 *", "2026-12-08T00:00:00", "2028-02-29T00:00:00"},
		{"0 0 9 * 1", "2026-12-08T00:00:00", "2026-12-09T00:00:00"},
	} {
		t.Run(tc.expr, func(t *testing.T) {
			c, e := ParseCron(tc.expr)
			if e != nil {
				t.Fatal(e)
			}
			after, _ := time.ParseInLocation("2006-01-02T15:04:05", tc.after, loc)
			if got := c.Next(after).Format("2006-01-02T15:04:05"); got != tc.want {
				t.Fatalf("got %s want %s", got, tc.want)
			}
		})
	}
}
func TestCronRejectsInvalid(t *testing.T) {
	for _, expr := range []string{"", "@daily", "* * * * * *", "60 * * * *", "* 24 * * *", "* * 0 * *", "* * * 13 *", "* * * * 8", "*/0 * * * *", "1--2 * * * *", "1, * * * *", "*/x * * * *", "9-2 * * * *", "* * * * ,"} {
		if _, e := ParseCron(expr); e == nil {
			t.Errorf("accepted %q", expr)
		}
	}
}
func TestCronImpossibleDate(t *testing.T) {
	c, e := ParseCron("0 0 31 2 *")
	if e != nil {
		t.Fatal(e)
	}
	if !c.Next(time.Now()).IsZero() {
		t.Fatal("impossible date")
	}
}
func TestCronDST(t *testing.T) {
	loc, e := time.LoadLocation("America/New_York")
	if e != nil {
		t.Skip(e)
	}
	c, _ := ParseCron("30 2 * * *")
	after := time.Date(2026, 3, 8, 0, 0, 0, 0, loc)
	if got := c.Next(after); got.Day() != 9 || got.Hour() != 2 {
		t.Fatal(got)
	}
}
