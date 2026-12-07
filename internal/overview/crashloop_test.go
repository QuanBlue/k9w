package overview

import (
	"encoding/json"
	"testing"
)

// A container that restarts in a loop, as Kubernetes 1.28 shows it (waiting,
// CrashLoopBackOff) and as 1.37 does (terminated, Error, between two starts).
func TestCrashLoopingOldAndNewKubelets(t *testing.T) {
	cases := []struct {
		name, pod string
		want      bool
	}{
		{"1.28: waiting in a back-off", `{"spec":{},"status":{"phase":"Running","containerStatuses":[{"name":"c","restartCount":4,"state":{"waiting":{"reason":"CrashLoopBackOff"}}}]}}`, true},
		{"1.37: terminated between two starts", `{"spec":{"restartPolicy":"Always"},"status":{"phase":"Running","containerStatuses":[{"name":"c","restartCount":4,"state":{"terminated":{"reason":"Error","exitCode":1}}}]}}`, true},
		{"1.37: no policy is Always", `{"spec":{},"status":{"phase":"Running","containerStatuses":[{"name":"c","restartCount":2,"state":{"terminated":{"reason":"Completed","exitCode":0}}}]}}`, true},
		{"the first end: no restart yet", `{"spec":{"restartPolicy":"Always"},"status":{"phase":"Running","containerStatuses":[{"name":"c","restartCount":0,"state":{"terminated":{"reason":"Error","exitCode":1}}}]}}`, false},
		{"Never: it will not start again", `{"spec":{"restartPolicy":"Never"},"status":{"phase":"Running","containerStatuses":[{"name":"c","restartCount":3,"state":{"terminated":{"reason":"Error","exitCode":1}}}]}}`, false},
		{"OnFailure and a good end", `{"spec":{"restartPolicy":"OnFailure"},"status":{"phase":"Running","containerStatuses":[{"name":"c","restartCount":3,"state":{"terminated":{"reason":"Completed","exitCode":0}}}]}}`, false},
		{"OnFailure and a failure", `{"spec":{"restartPolicy":"OnFailure"},"status":{"phase":"Running","containerStatuses":[{"name":"c","restartCount":3,"state":{"terminated":{"reason":"Error","exitCode":2}}}]}}`, true},
		{"an init container that failed once, then ended well", `{"spec":{"restartPolicy":"Always"},"status":{"phase":"Running","initContainerStatuses":[{"name":"i","restartCount":1,"state":{"terminated":{"reason":"Completed","exitCode":0}}}],"containerStatuses":[{"name":"c","restartCount":0,"state":{"running":{}}}]}}`, false},
		{"an init container that keeps failing", `{"spec":{"restartPolicy":"Always"},"status":{"phase":"Pending","initContainerStatuses":[{"name":"i","restartCount":3,"state":{"terminated":{"reason":"Error","exitCode":1}}}]}}`, true},
		{"running after restarts", `{"spec":{"restartPolicy":"Always"},"status":{"phase":"Running","containerStatuses":[{"name":"c","restartCount":7,"state":{"running":{}}}]}}`, false},
	}
	for _, tc := range cases {
		var p podJSON
		if err := json.Unmarshal([]byte(tc.pod), &p); err != nil {
			t.Fatal(err)
		}
		if _, got := p.crashLoop(); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}
