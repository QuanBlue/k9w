package server

import (
	"errors"
	"strings"
	"testing"

	"github.com/QuanBlue/k9w/internal/kube"
)

func TestExplainWrite(t *testing.T) {
	long := "Invalid value: core.PodSpec{" + strings.Repeat("Volumes:[]core.Volume(nil), ", 20) + "}: pod updates may not change this field"
	tests := []struct {
		name string
		in   *kube.StatusError
		code int
		msg  string
	}{
		{"typed patch", &kube.StatusError{Code: 500, Message: "failed to create typed patch object (default/cm; /v1, Kind=ConfigMap): .data.a: expected string, got &value.valueUnstructured{Value:1}"},
			422, "invalid value: .data.a: expected string"},
		{"unmarshal", &kube.StatusError{Code: 400, Message: `ConfigMap in version "v1" cannot be handled as a ConfigMap: json: cannot unmarshal number into Go struct field ConfigMap.data of type string`},
			400, "invalid value: ConfigMap.data must be of type string, not a number"},
		{"strict", &kube.StatusError{Code: 400, Message: `ConfigMap in version "v1" cannot be handled as a ConfigMap: strict decoding error: unknown field "dataa"`},
			400, `invalid YAML for this kind: unknown field "dataa"`},
		{"immutable", &kube.StatusError{Code: 422, Message: "Pod is invalid", Causes: []kube.StatusCause{
			{Field: "spec", Message: "Forbidden: pod updates may not change fields\n  core.PodSpec{\n- dump"},
			{Field: "spec", Message: "Forbidden: pod updates may not change fields\n  another dump"},
			{Field: "spec.x", Message: long},
		}}, 422, "the API server rejected the change: spec: Forbidden: pod updates may not change fields; spec.x: Invalid value: pod updates may not change this field"},
		{"too many causes", &kube.StatusError{Code: 422, Causes: []kube.StatusCause{
			{Message: "a"}, {Message: "b"}, {Message: "c"}, {Message: "d"}, {Message: "e"}, {Message: "f"}, {Message: "g"},
		}}, 422, "the API server rejected the change: a; b; c; d; e; and 2 more"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var r *refusal
			if err := explainWrite(tt.in); !errors.As(err, &r) {
				t.Fatalf("not rewritten: %v", err)
			}
			if r.status != tt.code || r.code != "invalid" || r.msg != tt.msg {
				t.Fatalf("%d %s %q\nwant %d %q", r.status, r.code, r.msg, tt.code, tt.msg)
			}
		})
	}
	for _, in := range []error{errors.New("dial"), &kube.StatusError{Code: 403, Message: "forbidden"}, &kube.StatusError{Code: 422, Message: "no causes"}} {
		if got := explainWrite(in); got != in {
			t.Errorf("%v became %v", in, got)
		}
	}
}
