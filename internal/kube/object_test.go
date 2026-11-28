package kube

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

const secretJSON = `{"apiVersion":"v1","kind":"Secret","type":"Opaque",
 "metadata":{"name":"db","namespace":"default","uid":"s1","creationTimestamp":"2026-11-27T10:00:00Z",
  "managedFields":[{"manager":"kubectl"}],
  "annotations":{"kubectl.kubernetes.io/last-applied-configuration":"{\"data\":{\"password\":\"aHVudGVyMg==\"}}","team":"a"}},
 "data":{"password":"aHVudGVyMg==","user":"YWRtaW4="},
 "stringData":{"token":"plain-secret-token"}}`

func decode(t *testing.T, s string) Object {
	t.Helper()
	o, err := decodeObject(strings.NewReader(s))
	if err != nil {
		t.Fatal(err)
	}
	return o
}

var secretValues = []string{"aHVudGVyMg==", "YWRtaW4=", "plain-secret-token", "hunter2", "last-applied"}

func TestSanitize(t *testing.T) {
	secrets := GVR{Version: "v1", Resource: "secrets"}
	tests := []struct {
		name   string
		gvr    GVR
		in     string
		masked bool
		check  func(t *testing.T, o Object)
	}{
		{"secret", secrets, secretJSON, true, func(t *testing.T, o Object) {
			data := o["data"].(map[string]any)
			if data["password"] != MaskedValue || data["user"] != MaskedValue || len(data) != 2 {
				t.Fatalf("data %v", data)
			}
			if sd := o["stringData"].(map[string]any); sd["token"] != MaskedValue {
				t.Fatalf("stringData %v", sd)
			}
			ann := o["metadata"].(map[string]any)["annotations"].(map[string]any)
			if _, ok := ann[lastApplied]; ok || ann["team"] != "a" {
				t.Fatalf("annotations %v", ann)
			}
		}},
		{"secret by kind under another gvr", GVR{Group: "x", Version: "v1", Resource: "y"}, secretJSON, true, nil},
		{"empty secret", secrets, `{"apiVersion":"v1","kind":"Secret","metadata":{"name":"e"}}`, false, nil},
		{"secret with non-map data", secrets, `{"apiVersion":"v1","kind":"Secret","metadata":{},"data":"oops"}`, true, func(t *testing.T, o Object) {
			if _, ok := o["data"]; ok {
				t.Fatal("non-map data kept")
			}
		}},
		{"configmap untouched", GVR{Version: "v1", Resource: "configmaps"},
			`{"apiVersion":"v1","kind":"ConfigMap","metadata":{"name":"c","managedFields":[{}],"annotations":{"kubectl.kubernetes.io/last-applied-configuration":"{}"}},"data":{"k":"v"}}`,
			false, func(t *testing.T, o Object) {
				if o["data"].(map[string]any)["k"] != "v" {
					t.Fatal("configmap data changed")
				}
			}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			o := decode(t, tt.in)
			if got := Sanitize(tt.gvr, o); got != tt.masked {
				t.Fatalf("masked = %v, want %v", got, tt.masked)
			}
			if _, ok := o["metadata"].(map[string]any)["managedFields"]; ok {
				t.Fatal("managedFields kept")
			}
			if tt.check != nil {
				tt.check(t, o)
			}
			if !tt.masked || !strings.Contains(tt.in, "aHVudGVyMg") {
				return
			}
			// Nothing secret in any output form.
			j, _ := json.Marshal(o)
			y, err := ToYAML(o)
			if err != nil {
				t.Fatal(err)
			}
			d := RenderDescribe(o, nil, nil, time.Now())
			for form, s := range map[string]string{"json": string(j), "yaml": y, "describe": d} {
				for _, v := range secretValues {
					if strings.Contains(s, v) {
						t.Errorf("%s output contains %q:\n%s", form, v, s)
					}
				}
				if !strings.Contains(s, MaskedValue) {
					t.Errorf("%s output lacks the mask", form)
				}
			}
		})
	}
}

func TestToYAMLKeepsNumbersAndStrings(t *testing.T) {
	o := decode(t, `{"apiVersion":"v1","kind":"X","metadata":{"name":"n"},"spec":{"big":9007199254740993,"f":1.5,"s":"123","b":"true","multi":"a\nb\n"}}`)
	y, err := ToYAML(o)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"big: 9007199254740993", "f: 1.5", `s: "123"`, `b: "true"`, "apiVersion: v1\n"} {
		if !strings.Contains(y, want) {
			t.Errorf("yaml lacks %q:\n%s", want, y)
		}
	}
}

func TestDecodeObjectTooLarge(t *testing.T) {
	big := `{"a":"` + strings.Repeat("x", maxObjectBytes+10) + `"}`
	if _, err := decodeObject(strings.NewReader(big)); err == nil {
		t.Fatal("oversized object accepted")
	} else if se, ok := AsStatus(err); !ok || se.Code != http.StatusBadGateway {
		t.Fatalf("err = %v", err)
	}
	if _, err := decodeObject(strings.NewReader(`[1]`)); err == nil {
		t.Fatal("non-object accepted")
	}
}

const podJSON = `{"apiVersion":"v1","kind":"Pod",
 "metadata":{"name":"web-0","namespace":"default","uid":"p1","creationTimestamp":"2026-11-27T10:00:00Z",
  "labels":{"app":"web"},"ownerReferences":[{"kind":"StatefulSet","name":"web","controller":true}]},
 "spec":{"nodeName":"n1","serviceAccountName":"default",
  "containers":[{"name":"app","image":"nginx:1.27","ports":[{"containerPort":80,"name":"http"}],
    "env":[{"name":"MODE","value":"prod"},{"name":"PW","valueFrom":{"secretKeyRef":{"name":"db","key":"password"}}}],
    "resources":{"limits":{"memory":"64Mi"}},"volumeMounts":[{"name":"data","mountPath":"/data","readOnly":true}]},
   {"name":"sidecar","image":"busybox"}],
  "volumes":[{"name":"data","persistentVolumeClaim":{"claimName":"data-web-0"}}],
  "tolerations":[{"key":"node.kubernetes.io/not-ready","operator":"Exists","effect":"NoExecute","tolerationSeconds":300}]},
 "status":{"phase":"Running","podIP":"10.0.0.5","podIPs":[{"ip":"10.0.0.5"},{"ip":"fd00::5"}],"hostIP":"172.18.0.2","qosClass":"Burstable",
  "startTime":"2026-11-27T10:00:01Z",
  "conditions":[{"type":"Ready","status":"True"},{"type":"PodScheduled","status":"True"}],
  "containerStatuses":[
   {"name":"app","ready":true,"restartCount":3,"state":{"running":{"startedAt":"2026-11-27T10:05:00Z"}},
    "lastState":{"terminated":{"reason":"Error","exitCode":137,"finishedAt":"2026-11-27T10:04:59Z"}}},
   {"name":"sidecar","ready":false,"restartCount":0,"state":{"waiting":{"reason":"CrashLoopBackOff","message":"back-off 5m"}}}]}}`

func TestRenderDescribePod(t *testing.T) {
	now, _ := time.Parse(time.RFC3339, "2026-11-27T11:00:00Z")
	evs := []ObjectEvent{
		{Type: "Normal", Reason: "Scheduled", Message: "assigned to n1", EventTime: "2026-11-27T10:00:00.123456Z"},
		{Type: "Warning", Reason: "BackOff", Message: "Back-off\nrestarting", Count: 4, FirstTimestamp: "2026-11-27T10:10:00Z", LastTimestamp: "2026-11-27T10:58:00Z"},
	}
	evs[1].Source.Component = "kubelet"
	out := RenderDescribe(decode(t, podJSON), evs, nil, now)
	// kubectl describe pod, field for field (dates are in the server's zone, so not pinned here).
	for _, want := range []string{
		"Name:             web-0\n",
		"Namespace:        default\n",
		"Service Account:  default\n",
		"Node:             n1/172.18.0.2\n",
		"Labels:           app=web\n",
		"Annotations:      <none>\n",
		"Status:           Running\n",
		"IP:               10.0.0.5\n",
		"IPs:\n  IP:           10.0.0.5\n  IP:           fd00::5\n",
		"Controlled By:  StatefulSet/web\n",
		"Containers:\n  app:\n",
		"    Image:          nginx:1.27\n",
		"    Port:           80/TCP (http)\n",
		"    Host Port:      0/TCP (http)\n",
		"    State:          Running\n",
		"    Last State:     Terminated\n      Reason:       Error\n      Exit Code:    137\n",
		"    Ready:          True\n    Restart Count:  3\n",
		"    Limits:\n      memory:  64Mi\n",
		"      MODE:  prod\n",
		"      PW:    <set to the key 'password' in secret 'db'>",
		"      /data from data (ro)\n",
		"    State:          Waiting\n      Reason:       CrashLoopBackOff\n",
		"Conditions:\n  Type           Status\n  Ready          True \n",
		"Volumes:\n  data:\n    Type:        PersistentVolumeClaim",
		"    ClaimName:   data-web-0\n",
		"QoS Class:       Burstable\n",
		"Tolerations:     node.kubernetes.io/not-ready:NoExecute op=Exists for 300s\n",
		"Events:\n  Type     Reason     Age               From     Message\n  ----     ------     ----              ----     -------\n",
		"  Warning  BackOff    2m (x4 over 50m)  kubelet  Back-off restarting\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("describe lacks %q", want)
		}
	}
	if strings.Index(out, "assigned to n1") > strings.Index(out, "Back-off restarting") {
		t.Error("events not in the given (oldest first) order")
	}
	if t.Failed() {
		t.Log(out)
	}
}

func TestRenderDescribeDeployment(t *testing.T) {
	o := decode(t, `{"apiVersion":"apps/v1","kind":"Deployment","metadata":{"name":"web","namespace":"default","creationTimestamp":"2026-11-27T10:00:00Z"},
	 "spec":{"replicas":3,"selector":{"matchLabels":{"app":"web"}},"template":{"spec":{"containers":[{"name":"app","image":"nginx","args":["a","b"]}]}}},
	 "status":{"replicas":3,"conditions":[{"type":"Available","status":"True","reason":"MinimumReplicasAvailable","lastTransitionTime":"2026-11-27T10:01:00Z","message":"ok"}]}}`)
	now, _ := time.Parse(time.RFC3339, "2026-11-27T11:00:00Z")
	out := RenderDescribe(o, nil, errors.New("x"), now)
	for _, want := range []string{
		"Name:               web\nNamespace:          default\n",
		"Selector:           app=web\n",
		"Replicas:           3 desired | 0 updated | 3 total | 0 available | 0 unavailable\n",
		"Pod Template:\n  Labels:  <none>\n  Containers:\n   app:\n    Image:      nginx\n",
		"    Args:\n      a\n      b\n",
		"Conditions:\n  Type        Status  Reason\n  ----        ------  ------\n  Available   True    MinimumReplicasAvailable\n",
		"Events:       <cannot list events>\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("describe lacks %q", want)
		}
	}
	if t.Failed() {
		t.Log(out)
	}
}

func TestRenderDescribeGeneric(t *testing.T) {
	// A kind without its own describer: kubectl's generic form, field names in Title Case.
	o := decode(t, `{"apiVersion":"example.com/v1","kind":"Widget","metadata":{"name":"w","namespace":"default","creationTimestamp":"2026-11-27T10:00:00Z"},
	 "spec":{"replicas":3,"selector":{"matchLabels":{"app":"web"}},"items":[{"name":"a","args":["x","y"]}]},
	 "status":{"conditions":[{"type":"Ready","status":"True","reason":"Done","lastTransitionTime":"2026-11-27T10:01:00Z","message":"ok"}]}}`)
	now, _ := time.Parse(time.RFC3339, "2026-11-27T11:00:00Z")
	out := RenderDescribe(o, nil, errors.New("x"), now)
	for _, want := range []string{
		"Name:         w\nNamespace:    default\n",
		"API Version:  example.com/v1\nKind:         Widget\n",
		"Metadata:\n  Creation Timestamp:  2026-11-27T10:00:00Z\n",
		"Spec:\n  Items:\n    Args:\n      x\n      y\n    Name:    a\n  Replicas:  3\n",
		"  Selector:\n    Match Labels:\n      App:  web\n",
		"Status:\n  Conditions:\n    Last Transition Time:  2026-11-27T10:01:00Z\n",
		"    Type:                  Ready\n",
		"Events:                    <cannot list events>\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("describe lacks %q", want)
		}
	}
	if strings.Index(out, "Spec:") > strings.Index(out, "Status:") {
		t.Error("spec must come before status")
	}
	if t.Failed() {
		t.Log(out)
	}
}

func TestRenderDescribeHidesLastApplied(t *testing.T) {
	o := decode(t, `{"kind":"ConfigMap","metadata":{"name":"c","annotations":{"team":"a","kubectl.kubernetes.io/last-applied-configuration":"{\"big\":1}"}}}`)
	out := RenderDescribe(o, nil, nil, time.Now())
	if strings.Contains(out, "last-applied") || !strings.Contains(out, "team: a") {
		t.Errorf("annotations:\n%s", out)
	}
	if _, ok := o["metadata"].(map[string]any)["annotations"].(map[string]any)[lastApplied]; !ok {
		t.Error("the object must not be modified")
	}
}

func TestRenderDescribeTruncates(t *testing.T) {
	m := map[string]any{}
	for i := range 20000 {
		m[strings.Repeat("k", 10)+string(rune('a'+i%26))+strings.Repeat("x", i%50)+string(rune(i))] = strings.Repeat("v", 100)
	}
	out := RenderDescribe(Object{"kind": "Big", "metadata": map[string]any{"name": "b"}, "spec": m}, nil, nil, time.Now())
	if len(out) > maxDescribeBytes+4096 || !strings.HasSuffix(out, "output truncated\n") {
		t.Fatalf("len %d, suffix %q", len(out), out[len(out)-30:])
	}
}

func TestDescribeFetchesEvents(t *testing.T) {
	c := testClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/namespaces/default/secrets/db":
			io.WriteString(w, secretJSON)
		case "/api/v1/namespaces/default/events":
			want := `involvedObject.name=db,involvedObject.namespace=default,involvedObject.kind=Secret,involvedObject.uid=s1`
			if got := r.URL.Query().Get("fieldSelector"); got != want {
				t.Errorf("fieldSelector %q", got)
			}
			io.WriteString(w, `{"items":[
				{"type":"Normal","reason":"Late","message":"second","lastTimestamp":"2026-11-27T10:30:00Z"},
				{"type":"Normal","reason":"Early","message":"first","lastTimestamp":"2026-11-27T10:10:00Z"}]}`)
		default:
			t.Errorf("unexpected %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	out, err := c.Describe(context.Background(), GVR{Version: "v1", Resource: "secrets"}, "default", "db")
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range secretValues {
		if strings.Contains(out, v) {
			t.Fatalf("describe leaks %q:\n%s", v, out)
		}
	}
	// kubectl describe secret: sizes, never values, and no events section.
	if !strings.Contains(out, "Data\n====\n") || !strings.Contains(out, "password:  ") || !strings.Contains(out, " bytes\n") {
		t.Fatalf("unexpected describe:\n%s", out)
	}
}

func TestEscapeField(t *testing.T) {
	if got := escapeField(`a,b=c\d`); got != `a\,b\=c\\d` {
		t.Fatal(got)
	}
}
