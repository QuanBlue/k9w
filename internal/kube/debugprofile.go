package kube

import (
	"fmt"

	corev1 "k8s.io/api/core/v1"
)

// DebugMode selects how a debug container is started.
type DebugMode string

const (
	DebugModeEphemeral DebugMode = "ephemeral"
	DebugModeCopy      DebugMode = "copy"
	DebugModeNode      DebugMode = "node"
)

// DebugProfile selects the security profile applied to a debug container and,
// in node mode, to the debug pod.
type DebugProfile string

const (
	ProfileGeneral    DebugProfile = "general"
	ProfileBaseline   DebugProfile = "baseline"
	ProfileRestricted DebugProfile = "restricted"
	ProfileNetadmin   DebugProfile = "netadmin"
	ProfileSysadmin   DebugProfile = "sysadmin"
)

// ValidDebugMode reports whether m is a supported debug mode.
func ValidDebugMode(m string) bool {
	switch DebugMode(m) {
	case DebugModeEphemeral, DebugModeCopy, DebugModeNode:
		return true
	}
	return false
}

// ValidDebugProfile reports whether p is a supported debug profile.
func ValidDebugProfile(p string) bool {
	switch DebugProfile(p) {
	case ProfileGeneral, ProfileBaseline, ProfileRestricted, ProfileNetadmin, ProfileSysadmin:
		return true
	}
	return false
}

// DebugProfiles returns the list of allowed debug profiles in display order.
func DebugProfiles(allowSysadmin bool) []string {
	out := []string{
		string(ProfileGeneral),
		string(ProfileBaseline),
		string(ProfileRestricted),
		string(ProfileNetadmin),
	}
	if allowSysadmin {
		out = append(out, string(ProfileSysadmin))
	}
	return out
}

type profileKey struct {
	profile DebugProfile
	mode    DebugMode
}

// debugProfileRule mirrors kubectl v1.32
// staging/src/k8s.io/kubectl/pkg/cmd/debug/profiles.go as a table so k9w does
// not import k8s.io/kubectl (container image limit is 25 MB).
type debugProfileRule struct {
	hostNetwork bool
	hostPID     bool
	hostIPC     bool
	mountHost   bool
	secCtx      func() *corev1.SecurityContext
}

func debugBoolPtr(b bool) *bool { return &b }

func restrictedSecCtx() *corev1.SecurityContext {
	return &corev1.SecurityContext{
		AllowPrivilegeEscalation: debugBoolPtr(false),
		RunAsNonRoot:             debugBoolPtr(true),
		Capabilities: &corev1.Capabilities{
			Drop: []corev1.Capability{"ALL"},
		},
		SeccompProfile: &corev1.SeccompProfile{
			Type: corev1.SeccompProfileTypeRuntimeDefault,
		},
	}
}

func netadminSecCtx() *corev1.SecurityContext {
	return &corev1.SecurityContext{
		Capabilities: &corev1.Capabilities{
			Add: []corev1.Capability{"NET_ADMIN", "NET_RAW"},
		},
	}
}

func sysadminSecCtx() *corev1.SecurityContext {
	return &corev1.SecurityContext{
		Privileged: debugBoolPtr(true),
	}
}

var debugProfileTable = map[profileKey]debugProfileRule{
	// general
	{ProfileGeneral, DebugModeEphemeral}: {},
	{ProfileGeneral, DebugModeCopy}:      {},
	{ProfileGeneral, DebugModeNode}:      {hostNetwork: true, hostPID: true, hostIPC: true, mountHost: true},

	// baseline: no privileged, no added capabilities, no host namespaces
	{ProfileBaseline, DebugModeEphemeral}: {},
	{ProfileBaseline, DebugModeCopy}:      {},
	{ProfileBaseline, DebugModeNode}:      {},

	// restricted: Pod Security Standards restricted profile
	{ProfileRestricted, DebugModeEphemeral}: {secCtx: restrictedSecCtx},
	{ProfileRestricted, DebugModeCopy}:      {secCtx: restrictedSecCtx},
	{ProfileRestricted, DebugModeNode}:      {secCtx: restrictedSecCtx},

	// netadmin: NET_ADMIN + NET_RAW; node mode also shares host network
	{ProfileNetadmin, DebugModeEphemeral}: {secCtx: netadminSecCtx},
	{ProfileNetadmin, DebugModeCopy}:      {secCtx: netadminSecCtx},
	{ProfileNetadmin, DebugModeNode}:      {hostNetwork: true, secCtx: netadminSecCtx},

	// sysadmin: privileged container; node mode adds host namespaces and /host
	{ProfileSysadmin, DebugModeEphemeral}: {secCtx: sysadminSecCtx},
	{ProfileSysadmin, DebugModeCopy}:      {secCtx: sysadminSecCtx},
	{ProfileSysadmin, DebugModeNode}:      {hostNetwork: true, hostPID: true, hostIPC: true, mountHost: true, secCtx: sysadminSecCtx},
}

func lookupProfile(profile DebugProfile, mode DebugMode) (debugProfileRule, error) {
	r, ok := debugProfileTable[profileKey{profile, mode}]
	if !ok {
		return debugProfileRule{}, fmt.Errorf("kube: unsupported debug profile %q for mode %q", profile, mode)
	}
	return r, nil
}

// ApplyEphemeralProfile applies profile to an ephemeral container.
func ApplyEphemeralProfile(ec *corev1.EphemeralContainer, profile DebugProfile) error {
	r, err := lookupProfile(profile, DebugModeEphemeral)
	if err != nil {
		return err
	}
	if r.secCtx != nil {
		ec.SecurityContext = r.secCtx()
	} else {
		ec.SecurityContext = nil
	}
	return nil
}

// ApplyDebugProfile applies profile for mode (copy or node) to pod and the
// named container inside pod.Spec.Containers.
func ApplyDebugProfile(pod *corev1.Pod, container string, profile DebugProfile, mode DebugMode) error {
	if mode != DebugModeCopy && mode != DebugModeNode {
		return fmt.Errorf("kube: ApplyDebugProfile requires copy or node mode, got %q", mode)
	}
	r, err := lookupProfile(profile, mode)
	if err != nil {
		return err
	}
	idx := -1
	for i := range pod.Spec.Containers {
		if pod.Spec.Containers[i].Name == container {
			idx = i
			break
		}
	}
	if idx < 0 {
		return fmt.Errorf("kube: container %q not found in pod", container)
	}
	c := &pod.Spec.Containers[idx]
	if r.secCtx != nil {
		c.SecurityContext = r.secCtx()
	} else {
		c.SecurityContext = nil
	}
	if mode == DebugModeNode {
		pod.Spec.HostNetwork = r.hostNetwork
		pod.Spec.HostPID = r.hostPID
		pod.Spec.HostIPC = r.hostIPC
		if r.mountHost {
			ensureHostRootMount(pod, c)
		} else {
			removeHostRootMount(pod, c)
		}
	}
	return nil
}

const hostRootVolumeName = "host-root"

func ensureHostRootMount(pod *corev1.Pod, c *corev1.Container) {
	hasVol := false
	for _, v := range pod.Spec.Volumes {
		if v.Name == hostRootVolumeName {
			hasVol = true
			break
		}
	}
	if !hasVol {
		pod.Spec.Volumes = append(pod.Spec.Volumes, corev1.Volume{
			Name: hostRootVolumeName,
			VolumeSource: corev1.VolumeSource{
				HostPath: &corev1.HostPathVolumeSource{Path: "/"},
			},
		})
	}
	for _, m := range c.VolumeMounts {
		if m.Name == hostRootVolumeName {
			return
		}
	}
	c.VolumeMounts = append(c.VolumeMounts, corev1.VolumeMount{
		Name:      hostRootVolumeName,
		MountPath: "/host",
	})
}

func removeHostRootMount(pod *corev1.Pod, c *corev1.Container) {
	vols := pod.Spec.Volumes[:0]
	for _, v := range pod.Spec.Volumes {
		if v.Name != hostRootVolumeName {
			vols = append(vols, v)
		}
	}
	if len(vols) == 0 {
		pod.Spec.Volumes = nil
	} else {
		pod.Spec.Volumes = vols
	}
	mounts := c.VolumeMounts[:0]
	for _, m := range c.VolumeMounts {
		if m.Name != hostRootVolumeName {
			mounts = append(mounts, m)
		}
	}
	if len(mounts) == 0 {
		c.VolumeMounts = nil
	} else {
		c.VolumeMounts = mounts
	}
}
