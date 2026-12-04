// Package uninstall removes what k9w keeps in its cluster when the Helm
// release is removed: the state Secrets and the volumes the chart created.
// Helm leaves them in place (they must survive upgrades and rollbacks), so the
// chart runs this from a pre-delete hook, which only an uninstall starts.
package uninstall

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
)

const (
	appName       = "k9w"
	labelName     = "app.kubernetes.io/name"
	labelInstance = "app.kubernetes.io/instance"
	// AllowWipe is the annotation the chart's admission policy asks for before
	// it lets anyone but k9w delete a state Secret.
	AllowWipe    = "k9w.io/allow-wipe"
	fieldManager = "k9w"
)

// Options names what to remove. Nothing is found by listing: the names come
// from the chart, whose Role allows exactly them.
type Options struct {
	Namespace string
	Release   string
	Secrets   []string
	// Claims are the volumes the chart may have created. One without the
	// labels of this release is somebody else's and stays.
	Claims []string
	Log    *slog.Logger
}

// Run removes the Secrets and claims of o. A missing object is not an error,
// so a second run finishes what a first one left. With another k9w release in
// the namespace nothing is removed: the two would share the Secrets.
func Run(ctx context.Context, cs kubernetes.Interface, o Options) error {
	if o.Namespace == "" || o.Release == "" || len(o.Secrets) == 0 {
		return errors.New("uninstall: need a namespace, a release and the names of the Secrets")
	}
	log := o.Log
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	other, err := otherRelease(ctx, cs, o)
	if err != nil {
		return err
	}
	if other != "" {
		log.Warn("another k9w runs in this namespace and shares the state: nothing removed", "deployment", other, "namespace", o.Namespace)
		return nil
	}
	var errs []error
	removed := 0
	secrets := cs.CoreV1().Secrets(o.Namespace)
	allow := fmt.Appendf(nil, `{"metadata":{"annotations":{%q:"true"}}}`, AllowWipe)
	for _, name := range o.Secrets {
		// Annotate first: the admission policy refuses the delete otherwise,
		// and it may still be in force for some seconds.
		_, err := secrets.Patch(ctx, name, types.MergePatchType, allow, metav1.PatchOptions{FieldManager: fieldManager})
		if apierrors.IsNotFound(err) {
			continue
		}
		if err == nil {
			err = secrets.Delete(ctx, name, metav1.DeleteOptions{})
		}
		if err != nil && !apierrors.IsNotFound(err) {
			errs = append(errs, fmt.Errorf("secret %s: %w", name, err))
			continue
		}
		removed++
		log.Info("removed", "kind", "Secret", "namespace", o.Namespace, "name", name)
	}
	claims := cs.CoreV1().PersistentVolumeClaims(o.Namespace)
	for _, name := range o.Claims {
		pvc, err := claims.Get(ctx, name, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			continue
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("persistentvolumeclaim %s: %w", name, err))
			continue
		}
		if pvc.Labels[labelName] != appName || pvc.Labels[labelInstance] != o.Release {
			log.Warn("kept: the claim was not created by this release", "kind", "PersistentVolumeClaim", "namespace", o.Namespace, "name", name)
			continue
		}
		// The pod may still mount it: the claim then goes when the pod has gone.
		if err := claims.Delete(ctx, name, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
			errs = append(errs, fmt.Errorf("persistentvolumeclaim %s: %w", name, err))
			continue
		}
		removed++
		log.Info("removed", "kind", "PersistentVolumeClaim", "namespace", o.Namespace, "name", name)
	}
	log.Info("cleanup done", "removed", removed, "failed", len(errs))
	return errors.Join(errs...)
}

// otherRelease returns the name of a k9w Deployment of another release in the
// namespace, or "".
func otherRelease(ctx context.Context, cs kubernetes.Interface, o Options) (string, error) {
	list, err := cs.AppsV1().Deployments(o.Namespace).List(ctx, metav1.ListOptions{LabelSelector: labelName + "=" + appName})
	if err != nil {
		return "", fmt.Errorf("uninstall: listing Deployments: %w", err)
	}
	for _, d := range list.Items {
		if d.Labels[labelInstance] != o.Release {
			return d.Name, nil
		}
	}
	return "", nil
}
