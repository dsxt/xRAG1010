package gateway

import (
	"context"
	"errors"
	"net/http"
	"sync/atomic"
	"time"
)

type Class int

const (
	ClassOK Class = iota
	ClassSwitch
	ClassCanceled
	ClassSafety
	ClassTooLong
	ClassBadRequest
)

func Classify(status int, vendorCode, finish string) Class {
	switch {
	case vendorCode == "content_filter" || finish == "content_filter":
		return ClassSafety
	case vendorCode == "context_length_exceeded":
		return ClassTooLong
	case status >= 200 && status < 300:
		return ClassOK
	case status == http.StatusTooManyRequests || status == http.StatusRequestTimeout || status >= 500:
		return ClassSwitch
	default:
		return ClassBadRequest
	}
}

func classOfErr(err error) Class {
	switch {
	case err == nil:
		return ClassOK
	case errors.Is(err, context.Canceled):
		return ClassCanceled
	default:
		return ClassSwitch
	}
}

type Endpoint struct {
	openUntil atomic.Uint64
	probeOut  atomic.Bool
	fails     atomic.Int32
	threshold int32
	coolDown  time.Duration
}

func (e *Endpoint) AdmitUser() bool {
	return e.openUntil.Load() == 0
}

func (e *Endpoint) TryProbe(now time.Time) bool {
	until := e.openUntil.Load()
	if until == 0 || uint64(now.UnixMilli()) < until {
		return false
	}
	return e.probeOut.CompareAndSwap(false, true)
}

func (e *Endpoint) Finish(class Class, now time.Time) {
	switch class {
	case ClassOK:
		e.fails.Store(0)
		e.openUntil.Store(0)
		e.probeOut.Store(false)
	case ClassSwitch:
		n := e.fails.Add(1)
		e.probeOut.Store(false)
		if n >= e.threshold {
			e.openUntil.Store(uint64(now.Add(e.coolDown).UnixMilli()))
		}
	default:
		e.probeOut.Store(false)
	}
}

type Budget struct{ left atomic.Int32 }

func (b *Budget) AllowAnother() bool {
	for {
		n := b.left.Load()
		if n <= 0 {
			return false
		}
		if b.left.CompareAndSwap(n, n-1) {
			return true
		}
	}
}

func tryNext(wrote bool, class Class, budget *Budget) bool {
	if wrote || class != ClassSwitch {
		return false
	}
	return budget.AllowAnother()
}

type modelResult struct {
	status int
	vendor string
	finish string
}

func (g *Gateway) complete(ctx context.Context, userBody string, wrote bool) string {
	for _, ep := range g.endpoints {
		if !ep.AdmitUser() {
			continue
		}
		if ctx.Err() != nil {
			ep.Finish(classOfErr(ctx.Err()), g.now())
			return ""
		}
		g.modelCalls.Add(1)
		res := g.modelFn(ep, false, userBody)
		class := Classify(res.status, res.vendor, res.finish)
		if class == ClassSwitch && tryNext(wrote, class, g.budget) {
			ep.Finish(class, g.now())
			continue
		}
		ep.Finish(class, g.now())
		switch class {
		case ClassSafety:
			return "content_blocked"
		case ClassSwitch:
			return "model_unavailable"
		default:
			return ""
		}
	}
	return "model_unavailable"
}

func (g *Gateway) probe(ep *Endpoint, now time.Time) bool {
	if !ep.TryProbe(now) {
		return false
	}
	g.modelCalls.Add(1)
	res := g.modelFn(ep, true, g.probeBody)
	ep.Finish(Classify(res.status, res.vendor, res.finish), now)
	return true
}
