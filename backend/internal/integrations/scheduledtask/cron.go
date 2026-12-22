package scheduledtask

import (
	"errors"
	"strconv"
	"strings"
	"time"
)

const (
	ScheduleTypeCron = "cron"
	ScheduleTypeOnce = "once"
)

var (
	ErrInvalidRunAt = errors.New("invalid scheduled run_at")
	ErrRunAtInPast  = errors.New("scheduled run_at is in the past")
	ErrRunAtTooFar  = errors.New("scheduled run_at exceeds five years")
)

type field struct {
	allowed  map[int]bool
	wildcard bool
}
type Schedule struct{ minute, hour, day, month, weekday field }

// ParseOneShotRunAt parses a one-shot schedule timestamp in Asia/Shanghai.
// Accepted formats are "YYYY-MM-DD HH:MM", "YYYY-MM-DDTHH:MM", and RFC3339
// with zero seconds. The timestamp must be strictly after now and within five years.
func ParseOneShotRunAt(raw string, now time.Time) (time.Time, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return time.Time{}, ErrInvalidRunAt
	}
	location, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		return time.Time{}, err
	}
	var parsed time.Time
	switch {
	case len(trimmed) == len("2006-01-02 15:04") && trimmed[10] == ' ':
		parsed, err = time.ParseInLocation("2006-01-02 15:04", trimmed, location)
	case len(trimmed) == len("2006-01-02T15:04") && trimmed[10] == 'T':
		parsed, err = time.ParseInLocation("2006-01-02T15:04", trimmed, location)
	default:
		parsed, err = time.Parse(time.RFC3339, trimmed)
		if err == nil {
			parsed = parsed.In(location)
		}
	}
	if err != nil || parsed.Second() != 0 || parsed.Nanosecond() != 0 {
		return time.Time{}, ErrInvalidRunAt
	}
	nowInLoc := now.In(location)
	if !parsed.After(nowInLoc) {
		return time.Time{}, ErrRunAtInPast
	}
	if parsed.After(nowInLoc.AddDate(5, 0, 0)) {
		return time.Time{}, ErrRunAtTooFar
	}
	return parsed, nil
}

func Parse(expression string) (Schedule, error) {
	parts := strings.Fields(expression)
	if len(parts) != 5 {
		return Schedule{}, errors.New("cron must contain five fields")
	}
	ranges := [5][2]int{{0, 59}, {0, 23}, {1, 31}, {1, 12}, {0, 7}}
	fields := make([]field, 5)
	for i := range parts {
		parsed, err := parseField(parts[i], ranges[i][0], ranges[i][1], i == 4)
		if err != nil {
			return Schedule{}, err
		}
		fields[i] = parsed
	}
	return Schedule{fields[0], fields[1], fields[2], fields[3], fields[4]}, nil
}

func parseField(raw string, minValue, maxValue int, sundayAlias bool) (field, error) {
	result := field{allowed: map[int]bool{}, wildcard: raw == "*"}
	for _, item := range strings.Split(raw, ",") {
		step := 1
		base := item
		if strings.Contains(item, "/") {
			pieces := strings.Split(item, "/")
			if len(pieces) != 2 {
				return field{}, errors.New("invalid cron step")
			}
			base = pieces[0]
			var err error
			step, err = strconv.Atoi(pieces[1])
			if err != nil || step < 1 {
				return field{}, errors.New("invalid cron step")
			}
		}
		start, end := minValue, maxValue
		if base != "*" {
			bounds := strings.Split(base, "-")
			var err error
			start, err = strconv.Atoi(bounds[0])
			if err != nil {
				return field{}, errors.New("invalid cron value")
			}
			end = start
			if len(bounds) == 2 {
				end, err = strconv.Atoi(bounds[1])
			}
			if len(bounds) > 2 || err != nil {
				return field{}, errors.New("invalid cron range")
			}
		}
		if start < minValue || end > maxValue || start > end {
			return field{}, errors.New("cron value out of range")
		}
		for value := start; value <= end; value += step {
			if sundayAlias && value == 7 {
				value = 0
				result.allowed[value] = true
				break
			}
			result.allowed[value] = true
		}
	}
	if len(result.allowed) == 0 {
		return field{}, errors.New("empty cron field")
	}
	return result, nil
}

func (s Schedule) matches(t time.Time) bool {
	if !s.minute.allowed[t.Minute()] || !s.hour.allowed[t.Hour()] || !s.month.allowed[int(t.Month())] {
		return false
	}
	day, weekday := s.day.allowed[t.Day()], s.weekday.allowed[int(t.Weekday())]
	if !s.day.wildcard && !s.weekday.wildcard {
		return day || weekday
	}
	return day && weekday
}

func (s Schedule) Next(after time.Time) (time.Time, error) {
	candidate := after.Truncate(time.Minute).Add(time.Minute)
	limit := candidate.AddDate(5, 0, 0)
	for candidate.Before(limit) {
		if s.matches(candidate) {
			return candidate, nil
		}
		candidate = candidate.Add(time.Minute)
	}
	return time.Time{}, errors.New("cron has no occurrence within five years")
}
