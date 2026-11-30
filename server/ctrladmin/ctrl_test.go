package ctrladmin

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestRelativeTime(t *testing.T) {
	t.Parallel()

	require.Equal(t, "3 hours ago", relativeTime(time.Now().Add(-3*time.Hour-time.Minute)))
	require.Equal(t, "3 hours from now", relativeTime(time.Now().Add(3*time.Hour+time.Minute)))
}

func TestRelativeTimeAt(t *testing.T) {
	t.Parallel()

	const (
		day   = 24 * time.Hour
		month = 30 * day
		year  = 12 * month
	)
	now := time.Date(2026, time.November, 30, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		elapsed time.Duration
		want    string
	}{
		{0, "now"},
		{time.Second - time.Nanosecond, "now"},
		{time.Second, "1 second"},
		{2 * time.Second, "2 seconds"},
		{time.Minute - time.Nanosecond, "59 seconds"},
		{time.Minute, "1 minute"},
		{2 * time.Minute, "2 minutes"},
		{time.Hour - time.Nanosecond, "59 minutes"},
		{time.Hour, "1 hour"},
		{2 * time.Hour, "2 hours"},
		{day - time.Nanosecond, "23 hours"},
		{day, "1 day"},
		{2 * day, "2 days"},
		{7*day - time.Nanosecond, "6 days"},
		{7 * day, "1 week"},
		{14 * day, "2 weeks"},
		{month - time.Nanosecond, "4 weeks"},
		{month, "1 month"},
		{2 * month, "2 months"},
		{year - time.Nanosecond, "11 months"},
		{year, "1 year"},
		{18*month - time.Nanosecond, "1 year"},
		{18 * month, "2 years"},
		{2 * year, "2 years"},
		{3 * year, "3 years"},
		{37*year - time.Nanosecond, "36 years"},
		{100 * year, "a long while"},
	} {
		t.Run(tc.elapsed.String(), func(t *testing.T) {
			t.Parallel()

			past, future := tc.want, tc.want
			if tc.want != "now" {
				past += " ago"
				future += " from now"
			}
			require.Equal(t, past, relativeTimeAt(now.Add(-tc.elapsed), now))
			require.Equal(t, future, relativeTimeAt(now.Add(tc.elapsed), now))
		})
	}
	t.Run("zero time", func(t *testing.T) {
		t.Parallel()
		require.Equal(t, "a long while ago", relativeTimeAt(time.Time{}, now))
	})
}
