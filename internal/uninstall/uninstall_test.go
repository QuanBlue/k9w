package uninstall

import (
	"context"
	"errors"
	"slices"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	ktesting "k8s.io/client-go/testing"
)

func labels(rel string) map[string]string {
	return map[string]string{labelName: appName, labelInstance: rel}
}

func secret(name string) *corev1.Secret {
	return &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "ns"}, Data: map[string][]byte{"a": []byte("b")}}
}

func claim(name string, l map[string]string) *corev1.PersistentVolumeClaim {
	return &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "ns", Labels: l}}
}

func left(t *testing.T, cs *fake.Clientset) []string {
	t.Helper()
	var out []string
	s, err := cs.CoreV1().Secrets("ns").List(context.Background(), metav1.ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, o := range s.Items {
		out = append(out, o.Name)
	}
	p, err := cs.CoreV1().PersistentVolumeClaims("ns").List(context.Background(), metav1.ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, o := range p.Items {
		out = append(out, o.Name)
	}
	slices.Sort(out)
	return out
}

func opts() Options {
	return Options{Namespace: "ns", Release: "r", Secrets: []string{"k9w-users", "k9w-keys", "k9w-ai"}, Claims: []string{"r-k9w-data", "r-k9w-audit"}}
}

func TestRunRemovesOnlyOurs(t *testing.T) {
	cs := fake.NewSimpleClientset(secret("k9w-users"), secret("k9w-keys"), secret("mine"),
		claim("r-k9w-data", labels("r")),
		// Created by hand under the chart's name.
		claim("r-k9w-audit", nil),
		&appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "r-k9w", Namespace: "ns", Labels: labels("r")}})
	var annotated []string
	cs.PrependReactor("delete", "secrets", func(a ktesting.Action) (bool, runtime.Object, error) {
		name := a.(ktesting.DeleteAction).GetName()
		o, err := cs.Tracker().Get(a.GetResource(), "ns", name)
		if err == nil && o.(*corev1.Secret).Annotations[AllowWipe] == "true" {
			annotated = append(annotated, name)
		}
		return false, nil, nil
	})
	// k9w-ai does not exist.
	if err := Run(context.Background(), cs, opts()); err != nil {
		t.Fatal(err)
	}
	if got, want := left(t, cs), []string{"mine", "r-k9w-audit"}; !slices.Equal(got, want) {
		t.Errorf("left %v, want %v", got, want)
	}
	if want := []string{"k9w-users", "k9w-keys"}; !slices.Equal(annotated, want) {
		t.Errorf("annotated before the delete: %v, want %v", annotated, want)
	}
	// A second run has nothing to do.
	if err := Run(context.Background(), cs, opts()); err != nil {
		t.Fatal(err)
	}
}

func TestRunKeepsStateAnotherReleaseUses(t *testing.T) {
	cs := fake.NewSimpleClientset(secret("k9w-users"), claim("r-k9w-data", labels("r")),
		&appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "other-k9w", Namespace: "ns", Labels: labels("other")}})
	if err := Run(context.Background(), cs, opts()); err != nil {
		t.Fatal(err)
	}
	if got := left(t, cs); len(got) != 2 {
		t.Errorf("left %v, want everything", got)
	}
}

// A refused delete fails the run, so that helm uninstall stops and can be retried.
func TestRunReportsFailures(t *testing.T) {
	cs := fake.NewSimpleClientset(secret("k9w-users"), secret("k9w-keys"))
	cs.PrependReactor("delete", "secrets", func(a ktesting.Action) (bool, runtime.Object, error) {
		if a.(ktesting.DeleteAction).GetName() == "k9w-users" {
			return true, nil, errors.New("refused")
		}
		return false, nil, nil
	})
	if err := Run(context.Background(), cs, opts()); err == nil {
		t.Fatal("no error")
	}
	if got, want := left(t, cs), []string{"k9w-users"}; !slices.Equal(got, want) {
		t.Errorf("left %v, want %v: the others are still removed", got, want)
	}
}

func TestRunNeedsNames(t *testing.T) {
	if err := Run(context.Background(), fake.NewSimpleClientset(), Options{Namespace: "ns", Release: "r"}); err == nil {
		t.Fatal("no error without Secret names")
	}
}

func TestRunDeploymentListError(t *testing.T) {
	cs := fake.NewSimpleClientset()
	cs.PrependReactor("list", "deployments", func(ktesting.Action) (bool, runtime.Object, error) {
		return true, nil, errors.New("list failed")
	})
	if err := Run(context.Background(), cs, opts()); err == nil {
		t.Fatal("expected error when listing deployments fails")
	}
}

func TestRunPVCGetAndDeleteErrors(t *testing.T) {
	cs := fake.NewSimpleClientset(claim("r-k9w-audit", labels("r")))
	cs.PrependReactor("get", "persistentvolumeclaims", func(a ktesting.Action) (bool, runtime.Object, error) {
		if a.(ktesting.GetAction).GetName() == "r-k9w-data" {
			return true, nil, errors.New("get failed")
		}
		return false, nil, nil
	})
	cs.PrependReactor("delete", "persistentvolumeclaims", func(a ktesting.Action) (bool, runtime.Object, error) {
		if a.(ktesting.DeleteAction).GetName() == "r-k9w-audit" {
			return true, nil, errors.New("delete failed")
		}
		return false, nil, nil
	})
	err := Run(context.Background(), cs, opts())
	if err == nil {
		t.Fatal("expected joined error from PVC get and delete failures")
	}
	if got, want := left(t, cs), []string{"r-k9w-audit"}; !slices.Equal(got, want) {
		t.Errorf("left %v, want %v", got, want)
	}
}
