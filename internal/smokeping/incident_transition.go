package smokeping

import "sync/atomic"

// IncidentTransition reports an aggregate local target detector edge.
type IncidentTransition struct {
	Target     string
	Active     bool
	Generation uint64
}

// IncidentTransitionSink is a best-effort, nonblocking local observer.
// Generation advances on detector changes, even when the channel is full.
type IncidentTransitionSink struct {
	Events     chan<- IncidentTransition
	Generation *atomic.Uint64
	Dropped    *atomic.Uint64
}

func (o *AlertOutput) commitIncidentMatches(before bool, next map[string]bool) {
	sink := o.config.IncidentTransitions
	active := false
	for _, matched := range next {
		active = active || matched
	}
	if before == active {
		o.previous = next
		return
	}
	generation := sink.Generation.Add(1)
	o.previous = next
	select {
	case sink.Events <- IncidentTransition{Target: o.config.Target.Path, Active: active, Generation: generation}:
	default:
		if sink.Dropped != nil {
			sink.Dropped.Add(1)
		}
	}
}
