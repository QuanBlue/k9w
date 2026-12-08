package rightsizing

import (
	"strings"
	"testing"
	"time"
)

func TestAdviseHeadroom(t *testing.T) {
	u := Usage{CPUP95: 1000, MemP95: 100 * mi, MemMax: 100 * mi, Hours: 48}
	none := Resources{Unset, Unset, Unset, Unset}
	for _, c := range []struct {
		h        float64
		cpu, mem int64
	}{
		{0.20, 1200, 120 * mi},
		{0, 1000, 105 * mi}, // the peak + 5% floor of memory
		{0.5, 1500, 150 * mi},
		{2, 3000, 300 * mi},
		{5, 3000, 300 * mi}, // clamped to 200%
		{-1, 1000, 105 * mi},
	} {
		a := AdviseWith(none, u, c.h)
		if a.Suggested.CPUReq != c.cpu || a.Suggested.MemReq != c.mem {
			t.Errorf("headroom %v: cpu %d mem %d, want %d %d", c.h, a.Suggested.CPUReq, a.Suggested.MemReq, c.cpu, c.mem)
		}
	}
	// Advise is the default headroom, 20%.
	if a, b := Advise(none, u), AdviseWith(none, u, DefaultHeadroom); a != b || a.Suggested.CPUReq != 1200 {
		t.Errorf("default %+v %+v", a, b)
	}
	// The verdict follows the headroom: 1100m is enough at 5% and short at 20%.
	cur := Resources{1100, Unset, 110 * mi, Unset}
	if a := AdviseWith(cur, u, 0.05); a.Status != StatusOK {
		t.Errorf("at 5%%: %s", a.Status)
	}
	if a := AdviseWith(cur, u, 0.5); a.Suggested.CPUReq != 1500 {
		t.Errorf("at 50%%: %+v", a)
	}
}

func TestRoundUpPVC(t *testing.T) {
	p := DefaultParams()
	for _, c := range []struct {
		gib  float64
		want int64
	}{
		{0, 5}, {0.001, 5}, {4.99, 5}, {5, 5}, {5.01, 10},
		{49, 50}, {50, 50},
		{50.01, 60}, {51, 60}, {60, 60}, {61, 70}, {199.5, 200},
	} {
		if got := p.RoundUpPVC(c.gib * float64(GiB)); got != c.want*GiB {
			t.Errorf("%v GiB: %d GiB, want %d", c.gib, got/GiB, c.want)
		}
	}
	// Steps are configurable.
	p.PVCStep, p.PVCStepLarge, p.PVCStepAbove = 2*GiB, 25*GiB, 20*GiB
	if got := p.RoundUpPVC(7 * float64(GiB)); got != 8*GiB {
		t.Errorf("2 GiB step: %d", got/GiB)
	}
	if got := p.RoundUpPVC(21 * float64(GiB)); got != 25*GiB {
		t.Errorf("25 GiB step: %d", got/GiB)
	}
}

func TestSuggestPVC(t *testing.T) {
	p := DefaultParams() // 20%, 90 days
	day := float64(GiB)
	// 40 GiB now, 10 GiB at the start of a 30-day period: 1 GiB a day. In 90
	// days: 40 + 90 = 130 GiB, x1.2 = 156, rounded up to 160.
	u := PVCUsage{UsedNow: 40 * GiB, AtStart: 10 * GiB, HasStart: true, Days: 30}
	a := SuggestPVC(u, 100*GiB, p)
	if a.GrowthPerDay != day || a.GrowthSource != GrowthPeriod || a.SuggestedBytes != 160*GiB || a.Status != PVCUnder {
		t.Errorf("%+v", a)
	}
	// The same volume with a 200 GiB capacity is over.
	if a := SuggestPVC(u, 200*GiB, p); a.Status != PVCOver {
		t.Errorf("%+v", a)
	}
	if a := SuggestPVC(u, 160*GiB, p); a.Status != PVCOK {
		t.Errorf("%+v", a)
	}
	// A volume that shrank is not growing; never below what is used.
	u = PVCUsage{UsedNow: 8 * GiB, AtStart: 30 * GiB, HasStart: true, Days: 7}
	a = SuggestPVC(u, 100*GiB, p)
	if a.GrowthPerDay != 0 || a.SuggestedBytes != 10*GiB || a.SuggestedBytes < u.UsedNow {
		t.Errorf("%+v", a)
	}
	// No value at the start: the slope of the trend; none at all: not growing.
	u = PVCUsage{UsedNow: 10 * GiB, Slope: 0.5 * day, HasTrend: true, Days: 30}
	if a := SuggestPVC(u, 100*GiB, p); a.GrowthSource != GrowthTrend || a.SuggestedBytes != 70*GiB {
		// (10 + 45) x 1.2 = 66
		t.Errorf("%+v", a)
	}
	u = PVCUsage{UsedNow: 10 * GiB}
	if a := SuggestPVC(u, 100*GiB, p); a.GrowthSource != GrowthNone || a.SuggestedBytes != 15*GiB {
		// 12 -> 15
		t.Errorf("%+v", a)
	}
	// Headroom and horizon.
	p.Headroom, p.HorizonDays = 0, 30
	u = PVCUsage{UsedNow: 40 * GiB, AtStart: 10 * GiB, HasStart: true, Days: 30}
	if a := SuggestPVC(u, 1*GiB, p); a.SuggestedBytes != 70*GiB {
		t.Errorf("%+v", a)
	}
	// An empty volume still gets one step.
	if a := SuggestPVC(PVCUsage{}, 10*GiB, DefaultParams()); a.SuggestedBytes != 5*GiB || a.Status != PVCOver {
		t.Errorf("%+v", a)
	}
}

func TestSettings(t *testing.T) {
	h := 30
	s := Settings{HeadroomPercent: &h, HorizonDays: 60, PVCStepGiB: 2, TargetUtilPercent: 80}
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	p := s.Params()
	if p.Headroom != 0.3 || p.HorizonDays != 60 || p.PVCStep != 2*GiB || p.PVCStepLarge != 10*GiB || p.Target != 0.8 {
		t.Errorf("%+v", p)
	}
	if got := (Settings{}).Params(); got != DefaultParams() {
		t.Errorf("%+v", got)
	}
	zero := 0
	if p := (Settings{HeadroomPercent: &zero}).Params(); p.Headroom != 0 {
		t.Errorf("a headroom of 0 is a choice: %+v", p)
	}
	for _, bad := range []Settings{
		{HeadroomPercent: ptr(201)}, {HeadroomPercent: ptr(-1)}, {HorizonDays: -1}, {HorizonDays: MaxHorizonDays + 1},
		{PVCStepGiB: MaxPVCStepGiB + 1}, {TargetUtilPercent: 101},
	} {
		if err := bad.Validate(); err == nil {
			t.Errorf("%+v is accepted", bad)
		}
	}
}

func ptr(v int) *int { return &v }

func TestParse(t *testing.T) {
	if v, err := ParsePercent("headroom", "", 0.2, 0, 200); err != nil || v != 0.2 {
		t.Errorf("%v %v", v, err)
	}
	if v, err := ParsePercent("headroom", "12.5", 0.2, 0, 200); err != nil || v != 0.125 {
		t.Errorf("%v %v", v, err)
	}
	for _, s := range []string{"-1", "201", "x", "NaN", "Inf", "1e400"} {
		if _, err := ParsePercent("headroom", s, 0.2, 0, 200); err == nil {
			t.Errorf("%q is accepted", s)
		}
	}
	if v, err := ParseInt("horizon", "", 90, 1, 1095); err != nil || v != 90 {
		t.Errorf("%v %v", v, err)
	}
	for _, s := range []string{"0", "1096", "1.5", "x"} {
		if _, err := ParseInt("horizon", s, 90, 1, 1095); err == nil {
			t.Errorf("%q is accepted", s)
		}
	}
}

func TestWorkersNeeded(t *testing.T) {
	vm := VMSpec{VCPU: 8, RAMGiB: 32}
	// 70% of 8 vCPU is 5.6; of 32 GiB is 22.4.
	for _, c := range []struct {
		cpu, mem int64
		want     Need
	}{
		{0, 0, Need{}},
		{5600, 0, Need{ByCPU: 1, ByMem: 0, Nodes: 1, Limit: "cpu"}},
		{5601, 0, Need{ByCPU: 2, Nodes: 2, Limit: "cpu"}},
		{1000, 45 * GiB, Need{ByCPU: 1, ByMem: 3, Nodes: 3, Limit: "memory"}},
		{56000, 100 * GiB, Need{ByCPU: 10, ByMem: 5, Nodes: 10, Limit: "cpu"}},
	} {
		if got := WorkersNeeded(vm, 0.7, c.cpu, c.mem); got != c.want {
			t.Errorf("%d %d: %+v, want %+v", c.cpu, c.mem, got, c.want)
		}
	}
	// A lower utilisation target needs more machines; a bad spec none.
	if got := WorkersNeeded(vm, 0.5, 8000, 0); got.Nodes != 2 {
		t.Errorf("%+v", got)
	}
	if got := WorkersNeeded(VMSpec{}, 0.7, 8000, 0); got != (Need{}) {
		t.Errorf("%+v", got)
	}
	if got := WorkersNeeded(vm, 0, 8000, 0); got != (Need{}) {
		t.Errorf("%+v", got)
	}
	for _, bad := range []VMSpec{{0, 8}, {8, 0}, {-1, 8}, {5000, 8}, {8, 70000}} {
		if bad.Valid() == nil {
			t.Errorf("%+v is accepted", bad)
		}
	}
}

func TestProject(t *testing.T) {
	m := func(cpu, mem, pvc int64) Measures {
		return Measures{CPURequest: cpu * 2, CPUP95: cpu, CPUSuggested: cpu + 1, MemRequest: mem * 2, MemP95: mem, MemSuggested: mem + 1, PVCBefore: pvc * 2, PVCAfter: pvc}
	}
	in := ProjectionInput{
		CurrentUsers: 1000,
		Targets:      []Target{{"now", 1000}, {"Q1", 2000}, {"Q2", 2500}},
		Namespaces:   []NSBase{{"a", m(1000, 4*GiB, 10*GiB)}, {"b", m(500, 2*GiB, 20*GiB)}},
		VM:           VMSpec{VCPU: 4, RAMGiB: 16}, Utilisation: 0.5,
	}
	rows, err := Project(in)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 3 || rows[0].Factor != 1 || rows[1].Factor != 2 || rows[2].Factor != 2.5 {
		t.Fatalf("%+v", rows)
	}
	// The first target is the base itself.
	if got, want := rows[0].Totals, m(1000, 4*GiB, 10*GiB).Add(m(500, 2*GiB, 20*GiB)); got != want {
		t.Errorf("base %+v, want %+v", got, want)
	}
	q1 := rows[1].Totals
	if q1.CPUP95 != 3000 || q1.MemP95 != 12*GiB || q1.PVCAfter != 60*GiB || q1.PVCBefore != 120*GiB {
		t.Errorf("Q1 %+v", q1)
	}
	// GB per account: 60 GiB over 2000 users.
	if got := rows[1].PerUser.PVCGiB; got != 0.03 {
		t.Errorf("per user %v", got)
	}
	// Machines of 4 vCPU x 50% = 2 vCPU: the 3002m of Q1 take 2.
	if w := rows[1].WorkersSuggested; w == nil || w.ByCPU != 2 || w.ByMem != 2 {
		t.Errorf("workers %+v", w)
	}
	if w := rows[1].WorkersP95; w == nil || w.ByCPU != 2 {
		t.Errorf("p95 workers %+v", w)
	}
	// No machine size: no workers.
	in.VM = VMSpec{}
	rows, _ = Project(in)
	if rows[0].WorkersSuggested != nil {
		t.Errorf("%+v", rows[0])
	}
	// A namespace with its own users follows them; one without a label of the
	// target follows the global count.
	in.PerNamespace = []NSUsers{{Namespace: "b", Current: 100, Targets: []Target{{"Q1", 400}}}}
	rows, err = Project(in)
	if err != nil {
		t.Fatal(err)
	}
	if got := rows[1].PerNamespace[1].CPUP95; got != 2000 { // b: 500 x 4
		t.Errorf("b at Q1: %d", got)
	}
	if got := rows[1].PerNamespace[0].CPUP95; got != 2000 { // a: 1000 x 2
		t.Errorf("a at Q1: %d", got)
	}
	if got := rows[2].PerNamespace[1].CPUP95; got != 1250 { // b has no Q2: 500 x 2.5
		t.Errorf("b at Q2: %d", got)
	}
}

func TestProjectValidation(t *testing.T) {
	ok := ProjectionInput{CurrentUsers: 10, Targets: []Target{{"a", 20}}}
	if _, err := Project(ok); err != nil {
		t.Fatal(err)
	}
	many := make([]Target, MaxTargets+1)
	for i := range many {
		many[i] = Target{Label: string(rune('a' + i)), Users: 1}
	}
	for name, mut := range map[string]func(*ProjectionInput){
		"no users":         func(in *ProjectionInput) { in.CurrentUsers = 0 },
		"too many users":   func(in *ProjectionInput) { in.CurrentUsers = MaxUsers + 1 },
		"no targets":       func(in *ProjectionInput) { in.Targets = nil },
		"too many targets": func(in *ProjectionInput) { in.Targets = many },
		"empty label":      func(in *ProjectionInput) { in.Targets = []Target{{"", 1}} },
		"long label":       func(in *ProjectionInput) { in.Targets = []Target{{strings.Repeat("x", MaxLabelLen+1), 1}} },
		"control label":    func(in *ProjectionInput) { in.Targets = []Target{{"a\nb", 1}} },
		"label twice":      func(in *ProjectionInput) { in.Targets = []Target{{"a", 1}, {"a", 2}} },
		"negative users":   func(in *ProjectionInput) { in.Targets = []Target{{"a", -1}} },
		"huge users":       func(in *ProjectionInput) { in.Targets = []Target{{"a", MaxUsers + 1}} },
		"ns twice": func(in *ProjectionInput) {
			in.PerNamespace = []NSUsers{{Namespace: "a", Current: 1}, {Namespace: "a", Current: 1}}
		},
		"ns without users": func(in *ProjectionInput) { in.PerNamespace = []NSUsers{{Namespace: "a"}} },
		"bad vm":           func(in *ProjectionInput) { in.VM = VMSpec{VCPU: 4} },
	} {
		in := ok
		mut(&in)
		if _, err := Project(in); err == nil {
			t.Errorf("%s is accepted", name)
		}
	}
	// Zero users in a target is a valid point: everything scales to nothing.
	rows, err := Project(ProjectionInput{CurrentUsers: 10, Targets: []Target{{"off", 0}},
		Namespaces: []NSBase{{"a", Measures{CPUP95: 100}}}})
	if err != nil || rows[0].Totals.CPUP95 != 0 || rows[0].PerUser != (PerUser{}) {
		t.Errorf("%v %+v", err, rows)
	}
}

func TestPromStep(t *testing.T) {
	if got := windowText(7 * 24 * time.Hour); got != "168h" {
		t.Error(got)
	}
}
