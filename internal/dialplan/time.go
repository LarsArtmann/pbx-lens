package dialplan

import (
	"regexp"
	"strconv"
	"strings"
	"time"

	errorfamily "github.com/larsartmann/go-error-family"
)

const (
	whenLayout       = "2006-01-02T15:04"
	whenShape        = `^[0-9]{4}-[0-9]{2}-[0-9]{2}[T ][0-9]{2}:[0-9]{2}$`
	whenLayoutSpaced = "2006-01-02 15:04"
	weekdayOfSunday  = 1
)

// ParseWhen parses "YYYY-MM-DDTHH:MM" (or with a space between date and
// time) as the wall clock a call is evaluated at. Only the date and the
// minute are read afterwards, so the instant carries no zone semantics. An
// impossible date, or an hour or minute out of range, is an input error.
func ParseWhen(value string) (time.Time, error) {
	if regexp.MustCompile(whenShape).MatchString(value) {
		for _, layout := range [...]string{whenLayout, whenLayoutSpaced} {
			if at, err := time.Parse(layout, value); err == nil && at.Year() > 0 {
				return at, nil
			}
		}
	}

	return time.Time{}, errorfamily.NewRejection(codeBadWhen, "not a valid date-time, expected YYYY-MM-DD HH:MM")
}

// FormatWhen renders an evaluation instant the way the simulator reports it:
// date, minute, and the engine's day of the week (1=Sun..7=Sat).
func FormatWhen(at time.Time) string {
	return at.Format(whenLayout) + " wday=" + strconv.Itoa(engineWeekday(at))
}

// engineWeekday is the day of the week as the engine's date-time check
// numbers it: 1=Sunday .. 7=Saturday.
func engineWeekday(at time.Time) int {
	return int(at.Weekday()) + weekdayOfSunday
}

// timeField is a date-time attribute of the engine's condition check that
// the simulator evaluates.
type timeField uint8

const (
	fieldWeekday timeField = iota + 1
	fieldHour
	fieldMinute
	fieldMonthDay
	fieldMonth
)

func (f timeField) value(at time.Time) int {
	switch f {
	case fieldWeekday:
		return engineWeekday(at)
	case fieldHour:
		return at.Hour()
	case fieldMinute:
		return at.Minute()
	case fieldMonthDay:
		return at.Day()
	case fieldMonth:
		return int(at.Month())
	default:
		return 0
	}
}

// timeFieldOf maps an attribute name onto the field it ranges over.
func timeFieldOf(name string) (timeField, bool) {
	switch name {
	case "wday":
		return fieldWeekday, true
	case "hour":
		return fieldHour, true
	case "minute":
		return fieldMinute, true
	case "mday":
		return fieldMonthDay, true
	case "mon":
		return fieldMonth, true
	default:
		return 0, false
	}
}

// isUnmodelledTimeAttr reports whether the name is a date-time attribute
// the engine evaluates but the simulator does not.
func isUnmodelledTimeAttr(name string) bool {
	switch name {
	case "year", "yday", "week", "mweek", "minute-of-day", "hour12", "mipm", "time-of-day", "tz":
		return true
	default:
		return false
	}
}

// rangeContains reports whether the instant's value matches spec the way
// the engine's number comparison does: a comma list of values and inclusive
// A-B ranges.
func rangeContains(span timeRange, at time.Time) (bool, error) {
	value := span.field.value(at)

	for part := range strings.SplitSeq(span.spec, ",") {
		inside, err := rangePartContains(strings.TrimSpace(part), value)
		if err != nil {
			return false, err
		}

		if inside {
			return true, nil
		}
	}

	return false, nil
}

func rangePartContains(part string, value int) (bool, error) {
	if part == "" {
		return false, nil
	}

	low, high, isRange := strings.Cut(part, "-")
	if !isRange {
		return equalOrRefused(part, value)
	}

	from, lowErr := strconv.Atoi(low)

	to, highErr := strconv.Atoi(high)
	if lowErr != nil || highErr != nil {
		return false, refusedRange(part)
	}

	return from <= value && value <= to, nil
}

func equalOrRefused(part string, value int) (bool, error) {
	number, err := strconv.Atoi(part)
	if err != nil {
		return false, refusedRange(part)
	}

	return number == value, nil
}

// refusedRange names a time range outside the value / A-B grammar. The
// engine reads more (signed numbers, open-ended comparisons), which the
// simulator refuses rather than guesses.
func refusedRange(part string) error {
	return errorfamily.NewCorruption(
		codeUnsupported, "time range "+strconv.Quote(part)+" is not a value or an inclusive A-B range",
	)
}
