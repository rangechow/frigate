package frigate

import (
	"slices"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata" // Self-hosted deployments may not have system zoneinfo.
)

type ScheduleRule struct {
	Kind       string `json:"kind"`
	At         string `json:"at,omitempty"`
	Timezone   string `json:"timezone"`
	Expression string `json:"expression,omitempty"`
	StartDate  string `json:"start_date,omitempty"`
	EndDate    string `json:"end_date,omitempty"`
}

// Calendar dates are represented at midnight UTC only for Gregorian arithmetic.
// A slot becomes a real instant only when resolved in the schedule's time zone.
type scheduleCalendar struct {
	location               *time.Location
	once                   time.Time
	start, end             time.Time
	days, months, weekdays cronSet
	minutes                []int // sorted local minutes since midnight
}

type cronSet uint64

func (s cronSet) has(i int) bool { return s&(1<<i) != 0 }

var monthNames = []string{"JAN", "FEB", "MAR", "APR", "MAY", "JUN", "JUL", "AUG", "SEP", "OCT", "NOV", "DEC"}
var weekdayNames = []string{"SUN", "MON", "TUE", "WED", "THU", "FRI", "SAT"}

// Parse just one numeric cron field, accepting lists, inclusive ranges and
// positive steps. Descriptors, seconds and embedded time zones are not allowed.
func scheduleField(field string, lo, hi int, names []string) (cronSet, error) {
	bad := invalid("invalid_cron", "无效的 Cron 字段「"+field+"」")
	value := func(text string) int {
		if i := slices.Index(names, strings.ToUpper(text)); i >= 0 {
			return i + lo
		}
		n, err := strconv.ParseUint(text, 10, 8)
		if err != nil {
			return -1
		}
		return int(n)
	}
	var set cronSet
	for _, part := range strings.Split(field, ",") {
		span, stride, stepped := strings.Cut(part, "/")
		step := 1
		if stepped {
			n, err := strconv.ParseUint(stride, 10, 8)
			if err != nil || n == 0 || int(n) > hi-lo+1 {
				return 0, bad
			}
			step = int(n)
		}
		begin, end := lo, hi
		if span != "*" {
			from, to, ranged := strings.Cut(span, "-")
			begin = value(from)
			if ranged {
				end = value(to)
			} else if !stepped {
				end = begin
			}
		}
		if begin < lo || end > hi || begin > end {
			return 0, bad
		}
		for v := begin; v <= end; v += step {
			set |= 1 << v
		}
	}
	return set, nil
}

func parseScheduleRule(r ScheduleRule) (*scheduleCalendar, error) {
	if r.Timezone == "" || r.Timezone == "Local" || len(r.Timezone) > 128 || strings.ContainsRune(r.Timezone, 0) {
		return nil, invalid("invalid_timezone", "请选择 IANA 时区")
	}
	loc, err := time.LoadLocation(r.Timezone)
	if err != nil {
		return nil, invalid("invalid_timezone", "时区不存在")
	}
	c := &scheduleCalendar{location: loc}
	switch r.Kind {
	case "once":
		if r.StartDate != "" || r.EndDate != "" || r.Expression != "" {
			return nil, invalid("invalid_schedule_rule", "单次计划不接受重复规则或日期范围")
		}
		at, err := time.Parse(time.RFC3339, r.At)
		// time.Parse alone also accepts non-standard offsets such as +07:60.
		if err != nil || at.IsZero() || at.Second() != 0 || at.Nanosecond() != 0 ||
			at.UTC().Year() < 1 || at.UTC().Year() > 9999 ||
			(!strings.HasSuffix(r.At, "Z") && !strings.HasSuffix(r.At, at.Format("-07:00"))) {
			return nil, invalid("invalid_schedule_time", "请填写带 UTC 偏移的整分钟时间")
		}
		_, want := at.Zone()
		_, actual := at.In(loc).Zone()
		if actual != want {
			return nil, invalid("invalid_schedule_time", "所选本地时间不存在，或偏移与时区不符")
		}
		c.once = at.UTC()
		return c, nil
	case "cron":
		if r.At != "" {
			return nil, invalid("invalid_schedule_rule", "周期计划不能设置单次时间")
		}
	default:
		return nil, invalid("invalid_schedule_rule", "请选择单次或周期计划")
	}
	c.start = time.Date(1, 1, 1, 0, 0, 0, 0, time.UTC)
	c.end = time.Date(9999, 12, 31, 0, 0, 0, 0, time.UTC)
	for _, d := range []struct {
		text string
		dst  *time.Time
	}{{r.StartDate, &c.start}, {r.EndDate, &c.end}} {
		if d.text == "" {
			continue
		}
		*d.dst, err = time.Parse(time.DateOnly, d.text)
		if err != nil || d.dst.Year() < 1 {
			return nil, invalid("invalid_schedule_date", "日期必须为有效的 YYYY-MM-DD")
		}
	}
	if c.start.After(c.end) {
		return nil, invalid("invalid_schedule_date", "结束日期不能早于开始日期")
	}
	if len(r.Expression) > 256 || strings.ContainsAny(r.Expression, "\n\r") {
		return nil, invalid("invalid_cron", "Cron 只接受一行，最多 256 字节")
	}
	f := strings.Fields(r.Expression)
	if len(f) != 5 {
		return nil, invalid("invalid_cron", "请按分、时、日、月、星期填写五段 Cron")
	}
	var mins, hours cronSet
	fields := []struct {
		dst    *cronSet
		lo, hi int
		names  []string
	}{
		{&mins, 0, 59, nil}, {&hours, 0, 23, nil}, {&c.days, 1, 31, nil}, {&c.months, 1, 12, monthNames}, {&c.weekdays, 0, 7, weekdayNames},
	}
	for i, s := range fields {
		*s.dst, err = scheduleField(f[i], s.lo, s.hi, s.names)
		if err != nil {
			return nil, err
		}
	}
	if c.weekdays.has(7) {
		c.weekdays |= 1
	}
	const allDays cronSet = 1<<32 - 2    // bits 1..31
	const allWeekdays cronSet = 1<<7 - 1 // bits 0..6
	if c.days != allDays && c.weekdays&allWeekdays != allWeekdays {
		return nil, invalid("invalid_cron", "日与星期只能限制其中一项")
	}
	for minute := 0; minute < 1440; minute++ {
		if mins.has(minute%60) && hours.has(minute/60) {
			c.minutes = append(c.minutes, minute)
		}
	}
	tooOften := invalid("schedule_too_frequent", "两次计划时间至少间隔 15 分钟")
	for i := 1; i < len(c.minutes); i++ {
		if c.minutes[i]-c.minutes[i-1] < 15 {
			return nil, tooOften
		}
	}
	// With one of day-of-month/day-of-week unrestricted, eight years
	// include even a leap-day gap across a non-leap century.
	checkMidnight := 1440+c.minutes[0]-c.minutes[len(c.minutes)-1] < 15
	valid := false
	last := c.start.AddDate(8, 0, 1)
	for day := c.start; !day.After(c.end) && !day.After(last); day = day.AddDate(0, 0, 1) {
		if !c.matches(day) {
			continue
		}
		valid = true
		if !checkMidnight {
			break
		}
		if day.Before(c.end) && c.matches(day.AddDate(0, 0, 1)) {
			return nil, tooOften
		}
	}
	if !valid {
		return nil, invalid("invalid_schedule_date", "所选日期范围内没有符合规则的日期")
	}
	return c, nil
}

func (c *scheduleCalendar) matches(day time.Time) bool {
	return c.months.has(int(day.Month())) && c.days.has(day.Day()) && c.weekdays.has(int(day.Weekday()))
}

// time.Date may choose either side of a transition. Verify the wall clock
// explicitly to skip gaps and pick the earlier instant in a repeated hour.
func (c *scheduleCalendar) slot(day time.Time, minute int) (time.Time, bool) {
	y, m, d := day.Date()
	t := time.Date(y, m, d, minute/60, minute%60, 0, 0, c.location)
	_, offset := t.Zone()
	wall := day.Add(time.Duration(minute) * time.Minute)
	if !t.Add(time.Duration(offset) * time.Second).Equal(wall) {
		return time.Time{}, false
	}
	from, _ := t.ZoneBounds()
	if !from.IsZero() && t.Sub(from) < 24*time.Hour {
		_, prior := from.Add(-time.Second).Zone()
		// A spring-forward jump can turn valid civil times (01:55,
		// 03:00) into a five-minute burst. Keep the earlier slot.
		if prior < offset && t.Sub(from) < 15*time.Minute {
			for delta := time.Minute; delta < 15*time.Minute; delta += time.Minute {
				earlier := t.Add(-delta)
				if !earlier.Before(from) {
					continue
				}
				ey, em, ed := earlier.Date()
				date := time.Date(ey, em, ed, 0, 0, 0, 0, time.UTC)
				if _, ok := slices.BinarySearch(c.minutes, earlier.Hour()*60+earlier.Minute()); ok && !date.Before(c.start) && c.matches(date) {
					return time.Time{}, false
				}
			}
		}
		if prior > offset {
			earlier := wall.Add(-time.Duration(prior) * time.Second)
			if _, actual := earlier.In(c.location).Zone(); actual == prior {
				t = earlier
			}
		}
	}
	return t.UTC(), t.UTC().Year() >= 1 && t.UTC().Year() <= 9999
}

// next is strictly after the cursor. previous includes the supplied instant,
// so downtime can be collapsed without replaying every intervening minute.
func (c *scheduleCalendar) next(after time.Time) time.Time  { return c.seek(after, 1) }
func (c *scheduleCalendar) previous(at time.Time) time.Time { return c.seek(at, -1) }

func (c *scheduleCalendar) seek(t time.Time, direction int) time.Time {
	forward := direction > 0
	if !c.once.IsZero() {
		if c.once.After(t) == forward {
			return c.once
		}
		return time.Time{}
	}
	local := t.In(c.location)
	y, m, d := local.Date()
	day := time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
	today := day
	if forward && day.Before(c.start) {
		day = c.start
	}
	if !forward && day.After(c.end) {
		day = c.end
	}
	for ; !day.Before(c.start) && !day.After(c.end); day = day.AddDate(0, 0, direction) {
		if !c.matches(day) {
			continue
		}
		// Repeated previews need not revisit earlier minutes of the day.
		// For a reverse lookup during a fold, a later wall-clock minute
		// on the first lap may already be in the past. Search from the end.
		i := len(c.minutes) - 1
		if forward {
			i = 0
			if day.Equal(today) {
				i, _ = slices.BinarySearch(c.minutes, local.Hour()*60+local.Minute()+1)
			}
		}
		for ; i >= 0 && i < len(c.minutes); i += direction {
			slot, ok := c.slot(day, c.minutes[i])
			if ok && slot.After(t) == forward {
				return slot
			}
		}
	}
	return time.Time{}
}
