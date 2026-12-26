package main

import (
	"bytes"
	"testing"
)

func TestSecurityScanCommandArguments(t *testing.T) {
	for _, args := range [][]string{
		{"--bad-flag"},
		{"unexpected"},
		{"--trivy="},
		{"--image-timeout=0"},
		{"--run-timeout=0"},
	} {
		var errs bytes.Buffer
		if code := securityScanCommand(args, &errs); code != 2 {
			t.Errorf("security-scan %v = %d, output %s", args, code, &errs)
		}
	}
	t.Setenv("KUBERNETES_SERVICE_HOST", "")
	t.Setenv("KUBERNETES_SERVICE_PORT", "")
	var errs bytes.Buffer
	if code := securityScanCommand(nil, &errs); code != 1 {
		t.Errorf("security-scan without an in-cluster API = %d, output %s", code, &errs)
	}
}
