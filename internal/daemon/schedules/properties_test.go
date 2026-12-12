package schedules

import (
	"fmt"
	"math"
	"testing"
	"time"
	_ "time/tzdata"

	"wada-desktop-go/internal/protocol"
)

func TestCronMatchesMinuteSearch(t *testing.T) {
	for _, zone := range []string{"America/New_York", "Australia/Lord_Howe"} {
		loc, err := time.LoadLocation(zone)
		if err != nil {
			t.Fatal(err)
		}
		for _, date := range []string{"2026-03-08", "2026-11-01", "2026-04-05", "2026-10-04"} {
			day, err := time.ParseInLocation("2006-01-02", date, loc)
			if err != nil {
				t.Fatal(err)
			}
			for hour := 0; hour < 5; hour++ {
				c, err := ParseCron(fmt.Sprintf("15 %d * * *", hour))
				if err != nil {
					t.Fatal(err)
				}
				for m := 0; m < 240; m += 7 {
					start := day.Add(time.Duration(m) * time.Minute)
					want := start.Add(time.Minute)
					for want.Hour() != hour || want.Minute() != 15 {
						want = want.Add(time.Minute)
					}
					if got := c.Next(start); !got.Equal(want) {
						t.Fatalf("%s after %v got %v want %v", zone, start, got, want)
					}
				}
			}
		}
	}
}

func FuzzCronStep(f *testing.F) {
	f.Add(1, math.MaxInt)
	f.Add(0, 7)
	f.Fuzz(func(t *testing.T, start, step int) {
		if step <= 0 {
			return
		}
		start = int(uint(start) % 60)
		mask, err := parseField(fmt.Sprintf("%d/%d", start, step), 0, 59)
		if err != nil {
			t.Fatal(err)
		}
		for i := range 60 {
			if (mask&(1<<i) != 0) != (i >= start && (i-start)%step == 0) {
				t.Fatalf("wrong membership at %d", i)
			}
		}
	})
}

// bcf55c6, abf99a7: restarts preserve the interval and manual runs preserve NextRun.
func FuzzResume(f *testing.F) {
	f.Add(uint16(60), int32(0), true, false)
	f.Add(uint16(1), int32(5), false, true)
	f.Fuzz(func(t *testing.T, minutes uint16, offset int32, stored, ran bool) {
		now := time.Unix(1800000000, 0)
		d := (time.Duration(minutes) + 1) * time.Minute
		due := now.Add(time.Duration(offset) * time.Millisecond)
		sc := protocol.Schedule{ScheduleSpec: protocol.ScheduleSpec{Every: d.String()}, Created: due.Add(-d).UnixMilli()}
		if ran {
			sc.LastRun = sc.Created
			sc.Created -= 1000
		}
		if stored {
			sc.NextRun = due.UnixMilli()
			sc.LastRun = now.UnixMilli()
		}
		var s Service
		want := max(due.UnixMilli(), now.UnixMilli())
		if got := s.resume(sc, now); got != want {
			t.Fatalf("resume=%d want %d", got, want)
		}
		sc.Paused = true
		if s.resume(sc, now) != 0 {
			t.Fatal("paused schedule resumed")
		}
	})
}
