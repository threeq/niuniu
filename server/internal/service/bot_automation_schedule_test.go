package service_test

import (
	"testing"
	"time"

	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func mustSchedule(t *testing.T, raw string) service.BotScheduleSpec {
	t.Helper()
	spec, err := service.ParseBotScheduleSpec(raw)
	require.NoError(t, err)
	return spec
}

func nextRun(t *testing.T, raw string, from time.Time) time.Time {
	t.Helper()
	next, ok, err := service.NextBotAutomationRun(mustSchedule(t, raw), from)
	require.NoError(t, err)
	require.True(t, ok)
	return next.UTC()
}

func TestBotSchedule_Hourly(t *testing.T) {
	from := time.Date(2026, 1, 5, 10, 40, 0, 0, time.UTC)
	got := nextRun(t, `{"type":"hourly"}`, from)
	assert.Equal(t, time.Date(2026, 1, 5, 11, 0, 0, 0, time.UTC), got)

	got = nextRun(t, `{"type":"hourly","minute":15}`, from)
	assert.Equal(t, time.Date(2026, 1, 5, 11, 15, 0, 0, time.UTC), got)

	got = nextRun(t, `{"type":"hourly","interval":2,"minute":0}`, from)
	assert.Equal(t, time.Date(2026, 1, 5, 12, 0, 0, 0, time.UTC), got)

	// Exactly on an occurrence advances to the next one.
	onSlot := time.Date(2026, 1, 5, 11, 15, 0, 0, time.UTC)
	got = nextRun(t, `{"type":"hourly","minute":15}`, onSlot)
	assert.Equal(t, time.Date(2026, 1, 5, 12, 15, 0, 0, time.UTC), got)
}

func TestBotSchedule_DailyWeekdaysWeekly(t *testing.T) {
	from := time.Date(2026, 1, 5, 8, 0, 0, 0, time.UTC) // Monday
	assert.Equal(t, time.Date(2026, 1, 5, 9, 30, 0, 0, time.UTC),
		nextRun(t, `{"type":"daily","time":"09:30"}`, from))
	assert.Equal(t, time.Date(2026, 1, 6, 9, 30, 0, 0, time.UTC),
		nextRun(t, `{"type":"daily","time":"09:30"}`, time.Date(2026, 1, 5, 10, 0, 0, 0, time.UTC)))

	// weekdays skips Saturday/Sunday.
	sat := time.Date(2026, 1, 10, 10, 0, 0, 0, time.UTC)
	require.Equal(t, time.Saturday, sat.Weekday())
	assert.Equal(t, time.Date(2026, 1, 12, 9, 0, 0, 0, time.UTC),
		nextRun(t, `{"type":"weekdays","time":"09:00"}`, sat))

	// weekly with ISO weekdays (1=Mon, 3=Wed).
	assert.Equal(t, time.Date(2026, 1, 5, 8, 15, 0, 0, time.UTC),
		nextRun(t, `{"type":"weekly","time":"08:15","weekdays":[1,3]}`, from))
	assert.Equal(t, time.Date(2026, 1, 7, 8, 15, 0, 0, time.UTC),
		nextRun(t, `{"type":"weekly","time":"08:15","weekdays":[1,3]}`, time.Date(2026, 1, 5, 9, 0, 0, 0, time.UTC)))
	// weekday names are accepted too.
	assert.Equal(t, time.Date(2026, 1, 7, 8, 15, 0, 0, time.UTC),
		nextRun(t, `{"type":"weekly","time":"08:15","weekdays":["mon","wed"]}`, time.Date(2026, 1, 5, 9, 0, 0, 0, time.UTC)))
}

func TestBotSchedule_CronAndTimezone(t *testing.T) {
	from := time.Date(2026, 1, 5, 10, 0, 0, 0, time.UTC) // Monday
	got := nextRun(t, `{"type":"cron","cron":"0 9 * * 1-5"}`, from)
	assert.Equal(t, time.Date(2026, 1, 6, 9, 0, 0, 0, time.UTC), got)

	got = nextRun(t, `{"type":"cron","cron_expr":"30 8 * * *","timezone":"Asia/Shanghai"}`, from)
	// 08:30 Asia/Shanghai == 00:30 UTC on the next Shanghai day.
	assert.Equal(t, time.Date(2026, 1, 6, 0, 30, 0, 0, time.UTC), got)

	got = nextRun(t, `{"type":"daily","time":"09:00","timezone":"Asia/Shanghai"}`,
		time.Date(2026, 1, 5, 0, 0, 0, 0, time.UTC))
	assert.Equal(t, time.Date(2026, 1, 5, 1, 0, 0, 0, time.UTC), got)
}

func TestBotSchedule_RRule(t *testing.T) {
	from := time.Date(2026, 1, 5, 8, 0, 0, 0, time.UTC) // Monday
	got := nextRun(t, `{"type":"rrule","rrule":"FREQ=DAILY;BYHOUR=9;BYMINUTE=30"}`, from)
	assert.Equal(t, time.Date(2026, 1, 5, 9, 30, 0, 0, time.UTC), got)

	got = nextRun(t, `{"type":"rrule","rrule_expr":"RRULE:FREQ=WEEKLY;INTERVAL=2;BYDAY=MO,WE;BYHOUR=7;BYMINUTE=0"}`, time.Date(2026, 1, 5, 6, 0, 0, 0, time.UTC))
	assert.Equal(t, time.Date(2026, 1, 5, 7, 0, 0, 0, time.UTC), got)

	got = nextRun(t, `{"type":"rrule","rrule":"FREQ=WEEKLY;INTERVAL=2;BYDAY=MO,WE;BYHOUR=7;BYMINUTE=0"}`, time.Date(2026, 1, 5, 8, 0, 0, 0, time.UTC))
	assert.Equal(t, time.Date(2026, 1, 7, 7, 0, 0, 0, time.UTC), got)

	// COUNT stops after the requested occurrences (anchored by DTSTART).
	spec := mustSchedule(t, `{"type":"rrule","rrule":"DTSTART:20260105T000000Z\nRRULE:FREQ=DAILY;COUNT=2;BYHOUR=9;BYMINUTE=0"}`)
	first, ok, err := service.NextBotAutomationRun(spec, from)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, time.Date(2026, 1, 5, 9, 0, 0, 0, time.UTC), first)
	second, ok, err := service.NextBotAutomationRun(spec, first)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, time.Date(2026, 1, 6, 9, 0, 0, 0, time.UTC), second)
	_, ok, err = service.NextBotAutomationRun(spec, second)
	require.NoError(t, err)
	assert.False(t, ok, "COUNT=2 should be exhausted after the second occurrence")

	// UNTIL rejects occurrences after the boundary.
	spec = mustSchedule(t, `{"type":"rrule","rrule":"FREQ=DAILY;BYHOUR=9;BYMINUTE=0;UNTIL=20260105T090000Z"}`)
	_, ok, err = service.NextBotAutomationRun(spec, time.Date(2026, 1, 5, 10, 0, 0, 0, time.UTC))
	require.NoError(t, err)
	assert.False(t, ok)

	// DTSTART anchors the sequence.
	spec = mustSchedule(t, `{"type":"rrule","rrule":"DTSTART:20260106T090000Z\nRRULE:FREQ=DAILY;BYHOUR=9;BYMINUTE=0"}`)
	got, ok, err = service.NextBotAutomationRun(spec, from)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, time.Date(2026, 1, 6, 9, 0, 0, 0, time.UTC), got)
}

func TestBotSchedule_InvalidSpecs(t *testing.T) {
	invalid := []string{
		`{"type":"nope"}`,
		`{"type":"hourly","minute":60}`,
		`{"type":"daily","time":"25:00"}`,
		`{"type":"weekly","weekdays":[9]}`,
		`{"type":"cron","cron":"not a cron"}`,
		`{"type":"rrule","rrule":"FREQ=NOPE"}`,
		`{"type":"daily","timezone":"Not/AZone"}`,
	}
	for _, raw := range invalid {
		_, err := service.ParseBotScheduleSpec(raw)
		assert.ErrorIs(t, err, service.ErrBotAutomationInvalidSchedule, raw)
	}
	empty, err := service.ParseBotScheduleSpec("{}")
	require.NoError(t, err)
	assert.Equal(t, "", empty.Type)

	// HH:MM becomes a valid cron expression for interactive schedules.
	spec := mustSchedule(t, `{"type":"hourly","minute":5}`)
	expr, ok := spec.CronExpression()
	require.True(t, ok)
	assert.Equal(t, "5 * * * *", expr)
	spec = mustSchedule(t, `{"type":"weekdays","time":"09:00"}`)
	expr, ok = spec.CronExpression()
	require.True(t, ok)
	assert.Equal(t, "0 9 * * 1-5", expr)
	spec = mustSchedule(t, `{"type":"weekly","time":"09:00","weekdays":[1,7]}`)
	expr, ok = spec.CronExpression()
	require.True(t, ok)
	assert.Equal(t, "0 9 * * 1,0", expr)
}
