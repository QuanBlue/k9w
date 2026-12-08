package rightsizing

// The arithmetic of the sizing report, free of Kubernetes and Prometheus: the
// parameters of a request, the suggested size of a volume, the number of worker
// machines for a load, and the projection of the totals to more users. Each is
// a pure function so that the numbers of a sizing document can be checked by
// hand.

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
)

// Binary units.
const (
	KiB int64 = 1 << 10
	MiB int64 = 1 << 20
	GiB int64 = 1 << 30
)

// Defaults and bounds of the parameters of a report.
const (
	DefaultHorizonDays = 90
	MaxHorizonDays     = 1095

	// A volume is rounded up to a multiple of the small step up to the
	// threshold, of the large step above it.
	DefaultPVCStepGiB      = 5
	DefaultPVCStepLargeGiB = 10
	DefaultPVCStepAboveGiB = 50
	MaxPVCStepGiB          = 1024

	DefaultTargetUtilisation = 0.70
	maxMachineVCPU           = 4096
	maxMachineRAMGiB         = 65536
)

// Params are the numbers a report is computed with.
type Params struct {
	// Headroom is added to a p95 (0.2: p95 x 1.2) for CPU, memory and volumes.
	Headroom float64
	// HorizonDays is how far a volume's growth is projected.
	HorizonDays int
	// PVCStep and PVCStepLarge are the rounding steps (bytes) of a volume size
	// up to and above PVCStepAbove.
	PVCStep, PVCStepLarge, PVCStepAbove int64
	// Target is the utilisation a machine may be planned to (0.7: 70%).
	Target float64
}

// DefaultParams are the numbers of a report with nothing asked and nothing set
// by the admin.
func DefaultParams() Params {
	return Params{
		Headroom: DefaultHeadroom, HorizonDays: DefaultHorizonDays,
		PVCStep: DefaultPVCStepGiB * GiB, PVCStepLarge: DefaultPVCStepLargeGiB * GiB, PVCStepAbove: DefaultPVCStepAboveGiB * GiB,
		Target: DefaultTargetUtilisation,
	}
}

// Settings are the defaults the admin console can set for the whole
// installation. Zero values mean "not set": the built-in default applies.
type Settings struct {
	// Enabled is the switch of the admin console: nil leaves the deployment's
	// default (--rightsizing, rightsizing.enabled).
	Enabled           *bool `json:"enabled,omitempty"`
	HeadroomPercent   *int  `json:"headroomPercent,omitempty"`
	HorizonDays       int   `json:"horizonDays,omitempty"`
	PVCStepGiB        int   `json:"pvcStepGiB,omitempty"`
	PVCStepLargeGiB   int   `json:"pvcStepLargeGiB,omitempty"`
	TargetUtilPercent int   `json:"targetUtilisationPercent,omitempty"`
}

// ErrSettings is wrapped by the errors Validate returns.
var ErrSettings = errors.New("invalid right-sizing settings")

// Validate checks the bounds of s.
func (s Settings) Validate() error {
	bad := func(format string, a ...any) error {
		return fmt.Errorf("%w: %s", ErrSettings, fmt.Sprintf(format, a...))
	}
	if s.HeadroomPercent != nil && (*s.HeadroomPercent < 0 || *s.HeadroomPercent > int(MaxHeadroom*100)) {
		return bad("headroomPercent must be 0 to %d", int(MaxHeadroom*100))
	}
	if s.HorizonDays < 0 || s.HorizonDays > MaxHorizonDays {
		return bad("horizonDays must be 1 to %d", MaxHorizonDays)
	}
	if s.PVCStepGiB < 0 || s.PVCStepGiB > MaxPVCStepGiB || s.PVCStepLargeGiB < 0 || s.PVCStepLargeGiB > MaxPVCStepGiB {
		return bad("the volume steps must be 1 to %d GiB", MaxPVCStepGiB)
	}
	if s.TargetUtilPercent < 0 || s.TargetUtilPercent > 100 {
		return bad("targetUtilisationPercent must be 1 to 100")
	}
	return nil
}

// Params returns the built-in defaults changed by s.
func (s Settings) Params() Params {
	p := DefaultParams()
	if s.HeadroomPercent != nil {
		p.Headroom = float64(*s.HeadroomPercent) / 100
	}
	if s.HorizonDays > 0 {
		p.HorizonDays = s.HorizonDays
	}
	if s.PVCStepGiB > 0 {
		p.PVCStep = int64(s.PVCStepGiB) * GiB
	}
	if s.PVCStepLargeGiB > 0 {
		p.PVCStepLarge = int64(s.PVCStepLargeGiB) * GiB
	}
	if s.TargetUtilPercent > 0 {
		p.Target = float64(s.TargetUtilPercent) / 100
	}
	return p
}

// ParsePercent reads a whole or decimal percentage "0" to max ("20", "12.5") as a
// fraction. "" gives def.
func ParsePercent(name, s string, def, lo, hi float64) (float64, error) {
	if s == "" {
		return def, nil
	}
	v, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v < lo || v > hi {
		return 0, fmt.Errorf("%s must be a number from %g to %g", name, lo, hi)
	}
	return v / 100, nil
}

// ParseInt reads a whole number within [lo, hi]; "" gives def.
func ParseInt(name, s string, def, lo, hi int) (int, error) {
	if s == "" {
		return def, nil
	}
	v, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil || v < lo || v > hi {
		return 0, fmt.Errorf("%s must be a whole number from %d to %d", name, lo, hi)
	}
	return v, nil
}

// ---- volumes ----

// Volume statuses.
const (
	PVCOver   = "over"    // the suggested size is below the capacity
	PVCUnder  = "under"   // the suggested size is above the capacity
	PVCOK     = "ok"      // the same
	PVCNoData = "no-data" // nothing is known of its use
)

// Growth sources.
const (
	GrowthPeriod = "period" // from the value at the start of the period to now
	GrowthTrend  = "trend"  // from the slope over the period (no value at its start)
	GrowthNone   = "none"   // not known: the volume is taken as not growing
)

// PVCUsage is what the metrics say of one volume over the period.
type PVCUsage struct {
	UsedNow int64 `json:"usedNow"`
	P95     int64 `json:"p95"`
	Max     int64 `json:"max"`
	// AtStart is the use at the start of the period; HasStart says it is known.
	AtStart  int64 `json:"atStart"`
	HasStart bool  `json:"hasStart"`
	// Slope is the growth per day of the trend (bytes), when HasTrend.
	Slope    float64 `json:"-"`
	HasTrend bool    `json:"-"`
	// Days is the length of the period.
	Days float64 `json:"-"`
}

// PVCAdvice is the verdict about one volume.
type PVCAdvice struct {
	Status string `json:"status"`
	// GrowthPerDay is in bytes, never negative: a volume that shrank is taken as
	// not growing.
	GrowthPerDay float64 `json:"growthPerDay"`
	GrowthSource string  `json:"growthSource"`
	// SuggestedBytes is the size to give the volume: (used now + growth per day
	// x horizon) x (1 + headroom), rounded up to the step, and never below what
	// is used. Equal to the capacity for a volume without data.
	SuggestedBytes int64 `json:"suggestedBytes"`
}

// GrowthPerDay is how much a volume grows in a day.
func (u PVCUsage) GrowthPerDay() (perDay float64, source string) {
	switch {
	case u.HasStart && u.Days > 0:
		return max(float64(u.UsedNow-u.AtStart)/u.Days, 0), GrowthPeriod
	case u.HasTrend:
		return max(u.Slope, 0), GrowthTrend
	}
	return 0, GrowthNone
}

// StepFor is the rounding step of a size.
func (p Params) StepFor(size float64) int64 {
	if size > float64(p.PVCStepAbove) {
		return p.PVCStepLarge
	}
	return p.PVCStep
}

// RoundUpPVC rounds a size up to the step of its range: a multiple of 5 GiB up
// to 50 GiB, of 10 GiB above (the defaults), at least one step. A size that
// falls just above the threshold is rounded with the large step.
func (p Params) RoundUpPVC(size float64) int64 {
	step := p.StepFor(size)
	if step <= 0 {
		step = GiB
	}
	// A size within a rounding error of a multiple is that multiple.
	n := math.Ceil(size/float64(step) - 1e-9)
	if n < 1 {
		n = 1
	}
	return int64(n) * step
}

// SuggestPVC applies the rule to one volume of the given capacity (bytes).
func SuggestPVC(u PVCUsage, capacity int64, p Params) PVCAdvice {
	perDay, src := u.GrowthPerDay()
	raw := (float64(u.UsedNow) + perDay*float64(p.HorizonDays)) * (1 + p.Headroom)
	raw = max(raw, float64(u.UsedNow))
	sug := p.RoundUpPVC(raw)
	a := PVCAdvice{GrowthPerDay: perDay, GrowthSource: src, SuggestedBytes: sug, Status: PVCOK}
	switch {
	case sug < capacity:
		a.Status = PVCOver
	case sug > capacity:
		a.Status = PVCUnder
	}
	return a
}

// ---- machines ----

// VMSpec is the size of one worker machine.
type VMSpec struct {
	VCPU   float64 `json:"vcpu"`
	RAMGiB float64 `json:"ramGiB"`
}

// Valid reports whether the spec can be divided by.
func (v VMSpec) Valid() error {
	if v.VCPU <= 0 || v.VCPU > maxMachineVCPU || math.IsNaN(v.VCPU) {
		return fmt.Errorf("vcpu must be above 0 and at most %d", maxMachineVCPU)
	}
	if v.RAMGiB <= 0 || v.RAMGiB > maxMachineRAMGiB || math.IsNaN(v.RAMGiB) {
		return fmt.Errorf("ramGiB must be above 0 and at most %d", maxMachineRAMGiB)
	}
	return nil
}

// Need is the number of machines a load takes.
type Need struct {
	ByCPU int `json:"byCpu"`
	ByMem int `json:"byMem"`
	// Nodes is the larger of the two; Limit says which resource decides.
	Nodes int    `json:"nodes"`
	Limit string `json:"limit"`
}

// WorkersNeeded is how many machines of spec carry cpuMilli and memBytes when
// each is to be used up to target (0.7: 70%) of its size.
func WorkersNeeded(vm VMSpec, target float64, cpuMilli, memBytes int64) Need {
	if vm.Valid() != nil || target <= 0 {
		return Need{}
	}
	cpu := float64(cpuMilli) / 1000 / (vm.VCPU * target)
	mem := float64(memBytes) / float64(GiB) / (vm.RAMGiB * target)
	n := Need{ByCPU: ceilCount(cpu), ByMem: ceilCount(mem)}
	n.Nodes, n.Limit = n.ByCPU, "cpu"
	if n.ByMem > n.ByCPU {
		n.Nodes, n.Limit = n.ByMem, "memory"
	}
	if n.Nodes == 0 {
		n.Limit = ""
	}
	return n
}

func ceilCount(v float64) int {
	if v <= 0 || math.IsNaN(v) {
		return 0
	}
	return int(math.Ceil(v - 1e-9))
}

// ---- projection ----

// Measures are the totals of a scope (a namespace or the cluster): CPU in
// millicores, memory and volumes in bytes. Request is what is set now, P95 what
// is used, Suggested what the rule says; PVCBefore is the capacity of the
// volumes and PVCAfter their suggested size.
type Measures struct {
	CPURequest   int64 `json:"cpuRequest"`
	CPUP95       int64 `json:"cpuP95"`
	CPUSuggested int64 `json:"cpuSuggested"`
	MemRequest   int64 `json:"memRequest"`
	MemP95       int64 `json:"memP95"`
	MemSuggested int64 `json:"memSuggested"`
	PVCBefore    int64 `json:"pvcBefore"`
	PVCAfter     int64 `json:"pvcAfter"`
}

// Add returns m + o.
func (m Measures) Add(o Measures) Measures {
	return Measures{
		m.CPURequest + o.CPURequest, m.CPUP95 + o.CPUP95, m.CPUSuggested + o.CPUSuggested,
		m.MemRequest + o.MemRequest, m.MemP95 + o.MemP95, m.MemSuggested + o.MemSuggested,
		m.PVCBefore + o.PVCBefore, m.PVCAfter + o.PVCAfter,
	}
}

// Scale returns m x f, each number rounded up.
func (m Measures) Scale(f float64) Measures {
	s := func(v int64) int64 { return int64(math.Ceil(float64(v)*f - 1e-6)) }
	return Measures{
		s(m.CPURequest), s(m.CPUP95), s(m.CPUSuggested),
		s(m.MemRequest), s(m.MemP95), s(m.MemSuggested),
		s(m.PVCBefore), s(m.PVCAfter),
	}
}

// Target is a point of a projection: a label ("2027 Q1") and the users then.
type Target struct {
	Label string `json:"label"`
	Users int64  `json:"users"`
}

// NSBase is the totals of one namespace.
type NSBase struct {
	Namespace string `json:"namespace"`
	Measures
}

// NSUsers gives one namespace its own users: its totals follow its own count,
// not the global one. A target with no entry here for its label uses the global
// factor.
type NSUsers struct {
	Namespace string   `json:"namespace"`
	Current   int64    `json:"current"`
	Targets   []Target `json:"targets"`
}

// Bounds of a projection.
const (
	MaxTargets      = 24
	MaxUsers        = 1_000_000_000
	MaxLabelLen     = 64
	MaxNSProjection = 200
)

// ProjectionInput is everything a projection needs.
type ProjectionInput struct {
	CurrentUsers int64
	Targets      []Target
	Namespaces   []NSBase
	PerNamespace []NSUsers
	VM           VMSpec
	Utilisation  float64
}

// PerUser are the ratios of a target: the totals divided by its users.
type PerUser struct {
	CPUMilli float64 `json:"cpuMilli"`
	MemMiB   float64 `json:"memMiB"`
	PVCGiB   float64 `json:"pvcGiB"`
}

// ProjectionRow is the result for one target.
type ProjectionRow struct {
	Label  string   `json:"label"`
	Users  int64    `json:"users"`
	Factor float64  `json:"factor"`
	Totals Measures `json:"totals"`
	// PerNamespace is every namespace scaled, in the order of the input.
	PerNamespace []NSBase `json:"perNamespace,omitempty"`
	PerUser      PerUser  `json:"perUser"`
	// WorkersSuggested and WorkersP95 are the machines for the suggested
	// requests and for the p95 of use; nil without a machine size.
	WorkersSuggested *Need `json:"workersSuggested,omitempty"`
	WorkersP95       *Need `json:"workersP95,omitempty"`
}

// Validate checks the bounds of the input.
func (in ProjectionInput) Validate() error {
	if in.CurrentUsers < 1 || in.CurrentUsers > MaxUsers {
		return fmt.Errorf("users.current must be 1 to %d", MaxUsers)
	}
	if n := len(in.Targets); n == 0 || n > MaxTargets {
		return fmt.Errorf("give 1 to %d targets", MaxTargets)
	}
	if err := checkTargets("targets", in.Targets); err != nil {
		return err
	}
	if len(in.PerNamespace) > MaxNSProjection {
		return fmt.Errorf("at most %d perNamespace entries", MaxNSProjection)
	}
	seen := map[string]bool{}
	for _, n := range in.PerNamespace {
		if n.Namespace == "" || seen[n.Namespace] {
			return errors.New("perNamespace: a namespace is empty or listed twice")
		}
		seen[n.Namespace] = true
		if n.Current < 1 || n.Current > MaxUsers {
			return fmt.Errorf("perNamespace %s: current must be 1 to %d", n.Namespace, MaxUsers)
		}
		if len(n.Targets) > MaxTargets {
			return fmt.Errorf("perNamespace %s: at most %d targets", n.Namespace, MaxTargets)
		}
		if err := checkTargets("perNamespace "+n.Namespace, n.Targets); err != nil {
			return err
		}
	}
	if in.VM != (VMSpec{}) {
		if err := in.VM.Valid(); err != nil {
			return err
		}
	}
	return nil
}

func checkTargets(what string, ts []Target) error {
	seen := map[string]bool{}
	for _, t := range ts {
		if t.Label == "" || len(t.Label) > MaxLabelLen || !printableLabel(t.Label) {
			return fmt.Errorf("%s: a label is 1 to %d printable characters", what, MaxLabelLen)
		}
		if seen[t.Label] {
			return fmt.Errorf("%s: the label %q is used twice", what, t.Label)
		}
		seen[t.Label] = true
		if t.Users < 0 || t.Users > MaxUsers {
			return fmt.Errorf("%s: users of %q must be 0 to %d", what, t.Label, MaxUsers)
		}
	}
	return nil
}

func printableLabel(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f || r == '�' {
			return false
		}
	}
	return true
}

// Project scales the totals linearly with the users: a target of 2000 users on a
// base of 1000 doubles every number. A namespace with its own count (PerNamespace)
// follows that count for the labels it lists. The workers needed are computed on
// the scaled totals when the input has a machine size.
func Project(in ProjectionInput) ([]ProjectionRow, error) {
	if err := in.Validate(); err != nil {
		return nil, err
	}
	own := map[string]NSUsers{}
	for _, n := range in.PerNamespace {
		own[n.Namespace] = n
	}
	util := in.Utilisation
	if util <= 0 {
		util = DefaultTargetUtilisation
	}
	out := make([]ProjectionRow, 0, len(in.Targets))
	for _, t := range in.Targets {
		row := ProjectionRow{Label: t.Label, Users: t.Users, Factor: float64(t.Users) / float64(in.CurrentUsers)}
		for _, ns := range in.Namespaces {
			f := row.Factor
			if o, ok := own[ns.Namespace]; ok {
				for _, ot := range o.Targets {
					if ot.Label == t.Label {
						f = float64(ot.Users) / float64(o.Current)
					}
				}
			}
			scaled := NSBase{Namespace: ns.Namespace, Measures: ns.Measures.Scale(f)}
			row.PerNamespace = append(row.PerNamespace, scaled)
			row.Totals = row.Totals.Add(scaled.Measures)
		}
		if t.Users > 0 {
			u := float64(t.Users)
			row.PerUser = PerUser{
				CPUMilli: float64(row.Totals.CPUSuggested) / u,
				MemMiB:   float64(row.Totals.MemSuggested) / float64(MiB) / u,
				PVCGiB:   float64(row.Totals.PVCAfter) / float64(GiB) / u,
			}
		}
		if in.VM != (VMSpec{}) {
			a := WorkersNeeded(in.VM, util, row.Totals.CPUSuggested, row.Totals.MemSuggested)
			b := WorkersNeeded(in.VM, util, row.Totals.CPUP95, row.Totals.MemP95)
			row.WorkersSuggested, row.WorkersP95 = &a, &b
		}
		out = append(out, row)
	}
	return out, nil
}
