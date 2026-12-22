package scheduledtask

import (
	"errors"
	"testing"
	"time"
)

func TestCronNext(t *testing.T) {
	location, _ := time.LoadLocation("Asia/Shanghai")
	schedule, err := Parse("0 9 * * 1-5")
	if err != nil {
		t.Fatal(err)
	}
	next, err := schedule.Next(time.Date(2026, 8, 7, 9, 1, 0, 0, location))
	if err != nil {
		t.Fatal(err)
	}
	if want := "2026-08-10T09:00:00+08:00"; next.Format(time.RFC3339) != want {
		t.Fatalf("got %s want %s", next.Format(time.RFC3339), want)
	}
}

func TestCronRejectsInvalidInput(t *testing.T) {
	for _, value := range []string{"* * * *", "60 * * * *", "* * * * */0"} {
		if _, err := Parse(value); err == nil {
			t.Fatalf("expected %q to fail", value)
		}
	}
}

func TestParseOneShotRunAt(t *testing.T) {
	location, _ := time.LoadLocation("Asia/Shanghai")
	now := time.Date(2026, 12, 14, 16, 17, 30, 0, location)

	for _, tc := range []struct {
		raw  string
		want string
	}{
		{"2026-12-22 09:00", "2026-12-22T09:00:00+08:00"},
		{"2027-01-07T09:00", "2027-01-07T09:00:00+08:00"},
		{"2027-01-20T09:00:00+08:00", "2027-01-20T09:00:00+08:00"},
		{"2027-01-20T01:00:00Z", "2027-01-20T09:00:00+08:00"},
	} {
		parsed, err := ParseOneShotRunAt(tc.raw, now)
		if err != nil {
			t.Fatalf("ParseOneShotRunAt(%q) failed: %v", tc.raw, err)
		}
		if parsed.Format(time.RFC3339) != tc.want {
			t.Fatalf("ParseOneShotRunAt(%q) = %s want %s", tc.raw, parsed.Format(time.RFC3339), tc.want)
		}
	}

	for _, tc := range []struct {
		raw     string
		wantErr error
	}{
		{"2026-01-07 09:00", ErrRunAtInPast},
		{"2026-12-14 16:17", ErrRunAtInPast},
		{"2026-02-29 09:00", ErrInvalidRunAt},
		{"2027-04-31 09:00", ErrInvalidRunAt},
		{"2027-01-07T09:00:30+08:00", ErrInvalidRunAt},
		{"not-a-date", ErrInvalidRunAt},
		{"", ErrInvalidRunAt},
		{"2032-01-01 09:00", ErrRunAtTooFar},
	} {
		_, err := ParseOneShotRunAt(tc.raw, now)
		if !errors.Is(err, tc.wantErr) {
			t.Fatalf("ParseOneShotRunAt(%q) err=%v want %v", tc.raw, err, tc.wantErr)
		}
	}
}
