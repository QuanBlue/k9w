package diag

import (
	"testing"
	"time"
)

func TestSignals(t *testing.T) {
	now := time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)
	at := func(d time.Duration) string { return now.Add(-d).Format(time.RFC3339) }
	cases := []struct {
		name, pod string
		want      PodSignals
	}{
		{"not JSON", `{`, PodSignals{}},
		{"being deleted", `{"metadata":{"deletionTimestamp":"` + at(time.Minute) + `"},"status":{"phase":"Running","containerStatuses":[{"name":"c","restartCount":5,"state":{"waiting":{"reason":"CrashLoopBackOff"}}}]}}`, PodSignals{}},
		{"finished well", `{"status":{"phase":"Succeeded","containerStatuses":[{"name":"c","lastState":{"terminated":{"reason":"OOMKilled","finishedAt":"` + at(time.Minute) + `"}}}]}}`, PodSignals{}},
		{"healthy", `{"status":{"phase":"Running","containerStatuses":[{"name":"c","state":{"running":{}}}]}}`, PodSignals{}},
		{"crash loop", `{"status":{"phase":"Running","containerStatuses":[{"name":"app","restartCount":9,"state":{"waiting":{"reason":"CrashLoopBackOff"}}}]}}`, PodSignals{CrashContainer: "app", CrashRestarts: 9}},
		{"an old OOM kill is past the window", `{"status":{"phase":"Running","containerStatuses":[{"name":"db","lastState":{"terminated":{"reason":"OOMKilled","finishedAt":"` + at(OOMWindow+time.Minute) + `"}}}]}}`, PodSignals{}},
		{"another reason is no OOM kill", `{"status":{"phase":"Running","containerStatuses":[{"name":"db","lastState":{"terminated":{"reason":"Error","finishedAt":"` + at(time.Minute) + `"}}}]}}`, PodSignals{}},
		// The newest OOM kill wins, of the init containers, the containers,
		// their last and their current state.
		{"the newest OOM kill", `{"status":{"phase":"Running",
			"initContainerStatuses":[{"name":"init","state":{"terminated":{"reason":"OOMKilled","finishedAt":"` + at(10*time.Minute) + `"}}}],
			"containerStatuses":[
				{"name":"db","lastState":{"terminated":{"reason":"OOMKilled","finishedAt":"` + at(2*time.Minute) + `"}},"state":{"running":{}}},
				{"name":"cache","lastState":{"terminated":{"reason":"OOMKilled","finishedAt":"` + at(5*time.Minute) + `"}}}]}}`,
			PodSignals{OOMContainer: "db", OOMAt: now.Add(-2 * time.Minute)}},
	}
	for _, tc := range cases {
		got := Signals([]byte(tc.pod), now)
		if got.CrashContainer != tc.want.CrashContainer || got.CrashRestarts != tc.want.CrashRestarts ||
			got.OOMContainer != tc.want.OOMContainer || !got.OOMAt.Equal(tc.want.OOMAt) {
			t.Errorf("%s: %+v, want %+v", tc.name, got, tc.want)
		}
	}
}
