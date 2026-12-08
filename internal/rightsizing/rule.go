// Package rightsizing compares the CPU and memory requests and limits of
// workloads with what their containers really use, and suggests better values.
//
// Usage comes from the Prometheus k9w is connected to, else from samples k9w
// takes of metrics-server itself and keeps as per-hour p95 and max in its
// central state (a Secret in a cluster). The package decides and stores; who
// may see or change a workload is decided by the callers.
package rightsizing

import "math"

// Unset marks a request or limit that is not set.
const Unset = -1

const mi = 1 << 20

// The numbers of the rule (documented in the user guide).
const (
	// DefaultHeadroom is the share added to the p95 of use for a suggested
	// request (20%): request = p95 x (1 + headroom). A request can pick another
	// (AdviseWith); the admin console sets the default of the installation.
	DefaultHeadroom = 0.20
	// MaxHeadroom is the largest headroom a request may ask for (200%).
	MaxHeadroom = 2.0

	// memPeak: a memory request is never below the peak plus 5%, whatever the
	// headroom, so that a container is not suggested a request it has already
	// outgrown.
	memPeak     = 1.05
	limitFactor = 1.5

	cpuStep = 5       // millicores
	minCPU  = 10      // millicores
	minMem  = 16 * mi // bytes

	overFactor = 1.5
	overCPU    = 50      // millicores of waste, more than this
	overMem    = 64 * mi // bytes of waste, more than this
	oomShare   = 0.9

	// MinHours of data a container needs before it gets a suggestion.
	MinHours = 24
)

// Statuses of a container.
const (
	StatusOver       = "over"
	StatusUnder      = "under"
	StatusOK         = "ok"
	StatusCollecting = "collecting"
)

// Resources are requests and limits: CPU in millicores, memory in bytes,
// Unset when not set.
type Resources struct {
	CPUReq int64 `json:"cpuRequest"`
	CPULim int64 `json:"cpuLimit"`
	MemReq int64 `json:"memRequest"`
	MemLim int64 `json:"memLimit"`
}

// Usage is what a container used over the window: CPU in millicores, memory in
// bytes. Hours is how much of the window has data.
type Usage struct {
	CPUP95 int64   `json:"cpuP95"`
	MemP95 int64   `json:"memP95"`
	MemMax int64   `json:"memMax"`
	Hours  float64 `json:"hours"`
}

// Advice is the verdict about one container.
type Advice struct {
	Status string `json:"status"`
	// Suggested requests and limits. A limit equals the current one when no
	// change is suggested, Unset when there is none.
	Suggested Resources `json:"suggested"`
	// OOMRisk: the memory peak is above 90% of the limit. Throttle: the CPU
	// limit is below the p95 of use.
	OOMRisk  bool `json:"oomRisk,omitempty"`
	Throttle bool `json:"throttle,omitempty"`
	// CPUSave and MemSave are what one replica would free when it is
	// over-provisioned, else 0.
	CPUSave int64 `json:"cpuSave"`
	MemSave int64 `json:"memSave"`
}

// scale is v × f rounded up, without the error of binary fractions (100 × 1.15
// is 115, not 115.00000000000001).
func scale(v int64, f float64) int64 { return int64(math.Ceil(float64(v)*f - 1e-6)) }

func roundUp(v, step int64) int64 {
	if r := v % step; r != 0 {
		v += step - r
	}
	return v
}

// Advise applies the rule to one container with the default headroom. With less
// than MinHours of data it only says so.
func Advise(cur Resources, u Usage) Advice { return AdviseWith(cur, u, DefaultHeadroom) }

// AdviseWith applies the rule with the given headroom (0 to MaxHeadroom): the
// suggested CPU request is the p95 x (1 + headroom), the memory request the same
// or the peak + 5%, whichever is larger. The verdict (over, under) compares the
// current requests with those suggested values, so it follows the headroom.
func AdviseWith(cur Resources, u Usage, headroom float64) Advice {
	headroom = min(max(headroom, 0), MaxHeadroom)
	f := 1 + headroom
	if u.Hours < MinHours {
		return Advice{Status: StatusCollecting, Suggested: Resources{CPUReq: Unset, CPULim: Unset, MemReq: Unset, MemLim: Unset}}
	}
	s := Resources{
		CPUReq: max(roundUp(scale(u.CPUP95, f), cpuStep), minCPU),
		MemReq: max(roundUp(max(scale(u.MemP95, f), scale(u.MemMax, memPeak)), mi), minMem),
		CPULim: cur.CPULim,
		MemLim: cur.MemLim,
	}
	a := Advice{Status: StatusOK}
	if cur.CPULim != Unset {
		switch {
		case cur.CPULim < u.CPUP95:
			a.Throttle = true
			s.CPULim = s.CPUReq
		case s.CPUReq > cur.CPULim:
			// The limit stays, so the request cannot pass it.
			s.CPUReq = cur.CPULim
		}
	}
	if cur.MemLim != Unset {
		s.MemLim = max(cur.MemLim, roundUp(scale(s.MemReq, limitFactor), mi))
		a.OOMRisk = float64(u.MemMax) > oomShare*float64(cur.MemLim)
	}
	a.Suggested = s
	// What the scheduler counts: a container with a limit and no request
	// requests its limit.
	cpu, mem := effective(cur.CPUReq, cur.CPULim), effective(cur.MemReq, cur.MemLim)
	over := false
	if float64(cpu) > overFactor*float64(s.CPUReq) && cpu-s.CPUReq > overCPU {
		over, a.CPUSave = true, cpu-s.CPUReq
	}
	if float64(mem) > overFactor*float64(s.MemReq) && mem-s.MemReq > overMem {
		over, a.MemSave = true, mem-s.MemReq
	}
	switch {
	case cpu < u.CPUP95 || mem < u.MemP95 || a.OOMRisk || a.Throttle:
		a.Status = StatusUnder
	case over:
		a.Status = StatusOver
	}
	return a
}

func effective(req, lim int64) int64 {
	if req != Unset {
		return req
	}
	if lim != Unset {
		return lim
	}
	return 0
}
