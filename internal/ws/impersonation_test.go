package ws

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/QuanBlue/k9w/internal/kube"
)

func TestImpersonationNotAllowedFrames(t *testing.T) {
	statusErr := &kube.StatusError{
		Code:    http.StatusForbidden,
		Reason:  "Forbidden",
		Message: `groups "k9w:ns:default:viewer" is forbidden: cannot impersonate resource "groups" in API group "" at the cluster scope`,
	}

	// Table watch failure body (hub.go failBody).
	body := failBody(statusErr)
	var watchFrame struct {
		T         string `json:"t"`
		Code      int    `json:"code"`
		Reason    string `json:"reason"`
		Message   string `json:"message"`
		Group     string `json:"group"`
		Namespace string `json:"namespace"`
		Role      string `json:"role"`
	}
	if err := json.Unmarshal(body, &watchFrame); err != nil {
		t.Fatalf("unmarshal failBody: %v (%s)", err, body)
	}
	if watchFrame.T != "err" || watchFrame.Code != http.StatusForbidden || watchFrame.Reason != ReasonImpersonationNotAllowed ||
		watchFrame.Group != "k9w:ns:default:viewer" || watchFrame.Namespace != "default" || watchFrame.Role != "viewer" {
		t.Fatalf("unexpected failBody frame: %+v", watchFrame)
	}

	// One-shot stream error frame (streams.go streamErrFrame).
	sFrame := streamErrFrame("sub-9", statusErr)
	var streamObj struct {
		ID        string `json:"id"`
		T         string `json:"t"`
		Code      int    `json:"code"`
		Reason    string `json:"reason"`
		Message   string `json:"message"`
		Group     string `json:"group"`
		Namespace string `json:"namespace"`
		Role      string `json:"role"`
	}
	if err := json.Unmarshal(sFrame, &streamObj); err != nil {
		t.Fatalf("unmarshal streamErrFrame: %v (%s)", err, sFrame)
	}
	if streamObj.ID != "sub-9" || streamObj.T != "err" || streamObj.Code != http.StatusForbidden ||
		streamObj.Reason != ReasonImpersonationNotAllowed || streamObj.Group != "k9w:ns:default:viewer" ||
		streamObj.Namespace != "default" || streamObj.Role != "viewer" {
		t.Fatalf("unexpected streamErrFrame: %+v", streamObj)
	}

	// Ordinary 403 must keep plain err frame without impersonation_not_allowed reason.
	plain := failBody(&kube.StatusError{Code: http.StatusForbidden, Reason: "Forbidden", Message: `pods is forbidden`})
	var plainObj map[string]any
	if err := json.Unmarshal(plain, &plainObj); err != nil {
		t.Fatalf("unmarshal plain: %v", err)
	}
	if _, hasReason := plainObj["reason"]; hasReason {
		t.Fatalf("ordinary 403 should not carry reason: %v", plainObj)
	}
}
