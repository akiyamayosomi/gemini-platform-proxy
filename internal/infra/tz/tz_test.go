package tz

import (
	"bytes"
	"log"
	"strings"
	"sync"
	"testing"
	"time"
)

func resetDefaultTimezone(t *testing.T) {
	t.Helper()
	t.Cleanup(func() {
		_, _, _ = Set(DefaultTimezone)
	})
}

func TestDefaultAndValidate(t *testing.T) {
	resetDefaultTimezone(t)

	if Name() != DefaultTimezone {
		t.Fatalf("default Name() = %q, want %q", Name(), DefaultTimezone)
	}
	if Location() == nil || Location().String() != DefaultTimezone {
		t.Fatalf("default Location() = %v, want %q", Location(), DefaultTimezone)
	}

	loc, name, err := Validate("")
	if err != nil || name != DefaultTimezone || loc == nil {
		t.Fatalf("Validate(\"\") = (%v, %q, %v), want %q", loc, name, err, DefaultTimezone)
	}
	loc, name, err = Validate("   Asia/Tokyo  ")
	if err != nil || name != "Asia/Tokyo" || loc == nil {
		t.Fatalf("Validate(Asia/Tokyo) = (%v, %q, %v)", loc, name, err)
	}
	for _, bad := range []string{"Local", "local", "LOCAL", "Invalid/Zone", "Mars/Olympus"} {
		if _, _, err := Validate(bad); err == nil {
			t.Fatalf("Validate(%q) expected error, got nil", bad)
		}
	}
}

func TestSetAndOffsetLabel(t *testing.T) {
	resetDefaultTimezone(t)

	winter := time.Date(2026, 1, 15, 12, 0, 0, 0, time.UTC)
	summer := time.Date(2026, 7, 15, 12, 0, 0, 0, time.UTC)

	cases := []struct {
		tz         string
		moment     time.Time
		wantLabel  string
		wantFormat string
	}{
		{"Asia/Shanghai", winter, "UTC+8", "2026-01-15 20:00:00"},
		{"UTC", winter, "UTC", "2026-01-15 12:00:00"},
		{"Asia/Kolkata", winter, "UTC+5:30", "2026-01-15 17:30:00"},
		{"Asia/Kathmandu", winter, "UTC+5:45", "2026-01-15 17:45:00"},
		{"America/New_York", winter, "UTC-5", "2026-01-15 07:00:00"},
		{"America/New_York", summer, "UTC-4", "2026-07-15 08:00:00"},
	}

	for _, tc := range cases {
		if _, canon, err := Set(tc.tz); err != nil || canon != tc.tz {
			t.Fatalf("Set(%q) = (%q, %v)", tc.tz, canon, err)
		}
		if got := OffsetLabel(tc.moment); got != tc.wantLabel {
			t.Errorf("tz=%s OffsetLabel = %q, want %q", tc.tz, got, tc.wantLabel)
		}
		if got := Format(tc.moment, "2006-01-02 15:04:05"); got != tc.wantFormat {
			t.Errorf("tz=%s Format = %q, want %q", tc.tz, got, tc.wantFormat)
		}
		if got := Unix(tc.moment.Unix()).Format("2006-01-02 15:04:05"); got != tc.wantFormat {
			t.Errorf("tz=%s Unix = %q, want %q", tc.tz, got, tc.wantFormat)
		}
		if got := In(tc.moment).Format("2006-01-02 15:04:05"); got != tc.wantFormat {
			t.Errorf("tz=%s In = %q, want %q", tc.tz, got, tc.wantFormat)
		}
	}
}

func TestLogWriterHotTimezoneSwitchAndLineFormatting(t *testing.T) {
	resetDefaultTimezone(t)

	var buf bytes.Buffer
	w := NewLogWriter(&buf)
	l := log.New(w, "", 0)

	if _, _, err := Set("UTC"); err != nil {
		t.Fatal(err)
	}
	l.Printf("first line")
	firstLine := strings.TrimSpace(buf.String())

	buf.Reset()
	if _, _, err := Set("Asia/Tokyo"); err != nil {
		t.Fatal(err)
	}
	l.Printf("second line")
	secondLine := strings.TrimSpace(buf.String())

	if !strings.HasSuffix(firstLine, " first line") || !strings.HasSuffix(secondLine, " second line") {
		t.Fatalf("unexpected log format: first=%q second=%q", firstLine, secondLine)
	}
	t1, err := time.Parse("2006/01/02 15:04:05", firstLine[:19])
	if err != nil {
		t.Fatalf("parse first timestamp %q: %v", firstLine, err)
	}
	t2, err := time.Parse("2006/01/02 15:04:05", secondLine[:19])
	if err != nil {
		t.Fatalf("parse second timestamp %q: %v", secondLine, err)
	}
	// Asia/Tokyo (UTC+9) 墙钟比 UTC 快 9 小时（允许执行期间跨越几秒）。
	diff := t2.Sub(t1)
	if diff < 8*time.Hour+59*time.Minute || diff > 9*time.Hour+1*time.Minute {
		t.Fatalf("expected ~9h wall-clock jump after switching UTC -> Asia/Tokyo, got %v (first=%q second=%q)", diff, firstLine, secondLine)
	}

	// 验证分片写入不重复加时间戳前缀，多行写入每行均有前缀。
	buf.Reset()
	if n, err := w.Write([]byte("part1-")); err != nil || n != 6 {
		t.Fatalf("Write part1: n=%d err=%v", n, err)
	}
	if n, err := w.Write([]byte("part2\nline2\n")); err != nil || n != 12 {
		t.Fatalf("Write part2: n=%d err=%v", n, err)
	}
	lines := strings.Split(strings.TrimSuffix(buf.String(), "\n"), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected 2 lines, got %d: %q", len(lines), buf.String())
	}
	if !strings.HasSuffix(lines[0], " part1-part2") || !strings.HasSuffix(lines[1], " line2") {
		t.Fatalf("fragment/multiline prefix mismatch: %q", lines)
	}
}

func TestTimezoneConcurrencySafety(t *testing.T) {
	resetDefaultTimezone(t)

	var sink bytes.Buffer
	w := NewLogWriter(&sink)
	zones := []string{"Asia/Shanghai", "UTC", "America/New_York", "Asia/Kolkata", "Asia/Tokyo"}

	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := range 50 {
				_, _, _ = Set(zones[(id+j)%len(zones)])
				now := Now()
				_ = Name()
				_ = Location()
				_ = OffsetLabel(now)
				_ = Format(now, time.RFC3339)
				_, _ = w.Write([]byte("concurrent line\n"))
			}
		}(i)
	}
	wg.Wait()
}
